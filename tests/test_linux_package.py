"""Linux 安装包（.deb）单测（v0.33.0 / P4 第二片）。

**为什么值得一整份测试**：这是"系统级安装"这条路的全部约定 —— 包元数据、文件落点、
启动器/桌面入口、以及**三条不越界的纪律**（不代装容器后端、不碰用户数据、依赖留空）。
真机验收（真 dpkg-deb 构建 + 解包运行）在 docs/release/client-packaging.md 里；这里把纯逻辑钉住，
外加一条"有 dpkg-deb 就真打一次包"的集成用例。
"""

from __future__ import annotations

import json
import shutil
import stat
import subprocess
from pathlib import Path

import pytest

from deployfix import linux_package as lp


def _fake_artifact(tmp_path: Path, *, version: str = "9.9.9") -> Path:
    artifact = tmp_path / "art" / "DeployFix"
    (artifact / "_internal").mkdir(parents=True)
    exe = artifact / "DeployFix"
    exe.write_text("#!/bin/sh\necho fake\n", encoding="utf-8")
    exe.chmod(0o755)
    (artifact / "_internal" / "lib.dat").write_text("x" * 2048, encoding="utf-8")
    (artifact / "client-bundle.json").write_text(
        json.dumps({"schema": 1, "version": version, "platform": "linux-x86_64"}),
        encoding="utf-8")
    return artifact


# ── 架构与版本号：Debian 的叫法和产物不一样，别混 ──────────────────────────

def test_deb_arch_maps_pyinstaller_names_to_debian():
    """`x86_64 → amd64`、`aarch64 → arm64`（**和 `platform_key()` 的 `linux-x86_64` 不是一回事**）。"""
    assert lp.deb_arch("x86_64") == "amd64"
    assert lp.deb_arch("AMD64") == "amd64"
    assert lp.deb_arch("aarch64") == "arm64"
    assert lp.deb_arch("arm64") == "arm64"
    assert lp.deb_arch("riscv64") == "riscv64"


def test_deb_version_sanitises():
    assert lp.deb_version("0.33.0") == "0.33.0"
    assert lp.deb_version(" 0.33.0 ") == "0.33.0"
    assert lp.deb_version("") == "0.0.0"
    assert lp.deb_version("1.0_beta") == "1.0-beta", "下划线不是合法版本字符"


# ── control：三条纪律都写在这儿 ────────────────────────────────────────────

def test_control_fields_and_discipline():
    text = lp.control_text(version="0.33.0", arch="amd64", installed_kb=12345)
    # 注意空字段（`Depends:` 后面什么都没有）—— 用 `:` 切而不是 `: `，否则会漏掉它
    fields = dict(line.split(":", 1) for line in text.splitlines() if ":" in line)
    fields = {key.strip(): value.strip() for key, value in fields.items()}
    assert fields["Package"] == "deployfix"
    assert fields["Version"] == "0.33.0"
    assert fields["Architecture"] == "amd64"
    assert fields["Installed-Size"] == "12345"
    assert fields["Depends"] == "", "产物自带运行时 → 不留依赖"
    assert "gir1.2-webkit2-4.0" in fields["Suggests"], "GUI 依赖只做 Suggests"
    # **ADR-3**：容器后端绝不进依赖（不代装别人的东西）
    assert "docker" not in text.lower() and "podman" not in text.lower()
    assert "妙手" in fields["Description"]


def test_control_installed_size_is_at_least_one_kib(tmp_path: Path):
    artifact = _fake_artifact(tmp_path)
    tree = lp.staging_tree(artifact, version="9.9.9", arch="amd64")
    control = tree["DEBIAN/control"][1]
    size = int(next(ln for ln in control.splitlines() if ln.startswith("Installed-Size"))
               .split(": ")[1])
    assert size >= 1, "0 不是合法的 Installed-Size"


# ── staging 落点：程序 / 命令行 / 桌面入口 / 文档 ──────────────────────────

def test_staging_tree_layout(tmp_path: Path):
    artifact = _fake_artifact(tmp_path)
    tree = lp.staging_tree(artifact, version="9.9.9", arch="amd64")
    assert set(tree) == {"/opt/deployfix", "/usr/bin/deployfix",
                         "/usr/share/applications/deployfix.desktop",
                         "/usr/share/doc/deployfix/README.txt", "DEBIAN/control"}
    assert tree["/opt/deployfix"][0] == artifact, "整棵产物拷进 /opt/deployfix"


def test_staging_tree_requires_real_artifact(tmp_path: Path):
    empty = tmp_path / "empty"
    empty.mkdir()
    with pytest.raises(lp.PackageError, match="不像 client_packaging 的产物"):
        lp.staging_tree(empty, version="1.0.0", arch="amd64")


def test_launcher_execs_payload_and_forwards_args():
    text = lp.launcher_text()
    assert text.startswith("#!/bin/sh")
    assert 'exec "/opt/deployfix/DeployFix" "$@"' in text, "参数原样转发（脚本友好）"


def test_desktop_entry_content():
    text = lp.desktop_text(version="0.33.0")
    assert "[Desktop Entry]" in text and "Type=Application" in text
    assert "Exec=deployfix" in text, "桌面入口走命令行启动器（同一入口两处用）"
    assert "Name=妙手（DeployFix）" in text
    assert text.endswith("\n")


def test_readme_mentions_data_dir_and_optional_pieces():
    text = lp.readme_text(version="0.33.0")
    assert "~/.deployfix" in text and "卸载不动它" in text
    assert "apt remove deployfix" in text
    assert "ADR-3" in text, "要说清为什么不代装容器后端"
    assert "gir1.2-webkit2-4.0" in text, "GUI 可选件要写明怎么装"


# ── 真打包（有 dpkg-deb 才跑）：元数据 + 清单 + 解出来能执行 ────────────────

pytestmark_dpkg = pytest.mark.skipif(shutil.which("dpkg-deb") is None,
                                     reason="这台机器没有 dpkg-deb（Debian 系打包工具）")


@pytestmark_dpkg
def test_build_deb_real_and_inspect(tmp_path: Path):
    artifact = _fake_artifact(tmp_path)
    result = lp.build_deb(artifact, out_dir=tmp_path / "out")
    assert result.ok and result.path.name == "deployfix_9.9.9_amd64.deb"
    assert result.files >= 6

    info = lp.inspect_deb(result.path)
    assert "Package: deployfix" in info["control"]
    assert "Version: 9.9.9" in info["control"]
    listing = "\n".join(info["files"])
    for expected in ("/opt/deployfix/DeployFix", "/opt/deployfix/_internal/lib.dat",
                     "/usr/bin/deployfix", "/usr/share/applications/deployfix.desktop",
                     "/usr/share/doc/deployfix/README.txt"):
        assert expected in listing, f"包里缺 {expected}"

    extract = tmp_path / "extract"
    subprocess.run(["dpkg-deb", "-x", str(result.path), str(extract)], check=True)
    exe = extract / "opt" / "deployfix" / "DeployFix"
    assert exe.is_file()
    proc = subprocess.run([str(exe)], capture_output=True, text=True, check=False)
    assert proc.returncode == 0 and "fake" in proc.stdout, "解出来的载荷必须真能跑"


@pytestmark_dpkg
def test_build_deb_takes_version_from_bundle(tmp_path: Path):
    artifact = _fake_artifact(tmp_path, version="3.1.4")
    result = lp.build_deb(artifact, out_dir=tmp_path / "out")
    assert result.version == "3.1.4", "版本号缺省从 client-bundle.json 读"
    assert "3.1.4" in result.path.name


@pytestmark_dpkg
def test_build_deb_reports_dpkg_failure(tmp_path: Path):
    artifact = _fake_artifact(tmp_path)

    def failing(argv):
        return 2, "dpkg-deb: error: something broke"

    with pytest.raises(lp.PackageError, match="dpkg-deb 构建失败"):
        lp.build_deb(artifact, out_dir=tmp_path / "out", runner=failing)


def test_inspect_missing_deb_is_graceful(tmp_path: Path):
    if shutil.which("dpkg-deb") is None:
        pytest.skip("没有 dpkg-deb")
    info = lp.inspect_deb(tmp_path / "nope.deb")
    assert info["exists"] is False


# ── 版本号：onedir 产物**不带清单**，得问产物自己 ──────────────────────────

def test_artifact_version_prefers_bundle_manifest(tmp_path: Path):
    artifact = _fake_artifact(tmp_path, version="2.5.0")
    assert lp.artifact_version(artifact) == "2.5.0"


def test_artifact_version_asks_the_binary_when_no_manifest(tmp_path: Path):
    """**回归（v0.33.0 实测）**：onedir 产物根目录只有 `DeployFix` + `_internal/`，**没有**
    `client-bundle.json` —— 只读清单会把版本算成 `0.0.0`（真机就是这么打包出来的）。
    正确做法：跑产物自己的 `version`，用正则取版本（输出是 `妙手（DeployFix）v0.31.1`，
    版本号**粘在中文尾部**，按空格切词拿不到 —— client_installer 在 v0.18.0 踩过同一个坑）。
    """
    artifact = _fake_artifact(tmp_path)
    (artifact / "client-bundle.json").unlink()
    calls: list[list[str]] = []

    def fake(argv):
        calls.append(list(argv))
        return 0, "妙手（DeployFix）v7.7.7\n"

    assert lp.artifact_version(artifact, runner=fake) == "7.7.7"
    assert calls and calls[0][-1] == "version", "要问产物自己"
    assert calls[0][0].endswith("DeployFix")


def test_artifact_version_empty_when_unavailable(tmp_path: Path):
    empty = tmp_path / "nope"
    empty.mkdir()
    assert lp.artifact_version(empty) == "", "认不出来就返回空串（调用方回落 0.0.0 并如实显示）"


@pytestmark_dpkg
def test_build_deb_asks_artifact_for_version(tmp_path: Path):
    artifact = _fake_artifact(tmp_path)
    (artifact / "client-bundle.json").unlink()
    (artifact / "DeployFix").write_text("#!/bin/sh\necho 妙手（DeployFix）v4.2.0\n",
                                        encoding="utf-8")
    (artifact / "DeployFix").chmod(0o755)
    result = lp.build_deb(artifact, out_dir=tmp_path / "out")
    assert result.version == "4.2.0" and "4.2.0" in result.path.name
    assert "Version: 4.2.0" in lp.inspect_deb(result.path)["control"]


# ── 权限：dpkg-deb 对 DEBIAN 目录有硬要求（Windows 挂载盘上 chmod 无效） ────

def test_sane_permissions_check_reports_windows_mount_problem(tmp_path: Path):
    control = tmp_path / "DEBIAN"
    control.mkdir()
    control.chmod(0o777)
    if stat.S_IMODE(control.stat().st_mode) != 0o777:
        pytest.skip("这台机器上 chmod 生效（不是 Windows 挂载盘），构造不出 0777")
    with pytest.raises(lp.PackageError, match="权限不可控"):
        lp._assert_sane_permissions(control)


@pytestmark_dpkg
def test_build_deb_stages_outside_out_dir_and_copies_result(tmp_path: Path):
    """**回归（v0.33.0 实测）**：staging 不能放在 `out_dir` 里 —— 仓库常在 Windows 挂载盘
    （`/mnt/d`）上，那里 **chmod 无效、目录恒为 0777**，而 `dpkg-deb` 要求 `DEBIAN` 在
    0755..0775，于是会报 `control directory has bad permissions 777`。

    修法：staging 默认走**系统临时目录**（POSIX 权限），成品 `.deb` 再拷回 `out_dir`。
    这条测试钉住"成品在 out_dir、staging 不在 out_dir"。
    """
    artifact = _fake_artifact(tmp_path)
    out = tmp_path / "out"
    result = lp.build_deb(artifact, out_dir=out)
    assert result.path.parent == out and result.path.is_file()
    assert [p.name for p in out.iterdir()] == [result.path.name], \
        "out_dir 里只该有成品（staging 不许留在那儿）"
    assert "POSIX 权限目录" in " ".join(result.steps), "步骤里要说清 staging 在哪"


# ── AppImage（v0.35.0 / P4 第三片）─────────────────────────────────────────
#
# 这一片的约定比 .deb 多两条"真机才知道"的：
#   ① 运行时要去网上取 runtime —— **sha256 钉死在代码里**，不匹配就不用；
#   ② AppDir 里的权限必须**按角色归一化**（仓库在 Windows 挂载盘上恒 777，
#      第一版把图标也打成了可执行）；
#   ③ AppRun 必须**先解包到缓存再跑** —— AppImage 是 FUSE 只读挂载，主进程一退挂载就没了，
#      而我们的引擎是脱离父进程的常驻子进程：真机实测"pid 还在、HTTP 不通"。

def test_appimage_arch_uses_runtime_names():
    """`amd64 → x86_64`、`arm64 → aarch64`（和 `.deb` 的命名正好相反，别混）。"""
    assert lp.appimage_arch("x86_64") == "x86_64"
    assert lp.appimage_arch("amd64") == "x86_64"
    assert lp.appimage_arch("arm64") == "aarch64"
    assert lp.appimage_arch("aarch64") == "aarch64"
    with pytest.raises(lp.PackageError, match="runtime 只有"):
        lp.appimage_arch("riscv64")


def test_runtime_hash_is_pinned_per_arch():
    """runtime 的 sha256 **钉在代码里**（它从网上来、还要被执行）。"""
    assert set(lp.APPIMAGE_RUNTIME_SHA256) == {"x86_64", "aarch64"}
    for digest in lp.APPIMAGE_RUNTIME_SHA256.values():
        assert len(digest) == 64 and digest == digest.lower()
    assert lp.runtime_url("x86_64").endswith("/runtime-x86_64")


def test_fetch_runtime_verifies_hash_and_caches(tmp_path: Path):
    """下载的字节必须与钉死的哈希一致；一致才落缓存，第二次不再联网。"""
    payload = b"fake-runtime-bytes" * 100
    digest = __import__("hashlib").sha256(payload).hexdigest()
    calls: list[str] = []

    def fetcher(url: str, _timeout: float) -> bytes:
        calls.append(url)
        return payload

    got = lp.fetch_runtime(arch="x86_64", cache_dir=tmp_path, expected_sha256=digest,
                           fetcher=fetcher)
    assert got.read_bytes() == payload
    assert len(calls) == 1
    again = lp.fetch_runtime(arch="x86_64", cache_dir=tmp_path, expected_sha256=digest,
                             fetcher=fetcher)
    assert again == got and len(calls) == 1, "缓存命中后不该再联网"


def test_fetch_runtime_rejects_wrong_hash(tmp_path: Path):
    with pytest.raises(lp.PackageError, match="sha256 不匹配"):
        lp.fetch_runtime(arch="x86_64", cache_dir=tmp_path, expected_sha256="a" * 64,
                         fetcher=lambda _u, _t: b"something else")


def test_fetch_runtime_failure_lists_offline_ways_out(tmp_path: Path):
    """到 GitHub 的网络会被掐（本机实测过 SSL EOF / 读超时）：失败信息里要给**离线出路**，
    而不是只丢一个超时。"""
    def boom(_url: str, _timeout: float) -> bytes:
        raise TimeoutError("read timed out")

    with pytest.raises(lp.PackageError) as excinfo:
        lp.fetch_runtime(arch="x86_64", cache_dir=tmp_path, expected_sha256="b" * 64,
                         fetcher=boom, attempts=2)
    message = str(excinfo.value)
    assert "--runtime" in message and "缓存" in message


def test_apprun_unpacks_to_cache_before_exec():
    """AppRun 必须**先解包到缓存**再 exec（FUSE 挂载会在主进程退出后消失，
    跑在挂载点里的常驻引擎会变成"活着但不干活"）。"""
    text = lp.apprun_text()
    assert "appimage-run" in text, "要有稳定的解包缓存目录"
    assert 'cp -a "$SRC/." "$TMP/"' in text, "整份载荷都要复制过去"
    assert text.rstrip().endswith(f'exec "$DEST/{lp.EXE_NAME}" "$@"'), "最后 exec 缓存里的程序"
    assert "md5sum" in text, "缓存键要按载荷指纹（不是路径，AppImage 路径会变）"
    assert 'for old in "$CACHE"/*; do [ "$old" = "$DEST" ] || rm -rf "$old"; done' in text, \
        "只留当前版本那一份解包（否则每升级一次多 200MB）"


def test_appimage_desktop_entry_content():
    text = lp.appimage_desktop_text(version="1.2.3")
    assert text.startswith("[Desktop Entry]")
    assert "Exec=AppRun" in text
    assert f"Icon={lp.PACKAGE_NAME}" in text
    assert "X-AppImage-Version=1.2.3" in text
    assert "Terminal=false" in text


def test_appdir_tree_layout(tmp_path: Path):
    artifact = _fake_artifact(tmp_path)
    icon = tmp_path / "icon.png"
    icon.write_bytes(b"\x89PNG\r\n\x1a\n")
    tree = lp.appdir_tree(artifact, version="9.9.9", icon=icon)
    assert set(tree) == {"AppRun", f"{lp.PACKAGE_NAME}.desktop", f"{lp.PACKAGE_NAME}.png",
                         ".DirIcon", lp.APPDIR_PAYLOAD}
    payload_src, _ = tree[lp.APPDIR_PAYLOAD]
    assert payload_src == artifact.resolve(), "载荷整棵拷过去（目录语义，不是逐文件 key）"
    assert tree["AppRun"][0] is None
    assert tree[f"{lp.PACKAGE_NAME}.png"][0] == icon


def test_appdir_tree_without_icon_is_allowed(tmp_path: Path):
    """没有图标也能打（图标是体验，不是正确性）—— 但清单里就别写图标项。"""
    tree = lp.appdir_tree(_fake_artifact(tmp_path), version="1.0.0")
    assert f"{lp.PACKAGE_NAME}.png" not in tree and ".DirIcon" not in tree


def test_appdir_tree_requires_artifact(tmp_path: Path):
    empty = tmp_path / "empty"
    empty.mkdir()
    with pytest.raises(lp.PackageError, match="没有 DeployFix"):
        lp.appdir_tree(empty, version="1.0.0")


def test_normalize_modes_marks_only_program_executable(tmp_path: Path):
    """**回归（真机清单）**：第一版按"源文件有没有执行位"判，于是在 Windows 挂载盘上
    （所有文件都是 777）**连图标都被打成可执行**。改成按角色判：只有程序 0755。"""
    root = tmp_path / "AppDir"
    (root / "opt/deployfix/_internal").mkdir(parents=True)
    for path in (root / "AppRun", root / "opt/deployfix" / lp.EXE_NAME):
        path.write_text("#!/bin/sh\n", encoding="utf-8")
    (root / "deployfix.png").write_bytes(b"\x89PNG")
    (root / ".DirIcon").write_bytes(b"\x89PNG")
    (root / "opt/deployfix/_internal/lib.so").write_bytes(b"binary")
    for path in root.rglob("*"):
        path.chmod(0o777)                                  # 模拟挂载盘：处处 777
    changed = lp._normalize_modes(root)
    assert changed > 0
    assert stat.S_IMODE((root / "AppRun").stat().st_mode) == 0o755
    assert stat.S_IMODE((root / "opt/deployfix" / lp.EXE_NAME).stat().st_mode) == 0o755
    for rel in ("deployfix.png", ".DirIcon", "opt/deployfix/_internal/lib.so"):
        assert stat.S_IMODE((root / rel).stat().st_mode) == 0o644, f"{rel} 不该可执行"
    assert stat.S_IMODE((root / "opt/deployfix/_internal").stat().st_mode) == 0o755


def test_appimage_offset_points_at_squashfs(tmp_path: Path):
    """偏移 = runtime ELF 的末尾（少了它 unsquashfs 直接报 superblock 错）。"""
    import struct

    image = tmp_path / "img"
    header = bytearray(64)
    header[0:4] = b"\x7fELF"
    header[4] = 2                                          # ELF64
    struct.pack_into("<Q", header, 0x28, 0x100)            # e_shoff
    struct.pack_into("<HH", header, 0x3A, 64, 3)           # e_shentsize / e_shnum
    image.write_bytes(bytes(header))
    assert lp.appimage_offset(image) == 0x100 + 64 * 3
    (tmp_path / "notelf").write_bytes(b"nope")
    with pytest.raises(lp.PackageError, match="不是 ELF"):
        lp.appimage_offset(tmp_path / "notelf")


def _fake_runtime(path: Path) -> Path:
    """一个**结构正确**的最小 ELF64 头（不是真 runtime，只用来验拼装与偏移）。

    头里把节表放在文件末尾（e_shoff=64、e_shnum=0）→ 偏移正好等于文件大小，
    于是"载荷紧跟 runtime"这条能被逐字节断言。
    """
    import struct

    header = bytearray(64)
    header[0:4] = b"\x7fELF"
    header[4] = 2                                          # ELF64
    struct.pack_into("<Q", header, 0x28, 64)               # e_shoff
    struct.pack_into("<HH", header, 0x3A, 64, 0)           # e_shentsize / e_shnum
    path.write_bytes(bytes(header))
    return path


pytestmark_squashfs = pytest.mark.skipif(
    shutil.which("mksquashfs") is None or shutil.which("unsquashfs") is None,
    reason="这台机器没有 squashfs-tools")


@pytestmark_squashfs
def test_build_appimage_real_and_inspect(tmp_path: Path):
    """真打一次：squashfs 真产出 → `unsquashfs -o <offset> -ll` 能看到清单与权限。"""
    artifact = _fake_artifact(tmp_path)
    icon = tmp_path / "icon.png"
    icon.write_bytes(b"\x89PNG\r\n\x1a\n")
    runtime = _fake_runtime(tmp_path / "runtime")
    result = lp.build_appimage(artifact, out_dir=tmp_path / "out", version="9.9.9",
                               icon=icon, runtime=runtime, allow_unpinned_runtime=True)
    assert result.ok and result.path.name == f"deployfix-9.9.9-{lp.appimage_arch()}.AppImage"
    assert result.files >= 5

    info = lp.inspect_appimage(result.path)
    assert info["elf"] is True
    assert info["offset"] == runtime.stat().st_size, "偏移应当正好是 runtime 的大小"
    names = set(info["files"])
    for expected in ("AppRun", f"{lp.PACKAGE_NAME}.desktop", f"{lp.PACKAGE_NAME}.png",
                     ".DirIcon", f"{lp.APPDIR_PAYLOAD}/{lp.EXE_NAME}",
                     f"{lp.APPDIR_PAYLOAD}/_internal/lib.dat"):
        assert expected in names, f"镜像里缺 {expected}"
    assert info["modes"]["AppRun"] == "-rwxr-xr-x"
    assert info["modes"][f"{lp.APPDIR_PAYLOAD}/{lp.EXE_NAME}"] == "-rwxr-xr-x"
    assert info["modes"][f"{lp.PACKAGE_NAME}.png"] == "-rw-r--r--", "图标不该可执行"
    assert not any(m == "-rwxrwxrwx" for m in info["modes"].values()), "不许有 0777"


@pytestmark_squashfs
def test_build_appimage_without_runtime_reports_where_to_get_it(tmp_path: Path,
                                                               monkeypatch: pytest.MonkeyPatch):
    """不给 runtime 又下不到（本机就是这种网络）→ 错误里要给出可执行的下一步。"""
    def boom(_url: str, _timeout: float) -> bytes:
        raise TimeoutError("SSL_read: unexpected eof while reading")

    monkeypatch.setattr(lp, "runtime_cache_dir", lambda: tmp_path / "cache")
    monkeypatch.setattr(lp, "_http_get_bytes", boom)
    with pytest.raises(lp.PackageError) as excinfo:
        lp.build_appimage(_fake_artifact(tmp_path), out_dir=tmp_path / "o", version="1.0.0")
    message = str(excinfo.value)
    assert "下载 AppImage runtime 失败" in message
    assert "SSL_read" in message and "--runtime" in message
