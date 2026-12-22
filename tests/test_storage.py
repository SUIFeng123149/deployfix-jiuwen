"""v0.56.43 #3：存储位置（C 盘都写了什么 / 数据目录能不能改 / 残留能不能清）。

用户原话：「部署过程中的很多输出都输出到了 C 盘，看一下都是哪些文件输出到了 C 盘，
当前是否支持用户更改输出位置」。

真机事实（本机实测）：`~/.deployfix` 3.8 MB（会话日志/库）、安装根 113 MB、
**`%TEMP%\\_MEI*` 2.4 GB**（PyInstaller onefile 安装器被强杀留下的解包目录，与部署无关）。
以前**只有 `DEPLOYFIX_HOME` 环境变量**能改数据目录，界面里没有入口。

这里钉住三件事：清单如实、搬迁"失败一步不动"、清理只碰妙手自己的残留。
"""

from __future__ import annotations

from pathlib import Path

import pytest
from fastapi.testclient import TestClient

from deployfix import config as cfg
from deployfix import storage
from deployfix.web.app import create_app

TOKEN_HEADER = "X-DeployFix-Token"


@pytest.fixture
def home(tmp_path, monkeypatch) -> Path:
    """把数据目录、指针文件、TEMP 全部隔离到 tmp（不碰真实用户目录）。"""
    data = tmp_path / "data"
    data.mkdir()
    temp = tmp_path / "temp"
    temp.mkdir()
    monkeypatch.setenv("DEPLOYFIX_HOME", str(data))
    monkeypatch.setattr(cfg, "APP_DIR", data)
    monkeypatch.setattr(cfg, "CONFIG_FILE", data / "config.toml")
    monkeypatch.setattr(cfg, "HOME_POINTER", tmp_path / "home.txt")
    monkeypatch.setattr(storage, "_temp_dir", lambda: temp)
    monkeypatch.setattr(storage, "_install_root", lambda: tmp_path / "install")
    return data


@pytest.fixture
def client(home: Path) -> TestClient:
    return TestClient(create_app())


@pytest.fixture
def auth(home: Path) -> dict:
    import deployfix.engine as engine_mod

    return {TOKEN_HEADER: engine_mod.write_token()}


# ── 数据目录解析（env > 指针 > 默认）──────────────────────────────────────
def test_data_home_resolution_order(tmp_path, monkeypatch):
    monkeypatch.setattr(cfg, "HOME_POINTER", tmp_path / "home.txt")
    monkeypatch.delenv("DEPLOYFIX_HOME", raising=False)
    assert cfg.data_home() == cfg.DEFAULT_HOME

    cfg.set_home_pointer(tmp_path / "moved")
    assert cfg.data_home() == tmp_path / "moved", "指针文件要生效"

    monkeypatch.setenv("DEPLOYFIX_HOME", str(tmp_path / "env-home"))
    assert cfg.data_home() == tmp_path / "env-home", "环境变量优先（测试/多实例隔离）"


def test_bootstrap_home_applies_to_module_and_env(tmp_path, monkeypatch):
    monkeypatch.setattr(cfg, "HOME_POINTER", tmp_path / "home.txt")
    monkeypatch.delenv("DEPLOYFIX_HOME", raising=False)
    target = tmp_path / "newhome"
    cfg.set_home_pointer(target)
    out = cfg.bootstrap_home()
    assert out == target
    assert target == cfg.APP_DIR and target / "config.toml" == cfg.CONFIG_FILE
    import os

    assert os.environ["DEPLOYFIX_HOME"] == str(target), "子进程要继承同一个家"
    assert target.is_dir(), "顺带把目录建出来"


def test_pointer_file_tolerates_garbage(tmp_path, monkeypatch):
    pointer = tmp_path / "home.txt"
    pointer.write_text("   \n", encoding="utf-8")
    monkeypatch.setattr(cfg, "HOME_POINTER", pointer)
    monkeypatch.delenv("DEPLOYFIX_HOME", raising=False)
    assert cfg.data_home() == cfg.DEFAULT_HOME, "空的/坏的指针不该抛，回默认"


# ── 清单 ──────────────────────────────────────────────────────────────────
def test_footprint_lists_locations_honestly(home: Path):
    (home / "sessions").mkdir()
    (home / "sessions" / "s1.log").write_text("x" * 2048, encoding="utf-8")
    (home / "remotes.json").write_text("{}", encoding="utf-8")
    junk = storage._temp_dir() / "_MEI1234"
    junk.mkdir(parents=True)
    (junk / "big.bin").write_bytes(b"0" * 4096)

    fp = storage.footprint()
    assert fp["home"] == str(home) and fp["home_source"] == "env"
    by_key = {row["key"]: row for row in fp["rows"]}
    assert by_key["data"]["writable"] is True, "数据目录必须标成「可改」"
    assert by_key["data"]["size"] >= 2048
    assert any(c["name"] == "sessions" for c in by_key["data"]["children"]), "要有明细"
    assert by_key["temp"]["size"] >= 4096 and fp["junk_count"] == 1
    assert "可以改到别的盘" in by_key["data"]["note"] or "改到别的盘" in by_key["data"]["note"]


# ── 清理 ──────────────────────────────────────────────────────────────────
def test_cleanup_removes_only_our_junk(home: Path, monkeypatch):
    temp = storage._temp_dir()
    ours = temp / "_MEI0001"
    ours.mkdir()
    (ours / "x").write_bytes(b"0" * 1024)
    other = temp / "deployfix-update-abc"
    other.mkdir()
    (other / "x").write_bytes(b"0" * 512)
    keep = temp / "some-other-app"
    keep.mkdir()
    (keep / "x").write_text("third party", encoding="utf-8")

    monkeypatch.setattr(storage, "_busy_names", dict)
    out = storage.cleanup_temp()
    assert out["ok"] is True and out["freed"] >= 1536
    assert not ours.exists() and not other.exists()
    assert keep.exists(), "绝不许碰第三方目录"


def test_cleanup_skips_dirs_in_use(home: Path, monkeypatch):
    temp = storage._temp_dir()
    busy = temp / "_MEI9999"
    busy.mkdir()
    (busy / "x").write_bytes(b"0" * 100)
    monkeypatch.setattr(storage, "_busy_names", lambda: {"_MEI9999": "安装器 pid=1"})
    out = storage.cleanup_temp()
    assert busy.exists() and out["skipped"] and "有进程在用" in out["skipped"][0]["why"]


def test_cleanup_dry_run_changes_nothing(home: Path):
    temp = storage._temp_dir()
    junk = temp / "_MEI5555"
    junk.mkdir()
    (junk / "x").write_bytes(b"0" * 10)
    out = storage.cleanup_temp(dry_run=True)
    assert out["dry_run"] is True and junk.exists() and "预演" in out["message"]


# ── 搬迁（失败一步不动）──────────────────────────────────────────────────
def test_migrate_moves_data_and_switches_pointer(home: Path):
    (home / "sessions").mkdir()
    (home / "sessions" / "a.log").write_text("hello", encoding="utf-8")
    (home / "config.toml").write_text("[llm]\n", encoding="utf-8")
    target = home.parent / "moved-home"

    out = storage.migrate(target, move=True)
    assert out["ok"] is True
    assert (target / "sessions" / "a.log").read_text(encoding="utf-8") == "hello"
    assert (target / "config.toml").exists()
    assert cfg.HOME_POINTER.read_text(encoding="utf-8").strip() == str(target.resolve()), \
        "指针要指向新家"
    assert not (home / "sessions").exists(), "move=true 时旧数据要清掉"
    assert "重启" in out["message"]


def test_migrate_keeps_old_data_when_move_false(home: Path):
    (home / "sessions").mkdir()
    (home / "sessions" / "a.log").write_text("hello", encoding="utf-8")
    target = home.parent / "keep-old"
    out = storage.migrate(target, move=False)
    assert out["ok"] is True and out["old_removed"] is False
    assert (home / "sessions" / "a.log").exists(), "move=false 不许删旧数据"


def test_migrate_refuses_non_empty_or_same_target(home: Path):
    assert storage.migrate(str(home))["ok"] is False
    occupied = home.parent / "occupied"
    occupied.mkdir()
    (occupied / "user-file.txt").write_text("mine", encoding="utf-8")
    out = storage.migrate(occupied)
    assert out["ok"] is False and "非空" in out["message"]
    assert (occupied / "user-file.txt").exists(), "宁可不动，也不覆盖用户的东西"


def test_migrate_failure_leaves_everything_alone(home: Path, monkeypatch):
    (home / "sessions").mkdir()
    (home / "sessions" / "a.log").write_text("hello", encoding="utf-8")
    target = home.parent / "will-fail"

    real_copy, real_tree = storage.shutil.copy2, storage.shutil.copytree

    def boom(*a, **kw):
        raise OSError("磁盘满了")

    monkeypatch.setattr(storage.shutil, "copy2", boom)
    monkeypatch.setattr(storage.shutil, "copytree", boom)
    out = storage.migrate(target)
    monkeypatch.setattr(storage.shutil, "copy2", real_copy)
    monkeypatch.setattr(storage.shutil, "copytree", real_tree)
    assert out["ok"] is False and "没有改动原数据" in out["message"]
    assert (home / "sessions" / "a.log").exists()
    assert not cfg.HOME_POINTER.exists(), "失败时指针不许被改"
    assert not target.exists(), "半成品目录要清掉"


def test_migrate_dry_run(home: Path):
    target = home.parent / "dry"
    out = storage.migrate(target, dry_run=True)
    assert out["ok"] is True and out["dry_run"] is True and not target.exists()


# ── 接口 ──────────────────────────────────────────────────────────────────
def test_api_storage_footprint_and_cleanup(client: TestClient, auth: dict, home: Path):
    fp = client.get("/api/v1/storage", headers=auth).json()
    assert fp["home"] == str(home) and any(r["key"] == "data" for r in fp["rows"])

    out = client.post("/api/v1/storage/cleanup", headers=auth, json={}).json()
    assert out["ok"] is True

    assert client.get("/api/v1/storage").status_code == 401, "要 token"


def test_api_set_data_dir_and_migrate(client: TestClient, auth: dict, home: Path):
    (home / "sessions").mkdir()
    (home / "sessions" / "a.log").write_text("hi", encoding="utf-8")
    target = home.parent / "api-moved"

    out = client.post("/api/v1/storage/data-dir", headers=auth,
                      json={"path": str(target), "migrate": True, "move": False}).json()
    assert out["ok"] is True and (target / "sessions" / "a.log").exists()
    assert (home / "sessions" / "a.log").exists(), "move=false 不删旧数据"

    empty = client.post("/api/v1/storage/data-dir", headers=auth, json={"path": "  "})
    assert empty.status_code == 400
