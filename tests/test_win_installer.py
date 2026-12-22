"""Windows 一键安装器（Setup.exe + winget 清单）单测（v0.37.0 / P4 第五片）。

**为什么值得一份**：这是"普通用户拿到一个文件就能装"的那条路，也是 winget 能装能卸的前提。
能在 Linux 上钉住的都钉在这里（参数解析、清单内容、spec 生成、失败路径、
"不许在导入期碰 Windows 专属模块"），**真机行为**（静默装/卸、ARP 条目、winget 校验与安装）
由 `_scratch/win_setup_accept.py` 在真 Windows 上跑。
"""

from __future__ import annotations

import ast
import hashlib
import json
import zipfile
from pathlib import Path

import pytest

from deployfix import win_installer as wi
from deployfix import win_setup as ws

SRC = Path(wi.__file__).resolve().parent


# ── 入口参数：winget 会塞 /S 这种 MSI 风格开关 ─────────────────────────────

def test_parse_args_accepts_every_silent_spelling():
    for flag in ("/S", "/s", "--silent", "-s", "/quiet", "/qn"):
        parsed = ws.parse_args([flag])
        assert parsed["silent"] is True, f"{flag} 应当被当成静默"


def test_parse_args_root_and_uninstall():
    assert ws.parse_args(["--root", "D:/Apps"])["root"] == "D:/Apps"
    assert ws.parse_args(["--root=D:/Apps"])["root"] == "D:/Apps"
    parsed = ws.parse_args(["/S", "--uninstall", "--purge", "--json", "r.json"])
    assert parsed["uninstall"] and parsed["purge"] and parsed["json"] == "r.json"
    assert parsed["root"] == "" and parsed["silent"] is True


def test_parse_args_ignores_unknown_flags():
    parsed = ws.parse_args(["--whatever", "/S"])
    assert parsed["silent"] is True and parsed["uninstall"] is False


# ── 平台纪律：导入期不许碰 Windows 专属模块 ────────────────────────────────

def test_no_top_level_windows_only_imports():
    """`winreg`/`ctypes.windll` 之类只能在**函数里**按需导入。

    理由：这个模块在 Linux 上也要能 import（测试、文档生成、CI 都能跑），
    顶层 `import winreg` 会直接 ImportError 把整条链带崩 —— 本项目在别处踩过同类坑。
    """
    for name in ("win_setup.py", "win_installer.py"):
        tree = ast.parse((SRC / name).read_text(encoding="utf-8"))
        top_level: list[str] = []
        for node in tree.body:
            if isinstance(node, ast.Import):
                top_level += [alias.name for alias in node.names]
            elif isinstance(node, ast.ImportFrom) and node.module:
                top_level.append(node.module)
        assert "winreg" not in top_level, f"{name} 顶层不该 import winreg"
        assert not any(m.startswith("ctypes") for m in top_level), f"{name} 顶层不该 import ctypes"


def test_arp_helpers_are_noop_off_windows():
    """非 Windows 上注册/注销都返回 False（不抛）—— Linux 上跑测试才不会炸。"""
    assert ws.register_arp(Path("/tmp/nowhere")) is False
    assert ws.unregister_arp() is False


# ── spec：onefile + 内嵌产物 zip + 入口是 win_setup ────────────────────────

def test_render_setup_spec_is_onefile_with_payload(tmp_path: Path):
    payload = tmp_path / "deployfix-client-windows-x86_64.zip"
    payload.write_bytes(b"PK\x03\x04fake")
    text = wi.render_setup_spec(payload, name="DeployFix-Setup.exe",
                                icon="/tmp/icon.ico")
    compile(text, "setup.spec", "exec")                 # spec 就是 Python
    assert f"(r'{payload}', '.')" in text, "产物 zip 必须作为数据文件打进去"
    # v0.56.18：安装器有图形界面了 —— 双击不该弹黑框（窗口程序），
    # 所以 tkinter 必须**不被排除**（它是 CPython 自带的，裸机也能跑）
    assert "console=False" in text, "GUI 安装器应当是窗口程序（不弹控制台）"
    assert "'tkinter'" not in text.split("excludes=")[1].split("]")[0], "不能排除 tkinter"
    assert "'deployfix.win_setup_gui'" in text, "GUI 模块要进 hiddenimports（动态导入）"
    assert "deployfix.win_setup" in text and "deployfix.client_installer" in text
    assert "icon=r'/tmp/icon.ico'" in text
    assert "COLLECT(" not in text, "onefile 不该有 COLLECT"
    assert "win_setup.py" in text and "win_setup" in text


def test_render_setup_spec_without_icon():
    text = wi.render_setup_spec(Path("/tmp/x.zip"))
    assert "icon=" not in text


# ── 构建失败路径（真构建只能在 Windows 上做） ───────────────────────────────

def test_build_setup_refuses_off_windows(tmp_path: Path):
    zip_path = tmp_path / "p.zip"
    zip_path.write_bytes(b"PK\x03\x04")
    with pytest.raises(wi.SetupBuildError, match="只能在 Windows 上构建"):
        wi.build_setup(zip_path, out_dir=tmp_path / "out")


def test_build_setup_requires_existing_zip(tmp_path: Path):
    with pytest.raises(wi.SetupBuildError, match="产物 zip 不存在"):
        wi.build_setup(tmp_path / "nope.zip", out_dir=tmp_path / "out")


def test_version_from_zip_reads_bundle_then_filename(tmp_path: Path):
    with_bundle = tmp_path / "deployfix-client-windows-x86_64.zip"
    with zipfile.ZipFile(with_bundle, "w") as zf:
        zf.writestr("DeployFix/client-bundle.json",
                    json.dumps({"schema": 1, "version": "1.2.3"}))
    assert wi._version_from_zip(with_bundle) == "1.2.3"

    plain = tmp_path / "deployfix-client-9.9.9-x86_64.zip"
    with zipfile.ZipFile(plain, "w") as zf:
        zf.writestr("DeployFix/DeployFix.exe", b"MZ")
    assert wi._version_from_zip(plain) == "9.9.9"


# ── 构建侧与安装器侧的"引擎包名字"契约（v0.56.44 真机验收抓到的不一致） ─────

def test_installer_finds_standard_named_engine_bundle(tmp_path: Path, monkeypatch):
    """安装器肚子里（`_MEIPASS`）的引擎包，名字是构建侧的标准名。

    v0.56.44 真机验收抓到的真 bug：构建侧嵌入 `deployfix-engine-<版本>.zip`，
    而安装器只认 `engine.zip`/`deployfix-engine.zip` → 装完报「引擎分发包：不在安装根」，
    远程部署首次推送就少了开箱即用的包（本地部署看不出来）。
    """
    from deployfix import win_setup as ws

    meipass = tmp_path / "_MEI123"
    meipass.mkdir()
    standard = meipass / "deployfix-engine-0.56.44.zip"
    standard.write_bytes(b"PK\x03\x04 engine")
    monkeypatch.setattr(ws.sys, "_MEIPASS", str(meipass), raising=False)
    assert ws.bundled_engine_zip() == standard

    # 多个版本时取版本号最大的（不是字典序里最大的）
    newer = meipass / "deployfix-engine-0.56.9.zip"
    newer.write_bytes(b"PK\x03\x04 newer")
    assert ws.bundled_engine_zip() == standard, "0.56.44 > 0.56.9（数字比较，不是字符串）"

    # 老名字仍然认（老工作区/老安装器产物）
    legacy_dir = tmp_path / "_MEIlegacy"
    legacy_dir.mkdir()
    legacy = legacy_dir / "engine.zip"
    legacy.write_bytes(b"PK\x03\x04 legacy")
    monkeypatch.setattr(ws.sys, "_MEIPASS", str(legacy_dir), raising=False)
    assert ws.bundled_engine_zip() == legacy

    empty = tmp_path / "_MEInone"
    empty.mkdir()
    monkeypatch.setattr(ws.sys, "_MEIPASS", str(empty), raising=False)
    assert ws.bundled_engine_zip() is None


# ── winget 清单 ───────────────────────────────────────────────────────────

def _setup_exe(tmp_path: Path) -> Path:
    exe = tmp_path / wi.SETUP_NAME
    exe.write_bytes(b"MZ" + b"\x00" * 200)
    return exe


def test_winget_manifests_three_files_and_key_fields(tmp_path: Path):
    exe = _setup_exe(tmp_path)
    files = wi.winget_manifests(exe, version="0.37.0",
                                url="https://example.com/dl/DeployFix-Setup.exe",
                                out_dir=tmp_path / "winget")
    assert set(files) == {"version", "installer", "locale"}
    assert files["version"].name == f"{wi.PACKAGE_IDENTIFIER}.yaml"
    assert files["installer"].name == f"{wi.PACKAGE_IDENTIFIER}.installer.yaml"
    assert files["locale"].name == f"{wi.PACKAGE_IDENTIFIER}.locale.en-US.yaml"

    version_text = files["version"].read_text(encoding="utf-8")
    assert "PackageVersion: 0.37.0" in version_text
    assert "ManifestType: version" in version_text

    installer_text = files["installer"].read_text(encoding="utf-8")
    assert "InstallerType: exe" in installer_text, "onedir 产物只能走 exe 安装器"
    assert "Scope: user" in installer_text, "免管理员（ADR-7）"
    assert "Silent: /S" in installer_text
    assert "https://example.com/dl/DeployFix-Setup.exe" in installer_text
    digest = hashlib.sha256(exe.read_bytes()).hexdigest().upper()
    assert f"InstallerSha256: {digest}" in installer_text
    assert f"DisplayName: {wi.ARP_DISPLAY_NAME}" in installer_text, \
        "AppsAndFeaturesEntries 的名字必须与安装器注册的一致（winget 卸载靠它找）"
    assert "Architecture: x64" in installer_text

    locale_text = files["locale"].read_text(encoding="utf-8")
    assert "PackageLocale: en-US" in locale_text
    assert "License: MIT" in locale_text


def test_winget_manifest_identifier_is_overridable(tmp_path: Path):
    files = wi.winget_manifests(_setup_exe(tmp_path), version="1.0.0",
                                url="https://e/x.exe", out_dir=tmp_path / "w",
                                identifier="Acme.Tool", publisher="Acme")
    assert files["installer"].name == "Acme.Tool.installer.yaml"
    text = files["installer"].read_text(encoding="utf-8")
    assert "PackageIdentifier: Acme.Tool" in text
    assert "Publisher: Acme" in text


def test_winget_manifests_require_setup_exe(tmp_path: Path):
    with pytest.raises(wi.SetupBuildError, match="安装器不存在"):
        wi.winget_manifests(tmp_path / "nope.exe", version="1.0.0", url="https://e/x.exe",
                            out_dir=tmp_path / "w")


def test_validate_and_install_report_missing_winget(monkeypatch: pytest.MonkeyPatch,
                                                    tmp_path: Path):
    """本机没有 winget 时**不许假装验过**（返回 False + 说明）。"""
    import shutil as _shutil

    monkeypatch.setattr(_shutil, "which", lambda _name: None)
    ok, note = wi.validate_manifest(tmp_path)
    assert ok is False and "winget" in note
    ok, note = wi.install_from_manifest(tmp_path)
    assert ok is False and "winget" in note


# ── 结果落地（静默安装看不到 stdout，验收靠这个文件） ──────────────────────

def test_write_result_writes_json(tmp_path: Path):
    target = tmp_path / "out" / "result.json"
    ws._write_result({"json": str(target)}, {"action": "install", "ok": True})
    assert json.loads(target.read_text(encoding="utf-8"))["ok"] is True


def test_write_result_is_silent_without_target(tmp_path: Path):
    ws._write_result({}, {"action": "install"})                # 不抛就行
    ws._write_result({"json": str(tmp_path / "nope" / "x" / "r.json")}, {})   # 目录建不出来也不炸


def test_payload_zip_returns_none_when_nothing_embedded(tmp_path: Path,
                                                        monkeypatch: pytest.MonkeyPatch):
    monkeypatch.setattr(ws.sys, "_MEIPASS", str(tmp_path), raising=False)
    assert ws.payload_zip() is None
    with zipfile.ZipFile(tmp_path / "deployfix-client-windows-x86_64.zip", "w") as zf:
        zf.writestr("DeployFix/DeployFix.exe", b"MZ")
    assert ws.payload_zip() is not None


def test_payload_zip_skips_pyinstallers_own_archive(tmp_path: Path,
                                                    monkeypatch: pytest.MonkeyPatch):
    """**真机验收撞出来的**：onefile 解包出来的 `_MEIPASS` 里本来就有 `base_library.zip`
    （PyInstaller 的标准库归档），按 `*.zip` 排序第一个就是它 —— 拿它去装会得到
    `base_library.zip 里没找到 DeployFix`（报错完全指不到病因）。

    所以先按我们的命名找，再确认"里面真有 DeployFix.exe"。
    """
    base = tmp_path / "meipass"
    base.mkdir()
    with zipfile.ZipFile(base / "base_library.zip", "w") as zf:
        zf.writestr("base64.pyc", b"\x00")
    with zipfile.ZipFile(base / "deployfix-client-windows-x86_64.zip", "w") as zf:
        zf.writestr("DeployFix/DeployFix.exe", b"MZ")
    monkeypatch.setattr(ws.sys, "_MEIPASS", str(base), raising=False)
    chosen = ws.payload_zip()
    assert chosen is not None and chosen.name.startswith("deployfix-client-"), \
        "不能挑到 PyInstaller 自己的 base_library.zip"


def test_payload_zip_ignores_zips_without_our_exe(tmp_path: Path,
                                                  monkeypatch: pytest.MonkeyPatch):
    base = tmp_path / "meipass2"
    base.mkdir()
    with zipfile.ZipFile(base / "deployfix-client-windows-x86_64.zip", "w") as zf:
        zf.writestr("readme.txt", b"not a payload")
    monkeypatch.setattr(ws.sys, "_MEIPASS", str(base), raising=False)
    assert ws.payload_zip() is None, "看起来像我们的包但里面没有 exe → 不该认"


# ── 卸载脚本：冻结产物不许再写 `-m`（v0.37.0 修的真 bug） ──────────────────

def test_batch_scripts_are_ascii_only(tmp_path: Path):
    """**真机撞出来的**：`.cmd` 里的中文注释会被 cmd.exe 按 OEM 代码页读成乱码，
    乱码字节里可能蹦出 `&`/`|` 这类分隔符 → cmd 把那半行当命令跑，
    报"不是内部或外部命令"（卸载脚本 v0.37.0 就这么坏过一次）。所以批处理一律纯 ASCII。
    """
    from deployfix import client_installer as ci

    exe = tmp_path / "app" / "DeployFix" / "DeployFix.exe"
    exe.parent.mkdir(parents=True)
    exe.write_text("MZ", encoding="utf-8")
    scripts = [ci._write_uninstall_script(tmp_path, None)]
    launcher_dir = tmp_path / "l"
    launcher_dir.mkdir(parents=True, exist_ok=True)
    scripts += ci._write_launchers(launcher_dir, exe)
    for script in scripts:
        if script.suffix != ".cmd":
            continue
        raw = script.read_bytes()
        assert all(byte < 128 for byte in raw), f"{script.name} 里有非 ASCII 字节（会乱码）"


def test_uninstall_script_uses_installed_exe_when_frozen(tmp_path: Path,
                                                         monkeypatch: pytest.MonkeyPatch):
    """**真机探针挖出来的**：冻结产物**忽略 `-m`**。

    `"<冻结 exe>" -m deployfix.client_installer uninstall` 会报 `No such option: -m`，
    **什么都不做**、退出码还是 0（假成功）—— 用户点"卸载"发现程序还在。
    修法：冻结安装时脚本改调**装好的那个 exe 自己的命令** `uninstall-client`。
    """
    from deployfix import client_installer as ci

    exe = tmp_path / "app" / "DeployFix" / "DeployFix.exe"
    exe.parent.mkdir(parents=True)
    exe.write_text("MZ", encoding="utf-8")
    monkeypatch.setattr(ci.sys, "frozen", True, raising=False)
    monkeypatch.setattr(ci.sys, "executable", str(exe))
    script = ci._write_uninstall_script(tmp_path, exe)
    text = script.read_text(encoding="utf-8")
    if script.suffix == ".cmd":
        assert "uninstall-client" in text and "-m deployfix.client_installer" not in text
        assert "%DIR%" in text and "%*" in text
        # `%~dp0` 末尾一定带反斜杠：不剥掉的话 `--root "D:\Apps\"` 会把引号转义掉
        # → 参数里多一个引号、路径对不上，卸载报"未安装"（真机实测）
        assert 'if "%DIR:~-1%"=="\\" set "DIR=%DIR:~0,-1%"' in text, "必须剥掉末尾反斜杠"
        # 脚本自己就在被删的目录里：cmd 回头读不到批处理会报错并以 1 退出 →
        # 先把自己复制到 %TEMP% 再跑，由那份副本收尾（真机实测）
        assert "--deployfix-temp-copy" in text and 'copy /y "%~f0" "%TEMP%' in text
        assert 'rd /s /q "%DIR%"' in text, "副本负责把剩下的删干净"
    else:
        assert "uninstall-client" in text and "-m deployfix.client_installer" not in text
        assert '"$DIR"' in text and '"$@"' in text
        assert 'rm -rf "$DIR"' in text, "exe 退出后由脚本把剩下的删干净"
        assert "exit $rc" in text, "退出码必须是 exe 的退出码"


def test_uninstall_script_uses_module_when_source(tmp_path: Path,
                                                  monkeypatch: pytest.MonkeyPatch):
    """源码运行时维持原样：用当前解释器 `-m` 调回来（开发者/测试路径）。"""
    from deployfix import client_installer as ci

    monkeypatch.delattr(ci.sys, "frozen", raising=False)
    monkeypatch.setattr(ci.sys, "executable", "/usr/bin/python3")
    script = ci._write_uninstall_script(tmp_path, None)
    text = script.read_text(encoding="utf-8")
    assert "-m deployfix.client_installer uninstall" in text
    assert "/usr/bin/python3" in text
