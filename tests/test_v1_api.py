"""v1 协议面 + 客户端化 CLI 入口（v0.13.0 / P0）。

覆盖：协议面自描述、token 鉴权、旧面共存、`setup` 能力矩阵、`engine`/`agent` 命令接线。
真正的引擎生命周期单测在 tests/test_engine.py；stdio 协议在 tests/test_agent_stdio.py。
"""

from __future__ import annotations

import pytest
from fastapi.testclient import TestClient
from typer.testing import CliRunner

import deployfix.config as df_config
import deployfix.engine as engine_mod
from deployfix.cli.main import app
from deployfix.protocol import PROTOCOL_VERSION
from deployfix.web.app import create_app

cli = CliRunner()


@pytest.fixture
def isolated_home(tmp_path, monkeypatch):
    """把 DeployFix 的家目录指到 tmp（token/engine.json 都落在这里）。"""
    monkeypatch.setattr(df_config, "APP_DIR", tmp_path)
    monkeypatch.delenv("DEPLOYFIX_HOME", raising=False)
    return tmp_path


@pytest.fixture
def client():
    return TestClient(create_app())


# ── v1 协议面 ──────────────────────────────────────────────────────────────

def test_v1_health_needs_no_token(isolated_home, client):
    r = client.get("/api/v1/health")
    assert r.status_code == 200
    body = r.json()
    assert body["ok"] is True and body["protocol"] == PROTOCOL_VERSION
    assert body["version"]                       # 版本可读，但不含任何环境信息
    assert set(body) == {"ok", "version", "protocol"}


def test_v1_protocol_self_description(isolated_home, client):
    r = client.get("/api/v1/protocol")
    assert r.status_code == 200
    body = r.json()
    assert body["protocol"] == PROTOCOL_VERSION
    assert "http+sse" in body["transport"] and "stdio" in body["transport"]
    for method in ("hello", "capabilities", "session.start", "approval.resolve"):
        assert method in body["methods"]


@pytest.mark.slow
def test_v1_capabilities_requires_token(isolated_home, client):
    token = engine_mod.write_token()
    assert client.get("/api/v1/capabilities").status_code == 401
    r = client.get("/api/v1/capabilities", headers={"X-DeployFix-Token": token})
    assert r.status_code == 200


@pytest.mark.slow
def test_v1_capabilities_wrong_token_rejected(isolated_home, client):
    engine_mod.write_token()
    r = client.get("/api/v1/capabilities", headers={"X-DeployFix-Token": "deadbeef"})
    assert r.status_code == 401
    assert "token" in r.json()["error"]["message"].lower()


@pytest.mark.slow
def test_v1_capabilities_open_without_token_file(isolated_home, client):
    """开发态（没跑 engine start，token 文件不存在）不锁死，避免 `deployfix web` 无法调试。"""
    assert not engine_mod.token_path().exists()
    assert client.get("/api/v1/capabilities").status_code == 200


@pytest.mark.slow
def test_v1_capabilities_shape(isolated_home, client):
    body = client.get("/api/v1/capabilities").json()
    assert body["protocol"] == PROTOCOL_VERSION
    for key in ("engine", "host", "container", "forms", "services",
                "toolchains", "llm", "kb", "capabilities_missing"):
        assert key in body, f"能力表缺 {key}"
    assert set(body["forms"]) >= {"compose", "dockerfile", "local", "script",
                                  "systemd", "helm", "k8s"}
    assert body["host"]["os"] in ("linux", "darwin", "windows")


@pytest.mark.slow
def test_v1_capabilities_never_leaks_api_key(isolated_home, monkeypatch):
    """能力表会进日志/诊断包/远程帧：绝不能带出密钥。"""
    import deployfix.web.app as web_app

    monkeypatch.setattr(web_app, "_load_cfg",
                        lambda: {"llm": {"providers": [
                            {"name": "api", "model": "deepseek-chat",
                             "api_key": "sk-super-secret-value"}]}})
    text = TestClient(create_app()).get("/api/v1/capabilities").text
    assert "sk-super-secret-value" not in text


def test_legacy_api_still_works_without_token(isolated_home, client):
    """旧面（本机 UI 在用）不受 v1 鉴权影响。"""
    assert client.get("/api/meta").status_code == 200
    assert client.get("/").status_code == 200


# ── CLI 接线（客户端壳会调这些命令） ───────────────────────────────────────

@pytest.mark.slow
def test_cli_setup_runs_wizard_steps(isolated_home):
    """v0.14.0：`setup` 是三步向导（LLM → 容器后端 → 自检），不再是能力矩阵打印。

    非 TTY（CliRunner）下应自动只读：不写配置、不装东西。
    """
    result = cli.invoke(app, ["setup", "--no-selfcheck"])
    assert result.exit_code in (0, 1), result.output      # 环境缺项时也会退出 1（阻断）
    assert "开箱向导" in result.output
    assert "LLM" in result.output and "容器后端" in result.output


def test_cli_agent_requires_stdio(isolated_home):
    result = cli.invoke(app, ["agent"])
    assert result.exit_code == 1
    assert "--stdio" in result.output


def test_cli_engine_status_when_not_running(isolated_home):
    result = cli.invoke(app, ["engine", "status"])
    assert result.exit_code == 1
    assert "未运行" in result.output


def test_cli_engine_stop_when_not_running(isolated_home):
    result = cli.invoke(app, ["engine", "stop"])
    assert result.exit_code == 0
    assert "没有在运行" in result.output


def test_cli_engine_help_lists_lifecycle():
    result = cli.invoke(app, ["engine", "--help"])
    assert result.exit_code == 0
    for sub in ("start", "stop", "status"):
        assert sub in result.output
