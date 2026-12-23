"""模型配置应从环境变量读取，不绑定固定服务商和固定模型。"""

from ojw.agents import assembly


def test_model_config_uses_explicit_values(monkeypatch):
    seen = {}

    class Config:
        def __init__(self, **kwargs):
            seen.update(kwargs)

        def configure_model_client(self, **kwargs):
            seen.update(kwargs)

    import types
    import sys

    module = types.ModuleType("openjiuwen")
    module.__path__ = []
    core = types.ModuleType("openjiuwen.core")
    core.__path__ = []
    single_agent = types.ModuleType("openjiuwen.core.single_agent")
    single_agent.ReActAgentConfig = Config
    module.core = core
    core.single_agent = single_agent
    monkeypatch.setitem(sys.modules, "openjiuwen", module)
    monkeypatch.setitem(sys.modules, "openjiuwen.core", core)
    monkeypatch.setitem(sys.modules, "openjiuwen.core.single_agent", single_agent)

    assembly.model_config({
        "DEPLOYFIX_JIUWEN_MODEL_PROVIDER": "OpenAI",
        "DEPLOYFIX_JIUWEN_MODEL": "example-model",
        "DEPLOYFIX_JIUWEN_API_BASE": "https://example.invalid/v1",
        "DEPLOYFIX_API_KEY": "test-key",
    }.get)

    assert seen["model_name"] == "example-model"
    assert seen["api_base"] == "https://example.invalid/v1"


def test_missing_model_values_do_not_fall_back_to_a_provider():
    try:
        assembly.model_config({}.get)
    except assembly.AssemblyUnavailable as exc:
        message = str(exc)
    else:
        raise AssertionError("缺少模型配置时应抛出 AssemblyUnavailable")

    assert "DEPLOYFIX_JIUWEN_API_BASE" in message
    assert "DEPLOYFIX_JIUWEN_MODEL" in message
    assert "DEPLOYFIX_API_KEY" in message


def test_default_agents_require_configuration_instead_of_silent_fallback():
    try:
        assembly.build(getenv={}.get)
    except assembly.AssemblyUnavailable as exc:
        message = str(exc)
    else:
        raise AssertionError("未设置 agents 配置时应进入默认装配，而不是静默关闭")

    assert "openJiuwen" in message
