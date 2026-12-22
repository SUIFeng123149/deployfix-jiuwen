"""UI 里填 LLM key 的单测（v0.31.0）：v1 面 + **永不回显完整 key**。

为什么这份测试重要：这是**唯一一个经由界面写机器配置**的接口。三条纪律必须钉住 ——

1. **只回掩码**：任何响应（含错误信息、`/verify` 的 detail）都不许出现完整 key；
2. **要 token**：`/api/v1/*` 有鉴权，缺 token 必须 401（不然本机任意进程都能改配置）；
3. **校验说人话**：空 / 太短 / 带空格换行（粘贴常见错误）都要给可行动的错误。

`/verify` 会真发网络请求，测试里一律注入假 `doctor.run`（不打外网）。
"""

from __future__ import annotations

from pathlib import Path

import pytest
from fastapi.testclient import TestClient

from deployfix import config as cfg
from deployfix.web.app import create_app

KEY = "sk-test-0123456789abcdefghijklmn"
TOKEN = "tok-llm-test"


@pytest.fixture
def home(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> Path:
    """隔离 DEPLOYFIX_HOME 并生成一份配置（含占位符 key 的两个 provider）。

    **两条防线**（v0.31.0 实测踩到过污染真配置）：
    ① `DEPLOYFIX_HOME` 指向 tmp_path —— 接口现在**调用时**解析路径（`config.app_dir`）；
    ② `cfg.APP_DIR/CONFIG_FILE` 也一起 patch —— 挡住任何仍在用导入期常量的老代码。
    另外每条用例都会断言"写出去的路径在 tmp_path 里"，绝不允许碰开发机真实配置。
    """
    monkeypatch.setattr(cfg, "APP_DIR", tmp_path)
    monkeypatch.setattr(cfg, "CONFIG_FILE", tmp_path / "config.toml")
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


# ── 鉴权 ───────────────────────────────────────────────────────────────────

def test_llm_endpoints_require_token(client: TestClient, home: Path):
    assert client.get("/api/v1/llm").status_code == 401
    assert client.post("/api/v1/llm/key", json={"api_key": KEY}).status_code == 401
    assert client.post("/api/v1/llm/verify", json={}).status_code == 401


# ── 状态：只给掩码 ─────────────────────────────────────────────────────────

def test_status_reports_unconfigured_and_never_leaks(client: TestClient, home: Path):
    r = client.get("/api/v1/llm", headers=_auth())
    assert r.status_code == 200
    data = r.json()
    assert data["configured"] is False
    assert data["key_source"] == "none"
    assert "还没有可用的 LLM key" in data["hint"], "未配置要给出下一步"
    assert data["config_path"].endswith("config.toml")
    assert KEY not in r.text and "sk-..." not in r.text


def test_status_after_set_shows_masked_hint_only(client: TestClient, home: Path):
    r = client.post("/api/v1/llm/key", json={"api_key": KEY}, headers=_auth())
    assert r.status_code == 200, r.text
    data = r.json()
    assert data["configured"] is True and data["key_source"] == "config"
    assert data["saved"] is True and data["saved_to"].endswith("config.toml")
    assert data["key_hint"].startswith("sk-t") and data["key_hint"].endswith("lmn")
    assert KEY not in r.text, "**完整 key 绝不能出现在响应里**"
    assert "新会话" in data["note"], "要说明何时生效"

    again = client.get("/api/v1/llm", headers=_auth())
    assert again.json()["key_hint"] == data["key_hint"]
    assert KEY not in again.text


def test_set_key_writes_config_and_makes_backup(client: TestClient, home: Path):
    r = client.post("/api/v1/llm/key", json={"api_key": KEY}, headers=_auth())
    # **绝不能写到别处**（曾经写进过开发机真实配置：导入期路径常量 + patch 不生效）
    assert str(home) in r.json()["saved_to"], r.text
    text = (home / "config.toml").read_text(encoding="utf-8")
    assert KEY in text, "key 应该真的写进配置文件（这才叫配置成功）"
    assert "# DeployFix 默认配置" in text, "行级替换要保留注释"
    assert (home / "config.toml.bak").is_file(), "写入前要自动备份"


def test_status_uses_env_key_when_config_has_placeholder(client: TestClient, home: Path,
                                                         monkeypatch: pytest.MonkeyPatch):
    monkeypatch.setenv("DEPLOYFIX_API_KEY", KEY)
    data = client.get("/api/v1/llm", headers=_auth()).json()
    assert data["configured"] is True and data["key_source"] == "env"
    assert data["key_hint"] == "sk-t…lmn"


# ── 校验：粘贴常见错误要给人话 ─────────────────────────────────────────────

@pytest.mark.parametrize("payload,expect", [
    ({"api_key": ""}, "不能为空"),
    ({"api_key": "   "}, "不能为空"),
    ({"api_key": "sk-short"}, "太短"),
    ({"api_key": "sk-abcdefgh ijklmnop"}, "空格"),
    ({"api_key": "sk-abcdefgh\nijklmnop"}, "换行"),
])
def test_set_key_validation_messages(client: TestClient, home: Path, payload: dict,
                                     expect: str):
    r = client.post("/api/v1/llm/key", json=payload, headers=_auth())
    assert r.status_code == 400
    assert expect in r.json()["error"]["message"], r.text
    # 校验失败不该写坏配置
    assert "sk-..." in (home / "config.toml").read_text(encoding="utf-8")


def test_set_key_strips_surrounding_whitespace(client: TestClient, home: Path):
    """从网页复制常带首尾空白 —— 要能自己清掉，而不是让用户去排查。"""
    r = client.post("/api/v1/llm/key", json={"api_key": f"  {KEY}  "}, headers=_auth())
    assert r.status_code == 200, r.text
    assert r.json()["key_hint"] == "sk-t…lmn"


# ── 测试连接（注入假 doctor，不打外网） ────────────────────────────────────

def test_verify_reports_ok_and_redacts(client: TestClient, home: Path,
                                       monkeypatch: pytest.MonkeyPatch):
    client.post("/api/v1/llm/key", json={"api_key": KEY}, headers=_auth())

    def fake_run(_cfg):
        return [{"name": "api", "model": "deepseek-chat", "ok": True, "ms": 123,
                 "detail": f"回复: 'OK'（key={KEY}）"},          # 故意回显 key，看会不会被脱敏
                {"name": "ollama", "model": "qwen2.5:14b", "ok": False, "ms": None,
                 "detail": "连接被拒"}]

    monkeypatch.setattr("deployfix.doctor.run", fake_run)
    r = client.post("/api/v1/llm/verify", json={}, headers=_auth())
    assert r.status_code == 200, r.text
    data = r.json()
    assert data["ok"] is True and data["provider"] == "api" and data["ms"] == 123
    assert KEY not in r.text, "**doctor 的 detail 里就算带了 key 也要脱敏**"
    assert "sk-***" in data["detail"]
    assert [row["name"] for row in data["results"]] == ["api", "ollama"]


def test_verify_reports_failure_clearly(client: TestClient, home: Path,
                                        monkeypatch: pytest.MonkeyPatch):
    monkeypatch.setattr("deployfix.doctor.run", lambda _cfg: [
        {"name": "api", "model": "deepseek-chat", "ok": False, "ms": 40,
         "detail": "HTTP 401：key 无效"}])
    data = client.post("/api/v1/llm/verify", json={}, headers=_auth()).json()
    assert data["ok"] is False and "401" in data["detail"]


def test_verify_survives_doctor_exception(client: TestClient, home: Path,
                                          monkeypatch: pytest.MonkeyPatch):
    def boom(_cfg):
        raise RuntimeError("network down")

    monkeypatch.setattr("deployfix.doctor.run", boom)
    r = client.post("/api/v1/llm/verify", json={}, headers=_auth())
    assert r.status_code == 500 and "network down" in r.json()["error"]["message"]


# ── /api/meta 提供入口 ─────────────────────────────────────────────────────

def test_meta_no_longer_exposes_separate_llm_entry(client: TestClient):
    """v0.48.0：模型配置并入设置页——左侧不再有独立入口（用户报的重复入口）。

    但「设置」入口必须在，且它的说明要提到模型/密钥（否则用户找不到填 key 的地方）。
    """
    data = client.get("/api/meta").json()
    keys = {e["key"] for e in data["entries"]}
    assert "llm" not in keys, "模型配置不该再有独立入口"
    settings_entry = next(e for e in data["entries"] if e["key"] == "settings")
    assert "模型" in settings_entry["hint"] and "密钥" in settings_entry["hint"], \
        "设置入口要指明模型/密钥在这里配"


# ── 静态页面：接线必须都在（防"死按钮"） ───────────────────────────────────

def test_ui_has_no_llm_panel_but_keeps_redirect():
    """v0.48.0：独立面板删除，但**重定向与防空绑定**必须还在（否则启动即崩）。"""
    from pathlib import Path as _Path

    html = (_Path(__file__).resolve().parents[1]
            / "src" / "internal" / "webstatic" / "static" / "index.html").read_text(encoding="utf-8")
    assert 'id="llmcfg"' not in html, "面板已删（模型配置并入设置页）"
    for token in ("openLlmConfig", "checkLlmFirstRun", "X-DeployFix-Token"):
        assert token in html, f"页面缺少 {token}"
    assert 'if ($("llmVerifyBtn"))' in html, \
        "已删元素的事件绑定必须防空——否则脚本启动就抛 TypeError"
    assert "const VIEWS = {" in html and "llm: { ids:" not in html, "VIEWS 不该再有 llm 视图"
    assert 'if (key === "llm") { openLlmConfig(); return true; }' in html, \
        "老深链 #llm 要重定向到设置页（不落空）"
    assert "input.value = \"\"" in html, "保存后要清空输入框（不在页面上留存 key）"
