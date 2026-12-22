"""stdio agent 回归（`docs/dev/client-roadmap.md` §2.3 的 agent 侧契约）。

原则：**不碰真实网络/LLM/Docker** ——
- `capabilities_provider` 用假函数（不起能力探测）；
- 会话用假 worker 工厂（`agent._worker_factory`）替换 `SessionWorker`；
- 自检/意图判定按需 monkeypatch；
- 全部 IO 用 `io.StringIO`，只调 `handle` 与事件泵，不跑 `run()`（除主循环用例）。
"""

from __future__ import annotations

import contextlib
import io
import json
import threading
import time
from typing import Any

import pytest

from deployfix.agent_stdio import StdioAgent, run_stdio_agent
from deployfix.protocol import (
    PROTOCOL_VERSION,
    ErrorCode,
    dumps,
    loads,
)

CAPS = {"protocol": PROTOCOL_VERSION, "forms": {"local": True, "compose": False},
        "engine": {"version": "0.12.0", "api": "v1"}}


class FakeWorker:
    """`SessionWorker` 的最小替身：只实现本模块用到的接口（线程/队列/审批桥/取消）。"""

    def __init__(self, session_id: str, location: str, mission: str,
                 auto_deploy: bool = False) -> None:
        self.session_id = session_id
        self.location = location
        self.mission = mission
        self.auto_deploy = auto_deploy
        self.queue: list[dict[str, Any]] = []
        self.done = False
        self.cancelled = False
        self.started = False
        self.resolved: list[tuple[str, bool]] = []
        self._seq = 0

    # ── SessionWorker 的公开面 ────────────────────────────────────────
    def start(self) -> None:
        self.started = True

    def cancel(self) -> bool:
        self.cancelled = True
        self.done = True
        self.push("session_cancelled", {})
        return True

    def resolve_approval(self, req_id: str, approved: bool) -> bool:
        if self.done and not self.resolved:
            return False
        self.resolved.append((req_id, approved))
        return True

    # ── 测试辅助 ─────────────────────────────────────────────────────
    def push(self, event_type: str, payload: dict | None = None) -> None:
        self._seq += 1
        self.queue.append({"type": event_type, "payload": payload or {}, "seq": self._seq})

    def finish(self, result: dict | None = None) -> None:
        self.result = result or {"state": "DONE", "summary": "ok"}
        self.push("session_done", self.result)
        self.done = True


class WorkerFactory:
    """可调用工厂：记录创建出的假 worker（供断言 location/mission 折算）。"""

    def __init__(self) -> None:
        self.workers: list[FakeWorker] = []

    def __call__(self, session_id: str, location: str, mission: str,
                 auto_deploy: bool = False) -> FakeWorker:
        worker = FakeWorker(session_id, location, mission, auto_deploy)
        self.workers.append(worker)
        return worker


def make_agent(out: io.StringIO | None = None, **kwargs: Any) -> StdioAgent:
    """建一个仅在内存里工作的 agent（假的 capabilities provider + 假 worker 工厂）。"""
    kwargs.setdefault("config", {})
    kwargs.setdefault("capabilities_provider", lambda: CAPS)
    kwargs.setdefault("stdin", io.StringIO(""))
    kwargs.setdefault("stdout", out if out is not None else io.StringIO())
    agent = StdioAgent(**kwargs)
    _LIVE_AGENTS.append(agent)               # 交给下面的 autouse 收尾（见那段注释）
    return agent


# ── 每条用例收尾：不留事件泵线程（v0.56.57 —— 这一条修的是**一条真红**）────────────
# 起因：`session.start` 会给每条会话起一条 relay 线程（daemon、50ms 轮询），而"起过会话"的
# 用例从不 `session.stop` ⇒ 线程一直活到 pytest 进程结束。它的下一次轮询正好落在**后面**的
# `tests/test_go_golden.py::…[agentstdio]`（那一域会把 `agent_stdio` 的 `time.sleep`/IO
# 换成假件、并把"每一次写"记进 `calls`）⇒ 金标里 `frame_oversize_twice_pins_the_limit`
# 的 `calls` 从 `[]` 涨成**四万多条**、金标当场红。
# ⚠ 它是**用例间污染**、不是金标坏了：`agentstdio` 单独跑是绿的（这一点在
# v0.56.56 收尾时用 `git stash` 回 HEAD 复现过：**未改动的 HEAD 上同样红**）。
# 修法 = 用**产品自己的 EOF 收尾**（`_shutdown_relays()`：停泵 + 取消未结束会话），
# 而不是让测试去 sleep 赌时序。
# 判据：`pytest tests/test_agent_stdio.py tests/test_go_golden.py` 全绿（改前必红）。
_LIVE_AGENTS: list[StdioAgent] = []


@pytest.fixture(autouse=True)
def _shutdown_agents_after_each_test():
    yield
    while _LIVE_AGENTS:
        agent = _LIVE_AGENTS.pop()
        # 收尾失败不该改变任何判据（它是一个清理动作，不是断言）。
        with contextlib.suppress(Exception):
            agent._shutdown_relays()


def frames(out: io.StringIO) -> list[dict]:
    return [loads(line) for line in out.getvalue().splitlines()]


def wait_for(predicate, timeout: float = 3.0) -> bool:
    """等条件成立（事件泵是后台线程；禁止用 sleep 赌时序）。"""
    deadline = time.time() + timeout
    while time.time() < deadline:
        if predicate():
            return True
        time.sleep(0.01)
    return predicate()


def start_session(agent: StdioAgent, factory: WorkerFactory, **params: Any) -> tuple[dict, FakeWorker]:
    agent._worker_factory = factory                     # 替换工厂（不碰真 SessionWorker）
    reply = agent.handle({"jsonrpc": "2.0", "id": 1, "method": "session.start",
                          "params": params})
    assert reply is not None and "result" in reply, reply
    session_id = reply["result"]["session_id"]
    worker = wait_worker(agent, session_id)
    return reply["result"], worker


def wait_worker(agent: StdioAgent, session_id: str) -> FakeWorker:
    assert wait_for(lambda: session_id in agent._sessions), "worker 未注册"
    return agent._sessions[session_id]                   # type: ignore[return-value]


# ── 握手 / 能力 / ping ──────────────────────────────────────────────────

def test_hello_returns_env_report_with_capabilities() -> None:
    agent = make_agent()
    reply = agent.handle({"jsonrpc": "2.0", "id": 1, "method": "hello",
                          "params": {"protocol": PROTOCOL_VERSION,
                                     "client": "deployfix-cli/0.13.0"}})
    assert reply is not None
    result = reply["result"]
    assert reply["id"] == 1
    assert result["protocol"] == PROTOCOL_VERSION
    assert result["agent"]["name"] == "agent"
    assert result["agent"]["version"] and isinstance(result["agent"]["pid"], int)
    assert result["capabilities"]["forms"] == CAPS["forms"]
    assert result["capabilities"]["client"] == "deployfix-cli/0.13.0"   # 客户端标识回显


def test_hello_rejects_future_protocol() -> None:
    agent = make_agent()
    reply = agent.handle({"jsonrpc": "2.0", "id": 9, "method": "hello",
                          "params": {"protocol": PROTOCOL_VERSION + 1}})
    assert reply is not None and reply["id"] == 9
    assert reply["error"]["code"] == ErrorCode.UNSUPPORTED_PROTOCOL
    assert reply["error"]["data"]["required"] == PROTOCOL_VERSION + 1
    assert reply["error"]["data"]["supported"] == PROTOCOL_VERSION


def test_capabilities_passthrough() -> None:
    calls = {"n": 0}

    def provider() -> dict:
        calls["n"] += 1
        return CAPS

    agent = make_agent(capabilities_provider=provider)
    first = agent.handle({"jsonrpc": "2.0", "id": 1, "method": "capabilities", "params": {}})
    second = agent.handle({"jsonrpc": "2.0", "id": 2, "method": "capabilities"})
    assert first is not None and second is not None
    assert first["result"] == CAPS and second["result"] == CAPS   # 透传，未加工
    assert calls["n"] == 2                                       # 每次调用都取（不缓存旧值）


def test_capabilities_provider_failure_degrades() -> None:
    def boom() -> dict:
        raise RuntimeError("探测炸了")

    agent = make_agent(capabilities_provider=boom)
    reply = agent.handle({"jsonrpc": "2.0", "id": 1, "method": "capabilities"})
    assert reply is not None
    caps = reply["result"]
    assert caps["forms"]["local"] is False        # 兜底：字段齐全但判为不可用
    assert "note" in caps and "RuntimeError" in caps["note"]


def test_ping() -> None:
    agent = make_agent()
    before = time.time()
    reply = agent.handle({"jsonrpc": "2.0", "id": 3, "method": "ping", "params": {}})
    assert reply is not None
    assert reply["result"]["pong"] is True
    assert before <= reply["result"]["ts"] <= time.time() + 1


# ── 错误路径 ────────────────────────────────────────────────────────────

def test_unknown_method() -> None:
    agent = make_agent()
    reply = agent.handle({"jsonrpc": "2.0", "id": 4, "method": "session.explode", "params": {}})
    assert reply is not None
    assert reply["error"]["code"] == ErrorCode.METHOD_NOT_FOUND
    assert "session.explode" in reply["error"]["message"]


def test_missing_params_and_bad_types() -> None:
    agent = make_agent()
    assert agent.handle({"jsonrpc": "2.0", "id": 1, "method": "session.stop",
                         "params": {}})["error"]["code"] == ErrorCode.INVALID_PARAMS
    assert agent.handle({"jsonrpc": "2.0", "id": 2, "method": "approval.resolve",
                         "params": {"session_id": "s1", "request_id": "a1"}}
                        )["error"]["code"] == ErrorCode.INVALID_PARAMS
    assert agent.handle({"jsonrpc": "2.0", "id": 3, "method": "session.start",
                         "params": {"location": "/tmp/x", "auto_deploy": "yes"}}
                        )["error"]["code"] == ErrorCode.INVALID_PARAMS
    assert agent.handle({"jsonrpc": "2.0", "id": 4, "method": "ping", "params": []},
                        )["error"]["code"] == ErrorCode.INVALID_PARAMS
    assert agent.handle({"jsonrpc": "2.0", "id": 5, "method": "session.list",
                         "params": {"limit": "many"}})["error"]["code"] == ErrorCode.INVALID_PARAMS


def test_invalid_request_missing_method() -> None:
    agent = make_agent()
    reply = agent.handle({"jsonrpc": "2.0", "id": 6})
    assert reply is not None and reply["error"]["code"] == ErrorCode.INVALID_REQUEST


def test_notification_has_no_reply() -> None:
    agent = make_agent()
    assert agent.handle({"jsonrpc": "2.0", "method": "ping", "params": {}}) is None
    assert agent.handle({"jsonrpc": "2.0", "method": "nope", "params": {}}) is None


def test_internal_error_never_escapes() -> None:
    agent = make_agent()
    agent._worker_factory = lambda *a, **k: (_ for _ in ()).throw(RuntimeError("工厂炸了"))
    reply = agent.handle({"jsonrpc": "2.0", "id": 7, "method": "session.start",
                          "params": {"location": "/tmp/proj"}})
    assert reply is not None
    assert reply["error"]["code"] == ErrorCode.INTERNAL
    assert "RuntimeError" in reply["error"]["message"]


# ── session.start / 事件泵 ──────────────────────────────────────────────

def test_session_start_returns_ids_and_streams_events() -> None:
    out = io.StringIO()
    agent = make_agent(out)
    factory = WorkerFactory()
    result, worker = start_session(agent, factory, location="/tmp/proj", mission="bringup")

    assert result["session_id"].startswith("s")
    assert result["location"] == "/tmp/proj"
    assert result["mission"] == "bringup"
    assert worker.started is True and worker.mission == "bringup"

    worker.push("project_ready", {"stack": "python"})
    worker.push("tool_call", {"tool": "shell", "cmd": "docker ps"})
    assert wait_for(lambda: len(frames(out)) >= 2), out.getvalue()

    events = frames(out)
    assert [f["method"] for f in events] == ["event", "event"]
    assert [f["params"]["seq"] for f in events] == [1, 2]          # seq 从 1 单调递增
    assert events[0]["params"]["session_id"] == result["session_id"]
    assert events[0]["params"]["type"] == "project_ready"
    assert events[1]["params"]["payload"]["tool"] == "shell"
    assert all("id" not in f for f in events)                       # 通知不带 id


def test_session_start_maps_auto_deploy_to_bringup() -> None:
    agent = make_agent()
    factory = WorkerFactory()
    deploy, worker = start_session(agent, factory, location="/tmp/p", auto_deploy=True)
    assert deploy["mission"] == "bringup" and worker.mission == "bringup"
    diagnose, worker2 = start_session(agent, factory, location="/tmp/p", auto_deploy=False)
    assert diagnose["mission"] == "" and worker2.mission == ""
    forced, worker3 = start_session(agent, factory, location="/tmp/p")
    assert forced["mission"] == "" and worker3.mission == ""       # 不部署时缺省为诊断


def test_session_start_uses_intent_classifier_for_text(monkeypatch: pytest.MonkeyPatch) -> None:
    called: dict[str, Any] = {}

    def fake_classify(text: str, app_cfg: dict) -> tuple[str, str | None]:
        called["text"] = text
        return "deploy", "https://github.com/a/b"

    monkeypatch.setattr("deployfix.agent_stdio._classify", fake_classify)
    agent = make_agent()
    factory = WorkerFactory()
    result, worker = start_session(agent, factory, text="帮我把这个项目部署起来", auto_deploy=True)
    assert called["text"] == "帮我把这个项目部署起来"
    assert result["intent"] == "deploy"
    assert result["location"] == "https://github.com/a/b"
    assert worker.location == "https://github.com/a/b" and worker.mission == "bringup"


def test_session_start_normalizes_url_location() -> None:
    agent = make_agent()
    factory = WorkerFactory()
    result, _worker = start_session(
        agent, factory, location="https://github.com/a/b 帮我部署一下")
    assert result["location"] == "https://github.com/a/b"


def test_session_start_requires_location() -> None:
    agent = make_agent()
    reply = agent.handle({"jsonrpc": "2.0", "id": 1, "method": "session.start",
                          "params": {"text": "嗯？"}})
    assert reply is not None
    assert reply["error"]["code"] == ErrorCode.INVALID_PARAMS
    assert "location" in reply["error"]["message"]


def test_session_start_rejects_scaffold_params() -> None:
    agent = make_agent()
    reply = agent.handle({"jsonrpc": "2.0", "id": 1, "method": "session.start",
                          "params": {"location": "/tmp/p", "template": "redis"}})
    assert reply is not None and reply["error"]["code"] == ErrorCode.INVALID_PARAMS


# ── 审批桥 ──────────────────────────────────────────────────────────────

def test_approval_request_event_and_resolve() -> None:
    out = io.StringIO()
    agent = make_agent(out)
    factory = WorkerFactory()
    result, worker = start_session(agent, factory, location="/tmp/proj")

    worker.push("approval_request", {"req_id": "a1", "tier": 2, "kind": "command",
                                     "description": "执行 docker compose up", "diff": ""})
    assert wait_for(lambda: frames(out)), out.getvalue()
    frame = frames(out)[0]
    assert frame["method"] == "approval.request"                    # stdio 用请求语义
    assert frame["params"]["session_id"] == result["session_id"]
    assert frame["params"]["request_id"] == "a1"
    assert frame["params"]["tier"] == 2 and "id" not in frame

    reply = agent.handle({"jsonrpc": "2.0", "id": 2, "method": "approval.resolve",
                          "params": {"session_id": result["session_id"],
                                     "request_id": "a1", "allow": True}})
    assert reply is not None and reply["result"] == {"resolved": True}
    assert worker.resolved == [("a1", True)]


def test_approval_request_accepts_worker_req_id_key() -> None:
    """worker 的审批 payload 用 `req_id`，协议字段叫 `request_id` —— 两边都要认。"""
    out = io.StringIO()
    agent = make_agent(out)
    factory = WorkerFactory()
    _result, worker = start_session(agent, factory, location="/tmp/proj")
    worker.push("approval_request", {"req_id": "req-42", "kind": "command"})
    assert wait_for(lambda: frames(out)), out.getvalue()
    frame = frames(out)[0]
    assert frame["method"] == "approval.request"
    assert frame["params"]["request_id"] == "req-42"


def test_approval_resolve_unknown_request_or_session() -> None:
    agent = make_agent()
    factory = WorkerFactory()
    result, worker = start_session(agent, factory, location="/tmp/proj")
    worker.done = True                                     # 桥已失效：解析应返回 false

    unknown = agent.handle({"jsonrpc": "2.0", "id": 1, "method": "approval.resolve",
                            "params": {"session_id": result["session_id"],
                                       "request_id": "nope", "allow": False}})
    assert unknown is not None and unknown["result"]["resolved"] is False
    missing = agent.handle({"jsonrpc": "2.0", "id": 2, "method": "approval.resolve",
                            "params": {"session_id": "sZZZ", "request_id": "a1",
                                       "allow": True}})
    assert missing is not None and missing["result"]["resolved"] is False


# ── session.stop / list / replay ────────────────────────────────────────

def test_session_stop_cancels_and_unregisters() -> None:
    out = io.StringIO()
    agent = make_agent(out)
    factory = WorkerFactory()
    result, worker = start_session(agent, factory, location="/tmp/proj")
    session_id = result["session_id"]

    reply = agent.handle({"jsonrpc": "2.0", "id": 2, "method": "session.stop",
                          "params": {"session_id": session_id}})
    assert reply is not None and reply["result"]["stopped"] is True
    assert worker.cancelled is True
    assert session_id not in agent._sessions

    again = agent.handle({"jsonrpc": "2.0", "id": 3, "method": "session.stop",
                          "params": {"session_id": session_id}})
    assert again is not None and again["result"]["stopped"] is False


def test_session_list_projects_store_rows(monkeypatch: pytest.MonkeyPatch) -> None:
    rows = [{"id": "s1", "state": "DONE", "project_root": "/tmp/p", "summary": "搞定",
             "created_at": "2026-09-09T22:00:00+00:00", "iteration": 3, "tokens": "{}"},
            {"id": "s2", "state": "ERROR", "project_root": "/tmp/q", "summary": None,
             "created_at": "2026-09-09T23:00:00+00:00"}]
    seen: list[int] = []

    class Store:
        def list(self, limit: int) -> list[dict]:
            seen.append(limit)
            return rows

    agent = make_agent()
    monkeypatch.setattr(agent, "_store", lambda: Store())
    reply = agent.handle({"jsonrpc": "2.0", "id": 1, "method": "session.list",
                          "params": {"limit": 5}})
    assert reply is not None
    assert reply["result"]["sessions"] == [
        {"id": "s1", "state": "DONE", "created_at": "2026-09-09T22:00:00+00:00",
         "summary": "搞定", "project_root": "/tmp/p"},
        {"id": "s2", "state": "ERROR", "created_at": "2026-09-09T23:00:00+00:00",
         "summary": None, "project_root": "/tmp/q"},
    ]
    assert reply["result"]["count"] == 2 and reply["result"]["limit"] == 5

    default = agent.handle({"jsonrpc": "2.0", "id": 2, "method": "session.list",
                            "params": {}})
    assert default is not None and seen == [5, 20]        # 缺省 limit=20


def test_session_list_clamps_and_validates_limit(monkeypatch: pytest.MonkeyPatch) -> None:
    seen: list[int] = []

    class Store:
        def list(self, limit: int) -> list[dict]:
            seen.append(limit)
            return []

    agent = make_agent()
    monkeypatch.setattr(agent, "_store", lambda: Store())
    assert agent.handle({"jsonrpc": "2.0", "id": 1, "method": "session.list",
                         "params": {"limit": 5000}})["result"]["limit"] == 200
    assert agent.handle({"jsonrpc": "2.0", "id": 2, "method": "session.list",
                         "params": {"limit": 0}})["result"]["limit"] == 1
    assert agent.handle({"jsonrpc": "2.0", "id": 3, "method": "session.list",
                         "params": {"limit": True}})["error"]["code"] == ErrorCode.INVALID_PARAMS
    assert seen == [200, 1]


def test_session_replay_returns_buffered_events() -> None:
    out = io.StringIO()
    agent = make_agent(out)
    factory = WorkerFactory()
    result, worker = start_session(agent, factory, location="/tmp/proj")
    worker.push("project_ready", {"stack": "python"})
    worker.push("log", {"line": "开始"})
    worker.push("tool_call", {"tool": "shell"})
    assert wait_for(lambda: len(frames(out)) >= 3), out.getvalue()

    all_events = agent.handle({"jsonrpc": "2.0", "id": 2, "method": "session.replay",
                               "params": {"session_id": result["session_id"]}})
    assert all_events is not None
    events = all_events["result"]["events"]
    assert [e["seq"] for e in events] == [1, 2, 3]
    assert events[-1]["type"] == "tool_call"

    tail = agent.handle({"jsonrpc": "2.0", "id": 3, "method": "session.replay",
                         "params": {"session_id": result["session_id"], "since_seq": 1}})
    assert tail is not None
    assert [e["seq"] for e in tail["result"]["events"]] == [2, 3]


def test_session_replay_without_buffer_returns_note() -> None:
    agent = make_agent()
    reply = agent.handle({"jsonrpc": "2.0", "id": 1, "method": "session.replay",
                          "params": {"session_id": "s404"}})
    assert reply is not None
    assert reply["result"]["events"] == []          # 不报错：缺缓冲是正常情况
    assert "note" in reply["result"]


# ── selfcheck ───────────────────────────────────────────────────────────

def test_selfcheck_reuses_web_payload(monkeypatch: pytest.MonkeyPatch) -> None:
    seen: dict[str, Any] = {}

    def fake_payload(location: str, fix: bool) -> dict:
        seen.update(location=location, fix=fix)
        return {"blocked": False, "summary": "✔ 3 通过", "checks": []}

    monkeypatch.setattr("deployfix.agent_stdio._selfcheck_payload", fake_payload)
    agent = make_agent()
    reply = agent.handle({"jsonrpc": "2.0", "id": 1, "method": "selfcheck",
                          "params": {"location": "/tmp/proj", "fix": False}})
    assert reply is not None and reply["result"]["blocked"] is False
    assert seen == {"location": "/tmp/proj", "fix": False}
    assert agent.handle({"jsonrpc": "2.0", "id": 2, "method": "selfcheck",
                         "params": {"fix": "auto"}})["error"]["code"] == ErrorCode.INVALID_PARAMS


# ── 帧完整性与并发 ──────────────────────────────────────────────────────

def test_every_event_frame_is_single_line_json() -> None:
    out = io.StringIO()
    agent = make_agent(out)
    factory = WorkerFactory()
    _result, worker = start_session(agent, factory, location="/tmp/proj")
    worker.push("log", {"line": "多行输出：\n第一行\n第二行 ✅"})
    worker.push("log", {"line": "带引号 \" 和反斜杠 \\ 与 emoji 🚀"})
    assert wait_for(lambda: len(frames(out)) >= 2), out.getvalue()

    raw = out.getvalue()
    lines = raw.splitlines()
    assert len(lines) == 2                              # 内嵌换行被转义 → 一帧一行
    for line in lines:
        assert "\n" not in line and line.startswith("{") and line.endswith("}")
        json.loads(line)                                # 每行都是完整 JSON


def test_concurrent_writes_do_not_interleave() -> None:
    out = io.StringIO()
    agent = make_agent(out)
    total, threads_n = 100, 4
    barrier = threading.Barrier(threads_n)

    def writer(worker_index: int) -> None:
        barrier.wait()
        for i in range(total // threads_n):
            agent._write({"jsonrpc": "2.0", "method": "event",
                          "params": {"session_id": f"w{worker_index}", "seq": i,
                                     "type": "log", "payload": {"line": "中" * 200}}})

    threads = [threading.Thread(target=writer, args=(n,)) for n in range(threads_n)]
    for thread in threads:
        thread.start()
    for thread in threads:
        thread.join()

    lines = out.getvalue().splitlines()
    assert len(lines) == total                          # 一行一帧，无交错/无丢失
    parsed = [loads(line) for line in lines]
    assert all(p["params"]["payload"]["line"] == "中" * 200 for p in parsed)


# ── 主循环 ──────────────────────────────────────────────────────────────

def test_run_processes_frames_and_returns_zero() -> None:
    out = io.StringIO()
    stdin = io.StringIO("".join([
        dumps({"jsonrpc": "2.0", "id": 1, "method": "hello",
               "params": {"protocol": PROTOCOL_VERSION}}),
        "\n",                                            # 空行：合法填充
        "{坏帧\n",                                       # 非法 JSON → PARSE 错误，不中断
        dumps({"jsonrpc": "2.0", "id": 2, "method": "ping"}),
    ]))
    agent = make_agent(out, stdin=stdin)
    assert agent.run() == 0
    replies = frames(out)
    assert [r.get("id") for r in replies] == [1, None, 2]
    assert replies[0]["result"]["protocol"] == PROTOCOL_VERSION
    assert replies[1]["error"]["code"] == ErrorCode.PARSE
    assert replies[2]["result"]["pong"] is True


def test_run_with_eof_only() -> None:
    out = io.StringIO()
    assert run_stdio_agent(config={}, stdin=io.StringIO(""), stdout=out) == 0
    assert out.getvalue() == ""


def test_run_stdio_agent_reconfigures_utf8() -> None:
    """中文 Windows 默认 cp936：入口必须把标准流切到 UTF-8，否则中文帧乱码/报错。"""
    reconfigured: list[dict[str, str]] = []

    class Pipe(io.StringIO):
        def reconfigure(self, **kwargs: str) -> None:
            reconfigured.append(kwargs)

    out = Pipe()
    assert run_stdio_agent(config={}, stdin=Pipe(""), stdout=out) == 0
    assert reconfigured == [{"encoding": "utf-8", "newline": "\n"}] * 2
