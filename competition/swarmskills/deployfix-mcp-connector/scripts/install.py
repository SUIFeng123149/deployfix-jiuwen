#!/usr/bin/env python3
"""Generate and validate an openJiuwen MCP configuration for one project."""
from __future__ import annotations

import argparse
import json
import pathlib
import subprocess
import sys


PACKAGE = pathlib.Path(__file__).resolve().parents[1]
RUNTIME = PACKAGE / "runtime" / "deployfix-mcp.exe"
PREFLIGHT = PACKAGE / "scripts" / "preflight.py"
EXPECTED = [
    "read_file", "list_dir", "search", "env_info", "logs_fetch",
    "exec_command", "fs_patch", "verify_probe", "env_plan",
    "wait_service_ready", "service_events", "kb_search",
    "known_issue_lookup", "http_probe",
]


def host_config(project_root: pathlib.Path) -> dict:
    return {
        "mcpServers": {
            "deployfix-mcp": {
                "command": str(RUNTIME.resolve()),
                "args": ["--project-root", str(project_root.resolve())],
            }
        }
    }


def verify_runtime() -> list[str]:
    result = subprocess.run(
        [str(RUNTIME), "--list-names"],
        text=True,
        capture_output=True,
        encoding="utf-8",
        errors="replace",
        timeout=30,
        check=False,
    )
    if result.returncode != 0:
        raise RuntimeError(
            "packaged runtime failed: "
            + (result.stderr.strip() or f"exit {result.returncode}")
        )
    names = [line.strip() for line in result.stdout.splitlines() if line.strip()]
    if names != EXPECTED:
        raise RuntimeError("packaged runtime does not expose the 14-tool contract")
    return names


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("--project-root", type=pathlib.Path, required=True)
    parser.add_argument("--output", type=pathlib.Path)
    parser.add_argument("--check", action="store_true")
    args = parser.parse_args(argv)
    try:
        if not RUNTIME.is_file():
            raise RuntimeError(f"missing packaged runtime: {RUNTIME}")
        if not args.project_root.is_dir():
            raise RuntimeError(f"project root is not a directory: {args.project_root}")
        names = verify_runtime()
        config = host_config(args.project_root)
        text = json.dumps(config, ensure_ascii=False, indent=2) + "\n"
        if args.output:
            args.output.parent.mkdir(parents=True, exist_ok=True)
            args.output.write_text(text, encoding="utf-8")
    except (OSError, RuntimeError, subprocess.SubprocessError) as exc:
        print(f"CONNECTOR_SETUP=FAIL\n{exc}", file=sys.stderr)
        return 1
    print(text, end="")
    print("CONNECTOR_SETUP=PASS")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
