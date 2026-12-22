"""LLM 网关单测：provider 链降级 + function calling 解析（httpx.MockTransport，不联网）。"""

from __future__ import annotations

import json
import os

import httpx
import pytest

from deployfix.llm.gateway import LLMError, LLMGateway, ProviderConfig


def _provider(name: str, model: str = "test-model", base_url: str = "https://fake.local/v1") -> ProviderConfig:
    return ProviderConfig(name=name, base_url=base_url, model=model, api_key="k")


def _response(content: str | None = None, tool_calls: list | None = None, status: int = 200) -> httpx.Response:
    message: dict = {"role": "assistant", "content": content}
    if tool_calls:
        message["tool_calls"] = tool_calls
    return httpx.Response(status, json={"choices": [{"message": message}]})


def test_provider_fallback_on_500():
    calls: list[str] = []

    def handler(request: httpx.Request) -> httpx.Response:
        calls.append(request.url.path)
        if request.url.host == "bad.local":
            return httpx.Response(500, text="boom")
        return _response(content="ok from good")

    transport = httpx.MockTransport(handler)
    gateway = LLMGateway(
        providers=[_provider("bad", "bad-local", "https://bad.local/v1"), _provider("good")],
        transport=transport,
    )
    result = gateway.chat([{"role": "user", "content": "hi"}])
    assert result.content == "ok from good"
    assert result.provider.startswith("good")
    assert set(calls) == {"/v1/chat/completions"}   # 同一 URL 路径，但调用了两次（降级）


@pytest.mark.slow
def test_all_providers_fail_raises():
    def handler(request: httpx.Request) -> httpx.Response:
        return httpx.Response(502, text="down")

    gateway = LLMGateway(
        providers=[_provider("a"), _provider("b")],
        transport=httpx.MockTransport(handler),
    )
    with pytest.raises(LLMError) as exc_info:
        gateway.chat([{"role": "user", "content": "hi"}])
    assert "a" in str(exc_info.value) and "b" in str(exc_info.value)


def test_tool_call_parsing():
    def handler(request: httpx.Request) -> httpx.Response:
        return _response(tool_calls=[{
            "id": "call_1",
            "type": "function",
            "function": {
                "name": "exec_command",
                "arguments": json.dumps({"argv": ["docker", "ps"], "justification": "查看容器"}),
            },
        }])

    gateway = LLMGateway(providers=[_provider("t")], transport=httpx.MockTransport(handler))
    result = gateway.chat([{"role": "user", "content": "x"}], tools=[{"type": "function"}])
    assert len(result.tool_calls) == 1
    tc = result.tool_calls[0]
    assert tc.name == "exec_command"
    assert tc.parsed_arguments["argv"] == ["docker", "ps"]


def test_malformed_arguments_tolerated():
    def handler(request: httpx.Request) -> httpx.Response:
        return _response(tool_calls=[{
            "id": "c2", "type": "function",
            "function": {"name": "read_file", "arguments": "{not json"},
        }])

    gateway = LLMGateway(providers=[_provider("t")], transport=httpx.MockTransport(handler))
    result = gateway.chat([{"role": "user", "content": "x"}])
    assert result.tool_calls[0].parsed_arguments == {}      # 不抛异常，留给工具层容错


@pytest.mark.slow
def test_dead_proxy_env_hint(monkeypatch):
    """回归：环境有代理变量且全部失败时，错误信息应提示代理可能未运行。"""
    def handler(request: httpx.Request) -> httpx.Response:
        return httpx.Response(500, text="down")

    monkeypatch.setenv("all_proxy", "http://127.0.0.1:7897")
    gateway = LLMGateway(providers=[_provider("a")], transport=httpx.MockTransport(handler))
    with pytest.raises(LLMError) as exc_info:
        gateway.chat([{"role": "user", "content": "hi"}])
    assert "代理" in str(exc_info.value)


def test_transient_retry_then_success():
    """回归：连接/5xx 瞬态故障应重试后成功，而不是直接降级/报错。"""
    calls = {"n": 0}

    def handler(request: httpx.Request) -> httpx.Response:
        calls["n"] += 1
        if calls["n"] <= 2:
            return httpx.Response(502, text="gateway blip")
        return _response(content="ok after retries")

    gateway = LLMGateway(providers=[_provider("a")], transport=httpx.MockTransport(handler))
    result = gateway.chat([{"role": "user", "content": "hi"}])
    assert result.content == "ok after retries"
    assert calls["n"] == 3                       # 重试了 2 次


@pytest.mark.slow
def test_env_proxy_fallback_and_final_error(monkeypatch):
    """回归：环境有代理且失败时，自动剥离代理直连再试；两者都失败仍清错不崩溃。"""
    def handler(request: httpx.Request) -> httpx.Response:
        return httpx.Response(502, text="down")

    monkeypatch.setenv("https_proxy", "http://127.0.0.1:7897")
    gateway = LLMGateway(providers=[_provider("a")], transport=httpx.MockTransport(handler))
    with pytest.raises(LLMError) as exc_info:
        gateway.chat([{"role": "user", "content": "hi"}])
    assert "所有 LLM provider 均失败" in str(exc_info.value)


def test_no_retry_on_4xx():
    """回归：401/400 等确定性错误不浪费重试。"""
    calls = {"n": 0}

    def handler(request: httpx.Request) -> httpx.Response:
        calls["n"] += 1
        return httpx.Response(401, text="bad key")

    gateway = LLMGateway(providers=[_provider("a")], transport=httpx.MockTransport(handler))
    with pytest.raises(LLMError):
        gateway.chat([{"role": "user", "content": "hi"}])
    assert calls["n"] == 1                       # 只试一次


def test_no_providers_raises():
    with pytest.raises(LLMError):
        LLMGateway(providers=[]).chat([{"role": "user", "content": "x"}])


# ── v0.41.0：按配置构造网关（意图判定曾丢掉 config 参数） ──────────────────
def test_gateway_for_config_reads_providers_and_timeout():
    from deployfix.llm.gateway import gateway_for_config

    cfg = {"llm": {"timeout_s": 42, "providers": [
        {"name": "slow", "base_url": "https://b.local/v1", "model": "m2", "priority": 5},
        {"name": "first", "base_url": "https://a.local/v1", "model": "m1", "priority": 1},
    ]}}
    gw = gateway_for_config(cfg)
    assert [p.name for p in gw.providers] == ["first", "slow"]     # priority 升序
    assert gw.timeout == 42.0                                     # 用配置的超时，不是写死的 60s
    assert gw.retries_per_provider == 1                            # 入口快判：单次重试


def test_gateway_for_config_defaults_timeout_to_240():
    from deployfix.llm.gateway import gateway_for_config

    gw = gateway_for_config({"llm": {"providers": [{"name": "a", "model": "m"}]}})
    assert gw.timeout == 240.0
    gw = gateway_for_config({"llm": {"providers": [{"name": "a", "model": "m"}],
                                     "timeout_s": "abc"}})
    assert gw.timeout == 240.0                                    # 坏值不炸，回到默认


def test_gateway_for_config_falls_back_to_default_config(monkeypatch):
    """传进来的配置没有 provider 链（局部配置）→ 回落默认配置文件，
    避免"配置对象不全 → 入口静默降级成关键词规则"这种难查的退化。"""
    from deployfix.llm.gateway import gateway_for_config

    monkeypatch.setattr("deployfix.llm.gateway.load_config",
                        lambda: {"llm": {"providers": [{"name": "file", "model": "fm"}]}})
    gw = gateway_for_config({"llm": {}})
    assert [p.name for p in gw.providers] == ["file"]


def test_gateway_for_config_without_config_reads_default_file(monkeypatch):
    """不传配置（None）→ 读默认配置文件（CLI 老行为保持）。"""
    from deployfix.llm.gateway import ProviderConfig, gateway_for_config

    monkeypatch.setattr("deployfix.llm.gateway.load_config",
                        lambda: {"llm": {"providers": [{"name": "file", "model": "fm"}]}})
    gw = gateway_for_config(None)
    assert [p.name for p in gw.providers] == ["file"]
    assert isinstance(gw.providers[0], ProviderConfig)


# ── v0.8.12 网关审计回归 ─────────────────────────────────────────────────
def test_sticky_starts_from_last_success():
    """sticky 修正：上次成功 provider 下次**优先**（原 idx+1 写反 → 每次先戳下一个，
    成功者反而排最后；API 成功后每次调用都会先空戳一遍本地模型）。"""
    order: list[str] = []

    def handler(request: httpx.Request) -> httpx.Response:
        order.append(request.url.host)
        if request.url.host == "a.local":
            return httpx.Response(500, text="boom")
        return _response(content="ok")

    transport = httpx.MockTransport(handler)
    gateway = LLMGateway(
        providers=[_provider("a", "a-local", "https://a.local/v1"),
                   _provider("b", "b-local", "https://b.local/v1")],
        transport=transport, retries_per_provider=1,
    )
    assert gateway.chat([{"role": "user", "content": "hi"}]).content == "ok"   # a 败 → b 成功
    assert order == ["a.local", "b.local"]
    gateway.chat([{"role": "user", "content": "hi2"}])                          # b 应被优先且必成功
    assert order[-1] == "b.local" and "a.local" not in order[2:]               # a 未被重复戳


def test_direct_fallback_success_memoized(monkeypatch):
    """双路由回退成功 → 记忆 no_proxy：后续调用直连优先，不再每次重复死代理全链。
    且全程不改全局环境变量（线程安全）。"""
    monkeypatch.setenv("https_proxy", "http://127.0.0.1:7897")
    calls = {"n": 0, "direct_flags": []}

    def handler(request: httpx.Request) -> httpx.Response:
        calls["n"] += 1
        if calls["n"] >= 2:
            return _response(content="ok direct")
        return httpx.Response(502, text="down")

    gateway = LLMGateway(providers=[_provider("a")], transport=httpx.MockTransport(handler),
                         retries_per_provider=1)
    original = gateway._chat_chain

    def spy(messages, tools, temperature, direct=False, stream=False, on_delta=None):
        calls["direct_flags"].append(direct)
        return original(messages, tools, temperature, direct, stream=stream, on_delta=on_delta)

    gateway._chat_chain = spy
    assert gateway.chat([{"role": "user", "content": "hi"}]).content == "ok direct"
    assert gateway._no_proxy is True
    assert calls["direct_flags"] == [False, True]       # 先代理链、后直连链
    assert os.environ.get("https_proxy") == "http://127.0.0.1:7897"   # 全局环境原封未动

    calls["n"] += 0
    gateway.chat([{"role": "user", "content": "hi2"}])
    assert calls["direct_flags"][-1] is True            # 记忆后直连优先（不再先走代理）


def test_local_model_status_probe_in_error(monkeypatch):
    """Q1：Ollama 模型未拉取/服务未运行 → LLMError 附带精确就绪度提示（可行动的排查指引）。"""
    def handler(request: httpx.Request) -> httpx.Response:
        if request.url.path.endswith("/api/tags"):
            return httpx.Response(200, json={"models": [
                {"name": "llama3:8b"}, {"name": "qwen2.5:7b"}]})
        return httpx.Response(502, text="down")

    import deployfix.llm.gateway as gw

    # 就绪度探测（_chat_chain 内）走 fake httpx → tags transport；chat 本身走 gateway transport
    monkeypatch.setattr(gw, "httpx", _make_fake_httpx(httpx.MockTransport(
        lambda req: httpx.Response(200, json={"models": [{"name": "llama3:8b"}]}))))
    transport = httpx.MockTransport(handler)
    gateway = LLMGateway(
        providers=[ProviderConfig(name="local", base_url="http://localhost:11434/v1",
                                  model="qwen2.5:14b", api_key="")],
        transport=transport, retries_per_provider=1,
    )
    with pytest.raises(LLMError) as exc_info:
        gateway.chat([{"role": "user", "content": "hi"}])
    assert "本地模型就绪度" in str(exc_info.value)
    assert "ollama pull qwen2.5:14b" in str(exc_info.value)      # 模型未拉取 → 具体命令


def test_ollama_status_ready_returns_empty(monkeypatch):
    """就绪探测：服务可达且模型已拉取 → 返回空（无提示）。"""
    from deployfix.llm.gateway import ollama_model_status

    def handler(request: httpx.Request) -> httpx.Response:
        return httpx.Response(200, json={"models": [{"name": "qwen2.5:14b"}]})

    import deployfix.llm.gateway as gw

    fake = _make_fake_httpx(httpx.MockTransport(handler))
    monkeypatch.setattr(gw, "httpx", fake)
    p = ProviderConfig(name="local", base_url="http://localhost:11434/v1",
                       model="qwen2.5:14b", api_key="")
    assert ollama_model_status(p) == ""


def _make_fake_httpx(transport):
    """gateway 模块 httpx 的测试替身：探测走 MockTransport（不走真实网络）。"""
    class _FakeClient:
        def __init__(self):
            self._t = transport

        def __enter__(self):
            return self

        def __exit__(self, *a):
            return False

        def get(self, url, **kw):
            return self._t.handle_request(httpx.Request("GET", url))

    class _FakeHttpx:
        Timeout = lambda *a, **kw: None   # noqa: E731
        Client = lambda *a, **kw: _FakeClient()   # noqa: E731

    return _FakeHttpx
