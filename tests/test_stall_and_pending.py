"""v0.56.42 #1：收口段"卡住半天不动"的三层根因与修法。

用户原话：「部署过程中会话提示进入收口段有的时候会卡住半天不动」。真机代码事实：

1. `request_budget` 旧实现是 `wet.wait(timeout=300)` 且**等待期间零事件** ——
   而询问卡片只活在"当时那个视图的 DOM"里（`guardRunning` 的「让它后台继续」会直接
   `S.es.close()`；刷新/换标签页同理）→ 没人能回答，会话干等 5 分钟；
2. 收口段正是审批/询问最密集的地方（build/up/等就绪都在这儿），所以现象总在
   "进入收口段"之后被看到；
3. 收口段还放宽了探索护栏、停滞阈值 ×2 → 真打转时静默更久，且 transcript 没有时间戳，
   事后连"卡了多久"都复盘不出来。

这里钉住修法：预算询问**不阻塞**（迟到选择仍生效）、审批等待**有心跳/倒计时**、
未决询问**不随视图丢失**（`/pending` + 顶栏徽标 + 历史行标记）、收口段**每轮有进度**。
"""

from __future__ import annotations

import threading
import time
from pathlib import Path

import pytest
from fastapi.testclient import TestClient

from deployfix.core.session import SessionStore
from deployfix.web.app import SessionWorker, create_app

TOKEN_HEADER = "X-DeployFix-Token"


@pytest.fixture
def home(tmp_path, monkeypatch) -> Path:
    import deployfix.config as cfg_mod

    monkeypatch.setenv("DEPLOYFIX_HOME", str(tmp_path))
    monkeypatch.setattr(cfg_mod, "APP_DIR", tmp_path)
    return tmp_path


@pytest.fixture
def client(home: Path) -> TestClient:
    return TestClient(create_app())


@pytest.fixture
def auth(home: Path) -> dict:
    import deployfix.engine as engine_mod

    return {TOKEN_HEADER: engine_mod.write_token()}


def _worker(tmp_path: Path, **cfg) -> SessionWorker:
    app_cfg = {"approval": {"timeout_s": 0.6, "heartbeat_s": 0.1, "tier1": "auto"}}
    app_cfg.update(cfg)
    return SessionWorker(str(tmp_path), app_cfg, "s_test")


# ── ① 预算询问不再阻塞 ────────────────────────────────────────────────────
def test_budget_request_returns_immediately_without_answer(tmp_path: Path):
    """没人点也要立刻返回 continue（旧实现会干等 timeout_s=300 秒）。"""
    w = _worker(tmp_path)
    started = time.monotonic()
    choice = w.request_budget({"message": "预算 85%", "used_pct": 85})
    elapsed = time.monotonic() - started
    assert choice == "continue"
    assert elapsed < 0.5, f"不许阻塞等待（实际 {elapsed:.2f}s）"
    assert w.pending()["budgets"], "卡片要留在待决清单里（用户还能点）"


def test_late_budget_choice_still_takes_effect(tmp_path: Path):
    """用户 30 秒后才点「停止/收口」也要算数（下一轮闸门取走）。"""
    w = _worker(tmp_path)
    info = {"message": "预算 85%"}
    w.request_budget(info)
    req_id = next(iter(w._budget_pending))
    assert w.take_budget_choice() == "", "还没点 → 空（且这一轮的询问卡到期）"
    assert w.pending()["budgets"] == [], "跨过闸门后不该再挂着「待确认」"
    # 卡片虽然过期，但用户点的那一下仍然有效
    assert w.resolve_budget(req_id, "stop") is True
    assert w.take_budget_choice() == "stop", "点过的选择要被 Agent 取走"
    assert w.take_budget_choice() == "", "取走即出队（不重复生效）"
    assert not w.pending()["budgets"], "取走后待决清单要干净"


def test_resolve_budget_rejects_unknown_request(tmp_path: Path):
    """伪造/太老的 req_id 不许污染记账（接口据此回 409）。"""
    w = _worker(tmp_path)
    assert w.resolve_budget("从来没发过", "stop") is False
    assert w.take_budget_choice() == ""


def test_budget_choice_is_single_use(tmp_path: Path):
    """同一张卡点两次只算一次（第二次 409，不会攒出第二次收口）。"""
    w = _worker(tmp_path)
    w.request_budget({"message": "预算"})
    req_id = next(iter(w._budget_pending))
    assert w.resolve_budget(req_id, "close") is True
    assert w.take_budget_choice() == "close"
    assert w.resolve_budget(req_id, "close") is False, "用过的 id 不再接受"


def test_late_continue_is_consumed_silently(tmp_path: Path):
    w = _worker(tmp_path)
    w.request_budget({"message": "x"})
    req_id = next(iter(w._budget_pending))
    w.resolve_budget(req_id, "continue")
    assert w.take_budget_choice() == "", "继续是默认行为，不需要额外生效"


# ── ② 审批等待有心跳/倒计时 ───────────────────────────────────────────────
def test_approval_wait_emits_heartbeat_events(tmp_path: Path):
    """等待确认期间每 heartbeat_s 发一次 `waiting`（旧实现全程零事件 → 看起来死机）。"""
    w = _worker(tmp_path)
    result: dict = {}

    def ask():
        result["ok"] = w.request_approval(type("R", (), {
            "kind": "command", "tier": 2, "danger": False,
            "description": "跑一条命令", "command": "npm run build",
            "diff": "", "plan_steps": []})())

    t = threading.Thread(target=ask, daemon=True)
    t.start()
    time.sleep(0.45)
    t.join(timeout=3)
    types = [item["type"] for item in w.queue]
    assert "approval_request" in types
    assert types.count("waiting") >= 2, f"要有心跳（实际 {types}）"
    waits = [i["payload"] for i in w.queue if i["type"] == "waiting"]
    assert waits[0]["elapsed_s"] >= 0 and "timeout_s" in waits[0]
    assert result["ok"] is False, "没人应答 → 超时按拒绝（语义不变）"
    assert not w.pending()["approvals"], "超时后待决清单要清空"


def test_pending_lists_unresolved_approvals(tmp_path: Path):
    w = _worker(tmp_path, approval={"timeout_s": 0})
    seen: dict = {}

    def ask():
        w.request_approval(type("R", (), {
            "kind": "command", "tier": 3, "danger": True,
            "description": "危险命令", "command": "rm -rf build",
            "diff": "", "plan_steps": []})())
        seen["after"] = w.pending()

    t = threading.Thread(target=ask, daemon=True)
    t.start()
    time.sleep(0.2)
    live = w.pending()                       # 还在等 → 能查到
    assert live["count"] == 1 and live["approvals"][0]["command"] == "rm -rf build"
    req_id = live["approvals"][0]["req_id"]
    assert w.resolve_approval(req_id, True) is True
    t.join(timeout=3)
    assert w.pending()["count"] == 0, "回答之后待决清单必须干净（否则徽标永远亮着）"


# ── ③ 接口：/pending 与列表里的 waiting ───────────────────────────────────
def test_pending_endpoint_and_history_flag(client: TestClient, auth: dict,
                                          tmp_path: Path, monkeypatch):
    from deployfix.web import app as app_mod

    worker = _worker(tmp_path)
    worker._budget_pending["r1"] = {"req_id": "r1", "kind": "budget", "message": "预算"}
    monkeypatch.setitem(app_mod._WORKERS, "s_test", worker)
    store = SessionStore(app_mod.cfg.APP_DIR / "sessions.db")
    store.create("s_test", tmp_path, "local", payload={"stack": "node"})

    got = client.get("/api/sessions/s_test/pending", headers=auth).json()
    assert got["count"] == 1 and got["budgets"][0]["req_id"] == "r1"

    row = next(r for r in client.get("/api/sessions", headers=auth).json()
               if r["id"] == "s_test")
    assert row["waiting"] == 1, "左侧历史行要能打「待确认」徽标"
    assert row["running"] is True


def test_pending_endpoint_404_for_unknown(client: TestClient, auth: dict):
    assert client.get("/api/sessions/nope/pending", headers=auth).status_code == 404
