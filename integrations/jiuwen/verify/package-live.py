#!/usr/bin/env python3
"""Exercise the live MCP binary through a clean-room packaged launcher."""
from __future__ import annotations

import argparse
import hashlib
import json
import os
import pathlib
import subprocess
import sys
import tempfile
import zipfile


EXPECTED = (
    "read_file",
    "list_dir",
    "search",
    "env_info",
    "logs_fetch",
    "exec_command",
    "fs_patch",
    "verify_probe",
    "env_plan",
    "wait_service_ready",
    "service_events",
    "kb_search",
    "known_issue_lookup",
    "http_probe",
)


def _extract(zip_path: pathlib.Path, root: pathlib.Path) -> pathlib.Path:
    with zipfile.ZipFile(zip_path) as package:
        package.extractall(root)
    return root


def _preflight(skill: pathlib.Path, binary: pathlib.Path) -> dict:
    result = subprocess.run(
        [sys.executable, str(skill / "scripts" / "preflight.py"),
         "--package", str(skill), "--binary", str(binary)],
        text=True, capture_output=True, encoding="utf-8", errors="replace",
        timeout=60, check=False,
    )
    return {
        "ok": result.returncode == 0 and "PREFLIGHT=PASS" in result.stdout,
        "output": (result.stdout + result.stderr).strip(),
        "binary_sha256": hashlib.sha256(binary.read_bytes()).hexdigest(),
    }


def live_mcp(skill: pathlib.Path, binary: pathlib.Path, project: pathlib.Path) -> dict:
    sys.path.insert(0, str(pathlib.Path(__file__).resolve().parents[1] / "python"))
    from ojw.mcp_client import MCPClient

    launcher = skill / "scripts" / "safe-deployfix-mcp"
    client = MCPClient([
        sys.executable, str(launcher), "--binary", str(binary),
        "--project-root", str(project.resolve()),
    ])
    client.open()
    try:
        names = [tool["name"] for tool in client.list_tools()]
        read = client.call("read_file", {"path": "Dockerfile"})
        refused = client.call("fs_patch", {"path": "must-not-exist.txt", "new": "bad\n"})
        existed = (project / "must-not-exist.txt").exists()
    finally:
        client.close()

    env = os.environ.copy()
    env["DEPLOYFIX_JIUWEN_MCP_WRITE"] = "1"
    env["DEPLOYFIX_GATE_SUBPROCESS"] = "1"
    # This case enables writes but deliberately omits the signed action,
    # private key, and context.
    payload = (
        '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}\n'
        '{"jsonrpc":"2.0","id":2,"method":"tools/call","params":'
        '{"name":"fs_patch","arguments":{"path":"approved.txt","new":"approved\\n"}}}\n'
        '{"jsonrpc":"2.0","id":3,"method":"ping","params":{}}\n'
    )
    process = subprocess.run(
        [str(binary), "--project-root", str(project.resolve())],
        input=payload, text=True, capture_output=True, encoding="utf-8",
        errors="replace", timeout=30, check=False, env=env,
    )
    approved_file = project / "approved.txt"
    unsigned_write_refused = (
        process.returncode == 0
        and '"id":3' in process.stdout
        and not approved_file.exists()
    )
    enabled_unsigned_write_refused = not approved_file.exists()
    if approved_file.exists():
        approved_file.unlink()
    return {
        "tools": names, "read_ok": read["ok"] and "missing-file.txt" in read["text"],
        "write_refused": (not refused["ok"] and "DEPLOYFIX_JIUWEN_MCP_WRITE" in refused["text"]
                          and not existed),
        "unsigned_write_refused": unsigned_write_refused,
        "enabled_unsigned_write_refused": enabled_unsigned_write_refused,
    }


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("--release", type=pathlib.Path, required=True)
    parser.add_argument("--binary", type=pathlib.Path, required=True)
    parser.add_argument("--project", type=pathlib.Path, required=True)
    parser.add_argument("--json", type=pathlib.Path, required=True)
    args = parser.parse_args(argv)
    with tempfile.TemporaryDirectory(prefix="deployfix-cleanroom-") as tmp:
        root = pathlib.Path(tmp)
        skill = _extract(args.release / "deployfix-check-1.0.0.zip", root)
        plugin_root = _extract(args.release / "deployfix-guard-1.1.0.zip", root / "plugin")
        standalone = _preflight(skill / "deployfix-check", args.binary)
        plugin_skill = plugin_root / "skills" / "deployfix-check"
        bundled = _preflight(plugin_skill, args.binary)
        live = live_mcp(plugin_skill, args.binary, args.project)
        connector = None
        connector_zip = args.release / "deployfix-mcp-1.1.0.zip"
        if connector_zip.is_file():
            plugin_source = root / "plugin-source"
            with zipfile.ZipFile(
                args.release / "deployfix-guard-1.1.0.zip"
            ) as archive:
                archive.extractall(plugin_source)
            connector_process = subprocess.run(
                [sys.executable, str(pathlib.Path(__file__).with_name("connector-live.py")),
                 "--connector", str(connector_zip),
                 "--plugin-source", str(plugin_source),
                 "--out", str(args.json.parent / "connector-live.json")],
                text=True, capture_output=True, encoding="utf-8",
                errors="replace", timeout=90, check=False,
            )
            connector = {
                "ok": connector_process.returncode == 0
                and "CONNECTOR_LIVE=PASS" in connector_process.stdout,
                "output": (
                    connector_process.stdout + connector_process.stderr
                ).strip(),
            }
    payload = {
        "binary_sha256": hashlib.sha256(args.binary.read_bytes()).hexdigest(),
        "clean_room_skill": standalone["ok"],
        "clean_room_plugin": bundled["ok"],
        "live_mcp_tools": live["tools"],
        "live_mcp_read": live["read_ok"],
        "default_write_refusal": live["write_refused"],
        "unsigned_write_refused": live["unsigned_write_refused"],
        "enabled_unsigned_write_refused": live["enabled_unsigned_write_refused"],
        "connector": connector,
        "agents_e2e_json": __import__("json").loads(
            (args.json.parent / "agents-e2e.json").read_text(encoding="utf-8")
        ) if (args.json.parent / "agents-e2e.json").is_file() else None,
        "preflight": {"skill": standalone["output"], "plugin": bundled["output"]},
    }
    args.json.write_text(json.dumps(payload, ensure_ascii=False, indent=2) + "\n",
                         encoding="utf-8")
    print(json.dumps(payload, ensure_ascii=False, indent=2))
    ok = (standalone["ok"] and bundled["ok"] and live["tools"] == list(EXPECTED)
          and live["read_ok"] and live["write_refused"]
          and live["unsigned_write_refused"]
          and live["enabled_unsigned_write_refused"]
          and bool(connector and connector["ok"]))
    print("CLEAN_ROOM=PASS" if ok else "CLEAN_ROOM=FAIL")
    return 0 if ok else 1


if __name__ == "__main__":
    raise SystemExit(main())
