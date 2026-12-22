"""判据 N3-b：沙箱外的命令**必须被拒绝**，且拒绝要说清原因码（Task 5 步骤 5）。

## 为什么拒绝比「照跑」安全

沙箱适配层的存在意义是「换个地方执行」，不是「多一层可选包装」。一旦允许
「沙箱不可用就退回进程内」，调用方会以为自己在隔离环境里，实际却在宿主上
执行 —— 那比直接失败更危险（用户不知道自己没有被隔离）。

## 2026-12-14 重写说明

旧版这里有一批用例把 `install(launcher=fake)` 当成「沙箱可用」的代表，却没有
任何一条钉住**默认探测路径本身**。于是探测代码找了一个不存在的符号
（`sandbox.create_launcher`）也没人发现 —— 假件把整条路都替掉了。

这一版补三条**不需要沙箱服务**也能跑的判据：

1. 开关关着 ⇒ 默认探测返回 None（不 import openjiuwen、不抛）；
2. 配置口径是纯基本类型，且 `extra_params` **空**（不许 fallback_on_failure）；
3. `shell_command(argv)` 往返可逆（第 4 条边界的真判据）。
"""
from __future__ import annotations

import json
import shlex

import pytest

from ojw import sandbox_bridge
from ojw.sandbox_bridge import SandboxRefused


@pytest.fixture(autouse=True)
def _clean():
    sandbox_bridge.reset()
    yield
    sandbox_bridge.reset()


def test_out_of_sandbox_command_is_refused():
    """沙箱外的执行一律拒绝，原因码 OUT_OF_SANDBOX。"""
    with pytest.raises(SandboxRefused) as exc:
        sandbox_bridge.execute(["rm", "-rf", "/etc"], sandboxed=False)
    assert exc.value.reason_code == "OUT_OF_SANDBOX"


def test_disabled_gate_keeps_legacy_path_and_never_claims_sandboxed():
    assert sandbox_bridge.gate_open(lambda name: None) is False
    with pytest.raises(SandboxRefused) as exc:
        sandbox_bridge.execute(["echo", "host"], sandboxed=False, tier=1)
    assert exc.value.reason_code == sandbox_bridge.REFUSAL_OUT_OF_SANDBOX
    assert sandbox_bridge.last_mode() == "refused"


def test_tier3_is_refused_even_inside_sandbox():
    """T3（危险）命令**任何情况下**都不自动执行 —— 进了沙箱也不执行。"""
    with pytest.raises(SandboxRefused) as exc:
        sandbox_bridge.execute(["docker", "system", "prune", "-af"], sandboxed=True, tier=3)
    assert exc.value.reason_code == "TIER3_NEVER_AUTO"


def test_unavailable_launcher_refuses_instead_of_falling_back():
    """拿不到沙箱启动器时拒绝，**不许**偷偷退回进程内执行。"""
    sandbox_bridge.install(launcher=None)
    with pytest.raises(SandboxRefused) as exc:
        sandbox_bridge.execute(["docker", "ps"], sandboxed=True, tier=2)
    assert exc.value.reason_code == "SANDBOX_UNAVAILABLE"
    assert sandbox_bridge.last_mode() == "refused"


def test_executed_result_is_marked_sandboxed_only_with_evidence():
    """只有真的从启动器拿到结果，才许标 sandboxed=True。"""
    calls = []

    def fake_launcher(argv, timeout):
        calls.append((list(argv), timeout))
        return sandbox_bridge.LauncherResult(exit_code=0, stdout="hi", stderr="")

    sandbox_bridge.install(launcher=fake_launcher)
    result = sandbox_bridge.execute(["echo", "hi"], sandboxed=True, tier=2, timeout=1.5)
    assert calls == [(["echo", "hi"], 1.5)]
    assert result.sandboxed is True
    assert result.exit_code == 0
    assert result.stdout == "hi"
    assert sandbox_bridge.last_mode() == "jiuwen"


def test_argv_is_never_shell_interpreted():
    """argv 逐项原样传给启动器（不由本层拼成字符串）。"""
    seen = []

    def fake_launcher(argv, timeout):
        seen.append(list(argv))
        return sandbox_bridge.LauncherResult(exit_code=0, stdout="", stderr="")

    sandbox_bridge.install(launcher=fake_launcher)
    tricky = ["echo", "a; rm -rf /", "`id`", "|", "sh"]
    sandbox_bridge.execute(tricky, sandboxed=True, tier=2)
    assert seen == [tricky]


def test_launcher_failure_is_reported_not_swallowed():
    """启动器抛错时如实上报（不假装执行成功，也不退回进程内）。"""

    def broken_launcher(argv, timeout):
        raise RuntimeError("agentos 沙箱不可达")

    sandbox_bridge.install(launcher=broken_launcher)
    with pytest.raises(SandboxRefused) as exc:
        sandbox_bridge.execute(["docker", "ps"], sandboxed=True, tier=2)
    assert exc.value.reason_code == "SANDBOX_UNAVAILABLE"
    assert "agentos" in str(exc.value)


def test_default_tier_is_the_sandbox_tier():
    """不传 tier 时按 T2 处理（下沉档），绝不按 T0 放过。"""
    assert sandbox_bridge.DEFAULT_TIER == 2


# ── 以下三条是 2026-12-14 新增：钉住**默认探测路径**本身 ──────────────────────


def test_gate_off_makes_default_launcher_none(monkeypatch):
    """开关关着 ⇒ 默认探测直接返回 None，且**不 import openjiuwen**。

    旧版就是因为没有这条，才让「探测一个不存在的符号」活了那么久。
    """
    import sys

    monkeypatch.setenv(sandbox_bridge.GATE_ENV, "0")
    monkeypatch.delitem(sys.modules, "openjiuwen", raising=False)
    assert sandbox_bridge.gate_open() is False
    assert sandbox_bridge._default_launcher() is None
    assert "openjiuwen" not in sys.modules, "开关关着时不该去 import openjiuwen"
    assert sandbox_bridge.last_mode() == "unknown"


def test_build_config_is_plain_data_and_never_enables_host_fallback():
    """配置是纯基本类型，且 `extra_params` 必须是空字典。

    上游 jiuwenbox provider 的 `fallback_on_failure=True` 会在「远端整条链路失败」时
    把命令跑在**宿主**上 —— 那是第 2 条边界明令禁止的静默降级。这里钉死它不出现。
    """
    config = sandbox_bridge.build_config(lambda name: None)
    assert config["launcher_type"] == "pre_deploy"
    assert config["base_url"] == sandbox_bridge.DEFAULT_BASE_URL
    assert config["sandbox_type"] == "aio"
    assert config["extra_params"] == {}
    assert "fallback_on_failure" not in config["extra_params"]
    for value in config.values():
        assert isinstance(value, (str, int, float, dict))


def test_shell_command_round_trips():
    """第 4 条边界的真判据：引号化之后的串能被 shlex.split 还原成**同一个** argv。

    上游 aio provider 内部固定套 `/bin/bash -lc`，所以「字面上没有 shell」已不成立；
    能钉住的是语义等价 —— 每个参数都原样回到 argv，不被 shell 解释。
    """
    tricky = ["echo", "a; rm -rf /", "`id`", "|", "sh", "it's", "a b", "$HOME", "*"]
    command = sandbox_bridge.shell_command(tricky)
    assert shlex.split(command) == tricky


def test_env_overrides_are_read_from_the_right_names(monkeypatch):
    """环境变量名是契约（判据脚本按名字设值）。"""
    values = {
        sandbox_bridge.ENV_BASE_URL: "http://10.0.0.5:9000/",
        sandbox_bridge.ENV_SANDBOX_TYPE: "jiuwenbox",
        sandbox_bridge.ENV_TIMEOUT: "12.5",
    }
    config = sandbox_bridge.build_config(values.get)
    assert config["base_url"] == "http://10.0.0.5:9000"
    assert config["sandbox_type"] == "jiuwenbox"
    assert config["command_timeout_seconds"] == 12.5


def test_bad_timeout_falls_back_instead_of_crashing():
    config = sandbox_bridge.build_config(lambda name: "not-a-number")
    assert config["command_timeout_seconds"] == sandbox_bridge.DEFAULT_TIMEOUT_S


def test_providers_are_actually_registered():
    """不给沙箱服务也能验的一条：provider 必须真的进了 `SandboxRegistry`。

    2026-12-14 实测踩到的静默失效：只 `import openjiuwen` 的话 `_operations` 是空的，
    因为 provider 只写在 `openjiuwen/extensions/...` 里，那条路径**没有任何自动导入**；
    忘了导入去 `execute_cmd()`，报的是「Sandbox type aio does not support operation shell」
    —— 看着像 provider 不支持，实则根本没注册。这条用例把它钉死。
    """
    pytest.importorskip("openjiuwen")
    from openjiuwen.core.sys_operation.sandbox.sandbox_registry import SandboxRegistry

    sandbox_bridge._register_providers()
    for sandbox_type in ("aio", "jiuwenbox", "yuanrong"):
        for op in ("fs", "shell", "code"):
            assert SandboxRegistry.get_provider_cls(sandbox_type, op) is not None, (
                sandbox_type, op)


def test_launcher_type_is_registered_once_gateway_starts():
    """`_launchers` 空是**观测时机**问题，不是「未随包提供启动器」。

    这条用例模拟真实链路的第一步（`SandboxGateway.get_instance()`），
    断言 `pre_deploy` 就在那时注册进去 —— 于是「`_launchers` 是空的」这个说法，
    只能描述「还没人建过 gateway」，不能描述 openJiuwen 缺东西。
    """
    pytest.importorskip("openjiuwen")
    from openjiuwen.core.sys_operation.sandbox.gateway.gateway import SandboxGateway
    from openjiuwen.core.sys_operation.sandbox.sandbox_registry import SandboxRegistry

    SandboxGateway.get_instance()
    assert SandboxRegistry.get_launcher_cls("pre_deploy") is not None


# ── Go production bridge protocol ──────────────────────────────────────────


def test_call_protocol_success_is_machine_readable(monkeypatch, capsys):
    print("openjiuwen noisy stdout before the protocol frame")
    capsys.readouterr()

    def fake_execute(argv, *, sandboxed, tier, timeout, cwd):
        assert (argv, sandboxed, tier, timeout, cwd) == (
            ["echo", "hi"], True, 2, 3.5, None)
        return sandbox_bridge.Result(exit_code=0, stdout="hi\n", stderr="", sandboxed=True)

    monkeypatch.setattr(sandbox_bridge, "execute", fake_execute)
    payload = json.dumps({"argv": ["echo", "hi"], "tier": 2, "timeout": 3.5})
    monkeypatch.setattr("sys.stdin", __import__("io").StringIO(payload))

    assert sandbox_bridge.main(["--call"]) == 0
    output = capsys.readouterr().out
    frame = output.split("DEPLOYFIX_SANDBOX_RESULT=", 1)[1]
    reply = json.loads(frame)
    assert reply == {
        "ok": True,
        "exit_code": 0,
        "stdout": "hi\n",
        "stderr": "",
        "sandboxed": True,
    }
    assert output.count(sandbox_bridge.RESULT_PREFIX) == 1
    assert output.startswith(sandbox_bridge.RESULT_PREFIX)
    assert output.strip().count("\n") == 0


def test_probe_uses_injected_environment(monkeypatch):
    env = {
        sandbox_bridge.GATE_ENV: "1",
        sandbox_bridge.ENV_BASE_URL: "http://configured:8080",
    }
    seen = {}

    class FakeSysOp:
        def shell(self):
            return None

    def fake_ensure(getenv):
        seen["base_url"] = sandbox_bridge.build_config(getenv)["base_url"]
        return FakeSysOp(), ""

    monkeypatch.setattr(sandbox_bridge, "_ensure_sysop", fake_ensure)
    monkeypatch.setattr(
        sandbox_bridge, "_execute_via",
        lambda *args, **kwargs: sandbox_bridge.LauncherResult(
            exit_code=0, stdout="deployfix-sandbox-probe"))

    ok, _ = sandbox_bridge.probe(getenv=env.get)

    assert ok is True
    assert seen["base_url"] == "http://configured:8080"


def test_probe_cli_gate_override_uses_only_injected_override(monkeypatch, capsys):
    seen = {}

    def fake_probe(*, getenv=sandbox_bridge.os.environ.get,
                   gate_open_override=False):
        seen["ambient_gate"] = getenv(sandbox_bridge.GATE_ENV)
        seen["override"] = gate_open_override
        return True, "ok"

    monkeypatch.delenv(sandbox_bridge.GATE_ENV, raising=False)
    monkeypatch.setattr(sandbox_bridge, "probe", fake_probe)

    assert sandbox_bridge.main(["--probe", "--gate-open"]) == 0
    assert seen == {"ambient_gate": None, "override": True}
    assert "sandbox_probe=PASS detail=ok" in capsys.readouterr().out


def test_describe_cli_gate_override_does_not_require_ambient_gate(monkeypatch, capsys):
    monkeypatch.delenv(sandbox_bridge.GATE_ENV, raising=False)
    monkeypatch.setattr(
        sandbox_bridge, "_build_sysop",
        lambda config: type("FakeSysOp", (), {})(),
    )

    assert sandbox_bridge.main(["--describe", "--gate-open"]) == 0
    reply = json.loads(capsys.readouterr().out)
    assert reply["gate_open"] is True
    assert reply["available"] is True


def test_call_protocol_forwards_remote_cwd(monkeypatch, capsys):
    seen = {}

    def fake_execute(argv, *, sandboxed, tier, timeout, cwd):
        seen.update(argv=argv, sandboxed=sandboxed, tier=tier, timeout=timeout, cwd=cwd)
        return sandbox_bridge.Result(exit_code=0, stdout="pwd\n", stderr="", sandboxed=True)

    monkeypatch.setattr(sandbox_bridge, "execute", fake_execute)
    payload = json.dumps({
        "argv": ["pwd"],
        "tier": 2,
        "timeout": 3.5,
        "dir": "/workspace/project",
    })
    monkeypatch.setattr("sys.stdin", __import__("io").StringIO(payload))

    assert sandbox_bridge.main(["--call"]) == 0
    output = capsys.readouterr().out
    frame = output.split("DEPLOYFIX_SANDBOX_RESULT=", 1)[1]
    reply = json.loads(frame)
    assert reply["ok"] is True
    assert reply["sandboxed"] is True
    assert seen == {
        "argv": ["pwd"],
        "sandboxed": True,
        "tier": 2,
        "timeout": 3.5,
        "cwd": "/workspace/project",
    }


def test_default_launcher_passes_cwd_to_openjiuwen(monkeypatch):
    seen = {}

    class FakeShell:
        async def execute_cmd(self, **kwargs):
            seen.update(kwargs)
            return type("Result", (), {
                "data": type("Data", (), {
                    "exit_code": 0,
                    "stdout": "",
                    "stderr": "",
                })(),
            })()

    class FakeSysOp:
        def shell(self):
            return FakeShell()

    monkeypatch.setattr(sandbox_bridge, "gate_open", lambda getenv=None: True)
    monkeypatch.setattr(
        sandbox_bridge, "_ensure_sysop",
        lambda getenv=None: (FakeSysOp(), ""))
    launcher = sandbox_bridge._default_launcher(lambda name: None)
    result = launcher(["pwd"], 1.5, cwd="/workspace/project")

    assert result.exit_code == 0
    assert seen["cwd"] == "/workspace/project"
    assert seen["timeout"] == 1


def test_call_protocol_refusal_is_machine_readable(monkeypatch, capsys):
    sandbox_bridge.install(launcher=None)
    print("openjiuwen noisy stdout before the refusal frame")
    capsys.readouterr()
    payload = json.dumps({"argv": ["docker", "ps"], "tier": 2, "timeout": 1})
    monkeypatch.setattr("sys.stdin", __import__("io").StringIO(payload))

    assert sandbox_bridge.main(["--call"]) == 0
    output = capsys.readouterr().out
    frame = output.split("DEPLOYFIX_SANDBOX_RESULT=", 1)[1]
    reply = json.loads(frame)
    assert reply["ok"] is False
    assert reply["reason"] == sandbox_bridge.REFUSAL_UNAVAILABLE
    assert reply["sandboxed"] is False
    assert output.count(sandbox_bridge.RESULT_PREFIX) == 1
    assert output.startswith(sandbox_bridge.RESULT_PREFIX)
    assert output.strip().count("\n") == 0


def test_call_timeout_bounds_hung_gateway(capsys, monkeypatch):
    release = __import__("threading").Event()
    try:
        sandbox_bridge.install(
            launcher=lambda argv, timeout: (
                release.wait(10),
                sandbox_bridge.LauncherResult(exit_code=0, stdout="late"),
            )[1],
        )
        payload = json.dumps({"argv": ["echo", "hi"], "tier": 2, "timeout": 0.2})
        monkeypatch.setattr("sys.stdin", __import__("io").StringIO(payload))

        started = __import__("time").monotonic()
        assert sandbox_bridge.main(["--call"]) == 0
        elapsed = __import__("time").monotonic() - started
        output = capsys.readouterr().out
        frame = output.split(sandbox_bridge.RESULT_PREFIX, 1)[1].strip()
        reply = json.loads(frame)
        assert reply["ok"] is False
        assert reply["reason"] == sandbox_bridge.REFUSAL_UNAVAILABLE
        assert reply["sandboxed"] is False
        assert elapsed < 1
    finally:
        release.set()

