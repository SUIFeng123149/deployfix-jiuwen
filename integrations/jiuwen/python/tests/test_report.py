"""对照报告生成器的判据：不许凭空造数字。"""
from __future__ import annotations

import importlib.util
import pathlib

HERE = pathlib.Path(__file__).resolve().parents[2]  # tests → python → integrations/jiuwen
SPEC = importlib.util.spec_from_file_location("report", HERE / "verify" / "report.py")
report = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(report)


def test_missing_data_is_reported_as_not_run():
    text = report.build(None, None)
    assert "未跑" in text
    assert "0.00" not in text.split("## 1. 指标与判定")[0], "没跑过不许出现看起来像结果的数字"


def test_numbers_come_from_eval_payload():
    single = {"runs": [
        {"success": True, "duration_s": 10, "tokens": {"prompt_tokens": 100, "completion_tokens": 50}},
        {"success": False, "duration_s": 20, "tokens": {"prompt_tokens": 200, "completion_tokens": 100}},
    ]}
    multi = {"runs": [
        {"success": True, "duration_s": 8, "tokens": {"prompt_tokens": 60, "completion_tokens": 40}},
        {"success": True, "duration_s": 12, "tokens": {"prompt_tokens": 80, "completion_tokens": 60}},
    ]}
    text = report.build(single, multi)
    assert "50.0%" in text, "单体档成功率应当按 1/2 算"
    assert "100.0%" in text, "多 Agent 档成功率应当按 2/2 算"
    assert "225" in text, "单体平均 token = (150+300)/2"
    assert "120" in text, "多 Agent 平均 token = (100+140)/2"


def test_empty_usage_is_not_zero():
    payload = {"runs": [{"success": True, "duration_s": 5}]}
    row, summary = report.summarize(payload, "x")
    assert row.split("|")[4].strip() != "0", "拿不到用量要写「未采集」，不许写 0"
    assert summary["avg_tokens"] is None, "没有用量就该是 None（不是 0）"


def test_verdict_says_not_judgeable_when_one_tier_missing():
    """只跑了一档就不许下结论 —— 「缺数据」不是「通过」。"""
    _, single = report.summarize({"runs": [{"success": True, "duration_s": 5}]}, "单体")
    lines = report.verdict(single, {"runs": 0})
    assert any("无法判定" in line for line in lines)


def test_verdict_flags_token_regression_honestly():
    """token 超标就写「未达标」，不许润色成「基本符合」。"""
    single = {"runs": 10, "success_rate": 0.8, "avg_tokens": 100.0}
    multi = {"runs": 10, "success_rate": 0.8, "avg_tokens": 95.0}
    joined = " ".join(report.verdict(single, multi))
    assert "未达标" in joined, "95 vs 100 只降 5%，远不够 20%"
    assert "-5.0%" in joined, "要给出实际降幅，而不是只说「未达标」"


def test_verdict_passes_when_token_under_80_percent():
    single = {"runs": 10, "success_rate": 0.8, "avg_tokens": 100.0}
    multi = {"runs": 10, "success_rate": 0.9, "avg_tokens": 70.0}
    joined = " ".join(report.verdict(single, multi))
    assert "成功率 **达标**" in joined
    assert "token **达标**" in joined
