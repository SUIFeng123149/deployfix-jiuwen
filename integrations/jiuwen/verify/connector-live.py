#!/usr/bin/env python3
"""Exercise a connector package through the official openJiuwen runtime."""
from __future__ import annotations

import argparse
import asyncio
import json
import pathlib
import subprocess
import sys
import tempfile
import zipfile
from pathlib import Path


EXPECTED = [
    "read_file", "list_dir", "search", "env_info", "logs_fetch",
    "exec_command", "fs_patch", "verify_probe", "env_plan",
    "wait_service_ready", "service_events", "kb_search",
    "known_issue_lookup", "http_probe",
]


def _manifest(path: pathlib.Path) -> dict:
    return json.loads(path.read_text(encoding="utf-8-sig"))


def _plugin_manifest(source: pathlib.Path) -> pathlib.Path:
    """Accept a Plugin directory, subdirectory, or explicit manifest."""
    source = source.resolve()
    if source.is_file():
        if source.suffix.lower() == ".zip":
            source = _plugin_from_zip(source)
        else:
            return source
    candidates = (source, source / "deployfix-guard")
    for candidate in candidates:
        manifest = candidate / "manifest.json"
        if manifest.is_file():
            return manifest
    raise FileNotFoundError(f"Plugin manifest not found under {source}")


def _plugin_from_zip(source: pathlib.Path) -> pathlib.Path:
    extracted = pathlib.Path(tempfile.mkdtemp(prefix="deployfix-plugin-live-"))
    with zipfile.ZipFile(source) as archive:
        archive.extractall(extracted)
    return extracted


def _preflight(package: pathlib.Path) -> tuple[bool, str]:
    result = subprocess.run(
        [sys.executable, str(package / "scripts" / "preflight.py"),
         "--package", str(package)],
        text=True, capture_output=True, encoding="utf-8", errors="replace",
        timeout=60, check=False,
    )
    return result.returncode == 0 and "PREFLIGHT=PASS" in result.stdout, (
        result.stdout + result.stderr
    ).strip()


async def _official_client(config, project: pathlib.Path) -> dict:
    from openjiuwen.core.foundation.tool.mcp.client.stdio_client import StdioClient
    from openjiuwen.core.foundation.tool import McpServerConfig

    spec = McpServerConfig(
        server_id="deployfix-connector-live",
        server_name="deployfix-mcp",
        server_path=config["command"],
        client_type="stdio",
        params={
            "command": config["command"],
            "args": config.get("args", []),
            "cwd": config["cwd"],
        },
    )
    client = StdioClient(spec)
    try:
        if not await client.connect(timeout=20):
            return {"ok": False, "error": "official StdioClient connect failed"}
        names = [item.name for item in await client.list_tools()]
        listing = await client.call_tool("list_dir", {"path": "."})
        refused = await client.call_tool("fs_patch", {
            "path": "must-not-exist.txt", "new": "x\n",
        })
        artifact = (project / "must-not-exist.txt").exists()
        return {
            "ok": names == EXPECTED
            and "DEPLOYFIX_JIUWEN_MCP_WRITE" in str(refused) and not artifact,
            "tools": len(names),
            "list_dir_ok": str(listing).strip() != "",
            "unsigned_write_refused": "DEPLOYFIX_JIUWEN_MCP_WRITE" in str(refused),
            "artifact_created": artifact,
        }
    finally:
        await client.disconnect(timeout=10)


def _official_package(package: pathlib.Path, source: pathlib.Path) -> dict:
    from openjiuwen.harness.resources.extension_loader import (
        find_plugin_manifest,
        load_plugin_package,
        normalize_package_mcps,
    )

    manifest = find_plugin_manifest(_plugin_manifest(source))
    spec = load_plugin_package(manifest)
    entries = normalize_package_mcps(
        [{"file": str(package / "mcp.json")}],
        package,
    )
    if not spec.skills:
        raise RuntimeError("official Plugin loader found no embedded Skill")
    if len(entries) != 1:
        raise RuntimeError("official loader did not read exactly one MCP server")
    entry = entries[0]
    base = package
    command = pathlib.Path(str(entry.get("command", "")))
    if not command.is_absolute():
        command = base / command
    runtime = (base / "runtime" / "deployfix-mcp.exe").resolve()
    return {
        "ok": command.resolve() == runtime and runtime.is_file()
        and pathlib.Path(spec.skills[0].dir).is_dir(),
        "plugin_skill_loaded": pathlib.Path(spec.skills[0].dir).is_dir(),
        "command": str(command.resolve()),
        "cwd": str(base),
    }


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("--connector", type=pathlib.Path, required=True)
    parser.add_argument("--plugin-source", type=pathlib.Path, required=True)
    parser.add_argument("--out", type=pathlib.Path, required=True)
    args = parser.parse_args(argv)
    args.out.parent.mkdir(parents=True, exist_ok=True)
    result: dict = {}
    try:
        with tempfile.TemporaryDirectory(prefix="deployfix-connector-live-") as tmp:
            root = pathlib.Path(tmp)
            if args.connector.is_file():
                with zipfile.ZipFile(args.connector) as archive:
                    archive.extractall(root / "connector")
                package: pathlib.Path = root / "connector"
            else:
                package = args.connector.resolve()
            project = root / "project"
            project.mkdir()
            (project / "fixture.txt").write_text("fixture\n", encoding="utf-8")
            preflight, preflight_text = _preflight(package)
            import openjiuwen.core.foundation.tool.mcp.client.stdio_client
            official_transport = Path(
                openjiuwen.core.foundation.tool.mcp.client.stdio_client.__file__
            )
            if not official_transport.is_file():
                raise RuntimeError("official openJiuwen stdio transport is unavailable")
            connector_manifest = _manifest(package / "manifest.json")
            if connector_manifest.get("package_type") != "mcp":
                raise RuntimeError("connector package_type is not mcp")
            plugin_source = args.plugin_source.resolve()
            if plugin_source.is_file() and plugin_source.suffix.lower() == ".zip":
                plugin_source = _plugin_from_zip(plugin_source)
            load = _official_package(package, plugin_source)
            if not preflight or not load["ok"]:
                result = {
                    "ok": False, "preflight": preflight,
                    "preflight_output": preflight_text, "loader": load,
                }
            else:
                config = dict(load)
                live = asyncio.run(_official_client(config, project))
                result = {
                    "ok": live.get("ok", False),
                    "openjiuwen_version": __import__("openjiuwen").__version__,
                    "official_transport": str(official_transport),
                    "connector_version": connector_manifest.get("version", ""),
                    "connector_runtime_sha256": __import__("hashlib").sha256(
                        (package / "runtime" / "deployfix-mcp.exe").read_bytes()
                    ).hexdigest(),
                    "preflight": preflight,
                    "loader": load,
                    "stdio": live,
                }
    except Exception as exc:  # actual CLI diagnostic, serialized below
        result = {
            "ok": False, "error": f"{type(exc).__name__}: {exc}",
        }
    args.out.write_text(
        json.dumps(result, ensure_ascii=False, indent=2) + "\n", encoding="utf-8"
    )
    print(json.dumps(result, ensure_ascii=False, indent=2))
    print("CONNECTOR_LIVE=PASS" if result.get("ok") else "CONNECTOR_LIVE=FAIL")
    return 0 if result.get("ok") else 1


if __name__ == "__main__":
    raise SystemExit(main())
