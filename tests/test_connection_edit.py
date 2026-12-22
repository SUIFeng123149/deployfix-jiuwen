"""v0.56.43 #1：登记过的远程连接要能**编辑**（不用删了重建）。

用户原话：「远程连接登记过后的连接没有后期的编辑连接功能，无法随时修改只能新建一个连接」。

根因：后端只有 `add_remote`（**同名直接拒**：`目标名已存在`）+ `DELETE` —— "改"只能靠
"删了重建"，而重建会丢凭据引用与探测记录。修法：`update_remote()` + `PATCH /{name}`，
改名时把 keychain 引用一起搬，地址变了清空上次探测结果（留着就是骗人）。
"""

from __future__ import annotations

from pathlib import Path

import pytest
from fastapi.testclient import TestClient

from deployfix import connections as cx
from deployfix.web.app import create_app

TOKEN_HEADER = "X-DeployFix-Token"


@pytest.fixture
def home(tmp_path, monkeypatch) -> Path:
    import deployfix.config as cfg_mod

    monkeypatch.setenv("DEPLOYFIX_HOME", str(tmp_path))
    monkeypatch.setattr(cfg_mod, "APP_DIR", tmp_path)
    monkeypatch.setattr(cx, "registry_path", lambda config=None, environ=None: tmp_path / "remotes.json")
    return tmp_path


@pytest.fixture
def client(home: Path) -> TestClient:
    return TestClient(create_app())


@pytest.fixture
def auth(home: Path) -> dict:
    import deployfix.engine as engine_mod

    return {TOKEN_HEADER: engine_mod.write_token()}


def _add(name: str = "prod-web", **kw):
    return cx.add_remote("root@10.0.0.5:2222", name=name, root="/srv/apps", **kw)


# ── 注册表层 ──────────────────────────────────────────────────────────────
def test_update_remote_changes_only_given_fields(home: Path):
    _add()
    entry, notes = cx.update_remote("prod-web", port=2200, root="/opt/apps")
    assert (entry.host, entry.port, entry.root) == ("10.0.0.5", 2200, "/opt/apps")
    assert entry.user == "root", "没给的字段不许动"
    assert any("地址变了" in n for n in notes), "端口变了要提示重新测试连接"
    assert entry.last_probe == {}


def test_update_remote_rename_moves_registry_key(home: Path):
    _add()
    entry, notes = cx.update_remote("prod-web", new_name="prod-web-2")
    assert entry.name == "prod-web-2"
    assert list(cx.load_registry()) == ["prod-web-2"], "旧 key 必须摘掉"
    assert any("已改名" in n for n in notes)
    # 再按新名字更新 / 按旧名字应当找不到
    again, _ = cx.update_remote("prod-web-2", host="10.0.0.6")
    assert again.host == "10.0.0.6"
    with pytest.raises(cx.RegistryError):
        cx.update_remote("prod-web", host="x")


def test_update_remote_rejects_duplicate_rename(home: Path):
    _add("a")
    cx.add_remote("root@10.0.0.9", name="b")
    with pytest.raises(cx.RegistryError, match="已存在"):
        cx.update_remote("a", new_name="b")


def test_update_remote_unknown_target_is_readable(home: Path):
    with pytest.raises(cx.RegistryError, match="没有这个目标"):
        cx.update_remote("nope", host="x")


def test_update_remote_can_switch_auth(home: Path):
    _add(password="s3cret")
    assert cx.get_remote("prod-web").credential.password_ref
    entry, _ = cx.update_remote("prod-web", identity="/home/me/.ssh/id_ed25519",
                                password_ref="")
    assert entry.credential.identity.endswith("id_ed25519")
    assert entry.credential.use_agent is False
    assert entry.credential.password_ref == "", "切到密钥要把密码引用清掉"

    entry2, _ = cx.update_remote("prod-web", identity="", password_ref="")
    assert entry2.credential.use_agent is True, "清空私钥 = 用 ssh-agent"


def test_update_remote_moves_keychain_secret_on_rename(home: Path, monkeypatch):
    """改名要把密码搬到新引用下（否则改名后登录就断了）。"""
    from deployfix import keychain

    _add(password="s3cret")
    old_ref = cx.get_remote("prod-web").credential.password_ref
    moved: dict = {}

    monkeypatch.setattr(keychain, "get_ref", lambda ref, **kw: "s3cret" if ref == old_ref else None)
    monkeypatch.setattr(keychain, "set_secret",
                        lambda account, secret, **kw: moved.update({"account": account,
                                                                    "secret": secret}))
    monkeypatch.setattr(keychain, "purge_ref", lambda ref, **kw: moved.update({"purged": ref}))
    entry, notes = cx.update_remote("prod-web", new_name="renamed")
    assert entry.credential.password_ref != old_ref
    assert moved.get("secret") == "s3cret"
    assert moved.get("purged") == old_ref, "旧引用要清掉"
    assert any("凭据引用已迁移" in n for n in notes)


def test_update_remote_reports_failed_secret_move(home: Path, monkeypatch):
    from deployfix import keychain

    _add(password="s3cret")
    monkeypatch.setattr(keychain, "get_ref", lambda ref, **kw: None)
    _entry, notes = cx.update_remote("prod-web", new_name="renamed")
    assert any("凭据" in n for n in notes)      # 有东西要说（搬成功或没得搬）


# ── 接口 ──────────────────────────────────────────────────────────────────
def test_api_patch_updates_connection(client: TestClient, auth: dict):
    _add("prod-web")
    out = client.patch("/api/v1/connections/prod-web", headers=auth,
                       json={"port": "2200", "root": "/opt/x", "user": "deploy"}).json()
    assert out["ok"] is True and out["name"] == "prod-web"
    item = out["item"]
    assert item["port"] == 2200 and item["root"] == "/opt/x" and item["user"] == "deploy"
    assert any("地址变了" in n and "测试连接" in n for n in out["notes"])

    listed = client.get("/api/v1/connections", headers=auth).json()["connections"]
    assert any(c["port"] == 2200 for c in listed), "列表要反映修改结果"


def test_api_patch_rename_and_switch_auth(client: TestClient, auth: dict):
    _add("prod-web")
    out = client.patch("/api/v1/connections/prod-web", headers=auth,
                       json={"name": "web-2", "auth": "agent"}).json()
    assert out["ok"] is True and out["name"] == "web-2"
    assert out["auth"] == "agent"
    names = [c["name"] for c in client.get("/api/v1/connections", headers=auth).json()["connections"]]
    assert names == ["web-2"]


def test_api_patch_validation_and_errors(client: TestClient, auth: dict):
    _add("prod-web")
    assert client.patch("/api/v1/connections/prod-web", headers=auth,
                        json={"port": "70000"}).status_code == 400
    assert client.patch("/api/v1/connections/prod-web", headers=auth,
                        json={"proxy_jump": "bad host"}).status_code == 400
    assert client.patch("/api/v1/connections/prod-web", headers=auth,
                        json={"auth": "password"}).status_code == 400, "切密码登录必须带密码"
    assert client.patch("/api/v1/connections/nope", headers=auth,
                        json={"host": "x"}).status_code == 400
    assert client.patch("/api/v1/connections/prod-web", json={"host": "x"}).status_code == 401
