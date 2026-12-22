"""apt 仓库单测（v0.38.0 / P4 第六片）：把 `.deb` 发布成能用 apt 升级的源。

**为什么值得一份**：`apt` 对仓库的格式要求是"错一个字段就整个源不可用"那种严格 ——
`Filename` 必须是相对仓库根的路径、`Size`/`SHA256` 必须与包一致、`Release` 里的
`Packages` 哈希必须对得上（**未签名也要对**，`trusted=yes` 只跳过 GPG）。
这里把纯逻辑钉住；"真 apt 能不能 update / policy / download"由
`_scratch/linux_apt_repo_accept.py` 在本机用**真 apt** 跑（临时目录里跑，不需要 root）。
"""

from __future__ import annotations

import gzip
import hashlib
import shutil
import subprocess
from pathlib import Path

import pytest

from deployfix import linux_package as lp
from deployfix import release_repo as rr

needs_dpkg = pytest.mark.skipif(shutil.which("dpkg-deb") is None,
                                reason="这台机器没有 dpkg-deb")


def _deb(tmp_path: Path, *, version: str = "1.0.0", package: str = "deployfix",
         arch: str = "amd64") -> Path:
    """用**真 dpkg-deb** 造一个最小可用的包（仓库格式对包本身有要求，假的过不去）。"""
    root = tmp_path / f"build-{version}" / "pkg"
    (root / "DEBIAN").mkdir(parents=True)
    (root / "DEBIAN" / "control").write_text(
        f"Package: {package}\nVersion: {version}\nArchitecture: {arch}\n"
        "Maintainer: DeployFix <noreply@example.com>\n"
        "Installed-Size: 12\nSection: utils\nPriority: optional\n"
        "Description: fake package for repo tests\n second line of description\n",
        encoding="utf-8")
    (root / "usr" / "bin").mkdir(parents=True)
    (root / "usr" / "bin" / package).write_text("#!/bin/sh\necho ok\n", encoding="utf-8")
    out = tmp_path / f"{package}_{version}_{arch}.deb"
    subprocess.run(["dpkg-deb", "--build", "--root-owner-group", str(root), str(out)],
                   check=True, capture_output=True)
    return out


# ── 路径与索引条目 ─────────────────────────────────────────────────────────

def test_pool_path_follows_apt_convention():
    assert rr.pool_path("deployfix_1.0.0_amd64.deb") == "pool/main/d/deployfix_1.0.0_amd64.deb"
    assert rr.pool_path("/tmp/x/nginx_1.deb", component="contrib") == \
        "pool/contrib/n/nginx_1.deb"


@needs_dpkg
def test_packages_entry_has_the_required_fields(tmp_path: Path):
    deb = _deb(tmp_path, version="1.2.3")
    entry = rr.packages_entry(deb)
    for line in ("Package: deployfix", "Version: 1.2.3", "Architecture: amd64",
                 "Filename: pool/main/d/deployfix_1.2.3_amd64.deb",
                 f"Size: {deb.stat().st_size}",
                 f"SHA256: {rr.sha256_file(deb)}"):
        assert line in entry, f"索引条目缺 {line!r}\n{entry}"
    assert "Description: fake package for repo tests\n second line of description" in entry, \
        "多行 Description 的续行要以空格开头（apt 的格式要求）"


@needs_dpkg
def test_packages_entry_rejects_non_deb(tmp_path: Path):
    junk = tmp_path / "junk.deb"
    junk.write_bytes(b"not a deb")
    with pytest.raises(rr.RepoError):
        rr.packages_entry(junk)


@needs_dpkg
def test_release_text_lists_all_hashes_without_blank_lines():
    """**真机 + 真 apt 挖出来的格式要求**：哈希段必须紧跟在字段后面（**中间不能有空行**），
    否则 apt 读不到任何哈希、只丢一句 `W: No Hash entry in Release file`，
    然后**完全不校验索引**（本机实测：改坏 Packages.gz 也能 update 成功）。
    参照物是 apt 自己的 `apt-ftparchive release`。
    """
    hashes = {
        "main/binary-amd64/Packages": {"size": 10, "SHA256": "a" * 64, "MD5Sum": "b" * 32,
                                       "SHA1": "e" * 40, "SHA512": "f" * 128},
        "main/binary-amd64/Packages.gz": {"size": 20, "SHA256": "c" * 64, "MD5Sum": "d" * 32,
                                          "SHA1": "1" * 40, "SHA512": "2" * 128},
    }
    text = rr.release_text(suite="stable", component="main", arch="amd64", hashes=hashes)
    assert "Suite: stable" in text and "Architectures: amd64" in text
    for algo in ("MD5Sum:", "SHA1:", "SHA256:", "SHA512:"):
        assert algo in text, f"缺 {algo} 段"
    for digest in ("a" * 64, "c" * 64, "e" * 40, "2" * 128):
        assert digest in text
    assert "\n\n" not in text, "Release 里不许有空行（空行会让 apt 读不到哈希段）"
    assert text.endswith("\n")


def test_clean_index_drops_scanner_diagnostics():
    """**真机撞出来的**：`dpkg-scanpackages` 把 warning/info 写到 **stdout**，
    混进索引里 apt 直接拒绝整个源（`Encountered a section with no Package: header`）。
    """
    raw = ("Package: deployfix\nVersion: 1.0.0\n\n"
           "dpkg-scanpackages: warning: Packages in archive but missing from override file:\n"
           "dpkg-scanpackages: warning:   deployfix\n"
           "dpkg-scanpackages: info: Wrote 1 entries to output Packages file.\n")
    cleaned = rr.clean_index(raw)
    assert cleaned.startswith("Package: deployfix")
    assert "dpkg-scanpackages" not in cleaned
    assert cleaned.endswith("\n")


def test_clean_index_keeps_multiple_packages():
    raw = "Package: a\nVersion: 1\n\nPackage: b\nVersion: 2\n\njunk line\n"
    cleaned = rr.clean_index(raw)
    assert "Package: a" in cleaned and "Package: b" in cleaned and "junk" not in cleaned


@needs_dpkg
@pytest.mark.skipif(shutil.which("dpkg-scanpackages") is None, reason="没有 dpkg-scanpackages")
def test_built_index_has_no_scanner_chatter(tmp_path: Path):
    repo = tmp_path / "repo"
    rr.build_repo([_deb(tmp_path, version="1.0.0")], repo)
    text = (repo / "dists/stable/main/binary-amd64/Packages").read_text(encoding="utf-8")
    assert "dpkg-scanpackages" not in text, "扫描器的诊断信息混进索引会让 apt 整个源不可用"
    assert text.lstrip().startswith("Package: "), "索引必须以 Package: 开头"


@needs_dpkg
def test_guess_arch_refuses_mixed_repos(tmp_path: Path):
    arm = _deb(tmp_path / "arm", arch="arm64")
    amd = _deb(tmp_path / "amd", arch="amd64")
    with pytest.raises(rr.RepoError, match="一种架构"):
        rr.guess_arch([arm, amd])


# ── 真建一个仓库（dpkg-scanpackages 真跑） ────────────────────────────────

@needs_dpkg
@pytest.mark.skipif(shutil.which("dpkg-scanpackages") is None,
                    reason="没有 dpkg-scanpackages")
def test_build_repo_layout_index_and_release(tmp_path: Path):
    deb = _deb(tmp_path, version="2.5.0")
    result = rr.build_repo([deb], tmp_path / "repo")
    assert result.ok and result.arch == "amd64"
    assert result.packages == ["deployfix"] and result.versions == ["2.5.0"]

    root = result.path
    assert (root / "pool/main/d/deployfix_2.5.0_amd64.deb").is_file(), "包要进 pool"
    index = root / "dists/stable/main/binary-amd64/Packages"
    assert index.is_file()
    text = index.read_text(encoding="utf-8")
    assert "Filename: pool/main/d/deployfix_2.5.0_amd64.deb" in text
    assert "SHA256: " in text and "Size: " in text

    gz = root / "dists/stable/main/binary-amd64/Packages.gz"
    assert gzip.decompress(gz.read_bytes()) == index.read_bytes(), "压缩索引要与原索引一致"

    release = (root / "dists/stable/Release").read_text(encoding="utf-8")
    for digest in (hashlib.sha256(index.read_bytes()).hexdigest(),
                   hashlib.sha256(gz.read_bytes()).hexdigest()):
        assert digest in release, "Release 必须列出两个索引的 SHA256"
    assert "Architectures: amd64" in release

    readme = (root / "README.txt").read_text(encoding="utf-8")
    assert "trusted=yes" in readme and "没有 GPG 签名" in readme, \
        "必须如实说明未签名"


@needs_dpkg
@pytest.mark.skipif(shutil.which("dpkg-scanpackages") is None,
                    reason="没有 dpkg-scanpackages")
def test_pool_uses_canonical_debian_name_for_standard_deliverable(tmp_path: Path):
    """交付物叫我们的标准名（带平台/架构词表），进 pool 要改回 Debian 惯例名。

    v0.56.44 起 `.deb` 交付物是 `deployfix-client-linux-x86_64-<版本>.deb`；
    apt 仓库的 pool 是 dpkg/apt 的地盘，里面必须是 `deployfix_<版本>_amd64.deb`，
    并且索引里的 `Filename` 要指向真放进 pool 的那个名字（否则 apt 拉不到包）。
    """
    deb = _deb(tmp_path, version="0.56.44")
    standard = tmp_path / "deployfix-client-linux-x86_64-0.56.44.deb"
    deb.rename(standard)

    assert rr.deb_file_name(standard) == "deployfix_0.56.44_amd64.deb"
    assert rr.pool_path(standard, name=rr.deb_file_name(standard)) == \
        "pool/main/d/deployfix_0.56.44_amd64.deb"

    result = rr.build_repo([standard], tmp_path / "repo")
    root = result.path
    assert (root / "pool/main/d/deployfix_0.56.44_amd64.deb").is_file(), \
        "pool 里要用 Debian 惯例名"
    assert not (root / "pool/main/d/deployfix-client-linux-x86_64-0.56.44.deb").exists(), \
        "交付物的名字不该被原样搬进 pool"
    index = (root / "dists/stable/main/binary-amd64/Packages").read_text(encoding="utf-8")
    assert "Filename: pool/main/d/deployfix_0.56.44_amd64.deb" in index


@needs_dpkg
@pytest.mark.skipif(shutil.which("dpkg-scanpackages") is None, reason="没有 dpkg-scanpackages")
def test_build_repo_is_idempotent_and_drops_stale_versions(tmp_path: Path):
    """同一个目录重复建：旧版本的包不该留着（否则 apt 会看到两个版本）。"""
    old = _deb(tmp_path / "old", version="1.0.0")
    repo = tmp_path / "repo"
    rr.build_repo([old], repo)
    new = _deb(tmp_path / "new", version="2.0.0")
    result = rr.build_repo([new], repo)
    assert result.versions == ["2.0.0"]
    leftovers = sorted(p.name for p in (repo / "pool/main/d").iterdir())
    assert leftovers == ["deployfix_2.0.0_amd64.deb"], f"旧包没清掉：{leftovers}"
    index = (repo / "dists/stable/main/binary-amd64/Packages").read_text(encoding="utf-8")
    assert "Version: 2.0.0" in index and "Version: 1.0.0" not in index


@needs_dpkg
def test_build_repo_requires_existing_debs(tmp_path: Path):
    with pytest.raises(rr.RepoError, match="至少要给一个"):
        rr.build_repo([], tmp_path / "repo")
    with pytest.raises(rr.RepoError, match="找不到包"):
        rr.build_repo([tmp_path / "nope.deb"], tmp_path / "repo")


# ── 自检：哈希对不上要能看出来 ─────────────────────────────────────────────

@needs_dpkg
@pytest.mark.skipif(shutil.which("dpkg-scanpackages") is None, reason="没有 dpkg-scanpackages")
def test_inspect_repo_reports_tampered_index(tmp_path: Path):
    repo = tmp_path / "repo"
    rr.build_repo([_deb(tmp_path, version="3.0.0")], repo)
    assert rr.inspect_repo(repo)["problems"] == []
    index = repo / "dists/stable/main/binary-amd64/Packages"
    index.write_text(index.read_text(encoding="utf-8").replace("Version: 3.0.0",
                                                              "Version: 9.9.9"),
                     encoding="utf-8")
    problems = rr.inspect_repo(repo)["problems"]
    assert problems and "SHA256 与 Release 不符" in problems[0], \
        "改了索引却不更新 Release，必须报出来（apt 就是这么发现被改的）"


def test_inspect_repo_missing_directory_is_graceful(tmp_path: Path):
    payload = rr.inspect_repo(tmp_path / "nope")
    assert payload["exists"] is False and payload["problems"] == []


@needs_dpkg
def test_sources_line_shape(tmp_path: Path):
    result = rr.build_repo([_deb(tmp_path, version="1.0.0")], tmp_path / "repo")
    line = result.sources_line(base="https://example.com/dl/apt")
    assert line == "deb [trusted=yes] https://example.com/dl/apt stable main"


def test_repo_result_to_dict_has_sources_line(tmp_path: Path):
    result = rr.RepoResult(path=tmp_path, arch="amd64", packages=["deployfix"],
                           versions=["1.0.0"])
    payload = result.to_dict()
    assert payload["kind"] == "apt-repo" and payload["signed"] is False
    assert payload["sources_line"].startswith("deb [trusted=yes] ")


_ = lp                                     # 与 linux_package 同侧（包的来源），保持导入面一致
