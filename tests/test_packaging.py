"""引擎分发包构建单测（v0.14.3 / P1 交付物 1）。

为什么要有这些测试：分发包是**安装器与远程 agent 的唯一输入**（P2 的 agent 就是这个 zip）。
构建逻辑踩过的坑必须钉住：
- 依赖闭包**只能来自 uv.lock 的 dependencies**（不小心带上 chromadb/fastembed 就把 97MB 塞回包里）；
- 取文件**必须以 RECORD 为准**（否则命名空间包/多顶层目录会漏）；
- **zip 必须记录可执行位**（实测踩到：解压后 `engine: Permission denied`）。
"""

from __future__ import annotations

import json
import zipfile
from pathlib import Path

import tomli as tomllib  # noqa: F401  （本仓库 3.10 用 tomli；packaging 内部同理）

from deployfix.packaging import (
    build_bundle,
    collect_files,
    package_versions,
    runtime_closure,
    verify_bundle,
    zip_bundle,
)

FAKE_LOCK = """\
[[package]]
name = "deployfix"
version = "9.9.9"
dependencies = [
    { name = "fastapi" },
    { name = "rich" },
]

[package.optional-dependencies]
vector = [
    { name = "chromadb" },
]

[[package]]
name = "fastapi"
version = "1.0.0"
dependencies = [
    { name = "starlette" },
    { name = "pydantic" },
]

[[package]]
name = "starlette"
version = "2.0.0"
dependencies = []

[[package]]
name = "pydantic"
version = "3.0.0"
dependencies = [
    { name = "starlette" },        # 故意造共享依赖 + 环
]

[[package]]
name = "rich"
version = "4.0.0"
dependencies = []

[[package]]
name = "chromadb"
version = "5.0.0"
dependencies = []
"""


def _fake_site(tmp_path: Path) -> Path:
    """造一个最小 site-packages：一个正常包（含 RECORD）+ 一个无 RECORD 的包 + 噪声文件。"""
    site = tmp_path / "site-packages"
    pkg = site / "fastapi"
    pkg.mkdir(parents=True)
    (pkg / "__init__.py").write_text("VERSION = '1.0.0'\n", encoding="utf-8")
    sub = pkg / "sub"
    sub.mkdir()
    (sub / "mod.py").write_text("x = 1\n", encoding="utf-8")
    (pkg / "__pycache__").mkdir()
    (pkg / "__pycache__" / "junk.pyc").write_bytes(b"\x00")
    dist = site / "fastapi-1.0.0.dist-info"
    dist.mkdir()
    (dist / "METADATA").write_text("Name: fastapi\n", encoding="utf-8")
    (dist / "RECORD").write_text(
        "fastapi/__init__.py,sha256=aa,1\n"
        "fastapi/sub/mod.py,sha256=bb,2\n"
        "fastapi/__pycache__/junk.pyc,sha256=cc,3\n"          # 应被跳过
        "../../../bin/fastapi,sha256=dd,4\n"                  # 应被跳过（装到 bin 的脚本）
        "fastapi-1.0.0.dist-info/METADATA,sha256=ee,5\n"
        "fastapi-1.0.0.dist-info/RECORD,,\n",                 # 应被跳过（自指）
        encoding="utf-8")
    # 无 RECORD 的包 → 走兜底
    naive = site / "rich"
    naive.mkdir()
    (naive / "__init__.py").write_text("y = 2\n", encoding="utf-8")
    return site


def _fake_src(tmp_path: Path) -> Path:
    src = tmp_path / "src" / "deployfix"
    (src / "cli").mkdir(parents=True)
    (src / "__init__.py").write_text('__version__ = "9.9.9"\n', encoding="utf-8")
    (src / "__main__.py").write_text("print('ok')\n", encoding="utf-8")
    (src / "cli" / "main.py").write_text("app = None\n", encoding="utf-8")
    (src / "__pycache__").mkdir()
    (src / "__pycache__" / "x.pyc").write_bytes(b"\x00")
    return src


# ── 依赖闭包 ───────────────────────────────────────────────────────────────

def test_runtime_closure_is_transitive_and_excludes_extras(tmp_path):
    lock = tmp_path / "uv.lock"
    lock.write_text(FAKE_LOCK, encoding="utf-8")
    names = runtime_closure(lock)
    assert names == ["fastapi", "pydantic", "rich", "starlette"]      # 传递闭包 + 去重 + 排序
    assert "chromadb" not in names, "可选 extras 绝不能进运行时闭包"
    assert "deployfix" not in names, "根包自身不进依赖列表"


def test_runtime_closure_missing_root(tmp_path):
    lock = tmp_path / "uv.lock"
    lock.write_text("[[package]]\nname = \"other\"\nversion = \"1\"\n", encoding="utf-8")
    try:
        runtime_closure(lock)
    except RuntimeError as exc:
        assert "uv.lock" in str(exc)
    else:
        raise AssertionError("缺少根包时应报错")


def test_package_versions_reads_lock(tmp_path):
    lock = tmp_path / "uv.lock"
    lock.write_text(FAKE_LOCK, encoding="utf-8")
    versions = package_versions(lock, ["fastapi", "rich", "不存在"])
    assert versions == {"fastapi": "1.0.0", "rich": "4.0.0"}


# ── 取文件（RECORD 驱动） ──────────────────────────────────────────────────

def test_collect_files_uses_record_and_skips_noise(tmp_path):
    site = _fake_site(tmp_path)
    files, missing = collect_files(site, ["fastapi"])
    assert set(files) == {"fastapi/__init__.py", "fastapi/sub/mod.py",
                          "fastapi-1.0.0.dist-info/METADATA"}
    assert not missing


def test_collect_files_falls_back_without_record(tmp_path):
    site = _fake_site(tmp_path)
    files, missing = collect_files(site, ["rich"])
    assert set(files) == {"rich/__init__.py"}
    assert not missing


def test_collect_files_reports_missing_package(tmp_path):
    site = _fake_site(tmp_path)
    files, missing = collect_files(site, ["nope"])
    assert files == {} and missing == ["nope"]


# ── 构建 ───────────────────────────────────────────────────────────────────

def test_build_bundle_layout_and_manifest(tmp_path):
    site = _fake_site(tmp_path)
    src = _fake_src(tmp_path)
    lock = tmp_path / "uv.lock"
    lock.write_text(FAKE_LOCK, encoding="utf-8")
    out = tmp_path / "engine"

    manifest = build_bundle(out, lock_path=lock, src_dir=src, site_packages=site,
                            version="9.9.9", verify=False)

    assert (out / "engine").is_file() and (out / "engine").stat().st_mode & 0o111
    assert (out / "engine.cmd").is_file()
    assert (out / "app" / "deployfix" / "__main__.py").is_file()
    assert (out / "site-packages" / "fastapi" / "__init__.py").is_file()
    assert not list((out / "app").rglob("*.pyc")), "不该把 __pycache__ 带进包"
    assert not (out / "site-packages" / "bin").exists(), "不该带 site-packages 之外的脚本"

    assert manifest.version == "9.9.9"
    # 版本表来自锁文件（闭包 4 个包）；但假 site-packages 只装了其中两个 → 缺席要如实记录
    assert manifest.packages == {"fastapi": "1.0.0", "pydantic": "3.0.0",
                                 "rich": "4.0.0", "starlette": "2.0.0"}
    assert manifest.entrypoints["missing_packages"] == "pydantic,starlette"
    assert manifest.file_count > 0 and manifest.size_bytes > 0
    assert len(manifest.tree_sha256) == 64
    assert manifest.verified is False                      # 显式跳过自检

    saved = json.loads((out / "bundle.json").read_text(encoding="utf-8"))
    assert saved["schema"] == 1 and saved["entrypoints"]["posix"] == "engine"
    assert saved["tree_sha256"] == manifest.tree_sha256


def test_engine_cmd_is_crlf_for_windows(tmp_path):
    out = tmp_path / "engine"
    build_bundle(out, lock_path=_write_lock(tmp_path), src_dir=_fake_src(tmp_path),
                 site_packages=_fake_site(tmp_path), verify=False)
    raw = (out / "engine.cmd").read_bytes()
    assert b"\r\n" in raw and b"PYTHONPATH" in raw


def test_zip_bundle_preserves_executable_bit(tmp_path):
    """回归：`ZipFile.write` 不带权限位 → 解压后启动器不可执行（实测踩到 Permission denied）。"""
    out = tmp_path / "engine"
    build_bundle(out, lock_path=_write_lock(tmp_path), src_dir=_fake_src(tmp_path),
                 site_packages=_fake_site(tmp_path), verify=False)
    archive = zip_bundle(out, tmp_path / "engine.zip")
    with zipfile.ZipFile(archive) as zf:
        mode = (zf.getinfo("engine").external_attr >> 16) & 0o777
        names = set(zf.namelist())
    assert mode & 0o111, f"zip 丢了可执行位（{oct(mode)}）"
    assert {"engine", "engine.cmd", "bundle.json"} <= names


def test_verify_bundle_reports_failure_without_raising(tmp_path):
    """自检失败要**返回结论**（安装器据此回滚），而不是抛异常把安装流程打断。"""
    out = tmp_path / "engine"
    build_bundle(out, lock_path=_write_lock(tmp_path), src_dir=_fake_src(tmp_path),
                 site_packages=_fake_site(tmp_path), verify=False)
    ok, output = verify_bundle(out)
    assert ok is False
    assert output                                     # 有可读原因（缺依赖/导入失败）


def _write_lock(tmp_path: Path) -> Path:
    lock = tmp_path / "uv.lock"
    if not lock.exists():
        lock.write_text(FAKE_LOCK, encoding="utf-8")
    return lock
