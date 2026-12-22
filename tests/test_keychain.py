"""凭据真值接线单测（v0.27.0 / P2 收口）。

**为什么值得一整份测试**：这一层碰的是**秘密**。三条纪律必须被钉住 ——

1. **明文不落盘**：注册表/日志/dict/`repr` 里都不能出现密码（`RemoteTarget` 用 `repr=False`）；
2. **不进进程表**：argv 里不能有密码（macOS 用 `security -i`、Linux 用 stdin、Windows 用 CredWriteW）；
3. **诚实降级**：后端不可用时**明说做不到**并给出下一步，绝不假装存了。

Windows 后端的真机行为由真 Windows 验收覆盖（`CredWriteW → CredReadW → CredDeleteW`，
见 docs/remote/connections.md）；这里测的是逻辑与命令形态（注入 runner，不打真凭据库）。
"""

from __future__ import annotations

import os
import stat
import subprocess
import sys
from pathlib import Path

import pytest

from deployfix import keychain as kc

# ── 引用解析 ───────────────────────────────────────────────────────────────

def test_ref_round_trip():
    ref = kc.ref_for("prod")
    assert ref == "keychain:deployfix/prod"
    assert kc.parse_ref(ref) == ("deployfix", "prod")


def test_parse_ref_rejects_non_references():
    for bad in ("", "plain", "keychain:", "keychain:onlyservice", "keychain:/account",
                "vault:deployfix/prod"):
        assert kc.parse_ref(bad) is None


def test_ref_for_custom_service():
    assert kc.parse_ref(kc.ref_for("box", service="other")) == ("other", "box")


# ── 后端探测（每个平台都要能如实说清） ─────────────────────────────────────

def test_backend_windows_simulation_reports_unavailable_off_windows():
    """在 Linux/macOS 上按 Windows 探测 → 如实说"只在原生 Windows 可用"（不假装能用）。"""
    if os.name == "nt":
        pytest.skip("原生 Windows 上这条模拟路径不存在")
    info = kc.backend(platform_name="win32")
    assert info.name == "windows-credential-manager" and info.available is False
    assert "Windows" in info.detail


def test_backend_macos_requires_security_command():
    ok = kc.backend(platform_name="darwin", which=lambda name: "/usr/bin/security"
                    if name == "security" else None)
    assert ok.name == "macos-security" and ok.available is True
    bad = kc.backend(platform_name="darwin", which=lambda _n: None)
    assert bad.available is False and "security" in bad.detail


def test_backend_linux_without_secret_tool_explains_next_step():
    info = kc.backend(platform_name="linux", which=lambda _n: None)
    assert info.name == "libsecret" and info.available is False
    assert "secret-tool" in info.detail and "ssh-agent" in info.detail


def test_backend_linux_with_secret_tool():
    info = kc.backend(platform_name="linux",
                      which=lambda name: "/usr/bin/secret-tool" if name == "secret-tool" else None)
    assert info.available is True and info.name == "libsecret"


# ── 三个后端：命令形态（注入 runner，不打真凭据库） ───────────────────────

class _FakeRun:
    """记录调用的假 runner；`code` 决定成功/失败。"""

    def __init__(self, *, code: int = 0, out: str = "") -> None:
        self.calls: list[tuple[list[str], str | None]] = []
        self.code = code
        self.out = out

    def __call__(self, argv, *, input_text=None):
        self.calls.append((list(argv), input_text))
        return self.code, self.out


def test_linux_set_secret_pipes_secret_on_stdin_not_argv():
    """**纪律**：密码只走 stdin，绝不出现在 argv（否则 `ps` 就能看到）。"""
    run = _FakeRun()
    backend = kc.set_secret("prod", "S3cret!", which=lambda _n: "/usr/bin/secret-tool",
                            runner=run)
    assert backend.name == "libsecret"
    argv, input_text = run.calls[0]
    assert argv[:2] == ["secret-tool", "store"]
    assert "S3cret!" not in " ".join(argv), "密码不许进 argv"
    assert input_text == "S3cret!"


def test_linux_get_secret_reads_stdout():
    run = _FakeRun(out="S3cret!\n")
    got = kc.get_secret("prod", which=lambda _n: "/usr/bin/secret-tool", runner=run)
    assert got == "S3cret!"
    assert run.calls[0][0][:2] == ["secret-tool", "lookup"]


def test_linux_get_secret_none_when_missing():
    run = _FakeRun(code=1)
    assert kc.get_secret("prod", which=lambda _n: "/usr/bin/secret-tool", runner=run) is None


def test_macos_set_secret_uses_interactive_mode():
    """**纪律**：macOS 上不能用 `-w <password>`（会进 `ps`），要走 `security -i` 从 stdin 读。"""
    run = _FakeRun()
    kc.set_secret("prod", 'p@ss"quote', platform_name="darwin",
                  which=lambda name: "/usr/bin/security" if name == "security" else None,
                  runner=run)
    argv, input_text = run.calls[0]
    assert argv == ["security", "-i"], "必须走 -i 交互模式"
    assert input_text is not None and input_text.startswith("add-generic-password")
    assert '\\"' in input_text, "密码里的引号要转义，否则命令会被截断"
    assert 'p@ss"quote' not in " ".join(argv), "密码不许进 argv"


def test_set_secret_refuses_empty_and_reports_unavailable_backend():
    with pytest.raises(kc.KeychainError, match="秘密为空"):
        kc.set_secret("prod", "")
    with pytest.raises(kc.KeychainError, match="账户名"):
        kc.set_secret("", "x")
    with pytest.raises(kc.KeychainError, match="没有可用的凭据库"):
        kc.set_secret("prod", "x", which=lambda _n: None)


def test_set_secret_surfaces_backend_failure():
    run = _FakeRun(code=1, out="store failed")
    with pytest.raises(kc.KeychainError, match="写入失败"):
        kc.set_secret("prod", "x", which=lambda _n: "/usr/bin/secret-tool", runner=run)


def test_delete_and_purge_ref():
    run = _FakeRun()
    assert kc.delete_secret("prod", which=lambda _n: "/usr/bin/secret-tool", runner=run) is True
    assert run.calls[0][0][:2] == ["secret-tool", "clear"]
    assert kc.purge_ref("keychain:deployfix/prod", which=lambda _n: "/usr/bin/secret-tool",
                        runner=run) is True
    assert kc.purge_ref("not-a-ref", which=lambda _n: "/usr/bin/secret-tool", runner=run) is False


def test_get_ref_and_unavailable_backend_never_raises():
    run = _FakeRun(out="pw\n")
    assert kc.get_ref("keychain:deployfix/prod", which=lambda _n: "/usr/bin/secret-tool",
                      runner=run) == "pw"
    assert kc.get_ref("garbage", which=lambda _n: "/usr/bin/secret-tool", runner=run) is None
    assert kc.get_ref("keychain:deployfix/prod", which=lambda _n: None) is None
    assert kc.delete_secret("prod", which=lambda _n: None) is False


# ── askpass：认题逻辑（把密码当 "yes" 送出去是危险失败模式） ────────────────

@pytest.mark.parametrize("prompt", ["user@host's password:", "Password:", "密码：",
                                    "Enter passphrase for key '/home/u/.ssh/id_rsa':"])
def test_askpass_answer_gives_secret_for_password_prompts(prompt: str):
    assert kc.askpass_answer(prompt, "S3cret") == "S3cret"


@pytest.mark.parametrize("prompt", [
    "Are you sure you want to continue connecting (yes/no/[fingerprint])?",
    "The authenticity of host 'x' can't be established.",
    "Permission denied, please try again.",
])
def test_askpass_answer_refuses_non_password_prompts(prompt: str):
    """主机密钥确认之类的提示**绝不能**拿到密码（会被当 "yes" 送出去）。"""
    assert kc.askpass_answer(prompt, "S3cret") == kc.NON_PASSWORD_ANSWER


def test_askpass_answer_empty_prompt_treated_as_password():
    assert kc.askpass_answer("", "S3cret") == "S3cret"


# ── askpass：助手文件与生命周期 ────────────────────────────────────────────

def test_posix_askpass_helper_permissions_cleanup_and_env(tmp_path: Path):
    """**纪律**：秘密只进 0600 文件；助手 0700；env 里只有路径、没有明文；退出即删。"""
    with kc.askpass_env("S3cret-P@ss", directory=tmp_path) as env:
        helper = Path(env["SSH_ASKPASS"])
        secret_file = Path(env["DEPLOYFIX_ASKPASS_FILE"])
        assert helper.is_file() and secret_file.is_file()
        assert stat.S_IMODE(helper.stat().st_mode) == 0o700
        assert stat.S_IMODE(secret_file.stat().st_mode) == 0o600
        assert env["SSH_ASKPASS_REQUIRE"] == "force", "没有它 ssh 在有 tty 时不会用助手"
        assert not any("S3cret" in value for value in env.values()), "env 里不许有明文"
        ok = subprocess.run([str(helper), "Password:"], capture_output=True, text=True,
                            check=False)
        assert ok.stdout.strip() == "S3cret-P@ss"
        no = subprocess.run([str(helper), "yes/no?"], capture_output=True, text=True,
                            check=False)
        assert no.stdout.strip() == "no"
    assert not helper.exists() and not secret_file.exists(), "用完必须删干净"


def test_askpass_helper_survives_special_characters(tmp_path: Path):
    """密码里有引号/`$`/反斜杠也要能原样交给 ssh（走文件而不是拼脚本）。"""
    tricky = """p'a"ss$word\\`cmd`;rm -rf /"""
    with kc.askpass_env(tricky, directory=tmp_path) as env:
        out = subprocess.run([env["SSH_ASKPASS"], "Password:"], capture_output=True,
                             text=True, check=False)
        assert out.stdout.rstrip("\n") == tricky


def test_frozen_windows_uses_own_exe_as_helper(tmp_path: Path):
    """打包版产物当助手（Windows 上 `SSH_ASKPASS` 必须是真 exe：`.cmd` 不会被启动）。"""
    prepared = kc.askpass("S3cret", directory=tmp_path, frozen=True, windows=True, program=None)
    assert prepared.env["SSH_ASKPASS"] == sys.executable
    assert "打包版" in prepared.detail
    kc.cleanup_askpass(prepared.temporary)


def test_windows_source_run_refuses_with_next_step(tmp_path: Path):
    """Windows 源码运行没法当 askpass（没有 exe）→ **明说做不到 + 下一步**，且清理临时文件。"""
    target = tmp_path / "askpass-dir"
    with pytest.raises(kc.KeychainError, match="打包版客户端"):
        kc.askpass("S3cret", directory=target, frozen=False, windows=True)
    assert not target.exists(), "失败路径也不能留秘密文件（连目录一起清掉）"


def test_askpass_refuses_empty_secret(tmp_path: Path):
    with pytest.raises(kc.KeychainError, match="秘密为空"):
        kc.askpass("", directory=tmp_path)


# ── askpass 模式（被 ssh 拉起时走这条） ────────────────────────────────────

def test_askpass_mode_detection_and_main(monkeypatch: pytest.MonkeyPatch, tmp_path: Path,
                                         capsys: pytest.CaptureFixture):
    monkeypatch.delenv("DEPLOYFIX_ASKPASS_FILE", raising=False)
    assert kc.askpass_mode() is False
    secret_file = tmp_path / "secret"
    secret_file.write_text("S3cret", encoding="utf-8")
    monkeypatch.setenv("DEPLOYFIX_ASKPASS_FILE", str(secret_file))
    assert kc.askpass_mode() is True
    assert kc.askpass_main(["user@host's password:"]) == 0
    assert capsys.readouterr().out.strip() == "S3cret"
    assert kc.askpass_main(["yes/no?"]) == 0
    assert capsys.readouterr().out.strip() == "no"


def test_askpass_main_fails_cleanly_without_secret(monkeypatch: pytest.MonkeyPatch,
                                                   tmp_path: Path):
    monkeypatch.setenv("DEPLOYFIX_ASKPASS_FILE", str(tmp_path / "missing"))
    assert kc.askpass_main(["Password:"]) == 1
    monkeypatch.setenv("DEPLOYFIX_ASKPASS_FILE", "")
    assert kc.askpass_main(["Password:"]) == 1


def test_python_m_entry_serves_askpass_mode(tmp_path: Path):
    """**入口接线**：`python -m deployfix <提示>` 在被 ssh 拉起时必须只回答密码。

    这条错了整个密码登录就是坏的（argv[1] 是提示语、不是子命令；交给 CLI 会报"未知命令"）。
    """
    secret_file = tmp_path / "secret"
    secret_file.write_text("Entry-Pw!", encoding="utf-8")
    env = dict(os.environ)
    env["DEPLOYFIX_ASKPASS_FILE"] = str(secret_file)
    env["PYTHONPATH"] = str(Path(__file__).resolve().parents[1] / "python-reference" / "src")
    for prompt, expected in (("user@host's password:", "Entry-Pw!"), ("yes/no?", "no")):
        proc = subprocess.run([sys.executable, "-m", "deployfix", prompt], capture_output=True,
                              text=True, env=env, check=False, timeout=120)
        assert proc.returncode == 0, proc.stderr
        assert proc.stdout.strip() == expected, f"提示 {prompt!r} 回答不对：{proc.stdout!r}"


# ── self-check / doctor 用的能力自述（不含秘密） ───────────────────────────

def test_summarize_has_no_secret_and_shape():
    info = kc.summarize(which=lambda _n: None)
    assert set(info) == {"backend", "askpass_helper", "askpass_available", "frozen", "service"}
    assert set(info["backend"]) == {"name", "available", "detail"}
    assert info["service"] == "deployfix"


def test_summarize_askpass_availability_is_boolean_not_substring():
    """**回归**（v0.27.0 真机实测）：doctor 原来用 `"可用" in 文案` 判断 ——
    `"不可用"` 里也含 `"可用"` → 把**不可用**的助手显示成 ✓。必须给布尔字段。"""
    info = kc.summarize(which=lambda _n: None)
    assert isinstance(info["askpass_available"], bool)
    assert ("不可用" in info["askpass_helper"]) != info["askpass_available"], \
        "文案与布尔必须一致（「不可用」不能配上 True）"


def test_askpass_supported_scans_binary(tmp_path: Path):
    """扫二进制判能力：**不依赖版本号**（Windows 的 `ssh -V` 只写控制台，拿不到版本）。"""
    fake = tmp_path / "ssh"
    fake.write_bytes(b"\x7fELF" + b"\x00" * 100 + b"SSH_ASKPASS_REQUIRE" + b"\x00" * 20)
    assert kc.askpass_supported(str(fake)) is True
    old = tmp_path / "ssh-old"
    old.write_bytes(b"\x7fELF" + b"\x00" * 200 + b"SSH_ASKPASS")
    assert kc.askpass_supported(str(old)) is False
    assert kc.askpass_supported(str(tmp_path / "missing")) is None, "读不到 = 不知道，不是不支持"
    assert kc.askpass_supported("") is None, "显式空串 = 没有 ssh"


def test_askpass_supported_on_real_ssh_binaries():
    """真 ssh 二进制上的事实：本机 WSL 的 OpenSSH 8.9 支持（≥ 8.4 都该有）。"""
    import shutil as _shutil

    ssh = _shutil.which("ssh")
    if not ssh:
        pytest.skip("本机没有 ssh")
    assert kc.askpass_supported(ssh) is True, "OpenSSH ≥ 8.4 该含 SSH_ASKPASS_REQUIRE"


def test_ssh_version_never_raises_and_uses_runner():
    assert kc.ssh_version("") == "", "显式空串 = 没有 ssh"
    assert kc.ssh_version("/nonexistent/ssh") == ""
    got = kc.ssh_version("/usr/bin/ssh", runner=lambda argv, **_k: (0, "OpenSSH_9.9p1, X\n"))
    assert got.startswith("OpenSSH_9.9p1")

    def boom(argv, **_k):
        raise OSError("nope")

    assert kc.ssh_version("/usr/bin/ssh", runner=boom) == ""


def test_format_file_version_reads_the_right_fields():
    """**回归**（v0.27.0 真机实测）：`VS_FIXEDFILEINFO` 前两个 DWORD 是**签名与结构版本**，
    版本在**第 3、4 个**。第一版按"头四个 DWORD"取 → 打出了
    `4277077181.65536.589829.262145`（把签名当成了版本号）。这里钉住正确的高低位拆分。"""
    # 真机取到的 Windows OpenSSH 9.5.4.1：MS=0x00090005, LS=0x00040001
    assert kc.format_file_version(0x00090005, 0x00040001) == "9.5.4.1"
    assert kc.format_file_version(0x000A0000, 0x00000000) == "10.0.0.0"
    # 反面教材：把签名/结构版本当版本号（第一版的错法）不会得到同一个字符串
    assert kc.format_file_version(0xFEEF04BD, 0x00010000) != "9.5.4.1"


def test_no_backend_means_no_secret_leak_anywhere(tmp_path: Path):
    """后端不可用时：`get`/`delete` 返回空/False，`set` 报错 —— **任何情况下都不写明文文件**。"""
    before = set(os.listdir(tmp_path))
    assert kc.get_secret("prod", which=lambda _n: None) is None
    assert kc.delete_secret("prod", which=lambda _n: None) is False
    with pytest.raises(kc.KeychainError):
        kc.set_secret("prod", "S3cret", which=lambda _n: None)
    assert set(os.listdir(tmp_path)) == before
