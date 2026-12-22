"""连接管理 CLI 单测（v0.19.0）：`deployfix remote add|list|remove|probe|capabilities`。

CLI 层单独测：注册表/合并逻辑在 `test_connections.py` 里已覆盖，这里只关心
"命令接线对不对、输出对人是否可读、失败是否给出可执行的下一步"。
"""

from __future__ import annotations

import json
from pathlib import Path

import pytest
from typer.testing import CliRunner

from deployfix import connections as cx
from deployfix.cli.main import app

runner = CliRunner()


@pytest.fixture
def home(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> Path:
    from deployfix import config as cfg

    monkeypatch.setattr(cfg, "APP_DIR", tmp_path)
    monkeypatch.setenv("DEPLOYFIX_HOME", str(tmp_path))
    return tmp_path


def test_remote_add_then_list(home: Path):
    result = runner.invoke(app, ["remote", "add", "deploy@prod-web:2222", "--name", "prod-web",
                                 "--tag", "生产", "--root", "/opt/deployfix"])
    assert result.exit_code == 0, result.output
    assert "已登记" in result.output and "prod-web" in result.output

    listing = runner.invoke(app, ["remote", "list"])
    assert listing.exit_code == 0
    assert "prod-web" in listing.output and "deploy@prod-web:2222" in listing.output
    assert "生产" in listing.output


def test_remote_list_json(home: Path):
    runner.invoke(app, ["remote", "add", "deploy@prod-web", "--name", "prod-web"])
    result = runner.invoke(app, ["remote", "list", "--json"])
    payload = json.loads(result.output)
    assert payload[0]["name"] == "prod-web" and payload[0]["port"] == 22
    assert payload[0]["credential_kind"] == "agent"


def test_remote_list_empty(home: Path):
    result = runner.invoke(app, ["remote", "list"])
    assert result.exit_code == 0 and "还没有登记" in result.output
    assert "remote add" in result.output


def test_remote_add_duplicate_name_fails_readably(home: Path):
    runner.invoke(app, ["remote", "add", "deploy@a", "--name", "prod"])
    result = runner.invoke(app, ["remote", "add", "deploy@b", "--name", "prod"])
    assert result.exit_code == 1 and "已存在" in result.output


def test_remote_add_bad_spec_fails_readably(home: Path):
    result = runner.invoke(app, ["remote", "add", "   "])
    assert result.exit_code == 1 and "目标" in result.output


def test_remote_add_with_identity_and_jump(home: Path):
    result = runner.invoke(app, ["remote", "add", "deploy@inner", "--name", "inner",
                                 "-i", "~/.ssh/id_ed25519", "-J", "bastion@jump"])
    assert result.exit_code == 0 and "凭据：key" in result.output
    entry = cx.get_remote("inner")
    assert entry.credential.kind == "key"
    assert "-J" in entry.target().ssh_argv("true")


def test_remote_add_password_records_reference_only(home: Path):
    result = runner.invoke(app, ["remote", "add", "deploy@win-box", "--name", "win-box",
                                 "--password"])
    assert result.exit_code == 0
    assert "keychain" in result.output and "明文不落盘" in result.output
    raw = cx.registry_path().read_text(encoding="utf-8")
    assert cx.get_remote("win-box").credential.kind == "password-ref"
    assert "keychain:deployfix/win-box" in raw


def test_remote_remove(home: Path):
    runner.invoke(app, ["remote", "add", "deploy@a", "--name", "a"])
    result = runner.invoke(app, ["remote", "remove", "a"])
    assert result.exit_code == 0 and "已删除" in result.output
    assert cx.load_registry() == {}


def test_remote_remove_unknown_fails(home: Path):
    result = runner.invoke(app, ["remote", "remove", "nope"])
    assert result.exit_code == 1 and "没有这个目标" in result.output


# ── 凭据真值：remote secret set|status|clear（v0.27.0） ────────────────────

def test_remote_secret_set_stores_via_keychain_without_leaking(home: Path, monkeypatch):
    """`secret set --stdin`：密码只交给凭据库，**不进输出、不进注册表**。"""
    from deployfix import keychain

    runner.invoke(app, ["remote", "add", "deploy@prod", "--name", "prod", "--password"])
    stored: dict = {}

    def fake_set(account, secret, **_kw):
        stored["account"] = account
        stored["secret"] = secret
        return keychain.Backend("libsecret", True, "假后端")

    monkeypatch.setattr(keychain, "set_secret", fake_set)
    result = runner.invoke(app, ["remote", "secret", "set", "prod", "--stdin"],
                           input="S3cret!\n")
    assert result.exit_code == 0, result.output
    assert stored == {"account": "prod", "secret": "S3cret!"}
    assert "S3cret" not in result.output, "**密码绝不出现在命令输出里**"
    assert "keychain:deployfix/prod" in result.output
    raw = cx.registry_path().read_text(encoding="utf-8")
    assert "S3cret" not in raw, "注册表里不许有明文"


def test_remote_secret_set_from_env(home: Path, monkeypatch):
    from deployfix import keychain

    runner.invoke(app, ["remote", "add", "deploy@prod", "--name", "prod", "--password"])
    monkeypatch.setenv("PROD_PW", "from-env")
    monkeypatch.setattr(keychain, "set_secret",
                        lambda account, secret, **_kw: (secret == "from-env")
                        and keychain.Backend("libsecret", True, "假后端"))
    result = runner.invoke(app, ["remote", "secret", "set", "prod", "--from-env", "PROD_PW"])
    assert result.exit_code == 0, result.output


def test_remote_secret_set_from_empty_env_fails(home: Path, monkeypatch):
    runner.invoke(app, ["remote", "add", "deploy@prod", "--name", "prod", "--password"])
    monkeypatch.delenv("NOPE", raising=False)
    result = runner.invoke(app, ["remote", "secret", "set", "prod", "--from-env", "NOPE"])
    assert result.exit_code == 1 and "空的" in result.output


def test_remote_secret_reports_unavailable_backend_with_next_step(home: Path, monkeypatch):
    """没有凭据库时要**明说做不到 + 下一步**（不是静默失败）。"""
    from deployfix import keychain

    monkeypatch.setattr(keychain, "backend",
                        lambda **_kw: keychain.Backend("libsecret", False,
                                                       "没有 secret-tool → 改用密钥或 ssh-agent"))
    runner.invoke(app, ["remote", "add", "deploy@prod", "--name", "prod", "--password"])
    result = runner.invoke(app, ["remote", "secret", "set", "prod", "--stdin"], input="x\n")
    assert result.exit_code == 1
    assert "没有可用的凭据库" in result.output and "ssh-agent" in result.output


def test_remote_secret_status_explains_and_hides_secret(home: Path, monkeypatch):
    from deployfix import keychain

    runner.invoke(app, ["remote", "add", "deploy@prod", "--name", "prod", "--password"])
    monkeypatch.setattr(keychain, "backend",
                        lambda **_kw: keychain.Backend("libsecret", True, "可用"))
    monkeypatch.setattr(keychain, "get_ref", lambda *_a, **_k: "S3cret!")
    result = runner.invoke(app, ["remote", "secret", "status", "prod"])
    assert result.exit_code == 0, result.output
    assert "密码在库里：是" in result.output
    assert "S3cret" not in result.output, "状态输出里不许有密码"

    monkeypatch.setattr(keychain, "get_ref", lambda *_a, **_k: None)
    missing = runner.invoke(app, ["remote", "secret", "status", "prod"])
    assert "secret set" in missing.output, "取不到要给出下一步命令"


def test_remote_secret_clear(home: Path, monkeypatch):
    from deployfix import keychain

    runner.invoke(app, ["remote", "add", "deploy@prod", "--name", "prod", "--password"])
    monkeypatch.setattr(keychain, "purge_ref", lambda *_a, **_k: True)
    result = runner.invoke(app, ["remote", "secret", "clear", "prod"])
    assert result.exit_code == 0 and "已从凭据库删除" in result.output


def test_remote_secret_unknown_action_fails(home: Path):
    runner.invoke(app, ["remote", "add", "deploy@prod", "--name", "prod"])
    result = runner.invoke(app, ["remote", "secret", "wat", "prod"])
    assert result.exit_code == 2 and "不认识的动作" in result.output


def test_remote_secret_set_adds_reference_when_missing(home: Path, monkeypatch):
    """没登记过引用时，`secret set` 自动补上引用（用户不必先 add --password）。"""
    from deployfix import keychain

    runner.invoke(app, ["remote", "add", "deploy@prod:2222", "--name", "prod"])
    monkeypatch.setattr(keychain, "set_secret",
                        lambda *_a, **_k: keychain.Backend("libsecret", True, "假后端"))
    result = runner.invoke(app, ["remote", "secret", "set", "prod", "--stdin"], input="pw\n")
    assert result.exit_code == 0, result.output
    entry = cx.get_remote("prod")
    assert entry.credential.kind == "password-ref"
    assert entry.host == "prod" and entry.port == 2222, "补引用时不能丢掉目标串"


# ── 就绪自检：remote doctor（v0.27.0） ─────────────────────────────────────

def test_remote_doctor_reports_local_readiness(home: Path, monkeypatch):
    """doctor 要逐条回答"真机验收前缺什么"，缺的给下一步命令。"""
    from deployfix import keychain

    monkeypatch.setattr(keychain, "backend",
                        lambda **_kw: keychain.Backend("libsecret", False, "没有 secret-tool"))
    monkeypatch.setattr(keychain, "summarize",
                        lambda **_kw: {"backend": {"name": "libsecret", "available": False,
                                                   "detail": "没有 secret-tool"},
                                       "askpass_helper": "可用（生成的 sh 助手）",
                                       "askpass_available": True, "frozen": False,
                                       "service": "deployfix"})
    monkeypatch.setattr(keychain, "askpass_supported", lambda *_a, **_k: True)
    monkeypatch.setattr(keychain, "ssh_version", lambda *_a, **_k: "OpenSSH_8.9p1")
    runner.invoke(app, ["remote", "add", "deploy@prod", "--name", "prod", "--password"])
    result = runner.invoke(app, ["remote", "doctor"])
    assert result.exit_code == 0, result.output
    assert "就绪自检" in result.output
    assert "ssh 客户端" in result.output and "askpass" in result.output
    assert "凭据库" in result.output
    assert "deployfix remote secret set prod" in result.output, "要给出可执行的下一步"


def test_remote_doctor_marks_unavailable_askpass_helper_as_missing(home: Path,
                                                                   monkeypatch):
    """**回归**（v0.27.0 真机实测）：文案是"**不可用**（Windows 源码运行…）"时，
    doctor 必须报缺项 —— 原先用 `"可用" in 文案` 判断，"不可用" 里也含 "可用" → 误报 ✓。"""
    from deployfix import keychain

    monkeypatch.setattr(keychain, "summarize",
                        lambda **_kw: {"backend": {"name": "windows-credential-manager",
                                                   "available": True, "detail": ""},
                                       "askpass_helper": "不可用（Windows 源码运行：没有 exe 可当助手）",
                                       "askpass_available": False, "frozen": False,
                                       "service": "deployfix"})
    monkeypatch.setattr(keychain, "askpass_supported", lambda *_a, **_k: True)
    result = runner.invoke(app, ["remote", "doctor"])
    assert result.exit_code == 0, result.output
    assert "! askpass 助手" in result.output, "不可用必须是缺项（不能是 ✓）"
    assert "打包版客户端" in result.output


def test_remote_doctor_flags_old_ssh_without_askpass_support(home: Path, monkeypatch):
    from deployfix import keychain

    monkeypatch.setattr(keychain, "summarize",
                        lambda **_kw: {"backend": {"name": "libsecret", "available": True,
                                                   "detail": ""},
                                       "askpass_helper": "可用（生成的 sh 助手）",
                                       "askpass_available": True, "frozen": False,
                                       "service": "deployfix"})
    monkeypatch.setattr(keychain, "askpass_supported", lambda *_a, **_k: False)
    monkeypatch.setattr(keychain, "ssh_version", lambda *_a, **_k: "")
    result = runner.invoke(app, ["remote", "doctor"])
    assert "不支持（需 OpenSSH" in result.output, "老 ssh 必须报缺项（rich 会折行，别断言整句）"
    assert "版本取不到" in result.output, "取不到版本要如实说，而不是当成失败"


def test_remote_doctor_json_shape(home: Path, monkeypatch):
    from deployfix import keychain

    monkeypatch.setattr(keychain, "summarize",
                        lambda **_kw: {"backend": {"name": "libsecret", "available": True,
                                                   "detail": ""},
                                       "askpass_helper": "可用（生成的 sh 助手）",
                                       "askpass_available": True, "frozen": False,
                                       "service": "deployfix"})
    monkeypatch.setattr(keychain, "askpass_supported", lambda *_a, **_k: True)
    result = runner.invoke(app, ["remote", "doctor", "--json"])
    assert result.exit_code == 0
    payload = json.loads(result.output)
    assert set(payload) == {"ready", "checks", "targets"}
    assert isinstance(payload["ready"], bool) and payload["checks"]


def test_remote_probe_reports_unreachable_with_advice(home: Path, monkeypatch):
    """探不通要**退出码 1 + 人话建议**（脚本能据此判断，人知道下一步做什么）。"""
    runner.invoke(app, ["remote", "add", "deploy@prod", "--name", "prod"])
    monkeypatch.setattr(cx, "check_all", lambda **_k: [
        cx.HealthResult("prod", False, "域名解析失败", "检查 prod 拼写与 DNS/VPN", 12)])

    result = runner.invoke(app, ["remote", "probe"])
    assert result.exit_code == 1
    assert "✗ prod" in result.output and "DNS" in result.output


def test_remote_probe_single_target_json(home: Path, monkeypatch):
    runner.invoke(app, ["remote", "add", "deploy@prod", "--name", "prod"])
    monkeypatch.setattr(cx, "check_health", lambda entry, **_k: cx.HealthResult(
        entry.name, True, "linux/x86_64｜python 3.11.2", "", 42,
        {"reachable": True, "os": "linux", "arch": "x86_64"}))
    monkeypatch.setattr(cx, "update_probe", lambda *a, **k: None)

    result = runner.invoke(app, ["remote", "probe", "prod", "--json"])
    payload = json.loads(result.output)
    assert result.exit_code == 0
    assert payload[0]["ok"] is True and payload[0]["elapsed_ms"] == 42


def test_remote_probe_unknown_target(home: Path):
    result = runner.invoke(app, ["remote", "probe", "nope"])
    assert result.exit_code == 1 and "没有这个目标" in result.output


def test_remote_probe_empty_registry(home: Path):
    result = runner.invoke(app, ["remote", "probe"])
    assert result.exit_code == 0 and "没有可体检" in result.output


def test_remote_capabilities_renders_matrix(home: Path, monkeypatch):
    runner.invoke(app, ["remote", "add", "deploy@prod", "--name", "prod"])
    monkeypatch.setattr(cx, "collect_capabilities", lambda **_k: cx.merge_capabilities({
        "local": {"host": {"os": "linux", "python": "3.11.2"},
                  "container": {"daemon": True, "compose": True},
                  "forms": {"compose": True, "systemd": False},
                  "toolchains": {"maven": {"available": True, "path": "/usr/bin/mvn"}},
                  "kb": {"mode": "bm25"}},
        "prod": None}))

    result = runner.invoke(app, ["remote", "capabilities"])
    assert result.exit_code == 0
    assert "能力矩阵" in result.output and "compose" in result.output
    assert "prod" in result.output and "unknown" in result.output
    assert "⚠ prod" in result.output, "连不上的目标要显式告警，而不是画成没有这台"


def test_remote_capabilities_json(home: Path, monkeypatch):
    monkeypatch.setattr(cx, "collect_capabilities",
                        lambda **_k: cx.merge_capabilities({"local": {"container": {"daemon": True}}}))
    result = runner.invoke(app, ["remote", "capabilities", "--json"])
    payload = json.loads(result.output)
    assert payload["names"] == ["local"]
    assert payload["dimensions"]["local"]["container"] == "yes"


def test_remote_capabilities_no_targets(home: Path, monkeypatch):
    monkeypatch.setattr(cx, "collect_capabilities", lambda **_k: cx.merge_capabilities({}))
    result = runner.invoke(app, ["remote", "capabilities"])
    assert result.exit_code == 0 and "没有可展示的目标" in result.output


def test_remote_capabilities_can_skip_local(home: Path, monkeypatch):
    seen: dict = {}

    def fake_collect(**kwargs):
        seen.update(kwargs)
        return cx.merge_capabilities({})

    monkeypatch.setattr(cx, "collect_capabilities", fake_collect)
    runner.invoke(app, ["remote", "capabilities", "--no-local", "--name", "prod"])
    assert seen["include_local"] is False and seen["remote_names"] == ["prod"]


# ── remote deploy（注入编排，不打真 ssh） ─────────────────────────────────

def test_remote_deploy_unknown_target(home: Path):
    result = runner.invoke(app, ["remote", "deploy", "nope", "/srv/app"])
    assert result.exit_code == 1 and "没有这个目标" in result.output


def test_remote_deploy_ok_renders_events_and_summary(home: Path, monkeypatch):
    from deployfix import remote_deploy as rd

    runner.invoke(app, ["remote", "add", "deploy@prod", "--name", "prod"])

    def fake_deploy(entry, location, **kwargs):
        assert entry.name == "prod" and location == "/srv/app"
        kwargs["on_event"]({"seq": 1, "type": "project_ready", "payload": {"stack": "compose"}})
        kwargs["on_event"]({"seq": 2, "type": "tool_call", "payload": {"tool": "docker compose up"}})
        kwargs["say"]("远端会话已开始：s1")
        return rd.RemoteDeployResult(name="prod", session_id="s1", location=location,
                                     state="DONE", summary="部署完成", events=[{"seq": 1}],
                                     approvals=[{"request_id": "r1", "tier": 2, "allow": False}])

    monkeypatch.setattr(rd, "deploy", fake_deploy)
    result = runner.invoke(app, ["remote", "deploy", "prod", "/srv/app"])
    assert result.exit_code == 0, result.output
    assert "project_ready" in result.output and "tool_call" in result.output
    assert "✓ prod 会话 s1 → DONE" in result.output and "部署完成" in result.output
    assert "审批 1 次：拒绝" in result.output


def test_remote_deploy_json_output(home: Path, monkeypatch):
    from deployfix import remote_deploy as rd

    runner.invoke(app, ["remote", "add", "deploy@prod", "--name", "prod"])
    monkeypatch.setattr(rd, "deploy", lambda *a, **k: rd.RemoteDeployResult(
        name="prod", session_id="s1", state="DONE", events=[{"seq": 1}]))
    result = runner.invoke(app, ["remote", "deploy", "prod", "/srv/app", "--json"])
    payload = json.loads(result.output)
    assert payload["state"] == "DONE" and payload["ok"] is True and payload["name"] == "prod"


def test_remote_deploy_failure_exits_nonzero(home: Path, monkeypatch):
    from deployfix import remote_deploy as rd

    runner.invoke(app, ["remote", "add", "deploy@prod", "--name", "prod"])
    monkeypatch.setattr(rd, "deploy", lambda *a, **k: rd.RemoteDeployResult(
        name="prod", end_reason="error", error="打不开远端通道（ssh 连不上？）"))
    result = runner.invoke(app, ["remote", "deploy", "prod", "/srv/app"])
    assert result.exit_code == 1
    assert "打不开远端通道" in result.output
    assert "会话" not in result.output, "通道都没打开时不该打「会话 → 未知」这种噪音"


def test_remote_deploy_yes_passes_auto_allow_tier0(home: Path, monkeypatch):
    """`--yes` = 只自动放行 T0 只读（不是"什么都放行"）。"""
    from deployfix import remote_deploy as rd

    runner.invoke(app, ["remote", "add", "deploy@prod", "--name", "prod"])
    seen: dict = {}

    def fake_deploy(_entry, _location, **kwargs):
        seen.update(kwargs)
        return rd.RemoteDeployResult(name="prod", session_id="s1", state="DONE")

    monkeypatch.setattr(rd, "deploy", fake_deploy)
    runner.invoke(app, ["remote", "deploy", "prod", "/srv/app", "--yes"])
    assert seen["auto_allow_tier0"] is True and seen["decide"] is None


def test_remote_deploy_interactive_decider_asks_user(home: Path, monkeypatch):
    from deployfix import remote_deploy as rd

    runner.invoke(app, ["remote", "add", "deploy@prod", "--name", "prod"])
    seen: dict = {}

    def fake_deploy(_entry, _location, **kwargs):
        seen.update(kwargs)
        return rd.RemoteDeployResult(name="prod", session_id="s1", state="DONE")

    monkeypatch.setattr(rd, "deploy", fake_deploy)
    monkeypatch.setattr("typer.prompt", lambda *_a, **_k: "y")
    result = runner.invoke(app, ["remote", "deploy", "prod", "/srv/app"])
    assert result.exit_code == 0
    assert callable(seen["decide"]), "非 --yes 时必须把裁决交给交互回调"
    assert seen["decide"]({"tier": 0, "command": "ls"}) is True
    monkeypatch.setattr("typer.prompt", lambda *_a, **_k: "danger")
    assert seen["decide"]({"tier": 3, "command": "rm -rf /", "danger": True}) is True


def test_remote_deploy_bootstrap_flags_forwarded(home: Path, monkeypatch):
    from deployfix import remote_deploy as rd

    runner.invoke(app, ["remote", "add", "deploy@prod", "--name", "prod"])
    seen: dict = {}
    monkeypatch.setattr(rd, "deploy", lambda *_a, **kwargs: (
        seen.update(kwargs) or rd.RemoteDeployResult(name="prod", session_id="s1", state="DONE")))
    runner.invoke(app, ["remote", "deploy", "prod", "/srv/app", "--bootstrap",
                        "--bundle", "/tmp/bundle.zip", "--mission", "", "--idle-timeout", "5"])
    assert seen["bootstrap"] is True and seen["bundle"] == "/tmp/bundle.zip"
    assert seen["mission"] == "" and seen["read_timeout_s"] == 5.0
