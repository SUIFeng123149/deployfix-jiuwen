from __future__ import annotations

import asyncio
import pathlib

import pytest

from ojw.agents import assembly


def _env(name):
    return {
        "DEPLOYFIX_JIUWEN_AGENTS": "1",
        "DEPLOYFIX_API_KEY": "test-key",
        "DEPLOYFIX_JIUWEN_MEMORY": "1",
    }.get(name, "")


def _raising_recall(_signature, **_kwargs):
    raise ConnectionError("memory service unavailable")


def _run_assembled(monkeypatch, *, verdicts, memory=None, read_only=False,
                   query="broken deployment",
                   planner_results=None, diagnoser_results=None,
                   verifier_results=None):
    monkeypatch.setenv(assembly.GATE_ENV, "1")
    monkeypatch.setenv("DEPLOYFIX_API_KEY", "test-key")
    monkeypatch.delenv("DEPLOYFIX_JIUWEN_MEMORY", raising=False)
    monkeypatch.delenv("DEPLOYFIX_HOME", raising=False)
    project = str(pathlib.Path(__file__).resolve().parent)
    assembled = assembly.build("deployfix-mcp", project, _env)
    planner = assembled.agents["DependencyPlanner"]
    planner._deployfix_tool_results.extend(planner_results or [{
        "tool": "exec_command",
        "result": {
            "ok": False,
            "exit_code": 1,
            "text": "deployment failed",
        },
    }])
    diagnoser = assembled.agents["Diagnoser"]
    diagnoser._deployfix_tool_results.extend(diagnoser_results or [{
        "tool": "exec_command",
        "arguments": {"argv": ["sh", "deploy.sh"]},
        "result": {"ok": True, "text": "exit_code=0"},
    }])
    verifier = assembled.agents["Verifier"]
    verifier._deployfix_tool_results.extend(verifier_results or [{
        "tool": "verify_probe",
        "result": {
            "ok": True,
            "data": {
                "project_health": "healthy",
                "passed": True,
                "evidence": ["probe passed"],
            },
        },
    }])
    if memory is not None:
        assembled.memory_recall = memory.recall
        assembled.memory_remember = memory.remember
    prompts = []
    outcomes = iter(verdicts)

    def fake_verify(_server):
        ok = next(outcomes)
        text = "healthy" if ok else "unhealthy"
        return {"ok": ok, "text": text, "data": None}

    calls = []

    async def fake_run_agent(agent, inputs, **_kwargs):
        if agent is assembled.agents["Diagnoser"]:
            prompts.append((agent, inputs["query"]))
        calls.append(agent.card.name)
        return {"output": "diagnosis", "result_type": "answer"}

    async def run():
        try:
            result = await asyncio.wait_for(assembled.run({
                "query": f"项目根：{project}\n任务类型：bringup\n任务目标：{query}",
            }), timeout=10)
        except BaseException as exc:
            trace = assembled.workflow_agent._deployfix_test_seams.trace
            raise AssertionError(f"workflow trace={trace!r}") from exc
        allowlists = {
            name: sorted(next(iter(
                agent.ability_manager._mcp_tool_allowlists.values()
            )))
            for name, agent in assembled.agents.items()
        }
        policy = {
            "phase_status": dict(assembled.workflow_agent._deployfix_runtime.phase_status),
            "phase_evidence": dict(assembled.workflow_agent._deployfix_runtime.phase_evidence),
            "tool_results": list(assembled.workflow_agent._deployfix_runtime.tool_results),
        }
        return result, allowlists, policy, calls

    assembled.test_run_agent = fake_run_agent
    assembled.test_verify = fake_verify
    outcome, allowlists, policy, calls = asyncio.run(run())
    return (outcome, allowlists), prompts, memory, assembled


class Memory:
    def __init__(self, hits=None, recall_error=None, write_error=None):
        self.hits = hits or []
        self.recall_error = recall_error
        self.write_error = write_error
        self.recall_calls = []
        self.write_calls = []

    def recall(self, signature, k=5):
        self.recall_calls.append((signature, k))
        if self.recall_error:
            raise self.recall_error
        return self.hits

    def remember(self, case):
        self.write_calls.append(case)
        if self.write_error:
            raise self.write_error
        return "jiuwen"


def test_diagnose_gets_bounded_memory_without_extending_tools(monkeypatch):
    memory = Memory([{
        "signature": "ECONNREFUSED",
        "root_cause": "database was not started",
        "fix": "start postgres first",
        "source": "jiuwen",
    }, {
        "signature": "oversized",
        "fix": "x" * 5000,
    }])
    (outcome, allowlists), prompts, _, assembled = _run_assembled(
        monkeypatch, verdicts=[True], memory=memory, read_only=True
    )

    assert outcome["passed"] is True
    assert memory.recall_calls == [("broken deployment", 3)]
    assert len(prompts) == 1
    assert prompts[0][0] is assembled.agents["Diagnoser"]
    assert "start postgres first" in prompts[0][1]
    memory_block = prompts[0][1].split("\n\n历史案例：\n", 1)[1]
    memory_block = memory_block.split(
        "\n\n上一阶段真实失败证据：\n", 1)[0]
    assert len(memory_block) <= 4000
    assert "start postgres first" not in assembly.WORKFLOW_PROMPTS["VERIFY"]
    assert allowlists == {
        name: sorted(tools) for name, tools in assembly.ALLOWLISTS.items()
    }


def test_success_writes_exactly_one_case_after_terminal_verify(monkeypatch):
    memory = Memory()
    (outcome, _), _, _, _ = _run_assembled(
        monkeypatch, verdicts=[True], memory=memory
    )

    assert outcome["passed"] is True
    assert len(memory.write_calls) == 1
    assert memory.write_calls[0]["signature"] == "broken deployment"
    assert memory.write_calls[0]["evidence"]
    assert memory.write_calls[0]["root_cause"]


def test_duplicate_retry_does_not_write_twice(monkeypatch):
    memory = Memory()
    (outcome, _), prompts, _, _ = _run_assembled(
        monkeypatch, verdicts=[False, True], memory=memory
    )

    assert outcome["attempts"] == 2
    assert outcome["passed"] is True
    assert len(memory.write_calls) == 1
    assert len(prompts) == 2
    assert len(memory.recall_calls) == 2


def test_empty_recall_does_not_add_memory_context(monkeypatch):
    _, prompts, _, _ = _run_assembled(
        monkeypatch, verdicts=[True], memory=Memory(), read_only=True
    )
    assert len(prompts) == 1
    assert prompts[0][1].startswith(
        assembly.WORKFLOW_PROMPTS["DIAGNOSE"]
        + "\n\n任务：broken deployment"
    )
    assert "当前阶段职责：故障诊断、取证与修复" in prompts[0][1]
    assert "\n\n历史案例：\n" not in prompts[0][1]


def test_recall_failure_does_not_change_the_passed_verdict(monkeypatch):
    from ojw import memory_bridge

    monkeypatch.setattr(memory_bridge, "_jiuwen_recall", _raising_recall)
    monkeypatch.setattr(memory_bridge, "_sqlite_recall", lambda *_args: [])
    (outcome, _), prompts, _, _ = _run_assembled(
        monkeypatch, verdicts=[True], memory=None, read_only=True
    )

    assert outcome["passed"] is True
    assert outcome["attempts"] == 1
    assert len(prompts) == 1
    assert "start postgres first" not in prompts[0][1]


def test_write_failure_does_not_change_the_passed_verdict(monkeypatch):
    memory = Memory(write_error=OSError("disk full"))
    (outcome, _), _, _, _ = _run_assembled(
        monkeypatch, verdicts=[True], memory=memory
    )

    assert outcome["passed"] is True
    assert len(memory.write_calls) == 1
    assert outcome["memory_written"] is False


def test_retry_diagnose_gets_memory_and_memory_is_not_remembered(monkeypatch):
    memory = Memory([{
        "signature": "ECONNREFUSED",
        "fix": "start postgres first",
    }])
    (outcome, _), prompts, _, _ = _run_assembled(
        monkeypatch, verdicts=[False, True], memory=memory
    )

    assert outcome["passed"] is True
    assert memory.recall_calls == [
        ("broken deployment", 3),
        ("broken deployment", 3),
    ]
    assert "验证未通过" in prompts[1][1]
    assert "start postgres first" in prompts[1][1]
    assert len(memory.write_calls) == 1


def test_exhausted_retry_does_not_write_failed_case(monkeypatch):
    memory = Memory()
    (outcome, _), _, _, _ = _run_assembled(
        monkeypatch, verdicts=[False, False], memory=memory
    )

    assert outcome["passed"] is False
    assert memory.write_calls == []


def test_missing_service_degrades_without_changing_verdict(monkeypatch):
    from ojw import memory_bridge

    monkeypatch.setattr(memory_bridge, "_jiuwen_recall", _raising_recall)
    monkeypatch.setattr(
        memory_bridge, "_sqlite_recall",
        lambda *_args: [{"signature": "local", "fix": "local fallback"}],
    )
    (outcome, _), prompts, _, _ = _run_assembled(
        monkeypatch, verdicts=[True], memory=None, read_only=True
    )

    assert outcome["passed"] is True
    assert "local fallback" in prompts[0][1]
    assert outcome["memory_mode"] == "sqlite"


def test_memory_timeout_does_not_block_or_change_verdict(monkeypatch):
    from ojw import memory_bridge

    def slow_recall(*_args, **_kwargs):
        import time

        time.sleep(5)
        return [{"signature": "late", "fix": "late fix"}]

    monkeypatch.setattr(memory_bridge, "_jiuwen_recall", slow_recall)
    monkeypatch.setattr(memory_bridge, "_sqlite_recall", lambda *_args: [])
    (outcome, _), prompts, _, _ = _run_assembled(
        monkeypatch, verdicts=[True], memory=None, read_only=True
    )

    assert outcome["passed"] is True
    assert "late fix" not in prompts[0][1]
    assert memory_bridge.last_mode() == "sqlite"


def test_no_openjiuwen_returns_safe_fallback(monkeypatch):
    monkeypatch.setenv(assembly.GATE_ENV, "1")
    monkeypatch.setattr(assembly, "jiuwen_available", lambda: False)
    assert assembly.build(getenv=_env) is None
    assert "openJiuwen" in assembly.unavailable_reason()
    assert assembly.build(getenv=lambda _name: "") is None


def test_production_bridge_confirms_one_successful_write(monkeypatch):
    (outcome, _), _, _, _ = _run_assembled(
        monkeypatch, verdicts=[True], memory=None
    )

    assert outcome["passed"] is True
    assert outcome["memory_written"] is True


def test_bridge_write_is_confirmed_once(monkeypatch):
    from ojw import memory_bridge

    writes = []

    def backend_remember(case):
        writes.append(case)
        return True

    project = str(pathlib.Path(__file__).resolve().parent)
    assembled = assembly.build("deployfix-mcp", project, _env)
    # build() installs the production backend; replace it after build to model
    # the backend's real confirmation contract without a network call.
    monkeypatch.setattr(memory_bridge, "_jiuwen_remember", backend_remember)
    assembled.memory_remember = memory_bridge.remember
    outcomes = iter([True])
    assembled.agents["DependencyPlanner"]._deployfix_tool_results.append({
        "tool": "exec_command", "result": {"ok": True, "text": "exit_code=0"},
    })
    assembled.agents["Diagnoser"]._deployfix_tool_results.append({
        "tool": "exec_command", "result": {"ok": True, "text": "exit_code=0"},
    })
    assembled.agents["Verifier"]._deployfix_tool_results.append({
        "tool": "verify_probe",
        "result": {"ok": True, "text": "healthy"},
    })

    async def fake_run_agent(_agent, _inputs, **_kwargs):
        return {"output": "diagnosis", "result_type": "answer"}

    def fake_verify(_server):
        return {"ok": next(outcomes), "text": "healthy",
                "data": None}

    assembled.test_run_agent = fake_run_agent
    assembled.test_verify = fake_verify
    outcome = asyncio.run(assembled.run({
        "query": (
            f"项目根：{project}\n任务类型：bringup\n"
            "任务目标：broken deployment"
        ),
    }))

    assert outcome["passed"] is True
    assert outcome["memory_written"] is True
    assert len(writes) == 1


def test_build_installs_real_memory_backend(monkeypatch):
    from ojw import memory_backend, memory_bridge

    observed = {}

    def install(**kwargs):
        observed.update(kwargs)

    monkeypatch.setattr(memory_bridge, "install", install)
    monkeypatch.setenv(assembly.GATE_ENV, "1")
    monkeypatch.setenv("DEPLOYFIX_API_KEY", "test-key")
    assembled = assembly.build("deployfix-mcp", "/tmp/project", _env)

    assert observed["jiuwen_recall"] is memory_backend.recall
    assert observed["jiuwen_remember"] is memory_backend.remember
    assert assembled.memory_recall is memory_bridge.recall
    assert assembled.memory_remember is memory_bridge.remember


def test_second_workflow_does_not_inherit_first_workflow_memory(monkeypatch):
    first = Memory([{"signature": "first", "fix": "first-only memory"}])
    second = Memory()
    _run_assembled(monkeypatch, verdicts=[True], memory=first)
    (outcome, _), prompts, _, _ = _run_assembled(
        monkeypatch, verdicts=[True], memory=second, read_only=True
    )

    assert outcome["passed"] is True
    assert "first-only memory" not in prompts[0][1]


def test_deploy_failure_routes_to_diagnoser_without_second_plan(monkeypatch):
    (outcome, _), _, _, assembled = _run_assembled(
        monkeypatch,
        verdicts=[True],
        planner_results=[{
            "tool": "exec_command",
            "result": {
                "ok": False,
                "exit_code": 1,
                "text": "deploy.sh exited 1",
            },
        }],
        diagnoser_results=[{
            "tool": "fs_patch",
            "result": {"ok": True, "text": "patched service command"},
        }, {
            "tool": "exec_command",
            "arguments": {"argv": ["sh", "deploy.sh"]},
            "result": {"ok": True, "text": "patched service command"},
        }],
    )

    runtime = assembled.workflow_agent._deployfix_runtime
    steps = [(step.state, step.agent, step.ok)
             for step in runtime.steps]

    assert outcome["passed"] is True
    assert steps == [
        ("INTAKE", "IntakeScout", True),
        ("PLAN", "DependencyPlanner", False),
        ("DIAGNOSE", "Diagnoser", True),
        ("VERIFY", "Verifier", True),
    ]
    assert [(row["state"], row["status"]) for row in outcome["flow"]] == [
        ("INTAKE", "completed"),
        ("PLAN", "failed_repaired"),
        ("DIAGNOSE", "completed"),
        ("VERIFY", "completed"),
    ]


def test_sqlite_memory_isolated_roundtrip_across_processes(tmp_path, monkeypatch):
    """A write in one runtime process is recalled by a fresh process."""
    import json
    import os
    import subprocess
    import sys
    from pathlib import Path

    monkeypatch.setenv("DEPLOYFIX_HOME", str(tmp_path))
    monkeypatch.setenv("DEPLOYFIX_JIUWEN_MEMORY_ISOLATED", "1")
    from ojw import memory_bridge

    class NoLongTerm:
        def recall(self, *_a, **_k):
            raise RuntimeError("service down")

        def remember(self, *_a, **_k):
            raise RuntimeError("service down")

    memory_bridge.install(
        jiuwen_recall=lambda *_a, **_k: (_ for _ in ()).throw(RuntimeError("down")),
        jiuwen_remember=lambda *_a, **_k: (_ for _ in ()).throw(RuntimeError("down")),
    )
    case = memory_bridge.case_from_evidence(
        "ModuleNotFoundError: no module named flask in deploy",
        "requirements.txt had no flask dependency",
        "pip install flask and rerun deploy",
        ["pytest failed", "requirements.txt missing entry"],
    )
    assert memory_bridge.remember(case, timeout_s=8) == "sqlite"
    env = dict(os.environ)
    env["DEPLOYFIX_HOME"] = str(tmp_path)
    env["DEPLOYFIX_JIUWEN_MEMORY_ISOLATED"] = "1"
    env["PYTHONPATH"] = str(Path(__file__).resolve().parents[1])
    code = "import json; from ojw import memory_bridge; print(json.dumps(memory_bridge.recall('ModuleNotFoundError flask deploy', timeout_s=8), ensure_ascii=False))"
    proc = subprocess.run([sys.executable, "-c", code], env=env, capture_output=True, text=True, timeout=30)
    assert proc.returncode == 0, proc.stderr
    hits = json.loads(proc.stdout.splitlines()[-1])
    assert hits and hits[0]["fix"] == "pip install flask and rerun deploy"
    assert hits[0]["root_cause"] == "requirements.txt had no flask dependency"
    assert memory_bridge.recall("", timeout_s=2) == []
