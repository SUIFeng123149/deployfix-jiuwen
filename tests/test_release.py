"""发布与更新通道单测（v0.17.0 / P1 交付物 3）：版本比较、清单、检查节流、包校验。

**关键取舍**：更新检查是"网络 + 启动路径"上的代码，最容易把产品搞坏
（卡启动、误报、装错包）。所以这里**全部不碰网络**（`fetcher` 注入），
但覆盖真文件（真 zip 算真 sha256）—— 校验逻辑骗不得。
"""

from __future__ import annotations

import json
import zipfile
from pathlib import Path

import pytest

from deployfix import release as rel


@pytest.fixture
def home(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> Path:
    """隔离数据目录：update.json 落 tmp_path。"""
    from deployfix import config as cfg

    monkeypatch.setattr(cfg, "APP_DIR", tmp_path)
    monkeypatch.setenv("DEPLOYFIX_HOME", str(tmp_path))
    return tmp_path


def _manifest(version: str = "9.9.9", *, platform_key: str = "linux-x86_64",
              sha256: str = "a" * 64, min_version: str = "", notes: str = "") -> dict:
    return {
        "schema": 1, "version": version, "channel": "stable",
        "released_at": "2026-01-01T00:00:00Z", "base_url": "https://dl.example.com",
        "packages": {platform_key: {"url": f"https://dl.example.com/deployfix-{version}.zip",
                                    "sha256": sha256, "size_bytes": 123, "file_count": 10}},
        **({"min_version": min_version} if min_version else {}),
        **({"notes": notes} if notes else {}),
    }


def _config(url: str = "https://dl.example.com/versions.json", **update) -> dict:
    return {"update": {"manifest_url": url, "enabled": True, **update}}


# ── 版本比较（字符串比较会踩 0.9 vs 0.10） ────────────────────────────────

def test_parse_version_handles_prefix_and_suffix():
    assert rel.parse_version("1.2.3") == (1, 2, 3)
    assert rel.parse_version("v0.16.0") == (0, 16, 0)
    assert rel.parse_version("1.2.0-rc1") == (1, 2, 0)
    assert rel.parse_version("") == ()
    assert rel.parse_version("abc") == ()


def test_is_newer_compares_numerically_not_lexically():
    assert rel.is_newer("0.10.0", "0.9.0"), "0.10 比 0.9 新（字符串比较会判反）"
    assert rel.is_newer("1.0.0", "0.99.99")
    assert not rel.is_newer("0.16.0", "0.16.0")
    assert not rel.is_newer("0.15.9", "0.16.0")
    assert not rel.is_newer("", "0.16.0"), "解析不出来就当作没有更新（保守）"


def test_is_newer_handles_shorter_tuples():
    assert rel.is_newer("1.2", "1.1.9")
    assert not rel.is_newer("1.2", "1.2.0"), "1.2 == 1.2.0"


# ── 清单读写的形状 ────────────────────────────────────────────────────────

def test_manifest_roundtrip(tmp_path: Path):
    manifest = rel.ReleaseManifest.from_dict(_manifest())
    path = rel.write_manifest(manifest, tmp_path / rel.MANIFEST_NAME)
    again = rel.read_manifest(path)
    assert again.version == "9.9.9"
    assert again.package_for("linux-x86_64").sha256 == "a" * 64
    assert json.loads(path.read_text(encoding="utf-8"))["schema"] == rel.MANIFEST_SCHEMA


def test_package_for_falls_back_to_same_os():
    """清单写 `windows` 而客户端是 `windows-x86_64`（或反之）也要能取到包。"""
    manifest = rel.ReleaseManifest.from_dict(_manifest(platform_key="windows"))
    assert manifest.package_for("windows-x86_64") is not None
    assert manifest.package_for("linux-x86_64") is None


def test_update_from_manifest_pure():
    manifest = rel.ReleaseManifest.from_dict(_manifest(min_version="0.17.0"))
    info = rel.update_from_manifest(manifest, "0.16.0", "linux-x86_64")
    assert info is not None
    assert info.available == "9.9.9" and info.required is True
    assert info.sha256 == "a" * 64 and info.size_bytes == 123
    assert rel.update_from_manifest(manifest, "9.9.9", "linux-x86_64") is None
    assert "9.9.9" in info.summary()


def test_update_required_false_when_min_version_not_set():
    manifest = rel.ReleaseManifest.from_dict(_manifest())
    info = rel.update_from_manifest(manifest, "0.16.0", "linux-x86_64")
    assert info is not None and info.required is False


def test_update_for_unknown_platform_still_reports_version():
    """没有本平台的包也要提醒（URL 空 → 由调用方决定怎么处理，但别装作没更新）。"""
    manifest = rel.ReleaseManifest.from_dict(_manifest(platform_key="darwin-arm64"))
    info = rel.update_from_manifest(manifest, "0.16.0", "linux-x86_64")
    assert info is not None and info.url == ""


# ── 更新检查：节流 / 失败静默 / 开关 ──────────────────────────────────────

def test_check_update_returns_info_and_writes_state(home: Path):
    calls: list[str] = []

    def fetcher(url: str, timeout: float) -> str:
        calls.append(url)
        return json.dumps(_manifest())

    info = rel.check_update(_config(), current="0.16.0", platform_key="linux-x86_64",
                            fetcher=fetcher)
    assert info is not None and info.available == "9.9.9"
    assert calls == ["https://dl.example.com/versions.json"]
    state = rel.last_check(_config())
    assert state["latest"] == "9.9.9" and state["update"]["available"] == "9.9.9"


def test_check_update_throttles_within_ttl(home: Path):
    calls: list[str] = []

    def fetcher(url: str, timeout: float) -> str:
        calls.append(url)
        return json.dumps(_manifest())

    first = rel.check_update(_config(), current="0.16.0", platform_key="linux-x86_64",
                             fetcher=fetcher)
    second = rel.check_update(_config(), current="0.16.0", platform_key="linux-x86_64",
                              fetcher=fetcher)
    assert first is not None and second is not None
    assert len(calls) == 1, "TTL 内不该重复请求（双击两次不该发两个请求）"
    forced = rel.check_update(_config(), current="0.16.0", platform_key="linux-x86_64",
                              fetcher=fetcher, force=True)
    assert forced is not None and len(calls) == 2


def test_check_update_caches_negative_result(home: Path):
    calls: list[str] = []

    def fetcher(url: str, timeout: float) -> str:
        calls.append(url)
        return json.dumps(_manifest(version="0.1.0"))

    assert rel.check_update(_config(), current="0.16.0", platform_key="linux-x86_64",
                            fetcher=fetcher) is None
    assert rel.check_update(_config(), current="0.16.0", platform_key="linux-x86_64",
                            fetcher=fetcher) is None
    assert len(calls) == 1, "已是最新也要节流（否则每次启动都发请求）"


def test_check_update_silent_on_network_error(home: Path):
    def boom(url: str, timeout: float) -> str:
        raise OSError("网络不可达")

    assert rel.check_update(_config(), current="0.16.0", platform_key="linux-x86_64",
                            fetcher=boom) is None


def test_check_update_silent_on_bad_json(home: Path):
    assert rel.check_update(_config(), current="0.16.0", platform_key="linux-x86_64",
                            fetcher=lambda _u, _t: "<html>不是 JSON</html>") is None


def test_check_update_disabled_by_empty_url(home: Path):
    def fetcher(_url: str, _timeout: float) -> str:
        raise AssertionError("没配地址就不该发请求")

    assert rel.check_update({"update": {"manifest_url": ""}}, current="0.16.0",
                            platform_key="linux-x86_64", fetcher=fetcher) is None
    assert rel.check_update({}, current="0.16.0", platform_key="linux-x86_64",
                            fetcher=fetcher) is None


def test_check_update_disabled_by_flag(home: Path):
    config = _config()
    config["update"]["enabled"] = False
    assert rel.is_enabled(config) is False
    assert rel.check_update(config, current="0.16.0", platform_key="linux-x86_64",
                            fetcher=lambda _u, _t: pytest.fail("关了就不该查")) is None


def test_is_enabled_defaults_off_without_url():
    assert rel.is_enabled({}) is False
    assert rel.is_enabled(_config()) is True


# ── 包校验（真文件、真 hash） ─────────────────────────────────────────────

def _make_zip(path: Path) -> Path:
    with zipfile.ZipFile(path, "w") as zf:
        zf.writestr("DeployFix/DeployFix", b"binary")
        zf.writestr("DeployFix/_internal/base_library.zip", b"lib")
    return path


def test_verify_package_accepts_matching_hash(tmp_path: Path):
    artifact = _make_zip(tmp_path / "client.zip")
    ok, detail = rel.verify_package(artifact, rel.sha256_file(artifact))
    assert ok and "校验通过" in detail


def test_verify_package_rejects_tampered_file(tmp_path: Path):
    artifact = _make_zip(tmp_path / "client.zip")
    good = rel.sha256_file(artifact)
    artifact.write_bytes(artifact.read_bytes() + b"x")           # 篡改一个字节
    ok, detail = rel.verify_package(artifact, good)
    assert not ok and "不匹配" in detail


def test_verify_package_rejects_empty_expected_hash(tmp_path: Path):
    """**没有 hash 就等于没有校验** —— 宁可失败也不放行（安全默认）。"""
    artifact = _make_zip(tmp_path / "client.zip")
    ok, detail = rel.verify_package(artifact, "")
    assert not ok and "没有 sha256" in detail


def test_verify_package_missing_file(tmp_path: Path):
    ok, detail = rel.verify_package(tmp_path / "没有.zip", "a" * 64)
    assert not ok and "不存在" in detail


def test_download_package_verifies_and_keeps_good_file(tmp_path: Path):
    payload = b"pretend zip bytes"
    expected = rel.sha256_file(_write(tmp_path / "src.bin", payload))
    info = rel.UpdateInfo(current="0.16.0", available="0.17.0",
                          url="https://dl.example.com/deployfix-client.zip", sha256=expected)

    def fetcher(_url: str, target: Path, _timeout: float) -> None:
        target.write_bytes(payload)

    path, detail = rel.download_package(info, tmp_path / "dl", fetcher=fetcher)
    assert path is not None and path.is_file() and "校验通过" in detail


def test_download_package_deletes_tampered_file(tmp_path: Path):
    info = rel.UpdateInfo(current="0.16.0", available="0.17.0",
                          url="https://dl.example.com/deployfix-client.zip", sha256="b" * 64)

    def fetcher(_url: str, target: Path, _timeout: float) -> None:
        target.write_bytes("被掉包的内容".encode())

    path, detail = rel.download_package(info, tmp_path / "dl", fetcher=fetcher)
    assert path is None and "不匹配" in detail
    assert not list((tmp_path / "dl").glob("*")), "校验不过的包必须删掉（别留个坏包在磁盘上）"


def test_download_package_without_url(tmp_path: Path):
    info = rel.UpdateInfo(current="0.16.0", available="0.17.0")
    path, detail = rel.download_package(info, tmp_path / "dl")
    assert path is None and "没有下载地址" in detail


def test_download_package_reports_fetch_failure(tmp_path: Path):
    info = rel.UpdateInfo(current="0.16.0", available="0.17.0",
                          url="https://dl.example.com/x.zip", sha256="c" * 64)

    def fetcher(_url: str, _target: Path, _timeout: float) -> None:
        raise OSError("连接被拒绝")

    path, detail = rel.download_package(info, tmp_path / "dl", fetcher=fetcher)
    assert path is None and "下载失败" in detail and "OSError" in detail


def _write(path: Path, payload: bytes) -> Path:
    path.write_bytes(payload)
    return path


# ── 发布侧 ────────────────────────────────────────────────────────────────

def test_publish_creates_manifest_with_real_hash(tmp_path: Path):
    artifact = _make_zip(tmp_path / "deployfix-client-linux-x86_64.zip")
    manifest, path, target = rel.publish(artifact, tmp_path / "release", version="0.17.0",
                                         base_url="https://dl.example.com/", platform_key="linux-x86_64",
                                         notes="首个客户端产物", file_count=472)
    entry = manifest.packages["linux-x86_64"]
    assert path.is_file() and target.is_file()
    assert entry.sha256 == rel.sha256_file(target)
    assert entry.url == "https://dl.example.com/deployfix-client-linux-x86_64.zip"
    assert entry.size_bytes == target.stat().st_size and entry.file_count == 472
    payload = json.loads(path.read_text(encoding="utf-8"))
    assert payload["version"] == "0.17.0" and payload["base_url"] == "https://dl.example.com"


def test_publish_merges_other_platforms(tmp_path: Path):
    """多平台是**分平台各自构建**的：后发布的不能把前面平台的条目冲掉。"""
    win = _make_zip(tmp_path / "deployfix-client-windows-x86_64.zip")
    lin = _make_zip(tmp_path / "deployfix-client-linux-x86_64.zip")
    out = tmp_path / "release"
    rel.publish(win, out, version="0.17.0", platform_key="windows-x86_64")
    manifest, _path, _target = rel.publish(lin, out, version="0.17.0",
                                           platform_key="linux-x86_64")
    assert set(manifest.packages) == {"windows-x86_64", "linux-x86_64"}
    assert manifest.package_for("windows-x86_64").sha256 == rel.sha256_file(out / win.name)


def test_publish_rejects_missing_artifact(tmp_path: Path):
    with pytest.raises(FileNotFoundError):
        rel.publish(tmp_path / "没有.zip", tmp_path / "release")


def test_publish_keeps_url_relative_without_base_url(tmp_path: Path):
    artifact = _make_zip(tmp_path / "client.zip")
    manifest, _path, _target = rel.publish(artifact, tmp_path / "release",
                                           platform_key="linux-x86_64")
    assert manifest.packages["linux-x86_64"].url == "client.zip"


def test_publish_cli_prints_hash_of_the_published_format(tmp_path: Path, capsys):
    """`publish --format deb` 的控制台 sha256 必须是**deb 那个**，不是默认包（zip）的。

    v0.56.44 真实发布时发现：三种形态分三步发布，打印出来却是同一个（zip 的）哈希 ——
    这种"看起来对"的输出最容易被复制进发布说明，然后就是错的。
    """
    zip_path = _make_zip(tmp_path / "deployfix-client-linux-x86_64-1.2.3.zip")
    deb_path = tmp_path / "deployfix-client-linux-x86_64-1.2.3.deb"
    deb_path.write_bytes(b"!<arch>\ndebian-binary fake\n")     # 内容不同 → 哈希必然不同

    code = rel.main(["publish", str(zip_path), "--out", str(tmp_path / "release"),
                     "--version", "1.2.3", "--platform", "linux-x86_64", "--format", "zip"])
    assert code == 0
    out_zip = capsys.readouterr().out
    assert rel.sha256_file(zip_path)[:16] in out_zip

    code = rel.main(["publish", str(deb_path), "--out", str(tmp_path / "release"),
                     "--version", "1.2.3", "--platform", "linux-x86_64", "--format", "deb"])
    assert code == 0
    out_deb = capsys.readouterr().out
    assert rel.sha256_file(deb_path)[:16] in out_deb, f"打印的哈希不是 deb 的：{out_deb}"
    assert rel.sha256_file(zip_path)[:16] not in out_deb, "又把默认包（zip）的哈希打出来了"


# ── CLI（真跑 main，输出可读） ───────────────────────────────────────────

def test_main_publish_smoke(tmp_path: Path, capsys: pytest.CaptureFixture):
    artifact = _make_zip(tmp_path / "client.zip")
    code = rel.main(["publish", str(artifact), "--out", str(tmp_path / "release"),
                     "--version", "0.17.0", "--platform", "windows-x86_64",
                     "--base-url", "https://dl.example.com"])
    out = capsys.readouterr().out
    assert code == 0 and "✓ 发布 0.17.0" in out and "windows-x86_64" in out


def test_main_verify_smoke(tmp_path: Path, capsys: pytest.CaptureFixture):
    artifact = _make_zip(tmp_path / "client.zip")
    good = rel.sha256_file(artifact)
    assert rel.main(["verify", str(artifact), "--sha256", good]) == 0
    assert "✓ sha256 校验通过" in capsys.readouterr().out
    assert rel.main(["verify", str(artifact), "--sha256", "b" * 64]) == 1
    assert "✗ sha256 不匹配" in capsys.readouterr().out


def test_main_check_smoke(tmp_path: Path, home: Path, monkeypatch: pytest.MonkeyPatch,
                          capsys: pytest.CaptureFixture):
    """CLI 的 check 走真 `check_update`，但把配置与网络都换掉。"""
    from deployfix import config as cfg

    config_file = tmp_path / "config.toml"
    config_file.write_text('[update]\nmanifest_url = "https://dl.example.com/versions.json"\n',
                           encoding="utf-8")
    monkeypatch.setattr(cfg, "CONFIG_FILE", config_file)
    monkeypatch.setattr(rel, "_http_get",
                        lambda _url, _t: json.dumps(_manifest(platform_key="windows-x86_64")))
    code = rel.main(["check", "--current", "0.16.0", "--platform", "windows-x86_64", "--json"])
    payload = json.loads(capsys.readouterr().out)
    assert code == 0 and payload["available"] == "9.9.9"
