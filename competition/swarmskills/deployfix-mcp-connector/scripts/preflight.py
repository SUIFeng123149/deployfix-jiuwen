#!/usr/bin/env python3
"""Validate the packaged connector and exercise its real stdio MCP runtime."""
from __future__ import annotations

import argparse
import hashlib
import json
import pathlib
import subprocess
import sys
import tempfile


EXPECTED = [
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
]


def inspect_package(package: pathlib.Path) -> list[str]:
    problems: list[str] = []
    required = (
        "manifest.json",
        "mcp.json",
        "mcp.example.json",
        "README.md",
        "runtime/deployfix-mcp.exe",
        "scripts/install.py",
        "scripts/preflight.py",
    )
    for relative in required:
        path = package / relative
        if not path.is_file():
            problems.append(f"missing {relative}")
        elif path.stat().st_size == 0:
            problems.append(f"empty {relative}")
    try:
        manifest = json.loads(
            (package / "manifest.json").read_text(encoding="utf-8")
        )
        config = json.loads((package / "mcp.json").read_text(encoding="utf-8"))
        if manifest.get("version") != "1.1.0":
            problems.append("connector version must be 1.1.0")
        if manifest.get("package_type") != "mcp":
            problems.append("manifest package_type must be mcp")
        if manifest.get("id") != "deployfix-mcp":
            problems.append("manifest id must be deployfix-mcp")
        if not manifest.get("display_name", {}).get("zh"):
            problems.append("manifest needs a Chinese display name")
        integration = manifest.get("integration")
        if not isinstance(integration, dict):
            problems.append("manifest integration must be an object")
            integration = {}
        if integration.get("type") != "stdio-mcp":
            problems.append("manifest integration type must be stdio-mcp")
        if integration.get("file") != "mcp.json":
            problems.append("manifest integration.file must be mcp.json")
        server = config.get("mcpServers", {}).get("deployfix-mcp", {})
        command = server.get("command", "")
        if command != "runtime/deployfix-mcp.exe":
            problems.append(
                "mcp.json command must be runtime/deployfix-mcp.exe"
            )
        if server.get("args") != []:
            problems.append("mcp.json default args must be empty")
    except (OSError, json.JSONDecodeError) as exc:
        problems.append(f"metadata is invalid: {exc}")
    return problems


def _frames(data: bytes) -> list[dict]:
    frames = []
    for line in data.decode("utf-8", errors="replace").splitlines():
        if not line.strip():
            continue
        try:
            item = json.loads(line)
        except json.JSONDecodeError:
            continue
        if isinstance(item, dict):
            frames.append(item)
    return frames


def run_stdio(package: pathlib.Path, project_root: pathlib.Path) -> dict:
    binary = package / "runtime" / "deployfix-mcp.exe"
    requests = [
        {
            "jsonrpc": "2.0",
            "id": 1,
            "method": "initialize",
            "params": {},
        },
        {
            "jsonrpc": "2.0",
            "id": 2,
            "method": "tools/list",
            "params": {},
        },
        {
            "jsonrpc": "2.0",
            "id": 3,
            "method": "tools/call",
            "params": {
                "name": "list_dir",
                "arguments": {"path": "."},
            },
        },
        {
            "jsonrpc": "2.0",
            "id": 4,
            "method": "tools/call",
            "params": {
                "name": "fs_patch",
                "arguments": {"path": "must-not-exist.txt", "new": "x\n"},
            },
        },
    ]
    payload = b"".join(
        (json.dumps(item, separators=(",", ":")) + "\n").encode("utf-8")
        for item in requests
    )
    process = subprocess.Popen(
        [str(binary), "--project-root", str(project_root)],
        stdin=subprocess.PIPE,
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
        cwd=package,
    )
    try:
        stdout, stderr = process.communicate(payload, timeout=30)
    except subprocess.TimeoutExpired:
        process.kill()
        process.wait(timeout=5)
        return {"ok": False, "error": "MCP exchange timed out"}
    frames = _frames(stdout)
    by_id = {item.get("id"): item for item in frames}
    initialize = by_id.get(1, {}).get("result", {})
    tools = by_id.get(2, {}).get("result", {}).get("tools", [])
    names = [tool.get("name") for tool in tools if isinstance(tool, dict)]
    listing = by_id.get(3, {}).get("result", {})
    patch = by_id.get(4, {}).get("result", {})
    listing_ok = (
        listing.get("isError") is False
        and bool(listing.get("content"))
    )
    write_refused = (
        patch.get("isError") is True
        and "DEPLOYFIX_JIUWEN_MCP_WRITE"
        in str(patch.get("content", ""))
    )
    artifact = project_root / "must-not-exist.txt"
    ok = (
        process.returncode == 0
        and initialize.get("serverInfo", {}).get("name") == "deployfix-mcp"
        and names == EXPECTED
        and listing_ok
        and write_refused
        and not artifact.exists()
    )
    return {
        "ok": ok,
        "server": initialize.get("serverInfo", {}).get("name", ""),
        "protocol": initialize.get("protocolVersion", ""),
        "tools": len(names),
        "list_dir_ok": listing_ok,
        "write_refused_by_default": write_refused,
        "artifact_created": artifact.exists(),
        "stderr": stderr.decode("utf-8", errors="replace").strip(),
    }


def run_installed_config(package: pathlib.Path,
                         project_root: pathlib.Path) -> dict:
    output = project_root / "connector-installed.json"
    setup = subprocess.run(
        [
            sys.executable, str(package / "scripts" / "install.py"),
            "--project-root", str(project_root), "--output", str(output),
        ],
        text=True, capture_output=True, encoding="utf-8",
        errors="replace", timeout=30, check=False,
    )
    if setup.returncode != 0 or "CONNECTOR_SETUP=PASS" not in setup.stdout:
        return {"ok": False, "error": (setup.stdout + setup.stderr).strip()}
    config = json.loads(output.read_text(encoding="utf-8"))
    server = config.get("mcpServers", {}).get("deployfix-mcp", {})
    return {
        "ok": pathlib.Path(server.get("command", "")).is_file()
        and server.get("args", [])[:1] == ["--project-root"]
        and pathlib.Path(server["args"][1]).resolve()
        == project_root.resolve(),
        "runtime": server.get("command", ""),
    }


def validate(package: pathlib.Path) -> dict:
    problems = inspect_package(package)
    stdio: dict = {}
    if not problems:
        with tempfile.TemporaryDirectory(prefix="deployfix-connector-") as tmp:
            root = pathlib.Path(tmp)
            (root / "README.md").write_text("# Fixture\n", encoding="utf-8")
            stdio = run_stdio(package, root)
            if not stdio.get("ok"):
                problems.append("packaged MCP stdio test failed")
            installed = run_installed_config(package, root)
            if not installed.get("ok"):
                problems.append("connector installation setup failed")
            else:
                stdio["install_output"] = installed.get("runtime", "")
    try:
        digest = hashlib.sha256(
            (package / "runtime" / "deployfix-mcp.exe").read_bytes()
        ).hexdigest()
    except OSError:
        digest = ""
    return {
        "ok": not problems,
        "package": str(package.resolve()),
        "stdio": stdio,
        "runtime_sha256": digest,
        "problems": problems,
    }


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument(
        "--package",
        type=pathlib.Path,
        default=pathlib.Path(__file__).resolve().parents[1],
    )
    args = parser.parse_args(argv)
    result = validate(args.package.resolve())
    print(json.dumps(result, ensure_ascii=False, indent=2))
    print("PREFLIGHT=PASS" if result["ok"] else "PREFLIGHT=FAIL")
    return 0 if result["ok"] else 1


if __name__ == "__main__":
    raise SystemExit(main())
