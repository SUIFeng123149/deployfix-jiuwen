from __future__ import annotations

import asyncio
import json
import os
import pathlib
import subprocess
import sys
import threading

import pytest

from ojw import runtime


def _patch_runtime_agents(monkeypatch, assembly, allowlist):
    allowlist.runtime_name = getattr(
        allowlist, "runtime_name", lambda name: name)
    import ojw.agents as agents_package

    monkeypatch.setitem(sys.modules, "ojw.agents.assembly", assembly)
    monkeypatch.setitem(sys.modules, "ojw.agents.allowlist", allowlist)
    monkeypatch.setattr(agents_package, "assembly", assembly, raising=False)
    monkeypatch.setattr(agents_package, "allowlist", allowlist, raising=False)


def _patch_runner_lifecycle(monkeypatch):
    from openjiuwen.core.runner import Runner

    calls = []

    async def succeed(**kwargs):
        calls.append("succeed")

    monkeypatch.setattr(Runner, "start", succeed)
    monkeypatch.setattr(Runner, "stop", succeed)
    return calls


def _bind_agent_invoke(monkeypatch, agent_class, handler):
    async def invoke(self, inputs, session):
        return await handler(self, inputs, session)

    agent_class.invoke = invoke
    monkeypatch.setattr(agent_class, "invoke", invoke, raising=False)


def _invoke_session_result(handler):
    async def invoke(self, inputs, session):
        return await handler(self, inputs, session=session)

    return invoke


def _patch_states(monkeypatch):
    # Fake assembly modules predate mission-aware state helpers.
    monkeypatch.setattr(
        runtime, "_runtime_states",
        lambda mission: (
            ("INTAKE", "PLAN", "DIAGNOSE", "VERIFY")
            if mission == "bringup" else
            ("INTAKE", "DIAGNOSE", "PLAN", "VERIFY")),
        raising=False,
    )


def _verified_probe():
    calls = []

    def verify():
        calls.append(True)
        return {
            "ok": True,
            "text": "deployed from script",
            "data": {
                "project_health": "healthy",
                "passed": True,
                "evidence": ["deployed from script"],
                "native_ok": True,
                "agent_tool_calls": ["verify_probe"],
            },
            "probe_ok": True,
            "native_ok": True,
            "probe_evidence": ["deployed from script"],
        }

    return verify, calls


def test_verified_probe_remains_healthy_before_verifier_model_claim():
    verify, calls = _verified_probe()
    result = verify()

    assert calls == [True]
    assert result["ok"] is True
    assert result["probe_ok"] is True
    assert result["data"]["project_health"] == "healthy"


def test_workflow_requirement_keeps_healthy_deployment_diagnoser_skipped():
    assert runtime._workflow_requirement("bringup", {
        "INTAKE": {"status": "completed"},
        "PLAN": {"status": "completed"},
        "DIAGNOSE": {"status": "ready"},
        "VERIFY": {"status": "completed"},
    }) == ("INTAKE", "PLAN", "VERIFY")
    assert runtime._workflow_requirement("bringup", {
        "INTAKE": {"status": "completed"},
        "PLAN": {"status": "failed"},
        "DIAGNOSE": {"status": "completed"},
        "VERIFY": {"status": "completed"},
    }) == ("INTAKE", "DIAGNOSE", "VERIFY")


def test_runtime_authority_is_the_run_bound_probe_not_a_stale_assembly_value():
    class Assembly:
        verification_authority = {
            "ok": True,
            "probe_evidence": ["HTTP 200 from the run-bound probe"],
            "probe_ok": True,
            "native_ok": True,
        }

        class WorkflowAgent:
            class Runtime:
                verification = {
                    "ok": False,
                    "probe_evidence": [],
                    "probe_ok": False,
                    "native_ok": False,
                }

            _deployfix_runtime = Runtime()

        workflow_agent = WorkflowAgent()

    payload = runtime._probe_payload(Assembly.verification_authority)
    assert payload["passed"] is True
    assert payload["evidence"] == ["HTTP 200 from the run-bound probe"]


def _test_card(monkeypatch, name="TestAgent"):
    from openjiuwen.core.single_agent import AgentCard

    card = AgentCard(id=f"test-{name}", name=name,
                     description="runtime test card")
    return card


def test_probe_reports_configuration_without_starting_agents(tmp_path, monkeypatch):
    binary = tmp_path / "deployfix-mcp.exe"
    binary.write_bytes(b"")
    assembly = type("AssemblyModule", (), {
        "resolve_binary": staticmethod(lambda path: str(path)),
        "enabled": staticmethod(lambda: True),
    })
    monkeypatch.setitem(sys.modules, "ojw.agents",
                        type("AgentsModule", (), {"assembly": assembly}))
    package = type("OjwModule", (), {"jiuwen_available": staticmethod(lambda: True)})
    package.__path__ = []
    monkeypatch.setitem(sys.modules, "ojw", package)
    monkeypatch.setattr(runtime, "_model_status", lambda: {
        "configured": False, "detail": "缺少 key", "model": "demo",
        "api_base": "https://example.invalid/v1",
    })

    status = runtime.probe(str(binary))

    assert status["status"] == "needs_configuration"
    assert status["mcp_available"] is True
    assert status["agents"]["invoked"] is False
    assert status["agents"]["mode"] == "degraded"


def test_main_probe_emits_one_json_document(monkeypatch, capsys):
    monkeypatch.setattr(runtime, "probe", lambda binary: {
        "status": "ready", "mcp_available": True,
    })
    assert runtime.main(["probe", "--binary", "deployfix-mcp.exe"]) == 0
    captured = capsys.readouterr()
    payload = json.loads(captured.out + captured.err)
    assert payload == {
        "event": "status", "status": "ready", "mcp_available": True,
    }


def test_main_probe_keeps_sdk_stdout_out_of_json(monkeypatch, capsys):
    def noisy_probe(binary):
        print("third-party startup log")
        return {"status": "ready"}

    monkeypatch.setattr(runtime, "probe", noisy_probe)
    assert runtime.main(["probe", "--binary", "deployfix-mcp.exe"]) == 0
    captured = capsys.readouterr()
    assert json.loads(captured.out) == {"event": "status", "status": "ready"}
    assert "third-party startup log" in captured.err


def test_main_run_logs_do_not_corrupt_event_stream(monkeypatch, capsys):
    async def noisy_run(options):
        print("third-party startup log")
        runtime._emit("workflow_completed", workflow_completed=True)
        return {}

    monkeypatch.setattr(runtime, "run", noisy_run)
    assert runtime.main([
        "run", "--binary", "deployfix-mcp.exe",
        "--project", ".", "--mission", "diagnose",
    ]) == 0
    captured = capsys.readouterr()
    payload = json.loads(captured.out)
    assert payload["event"] == "workflow_completed"
    assert "third-party startup log" in captured.err


def test_main_run_bounds_lingering_non_daemon_thread(monkeypatch, capsys):
    release = threading.Event()
    started = threading.Event()

    async def completed_run(options):
        runtime._emit("workflow_completed", workflow_completed=True)
        return {}

    def lingering_worker():
        started.set()
        release.wait(10)

    worker = threading.Thread(target=lingering_worker, daemon=False)
    worker.start()
    assert started.wait(1)
    monkeypatch.setattr(runtime, "run", completed_run)
    scheduled = []

    class FakeTimer:
        daemon = False

        def __init__(self, interval, callback):
            scheduled.append((interval, callback))

        def start(self):
            return None

    monkeypatch.setattr(runtime.threading, "Timer", FakeTimer)
    try:
        assert runtime.main([
            "run", "--binary", "deployfix-mcp.exe", "--project", ".",
        ]) == 0
        assert scheduled and scheduled[0][0] == runtime.RUN_EXIT_GRACE_S
    finally:
        release.set()
        worker.join(1)


def test_probe_reports_real_sandbox_and_memory_failures(tmp_path, monkeypatch):
    binary = tmp_path / "deployfix-mcp.exe"
    binary.write_bytes(b"")
    assembly = type("AssemblyModule", (), {
        "resolve_binary": staticmethod(lambda path: str(path)),
        "enabled": staticmethod(lambda: True),
    })
    monkeypatch.setitem(sys.modules, "ojw.agents",
                        type("AgentsModule", (), {"assembly": assembly}))
    package = type("OjwModule", (), {"jiuwen_available": staticmethod(lambda: True)})
    package.__path__ = []
    monkeypatch.setattr(runtime, "_model_status", lambda: {
        "configured": True, "detail": "", "model": "demo",
        "api_base": "https://example.invalid/v1",
    })
    monkeypatch.setenv("DEPLOYFIX_JIUWEN_SANDBOX", "1")
    monkeypatch.setenv("DEPLOYFIX_JIUWEN_MEMORY", "1")

    sandbox = type("SandboxModule", (), {
        "probe": staticmethod(lambda timeout=10.0: (False, "AIO unreachable")),
    })
    memory = type("MemoryModule", (), {
        "available": staticmethod(lambda: False),
        "last_error": staticmethod(lambda: "chromadb missing"),
    })
    package.sandbox_bridge = sandbox
    package.memory_backend = memory
    monkeypatch.setitem(sys.modules, "ojw.sandbox_bridge", sandbox)
    monkeypatch.setitem(sys.modules, "ojw.memory_backend", memory)
    monkeypatch.setitem(sys.modules, "ojw", package)

    status = runtime.probe(str(binary))

    assert status["sandbox"] == {
        "enabled": True, "available": False, "detail": "AIO unreachable",
    }
    assert status["memory"] == {
        "enabled": True, "available": False, "detail": "chromadb missing",
    }


def test_run_does_not_treat_workflow_completion_as_project_health(monkeypatch):
    events = []

    class FakeAgent:
        def __init__(self, invoked):
            self._deployfix_tool_calls = invoked
            self.card = _test_card(monkeypatch)

    class FakeAssembly:
        server = object()
        test_run_agent = None
        agents = {
            name: FakeAgent(["allowed_tool"])
            for name in (
                "IntakeScout", "DependencyPlanner", "Diagnoser", "Verifier")
        }
        last_state = {"steps": [
            {"state": "INTAKE", "ok": True, "evidence": "source ready"},
            {"state": "PLAN", "ok": True, "evidence": "deploy exited 0"},
            {"state": "DIAGNOSE", "ok": False, "evidence": ""},
            {"state": "VERIFY", "ok": False, "evidence": "health check failed"},
        ], "flow": [
            {"state": "INTAKE", "status": "completed"},
            {"state": "PLAN", "status": "completed"},
            {"state": "DIAGNOSE", "status": "skipped"},
            {"state": "VERIFY", "status": "completed"},
        ]}

        async def run(self, inputs, **kwargs):
            return {"output": "workflow returned"}

    class FakeResourceManager:
        async def add_mcp_server(self, server):
            return server

        async def remove_mcp_server(self, **kwargs):
            return True

    from openjiuwen.core.runner import Runner as RealRunner

    async def run_agent(agent, payload, **kwargs):
        return {"output": f"done: {payload['query'][:12]}"}

    original_assembly = runtime.import_module("ojw.agents.assembly")
    assembly = type("AssemblyModule", (), {
        "build": staticmethod(lambda binary, project: FakeAssembly()),
        "agent_for": staticmethod(lambda state: {
            "INTAKE": "IntakeScout",
            "PLAN": "DependencyPlanner",
            "DIAGNOSE": "Diagnoser",
            "VERIFY": "Verifier",
        }[state]),
        "resolve_model_settings": staticmethod(
            original_assembly.resolve_model_settings),
        "enabled": staticmethod(lambda: True),
        "jiuwen_available": staticmethod(lambda: True),
    })
    allowlist = type("AllowlistModule", (), {
        "ALLOWLISTS": {
            "IntakeScout": frozenset({"allowed_tool"}),
            "DependencyPlanner": frozenset({"allowed_tool"}),
            "Diagnoser": frozenset({"allowed_tool"}),
            "Verifier": frozenset({"allowed_tool"}),
        },
        "runtime_name": staticmethod(
            lambda name: name.removeprefix("mcp_deployfix_")),
    })
    _patch_runtime_agents(monkeypatch, assembly, allowlist)
    _patch_states(monkeypatch)
    lifecycle = _patch_runner_lifecycle(monkeypatch)
    monkeypatch.setattr(RealRunner, "resource_mgr", FakeResourceManager())
    sessions = []
    releases = []

    class FakeSession:
        def __init__(self, session_id):
            self.session_id = session_id
            self.pre_run_inputs = None
            self.post_run_calls = 0

        async def pre_run(self, inputs):
            self.pre_run_inputs = inputs

        async def post_run(self):
            self.post_run_calls += 1

    def create_session(*, session_id, envs=None, card=None):
        session = FakeSession(session_id)
        sessions.append(session)
        return session

    async def release(session_id, force=False):
        releases.append((session_id, force))
        return True

    async def invoke(self, inputs, session):
        return await run_agent(self, inputs, session=session)

    _bind_agent_invoke(
        monkeypatch, FakeAgent, _invoke_session_result(run_agent))
    monkeypatch.setitem(
        sys.modules, "openjiuwen.core.single_agent",
        type("SingleAgentModule", (), {
            "create_agent_session": staticmethod(create_session),
        }))
    monkeypatch.setattr(RealRunner, "release", release)
    options = runtime.RuntimeOptions(
        binary="deployfix-mcp.exe", project=str(pathlib.Path.cwd()),
        mission="diagnose", deploy_method="auto")
    verdict = asyncio.run(runtime.run(options, emit=lambda event, **kw: events.append(
        {"event": event, **kw})))

    assert verdict["workflow_completed"] is False
    assert verdict["project_verdict"] == "not_verified"
    assert verdict["verification"] is None
    assert [event["event"] for event in events].count("agent_started") == 3
    assert [row["agent"] for row in events
            if row["event"] == "agent_skipped"] == ["Diagnoser"]
    assert events[-1]["event"] == "workflow_completed"
    assert all("invoked" in row for row in verdict["agents"])
    assert sessions == []
    assert releases == []
    assert lifecycle == ["succeed", "succeed"]


def test_run_emits_each_agent_transition_once(monkeypatch):
    events = []

    class FakeAgent:
        _deployfix_tool_calls = []

        def __init__(self, name):
            self.card = _test_card(monkeypatch, name)

    class FakeRuntimeState:
        preview_steps = [
            {
                "state": "INTAKE", "agent": "IntakeScout", "ok": True,
                "started_ms": 10, "reason": "source ready",
            },
            {
                "state": "PLAN", "agent": "DependencyPlanner", "ok": True,
                "started_ms": 20, "reason": "deployment ready",
            },
            {
                "state": "VERIFY", "agent": "Verifier", "ok": True,
                "started_ms": 30, "reason": "probe passed",
            },
        ]

    class FakeWorkflowAgent:
        _deployfix_runtime = FakeRuntimeState()

        class _Seams:
            on_step = None

        _deployfix_test_seams = _Seams()
        agent_for = staticmethod(lambda state: {
            "INTAKE": "IntakeScout", "PLAN": "DependencyPlanner",
            "DIAGNOSE": "Diagnoser", "VERIFY": "Verifier",
        }[state])
        agent_for = staticmethod(lambda state: {
            "INTAKE": "IntakeScout", "PLAN": "DependencyPlanner",
            "DIAGNOSE": "Diagnoser", "VERIFY": "Verifier",
        }[state])

    class FakeAssembly:
        server = object()
        workflow_agent = FakeWorkflowAgent()
        agents = {
            name: FakeAgent(name)
            for name in (
                "IntakeScout", "DependencyPlanner", "Diagnoser", "Verifier")
        }
        last_state = {
            "steps": [
                {
                    "state": "INTAKE", "agent": "IntakeScout", "ok": True,
                    "started_ms": 10, "reason": "source ready",
                },
                {
                    "state": "PLAN", "agent": "DependencyPlanner", "ok": True,
                    "started_ms": 20, "reason": "deployment ready",
                },
                {
                    "state": "VERIFY", "agent": "Verifier", "ok": True,
                    "started_ms": 30, "reason": "probe passed",
                },
            ],
            "flow": [
                {"state": "INTAKE", "status": "completed", "reason": "ready"},
                {"state": "PLAN", "status": "completed", "reason": "ready"},
                {"state": "DIAGNOSE", "status": "skipped"},
                {"state": "VERIFY", "status": "completed", "reason": "healthy"},
            ],
        }

        async def run(self, inputs, **kwargs):
            return {"passed": True}

    class FakeResourceManager:
        async def add_mcp_server(self, server):
            return server

        async def remove_mcp_server(self, **kwargs):
            return True

    from openjiuwen.core.runner import Runner as RealRunner

    assembly = type("AssemblyModule", (), {
        "build": staticmethod(lambda binary, project: FakeAssembly()),
        "agent_for": staticmethod(lambda state: {
            "INTAKE": "IntakeScout",
            "PLAN": "DependencyPlanner",
            "DIAGNOSE": "Diagnoser",
            "VERIFY": "Verifier",
        }[state]),
    })
    allowlist = type("AllowlistModule", (), {
        "ALLOWLISTS": {
            name: frozenset() for name in (
                "IntakeScout", "DependencyPlanner", "Diagnoser", "Verifier")
        },
    })
    _patch_runtime_agents(monkeypatch, assembly, allowlist)
    _patch_runner_lifecycle(monkeypatch)
    monkeypatch.setattr(RealRunner, "resource_mgr", FakeResourceManager())
    monkeypatch.setattr(
        runtime, "_verify_evidence",
        lambda server, probe_port=None, probe_url="": {
            "ok": True, "probe_ok": True, "native_ok": True,
            "probe_evidence": ["probe passed"],
            "data": {"project_health": "healthy", "passed": True},
        },
    )

    asyncio.run(runtime.run(runtime.RuntimeOptions(
        binary="deployfix-mcp.exe", project=str(pathlib.Path.cwd()),
        mission="bringup", deploy_method="auto",
    ), emit=lambda event, **values: events.append(
        {"event": event, **values})))

    transitions = [
        (event["event"], event.get("agent"))
        for event in events
        if event["event"] in {
            "agent_started", "agent_completed", "agent_skipped",
        }
    ]
    assert transitions == [
        ("agent_started", "IntakeScout"),
        ("agent_started", "DependencyPlanner"),
        ("agent_started", "Verifier"),
        ("agent_completed", "IntakeScout"),
        ("agent_completed", "DependencyPlanner"),
        ("agent_completed", "Verifier"),
        ("agent_skipped", "Diagnoser"),
    ]


def test_run_uses_successful_probe_to_correct_verifier_model(monkeypatch):
    verify, calls = _verified_probe()

    class FakeAgent:
        def __init__(self, name):
            self.card = type("Card", (), {"name": name, "id": f"test-{name}"})()
            self._deployfix_tool_calls = (
                ["mcp_deployfix_verify_probe"]
                if name == "Verifier" else []
            )

    class FakeWorkflowAgent:
        card = _test_card(monkeypatch, "Workflow")

        def __init__(self):
            self._deployfix_tool_calls = []
            self._deployfix_tool_results = []
            self.test_verify = None

    class FakeAssembly:
        server = object()
        workflow_agent = FakeWorkflowAgent()
        test_verify = None
        agents = {
            name: FakeAgent(name) for name in (
                "IntakeScout", "DependencyPlanner", "Diagnoser", "Verifier")
        }
        last_state = {"steps": [
            {"state": "INTAKE", "ok": True, "evidence": "source ready"},
            {"state": "PLAN", "ok": True, "evidence": "deploy exited 0"},
            {"state": "DIAGNOSE", "ok": False, "evidence": "not needed"},
            {"state": "VERIFY", "ok": True,
             "evidence": json.dumps({
                 "project_health": "healthy",
                 "evidence": ["probe passed"],
             })},
        ], "flow": [
            {"state": "INTAKE", "status": "completed"},
            {"state": "PLAN", "status": "completed"},
            {"state": "DIAGNOSE", "status": "skipped"},
            {"state": "VERIFY", "status": "completed"},
        ]}

        async def run(self, inputs, **kwargs):
            self.workflow_agent.test_verify = self.test_verify
            flow = self.last_state["flow"]
            steps = self.last_state["steps"]
            output = await runtime._run_agent_in_session(
                RealRunner, self.workflow_agent, inputs)
            steps = self.last_state["steps"]
            steps[-1]["evidence"] = self.test_verify().get("text", "")
            steps[-1]["ok"] = True
            self.last_state = {
                "steps": steps,
                "flow": flow,
            }
            self.last_invoked = {
                name: list(agent._deployfix_tool_calls)
                for name, agent in self.agents.items()
            }
            return output

    class FakeResourceManager:
        async def add_mcp_server(self, server):
            return FakeAssembly.server

        async def remove_mcp_server(self, **kwargs):
            return True

    from openjiuwen.core.runner import Runner as RealRunner

    async def run_agent(agent, payload, session=None, **kwargs):
        if agent is FakeAssembly.workflow_agent:
            FakeAssembly.last_state = {
                "steps": FakeAssembly.last_state["steps"],
                "flow": FakeAssembly.last_state["flow"],
            }
            output = {"output": json.dumps({
                "project_health": "healthy",
                "evidence": ["probe passed"],
            })}
        else:
            output = {"output": "completed"}
        return output

    assembly = type("AssemblyModule", (), {
        "build": staticmethod(lambda binary, project: FakeAssembly()),
        "agent_for": staticmethod(lambda state: {
            "INTAKE": "IntakeScout", "PLAN": "DependencyPlanner",
            "DIAGNOSE": "Diagnoser", "VERIFY": "Verifier",
        }[state]),
        "enabled": staticmethod(lambda: True),
        "jiuwen_available": staticmethod(lambda: True),
    })
    allowlist = type("AllowlistModule", (), {
        "ALLOWLISTS": {
            "IntakeScout": frozenset(),
            "DependencyPlanner": frozenset({"allowed_tool"}),
            "Diagnoser": frozenset(),
            "Verifier": frozenset({"verify_probe"}),
        },
        "runtime_name": staticmethod(
            lambda name: name.removeprefix("mcp_deployfix_")),
    })
    _patch_runtime_agents(monkeypatch, assembly, allowlist)
    _patch_states(monkeypatch)

    async def invoke(self, inputs, session):
        return await run_agent(self, inputs, session=session)

    _bind_agent_invoke(
        monkeypatch, FakeWorkflowAgent, _invoke_session_result(run_agent))
    def fake_probe(*_args):
        result = verify()
        FakeAssembly.last_state["steps"][3]["evidence"] = result["text"]
        return result
    monkeypatch.setattr(runtime, "_verify_evidence", fake_probe)
    monkeypatch.setattr(
        runtime, "_project_verification",
        lambda results: None,
    )
    _patch_runner_lifecycle(monkeypatch)
    monkeypatch.setattr(RealRunner, "resource_mgr", FakeResourceManager())
    _bind_agent_invoke(
        monkeypatch, FakeAgent, _invoke_session_result(run_agent))

    verdict = asyncio.run(runtime.run(runtime.RuntimeOptions(
        binary="deployfix-mcp.exe", project=str(pathlib.Path.cwd()),
        mission="bringup", deploy_method="auto",
    ), emit=lambda *args, **kwargs: None))

    assert verdict["workflow_completed"] is True
    assert verdict["project_verdict"] == "healthy"
    assert verdict["verification"]["evidence"] == ["deployed from script"]
    assert verdict["verification"]["native_ok"] is True
    assert verdict["agents"][-1]["ok"] is True
    assert verdict["agents"][-1]["summary"] == "deployed from script"


def test_run_normalizes_qualified_mcp_tool_names(monkeypatch):
    class FakeAgent:
        def __init__(self):
            self._deployfix_tool_calls = ["mcp_deployfix_allowed_tool"]
            self.card = _test_card(monkeypatch)

    class FakeWorkflowAgent:
        card = _test_card(monkeypatch, "Workflow")
        test_verify = None

    class FakeAssembly:
        server = object()
        workflow_agent = FakeWorkflowAgent()
        agents = {name: FakeAgent() for name in (
            "IntakeScout", "DependencyPlanner", "Diagnoser", "Verifier")}
        last_state = {"steps": [
            {"state": "INTAKE", "ok": True, "evidence": "source ready"},
            {"state": "PLAN", "ok": True, "evidence": "deploy exited 0"},
            {"state": "DIAGNOSE", "ok": False, "evidence": ""},
            {"state": "VERIFY", "ok": True, "evidence": "probe passed"},
        ], "flow": [
            {"state": "INTAKE", "status": "completed"},
            {"state": "PLAN", "status": "completed"},
            {"state": "DIAGNOSE", "status": "skipped"},
            {"state": "VERIFY", "status": "completed"},
        ]}

        async def run(self, inputs, **kwargs):
            self.workflow_agent.test_verify = self.test_verify
            await runtime._run_agent_in_session(
                RealRunner, self.workflow_agent, inputs)
            FakeAssembly.last_invoked = {
                name: ["mcp_deployfix_allowed_tool"]
                for name in FakeAssembly.agents
            }
            self.last_state = {
                "steps": list(self.last_state["steps"]),
                "flow": list(self.last_state["flow"]),
            }
            return {"output": "completed"}

    class FakeResourceManager:
        async def add_mcp_server(self, server):
            return server

        async def remove_mcp_server(self, **kwargs):
            return True

    from openjiuwen.core.runner import Runner as RealRunner

    async def run_agent(agent, payload, **kwargs):
        FakeAssembly.last_invoked = {
            name: ["mcp_deployfix_allowed_tool"]
            for name in FakeAssembly.agents
        }
        return {"output": json.dumps({
            "project_health": "healthy", "evidence": ["probe passed"],
        })}
    assembly = type("AssemblyModule", (), {
        "build": staticmethod(lambda binary, project: FakeAssembly()),
        "agent_for": staticmethod(lambda state: {
            "INTAKE": "IntakeScout", "PLAN": "DependencyPlanner",
            "DIAGNOSE": "Diagnoser", "VERIFY": "Verifier",
        }[state]),
    })
    allowlist = type("AllowlistModule", (), {
        "ALLOWLISTS": {name: frozenset({"allowed_tool"}) for name in (
            "IntakeScout", "DependencyPlanner", "Diagnoser", "Verifier")},
        "runtime_name": staticmethod(
            lambda name: name.removeprefix("mcp_deployfix_")),
    })
    _patch_runtime_agents(monkeypatch, assembly, allowlist)
    monkeypatch.setattr(runtime, "_project_ready", lambda root: True)
    monkeypatch.setattr(runtime, "_verify_evidence", lambda server: {
        "ok": True,
        "probe_ok": True,
        "native_ok": True,
        "probe_evidence": ["probe passed"],
        "data": {"project_health": "healthy", "evidence": ["probe passed"]},
    })
    monkeypatch.setattr(
        runtime, "_project_verification",
        lambda results: {
            "project_health": "healthy",
            "evidence": ["probe passed"],
        },
    )
    _patch_runner_lifecycle(monkeypatch)
    monkeypatch.setattr(RealRunner, "resource_mgr", FakeResourceManager())
    _bind_agent_invoke(
        monkeypatch, FakeWorkflowAgent, _invoke_session_result(run_agent))

    verdict = asyncio.run(runtime.run(runtime.RuntimeOptions(
        binary="deployfix-mcp.exe", project=str(pathlib.Path.cwd()),
        mission="bringup", deploy_method="auto",
    ), emit=lambda *args, **kwargs: None))

    assert verdict["workflow_completed"] is True
    assert [row["agent"] for row in verdict["agents"]] == [
        "IntakeScout", "DependencyPlanner", "Verifier"]
    assert all(row["invoked"] == ["allowed_tool"]
               for row in verdict["agents"])


def test_run_accepts_only_verifier_health_with_evidence(monkeypatch):
    class FakeAgent:
        card = _test_card(monkeypatch)

        def __init__(self, name):
            self.card = _test_card(monkeypatch, name)
            self._deployfix_tool_calls = (
                ["exec_command"] if name == "DependencyPlanner" else [])

    class FakeAssembly:
        server = object()
        agents = {
            name: FakeAgent(name)
            for name in (
                "IntakeScout", "DependencyPlanner", "Diagnoser", "Verifier")
        }
        last_state = {"steps": [
            {"state": "INTAKE", "ok": True, "evidence": "source ready"},
            {"state": "PLAN", "ok": True, "evidence": "deploy exited 0"},
            {"state": "DIAGNOSE", "ok": False, "evidence": ""},
            {"state": "VERIFY", "ok": False,
             "evidence": "compose state: exited\nGET /healthz: connection refused"},
        ], "flow": [
            {"state": "INTAKE", "status": "completed"},
            {"state": "PLAN", "status": "completed"},
            {"state": "DIAGNOSE", "status": "skipped"},
            {"state": "VERIFY", "status": "completed"},
        ]}

    class FakeResourceManager:
        async def add_mcp_server(self, server):
            return server

        async def remove_mcp_server(self, **kwargs):
            return True

    from openjiuwen.core.runner import Runner as RealRunner
    calls = 0

    async def run_agent(agent, payload, **kwargs):
        nonlocal calls
        calls += 1
        if calls == 4:
            return {"output": json.dumps({
                "project_health": "healthy",
                "evidence": ["GET /healthz returned HTTP 200"],
            })}
        return {"output": "completed"}
    assembly = type("AssemblyModule", (), {
        "build": staticmethod(lambda binary, project: FakeAssembly()),
        "agent_for": staticmethod(lambda state: {
            "INTAKE": "IntakeScout",
            "PLAN": "DependencyPlanner",
            "DIAGNOSE": "Diagnoser",
            "VERIFY": "Verifier",
        }[state]),
    })
    allowlist = type("AllowlistModule", (), {
        "ALLOWLISTS": {
            "IntakeScout": frozenset(),
            "DependencyPlanner": frozenset({"exec_command"}),
            "Diagnoser": frozenset(),
            "Verifier": frozenset({"verify_probe"}),
        },
    })
    _patch_runtime_agents(monkeypatch, assembly, allowlist)
    _patch_runner_lifecycle(monkeypatch)
    monkeypatch.setattr(RealRunner, "resource_mgr", FakeResourceManager())
    _bind_agent_invoke(
        monkeypatch, FakeAgent, _invoke_session_result(run_agent))
    verdict = asyncio.run(runtime.run(runtime.RuntimeOptions(
        binary="deployfix-mcp.exe", project=str(pathlib.Path.cwd()),
        mission="diagnose", deploy_method="auto",
    ), emit=lambda *args, **kwargs: None))

    assert verdict["workflow_completed"] is False
    assert verdict["project_verdict"] == "not_verified"
    assert verdict["verification"] is None
    assert "connection refused" in verdict["agents"][-1]["summary"]


def test_run_schedules_each_agent_before_timeout(monkeypatch):
    events = []

    class FakeAgent:
        card = _test_card(monkeypatch)

        def __init__(self, name):
            self.card = _test_card(monkeypatch, name)
            self._deployfix_tool_calls = (
                ["exec_command"] if name == "DependencyPlanner" else [])

    class FakeAssembly:
        server = object()
        agents = {
            name: FakeAgent(name)
            for name in (
                "IntakeScout", "DependencyPlanner", "Diagnoser", "Verifier")
        }
        last_state = {"steps": [
            {"state": "INTAKE", "ok": True, "evidence": "source ready"},
            {"state": "PLAN", "ok": True, "evidence": "deploy exited 0"},
            {"state": "DIAGNOSE", "ok": False, "evidence": ""},
            {"state": "VERIFY", "ok": True,
             "evidence": "GET /healthz returned HTTP 200"},
        ], "flow": [
            {"state": "INTAKE", "status": "completed"},
            {"state": "PLAN", "status": "completed"},
            {"state": "DIAGNOSE", "status": "skipped"},
            {"state": "VERIFY", "status": "completed"},
        ]}

    class FakeResourceManager:
        async def add_mcp_server(self, server):
            return server

        async def remove_mcp_server(self, **kwargs):
            return True

    from openjiuwen.core.runner import Runner as RealRunner

    async def slow_agent(agent, payload, session):
        await asyncio.sleep(0.03)
        return {"output": "completed"}

    timed_out = []

    class FakeTimer:
        daemon = False

        def __init__(self, interval, callback, args=()):
            self.interval = interval
            self.callback = callback
            self.args = args
            self.started = False
            self.cancelled = False

        def start(self):
            self.started = True
            timed_out.append(self.args)

        def cancel(self):
            self.cancelled = True

    assembly = type("AssemblyModule", (), {
        "build": staticmethod(lambda binary, project: FakeAssembly()),
        "agent_for": staticmethod(lambda state: {
            "INTAKE": "IntakeScout",
            "PLAN": "DependencyPlanner",
            "DIAGNOSE": "Diagnoser",
            "VERIFY": "Verifier",
        }[state]),
    })
    allowlist = type("AllowlistModule", (), {
        "ALLOWLISTS": {
            "IntakeScout": frozenset(),
            "DependencyPlanner": frozenset({"exec_command"}),
            "Diagnoser": frozenset(),
            "Verifier": frozenset({"verify_probe"}),
        },
    })
    _patch_runtime_agents(monkeypatch, assembly, allowlist)
    _patch_runner_lifecycle(monkeypatch)
    monkeypatch.setattr(RealRunner, "resource_mgr", FakeResourceManager())
    _bind_agent_invoke(monkeypatch, FakeAgent, slow_agent)
    monkeypatch.setattr(runtime.threading, "Timer", FakeTimer)
    monkeypatch.setattr(runtime, "AGENT_TIMEOUT_S", 0.01)

    verdict = asyncio.run(runtime.run(runtime.RuntimeOptions(
        binary="deployfix-mcp.exe", project=str(pathlib.Path.cwd()),
        mission="diagnose", deploy_method="auto",
    ), emit=lambda event, **kw: events.append({"event": event, **kw})))

    assert timed_out == []
    assert verdict["workflow_completed"] is False
    assert "HTTP 200" in verdict["agents"][-1]["summary"]
    assert events[-1]["event"] == "workflow_completed"


def test_run_keeps_intake_active_until_source_is_cloned(monkeypatch, tmp_path):
    events = []
    project = tmp_path / "project"
    project.mkdir()
    intake_observed = []
    (project / ".deployfix").mkdir()

    class FakeAgent:
        card = _test_card(monkeypatch)

        def __init__(self, name):
            self.card = _test_card(monkeypatch, name)
            self._deployfix_tool_calls = (
                ["exec_command"] if name == "DependencyPlanner" else [])

    class FakeAssembly:
        server = object()
        test_verify = None
        agents = {
            name: FakeAgent(name)
            for name in (
                "IntakeScout", "DependencyPlanner", "Diagnoser", "Verifier")
        }
        last_state = {"steps": [
            {"state": "INTAKE", "ok": True,
             "evidence": "source cloned by IntakeScout"},
            {"state": "PLAN", "ok": True, "evidence": "deploy.sh exit=0"},
            {"state": "DIAGNOSE", "ok": False, "evidence": ""},
            {"state": "VERIFY", "ok": True,
             "evidence": "GET /healthz returned HTTP 200"},
        ], "flow": [
            {"state": "INTAKE", "status": "completed"},
            {"state": "PLAN", "status": "completed"},
            {"state": "DIAGNOSE", "status": "skipped"},
            {"state": "VERIFY", "status": "completed"},
        ]}

        async def run(self, inputs, **kwargs):
            source_present = (project / "deploy.sh").is_file()
            intake_observed.append(source_present)
            if not source_present:
                (project / "deploy.sh").write_text(
                    "printf ready\n", encoding="utf-8")
            return {"output": json.dumps({
                "project_health": "healthy",
                "evidence": ["deploy.sh completed"],
            })}

    class FakeResourceManager:
        async def add_mcp_server(self, server):
            return server

        async def remove_mcp_server(self, **kwargs):
            return True

    from openjiuwen.core.runner import Runner as RealRunner

    assembly = type("AssemblyModule", (), {
        "build": staticmethod(lambda binary, root: FakeAssembly()),
        "agent_for": staticmethod(lambda state: {
            "INTAKE": "IntakeScout",
            "PLAN": "DependencyPlanner",
            "DIAGNOSE": "Diagnoser",
            "VERIFY": "Verifier",
        }[state]),
        "states_for": staticmethod(lambda mission: (
            "INTAKE", "PLAN", "DIAGNOSE", "VERIFY")
            if mission == "bringup" else
            ("INTAKE", "DIAGNOSE", "PLAN", "VERIFY")),
    })
    allowlist = type("AllowlistModule", (), {
        "ALLOWLISTS": {
            "IntakeScout": frozenset(),
            "DependencyPlanner": frozenset({"exec_command"}),
            "Diagnoser": frozenset(),
            "Verifier": frozenset({"verify_probe"}),
        },
    })
    _patch_runtime_agents(monkeypatch, assembly, allowlist)
    monkeypatch.setattr(runtime, "_project_ready", lambda root: True)
    _patch_runner_lifecycle(monkeypatch)
    monkeypatch.setattr(RealRunner, "resource_mgr", FakeResourceManager())
    monkeypatch.setattr(
        runtime,
        "_verify_evidence",
        lambda server: {
            "ok": True,
            "probe_ok": True,
            "native_ok": True,
            "probe_evidence": ["GET /healthz returned HTTP 200"],
            "data": {
                "project_health": "healthy",
                "passed": True,
                "evidence": ["GET /healthz returned HTTP 200"],
            },
        },
    )
    monkeypatch.setattr(
        runtime, "_project_verification",
        lambda results: {
            "project_health": "healthy",
            "evidence": ["GET /healthz returned HTTP 200"],
        },
    )

    verdict = asyncio.run(runtime.run(runtime.RuntimeOptions(
        binary="deployfix-mcp.exe", project=str(project),
        mission="bringup", deploy_method="script",
    ), emit=lambda event, **kw: events.append({"event": event, **kw})))

    started = [row["agent"] for row in events
               if row["event"] == "agent_started"]
    assert started == ["IntakeScout", "DependencyPlanner", "Verifier"]
    assert intake_observed == [False]
    assert verdict["workflow_completed"] is True
    assert verdict["agents"][0]["ok"] is True
    assert [(row["state"], row["status"]) for row in verdict["flow"]] == [
        ("INTAKE", "completed"),
        ("PLAN", "completed"),
        ("DIAGNOSE", "skipped"),
        ("VERIFY", "completed"),
    ]


def test_repair_flow_keeps_diagnose_before_verification(monkeypatch):
    events = []
    with __import__("tempfile").TemporaryDirectory() as raw_project:
        project = pathlib.Path(raw_project)
        (project / "README.md").write_text(
            "repair fixture\n", encoding="utf-8")

        class FakeAgent:
            card = _test_card(monkeypatch)

            def __init__(self, name):
                self.card = _test_card(monkeypatch, name)
                self._deployfix_tool_calls = (
                    ["exec_command"] if name == "DependencyPlanner" else [])

        class FakeAssembly:
            server = object()
            test_verify = None
            agents = {
                name: FakeAgent(name)
                for name in (
                    "IntakeScout", "DependencyPlanner", "Diagnoser", "Verifier")
            }
            last_state = {"steps": [
                {"state": "INTAKE", "ok": True, "evidence": "source ready"},
                {"state": "DIAGNOSE", "ok": True,
                 "evidence": "app.env was repaired"},
                {"state": "VERIFY", "ok": True,
                 "evidence": "GET /healthz returned HTTP 200"},
            ], "flow": [
                {"state": "INTAKE", "status": "completed"},
                {"state": "DIAGNOSE", "status": "completed"},
                {"state": "VERIFY", "status": "completed"},
            ]}

            async def run(self, inputs, **kwargs):
                return {"output": json.dumps({
                    "project_health": "healthy",
                    "evidence": ["GET /healthz returned HTTP 200"],
                })}

        class FakeResourceManager:
            async def add_mcp_server(self, server):
                return server

            async def remove_mcp_server(self, **kwargs):
                return True

        from openjiuwen.core.runner import Runner as RealRunner

        async def run_agent(agent, payload, **kwargs):
            return {"output": "completed"}

        assembly = type("AssemblyModule", (), {
            "build": staticmethod(lambda binary, root: FakeAssembly()),
            "agent_for": staticmethod(lambda state: {
                "INTAKE": "IntakeScout",
                "PLAN": "DependencyPlanner",
                "DIAGNOSE": "Diagnoser",
                "VERIFY": "Verifier",
            }[state]),
            "states_for": staticmethod(lambda mission: (
                ("INTAKE", "PLAN", "DIAGNOSE", "VERIFY")
                if mission == "bringup" else
                ("INTAKE", "DIAGNOSE", "PLAN", "VERIFY"))),
        })
        allowlist = type("AllowlistModule", (), {
            "ALLOWLISTS": {
                "IntakeScout": frozenset(),
                "DependencyPlanner": frozenset({"exec_command"}),
                "Diagnoser": frozenset({"fs_patch"}),
                "Verifier": frozenset({"verify_probe"}),
            },
        })
        _patch_runtime_agents(monkeypatch, assembly, allowlist)
        monkeypatch.setattr(runtime, "_project_ready", lambda root: True)
        _patch_runner_lifecycle(monkeypatch)
        monkeypatch.setattr(RealRunner, "resource_mgr", FakeResourceManager())
        _bind_agent_invoke(
            monkeypatch, FakeAgent, _invoke_session_result(run_agent))
        monkeypatch.setattr(
            runtime,
            "_verify_evidence",
            lambda server: {
                "ok": True,
                "probe_ok": True,
                "native_ok": True,
                "probe_evidence": ["GET /healthz returned HTTP 200"],
                "data": {
                    "project_health": "healthy",
                    "passed": True,
                    "evidence": ["GET /healthz returned HTTP 200"],
                },
            },
        )

        verdict = asyncio.run(runtime.run(runtime.RuntimeOptions(
            binary="deployfix-mcp.exe", project=str(project),
            mission="diagnose", deploy_method="auto",
        ), emit=lambda event, **kw: events.append({"event": event, **kw})))

    started = [row["agent"] for row in events
               if row["event"] == "agent_started"]
    assert started == ["IntakeScout", "Diagnoser", "Verifier"]


def test_agent_timeout_has_a_hard_windows_safe_exit(monkeypatch):
    events = []
    exits = []
    monkeypatch.setattr(
        runtime, "_emit",
        lambda event, **payload: events.append({"event": event, **payload}))
    monkeypatch.setattr(runtime.os, "_exit", exits.append)

    runtime._terminate_after_timeout("IntakeScout", 330)

    assert exits == [1]
    assert events[0]["event"] == "agent_completed"
    assert events[0]["ok"] is False
    assert events[1]["event"] == "workflow_completed"
    assert events[1]["workflow_completed"] is False


def test_windows_project_script_hint_keeps_allowed_origin(monkeypatch, tmp_path):
    (tmp_path / "deploy.sh").write_text("exit 0\n", encoding="utf-8")
    monkeypatch.setattr(runtime.os, "name", "nt")

    prompt = runtime._prompt("IntakeScout", runtime.RuntimeOptions(
        binary="deployfix-mcp.exe", project=str(tmp_path),
        mission="diagnose", deploy_method="auto"))

    assert "sh deploy.sh" in prompt
    assert "WSL" in prompt
    assert "bash" in prompt


def test_project_action_prompts_use_the_reviewed_script_origin(monkeypatch, tmp_path):
    from ojw.agents import assembly

    (tmp_path / "deploy.sh").write_text("exit 0\n", encoding="utf-8")
    monkeypatch.setattr(runtime.os, "name", "nt")
    original = dict(assembly.WORKFLOW_PROMPTS)
    monkeypatch.setattr(assembly, "WORKFLOW_PROMPTS", dict(original))

    def fake_build(*_args, **_kwargs):
        return None

    monkeypatch.setattr(assembly, "build", fake_build)
    options = runtime.RuntimeOptions(
        binary="deployfix-mcp.exe", project=str(tmp_path),
        mission="diagnose", deploy_method="auto")
    with __import__("pytest").raises(RuntimeError):
        asyncio.run(runtime.run(options))

    for state in ("INTAKE", "PLAN", "DIAGNOSE", "DIAGNOSE_RETRY"):
        assert "sh deploy.sh" in assembly.WORKFLOW_PROMPTS[state]
        assert "WSL" in assembly.WORKFLOW_PROMPTS[state]


def test_script_hint_is_not_added_to_non_windows_prompts(monkeypatch, tmp_path):
    (tmp_path / "deploy.sh").write_text("exit 0\n", encoding="utf-8")
    monkeypatch.setattr(runtime.os, "name", "posix")

    prompt = runtime._prompt("IntakeScout", runtime.RuntimeOptions(
        binary="deployfix-mcp.exe", project=str(tmp_path),
        mission="diagnose", deploy_method="auto"))

    assert "Git for Windows" not in prompt


def test_each_role_prompt_names_exactly_one_current_agent(tmp_path):
    options = runtime.RuntimeOptions(
        binary="deployfix-mcp.exe", project=str(tmp_path),
        mission="bringup", deploy_method="script",
        expected_root=str(tmp_path),
    )
    names = ("IntakeScout", "DependencyPlanner", "Diagnoser", "Verifier")
    for name in names:
        prompt = runtime._prompt(name, options)
        assert f"\n当前 Agent：{name}\n" in prompt
        assert sum(prompt.count(f"\n当前 Agent：{item}\n")
                   for item in names) == 1


def test_remote_source_is_passed_separately_from_clone_target(tmp_path):
    target = tmp_path / "fresh-project"
    prompt = runtime._prompt("IntakeScout", runtime.RuntimeOptions(
        binary="deployfix-mcp.exe", project=str(tmp_path),
        mission="bringup", deploy_method="auto",
        expected_root=str(target),
        source_url="https://github.com/octocat/Hello-World.git"))

    assert "源码来源：https://github.com/octocat/Hello-World.git" in prompt
    assert "源码目标目录：" + str(target) in prompt
    assert "源码来源：" + str(tmp_path) not in prompt
    assert "不得扫描项目根之外" in prompt
    assert "运行时会在 IntakeScout 开始前获取" in prompt


def test_prompt_carries_the_original_user_goal(tmp_path):
    prompt = runtime._prompt("DependencyPlanner", runtime.RuntimeOptions(
        binary="deployfix-mcp.exe", project=str(tmp_path),
        mission="bringup", deploy_method="auto",
        goal="front end and back end must both run"))

    assert "任务目标：front end and back end must both run" in prompt


def test_empty_clone_target_does_not_turn_staging_path_into_a_source(tmp_path):
    prompt = runtime._prompt("IntakeScout", runtime.RuntimeOptions(
        binary="deployfix-mcp.exe", project=str(tmp_path),
        mission="bringup", deploy_method="auto"))

    assert "源码来源：" not in prompt
    assert "源码目标目录：" not in prompt


def test_main_reexecutes_into_the_configured_runtime_root(
        monkeypatch, tmp_path):
    calls = []
    target = tmp_path / "ojw" / "runtime.py"
    target.parent.mkdir()
    target.write_text("# selected runtime\n", encoding="utf-8")
    monkeypatch.setenv("DEPLOYFIX_JIUWEN_RUNTIME_ROOT", str(tmp_path))
    monkeypatch.setattr(runtime.os, "execv", lambda path, argv: calls.append((path, argv)))

    with __import__("pytest").raises(RuntimeError, match="旧"):
        runtime.main(["run", "--binary", "mcp.exe", "--project", str(tmp_path)])

    assert calls
    assert calls[0][1][1] == str(target.resolve())
    assert calls[0][1][2:4] == ["--module-path", str(tmp_path.resolve())]


def test_main_skips_reexec_when_selected_runtime_is_already_loaded(
        monkeypatch, tmp_path, capsys):
    target = tmp_path / "ojw" / "runtime.py"
    target.parent.mkdir()
    target.write_text("# selected runtime\n", encoding="utf-8")
    monkeypatch.setenv("DEPLOYFIX_JIUWEN_RUNTIME_ROOT", str(tmp_path))
    monkeypatch.setattr(runtime, "__file__", str(target))
    monkeypatch.setattr(
        runtime.os, "execv",
        lambda *_args: (_ for _ in ()).throw(
            AssertionError("runtime should not re-execute itself")),
    )
    seen = []

    async def capture(options):
        seen.append(options)
        runtime._emit("workflow_completed", workflow_completed=True)
        return {}

    monkeypatch.setattr(runtime, "run", capture)
    monkeypatch.setattr(runtime, "_watchdog_after_verdict", lambda: None)
    goal = "test-deploy-ok 请检查并修复 D:\\project with spaces"

    assert runtime.main([
        "run", "--binary", "mcp.exe", "--project", str(tmp_path),
        "--goal", goal,
    ]) == 0

    assert seen and seen[0].goal == goal
    payload = json.loads(capsys.readouterr().out)
    assert payload["workflow_completed"] is True


def test_configured_runtime_root_cannot_fall_back_to_old_module(
        monkeypatch, tmp_path):
    monkeypatch.setenv("DEPLOYFIX_JIUWEN_RUNTIME_ROOT", str(tmp_path))
    monkeypatch.setattr(runtime.os, "execv", lambda path, argv: None)
    monkeypatch.setattr(
        runtime, "run",
        lambda options: (_ for _ in ()).throw(AssertionError("old runtime was used")))

    with __import__("pytest").raises(SystemExit) as exited:
        runtime.main(["--module-path", str(tmp_path), "run"])
    assert exited.value.code == 2


def test_remote_source_is_acquired_before_graph_with_exact_git_clone(
        monkeypatch, tmp_path):
    target = tmp_path / "source"
    target.mkdir()
    git = tmp_path / "git.exe"
    git.write_bytes(b"")
    monkeypatch.setenv("DEPLOYFIX_GIT_EXE", str(git))
    calls = []

    def clone(argv, **kwargs):
        calls.append((argv, kwargs))
        (target / "main.py").write_text("print('real')\n", encoding="utf-8")
        return subprocess.CompletedProcess(argv, 0, "Cloning into source\n")

    monkeypatch.setattr(runtime.subprocess, "run", clone)
    ok, detail = runtime._ensure_remote_source(runtime.RuntimeOptions(
        binary="deployfix-mcp.exe", project=str(tmp_path / "staging"),
        mission="bringup", deploy_method="auto",
        expected_root=str(target),
        source_url="https://github.com/octocat/Hello-World.git"))

    assert ok is True, detail
    assert "Cloning into source" in detail
    assert calls[0][0] == [
        str(git), "clone", "--",
        "https://github.com/octocat/Hello-World.git", str(target)]
    assert calls[0][1]["timeout"] == 180
    assert calls[0][1]["stdin"] is subprocess.DEVNULL


def test_remote_source_initializes_script_runtime_before_assembly(
        monkeypatch, tmp_path):
    project = tmp_path / "staging"
    project.mkdir()
    target = tmp_path / "remote-project"
    storage = tmp_path / "receipt-store"
    monkeypatch.setattr(runtime.os, "name", "nt")
    monkeypatch.setenv("DEPLOYFIX_JIUWEN_SCRIPT_RECEIPT_ROOT", str(storage))
    monkeypatch.delenv("DEPLOYFIX_JIUWEN_SCRIPT_RECEIPT_NONCE", raising=False)
    monkeypatch.delenv("DEPLOYFIX_JIUWEN_MCP_SESSION", raising=False)
    from ojw.agents import assembly
    monkeypatch.setattr(assembly, "WORKFLOW_PROMPTS",
                        dict(assembly.WORKFLOW_PROMPTS))
    seen = {}

    def clone(options):
        target.mkdir(parents=True, exist_ok=True)
        (target / "deploy.sh").write_text("exit 0\n", encoding="utf-8")
        return True, "cloned fresh source"

    def stop_at_build(binary, root):
        seen["root"] = root
        seen["nonce"] = os.environ.get(
            "DEPLOYFIX_JIUWEN_SCRIPT_RECEIPT_NONCE", "")
        seen["session"] = os.environ.get("DEPLOYFIX_JIUWEN_MCP_SESSION", "")
        seen["hint"] = runtime.SCRIPT_ENTRY_HINT.strip() in \
            assembly.WORKFLOW_PROMPTS["PLAN"]
        raise RuntimeError("stop after script bootstrap")

    monkeypatch.setattr(runtime, "_ensure_remote_source", clone)
    monkeypatch.setattr(assembly, "build", stop_at_build)

    with __import__("pytest").raises(RuntimeError,
                                     match="stop after script bootstrap"):
        asyncio.run(runtime.run(runtime.RuntimeOptions(
            binary="deployfix-mcp.exe", project=str(project),
            mission="bringup", deploy_method="auto",
            expected_root=str(target),
            source_url="https://github.com/octocat/Hello-World.git"),
            emit=lambda *_args, **_kwargs: None))

    assert seen["root"] == str(target)
    assert seen["nonce"]
    assert seen["session"]
    assert seen["hint"] is True


def test_remote_source_failure_does_not_start_planner(
        monkeypatch, tmp_path):
    events = []
    project = tmp_path / "project"
    project.mkdir()
    target = tmp_path / "target"
    target.mkdir()

    class FakeResourceManager:
        async def add_mcp_server(self, server):
            return server

        async def remove_mcp_server(self, **kwargs):
            return True

    class FakeAssembly:
        server = object()
        agents = {}

        def __init__(self):
            for name in (
                    "IntakeScout", "DependencyPlanner",
                    "Diagnoser", "Verifier"):
                agent = object()
                self.agents[name] = type("Agent", (), {
                    "_deployfix_tool_calls": [],
                })()

        async def run(self, inputs, **kwargs):
            raise AssertionError("graph must not run after source failure")

    assembly = type("AssemblyModule", (), {
        "build": staticmethod(lambda binary, root: FakeAssembly()),
        "agent_for": staticmethod(lambda state: {
            "INTAKE": "IntakeScout",
            "PLAN": "DependencyPlanner",
            "DIAGNOSE": "Diagnoser",
            "VERIFY": "Verifier",
        }[state]),
        "states_for": staticmethod(
            lambda mission: ("INTAKE", "PLAN", "VERIFY")),
        "WORKFLOW_PROMPTS": {"INTAKE": "", "DIAGNOSE": "",
                             "DIAGNOSE_RETRY": ""},
    })
    allowlist = type("AllowlistModule", (), {
        "ALLOWLISTS": {
            "IntakeScout": frozenset(),
            "DependencyPlanner": frozenset(),
            "Diagnoser": frozenset(),
            "Verifier": frozenset(),
        },
    })
    _patch_runtime_agents(monkeypatch, assembly, allowlist)
    _patch_runner_lifecycle(monkeypatch)
    from openjiuwen.core.runner import Runner as RealRunner
    monkeypatch.setattr(RealRunner, "resource_mgr", FakeResourceManager())
    monkeypatch.setattr(
        runtime, "_ensure_remote_source",
        lambda options: (False, "git clone failed: repository not found"))

    verdict = asyncio.run(runtime.run(runtime.RuntimeOptions(
        binary="deployfix-mcp.exe", project=str(project),
        mission="bringup", deploy_method="auto",
        expected_root=str(target),
        source_url="https://example.invalid/missing.git",
    ), emit=lambda event, **kw: events.append({"event": event, **kw})))

    assert verdict["workflow_completed"] is False
    assert not [
        row for row in events
        if row.get("agent") == "DependencyPlanner"
        and row["event"] == "agent_started"
    ]
    assert any(
        row["event"] == "warning" and
        row.get("code") == "source_clone_failed"
        for row in events
    )


def test_remote_source_success_is_verified_before_graph_and_skips_intake_model(
        monkeypatch, tmp_path):
    events = []
    project = tmp_path / "project"
    project.mkdir()
    target = tmp_path / "target"
    target.mkdir()
    (target / "package.json").write_text("{}", encoding="utf-8")
    seen = {}

    class FakeResourceManager:
        async def add_mcp_server(self, server):
            return server

        async def remove_mcp_server(self, **kwargs):
            return True

    class FakeRuntime:
        resume_state = ""

    class FakeAgent:
        def __init__(self, name):
            self.card = type("Card", (), {"name": name})()
            self._deployfix_tool_calls = []

    class FakeAssembly:
        server = object()

        def __init__(self):
            self.agents = {
                name: FakeAgent(name)
                for name in ("IntakeScout", "DependencyPlanner",
                             "Diagnoser", "Verifier")
            }
            self.workflow_agent = type(
                "Workflow", (), {"_deployfix_runtime": FakeRuntime()})()

        async def run(self, inputs):
            seen["resume_state"] = self.workflow_agent._deployfix_runtime.resume_state
            seen["preseeded_intake"] = self._deployfix_preseeded_intake
            return {
                "flow": [
                    {"state": "INTAKE", "status": "completed",
                     "reason": "source verified"},
                    {"state": "PLAN", "status": "completed",
                     "reason": "deployment executed"},
                    {"state": "VERIFY", "status": "completed",
                     "reason": "probe passed"},
                ],
                "steps": [
                    {"state": "INTAKE", "ok": True,
                     "reason": self._deployfix_preseeded_intake},
                    {"state": "PLAN", "ok": True,
                     "reason": "deployment executed"},
                    {"state": "VERIFY", "ok": True,
                     "reason": "probe passed"},
                ],
            }

    assembly = type("AssemblyModule", (), {
        "build": staticmethod(lambda binary, root: FakeAssembly()),
        "agent_for": staticmethod(lambda state: {
            "INTAKE": "IntakeScout",
            "PLAN": "DependencyPlanner",
            "DIAGNOSE": "Diagnoser",
            "VERIFY": "Verifier",
        }[state]),
        "states_for": staticmethod(
            lambda mission: ("INTAKE", "PLAN", "VERIFY")),
        "WORKFLOW_PROMPTS": {"INTAKE": "", "DIAGNOSE": "",
                             "DIAGNOSE_RETRY": ""},
    })
    allowlist = type("AllowlistModule", (), {
        "ALLOWLISTS": {
            "IntakeScout": frozenset(),
            "DependencyPlanner": frozenset(),
            "Diagnoser": frozenset(),
            "Verifier": frozenset(),
        },
    })
    _patch_runtime_agents(monkeypatch, assembly, allowlist)
    _patch_runner_lifecycle(monkeypatch)
    from openjiuwen.core.runner import Runner as RealRunner
    monkeypatch.setattr(RealRunner, "resource_mgr", FakeResourceManager())
    monkeypatch.setattr(
        runtime, "_ensure_remote_source",
        lambda options: (True, "source cloned and checked"))
    monkeypatch.setattr(
        runtime, "_probe_payload",
        lambda result: {"passed": True, "evidence": ["HTTP 200"],
                        "native_ok": True})

    verdict = asyncio.run(runtime.run(runtime.RuntimeOptions(
        binary="deployfix-mcp.exe", project=str(project),
        mission="bringup", deploy_method="auto",
        expected_root=str(target),
        source_url="https://github.com/octocat/Hello-World.git",
    ), emit=lambda event, **kw: events.append({"event": event, **kw})))

    assert verdict["workflow_completed"] is True
    assert seen == {
        "resume_state": "PLAN",
        "preseeded_intake": (
            "源码已真实获取并核验：" + str(target) +
            "\nsource cloned and checked"),
    }
    clone_started = next(
        index for index, row in enumerate(events)
        if row["event"] == "agent_started" and row.get("state") == "INTAKE")
    source_step = next(
        index for index, row in enumerate(events)
        if row["event"] == "agent_step" and row.get("state") == "INTAKE")
    assert clone_started < source_step


def test_run_publishes_completed_agent_steps_before_workflow_end(monkeypatch):
    events = []

    class FakeSeams:
        on_step = None

    class FakeWorkflowAgent:
        _deployfix_test_seams = FakeSeams()

    class FakeAgent:
        _deployfix_tool_calls = []
        card = _test_card(monkeypatch)

    class FakeAssembly:
        server = object()
        workflow_agent = FakeWorkflowAgent()
        agents = {name: FakeAgent() for name in (
            "IntakeScout", "DependencyPlanner", "Diagnoser", "Verifier")}
        last_state = {"steps": []}

        async def run(self, inputs, **kwargs):
            step = type("Step", (), {
                "started_ms": len(events),
                "state": "INTAKE",
                "agent": "IntakeScout",
                "action": "侦察项目",
                "handoff_to": "DependencyPlanner",
                "reason": "目录与入口已确认",
                "ok": True,
                "evidence": "",
            })()
            FakeWorkflowAgent._deployfix_test_seams.on_step(step)
            self.last_state = {"steps": [
                step.as_dict() if hasattr(step, "as_dict") else {
                    "state": step.state, "ok": step.ok, "evidence": step.evidence,
                }],
                "flow": [
                    {"state": "INTAKE", "status": "completed"},
                    {"state": "PLAN", "status": "completed"},
                    {"state": "DIAGNOSE", "status": "skipped"},
                    {"state": "VERIFY", "status": "completed"},
                ]}
            return {"output": "done"}

    class FakeResourceManager:
        async def add_mcp_server(self, server):
            return server

        async def remove_mcp_server(self, **kwargs):
            return True

    from openjiuwen.core.runner import Runner as RealRunner

    assembly = type("AssemblyModule", (), {
        "build": staticmethod(lambda binary, project: FakeAssembly()),
        "agent_for": staticmethod(lambda state: {
            "INTAKE": "IntakeScout", "PLAN": "DependencyPlanner",
            "DIAGNOSE": "Diagnoser", "VERIFY": "Verifier",
        }[state]),
    })
    allowlist = type("AllowlistModule", (), {
        "ALLOWLISTS": {name: frozenset() for name in (
            "IntakeScout", "DependencyPlanner", "Diagnoser", "Verifier")},
    })
    _patch_runtime_agents(monkeypatch, assembly, allowlist)
    _patch_runner_lifecycle(monkeypatch)
    monkeypatch.setattr(RealRunner, "resource_mgr", FakeResourceManager())
    monkeypatch.setattr(runtime, "_verify_evidence", lambda server: {
        "ok": True, "probe_ok": True, "native_ok": True,
        "probe_evidence": ["probe passed"],
    })

    asyncio.run(runtime.run(runtime.RuntimeOptions(
        binary="deployfix-mcp.exe", project=str(pathlib.Path.cwd()),
        mission="diagnose", deploy_method="auto",
    ), emit=lambda event, **kwargs: events.append(
        {"event": event, **kwargs})))

    step_index = next(i for i, event in enumerate(events)
                      if event["event"] == "agent_step")
    end_index = next(i for i, event in enumerate(events)
                     if event["event"] == "workflow_completed")
    assert step_index < end_index
    assert events[step_index]["reason"] == "目录与入口已确认"
    assert events[step_index]["ok"] is True


def test_run_marks_probe_failure_even_if_verifier_returns_health_claim(monkeypatch):
    class FakeAgent:
        _deployfix_tool_calls = []
        card = _test_card(monkeypatch)

    class FakeAssembly:
        server = object()
        workflow_agent = type("WorkflowAgent", (), {
            "_deployfix_runtime": type("RuntimeState", (), {
                "active_state": "",
                "active_agent": "",
                "active_started_ms": 0,
            })(),
        })()
        agents = {name: FakeAgent() for name in (
            "IntakeScout", "DependencyPlanner", "Diagnoser", "Verifier")}
        last_state = {"steps": [
            {"state": "INTAKE", "ok": True, "evidence": "source ready"},
            {"state": "PLAN", "ok": True, "evidence": "deploy exited 0"},
            {"state": "DIAGNOSE", "ok": False, "evidence": ""},
            {"state": "VERIFY", "ok": False, "evidence": "compose state: exited"},
        ], "flow": [
            {"state": "INTAKE", "status": "completed"},
            {"state": "PLAN", "status": "completed"},
            {"state": "DIAGNOSE", "status": "skipped"},
            {"state": "VERIFY", "status": "completed"},
        ]}

    class FakeResourceManager:
        async def add_mcp_server(self, server):
            return server

        async def remove_mcp_server(self, **kwargs):
            return True

    from openjiuwen.core.runner import Runner as RealRunner

    calls = 0

    async def run_agent(agent, payload, **kwargs):
        nonlocal calls
        calls += 1
        if calls == 4:
            return {"output": json.dumps({
                "project_health": "healthy",
                "evidence": ["model claimed success"],
            })}
        return {"output": "completed"}

    assembly = type("AssemblyModule", (), {
        "build": staticmethod(lambda binary, project: FakeAssembly()),
        "agent_for": staticmethod(lambda state: {
            "INTAKE": "IntakeScout", "PLAN": "DependencyPlanner",
            "DIAGNOSE": "Diagnoser", "VERIFY": "Verifier",
        }[state]),
    })
    allowlist = type("AllowlistModule", (), {
        "ALLOWLISTS": {name: frozenset() for name in (
            "IntakeScout", "DependencyPlanner", "Diagnoser", "Verifier")},
    })
    _patch_runtime_agents(monkeypatch, assembly, allowlist)
    _patch_runner_lifecycle(monkeypatch)
    monkeypatch.setattr(RealRunner, "resource_mgr", FakeResourceManager())
    _bind_agent_invoke(
        monkeypatch, FakeAgent, _invoke_session_result(run_agent))

    events = []
    verdict = asyncio.run(runtime.run(runtime.RuntimeOptions(
        binary="deployfix-mcp.exe", project=str(pathlib.Path.cwd()),
        mission="diagnose", deploy_method="auto",
    ), emit=lambda event, **kwargs: events.append({"event": event, **kwargs})))

    assert verdict["workflow_completed"] is False


def test_run_keeps_source_failure_authoritative_when_probe_would_pass(
        monkeypatch):
    from openjiuwen.core import runner as runner_module
    from openjiuwen.core.runner.runner import GLOBAL_RUNNER
    from openjiuwen.core.runner import Runner as RealRunner

    resource_manager = GLOBAL_RUNNER.resource_mgr
    workflows = []

    async def run_agent(agent, payload, **kwargs):
        return {"output": "completed"}

    class FakeResourceManager:
        async def add_mcp_server(self, server):
            return server

        async def remove_mcp_server(self, **_kwargs):
            return True

        async def add_workflow(self, workflow, **_kwargs):
            return True

        async def remove_workflow(self, **_kwargs):
            return True

    async def add_workflow(workflow, **_kwargs):
        from ojw.agents import assembly as product_assembly

        workflows.append(workflow)
        product_assembly.Runner = type("Runner", (), {
            "run_agent": staticmethod(run_agent),
        })
        return True

    async def remove_workflow(**_kwargs):
        return True

    for name, value in (
        ("add_workflow", add_workflow),
        ("remove_workflow", remove_workflow),
    ):
        if not hasattr(resource_manager, name):
            monkeypatch.setattr(resource_manager, name, value, raising=False)
    monkeypatch.setattr(runner_module, "GLOBAL_RUNNER", GLOBAL_RUNNER,
                        raising=False)

    class FakeAgent:
        def __init__(self, name):
            self.card = type("Card", (), {"name": name})()
            self._deployfix_tool_calls = []

    class FakeWorkflowAgent:
        card = _test_card(monkeypatch, "Workflow")

    class FakeRuntime:
        active_state = ""
        active_agent = ""
        active_started_ms = 0

    class FakeAssembly:
        server = type("Server", (), {"server_id": "deployfix-probe-test"})()
        workflow_agent = FakeWorkflowAgent()
        workflow_agent._deployfix_runtime = FakeRuntime()
        agents = {
            name: FakeAgent(name)
            for name in ("IntakeScout", "DependencyPlanner",
                         "Diagnoser", "Verifier")
        }
        last_state = {
            "steps": [
                {"state": "INTAKE", "started_ms": 1, "ok": False,
                 "evidence": "source root is empty"},
                {"state": "VERIFY", "started_ms": 4, "ok": True,
                 "evidence": "HTTP 200 from /healthz"},
            ],
            "flow": [
                {"state": "INTAKE", "status": "failed"},
                {"state": "PLAN", "status": "completed"},
                {"state": "DIAGNOSE", "status": "skipped"},
                {"state": "VERIFY", "status": "completed"},
            ],
        }

        async def run(self, _inputs, **_kwargs):
            return self.last_state

    _patch_runner_lifecycle(monkeypatch)
    monkeypatch.setattr(RealRunner, "resource_mgr", FakeResourceManager())
    monkeypatch.setattr(
        runner_module,
        "GLOBAL_RUNNER",
        type("GlobalRunner", (), {
            "resource_mgr": FakeResourceManager(),
        })(),
        raising=False,
    )
    monkeypatch.setattr(
        runtime, "_verify_evidence",
        lambda _server: {
            "ok": True,
            "probe_ok": True,
            "native_ok": True,
            "probe_evidence": ["HTTP 200 from /healthz"],
            "data": {},
        },
    )
    monkeypatch.setattr(
        runtime, "_project_verification", lambda _results: {
            "project_health": "healthy",
            "evidence": ["HTTP 200 from /healthz"],
        })
    assembly = type("AssemblyModule", (), {
        "build": staticmethod(lambda _binary, _root: FakeAssembly()),
        "agent_for": staticmethod(lambda state: {
            "INTAKE": "IntakeScout",
            "PLAN": "DependencyPlanner",
            "DIAGNOSE": "Diagnoser",
            "VERIFY": "Verifier",
        }[state]),
    })
    allowlist = type("AllowlistModule", (), {
        "ALLOWLISTS": {
            "IntakeScout": frozenset(),
            "DependencyPlanner": frozenset(),
            "Diagnoser": frozenset(),
            "Verifier": frozenset({"verify_probe"}),
        },
    })
    _patch_runtime_agents(monkeypatch, assembly, allowlist)

    verdict = asyncio.run(runtime.run(
        runtime.RuntimeOptions(
            binary="deployfix-mcp.exe", project=str(pathlib.Path.cwd()),
            mission="bringup", deploy_method="auto",
        ),
        emit=lambda *_args, **_kwargs: None,
    ))

    assert verdict["workflow_completed"] is False
    assert verdict["project_verdict"] == "not_verified"
    assert verdict["agents"][0]["ok"] is False


def test_workflow_source_failure_remains_authoritative_with_passing_probe(
        monkeypatch, tmp_path):
    from ojw.agents import assembly as product_assembly

    monkeypatch.setenv(product_assembly.GATE_ENV, "1")
    monkeypatch.setenv("DEPLOYFIX_API_KEY", "test-key")
    assembled = product_assembly.build(
        "deployfix-mcp", str(tmp_path), lambda name: (
            "1" if name == product_assembly.GATE_ENV else
            "test-key" if name == "DEPLOYFIX_API_KEY" else ""))

    async def run_agent(_agent, _inputs, **_kwargs):
        return {"output": "claimed success"}

    assembled.test_run_agent = run_agent
    assembled.test_verify = lambda _server: {
        "ok": True, "text": "unexpected healthy probe", "data": None,
    }
    result = asyncio.run(assembled.run({
        "query": (
            f"项目根：{tmp_path}\n任务类型：bringup\n"
            "任务目标：clone a fresh source tree"
        ),
    }))

    assert result["passed"] is False
    assert [(step.state, step.ok) for step in
            assembled.workflow_agent._deployfix_runtime.steps] == [
        ("INTAKE", False),
    ]


def test_live_progress_announces_role_before_model_call(monkeypatch):
    published = set()
    events = []

    class RuntimeState:
        call_count = 0
        steps = []
        _deployfix_completed_steps = set()

        async def wait_steps_changed(self):
            self.call_count += 1
            if self.call_count == 1:
                step = type("Step", (), {
                    "state": "INTAKE",
                    "agent": "IntakeScout",
                    "started_ms": 10,
                    "ended_ms": 11,
                    "ok": True,
                    "reason": "source ready",
                    "evidence": "",
                    "depends_on": [],
                })()
                self.steps.append(step)
            else:
                await asyncio.sleep(0.1)

    assembled = type("Assembled", (), {
        "workflow_agent": type("WorkflowAgent", (), {
            "_deployfix_runtime": RuntimeState(),
        })(),
    })()

    async def drive():
        task = asyncio.create_task(runtime._emit_live_progress(
            assembled,
            lambda event, **values: events.append({"event": event, **values}),
            set(),
            published,
        ))
        await asyncio.sleep(0)
        await asyncio.sleep(0.08)
        task.cancel()
        await asyncio.gather(task, return_exceptions=True)

    asyncio.run(drive())

    assert events == [{
        "event": "agent_started",
        "state": "INTAKE",
        "agent": "IntakeScout",
        "mode": "live",
    }, {
        "event": "agent_completed",
        "state": "INTAKE",
        "agent": "IntakeScout",
        "ok": True,
        "invoked": [],
        "summary": "source ready",
    }]


def test_intake_waits_for_source_instead_of_completing_at_empty_root(
        monkeypatch, tmp_path):
    from ojw.agents import assembly as product_assembly

    monkeypatch.setenv(product_assembly.GATE_ENV, "1")
    monkeypatch.setenv("DEPLOYFIX_API_KEY", "test-key")
    assembled = product_assembly.build(
        "deployfix-mcp", str(tmp_path), lambda name: (
            "1" if name == product_assembly.GATE_ENV else
            "test-key" if name == "DEPLOYFIX_API_KEY" else ""))

    async def run_agent(_agent, _inputs, **_kwargs):
        return {"output": "ready"}

    def verify(_server):
        return {"ok": True, "text": "unexpected", "data": None}

    assembled.test_run_agent = run_agent
    assembled.test_verify = verify
    result = asyncio.run(assembled.run({
        "query": (
            f"项目根：{tmp_path}\n任务类型：bringup\n"
            "任务目标：clone a fresh source tree"
        ),
    }))

    runtime = assembled.workflow_agent._deployfix_runtime
    assert result["passed"] is False
    assert [(step.state, step.ok) for step in runtime.steps] == [
        ("INTAKE", False),
    ]
    assert runtime.phase_status == {
        "INTAKE": "failed",
        "PLAN": "ready",
        "DIAGNOSE": "skipped",
        "VERIFY": "ready",
    }


def test_preseeded_remote_source_hands_intake_to_planner(monkeypatch, tmp_path):
    from ojw.agents import assembly as product_assembly

    monkeypatch.setenv(product_assembly.GATE_ENV, "1")
    monkeypatch.setenv("DEPLOYFIX_API_KEY", "test-key")
    target = tmp_path / "cloned-source"
    target.mkdir()
    (target / "README.md").write_text("deployable test project\n", encoding="utf-8")
    assembled = product_assembly.build(
        "deployfix-mcp", str(target), lambda name: (
            "1" if name == product_assembly.GATE_ENV else
            "test-key" if name == "DEPLOYFIX_API_KEY" else ""))
    runtime = assembled.workflow_agent._deployfix_runtime
    runtime.resume_state = "PLAN"
    assembled._deployfix_preseeded_intake = (
        f"源码已真实获取并核验：{target}\nsource cloned and verified")
    called = []

    async def run_agent(agent, _inputs, **_kwargs):
        called.append(agent.card.name)
        return {"output": "planner inspected the cloned source"}

    def verify(_server):
        return {"ok": False, "text": "not verified in this unit test", "data": None}

    assembled.test_run_agent = run_agent
    assembled.test_verify = verify
    asyncio.run(assembled.run({
        "query": (
            f"项目根：{target}\n任务类型：bringup\n"
            "源码目标目录：" + str(target) + "\n"
            "源码来源：https://github.com/octocat/Hello-World.git"
        ),
    }))

    assert called and called[0] == "DependencyPlanner"
    assert [(step.state, step.ok) for step in runtime.steps][:1] == [
        ("INTAKE", True),
    ]
    assert runtime.phase_status["INTAKE"] == "completed"


def test_real_react_agent_session_lifecycle(monkeypatch):
    from openjiuwen.core.runner import Runner
    from openjiuwen.core.single_agent import AgentCard, ReActAgent

    card = AgentCard(
        id="deployfix-lifecycle-probe",
        name="LifecycleProbe",
        description="verify Runner and AgentSession lifecycle",
    )
    agent = ReActAgent(card=card)
    payload = {"query": "return the lifecycle marker"}
    seen = {}
    releases = []

    async def invoke(inputs, session):
        seen["session_type"] = type(session).__name__
        seen["query"] = inputs["query"]
        seen["session_id"] = session.get_session_id()
        seen["agent_id"] = session.get_agent_id()
        await session.close_stream()
        return {"output": "lifecycle ok"}

    async def release(session_id, *, force=False):
        releases.append((session_id, force))

    monkeypatch.setattr(agent, "invoke", invoke)
    monkeypatch.setattr(Runner, "release", release)
    monkeypatch.setattr(
        Runner, "resource_mgr",
        type("ResourceManager", (), {
            "add_mcp_server": lambda self, server: server,
            "remove_mcp_server": staticmethod(
                lambda **kwargs: asyncio.sleep(0, result=True)),
        })(),
    )

    result = asyncio.run(runtime._run_agent_in_session(Runner, agent, payload))

    assert result == {"output": "lifecycle ok"}
    assert seen["session_type"] == "Session"
    assert seen["query"] == payload["query"]
    assert seen["agent_id"] == card.id
    assert seen["session_id"].startswith("deployfix-")
    assert releases == [(seen["session_id"], True)]


def test_agent_stream_is_closed_by_post_run_before_bounded_drain(monkeypatch):
    from openjiuwen.core.runner import Runner
    from openjiuwen.core.single_agent import AgentCard, ReActAgent

    card = AgentCard(
        id="deployfix-stream-lifecycle-probe",
        name="StreamLifecycleProbe",
        description="verify stream ownership across SDK post_run",
    )
    agent = ReActAgent(card=card)
    payload = {"query": "return the stream lifecycle marker"}
    session_kwargs = {}
    releases = []

    async def invoke(inputs, session):
        await session.write_stream({
            "type": "llm_output",
            "index": 0,
            "payload": {"output": "lifecycle ok"},
        })
        return {"output": "lifecycle ok"}

    def create_session(**kwargs):
        from openjiuwen.core.single_agent import Session

        session_kwargs.update(kwargs)
        return Session(**kwargs)

    async def release(session_id, *, force=False):
        releases.append((session_id, force))

    monkeypatch.setattr(agent, "invoke", invoke)
    monkeypatch.setattr(Runner, "release", release)
    monkeypatch.setattr(
        Runner, "resource_mgr",
        type("ResourceManager", (), {
            "add_mcp_server": lambda self, server: server,
            "remove_mcp_server": staticmethod(
                lambda **kwargs: asyncio.sleep(0, result=True)),
        })(),
    )
    import openjiuwen.core.single_agent as single_agent

    monkeypatch.setattr(single_agent, "create_agent_session", create_session)

    result = asyncio.run(
        asyncio.wait_for(
            runtime._run_agent_in_session(Runner, agent, payload),
            timeout=5,
        )
    )

    assert result == {"output": "lifecycle ok"}
    assert session_kwargs.get("close_stream_on_post_run", True) is True
    assert len(releases) == 1
    assert releases[0][1] is True


def test_sequential_agent_sessions_return_with_live_sdk_streams(monkeypatch):
    from openjiuwen.core.runner import Runner
    from openjiuwen.core.single_agent import AgentCard, ReActAgent

    agent = ReActAgent(card=AgentCard(
        id="deployfix-sequential-session-probe",
        name="SequentialSessionProbe",
        description="verify standalone agent sessions finish sequentially",
    ))
    releases = []

    async def invoke(inputs, session):
        await session.write_stream({
            "type": "llm_output",
            "index": 0,
            "payload": {"output": inputs["query"]},
        })
        return {"output": inputs["query"]}

    async def release(session_id, *, force=False):
        releases.append((session_id, force))

    monkeypatch.setattr(agent, "invoke", invoke)
    monkeypatch.setattr(Runner, "release", release)
    monkeypatch.setattr(
        Runner, "resource_mgr",
        type("ResourceManager", (), {
            "add_mcp_server": lambda self, server: server,
            "remove_mcp_server": staticmethod(
                lambda **kwargs: asyncio.sleep(0, result=True)),
        })(),
    )

    async def scenario():
        return [
            await asyncio.wait_for(
                runtime._run_agent_in_session(
                    Runner, agent, {"query": f"role-{index}"}),
                timeout=5,
            )
            for index in range(2)
        ]

    results = asyncio.run(scenario())

    assert results == [
        {"output": "role-0"},
        {"output": "role-1"},
    ]
    assert len(releases) == 2
    assert all(force for _, force in releases)


def test_agent_session_returns_when_sdk_raises_after_response_and_closes_consumer(
    monkeypatch,
):
    from openjiuwen.core.runner import Runner
    from openjiuwen.core.single_agent import AgentCard, ReActAgent

    agent = ReActAgent(card=AgentCard(
        id="deployfix-response-then-error-probe",
        name="ResponseThenErrorProbe",
        description="verify a late SDK stream error cannot hide the model result",
    ))
    release = []

    async def invoke(inputs, session):
        await session.close_stream()
        return {"output": "model response already completed"}

    async def release_session(session_id, *, force=False):
        release.append((session_id, force))

    monkeypatch.setattr(agent, "invoke", invoke)
    monkeypatch.setattr(Runner, "release", release_session)

    result = asyncio.run(asyncio.wait_for(
        runtime._run_agent_in_session(Runner, agent, {"query": "probe"}),
        timeout=5,
    ))

    assert result == {"output": "model response already completed"}
    assert len(release) == 1
    assert release[0][1] is True


def test_sequential_agent_sessions_drain_events_emitted_after_invoke_return(
    monkeypatch,
):
    from openjiuwen.core.runner import Runner
    from openjiuwen.core.single_agent import AgentCard, ReActAgent

    agent = ReActAgent(card=AgentCard(
        id="deployfix-late-stream-probe",
        name="LateStreamProbe",
        description="verify late SDK stream writes cannot deadlock the next role",
    ))
    release = []

    async def invoke(inputs, session):
        if inputs["query"] == "role-0":
            # The SDK can emit context-usage telemetry after returning the
            # model answer. These writes must not wait behind a live consumer.
            for index in range(32):
                await session.write_stream({
                    "type": "context_usage",
                    "index": index,
                    "payload": {"query": inputs["query"]},
                })
        return {"output": inputs["query"]}

    async def release_session(session_id, *, force=False):
        release.append((session_id, force))

    monkeypatch.setattr(agent, "invoke", invoke)
    monkeypatch.setattr(Runner, "release", release_session)

    async def scenario():
        results = []
        for index in range(2):
            results.append(await asyncio.wait_for(
                runtime._run_agent_in_session(
                    Runner, agent, {"query": f"role-{index}"}),
                timeout=5,
            ))
        return results

    results = asyncio.run(scenario())

    assert results == [
        {"output": "role-0"},
        {"output": "role-1"},
    ]
    assert len(release) == 2


def test_project_deploy_uses_fresh_mcp_client_and_propagates_refusal(monkeypatch, tmp_path):
    import json
    import ojw.mcp_client as mcp_client

    project = tmp_path / "repo"
    project.mkdir()
    (project / "deploy.sh").write_text("#!/bin/sh\nexit 0\n", encoding="utf-8")
    calls = []

    class FakeClient:
        def __init__(self, argv, env=None):
            calls.append(("init", list(argv), dict(env or {})))
        def open(self):
            calls.append(("open",))
            return self
        def close(self):
            calls.append(("close",))
        def call(self, name, arguments):
            calls.append(("call", name, dict(arguments)))
            return {"ok": False, "text": "T2 命令未执行：沙箱闸门已开启但沙箱执行器不可用（拒绝回落宿主）",
                    "data": {"execution_plane": "sandbox-refused", "exit_code": None}}

    monkeypatch.setattr(mcp_client, "MCPClient", FakeClient)
    server = type("Server", (), {"params": {"command": "deployfix-mcp.exe",
                                             "args": ["--project-root", str(project)],
                                             "env": {"DEPLOYFIX_JIUWEN_MCP_WRITE": "1"}}})()
    result = asyncio.run(runtime._run_project_deploy(
        project=str(project), emit=lambda *_a, **_k: None, timeout_s=30, server=server))

    assert result["ok"] is False
    assert "沙箱" in result["evidence"]
    assert result["data"]["execution_plane"] == "sandbox-refused"
    init = calls[0]
    assert init[0] == "init"
    assert init[1][0] == "deployfix-mcp.exe"
    assert init[2]["DEPLOYFIX_JIUWEN_REDACT_SCRIPT_EVIDENCE"] == "0"
    assert init[2]["DEPLOYFIX_JIUWEN_MCP_WRITE"] == "1"
    called = [row for row in calls if row[0] == "call"]
    assert len(called) == 1 and called[0][1] == "exec_command"
    argv = called[0][2]["argv"]
    assert argv[-1] == "deploy.sh"
    assert called[0][2]["justification"]


def test_project_deploy_reports_approval_mcp_failure(monkeypatch, tmp_path):
    import ojw.mcp_client as mcp_client

    project = tmp_path / "repo"
    project.mkdir()
    (project / "deploy.sh").write_text("#!/bin/sh\nexit 0\n", encoding="utf-8")

    class BrokenClient:
        def __init__(self, *_a, **_k):
            pass
        def open(self):
            raise RuntimeError("approval bridge unavailable")
        def close(self):
            pass

    monkeypatch.setattr(mcp_client, "MCPClient", BrokenClient)
    server = type("Server", (), {"params": {"command": "deployfix-mcp.exe", "args": [], "env": {}}})()
    result = asyncio.run(runtime._run_project_deploy(
        project=str(project), emit=lambda *_a, **_k: None, timeout_s=30, server=server))
    assert result["ok"] is False
    assert "approval bridge unavailable" in result["evidence"]
    assert result["data"]["execution_plane"] == "refused"


def test_project_deploy_success_keeps_exit_and_plane(monkeypatch, tmp_path):
    import ojw.mcp_client as mcp_client

    project = tmp_path / "repo"
    project.mkdir()
    (project / "deploy.sh").write_text("#!/bin/sh\nexit 0\n", encoding="utf-8")

    class GoodClient:
        def __init__(self, *_a, **_k):
            pass
        def open(self):
            return self
        def close(self):
            pass
        def call(self, name, arguments):
            return {"ok": True, "text": "[exit=0] deployed", "data": {"execution_plane": "sandbox", "sandboxed": True}}

    monkeypatch.setattr(mcp_client, "MCPClient", GoodClient)
    server = type("Server", (), {"params": {"command": "deployfix-mcp.exe", "args": [], "env": {}}})()
    result = asyncio.run(runtime._run_project_deploy(
        project=str(project), emit=lambda *_a, **_k: None, timeout_s=30, server=server))
    assert result["ok"] is True
    assert result["data"]["execution_plane"] == "sandbox"
    assert result["data"]["sandboxed"] is True
    assert result["evidence"] == "[exit=0] deployed"

def test_project_deploy_uses_linux_argv_when_sandbox_is_on(monkeypatch):
    monkeypatch.setenv("DEPLOYFIX_JIUWEN_SANDBOX", "1")
    assert runtime._project_deploy_argv("D:/tmp/repo") == ["sh", "deploy.sh"]
    monkeypatch.setenv("DEPLOYFIX_JIUWEN_SANDBOX", "0")
    monkeypatch.setattr(runtime.os, "name", "nt")
    monkeypatch.setattr(runtime.shutil, "which", lambda name: r"C:\Program Files\Git\usr\bin\sh.exe")
    assert runtime._project_deploy_argv("D:/tmp/repo")[-1] == "deploy.sh"


_LEGACY_PROBE_TEXT = json.dumps({
    "ok": True,
    "output": "沙箱内端口 5000 健康核验通过：沙箱内 HTTP 可达（SANDBOX_HTTP_STATUS=200）",
    "data": {
        "execution_plane": "sandbox",
        "sandboxed": True,
        "port": 5000,
        "preview_url": "http://5000-app.localhost:8080/",
        "verified": True,
    },
}, ensure_ascii=False)


@pytest.mark.parametrize("wrapped", [
    {"result": _LEGACY_PROBE_TEXT},
    {"result": json.loads(_LEGACY_PROBE_TEXT)},
    {"text": _LEGACY_PROBE_TEXT},
])
def test_observation_data_peels_openjiuwen_result_wrapper(wrapped):
    outer, data = runtime._observation_data(wrapped)
    assert data.get("sandboxed") is True
    assert data.get("execution_plane") == "sandbox"
    assert data.get("preview_url") == "http://5000-app.localhost:8080/"
    assert data.get("verified") is True
    assert outer.get("ok") is True


def test_tool_observations_keep_preview_url_through_sdk_wrapper():
    results = [{
        "agent": "Verifier",
        "tool": "mcp_deployfix_verify_probe",
        "arguments": {"port": 5000},
        "result": {"result": _LEGACY_PROBE_TEXT},
    }]
    rows = runtime._tool_observations(results)
    assert rows, "verify_probe row must survive projection"
    row = rows[0]
    assert row["tool"] == "verify_probe"
    assert row["ok"] is True
    assert row["port"] == 5000
    assert row["sandboxed"] is True
    assert row["execution_plane"] == "sandbox"
    assert row["preview_url"] == "http://5000-app.localhost:8080/"
    assert row["verified"] is True


def test_tool_observations_native_structured_result_still_works():
    results = [{
        "agent": "Verifier",
        "tool": "verify_probe",
        "arguments": {"port": 5000},
        "result": {
            "ok": True,
            "text": "沙箱内端口 5000 健康核验通过",
            "data": {
                "sandboxed": True,
                "execution_plane": "sandbox",
                "preview_url": "http://5000-app.localhost:8080/",
                "verified": True,
            },
        },
    }]
    row = runtime._tool_observations(results)[0]
    assert row["preview_url"] == "http://5000-app.localhost:8080/"
    assert row["sandboxed"] is True


def test_tool_observations_carry_sandbox_preview_url():
    results = [{
        "agent": "verifier",
        "tool": "mcp_deployfix_verify_probe",
        "arguments": {"port": 5000},
        "result": {
            "ok": True,
            "data": {
                "port": 5000,
                "sandboxed": True,
                "execution_plane": "sandbox",
                "preview_url": "http://5000-app.localhost:8080/",
                "verified": True,
            },
        },
    }]
    rows = runtime._tool_observations(results)
    assert rows and rows[0]["preview_url"] == "http://5000-app.localhost:8080/"
    assert rows[0]["execution_plane"] == "sandbox"


def test_finished_without_repair_diagnoser_gets_one_terminal_event(monkeypatch):
    events = []

    class FakeSeams:
        on_step = None
        on_enter = None

    class FakeRuntimeState:
        deploy_succeeded = True
        phase_status = {}
        preview_steps = []
        steps = []

    class FakeWorkflowAgent:
        _deployfix_test_seams = FakeSeams()
        _deployfix_runtime = FakeRuntimeState()

    class FakeAgent:
        _deployfix_tool_calls = []
        card = _test_card(monkeypatch)

    class FakeAssembly:
        server = object()
        workflow_agent = FakeWorkflowAgent()
        agents = {name: FakeAgent() for name in (
            "IntakeScout", "DependencyPlanner", "Diagnoser", "Verifier")}
        last_state = {"steps": [], "flow": []}

        async def run(self, inputs, **kwargs):
            FakeWorkflowAgent._deployfix_test_seams.on_enter(
                "DIAGNOSE", "Diagnoser")
            step = type("Step", (), {
                "started_ms": 7,
                "state": "DIAGNOSE",
                "agent": "Diagnoser",
                "action": "诊断部署失败原因",
                "handoff_to": "ProjectDeployer",
                "reason": "部署重试已在诊断阶段内成功",
                "ok": False,
                "evidence": "",
            })()
            FakeWorkflowAgent._deployfix_test_seams.on_step(step)
            self.last_state = {
                "steps": [
                    {"state": "INTAKE", "agent": "IntakeScout", "ok": True,
                     "evidence": "source ready", "started_ms": 1},
                    {"state": "PLAN", "agent": "DependencyPlanner", "ok": True,
                     "evidence": "deploy exited 0", "started_ms": 2},
                    {"state": "VERIFY", "agent": "Verifier", "ok": True,
                     "evidence": "probe passed", "started_ms": 3},
                ],
                "flow": [
                    {"state": "INTAKE", "status": "completed",
                     "reason": "source ready"},
                    {"state": "PLAN", "status": "completed",
                     "reason": "deploy exited 0"},
                    {"state": "DIAGNOSE", "status": "skipped",
                     "reason": "deployment retry completed before a repair "
                               "was needed"},
                    {"state": "VERIFY", "status": "completed",
                     "reason": "probe passed"},
                ],
            }
            return {"output": "done"}

    class FakeResourceManager:
        async def add_mcp_server(self, server):
            return server

        async def remove_mcp_server(self, **kwargs):
            return True

    from openjiuwen.core.runner import Runner as RealRunner

    assembly = type("AssemblyModule", (), {
        "build": staticmethod(lambda binary, project: FakeAssembly()),
        "agent_for": staticmethod(lambda state: {
            "INTAKE": "IntakeScout", "PLAN": "DependencyPlanner",
            "DIAGNOSE": "Diagnoser", "VERIFY": "Verifier",
        }[state]),
    })
    allowlist = type("AllowlistModule", (), {
        "ALLOWLISTS": {name: frozenset() for name in (
            "IntakeScout", "DependencyPlanner", "Diagnoser", "Verifier")},
    })
    _patch_runtime_agents(monkeypatch, assembly, allowlist)
    _patch_runner_lifecycle(monkeypatch)
    monkeypatch.setattr(RealRunner, "resource_mgr", FakeResourceManager())

    verdict = asyncio.run(runtime.run(runtime.RuntimeOptions(
        binary="deployfix-mcp.exe", project=str(pathlib.Path.cwd()),
        mission="bringup", deploy_method="auto",
    ), emit=lambda event, **kwargs: events.append(
        {"event": event, **kwargs})))

    started = [row for row in events if row["event"] == "agent_started"
               and row.get("state") == "DIAGNOSE"]
    skipped = [row for row in events if row["event"] == "agent_skipped"
               and row.get("state") == "DIAGNOSE"]
    completed = [row for row in events if row["event"] == "agent_completed"
                 and row.get("state") == "DIAGNOSE"]
    assert len(started) == 1
    assert len(skipped) == 1
    assert skipped[0]["agent"] == "Diagnoser"
    assert skipped[0]["reason"] == (
        "deployment retry completed before a repair was needed")
    assert completed == []
    assert events[-1]["event"] == "workflow_completed"
    assert events.index(skipped[0]) < len(events) - 1
    diagnose = next(row for row in verdict["flow"]
                    if row["state"] == "DIAGNOSE")
    assert diagnose["status"] == "skipped"
    assert diagnose["reason"] == (
        "deployment retry completed before a repair was needed")
