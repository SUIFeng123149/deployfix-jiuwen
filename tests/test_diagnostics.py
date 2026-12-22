"""诊断包单测（v0.14.2）：脱敏是硬要求，降级是常态。

为什么这些测试重要：诊断包会被用户**发给别人**。一旦打进去一个 api_key，
用户的密钥就泄露到了聊天记录/工单系统里 —— 所以"不含密钥"必须有测试钉住，
而不是靠"我记得脱敏了"。
"""

from __future__ import annotations

import json
import zipfile
from pathlib import Path

import deployfix.config as cfg_mod
from deployfix.diagnostics import (
    Bundle,
    anonymize_paths,
    collect,
    redact,
    redact_toml_text,
    write_bundle,
)

SECRET_KEY = "sk-live-abcdefghijklmnopqrstuvwxyz012345"
SECRET_PAT = "github_pat_11ABCDEFG0abcdefghijklmnop"


# ── 脱敏 ───────────────────────────────────────────────────────────────────

def test_redact_masks_secret_keys():
    out = redact({"llm": {"providers": [{"name": "api", "api_key": SECRET_KEY}]},
                  "kb": {"github_token": SECRET_PAT, "path": "/home/u/kb"}})
    assert out["llm"]["providers"][0]["api_key"] == "***"
    assert out["kb"]["github_token"] == "***"
    assert out["kb"]["path"] == "/home/u/kb"          # 非敏感字段原样保留


def test_redact_keeps_empty_values_empty():
    """空值保持空：收包人才能判断"用户根本没配 key"，而不是"配了个星号"。"""
    assert redact({"api_key": ""})["api_key"] == ""


def test_redact_masks_secret_looking_values_anywhere():
    out = redact({"note": f"我用的 key 是 {SECRET_KEY} 请看看", "list": [SECRET_PAT]})
    assert SECRET_KEY not in json.dumps(out)
    assert SECRET_PAT not in json.dumps(out)
    assert "***" in out["note"]


def test_redact_toml_text_masks_by_key_and_by_value():
    """两道防线：键名兜底（值不像密钥也能抹）+ 值形态（出现在注释/自由文本里也抹）。"""
    text = (
        '[llm]\n'
        f'api_key = "{SECRET_KEY}"\n'
        'github_token = "short-but-still-secret"\n'
        'timeout_s = 240\n'
        f'# 备注：我的 key 是 {SECRET_PAT}\n'
        'empty_token = ""\n'
    )
    out = redact_toml_text(text)
    assert SECRET_KEY not in out and SECRET_PAT not in out
    assert "short-but-still-secret" not in out
    assert 'api_key = "***"' in out
    assert "timeout_s = 240" in out                       # 非敏感行原样
    assert "备注" in out


def test_anonymize_paths():
    assert anonymize_paths("/home/alice/project", "alice") == "/home/<user>/project"
    assert anonymize_paths("/home/bob/x", "alice") == "/home/bob/x"


# ── collect：只读 + 降级 ───────────────────────────────────────────────────

def _prep_home(tmp_path, monkeypatch, *, config_text: str = "", engine_log: str = "") -> Path:
    """把 APP_DIR 指到 tmp（引擎文件、config、sessions.db 都在这里）。"""
    monkeypatch.setattr(cfg_mod, "APP_DIR", tmp_path)
    monkeypatch.setattr(cfg_mod, "CONFIG_FILE", tmp_path / "config.toml")
    if config_text:
        (tmp_path / "config.toml").write_text(config_text, encoding="utf-8")
    engine_dir = tmp_path / "engine"
    engine_dir.mkdir(parents=True, exist_ok=True)
    if engine_log:
        (engine_dir / "engine.log").write_text(engine_log, encoding="utf-8")
    return tmp_path


CONFIG_WITH_SECRETS = f"""\
[llm]
timeout_s = 240

[[llm.providers]]
name = "api"
base_url = "https://api.deepseek.com/v1"
api_key = "{SECRET_KEY}"
priority = 1

[kb]
path = "~/deployfix-data/kb"
github_token = "{SECRET_PAT}"
"""


def test_bundle_never_contains_secrets(tmp_path, monkeypatch):
    """核心回归：zip 里任何文件的任何字节都不得出现密钥。"""
    _prep_home(tmp_path, monkeypatch, config_text=CONFIG_WITH_SECRETS,
               engine_log=f"启动成功（key={SECRET_KEY}）\n")
    bundle = collect({}, build_caps=lambda _cfg: {"protocol": 1, "kb": {"cases": 0}},
                     store=_FakeStore())
    path = write_bundle(bundle, tmp_path / "out")
    with zipfile.ZipFile(path) as zf:
        blob = b"".join(zf.read(name) for name in zf.namelist())
    text = blob.decode("utf-8", "replace")
    assert SECRET_KEY not in text, "api_key 泄漏进诊断包"
    assert SECRET_PAT not in text, "github_token 泄漏进诊断包"
    assert "***" in text
    assert "config.redacted.toml" in zipfile.ZipFile(path).namelist()


def test_bundle_contents_and_manifest(tmp_path, monkeypatch):
    _prep_home(tmp_path, monkeypatch, config_text=CONFIG_WITH_SECRETS)
    bundle = collect({}, build_caps=lambda _cfg: {"protocol": 1, "host": {"os": "linux"}},
                     store=_FakeStore(), sessions=5)
    path = write_bundle(bundle, tmp_path / "out")
    with zipfile.ZipFile(path) as zf:
        names = set(zf.namelist())
        manifest = json.loads(zf.read("manifest.json"))
        caps = json.loads(zf.read("capabilities.json"))
    assert {"meta.json", "capabilities.json", "config.redacted.toml",
            "sessions.json", "README.txt", "manifest.json"} <= names
    assert manifest["meta"]["deployfix"]            # 版本号总是写进 meta
    assert manifest["meta"]["sessions_limit"] == 5  # 参数被如实记录
    assert caps["protocol"] == 1
    assert manifest["files"] == sorted(names - {"manifest.json"})


def test_bundle_degrades_when_pieces_missing(tmp_path, monkeypatch):
    """配置文件/引擎文件都不存在时仍要产得出包，并把缺席原因写清楚。"""
    _prep_home(tmp_path, monkeypatch)                      # 什么都不放
    bundle = collect({}, build_caps=lambda _cfg: {}, store=_FakeStore())
    items = {item["item"] for item in bundle.missing}
    assert "config.redacted.toml" in items
    assert "engine.json" in items
    path = write_bundle(bundle, tmp_path / "out")
    assert path.exists() and path.stat().st_size > 0


def test_collect_survives_broken_collectors(tmp_path, monkeypatch):
    """单个收集器炸了不能毁掉整包（客户端"导出诊断包"必须永远可用）。"""
    _prep_home(tmp_path, monkeypatch, config_text=CONFIG_WITH_SECRETS)

    def boom(_cfg):
        raise RuntimeError("探测炸了")

    class BoomStore:
        def list(self, limit=20):
            raise OSError("数据库锁住了")

    bundle = collect({}, build_caps=boom, store=BoomStore())
    assert any(item["item"] == "capabilities.json" for item in bundle.missing)
    assert any(item["item"] == "sessions.json" for item in bundle.missing)
    assert "meta.json" in bundle.files and "README.txt" in bundle.files


def test_log_tail_is_truncated(tmp_path, monkeypatch):
    _prep_home(tmp_path, monkeypatch, config_text=CONFIG_WITH_SECRETS,
               engine_log="x" * 5000 + "TAIL-MARKER")
    bundle = collect({}, build_caps=lambda _cfg: {}, store=_FakeStore(),
                     log_tail_bytes=1000)
    log = bundle.files["engine.log"].decode()
    assert "TAIL-MARKER" in log and "省略前面" in log
    assert len(log) < 2000


def test_engine_json_never_contains_token(tmp_path, monkeypatch):
    from deployfix.engine import EngineInfo

    _prep_home(tmp_path, monkeypatch, config_text=CONFIG_WITH_SECRETS)
    info = EngineInfo(host="127.0.0.1", port=8988, pid=4321,
                      token="deadbeefdeadbeefdeadbeefdeadbeef",
                      started_at="2026-09-10T00:00:00Z", version="0.14.2",
                      home=str(tmp_path))
    bundle = collect({}, build_caps=lambda _cfg: {}, store=_FakeStore(), engine_info=info)
    payload = json.loads(bundle.files["engine.json"])
    assert payload["port"] == 8988
    assert "token" not in payload
    assert "deadbeef" not in bundle.files["engine.json"].decode()


def test_anonymize_scrubs_username_in_paths(tmp_path, monkeypatch):
    import getpass

    _prep_home(tmp_path, monkeypatch, config_text=CONFIG_WITH_SECRETS)
    monkeypatch.setattr("deployfix.diagnostics.getpass.getuser", lambda: "alice")
    bundle = collect({}, build_caps=lambda _cfg: {"host": {"home": "/home/alice/x"}},
                     store=_FakeStore(), anonymize=True)
    caps = bundle.files["capabilities.json"].decode()
    assert "alice" not in caps and "<user>" in caps
    assert bundle.meta["anonymized"] is True
    _ = getpass  # 保持导入语义（monkeypatch 目标在同一模块）


def test_collect_with_selfcheck_section(tmp_path, monkeypatch):
    """`--selfcheck` 会额外收集自检结论（跑起来慢，所以默认关，必须显式测一次）。"""
    from deployfix.preflight.selfcheck import OK, WARN, Check, Report

    _prep_home(tmp_path, monkeypatch, config_text=CONFIG_WITH_SECRETS)

    def fake_selfcheck(**_kwargs):
        report = Report()
        report.add(Check("docker_cli", "Docker CLI", OK, "docker 命令可用"))
        report.add(Check("ports", "端口占用", WARN, "8080 被占用", fix="换端口"))
        return report

    monkeypatch.setattr("deployfix.preflight.selfcheck.run_selfcheck", fake_selfcheck)
    bundle = collect({}, build_caps=lambda _cfg: {}, store=_FakeStore(), with_selfcheck=True)
    payload = json.loads(bundle.files["selfcheck.json"])
    assert payload["counts"] == {"ok": 1, "warn": 1, "block": 0}
    assert [c["key"] for c in payload["checks"]] == ["docker_cli", "ports"]
    assert payload["checks"][1]["fix"] == "换端口"


class _FakeStore:
    """最小 SessionStore 替身（只要 list）。"""

    def list(self, limit: int = 20):
        return [{"id": "s1", "state": "SUCCESS", "summary": "部署成功",
                 "project_root": "/home/alice/proj", "tokens": 123}][:limit]


# ── CLI / HTTP 接线 ────────────────────────────────────────────────────────

def test_cli_diag_writes_bundle(tmp_path, monkeypatch):
    from typer.testing import CliRunner

    from deployfix.cli.main import app

    _prep_home(tmp_path, monkeypatch, config_text=CONFIG_WITH_SECRETS)
    monkeypatch.setattr("deployfix.diagnostics.collect",
                        lambda *a, **kw: Bundle(files={"meta.json": b"{}"},
                                                meta={"deployfix": "0.14.2"}))
    result = CliRunner().invoke(app, ["diag", "--out", str(tmp_path / "d")])
    assert result.exit_code == 0, result.output
    assert "诊断包已生成" in result.output
    assert list((tmp_path / "d").glob("deployfix-diag-*.zip"))


def test_v1_diagnostics_endpoint(tmp_path, monkeypatch):
    from fastapi.testclient import TestClient

    from deployfix.web.app import create_app

    _prep_home(tmp_path, monkeypatch, config_text=CONFIG_WITH_SECRETS)
    monkeypatch.setattr("deployfix.diagnostics.collect",
                        lambda *a, **kw: Bundle(files={"meta.json": b'{"ok": true}'},
                                                meta={"deployfix": "0.14.2"},
                                                missing=[{"item": "engine.log", "reason": "无"}]))
    client = TestClient(create_app())
    body = client.get("/api/v1/diagnostics").json()
    assert body["meta"]["deployfix"] == "0.14.2"
    assert "meta.json" in body["files"] and body["missing"]


def test_bundle_includes_console_state_for_flash_diagnosis():
    """诊断包里带 `console.json`（v0.39.1）：窗口版产物"终端一直闪"那类问题，
    靠外部数窗口会被测量工具自己的窗口污染 —— 让**进程自己**回答有没有控制台。"""
    bundle = collect({})
    assert "console.json" in bundle.files, "诊断包缺 console.json"
    payload = json.loads(bundle.files["console.json"].decode("utf-8"))
    assert "engine_process" in payload and "has_console" in payload["engine_process"]
