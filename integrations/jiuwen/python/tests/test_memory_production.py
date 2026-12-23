"""N4 production wiring through the real assembled workflow."""
from __future__ import annotations

import asyncio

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
                   query="broken deployment"):
    monkeypatch.setenv(assembly.GATE_ENV, "1")
    monkeypatch.setenv("DEPLOYFIX_API_KEY", "test-key")
    monkeypatch.delenv("DEPLOYFIX_JIUWEN_MEMORY", raising=False)
    monkeypatch.delenv("DEPLOYFIX_HOME", raising=False)
    assembled = assembly.build("deployfix-mcp", "/tmp/project", _env)
    if memory is not None:
        assembled.memory_recall = memory.recall
        assembled.memory_remember = memory.remember
    prompts = []
    outcomes = iter(verdicts)

    def fake_verify(_server):
        ok = next(outcomes)
        return {"ok": ok, "text": "healthy" if ok else "unhealthy", "data": None}

    async def fake_run_agent(agent, inputs, **_kwargs):
        if agent is assembled.agents["Diagnoser"]:
            prompts.append((agent, inputs["query"]))
        return {"output": "diagnosis", "result_type": "answer"}

    async def run():
        try:
            result = await asyncio.wait_for(assembled.run({"query": query}), timeout=10)
        except BaseException as exc:
            trace = assembled.workflow_agent._deployfix_test_seams.trace
            raise AssertionError(f"workflow trace={trace!r}") from exc
        allowlists = {
            name: sorted(next(iter(
                agent.ability_manager._mcp_tool_allowlists.values()
            )))
            for name, agent in assembled.agents.items()
        }
        return result, allowlists

    assembled.test_run_agent = fake_run_agent
    assembled.test_verify = fake_verify
    return asyncio.run(run()), prompts, memory, assembled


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
    assert len(prompts[0][1].split("\n\n历史案例：\n", 1)[1]) <= 4000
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
    assert prompts[0][1] == (
        assembly.WORKFLOW_PROMPTS["DIAGNOSE"]
        + "\n\n任务：broken deployment"
    )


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
    try:
        assembly.build(getenv=_env)
    except assembly.AssemblyUnavailable:
        pass
    else:
        raise AssertionError("openJiuwen 不可用时应抛出 AssemblyUnavailable")
    disabled = lambda name: "0" if name == assembly.GATE_ENV else ""
    assert assembly.build(getenv=disabled) is None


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

    assembled = assembly.build("deployfix-mcp", "/tmp/project", _env)
    # build() installs the production backend; replace it after build to model
    # the backend's real confirmation contract without a network call.
    monkeypatch.setattr(memory_bridge, "_jiuwen_remember", backend_remember)
    assembled.memory_remember = memory_bridge.remember
    outcomes = iter([True])

    async def fake_run_agent(_agent, _inputs, **_kwargs):
        return {"output": "diagnosis", "result_type": "answer"}

    def fake_verify(_server):
        return {"ok": next(outcomes), "text": "healthy"}

    assembled.test_run_agent = fake_run_agent
    assembled.test_verify = fake_verify
    outcome = asyncio.run(assembled.run({"query": "broken deployment"}))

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
