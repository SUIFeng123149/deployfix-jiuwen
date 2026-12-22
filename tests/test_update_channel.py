"""分平台/分形态更新通道单测（v0.36.0 / P4 第四片）。

**为什么值得一整份**：客户端有三种安装形态（一键装的 zip、dpkg 装的 deb、不安装的 AppImage），
它们的"更新"**根本不是同一件事** —— 搞混的后果很具体：给 AppImage 用户发一个 zip（他不知道往哪放）、
给 dpkg 用户静默 `sudo`（违反 ADR-7）、或者从清单里挑错形态把包装错。

这里钉住四条：

1. **清单 schema 2 是加法**：老客户端读新清单照样拿到默认包；
2. **挑包按形态**：本机是什么形态就拿什么形态，清单没有那种形态就退到默认包；
3. **认形态靠事实**：`$APPIMAGE` / dpkg 数据库 / `install.json`，不靠猜；
4. **AppImage 的"应用"= 换文件**：先验后换、原子替换、失败回滚、至多留一份 `.old`。
"""

from __future__ import annotations

import json
from pathlib import Path

import pytest

from deployfix import release as rel


def _entry(platform: str, fmt: str, *, name: str = "", url: str = "") -> rel.PackageEntry:
    return rel.PackageEntry(platform=platform, url=url or f"https://dl/{name or fmt}",
                            sha256="a" * 64, size_bytes=123, name=name or f"x.{fmt}",
                            format=fmt)


def _multi_format_manifest() -> rel.ReleaseManifest:
    manifest = rel.ReleaseManifest(version="9.9.9", channel="stable")
    manifest.packages["linux-x86_64"] = _entry("linux-x86_64", rel.FORMAT_ZIP,
                                               name="deployfix-client-linux-x86_64.zip")
    manifest.variants["linux-x86_64"] = {
        rel.FORMAT_ZIP: manifest.packages["linux-x86_64"],
        rel.FORMAT_DEB: _entry("linux-x86_64", rel.FORMAT_DEB, name="deployfix_9.9.9_amd64.deb"),
        rel.FORMAT_APPIMAGE: _entry("linux-x86_64", rel.FORMAT_APPIMAGE,
                                    name="deployfix-9.9.9-x86_64.AppImage"),
    }
    return manifest


# ── 清单：schema 2 是加法（老客户端不受影响） ──────────────────────────────

def test_manifest_roundtrip_keeps_all_formats():
    manifest = _multi_format_manifest()
    payload = manifest.to_dict()
    assert payload["schema"] == 2
    assert set(payload["packages"]["linux-x86_64"]["formats"]) == {"zip", "deb", "appimage"}
    back = rel.ReleaseManifest.from_dict(json.loads(json.dumps(payload)))
    assert back.version == "9.9.9"
    assert back.available_formats("linux-x86_64") == ["appimage", "deb", "zip"]
    for fmt in rel.FORMATS:
        chosen = back.package_for("linux-x86_64", fmt)
        assert chosen is not None and chosen.format == fmt


def test_manifest_schema1_still_reads():
    """**老清单（schema 1，没有 formats）必须照读** —— 现场还有 v0.35 的清单在服务端。"""
    old = {"schema": 1, "version": "1.2.3", "channel": "stable",
           "packages": {"linux-x86_64": {"url": "https://dl/a.zip", "sha256": "b" * 64,
                                         "size_bytes": 10, "name": "a.zip"}}}
    manifest = rel.ReleaseManifest.from_dict(old)
    entry = manifest.package_for("linux-x86_64")
    assert entry is not None and entry.url == "https://dl/a.zip"
    assert entry.format == rel.FORMAT_ZIP, "老条目没写 format，按名字认出来是 zip"
    assert manifest.available_formats("linux-x86_64") == ["zip"]
    # 要 appimage 但清单没有 → 退到默认包（不许返回 None 让调用方崩）
    assert manifest.package_for("linux-x86_64", rel.FORMAT_APPIMAGE) is entry


def test_manifest_with_only_formats_still_yields_default():
    """只写了 formats、没写默认包（理论上不该有）→ 取第一个形态当默认，不许崩。"""
    data = {"schema": 2, "version": "2.0.0", "packages": {"linux-x86_64": {"formats": {
        "deb": {"url": "https://dl/a.deb", "sha256": "c" * 64, "name": "a.deb"}}}}}
    manifest = rel.ReleaseManifest.from_dict(data)
    entry = manifest.package_for("linux-x86_64")
    assert entry is not None and entry.format == rel.FORMAT_DEB


def test_update_from_manifest_picks_the_requested_format():
    manifest = _multi_format_manifest()
    info = rel.update_from_manifest(manifest, "0.1.0", "linux-x86_64", rel.FORMAT_APPIMAGE)
    assert info is not None
    assert info.format == rel.FORMAT_APPIMAGE and info.url.endswith(".AppImage")
    default = rel.update_from_manifest(manifest, "0.1.0", "linux-x86_64")
    assert default is not None and default.format == rel.FORMAT_ZIP


def test_format_of_recognises_names():
    assert rel.format_of("a.zip") == rel.FORMAT_ZIP
    assert rel.format_of("deployfix_0.36.0_amd64.deb") == rel.FORMAT_DEB
    assert rel.format_of("deployfix-0.36.0-x86_64.AppImage") == rel.FORMAT_APPIMAGE
    assert rel.format_of("weird.tar.gz") == "", "认不出来就返回空串，别瞎猜"


# ── 发布：三种形态分三步发布，谁也不许冲掉谁 ──────────────────────────────

def test_publish_keeps_every_format_and_zip_is_default(tmp_path: Path):
    out = tmp_path / "release"
    (tmp_path / "deployfix-client-linux-x86_64.zip").write_bytes(b"PK\x03\x04zip")
    (tmp_path / "deployfix_0.36.0_amd64.deb").write_bytes(b"!<arch>\ndeb")
    (tmp_path / "deployfix-0.36.0-x86_64.AppImage").write_bytes(b"\x7fELFapp")
    for name in ("deployfix-client-linux-x86_64.zip", "deployfix_0.36.0_amd64.deb",
                 "deployfix-0.36.0-x86_64.AppImage"):
        rel.publish(tmp_path / name, out, version="0.36.0", platform_key="linux-x86_64",
                    base_url="https://dl")
    manifest = rel.read_manifest(out / rel.MANIFEST_NAME)
    assert manifest.available_formats("linux-x86_64") == ["appimage", "deb", "zip"]
    assert manifest.packages["linux-x86_64"].format == rel.FORMAT_ZIP, "默认包给 zip（最好上手）"
    for fmt in rel.FORMATS:
        entry = manifest.package_for("linux-x86_64", fmt)
        assert entry is not None and entry.sha256 and entry.url.startswith("https://dl/")


def test_publish_unknown_format_rejected(tmp_path: Path):
    (tmp_path / "x.tar.gz").write_bytes(b"x")
    with pytest.raises(ValueError, match="不认识的形态"):
        rel.publish(tmp_path / "x.tar.gz", tmp_path / "out", version="1.0.0",
                    format="tarball")


# ── 认形态：靠事实 ────────────────────────────────────────────────────────

def test_installation_form_appimage_wins(monkeypatch: pytest.MonkeyPatch, tmp_path: Path):
    monkeypatch.setenv("APPIMAGE", "/home/u/Apps/deployfix.AppImage")
    assert rel.installation_form() == rel.FORMAT_APPIMAGE


def test_installation_form_zip_from_install_manifest(monkeypatch: pytest.MonkeyPatch,
                                                     tmp_path: Path):
    monkeypatch.delenv("APPIMAGE", raising=False)
    root = tmp_path / "install"
    root.mkdir()
    (root / "install.json").write_text(json.dumps({"version": "0.36.0"}), encoding="utf-8")
    assert rel.installation_form(root) == rel.FORMAT_ZIP


def test_installation_form_deb_from_dpkg(monkeypatch: pytest.MonkeyPatch, tmp_path: Path):
    monkeypatch.delenv("APPIMAGE", raising=False)
    monkeypatch.setattr(rel, "_dpkg_has_package", lambda name: name == "deployfix")
    assert rel.installation_form(tmp_path / "empty") == rel.FORMAT_DEB


def test_installation_form_unknown_when_source_run(monkeypatch: pytest.MonkeyPatch,
                                                   tmp_path: Path):
    monkeypatch.delenv("APPIMAGE", raising=False)
    monkeypatch.setattr(rel, "_dpkg_has_package", lambda _name: False)
    monkeypatch.setattr(rel, "running_install_root", lambda: None)
    assert rel.installation_form(tmp_path / "empty") == ""


def test_installation_form_finds_its_own_install(monkeypatch: pytest.MonkeyPatch,
                                                tmp_path: Path):
    """**装在自定义 root 里的客户端必须认得出自己**（真机验收撞出来的）。

    `--root` 没给时，此前一律按"平台默认安装位置"算 —— 于是装在
    `--root D:\\Apps\\DeployFix` 里的客户端形态显示为空（明明自己有 `install.json`）。
    修法：先看**自己是从哪装出来的**（`running_install_root()`，从 exe 往上找 `install.json`），
    再看默认位置。
    """
    monkeypatch.delenv("APPIMAGE", raising=False)
    monkeypatch.setattr(rel, "_dpkg_has_package", lambda _name: False)
    custom = tmp_path / "custom-root"
    (custom / "app" / "DeployFix").mkdir(parents=True)
    (custom / "install.json").write_text(json.dumps({"version": "0.36.0"}), encoding="utf-8")
    monkeypatch.setattr(rel, "running_install_root", lambda: custom)
    assert rel.installation_form() == rel.FORMAT_ZIP


def test_running_install_root_walks_up_from_the_executable(tmp_path: Path,
                                                          monkeypatch: pytest.MonkeyPatch):
    """从 `sys.executable` 往上三四层就能撞见 `install.json`（冻结产物的真实布局）。"""
    root = tmp_path / "DeployFix"
    exe = root / "app" / "DeployFix" / "DeployFix"
    exe.parent.mkdir(parents=True)
    exe.write_text("#!/bin/sh\n", encoding="utf-8")
    (root / "install.json").write_text("{}", encoding="utf-8")
    monkeypatch.setattr("sys.executable", str(exe))
    monkeypatch.setattr("sys.argv", [str(exe)])
    assert rel.running_install_root() == root


def test_apply_update_without_root_targets_the_running_install(tmp_path: Path,
                                                              monkeypatch: pytest.MonkeyPatch):
    """`update --apply` 不给 `--root` 时，更新的是**自己那份**安装，不是别处的默认目录。"""
    from deployfix import client_installer as ci

    custom = tmp_path / "custom"
    payload = tmp_path / "payload" / "DeployFix"
    (payload / "_internal").mkdir(parents=True)
    exe = payload / "DeployFix"
    exe.write_text("#!/bin/sh\ncase \"$1\" in\n  version) echo '妙手（DeployFix）v2.0.0' ;;\n"
                   "  templates) echo '[{\"key\":\"a\"},{\"key\":\"b\"}]' ;;\nesac\n",
                   encoding="utf-8")
    exe.chmod(0o755)
    ci.install(payload, root=custom, verify=False)
    monkeypatch.setattr(rel, "running_install_root", lambda: custom)
    result = rel.apply_update(payload)
    assert result.ok, result.error
    assert result.root == str(custom), "没给 --root 时该更新自己那份安装"


# ── AppImage 的"应用" = 换文件（真文件、真换位；探测用注入的 runner） ────────
#
# 这里刻意**不**去 monkeypatch `Path.open` 之类的底层：假 AppImage 就是"ELF 魔数 + 填充"，
# 探测（`<new> version`）用 `runner=` 注入 —— 于是被验的是**我们的编排逻辑**
# （先验后换 / 原子换位 / 失败回滚 / 清垃圾），而"真能跑"由真机验收用真 AppImage 证明。

def _fake_appimage(path: Path, *, size: int = 64) -> Path:
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_bytes(b"\x7fELF" + b"\x00" * max(0, size - 4))
    return path


def _probe(version: str):
    return lambda _argv: (0, f"妙手（DeployFix）v{version}")


def test_apply_appimage_replaces_file_and_cleans_old(tmp_path: Path):
    current = _fake_appimage(tmp_path / "deployfix.AppImage")
    package = _fake_appimage(tmp_path / "download/deployfix-0.37.0.AppImage", size=128)
    result = rel.apply_appimage_update(current, package, expect_version="0.37.0",
                                       runner=_probe("0.37.0"))
    assert result.ok, result.error
    assert result.version_after == "0.37.0"
    assert current.read_bytes() == package.read_bytes(), "换上去的就是新文件本身"
    assert not (tmp_path / "deployfix.AppImage.new").exists()
    assert not (tmp_path / "deployfix.AppImage.old").exists(), "成功后至多留一份 = 零份"
    assert any("自检通过" in step for step in result.steps)


def test_apply_appimage_keeps_previous_old_until_replaced(tmp_path: Path):
    """上一版留下的 `.old` 先被清掉 —— 不然每升级一次就多留 66 MB。"""
    current = _fake_appimage(tmp_path / "deployfix.AppImage")
    stale = tmp_path / "deployfix.AppImage.old"
    stale.write_bytes(b"\x7fELF old one")
    package = _fake_appimage(tmp_path / "p.AppImage")
    result = rel.apply_appimage_update(current, package, runner=_probe("0.37.0"))
    assert result.ok, result.error
    assert not stale.exists()


def test_apply_appimage_keeps_current_when_new_one_is_broken(tmp_path: Path):
    """**先验后换**：新文件跑不起来 → 当前这份一动不动。"""
    current = _fake_appimage(tmp_path / "deployfix.AppImage")
    before = current.read_bytes()
    package = _fake_appimage(tmp_path / "broken.AppImage")
    result = rel.apply_appimage_update(current, package, runner=lambda _argv: (0, "啥也没说"))
    assert result.ok is False and "报不出自己的版本" in result.error
    assert current.read_bytes() == before, "旧文件必须原样"
    assert not (tmp_path / "deployfix.AppImage.new").exists(), "坏文件要清掉，不留垃圾"


def test_apply_appimage_reports_timeout_as_failure(tmp_path: Path):
    import subprocess

    current = _fake_appimage(tmp_path / "deployfix.AppImage")
    before = current.read_bytes()
    package = _fake_appimage(tmp_path / "p.AppImage")

    def boom(_argv):
        raise subprocess.TimeoutExpired(cmd="x", timeout=1)

    result = rel.apply_appimage_update(current, package, runner=boom)
    assert result.ok is False and "跑不起来" in result.error
    assert current.read_bytes() == before


def test_apply_appimage_rejects_version_mismatch(tmp_path: Path):
    current = _fake_appimage(tmp_path / "deployfix.AppImage")
    before = current.read_bytes()
    package = _fake_appimage(tmp_path / "p.AppImage")
    result = rel.apply_appimage_update(current, package, expect_version="0.37.0",
                                       runner=_probe("9.9.9"))
    assert result.ok is False and "不一致" in result.error
    assert current.read_bytes() == before


def test_apply_appimage_rejects_non_elf(tmp_path: Path):
    """非 ELF（比如误把 zip 当 AppImage）→ 直接拒绝，不碰现有文件。"""
    current = _fake_appimage(tmp_path / "deployfix.AppImage")
    before = current.read_bytes()
    package = tmp_path / "actually-a.zip"
    package.write_bytes(b"PK\x03\x04nope")
    result = rel.apply_appimage_update(current, package)
    assert result.ok is False and "不是一个 AppImage" in result.error
    assert current.read_bytes() == before


def test_apply_appimage_missing_current(tmp_path: Path):
    result = rel.apply_appimage_update(tmp_path / "nope.AppImage", tmp_path / "p.AppImage")
    assert result.ok is False and "找不到当前正在用的 AppImage" in result.error


# ── deb 的"应用" = 把命令交给用户（ADR-7：提权永不代跑） ──────────────────

def test_apply_deb_delegates_sudo_instead_of_running_it(tmp_path: Path):
    deb = tmp_path / "deployfix_0.37.0_amd64.deb"
    deb.write_bytes(b"!<arch>\ndebian-binary   1234")
    result = rel.apply_deb_update(deb)
    assert result.ok is False, "没装上就不算 ok"
    assert result.applied is False
    assert result.delegate == f"sudo dpkg -i {deb}", "只给命令"
    assert "ADR-7" in " ".join(result.steps)
    assert "需要你执行" in result.summary()


def test_apply_deb_rejects_non_deb(tmp_path: Path):
    bad = tmp_path / "x.deb"
    bad.write_bytes(b"PK\x03\x04actually a zip")
    result = rel.apply_deb_update(bad)
    assert result.ok is False and "不是一个 .deb" in result.error


def test_cli_update_form_validation_and_dispatch(tmp_path: Path, monkeypatch: pytest.MonkeyPatch):
    """CLI：`--form` 认不出来的值要当场拒绝；`--from` 按包的类型分派到对应那条路。"""
    from typer.testing import CliRunner

    from deployfix.cli import main as cli

    runner = CliRunner()
    bad = runner.invoke(cli.app, ["update", "--from", "x.zip", "--form", "tarball"])
    assert bad.exit_code == 2 and "不认识的形态" in bad.output

    deb = tmp_path / "deployfix_0.37.0_amd64.deb"
    deb.write_bytes(b"!<arch>\ncontent")
    called: dict = {}

    def fake_deb(path, **_kw):
        called["path"] = str(path)
        return rel.UpdateApplyResult(package=str(path), delegate="sudo dpkg -i x")

    monkeypatch.setattr(rel, "apply_deb_update", fake_deb)
    ok = runner.invoke(cli.app, ["update", "--from", str(deb)])
    assert ok.exit_code == 1, "没装上就是非 0（如实）"
    assert called.get("path") == str(deb)
    assert "请执行" in ok.output and "sudo dpkg -i x" in ok.output


def test_cli_update_dispatches_appimage_when_running_as_appimage(tmp_path: Path,
                                                               monkeypatch: pytest.MonkeyPatch):
    """`$APPIMAGE` 在 → `update --download --apply` 走"换文件"那条路（不是改名换位）。"""
    from typer.testing import CliRunner

    from deployfix.cli import main as cli

    current = _fake_appimage(tmp_path / "Apps/deployfix.AppImage")
    package = _fake_appimage(tmp_path / "dl/deployfix-0.37.0.AppImage")
    seen: dict = {}

    def fake_apply(cur, pkg, **kw):
        seen.update(current=str(cur), package=str(pkg), **kw)
        return rel.UpdateApplyResult(package=str(pkg), applied=True, version_after="0.37.0")

    monkeypatch.setenv("APPIMAGE", str(current))
    monkeypatch.setattr(rel, "apply_appimage_update", fake_apply)
    monkeypatch.setattr(cli, "load_config",
                        lambda: {"update": {"manifest_url": "https://dl/v.json"}})
    monkeypatch.setattr(rel, "check_update", lambda config, **kw: rel.UpdateInfo(
        current="0.36.0", available="0.37.0", url="https://dl/p.AppImage",
        format=rel.FORMAT_APPIMAGE, platform="linux-x86_64"))
    monkeypatch.setattr(rel, "download_package",
                        lambda info, target: (package, "已下载并校验"))
    result = CliRunner().invoke(cli.app, ["update", "--force", "--download", "--apply"])
    assert result.exit_code == 0, result.output
    assert seen.get("current") == str(current), "换的必须是正在用的那个文件"
    assert seen.get("expect_version") == "0.37.0"
    assert "本机形态：appimage" in result.output
