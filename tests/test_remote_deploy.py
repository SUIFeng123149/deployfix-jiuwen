"""远程一键部署单测（v0.20.0 / P2）：编排线（开通道 → 跑会话 → 事件流 → 审批 → 重连补发）。

两类证据：

1. **真协议 + 假执行**：拉一个**真实 stdio agent 子进程**，用桩 worker 产出脚本化事件 ——
   验的是"编排线与真实协议帧"配合无误（`test_deploy_against_real_agent`）；
2. **假通道**：验编排的**分支**（通道 EOF、重连、缓冲失效、审批拒绝、终态读取），
   这些用真 socket 很难稳定复现。
"""

from __future__ import annotations

import json
import subprocess
import sys
import time
from pathlib import Path

import pytest

from deployfix import remote_deploy as rd
from deployfix.connections import RemoteEntry
from deployfix.remote import AgentChannel, RemoteTarget

FIXTURE_PROJECT = Path("tests/fixtures/projects/compose-basic").resolve()


# ── 假通道：按脚本喂事件 / 模拟掉线 ────────────────────────────────────────

class ScriptedChannel:
    """假通道：`read_event` 按脚本吐事件，脚本耗尽后返回 None（= EOF）。"""

    def __init__(self, events: list[dict], *, replay: list[dict] | None = None,
                 replay_note: str = "", session_state: str = "",
                 fail_open: bool = False, list_rows: list[dict] | None = None) -> None:
        self._events = list(events)
        self._replay = list(replay or [])
        self._replay_note = replay_note
        self._session_state = session_state
        self._fail_open = fail_open
        self._list_rows = list_rows or []
        self.calls: list[tuple[str, dict]] = []
        self.approvals: list[tuple[dict, bool]] = []
        self.closed = False
        self.on_approval = None

    def call(self, method: str, params: dict | None = None) -> dict:
        params = params or {}
        self.calls.append((method, params))
        if method == "session.start":
            return {"session_id": "s1", "location": params.get("location"), "mission": "bringup"}
        if method == "session.replay":
            if self._replay_note:
                return {"events": [], "since_seq": params.get("since_seq", 0),
                        "note": self._replay_note}
            since = int(params.get("since_seq") or 0)
            return {"events": [e for e in self._replay if int(e.get("seq") or 0) > since],
                    "since_seq": since, "buffered": len(self._replay)}
        if method == "session.list":
            rows = self._list_rows or ([{"id": "s1", "state": self._session_state,
                                         "summary": "部署完成"}] if self._session_state else [])
            return {"sessions": rows, "count": len(rows)}
        return {}

    def read_event(self) -> dict | None:
        return self._events.pop(0) if self._events else None

    def respond_approval(self, params: dict, *, allow: bool) -> None:
        self.approvals.append((params, allow))

    def close(self) -> int:
        self.closed = True
        return 0


def _entry(name: str = "prod-web") -> RemoteEntry:
    return RemoteEntry(name=name, host="prod-web.example.com", user="deploy", port=2222)


def _ev(seq: int, kind: str, **payload) -> dict:
    return {"session_id": "s1", "seq": seq, "type": kind, "payload": payload}


def _approval(tier: int = 2, *, request_id: str = "r1", command: str = "docker compose up -d",
              danger: bool = False) -> dict:
    """审批事件：与 `AgentChannel.read_event()` **原样返回的形状**一致（`approval: True` + 帧顶层字段）。

    实测教训（v0.20.0）：通道不再自动应答审批，而是把它原样交给流式循环；
    所以测试也必须喂这个形状，否则测的是一种现实中不存在的帧。
    """
    return {"session_id": "s1", "approval": True, "tier": tier, "danger": danger,
            "detail": command, "payload": {"request_id": request_id, "tier": tier,
                                           "danger": danger, "command": command}}


# ── 正常路径 ───────────────────────────────────────────────────────────────

def test_deploy_streams_events_and_reads_terminal_state():
    channel = ScriptedChannel([_ev(1, "project_ready", stack="compose"),
                               _ev(2, "tool_call", tool="docker compose up"),
                               _ev(3, "session_done", state="DONE")],
                              session_state="DONE")
    seen: list[dict] = []
    result = rd.deploy(_entry(), "/srv/app", open_channel=lambda _t: channel,
                       on_event=seen.append, say=lambda _m: None)

    assert result.ok is True
    assert result.session_id == "s1" and result.state == "DONE"
    assert result.summary == "部署完成"
    assert [e["seq"] for e in result.events] == [1, 2, 3]
    assert [e["type"] for e in seen] == ["project_ready", "tool_call", "session_done"]
    assert result.end_reason == "channel_eof" and channel.closed is True
    assert result.last_seq == 3 and result.elapsed_s >= 0
    assert "✓ prod-web" in result.summary_line()


def test_deploy_sends_location_and_mission():
    channel = ScriptedChannel([], session_state="DONE")
    rd.deploy(_entry(), "/srv/app", mission="bringup", auto_deploy=True,
              open_channel=lambda _t: channel, say=lambda _m: None)
    method, params = channel.calls[0]
    assert method == "session.start"
    assert params == {"location": "/srv/app", "mission": "bringup", "auto_deploy": True}


def test_deploy_blocked_state_is_not_ok():
    channel = ScriptedChannel([_ev(1, "session_done", state="BLOCKED")], session_state="BLOCKED")
    result = rd.deploy(_entry(), "/srv/app", open_channel=lambda _t: channel, say=lambda _m: None)
    assert result.ok is False and result.state == "BLOCKED"
    assert result.end_reason == "channel_eof"


def test_deploy_reports_unopenable_channel():
    def opener(_target):
        raise OSError("ssh: connect to host prod-web port 2222: Connection refused")

    said: list[str] = []
    result = rd.deploy(_entry(), "/srv/app", open_channel=opener, say=said.append)
    assert result.end_reason == "error" and "打不开远端通道" in result.error
    assert any("打开通道失败" in line for line in said)


def test_deploy_reports_session_start_failure():
    class Boom(ScriptedChannel):
        def call(self, method, params=None):
            if method == "session.start":
                from deployfix.remote import RemoteError

                raise RemoteError("session.start 失败：需要 location")
            return super().call(method, params)

    result = rd.deploy(_entry(), "", open_channel=lambda _t: Boom([]), say=lambda _m: None)
    assert result.end_reason == "error" and "session.start 失败" in result.error


def test_deploy_event_callback_exception_does_not_break_run():
    """回调（渲染）崩了不能中断部署 —— UI 出问题不该毁掉正在跑的任务。"""
    channel = ScriptedChannel([_ev(1, "log", text="x")], session_state="DONE")

    def boom(_event):
        raise RuntimeError("渲染炸了")

    result = rd.deploy(_entry(), "/srv/app", open_channel=lambda _t: channel,
                       on_event=boom, say=lambda _m: None)
    assert result.ok is True and result.state == "DONE"


# ── 审批：本地策略说了算 ───────────────────────────────────────────────────

def test_approval_denied_by_default_policy():
    """默认策略：**什么都不自动放行**（远端执行更保守）；请求仍要回传"拒绝"。"""
    channel = ScriptedChannel([_approval(tier=2)], session_state="DONE")
    said: list[str] = []
    result = rd.deploy(_entry(), "/srv/app", open_channel=lambda _t: channel, say=said.append)

    assert result.approvals == [{"request_id": "r1", "tier": 2, "allow": False,
                                 "command": "docker compose up -d"}]
    assert channel.approvals == [({"session_id": "s1", "request_id": "r1"}, False)]
    assert any("拒绝" in line for line in said)


def test_approval_t0_auto_allowed_only_when_opted_in():
    events = lambda: [_approval(tier=0, command="ls -la")]      # noqa: E731
    strict = rd.deploy(_entry(), "/srv/app", open_channel=lambda _t: ScriptedChannel(events()),
                       say=lambda _m: None)
    assert strict.approvals[0]["allow"] is False

    relaxed = rd.deploy(_entry(), "/srv/app",
                        open_channel=lambda _t: ScriptedChannel(events()),
                        auto_allow_tier0=True, say=lambda _m: None)
    assert relaxed.approvals[0]["allow"] is True


def test_approval_t3_never_auto_allowed_even_with_tier0_optin():
    channel = ScriptedChannel([_approval(tier=3, request_id="r9", danger=True,
                                         command="rm -rf /srv/data")], session_state="DONE")
    result = rd.deploy(_entry(), "/srv/app", open_channel=lambda _t: channel,
                       auto_allow_tier0=True, say=lambda _m: None)
    assert result.approvals[0]["allow"] is False, "T3/danger 永不自动放行"


def test_approval_uses_injected_decider():
    channel = ScriptedChannel([_approval(tier=3, command="rm -rf /srv/data")], session_state="DONE")
    asked: list[dict] = []
    result = rd.deploy(_entry(), "/srv/app", open_channel=lambda _t: channel,
                       decide=lambda params: asked.append(params) or True, say=lambda _m: None)
    assert asked and asked[0]["tier"] == 3
    assert result.approvals[0]["allow"] is True, "用户明确同意就该放行"
    assert channel.approvals[0][1] is True


def test_approval_policy_is_attached_to_channel():
    channel = ScriptedChannel([], session_state="DONE")
    rd.deploy(_entry(), "/srv/app", open_channel=lambda _t: channel, say=lambda _m: None)
    assert callable(channel.on_approval), "通道的审批必须接到本地策略上"


# ── 断线重连 + 补发 ───────────────────────────────────────────────────────

def test_deploy_reconnects_and_replays_without_duplicates():
    first = ScriptedChannel([_ev(1, "project_ready"), _ev(2, "tool_call")], session_state="")
    second = ScriptedChannel([_ev(5, "session_done", state="DONE")], session_state="DONE",
                             replay=[_ev(1, "project_ready"), _ev(2, "tool_call"),
                                     _ev(3, "log", text="中间丢了"), _ev(4, "log", text="也丢了")])
    channels = [first, second]
    said: list[str] = []
    result = rd.deploy(_entry(), "/srv/app", open_channel=lambda _t: channels.pop(0),
                       say=said.append)

    assert result.reconnects == 1
    assert result.replayed_events == 2, "补发只算**新增**的（1/2 已收到，不重复计入）"
    assert [e["seq"] for e in result.events] == [1, 2, 3, 4, 5], "按 seq 去重保序"
    assert result.state == "DONE" and result.ok is True
    assert any("重连第 1 次" in line for line in said)
    assert any("已补发 2 条事件" in line for line in said)


def test_deploy_marks_not_replayable_when_buffer_gone():
    """远端 agent 重启过 → 缓冲没了：**如实上报**（历史要退回 transcript 回放）。"""
    first = ScriptedChannel([_ev(1, "project_ready")], session_state="")
    second = ScriptedChannel([_ev(9, "session_done", state="DONE")], session_state="DONE",
                             replay_note="本进程无该会话的事件缓冲（agent 重启或会话由其它进程创建）")
    channels = [first, second]
    said: list[str] = []
    result = rd.deploy(_entry(), "/srv/app", open_channel=lambda _t: channels.pop(0),
                       say=said.append)

    assert result.replayable is False and result.replayed_events == 0
    assert any("缓冲已失效" in line for line in said)
    assert result.ok is True, "补不上历史不等于部署失败"


def test_deploy_gives_up_after_max_reconnects():
    drops = [ScriptedChannel([_ev(1, "project_ready")], session_state="") for _ in range(5)]
    said: list[str] = []
    result = rd.deploy(_entry(), "/srv/app", open_channel=lambda _t: drops.pop(0),
                       max_reconnects=2, say=said.append)

    assert result.reconnects == 2
    assert result.end_reason == "reconnect_failed"
    assert "重连已达上限" in result.error
    assert result.ok is False


def test_deploy_reconnect_open_failure_is_reported():
    first = ScriptedChannel([_ev(1, "project_ready")], session_state="")

    def opener(_target):
        if opener.calls:
            raise OSError("ssh 断了")
        opener.calls.append(1)
        return first

    opener.calls = []                                            # type: ignore[attr-defined]
    result = rd.deploy(_entry(), "/srv/app", open_channel=opener, say=lambda _m: None)
    assert result.end_reason == "reconnect_failed"
    assert "重连失败" in result.error


# ── 结果形状 ───────────────────────────────────────────────────────────────

def test_result_to_dict_shape():
    channel = ScriptedChannel([_ev(1, "session_done", state="DONE")], session_state="DONE")
    payload = rd.deploy(_entry(), "/srv/app", open_channel=lambda _t: channel,
                        say=lambda _m: None).to_dict()
    assert payload["name"] == "prod-web" and payload["ok"] is True
    assert payload["event_count"] == 1 and payload["last_seq"] == 1
    assert json.dumps(payload, ensure_ascii=False), "结果必须可序列化（要落库/上报）"


def test_result_ok_requires_done_state():
    assert rd.RemoteDeployResult(name="x", state="ERROR").ok is False
    assert rd.RemoteDeployResult(name="x", state="DONE").ok is True


def test_empty_result_summary_line_is_readable():
    line = rd.RemoteDeployResult(name="box", session_id="s9", state="").summary_line()
    assert line.startswith("✗") and "未知" in line


# ── bootstrap 决策（注入 probe/bootstrap 太重，这里只验"被阻断就停"） ─────────

def test_bootstrap_blocked_stops_before_opening_channel(monkeypatch):
    monkeypatch.setattr(rd, "_maybe_bootstrap",
                        lambda *_a, **_k: {"action": "blocked", "reason": "远端没有 Python",
                                           "blocked": True})
    opened: list[int] = []
    result = rd.deploy(_entry(), "/srv/app", bootstrap=True, bundle="/tmp/bundle.zip",
                       open_channel=lambda _t: opened.append(1) or ScriptedChannel([]),
                       say=lambda _m: None)
    assert result.end_reason == "bootstrap_blocked"
    assert "远端没有 Python" in result.error
    assert opened == [], "引导被阻断就不该再去开通道"


def test_bootstrap_failure_does_not_crash(monkeypatch):
    """引导过程异常 → 记 skipped 并继续（会话能不能跑由通道说了算）。"""
    def boom(*_a, **_k):
        raise OSError("ssh 不通")

    from deployfix import remote as remote_mod

    monkeypatch.setattr(remote_mod, "probe", boom)
    channel = ScriptedChannel([_ev(1, "session_done", state="DONE")], session_state="DONE")
    result = rd.deploy(_entry(), "/srv/app", bootstrap=True, bundle="/tmp/bundle.zip",
                       open_channel=lambda _t: channel, say=lambda _m: None)
    assert result.bootstrap["action"] == "skipped"
    assert result.ok is True


# ── 真协议：对着真实 stdio agent 子进程跑（SSH 只是那根线） ─────────────────
# 教训（v0.20.0 实测）：**不要**用"桩 worker + 等审批 + 期待 EOF"做端到端 —— 桩的
# `queue` 是只追加的（事件泵按 `seq > last_seq` 取用），桩若没正确收尾，泵就会一直重发，
# 测试与子进程一起挂住（实测把一次全量跑挂到 26 分钟）。所以这里：
#   ①真协议帧那层**有上限地**跑（读到 N 条事件或到点就收），不依赖 EOF；
#   ②编排线的分支（审批/重连/终态/上限）用假通道覆盖（见上）。
# 另注：真 `SessionWorker` 在没有 LLM key 时会"失败 → 警告 → 重试"，一条会话可能跑很久，
# 所以这里也不等它自然结束。

_AGENT_CODE = ("from deployfix.agent_stdio import run_stdio_agent; "
               "raise SystemExit(run_stdio_agent())")


def _spawn_real_agent(_target: RemoteTarget):
    return subprocess.Popen([sys.executable, "-c", _AGENT_CODE],
                            stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                            stderr=subprocess.DEVNULL, text=True, encoding="utf-8", bufsize=1)


def test_real_agent_streams_events_with_monotonic_seq():
    """真 agent + 真 worker：握手 → 开会话 → 事件流（`seq` 递增不重复）→ 停止 → 关闭。

    这条证明"编排线依赖的那层协议行为"在真进程上成立（`read_event` 返回事件、审批原样返回、
    `session.stop` 能收尾）。编排线自己的分支由假通道覆盖。
    """
    channel = AgentChannel.open(RemoteTarget.parse("bench"), spawn=_spawn_real_agent, timeout=30)
    try:
        assert channel.capabilities.get("protocol") == 1
        started = channel.call("session.start", {"location": str(FIXTURE_PROJECT)})
        session_id = started.get("session_id")
        assert session_id, "真 agent 应返回会话 id"

        seqs: list[int] = []
        kinds: list[str] = []
        deadline = time.monotonic() + 40
        while len(seqs) < 6 and time.monotonic() < deadline:
            event = channel.read_event()
            if event is None:
                break
            kinds.append(str(event.get("type")))
            if isinstance(event.get("seq"), int):
                seqs.append(int(event["seq"]))
            if event.get("approval"):
                channel.respond_approval({"session_id": event.get("session_id"),
                                          "request_id": event.get("request_id")}, allow=False)

        assert "project_ready" in kinds, f"应收到真协议事件：{kinds}"
        assert seqs == sorted(seqs), f"seq 必须递增：{seqs}"
        assert len(set(seqs)) == len(seqs), f"seq 不许重复：{seqs}"

        stopped = channel.call("session.stop", {"session_id": session_id})
        assert "stopped" in stopped or "note" in stopped, f"停止语义要可预期：{stopped}"
    finally:
        channel.close()


def test_unknown_terminal_trailing_events_do_not_block_pump():
    """终态事件之后**还能继续收尾帧**（不因为看到 session_done 就提前退出）。"""
    channel = ScriptedChannel([_ev(1, "session_done", state="DONE"), _ev(2, "log", text="收尾日志")],
                              session_state="DONE")
    result = rd.deploy(_entry(), "/srv/app", open_channel=lambda _t: channel, say=lambda _m: None)
    assert [e["seq"] for e in result.events] == [1, 2], "终态后的尾帧不能丢"


def test_max_events_guard_stops_runaway_stream():
    """远端循环输出（同一事件刷屏）时必须**主动停下**并说明原因，而不是把内存/终端刷爆。"""
    events = [_ev(index, "log", text="刷屏") for index in range(1, 51)]
    result = rd.deploy(_entry(), "/srv/app", open_channel=lambda _t: ScriptedChannel(events),
                       max_events=10, say=lambda _m: None)
    assert result.end_reason == "event_limit"
    assert len(result.events) == 10 and "超过上限" in result.error


def test_read_timeout_stops_idle_stream(monkeypatch):
    """`--idle-timeout`：远端长时间**不吐事件**时按超时收尾（不是无限等）。

    注意"空闲"的定义：**心跳也是事件**（会让计时器复位）——所以这里喂的必须是
    真空白（`read_event` 一直忙等/阻塞但什么都不给）。
    实现上要**替换 `remote_deploy` 模块里的 `time` 引用**（不是 `time.monotonic`）：
    模块里是 `import time` 后 `time.monotonic()`，直接打 `time.monotonic` 是打不中的
    —— 第一版就这么写的，超时永远不触发，测试自己挂死（实测把全量跑挂到 25 分钟）。
    """
    now = {"t": 1000.0}

    class FakeTime:
        @staticmethod
        def monotonic() -> float:
            return now["t"]

    monkeypatch.setattr(rd, "time", FakeTime)

    class Idle(ScriptedChannel):
        def read_event(self):                                    # 永远没事件，也没有 EOF
            now["t"] += 1.0                                      # 每次调用推进 1 秒（假时钟）
            return {"session_id": "s1", "seq": 0, "type": "_hb", "payload": {}}

    result = rd.deploy(_entry(), "/srv/app", open_channel=lambda _t: Idle([]),
                       read_timeout_s=0.5, say=lambda _m: None)
    assert result.end_reason == "idle_timeout", f"应报空闲超时：{result.end_reason}"
    assert "没有新事件" in result.error
    assert result.elapsed_s < 5, "读超时必须及时收尾"


def test_heartbeat_events_reset_the_idle_timer():
    """心跳（`_hb`）算"有事件" → 不该被判超时（远端确实在活着）。"""
    now = {"t": 0.0}

    class FakeTime:
        @staticmethod
        def monotonic() -> float:
            return now["t"]

    with pytest.MonkeyPatch.context() as mp:
        mp.setattr(rd, "time", FakeTime)
        beats = [{"session_id": "s1", "seq": index, "type": "_hb", "payload": {}}
                 for index in range(1, 6)]

        class Beating(ScriptedChannel):
            def read_event(self):
                now["t"] += 0.2
                return self._events.pop(0) if self._events else None

        channel = Beating(beats)
        channel._session_state = "DONE"            # 心跳跑完后会话正常结束（否则会走重连分支）
        result = rd.deploy(_entry(), "/srv/app", open_channel=lambda _t: channel,
                           read_timeout_s=0.5, say=lambda _m: None)
        assert result.end_reason == "channel_eof", f"心跳不该被判超时：{result.end_reason}"
        assert result.state == "DONE"
        assert len(result.events) == 5, "心跳帧也要记账（它们同样是协议事件）"
