#!/usr/bin/env python3
"""Install the connector ZIP and exercise its packaged runtime like a user."""
from __future__ import annotations

import argparse
import asyncio
import hashlib
import json
import pathlib
import subprocess
import sys
import tempfile
import zipfile


EXPECTED = (
    "read_file", "list_dir", "search", "env_info", "logs_fetch",
    "exec_command", "fs_patch", "verify_probe", "env_plan",
    "wait_service_ready", "service_events", "kb_search",
    "known_issue_lookup", "http_probe",
)


def run(command: list[str], cwd: pathlib.Path, timeout: int = 180) -> dict:
    result = subprocess.run(
        command, cwd=cwd, text=True, capture_output=True,
        encoding="utf-8", errors="replace", timeout=timeout, check=False,
    )
    return {
        "ok": result.returncode == 0,
        "returncode": result.returncode,
        "stdout": result.stdout,
        "stderr": result.stderr,
    }


async def official_call(runtime: pathlib.Path, project: pathlib.Path,
                        tool: str, arguments: dict) -> dict:
    from openjiuwen.core.foundation.tool import McpServerConfig
    from openjiuwen.core.foundation.tool.mcp.client.stdio_client import StdioClient

    config = McpServerConfig(
        server_id="deployfix-connector-e2e",
        server_name="deployfix-mcp",
        server_path=str(runtime),
        client_type="stdio",
        params={
            "command": str(runtime),
            "args": ["--project-root", str(project)],
            "cwd": str(runtime.parent),
        },
    )
    client = StdioClient(config)
    try:
        if not await client.connect(timeout=20):
            return {"ok": False, "error": "official StdioClient connect failed"}
        names = [item.name for item in await client.list_tools()]
        result = await client.call_tool(tool, arguments)
        return {
            "ok": names == list(EXPECTED) and result is not None,
            "tools": len(names),
            "tool": tool,
            "text": str(result),
        }
    finally:
        await client.disconnect(timeout=10)


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("--artifact", type=pathlib.Path, required=True)
    parser.add_argument("--project", type=pathlib.Path, required=True)
    parser.add_argument("--out", type=pathlib.Path, required=True)
    args = parser.parse_args(argv)
    project_source = args.project.resolve()
    result: dict = {}
    try:
        with tempfile.TemporaryDirectory(prefix="deployfix-connector-e2e-") as tmp:
            root = pathlib.Path(tmp)
            connector = root / "connector"
            project = root / "project"
            with zipfile.ZipFile(args.artifact) as archive:
                archive.extractall(connector)
            project.mkdir()
            for name in ("Dockerfile", "docker-compose.yml", "missing-file.txt"):
                source = project_source / name
                if source.is_file():
                    (project / name).write_bytes(source.read_bytes())

            host_config_path = root / "host-config.json"
            install = run([
                sys.executable, str(connector / "scripts" / "install.py"),
                "--project-root", str(project),
                "--output", str(host_config_path),
            ], connector)
            check = run([
                sys.executable, str(connector / "scripts" / "install.py"),
                "--project-root", str(project), "--check",
            ], connector)
            host_config = json.loads(host_config_path.read_text(encoding="utf-8"))
            server = host_config["mcpServers"]["deployfix-mcp"]
            runtime = pathlib.Path(server["command"])
            listed = run([str(runtime), "--list-names"], connector)
            read = asyncio.run(official_call(runtime, project, "read_file", {
                "path": "Dockerfile",
            }))
            compose = run([
                "docker", "compose", "-f", str(project / "docker-compose.yml"),
                "config",
            ], project)
            artifact_hash = hashlib.sha256(args.artifact.read_bytes()).hexdigest()
            result = {
                "ok": (
                    install["ok"] and "CONNECTOR_SETUP=PASS" in install["stdout"]
                    and check["ok"] and "CONNECTOR_SETUP=PASS" in check["stdout"]
                    and runtime.is_file()
                    and listed["ok"]
                    and listed["stdout"].splitlines() == list(EXPECTED)
                    and read["ok"]
                    and compose["ok"]
                ),
                "artifact_sha256": artifact_hash,
                "installed_runtime": str(runtime),
                "project_binding": server.get("args", []),
                "install": {"ok": install["ok"], "check": check["ok"]},
                "tools": len(listed["stdout"].splitlines()),
                "official_stdio_read": read["ok"],
                "compose_config": compose["ok"],
                "compose_version": run(
                    ["docker", "compose", "version"], project)["stdout"].strip(),
            }
    except Exception as exc:  # actual CLI diagnostic, serialized below
        result = {"ok": False, "error": f"{type(exc).__name__}: {exc}"}
    args.out.parent.mkdir(parents=True, exist_ok=True)
    args.out.write_text(
        json.dumps(result, ensure_ascii=False, indent=2) + "\n",
        encoding="utf-8",
    )
    print(json.dumps(result, ensure_ascii=False, indent=2))
    print("CONNECTOR_E2E=PASS" if result.get("ok") else "CONNECTOR_E2E=FAIL")
    return 0 if result.get("ok") else 1


if __name__ == "__main__":
    raise SystemExit(main())
