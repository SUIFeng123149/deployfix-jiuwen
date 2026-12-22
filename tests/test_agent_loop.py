"""Agent 循环单测：脚本化 LLM（FakeGateway）+ 真实注册中心（verify 打桩）。

覆盖：计划审批 → 执行工具 → 验证通过 → 成功；以及计划被拒 → 升级人工。
"""

from __future__ import annotations

import itertools
import json
import shutil
from pathlib import Path

import pytest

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
    """按脚本顺序返回 LLMResult；记录每次调用时的消息快照（复制防止 aliasing）。"""

    def __init__(self, script: list[LLMResult]) -> None:
        self.script = list(script)
        self.calls: list[list[dict]] = []

    def chat(self, messages, tools=None, temperature=0.2) -> LLMResult:
        self.calls.append(list(messages))     # 快照：后续 turn 会继续 append 同一列表
        if not self.script:
            raise AssertionError("FakeGateway 脚本耗尽")
        return self.script.pop(0)


def _tc(name: str, args: dict, idx: int = 0) -> ToolCall:
    return ToolCall(id=f"call_{idx}", name=name,
                    arguments=json.dumps(args), parsed_arguments=args)


def _make_ctx(tmp_path, approve_all=True):
    """把夹具项目复制到 tmp_path/project（避免污染 fixtures），构建 ToolContext。"""
    from deployfix.sandbox.snapshot import SnapshotManager

    project_dir = tmp_path / "project"
    shutil.copytree(FIX_PROJECT, project_dir)

    with open(FIX_PROJECT / "package.json", encoding="utf-8"):
        pass  # 确认夹具可读（仅健壮性检查）

    profile = prepare_project(str(project_dir))
    session_dir = tmp_path / "session"
    session_dir.mkdir()
    return ToolContext(
        project=profile,
        env=collect_env(),
        session_dir=session_dir,
        config={"approval": {"tier0": "auto", "tier1": "confirm-once",
                             "tier2": "confirm-always", "tier3": "danger"},
                "agent": {"max_iterations": 6,
                          "verdict_on_escalate": False},   # 测试默认关终局判定（FakeGateway 无脚本条目）
                "command_timeout_s": 30,
                # 案例沉淀落 tmp，避免测试污染真实 ~/deployfix-data；
                # 关闭 write-through 索引（避免测试触发 embedding 模型加载/下载）
                "kb": {"path": str(tmp_path / "kb"), "index_on_harvest": False}},
        events=EventBus(),
        snapshot=SnapshotManager(session_dir, profile.root),
        io=RunIO(session_dir),
        request_approval=(lambda req: True) if approve_all else (lambda req: False),
    )


def _assert_protocol(messages: list[dict]) -> None:
    """OpenAI 协议回归：assistant 带 tool_calls 时，下一条必须是匹配 tool_call_id 的 tool 消息。"""
    for i, msg in enumerate(messages):
        if msg.get("role") == "assistant" and msg.get("tool_calls"):
            assert i + 1 < len(messages), "tool_calls 后缺 tool 响应"
            nxt = messages[i + 1]
            assert nxt.get("role") == "tool", f"tool_calls 后应接 tool 消息，实际 {nxt.get('role')}"
            ids = {tc["id"] for tc in msg["tool_calls"]}
            assert nxt.get("tool_call_id") in ids, "tool 消息的 tool_call_id 不匹配"


def test_tool_call_events_carry_log_index_matching_the_run_file(tmp_path):
    """**v0.56.48（用户报的「很多工具点详情显示无输出」）**：事件里的编号必须与落盘文件同源。

    前端「详情」按 `log_index` 去拉 `logs/NNN-*-run.out`；这个编号 = **第几次工具调用**
    （read_file/search 这类也占号，只是不落盘）。真机上两个号对不上时，点开看到的要么是
    **别的命令**的输出、要么空白。
    """
    ctx = _make_ctx(tmp_path)
    bus = EventBus()
    seen: list[dict] = []
    bus.subscribe(lambda e: seen.append(dict(e.payload)) if e.type == "tool_call" else None)
    registry = build_default_registry()
    fake = FakeGateway([
        LLMResult(tool_calls=[_tc("read_file", {"path": "package.json"})]),      # 1 号：不落盘
        LLMResult(tool_calls=[_tc("exec_command", {"argv": ["mkdir", "out"]})]),  # 2 号：落盘
    ] + [LLMResult(tool_calls=[_tc("mark_done", {"summary": "ok"})]) for _ in range(8)])
    Agent(fake, registry, ctx, SessionStore(tmp_path / "s.db"), bus).run()

    exec_events = [p for p in seen if p.get("name") == "exec_command"]
    assert exec_events, "要有 exec_command 的 tool_call 事件"
    index = int(exec_events[0].get("log_index") or 0)
    assert index == 2, f"它是第 2 次工具调用 → 编号必须是 2（拿到 {index}）"
    logs = ctx.session_dir / "logs"
    assert (logs / f"{index:03d}-mkdir-run.out").exists(), \
        f"落盘文件名必须用同一个编号：{[p.name for p in logs.glob('*-run.out')]}"
    assert not list(logs.glob("001-*-run.out")), "read_file 不落盘，不该占掉 1 号文件"


def test_user_deploy_requirements_reach_the_llm_context(tmp_path):
    """v0.41.0：用户在确认卡里答的「部署目录 + 端口」必须出现在首条消息里。

    这是"问完就丢"的回归守卫——问了不落地等于没问。
    """
    ctx = _make_ctx(tmp_path)
    ctx.deploy_options = {"deploy_dir": str(tmp_path / "deployed"), "port": 8091}
    registry = build_default_registry()
    registry.get("verify_probe").handler = lambda a, c: ToolResult(ok=True, output="running")
    fake = FakeGateway([LLMResult(tool_calls=[_tc("mark_done", {"summary": "已部署"})])])
    Agent(fake, registry, ctx, SessionStore(tmp_path / "s.db"), EventBus()).run()

    first = fake.calls[0]
    assert first[0]["role"] == "system"
    context_msg = first[1]["content"]
    assert "用户指定的部署要求" in context_msg
    assert str(tmp_path / "deployed") in context_msg and "8091" in context_msg
    assert "静默换端口" in context_msg            # 硬性约束要写清楚


def test_mark_done_refreshes_project_facts(tmp_path):
    """v0.56.42：成功收尾时**重新识别**项目事实并落库（用户报的"识别不出来"）。

    真机现象：项目是 agent 自己 clone/构建出来的，接入那一刻目录还空着 → 会话记录与
    结果卡片永远停在 `unknown`。所以 mark_done 成功路径必须先刷新事实再沉淀案例，
    并且把事实写进会话 payload（这样刷新页面/从历史打开也看得到）。
    """
    ctx = _make_ctx(tmp_path)
    # 模拟"项目是随后才出现的"：接入时 profile 里是 unknown，之后目录里长出 node 标记
    ctx.project = ctx.project.model_copy(update={"stack": "unknown", "stacks": [],
                                                 "deploy_method": "unknown"})
    (ctx.project.root / "frontend").mkdir(exist_ok=True)
    (ctx.project.root / "frontend" / "package.json").write_text('{"name":"web"}',
                                                                encoding="utf-8")
    store = SessionStore(tmp_path / "s-facts.db")
    registry = build_default_registry()
    registry.get("verify_probe").handler = lambda a, c: ToolResult(ok=True, output="running")
    fake = FakeGateway([LLMResult(tool_calls=[_tc("mark_done", {"summary": "已部署"})])])
    Agent(fake, registry, ctx, store, EventBus()).run()

    assert ctx.project.deploy_method != "unknown", "收尾时必须重新探测"
    facts = store.project_facts(ctx.session_id)
    assert facts.get("stack") and facts["stack"] != "unknown"
    assert facts.get("root") == str(ctx.project.root)
    assert ctx.project.stack in ("node", "java", "python"), "本机夹具是 node 项目"


def test_late_budget_choice_still_stops_or_closes(tmp_path):
    """v0.56.42：预算询问改成**不阻塞**后，用户"迟到"的点选仍要生效。

    旧实现是干等 300 秒（用户报的"进入收口段后卡住半天不动"）；现在默认按继续推进，
    但用户随后点的「停止/收口」由 `take_budget_choice` 在下一轮闸门取走并生效。
    """
    ctx = _make_ctx(tmp_path / "stop")
    ctx.take_budget_choice = lambda: "stop"
    registry = build_default_registry()
    fake = FakeGateway([LLMResult(tool_calls=[_tc("exec_command", {"argv": ["echo", "hi"]})])])
    report = Agent(fake, registry, ctx, SessionStore(tmp_path / "s-late1.db"), EventBus()).run()
    assert report.final_state is State.ESCALATE
    assert "用户选择停止" in report.summary
    assert not fake.calls, "闸门在 LLM 调用之前就该拦下（不白花一次调用）"

    ctx2 = _make_ctx(tmp_path / "close")
    ctx2.take_budget_choice = lambda: "close"
    fake2 = FakeGateway([LLMResult(tool_calls=[_tc("mark_done", {"summary": "已部署"})])])
    registry2 = build_default_registry()
    registry2.get("verify_probe").handler = lambda a, c: ToolResult(ok=True, output="running")
    Agent(fake2, registry2, ctx2, SessionStore(tmp_path / "s-late2.db"), EventBus()).run()
    joined = "\n".join(str(m.get("content") or "") for m in fake2.calls[0])
    assert "用户要求收口" in joined, "close 要转成收口指令注入会话"


def test_closure_stage_emits_progress_each_round(tmp_path):
    """v0.56.42：收口段每轮发一条进度 —— 重活都在这儿，不能只有一屏不动。"""
    ctx = _make_ctx(tmp_path)
    bus = EventBus()
    seen: list[str] = []
    bus.subscribe(lambda e: seen.append(e.type))
    registry = build_default_registry()
    registry.get("verify_probe").handler = lambda a, c: ToolResult(ok=True, output="running")
    fake = FakeGateway([LLMResult(tool_calls=[_tc("mark_done", {"summary": "已部署"})])])
    agent = Agent(fake, registry, ctx, SessionStore(tmp_path / "s-stage.db"), bus)
    agent.note_root_cause("test")            # 模拟"已定位根因"→ 收口段
    agent.run()
    assert "milestone" in seen
    assert "stage_progress" in seen, "收口段要有可见进度（否则用户以为卡死）"


def test_bringup_prompt_states_user_requirements_are_hard(tmp_path):
    """系统提示词（bringup）里也要有这条铁律，别只靠上下文块。"""
    from deployfix.llm.prompts import SYSTEM_PROMPT_UP

    assert "部署目录" in SYSTEM_PROMPT_UP and "静默换端口" in SYSTEM_PROMPT_UP


def test_deploy_mode_reaches_the_llm_context(tmp_path):
    """v0.44.0：用户选的部署方式（容器/本地）必须出现在首条消息里。

    不然"设置里选了本地部署"就只是界面上的一个字，Agent 照样去 docker build。
    """
    ctx = _make_ctx(tmp_path)
    ctx.deploy_mode = "local"
    registry = build_default_registry()
    registry.get("verify_probe").handler = lambda a, c: ToolResult(ok=True, output="running")
    fake = FakeGateway([LLMResult(tool_calls=[_tc("mark_done", {"summary": "已部署"})])])
    Agent(fake, registry, ctx, SessionStore(tmp_path / "s-mode.db"), EventBus()).run()

    context_msg = fake.calls[0][1]["content"]
    assert "部署方式要求" in context_msg and "本地部署" in context_msg
    assert "docker compose up" in context_msg            # 明确"不要"做什么


def test_auto_mode_adds_no_mode_noise(tmp_path):
    """auto（默认）时不该往上下文里塞"部署方式要求"（避免噪音）。"""
    ctx = _make_ctx(tmp_path)                            # deploy_mode 默认 auto
    registry = build_default_registry()
    registry.get("verify_probe").handler = lambda a, c: ToolResult(ok=True, output="running")
    fake = FakeGateway([LLMResult(tool_calls=[_tc("mark_done", {"summary": "已部署"})])])
    Agent(fake, registry, ctx, SessionStore(tmp_path / "s-auto.db"), EventBus()).run()
    assert "部署方式要求" not in fake.calls[0][1]["content"]


def test_success_path(tmp_path):
    ctx = _make_ctx(tmp_path)
    # 打桩 verify_probe：避免测试中真跑 docker
    registry = build_default_registry()
    registry.get("verify_probe").handler = lambda a, c: ToolResult(ok=True, output="服务全部 running")

    script = [
        LLMResult(tool_calls=[_tc("submit_plan", {"steps": ["创建缺失文件", "重建并启动"]})]),
        LLMResult(tool_calls=[_tc("fs_patch", {"path": "missing.txt", "old": "", "new": "hello"})]),
        LLMResult(tool_calls=[_tc("verify_probe", {})]),
        LLMResult(tool_calls=[_tc("mark_done", {"summary": "根因：COPY 源缺失；修复：补文件并重建"})]),
    ]
    store = SessionStore(tmp_path / "sessions.db")
    fake = FakeGateway(script)
    agent = Agent(fake, registry, ctx, store, EventBus())
    report = agent.run()

    # 全量校验消息协议（DeepSeek/OpenAI 硬校验，违反会 400）
    for call_messages in fake.calls:
        _assert_protocol(call_messages)

    assert report.final_state == State.HARVEST
    assert "修复" in report.summary
    session = store.get(report.session_id)
    assert session["state"] == "HARVEST"
    # 文件确实被创建（写入的是 tmp 副本，不污染夹具）
    assert (ctx.project.root / "missing.txt").read_text() == "hello"
    assert ctx.snapshot.entries()          # patch 前的备份记录存在


def test_plan_rejected_then_escalate(tmp_path):
    ctx = _make_ctx(tmp_path, approve_all=False)
    registry = build_default_registry()
    script = [
        LLMResult(tool_calls=[_tc("submit_plan", {"steps": ["做一件事"]})]),
        LLMResult(tool_calls=[_tc("mark_stuck", {"reason": "用户拒绝了修复计划，需要人工确认范围"})]),
    ]
    store = SessionStore(tmp_path / "sessions.db")
    agent = Agent(FakeGateway(script), registry, ctx, store, EventBus())
    report = agent.run()

    assert report.final_state == State.ESCALATE
    assert "人工" in report.summary
    assert store.get(report.session_id)["state"] == "ESCALATE"


def test_plan_rejection_returns_to_diagnose(tmp_path):
    """审查修复：计划被拒后必须回 DIAGNOSE——原来停留 PLAN 导致每轮"非法转移"告警。"""
    ctx = _make_ctx(tmp_path, approve_all=False)
    registry = build_default_registry()
    events = EventBus()
    warnings: list[str] = []
    events.subscribe(lambda e: warnings.append(e.payload.get("message") or "")
                     if e.type == "state_warning" else None)
    script = [
        LLMResult(tool_calls=[_tc("submit_plan", {"steps": ["做一件事"]})]),
        LLMResult(tool_calls=[_tc("read_file", {"path": "package.json"})]),   # 拒绝后的下一轮
        LLMResult(tool_calls=[_tc("mark_stuck", {"reason": "无法继续"})]),
    ]
    store = SessionStore(tmp_path / "sessions.db")
    agent = Agent(FakeGateway(script), registry, ctx, store, events)
    agent._run_verdict = lambda prompt: LLMResult(content="【无法复现】")
    report = agent.run()
    assert report.final_state == State.ESCALATE
    # 拒绝后不应出现非法状态转移（PLAN→DIAGNOSE 原缺失 → 每轮警示）
    assert not any("非法状态转移" in w for w in warnings), warnings


def test_empty_steps_plan_not_mislabeled_as_user_reject(tmp_path):
    """审查修复：批准了空 steps 的计划 → 明确"计划无步骤"提示（原误报"用户拒绝"）。"""
    ctx = _make_ctx(tmp_path, approve_all=True)
    registry = build_default_registry()
    script = [
        LLMResult(tool_calls=[_tc("submit_plan", {"steps": []})]),
        LLMResult(tool_calls=[_tc("mark_stuck", {"reason": "补计划"})]),
    ]
    store = SessionStore(tmp_path / "sessions.db")
    fake = FakeGateway(script)
    agent = Agent(fake, registry, ctx, store, EventBus())
    report = agent.run()
    assert report.final_state == State.ESCALATE
    joined = "\n".join(str(m.get("content") or "") for msgs in fake.calls for m in msgs)
    assert "计划未包含任何步骤" in joined
    assert "用户拒绝了该修复计划" not in joined


def test_iteration_cap_escalates(tmp_path):
    """v0.47.0 语义变更：轮次上限不再是硬墙，而是"第一段"——续期用尽才结束。

    这里把 max_continuations 设为 0 来复现"续期全用尽"的终局。
    """
    ctx = _make_ctx(tmp_path)
    ctx.config = {**ctx.config, "agent": {**ctx.config["agent"], "max_iterations": 6,
                                          "max_continuations": 0}}
    registry = build_default_registry()
    registry.get("verify_probe").handler = lambda a, c: ToolResult(ok=False, output="始终失败")

    script = [
        LLMResult(tool_calls=[_tc("submit_plan", {"steps": ["修复"]})]),
        LLMResult(tool_calls=[_tc("verify_probe", {})]),   # 失败 → 回诊断
        LLMResult(tool_calls=[_tc("verify_probe", {})]),
        LLMResult(tool_calls=[_tc("verify_probe", {})]),
        LLMResult(tool_calls=[_tc("verify_probe", {})]),
        LLMResult(tool_calls=[_tc("verify_probe", {})]),
        LLMResult(tool_calls=[_tc("verify_probe", {})]),
    ]
    store = SessionStore(tmp_path / "sessions.db")
    agent = Agent(FakeGateway(script), registry, ctx, store, EventBus())
    report = agent.run()

    assert report.final_state == State.ESCALATE
    assert "轮次上限" in report.summary


def test_round_limit_continues_in_session_instead_of_stopping(tmp_path):
    """v0.47.0（方案 3）：到第一段轮次上限时**同会话续期**，现场不丢、不重开会话。

    真机教训：第 3 次验收会话正是"已定位根因、正要提交计划"时撞上 30 轮被砍，
    修复从未落地而 key 已经花了。续期后同一会话继续跑，且事件里带续期信息。
    """
    ctx = _make_ctx(tmp_path)
    # 注意：构造函数会把护栏阈值钳到 max_iterations 以内（护栏必须早于预算），
    # 所以这里用"每轮都有推进（验证成功）+ 输出各不相同（不触发停滞）"来隔离出续期行为。
    ctx.config = {**ctx.config, "agent": {**ctx.config["agent"], "max_iterations": 8,
                                          "continuation_rounds": 4, "max_continuations": 1,
                                          "explore_stop_rounds": 99, "stall_stop_rounds": 99,
                                          "verdict_on_escalate": False}}
    registry = build_default_registry()
    asked: list[dict] = []
    ctx.request_budget = lambda info: (asked.append(info) or "continue")
    counter = itertools.count(1)
    registry.get("verify_probe").handler = lambda a, c: ToolResult(
        ok=True, output=f"验证输出 #{next(counter)}")
    script = [LLMResult(tool_calls=[_tc("verify_probe", {})]) for _ in range(10)]
    script += [LLMResult(content="结论：项目无异常"),
               LLMResult(content="结论：项目无异常（收尾）")]
    events = EventBus()
    extended: list[dict] = []
    events.subscribe(lambda e: extended.append(e.payload) if e.type == "budget_extended" else None)
    agent = Agent(FakeGateway(script), registry, ctx, SessionStore(tmp_path / "s.db"), events)
    report = agent.run()

    assert extended, "必须发出 budget_extended 事件"
    assert extended[0]["extra_rounds"] == 4
    assert extended[0]["continuations_used"] == 1
    assert any(i.get("reason") == "rounds_limit" for i in asked), "续期前应发预算检查点"
    assert report.final_state != State.ESCALATE or "轮次上限" not in report.summary, \
        "续期成功则不应以轮次上限结束"
    # 续期用的是**同一个** gateway（脚本继续被消费），说明没重开会话
    assert agent.max_iterations == 12


def test_root_cause_milestone_suspends_explore_guardrail(tmp_path):
    """v0.47.0（方案 2）：命中已知故障模式 = 已定位根因 → 探索护栏不再终止会话。

    真机教训：第 2 次验收会话在稳步取证（拿到 500/日志/已知模式）时被判
    「连续 10 轮探索未推进」强制转人工——只读取证本来就不该算"空转"。
    """
    ctx = _make_ctx(tmp_path)
    ctx.config = {**ctx.config, "agent": {**ctx.config["agent"], "max_iterations": 40,
                                          "max_continuations": 0,
                                          "explore_stop_rounds": 3, "stall_stop_rounds": 99}}
    registry = build_default_registry()
    registry.register(ToolSpec(
        name="known_issue_lookup",
        description="stub",
        parameters={"type": "object", "properties": {"text": {"type": "string"}},
                    "required": ["text"]},
        handler=lambda a, c: ToolResult(ok=True, output="命中", data={"matched": 1,
                                                                     "keys": ["circular_view_path"]}),
    ))
    ctx.request_budget = lambda info: "continue"
    # 5 轮纯只读（远超 explore_stop=3），但第 1 轮就命中已知模式 → 不该被探索护栏终止
    script = [LLMResult(tool_calls=[_tc("known_issue_lookup", {"text": "Circular view path"})])]
    script += [LLMResult(tool_calls=[_tc("search", {"pattern": "ViewResolver"})]) for _ in range(5)]
    script += [LLMResult(content="结论：项目视图解析装配需要补外部模板目录")]
    script += [LLMResult(content="结论：如上（收尾）")]
    agent = Agent(FakeGateway(script), registry, ctx, SessionStore(tmp_path / "s.db"), EventBus())
    report = agent.run()

    assert "探索未推进" not in report.summary, "已定位根因后不该再被探索护栏终止"
    assert agent._located_root_cause is True
    assert agent._located_by.startswith("known_issue_lookup")


def test_closure_phase_still_breaks_real_loops(tmp_path):
    """收口段只放宽探索护栏，**停滞护栏照旧生效**（防"方案错了还在原地打转"烧钱）。"""
    ctx = _make_ctx(tmp_path)
    ctx.config = {**ctx.config, "agent": {**ctx.config["agent"], "max_iterations": 40,
                                          "max_continuations": 3,
                                          "explore_stop_rounds": 99,
                                          "stall_warn_rounds": 2, "stall_stop_rounds": 2}}
    registry = build_default_registry()
    registry.get("verify_probe").handler = lambda a, c: ToolResult(ok=False, output="始终失败")
    script = [LLMResult(tool_calls=[_tc("submit_plan", {"steps": ["修复"]})])]      # 里程碑
    script += [LLMResult(tool_calls=[_tc("verify_probe", {})]) for _ in range(8)]
    agent = Agent(FakeGateway(script), registry, ctx, SessionStore(tmp_path / "s.db"), EventBus())
    report = agent.run()

    assert report.final_state == State.ESCALATE
    assert "无新进展" in report.summary, "收口段也要能识别真循环（阈值翻倍后仍然触发）"


def test_no_tool_loop_guard(tmp_path):
    ctx = _make_ctx(tmp_path)
    registry = build_default_registry()
    script = [
        LLMResult(content="我觉得是配置问题"),      # 第一轮无工具
        LLMResult(content="我觉得是数据库连接问题"),  # 第二轮无工具 → 终止
    ]
    store = SessionStore(tmp_path / "sessions.db")
    agent = Agent(FakeGateway(script), registry, ctx, store, EventBus())
    report = agent.run()
    assert report.final_state == State.ESCALATE


def test_stall_watchdog_escalates(tmp_path):
    """无进展护栏：相同工具 + 相同证据连续 4 轮 → 自动转人工（先于迭代上限）。

    注意：这里**不先提交计划**（没有里程碑），所以走的是探索段的原阈值；
    收口段的"阈值翻倍但仍生效"由 test_closure_phase_still_breaks_real_loops 覆盖。
    """
    ctx = _make_ctx(tmp_path)
    ctx.config = {**ctx.config, "agent": {**ctx.config["agent"], "max_iterations": 12,
                                          "max_continuations": 0,
                                          "explore_stop_rounds": 99,
                                          "stall_warn_rounds": 3, "stall_stop_rounds": 4}}
    registry = build_default_registry()
    registry.get("verify_probe").handler = lambda a, c: ToolResult(ok=False, output="始终失败")
    script = [
        LLMResult(tool_calls=[_tc("verify_probe", {})]),
        LLMResult(tool_calls=[_tc("verify_probe", {})]),
        LLMResult(tool_calls=[_tc("verify_probe", {})]),
        LLMResult(tool_calls=[_tc("verify_probe", {})]),
    ]
    store = SessionStore(tmp_path / "sessions.db")
    events = EventBus()
    seen_warnings: list[str] = []
    events.subscribe(lambda e: seen_warnings.append(e.payload.get("message") or "")
                     if e.type == "state_warning" else None)
    agent = Agent(FakeGateway(script), registry, ctx, store, events)
    report = agent.run()

    assert report.final_state == State.ESCALATE
    assert "无新进展" in report.summary
    assert any("动作重复" in w for w in seen_warnings)   # 先警示后终止


def test_cancel_event_escalates(tmp_path):
    """会话取消（Web 停止按钮）：循环顶部立即终止为 ESCALATE。"""
    import threading

    ctx = _make_ctx(tmp_path)
    ctx.cancel_event = threading.Event()
    script = [LLMResult(tool_calls=[_tc("mark_stuck", {"reason": "不该被走到"})])]
    store = SessionStore(tmp_path / "sessions.db")
    agent = Agent(FakeGateway(script), build_default_registry(), ctx, store, EventBus())
    ctx.cancel_event.set()
    report = agent.run()
    assert report.final_state == State.ESCALATE
    assert "取消" in report.summary


def test_readonly_exploration_watchdog(tmp_path):
    """探索护栏：每轮读不同文件（旧"相同证据"护栏抓不住）→ 连续探索未推进 → 自动转人工。"""
    ctx = _make_ctx(tmp_path)
    ctx.config = {**ctx.config, "agent": {**ctx.config["agent"],
                                          "max_iterations": 30,
                                          "explore_warn_rounds": 3,
                                          "explore_stop_rounds": 5}}
    registry = build_default_registry()
    # 每轮返回不同内容：只验证探索护栏（而非旧"相同证据"护栏）
    registry.get("read_file").handler = (
        lambda a, c: ToolResult(ok=True, output=f"distinct content for {a.get('path', '?')}"))
    script = [LLMResult(tool_calls=[_tc("read_file", {"path": f"file-{i}.yaml"})])
              for i in range(10)]
    store = SessionStore(tmp_path / "sessions.db")
    events = EventBus()
    seen: list[str] = []
    events.subscribe(lambda e: seen.append(e.payload.get("message") or "")
                     if e.type == "state_warning" else None)
    fake = FakeGateway(script)
    agent = Agent(fake, registry, ctx, store, events)
    report = agent.run()

    assert report.final_state == State.ESCALATE
    assert "探索未推进" in report.summary
    assert any("探索未推进" in w for w in seen)      # 先警示后终止
    assert len(fake.script) == 5                      # 5 轮即停，未耗尽脚本


def test_exploration_watchdog_mixed_read_and_exec(tmp_path):
    """探索护栏（回归 kube-prometheus 实测）：读文件 + 只读 exec 交替（T0），仍视为未推进。"""
    ctx = _make_ctx(tmp_path)
    ctx.config = {**ctx.config, "agent": {**ctx.config["agent"],
                                          "max_iterations": 30,
                                          "explore_warn_rounds": 3,
                                          "explore_stop_rounds": 6}}
    registry = build_default_registry()
    registry.get("read_file").handler = (
        lambda a, c: ToolResult(ok=True, output=f"content {a.get('path', '?')}"))
    registry.get("exec_command").handler = (
        lambda a, c: ToolResult(ok=True, output=f"ls of {a.get('argv', ['?'])[0]}",
                                data={"tier": 0}))     # T0 只读命令：不算推进
    script = []
    for i in range(12):
        if i % 2 == 0:
            script.append(LLMResult(tool_calls=[_tc("read_file", {"path": f"f{i}.yaml"})]))
        else:
            script.append(LLMResult(tool_calls=[_tc("exec_command", {"argv": ["ls"]})]))
    store = SessionStore(tmp_path / "sessions.db")
    agent = Agent(FakeGateway(script), registry, ctx, store, EventBus())
    report = agent.run()

    assert report.final_state == State.ESCALATE
    assert "探索未推进" in report.summary


def test_escalate_verdict_appended(tmp_path):
    """终局判定：转人工时轻量调用生成四选一标签，追加进 summary 与落库值。"""
    ctx = _make_ctx(tmp_path)
    ctx.config = {**ctx.config, "agent": {**ctx.config["agent"],
                                          "verdict_on_escalate": True,
                                          "explore_warn_rounds": 1,
                                          "explore_stop_rounds": 1}}
    registry = build_default_registry()
    store = SessionStore(tmp_path / "sessions.db")
    agent = Agent(FakeGateway([LLMResult(tool_calls=[_tc("read_file", {"path": "package.json"})])]),
                  registry, ctx, store, EventBus())
    # 单点打桩终局判定（真实实现走 LLMGateway，测试不连网）
    agent._run_verdict = lambda prompt: LLMResult(
        content="【无法复现】本机无 kubectl 集群，清单静态检查无异常；"
                "下一步：在目标集群上运行 kubectl get pods。")
    report = agent.run()

    assert report.final_state == State.ESCALATE
    assert "探索未推进" in report.summary            # 护栏原因仍在
    assert "【终局判定】" in report.summary
    assert "无法复现" in report.summary              # 四选一标签来自轻量调用
    assert "无法复现" in store.get(report.session_id)["summary"]


def test_escalate_verdict_skipped_for_mark_stuck(tmp_path):
    """mark_stuck 自带原因：不重复做终局判定。"""
    ctx = _make_ctx(tmp_path)
    ctx.config = {**ctx.config, "agent": {**ctx.config["agent"],
                                          "verdict_on_escalate": True}}
    registry = build_default_registry()
    script = [LLMResult(tool_calls=[_tc("mark_stuck", {"reason": "需要目标集群信息"})])]
    store = SessionStore(tmp_path / "sessions.db")
    agent = Agent(FakeGateway(script), registry, ctx, store, EventBus())
    report = agent.run()
    assert report.final_state == State.ESCALATE
    assert "需要目标集群信息" in report.summary
    assert "终局判定" not in report.summary


def test_exploration_watchdog_beats_iteration_cap(tmp_path):
    """护栏先于迭代上限（回归 s81c091a142 实测）：多工具轮快速消耗预算，
    第 6 轮（streak=6 ≥ stop）触发探索转人工，而不是"达到迭代上限"的笼统报告。"""
    ctx = _make_ctx(tmp_path)
    ctx.config = {**ctx.config, "agent": {**ctx.config["agent"],
                                          "max_iterations": 30,     # 工具调用数预算
                                          "explore_warn_rounds": 3,
                                          "explore_stop_rounds": 6}}
    registry = build_default_registry()
    registry.get("read_file").handler = (
        lambda a, c: ToolResult(ok=True, output=f"content {a.get('path', '?')}"))
    # 每轮 5 个不同 read_file（近似实测第 7 轮的 6 连读）
    script = [LLMResult(tool_calls=[
        _tc("read_file", {"path": f"t{turn}-f{k}.yaml"}) for k in range(5)])
        for turn in range(10)]
    store = SessionStore(tmp_path / "sessions.db")
    agent = Agent(FakeGateway(script), registry, ctx, store, EventBus())
    report = agent.run()

    assert report.final_state == State.ESCALATE
    assert "探索未推进" in report.summary
    assert "迭代上限" not in report.summary


def test_context_compression(tmp_path):
    """长对话压缩：多轮大输出把对话撑爆 → 剪切到轮边界 + 保留末尾，协议仍完整。"""
    ctx = _make_ctx(tmp_path)
    ctx.config = {**ctx.config, "agent": {**ctx.config["agent"],
                                          "max_iterations": 12,
                                          "max_context_chars": 30000,
                                          "context_keep_messages": 2}}
    big_file = ctx.project.root / "big.log"
    big_file.write_text("".join(f"line-{i} " * 30 + "\n" for i in range(300)), encoding="utf-8")

    registry = build_default_registry()
    registry.get("verify_probe").handler = lambda a, c: ToolResult(ok=True, output="通过")
    script = [LLMResult(tool_calls=[_tc("submit_plan", {"steps": ["排查 big.log"]})])]
    # 5 轮大输出读取：把 messages 撑到几十 KB
    script.extend(
        LLMResult(tool_calls=[_tc("read_file", {"path": "big.log", "max_lines": 300})])
        for _ in range(5))
    script.append(LLMResult(tool_calls=[_tc("mark_done", {"summary": "已完成"})]))

    store = SessionStore(tmp_path / "sessions.db")
    fake = FakeGateway(script)
    agent = Agent(fake, registry, ctx, store, EventBus())
    report = agent.run()
    assert report.final_state == State.HARVEST

    def total(msgs):
        return sum(len(str(m.get("content") or "")) for m in msgs)

    # 找到首次压缩的那次调用：体积应显著下降，且压缩前后协议完整
    first_compressed = next(
        (i for i, msgs in enumerate(fake.calls)
         if any("较早的对话已压缩" in str(m.get("content") or "") for m in msgs)), None)
    assert first_compressed is not None and first_compressed > 0
    assert total(fake.calls[first_compressed]) < total(fake.calls[first_compressed - 1]), \
        f"压缩无效: {total(fake.calls[first_compressed - 1])} → {total(fake.calls[first_compressed])}"
    # 压缩后协议仍必须完整（裁剪不能拆散 assistant/tool 配对）
    _assert_protocol(fake.calls[-1])
    assert report.final_state == State.HARVEST


def test_compress_never_orphans_tool_messages():
    """回归（真实事故：DeepSeek HTTP 400 "tool must follow tool_calls"）：
    尾部裁剪必须对齐轮起点（user/assistant），不得裁出孤立 tool 消息。"""
    from deployfix.core.agent import Agent

    def M(role, content="x", tcs=None):
        m = {"role": role, "content": content}
        if tcs:
            m["tool_calls"] = [{"id": "c1", "type": "function",
                                "function": {"name": "t", "arguments": "{}"}}]
        return m

    # 尾部无 user 消息（纯 assistant/tool 交替），context_keep 恰好裁到 tool 上
    messages = [M("system", "sys"), M("user", "ctx"), M("user", "u0"),
                M("assistant", "a1", tcs=True), M("tool", "t1"),
                M("assistant", "a2", tcs=True), M("tool", "t2"),
                M("assistant", "a3", tcs=True), M("tool", "t3"),
                M("assistant", "a4", tcs=True), M("tool", "t4")]
    assert Agent._messages_valid(messages)

    ctx = _make_ctx(Path(__import__("tempfile").mkdtemp()))
    ctx.config = {**ctx.config, "agent": {**ctx.config["agent"],
                                          "max_context_chars": 10,
                                          "context_keep_messages": 3}}
    agent = Agent(FakeGateway([]), build_default_registry(), ctx,
                  SessionStore(ctx.session_dir / "s.db"), EventBus())
    compressed = agent._maybe_compress(messages, 1)
    assert Agent._messages_valid(compressed)            # 核心断言：绝不破坏协议
    # 且确实发生了压缩（不是静默失败返回原列表）
    assert any("较早的对话已压缩" in str(m.get("content") or "") for m in compressed)

    # 兜底自检：手工构造孤立 tool → _messages_valid 必须判 False
    bad = [M("system", "s"), M("user", "u"), M("tool", "orphan")]
    assert Agent._messages_valid(bad) is False


def test_usage_tokens_accumulated_and_persisted(tmp_path):
    """LLMResult.usage 逐轮累计 → AgentReport.usage + 会话表 tokens 列。"""
    ctx = _make_ctx(tmp_path)
    registry = build_default_registry()
    registry.get("verify_probe").handler = lambda a, c: ToolResult(ok=True, output="通过")
    script = [
        LLMResult(tool_calls=[_tc("submit_plan", {"steps": ["修复"]})],
                  usage={"prompt_tokens": 1200, "completion_tokens": 300}),
        LLMResult(tool_calls=[_tc("mark_done", {"summary": "完成"})],
                  usage={"prompt_tokens": 800, "completion_tokens": 120}),
    ]
    store = SessionStore(tmp_path / "sessions.db")
    agent = Agent(FakeGateway(script), registry, ctx, store, EventBus())
    report = agent.run()

    assert report.final_state == State.HARVEST
    assert report.usage["prompt_tokens"] == 2000
    assert report.usage["completion_tokens"] == 420
    import json as _json

    row = store.get(report.session_id)
    saved = _json.loads(row["tokens"])
    assert saved["prompt_tokens"] == 2000


@pytest.mark.slow
def test_bringup_compression_params_more_aggressive(tmp_path):
    """成本二期：bringup 默认压缩阈值 40k/保留 8（排障 80k/12）；显式配置优先。"""
    ctx = _make_ctx(tmp_path / "cp1")
    (tmp_path / "cp1").mkdir(exist_ok=True)
    ctx.mission = "bringup"
    agent = Agent(FakeGateway([]), build_default_registry(), ctx,
                  SessionStore(ctx.session_dir / "s.db"), EventBus())
    assert agent._max_context_chars == 40000 and agent._context_keep == 8

    ctx2 = _make_ctx(tmp_path / "cp2")
    (tmp_path / "cp2").mkdir(exist_ok=True)
    agent2 = Agent(FakeGateway([]), build_default_registry(), ctx2,
                   SessionStore(ctx2.session_dir / "s.db"), EventBus())
    assert agent2._max_context_chars == 80000 and agent2._context_keep == 12

    from deployfix.config import DEFAULTS

    # 用户显式配置（≠默认模板值）→ 尊重
    ctx3 = _make_ctx(tmp_path / "cp3")
    (tmp_path / "cp3").mkdir(exist_ok=True)
    ctx3.mission = "bringup"
    ctx3.config["agent"]["max_context_chars"] = DEFAULTS["agent"]["max_context_chars"] + 1
    agent3 = Agent(FakeGateway([]), build_default_registry(), ctx3,
                   SessionStore(ctx3.session_dir / "s.db"), EventBus())
    assert agent3._max_context_chars == DEFAULTS["agent"]["max_context_chars"] + 1


def test_tool_output_cap_by_mission(tmp_path):
    """成本优化：bringup 工具输出上限 4000（排障 12000；可配置覆盖）。"""
    from deployfix.core.agent import Agent

    def M(role, content="x"):
        return {"role": role, "content": content}

    ctx = _make_ctx(tmp_path)
    ctx.mission = "bringup"
    agent = Agent(FakeGateway([]), build_default_registry(), ctx,
                  SessionStore(ctx.session_dir / "s.db"), EventBus())
    assert agent._tool_output_chars == 4000
    assert ctx.tool_output_chars == 4000
    msg = agent._tool_result_msg(type("T", (), {"id": "c1", "name": "x"})(),
                                 "y" * 9000)
    assert len(msg["content"]) <= 4000 and msg["content"] == "y" * 4000

    ctx2 = _make_ctx(tmp_path / "d2")
    (tmp_path / "d2").mkdir(exist_ok=True)
    agent2 = Agent(FakeGateway([]), build_default_registry(), ctx2,
                   SessionStore(ctx2.session_dir / "s.db"), EventBus())
    assert agent2._tool_output_chars == 12000      # 排障模式不变（评测安全）
    assert len(agent2._tool_result_msg(type("T", (), {"id": "c2"})(), "z" * 5000)["content"]) == 5000


@pytest.mark.slow
def test_bringup_budget_floor_90(tmp_path):
    """部署托底预算：大项目合法工作量大，max_iterations 下限 90（排障模式不变）。"""
    ctx = _make_ctx(tmp_path)
    ctx.mission = "bringup"
    registry = build_default_registry()
    registry.get("verify_probe").handler = lambda a, c: ToolResult(ok=True, output="通过")
    store = SessionStore(tmp_path / "sessions.db")
    agent = Agent(FakeGateway([]), registry, ctx, store, EventBus())
    assert agent.max_iterations >= 90

    (tmp_path / "c").mkdir(exist_ok=True)
    ctx2 = _make_ctx(tmp_path / "c")
    agent2 = Agent(FakeGateway([]), build_default_registry(), ctx2, store, EventBus())
    assert agent2.max_iterations == 6        # 排障模式保持配置值


def test_bringup_mission_switches_system_prompt(tmp_path):
    """部署托底：mission=bringup → 系统提示词切为部署使命（排障模式不受影响）。"""
    from deployfix.llm.prompts import SYSTEM_PROMPT_UP, SYSTEM_PROMPT_V1

    ctx = _make_ctx(tmp_path)
    ctx.mission = "bringup"
    registry = build_default_registry()
    registry.get("verify_probe").handler = lambda a, c: ToolResult(ok=True, output="通过")
    script = [
        LLMResult(tool_calls=[_tc("submit_plan", {"steps": ["按 README 部署"]})]),
        LLMResult(tool_calls=[_tc("mark_done", {"summary": "已成功部署并运行: http://localhost:8080"})]),
    ]
    store = SessionStore(tmp_path / "sessions.db")
    fake = FakeGateway(script)
    agent = Agent(fake, registry, ctx, store, EventBus())
    assert "成功部署" in agent.system_prompt
    report = agent.run()
    assert report.final_state == State.HARVEST
    assert "已成功部署并运行" in report.summary
    # 首条 system 消息 = 部署使命版
    assert fake.calls[0][0]["content"] == SYSTEM_PROMPT_UP
    assert SYSTEM_PROMPT_UP is not SYSTEM_PROMPT_V1

    # 默认（排障）模式仍用 V1
    for sub in ("a", "b"):
        (tmp_path / sub).mkdir(exist_ok=True)
    ctx2 = _make_ctx(tmp_path / "b")
    agent2 = Agent(FakeGateway([]), registry, ctx2, store, EventBus())
    assert agent2.system_prompt == SYSTEM_PROMPT_V1


def test_verify_failure_not_progress(tmp_path):
    """探索护栏收紧：失败的 verify_probe 不再算推进（原实现每轮混一次失败验证
    即可免疫探索护栏——真实绕过）。连续验证失败 → 探索护栏先于预算终止。"""
    ctx = _make_ctx(tmp_path)
    ctx.config = {**ctx.config, "agent": {**ctx.config["agent"],
                                          "max_iterations": 8,
                                          "explore_warn_rounds": 2,
                                          "explore_stop_rounds": 4}}
    registry = build_default_registry()
    registry.get("verify_probe").handler = lambda a, c: ToolResult(ok=False, output="始终失败")
    script = [LLMResult(tool_calls=[_tc("verify_probe", {})]) for _ in range(6)]
    store = SessionStore(tmp_path / "sessions.db")
    agent = Agent(FakeGateway(script), registry, ctx, store, EventBus())
    report = agent.run()
    assert report.final_state == State.ESCALATE
    assert "探索未推进" in report.summary        # 护栏原因（而非"迭代上限"笼统收场）


def test_verify_success_still_progress(tmp_path):
    """收紧不误伤：验证通过仍是推进（探索护栏不应把正常验证当空转）。"""
    ctx = _make_ctx(tmp_path)
    ctx.config = {**ctx.config, "agent": {**ctx.config["agent"],
                                          "max_iterations": 8,
                                          "explore_warn_rounds": 2,
                                          "explore_stop_rounds": 4}}
    registry = build_default_registry()
    registry.get("verify_probe").handler = lambda a, c: ToolResult(ok=True, output="通过")
    script = [LLMResult(tool_calls=[_tc("verify_probe", {})]) for _ in range(5)]
    script.append(LLMResult(tool_calls=[_tc("mark_stuck", {"reason": "验证通过但等待人工确认"})]))
    store = SessionStore(tmp_path / "sessions.db")
    agent = Agent(FakeGateway(script), registry, ctx, store, EventBus())
    report = agent.run()
    assert report.final_state == State.ESCALATE
    assert "探索未推进" not in report.summary    # 不是护栏终止（是 mark_stuck）


def test_write_without_verify_nudge(tmp_path):
    """写偏航提示（护栏 #4）：连续 N 轮成功写操作但从未验证/控制 → 注入收口提示（不终止）。"""
    ctx = _make_ctx(tmp_path)
    ctx.config = {**ctx.config, "agent": {**ctx.config["agent"],
                                          "max_iterations": 12,
                                          "write_warn_rounds": 3}}
    registry = build_default_registry()
    script = [LLMResult(tool_calls=[
        _tc("fs_patch", {"path": f"file-{i}.txt", "old": "", "new": f"hello {i}"})])
        for i in range(4)]
    script.append(LLMResult(tool_calls=[_tc("mark_stuck", {"reason": "人工确认"})]))
    store = SessionStore(tmp_path / "sessions.db")
    fake = FakeGateway(script)
    agent = Agent(fake, registry, ctx, store, EventBus())
    report = agent.run()
    assert report.final_state == State.ESCALATE
    assert "人工确认" in report.summary
    joined = "\n".join(str(m.get("content") or "") for msgs in fake.calls for m in msgs)
    assert "连续 3 轮执行写操作" in joined        # 注入的一次性收口提示


def test_guard_thresholds_clamped_to_budget(tmp_path):
    """护栏/预算一致性：max_iterations < 默认护栏阈值时，阈值钳制进预算——
    否则探索/停滞护栏整体失效（预算先到，护栏永远没机会触发）。"""
    ctx = _make_ctx(tmp_path)
    ctx.config = {**ctx.config, "agent": {**ctx.config["agent"],
                                          "max_iterations": 4,
                                          "explore_warn_rounds": 2,
                                          "explore_stop_rounds": 10,   # 默认 > 预算
                                          "stall_stop_rounds": 10}}
    registry = build_default_registry()
    agent = Agent(FakeGateway([]), registry, ctx, SessionStore(tmp_path / "s.db"), EventBus())
    assert agent._explore_stop == 4            # 已钳制（护栏仍有触发机会）
    assert agent._stall_stop == 4
    # 功能验证：只读空转在第 4 轮被探索护栏终止（而非笼统"迭代上限"）
    registry.get("read_file").handler = (
        lambda a, c: ToolResult(ok=True, output=f"content {a.get('path', '?')}"))
    script = [LLMResult(tool_calls=[_tc("read_file", {"path": f"f{i}.yaml"})]) for i in range(6)]
    store = SessionStore(tmp_path / "sessions.db")
    agent2 = Agent(FakeGateway(script), registry, ctx, store, EventBus())
    report = agent2.run()
    assert "探索未推进" in report.summary
    assert "迭代上限" not in report.summary


def test_fix_attempt_limit_warns_then_escalates(tmp_path):
    """修复尝试硬护栏（v0.8.11）：确认性修改后验证失败 3 次 → 注入收口指令；
    第 4 次（未交新计划）→ 直接转人工（提示词"最多 3 次"的代码化）。"""
    ctx = _make_ctx(tmp_path)
    ctx.config = {**ctx.config, "agent": {**ctx.config["agent"],
                                          "max_iterations": 20,
                                          "fix_attempts_limit": 3}}
    registry = build_default_registry()
    registry.get("verify_probe").handler = lambda a, c: ToolResult(ok=False, output="始终失败")
    script = []
    for i in range(4):
        script.append(LLMResult(tool_calls=[
            _tc("fs_patch", {"path": f"fix-{i}.txt", "old": "", "new": f"v{i}"})]))
        script.append(LLMResult(tool_calls=[_tc("mark_done", {"summary": f"修复 {i}"})]))
    store = SessionStore(tmp_path / "sessions.db")
    fake = FakeGateway(script)
    agent = Agent(fake, registry, ctx, store, EventBus())
    report = agent.run()
    assert report.final_state == State.ESCALATE
    assert "未通过" in report.summary                # 硬护栏原因（而非笼统迭代上限/停滞）
    joined = "\n".join(str(m.get("content") or "") for msgs in fake.calls for m in msgs)
    assert "确认性修改后验证未通过" in joined          # 收口指令注入过（恰好 3 次时）
    assert "连续 4 次" in report.summary             # 第 4 次转人工（明确计数）


def test_fix_attempt_success_resets_counter(tmp_path):
    """计数归零（验证成功或新计划获批）：合法多轮修复不受硬护栏误伤。"""
    ctx = _make_ctx(tmp_path)
    ctx.config = {**ctx.config, "agent": {**ctx.config["agent"],
                                          "max_iterations": 24,
                                          "fix_attempts_limit": 3}}
    registry = build_default_registry()
    counter = {"n": 0}

    def probe(a, c):
        counter["n"] += 1
        ok = counter["n"] >= 4
        return ToolResult(ok=ok, output="通过" if ok else "始终失败")

    registry.get("verify_probe").handler = probe
    script = [
        LLMResult(tool_calls=[_tc("fs_patch", {"path": "a1.txt", "old": "", "new": "1"})]),
        LLMResult(tool_calls=[_tc("mark_done", {"summary": "第一轮"})]),      # fail → 1
        LLMResult(tool_calls=[_tc("fs_patch", {"path": "a2.txt", "old": "", "new": "2"})]),
        LLMResult(tool_calls=[_tc("mark_done", {"summary": "第二轮"})]),      # fail → 2
        LLMResult(tool_calls=[_tc("fs_patch", {"path": "a3.txt", "old": "", "new": "3"})]),
        LLMResult(tool_calls=[_tc("mark_done", {"summary": "第三轮"})]),      # fail → 3（warn）
        LLMResult(tool_calls=[_tc("submit_plan", {"steps": ["全新根因方案"]})]),  # 批准 → 归零
        LLMResult(tool_calls=[_tc("fs_patch", {"path": "a4.txt", "old": "", "new": "4"})]),
        LLMResult(tool_calls=[_tc("mark_done", {"summary": "新方案修复成功"})]),   # 验证通过 → HARVEST
    ]
    store = SessionStore(tmp_path / "sessions.db")
    agent = Agent(FakeGateway(script), registry, ctx, store, EventBus())
    report = agent.run()
    assert report.final_state == State.HARVEST       # 未被硬护栏误伤
    assert "成功" in report.summary


def test_fix_attempt_not_counted_without_write(tmp_path):
    """预检/未修改阶段的验证失败不计入（"确认性修改后重试"语义）+ 计数归零路径。"""
    ctx = _make_ctx(tmp_path)
    ctx.config = {**ctx.config, "agent": {**ctx.config["agent"],
                                          "max_iterations": 10,
                                          "fix_attempts_limit": 2}}
    registry = build_default_registry()
    registry.get("verify_probe").handler = lambda a, c: ToolResult(ok=False, output="始终失败")
    script = [
        LLMResult(tool_calls=[_tc("mark_done", {"summary": "未修改先验证"})]),   # 无写 → 不计数
        LLMResult(tool_calls=[_tc("mark_stuck", {"reason": "无修改，直接说明"})]),
    ]
    store = SessionStore(tmp_path / "sessions.db")
    fake = FakeGateway(script)
    agent = Agent(fake, registry, ctx, store, EventBus())
    report = agent.run()
    assert report.final_state == State.ESCALATE
    assert "无修改" in report.summary                # mark_stuck 原因（不是硬护栏）
    joined = "\n".join(str(m.get("content") or "") for msgs in fake.calls for m in msgs)
    assert "确认性修改后验证未通过" not in joined
