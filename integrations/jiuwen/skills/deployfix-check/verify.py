"""Skill 自检（判据 N5 的机器部分）。

三条：
  1. skill.yaml 声明的 tools 必须在 MCP 工具表里（拼错名字 = 跑起来才发现，太晚）；
  2. version 必须合法且与 changelog 最后一条一致（版本号不许漂）；
  3. entrypoint 必须真实存在且可执行（README 说的一条命令要真能敲）。
"""
from __future__ import annotations

import contextlib
from datetime import datetime, timedelta, timezone
import io
import json
import hashlib
import os
import pathlib
import re
import subprocess
import sys
import tempfile

import pytest

import yaml

HERE = pathlib.Path(__file__).resolve().parent
MANIFEST = HERE / "skill.yaml"

#: MCP 工具表（与 Python 侧 allowlist 同源，判据抓的是「名字拼错」）。
MCP_TOOLS = {
    "read_file", "list_dir", "search", "env_info", "logs_fetch", "exec_command",
    "fs_patch", "verify_probe", "env_plan", "wait_service_ready", "service_events",
    "kb_search", "known_issue_lookup", "http_probe",
}


def manifest() -> dict:
    return yaml.safe_load(MANIFEST.read_text(encoding="utf-8"))


def test_declared_tools_exist_in_mcp():
    declared = set(manifest()["tools"])
    unknown = declared - MCP_TOOLS
    assert not unknown, f"skill.yaml 声明了不存在的工具：{unknown}"


def test_stages_cove_the_closed_loop():
    assert manifest()["stages"] == ["preflight", "deploy", "verify", "diagnose", "regress"]


def test_version_matches_last_changelog():
    data = manifest()
    assert re.fullmatch(r"\d+\.\d+\.\d+", data["version"]), data["version"]
    assert data["changelog"][-1]["version"] == data["version"], "版本号与变更记录不一致"


def test_entrypoint_exists():
    entry = HERE / manifest()["entrypoint"]
    assert entry.is_file(), f"entrypoint 不存在：{entry}"
    assert entry.read_bytes().startswith(b"#!/"), f"entrypoint 缺少 shebang：{entry}"
    assert os.access(entry, os.X_OK), f"entrypoint 不可执行：{entry}"


def test_entrypoint_refuses_unapproved_run_before_using_mcp(tmp_path):
    if not pathlib.Path(os.environ.get(
            "DEPLOYFIX_N5_ENTRYPOINT_BIN",
            HERE.parents[1] / "bin" / "deployfix-mcp.exe")).is_file():
        pytest.skip("审批入口集成测试需要先构建 deployfix-mcp.exe")
    module = _load_skill_run()
    project = tmp_path / "project"
    project.mkdir()
    env = os.environ.copy()
    env.pop("DEPLOYFIX_JIUWEN_MCP_APPROVAL", None)
    entrypoint = str(HERE / manifest()["entrypoint"])
    if os.name == "nt" and pathlib.Path(r"C:\Program Files\Git\bin\bash.exe").is_file():
        # Windows 程序之间会正常传递反斜杠路径；这里只在原生 Windows
        # Python 找不到 bash 时才明确失败，不要碰运气地重写路径。
        bash = r"C:\Program Files\Git\bin\bash.exe"
    else:
        bash = "bash"
    proc = subprocess.run(
        [bash, entrypoint, "--project", str(project)],
        env=env, capture_output=True, text=True, encoding="utf-8", timeout=15,
    )
    assert proc.returncode in (1, 3), (proc.stdout, proc.stderr)
    assert ("APPROVAL_DECLINED" in proc.stderr or "APPROVAL_SPEC_FAILED" in proc.stderr or
            "MCP_UNAVAILABLE" in proc.stderr)
    assert "SKILL_RESULT=PASS" not in proc.stdout
    assert module.APPROVAL_ACTION == "deployfix-check deploy"

# ── 三态判定（2026-11-29 新增）：探针「没跑」不许被报成「未通过」或「通过」 ────
def _load_skill_run():
    import importlib.util
    path = HERE / "scripts" / "skill_run.py"
    spec = importlib.util.spec_from_file_location("skill_run", path)
    module = importlib.util.module_from_spec(spec)
    assert spec.loader is not None
    spec.loader.exec_module(module)
    return module


def _run_fixture(tmp_path, names, gate_open, probe_text="port 8080 is healthy",
                 clients=None):
    module = _load_skill_run()
    module._resolve_binary = lambda path: pathlib.Path(path)
    project = tmp_path / "project"
    project.mkdir()
    (project / "docker-compose.yml").write_text(
        "services:\n  app:\n    image: busybox:1.36\n", encoding="utf-8")
    client = _FakeClient(names, project, gate_open, probe_text=probe_text, own_env=True)
    restore = _set_user_approval(module, project)
    stdout = io.StringIO()
    try:
        with contextlib.redirect_stdout(stdout):
            rc = module._run(str(project), "bin/deployfix-mcp",
                             client_type=_client_factory(
                                 clients, client, None),
                             mcp_error_type=_FakeMCPError, approved=True)
    finally:
        restore()
    result_client = clients[-1] if clients else client
    return rc, result_client, _Stdout(stdout.getvalue())


def _compose_argv(project):
    return ["docker", "compose", "-f",
            str((project / "docker-compose.yml").resolve()),
            "up", "-d", "--build"]


class _Stdout:
    def __init__(self, value):
        self.value = value

    def getvalue(self):
        return self.value


def test_deploy_calls_the_approved_mcp_exec_command(tmp_path):
    names = ["read_file", "list_dir", "search", "env_info", "logs_fetch",
             "exec_command", "fs_patch", "verify_probe", "env_plan",
             "wait_service_ready", "service_events", "kb_search",
             "known_issue_lookup", "http_probe"]
    clients = []
    rc, _, output = _run_fixture(tmp_path, names, gate_open=False, clients=clients)
    assert rc == 1
    calls = [args for client in clients for name, args in client.calls
             if name == "exec_command"]
    assert len(calls) == 1
    assert calls[0]["argv"] == _compose_argv(tmp_path / "project")
    assert "SKILL_RESULT=FAIL(deploy)" in output.value.splitlines()[-1]


def test_unapproved_skill_does_not_invoke_mcp(tmp_path):
    module = _load_skill_run()
    os.environ.pop(module.APPROVAL_ENV, None)
    rc = module._run(str(tmp_path), "bin/deployfix-mcp", approved=False)
    assert rc == 1
    assert any("APPROVAL_REQUIRED" in line for line in module._OUTPUT)


def test_deploy_is_success_only_after_receipt_from_exec_command(tmp_path):
    names = ["read_file", "list_dir", "search", "env_info", "logs_fetch",
             "exec_command", "fs_patch", "verify_probe", "env_plan",
             "wait_service_ready", "service_events", "kb_search",
             "known_issue_lookup", "http_probe"]
    clients = []
    rc, _, output = _run_fixture(tmp_path, names, gate_open=True, clients=clients)
    calls = [args for client in clients for name, args in client.calls
             if name == "exec_command"]
    assert len(calls) == 1
    assert calls[0]["argv"] == _compose_argv(tmp_path / "project")
    assert "SKILL_RESULT=PASS" in output.value.splitlines()[-1]


def test_deploy_failure_reports_concrete_compose_error():
    module = _load_skill_run()
    detail = module._deploy_detail(
        "[exit=1]\n#2 COPY ./missing-file.txt\nERROR: missing-file.txt not found\n", 1)
    assert detail == "ERROR: missing-file.txt not found"


def test_not_run_probe_is_failed_not_pass(tmp_path):
    names = [f"tool_{index}" for index in range(14)]
    module = _load_skill_run()
    project = tmp_path / "project"
    project.mkdir()
    (project / "docker-compose.yml").write_text(
        "services:\n  app:\n    image: busybox:1.36\n", encoding="utf-8")
    client = _FakeClient(names, project, gate_open=True, probe_ok=False)
    restore = _set_user_approval(module, project)
    stdout = io.StringIO()
    try:
        with contextlib.redirect_stdout(stdout):
            rc = module._run(str(project), "bin/deployfix-mcp",
                                 client_type=_client_factory(None, client, None, own_env=True),
                             mcp_error_type=_FakeMCPError, approved=True)
    finally:
        restore()
    assert rc == 1
    assert "project_verdict=not_run" in stdout.getvalue()
    assert "SKILL_RESULT=FAIL(verify)" in stdout.getvalue().splitlines()[-1]


def test_degraded_probe_cannot_end_in_skill_pass(tmp_path):
    names = [f"tool_{index}" for index in range(14)]
    rc, _, output = _run_fixture(
        tmp_path, names, gate_open=True,
        probe_text="kubectl 不可用\n结论只能算「已交付、未验证」",
    )
    assert rc == 1
    assert "project_verdict=unhealthy" in output.value
    assert output.value.splitlines()[-1] == "SKILL_RESULT=FAIL(verify)"


def test_skill_cannot_mint_its_own_approval():
    text = (HERE / "scripts" / "skill_run.py").read_text(encoding="utf-8")
    assert "--approve-deploy" not in text
    assert "--approval-spec" not in text


def test_entrypoint_accepts_only_explicit_user_approval(tmp_path):
    if not pathlib.Path(os.environ.get(
            "DEPLOYFIX_N5_ENTRYPOINT_BIN",
            HERE.parents[1] / "bin" / "deployfix-mcp.exe")).is_file():
        pytest.skip("审批入口集成测试需要先构建 deployfix-mcp.exe")
    project = tmp_path / "project"
    project.mkdir()
    (project / "docker-compose.yml").write_text(
        "services:\n  app:\n    image: busybox:1.36\n", encoding="utf-8")
    entrypoint = str(HERE / manifest()["entrypoint"])
    bash = r"C:\Program Files\Git\bin\bash.exe" if os.name == "nt" else "bash"
    env = os.environ.copy()
    env.pop("DEPLOYFIX_JIUWEN_MCP_APPROVAL", None)
    env.pop("DEPLOYFIX_JIUWEN_MCP_APPROVAL_HMAC_KEY", None)
    env["DEPLOYFIX_N5_TEST_HARNESS"] = "1"
    env["DEPLOYFIX_N5_TEST_TOKEN_FILE"] = str(
        (tmp_path / "approval" / "test-deploy-key").resolve())
    env["DEPLOYFIX_N5_TEST_APPROVAL_DIR"] = str((tmp_path / "approval").resolve())
    env["DEPLOYFIX_JIUWEN_SANDBOX"] = "1"
    env["PYTHONUTF8"] = "1"
    denied = subprocess.run(
        [bash, entrypoint, "--project", str(project)],
        input="no\n", env=env, capture_output=True, text=True,
        encoding="utf-8", timeout=15,
    )
    assert denied.returncode in (0, 1, 3), denied.stderr
    assert "APPROVAL_DECLINED" in denied.stderr or "SKILL_RESULT=FAIL" in denied.stdout
    approved = subprocess.run(
        [bash, entrypoint, "--project", str(project)],
        input="yes\n", env={**env, "DEPLOYFIX_N5_APPROVAL_ANSWER": "yes"},
        capture_output=True, text=True,
        encoding="utf-8", errors="replace", timeout=30,
    )
    assert approved.returncode in (0, 1), approved.returncode
    spec_path = pathlib.Path(env["DEPLOYFIX_N5_TEST_APPROVAL_DIR"]) / "approval-spec.json"
    receipt = spec_path.read_text(encoding="utf-8")
    assert json.loads(receipt)["action"] == "deployfix-check deploy"
    assert "hmac-sha256:" not in receipt
    launcher_path = pathlib.Path(env["DEPLOYFIX_N5_TEST_APPROVAL_DIR"]) / "approval-launcher.json"
    launcher = json.loads(launcher_path.read_text(encoding="utf-8"))
    assert launcher["action"] == "deployfix-check deploy"
    assert launcher["method"] == "exec"
    assert launcher["argv"][0]
    assert "approval_launcher.py" in launcher["argv"][1]


_TEST_RECEIPT = '{"version":1,"action":"deployfix-check deploy","target":"PROJECT","argv":ARGV}'


def _set_user_approval(module, project):
    old_env = os.environ.copy()
    project_path = pathlib.Path(project)
    token = pathlib.Path(tempfile.mkdtemp(prefix="deployfix-fixture-")) / "test-deploy-key"
    binary = pathlib.Path(os.environ.get(
        "DEPLOYFIX_N5_ENTRYPOINT_BIN", HERE.parents[1] / "bin" / "deployfix-mcp.exe"))
    launcher_python = pathlib.Path(sys.executable).resolve()
    launcher_argv = [
        str(launcher_python),
        str(HERE.parents[1] / "python" / "ojw" / "approval_launcher.py"),
        "deployfix-mcp.exe", "--project-root", str(project_path.resolve()),
        *_compose_argv(project_path)]
    os.environ[module.TEST_TOKEN_SELECTOR] = str(token.resolve())
    os.environ["DEPLOYFIX_N5_DEPLOY_RECEIPT_PATH"] = str(
        (token.parent / "approval-spec.json").resolve())
    os.environ[module.LAUNCHER_ARGS_ENV] = "\n".join(launcher_argv)
    os.environ["DEPLOYFIX_JIUWEN_MCP_WRITE"] = "1"
    os.environ["DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS"] = "1"
    os.environ["DEPLOYFIX_N5_TEST_HARNESS"] = "1"
    if binary.is_file():
        env = os.environ.copy()
        env["DEPLOYFIX_N5_TEST_HARNESS"] = "1"
        subprocess.run([str(binary), "--issue-test-token", "--test-token-path-value", str(token)],
                       env=env, check=True, capture_output=True, text=True,
                       encoding="utf-8", timeout=15)
        issued = subprocess.run(
            [str(binary), "--project-root", str(project_path),
             "--approval-spec-file", str(
                 subprocess.run([str(binary), "--project-root", str(project_path),
                                 "--issue-approval-spec-path"], env=env, check=True,
                                capture_output=True, text=True).stdout.strip()),
             "--approval-argv", "\n".join(launcher_argv), "--issue-launcher-receipt"],
            env=env, check=True, capture_output=True, text=True, timeout=15)
        cache = token.parent
        launcher_receipt = issued.stdout.strip()
        os.environ[module.APPROVAL_ENV] = launcher_receipt
        os.environ[module.LAUNCHER_ENV] = launcher_receipt
        os.environ[module.DEPLOY_RECEIPT_ENV] = (cache / "approval-spec.json").read_text(
            encoding="utf-8").strip()
        os.environ[module.DEPLOY_ROOT_ENV] = str(cache)
        proof = subprocess.run(
            [str(binary), "--project-root", str(project_path), "--approval-spec-file",
             str(cache / "approval-spec.json"), "--issue-proof-session"],
            env=env, check=True, capture_output=True, text=True, timeout=15)
        os.environ[module.PROOF_ENV] = proof.stdout.strip()
    else:
        token_text = "test-only-token-" + "a1" * 24
        token.write_text(token_text + "\n", encoding="utf-8")
        deploy_receipt = _token_bound_fixture_receipt(module, project_path, token_text)
        launcher_receipt = _launcher_fixture_receipt(deploy_receipt, launcher_argv)
        cache = token.parent
        (cache / "approval-spec.json").write_text(deploy_receipt, encoding="utf-8")
        (cache / "launcher.argv.json").write_text(
            json.dumps(launcher_argv, ensure_ascii=True, separators=(",", ":")),
            encoding="utf-8")
        os.environ[module.APPROVAL_ENV] = launcher_receipt
        os.environ[module.DEPLOY_RECEIPT_ENV] = deploy_receipt

    def restore():
        os.environ.clear()
        os.environ.update(old_env)

    return restore


def _token_bound_fixture_receipt(module, project, token):
    """Build the same deterministic document Go validates in tests."""
    target = pathlib.Path(project).resolve().as_posix()
    argv = [item.replace("\\", "/") for item in _compose_argv(pathlib.Path(project))]
    command_data = json.dumps({"Target": target, "Method": "compose", "Argv": argv},
                              separators=(",", ":"), ensure_ascii=False)
    payload = {
        "schema": "deployfix-approval-v2", "version": 1, "action": module.APPROVAL_ACTION,
        "target": target, "method": "compose", "argv": argv,
        "id": "",
        "command_sha256": "sha256:" + hashlib.sha256(
            command_data.encode()).hexdigest(),
        "nonce": "",
        "issued_at": datetime.now(timezone.utc).isoformat(),
        "expires_at": (datetime.now(timezone.utc) + timedelta(minutes=5)).isoformat(),
        "token_sha256": hashlib.sha256(token.encode()).hexdigest(),
        "key_version": "local-v1", "proof": "fixture",
    }
    nonce = hashlib.sha256((
        "fixture" + json.dumps(payload, sort_keys=True)).encode()).hexdigest()[:32]
    payload["nonce"] = nonce
    payload["id"] = "sha256:" + hashlib.sha256((
        target + "\x00compose\x00" + "\x00".join(argv) + "\x00" + nonce
    ).encode()).hexdigest()
    return json.dumps(payload, ensure_ascii=False, separators=(",", ":"))


def _launcher_fixture_receipt(deploy_receipt, argv):
    launcher = json.loads(deploy_receipt)
    argv = [str(item) for item in argv]
    argv[1] = str(HERE.parents[1] /
                  "python" / "ojw" / "approval_launcher.py")
    launcher["action"] = "deployfix-check deploy"
    launcher["method"] = "exec"
    launcher["argv"] = argv
    launcher["target"] = pathlib.Path(argv[4]).resolve().as_posix()
    launcher["id"] = "sha256:" + hashlib.sha256((
        launcher["action"] + "\x00" + launcher["target"] + "\x00exec\x00" +
        "\x00".join(argv) + "\x00" + launcher["nonce"]).encode()).hexdigest()
    launcher["command_sha256"] = _command_hash(
        launcher["target"], "exec", launcher["argv"])
    return json.dumps(launcher, ensure_ascii=True, separators=(",", ":"))


def _command_hash(target, method, argv):
    data = json.dumps({"Target": target, "Method": method, "Argv": argv},
                      separators=(",", ":"), ensure_ascii=False)
    return "sha256:" + hashlib.sha256(data.encode()).hexdigest()


class _FakeClient:
    def __init__(self, names, project, gate_open, probe_ok=True,
                 probe_text="port 8080 is healthy", own_env=False):
        self._names = names
        self._project = project
        self._gate_open = gate_open
        self._probe_ok = probe_ok
        self._probe_text = probe_text
        self.calls = []
        self.env = os.environ.copy() if own_env else None

    def __enter__(self):
        return self

    def __exit__(self, *args):
        return False

    def list_tools(self):
        return [{"name": name} for name in self._names]

    def call(self, name, args):
        self.calls.append((name, args))
        if name == "list_dir":
            return {"ok": True, "text": "."}
        if name == "read_file" and args.get("path") == "docker-compose.yml":
            return {"ok": True, "text": "services:\n"}
        if name == "env_plan":
            return {"ok": True, "text": "部署方式: compose"}
        if name == "exec_command":
            if not self._gate_open:
                return {"ok": False, "text": "工具 exec_command 默认不开："
                        "DEPLOYFIX_JIUWEN_MCP_WRITE=1"}
            return {"ok": True, "text": "deployed", "receipt": "deployed"}
        if name == "verify_probe":
            if not self._probe_ok:
                return {"ok": False, "text": "DEPLOYFIX_JIUWEN_MCP_WRITE: probe did not run"}
            return {"ok": True, "text": self._probe_text}
        return {"ok": False, "text": "unknown"}

    def single_call(self, name):
        calls = [args for called, args in self.calls if called == name]
        assert len(calls) == 1, (name, self.calls)
        return calls[0]


class _FakeMCPError(Exception):
    pass


def _client_factory(clients, default, expected_env, own_env=True):
    client_holder = [default]

    def factory(argv, env=None):
        child_env = dict(env or {})
        source = client_holder[0]
        client = _FakeClient(source._names, source._project,
                             source._gate_open, source._probe_ok,
                             source._probe_text, False)
        client.env = dict(child_env)
        if clients is not None:
            clients.append(client)
        else:
            client_holder[0] = client
        if expected_env is not None and client.env != expected_env:
            raise AssertionError("the MCP child environment changed after the probe")
        return client
    return factory


def test_skill_only_gives_deploy_child_the_one_use_proof(tmp_path):
    names = [f"tool_{index}" for index in range(14)]
    clients = []
    module = _load_skill_run()
    project = tmp_path / "project"
    project.mkdir()
    (project / "docker-compose.yml").write_text(
        "services:\n  app:\n    image: busybox:1.36\n", encoding="utf-8")
    default = _FakeClient(names, project, True)
    restore = _set_user_approval(module, project)
    try:
        stdout = io.StringIO()
        with contextlib.redirect_stdout(stdout):
            rc = module._run(str(project), "bin/deployfix-mcp",
                         client_type=_client_factory(clients, default, None),
                         mcp_error_type=_FakeMCPError, approved=True)
    finally:
        restore()
    assert rc == 0, stdout.getvalue()
    assert len(clients) == 3, [(c.calls, c.env) for c in clients]
    assert [c.calls for c in clients], [c.calls for c in clients]
    for client in clients:
        assert client.env is not None, client.calls
    assert module.APPROVAL_ENV not in clients[0].env
    assert module.APPROVAL_ENV in clients[1].env
    assert module.APPROVAL_ENV not in clients[2].env
    assert clients[0].env["DEPLOYFIX_JIUWEN_PROBE_ONLY"] == "1"
    assert "DEPLOYFIX_JIUWEN_PROBE_ONLY" not in clients[1].env
    assert clients[2].env["DEPLOYFIX_JIUWEN_PROBE_ONLY"] == "1"


def test_failed_probe_does_not_write_or_keep_success_artifact(tmp_path):
    names = [f"tool_{index}" for index in range(14)]
    clients = []
    rc, _, output = _run_fixture(
        tmp_path, names, gate_open=True, probe_text="探针：端口 8080 未监听",
        clients=clients)
    assert rc == 1
    artifact = tmp_path / "project" / ".deployfix" / "check-regression.json"
    assert not artifact.exists()
    assert ("不写成功回归工件" in output.value or
            "SKILL_RESULT=FAIL(verify)" in output.value)
    assert any(client.calls for client in clients)


def test_refused_probe_is_not_run_not_unhealthy():
    """闸门关着的探针是「没跑」——报成「未通过」会让人去修没坏的东西。"""
    module = _load_skill_run()
    verdict, detail = module._probe_verdict({
        "ok": False,
        "text": "工具 verify_probe 默认不开：…请显式设 DEPLOYFIX_JIUWEN_MCP_WRITE=1…",
    })
    assert verdict == "没跑"
    assert "WRITE" in detail or "闸门" in detail


def test_real_failure_is_unhealthy():
    module = _load_skill_run()
    verdict, _ = module._probe_verdict({"ok": False, "text": "探针：端口 8080 未监听"})
    assert verdict == "未通过"


def test_passing_probe_is_healthy():
    module = _load_skill_run()
    verdict, _ = module._probe_verdict({"ok": True, "text": "端口 8080 可访问"})
    assert verdict == "通过"


def test_degraded_probe_is_not_healthy_despite_ok_true():
    module = _load_skill_run()
    verdict, _ = module._probe_verdict({
        "ok": True,
        "text": "kubectl 不可用\n结论只能算「已交付、未验证」；"
                "不要在收工说明里写「已验证通过」。",
    })
    assert verdict == "未通过"


def test_verdict_token_separates_closed_loop_from_project_health():
    """SKILL_RESULT=PASS 说的是闭环跑完，不是项目好了 —— 两个 token 必须分开。"""
    module = _load_skill_run()
    assert module._verdict_token("通过", "x") == "healthy"
    assert module._verdict_token("未通过", "x") == "unhealthy"
    assert module._verdict_token("没跑", "闸门关着").startswith("not_run(")
