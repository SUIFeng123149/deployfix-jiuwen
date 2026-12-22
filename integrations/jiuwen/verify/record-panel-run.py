"""Run the concrete orchestrator against MCP and record its actual Steps.

This is a provenance producer, not a fixture: every event comes from
orchestrator.Step.started_ms and a real tools/call return value. It uses no LLM
and makes no claim about model quality; the multi-Agent eval remains the source
for success rate and token comparison.
"""
from __future__ import annotations

import argparse
import json
import pathlib
import sys


def _repo() -> pathlib.Path:
    return pathlib.Path(__file__).resolve().parents[3]


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="记录真实 MCP 编排步骤供 N6 面板")
    parser.add_argument("--project", required=True)
    parser.add_argument("--binary", required=True)
    parser.add_argument("--out", required=True)
    args = parser.parse_args(argv)
    root = _repo()
    sys.path.insert(0, str(root / "integrations" / "jiuwen" / "python"))
    from ojw.agents import orchestrator
    from ojw.mcp_client import MCPClient

    binary = pathlib.Path(args.binary).resolve()
    project = pathlib.Path(args.project).resolve()
    if not binary.is_file():
        print(f"panel_record=BLOCKED MCP binary not found: {binary}")
        return 0
    if not project.is_dir():
        print(f"panel_record=BLOCKED project not found: {project}")
        return 0
    client = MCPClient([str(binary), "--project-root", str(project)]).open()
    try:
        result = orchestrator.run(
            str(project),
            call_tool=lambda name, payload: client.call(name, payload),
        )
    finally:
        client.close()
    destination = pathlib.Path(args.out)
    destination.parent.mkdir(parents=True, exist_ok=True)
    rows = orchestrator.recorded_steps(result, project.name)
    destination.write_text(
        "".join(json.dumps(row, ensure_ascii=False) + "\n" for row in rows),
        encoding="utf-8",
    )
    print(f"panel_record=OK events={len(rows)} out={destination}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
