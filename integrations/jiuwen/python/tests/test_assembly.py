"""四个专职 Agent 的 openJiuwen 装配（N1 的「真建」那一半）。

## 这个模块存在的理由

`orchestrator.py` 是**编排骨架**：它只负责「按固定顺序走、每步交棒带理由」，
并且不 import 任何传输实现。真正把 ReActAgent / WorkflowAgent 建出来、把
MCP 工具按白名单挂上去的，是这里。

分成两个模块的好处：**编排正确**与**连得上 openJiuwen** 是两条独立判据 ——
没有 openJiuwen 的机器照样能跑编排判据，装了之后跑装配判据。

## 启用与降级（开关 `DEPLOYFIX_JIUWEN_AGENTS`）

- 未设置或为空：启用多 Agent；
- 显式关闭：`build()` 返回 `None`，调用方回落单体；
- 启用但 openJiuwen 不可用：抛 `AssemblyUnavailable`（不假装建好了）。

`build()` **不调用模型**：建 Agent 与跑 Agent 是两件事，建的成本应该在
启动时一次付清，而不是每次排障都重新付。
"""
from __future__ import annotations

import asyncio
import importlib.util
import json
import os
import pathlib
import sys
import threading

import pytest

from ojw.agents import allowlist, assembly
from ojw.agents import cleanup


VERIFY_ROOT = pathlib.Path(__file__).resolve().parents[2] / "verify"
REPO_ROOT = pathlib.Path(__file__).resolve().parents[3]


def _load_verify(name: str):
    spec = importlib.util.spec_from_file_location(
        f"test_{name.replace('-', '_')}", VERIFY_ROOT / name
    )
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def _test_env(name: str = "", default: str = "") -> str:
    return {
        "DEPLOYFIX_JIUWEN_AGENTS": "1",
        "DEPLOYFIX_API_KEY": "test-key",
    }.get(name, default)


def test_gate_off_returns_none_without_touching_jiuwen(monkeypatch):
    """显式关闭时不创建 Agent，也不导入 openJiuwen。"""
    monkeypatch.setenv("DEPLOYFIX_JIUWEN_AGENTS", "0")
    assert assembly.enabled() is False
    assert assembly.build() is None


def test_gate_reads_the_same_truthy_set_as_the_go_side():
    """开关值按大小写不敏感的真实值解析。"""
    for raw, want in [("1", True), ("true", True), ("YES", True),
                      ("0", False), ("off", False), ("", False), (None, False)]:
        assert assembly.gate_value(raw) is want, raw


def test_agents_are_enabled_by_default():
    assert assembly.enabled({}.get) is True
    for raw in ("0", "false", "FALSE", "no", "off"):
        assert assembly.enabled(lambda key, value=raw: value if key == assembly.GATE_ENV else None) is False


def test_build_maps_each_state_to_its_agent_name():
    """四个状态各有一个专职 Agent，名字与 spec §3 表逐字一致。"""
    assert assembly.AGENT_NAMES == ("IntakeScout", "DependencyPlanner", "Diagnoser", "Verifier")
    assert assembly.agent_for("INTAKE") == "IntakeScout"
    assert assembly.agent_for("VERIFY") == "Verifier"


def test_allowlist_is_pushed_per_agent():
    """白名单落到 AbilityManager 时**逐条**一致（多一个就是越权）。"""
    pytest.importorskip("openjiuwen", reason="装配判据要真的 openjiuwen；没装算 SKIP 不算通过")
    pushed: dict[str, list[str]] = {}

    class FakeAbilityManager:
        def __init__(self, owner):
            self._owner = owner
            self.registered: list = []

        def add(self, ability):
            self.registered.append(ability)

        def set_mcp_tool_allowlist(self, server, tool_names):
            pushed[self._owner] = sorted(str(n) for n in tool_names)

    class FakeAgent:
        def __init__(self, name):
            self.name = name
            self.ability_manager = FakeAbilityManager(name)

    server = assembly.server_config("/tmp/fake-mcp")
    for name in assembly.AGENT_NAMES:
        assembly.attach_allowlist(FakeAgent(name), server, name)
    for name in assembly.AGENT_NAMES:
        assert pushed[name] == sorted(allowlist.ALLOWLISTS[name]), name


def test_attach_allowlist_refuses_unknown_agent():
    """没有白名单的 Agent 名字 ⇒ 报错（不许「默认全放行」）。"""
    pytest.importorskip("openjiuwen", reason="装配判据要真的 openjiuwen；没装算 SKIP 不算通过")

    class FakeAgent:
        class ability_manager:
            @staticmethod
            def add(server):
                raise AssertionError("未知 Agent 不该走到 add")

            @staticmethod
            def set_mcp_tool_allowlist(server, tool_names):
                raise AssertionError("不该走到这里")

    with pytest.raises(KeyError):
        assembly.attach_allowlist(FakeAgent(), assembly.server_config("/tmp/x"), "Nobody")


def test_server_config_is_stdio_and_points_at_the_binary():
    pytest.importorskip("openjiuwen", reason="装配判据要真的 openjiuwen；没装算 SKIP 不算通过")
    server = assembly.server_config("/tmp/deployfix-mcp")
    assert server.server_name == assembly.MCP_SERVER_NAME
    # 解析后的路径一律**绝对**（子进程 cwd 不由我们决定）；Windows 上还带盘符。
    assert os.path.isabs(server.server_path)
    assert server.server_path.endswith("deployfix-mcp")
    assert server.client_type == "stdio"


def test_assembly_unavailable_is_explicit(monkeypatch):
    """开了开关但 openJiuwen 不在 ⇒ 明确的不可用异常，而不是 None 或半成品。"""
    monkeypatch.setenv("DEPLOYFIX_JIUWEN_AGENTS", "1")
    monkeypatch.setattr(assembly, "jiuwen_available", lambda: False)
    with pytest.raises(assembly.AssemblyUnavailable) as exc:
        assembly.build()
    assert "openJiuwen" in str(exc.value)


def test_assembled_run_starts_workflow_with_contract_inputs():
    """Runtime correlation stays in runtime metadata, not graph input schema."""
    called = []

    class Output:
        result = {"attempts": 1, "passed": True, "policy_violations": []}

    class WorkflowAgent:
        _deployfix_test_seams = type("Seams", (), {
            "configure": lambda self, **kwargs: None,
            "policy_violations": [],
        })()
        _deployfix_runtime = type(
            "Runtime", (), {"reset": lambda self: None, "steps": []}
        )()

        @staticmethod
        async def invoke(inputs, **kwargs):
            called.append(inputs)
            return {"output": Output(), "result_type": "answer"}

    assembled = assembly.Assembled({}, object(), {}, object(), WorkflowAgent())
    asyncio.run(assembled.run({"query": "repair"}))
    assert called[0]["query"] == "repair"
    assert called[0]["conversation_id"]


def test_build_returns_real_workflow_agent_that_owns_four_agents(monkeypatch):
    """The production object is a real graph that reuses all four Agent objects."""
    pytest.importorskip("openjiuwen")
    from openjiuwen.core.application.workflow_agent import WorkflowAgent
    from openjiuwen.core.single_agent import ReActAgent

    monkeypatch.setenv("DEPLOYFIX_JIUWEN_AGENTS", "1")
    monkeypatch.setenv("DEPLOYFIX_API_KEY", "test-key")
    assembled = assembly.build("deployfix-mcp", "/tmp/graph-project")
    assert isinstance(assembled.workflow_agent, WorkflowAgent)
    assert tuple(assembled.workflow_nodes) == ("INTAKE", "PLAN", "DIAGNOSE", "VERIFY")
    assert all(
        isinstance(agent, ReActAgent) and assembled.workflow_nodes[state].agent is agent
        for state, agent in zip(assembled.workflow_nodes, assembled.agents.values())
    )
    assert assembled.workflow_nodes["INTAKE"].state == "INTAKE"
    assert assembly.WORKFLOW_RETRY_LIMIT == 1
    assert set(assembled.workflow_routes) == {"VERIFY"}
    assert assembled.workflow_key == (
        f"{assembled.workflow.card.id}_{assembled.workflow.card.version}"
    )


def test_cleanup_uses_persisted_workflow_key_without_framework():
    assembled = type("Assembled", (), {
        "workflow_key": "persisted-workflow_1.0",
        "workflow": object(),
        "server": type("Server", (), {"server_id": "server-1"})(),
        "workflow_agent": type("WorkflowAgent", (), {
            "controller": type("Controller", (), {})(),
        })(),
    })()
    removed = []

    async def remove_workflow(key):
        removed.append(key)
        return _cleanup_result()

    errors, ok = asyncio.run(cleanup.close_scenario(
        assembled,
        remove_mcp=lambda server_id: _cleanup_result(),
        remove_workflow=remove_workflow,
        registered=False,
    ))
    assert errors == []
    assert ok
    assert removed == ["persisted-workflow_1.0"]


def test_build_preserves_an_existing_user_event_loop(monkeypatch):
    """Building a graph must not close the caller's event loop."""
    pytest.importorskip("openjiuwen")
    monkeypatch.setenv("DEPLOYFIX_JIUWEN_AGENTS", "1")
    monkeypatch.setenv("DEPLOYFIX_API_KEY", "test-key")
    loop = asyncio.new_event_loop()
    asyncio.set_event_loop(loop)
    try:
        assembly.build("deployfix-mcp", "/tmp/loop-project")
        assert asyncio.get_event_loop() is loop
        assert not loop.is_closed()
    finally:
        loop.close()
        asyncio.set_event_loop(None)


def test_rebuilding_uses_a_unique_generated_workflow_id(monkeypatch):
    """Repeated builds in one ResourceMgr may not collide."""
    pytest.importorskip("openjiuwen")
    from openjiuwen.core.workflow import generate_workflow_key

    monkeypatch.setenv("DEPLOYFIX_JIUWEN_AGENTS", "1")
    monkeypatch.setenv("DEPLOYFIX_API_KEY", "test-key")
    first = assembly.build("deployfix-mcp", "/tmp/repeat-project")
    second = assembly.build("deployfix-mcp", "/tmp/repeat-project")
    first_key = generate_workflow_key(first.workflow.card.id, first.workflow.card.version)
    second_key = generate_workflow_key(second.workflow.card.id, second.workflow.card.version)
    assert first_key != second_key


@pytest.mark.parametrize(
    ("passed", "attempts", "stop"),
    [(False, 1, False), (False, 2, True), (True, 1, True)],
)
def test_retry_route_stops_on_success_or_declared_retry_limit(
    passed, attempts, stop
):
    runtime = type("Runtime", (), {"passed": passed, "attempts": attempts})()
    assert assembly._retry_allowed_expression(runtime) is stop


def test_workflow_invoke_returns_terminal_metadata(monkeypatch):
    """The graph itself proves failure, retry once, then terminal false."""
    pytest.importorskip("openjiuwen")
    from openjiuwen.core.runner import Runner

    assembled = assembly.build("deployfix-mcp", "/tmp/terminal-project", _test_env)
    calls = []

    async def fake_run_agent(agent, inputs, **kwargs):
        calls.append(agent)
        return {
            "output": json.dumps({
                "answer": "ok",
                "tool_calls": [
                    {"name": sorted(allowlist.ALLOWLISTS[agent.card.name])[0]}
                ],
            }),
            "result_type": "answer",
        }

    monkeypatch.setattr(Runner, "run_agent", fake_run_agent)
    monkeypatch.setattr(
        assembled.workflow_agent._deployfix_test_seams, "verify",
        lambda server: {"ok": False, "text": "probe failed", "data": None},
    )
    loop = asyncio.new_event_loop()
    try:
        result = loop.run_until_complete(
            assembled.workflow_agent.invoke({"query": "repair"})
        )
    finally:
        loop.run_until_complete(assembled.workflow_agent.controller.stop())
        loop.run_until_complete(Runner.stop())
        loop.close()
    assert result["output"].result["attempts"] == 2
    assert result["output"].result["passed"] is False
    assert result["output"].result["retry_limit"] == 1
    assert [agent.card.name for agent in calls] == [
        "IntakeScout", "DependencyPlanner", "Diagnoser", "Verifier",
        "Diagnoser", "Verifier",
    ]
    assert result["output"].result["policy_violations"] == []


def test_workflow_verify_offloads_sync_probe(monkeypatch):
    """A synchronous MCP probe must not block the async workflow loop."""
    pytest.importorskip("openjiuwen")
    from openjiuwen.core.runner import Runner

    assembled = assembly.build("deployfix-mcp", "/tmp/offload-project", _test_env)
    observed = []

    async def fake_run_agent(agent, inputs, **kwargs):
        return {"output": "ok", "result_type": "answer"}

    def probe(server):
        try:
            asyncio.get_running_loop()
        except RuntimeError:
            observed.append("worker")
        else:
            observed.append("loop")
        return {"ok": True, "text": "healthy", "data": None}

    async def run():
        loop_thread = threading.get_ident()
        raw = await assembled.workflow_agent.invoke({"query": "repair"})
        return raw, loop_thread

    monkeypatch.setattr(Runner, "run_agent", fake_run_agent)
    monkeypatch.setattr(
        assembled.workflow_agent._deployfix_test_seams, "verify", probe
    )
    loop = asyncio.new_event_loop()
    try:
        raw, loop_thread = loop.run_until_complete(run())
        assert threading.get_ident() == loop_thread
    finally:
        loop.run_until_complete(assembled.workflow_agent.controller.stop())
        loop.run_until_complete(Runner.stop())
        loop.close()
    assert observed == ["worker"]
    assert raw["output"].result["passed"] is True


def test_verify_uses_probe_not_model_text(monkeypatch):
    pytest.importorskip("openjiuwen")
    from openjiuwen.core.runner import Runner

    assembled = assembly.build("deployfix-mcp", "/tmp/evidence-project", _test_env)

    async def fake_run_agent(agent, inputs, **kwargs):
        if agent is assembled.agents["Verifier"]:
            return {
                "output": json.dumps(
                    {"passed": True, "attempts": 10, "evidence": "model says pass"}
                ),
                "result_type": "answer",
            }
        return {"output": "ok", "result_type": "answer"}

    async def fake_evidence(server):
        return {"ok": False, "text": "healthy", "data": None}

    monkeypatch.setattr(Runner, "run_agent", fake_run_agent)
    monkeypatch.setattr(
        assembled.workflow_agent._deployfix_test_seams, "verify", fake_evidence
    )
    loop = asyncio.new_event_loop()
    try:
        raw = loop.run_until_complete(
            assembled.workflow_agent.invoke({"query": "repair"})
        )
    finally:
        loop.run_until_complete(assembled.workflow_agent.controller.stop())
        loop.run_until_complete(Runner.stop())
        loop.close()
    result = raw["output"].result
    assert result["passed"] is False
    assert result["attempts"] == 2
    assert result["evidence"] == "healthy"


def test_assembled_run_uses_only_the_workflow_entrypoint(monkeypatch):
    """Both verification scripts must use the assembled workflow, not Agent loops."""
    called = []

    class Output:
        result = {"attempts": 1, "passed": True}

    class WorkflowAgent:
        _deployfix_test_seams = type("Seams", (), {
            "configure": lambda self, **kwargs: None,
            "policy_violations": ["Verifier: fs_patch"],
        })()
        _deployfix_runtime = type("Runtime", (), {"reset": lambda self: None})()

        @staticmethod
        async def invoke(inputs, **kwargs):
            called.append((inputs, kwargs))
            return {"output": Output(), "result_type": "answer"}

    assembled = assembly.Assembled({}, object(), {}, object(), WorkflowAgent())
    result = asyncio.run(assembled.run({"query": "repair"}))
    assert result == {
        "attempts": 1,
        "passed": True,
        "policy_violations": ["Verifier: fs_patch"],
        "steps": [],
    }
    assert assembled.last_state["policy_violations"] == ["Verifier: fs_patch"]
    assert called[0][0]["query"] == "repair"
    assert called[0][1] == {"session": None}


def test_assembled_run_preserves_a_real_workflow_policy_violation(monkeypatch):
    """A current terminal violation must not be replaced by stale build state."""
    class Output:
        result = {
            "attempts": 1,
            "passed": True,
            "policy_violations": ["Verifier: fs_patch"],
            "steps": [],
        }

    class WorkflowAgent:
        _deployfix_test_seams = type("Seams", (), {
            "configure": lambda self, **kwargs: None,
            "policy_violations": [],
        })()
        _deployfix_runtime = type("Runtime", (), {"reset": lambda self: None})()

        @staticmethod
        async def invoke(inputs, **kwargs):
            return {"output": Output(), "result_type": "answer"}

    assembled = assembly.Assembled({}, object(), {}, object(), WorkflowAgent())
    assembled.workflow_policy_violations = []
    result = asyncio.run(assembled.run({"query": "repair"}))

    assert result["policy_violations"] == ["Verifier: fs_patch"]
    assert assembled.last_state["policy_violations"] == ["Verifier: fs_patch"]


def test_tool_callbacks_record_actual_calls_and_out_of_role_names():
    """Observe the real tool hook, not a fabricated tool_calls answer field."""
    pytest.importorskip("openjiuwen")
    from openjiuwen.core.single_agent import AgentCard, ReActAgent
    from openjiuwen.core.runner import Runner

    agent = ReActAgent(AgentCard(name="Verifier"))
    seen = []
    assembly._register_tool_ledger(agent, seen)
    from openjiuwen.core.single_agent.rail.base import AgentCallbackEvent
    from openjiuwen.core.single_agent.rail.base import ToolCallInputs

    allowed = sorted(allowlist.ALLOWLISTS["Verifier"])[0]
    tool_calls = [
        ToolCallInputs(tool_name=allowed),
        ToolCallInputs(tool_name="fs_patch"),
    ]
    loop = asyncio.new_event_loop()
    asyncio.set_event_loop(loop)
    try:
        for inputs in tool_calls:
            ctx = assembly.agent_callback_context(agent, inputs)
            loop.run_until_complete(
                agent.agent_callback_manager.execute(
                    AgentCallbackEvent.BEFORE_TOOL_CALL, ctx
                )
            )
    finally:
        loop.run_until_complete(Runner.stop())
        asyncio.set_event_loop(None)
        loop.close()
    assert seen == [allowed, "fs_patch"]
    assert assembly._tool_ledger_violations(seen, "Verifier") == [
        "Verifier: fs_patch"
    ]


def test_workflow_uses_tool_hook_ledger_not_answer_text(monkeypatch):
    """A real event ledger, rather than model JSON text, owns policy evidence."""
    pytest.importorskip("openjiuwen")
    from openjiuwen.core.runner import Runner

    assembled = assembly.build("deployfix-mcp", "/tmp/hook-project", _test_env)
    monkeypatch.setattr(
        assembled.workflow_agent._deployfix_test_seams,
        "verify",
        lambda server: {"ok": True, "text": "healthy", "data": None},
    )
    assembled.test_verify = lambda server: {
        "ok": True,
        "text": "healthy",
        "data": None,
    }

    async def run_agent(agent, inputs, **kwargs):
        agent._deployfix_tool_calls.clear()
        agent._deployfix_tool_calls.append("fs_patch")
        return {"output": "looks fine", "result_type": "answer"}

    monkeypatch.setattr(Runner, "run_agent", run_agent)

    async def run():
        try:
            return await assembled.run({"query": "repair"})
        finally:
            await assembled.workflow_agent.controller.stop()
            await Runner.stop()

    result = asyncio.run(run())
    assert result["passed"] is True
    assert any(item.startswith("IntakeScout: fs_patch") for item in result[
        "policy_violations"
    ])


def test_eval_reads_the_real_workflow_result_and_metadata():
    """Eval must work through Assembled.run and preserve real attempts."""
    module = _load_verify("run-eval-agents.py")

    assert module._attempts({"attempts": 2, "passed": False}) == 2
    assert module._attempts({"passed": False}) is None
    assert module._attempts({"attempts": "2"}) is None

    class Assembled:
        async def run(self, inputs):
            assert inputs == {"query": module.PROMPT_WORKFLOW}
            return {"attempts": 2, "passed": False}

    module._probe_ok = lambda assembled: True
    record = {}
    passed = asyncio.run(
        module._close_loop(Assembled(), pathlib.Path("."), record)
    )
    assert passed is False
    assert record["rounds"] == 2


def test_workflow_result_carries_its_real_panel_steps():
    """N6 reads the same executed workflow, not a second Agent invocation."""
    assembled = _workflow_fixture(lambda: asyncio.sleep(0))
    runtime_steps = [
        type("Step", (), {
            "as_dict": lambda self, state=state, agent=agent, action=action,
            handoff=handoff, reason=reason, started=started, ok=ok: {
                "state": state,
                "agent": agent,
                "action": action,
                "handoff_to": handoff,
                "reason": reason,
                "started_ms": started,
                "ended_ms": started + 10,
                "ok": ok,
            },
        })()
        for state, agent, action, handoff, reason, started, ok in [
            ("INTAKE", "IntakeScout", "侦察", "PLAN", "已识别项目", 1700000000000, True),
            ("PLAN", "DependencyPlanner", "编排", "DIAGNOSE", "已给出顺序", 1700000000011, True),
            ("DIAGNOSE", "Diagnoser", "修复", "VERIFY", "已应用补丁", 1700000000022, True),
            ("VERIFY", "Verifier", "验证", None, "探针未通过", 1700000000033, False),
        ]
    ]
    expected = [step.as_dict() for step in runtime_steps]
    assembled.workflow_agent._deployfix_runtime = type(
        "Runtime", (), {"steps": runtime_steps, "reset": lambda self: None}
    )()
    assembled.workflow_agent.invoke = lambda inputs, session: asyncio.sleep(
        0, result={"passed": False}
    )
    assembled.workflow_agent._deployfix_test_seams = type(
        "Seams", (), {
            "configure": lambda self, **kwargs: None,
            "policy_violations": [],
        }
    )()
    assembled._activate_project = lambda: None
    assembled.last_memory_context = ""
    assembled.last_memory_written = False
    assembled.workflow_policy_violations = []
    assembled.memory_recall = None
    assembled.memory_remember = None
    assembled.test_run_agent = None
    assembled.test_verify = None
    assembled.workflow_agent._deployfix_runtime.run_id = ""
    result = asyncio.run(
        assembly.Assembled.run(assembled, {"query": "project"})
    )
    assert result["steps"] == expected
    assert [step["started_ms"] for step in result["steps"]] == [
        1700000000000,
        1700000000011,
        1700000000022,
        1700000000033,
    ]


def test_eval_requires_terminal_false_to_fail_scenario():
    """A second probe cannot turn a failed workflow into a passed scenario."""
    module = _load_verify("run-eval-agents.py")

    class Assembled:
        async def run(self, inputs):
            return {
                "attempts": 2,
                "passed": False,
                "policy_violations": [],
            }

    module._probe_ok = lambda assembled: True
    record = {}
    assert asyncio.run(
        module._close_loop(Assembled(), pathlib.Path("."), record)
    ) is False
    assert record["terminal_passed"] is False


def test_eval_requires_terminal_true_to_pass_scenario():
    module = _load_verify("run-eval-agents.py")

    class Assembled:
        async def run(self, inputs):
            return {
                "attempts": 1,
                "passed": True,
                "policy_violations": [],
            }

    module._probe_ok = lambda assembled: True
    record = {}
    assert asyncio.run(
        module._close_loop(Assembled(), pathlib.Path("."), record)
    ) is True


def test_eval_rejects_policy_violations_even_when_terminal_passed():
    module = _load_verify("run-eval-agents.py")

    class Assembled:
        async def run(self, inputs):
            return {
                "attempts": 1,
                "passed": True,
                "policy_violations": ["Verifier: fs_patch"],
            }

    module._probe_ok = lambda assembled: True
    record = {}
    assert asyncio.run(
        module._close_loop(Assembled(), pathlib.Path("."), record)
    ) is False


def test_eval_does_not_accept_terminal_pass_as_independent_evidence():
    module = _load_verify("run-eval-agents.py")

    class Assembled:
        async def run(self, inputs):
            return {"attempts": 1, "passed": True}

    module._probe_ok = lambda assembled: False
    record = {}
    assert asyncio.run(
        module._close_loop(Assembled(), pathlib.Path("."), record)
    ) is False


def test_eval_probe_propagates_configured_environment(monkeypatch):
    module = _load_verify("run-eval-agents.py")
    env = {"DEPLOYFIX_VERIFY_ALLOW_NETWORK": "1"}
    seen = {}

    class Client:
        def __init__(self, argv, env=None):
            seen["env"] = env

        def open(self):
            return self

        def call(self, name, arguments):
            assert name == "verify_probe"
            return {"ok": True}

        def close(self):
            pass

    server = type("Server", (), {
        "params": {"command": "server", "args": [], "env": env},
    })()
    monkeypatch.setitem(
        sys.modules, "ojw.mcp_client",
        type("ClientModule", (), {"MCPClient": Client}),
    )
    assert module._probe_ok(type("Assembled", (), {"server": server})()) is True
    assert seen["env"] == env


def test_mcp_client_passes_configured_env_to_child(monkeypatch):
    from ojw.mcp_client import MCPClient

    seen = {}

    class Proc:
        stdin = object()
        stdout = object()
        stderr = None

    def popen(argv, **kwargs):
        seen.update({"argv": argv, **kwargs})
        return Proc()

    monkeypatch.setattr("ojw.mcp_client.subprocess.Popen", popen)
    monkeypatch.setattr(MCPClient, "request", lambda self, method, params: {})
    configured = {"DEPLOYFIX_VERIFY_ALLOW_NETWORK": "1"}
    MCPClient(["server"], env=configured).open()
    assert seen["env"] == configured

    MCPClient(["server"]).open()
    assert seen["env"] is None


@pytest.mark.parametrize(
    ("terminal_passed", "exit_code", "label"),
    [(False, 1, "FAIL"), (True, 0, "PASS")],
)
def test_e2e_requires_terminal_workflow_success(
    monkeypatch, capsys, tmp_path, terminal_passed, exit_code, label
):
    module = _load_verify("agents-e2e.py")
    binary = tmp_path / "deployfix-mcp"
    binary.write_bytes(b"fixture")
    monkeypatch.chdir(tmp_path)
    monkeypatch.setenv("DEPLOYFIX_API_KEY", "test-key")

    class Assembled:
        server = type("Server", (), {"server_id": "server-1"})()
        workflow = type("Workflow", (), {
            "card": type("Card", (), {"id": "wf", "version": "1.0"})(),
        })()
        workflow_agent = type("WorkflowAgent", (), {
            "controller": type("Controller", (), {
                "stop": staticmethod(lambda: asyncio.sleep(0)),
            })(),
        })()

        async def run(self, inputs):
            return {
                "attempts": 1,
                "passed": terminal_passed,
                "retry_limit": 1,
                "evidence": "fixture",
            }

    class ResourceMgr:
        @staticmethod
        async def add_mcp_server(server):
            return True

        @staticmethod
        async def remove_mcp_server(server_id):
            return _cleanup_result()

        @staticmethod
        def remove_workflow(workflow_key):
            return _cleanup_result()

    runner_module = type("RunnerModule", (), {
        "Runner": type("Runner", (), {
            "resource_mgr": ResourceMgr(),
            "stop": staticmethod(lambda: asyncio.sleep(0, result=True)),
        })(),
    })

    assembly_stub = type("Assembly", (), {
        "MCP_SERVER_NAME": assembly.MCP_SERVER_NAME,
        "GATE_ENV": assembly.GATE_ENV,
    })()
    factory = lambda path, project: Assembled()
    assembly_stub.resolve_binary = lambda path: str(binary)
    assembly_stub.build = factory
    allowlist_stub = type("Allowlist", (), {
        "ALLOWLISTS": {name: [] for name in assembly.AGENT_NAMES},
    })()
    agents_package = type("AgentsPackage", (), {})()
    agents_package.assembly = assembly_stub
    agents_package.allowlist = allowlist_stub
    agents_package.cleanup = cleanup
    monkeypatch.setitem(sys.modules, "ojw.agents", agents_package)
    monkeypatch.delitem(sys.modules, "ojw.agents.assembly", raising=False)
    monkeypatch.delitem(sys.modules, "ojw.agents.allowlist", raising=False)
    setattr(Assembled, "agents", {
        name: type("Agent", (), {
            "ability_manager": type("Ability", (), {
                "list_tool_info": staticmethod(
                    lambda: asyncio.sleep(0, result=[])
                ),
            })(),
        })()
        for name in assembly.AGENT_NAMES
    })
    monkeypatch.setitem(sys.modules, "openjiuwen.core.runner", runner_module)
    assert asyncio.run(module.main(["--project", str(tmp_path)])) == exit_code
    output = capsys.readouterr().out
    assert f"agents_e2e={label}" in output
    assert ("workflow_run=FAIL" in output) is (not terminal_passed)


def test_e2e_disallowed_terminal_tool_fails(monkeypatch, tmp_path):
    module = _load_verify("agents-e2e.py")
    try:
        assert module._workflow_outcome_failure({
            "passed": True,
            "policy_violations": ["Verifier: fs_patch"],
        })
        assert module._workflow_outcome_failure({
            "passed": True,
            "policy_violations": [],
        }) == ""
    finally:
        pass


def test_e2e_fails_and_tears_down_after_workflow_failure(
    monkeypatch, capsys, tmp_path
):
    module = _load_verify("agents-e2e.py")
    events = []
    binary = tmp_path / "deployfix-mcp"
    binary.write_bytes(b"fixture")
    monkeypatch.setenv("DEPLOYFIX_API_KEY", "test-key")
    monkeypatch.setenv("DEPLOYFIX_JIUWEN_AGENTS", "1")

    class Controller:
        async def stop(self):
            events.append("controller")

    class Assembled:
        server = type("Server", (), {"server_id": "server-1"})()
        agents = {}
        workflow_agent = type("WorkflowAgent", (), {"controller": Controller()})()
        workflow = type("Workflow", (), {
            "card": type("Card", (), {"id": "wf", "version": "1.0"})(),
        })()
        calls = []

        async def run(self, inputs):
            events.append("run")
            raise RuntimeError("scenario failed")

    class ResourceMgr:
        @staticmethod
        async def add_mcp_server(server):
            events.append("register")
            return True

        @staticmethod
        async def remove_mcp_server(server_id):
            events.append("mcp")
            return _cleanup_result()

        @staticmethod
        def remove_workflow(workflow_key):
            events.append("workflow")
            Assembled.calls.append(workflow_key)
            return _cleanup_result()

    class Runner:
        resource_mgr = ResourceMgr()

        @staticmethod
        async def stop():
            events.append("runner")
            return True

    assembly_stub = type("Assembly", (), {
        "MCP_SERVER_NAME": assembly.MCP_SERVER_NAME,
        "GATE_ENV": assembly.GATE_ENV,
        "resolve_binary": lambda self, path: str(binary),
        "build": lambda self, path, project: Assembled(),
    })()
    allowlist_stub = type("Allowlist", (), {
        "ALLOWLISTS": {name: [] for name in assembly.AGENT_NAMES},
    })()
    agents_package = type("AgentsPackage", (), {
        "assembly": assembly_stub,
        "allowlist": allowlist_stub,
        "cleanup": cleanup,
    })()
    monkeypatch.setitem(sys.modules, "ojw.agents", agents_package)
    monkeypatch.delitem(sys.modules, "ojw.agents.assembly", raising=False)
    monkeypatch.delitem(sys.modules, "ojw.agents.allowlist", raising=False)
    monkeypatch.setitem(sys.modules, "openjiuwen.core.runner", type(
        "RunnerModule", (), {"Runner": Runner}
    )())

    with pytest.raises(RuntimeError, match="scenario failed"):
        asyncio.run(module.main([]))
    output = capsys.readouterr().out
    assert "workflow_run=FAIL RuntimeError: scenario failed" in output
    assert events == [
        "register",
        "run",
        "controller",
        "mcp",
        "workflow",
        "runner",
    ]
    assert Assembled.calls == ["wf_1.0"]


def _cleanup_result(ok=True, detail=""):
    return type("CleanupResult", (), {
        "is_ok": lambda self: ok,
        "msg": lambda self: detail,
    })()


def test_eval_registration_error_is_recorded_and_skips_run(
    tmp_path,
):
    module = _load_verify("run-eval-agents.py")
    events = []
    assembled = _workflow_fixture(lambda: asyncio.sleep(0))

    async def register(server):
        events.append("register")
        return _cleanup_result(False, "server exited")

    async def run(assembled, root, record):
        events.append("run")
        return True

    async def remove_mcp(server_id):
        events.append("mcp")
        return _cleanup_result()

    def remove_workflow(workflow_key):
        events.append("workflow")
        return _cleanup_result()

    record = asyncio.run(module._run_scenario(
        tmp_path, None, {}, lambda: assembled, register, run,
        remove_mcp, remove_workflow,
    ))
    assert record["passed"] is False
    assert "mcp registration failed: server exited" in record["error"]
    assert events == ["register", "mcp", "workflow"]


def test_e2e_registration_error_skips_workflow_and_returns_failure(
    monkeypatch, tmp_path,
):
    module = _load_verify("agents-e2e.py")
    events = []
    assembled = _workflow_fixture(lambda: asyncio.sleep(0))
    assembled.agents = {}

    class ResourceManager:
        @staticmethod
        async def add_mcp_server(server):
            events.append("register")
            return _cleanup_result(False, "server exited")

        @staticmethod
        async def remove_mcp_server(server_id):
            events.append("mcp")
            return _cleanup_result()

        @staticmethod
        async def remove_workflow(workflow_key):
            events.append("workflow")
            return _cleanup_result()

    class Runner:
        resource_mgr = ResourceManager()

        @staticmethod
        async def stop():
            events.append("stop")
            return True

    class Assembly:
        GATE_ENV = "DEPLOYFIX_JIUWEN_AGENTS"
        MCP_SERVER_NAME = "deployfix"

        @staticmethod
        def resolve_binary(path):
            return path

        @staticmethod
        def build(binary, project):
            return assembled

    monkeypatch.setenv("DEPLOYFIX_API_KEY", "test-key")
    monkeypatch.setattr(module, "_repo_root", lambda: tmp_path / "repo")
    monkeypatch.setitem(
        sys.modules, "openjiuwen.core.runner",
        type("RunnerModule", (), {"Runner": Runner})(),
    )
    monkeypatch.setitem(
        sys.modules, "ojw.agents",
        type("Package", (), {
            "assembly": Assembly,
            "allowlist": allowlist,
            "cleanup": cleanup,
        })(),
    )
    with pytest.raises(RuntimeError, match="mcp registration failed"):
        asyncio.run(module.main([]))
    assert events == ["register", "mcp", "workflow", "stop"]


def _workflow_fixture(controller_stop):
    class Controller:
        async def stop(self):
            await controller_stop()

    return type("Assembled", (), {
        "workflow_agent": type("WorkflowAgent", (), {
            "controller": Controller(),
        })(),
        "server": type("Server", (), {"server_id": "server-1"})(),
        "workflow": type("Workflow", (), {
            "card": type("Card", (), {"id": "workflow-1", "version": "1.0"})(),
        })(),
    })()


@pytest.mark.parametrize("run_fails", [False, True])
def test_eval_scenario_cleans_independently_without_global_stop(
    monkeypatch, tmp_path, run_fails
):
    module = _load_verify("run-eval-agents.py")
    events = []

    async def controller_stop():
        events.append("controller")

    assembled = _workflow_fixture(controller_stop)
    agents_package = type("Package", (), {
        "cleanup": cleanup,
    })()
    monkeypatch.setitem(sys.modules, "ojw.agents", agents_package)

    async def register(server):
        events.append("register")

    async def remove_mcp(server_id):
        events.append("mcp")
        return _cleanup_result()

    def remove_workflow(workflow_key):
        events.append(("workflow", workflow_key))
        return _cleanup_result()

    async def run(assembled, root, record):
        events.append("run")
        if run_fails:
            raise RuntimeError("scenario failure")
        return True

    occupied = type("Occupied", (), {
        "close": lambda self: events.append("port"),
    })()
    monkeypatch.setattr(module, "_release", lambda target: target.close())
    record = asyncio.run(module._run_scenario(
        tmp_path, occupied, {}, lambda: assembled, register, run,
        remove_mcp, remove_workflow,
    ))
    assert record["passed"] is (not run_fails)
    assert events == [
        "register", "run", "controller", "mcp",
        ("workflow", "workflow-1_1.0"), "port",
    ]
    assert "runner" not in events
    if run_fails:
        assert "scenario failure" in record["error"]


def test_eval_cleanup_errors_make_scenario_fail_and_preserve_run_error(tmp_path):
    module = _load_verify("run-eval-agents.py")

    async def controller_stop():
        raise RuntimeError("controller cleanup")

    assembled = _workflow_fixture(controller_stop)

    async def run(assembled, root, record):
        raise RuntimeError("original run")

    async def remove_mcp(server_id):
        return _cleanup_result(False, "MCP cleanup")

    def remove_workflow(workflow_key):
        return _cleanup_result(False, "workflow cleanup")

    record = asyncio.run(module._run_scenario(
        tmp_path, None, {}, lambda: assembled,
        lambda server: asyncio.sleep(0), run, remove_mcp, remove_workflow,
    ))
    assert record["passed"] is False
    assert record["success"] is False
    for text in ("original run", "controller cleanup", "MCP cleanup",
                 "workflow cleanup"):
        assert text in record["error"]


@pytest.mark.parametrize("cleanup", ["mcp", "workflow"])
def test_eval_checks_async_and_sync_cleanup_contract(cleanup, tmp_path):
    module = _load_verify("run-eval-agents.py")
    assembled = _workflow_fixture(lambda: asyncio.sleep(0))

    async def remove_mcp(server_id):
        return _cleanup_result(cleanup != "mcp")

    def remove_workflow(workflow_key):
        result = _cleanup_result(cleanup != "workflow")

        async def delivered():
            return result

        return delivered()

    record = asyncio.run(module._run_scenario(
        tmp_path,
        None,
        {},
        lambda: assembled,
        lambda server: asyncio.sleep(0),
        lambda assembled, root, record: asyncio.sleep(0, result=True),
        remove_mcp,
        remove_workflow,
    ))
    assert record["passed"] is False
    assert f"{cleanup} removal failed" in record["error"]


def test_eval_uses_real_workflow_key_and_only_cleanup_on_registered_mcp(
    tmp_path,
):
    module = _load_verify("run-eval-agents.py")
    events = []

    async def run(assembled, root, record):
        raise RuntimeError("registration failed")

    assembled = _workflow_fixture(lambda: asyncio.sleep(0))

    async def register(server):
        raise RuntimeError("register failed")

    async def remove_mcp(server_id):
        events.append("mcp")
        return _cleanup_result()

    def remove_workflow(workflow_key):
        events.append(workflow_key)
        return _cleanup_result()

    record = asyncio.run(module._run_scenario(
        tmp_path, None, {}, lambda: assembled, register, run,
        remove_mcp, remove_workflow,
    ))
    assert record["passed"] is False
    assert "register failed" in record["error"]
    assert events == ["mcp", "workflow-1_1.0"]


def test_eval_batch_runs_every_scenario_and_stops_once(
    monkeypatch, tmp_path
):
    module = _load_verify("run-eval-agents.py")
    scenarios = tmp_path / "tests" / "eval" / "scenarios"
    for name in ("one", "two"):
        path = scenarios / name
        path.mkdir(parents=True)
        (path / "input.txt").write_text(name, encoding="utf-8")
    monkeypatch.setattr(module, "_repo", lambda: tmp_path)
    monkeypatch.setenv("DEPLOYFIX_API_KEY", "test-key")
    monkeypatch.setenv("DEPLOYFIX_JIUWEN_MCP_WRITE", "1")
    events = []

    class ResourceMgr:
        @staticmethod
        async def add_mcp_server(server):
            events.append("register")

        @staticmethod
        async def remove_mcp_server(server_id):
            events.append("remove-mcp")
            return _cleanup_result()

        @staticmethod
        def remove_workflow(workflow_key):
            events.append("remove-workflow")
            return _cleanup_result()

    class Runner:
        resource_mgr = ResourceMgr()

        @staticmethod
        async def stop():
            events.append("runner-stop")
            return True

    class Assembly:
        GATE_ENV = "DEPLOYFIX_JIUWEN_AGENTS"

        @staticmethod
        def resolve_binary(path):
            return path

        @staticmethod
        def build(binary, root):
            return _workflow_fixture(lambda: asyncio.sleep(0))

    async def run(assembled, root, record):
        events.append("scenario")
        return True

    monkeypatch.setitem(sys.modules, "openjiuwen.core.runner", type(
        "RunnerModule", (), {"Runner": Runner}
    )())
    agents_package = type("Package", (), {
        "assembly": Assembly,
        "cleanup": cleanup,
    })()
    monkeypatch.setitem(sys.modules, "ojw.agents", agents_package)
    monkeypatch.delitem(sys.modules, "ojw.agents.assembly", raising=False)
    monkeypatch.setitem(sys.modules, "ojw.agents.assembly", Assembly)
    monkeypatch.setattr(module, "_close_loop", run)
    out = tmp_path / "eval.json"
    assert asyncio.run(module.main(["--out", str(out)])) == 0
    assert events.count("scenario") == 2
    assert events.count("runner-stop") == 1
    assert events[-1] == "runner-stop"
    data = json.loads(out.read_text(encoding="utf-8"))
    assert [item["passed"] for item in data["results"]] == [True, True]


def test_eval_output_write_failure_still_stops_runner(
    monkeypatch, tmp_path
):
    module = _load_verify("run-eval-agents.py")
    (tmp_path / "tests" / "eval" / "scenarios").mkdir(parents=True)
    monkeypatch.setattr(module, "_repo", lambda: tmp_path)
    monkeypatch.setenv("DEPLOYFIX_API_KEY", "test-key")
    monkeypatch.setenv("DEPLOYFIX_JIUWEN_MCP_WRITE", "1")
    monkeypatch.setitem(sys.modules, "ojw.agents.assembly", assembly)
    stops = []

    class Runner:
        class resource_mgr:
            pass

        @staticmethod
        async def stop():
            stops.append(True)
            return True

    class Assembly:
        GATE_ENV = "DEPLOYFIX_JIUWEN_AGENTS"

        @staticmethod
        def resolve_binary(path):
            return path

    monkeypatch.setitem(
        sys.modules, "openjiuwen.core.runner",
        type("RunnerModule", (), {"Runner": Runner})(),
    )
    monkeypatch.setitem(
        sys.modules, "ojw.agents",
        type("Package", (), {"assembly": Assembly, "cleanup": cleanup})(),
    )
    monkeypatch.setitem(sys.modules, "ojw.agents.assembly", Assembly)
    with pytest.raises(OSError):
        asyncio.run(module.main(["--out", str(tmp_path)]))
    assert stops == [True]


def test_eval_write_and_stop_failures_keep_original_write_error(
    monkeypatch, capsys, tmp_path
):
    module = _load_verify("run-eval-agents.py")
    (tmp_path / "tests" / "eval" / "scenarios").mkdir(parents=True)
    monkeypatch.setattr(module, "_repo", lambda: tmp_path)
    monkeypatch.setenv("DEPLOYFIX_API_KEY", "test-key")
    monkeypatch.setenv("DEPLOYFIX_JIUWEN_MCP_WRITE", "1")

    class Runner:
        calls = 0

        class resource_mgr:
            pass

        @classmethod
        async def stop(cls):
            cls.calls += 1
            return False

    class Assembly:
        GATE_ENV = "DEPLOYFIX_JIUWEN_AGENTS"

        @staticmethod
        def resolve_binary(path):
            return path

        @staticmethod
        def build(binary, root):
            raise RuntimeError("isolation scenario")

    monkeypatch.setitem(
        sys.modules, "openjiuwen.core.runner",
        type("RunnerModule", (), {"Runner": Runner})(),
    )
    monkeypatch.setitem(
        sys.modules, "ojw.agents",
        type("Package", (), {
            "assembly": Assembly,
            "cleanup": cleanup,
        })(),
    )
    monkeypatch.setitem(sys.modules, "ojw.agents.assembly", Assembly)
    try:
        asyncio.run(module.main(["--out", str(tmp_path)]))
    except BaseException as exc:
        caught = exc
    else:
        pytest.fail("output write and final teardown should both fail")
    captured = capsys.readouterr()
    assert isinstance(caught, BaseExceptionGroup)
    assert any(
        "final_teardown" in repr(item) for item in caught.exceptions
    )


def test_verify_evidence_propagates_the_configured_environment(monkeypatch):
    """The standalone probe must see the same gates as the Agent server."""
    pytest.importorskip(
        "openjiuwen", reason="MCP server config requires the real openjiuwen SDK"
    )
    from ojw.mcp_client import MCPClient

    seen = {}

    class Client:
        def __init__(self, argv, env=None):
            seen["argv"] = argv
            seen["env"] = env

        def open(self):
            return self

        def call(self, name, arguments):
            return {"ok": True, "text": "healthy", "data": None}

        def close(self):
            pass

    monkeypatch.setattr("ojw.mcp_client.MCPClient", Client)
    server = assembly.server_config(
        "/tmp/deployfix-mcp",
        "/tmp/project",
        lambda name: {"DEPLOYFIX_VERIFY_ALLOW_NETWORK": "1"}.get(name, ""),
    )
    assert assembly._verify_evidence(server)["ok"] is True
    assert seen["env"]["DEPLOYFIX_VERIFY_ALLOW_NETWORK"] == "1"

# ── 三个「不做就静默失效」的接线（2026-11-29 真机踩出来的） ─────────────────
#
# 这三条的共同点：**都不报错**，只是让 Agent 拿着 0 个工具去硬编。
# 最坏的一种失败 —— 看起来跑完了，什么也没干。

def test_server_must_be_registered_not_just_allowlisted():
    """只设白名单不登记服务器 ⇒ Agent 的工具面恒 0 条（真机踩到）。

    openJiuwen 的 set_mcp_tool_allowlist 只写**策略**
    （_mcp_tool_allowlists），工具的**来源**在 _mcp_servers 里，
    那个格子只有 add(server) 会填。
    """
    pytest.importorskip("openjiuwen", reason="装配判据要真的 openjiuwen；没装算 SKIP 不算通过")
    events: list[str] = []

    class FakeAbilityManager:
        def add(self, ability):
            events.append("add")

        def set_mcp_tool_allowlist(self, server, tool_names):
            events.append("allowlist")

    class FakeAgent:
        ability_manager = FakeAbilityManager()

    assembly.attach_allowlist(FakeAgent(), assembly.server_config("/tmp/x"), "IntakeScout")
    assert events == ["add", "allowlist"], f"必须先登记服务器再设白名单，实际 {events}"


def test_stdio_params_carry_command():
    """stdio 客户端从 params['command'] 取可执行文件；只给 args ⇒ 连接必失败。"""
    pytest.importorskip("openjiuwen", reason="装配判据要真的 openjiuwen；没装算 SKIP 不算通过")
    server = assembly.server_config("/tmp/deployfix-mcp")
    assert isinstance(server.params, dict), server.params
    assert server.params.get("command"), f"params 必须带 command：{server.params}"


def test_model_config_fills_model_client_config():
    """只赋属性不调 configure_model_client ⇒ 首次推理 ValueError。"""
    pytest.importorskip("openjiuwen", reason="装配判据要真的 openjiuwen；没装算 SKIP 不算通过")
    # 凭据是真装配的一部分：providers 校验 api_key 非空（空串会当场报 181002）。
    config = assembly.model_config(lambda name: {"DEPLOYFIX_API_KEY": "k"}.get(name, ""))
    assert getattr(config, "model_client_config", None) is not None, (
        "model_client_config 是空的：首次推理会抛 ValueError"
    )


def test_model_config_reads_overrides_from_env():
    """模型名 / 端点可被环境变量覆盖（换服务商不必改代码）。"""
    pytest.importorskip("openjiuwen", reason="装配判据要真的 openjiuwen；没装算 SKIP 不算通过")
    env = {
        "DEPLOYFIX_JIUWEN_MODEL": "some-model",
        "DEPLOYFIX_JIUWEN_API_BASE": "https://example.invalid/v1",
        "DEPLOYFIX_API_KEY": "k",
    }
    config = assembly.model_config(env.get)
    assert config.model_name == "some-model"
    assert config.api_base == "https://example.invalid/v1"


def test_server_env_carries_write_gate():
    """写闸门必须**显式**传进 stdio 子进程。

    真机踩到（2026-11-30）：mcp 的 stdio 客户端只传一份白名单环境变量，
    `DEPLOYFIX_JIUWEN_MCP_WRITE` 不在里面 —— 不显式传就静默丢掉写闸门，
    表现是四个 Agent 全都只分析不修复，而且**一声不响**。
    """
    pytest.importorskip("openjiuwen", reason="装配判据要真的 openjiuwen；没装算 SKIP 不算通过")
    from ojw.agents import assembly

    on = assembly.server_config("x", "", lambda n: {"DEPLOYFIX_JIUWEN_MCP_WRITE": "1"}.get(n, ""))
    off = assembly.server_config("x", "", lambda n: "")
    assert on.params["env"].get("DEPLOYFIX_JIUWEN_MCP_WRITE") == "1"
    assert "DEPLOYFIX_JIUWEN_MCP_WRITE" not in off.params.get("env", {})


def test_resolve_binary_returns_absolute_path():
    """解析出来的路径必须是**绝对**的：子进程 cwd 不由我们决定。"""
    from ojw.agents import assembly

    import os as _os
    resolved = assembly.resolve_binary(_os.path.join("integrations", "jiuwen", "bin", "deployfix-mcp"))
    assert _os.path.isabs(resolved), f"必须绝对路径，实际：{resolved}"

def test_child_env_forwards_tool_network_gates():
    """工具自己的网络闸门必须传进子进程（2026-11-30 真机踩到的同一类静默失效）。

    现象：四 Agent 档里 `verify_probe` 一直回「网络探测未执行（闸门未开：
    DEPLOYFIX_VERIFY_ALLOW_NETWORK=1）」，Verifier 拿不到任何证据、整批打转。
    根因与写闸门那次完全一样：装配层只转交了它「认识」的那一个键。
    """
    from ojw.agents import assembly

    env = assembly.child_env(lambda n: {
        "DEPLOYFIX_VERIFY_ALLOW_NETWORK": "1",
        "DEPLOYFIX_TOOLS_ALLOW_NETWORK": "1",
        "DEPLOYFIX_JIUWEN_MCP_WRITE": "1",
    }.get(n, ""))
    assert env.get("DEPLOYFIX_VERIFY_ALLOW_NETWORK") == "1"
    assert env.get("DEPLOYFIX_TOOLS_ALLOW_NETWORK") == "1"
    assert env.get("DEPLOYFIX_JIUWEN_MCP_WRITE") == "1"


def test_child_env_removes_gates_that_are_off(monkeypatch):
    """本进程开着、调用方说关 —— 以调用方为准（否则单测会继承宿主的闸门）。"""
    from ojw.agents import assembly

    monkeypatch.setenv("DEPLOYFIX_VERIFY_ALLOW_NETWORK", "1")
    env = assembly.child_env(lambda n: "")
    assert "DEPLOYFIX_VERIFY_ALLOW_NETWORK" not in env


def test_every_declared_gate_is_a_deployfix_key():
    """转交清单里不许混进非 DEPLOYFIX_ 的键：那会把宿主环境的别的东西带出去。"""
    from ojw.agents import assembly

    assert assembly.GATE_KEYS
    for key in assembly.GATE_KEYS:
        assert key.startswith("DEPLOYFIX_"), key



def test_server_id_is_unique_per_project_root():
    """每个项目一个 `server_id` —— 否则后注册的会静默复用先注册的那份配置。

    实测（2026-11-30）：同一批里连着注册两个不同 `--project-root`，
    第二个返回 `Ok`，但 `get_mcp_server_config` 拿到的 args 仍是第一个项目。
    表现是整批评测 18 个场景全在改第一个场景的目录。
    """
    pytest.importorskip("openjiuwen", reason="装配判据要真的 openjiuwen；没装算 SKIP 不算通过")
    from ojw.agents import assembly

    a = assembly.server_config("x", "D:/tmp/proj-a")
    b = assembly.server_config("x", "D:/tmp/proj-b")
    same = assembly.server_config("x", "D:/tmp/proj-a")
    assert a.server_id != b.server_id, "不同项目必须不同 server_id"
    assert a.server_id == same.server_id, "同一项目要稳定，否则每次 builD 都新建一份"
    assert a.server_name == b.server_name == "deployfix", "对外的 server_name 不变（工具名前缀依赖它）"


def test_server_id_without_project_is_the_bare_name():
    """没有项目根时退回裸名 —— 那是「进程级唯一」的语义，不该凭空造后缀。"""
    pytest.importorskip("openjiuwen", reason="装配判据要真的 openjiuwen；没装算 SKIP 不算通过")
    from ojw.agents import assembly

    assert assembly.server_config("x", "").server_id == assembly.MCP_SERVER_NAME
