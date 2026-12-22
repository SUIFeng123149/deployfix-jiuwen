"""设置项内核单测（v0.43.0）：写配置不破坏用户文件 + 校验说人话 + 密钥不回显。

用户诉求："客户端里没有设置页面，LLM 名称/密钥、是否容器化部署这些基础项都不存在"。
这份测试守住三件最容易出事的地方：

1. **写配置不能毁文件**：config.toml 是用户可能手改过、带注释的文档 —— 行级替换、
   注释保留、备份只留最早那份、值没变就不动文件（幂等）；
2. **白名单 + 人话校验**：未知路径 / 类型不符 / 超范围 / 空供应商都要挡住并说清原因；
3. **密钥纪律**：API 与 CLI 都不回显完整 key，提交空值 = **不改**（不能用空值覆盖）。
"""

from __future__ import annotations

from pathlib import Path

import pytest

from deployfix import config as cfg
from deployfix import settings as st

REAL_KEY = "sk-live-0123456789abcdef"


@pytest.fixture
def home(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> Path:
    """隔离配置路径（两条防线：DEPLOYFIX_HOME + 导入期常量）。"""
    monkeypatch.setattr(cfg, "APP_DIR", tmp_path)
    monkeypatch.setattr(cfg, "CONFIG_FILE", tmp_path / "config.toml")
    monkeypatch.setenv("DEPLOYFIX_HOME", str(tmp_path))
    cfg.write_default_config(path=tmp_path / "config.toml", force=True)
    return tmp_path


def _text(home: Path) -> str:
    return (home / "config.toml").read_text(encoding="utf-8")


# ── ① 写配置：行级、保留注释、幂等、备份 ────────────────────────────────────
def test_set_scalar_keeps_comments_and_format(home: Path):
    before = _text(home)
    assert cfg.set_config_value("llm", "timeout_s", 300) is True
    after = _text(home)
    assert "timeout_s = 300" in after
    assert "# provider 链：按 priority 顺序尝试" in after, "注释被吃掉了"
    # 只改一行（其余字节原样）
    diff = [ln for ln in zip(before.splitlines(), after.splitlines(), strict=False) if ln[0] != ln[1]]
    assert len(diff) == 1, f"改动不该超过一行：{diff}"


def test_set_scalar_is_idempotent(home: Path):
    cfg.set_config_value("llm", "timeout_s", 300)
    stamp = (home / "config.toml").read_text(encoding="utf-8")
    assert cfg.set_config_value("llm", "timeout_s", 300) is False     # 值没变：不写
    assert (home / "config.toml").read_text(encoding="utf-8") == stamp
    assert cfg.write_config_values(scalars=[("llm", "timeout_s", 300)]) == []


def test_set_scalar_inserts_missing_key_into_section(home: Path):
    """用户删过某个键时，设置页写它要能补回来（插在段内，不新建段）。"""
    path = home / "config.toml"
    text = path.read_text(encoding="utf-8").replace("log_tail_lines = 30\n", "")
    path.write_text(text, encoding="utf-8")
    assert cfg.set_config_value("agent", "log_tail_lines", 50) is True
    assert "log_tail_lines = 50" in _text(home)
    assert cfg.load_config(path)["agent"]["log_tail_lines"] == 50


def test_set_scalar_creates_missing_section(home: Path):
    path = home / "config.toml"
    path.write_text("[llm]\ntimeout_s = 240\n", encoding="utf-8")
    assert cfg.set_config_value("settings_probe", "answer", 42) is True
    assert cfg.load_config(path)["settings_probe"]["answer"] == 42


def test_backup_written_once_and_kept(home: Path):
    backup = home / "config.toml.bak"
    original = _text(home)
    cfg.set_config_value("llm", "timeout_s", 111)
    assert cfg.load_config(home / "config.toml.bak")["llm"]["timeout_s"] == 240
    cfg.set_config_value("llm", "timeout_s", 222)
    assert backup.read_text(encoding="utf-8") == original, "备份被后续改动覆盖了"


def test_list_value_roundtrip(home: Path):
    cfg.write_config_values(scalars=[("mirror", "container_registries",
                                      ["a.example", "b.example"])])
    assert cfg.load_config(home / "config.toml")["mirror"]["container_registries"] == [
        "a.example", "b.example"]


def test_toml_value_rendering():
    assert cfg.toml_value(True) == "true"
    assert cfg.toml_value(30) == "30"
    assert cfg.toml_value("x") == '"x"'
    assert cfg.toml_value(["a", "b"]) == '["a", "b"]'
    assert cfg.toml_value('say "hi"') == '"say \\"hi\\""'


# ── ② spec 与校验 ─────────────────────────────────────────────────────────
def test_snapshot_shape_and_defaults(home: Path):
    snap = st.snapshot()
    assert snap["config_path"].endswith("config.toml")
    items = {i["path"]: i for g in snap["groups"] for i in g["items"]}
    assert "llm.timeout_s" in items and "selfcheck.block_on_error" in items
    assert "mirror.container_registries" in items and "update.manifest_url" in items
    assert items["llm.timeout_s"]["default"] == 240
    assert items["llm.timeout_s"]["scope_text"] == "新会话生效"
    assert items["llm.providers"]["kind"] == "providers"


def test_snapshot_never_exposes_real_key(home: Path):
    """把真 key 写进配置 → 快照里不许出现它（只有掩码）。"""
    st.apply([{"path": "llm.providers", "value": [
        {"name": "api", "base_url": "https://api.deepseek.com/v1",
         "model": "deepseek-chat", "api_key": REAL_KEY, "priority": 1}]}])
    snap = st.snapshot()
    blob = repr(snap)
    assert REAL_KEY not in blob, "完整密钥出现在设置快照里"
    row = snap["groups"][0]["items"][0]["value"][0]
    assert row["has_key"] is True and row["api_key"] == "" and "…" in row["key_hint"]


def test_coerce_errors_are_actionable(home: Path):
    cases = [("llm.timeout_s", "abc", "要填数字"),
             ("llm.timeout_s", 5, "不能小于"),
             ("llm.timeout_s", 99999, "不能大于"),
             ("approval.tier1", "随便", "只能选"),
             ("selfcheck.block_on_error", "也许", "开/关")]
    for path, value, needle in cases:
        with pytest.raises(st.SettingsError) as exc:
            st.apply([{"path": path, "value": value}])
        assert needle in str(exc.value), f"{path}={value!r} → {exc.value}"


def test_apply_rejects_unknown_path(home: Path):
    with pytest.raises(st.SettingsError) as exc:
        st.apply([{"path": "llm.api_key", "value": "sk-x"}])
    assert "未知设置项" in str(exc.value)


def test_bool_accepts_chinese_words(home: Path):
    st.apply([{"path": "selfcheck.auto_pull", "value": "关"}])
    assert cfg.load_config(home / "config.toml")["selfcheck"]["auto_pull"] is False


def test_apply_reports_changed_and_scopes(home: Path):
    result = st.apply([{"path": "llm.timeout_s", "value": 300},
                       {"path": "selfcheck.enabled", "value": False}])
    assert set(result["changed"]) == {"llm.timeout_s", "selfcheck.enabled"}
    assert "新会话生效" in result["scopes"]
    assert result["config_path"].endswith("config.toml")


def test_apply_empty_items_rejected(home: Path):
    with pytest.raises(st.SettingsError):
        st.apply([])


# ── ③ 供应商：密钥留空 = 不改，校验到位 ────────────────────────────────────
def test_providers_blank_key_keeps_existing(home: Path):
    st.apply([{"path": "llm.providers", "value": [
        {"name": "api", "base_url": "https://api.deepseek.com/v1",
         "model": "deepseek-chat", "api_key": REAL_KEY, "priority": 1},
        {"name": "ollama", "base_url": "http://localhost:11434/v1",
         "model": "qwen2.5:14b", "priority": 2}]}])
    # 再改模型名，key 留空 → 原 key 必须留着
    st.apply([{"path": "llm.providers", "value": [
        {"name": "api", "base_url": "https://api.deepseek.com/v1",
         "model": "deepseek-reasoner", "api_key": "", "priority": 1},
        {"name": "ollama", "base_url": "http://localhost:11434/v1",
         "model": "qwen2.5:14b", "priority": 2}]}])
    providers = cfg.load_config(home / "config.toml")["llm"]["providers"]
    assert providers[0]["model"] == "deepseek-reasoner"
    assert providers[0]["api_key"] == REAL_KEY, "空值把已配置的 key 覆盖了"


def test_providers_add_and_remove(home: Path):
    st.apply([{"path": "llm.providers", "value": [
        {"name": "api", "base_url": "https://api.deepseek.com/v1",
         "model": "deepseek-chat", "api_key": "sk-a", "priority": 1},
        {"name": "third", "base_url": "https://api.example.com/v1",
         "model": "gpt-4o-mini", "api_key": "sk-b", "priority": 2}]}])
    names = [p["name"] for p in cfg.load_config(home / "config.toml")["llm"]["providers"]]
    assert names == ["api", "third"]
    # 删掉一个
    st.apply([{"path": "llm.providers", "value": [
        {"name": "api", "base_url": "https://api.deepseek.com/v1",
         "model": "deepseek-chat", "api_key": "", "priority": 1}]}])
    rows = cfg.load_config(home / "config.toml")["llm"]["providers"]
    assert [p["name"] for p in rows] == ["api"]
    assert "# provider 链：按 priority 顺序尝试" in _text(home), "重写 provider 段吃掉了注释"


def test_providers_validation(home: Path):
    with pytest.raises(st.SettingsError) as exc:
        st.apply([{"path": "llm.providers", "value": []}])
    assert "至少要保留一个" in str(exc.value)
    with pytest.raises(st.SettingsError) as exc:
        st.apply([{"path": "llm.providers", "value": [{"name": "x", "model": ""}]}])
    assert "缺少 model" in str(exc.value)
    with pytest.raises(st.SettingsError) as exc:
        st.apply([{"path": "llm.providers", "value": [{"name": "", "model": "m"}]}])
    assert "缺少 name" in str(exc.value)


def test_apply_does_not_touch_other_sections(home: Path):
    """改设置不能顺手改别的东西（例如把我没登记的键也重排）。"""
    before = {k: v for k, v in cfg.load_config(home / "config.toml").items()
              if k not in ("llm", "selfcheck")}
    st.apply([{"path": "llm.timeout_s", "value": 300},
              {"path": "selfcheck.enabled", "value": False}])
    after = {k: v for k, v in cfg.load_config(home / "config.toml").items()
             if k not in ("llm", "selfcheck")}
    assert before == after
