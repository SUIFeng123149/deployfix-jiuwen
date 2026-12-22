"""免管理员安装器单测（v0.14.4 / P1 交付物 2 的逻辑层）。

为什么要有这些测试：安装器是**唯一会大范围改用户磁盘**的东西。它的每条纪律都必须被钉住 ——
不许写到系统目录、不许动 PATH、不许删用户数据、装什么记什么、装完必须验（验不过回滚）。
"""

from __future__ import annotations

import json
import sys
import zipfile
from pathlib import Path

import pytest

from deployfix.installer import (
    InstallError,
    data_root,
    default_root,
    find_runtime,
    install,
    plan_install,
    read_manifest,
    status,
    uninstall,
    verify_install,
)


def _make_bundle(tmp_path: Path, *, version: str = "9.9.9", as_zip: bool = False) -> Path:
    """造一个最小的分发包（结构与 `deployfix.packaging` 产出一致）。"""
    root = tmp_path / "bundle-src" / "engine"
    (root / "app" / "deployfix").mkdir(parents=True)
    (root / "app" / "deployfix" / "__init__.py").write_text(
        f'__version__ = "{version}"\n', encoding="utf-8")
    (root / "site-packages").mkdir(parents=True)
    (root / "site-packages" / "nothing.py").write_text("x = 1\n", encoding="utf-8")
    (root / "engine").write_text("#!/bin/sh\necho engine\n", encoding="utf-8")
    (root / "engine").chmod(0o755)
    (root / "bundle.json").write_text(json.dumps({
        "schema": 1, "version": version, "python_requires": ">=3.10",
        "packages": {}, "tree_sha256": "deadbeef" * 8, "verified": True,
    }, ensure_ascii=False, indent=2), encoding="utf-8")
    if not as_zip:
        return root
    archive = tmp_path / "engine.zip"
    with zipfile.ZipFile(archive, "w") as zf:
        for item in sorted(root.rglob("*")):
            if item.is_file():
                info = zipfile.ZipInfo(str(item.relative_to(root)))
                info.external_attr = (item.stat().st_mode & 0xFFFF) << 16
                zf.writestr(info, item.read_bytes())
    return archive


# ── 路径与"不越界" ─────────────────────────────────────────────────────────

@pytest.mark.parametrize("platform,env,expect", [
    ("win32", {"LOCALAPPDATA": "C:/Users/u/AppData/Local"}, "C:/Users/u/AppData/Local/DeployFix"),
    ("darwin", {}, "Library/Application Support/DeployFix"),
    ("linux", {"XDG_DATA_HOME": "/home/u/.local/share"}, "/home/u/.local/share/deployfix"),
])
def test_default_root_per_platform(platform, env, expect, tmp_path):
    environ = {"HOME": str(tmp_path / "home"), **env}
    root = default_root(platform, environ=environ)
    assert str(root).replace("\\", "/").endswith(expect)


def test_default_root_env_override(tmp_path):
    environ = {"HOME": str(tmp_path), "DEPLOYFIX_INSTALL_ROOT": str(tmp_path / "custom")}
    assert default_root("linux", environ=environ) == tmp_path / "custom"


def test_data_root_is_separate(tmp_path, monkeypatch):
    monkeypatch.setenv("DEPLOYFIX_HOME", str(tmp_path / "data"))
    assert data_root() == tmp_path / "data"


@pytest.mark.parametrize("bad", ["/usr", "/usr/local", "/opt/deployfix", "/etc/x", "/"])
def test_refuses_system_paths(tmp_path, bad):
    """免管理员的底线：绝不往系统目录装（那是需要 root/管理员的地方）。"""
    with pytest.raises(InstallError, match="系统目录|过浅"):
        plan_install(_make_bundle(tmp_path), root=bad)


def test_dry_run_writes_nothing(tmp_path):
    bundle = _make_bundle(tmp_path)
    root = tmp_path / "install"
    plan = plan_install(bundle, root=root)
    assert plan.root == root and plan.runtime
    assert not root.exists(), "--dry-run 不该写任何东西"


# ── 运行时发现 ─────────────────────────────────────────────────────────────

def test_find_runtime_prefers_explicit(tmp_path):
    assert find_runtime(sys.executable).endswith("python3") or Path(find_runtime(sys.executable)).exists()


def test_find_runtime_reports_actionable_error(monkeypatch):
    """完全没有可用 Python 时，错误信息要给出三条明确出路（而不是"找不到 python"）。"""
    monkeypatch.setattr("deployfix.installer._runtime_ok", lambda *_a, **_kw: False)
    with pytest.raises(InstallError) as exc:
        find_runtime("", which=lambda _n: None)
    message = str(exc.value)
    assert "--runtime" in message and "--from-uv" in message


# ── 安装 / 校验 / 状态 / 卸载 ──────────────────────────────────────────────

def test_install_directory_bundle(tmp_path):
    bundle = _make_bundle(tmp_path)
    root = tmp_path / "install"
    manifest = install(bundle, root=root, runtime=sys.executable, verify=False)

    assert (root / "engine" / "app" / "deployfix" / "__init__.py").is_file()
    assert (root / "engine" / "bundle.json").is_file()
    assert (root / "deployfix").is_file() and (root / "deployfix").stat().st_mode & 0o111
    assert (root / "uninstall.sh").is_file()
    assert (root / "README.txt").read_text(encoding="utf-8").count("PATH") >= 1
    assert manifest["version"] == "9.9.9"
    assert manifest["runtime"] == sys.executable
    assert manifest["bundle_tree_sha256"] == "deadbeef" * 8
    assert manifest["file_count"] == len(manifest["files"]) > 0
    # 清单覆盖安装目录里的每个文件（卸载才能按清单核对）
    on_disk = {str(p.relative_to(root)) for p in root.rglob("*") if p.is_file()}
    assert on_disk - {"install.json"} == set(manifest["files"])


def test_install_zip_bundle_preserves_exec_bit(tmp_path):
    """zip 里的可执行位要在安装后保留（否则启动器跑不起来）。"""
    bundle = _make_bundle(tmp_path, as_zip=True)
    root = tmp_path / "install"
    install(bundle, root=root, runtime=sys.executable, verify=False)
    assert (root / "engine" / "engine").stat().st_mode & 0o111


def test_install_rejects_zip_slip(tmp_path):
    archive = tmp_path / "evil.zip"
    with zipfile.ZipFile(archive, "w") as zf:
        zf.writestr("../escape.txt", "pwn")
        zf.writestr("bundle.json", "{}")
    with pytest.raises(InstallError, match="非法路径"):
        install(archive, root=tmp_path / "install", runtime=sys.executable, verify=False)


def test_install_rejects_foreign_directory(tmp_path):
    bundle = _make_bundle(tmp_path)
    root = tmp_path / "install"
    root.mkdir()
    (root / "user-file.txt").write_text("我的东西", encoding="utf-8")
    with pytest.raises(InstallError, match="不是本安装器的目录"):
        install(bundle, root=root, runtime=sys.executable, verify=False)
    assert (root / "user-file.txt").exists(), "拒绝安装时不该动用户文件"
    # 明确 --force 才允许覆盖
    install(bundle, root=root, runtime=sys.executable, verify=False, force=True)
    assert not (root / "user-file.txt").exists()


def test_install_requires_bundle_manifest(tmp_path):
    fake = tmp_path / "fake"
    (fake / "app").mkdir(parents=True)
    with pytest.raises(InstallError, match="bundle.json"):
        install(fake, root=tmp_path / "install", runtime=sys.executable, verify=False)


def test_verify_install_reports_usable(tmp_path, monkeypatch):
    """自检要真跑：这里用真实分发包构建，确认"安装后的引擎能被干净环境拉起"。"""
    import deployfix.packaging as packaging

    bundle = tmp_path / "real-bundle"
    packaging.build_bundle(bundle, verify=False)          # 真实包（含真依赖）
    root = tmp_path / "install"
    install(bundle, root=root, runtime=sys.executable, verify=False)
    ok, output = verify_install(root)
    assert ok, output
    assert "DeployFix" in output


def test_status_reports_missing_and_changed(tmp_path):
    bundle = _make_bundle(tmp_path)
    root = tmp_path / "install"
    install(bundle, root=root, runtime=sys.executable, verify=False)

    assert status(root)["healthy"] is True
    (root / "engine" / "app" / "deployfix" / "__init__.py").unlink()
    (root / "README.txt").write_text("我改过", encoding="utf-8")
    st = status(root)
    assert st["installed"] is True and st["healthy"] is False
    assert "engine/app/deployfix/__init__.py" in st["missing"]
    assert "README.txt" in st["changed"]


def test_status_when_not_installed(tmp_path):
    st = status(tmp_path / "nope")
    assert st["installed"] is False


def test_uninstall_keeps_data_and_is_idempotent(tmp_path, monkeypatch):
    data = tmp_path / "data"
    data.mkdir()
    (data / "sessions.db").write_text("keep me", encoding="utf-8")
    monkeypatch.setenv("DEPLOYFIX_HOME", str(data))

    bundle = _make_bundle(tmp_path)
    root = tmp_path / "install"
    install(bundle, root=root, runtime=sys.executable, verify=False)

    result = uninstall(root)
    assert result["removed"] is True and result["purged"] is False
    assert not root.exists()
    assert (data / "sessions.db").exists(), "默认卸载必须保留用户数据"

    again = uninstall(root)                       # 幂等
    assert again["removed"] is False


def test_uninstall_purge_removes_data(tmp_path, monkeypatch):
    data = tmp_path / "data"
    data.mkdir()
    (data / "kb.db").write_text("x", encoding="utf-8")
    monkeypatch.setenv("DEPLOYFIX_HOME", str(data))

    bundle = _make_bundle(tmp_path)
    root = tmp_path / "install"
    install(bundle, root=root, runtime=sys.executable, verify=False)
    result = uninstall(root, purge=True)
    assert result["purged"] is True
    assert not data.exists()


def test_uninstall_refuses_modified_files_without_force(tmp_path, monkeypatch):
    monkeypatch.setenv("DEPLOYFIX_HOME", str(tmp_path / "data"))
    bundle = _make_bundle(tmp_path)
    root = tmp_path / "install"
    install(bundle, root=root, runtime=sys.executable, verify=False)
    (root / "README.txt").write_text("我改过", encoding="utf-8")
    with pytest.raises(InstallError, match="被修改"):
        uninstall(root)
    assert root.exists()
    uninstall(root, force=True)
    assert not root.exists()


def test_uninstall_refuses_foreign_dir_without_force(tmp_path):
    root = tmp_path / "not-ours"
    root.mkdir()
    (root / "x.txt").write_text("mine", encoding="utf-8")
    with pytest.raises(InstallError, match="不是本安装器装的"):
        uninstall(root)
    assert (root / "x.txt").exists()
    uninstall(root, force=True)
    assert not root.exists()


def test_install_rolls_back_on_verify_failure(tmp_path, monkeypatch):
    """自检失败必须回滚 —— 不给用户留半成品（这是"装完必须验"的意义）。"""
    bundle = _make_bundle(tmp_path)
    root = tmp_path / "install"

    def boom(_root, timeout=120):
        return False, "故意失败"

    monkeypatch.setattr("deployfix.installer.verify_install", boom)
    with pytest.raises(InstallError, match="自检失败"):
        install(bundle, root=root, runtime=sys.executable)
    assert not root.exists(), "自检失败后安装目录必须被清掉"


def test_manifest_records_launcher_and_data_dir(tmp_path, monkeypatch):
    data = tmp_path / "data"
    monkeypatch.setenv("DEPLOYFIX_HOME", str(data))
    bundle = _make_bundle(tmp_path)
    root = tmp_path / "install"
    install(bundle, root=root, runtime=sys.executable, verify=False)
    manifest = read_manifest(root)
    assert manifest["data_dir"] == str(data)
    assert Path(manifest["launcher"]).exists()
    assert manifest["schema"] == 1
