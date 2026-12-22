"""预算/里程碑护栏回归（v0.47.0，方案 1+2+3）。

背景（真机证据，两次验收会话）：
- 第 2 次：模型在**稳步取证**（拿到 500 body → 日志 → 查已知模式），却被判
  「连续 10 轮探索未推进」强制转人工 —— 只读取证不计"推进"，稳扎稳打反被误伤；
- 第 3 次：**已定位根因、正要 submit_plan** 时撞上 30 轮上限结束，修复从未落地，
  而 key 已经花了；用户只能 resume，而 resume 是**新会话**（只带一句结论）→ 已花的上下文钱又花一遍。

本版三层修法：
1. 主闸门是 token 预算（贴近真实花费），到阈值发 budget_checkpoint 并可询问；
2. 已定位根因 → 收口段：探索护栏失效（只读取证不再算空转），停滞护栏阈值翻倍但**不失效**；
3. 轮次到点 → **同会话续期**（现场/证据/审批记忆全保留），续期用尽才结束。
"""

from __future__ import annotations

import itertools
import json
import shutil
from pathlib import Path

from deployfix.core.agent import Agent
from deployfix.core.events import EventBus
from deployfix.core.session import SessionStore
from deployfix.core.state_machine import State
from deployfix.env.fingerprint import collect_env
from deployfix.intake.discover import prepare_project
from deployfix.llm.gateway import LLMResult, ToolCall
from deployfix.tools import ToolContext, ToolResult, build_default_registry
from deployfix.tools.ctx import RunIO
from deployfix.tools.registry import ToolSpec

FIX_PROJECT = Path(__file__).parent / "fixtures" / "projects" / "compose-basic"


class FakeGateway:
    def __init__(self, script: list[LLMResult]) -> None:
        self.script = list(script)
        self.calls: list[list[dict]] = []

    def chat(self, messages, tools=None, temperature=0.2) -> LLMResult:
        self.calls.append(list(messages))
        if not self.script:
            raise AssertionError("FakeGateway 脚本耗尽")
        return self.script.pop(0)


def _tc(name: str, args: dict, idx: int = 0) -> ToolCall:
    return ToolCall(id=f"call_{idx}", name=name, arguments=json.dumps(args),
                    parsed_arguments=args)


def _make_ctx(tmp_path: Path, **agent_cfg) -> ToolContext:
    from deployfix.sandbox.snapshot import SnapshotManager

    project_dir = tmp_path / "project"
    shutil.copytree(FIX_PROJECT, project_dir)
    profile = prepare_project(str(project_dir))
    session_dir = tmp_path / "session"
    session_dir.mkdir()
    base = {"max_iterations": 8, "verdict_on_escalate": False, "stall_stop_rounds": 99,
            "explore_stop_rounds": 99}
    base.update(agent_cfg)
    return ToolContext(
        project=profile, env=collect_env(), session_dir=session_dir,
        config={"approval": {"tier0": "auto", "tier1": "confirm-once",
                             "tier2": "confirm-always", "tier3": "danger"},
                "agent": base, "command_timeout_s": 30,
                "kb": {"path": str(tmp_path / "kb"), "index_on_harvest": False}},
        events=EventBus(), snapshot=SnapshotManager(session_dir, profile.root),
        io=RunIO(session_dir), request_approval=lambda req: True,
    )


def _registry(progress_outputs: bool = True):
    reg = build_default_registry()
    counter = itertools.count(1)
    reg.get("verify_probe").handler = lambda a, c: ToolResult(
        ok=True, output=f"验证输出 #{next(counter)}" if progress_outputs else "固定输出")
    return reg


def _budget_events(events: EventBus) -> dict[str, list[dict]]:
    seen: dict[str, list[dict]] = {"budget_checkpoint": [], "budget_extended": [], "milestone": []}
    events.subscribe(lambda e: seen[e.type].append(e.payload) if e.type in seen else None)
    return seen


# ── 方案 3：同会话续期 ───────────────────────────────────────────────────
def test_round_limit_extends_same_session(tmp_path):
    ctx = _make_ctx(tmp_path, max_iterations=4, continuation_rounds=6, max_continuations=2)
    asked: list[dict] = []
    ctx.request_budget = lambda info: (asked.append(info) or "continue")
    reg = _registry()
    script = [LLMResult(tool_calls=[_tc("verify_probe", {})]) for _ in range(8)]
    script += [LLMResult(content="结论：已修好"), LLMResult(content="结论：已修好（收尾）")]
    events = EventBus()
    seen = _budget_events(events)
    agent = Agent(FakeGateway(script), reg, ctx, SessionStore(tmp_path / "s.db"), events)
    agent.run()

    assert seen["budget_extended"], "到轮次上限必须续期而不是结束"
    assert seen["budget_extended"][0]["extra_rounds"] == 6
    assert any(i.get("reason") == "rounds_limit" for i in asked), "续期前应先发预算检查点"
    assert agent.max_iterations == 10          # 4 → +6
    assert agent._continuations_used == 1


def test_continuation_stops_at_max_continuations(tmp_path):
    """续期次数用尽 → 正常收尾（不能无限续期：那等于没有上限）。"""
    ctx = _make_ctx(tmp_path, max_iterations=2, continuation_rounds=2, max_continuations=1)
    ctx.request_budget = lambda info: "continue"
    reg = _registry()
    script = [LLMResult(tool_calls=[_tc("verify_probe", {})]) for _ in range(12)]
    agent = Agent(FakeGateway(script), reg, ctx, SessionStore(tmp_path / "s.db"), EventBus())
    report = agent.run()

    assert report.final_state == State.ESCALATE
    assert "轮次上限" in report.summary and "已续期 1/1" in report.summary
    assert agent._continuations_used == 1


def test_user_can_stop_at_round_limit(tmp_path):
    """有人在应答：选"停止"就必须停（实时决定权在用户手里）。"""
    ctx = _make_ctx(tmp_path, max_iterations=2, continuation_rounds=4, max_continuations=3)
    ctx.request_budget = lambda info: "stop"
    reg = _registry()
    script = [LLMResult(tool_calls=[_tc("verify_probe", {})]) for _ in range(6)]
    agent = Agent(FakeGateway(script), reg, ctx, SessionStore(tmp_path / "s.db"), EventBus())
    report = agent.run()
    assert report.final_state == State.ESCALATE
    assert agent._continuations_used == 0, "用户选停止后不许续期"


# ── 方案 2：里程碑保护（收口段） ─────────────────────────────────────────
def test_root_cause_located_suspends_explore_guardrail(tmp_path):
    ctx = _make_ctx(tmp_path, max_iterations=30, max_continuations=0,
                    explore_stop_rounds=3, stall_stop_rounds=99)
    reg = build_default_registry()
    reg.register(ToolSpec(
        name="known_issue_lookup", description="stub",
        parameters={"type": "object", "properties": {"text": {"type": "string"}},
                    "required": ["text"]},
        handler=lambda a, c: ToolResult(ok=True, output="命中",
                                        data={"matched": 1, "keys": ["circular_view_path"]}),
    ))
    ctx.request_budget = lambda info: "continue"
    script = [LLMResult(tool_calls=[_tc("known_issue_lookup", {"text": "Circular view path"})])]
    script += [LLMResult(tool_calls=[_tc("search", {"pattern": "ViewResolver"})]) for _ in range(5)]
    script += [LLMResult(content="结论：需补外部模板目录"), LLMResult(content="（收尾）")]
    events = EventBus()
    seen = _budget_events(events)
    agent = Agent(FakeGateway(script), reg, ctx, SessionStore(tmp_path / "s.db"), events)
    report = agent.run()

    assert "探索未推进" not in report.summary
    assert agent._located_root_cause and agent._located_by.startswith("known_issue_lookup")
    assert seen["milestone"] and seen["milestone"][0]["kind"] == "root_cause_located"
    assert seen["milestone"][0]["stage"] == "closure"


def test_plan_approval_counts_as_milestone(tmp_path):
    ctx = _make_ctx(tmp_path, max_iterations=12, max_continuations=0)
    ctx.request_budget = lambda info: "continue"
    reg = _registry()
    script = [LLMResult(tool_calls=[_tc("submit_plan", {"steps": ["补挂载"]})])]
    script += [LLMResult(content="结论：计划已提交"), LLMResult(content="（收尾）")]
    events = EventBus()
    seen = _budget_events(events)
    agent = Agent(FakeGateway(script), reg, ctx, SessionStore(tmp_path / "s.db"), events)
    agent.run()
    assert agent._located_root_cause is True and agent._located_by == "submit_plan"
    assert seen["milestone"], "计划获批应发里程碑事件"


def test_closure_phase_still_catches_real_loops(tmp_path):
    """收口段只放宽探索护栏；停滞护栏（相同工具+相同证据）照旧生效——防止拿钱养循环。"""
    ctx = _make_ctx(tmp_path, max_iterations=40, max_continuations=3,
                    stall_warn_rounds=2, stall_stop_rounds=2, explore_stop_rounds=99)
    ctx.request_budget = lambda info: "continue"
    reg = _registry(progress_outputs=False)      # 每轮输出完全相同 → 触发停滞
    script = [LLMResult(tool_calls=[_tc("submit_plan", {"steps": ["修复"]})])]
    script += [LLMResult(tool_calls=[_tc("verify_probe", {})]) for _ in range(10)]
    agent = Agent(FakeGateway(script), reg, ctx, SessionStore(tmp_path / "s.db"), EventBus())
    report = agent.run()
    assert report.final_state == State.ESCALATE
    assert "无新进展" in report.summary


# ── 方案 1：token 预算（提示级 / 询问级 / 探索段耗尽强制收口）───────────────
def test_token_budget_warn_then_ask(tmp_path):
    ctx = _make_ctx(tmp_path, max_iterations=40, max_continuations=0,
                    budget_tokens=1000, budget_warn_pct=30, budget_ask_pct=70,
                    closure_reserve_pct=0)
    asked: list[dict] = []
    ctx.request_budget = lambda info: (asked.append(info) or "continue")
    reg = _registry()
    # 每轮 300 tokens：第 1 轮 30% → 警告；第 3 轮 90% → 询问
    script = [LLMResult(tool_calls=[_tc("verify_probe", {})],
                        usage={"prompt_tokens": 280, "completion_tokens": 20})
              for _ in range(5)]
    script += [LLMResult(content="结论：收尾"), LLMResult(content="（收尾）")]
    events = EventBus()
    seen = _budget_events(events)
    agent = Agent(FakeGateway(script), reg, ctx, SessionStore(tmp_path / "s.db"), events)
    agent.run()

    reasons = [p.get("reason") for p in seen["budget_checkpoint"]]
    assert "token_budget_warn" in reasons, f"到警告阈值要发检查点：{reasons}"
    assert "token_budget_ask" in reasons, f"到询问阈值要发检查点：{reasons}"
    assert any(i.get("reason") == "token_budget_ask" for i in asked)
    assert seen["budget_checkpoint"][-1]["used_pct"] >= 70


def test_explore_budget_exhausted_forces_closure(tmp_path):
    """探索段预算花完且没定位到根因 → 强制收口（要求给结论，而不是继续逛）。"""
    ctx = _make_ctx(tmp_path, max_iterations=40, max_continuations=0,
                    budget_tokens=1000, budget_warn_pct=10, budget_ask_pct=50,
                    closure_reserve_pct=40)
    asked: list[dict] = []
    ctx.request_budget = lambda info: (asked.append(info) or "continue")
    reg = _registry()
    script = [LLMResult(tool_calls=[_tc("verify_probe", {})],
                        usage={"prompt_tokens": 500, "completion_tokens": 20})
              for _ in range(4)]
    script += [LLMResult(content="结论：证据不足"), LLMResult(content="（收尾）")]
    events = EventBus()
    seen = _budget_events(events)
    agent = Agent(FakeGateway(script), reg, ctx, SessionStore(tmp_path / "s.db"), events)
    agent.run()

    assert any(p.get("reason") == "explore_budget_exhausted" for p in seen["budget_checkpoint"])
    assert agent._forced_close is True
    assert agent.budget_state()["stage"] == "closure"


def test_user_close_at_ask_makes_agent_conclude(tmp_path):
    ctx = _make_ctx(tmp_path, max_iterations=40, max_continuations=0,
                    budget_tokens=100, budget_warn_pct=10, budget_ask_pct=50,
                    closure_reserve_pct=0)
    ctx.request_budget = lambda info: "close"
    reg = _registry()
    script = [LLMResult(tool_calls=[_tc("verify_probe", {})], usage={"prompt_tokens": 90})
              for _ in range(3)]
    script += [LLMResult(content="结论：收口"), LLMResult(content="（收尾）")]
    agent = Agent(FakeGateway(script), reg, ctx, SessionStore(tmp_path / "s.db"), EventBus())
    agent.run()
    assert agent._forced_close is True


def test_user_stop_at_ask_ends_session(tmp_path):
    ctx = _make_ctx(tmp_path, max_iterations=40, max_continuations=0,
                    budget_tokens=100, budget_warn_pct=10, budget_ask_pct=50,
                    closure_reserve_pct=0)
    ctx.request_budget = lambda info: "stop"
    reg = _registry()
    script = [LLMResult(tool_calls=[_tc("verify_probe", {})], usage={"prompt_tokens": 90})
              for _ in range(3)]
    agent = Agent(FakeGateway(script), reg, ctx, SessionStore(tmp_path / "s.db"), EventBus())
    report = agent.run()
    assert report.final_state == State.ESCALATE
    assert "用户选择停止" in report.summary


def test_budget_state_snapshot_shape(tmp_path):
    ctx = _make_ctx(tmp_path, budget_tokens=5000)
    agent = Agent(FakeGateway([]), _registry(), ctx, SessionStore(tmp_path / "s.db"), EventBus())
    state = agent.budget_state()
    for key in ("used_tokens", "budget_tokens", "used_pct", "iterations", "max_iterations",
                "continuations_used", "max_continuations", "stage", "located_root_cause"):
        assert key in state, key
    assert state["stage"] == "explore" and state["used_pct"] == 0.0


def test_defaults_are_sane():
    from deployfix.config import DEFAULTS
    agent_cfg = DEFAULTS["agent"]
    assert agent_cfg["budget_tokens"] > 0, "默认应有 token 预算（否则预算闸门形同虚设）"
    assert 0 < agent_cfg["budget_warn_pct"] < agent_cfg["budget_ask_pct"] <= 100
    assert agent_cfg["continuation_rounds"] > 0 and agent_cfg["max_continuations"] >= 1
    assert 0 <= agent_cfg["closure_reserve_pct"] < 100


# ── 接线守卫：Web / CLI 两侧的钩子不许被悄悄摘掉 ─────────────────────────
def test_web_and_cli_wiring_present():
    from deployfix.web.app import ApproveBody, SessionWorker

    # 1) API 模型接受预算选择
    body = ApproveBody(req_id="r1", choice="continue")
    assert body.choice == "continue" and body.approved is False
    # 2) Worker 提供预算桥（Agent 通过 ctx.request_budget 调它）
    assert callable(getattr(SessionWorker, "request_budget", None))
    assert callable(getattr(SessionWorker, "resolve_budget", None))
    # 3) 工具上下文默认钩子存在（默认"继续"：无人应答不掐会话）
    ctx = ToolContext(project=__import__("deployfix.models", fromlist=["ProjectProfile"])
                      .ProjectProfile(root=Path("/tmp/x")),
                      env=collect_env(), session_dir=Path("/tmp/x"))
    assert ctx.request_budget({"used_pct": 90}) == "continue"
    # 4) CLI 交互/自动两个实现都在导出表里
    from deployfix import ui
    assert ui.interactive_budget and ui.yes_budget
    # 5) UI 有实时决策卡（继续/收口/停止）
    # v0.56.56 换锚（`DECISIONS` D66）：判据对象是**产品界面源**（Go 那份）。
    html = (Path(__file__).parents[1] / "src" / "internal" / "webstatic" / "static"
            / "index.html").read_text(encoding="utf-8")
    for needle in ("budget_request", "budgetCard", "answerBudget", "budget_extended", "milestone"):
        assert needle in html, needle


# ── v0.56.11：用户报的"到 60% 就卡住不动"（真因：warn 级也走了询问 → 干等应答超时）──
def test_warn_level_does_not_block_on_user(tmp_path):
    """warn 级**只发事件**，不调 `request_budget`。

    真因：原来 warn 级也走 `_ask_budget()`，而它调 `ctx.request_budget` —— Web 端实现是
    "推事件 + 等应答（默认 300s 超时）"，但 warn 级界面上没有可点的卡片 → 会话干等 300 秒。
    """
    ctx = _make_ctx(tmp_path, max_iterations=40, max_continuations=0,
                    budget_tokens=1000, budget_warn_pct=20, budget_ask_pct=90,
                    closure_reserve_pct=0)
    asked: list[dict] = []
    ctx.request_budget = lambda info: (asked.append(info) or "continue")
    reg = _registry()
    script = [LLMResult(tool_calls=[_tc("verify_probe", {})],
                        usage={"prompt_tokens": 280, "completion_tokens": 20})
              for _ in range(3)]
    script += [LLMResult(content="结论：收尾"), LLMResult(content="（收尾）")]
    events = EventBus()
    seen = _budget_events(events)
    agent = Agent(FakeGateway(script), reg, ctx, SessionStore(tmp_path / "s.db"), events)
    agent.run()

    reasons = [p.get("reason") for p in seen["budget_checkpoint"]]
    assert "token_budget_warn" in reasons, "warn 级要发事件（界面提示条靠它）"
    assert "token_budget_warn" not in [i.get("reason") for i in asked], \
        "warn 级**不许**走询问通道（否则会话会干等应答超时 = 用户看到的卡住）"
