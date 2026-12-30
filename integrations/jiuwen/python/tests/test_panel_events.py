"""The N6 source contains executed steps, never placeholder panel data."""
from __future__ import annotations

import importlib.util
import json
from pathlib import Path

import pytest

from ojw.agents import orchestrator

VERIFY = Path(__file__).resolve().parents[2] / "verify"


def _panel_events():
    spec = importlib.util.spec_from_file_location(
        "panel_events", VERIFY / "panel-events.py"
    )
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def test_recorded_steps_preserve_actual_timing_and_handoff():
    result = orchestrator.run(
        "/tmp/project",
        call_tool=lambda name, args: {"ok": True, "text": name, "data": None},
    )
    seen = result.steps
    rows = orchestrator.recorded_steps(result, "compose-basic")
    assert len(rows) == len(seen) == 3
    assert [row["agent"] for row in rows] == [
        "IntakeScout", "DependencyPlanner", "Verifier",
    ]
    assert all(row["ts"] == step.started_ms and row["ts"] > 0 for row, step in zip(rows, seen))
    assert [row["handoff_to"] for row in rows] == ["PLAN", "VERIFY", ""]
    assert all(row["reason"] and row["scenario"] == "compose-basic" for row in rows)


def test_completed_deploy_skips_diagnoser_in_the_actual_sequence():
    successful = orchestrator.run(
        "/tmp/project",
        call_tool=lambda _name, _args: {"ok": True, "text": "", "data": None},
    )
    assert [step.state for step in successful.steps] == [
        "INTAKE", "PLAN", "VERIFY",
    ]


def test_extractor_rejects_aggregate_only_results(tmp_path):
    module = _panel_events()
    source = tmp_path / "aggregate.json"
    source.write_text(json.dumps({"results": [{"scenario": "x", "passed": True}]}))
    out = tmp_path / "events.jsonl"
    assert module.main([str(source), "--out", str(out)]) == 0
    assert not out.exists()


def test_extractor_keeps_sequence_clock_and_reason(tmp_path):
    module = _panel_events()
    source = tmp_path / "recorded.json"
    source.write_text(json.dumps({"results": [{
        "scenario": "compose-basic",
        "steps": [{
            "seq": 3, "ts": 1766397600000,
            "agent": "Diagnoser", "action": "定位根因",
            "handoff_to": "Verifier", "reason": "证据已取到",
        }],
    }]}))
    out = tmp_path / "events.jsonl"
    module.main([str(source), "--out", str(out)])
    rows = [json.loads(line) for line in out.read_text(encoding="utf-8").splitlines()]
    assert rows == [{
        "seq": 3, "ts": 1766397600000,
        "agent": "Diagnoser", "action": "定位根因",
        "handoff_to": "Verifier", "reason": "证据已取到",
        "scenario": "compose-basic",
    }]


def test_extractor_follows_execution_order_not_timestamp(tmp_path):
    module = _panel_events()
    source = tmp_path / "recorded.json"
    source.write_text(json.dumps({"results": [
        {"scenario": "first", "steps": [{
            "seq": 1, "ts": 2, "agent": "A", "action": "a",
            "handoff_to": "B", "reason": "first",
        }]},
        {"scenario": "last", "steps": [{
            "seq": 1, "ts": 1, "agent": "B", "action": "b",
            "handoff_to": "C", "reason": "last",
        }]},
    ]}), encoding="utf-8")
    events = module.extract(json.loads(source.read_text(encoding="utf-8")))
    assert [event["agent"] for event in events] == ["B"]


def test_eval_step_recorder_extracts_only_workflow_steps():
    module = _panel_events()
    record = {}
    module.record_steps({
        "steps": [
            {
                "seq": 1, "ts": 1766397600000,
                "agent": "IntakeScout", "action": "侦察",
                "handoff_to": "DependencyPlanner", "reason": "已完成",
            },
            {
                "seq": 2, "ts": 1766397601000,
                "agent": "DependencyPlanner", "action": "编排",
                "handoff_to": "Diagnoser", "reason": "顺序已确认",
            },
        ],
    }, record, "compose-basic")
    assert [step["agent"] for step in record["steps"]] == [
        "IntakeScout", "DependencyPlanner",
    ]
    assert all(step["scenario"] == "compose-basic" for step in record["steps"])
    with pytest.raises(RuntimeError, match="no concrete trace steps"):
        module.record_steps({"passed": True}, {}, "aggregate-only")
