"""Write only executed eval samples into the N6 panel's reviewed JSONL source.

JSONL is used because its appended records are independently parseable. An eval
JSON file can contain both a result summary and provenance events; the panel
server also recognizes that provenance-only file directly.
"""
from __future__ import annotations

import argparse
import datetime
import json
import pathlib
from typing import Any


EVENT_KEYS = ("seq", "ts", "agent", "action", "handoff_to", "reason")


def record_steps(result: Any, record: dict[str, Any], scenario: str) -> None:
    """Attach only concrete workflow steps to an eval result; never synthesize rows."""
    if not isinstance(result, dict) or not isinstance(result.get("steps"), list):
        raise RuntimeError("assembled workflow returned no concrete trace steps")
    rows = []
    for seq, step in enumerate(result["steps"], 1):
        if not isinstance(step, dict):
            raise RuntimeError("assembled workflow returned a non-object trace step")
        row = {
            "seq": seq,
            "ts": step.get("started_ms", step.get("ts")),
            "agent": step.get("agent"),
            "action": step.get("action"),
            "handoff_to": step.get("handoff_to") or "",
            "reason": step.get("reason"),
            "scenario": scenario,
            "ended_ms": step.get("ended_ms"),
            "ok": step.get("ok"),
        }
        if (
            not isinstance(row["ts"], int)
            or row["ts"] <= 0
            or not row["agent"]
            or not row["action"]
            or not row["reason"]
        ):
            raise RuntimeError("assembled workflow trace lacks seq/ts/agent/action/reason")
        rows.append(row)
    record["steps"] = rows
    record["recorded_at"] = datetime.datetime.now(
        datetime.timezone.utc
    ).strftime("%Y-%m-%dT%H:%M:%SZ")


def _events(sample: dict[str, Any]) -> list[dict[str, Any]]:
    scenario = str(sample.get("scenario") or "")
    out = []
    for event in sample.get("steps") or []:
        if not isinstance(event, dict) or any(key not in event for key in EVENT_KEYS):
            continue
        row = {key: event[key] for key in EVENT_KEYS}
        row["scenario"] = str(event.get("scenario") or scenario)
        out.append(row)
    return out


def extract(payload: dict[str, Any]) -> list[dict[str, Any]]:
    """Select the newest concrete scenario, not placeholder or aggregate data."""
    samples = payload.get("results") or payload.get("runs") or []
    chosen = None
    for sample in samples:
        if not isinstance(sample, dict):
            continue
        events = _events(sample)
        if not events:
            continue
        chosen = events
    return chosen or []


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="从已落盘的 eval 结果导出面板事件")
    parser.add_argument("source")
    parser.add_argument("--out", required=True)
    args = parser.parse_args(argv)
    payload = json.loads(pathlib.Path(args.source).read_text(encoding="utf-8"))
    events = extract(payload)
    if not events:
        print(f"panel_events=BLOCKED（{args.source} 没有真实逐次 steps；未生成事件）")
        return 0
    destination = pathlib.Path(args.out)
    destination.parent.mkdir(parents=True, exist_ok=True)
    destination.write_text(
        "".join(json.dumps(event, ensure_ascii=False) + "\n" for event in events),
        encoding="utf-8",
    )
    print(f"panel_events=OK events={len(events)} out={destination}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
