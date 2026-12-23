"""四个专职 Agent 的 openJiuwen 装配（N1 的「真建」那一半）。

## 这个模块存在的理由

`orchestrator.py` 是**编排骨架**：它只负责「按固定顺序走、每步交棒带理由」，
并且不 import 任何传输实现。真正把 ReActAgent / WorkflowAgent 建出来、把
MCP 工具按白名单挂上去的，是这里。

分成两个模块的好处：**编排正确**与**连得上 openJiuwen** 是两条独立判据 ——
没有 openJiuwen 的机器照样能跑编排判据，装了之后跑装配判据。

## 开关（`DEPLOYFIX_JIUWEN_AGENTS`）

- 默认开；显式假值关闭，调用方回落单体；**不 import openjiuwen**；
- 开但 openJiuwen 不可用：返回 `None` 并记录原因；
- 开且可用：真的建四个 ReActAgent，把白名单用 `set_mcp_tool_allowlist` 钉上去。

`build()` **不调用模型**：建 Agent 与跑 Agent 是两件事，建的成本应该在
启动时一次付清，而不是每次排障都重新付。
"""
from __future__ import annotations

import os

import pytest

from ojw.agents import allowlist, assembly


def test_gate_off_returns_none_without_touching_jiuwen(monkeypatch):
    """显式关掉 ⇒ 不建、不 import。"""
    monkeypatch.setenv("DEPLOYFIX_JIUWEN_AGENTS", "0")
    assert assembly.enabled() is False
    assert assembly.build() is None


def test_gate_is_enabled_by_default(monkeypatch, tmp_path):
    assembly._last_unavailable = ""
    monkeypatch.delenv("DEPLOYFIX_JIUWEN_AGENTS", raising=False)
    monkeypatch.setattr(assembly, "jiuwen_available", lambda: True)
    monkeypatch.setenv("DEPLOYFIX_HOME", str(tmp_path))
    assert assembly.enabled() is True
    assert assembly.enabled(lambda _: "") is True
    assert assembly.build(lambda _: "") is None
    assert "模型配置" in assembly.unavailable_reason()


def test_gate_reads_the_same_values_as_the_go_side():
    """与 Go 侧 GatesFrom 同口径：显式假值关闭，其余值开启。"""
    for raw, want in [("1", True), ("true", True), ("YES", True),
                      ("0", False), ("off", False), ("", True), (None, True)]:
        assert assembly.gate_value(raw) is want, raw
    for raw in ("2", "y", "true "):
        assert assembly.gate_value(raw) is True, raw


def test_build_maps_each_state_to_its_agent_name():
    """四个状态各有一个专职 Agent，名字与 spec §3 表逐字一致。"""
    assert assembly.AGENT_NAMES == ("IntakeScout", "DependencyPlanner", "Diagnoser", "Verifier")
    assert assembly.agent_for("INTAKE") == "IntakeScout"
    assert assembly.agent_for("VERIFY") == "Verifier"


def test_allowlist_is_pushed_per_agent():
    """白名单落到 AbilityManager 时**逐条**一致（多一个就是越权）。"""
    pytest.importorskip("openjiuwen", reason="装配判据要真的 openjiuwen；没装算 SKIP 不算通过")
    pushed: dict[str, list[str]] = {}

    class FakeAbilityManager:
        def __init__(self, owner):
            self._owner = owner
            self.registered: list = []

        def add(self, ability):
            self.registered.append(ability)

        def set_mcp_tool_allowlist(self, server, tool_names):
            pushed[self._owner] = sorted(str(n) for n in tool_names)

    class FakeAgent:
        def __init__(self, name):
            self.name = name
            self.ability_manager = FakeAbilityManager(name)

    server = assembly.server_config("/tmp/fake-mcp")
    for name in assembly.AGENT_NAMES:
        assembly.attach_allowlist(FakeAgent(name), server, name)
    for name in assembly.AGENT_NAMES:
        assert pushed[name] == sorted(allowlist.ALLOWLISTS[name]), name


def test_attach_allowlist_refuses_unknown_agent():
    """没有白名单的 Agent 名字 ⇒ 报错（不许「默认全放行」）。"""
    pytest.importorskip("openjiuwen", reason="装配判据要真的 openjiuwen；没装算 SKIP 不算通过")

    class FakeAgent:
        class ability_manager:
            @staticmethod
            def add(server):
                raise AssertionError("未知 Agent 不该走到 add")

            @staticmethod
            def set_mcp_tool_allowlist(server, tool_names):
                raise AssertionError("不该走到这里")

    with pytest.raises(KeyError):
        assembly.attach_allowlist(FakeAgent(), assembly.server_config("/tmp/x"), "Nobody")


def test_server_config_is_stdio_and_points_at_the_binary():
    pytest.importorskip("openjiuwen", reason="装配判据要真的 openjiuwen；没装算 SKIP 不算通过")
    server = assembly.server_config("/tmp/deployfix-mcp")
    assert server.server_name == assembly.MCP_SERVER_NAME
    # 解析后的路径一律**绝对**（子进程 cwd 不由我们决定）；Windows 上还带盘符。
    assert os.path.isabs(server.server_path)
    assert server.server_path.endswith("deployfix-mcp")
    assert server.client_type == "stdio"


def test_assembly_unavailable_falls_back_with_reason(monkeypatch):
    """openJiuwen 不在 ⇒ 回退并记录原因，而不是留下半成品。"""
    monkeypatch.setenv("DEPLOYFIX_JIUWEN_AGENTS", "1")
    monkeypatch.setattr(assembly, "jiuwen_available", lambda: False)
    assert assembly.build() is None
    assert "openJiuwen" in assembly.unavailable_reason()


def test_assembly_without_model_config_falls_back_with_reason(monkeypatch, tmp_path):
    monkeypatch.setenv("DEPLOYFIX_JIUWEN_AGENTS", "1")
    monkeypatch.setenv("DEPLOYFIX_HOME", str(tmp_path))
    monkeypatch.setattr(assembly, "jiuwen_available", lambda: True)
    for key in ("DEPLOYFIX_JIUWEN_API_BASE", "DEPLOYFIX_JIUWEN_MODEL"):
        monkeypatch.delenv(key, raising=False)
    assert assembly.build() is None
    assert "模型配置" in assembly.unavailable_reason()

# ── 三个「不做就静默失效」的接线（2026-11-29 真机踩出来的） ─────────────────
#
# 这三条的共同点：**都不报错**，只是让 Agent 拿着 0 个工具去硬编。
# 最坏的一种失败 —— 看起来跑完了，什么也没干。

def test_server_must_be_registered_not_just_allowlisted():
    """只设白名单不登记服务器 ⇒ Agent 的工具面恒 0 条（真机踩到）。

    openJiuwen 的 set_mcp_tool_allowlist 只写**策略**
    （_mcp_tool_allowlists），工具的**来源**在 _mcp_servers 里，
    那个格子只有 add(server) 会填。
    """
    pytest.importorskip("openjiuwen", reason="装配判据要真的 openjiuwen；没装算 SKIP 不算通过")
    events: list[str] = []

    class FakeAbilityManager:
        def add(self, ability):
            events.append("add")

        def set_mcp_tool_allowlist(self, server, tool_names):
            events.append("allowlist")

    class FakeAgent:
        ability_manager = FakeAbilityManager()

    assembly.attach_allowlist(FakeAgent(), assembly.server_config("/tmp/x"), "IntakeScout")
    assert events == ["add", "allowlist"], f"必须先登记服务器再设白名单，实际 {events}"


def test_stdio_params_carry_command():
    """stdio 客户端从 params['command'] 取可执行文件；只给 args ⇒ 连接必失败。"""
    pytest.importorskip("openjiuwen", reason="装配判据要真的 openjiuwen；没装算 SKIP 不算通过")
    server = assembly.server_config("/tmp/deployfix-mcp")
    assert isinstance(server.params, dict), server.params
    assert server.params.get("command"), f"params 必须带 command：{server.params}"


def test_model_config_fills_model_client_config():
    """只赋属性不调 configure_model_client ⇒ 首次推理 ValueError。"""
    pytest.importorskip("openjiuwen", reason="装配判据要真的 openjiuwen；没装算 SKIP 不算通过")
    # 凭据是真装配的一部分：providers 校验 api_key 非空（空串会当场报 181002）。
    config = assembly.model_config(lambda name: {
        "DEPLOYFIX_API_KEY": "k",
        "DEPLOYFIX_JIUWEN_API_BASE": "https://api.deepseek.com/v1",
        "DEPLOYFIX_JIUWEN_MODEL": "deepseek-chat",
    }.get(name, ""))
    assert getattr(config, "model_client_config", None) is not None, (
        "model_client_config 是空的：首次推理会抛 ValueError"
    )


def test_model_config_reads_overrides_from_env():
    """模型名 / 端点可被环境变量覆盖（换服务商不必改代码）。"""
    pytest.importorskip("openjiuwen", reason="装配判据要真的 openjiuwen；没装算 SKIP 不算通过")
    env = {
        "DEPLOYFIX_JIUWEN_MODEL": "some-model",
        "DEPLOYFIX_JIUWEN_API_BASE": "https://example.invalid/v1",
        "DEPLOYFIX_API_KEY": "k",
    }
    config = assembly.model_config(env.get)
    assert config.model_name == "some-model"
    assert config.api_base == "https://example.invalid/v1"


def test_model_settings_default_to_deployfix_primary_provider(tmp_path):
    path = tmp_path / "config.toml"
    path.write_text("""
[[llm.providers]]
name = "ollama"
base_url = "http://localhost:11434/v1"
model = "qwen2.5:14b"
priority = 1

[[llm.providers]]
name = "api"
base_url = "https://api.deepseek.com/v1"
model = "deepseek-chat"
api_key = "sk-test"
priority = 2
""", encoding="utf-8")
    settings = assembly.resolve_model_settings(path, lambda _: "")
    assert settings == {
        "provider": "OpenAI",
        "api_key": "sk-test",
        "api_base": "https://api.deepseek.com/v1",
        "model": "deepseek-chat",
    }


def test_model_settings_require_config_instead_of_mistral_default(tmp_path):
    settings_path = tmp_path / "config.toml"
    with pytest.raises(RuntimeError, match="模型配置"):
        assembly.resolve_model_settings(settings_path, lambda _: "")


def test_server_env_carries_write_gate():
    """写闸门必须**显式**传进 stdio 子进程。

    真机踩到（2026-11-30）：mcp 的 stdio 客户端只传一份白名单环境变量，
    `DEPLOYFIX_JIUWEN_MCP_WRITE` 不在里面 —— 不显式传就静默丢掉写闸门，
    表现是四个 Agent 全都只分析不修复，而且**一声不响**。
    """
    pytest.importorskip("openjiuwen", reason="装配判据要真的 openjiuwen；没装算 SKIP 不算通过")
    from ojw.agents import assembly

    on = assembly.server_config("x", "", lambda n: {"DEPLOYFIX_JIUWEN_MCP_WRITE": "1"}.get(n, ""))
    off = assembly.server_config("x", "", lambda n: "")
    assert on.params["env"].get("DEPLOYFIX_JIUWEN_MCP_WRITE") == "1"
    assert "DEPLOYFIX_JIUWEN_MCP_WRITE" not in off.params.get("env", {})


def test_resolve_binary_returns_absolute_path():
    """解析出来的路径必须是**绝对**的：子进程 cwd 不由我们决定。"""
    from ojw.agents import assembly

    import os as _os
    resolved = assembly.resolve_binary(_os.path.join("integrations", "jiuwen", "bin", "deployfix-mcp"))
    assert _os.path.isabs(resolved), f"必须绝对路径，实际：{resolved}"

def test_child_env_forwards_tool_network_gates():
    """工具自己的网络闸门必须传进子进程（2026-11-30 真机踩到的同一类静默失效）。

    现象：四 Agent 档里 `verify_probe` 一直回「网络探测未执行（闸门未开：
    DEPLOYFIX_VERIFY_ALLOW_NETWORK=1）」，Verifier 拿不到任何证据、整批打转。
    根因与写闸门那次完全一样：装配层只转交了它「认识」的那一个键。
    """
    from ojw.agents import assembly

    env = assembly.child_env(lambda n: {
        "DEPLOYFIX_VERIFY_ALLOW_NETWORK": "1",
        "DEPLOYFIX_TOOLS_ALLOW_NETWORK": "1",
        "DEPLOYFIX_JIUWEN_MCP_WRITE": "1",
    }.get(n, ""))
    assert env.get("DEPLOYFIX_VERIFY_ALLOW_NETWORK") == "1"
    assert env.get("DEPLOYFIX_TOOLS_ALLOW_NETWORK") == "1"
    assert env.get("DEPLOYFIX_JIUWEN_MCP_WRITE") == "1"


def test_child_env_removes_gates_that_are_off(monkeypatch):
    """本进程开着、调用方说关 —— 以调用方为准（否则单测会继承宿主的闸门）。"""
    from ojw.agents import assembly

    monkeypatch.setenv("DEPLOYFIX_VERIFY_ALLOW_NETWORK", "1")
    env = assembly.child_env(lambda n: "")
    assert "DEPLOYFIX_VERIFY_ALLOW_NETWORK" not in env


def test_every_declared_gate_is_a_deployfix_key():
    """转交清单里不许混进非 DEPLOYFIX_ 的键：那会把宿主环境的别的东西带出去。"""
    from ojw.agents import assembly

    assert assembly.GATE_KEYS
    for key in assembly.GATE_KEYS:
        assert key.startswith("DEPLOYFIX_"), key



def test_server_id_is_unique_per_project_root():
    """每个项目一个 `server_id` —— 否则后注册的会静默复用先注册的那份配置。

    实测（2026-11-30）：同一批里连着注册两个不同 `--project-root`，
    第二个返回 `Ok`，但 `get_mcp_server_config` 拿到的 args 仍是第一个项目。
    表现是整批评测 18 个场景全在改第一个场景的目录。
    """
    pytest.importorskip("openjiuwen", reason="装配判据要真的 openjiuwen；没装算 SKIP 不算通过")
    from ojw.agents import assembly

    a = assembly.server_config("x", "D:/tmp/proj-a")
    b = assembly.server_config("x", "D:/tmp/proj-b")
    same = assembly.server_config("x", "D:/tmp/proj-a")
    assert a.server_id != b.server_id, "不同项目必须不同 server_id"
    assert a.server_id == same.server_id, "同一项目要稳定，否则每次 builD 都新建一份"
    assert a.server_name == b.server_name == "deployfix", "对外的 server_name 不变（工具名前缀依赖它）"


def test_server_id_without_project_is_the_bare_name():
    """没有项目根时退回裸名 —— 那是「进程级唯一」的语义，不该凭空造后缀。"""
    pytest.importorskip("openjiuwen", reason="装配判据要真的 openjiuwen；没装算 SKIP 不算通过")
    from ojw.agents import assembly

    assert assembly.server_config("x", "").server_id == assembly.MCP_SERVER_NAME
