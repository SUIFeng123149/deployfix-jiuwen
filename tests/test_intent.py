"""自然语言入口：意图判定（LLM + 规则兜底）与路径提取单测（v0.9.0）。"""

from __future__ import annotations

import json

import pytest

from deployfix.intake.intent import (
    INTENTS,
    _clean_location,
    _extract_location,
    _hit,
    _rule_fallback,
    classify_intent,
)
from deployfix.llm.gateway import LLMResult


class _StubGateway:
    def __init__(self, content: str, fail: bool = False):
        self._content = content
        self._fail = fail

    def chat(self, messages, tools=None, temperature=0.2, **kw):
        if self._fail:
            raise RuntimeError("llm 不可用")
        return LLMResult(content=self._content)


def test_llm_classify_deploy_with_location():
    gw = _StubGateway(json.dumps({"intent": "deploy", "location": "/home/u/proj",
                                  "note": "部署这个项目"}))
    d = classify_intent("帮我把 /home/u/proj 部署起来", gateway=gw)
    assert d.intent == "deploy" and d.location == "/home/u/proj"
    assert d.confidence == "llm" and d.label == "部署项目"


def test_llm_classify_preflight_and_debug():
    gw = _StubGateway(json.dumps({"intent": "preflight", "location": None,
                                  "note": "需要什么环境"}))
    assert classify_intent("部署这个项目需要什么环境", gateway=gw).intent == "preflight"
    gw = _StubGateway(json.dumps({"intent": "debug", "location": None, "note": "卡住了"}))
    assert classify_intent("项目部署到一半卡住了", gateway=gw).intent == "debug"


def test_llm_bad_json_falls_back_to_rules():
    gw = _StubGateway("抱歉，我无法解析。")
    d = classify_intent("部署这个项目需要什么环境（jdk 1.8）", gateway=gw)
    assert d.confidence == "rules" and d.intent == "preflight"


def test_llm_unavailable_falls_back_to_rules():
    gw = _StubGateway("", fail=True)
    d = classify_intent("把项目部署起来", gateway=gw)
    assert d.confidence == "rules" and d.intent == "deploy"


def test_rules_triage_priority():
    """关键词优先级：debug（"卡住"）> preflight（"环境"）> deploy（缺省）。"""
    assert _rule_fallback("项目部署到一半卡住了，报错 500").intent == "debug"
    assert _rule_fallback("部署该项目需要哪些环境组件").intent == "preflight"
    assert _rule_fallback("帮我把项目部署运行起来").intent == "deploy"
    assert _rule_fallback("帮我把项目部署起来需要什么环境").intent == "preflight"


def test_location_extraction():
    assert _extract_location("把 /opt/apps/my-service 部署一下") == "/opt/apps/my-service"
    assert _extract_location("部署 D:\\work\\proj 项目") == "D:\\work\\proj"
    assert _extract_location("git clone https://github.com/a/b.git 来部署") == "https://github.com/a/b.git"
    assert _extract_location("我想部署一个项目") is None


def test_rule_location_carries_through():
    d = _rule_fallback("把 /mnt/d/demo 跑起来")
    assert d.location == "/mnt/d/demo" and d.intent == "deploy"


def test_clean_location_normalizes_placeholders():
    """LLM 常把"没有路径"写成字符串 "null"/"None"（v0.9.4 实测：被当成目录名）。"""
    assert _clean_location("null") is None
    assert _clean_location(" NULL ") is None
    assert _clean_location("None") is None
    assert _clean_location("无") is None
    assert _clean_location("未提及") is None
    assert _clean_location("") is None
    assert _clean_location(None) is None
    assert _clean_location({"a": 1}) is None
    assert _clean_location('"/opt/app"') == "/opt/app"


def test_llm_nullish_location_falls_back_to_regex():
    gw = _StubGateway(json.dumps({"intent": "deploy", "location": "null", "note": "部署"}))
    d = classify_intent("把 /opt/apps/demo 部署起来", gateway=gw)
    assert d.location == "/opt/apps/demo" and d.confidence == "llm"

    gw = _StubGateway(json.dumps({"intent": "deploy", "location": "null", "note": "部署 flink"}))
    d = classify_intent("帮我把 flink 用 docker 部署起来", gateway=gw)
    assert d.location is None and d.note == "部署 flink"      # 不能是字符串 "null"


def test_llm_nullish_note_falls_back_to_input():
    gw = _StubGateway(json.dumps({"intent": "debug", "location": None, "note": "null"}))
    d = classify_intent("项目部署到一半卡住了", gateway=gw)
    assert d.note == "项目部署到一半卡住了"


# ── v0.11.8：LLM 把「URL + 说明文字」整段当 location ──────────────────────

_DIRTY_URL = "https://github.com/YunaiV/ruoyi-vue-pro 帮我给这个项目部署下来"


def test_llm_location_with_prose_tail_is_cleaned():
    """用户实测：git clone 收到带空格的 URL → URL using bad/illegal format。"""
    gw = _StubGateway(json.dumps({"intent": "deploy", "location": _DIRTY_URL,
                                  "note": "部署 ruoyi-vue-pro"}))
    d = classify_intent(_DIRTY_URL, gateway=gw)
    assert d.location == "https://github.com/YunaiV/ruoyi-vue-pro"
    assert " " not in d.location


def test_llm_location_prose_variants_cleaned():
    for raw in (
        "https://github.com/a/b.git 帮我部署",
        "https://github.com/a/b（这个项目）",
        "git@github.com:a/b.git 部署一下",
        "  https://github.com/a/b  ",
    ):
        gw = _StubGateway(json.dumps({"intent": "deploy", "location": raw, "note": "x"}))
        d = classify_intent("部署这个项目", gateway=gw)
        assert d.location in ("https://github.com/a/b.git", "https://github.com/a/b",
                              "git@github.com:a/b.git"), f"未清洗: {raw!r} → {d.location!r}"


def test_local_path_with_space_kept():
    """本地路径**可能**含空格，不能被当成"URL + 说明"截断。"""
    gw = _StubGateway(json.dumps({"intent": "deploy", "location": "/mnt/d/my app",
                                  "note": "部署"}))
    d = classify_intent("把 /mnt/d/my app 部署起来", gateway=gw)
    assert d.location == "/mnt/d/my app"


# ── v0.41.0：other 意图 / 降级可见 / config 真的被用上 ──────────────────────

def test_intents_include_other():
    assert INTENTS == ("deploy", "preflight", "debug", "other")


def test_llm_other_intent_label():
    """说清了但与部署无关 → other（不再硬塞进 deploy 直接开工）。"""
    gw = _StubGateway(json.dumps({"intent": "other", "location": None, "note": "问天气"}))
    d = classify_intent("今天天气怎么样", gateway=gw)
    assert d.intent == "other" and d.confidence == "llm"
    assert d.label == "与部署无关/没说清" and d.degraded is False


def test_rule_fallback_unrelated_text_is_other():
    """规则兜底也不再一律判 deploy：没有部署语义线索 → other。"""
    for text in ("你好", "今天天气怎么样", "帮个忙", "你叫什么名字", "谢谢"):
        assert _rule_fallback(text).intent == "other", text
    # 有部署语义或给了路径 → 仍是 deploy（入口可用性不能退化）
    assert _rule_fallback("帮我装一个 redis").intent == "deploy"
    assert _rule_fallback("/opt/apps/demo").intent == "deploy"


def test_hit_supports_regex_keys():
    """`_DEPLOY_KEYS` 里的 `把.*部署` 是正则条目（纯子串永远匹配不上）。"""
    assert _hit("能不能把线上的东西部署一下", ("把.*部署",)) is True
    assert _hit("部署一下", ("把.*部署",)) is False
    assert _hit("卡住了", ("卡住",)) is True


def test_degrade_reason_is_recorded_for_each_failure_mode():
    d = classify_intent("把项目部署起来", gateway=_StubGateway("", fail=True))
    assert d.confidence == "rules" and "模型调用失败" in d.degrade_reason
    assert d.degraded is True
    d = classify_intent("把项目部署起来", gateway=_StubGateway("我不会解析。"))
    assert d.confidence == "rules" and "JSON" in d.degrade_reason


def test_gateway_build_failure_degrades_with_reason(monkeypatch):
    def boom(*a, **kw):
        raise RuntimeError("配置里没有 provider")

    monkeypatch.setattr("deployfix.intake.intent.gateway_for_config", boom)
    d = classify_intent("把项目部署起来", config={})
    assert d.confidence == "rules" and "配置里没有 provider" in d.degrade_reason


def test_config_is_forwarded_to_gateway(monkeypatch):
    """实测踩到：`classify_intent(config=...)` 收了 config 却从没用过——
    配置里换 provider/超时对入口无效（永远读默认文件 + 写死 60s）。"""
    captured: dict = {}

    def fake_factory(cfg, **kw):
        captured["cfg"] = cfg
        captured["kw"] = kw
        return _StubGateway(json.dumps({"intent": "deploy", "location": None, "note": "x"}))

    monkeypatch.setattr("deployfix.intake.intent.gateway_for_config", fake_factory)
    cfg = {"llm": {"timeout_s": 42, "providers": [{"name": "p", "model": "m"}]}}
    d = classify_intent("把项目部署起来", config=cfg)
    assert d.intent == "deploy" and d.confidence == "llm"
    assert captured["cfg"] is cfg
    assert captured["kw"].get("retries_per_provider") == 1       # 入口是"快判"，不重试链
    assert "timeout" not in captured["kw"]                        # 超时由 gateway_for_config 从配置取


def test_injected_gateway_still_wins(monkeypatch):
    """测试注入 gateway 时不该再去读配置建网关。"""
    monkeypatch.setattr("deployfix.intake.intent.gateway_for_config",
                        lambda *a, **kw: pytest.fail("注入 gateway 时不该建新网关"))
    gw = _StubGateway(json.dumps({"intent": "preflight", "location": None, "note": "x"}))
    assert classify_intent("需要什么环境", config={"llm": {}}, gateway=gw).intent == "preflight"
