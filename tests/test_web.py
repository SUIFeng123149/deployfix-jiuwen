"""Web 薄层端点单测（不触发真实 Agent 运行）。"""

from __future__ import annotations

import json
import time
from pathlib import Path
from typing import ClassVar

import pytest
from fastapi.testclient import TestClient

import deployfix.web.app as web_app
from deployfix.models import EnvFingerprint, ProjectProfile
from deployfix.web.app import SessionWorker, create_app

client = TestClient(create_app())

# v0.56.56 换锚（`DECISIONS` D66）：**产品界面源**是 Go 侧那一份（引擎 `go:embed` 的）。
# Python 备份里的 `src/deployfix/web/static/index.html` 冻在 v0.56.55，只作历史留档，
# 不再作为产品界面的判据对象（它自己的自洽由下面的 `/api/meta` 那条兜着）。
ROOT = Path(__file__).resolve().parents[1]
UI_GO = ROOT / "src" / "internal" / "webstatic" / "static" / "index.html"
PYPROJECT = ROOT / "pyproject.toml"


def _product_version() -> str:
    """产品版本号的**单一事实来源** = `pyproject.toml`（Go 产物由它经 ldflags 注入，
    见 `_scratch/build_setup_release.sh`）。"""
    import re as _re

    text = PYPROJECT.read_text(encoding="utf-8")
    match = _re.search(r'(?m)^version = "([^"]+)"', text)
    assert match, "pyproject.toml 里没有 version ="
    return match.group(1)


def _decision(intent: str, location=None, note=""):
    from deployfix.intake.intent import IntentDecision

    return IntentDecision(intent=intent, location=location, note=note, confidence="llm")


class _FakeWorker:
    """记录构造参数的假 worker（不启动线程）。"""

    captured: ClassVar[dict] = {}

    def __init__(self, location, app_cfg, session_id, resume_of=None, mission="",
                 deploy_options=None, deploy_mode=""):
        _FakeWorker.captured.update(location=location, mission=mission,
                                    session_id=session_id, resume_of=resume_of,
                                    deploy_options=deploy_options,
                                    deploy_mode=deploy_mode)

    def start(self):
        _FakeWorker.captured["started"] = True



def test_index_serves_html():
    resp = client.get("/")
    assert resp.status_code == 200
    assert "DeployFix" in resp.text


def test_create_session_invalid_location():
    resp = client.post("/api/sessions", json={"location": ""})
    assert resp.status_code == 400


def test_sessions_list():
    resp = client.get("/api/sessions")
    assert resp.status_code == 200
    assert isinstance(resp.json(), list)


def test_unknown_session_404():
    assert client.get("/api/sessions/nope-123/events").status_code == 404
    assert client.post("/api/sessions/nope-123/approve",
                       json={"req_id": "x", "approved": True}).status_code == 404


def test_approval_unknown_req_id_conflict():
    """用存在的会话但不存在的 req_id → 409（真实 Agent 运行不做网络调用）。"""
    from deployfix.web.app import SessionWorker

    worker = SessionWorker("/nonexistent-path", {}, "test-w")
    # 不启动线程，仅验证 resolve_approval 对未知 id 的行为
    assert worker.resolve_approval("nope", True) is False


def test_tool_output_endpoint(monkeypatch, tmp_path):
    """tool-output 从会话日志目录读取命令全文（越界/不存在 → 404）。"""
    monkeypatch.setattr(web_app.cfg, "APP_DIR", tmp_path)
    logs = tmp_path / "sessions" / "s-demo" / "logs"
    logs.mkdir(parents=True)
    (logs / "002-docker-run.out").write_text("full stdout here", encoding="utf-8")
    (logs / "002-docker-run.err").write_text("full stderr here", encoding="utf-8")
    (logs / "001-ls-run.out").write_text("ls output", encoding="utf-8")

    resp = client.get("/api/sessions/s-demo/tool-output/1")
    assert resp.status_code == 200
    assert "ls output" in resp.json()["text"]
    resp = client.get("/api/sessions/s-demo/tool-output/2")
    assert "full stdout here" in resp.json()["text"]
    assert client.get("/api/sessions/s-demo/tool-output/9").status_code == 404
    assert client.get("/api/sessions/s-ghost/tool-output/1").status_code == 404


def test_tool_output_maps_by_tool_call_index(monkeypatch, tmp_path):
    """**v0.56.48（用户报的「很多工具点详情显示无输出」）**：按工具调用序号精确匹配。

    真机现场：`logs/` 里只有 `exec_command` 落盘（36 个，编号 = 第几次落盘），而前端给的
    是"第几次工具调用"（含 read_file/search 这些不落盘的，40+）→ 编号小的点开看到**别的命令**
    的输出、编号大的 404 → 界面显示"(无输出)"。现在落盘编号 = 工具调用序号，按前缀精确匹配。
    """
    monkeypatch.setattr(web_app.cfg, "APP_DIR", tmp_path)
    logs = tmp_path / "sessions" / "s-idx" / "logs"
    logs.mkdir(parents=True)
    # 工具 3 与 5 是命令（编号跳号：4 号是 read_file，不落盘）
    for number, name, body in ((3, "cmd", "third-tool-output"), (5, "git", "fifth-tool-output")):
        (logs / f"{number:03d}-{name}-run.out").write_text("", encoding="utf-8")
        (logs / f"{number:03d}-{name}-run.err").write_text(body, encoding="utf-8")

    assert "third-tool-output" in client.get("/api/sessions/s-idx/tool-output/3").json()["text"]
    assert "fifth-tool-output" in client.get("/api/sessions/s-idx/tool-output/5").json()["text"]
    resp = client.get("/api/sessions/s-idx/tool-output/4")
    assert resp.status_code == 404, "不落盘的工具不能拿别人的输出糊弄"
    assert "只回传摘要" in resp.json()["detail"], "要说清为什么没有全文（前端直接显示这句）"


def test_tool_output_falls_back_for_legacy_sessions(monkeypatch, tmp_path):
    """v0.56.47 之前的老会话（编号是"第 N 条命令"，连续 1..N）仍按顺序能取到 —— 回放不破。"""
    monkeypatch.setattr(web_app.cfg, "APP_DIR", tmp_path)
    logs = tmp_path / "sessions" / "s-old" / "logs"
    logs.mkdir(parents=True)
    for number in (1, 2, 3):
        (logs / f"{number:03d}-cmd-run.out").write_text("", encoding="utf-8")
        (logs / f"{number:03d}-cmd-run.err").write_text(f"legacy-{number}", encoding="utf-8")
    assert "legacy-2" in client.get("/api/sessions/s-old/tool-output/2").json()["text"]
    assert "legacy-3" in client.get("/api/sessions/s-old/tool-output/3").json()["text"]


def test_session_status_fallback_to_store(monkeypatch, tmp_path):
    """历史会话（无内存 worker）→ 从 SessionStore 回退返回状态/摘要。"""
    monkeypatch.setattr(web_app.cfg, "APP_DIR", tmp_path)
    from deployfix.core.session import SessionStore

    store = SessionStore(tmp_path / "sessions.db")
    store.create("s-hist", tmp_path, "local", payload={})
    store.set_summary("s-hist", "历史报告摘要")
    resp = client.get("/api/sessions/s-hist")
    assert resp.status_code == 200
    body = resp.json()
    assert body["done"] is True
    assert "历史报告摘要" in body["result"]["summary"]
    assert client.get("/api/sessions/s-nope").status_code == 404


# ── P0 可靠性：SSE 断线续传 / 停止按钮 / 审批超时 ──────────────────────────

def test_cancel_endpoint_marks_worker():
    worker = SessionWorker("/nonexistent-path", {}, "test-cancel-ep")
    web_app._WORKERS["test-cancel-ep"] = worker
    try:
        assert client.post("/api/sessions/test-cancel-ep/cancel").json()["ok"] is True
        assert worker.cancel_event.is_set()
        assert worker.cancelled is True
        assert client.post("/api/sessions/nope-1/cancel").status_code == 404
    finally:
        web_app._WORKERS.pop("test-cancel-ep", None)


def test_cancel_resolves_pending_approval():
    """取消会解除"审批中"的阻塞（worker 不再永久挂起）。"""
    import threading
    import time

    worker = SessionWorker("/nonexistent-path", {}, "test-cancel-wait")
    from deployfix.tools.ctx import ApprovalRequest

    out: dict = {}

    def call():
        out["v"] = worker.request_approval(ApprovalRequest(kind="command", command="echo hi"))

    t = threading.Thread(target=call)
    t.start()
    time.sleep(0.2)
    assert not t.is_alive() or worker._approval_waiters
    worker.cancel()
    t.join(timeout=3)
    assert out.get("v") is False
    # 前端会收到（cancelled 标记的）审批结果
    by_type = [i for i in worker.queue if i["type"] == "approval_result"]
    assert by_type and by_type[-1]["payload"].get("cancelled") is True


def test_approval_timeout_auto_denies():
    import threading

    worker = SessionWorker("/nonexistent-path",
                           {"approval": {"timeout_s": 0.3}}, "test-timeout")
    from deployfix.tools.ctx import ApprovalRequest

    out: dict = {}

    def call():
        out["v"] = worker.request_approval(ApprovalRequest(kind="command", command="echo hi"))

    t = threading.Thread(target=call)
    t.start()
    t.join(timeout=5)
    assert out.get("v") is False
    by_type = [i for i in worker.queue if i["type"] == "approval_result"]
    assert by_type and by_type[-1]["payload"].get("timeout") is True


def _start_approval(worker, out):
    """后台线程发起一次审批请求；返回 (thread, req_id)。"""
    import threading
    import time

    from deployfix.tools.ctx import ApprovalRequest

    def call():
        out["v"] = worker.request_approval(ApprovalRequest(kind="command", command="echo hi"))

    thread = threading.Thread(target=call)
    thread.start()
    for _ in range(50):
        if worker._approval_current:
            break
        time.sleep(0.02)
    return thread, next(iter(worker._approval_current))


def test_approval_allow_returns_true():
    """v0.11.2 回归：点"允许"必须放行，而不是被误判成"超时自动拒绝"。

    根因：resolve_approval 只 set 事件、不把 waiter 出队，request_approval 仍判
    `pending = req_id in _approval_waiters` → 永远走超时分支。
    """
    worker = SessionWorker("/nonexistent-path", {}, "test-allow")
    out: dict = {}
    thread, req_id = _start_approval(worker, out)
    assert worker.resolve_approval(req_id, True) is True
    thread.join(timeout=3)
    assert out.get("v") is True
    results = [i["payload"] for i in worker.queue if i["type"] == "approval_result"]
    assert results[-1] == {"req_id": req_id, "approved": True}
    assert not any(r.get("timeout") for r in results)
    assert req_id not in worker._approval_waiters and req_id not in worker._approval_results


def test_approval_deny_returns_false_without_timeout_flag():
    worker = SessionWorker("/nonexistent-path", {}, "test-deny")
    out: dict = {}
    thread, req_id = _start_approval(worker, out)
    assert worker.resolve_approval(req_id, False) is True
    thread.join(timeout=3)
    assert out.get("v") is False
    results = [i["payload"] for i in worker.queue if i["type"] == "approval_result"]
    assert results[-1] == {"req_id": req_id, "approved": False}
    assert not results[-1].get("timeout")


def test_sse_resumes_after_last_event_id():
    """断线续传：Last-Event-ID=1 后重连 → 只补发 seq>1 的事件（带 id: 前缀）。"""
    worker = SessionWorker("/nonexistent-path", {}, "test-sse")
    worker._push({"type": "a", "payload": {}})
    worker._push({"type": "b", "payload": {}})
    worker._push({"type": "c", "payload": {}})
    worker.done = True
    with worker._queue_cond:
        worker._queue_cond.notify_all()

    frames = list(worker.event_stream("1"))
    assert len(frames) == 2
    assert frames[0].startswith("id: 2") and '"b"' in frames[0]
    assert frames[1].startswith("id: 3") and '"c"' in frames[1]

    # 无 Last-Event-ID（首次连接 / ID 丢失）→ 全量重发
    all_frames = list(worker.event_stream(None))
    assert len(all_frames) == 3
    assert all_frames[0].startswith("id: 1") and '"a"' in all_frames[0]


# ── 续诊（resume） ─────────────────────────────────────────────────────────

def test_resume_endpoint_seeds_new_session(monkeypatch, tmp_path):
    """POST /resume：以上次会话记录为种子创建新 worker（不启动真实 Agent）。"""
    from deployfix.core.session import SessionStore

    monkeypatch.setattr(web_app.cfg, "APP_DIR", tmp_path)
    store = SessionStore(tmp_path / "sessions.db")
    store.create("s-old", tmp_path, "local", payload={})
    store.set_summary("s-old", "上次结论：端口冲突")

    captured: dict = {}

    class FakeWorker:
        def __init__(self, location, app_cfg, session_id, resume_of=None):
            captured.update(location=location, session_id=session_id, resume_of=resume_of)
            self.cancel_event = __import__("threading").Event()

        def start(self):
            captured["started"] = True

        def cancel(self):
            return True

    monkeypatch.setattr(web_app, "SessionWorker", FakeWorker)
    resp = client.post("/api/sessions/s-old/resume")
    assert resp.status_code == 200
    body = resp.json()
    assert body["session_id"] != "s-old"
    assert captured["started"] is True
    assert captured["resume_of"]["summary"] == "上次结论：端口冲突"
    assert client.post("/api/sessions/s-ghost/resume").status_code == 404


def test_resume_info_seeded_into_context():
    """resume 种子与 CLI 一致：进入 ToolContext.resume_info → 首条消息可见。"""
    rec = {"id": "s-old", "state": "ESCALATE", "summary": "端口 8080 被占用"}
    worker = SessionWorker("/nonexistent", {}, "test-resume-ctx", resume_of=rec)
    assert worker.resume_of is rec


def test_create_session_mission_passthrough(monkeypatch, tmp_path):
    """Web 双模式：mission=bringup 透传给 SessionWorker（部署托底）。"""
    monkeypatch.setattr(web_app.cfg, "APP_DIR", tmp_path)
    captured: dict = {}

    class FakeWorker:
        def __init__(self, location, app_cfg, session_id, resume_of=None, mission="",
                     deploy_options=None, deploy_mode=""):
            captured.update(location=location, mission=mission, deploy_options=deploy_options,
                            deploy_mode=deploy_mode)

        def start(self):
            captured["started"] = True

        def cancel(self):
            return True

    monkeypatch.setattr(web_app, "SessionWorker", FakeWorker)
    r1 = client.post("/api/sessions", json={"location": str(tmp_path), "mission": "bringup"})
    assert r1.status_code == 200
    assert captured["mission"] == "bringup"
    client.post("/api/sessions", json={"location": str(tmp_path)})
    assert captured["mission"] == ""
    client.post("/api/sessions", json={"location": str(tmp_path), "mission": "hack"})
    assert captured["mission"] == ""      # 防御：非法值归零


def test_session_tokens_and_duration(monkeypatch, tmp_path):
    """tokens 落库 + 耗时计算（status/report 数据源）。"""
    from deployfix.core.session import SessionStore

    store = SessionStore(tmp_path / "sessions.db")
    store.create("s-tok", tmp_path, "local", payload={})
    store.set_tokens("s-tok", {"prompt_tokens": 12000, "completion_tokens": 3000})
    row = store.get("s-tok")
    assert row["tokens"] == '{"prompt_tokens": 12000, "completion_tokens": 3000}'
    assert store.list(5)[0]["tokens"] is not None
    # 真实行：两次写入可能跨秒（全量跑时机器繁忙），所以只断言"落在一个合理小区间"——
    # 原先写死 `== "0s"` 是**定时抖动**（v0.23.0 全量跑实测偶发失败：拿到 "1s"）。
    assert SessionStore.duration_text(row["created_at"], row["updated_at"]) in {"0s", "1s"}


def test_duration_text_formats_with_fixed_timestamps():
    """耗时格式用**固定时间戳**断言（确定性），不依赖"两次写入在同一秒"。"""
    from deployfix.core.session import SessionStore

    same = ("2026-01-01T00:00:00Z", "2026-01-01T00:00:00Z")
    assert SessionStore.duration_text(*same) == "0s"
    assert SessionStore.duration_text("2026-01-01T00:00:00Z", "2026-01-01T00:00:45Z") == "45s"
    assert SessionStore.duration_text("2026-01-01T00:00:00Z", "2026-01-01T00:01:05Z") == "1m05s"
    assert SessionStore.duration_text("2026-01-01T00:00:00Z", "2026-01-01T02:03:00Z") == "2h03m"
    assert SessionStore.duration_text(None, "2026-01-01T00:00:00Z") == "—"
    assert SessionStore.duration_text("2026-01-01T00:00:00Z", None) == "—"
    # 时钟回拨/负数 → 归零，不出现 "-1s"
    assert SessionStore.duration_text("2026-01-01T00:00:10Z", "2026-01-01T00:00:00Z") == "0s"
    assert SessionStore.duration_text(None, None) == "—"


# ── 入口化 API（v0.11.0） ─────────────────────────────────────────────────

def test_meta_lists_entries_and_templates():
    body = client.get("/api/meta").json()
    # v0.11.3：主入口收敛；v0.21.0：新增"远程目标"；v0.43.0：新增"设置"；
    # v0.48.0：**去掉"模型配置"**——设置页的「模型供应商」是同一份 spec，
    # 两处维护必然漂移（用户报的重复入口）；老深链 #llm 重定向到设置页。
    # v0.51.0：环境自检不再是独立入口（收进自然语言，避免误点就跳走）
    assert [e["key"] for e in body["entries"]] == ["ask", "templates", "remotes", "settings"]
    assert [e["key"] for e in body["advanced"]] == ["auto", "deploy", "diagnose"]
    assert set(body["session_kinds"]) == {"persistent", "transient", "browse"}
    assert body["capabilities"]["llm_stream"] is True
    keys = {t["key"] for t in body["templates"]}
    assert {"flink", "kafka", "redis", "nginx", "mysql", "postgres", "ollama",
            "portainer", "wordpress"} <= keys
    assert len(keys) >= 16
    assert body["version"]


def test_transient_job_auto_destroyed_after_ttl(monkeypatch):
    """临时会话（自检）完成 + 超过 TTL → 服务端自动销毁，不留痕。"""
    from deployfix.web.app import ProgressJob

    job = ProgressJob()
    job.start(lambda: {"ok": True})
    for _ in range(40):
        if job.done:
            break
        time.sleep(0.05)
    assert job.done and getattr(job, "finished_at", 0) > 0
    web_app._JOBS["j-temp"] = job
    monkeypatch.setattr(web_app, "_JOB_TTL_S", 0.0)     # 立刻过期（自动还原）
    try:
        web_app._prune_jobs()
        assert "j-temp" not in web_app._JOBS
    finally:
        web_app._JOBS.pop("j-temp", None)


def test_selfcheck_start_marks_transient(monkeypatch):
    monkeypatch.setattr(web_app, "_load_cfg", dict)
    monkeypatch.setattr(web_app, "collect_env", EnvFingerprint)
    monkeypatch.setattr(web_app, "_selfcheck_payload",
                        lambda *a, **kw: {"blocked": False, "summary": "ok", "checks": [],
                                          "fixed": [], "manual": []})
    body = client.post("/api/selfcheck/start", json={}).json()
    assert body["kind"] == "transient"
    job = web_app._JOBS[body["job_id"]]
    for _ in range(40):
        if job.done:
            break
        time.sleep(0.05)
    frames = list(job.stream(None))
    done = json.loads(next(f for f in frames if "job_done" in f).split("data: ", 1)[1])
    assert done["payload"]["transient"] is True


def test_templates_endpoint_matches_catalog():
    rows = client.get("/api/templates").json()
    by_key = {row["key"]: row for row in rows}
    assert by_key["redis"]["port"] == 6379
    assert by_key["redis"]["images"] == ["redis:7-alpine"]
    assert by_key["flink"]["params"][0]["key"] == "version"
    assert by_key["flink"]["params"][0]["choices"] == ["1.20.5", "2.3.0"]


def test_template_preview_endpoint():
    """模板库预览：按默认参数只渲染不落盘。"""
    body = client.get("/api/templates/flink/preview").json()
    assert body["key"] == "flink"
    assert "FLINK_PROPERTIES" in body["files"]["docker-compose.yml"]
    assert body["images"] == ["flink:1.20.5-scala_2.12"]
    assert body["port"] == 8081 and body["health_url"].endswith("/overview")
    assert client.get("/api/templates/nope/preview").status_code == 404


def test_ask_preflight_returns_selfcheck(monkeypatch, tmp_path):
    monkeypatch.setattr("deployfix.intake.intent.classify_intent",
                        lambda text, config=None: _decision("preflight", str(tmp_path)))
    monkeypatch.setattr(web_app, "prepare_project",
                        lambda loc, **kw: ProjectProfile(root=tmp_path,
                                                         deploy_method="compose"))
    monkeypatch.setattr(web_app, "collect_env", EnvFingerprint)
    monkeypatch.setattr(web_app, "_selfcheck_payload",
                        lambda *a, **kw: {"blocked": False, "summary": "ok", "checks": []})
    body = client.post("/api/ask", json={"text": "部署这个项目需要什么环境"}).json()
    assert body["intent"] == "preflight" and body["label"]
    assert body["selfcheck"]["summary"] == "ok" and body["session_id"] is None


def test_ask_deploy_spawns_bringup_session(monkeypatch, tmp_path):
    monkeypatch.setattr("deployfix.intake.intent.classify_intent",
                        lambda text, config=None: _decision("deploy", str(tmp_path)))
    monkeypatch.setattr(web_app, "SessionWorker", _FakeWorker)
    body = client.post("/api/ask", json={"text": "把项目部署起来", "project": str(tmp_path),
                                         "confirm": True}).json()
    assert body["mission"] == "bringup" and body["session_id"]
    assert _FakeWorker.captured["mission"] == "bringup"
    assert _FakeWorker.captured["started"] is True


def test_ask_deploy_asks_path_and_port_before_running(monkeypatch, tmp_path):
    """v0.41.0：部署前必须先问「部署到哪个目录 / 哪个端口」，不落盘也不起会话。"""
    monkeypatch.setattr("deployfix.intake.intent.classify_intent",
                        lambda text, config=None: _decision("deploy", str(tmp_path)))
    monkeypatch.setattr(web_app, "SessionWorker",
                        lambda *a, **kw: pytest.fail("未确认就不该起会话"))
    body = client.post("/api/ask", json={"text": "把项目部署起来",
                                         "project": str(tmp_path)}).json()
    assert body["needs_input"] is True and body["kind"] == "confirm"
    assert body["session_id"] is None and body["scaffolded"] is None
    ids = [q["id"] for q in body["questions"]]
    assert ids == ["deploy_dir", "port"]
    assert body["deploy_options"]["deploy_dir"] == str(tmp_path)


def test_ask_deploy_confirm_uses_answered_dir_and_port(monkeypatch, tmp_path):
    """确认卡里填的路径/端口必须真的进会话要求（并且端口属于模板参数）。"""
    target = tmp_path / "deployed"
    monkeypatch.setattr("deployfix.intake.intent.classify_intent",
                        lambda text, config=None: _decision("deploy"))
    monkeypatch.setattr(web_app, "_load_cfg",
                        lambda: {"scaffold": {"workspace": str(tmp_path / "ws")}})
    monkeypatch.setattr(web_app, "SessionWorker", _FakeWorker)
    first = client.post("/api/ask", json={"text": "部署 flink"}).json()
    assert first["needs_input"] and first["deploy_options"]["port"] == 8081   # 模板默认端口
    body = client.post("/api/ask", json={"text": "部署 flink", "confirm": True,
                                         "deploy_dir": str(target), "port": 8099}).json()
    assert body["session_id"] and body["deploy_options"] == {"deploy_dir": str(target),
                                                             "port": 8099}
    compose = (target / "docker-compose.yml").read_text(encoding="utf-8")
    assert "8099:8081" in compose                       # 端口落进生成的文件（硬保证）
    assert _FakeWorker.captured["location"] == str(target)
    assert _FakeWorker.captured["deploy_options"]["port"] == 8099


def test_ask_bad_port_400(monkeypatch, tmp_path):
    monkeypatch.setattr("deployfix.intake.intent.classify_intent",
                        lambda text, config=None: _decision("deploy", str(tmp_path)))
    resp = client.post("/api/ask", json={"text": "部署", "project": str(tmp_path),
                                         "confirm": True, "port": 70000})
    assert resp.status_code == 400 and "端口" in resp.json()["detail"]


def test_ask_port_from_input_box_is_parsed(monkeypatch, tmp_path):
    """前端输入框给的是字符串：既能被接受（"8090"），坏值也要给人话 400（不是 pydantic 422）。"""
    monkeypatch.setattr("deployfix.intake.intent.classify_intent",
                        lambda text, config=None: _decision("deploy", str(tmp_path)))
    monkeypatch.setattr(web_app, "SessionWorker", _FakeWorker)
    body = client.post("/api/ask", json={"text": "部署这个项目", "project": str(tmp_path),
                                         "confirm": True, "port": "8090"}).json()
    assert body["deploy_options"]["port"] == 8090
    resp = client.post("/api/ask", json={"text": "部署这个项目", "project": str(tmp_path),
                                         "confirm": True, "port": "abc"})
    assert resp.status_code == 400 and "端口" in resp.json()["detail"]


def test_ask_unrelated_text_asks_back(monkeypatch):
    """与部署无关 → 反问澄清，不再硬判成 deploy 去建工程。"""
    monkeypatch.setattr("deployfix.intake.intent.classify_intent",
                        lambda text, config=None: _decision("other"))
    monkeypatch.setattr(web_app, "SessionWorker",
                        lambda *a, **kw: pytest.fail("闲聊不该起会话"))
    body = client.post("/api/ask", json={"text": "今天天气怎么样"}).json()
    assert body["intent"] == "other" and body["needs_input"] is True
    assert body["kind"] == "clarify" and body["session_id"] is None
    assert body["message"]


def test_ask_bare_component_name_is_deploy(monkeypatch, tmp_path):
    """只说组件名（"redis"）时模型可能判 other，但能匹配内置模板 → 按部署处理。"""
    monkeypatch.setattr("deployfix.intake.intent.classify_intent",
                        lambda text, config=None: _decision("other"))
    monkeypatch.setattr(web_app, "_load_cfg",
                        lambda: {"scaffold": {"workspace": str(tmp_path)}})
    monkeypatch.setattr(web_app, "SessionWorker",
                        lambda *a, **kw: pytest.fail("未确认就不该起会话"))
    body = client.post("/api/ask", json={"text": "redis"}).json()
    assert body["intent"] == "deploy" and body["label"] == "部署项目"
    assert body["needs_input"] is True and body["plan"]["template"] == "redis"
    assert body["plan"]["port"] == 6379


def test_ask_nonexistent_path_reports_honest_reason(monkeypatch, tmp_path):
    """路径不存在 ≠ 没说路径：要给出诚实原因，而不是"未能确定项目路径"。"""
    missing = str(tmp_path / "nope")
    monkeypatch.setattr("deployfix.intake.intent.classify_intent",
                        lambda text, config=None: _decision("deploy", missing))
    monkeypatch.setattr(web_app, "SessionWorker",
                        lambda *a, **kw: pytest.fail("路径不存在不该起会话"))
    body = client.post("/api/ask", json={"text": "部署这个项目"}).json()
    assert body["path_problem"].startswith("路径不存在")
    assert body["needs_input"] and body["location"] is None
    hint = " ".join(q.get("hint", "") for q in body["questions"])
    assert "路径不存在" in hint


def test_ask_existing_dir_without_project_files_warns(monkeypatch, tmp_path):
    """存在但不像项目：只警告不拦（用户可能比程序清楚）。"""
    monkeypatch.setattr("deployfix.intake.intent.classify_intent",
                        lambda text, config=None: _decision("deploy", str(tmp_path)))
    monkeypatch.setattr(web_app, "SessionWorker", _FakeWorker)
    body = client.post("/api/ask", json={"text": "部署这个项目", "project": str(tmp_path)}).json()
    assert body["location"] == str(tmp_path)
    assert any("是空的" in w for w in body["warnings"])


# ── v0.44.0：部署方式偏好（auto|container|local）────────────────────────────
def test_ask_reports_deploy_mode(monkeypatch, tmp_path):
    (tmp_path / "docker-compose.yml").write_text("services: {}\n", encoding="utf-8")
    _FakeWorker.captured.clear()
    monkeypatch.setattr("deployfix.intake.intent.classify_intent",
                        lambda text, config=None: _decision("deploy", str(tmp_path)))
    monkeypatch.setattr(web_app, "_load_cfg", lambda: {"deploy": {"mode": "container"}})
    monkeypatch.setattr(web_app, "SessionWorker", _FakeWorker)
    body = client.post("/api/ask", json={"text": "部署这个项目", "project": str(tmp_path)}).json()
    assert body["deploy_mode"] == "container"
    assert body["needs_input"] is True                    # 仍先问路径/端口
    body2 = client.post("/api/ask", json={"text": "部署这个项目", "project": str(tmp_path),
                                          "confirm": True}).json()
    assert body2["session_id"], body2
    assert _FakeWorker.captured["deploy_mode"] == "container"


def test_ask_bad_deploy_mode_400(monkeypatch, tmp_path):
    monkeypatch.setattr("deployfix.intake.intent.classify_intent",
                        lambda text, config=None: _decision("deploy", str(tmp_path)))
    resp = client.post("/api/ask", json={"text": "部署", "project": str(tmp_path),
                                         "deploy_mode": "随便"})
    assert resp.status_code == 400 and "部署方式" in resp.json()["detail"]


def test_ask_stops_on_mode_form_conflict(monkeypatch, tmp_path):
    """本地模式 + compose 项目 → 明说冲突并停下（不偷偷换形态、不起会话）。"""
    (tmp_path / "docker-compose.yml").write_text("services: {}\n", encoding="utf-8")
    monkeypatch.setattr("deployfix.intake.intent.classify_intent",
                        lambda text, config=None: _decision("deploy", str(tmp_path)))
    monkeypatch.setattr(web_app, "_load_cfg", lambda: {"deploy": {"mode": "local"}})
    monkeypatch.setattr(web_app, "SessionWorker",
                        lambda *a, **kw: pytest.fail("冲突时不该起会话"))
    body = client.post("/api/ask", json={"text": "部署这个项目", "project": str(tmp_path),
                                         "confirm": True}).json()
    assert body["needs_input"] is True and body["kind"] == "clarify"
    assert body["mode_conflict"]["mode"] == "local"
    assert "本地部署" in body["message"] and "设置" in body["message"]


def test_ask_template_refused_in_local_mode(monkeypatch, tmp_path):
    """内置模板是容器形态：本地模式下**在落盘之前**就说清（不能建完再拒）。"""
    monkeypatch.setattr("deployfix.intake.intent.classify_intent",
                        lambda text, config=None: _decision("deploy"))
    monkeypatch.setattr(web_app, "_load_cfg",
                        lambda: {"scaffold": {"workspace": str(tmp_path / "ws")},
                                 "deploy": {"mode": "local"}})
    monkeypatch.setattr(web_app, "SessionWorker",
                        lambda *a, **kw: pytest.fail("本地模式下不该拿模板起会话"))
    body = client.post("/api/ask", json={"text": "帮我部署一个 redis", "confirm": True}).json()
    assert body["needs_input"] is True and "容器形态" in body["message"]
    assert not (tmp_path / "ws" / "redis").exists(), "拒绝之前不该落盘"


def test_ask_local_mode_skips_docker_in_selfcheck(monkeypatch, tmp_path):
    """preflight 也带上部署方式（local → 自检里不看 docker）。"""
    seen: dict = {}

    def fake_payload(env, app_cfg, profile=None, auto_fix=True, progress=None,
                     deploy_mode=""):
        seen["deploy_mode"] = deploy_mode
        return {"blocked": False, "summary": "ok", "checks": []}

    monkeypatch.setattr("deployfix.intake.intent.classify_intent",
                        lambda text, config=None: _decision("preflight", str(tmp_path)))
    monkeypatch.setattr(web_app, "_load_cfg", lambda: {"deploy": {"mode": "local"}})
    monkeypatch.setattr(web_app, "prepare_project",
                        lambda loc, **kw: ProjectProfile(root=tmp_path, deploy_method="local"))
    monkeypatch.setattr(web_app, "collect_env", EnvFingerprint)
    monkeypatch.setattr(web_app, "_selfcheck_payload", fake_payload)
    client.post("/api/ask", json={"text": "这个项目需要什么环境"})
    assert seen["deploy_mode"] == "local"


def test_ask_degrades_visible_in_payload(monkeypatch, tmp_path):
    """LLM 不可用降级关键词规则时，必须把 degraded/degrade_reason 告诉调用方。"""
    from deployfix.intake.intent import IntentDecision

    monkeypatch.setattr("deployfix.intake.intent.classify_intent",
                        lambda text, config=None: IntentDecision(
                            intent="deploy", location=str(tmp_path), confidence="rules",
                            degrade_reason="模型调用失败（LLMError: 全链失败）"))
    monkeypatch.setattr(web_app, "SessionWorker", _FakeWorker)
    body = client.post("/api/ask", json={"text": "部署这个项目"}).json()
    assert body["degraded"] is True and "LLMError" in body["degrade_reason"]


def test_ask_preflight_without_location_asks(monkeypatch):
    """preflight 没路径 → 反问（不再 400，用户拿不到可操作提示）。"""
    monkeypatch.setattr("deployfix.intake.intent.classify_intent",
                        lambda text, config=None: _decision("preflight"))
    body = client.post("/api/ask", json={"text": "部署这个项目需要什么环境"}).json()
    assert body["needs_input"] is True and body["questions"][0]["id"] == "location"


def test_ask_debug_spawns_diagnose_session(monkeypatch, tmp_path):
    monkeypatch.setattr("deployfix.intake.intent.classify_intent",
                        lambda text, config=None: _decision("debug", str(tmp_path)))
    monkeypatch.setattr(web_app, "SessionWorker", _FakeWorker)
    body = client.post("/api/ask", json={"text": "部署卡住了"}).json()
    assert body["mission"] == "" and _FakeWorker.captured["mission"] == ""


def test_ask_scaffolds_project_when_no_location(monkeypatch, tmp_path):
    monkeypatch.setattr("deployfix.intake.intent.classify_intent",
                        lambda text, config=None: _decision("deploy"))
    monkeypatch.setattr(web_app, "_load_cfg",
                        lambda: {"scaffold": {"workspace": str(tmp_path)}})
    monkeypatch.setattr(web_app, "SessionWorker", _FakeWorker)
    body = client.post("/api/ask", json={"text": "帮我把 flink 用 docker 部署起来",
                                         "confirm": True}).json()
    assert body["scaffolded"]["key"] == "flink"
    assert (tmp_path / "flink" / "docker-compose.yml").is_file()
    assert body["session_id"] and _FakeWorker.captured["location"] == str(tmp_path / "flink")


def test_ask_auto_deploy_false_only_scaffolds(monkeypatch, tmp_path):
    monkeypatch.setattr("deployfix.intake.intent.classify_intent",
                        lambda text, config=None: _decision("deploy"))
    monkeypatch.setattr(web_app, "_load_cfg",
                        lambda: {"scaffold": {"workspace": str(tmp_path)}})
    monkeypatch.setattr(web_app, "SessionWorker",
                        lambda *a, **kw: pytest.fail("auto_deploy=False 不应起会话"))
    body = client.post("/api/ask", json={"text": "部署 flink", "auto_deploy": False}).json()
    assert body["scaffolded"]["key"] == "flink" and body["session_id"] is None


def test_ask_explicit_template_param_override(monkeypatch, tmp_path):
    monkeypatch.setattr("deployfix.intake.intent.classify_intent",
                        lambda text, config=None: _decision("deploy"))
    monkeypatch.setattr(web_app, "_load_cfg",
                        lambda: {"scaffold": {"workspace": str(tmp_path)}})
    monkeypatch.setattr(web_app, "SessionWorker", _FakeWorker)
    body = client.post("/api/ask", json={
        "text": "随便部署点东西", "template": "redis",
        "params": {"port": "6390"}, "auto_deploy": False}).json()
    assert body["scaffolded"]["key"] == "redis"
    compose = (tmp_path / "redis" / "docker-compose.yml").read_text(encoding="utf-8")
    assert "6390:6379" in compose


def test_ask_empty_text_400():
    assert client.post("/api/ask", json={"text": "   "}).status_code == 400


def test_ask_reuses_existing_generated_project(monkeypatch, tmp_path):
    """目录已存在且是 DeployFix 生成的工程 → 直接复用（与 CLI 的"复用"选项同语义）。"""
    from deployfix.intake.scaffold import generate_project, get_template

    monkeypatch.setattr("deployfix.intake.intent.classify_intent",
                        lambda text, config=None: _decision("deploy"))
    monkeypatch.setattr(web_app, "_load_cfg",
                        lambda: {"scaffold": {"workspace": str(tmp_path)}})
    monkeypatch.setattr(web_app, "SessionWorker", _FakeWorker)
    generate_project(get_template("flink"), None, tmp_path / "flink")
    (tmp_path / "flink" / "docker-compose.yml").write_text("# 用户改过\n", encoding="utf-8")

    body = client.post("/api/ask", json={"text": "部署 flink", "auto_deploy": False}).json()
    assert body["scaffolded"]["reused"] is True
    assert body["scaffolded"]["images"] == ["flink:1.20.5-scala_2.12"]
    assert (tmp_path / "flink" / "docker-compose.yml").read_text(
        encoding="utf-8") == "# 用户改过\n"      # 复用不覆盖


def test_ask_refuses_foreign_dir_without_force(monkeypatch, tmp_path):
    monkeypatch.setattr("deployfix.intake.intent.classify_intent",
                        lambda text, config=None: _decision("deploy"))
    monkeypatch.setattr(web_app, "_load_cfg",
                        lambda: {"scaffold": {"workspace": str(tmp_path)}})
    (tmp_path / "flink").mkdir()
    (tmp_path / "flink" / "keep.txt").write_text("x", encoding="utf-8")
    resp = client.post("/api/ask", json={"text": "部署 flink", "auto_deploy": False})
    assert resp.status_code == 409 and "force=true" in resp.json()["detail"]
    # force=true → 覆盖重建
    body = client.post("/api/ask", json={"text": "部署 flink", "auto_deploy": False,
                                         "force": True}).json()
    assert body["scaffolded"]["reused"] is False
    assert (tmp_path / "flink" / "docker-compose.yml").is_file()


def test_selfcheck_endpoint_system_only(monkeypatch):
    calls: dict = {}
    monkeypatch.setattr(web_app, "_load_cfg", dict)
    monkeypatch.setattr(web_app, "collect_env", EnvFingerprint)

    def fake_payload(env, app_cfg, profile=None, auto_fix=True):
        calls.update(profile=profile, auto_fix=auto_fix)
        return {"blocked": False, "summary": "✔ 1 通过", "checks": []}

    monkeypatch.setattr(web_app, "_selfcheck_payload", fake_payload)
    body = client.post("/api/selfcheck", json={}).json()
    assert body["summary"].startswith("✔") and calls["profile"] is None


def test_selfcheck_endpoint_with_project(monkeypatch, tmp_path):
    monkeypatch.setattr(web_app, "_load_cfg", dict)
    monkeypatch.setattr(web_app, "collect_env", EnvFingerprint)

    def fake_prepare(location):
        if "missing" in str(location):
            raise FileNotFoundError(f"{location} 不是有效目录")
        return ProjectProfile(root=tmp_path, deploy_method="compose", stack="node")

    monkeypatch.setattr(web_app, "prepare_project", fake_prepare)
    monkeypatch.setattr(web_app, "_selfcheck_payload",
                        lambda env, cfg, profile=None, auto_fix=True: {
                            "blocked": True, "summary": "✖ 1 阻断",
                            "manual": [{"title": "Docker", "detail": "不可达", "fix": "启动它"}],
                            "fixed": [], "checks": []})
    body = client.post("/api/selfcheck", json={"location": str(tmp_path)}).json()
    assert body["blocked"] is True
    assert body["project"]["deploy_method"] == "compose"
    assert body["manual"][0]["fix"] == "启动它"
    assert client.post("/api/selfcheck",
                       json={"location": "/nope/missing"}).status_code == 400


def test_bringup_session_blocked_by_selfcheck(monkeypatch, tmp_path):
    """部署会话：自检阻断 → 不进 Agent 循环，直接 BLOCKED 收尾（与 CLI 闸门一致）。

    v0.42.0 追加：**阻断也要在历史里留一条记录** —— 原先只有 Agent.run() 写会话行，
    于是"被自检挡住"在界面上弹一次、历史里啥都没有（用户实测：事后没法复盘）。
    """
    monkeypatch.setattr(web_app.cfg, "APP_DIR", tmp_path)
    monkeypatch.setattr(web_app, "prepare_project",
                        lambda loc, **kw: ProjectProfile(root=tmp_path,
                                                         deploy_method="compose"))
    monkeypatch.setattr(web_app, "collect_env", EnvFingerprint)
    monkeypatch.setattr(web_app, "_selfcheck_payload",
                        lambda *a, **kw: {"blocked": True, "summary": "✖ 1 阻断", "fixed": [],
                                          "manual": [{"title": "Docker 守护进程",
                                                      "detail": "不可达", "fix": "启动"}],
                                          "checks": []})
    monkeypatch.setattr(web_app, "Agent",
                        lambda *a, **kw: pytest.fail("阻断后不应进入 Agent 循环"))
    worker = SessionWorker(str(tmp_path), {}, "s-gate", mission="bringup")
    worker._run()
    assert worker.result["state"] == "BLOCKED"
    types = [item["type"] for item in worker.queue]
    assert "selfcheck_report" in types
    assert types[-1] == "session_done"

    from deployfix.core.session import SessionStore

    rec = SessionStore(tmp_path / "sessions.db").get("s-gate")
    assert rec is not None, "被自检阻断的会话没有落库 → 历史里查不到原因"
    assert rec["state"] == "BLOCKED"
    assert "阻断项" in (rec["summary"] or "") and "Docker 守护进程" in (rec["summary"] or "")


def test_index_has_chat_ui_markers():
    # v0.56.56 换锚（D66）：读**产品界面源**（Go 那份），不再读 Python 备份的页面。
    html = UI_GO.read_text(encoding="utf-8")
    for marker in ('id="thread"', 'id="composer"', 'id="sidebar"', "llm_delta",
                   "selfcheck_report", "approval_request", "EventSource",
                   "/api/selfcheck/start", "runningTools", "log_line",
                   "deleteSession", "gcSessions", "clearThread();",
                   # v0.11.3：三类会话 + 运行中切换守卫 + 高级模式
                   "guardRunning", "choiceDialog", "S.transient", "S.browse",
                   "renderAdvanced", "setForced", "临时会话",
                   # v0.11.4：模板库独立视图 + 入口白名单 + 版本守卫 + 回首页
                   'id="library"', "openLibrary", "renderLibrary", "libSearch",
                   "KNOWN_ENTRIES", "UI_VERSION", "onEntryClick"):
        assert marker in html, f"前端缺少 {marker}"
    # 模板弹窗已移除（改为独立页面）
    assert 'id="tplModal"' not in html


def test_ui_version_matches_package():
    """界面 UI_VERSION 必须与**产品版本**一致——否则页面会弹"服务端/页面版本不一致"告警。

    v0.11.5 打 tag 时漏改 UI_VERSION（停在 0.11.4），Web 上多了一条误导性告警横幅。

    v0.56.56 换锚（`DECISIONS` D66）：判据对象是 **Go 侧界面源**，比对的版本是
    `pyproject.toml`（Go 产物经 ldflags 从它取版本）；页面里的版本守卫
    （`index.html` 的 `S.meta.version !== UI_VERSION`）在真机上也走同一条。
    Python 备份那份页面（冻在 0.56.55）**不再参与**这条判据 —— 它的自洽由最后一行兜着。
    """
    import re

    from deployfix import __version__

    product = _product_version()
    html = UI_GO.read_text(encoding="utf-8")
    match = re.search(r'const UI_VERSION = "([^"]+)"', html)
    assert match, "index.html 缺少 UI_VERSION 常量"
    assert match.group(1) == product, (
        f"界面 UI_VERSION={match.group(1)} 与产品版本 {product}（pyproject.toml）不一致")
    # Python 备份自洽（冻结的那一份）：它自己的页面版本与自己的包版本、自己的 /api/meta 要对得上。
    py_html = (ROOT / "python-reference" / "src" / "deployfix" / "web" / "static" / "index.html").read_text(encoding="utf-8")
    py_match = re.search(r'const UI_VERSION = "([^"]+)"', py_html)
    assert py_match and py_match.group(1) == __version__, (
        f"Python 备份页面的 UI_VERSION={py_match and py_match.group(1)} 与包版本 {__version__} 不一致")
    assert client.get("/api/meta").json()["version"] == __version__


# ── v0.41.0：前端「部署前确认」接线守卫 ─────────────────────────────────────
def test_ui_confirm_flow_wired():
    """后端会先返回 needs_input，前端必须真的把确认卡渲染出来并带 confirm 重发。

    纯源码守卫（前端无构建、无 DOM 测试）：防止"后端问路径/端口，前端直接忽略"。
    """
    from pathlib import Path

    html = (Path(web_app.STATIC_DIR) / "index.html").read_text(encoding="utf-8")
    assert "confirmCard(" in html and "data.needs_input" in html
    assert "confirm: true" in html                      # 确认后重发才落盘
    assert "deploy_dir" in html and "开始部署" in html
    assert "data.degraded" in html                      # 降级横幅
    assert "path_problem" in html                       # 诚实路径原因要展示
    assert ".confirm {" in html                         # 样式在（不是裸 div）


def test_ui_confirm_flow_sends_both_answers():
    """确认卡里的两个输入框必须按后端字段名回传（deploy_dir/port）。"""
    from pathlib import Path

    html = (Path(web_app.STATIC_DIR) / "index.html").read_text(encoding="utf-8")
    assert "answers.deploy_dir" in html and "answers.port" in html


# ── v0.11.2：进度流 / 删除 / 回收 ───────────────────────────────────────────

def test_selfcheck_progress_stream(monkeypatch):
    """自检长操作（拉镜像/拉起 Docker）必须有进度事件，不能让用户以为卡死。"""
    monkeypatch.setattr(web_app, "_load_cfg", dict)
    monkeypatch.setattr(web_app, "collect_env", EnvFingerprint)

    def fake_payload(env, app_cfg, profile=None, auto_fix=True, progress=None):
        if progress:
            progress("正在拉取 flink:1.20.5-scala_2.12（走加速源）…")
        return {"blocked": False, "summary": "✔ 1 通过", "checks": [], "fixed": [],
                "manual": []}

    monkeypatch.setattr(web_app, "_selfcheck_payload", fake_payload)
    started = client.post("/api/selfcheck/start", json={}).json()
    job_id = started["job_id"]
    assert job_id

    job = web_app._JOBS[job_id]
    for _ in range(50):                     # 等后台线程完成
        if job.done:
            break
        time.sleep(0.05)
    frames = list(job.stream(None))
    types = [json.loads(f.split("data: ", 1)[1])["type"] for f in frames]
    assert "progress" in types and types[-1] == "job_done"
    progress_msg = json.loads(next(f for f in frames if '"progress"' in f).split("data: ", 1)[1])
    assert "正在拉取" in progress_msg["payload"]["message"]
    assert client.get("/api/selfcheck/nope/events").status_code == 404


def test_delete_session_removes_record_and_dir(monkeypatch, tmp_path):
    monkeypatch.setattr(web_app.cfg, "APP_DIR", tmp_path)
    from deployfix.core.session import SessionStore

    store = SessionStore(tmp_path / "sessions.db")
    store.create("s-del", tmp_path, "compose", payload={})
    (tmp_path / "sessions" / "s-del").mkdir(parents=True)
    resp = client.delete("/api/sessions/s-del")
    assert resp.status_code == 200
    assert "知识库" in resp.json()["note"]
    assert store.get("s-del") is None
    assert not (tmp_path / "sessions" / "s-del").exists()
    assert client.delete("/api/sessions/s-del").status_code == 404


def test_delete_running_session_conflicts(monkeypatch, tmp_path):
    monkeypatch.setattr(web_app.cfg, "APP_DIR", tmp_path)
    from deployfix.core.session import SessionStore

    SessionStore(tmp_path / "sessions.db").create("s-run", tmp_path, "compose", payload={})
    worker = SessionWorker(str(tmp_path), {}, "s-run")
    web_app._WORKERS["s-run"] = worker          # 未 start → done=False
    try:
        assert client.delete("/api/sessions/s-run").status_code == 409
    finally:
        web_app._WORKERS.pop("s-run", None)


def test_gc_endpoint(monkeypatch, tmp_path):
    monkeypatch.setattr(web_app.cfg, "APP_DIR", tmp_path)
    from deployfix import gc as gc_mod

    monkeypatch.setattr(gc_mod, "prune_sessions",
                        lambda store, sessions_dir, keep=20, max_age_days=14: ["s-old"])
    monkeypatch.setattr(gc_mod, "prune_orphan_dirs", lambda sessions_dir, known: ["s-orphan"])
    body = client.post("/api/sessions/gc", json={"keep": 5, "max_age_days": 3}).json()
    assert body == {"removed_sessions": ["s-old"], "removed_orphans": ["s-orphan"],
                    "kept": 5, "max_age_days": 3}


def test_sessions_list_includes_duration_and_running(monkeypatch, tmp_path):
    monkeypatch.setattr(web_app.cfg, "APP_DIR", tmp_path)
    from deployfix.core.session import SessionStore

    SessionStore(tmp_path / "sessions.db").create("s-dur", tmp_path, "compose", payload={})
    rows = client.get("/api/sessions").json()
    row = next(r for r in rows if r["id"] == "s-dur")
    assert row["duration"] == "0s" and row["running"] is False


# ── v0.56.52（用户问的「会话开头为什么说部署目录与项目目录不同」）──────────────
def _ask_confirmed(monkeypatch, tmp_path, *, location, deploy_dir):
    """跑一遍"已确认"的 /api/ask，返回回包的 warnings（不起真会话）。"""
    monkeypatch.setattr("deployfix.intake.intent.classify_intent",
                        lambda text, config=None: _decision("deploy", location))
    monkeypatch.setattr(web_app, "_load_cfg", dict)
    monkeypatch.setattr(web_app, "SessionWorker", _FakeWorker)
    client = TestClient(web_app.create_app())
    body = client.post("/api/ask", json={"text": "部署这个项目", "confirm": True,
                                        "deploy_dir": str(deploy_dir)}).json()
    return body


def test_ask_no_dir_mismatch_notice_for_url_source(monkeypatch, tmp_path):
    """**location 是 git URL 时不该说"项目目录不同"** —— URL 不是项目目录（它是"代码从哪来"），
    克隆目标本来就该是用户指定的部署目录。真机会话里这句写着「项目目录 https://…」，误导。"""
    deploy_dir = tmp_path / "deployed"
    body = _ask_confirmed(monkeypatch, tmp_path,
                          location="https://gitee.com/team/proj.git", deploy_dir=deploy_dir)
    assert body.get("session_id"), body
    assert not any("目录" in w and "不同" in w for w in body.get("warnings") or []), body["warnings"]


def test_ask_no_dir_mismatch_notice_for_same_path_spelling(monkeypatch, tmp_path):
    """同一个目录换个写法（结尾斜杠 / 多一层 `.`）不该被判成"不同"。"""
    root = tmp_path / "proj"
    root.mkdir()
    body = _ask_confirmed(monkeypatch, tmp_path, location=str(root),
                          deploy_dir=str(root) + "/./")
    assert body.get("session_id"), body
    assert not any("不同" in w for w in body.get("warnings") or []), body["warnings"]


def test_ask_keeps_notice_for_genuinely_different_dir(monkeypatch, tmp_path):
    """**真的**部署到别处 → 仍然要说清（这是用户知情权，不是噪音）。"""
    project = tmp_path / "proj"
    project.mkdir()
    other = tmp_path / "elsewhere"
    body = _ask_confirmed(monkeypatch, tmp_path, location=str(project), deploy_dir=other)
    assert body.get("session_id"), body
    assert any("不同" in w and "不移动原项目文件" in w for w in body.get("warnings") or []), \
        body["warnings"]


def test_same_path_folds_case_only_where_the_os_does():
    """`_same_path` 的语义：**按操作系统**的路径规则比（Windows 折大小写、POSIX 不折）。

    真机现场：`D:\\test` 与 `d:\\test\\` 被判成"两个目录"→ 用户明明部署在原目录却被告知不同。
    """
    import os

    assert web_app._same_path("/a/b", "/a/b/") is True
    assert web_app._same_path("/a/b", "/a/b/../b") is True
    assert web_app._same_path("/a/b", "/a/c") is False
    folded = os.path.normcase("A") == os.path.normcase("a")
    assert web_app._same_path(r"D:\test", r"d:\test") is folded
