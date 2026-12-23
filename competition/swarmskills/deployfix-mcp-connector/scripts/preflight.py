#!/usr/bin/env python3
"""Validate connector metadata and discover the deployed MCP tool surface."""
from __future__ import annotations

import argparse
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
        "README.md",
        "scripts/safe-deployfix-mcp",
        "scripts/install.py",
        "scripts/preflight.py",
    )
    for relative in required:
        if not (package / relative).is_file():
            problems.append(f"missing {relative}")
    try:
        manifest = json.loads(
            (package / "manifest.json").read_text(encoding="utf-8")
        )
        try:
            config = json.loads((package / "mcp.json").read_text(encoding="utf-8"))
        except FileNotFoundError:
            config = {}
        integration_file = manifest.get("integration", {}).get("file", "") \
            if isinstance(manifest.get("integration"), dict) else ""
        declared_config = package / integration_file
        if declared_config.is_file():
            integration_config = json.loads(
                declared_config.read_text(encoding="utf-8")
            )
        else:
            integration_config = {}
        if manifest.get("package_type") != "mcp":
            problems.append("manifest package_type must be mcp")
        if manifest.get("id") != "deployfix-mcp":
            problems.append("manifest id must be deployfix-mcp")
        if not manifest.get("display_name", {}).get("zh"):
            problems.append("manifest needs a Chinese display name")
        integration = manifest.get("integration")
        if not isinstance(integration, dict):
            problems.append("manifest integration must be an object")
        elif integration.get("type") != "stdio-mcp":
            problems.append("manifest integration type must be stdio-mcp")
        integration_file = integration.get("file") \
            if isinstance(integration, dict) else None
        if not isinstance(integration_file, str) or not integration_file.strip():
            problems.append("manifest integration.file must be non-empty")
        elif pathlib.PurePosixPath(integration_file).is_absolute() or (
            ".." in pathlib.PurePosixPath(integration_file).parts
        ):
            problems.append("manifest integration.file must be a relative path")
        elif not (package / integration_file).is_file():
            problems.append("manifest integration.file does not exist in package")
        server = config.get("mcpServers", {}).get("deployfix-mcp", {})
        if server.get("command") != "python":
            problems.append("mcp.json must use the safe launcher")
        if not isinstance(server.get("args"), list):
            problems.append("mcp.json server args must be a list")
        if integration_config != config:
            problems.append("integration.file is not the package mcp.json")
    except (OSError, json.JSONDecodeError) as exc:
        problems.append(f"metadata is invalid: {exc}")
    return problems


def run_mcp_config(package: pathlib.Path,
                   binary: pathlib.Path) -> dict:
    config = json.loads((package / "mcp.json").read_text(encoding="utf-8"))
    source = config.get("mcpServers", {}).get("deployfix-mcp", {})
    if source.get("command") != "python" or source.get("args") != []:
        return {"ok": False, "error": "marketplace MCP config needs host paths"}
    process = subprocess.Popen(
        [sys.executable, str(package / "scripts" / "safe-deployfix-mcp"),
         "--binary", str(binary.resolve())],
        stdin=subprocess.PIPE,
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
    )
    initialize = json.dumps({
        "jsonrpc": "2.0",
        "id": 1,
        "method": "initialize",
        "params": {},
    }).encode("utf-8") + b"\n"
    discovery = json.dumps({
        "jsonrpc": "2.0",
        "id": 2,
        "method": "tools/list",
        "params": {},
    }).encode("utf-8") + b"\n"
    try:
        response, errors = process.communicate(initialize + discovery, timeout=30)
        frames = [
            json.loads(line)
            for line in response.decode("utf-8").splitlines()
            if line.strip()
        ]
        frame = next((item for item in frames if item.get("id") == 1), {})
        tools_frame = next((item for item in frames if item.get("id") == 2), {})
        names = [
            tool.get("name")
            for tool in tools_frame.get("result", {}).get("tools", [])
        ]
        server = frame.get("result", {}).get("serverInfo", {})
        ok = (
            process.returncode == 0
            and server.get("name") == "deployfix-mcp"
            and names == EXPECTED
        )
        return {
            "ok": ok,
            "server": server.get("name", ""),
            "protocol": frame.get("result", {}).get("protocolVersion", ""),
            "tools": len(names),
            "stderr": errors.decode("utf-8", errors="replace").strip(),
        }
    except (json.JSONDecodeError, subprocess.TimeoutExpired) as exc:
        process.kill()
        process.wait(timeout=5)
        return {"ok": False, "error": str(exc)}


def exercise_launcher(package: pathlib.Path,
                      binary: pathlib.Path | None) -> dict:
    launcher = package / "scripts" / "safe-deployfix-mcp"
    with tempfile.TemporaryDirectory(prefix="deployfix-connector-") as tmp:
        discovery = [sys.executable, str(launcher), "--list-names"]
        if binary is None:
            executable = pathlib.Path(tmp) / "deployfix-mcp"
            executable.write_text(
                "#!/usr/bin/env python3\n"
                "import sys\n"
                "print('read_file')\n"
                "raise SystemExit(0 if '--list-names' in sys.argv else 2)\n",
                encoding="utf-8",
            )
            if sys.platform != "win32":
                executable.chmod(0o755)
            smoke = True
        else:
            executable = binary.resolve()
            smoke = False
        discovery.extend(["--binary", str(executable)])
        result = subprocess.run(
            discovery,
            text=True,
            capture_output=True,
            encoding="utf-8",
            errors="replace",
            timeout=30,
            check=False,
        )
        handshake: dict = {}
        if not smoke:
            request = json.dumps({
                "jsonrpc": "2.0",
                "id": 1,
                "method": "initialize",
                "params": {},
            }).encode("utf-8") + b"\n"
            process = subprocess.Popen(
                [sys.executable, str(launcher), "--binary", str(executable)],
                stdin=subprocess.PIPE,
                stdout=subprocess.PIPE,
                stderr=subprocess.PIPE,
            )
            try:
                response, errors = process.communicate(request, timeout=30)
                frame = json.loads(response.decode("utf-8"))
                server = frame.get("result", {}).get("serverInfo", {})
                handshake = {
                    "ok": (
                        process.returncode == 0
                        and server.get("name") == "deployfix-mcp"
                    ),
                    "server": server.get("name", ""),
                    "protocol": frame.get("result", {}).get("protocolVersion", ""),
                    "stderr": errors.decode("utf-8", errors="replace").strip(),
                }
            except (
                json.JSONDecodeError,
                subprocess.TimeoutExpired,
                UnicodeDecodeError,
            ) as exc:
                process.kill()
                process.wait(timeout=5)
                handshake = {"ok": False, "error": str(exc)}
    names = result.stdout.splitlines()
    discovery_ok = result.returncode == 0 and (smoke or names == EXPECTED)
    output = {
        "smoke": smoke,
        "returncode": result.returncode,
        "tools": len(names),
        "stderr": result.stderr.strip(),
    }
    if handshake:
        output["handshake"] = handshake
    output["ok"] = discovery_ok and (smoke or handshake.get("ok", False))
    return output


def validate(package: pathlib.Path,
             binary: pathlib.Path | None) -> dict:
    problems = inspect_package(package)
    launcher = exercise_launcher(package, binary)
    if not launcher["ok"]:
        problems.append("safe launcher discovery test failed")
    rpc = {}
    if binary is not None:
        rpc = run_mcp_config(package, binary)
        if not rpc["ok"]:
            problems.append("packaged MCP JSON-RPC configuration test failed")
    return {
        "ok": not problems,
        "package": str(package.resolve()),
        "launcher": launcher,
        "mcp_config": rpc,
        "problems": problems,
    }


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument(
        "--package",
        type=pathlib.Path,
        default=pathlib.Path(__file__).resolve().parents[1],
    )
    parser.add_argument("--binary", type=pathlib.Path)
    args = parser.parse_args(argv)
    result = validate(args.package.resolve(), args.binary)
    print(json.dumps(result, ensure_ascii=False, indent=2))
    print("PREFLIGHT=PASS" if result["ok"] else "PREFLIGHT=FAIL")
    return 0 if result["ok"] else 1


if __name__ == "__main__":
    raise SystemExit(main())
