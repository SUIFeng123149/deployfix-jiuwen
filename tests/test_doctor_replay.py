"""doctor 连通性体检 + 终端回放渲染单测。"""

from __future__ import annotations

import json
from io import StringIO
from typing import ClassVar

from rich.console import Console

from deployfix.ui.render import replay_transcript


class FakeGatewayResult:
    def __init__(self, content="OK", ok=True):
        self.content = content
        self.ok = ok


class FakeGateway:
    """按 provider 名决定成败；记录构造参数。"""

    instances: ClassVar[list[dict]] = []

    def __init__(self, providers, timeout=240.0, transport=None, retries_per_provider=3):
        FakeGateway.instances.append(
            {"providers": providers, "timeout": timeout,
             "retries_per_provider": retries_per_provider})
        self.providers = providers

    def chat(self, messages, tools=None, temperature=0.2):
        name = self.providers[0].name
        if name == "bad":
            from deployfix.llm.gateway import LLMError

            raise LLMError("HTTP 401: unauthorized")
        return FakeGatewayResult("OK")


def test_doctor_provider_matrix(monkeypatch):
    import deployfix.doctor as doctor_mod

    monkeypatch.setattr(doctor_mod, "LLMGateway", FakeGateway)
    cfg = {"llm": {"providers": [
        {"name": "api", "base_url": "https://x", "model": "m1", "priority": 1},
        {"name": "bad", "base_url": "https://y", "model": "m2", "priority": 2},
    ]}}
    results = doctor_mod.run(cfg, timeout_s=5.0)
    assert len(results) == 2
    assert results[0]["ok"] is True
    assert results[1]["ok"] is False
    assert "401" in results[1]["detail"]
    assert doctor_mod.any_ok(results) is True
    # 每个 provider 单独构造网关（retries=1，快速失败）
    assert all(i["retries_per_provider"] == 1 for i in FakeGateway.instances)


def test_doctor_no_providers():
    from deployfix.doctor import any_ok
    from deployfix.doctor import run as run_doctor

    results = run_doctor({"llm": {}}, timeout_s=1.0)
    assert len(results) == 1 and results[0]["ok"] is False
    assert any_ok(results) is False


def test_embedding_status_local_model_cached(monkeypatch, tmp_path):
    """本地模型缓存已下载 → ok；未下载 → 提示（不加载模型，秒级）。"""
    from deployfix.doctor import embedding_status

    cache = tmp_path / "models"
    monkeypatch.setenv("DEPLOYFIX_EMBED_CACHE", str(cache))
    cfg = {"embedding": {"mode": "local", "model": "sentence-transformers/paraphrase-x"}}
    assert embedding_status(cfg)["ok"] is False

    (cache / "models--sentence-transformers--paraphrase-x").mkdir(parents=True)
    status = embedding_status(cfg)
    assert status["ok"] is True
    assert "已缓存" in status["detail"]


def test_embedding_status_api_mode():
    from deployfix.doctor import embedding_status

    status = embedding_status({"embedding": {"mode": "api"}})
    assert status["ok"] is True and status["mode"] == "api"


def test_replay_transcript_renders(tmp_path):
    """终端回放：run_start/llm/tool 三类记录逐个输出（与 Web 回放同源）。"""
    session = tmp_path / "session"
    session.mkdir()
    with (session / "transcript.jsonl").open("w", encoding="utf-8") as fh:
        fh.write(json.dumps({"kind": "run_start", "session_id": "s1",
                             "project": "/p"}, ensure_ascii=False) + "\n")
        fh.write(json.dumps({"kind": "llm", "provider": "api",
                             "content": "先看日志", "tool_calls": [
                                 {"name": "exec_command", "args": {"argv": ["ls"]}}]},
                            ensure_ascii=False) + "\n")
        fh.write(json.dumps({"kind": "tool", "name": "exec_command", "ok": True,
                             "args": {"argv": ["ls"]}, "output_tail": "config/\nmain.py"},
                            ensure_ascii=False) + "\n")

    buf = StringIO()
    console = Console(file=buf, force_terminal=False)
    count = replay_transcript(console, session, fast=True)   # fast：测试不等待节奏
    out = buf.getvalue()
    assert count == 3
    assert "s1" in out and "先看日志" in out and "exec_command" in out


def test_replay_missing_transcript(tmp_path):
    buf = StringIO()
    console = Console(file=buf, force_terminal=False)
    assert replay_transcript(console, tmp_path / "nope") == 0
    assert "无回放轨迹" in buf.getvalue()


def test_verdict_title_mapping():
    """终局判定标签 → 面板标题；识别不出 → 默认。"""
    from deployfix.ui.render import verdict_title

    assert verdict_title("【终局判定】\n无法复现\n本机无集群") == "⚠ 无法复现 — 需要补充环境/信息"
    assert verdict_title("【终局判定】\n健康无异常\n清单检查通过") == "✅ 仓库健康 — 无需修复"
    assert verdict_title("【终局判定】\n有故障未修复\n根因未定位") == "✗ 有故障未修复 — 需人工排查"
    assert verdict_title("【终局判定】\n有进展未完成\n验证未通过") == "⚠ 有进展未完成 — 可 resume 续诊"
    # mark_stuck 自述（无标签段）→ 关键词兜底
    assert verdict_title("环境缺少 k8s 集群，无法部署/复现") == "⚠ 无法复现 — 需要补充环境/信息"
    assert verdict_title("连续 10 轮探索未推进（仅有只读操作）——已自动转人工") is None
    assert verdict_title("") is None
