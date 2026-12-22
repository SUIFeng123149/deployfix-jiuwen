"""设置页接口与 CLI 单测（v0.43.0）：/api/v1/settings 与 `deployfix config list|get|set`。

三条防线（与 UI 填 key 那份测试同源）：
1. **要 token**：`/api/v1/*` 有鉴权 —— 缺 token 一律 401（本机任意进程不该能改机器配置）；
2. **只写隔离目录**：每条用例都断言写入路径落在 tmp_path（历史上踩过"测试写进真实配置"）；
3. **密钥不回显**：响应里不出现完整 key；提交空值 = 不改。
"""

from __future__ import annotations

from pathlib import Path

import pytest
from fastapi.testclient import TestClient
from typer.testing import CliRunner

from deployfix import config as cfg
from deployfix.cli.main import app as cli_app
from deployfix.web.app import create_app

TOKEN = "tok-settings-test"
REAL_KEY = "sk-live-abcdef0123456789"


@pytest.fixture
def home(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> Path:
    monkeypatch.setattr(cfg, "APP_DIR", tmp_path)
    monkeypatch.setattr(cfg, "CONFIG_FILE", tmp_path / "config.toml")
    monkeypatch.setattr("deployfix.cli.main.CONFIG_FILE", tmp_path / "config.toml")
    monkeypatch.setenv("DEPLOYFIX_HOME", str(tmp_path))
    monkeypatch.delenv("DEPLOYFIX_API_KEY", raising=False)
    cfg.write_default_config(path=tmp_path / "config.toml", force=True)
    return tmp_path


@pytest.fixture
def client(monkeypatch: pytest.MonkeyPatch) -> TestClient:
    monkeypatch.setattr("deployfix.engine.read_token", lambda: TOKEN, raising=False)
    return TestClient(create_app())


def _auth() -> dict:
    return {"X-DeployFix-Token": TOKEN}


# ── 接口 ──────────────────────────────────────────────────────────────────
def test_settings_endpoints_require_token(client: TestClient, home: Path):
    assert client.get("/api/v1/settings").status_code == 401
    assert client.patch("/api/v1/settings", json={"items": []}).status_code == 401


def test_get_settings_returns_groups(client: TestClient, home: Path):
    body = client.get("/api/v1/settings", headers=_auth()).json()
    titles = [g["title"] for g in body["groups"]]
    assert "模型（LLM）" in titles and "部署方式与工程" in titles and "部署前自检" in titles
    items = {i["path"]: i for g in body["groups"] for i in g["items"]}
    assert items["llm.timeout_s"]["value"] == 240
    assert items["selfcheck.block_on_error"]["kind"] == "bool"
    assert body["config_path"].startswith(str(home))


def test_patch_settings_writes_config(client: TestClient, home: Path):
    r = client.patch("/api/v1/settings", headers=_auth(), json={"items": [
        {"path": "llm.timeout_s", "value": 300},
        {"path": "selfcheck.auto_pull", "value": False},
    ]})
    assert r.status_code == 200, r.text
    body = r.json()
    assert set(body["result"]["changed"]) == {"llm.timeout_s", "selfcheck.auto_pull"}
    conf = cfg.load_config(home / "config.toml")
    assert conf["llm"]["timeout_s"] == 300 and conf["selfcheck"]["auto_pull"] is False
    # 响应里带回"改完之后"的快照（前端不必再取一次）
    items = {i["path"]: i for g in body["groups"] for i in g["items"]}
    assert items["llm.timeout_s"]["value"] == 300
    assert (home / "config.toml.bak").exists(), "改配置前应留一份备份"


def test_patch_settings_rejects_unknown_and_bad_values(client: TestClient, home: Path):
    r = client.patch("/api/v1/settings", headers=_auth(),
                     json={"items": [{"path": "llm.nope", "value": 1}]})
    assert r.status_code == 400 and "未知设置项" in r.json()["error"]["message"]
    r = client.patch("/api/v1/settings", headers=_auth(),
                     json={"items": [{"path": "llm.timeout_s", "value": 5}]})
    assert r.status_code == 400 and "不能小于" in r.json()["error"]["message"]
    # 校验失败时**不该写文件**
    assert "timeout_s = 240" in (home / "config.toml").read_text(encoding="utf-8")


def test_patch_settings_never_echoes_real_key(client: TestClient, home: Path):
    r = client.patch("/api/v1/settings", headers=_auth(), json={"items": [
        {"path": "llm.providers", "value": [
            {"name": "api", "base_url": "https://api.deepseek.com/v1",
             "model": "deepseek-chat", "api_key": REAL_KEY, "priority": 1}]}]})
    assert r.status_code == 200 and REAL_KEY not in r.text
    assert REAL_KEY in (home / "config.toml").read_text(encoding="utf-8")
    # 空 key 再次提交：原值保留
    r = client.patch("/api/v1/settings", headers=_auth(), json={"items": [
        {"path": "llm.providers", "value": [
            {"name": "api", "base_url": "https://api.deepseek.com/v1",
             "model": "deepseek-reasoner", "api_key": "", "priority": 1}]}]})
    assert r.status_code == 200 and REAL_KEY not in r.text
    providers = cfg.load_config(home / "config.toml")["llm"]["providers"]
    assert providers[0]["model"] == "deepseek-reasoner"
    assert providers[0]["api_key"] == REAL_KEY


def test_meta_lists_settings_entry(client: TestClient, home: Path):
    meta = client.get("/api/meta").json()
    keys = [e["key"] for e in meta["entries"]]
    assert "settings" in keys
    assert meta["capabilities"]["settings"] is True


def test_ui_has_settings_view_wired(client: TestClient, home: Path):
    """前端必须真有设置视图（不是只有后端接口）。

    v0.56.56 换锚（`DECISIONS` D66）：判据对象是**产品界面源**（Go 那份 `go:embed` 的页面）。
    """
    html = (Path(__file__).resolve().parents[1]
            / "src" / "internal" / "webstatic" / "static" / "index.html").read_text(encoding="utf-8")
    for marker in ('id="settings"', "openSettings", "renderSettings", "setSave",
                   "collectSettings", "/settings", "set-providers", "KNOWN_ENTRIES"):
        assert marker in html, f"设置页缺少 {marker}"
    assert '"settings"' in html or "'settings'" in html


# ── CLI ───────────────────────────────────────────────────────────────────
def test_cli_config_list_json(home: Path):
    result = CliRunner().invoke(cli_app, ["config", "list", "--json"])
    assert result.exit_code == 0, result.output
    assert "llm.timeout_s" in result.output and "部署前自检" in result.output


def test_cli_config_get(home: Path):
    result = CliRunner().invoke(cli_app, ["config", "get", "llm.timeout_s"])
    assert result.exit_code == 0 and "240" in result.output
    bad = CliRunner().invoke(cli_app, ["config", "get", "llm.nope"])
    assert bad.exit_code == 1 and "未知设置项" in bad.output


def test_cli_config_set(home: Path):
    result = CliRunner().invoke(cli_app, ["config", "set", "llm.timeout_s=300",
                                          "selfcheck.auto_pull=off"])
    assert result.exit_code == 0, result.output
    conf = cfg.load_config(home / "config.toml")
    assert conf["llm"]["timeout_s"] == 300 and conf["selfcheck"]["auto_pull"] is False
    assert "新会话生效" in result.output


def test_cli_config_set_rejects_bad_input(home: Path):
    bad = CliRunner().invoke(cli_app, ["config", "set", "llm.timeout_s=abc"])
    assert bad.exit_code == 1 and "要填数字" in bad.output
    bad = CliRunner().invoke(cli_app, ["config", "set", "oops"])
    assert bad.exit_code == 1 and "path=value" in bad.output


def test_cli_config_set_providers_json(home: Path):
    result = CliRunner().invoke(cli_app, [
        "config", "set",
        ('llm.providers=[{"name":"api","base_url":"https://api.deepseek.com/v1",'
         '"model":"deepseek-reasoner","api_key":"sk-x","priority":1}]')])
    assert result.exit_code == 0, result.output
    providers = cfg.load_config(home / "config.toml")["llm"]["providers"]
    assert [p["model"] for p in providers] == ["deepseek-reasoner"]


def test_cli_config_bare_still_shows_user_config(home: Path):
    """老行为不能变：`deployfix config` 仍然打印用户配置 JSON。"""
    result = CliRunner().invoke(cli_app, ["config"])
    assert result.exit_code == 0
    assert "max_iterations" in result.output
