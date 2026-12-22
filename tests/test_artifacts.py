"""产物命名与目录标准（v0.56.44）。

**用户报的**：「构建产物命名改标准」。改之前：`dist/client-win43/deployfix-client-windows-x86_64.zip`
（目录名塞版本、**文件名没版本**）、`dist/engine.zip`、`dist/setup/dist/DeployFix-Setup.exe`、
`dist/deb/deployfix_0.56.43_amd64.deb`、`dist/appimage/DeployFix-0.56.43-x86_64.AppImage` ——
五个构建器五套风格，交付物还散落在 `dist/` 各处。

现在一条规则：**`deployfix-<kind>-<platform>-<arch>-<version>.<ext>`**，
交付物去 `dist/artifacts/`、中间产物去 `dist/build/`。这份测试就是那条规则的合同。
"""

from __future__ import annotations

from pathlib import Path

import pytest

from deployfix import artifacts as a


# ── 命名 ──────────────────────────────────────────────────────────────────
@pytest.mark.parametrize("kind,platform,ext,want", [
    ("client", "windows-x86_64", "", "deployfix-client-windows-x86_64-1.2.3.zip"),
    ("client", "linux-x86_64", "", "deployfix-client-linux-x86_64-1.2.3.zip"),
    ("client", "macos-arm64", "", "deployfix-client-macos-arm64-1.2.3.zip"),
    ("setup", "windows-x86_64", "", "deployfix-setup-windows-x86_64-1.2.3.exe"),
    ("engine", "", "", "deployfix-engine-1.2.3.zip"),
    ("client", "linux-x86_64", "deb", "deployfix-client-linux-x86_64-1.2.3.deb"),
    ("client", "linux-x86_64", "AppImage",
     "deployfix-client-linux-x86_64-1.2.3.AppImage"),
])
def test_artifact_name_scheme(kind: str, platform: str, ext: str, want: str):
    assert a.artifact_name(kind, version="1.2.3", platform=platform, ext=ext) == want


def test_version_is_mandatory_and_stripped_of_v():
    """版本一定在名字里（用户就是被"文件名没版本"坑的）；`v1.2.3` 与 `1.2.3` 等价。"""
    assert a.artifact_name("engine", version="v1.2.3") == "deployfix-engine-1.2.3.zip"
    with pytest.raises(a.ArtifactError):
        a.artifact_name("engine", version="")
    with pytest.raises(a.ArtifactError):
        a.artifact_name("client", version="1.2.3", platform="")


def test_unknown_kind_is_rejected():
    with pytest.raises(a.ArtifactError):
        a.artifact_name("tarball", version="1.2.3", platform="linux-x86_64")


# ── 平台词表（统一 + 兼容旧键）─────────────────────────────────────────────
def test_platform_key_vocabulary():
    assert a.platform_key("Windows", "AMD64") == "windows-x86_64"
    assert a.platform_key("Linux", "aarch64") == "linux-arm64"
    assert a.platform_key("Darwin", "arm64") == "macos-arm64"
    assert a.platform_key("Darwin", "x86_64") == "macos-x86_64"
    assert a.arch_key("amd64") == "x86_64" and a.arch_key("aarch64") == "arm64"


def test_legacy_platform_keys_still_resolve():
    """老 install.json / 老 versions.json 里的 `darwin-*`、`*-aarch64` 必须仍然认。"""
    assert a.normalize_platform("darwin-arm64") == "macos-arm64"
    assert a.normalize_platform("linux-aarch64") == "linux-arm64"
    assert "linux-arm64" in a.platform_candidates("linux-aarch64")
    assert "linux-aarch64" in a.platform_candidates("linux-arm64"), "老清单里是旧键，也要能找到"


# ── 目录标准 ──────────────────────────────────────────────────────────────
def test_artifact_path_and_build_dir_layout(tmp_path: Path):
    art = a.artifact_path("client", version="1.2.3", platform="linux-x86_64", root=tmp_path)
    assert art == tmp_path / "dist" / "artifacts" / "deployfix-client-linux-x86_64-1.2.3.zip"
    build = a.build_dir("client", platform="linux-x86_64", root=tmp_path)
    assert build == tmp_path / "dist" / "build" / "client-linux-x86_64"
    assert build.parent.name == "build" and art.parent.name == "artifacts"


def test_artifact_path_is_idempotent_when_given_artifacts_dir(tmp_path: Path):
    """已经给到 `dist/artifacts` 时不叠两层（调用方拿它当默认值用）。"""
    base = tmp_path / "dist" / "artifacts"
    assert a.artifact_path("engine", version="1.2.3", root=base) == \
        base / "deployfix-engine-1.2.3.zip"


def test_find_artifacts_prefers_new_then_falls_back_to_legacy(tmp_path: Path):
    """标准位置优先；老工作区只有 `dist/engine.zip` 时也要能找到（不把老目录一脚踢翻）。"""
    legacy = tmp_path / "dist" / "engine.zip"
    legacy.parent.mkdir(parents=True)
    legacy.write_bytes(b"old")
    assert [p.name for p in a.find_artifacts("engine", root=tmp_path)] == ["engine.zip"]

    new = tmp_path / "dist" / "artifacts" / "deployfix-engine-9.9.9.zip"
    new.parent.mkdir(parents=True)
    new.write_bytes(b"new")
    found = a.find_artifacts("engine", root=tmp_path)
    assert found[0].name == "deployfix-engine-9.9.9.zip", "标准位置优先于老布局"
    assert [p.name for p in a.find_artifacts("engine", root=tmp_path, version="9.9.9")] == \
        ["deployfix-engine-9.9.9.zip"]


def test_summary_is_human_readable():
    info = a.summary()
    assert info["artifacts_dir"] == "dist/artifacts" and info["build_dir"] == "dist/build"
    assert "<kind>" in info["pattern"] and info["platform_key_now"]
