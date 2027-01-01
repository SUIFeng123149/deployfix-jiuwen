from __future__ import annotations

import asyncio

import pytest

from ojw import runtime


class FlakyAgent:
    """Fails with the given exceptions, then returns ok."""

    def __init__(self, failures):
        self.failures = list(failures)
        self.calls = 0
        self.error = None

    async def invoke(self, inputs, session=None):
        self.calls += 1
        if self.failures:
            exc = self.failures.pop(0)
            if isinstance(exc, str):
                # Simulate an SDK that swallows the provider error into an attribute.
                self.error = RuntimeError(exc)
                raise RuntimeError("agent invocation failed")
            raise exc
        return {"output": "ok"}


@pytest.fixture(autouse=True)
def _fast(monkeypatch):
    delays = []
    async def fake_sleep(delay):
        delays.append(delay)
    monkeypatch.setattr(runtime, "_retry_sleep", fake_sleep)
    return delays


def _run(agent):
    return asyncio.run(runtime._invoke_with_retry(agent, {"query": "q"}, object(), agent_name="Verifier"))


def test_transient_timeout_is_retried_then_succeeds(_fast):
    agent = FlakyAgent([TimeoutError("Request timed out"), ConnectionError("reset by peer")])
    result = _run(agent)
    assert result == {"output": "ok"}
    assert agent.calls == 3
    assert _fast == [2.0, 5.0]


def test_rate_limit_is_retried(_fast):
    agent = FlakyAgent([Exception("Error code: 429 - rate limit exceeded")])
    assert _run(agent) == {"output": "ok"}
    assert agent.calls == 2


def test_insufficient_balance_is_terminal_and_not_retried(_fast):
    agent = FlakyAgent(['Error code: 402 - Insufficient Balance'])
    with pytest.raises(RuntimeError):
        _run(agent)
    assert agent.calls == 1
    assert _fast == []


def test_invalid_api_key_is_terminal(_fast):
    agent = FlakyAgent([Exception("Error code: 401 - invalid api key")])
    with pytest.raises(Exception):
        _run(agent)
    assert agent.calls == 1


def test_retry_budget_is_bounded(_fast):
    agent = FlakyAgent([TimeoutError("timed out")] * 5)
    with pytest.raises(TimeoutError):
        _run(agent)
    assert agent.calls == 4   # first call + 3 retries
    assert _fast == [2.0, 5.0, 10.0]


def test_wrapped_sdk_billing_error_is_detected(_fast):
    class Wrapped(Exception):
        pass

    agent = FlakyAgent([Wrapped("request failed")])
    agent.error = RuntimeError("Insufficient Balance")
    with pytest.raises(Wrapped):
        _run(agent)
    assert agent.calls == 1

