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
import sys
import json
import time
import threading

import pytest

from ojw.agents import allowlist, assembly
from ojw.mcp_client import MCPClient
from ojw import _install_openjiuwen_filelock_compat


def test_filelock_compatibility_adds_missing_private_reader(monkeypatch):
    soft = type(sys)("filelock._soft")
    marker = type(sys)("filelock._marker")
    marker._read_lock_file = lambda _path: (
        None, type("Stat", (), {"st_mtime": 12.5})())
    monkeypatch.setitem(sys.modules, "filelock._soft", soft)
    monkeypatch.setitem(sys.modules, "filelock._marker", marker)

    _install_openjiuwen_filelock_compat()

    assert soft._read_lock_file("missing") == ("", 12.5)


def test_call_result_recovers_legacy_data_when_sdk_drops_structured_content():
    client = MCPClient(["unused"])
    payload = {
        "jsonrpc": "2.0",
        "id": 1,
        "result": {
            "content": [{
                "type": "text",
                "text": json.dumps({
                    "ok": True,
                    "output": "probe passed",
                    "data": {
                        "project_health": "healthy",
                        "passed": True,
                        "evidence": ["exit=0"],
                    },
                }),
            }],
            "isError": False,
            "structuredResult": {
                "ok": True,
                "output": "probe passed",
                "data": None,
            },
        },
    }

    result = client.call_result(payload)

    assert result["ok"] is True
    assert result["text"] == "probe passed"
    assert result["data"]["passed"] is True
    assert result["data"]["evidence"] == ["exit=0"]


def test_mcp_client_close_does_not_block_reading_live_stderr(monkeypatch):
    from ojw import mcp_client

    class LiveStderr:
        closed = False

        def read(self):
            threading.Event().wait(10)

        def close(self):
            self.closed = True

    class LiveProcess:
        stdin = None

        def __init__(self):
            self.killed = False
            self.stderr = LiveStderr()
            self.wait_calls = 0

        def poll(self):
            return None

        def kill(self):
            self.killed = True

    monkeypatch.setattr(mcp_client, "_CLOSE_WAIT_S", 0.2)
    monkeypatch.setattr(
        mcp_client, "_CLOSE_TIMEOUT_ERROR",
        lambda _proc, timeout: TimeoutError("mcp", timeout))
    client = MCPClient(["unused"])
    client._proc = LiveProcess()
    process = client._proc
    def wait(timeout):
        process.wait_calls += 1
        if process.wait_calls == 1:
            raise mcp_client._CLOSE_TIMEOUT_ERROR(process, timeout)
        return 0

    process.wait = wait
    monkeypatch.setattr(mcp_client.threading, "Thread", lambda **_kwargs: None)
    started = time.monotonic()

    client.close()

    assert time.monotonic() - started < 1
    assert client._proc is None
    assert client._stderr == ""
    assert client._stderr_ready is True
    assert client._stderr_reader is None
    assert process.stderr.closed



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


def test_activate_preserves_runtime_progress_callbacks(tmp_path):
    """Per-run seam activation must not erase callbacks installed by runtime."""
    pytest.importorskip("openjiuwen", reason="装配判据要真的 openjiuwen；没装算 SKIP 不算通过")
    env = {
        "DEPLOYFIX_JIUWEN_AGENTS": "1",
        "DEPLOYFIX_API_KEY": "test-key",
        "DEPLOYFIX_JIUWEN_API_BASE": "https://example.invalid/v1",
        "DEPLOYFIX_JIUWEN_MODEL": "test-model",
    }
    assembled = assembly.build(
        "unused", str(tmp_path), getenv=lambda name: env.get(name, ""))
    assert assembled is not None
    seams = assembled.workflow_agent._deployfix_test_seams
    on_step = lambda step: step
    on_enter = lambda state, agent, started_ms: None
    seams.on_step = on_step
    seams.on_enter = on_enter
    seams.activate(
        run_agent=None, verify=None, verify_configured=False,
        preseeded_intake="")
    assert seams.on_step is on_step
    assert seams.on_enter is on_enter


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
        "api_key": "",
        "api_base": "http://localhost:11434/v1",
        "model": "qwen2.5:14b",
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


def test_child_env_preserves_an_explicit_browser_approval_choice():
    from ojw.agents import assembly

    explicit = {
        "DEPLOYFIX_JIUWEN_MCP_WRITE": "1",
        "DEPLOYFIX_JIUWEN_MCP_UNATTENDED": "0",
    }
    env = assembly.child_env(explicit.get)
    assert env["DEPLOYFIX_JIUWEN_MCP_UNATTENDED"] == "0"

    default = assembly.child_env(lambda name: {
        "DEPLOYFIX_JIUWEN_MCP_WRITE": "1",
    }.get(name, ""))
    assert default["DEPLOYFIX_JIUWEN_MCP_UNATTENDED"] == "1"


def test_child_env_puts_bundled_packages_first_for_pywin32(
        monkeypatch, tmp_path):
    from ojw.agents import assembly

    python = tmp_path / "runtime" / "python"
    packages = python / "Lib" / "site-packages"
    packages.mkdir(parents=True)
    monkeypatch.setattr(assembly.os, "name", "nt")
    monkeypatch.setattr(assembly.sys, "executable", str(python / "python.exe"))

    env = assembly.child_env(lambda name: {
        "PYTHONPATH": os.pathsep.join([
            str(python.parent), str(packages),
            r"D:\other\runtime",
        ]),
    }.get(name, ""))

    assert env["PYTHONPATH"].split(os.pathsep)[0] == str(packages)


def test_child_env_waits_for_a_real_browser_approval_when_available():
    from ojw.agents import assembly

    env = assembly.child_env(lambda name: {
        "DEPLOYFIX_JIUWEN_MCP_WRITE": "1",
        "DEPLOYFIX_JIUWEN_APPROVAL_URL": "http://127.0.0.1:43210/approval",
        "DEPLOYFIX_JIUWEN_APPROVAL_TOKEN": "test-token",
    }.get(name, ""))
    assert env["DEPLOYFIX_JIUWEN_MCP_UNATTENDED"] == "0"


def test_mcp_child_puts_package_root_before_runtime_root_for_pywin32(
        monkeypatch, tmp_path):
    from ojw import mcp_client

    prefix = tmp_path / "runtime"
    packages = prefix / "Lib" / "site-packages"
    packages.mkdir(parents=True)
    monkeypatch.setattr(mcp_client.sys, "prefix", str(prefix))
    client = mcp_client.MCPClient(
        [sys.executable, "-c",
         ("import json, os; print(json.dumps(dict(os.environ), "
          "ensure_ascii=True))")], {
            "PYTHONPATH": os.pathsep.join([
                str(prefix), str(packages),
                r"D:\other\runtime",
            ]),
        })
    seen = {}

    def request(_self, method, _params):
        seen["environment"] = json.loads(_self._proc.stdout.readline())
        return {}

    monkeypatch.setattr(mcp_client.MCPClient, "request", request)
    client.open()
    client.close()
    environment = seen["environment"]

    assert environment["PYTHONPATH"].split(os.pathsep)[0] == str(packages)


def test_server_config_forwards_shell_inventory_to_mcp():
    from ojw.agents import assembly

    shell = r"C:\Program Files\Git\usr\bin"
    server = assembly.server_config(
        assembly.resolve_binary("deployfix-mcp.exe"),
        r"D:\work\project",
        lambda name: {
            "DEPLOYFIX_API_KEY": "test-key",
            "DEPLOYFIX_GIT_USR_BIN": shell,
        }.get(name, ""),
    )

    assert server.params["env"]["DEPLOYFIX_GIT_USR_BIN"] == shell


def test_child_env_forwards_project_bound_headless_approval():
    from ojw.agents import assembly

    project = r"D:\work\project"
    env = assembly.child_env(lambda n: {
        "DEPLOYFIX_JIUWEN_MCP_WRITE": "1",
        "DEPLOYFIX_JIUWEN_MCP_UNATTENDED": "1",
        "DEPLOYFIX_JIUWEN_MCP_TIER2_UNSAFE_OFF": "1",
        "DEPLOYFIX_MCP_CONFIRM_CONTEXT": project,
    }.get(n, ""))
    assert env.get("DEPLOYFIX_JIUWEN_MCP_UNATTENDED") == "1"
    assert env.get("DEPLOYFIX_JIUWEN_MCP_TIER2_UNSAFE_OFF") == "1"
    assert env.get("DEPLOYFIX_MCP_CONFIRM_CONTEXT") == project


def test_child_env_enables_bounded_unattended_approval_only_with_write_gate():
    from ojw.agents import assembly

    on = assembly.child_env(lambda n: {
        "DEPLOYFIX_JIUWEN_MCP_WRITE": "1",
    }.get(n, ""))
    assert on.get("DEPLOYFIX_JIUWEN_MCP_UNATTENDED") == "1"
    off = assembly.child_env(lambda n: "")
    assert "DEPLOYFIX_JIUWEN_MCP_UNATTENDED" not in off
    probe = assembly.child_env(lambda n: {
        "DEPLOYFIX_JIUWEN_MCP_WRITE": "1",
        "DEPLOYFIX_JIUWEN_PROBE_ONLY": "1",
    }.get(n, ""))
    assert "DEPLOYFIX_JIUWEN_MCP_UNATTENDED" not in probe


def test_child_env_removes_gates_that_are_off(monkeypatch):
    """A gate passed by the caller wins over one inherited from pytest."""
    from ojw.agents import assembly

    monkeypatch.setenv("DEPLOYFIX_JIUWEN_SANDBOX", "1")
    env = assembly.child_env(lambda n: "" if n == "DEPLOYFIX_JIUWEN_SANDBOX" else None)
    assert "DEPLOYFIX_JIUWEN_SANDBOX" not in env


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


def test_mcp_project_root_is_normalized_to_one_pair():
    from ojw.agents import assembly

    args = assembly._mcp_args_with_project_root([
        "--keep",
        "--project-root", r"D:\stale",
        "--project-root", r"D:\other",
    ], r"D:\current")

    assert args == [
        "--keep", "--project-root", r"D:\current",
    ]
    assert args.count("--project-root") == 1


def test_verify_evidence_reuses_one_canonical_project_root(monkeypatch):
    from ojw.agents import assembly
    from ojw import mcp_client

    seen = {}

    class FakeClient:
        def __init__(self, argv, **_kwargs):
            seen["argv"] = argv

        def open(self):
            return self

        def call(self, *_args):
            return {
                "ok": True,
                "text": "HTTP 200 http://127.0.0.1:35823/",
            }

        def close(self):
            pass

    monkeypatch.setattr(mcp_client, "MCPClient", FakeClient)
    server = assembly.server_config("unused", r"D:\stale")
    server.params["args"].extend([
        "--project-root", r"D:\other",
    ])
    result = assembly._verify_evidence(server, 35823)

    assert result["probe_ok"] is True
    assert seen["argv"].count("--project-root") == 1
    root_index = seen["argv"].index("--project-root")
    assert seen["argv"][root_index + 1] == r"D:\stale"


def test_workflow_script_receipt_is_fresh_nonce_bound_and_exactly_deploy_sh(
        tmp_path, monkeypatch):
    from ojw.agents import assembly

    root = tmp_path / "project"
    root.mkdir()
    script = root / "deploy.sh"
    script.write_text("exit 0\n", encoding="utf-8")
    storage = tmp_path / "storage"
    receipts = storage / "receipts"
    receipts.mkdir(parents=True)
    nonce = "receipt-nonce"
    session = "mcp-session"
    payload = {
        "nonce": nonce,
        "root": str(root),
        "path": str(script),
        "stdout": "deployed from script",
        "recorded_at": int(time.time()),
        "sequence": 1,
    }
    (receipts / ("receipt-" + nonce + ".json")).write_text(
        json.dumps(payload), encoding="utf-8")
    env = {
        "DEPLOYFIX_MCP_CONFIRM_CONTEXT": str(root),
        "DEPLOYFIX_JIUWEN_SCRIPT_RECEIPT_ROOT": str(storage),
        "DEPLOYFIX_JIUWEN_SCRIPT_RECEIPT_NONCE": nonce,
    }
    receipt = assembly._workflow_script_receipt(env)
    assert receipt is not None
    assert receipt["stdout"] == "deployed from script"
    assert assembly._workflow_script_receipt(env) is not None
    payload["recorded_at"] = int(time.time()) - 600
    (receipts / ("receipt-" + nonce + ".json")).write_text(
        json.dumps(payload), encoding="utf-8")
    assert assembly._workflow_script_receipt(env) is None


def test_workflow_verify_accepts_go_tool_result_without_mcp_iserror(monkeypatch):
    from ojw.agents import assembly
    from ojw import mcp_client

    output = (
        "script 部署方式：已审查的项目脚本实际执行并成功退出（exit=0）\n"
        "脚本输出：deployed from script"
    )

    class FakeClient:
        def __init__(self, *_args, **_kwargs):
            pass

        def open(self):
            return self

        def call(self, *_args):
            return {
                "ok": True,
                "text": "HTTP 200 http://127.0.0.1:3000/\n" + output,
                "data": {
                    "project_health": "healthy",
                    "passed": True,
                    "evidence": [output],
                },
                "_mcp_result": {
                    "content": [{"type": "text", "text": output}],
                    "structuredContent": {
                        "ok": True, "output": output, "data": None,
                    },
                },
            }

        def close(self):
            pass

    monkeypatch.setattr(mcp_client, "MCPClient", FakeClient)
    result = assembly._verify_evidence(assembly.server_config(
        "unused", r"D:\work\project"))

    assert result["native_ok"] is True
    assert result["probe_ok"] is True
    assert result["probe_evidence"] == [
        "HTTP 200 http://127.0.0.1:3000/\n" + output]


def test_connect_only_script_probe_does_not_claim_http_health(monkeypatch):
    from ojw.agents import assembly
    from ojw import mcp_client

    output = (
        "script 部署方式：无 compose 服务模型\n"
        "端口 3000: OPEN"
    )

    class FakeClient:
        def __init__(self, *_args, **_kwargs):
            pass

        def open(self):
            return self

        def call(self, *_args):
            return {
                "ok": True,
                "text": output,
                "data": {
                    "project_health": "healthy",
                    "passed": True,
                    "evidence": [output],
                },
            }

        def close(self):
            pass

    monkeypatch.setattr(mcp_client, "MCPClient", FakeClient)
    result = assembly._verify_evidence(assembly.server_config(
        "unused", r"D:\work\project"))

    assert result["native_ok"] is True
    assert result["probe_ok"] is False
    assert result["data"]["project_health"] == "unhealthy"


def test_script_http_readiness_wording_is_real_health(monkeypatch):
    from ojw.agents import assembly
    from ojw import mcp_client

    output = (
        "script 部署方式：无 compose 服务模型\n"
        "端口 35823: OPEN\n"
        "HTTP http://127.0.0.1:35823/: HTTP 200\n"
        "HTTP 探测通过"
    )

    class FakeClient:
        def __init__(self, *_args, **_kwargs):
            pass

        def open(self):
            return self

        def call(self, *_args):
            return {
                "ok": False,
                "text": output,
                "data": None,
            }

        def close(self):
            pass

    monkeypatch.setattr(mcp_client, "MCPClient", FakeClient)
    result = assembly._verify_evidence(assembly.server_config(
        "unused", r"D:\work\project"), probe_port=35823)

    assert result["probe_ok"] is True
    assert result["data"]["project_health"] == "healthy"


def test_unexecuted_probe_error_is_never_http_health():
    from ojw.agents import assembly

    assert assembly._verify_text_proves_http(
        "验证未执行：网络探测未执行（闸门未开）"
    ) is False


def test_runtime_intake_prompt_requires_source_before_handoff():
    prompt = assembly.WORKFLOW_PROMPTS["INTAKE"]
    assert "源码" in prompt
    assert "真实存在" in prompt
    assert "依赖安装" in prompt


def test_deployment_and_repair_have_distinct_phase_orders():
    assert assembly.flow_for_intent("bringup") == (
        "INTAKE", "PLAN", "VERIFY")
    assert assembly.flow_for_intent("diagnose") == (
        "INTAKE", "DIAGNOSE", "VERIFY")


def test_health_target_is_extracted_from_the_mission():
    assert assembly._requested_health_port(
        "任务目标：部署并用 http://127.0.0.1:18087/ 验证"
    ) == 18087
    assert assembly._requested_health_port(
        "任务目标：部署并验证\n健康检查：https://localhost:9443/health"
    ) == 9443
    assert assembly._requested_health_port("任务目标：部署服务") == 0


def test_project_declared_port_is_available_to_verification():
    assert assembly._configuration_port(
        "python app.py --port 43210\n") == 43210
    assert assembly._configuration_port(
        "listen: 18888\n") == 18888
    assert assembly._configuration_port(
        "# harness-active-port=35823\n"
        "# harness-old-port=34994\n"
    ) == 35823


def test_tool_result_ledger_keeps_the_pre_call_inputs(monkeypatch):
    import asyncio

    from openjiuwen.core.single_agent.rail.base import (
        AgentCallbackContext,
        ToolCallInputs,
    )
    from openjiuwen.core.runner import Runner

    manager = type("Manager", (), {
        "_get_agent_event": staticmethod(lambda event: str(event)),
    })()
    agent = type("Agent", (), {"_agent_callback_manager": manager})()
    agent._deployfix_tool_results = []
    seams = type("Seams", (), {"tool_inputs": {}})()
    agent._deployfix_workflow_seams = seams
    event = type("Event", (), {})()
    input_call = ToolCallInputs(tool_name="deployfix.exec_command")
    input_result = ToolCallInputs(tool_name="deployfix.exec_command")
    input_result.tool_result = {
        "ok": True,
        "exit_code": 0,
        "output": "deployed",
    }
    before = AgentCallbackContext(
        agent=agent, event=event, inputs=input_call, extra={})
    after = AgentCallbackContext(
        agent=agent, event=event, inputs=input_result, extra={})

    captured = {}
    original_register = Runner.callback_framework.register_sync

    def capture(event_name, callback, **kwargs):
        captured[event_name] = callback
        return original_register(event_name, callback, **kwargs)

    monkeypatch.setattr(
        Runner.callback_framework, "register_sync", capture)
    assembly._register_tool_ledger(agent, [])
    event_names = list(captured)

    asyncio.run(captured[event_names[0]](before))
    asyncio.run(captured[event_names[-1]](after))

    assert agent._deployfix_tool_results == [{
        "tool": "deployfix.exec_command",
        "result": {
            "ok": True,
            "exit_code": 0,
            "output": "deployed",
        },
    }]
    assert seams.tool_inputs == {}


def test_nested_mcp_failure_is_not_accepted_as_deployment_success():
    from ojw.agents import assembly

    result = {
        "result": json.dumps({
            "ok": False,
            "output": "[exit=1]\ndeploy failed",
            "data": {"exit_code": 1},
        }),
    }

    assert assembly._result_failed(result) is True


def test_successful_script_receipt_counts_as_execution_but_not_health():
    from ojw.agents import assembly

    assert assembly._workflow_script_receipt({
        "DEPLOYFIX_MCP_CONFIRM_CONTEXT": r"D:\missing-project",
        "DEPLOYFIX_JIUWEN_SCRIPT_RECEIPT_ROOT": r"D:\missing-receipts",
        "DEPLOYFIX_JIUWEN_SCRIPT_RECEIPT_NONCE": "missing",
    }) is None
    assert assembly._execution_succeeded({
        "ok": True,
        "output": "[exit=0]\nhealthy",
        "data": {"exit_code": 0},
    }) is True


def test_failed_repair_command_is_not_execution_success():
    from ojw.agents import assembly

    result = {
        "ok": False,
        "text": "[exit=1]\ndeploy still failed",
        "data": {"exit_code": 1},
        "_mcp_result": {"isError": True},
    }

    assert assembly._execution_succeeded(result) is False
    assert assembly._result_failed(result) is True


def test_native_exit_code_survives_a_successful_sdk_envelope():
    from ojw.agents import assembly

    failed = {
        "isError": False,
        "structuredContent": {
            "ok": False,
            "output": "[exit=1]\nmissing config/app.env",
            "data": {"exit_code": 1},
        },
    }
    successful = {
        "isError": False,
        "structuredContent": {
            "ok": True,
            "output": "[exit=0]",
            "data": {"exit_code": 0},
        },
    }

    assert assembly._tool_result_exit_code(failed) == 1
    assert assembly._tool_result_exit_code(successful) == 0
    assert assembly._execution_succeeded(failed) is False
    assert assembly._execution_succeeded(successful) is True


def test_successful_read_only_diagnose_command_is_not_repair():
    from ojw.agents import assembly

    assert assembly._repair_action_effective(
        "exec_command", {"argv": ["cat", "deploy.sh"]}) is False
    assert assembly._repair_action_effective(
        "exec_command", {"argv": ["rg", "ERROR", "app"]}) is False
    assert assembly._repair_action_effective(
        "exec_command",
        {"argv": ["python", "-c", "print('inspect')"]}) is False
    assert assembly._repair_action_effective(
        "exec_command", {"argv": ["deploy.sh"], "background": True}) is True
    assert assembly._repair_action_effective(
        "exec_command", {"argv": ["npm", "install"]}) is True
    assert assembly._repair_action_effective(
        "exec_command", {"argv": ["sh", "deploy.sh"]}) is True
    assert assembly._repair_action_effective(
        "exec_command",
        {"argv": ["cp", "recovery-install.sh", "deploy.sh"]}) is True
    assert assembly._repair_action_effective(
        "fs_patch", {"path": "config/app.env"}) is True


def test_diagnose_sequence_allows_reproduction_failure_before_repair():
    from ojw.agents import assembly

    failed_repro = {
        "tool": "exec_command",
        "arguments": {"argv": ["sh", "deploy.sh"]},
        "result": {"ok": False, "data": {"exit_code": 1}},
    }
    patch = {
        "tool": "fs_patch",
        "arguments": {"path": "config/app.env"},
        "result": {"ok": True, "data": {"applied": True}},
    }
    rerun = {
        "tool": "exec_command",
        "arguments": {"argv": ["sh", "deploy.sh"]},
        "result": {"ok": True, "data": {"exit_code": 0}},
    }
    failed_rerun = {
        "tool": "exec_command",
        "arguments": {"argv": ["sh", "deploy.sh"]},
        "result": {"ok": False, "data": {"exit_code": 1}},
    }

    assert assembly._diagnose_actions_succeeded(
        [failed_repro, patch, rerun],
        require_exec_after_patch=True,
    ) is True
    assert assembly._diagnose_actions_succeeded(
        [failed_repro, patch],
        require_exec_after_patch=True,
    ) is False
    assert assembly._diagnose_actions_succeeded(
        [failed_repro, patch, failed_rerun],
        require_exec_after_patch=True,
    ) is False
    assert assembly._diagnose_actions_succeeded(
        [failed_repro, patch],
        require_exec_after_patch=False,
    ) is True


def test_double_wrapped_mcp_failure_is_not_accepted_as_success():
    from ojw.agents import assembly

    inner = {
        "ok": False,
        "text": "[exit=1]\ndeploy failed",
        "data": {"exit_code": 1},
    }
    wrapped = {"result": json.dumps(inner)}
    serialized_wrapper = json.dumps({
        "result": json.dumps(inner),
    })

    assert assembly._result_failed(wrapped) is True
    assert assembly._result_failed(serialized_wrapper) is True
    assert assembly._result_failed({
        "result": json.dumps({
            "result": json.dumps({
                "ok": True, "output": "[exit=0]",
            }),
        }),
    }) is False


def test_observed_deploy_port_prefers_newer_repair_port():
    runtime = type("Runtime", (), {
        "received_port": 32123,
        "tool_results": [
            {
                "tool": "verify_probe",
                "arguments": {"url": "http://127.0.0.1:32123/"},
                "result": json.dumps({"ok": True, "output": "OK"}),
            },
            {
                "tool": "verify_probe",
                "arguments": {"url": "http://127.0.0.1:32124/"},
                "result": json.dumps({"ok": True, "output": "OK"}),
            },
        ],
    })()

    assert assembly._observed_deploy_port(runtime) == 32124



def test_effective_deploy_method_follows_the_last_real_deployment_action():
    """部署方式对齐：以 PLAN 真正成功执行过的命令为准，而不是只看声明。"""
    rows = [
        {"arguments": {"argv": ["docker", "build", "-t", "demo", "."]}},
        {"arguments": {
            "argv": ["cmd", "/c", r"C:\proj\.deployfix\run.cmd"],
            "background": True,
        }},
    ]
    assert assembly.infer_effective_deploy_method(rows, "dockerfile") == "script"

    compose_rows = [{
        "arguments": {"argv": ["docker", "compose", "-f", "a.yml", "up", "-d"]},
    }]
    assert assembly.infer_effective_deploy_method(
        compose_rows, "script") == "compose"

    docker_rows = [{
        "arguments": json.dumps({"argv": ["docker", "build", "-t", "app", "."]}),
    }]
    assert assembly.infer_effective_deploy_method(
        docker_rows, "script") == "dockerfile"

    # 只读命令（docker ps / --version）不是部署证据 → 保留声明方式
    read_only = [{"arguments": {"argv": ["docker", "ps"]}}]
    assert assembly.infer_effective_deploy_method(
        read_only, "compose") == "compose"
    assert assembly.infer_effective_deploy_method([], "dockerfile") == "dockerfile"

    # 前台跑项目部署脚本（没写 background）同样是 script 证据
    script_rows = [{"arguments": {"argv": ["sh", "deploy.sh"]}}]
    assert assembly.infer_effective_deploy_method(
        script_rows, "dockerfile") == "script"
    run_cmd_rows = [{
        "arguments": {"argv": ["cmd", "/c", r"C:\proj\.deployfix\run.cmd"]},
    }]
    assert assembly.infer_effective_deploy_method(
        run_cmd_rows, "dockerfile") == "script"

    # 容器化命令优先于同一行里可能出现的脚本字样
    compose_with_script = [{
        "arguments": {"argv": [
            "docker", "compose", "-f", "compose.yml", "up", "-d",
        ]},
    }]
    assert assembly.infer_effective_deploy_method(
        compose_with_script, "script") == "compose"


def test_deploy_method_query_helpers_rewrite_the_declared_line():
    query = ("项目根：C:\\proj\n任务类型：bringup\n"
             "部署方式：dockerfile\n当前 Agent：DependencyPlanner")
    assert assembly._deploy_method_from_query(query) == "dockerfile"
    aligned = assembly._replace_deploy_method(query, "script")
    assert "部署方式：script" in aligned
    assert "部署方式：dockerfile" not in aligned
    # 未知方式不写回，避免把声明改坏
    assert assembly._replace_deploy_method(query, "bogus") == query


def test_deploy_method_marker_round_trip_and_clear(tmp_path):
    path = assembly.record_effective_deploy_method(
        str(tmp_path), "script", declared="dockerfile",
        evidence="cmd /c .deployfix\\run.cmd")
    assert path
    marker = tmp_path / ".deployfix" / "deploy-method.json"
    payload = json.loads(marker.read_text(encoding="utf-8"))
    assert payload["method"] == "script"
    assert payload["declared"] == "dockerfile"
    assert payload["source"] == "plan-evidence"

    assembly.clear_deploy_method_marker(str(tmp_path))
    assert not marker.exists()

    # 不在白名单里的值一律不落盘
    assert assembly.record_effective_deploy_method(str(tmp_path), "bogus") == ""
    assert not marker.exists()


def test_plan_without_deployment_evidence_does_not_lock_declared_method(
        monkeypatch, tmp_path):
    """没有真实部署证据时不许把接入声明写进 marker 固化成本轮口径。"""
    import asyncio

    monkeypatch.setenv(assembly.GATE_ENV, "1")
    monkeypatch.setenv("DEPLOYFIX_API_KEY", "test-key")
    monkeypatch.delenv("DEPLOYFIX_JIUWEN_MEMORY", raising=False)
    monkeypatch.delenv("DEPLOYFIX_HOME", raising=False)
    (tmp_path / "Dockerfile").write_text(
        "FROM nginx:alpine\n", encoding="utf-8")
    (tmp_path / "package.json").write_text(
        '{"name": "demo", "scripts": {"dev": "vite"}}', encoding="utf-8")

    def env(name):
        return {
            "DEPLOYFIX_JIUWEN_AGENTS": "1",
            "DEPLOYFIX_API_KEY": "test-key",
        }.get(name, "")

    assembled = assembly.build("deployfix-mcp", str(tmp_path), env)
    assert assembled is not None
    # 只做了一次只读探测，没有真正执行部署动作 → 不构成部署证据
    assembled.agents["DependencyPlanner"]._deployfix_tool_results.extend([{
        "tool": "exec_command",
        "arguments": {"argv": ["docker", "ps"]},
        "result": {"ok": True, "text": "CONTAINER ID   IMAGE"},
    }])

    verifier_prompts = []

    async def fake_run_agent(agent, inputs, **_kwargs):
        if agent is assembled.agents["Verifier"]:
            verifier_prompts.append(str(inputs.get("query") or ""))
        return {"output": "done", "result_type": "answer"}

    async def fake_verify(_server):
        return {"ok": True, "text": "HTTP 200 http://127.0.0.1:8095/"}

    async def run():
        return await asyncio.wait_for(assembled.run({
            "query": (
                f"项目根：{tmp_path}\n"
                "任务类型：bringup\n"
                "部署方式：dockerfile\n"
                "任务目标：把服务跑起来"
            ),
        }), timeout=15)

    assembled.test_run_agent = fake_run_agent
    assembled.test_verify = fake_verify
    asyncio.run(run())

    marker = tmp_path / ".deployfix" / "deploy-method.json"
    assert not marker.exists()
    assert verifier_prompts, "Verifier 没有被调用"
    assert any("部署方式：dockerfile" in prompt for prompt in verifier_prompts)


def test_plan_locks_the_effective_deploy_method_for_verify(
        monkeypatch, tmp_path):
    """PLAN 用后台命令真正部署后，Verifier 的提示词与验证记录都对齐到 script。

    复刻真机 scb8764eec9 的错位：接入声明 dockerfile（仓库里有 Dockerfile），
    DependencyPlanner 实际用 `.deployfix/run.cmd` 后台把服务跑起来，而
    verify_probe 仍按接入快照 dockerfile 去 docker build。对齐之后，PLAN 结束
    就把有效方式写进 `.deployfix/deploy-method.json` 并改写后续提示词。
    """
    import asyncio

    monkeypatch.setenv(assembly.GATE_ENV, "1")
    monkeypatch.setenv("DEPLOYFIX_API_KEY", "test-key")
    monkeypatch.delenv("DEPLOYFIX_JIUWEN_MEMORY", raising=False)
    monkeypatch.delenv("DEPLOYFIX_HOME", raising=False)
    (tmp_path / "Dockerfile").write_text(
        "FROM nginx:alpine\n", encoding="utf-8")
    (tmp_path / "package.json").write_text(
        '{"name": "demo", "scripts": {"dev": "vite"}}', encoding="utf-8")

    def env(name):
        return {
            "DEPLOYFIX_JIUWEN_AGENTS": "1",
            "DEPLOYFIX_API_KEY": "test-key",
        }.get(name, "")

    assembled = assembly.build("deployfix-mcp", str(tmp_path), env)
    assert assembled is not None
    planner = assembled.agents["DependencyPlanner"]
    planner._deployfix_tool_results.extend([{
        "tool": "exec_command",
        "arguments": {
            "argv": ["cmd", "/c", str(tmp_path / ".deployfix" / "run.cmd")],
            "background": True,
            "port": 8095,
        },
        "result": {"ok": True, "text": "已在后台启动 [pid=8212]"},
    }])

    verifier_prompts = []

    async def fake_run_agent(agent, inputs, **_kwargs):
        if agent is assembled.agents["Verifier"]:
            verifier_prompts.append(str(inputs.get("query") or ""))
        return {"output": "done", "result_type": "answer"}

    async def fake_verify(_server):
        return {"ok": True, "text": "HTTP 200 http://127.0.0.1:8095/"}

    async def run():
        return await asyncio.wait_for(assembled.run({
            "query": (
                f"项目根：{tmp_path}\n"
                "任务类型：bringup\n"
                "部署方式：dockerfile\n"
                "任务目标：把服务跑起来"
            ),
        }), timeout=15)

    assembled.test_run_agent = fake_run_agent
    assembled.test_verify = fake_verify
    asyncio.run(run())

    marker = tmp_path / ".deployfix" / "deploy-method.json"
    assert marker.is_file()
    payload = json.loads(marker.read_text(encoding="utf-8"))
    assert payload["method"] == "script"
    assert payload["declared"] == "dockerfile"
    assert verifier_prompts, "Verifier 没有被调用"
    assert any("部署方式：script" in prompt for prompt in verifier_prompts)
    assert all("部署方式：dockerfile" not in prompt
               for prompt in verifier_prompts)
