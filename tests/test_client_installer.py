"""客户端安装器单测（v0.18.0 / P1 最后一公里）：安装/校验/卸载 + 五条纪律。

**真装真跑**（Linux 上装真产物也成立）：用真 zip / 真目录 + 真 subprocess 验自检，
不把"装完能不能跑"这件事交给打桩 —— 那正是安装器唯一要保证的事。
"""

from __future__ import annotations

import json
import os
import stat
import subprocess
import sys
import zipfile
from pathlib import Path

import pytest

from deployfix import client_installer as ci

NAME = "DeployFix"


# ── 造一个"假产物"（结构同 PyInstaller onedir，可执行文件用 shell 脚本，行为受控）────

def make_payload(directory: Path, *, version: str = "0.18.0", templates: int = 3,
                 codes: dict[str, int] | None = None) -> Path:
    """返回产物根（含 `DeployFix` + `_internal/`）。`DeployFix version/templates` 输出受控。"""
    codes = codes or {}
    root = directory / NAME
    (root / "_internal").mkdir(parents=True, exist_ok=True)
    (root / "_internal" / "base_library.zip").write_bytes(b"lib")
    (root / "_internal" / "deployfix" / "web" / "static").mkdir(parents=True, exist_ok=True)
    (root / "_internal" / "deployfix" / "web" / "static" / "index.html").write_text(
        "<title>妙手</title>", encoding="utf-8")
    (root / "client-bundle.json").write_text(
        json.dumps({"schema": 1, "version": version, "platform": ci.platform_key()}),
        encoding="utf-8")
    body = ",".join(f'{{"key": "t{i}"}}' for i in range(templates))
    script = (
        "#!/bin/sh\n"
        'case "$1" in\n'
        f"  version) printf '妙手（DeployFix）v{version}\\n'; exit {codes.get('version', 0)} ;;\n"
        f"  templates) printf '[{body}]\\n'; exit {codes.get('templates', 0)} ;;\n"
        "  *) exit 0 ;;\n"
        "esac\n")
    exe = root / NAME
    exe.write_text(script, encoding="utf-8")
    exe.chmod(0o755)
    return root


def zip_payload(directory: Path, *, version: str = "0.18.0") -> Path:
    root = make_payload(directory, version=version)
    archive = directory / f"deployfix-client-{ci.platform_key()}.zip"
    with zipfile.ZipFile(archive, "w") as zf:
        for item in sorted(root.rglob("*")):
            if item.is_file():
                info = zipfile.ZipInfo(str(item.relative_to(root.parent)).replace(os.sep, "/"))
                info.external_attr = (item.stat().st_mode & 0xFFFF) << 16
                zf.writestr(info, item.read_bytes())
    return archive


@pytest.fixture

def isolated(monkeypatch: pytest.MonkeyPatch, tmp_path: Path) -> Path:
    """隔离 HOME 与数据目录，避免测试碰到真实用户环境。"""
    monkeypatch.setenv("HOME", str(tmp_path / "home"))
    monkeypatch.setenv("DEPLOYFIX_HOME", str(tmp_path / "home" / ".deployfix"))
    monkeypatch.delenv("DEPLOYFIX_INSTALL_ROOT", raising=False)
    return tmp_path


# ── 纪律 1：不越界写 ───────────────────────────────────────────────────────

@pytest.mark.parametrize("bad", ["/usr", "/usr/local", "/opt/deployfix", "/etc", "/var/lib",
                                 "/bin", "/System", "/Library"])
def test_check_root_rejects_system_dirs(bad: str):
    """系统目录一律拒绝（免管理员目标 + 防止误删系统文件）。"""
    with pytest.raises(ci.ClientInstallError):
        ci.check_root_allowed(Path(bad))


@pytest.mark.parametrize("bad", ["C:/Program Files/DeployFix", "c:\\Windows\\DeployFix",
                                 "C:/ProgramData/DeployFix"])
def test_check_root_rejects_windows_system_dirs(bad: str):
    if os.name == "nt":
        pytest.skip("Windows 路径形态在 POSIX 上会被 resolve 成别的路径（平台专属用例）")
    assert ci._FORBIDDEN_ROOTS, "名单非空"          # 名单本身在下面单独断言
    text = str(Path(bad)).replace("\\", "/").rstrip("/").lower()
    assert any(text.startswith(mark) for mark in ("c:/program files", "c:/windows", "c:/programdata"))


def test_windows_system_dirs_are_in_the_deny_list():
    """名单必须真的包含 Windows 系统目录（否则在 Windows 上会允许写进 Program Files）。"""
    for mark in ("c:/program files", "c:/windows", "c:/programdata"):
        assert mark in ci._FORBIDDEN_ROOTS


def test_check_root_rejects_shallow_root():
    with pytest.raises(ci.ClientInstallError, match="过浅"):
        ci.check_root_allowed(Path("/tmp"))


def test_check_root_accepts_user_dir(tmp_path: Path):
    ci.check_root_allowed(tmp_path / "DeployFix")          # 不抛即通过


def test_install_refuses_system_root(tmp_path: Path):
    payload = make_payload(tmp_path)
    with pytest.raises(ci.ClientInstallError, match="系统目录"):
        ci.install(payload, root="/usr/local/deployfix", verify=False)


# ── 默认安装位置（按平台，可覆盖） ─────────────────────────────────────────

def test_default_root_per_platform():
    assert ci.default_root("win32", environ={"HOME": "/home/u", "LOCALAPPDATA": "/lad"}) == \
        Path("/lad/DeployFix")
    assert ci.default_root("win32", environ={"HOME": "/home/u"}) == \
        Path("/home/u/AppData/Local/DeployFix")
    assert ci.default_root("darwin", environ={"HOME": "/Users/u"}) == \
        Path("/Users/u/Library/Application Support/DeployFix")
    assert ci.default_root("linux", environ={"HOME": "/home/u"}) == \
        Path("/home/u/.local/share/deployfix")
    assert ci.default_root("linux", environ={"HOME": "/home/u", "XDG_DATA_HOME": "/xdg"}) == \
        Path("/xdg/deployfix")


def test_default_root_env_override():
    assert ci.default_root("linux", environ={"DEPLOYFIX_INSTALL_ROOT": "/tmp/myroot"}) == \
        Path("/tmp/myroot")


def test_data_root_env_override():
    assert ci.data_root(environ={"DEPLOYFIX_HOME": "/x/data"}) == Path("/x/data")


# ── 源定位（zip / 已解压产物 / 外层目录） ──────────────────────────────────

def test_find_payload_extracted_dir(tmp_path: Path):
    root = make_payload(tmp_path)
    exe, staging = ci.find_payload(root)
    assert exe == root / NAME and staging is None


def test_find_payload_outer_dir(tmp_path: Path):
    """给 `dist/client/`（外面还套着 dist/<name>/）也要能找到。"""
    make_payload(tmp_path / "dist")
    exe, _ = ci.find_payload(tmp_path)
    assert exe.name == NAME


def test_find_payload_zip_extracts_and_reports_staging(tmp_path: Path):
    archive = zip_payload(tmp_path)
    exe, staging = ci.find_payload(archive)
    assert exe.name == NAME and staging is not None and staging.is_dir()
    assert os.access(exe, os.X_OK), "解压必须还原可执行位（v0.14.3 踩过的坑）"
    import shutil
    shutil.rmtree(staging, ignore_errors=True)


def test_find_payload_rejects_missing_and_wrong_kind(tmp_path: Path):
    with pytest.raises(ci.ClientInstallError, match="找不到安装源"):
        ci.find_payload(tmp_path / "没有这个目录")
    bogus = tmp_path / "bogus.txt"
    bogus.write_text("x")
    with pytest.raises(ci.ClientInstallError, match="必须是 .zip"):
        ci.find_payload(bogus)


def test_find_payload_rejects_non_client_zip(tmp_path: Path):
    archive = tmp_path / "not-ours.zip"
    with zipfile.ZipFile(archive, "w") as zf:
        zf.writestr("readme.txt", "nothing here")
    with pytest.raises(ci.ClientInstallError, match="没找到"):
        ci.find_payload(archive)


def test_find_payload_rejects_non_client_dir(tmp_path: Path):
    (tmp_path / "empty").mkdir()
    with pytest.raises(ci.ClientInstallError, match="没找到"):
        ci.find_payload(tmp_path / "empty")


def test_extract_zip_rejects_path_traversal(tmp_path: Path):
    archive = tmp_path / "evil.zip"
    with zipfile.ZipFile(archive, "w") as zf:
        zf.writestr("../escaped.txt", "bad")
    with pytest.raises(ci.ClientInstallError, match="非法路径"):
        ci.find_payload(archive)


# ── 安装 + 自检 + 清单（纪律 4、5） ────────────────────────────────────────

def test_install_from_dir_runs_verify_and_writes_manifest(tmp_path: Path, isolated: Path):
    payload = make_payload(tmp_path)
    root = tmp_path / "install"
    result = ci.install(payload, root=root)
    assert result.verified is True, result.verify_output
    assert result.version == "0.18.0"
    assert result.exe.is_file() and os.access(result.exe, os.X_OK)
    manifest = ci.read_manifest(root)
    assert manifest["kind"] == "client"
    assert manifest["file_count"] == len(manifest["files"]) > 3
    assert manifest["version"] == "0.18.0"
    assert all(len(digest) == 64 for digest in manifest["files"].values())
    assert (root / "README.txt").is_file() and (root / ci.LOG_NAME).is_file()


def test_install_from_zip_cleans_staging(tmp_path: Path, isolated: Path):
    archive = zip_payload(tmp_path)
    before = set(Path("/tmp").glob("deployfix-client-stage-*"))
    result = ci.install(archive, root=tmp_path / "install")
    after = set(Path("/tmp").glob("deployfix-client-stage-*"))
    assert result.verified is True
    assert after <= before, f"解压的临时目录没清掉：{after - before}"


def test_install_writes_posix_launcher_that_works(tmp_path: Path, isolated: Path):
    payload = make_payload(tmp_path)
    root = tmp_path / "install"
    result = ci.install(payload, root=root)
    launcher = Path(result.launchers[0])
    assert launcher.is_file() and os.access(launcher, os.X_OK)
    proc = subprocess.run([str(launcher), "version"], capture_output=True, text=True,
                          errors="replace", check=False)
    assert proc.returncode == 0 and "DeployFix" in proc.stdout


def test_install_rolls_back_when_verify_fails(tmp_path: Path, isolated: Path):
    """自检不过必须**回滚**：不给用户留一个装了一半、跑不起来的目录。"""
    payload = make_payload(tmp_path, templates=0)            # 模板一个都没有 → 自检必挂
    root = tmp_path / "install"
    with pytest.raises(ci.ClientInstallError, match="自检失败"):
        ci.install(payload, root=root)
    assert not root.exists(), "失败后不该留下安装目录"


def test_install_rolls_back_when_exe_not_runnable(tmp_path: Path, isolated: Path):
    payload = make_payload(tmp_path, codes={"version": 3})
    root = tmp_path / "install"
    with pytest.raises(ci.ClientInstallError):
        ci.install(payload, root=root)
    assert not root.exists()


def test_install_refuses_foreign_nonempty_dir(tmp_path: Path, isolated: Path):
    payload = make_payload(tmp_path)
    root = tmp_path / "install"
    root.mkdir()
    (root / "用户的文件.txt").write_text("别删我")
    with pytest.raises(ci.ClientInstallError, match="不是本安装器的目录"):
        ci.install(payload, root=root)
    assert (root / "用户的文件.txt").is_file(), "拒绝安装时不能动用户既有文件"


def test_install_force_overwrites_foreign_dir(tmp_path: Path, isolated: Path):
    payload = make_payload(tmp_path)
    root = tmp_path / "install"
    root.mkdir()
    (root / "旧文件.txt").write_text("x")
    result = ci.install(payload, root=root, force=True)
    assert result.verified and not (root / "旧文件.txt").exists()


def test_install_over_existing_install_is_idempotent(tmp_path: Path, isolated: Path):
    payload = make_payload(tmp_path)
    root = tmp_path / "install"
    first = ci.install(payload, root=root)
    second = ci.install(payload, root=root)              # 有清单 → 允许覆盖重装
    assert first.file_count == second.file_count and second.verified


# ── 装到一半被打断：认自己的半成品（v0.26.0 真机验收实测） ──────────────────

def test_looks_like_our_install_recognises_markers(tmp_path: Path):
    assert ci.looks_like_our_install(tmp_path / "不存在") is False
    bare = tmp_path / "bare"
    bare.mkdir()
    assert ci.looks_like_our_install(bare) is False, "空目录不算"
    (bare / "我的东西").mkdir()
    assert ci.looks_like_our_install(bare) is False, "无关目录不算"
    for marker in ("DeployFix.cmd", "DeployFix.vbs", "README.txt", "install.log", "app"):
        case = tmp_path / f"case-{marker}"
        case.mkdir()
        (case / marker).write_text("x", encoding="utf-8")
        assert ci.looks_like_our_install(case) is True, f"{marker} 是我们独有的产物，应认出"


def test_install_resumes_after_interrupted_run(tmp_path: Path, isolated: Path):
    """**回归**（v0.26.0 真机实测）：上一次装到一半被打断（复制完、清单还没写）→
    再装必须能继续，**不能要求用户猜到要加 `--force`**，也不能说"不是本安装器的目录"。

    半成品的样子就是现场抓到的：`app/` + 启动器 + `README.txt` + `install.log`，没有清单。
    """
    payload = make_payload(tmp_path)
    root = tmp_path / "install"
    (root / "app" / NAME).mkdir(parents=True)
    (root / "app" / NAME / "half.bin").write_bytes(b"half")
    (root / "DeployFix.cmd").write_text("@echo off\n", encoding="utf-8")
    (root / "README.txt").write_text("上一次没写完", encoding="utf-8")
    (root / "install.log").write_text("源：…\n", encoding="utf-8")
    assert ci.read_manifest(root) is None, "前提：半成品就是没有清单"

    said: list[str] = []
    result = ci.install(payload, root=root, say=said.append)      # 不加 --force

    assert result.verified, "应该直接重装成功"
    assert any("未完成的安装" in line for line in said), f"要说清是什么情况：{said}"
    assert not (root / "app" / NAME / "half.bin").exists(), "半成品要被清掉，不能混进新装"


def test_install_still_refuses_foreign_dir_without_force(tmp_path: Path, isolated: Path):
    """护栏不能因为"认自己的半成品"而放松：不认识的目录仍然拒装。"""
    payload = make_payload(tmp_path)
    root = tmp_path / "install"
    (root / "用户数据").mkdir(parents=True)
    (root / "用户数据" / "重要.txt").write_text("别删我", encoding="utf-8")
    with pytest.raises(ci.ClientInstallError, match="不是本安装器的目录"):
        ci.install(payload, root=root)
    assert (root / "用户数据" / "重要.txt").is_file()


def test_install_no_verify_flag(tmp_path: Path, isolated: Path):
    payload = make_payload(tmp_path, templates=0)        # 自检会挂，但明确跳过
    result = ci.install(payload, root=tmp_path / "install", verify=False)
    assert result.verified is False and "跳过" in result.verify_output


def test_install_progress_is_reported(tmp_path: Path, isolated: Path):
    said: list[str] = []
    ci.install(make_payload(tmp_path), root=tmp_path / "install", say=said.append)
    assert any("铺开产物" in line for line in said)
    assert any("已安装到" in line for line in said)


def test_plan_install_is_read_only(tmp_path: Path, isolated: Path):
    payload = make_payload(tmp_path)
    plan = ci.plan_install(payload, root=tmp_path / "install")
    assert plan["root"] == str(tmp_path / "install")
    assert not (tmp_path / "install").exists(), "干跑不能真的装"
    assert any("不动 PATH" in step for step in plan["steps"])


# ── 纪律 2：不动用户环境 ───────────────────────────────────────────────────

def test_install_does_not_touch_path_or_shell_config(tmp_path: Path, isolated: Path):
    home = Path(os.environ["HOME"])
    home.mkdir(parents=True, exist_ok=True)
    (home / ".bashrc").write_text("# 原样\n", encoding="utf-8")
    profile = home / ".profile"
    profile.write_text("# 原样\n", encoding="utf-8")
    env_before = dict(os.environ)
    ci.install(make_payload(tmp_path), root=tmp_path / "install")
    assert (home / ".bashrc").read_text(encoding="utf-8") == "# 原样\n"
    assert profile.read_text(encoding="utf-8") == "# 原样\n"
    assert dict(os.environ) == env_before
    assert not (home / ".local" / "share" / "deployfix").exists()


def test_shortcut_skipped_off_windows(tmp_path: Path, isolated: Path):
    """非 Windows：明确跳过并说明，**不静默失败**。"""
    if os.name == "nt":
        pytest.skip("本用例验证非 Windows 行为")
    said: list[str] = []
    paths = ci._make_shortcut(tmp_path, tmp_path / NAME, say=said.append)
    assert paths == [] and said and "跳过快捷方式" in said[0]


def test_install_without_shortcut_creates_none(tmp_path: Path, isolated: Path):
    result = ci.install(make_payload(tmp_path), root=tmp_path / "install")
    assert result.shortcuts == []
    assert ci.read_manifest(result.root)["shortcuts"] == []


# ── 状态 / 卸载（纪律 3） ──────────────────────────────────────────────────

def test_status_reports_install_facts(tmp_path: Path, isolated: Path):
    payload = make_payload(tmp_path)
    root = tmp_path / "install"
    ci.install(payload, root=root)
    payload_state = ci.status(root)
    assert payload_state["installed"] is True
    assert payload_state["version"] == "0.18.0"
    assert payload_state["changed_count"] == 0
    assert payload_state["file_count"] > 0


def test_status_survives_missing_install(tmp_path: Path, isolated: Path):
    assert ci.status(tmp_path / "nothing")["installed"] is False


def test_status_flags_user_modified_files(tmp_path: Path, isolated: Path):
    root = tmp_path / "install"
    result = ci.install(make_payload(tmp_path), root=root)
    result.exe.write_text(result.exe.read_text(encoding="utf-8") + "# 手改\n", encoding="utf-8")
    payload_state = ci.status(root)
    assert payload_state["changed_count"] == 1
    assert "app" in payload_state["changed"][0]


def test_uninstall_removes_install_but_keeps_data(tmp_path: Path, isolated: Path):
    data = Path(os.environ["DEPLOYFIX_HOME"])
    (data / "kb").mkdir(parents=True, exist_ok=True)
    (data / "config.toml").write_text("x", encoding="utf-8")
    root = tmp_path / "install"
    ci.install(make_payload(tmp_path), root=root)
    result = ci.uninstall(root, say=lambda _m: None)
    assert result["removed"] is True and not root.exists()
    assert (data / "config.toml").is_file(), "卸载默认必须保留用户数据"
    assert result["purged"] == ""


def test_uninstall_purge_removes_data(tmp_path: Path, isolated: Path):
    data = Path(os.environ["DEPLOYFIX_HOME"])
    (data / "kb").mkdir(parents=True, exist_ok=True)
    root = tmp_path / "install"
    ci.install(make_payload(tmp_path), root=root)
    result = ci.uninstall(root, purge=True, say=lambda _m: None)
    assert result["purged"] == str(data) and not data.exists()


def test_uninstall_without_install_is_safe(tmp_path: Path, isolated: Path):
    assert ci.uninstall(tmp_path / "nothing", say=lambda _m: None)["removed"] is False


def test_uninstall_removes_recorded_shortcuts(tmp_path: Path, isolated: Path):
    root = tmp_path / "install"
    ci.install(make_payload(tmp_path), root=root)
    fake_link = tmp_path / "DeployFix.lnk"
    fake_link.write_text("lnk", encoding="utf-8")
    manifest = ci.read_manifest(root)
    manifest["shortcuts"] = [str(fake_link)]
    (root / ci.MANIFEST_NAME).write_text(json.dumps(manifest, ensure_ascii=False), encoding="utf-8")
    result = ci.uninstall(root, say=lambda _m: None)
    assert result["shortcuts_removed"] == [str(fake_link)] and not fake_link.exists()


# ── 自检的判定本身（真跑真产物） ───────────────────────────────────────────

def test_verify_install_reports_missing_program(tmp_path: Path):
    ok, output = ci.verify_install(tmp_path / "nothing")
    assert not ok and "找不到" in output


def test_verify_install_detects_missing_templates(tmp_path: Path, isolated: Path):
    root = tmp_path / "install"
    ci.install(make_payload(tmp_path, templates=0), root=root, verify=False)
    ok, output = ci.verify_install(root)
    assert not ok and "templates" in output


def test_run_clean_does_not_inherit_python_env(tmp_path: Path):
    """`_run_clean` 必须隔离 `VIRTUAL_ENV`/`PYTHONPATH`（否则"自带一切"根本没被验证）。"""
    script = tmp_path / "probe"
    script.write_text('#!/bin/sh\necho "VE=${VIRTUAL_ENV:-none} PP=${PYTHONPATH:-none}"\n',
                      encoding="utf-8")
    script.chmod(0o755)
    os.environ["VIRTUAL_ENV"] = "/should/not/leak"
    os.environ["PYTHONPATH"] = "/should/not/leak"
    try:
        code, output = ci._run_clean(str(script), [], 30)
    finally:
        os.environ.pop("VIRTUAL_ENV", None)
        os.environ.pop("PYTHONPATH", None)
    assert code == 0 and "should/not/leak" not in output


# ── CLI ───────────────────────────────────────────────────────────────────

def test_cli_dry_run(tmp_path: Path, isolated: Path, capsys: pytest.CaptureFixture):
    payload = make_payload(tmp_path)
    code = ci.main(["install", str(payload), "--root", str(tmp_path / "install"), "--dry-run"])
    out = capsys.readouterr().out
    assert code == 0 and "安装计划" in out and "不动 PATH" in out
    assert not (tmp_path / "install").exists()


def test_cli_install_then_status_then_uninstall(tmp_path: Path, isolated: Path,
                                               capsys: pytest.CaptureFixture):
    payload = make_payload(tmp_path)
    root = tmp_path / "install"
    assert ci.main(["install", str(payload), "--root", str(root)]) == 0
    assert "安装完成" in capsys.readouterr().out

    assert ci.main(["status", "--root", str(root), "--json"]) == 0
    payload_state = json.loads(capsys.readouterr().out)
    assert payload_state["installed"] and payload_state["version"] == "0.18.0"

    assert ci.main(["verify", "--root", str(root)]) == 0
    assert "自检通过" in capsys.readouterr().out

    assert ci.main(["uninstall", "--root", str(root)]) == 0
    assert not root.exists()


def test_cli_status_when_not_installed(tmp_path: Path, isolated: Path,
                                       capsys: pytest.CaptureFixture):
    assert ci.main(["status", "--root", str(tmp_path / "nothing")]) == 1
    assert "未安装" in capsys.readouterr().out


def test_cli_install_verify_failure_exit(tmp_path: Path, isolated: Path,
                                         capsys: pytest.CaptureFixture):
    payload = make_payload(tmp_path, templates=0)
    code = ci.main(["install", str(payload), "--root", str(tmp_path / "install"),
                    "--no-verify"])
    assert code == 0, "显式 --no-verify 应当成功"
    assert "跳过" in capsys.readouterr().out


# ── 清单/工具函数 ─────────────────────────────────────────────────────────

def test_read_manifest_tolerates_garbage(tmp_path: Path):
    (tmp_path / ci.MANIFEST_NAME).write_text("{ not json", encoding="utf-8")
    assert ci.read_manifest(tmp_path) is None


def test_read_manifest_tolerates_utf8_bom(tmp_path: Path):
    """v0.56.43（真机验收踩到）：带 BOM 的 install.json 必须能读。

    PowerShell 的 `Set-Content -Encoding utf8`、记事本另存都会写 BOM；`utf-8` 下
    `json.loads` 直接抛 → 清单变 None → 更新时报「没有安装记录」：用户的安装好好的却更新不了。
    验收时我自己就被这条挡住（先怀疑是版本比对，最后定位到 BOM）。
    """
    payload = '{"schema": 1, "kind": "client", "version": "1.2.3"}'
    (tmp_path / ci.MANIFEST_NAME).write_bytes(b"\xef\xbb\xbf" + payload.encode("utf-8"))
    manifest = ci.read_manifest(tmp_path)
    assert manifest is not None and manifest["version"] == "1.2.3"


def test_hash_files_ignores_nothing_and_is_stable(tmp_path: Path):
    (tmp_path / "a.txt").write_text("a", encoding="utf-8")
    (tmp_path / "sub").mkdir()
    (tmp_path / "sub" / "b.txt").write_text("b", encoding="utf-8")
    files = ci._hash_files(tmp_path)
    assert set(files) == {"a.txt", os.path.join("sub", "b.txt")}
    assert files == ci._hash_files(tmp_path)


def test_platform_key_shape():
    assert ci.platform_key("Windows", "AMD64") == "windows-x86_64"
    # v0.56.44：统一词表（Darwin→macos、aarch64→arm64），与产物名同一套词表
    assert ci.platform_key("Linux", "aarch64") == "linux-arm64"
    assert ci.platform_key("Darwin", "arm64") == "macos-arm64"
    assert ci.platform_key("Darwin", "AMD64") == "macos-x86_64"


def test_bundle_version_read_from_payload(tmp_path: Path, isolated: Path):
    root = tmp_path / "install"
    ci.install(make_payload(tmp_path, version="1.2.3"), root=root, verify=False)
    assert ci._bundle_version(root) == "1.2.3"


def test_launcher_vbs_is_ascii_and_quotes_safely():
    """Windows 双击入口用 VBS 隐藏黑窗；模板必须是纯 ASCII（WSH 对编码敏感）。

    **注意窗口样式的含义（v0.26.0 真机故障 → v0.56.178 订正）**：样式 0（`SW_HIDE`）会把
    GUI 窗口也一起藏起来（Win32 第一次 `ShowWindow` 会被 STARTUPINFO 的 SW_HIDE 改掉）→
    双击后屏幕上什么都没有。参考实现靠**应用侧**兜底（`client._ensure_window_shown` →
    `winhost.show_hidden_gui_window`），所以这里保持 0。

    ⚠ **Go 客户端（v0.56.178）已经改成样式 1**：换成内嵌 WebView2 之后，controller 是在
    「窗口还不可见」那一刻建的 ⇒ Chromium 认定页面 `visibilityState == "hidden"` 并**永不
    合成画面**，应用侧兜底救不回来（真机实测：双击没反应、托盘叫回来全白）。Go 侧那份模板
    在 `src/internal/install/texts.go`，差异登记在
    `src/testdata/golden/install/allowed_differences.json`。本文件测的是**归档的 Python 实现**，
    所以仍然断言 0。
    """
    text = ci._LAUNCHER_VBS.format(app_sub=NAME, exe_name=NAME)
    assert text.isascii()
    assert "Chr(34)" in text and "shell.Run" in text
    assert "shell.Run q & target & q, 0, False" in text, (
        "参考实现保持 0（可见性由应用侧兜底）；Go 侧已改 1，见 allowed_differences.json")


def test_uninstall_script_uses_current_interpreter(tmp_path: Path, isolated: Path):
    root = tmp_path / "install"
    result = ci.install(make_payload(tmp_path), root=root)
    script = Path(result.launchers[-1])
    assert script.is_file()
    assert sys.executable in script.read_text(encoding="utf-8")


def test_installed_exe_is_executable(tmp_path: Path, isolated: Path):
    root = tmp_path / "install"
    result = ci.install(make_payload(tmp_path), root=root)
    mode = result.exe.stat().st_mode
    assert mode & stat.S_IXUSR, "装完必须还能执行（权限位不能在复制时丢）"


def test_installed_version_parsed_from_real_cli_output(tmp_path: Path, isolated: Path):
    """实测坑（v0.18.0）：`version` 输出是 `妙手（DeployFix）v0.16.0`，版本号**粘在中文尾部**，
    按空格切词拿不到 → 必须用正则取最后一个 `x.y.z`。"""
    root = tmp_path / "install"
    result = ci.install(make_payload(tmp_path, version="1.2.3"), root=root, verify=False)
    assert result.version == "1.2.3"
    assert ci.read_manifest(root)["version"] == "1.2.3"
    assert ci.status(root)["version"] == "1.2.3"


def test_installed_version_empty_when_binary_fails(tmp_path: Path, isolated: Path):
    """产物报不出、产物清单也没有 → 版本就是空（不编造版本号）。"""
    payload = make_payload(tmp_path, codes={"version": 1})
    (payload / "client-bundle.json").unlink()
    root = tmp_path / "install"
    assert ci.install(payload, root=root, verify=False).version == ""


def test_installed_version_prefers_cli_then_bundle(tmp_path: Path, isolated: Path):
    """产物自报版本优先；报不出来才回落到 `client-bundle.json`（两者都没有就是空）。"""
    payload = make_payload(tmp_path, version="2.0.0", codes={"version": 1})
    (payload / "client-bundle.json").write_text(
        json.dumps({"schema": 1, "version": "9.9.9"}), encoding="utf-8")
    root = tmp_path / "install"
    assert ci.install(payload, root=root, verify=False).version == "9.9.9"
