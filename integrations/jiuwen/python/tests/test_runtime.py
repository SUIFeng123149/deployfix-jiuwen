"""Contract tests for the product runtime adapter."""
from __future__ import annotations

import asyncio
import json
import pathlib
import sys

from ojw import runtime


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
    payload = json.loads(capsys.readouterr().out)
    assert payload == {
        "event": "status", "status": "ready", "mcp_available": True,
    }


def test_run_does_not_treat_workflow_completion_as_project_health(monkeypatch):
    events = []

    class FakeAgent:
        pass

    class FakeAssembly:
        server = object()
        agents = {
            name: FakeAgent()
            for name in (
                "IntakeScout", "DependencyPlanner", "Diagnoser", "Verifier")
        }

    class FakeResourceManager:
        async def add_mcp_server(self, server):
            return server

        async def remove_mcp_server(self, **kwargs):
            return True

    class FakeRunner:
        resource_mgr = FakeResourceManager()

        @staticmethod
        async def run_agent(agent, payload):
            return {"output": f"done: {payload['query'][:12]}"}

    assembly = type("AssemblyModule", (), {
        "build": staticmethod(lambda binary, project: FakeAssembly()),
        "track_tool_calls": staticmethod(lambda agent: []),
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
            "Verifier": frozenset(),
        },
    })
    runner = type("RunnerModule", (), {"Runner": FakeRunner})
    monkeypatch.setitem(sys.modules, "ojw.agents.assembly", assembly)
    monkeypatch.setitem(sys.modules, "ojw.agents.allowlist", allowlist)
    monkeypatch.setitem(sys.modules, "openjiuwen.core.runner", runner)

    options = runtime.RuntimeOptions(
        binary="deployfix-mcp.exe", project=str(pathlib.Path.cwd()),
        mission="diagnose", deploy_method="auto")
    verdict = asyncio.run(runtime.run(options, emit=lambda event, **kw: events.append(
        {"event": event, **kw})))

    assert verdict["workflow_completed"] is True
    assert verdict["project_verdict"] == "not_verified"
    assert verdict["verification"] is None
    assert [event["event"] for event in events].count("agent_started") == 4
    assert events[-1]["event"] == "workflow_completed"


def test_run_accepts_only_verifier_health_with_evidence(monkeypatch):
    class FakeAgent:
        pass

    class FakeAssembly:
        server = object()
        agents = {
            name: FakeAgent()
            for name in (
                "IntakeScout", "DependencyPlanner", "Diagnoser", "Verifier")
        }

    class FakeResourceManager:
        async def add_mcp_server(self, server):
            return server

        async def remove_mcp_server(self, **kwargs):
            return True

    class FakeRunner:
        resource_mgr = FakeResourceManager()
        calls = 0

        @classmethod
        async def run_agent(cls, agent, payload):
            cls.calls += 1
            if cls.calls == 4:
                return {"output": json.dumps({
                    "project_health": "healthy",
                    "evidence": ["GET /healthz returned HTTP 200"],
                })}
            return {"output": "completed"}

    assembly = type("AssemblyModule", (), {
        "build": staticmethod(lambda binary, project: FakeAssembly()),
        "track_tool_calls": staticmethod(lambda agent: []),
        "agent_for": staticmethod(lambda state: {
            "INTAKE": "IntakeScout",
            "PLAN": "DependencyPlanner",
            "DIAGNOSE": "Diagnoser",
            "VERIFY": "Verifier",
        }[state]),
    })
    allowlist = type("AllowlistModule", (), {
        "ALLOWLISTS": {
            name: frozenset()
            for name in (
                "IntakeScout", "DependencyPlanner", "Diagnoser", "Verifier")
        },
    })
    runner = type("RunnerModule", (), {"Runner": FakeRunner})
    monkeypatch.setitem(sys.modules, "ojw.agents.assembly", assembly)
    monkeypatch.setitem(sys.modules, "ojw.agents.allowlist", allowlist)
    monkeypatch.setitem(sys.modules, "openjiuwen.core.runner", runner)

    verdict = asyncio.run(runtime.run(runtime.RuntimeOptions(
        binary="deployfix-mcp.exe", project=str(pathlib.Path.cwd()),
        mission="diagnose", deploy_method="auto",
    ), emit=lambda *args, **kwargs: None))

    assert verdict["workflow_completed"] is True
    assert verdict["project_verdict"] == "healthy"
    assert verdict["verification"]["evidence"] == [
        "GET /healthz returned HTTP 200"
    ]
