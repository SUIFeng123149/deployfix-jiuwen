from __future__ import annotations

import json
import shlex

import pytest

from ojw import sandbox_bridge
from ojw.sandbox_bridge import SandboxRefused


@pytest.fixture(autouse=True)
def _isolate_existing_host_dirs(monkeypatch):
    """Keep fake-launcher tests independent of the host filesystem."""
    monkeypatch.setenv("DEPLOYFIX_JIUWEN_SANDBOX_ENFORCE", "0")
    monkeypatch.delenv("DEPLOYFIX_JIUWEN_SANDBOX_HOST_ROOT", raising=False)
    monkeypatch.setattr(sandbox_bridge, "_PROJECT_ROOT", "", raising=False)
    monkeypatch.setattr(sandbox_bridge, "_PROJECT_SYNC", None, raising=False)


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
    with pytest.raises(SandboxRefused) as exc:
        sandbox_bridge.execute(["docker", "system", "prune", "-af"], sandboxed=True, tier=3)
    assert exc.value.reason_code == "TIER3_NEVER_AUTO"


def test_unavailable_launcher_refuses_instead_of_falling_back():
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
    assert calls == [(["echo", "hi"], 5.0)]
    assert result.sandboxed is True
    assert result.exit_code == 0
    assert result.stdout == "hi"
    assert sandbox_bridge.last_mode() == "jiuwen"


def test_argv_is_never_shell_interpreted():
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


def test_gate_off_makes_default_launcher_none(monkeypatch):
    import sys

    monkeypatch.setenv(sandbox_bridge.GATE_ENV, "0")
    monkeypatch.delitem(sys.modules, "openjiuwen", raising=False)
    assert sandbox_bridge.gate_open() is False
    assert sandbox_bridge._default_launcher() is None
    assert "openjiuwen" not in sys.modules, "开关关着时不该去 import openjiuwen"
    assert sandbox_bridge.last_mode() == "unknown"


def test_build_config_is_plain_data_and_never_enables_host_fallback():
    config = sandbox_bridge.build_config(lambda name: None)
    assert config["launcher_type"] == "pre_deploy"
    assert config["base_url"] == sandbox_bridge.DEFAULT_BASE_URL
    assert config["sandbox_type"] == "aio"
    assert config["extra_params"] == {}
    assert "fallback_on_failure" not in config["extra_params"]
    for value in config.values():
        assert isinstance(value, (str, int, float, dict))


def test_shell_command_round_trips():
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
    pytest.importorskip("openjiuwen")
    from openjiuwen.core.sys_operation.sandbox.sandbox_registry import SandboxRegistry

    sandbox_bridge._register_providers()
    for sandbox_type in ("aio", "jiuwenbox", "yuanrong"):
        for op in ("fs", "shell", "code"):
            assert SandboxRegistry.get_provider_cls(sandbox_type, op) is not None, (
                sandbox_type, op)


def test_launcher_type_is_registered_once_gateway_starts():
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


# ── Product bridge: host project sync + remote cwd mapping ────────────────

def test_host_path_is_recognized_for_sandbox_mapping(monkeypatch):
    assert sandbox_bridge._is_host_workspace_path(r"C:\Users\demo\proj")
    monkeypatch.setattr(sandbox_bridge, "_PROJECT_ROOT", r"C:\Users\demo\proj")
    assert sandbox_bridge._is_host_workspace_path(r"C:\Users\demo\proj\sub")
    assert not sandbox_bridge._is_host_workspace_path("/home/gem/deployfix/project")


def test_sync_uploads_once_and_preserves_binary_as_text_envelope(monkeypatch, tmp_path):
    import base64
    root = tmp_path / "project"
    (root / "assets").mkdir(parents=True)
    (root / "deploy.sh").write_bytes(b"#!/bin/sh\r\necho hi\r\n")
    (root / "assets" / "logo.png").write_bytes(b"\x89PNG\x0d\x0a\x1a\x0a")
    writes = []

    class FakeFs:
        async def write_file(self, **kwargs):
            writes.append(kwargs)
            assert kwargs["mode"] == "text"
            return type("R", (), {"code": 0})()

    class FakeSysOp:
        def fs(self):
            return FakeFs()

    seen = {}
    original_clear = sandbox_bridge._clear_marker_cache
    monkeypatch.setattr(sandbox_bridge, "_clear_marker_cache", lambda target: seen.setdefault("cleared", target))
    result = sandbox_bridge.sync_project_to_sandbox(FakeSysOp(), str(root), "/home/gem/deployfix/project")
    assert result["files"] == 2
    assert result["binary_markers"] == 1
    by_leaf = {w["path"].rsplit("/", 1)[-1]: w["content"] for w in writes}
    assert by_leaf["deploy.sh"] == "#!/bin/sh\necho hi\n"
    assert by_leaf["logo.png"].startswith(sandbox_bridge._BINARY_MARKER_PREFIX)
    assert base64.b64decode(by_leaf["logo.png"][len(sandbox_bridge._BINARY_MARKER_PREFIX):]) == b"\x89PNG\x0d\x0a\x1a\x0a"
    assert seen["cleared"] == "/home/gem/deployfix/project"


def test_sync_prefers_deploy_files_and_skips_docs(monkeypatch, tmp_path):
    root = tmp_path / "project"
    (root / "src").mkdir(parents=True)
    (root / "docs" / "zh").mkdir(parents=True)
    (root / ".git").mkdir(parents=True)
    (root / "deploy.sh").write_text("#!/bin/sh\necho hi\n", encoding="utf-8")
    (root / "requirements.txt").write_text("fastapi==0.1\n", encoding="utf-8")
    (root / "src" / "main.py").write_text("print('ok')\n", encoding="utf-8")
    (root / "docs" / "zh" / "guide.md").write_text("noise", encoding="utf-8")
    (root / ".git" / "config").write_text("noise", encoding="utf-8")
    files, skipped = sandbox_bridge._select_sync_files(root)
    rels = [f.relative_to(root).as_posix() for f in files]
    assert rels[:2] == ["deploy.sh", "requirements.txt"]
    assert "src/main.py" in rels
    assert all(not r.startswith(("docs/", ".git/")) for r in rels)
    assert skipped["dir"] >= 1


def test_sync_uses_one_archive_shell_call_and_retries_once(monkeypatch, tmp_path):
    root = tmp_path / "project"
    root.mkdir()
    (root / "deploy.sh").write_text("#!/bin/sh\necho hi\n", encoding="utf-8")
    (root / "main.py").write_text("print('ok')\n", encoding="utf-8")
    calls = []

    class FakeShell:
        async def execute_cmd(self, **kwargs):
            calls.append(kwargs["command"])
            if len(calls) == 1:
                return type("R", (), {"data": type("D", (), {
                    "exit_code": 1, "stdout": "", "stderr": "transient 503"})()})()
            return type("R", (), {"data": type("D", (), {
                "exit_code": 0, "stdout": "DEPLOYFIX_SYNC_FILES=2", "stderr": ""})()})()

    class FakeSysOp:
        def shell(self):
            return FakeShell()

        def fs(self):
            raise AssertionError("archive path must not call fs.write_file")

    result = sandbox_bridge.sync_project_to_sandbox(
        FakeSysOp(), str(root), "/home/gem/deployfix/project", timeout=30)
    assert result["mode"] == "archive"
    assert result["files"] == 2
    assert result["target"] == "/home/gem/deployfix/project"
    assert len(calls) == 2, "first transient failure should be retried once"
    assert all("base64.b64decode" in command for command in calls)


def test_windows_project_is_synced_and_cwd_mapped(monkeypatch):
    import pathlib
    import tempfile

    seen = {}
    with tempfile.TemporaryDirectory() as tmp:
        root = pathlib.Path(tmp)
        (root / "deploy.sh").write_bytes(b"#!/bin/sh\r\necho hi\r\n")

        class FakeFs:
            async def write_file(self, **kwargs):
                seen.setdefault("writes", []).append(kwargs)
                if kwargs.get("mode") == "bytes":
                    raise TypeError("string argument without an encoding")
                return type("R", (), {"code": 0})()

        class FakeSysOp:
            def fs(self):
                return FakeFs()

            def shell(self):
                raise AssertionError("shell should not be used by sync test")

        def fake_sync(sysop, host_root, target, timeout):
            return {"target": target, "files": 1, "bytes": 20}

        monkeypatch.setattr(sandbox_bridge, "_PROJECT_ROOT", str(root))
        monkeypatch.setattr(sandbox_bridge, "_PROJECT_SYNC", fake_sync)

        calls = []
        def fake_launcher(argv, timeout, cwd=None):
            calls.append((list(argv), timeout, cwd))
            return sandbox_bridge.LauncherResult(exit_code=0, stdout="ok")

        sandbox_bridge.install(launcher=fake_launcher)
        # With injected launcher, sync is a test seam and still runs when set.
        result = sandbox_bridge.execute(["pwd"], sandboxed=True, tier=2,
                                        cwd=str(root))
        assert result.sandboxed is True
        assert calls == [(["pwd"], sandbox_bridge.FOREGROUND_CAP_S,
                          sandbox_bridge.DEFAULT_WORKDIR)]


def test_failed_project_sync_refuses_without_host_fallback(monkeypatch):
    monkeypatch.setattr(sandbox_bridge, "_PROJECT_ROOT", r"C:\Users\demo\proj")

    def fail_sync(*args, **kwargs):
        raise RuntimeError("upload failed")

    monkeypatch.setattr(sandbox_bridge, "_PROJECT_SYNC", fail_sync)
    calls = []
    def fake_launcher(argv, timeout, cwd=None):
        calls.append((argv, cwd))
        return sandbox_bridge.LauncherResult(exit_code=0, stdout="host")

    sandbox_bridge.install(launcher=fake_launcher)
    with pytest.raises(SandboxRefused) as exc:
        sandbox_bridge.execute(["pwd"], sandboxed=True, tier=2,
                               cwd=r"C:\Users\demo\proj")
    assert exc.value.reason_code == sandbox_bridge.REFUSAL_UNAVAILABLE
    assert calls == []
    assert sandbox_bridge.last_mode() == "refused"


def test_call_protocol_forwards_project_root(monkeypatch, capsys):
    import io
    import json

    seen = {}
    # execute is monkeypatched for this protocol-only test

    def fake_execute(argv, *, sandboxed, tier, timeout, cwd):
        seen.update(project_root=sandbox_bridge._PROJECT_ROOT, cwd=cwd)
        return sandbox_bridge.Result(exit_code=0, stdout="ok", stderr="", sandboxed=True)

    monkeypatch.setattr(sandbox_bridge, "execute", fake_execute)
    payload = json.dumps({
        "argv": ["pwd"], "tier": 2, "timeout": 3,
        "dir": r"C:\Users\demo\proj",
        "project_root": r"C:\Users\demo\proj",
    })
    monkeypatch.setattr("sys.stdin", io.StringIO(payload))
    assert sandbox_bridge.main(["--call"]) == 0
    assert json.loads(capsys.readouterr().out.split(sandbox_bridge.RESULT_PREFIX, 1)[1])["ok"] is True
    assert seen["project_root"] == r"C:\Users\demo\proj"
    assert seen["cwd"] == r"C:\Users\demo\proj"


def test_memory_subprocess_worker_isolated_when_called_from_stdin():
    """Isolated SQLite worker must not re-import the caller's __main__."""
    import os
    import subprocess
    import sys
    import tempfile

    env = dict(os.environ)
    with tempfile.TemporaryDirectory() as home:
        env["DEPLOYFIX_HOME"] = home
        code = (
            "from ojw import memory_bridge as m;"
            "print(m.remember(m.case_from_evidence('stdin worker probe','r','f',[])));"
            "print(len(m.recall('stdin worker probe')))"
        )
        proc = subprocess.run([sys.executable, "-c", code], capture_output=True,
                              text=True, env=env, timeout=30)
        assert proc.returncode == 0, proc.stderr
        lines = proc.stdout.strip().splitlines()
        assert lines[-2:] == ["sqlite", "1"]
