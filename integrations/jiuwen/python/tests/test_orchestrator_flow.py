"""编排流程判据（N1-b 的事件序列部分）。"""
from __future__ import annotations

from ojw.agents import orchestrator


def fake_tools(results: dict[str, bool]):
    calls: list[tuple[str, dict]] = []

    def call(name, args):
        calls.append((name, args))
        return {"ok": results.get(args["state"], True), "text": name, "data": None}

    return call, calls


def test_states_visit_in_order():
    call, calls = fake_tools({})
    result = orchestrator.run("/tmp/project", call_tool=call)
    assert result.states == ["INTAKE", "PLAN", "DIAGNOSE", "VERIFY"]
    assert [c[1]["agent"] for c in calls] == [
        "IntakeScout", "DependencyPlanner", "Diagnoser", "Verifier"]


def test_every_handoff_has_a_reason():
    call, _ = fake_tools({})
    result = orchestrator.run("/tmp/project", call_tool=call)
    assert all(step.reason for step in result.steps)
    assert [step.handoff_to for step in result.steps] == ["PLAN", "DIAGNOSE", "VERIFY", None]


def test_failed_verify_loops_back_once():
    """VERIFY 不过回 DIAGNOSE —— 而且**只回一次**（不无限重试）。"""
    call, _ = fake_tools({"VERIFY": False})
    result = orchestrator.run("/tmp/project", call_tool=call, max_loops=1)
    assert result.states == ["INTAKE", "PLAN", "DIAGNOSE", "VERIFY", "DIAGNOSE", "VERIFY"]
    assert result.usage["loops"] == 2
    assert not result.ok


def test_successful_run_reports_ok():
    call, _ = fake_tools({})
    result = orchestrator.run("/tmp/project", call_tool=call)
    assert result.ok, "四步全过时 ok 必须为真"
    assert result.steps[-1].state == "VERIFY"


def test_each_step_uses_a_tool_from_its_allowlist():
    call, calls = fake_tools({})
    orchestrator.run("/tmp/project", call_tool=call)
    for name, args in calls:
        allowed = orchestrator.ALLOWLISTS[orchestrator.STATE_AGENT[args["state"]]]
        assert name in allowed, f"{args['state']} 用了白名单外的工具 {name}"
