from __future__ import annotations

import time

import pytest

from ojw import memory_bridge


def test_timeout_reads_environment_value(monkeypatch):
    monkeypatch.setenv("DEPLOYFIX_JIUWEN_MEMORY_TIMEOUT", "3.25")
    assert memory_bridge.effective_timeout_s() == 3.25


def test_timeout_argument_overrides_environment(monkeypatch):
    monkeypatch.setenv("DEPLOYFIX_JIUWEN_MEMORY_TIMEOUT", "3.25")
    assert memory_bridge.effective_timeout_s(0.4) == 0.4


def test_invalid_timeout_falls_back_to_default(monkeypatch):
    monkeypatch.setenv("DEPLOYFIX_JIUWEN_MEMORY_TIMEOUT", "not-a-number")
    assert memory_bridge.effective_timeout_s() == memory_bridge.DEFAULT_TIMEOUT_S


def test_recall_degrades_without_service(monkeypatch):
    monkeypatch.setattr(memory_bridge, "_jiuwen_recall", lambda *a, **k: (_ for _ in ()).throw(
        RuntimeError("service down")))
    monkeypatch.setattr(memory_bridge, "_sqlite_recall", lambda *a, **k: [{"signature": "s", "fix": "f"}])

    started = time.monotonic()
    hits = memory_bridge.recall("ECONNREFUSED 127.0.0.1:3306", k=3)
    elapsed = time.monotonic() - started

    assert elapsed < 2.0, f"降级太慢：{elapsed:.2f}s（DIAGNOSE 会被卡住）"
    assert memory_bridge.last_mode() == "sqlite"
    assert isinstance(hits, list)


def test_offline_does_not_raise(monkeypatch):
    monkeypatch.setattr(memory_bridge, "_jiuwen_recall", lambda *a, **k: (_ for _ in ()).throw(
        ConnectionError("no route")))
    monkeypatch.setattr(memory_bridge, "_sqlite_recall", lambda *a, **k: [])
    assert memory_bridge.recall("boom") == []


def test_empty_recall_is_not_a_failure(monkeypatch):
    """召回为空 ≠ 出错：两种状态要分开报（一个进 success，一个进 degraded）。"""
    monkeypatch.setattr(memory_bridge, "_jiuwen_recall", lambda *a, **k: [])
    monkeypatch.setattr(memory_bridge, "_sqlite_recall", lambda *a, **k: [])
    assert memory_bridge.recall("nothing") == []
    assert memory_bridge.last_mode() == "jiuwen"


def test_remember_is_best_effort(monkeypatch):
    """写入失败不许把主流程带崩（案例沉淀是尽力而为）。"""
    monkeypatch.setattr(memory_bridge, "_jiuwen_remember", lambda *a, **k: (_ for _ in ()).throw(
        RuntimeError("down")))
    monkeypatch.setattr(memory_bridge, "_sqlite_remember", lambda *a, **k: None)
    memory_bridge.remember({"signature": "x", "root_cause": "y"})  # 不抛即通过
    assert memory_bridge.last_mode() == "sqlite"


def test_timeout_is_bounded(monkeypatch):
    """慢服务必须被超时打断，而不是把整条会话拖住。"""
    import time as _time

    def slow(*_a, **_k):
        _time.sleep(5)
        return []

    monkeypatch.setattr(memory_bridge, "_jiuwen_recall", slow)
    monkeypatch.setattr(memory_bridge, "_sqlite_recall", lambda *a, **k: [])
    started = time.monotonic()
    memory_bridge.recall("slow", timeout_s=0.2)
    assert time.monotonic() - started < 2.0


def test_timeout_cancels_async_backend_work(monkeypatch):
    """The backend coroutine must be cancelled, not left running after fallback."""
    import asyncio
    import threading

    cancelled = threading.Event()

    async def slow():
        try:
            await asyncio.sleep(5)
        except asyncio.CancelledError:
            cancelled.set()
            raise

    monkeypatch.setattr(memory_bridge, "_jiuwen_recall", lambda *_a, **_k: slow())
    monkeypatch.setattr(memory_bridge, "_sqlite_recall", lambda *_a, **_k: [])
    hits = memory_bridge.recall("slow", timeout_s=0.1)

    assert hits == []
    assert memory_bridge.last_mode() == "sqlite"
    assert cancelled.wait(1.0), "timed-out coroutine continued running in background"


def test_false_write_result_uses_sqlite_fallback(monkeypatch):
    """A backend ``False`` means not written; it must not be reported as jiuwen success."""
    sqlite_writes = []
    monkeypatch.setattr(memory_bridge, "_jiuwen_remember", lambda _case: False)
    monkeypatch.setattr(
        memory_bridge, "_sqlite_remember", lambda case: sqlite_writes.append(case)
    )

    case = {"signature": "broken"}
    memory_bridge.remember(case)

    assert sqlite_writes == [case]
    assert memory_bridge.last_mode() == "sqlite"


def test_coroutine_backends_work_inside_a_running_loop(monkeypatch):
    """Thread + active async graph: private coroutine loop must not deadlock."""
    import asyncio

    async def backend_recall(_signature, _k):
        return [{"signature": "async", "fix": "recalled"}]

    async def backend_remember(_case):
        return True

    monkeypatch.setattr(
        memory_bridge, "_jiuwen_recall",
        lambda signature, k: backend_recall(signature, k),
    )
    monkeypatch.setattr(
        memory_bridge, "_jiuwen_remember",
        lambda case: backend_remember(case),
    )

    async def run_in_working_thread():
        def bridge_calls():
            hits = memory_bridge.recall("async", k=3)
            written = memory_bridge.remember({"signature": "async"})
            return hits, written

        return await asyncio.to_thread(bridge_calls)

    assert asyncio.run(run_in_working_thread()) == (
        [{"signature": "async", "fix": "recalled"}],
        "jiuwen",
    )

def test_write_budget_is_separate_from_recall(monkeypatch):
    assert memory_bridge.DEFAULT_WRITE_TIMEOUT_S >= 10.0
    monkeypatch.delenv("DEPLOYFIX_JIUWEN_MEMORY_WRITE_TIMEOUT", raising=False)
    # Even when the recall budget is explicitly tiny, a write gets the write
    # default — the two budgets are independent.
    monkeypatch.setenv("DEPLOYFIX_JIUWEN_MEMORY_TIMEOUT", "1.5")
    assert memory_bridge.effective_write_timeout_s() == memory_bridge.DEFAULT_WRITE_TIMEOUT_S
    monkeypatch.setenv("DEPLOYFIX_JIUWEN_MEMORY_WRITE_TIMEOUT", "40")
    assert memory_bridge.effective_write_timeout_s() == 40.0
    # Values below the usable floor are clamped, not honoured.
    assert memory_bridge.effective_write_timeout_s(1.0) == 5.0


def test_remember_uses_write_budget_and_reports_backend(monkeypatch):
    seen = {}

    def slow_backend(case):
        seen["timeout"] = None
        return True

    def fake_remember(case):
        return True

    monkeypatch.setattr(memory_bridge, "_jiuwen_remember", fake_remember)
    monkeypatch.setattr(memory_bridge, "_sqlite_remember", lambda case: False)
    monkeypatch.setenv("DEPLOYFIX_JIUWEN_MEMORY_WRITE_TIMEOUT", "20")
    backend = memory_bridge.remember({"signature": "sig x", "fix": "fix y"})
    assert backend == "jiuwen"
    assert memory_bridge.last_mode() == "jiuwen"

