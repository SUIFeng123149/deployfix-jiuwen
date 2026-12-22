"""配置系统单测。"""

from __future__ import annotations

import pytest

from deployfix.config import ConfigError, load_config, write_default_config


def test_write_default_and_load(tmp_path):
    path = write_default_config(tmp_path / "config.toml")
    assert path.exists()
    cfg = load_config(path)
    assert cfg["llm"]["providers"][0]["name"] == "api"
    assert cfg["embedding"]["mode"] == "local"
    assert cfg["approval"]["tier3"] == "danger"


def test_write_existing_raises(tmp_path):
    path = write_default_config(tmp_path / "config.toml")
    with pytest.raises(FileExistsError):
        write_default_config(path)
    # force 可覆盖
    assert write_default_config(path, force=True) == path


def test_load_missing_file_returns_defaults(tmp_path):
    cfg = load_config(tmp_path / "config.toml")
    assert cfg["agent"]["max_iterations"] == 30


def test_merge_user_overrides(tmp_path):
    path = tmp_path / "config.toml"
    path.write_text("[agent]\nmax_iterations = 12\n", encoding="utf-8")
    cfg = load_config(path)
    assert cfg["agent"]["max_iterations"] == 12
    assert cfg["approval"]["tier0"] == "auto"      # 默认值保留
    assert cfg["llm"]["providers"][0]["model"] == "deepseek-chat"


def test_invalid_toml_raises(tmp_path):
    path = tmp_path / "config.toml"
    path.write_text("[agent\nmax_iterations = ", encoding="utf-8")
    with pytest.raises(ConfigError):
        load_config(path)


# ── v0.56.16：新机器/解压包第一次用就必须能用（用户报的"没有 config.toml 导致无法使用"）──

def test_fresh_home_gets_config_created(tmp_path, monkeypatch):
    """`load_config()`（真实用户配置路径）缺文件时要**自动生成默认配置**。

    修之前：`deployfix config set` / 界面设置页保存都抛
    `ConfigError: <path> 不存在：先运行 deployfix init 生成默认配置`
    —— 解压 zip 到新机器的人根本不知道该跑 init。
    """
    from deployfix import config as cfg

    home = tmp_path / "fresh-home"
    monkeypatch.setenv("DEPLOYFIX_HOME", str(home))
    assert not (home / "config.toml").exists()

    data = cfg.load_config()
    path = home / "config.toml"
    assert path.exists(), "读配置就该把默认配置落盘（新机器第一次用）"
    assert path.read_text(encoding="utf-8") == cfg.DEFAULT_CONFIG_TOML
    assert data["agent"]["budget_tokens"] == cfg.DEFAULTS["agent"]["budget_tokens"]


def test_setting_change_works_on_fresh_machine(tmp_path, monkeypatch):
    """新机器上"改设置"必须直接成功（界面粘 LLM key 走同一条内核）。"""
    from deployfix import config as cfg

    home = tmp_path / "fresh-home2"
    monkeypatch.setenv("DEPLOYFIX_HOME", str(home))
    changed = cfg.set_config_value("agent", "budget_tokens", 1234567)
    assert changed, "缺文件时应先建默认配置再改，而不是拒绝"
    assert cfg.load_config()["agent"]["budget_tokens"] == 1234567
    text = (home / "config.toml").read_text(encoding="utf-8")
    assert "budget_tokens = 1234567" in text, "改的是文件本身，能被用户手改"


def test_ensure_user_config_never_touches_existing(tmp_path, monkeypatch):
    """幂等：已有配置（含用户手改与注释）一个字都不许动。"""
    from deployfix import config as cfg

    home = tmp_path / "home3"
    home.mkdir(parents=True)
    mine = "# 我手写的注释\n[agent]\nbudget_tokens = 999\n"
    (home / "config.toml").write_text(mine, encoding="utf-8")
    monkeypatch.setenv("DEPLOYFIX_HOME", str(home))

    cfg.ensure_user_config()
    cfg.load_config()
    assert (home / "config.toml").read_text(encoding="utf-8") == mine
    assert cfg.load_config()["agent"]["budget_tokens"] == 999
