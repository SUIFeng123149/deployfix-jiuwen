"""LLM 网关流式输出（v0.11.0）：增量回调 / tool_calls 分片拼接 / 未吐字则回退非流式。"""

from __future__ import annotations

import json

import httpx
import pytest

from deployfix.llm.gateway import LLMError, LLMGateway, ProviderConfig

_SSE = (
    'data: {"choices":[{"delta":{"content":"你好"}}]}\n\n'
    'data: {"choices":[{"delta":{"content":"，世界"}}]}\n\n'
    'data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1",'
    '"function":{"name":"exec_command","arguments":"{\\"cmd\\":"}}]}}]}\n\n'
    'data: {"choices":[{"delta":{"tool_calls":[{"index":0,'
    '"function":{"arguments":"\\"ls\\"}"}}]}}]}\n\n'
    'data: {"choices":[],"usage":{"prompt_tokens":10,"completion_tokens":4}}\n\n'
    "data: [DONE]\n\n"
)


def _provider() -> ProviderConfig:
    return ProviderConfig(name="api", base_url="https://example.test/v1",
                          model="m", api_key="sk-" + "a" * 30)


def _gateway(handler) -> LLMGateway:
    return LLMGateway(providers=[_provider()], retries_per_provider=1,
                      transport=httpx.MockTransport(handler))


def test_stream_collects_content_and_deltas():
    deltas: list[str] = []

    def handler(request: httpx.Request) -> httpx.Response:
        body = json.loads(request.content)
        assert body["stream"] is True
        return httpx.Response(200, text=_SSE)

    result = _gateway(handler).chat([{"role": "user", "content": "hi"}],
                                    stream=True, on_delta=deltas.append)
    assert deltas == ["你好", "，世界"]
    assert result.content == "你好，世界"
    assert len(result.tool_calls) == 1
    call = result.tool_calls[0]
    assert call.name == "exec_command" and call.parsed_arguments == {"cmd": "ls"}
    assert result.usage == {"prompt_tokens": 10, "completion_tokens": 4}


def test_stream_falls_back_when_no_delta_emitted():
    """provider 不支持 stream（400）且尚未吐字 → 自动退回非流式，行为不回退。"""
    deltas: list[str] = []
    seen: list[bool] = []

    def handler(request: httpx.Request) -> httpx.Response:
        body = json.loads(request.content)
        seen.append(bool(body.get("stream")))
        if body.get("stream"):
            return httpx.Response(400, text="stream not supported")
        return httpx.Response(200, json={"choices": [{"message": {"content": "非流式回答"}}],
                                         "usage": {"prompt_tokens": 1}})

    result = _gateway(handler).chat([{"role": "user", "content": "hi"}],
                                    stream=True, on_delta=deltas.append)
    assert result.content == "非流式回答"
    assert deltas == [] and seen == [True, False]


def test_stream_error_after_delta_is_raised(monkeypatch):
    """已经吐过字再失败 → 如实报错（不能静默重来，前端已显示内容）。"""
    gateway = _gateway(lambda request: httpx.Response(200, text=""))
    deltas: list[str] = []

    def fake_stream(provider, messages, tools, temperature, direct, on_delta):
        on_delta("半句")
        raise httpx.ReadError("connection lost")

    monkeypatch.setattr(gateway, "_chat_once_stream", fake_stream)
    with pytest.raises(Exception) as exc:
        gateway.chat([{"role": "user", "content": "hi"}], stream=True, on_delta=deltas.append)
    assert "connection lost" in str(exc.value)
    assert deltas == ["半句"]


def test_stream_http_error_falls_back_then_reports():
    """流式与非流式都失败 → 抛 LLMError（provider 链失败语义不变）。"""
    def handler(request: httpx.Request) -> httpx.Response:
        return httpx.Response(401, text="bad key")

    with pytest.raises(LLMError, match="HTTP 401"):
        _gateway(handler).chat([{"role": "user", "content": "hi"}],
                               stream=True, on_delta=lambda _: None)


def test_non_streaming_path_unchanged():
    def handler(request: httpx.Request) -> httpx.Response:
        body = json.loads(request.content)
        assert "stream" not in body
        return httpx.Response(200, json={"choices": [{"message": {
            "content": "普通回答",
            "tool_calls": [{"id": "c1", "function": {"name": "read_file",
                                                     "arguments": '{"path":"a"}'}}],
        }}], "usage": {"prompt_tokens": 3}})

    result = _gateway(handler).chat([{"role": "user", "content": "hi"}])
    assert result.content == "普通回答"
    assert result.tool_calls[0].parsed_arguments == {"path": "a"}
