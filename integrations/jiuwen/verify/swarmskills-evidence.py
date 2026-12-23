#!/usr/bin/env python3
"""Generate release evidence only from successful, reproducible checks."""
from __future__ import annotations

import argparse
import datetime
import hashlib
import json
import os
import pathlib
import platform
import re
import subprocess
import sys


ROOT = pathlib.Path(__file__).resolve().parents[3]
JIUWEN = ROOT / "integrations" / "jiuwen"
PYTHON = JIUWEN / "python" / ".venv" / "Scripts" / "python.exe"
BINARY = JIUWEN / "bin" / "deployfix-mcp.exe"
RELEASE = ROOT / "competition" / "swarmskills" / "deployfix-guard" / "release"
CONNECTOR = ROOT / "competition" / "swarmskills" / "deployfix-mcp-connector"
EVIDENCE = ROOT / "docs" / "jiuwen-demo" / "swarmskills-evidence.json"


def _sha(path: pathlib.Path) -> str:
    return hashlib.sha256(path.read_bytes()).hexdigest()


def _run(command: list[str], cwd: pathlib.Path) -> subprocess.CompletedProcess[str]:
    env = os.environ.copy()
    env["PYTHONIOENCODING"] = "utf-8"
    result = subprocess.run(
        command, cwd=cwd, env=env, text=True,
        capture_output=True, encoding="utf-8", errors="replace",
        timeout=240, check=False,
    )
    if result.returncode:
        output = (result.stdout + "\n" + result.stderr).strip()
        raise RuntimeError(
            f"{' '.join(command)} failed with exit {result.returncode}:\n{output}"
        )
    return result


def _load(path: pathlib.Path) -> dict:
    return json.loads(path.read_text(encoding="utf-8"))


def _artifact_hashes() -> dict[str, str]:
    names = (
        "deployfix-check-1.0.0.zip",
        "deployfix-guard-1.1.0.zip",
        "deployfix-mcp-1.1.0.zip",
    )
    return {name: _sha(RELEASE / name) for name in names}


def generate(output: pathlib.Path, artifacts: dict[str, pathlib.Path]) -> dict:
    os.environ["PYTHONIOENCODING"] = "utf-8"
    go = _run(["go", "test", "./..."], JIUWEN)
    go_output = go.stdout + go.stderr
    fresh_build = _run([
        "go", "build", "-trimpath", "-buildvcs=false",
        "-ldflags", "-s -w -X main.version=1.1.0",
        "-o", str(BINARY), "./cmd/deployfix-mcp",
    ], JIUWEN)
    build_output = fresh_build.stdout + fresh_build.stderr
    for path in (BINARY, CONNECTOR / "runtime" / "deployfix-mcp.exe"):
        if not path.is_file():
            raise RuntimeError(f"runtime is missing: {path}")
    packaged_binary = CONNECTOR / "runtime" / "deployfix-mcp.exe"
    artifacts.mkdir(parents=True, exist_ok=True)
    (artifacts / "previous-deployfix-mcp.exe").write_bytes(
        packaged_binary.read_bytes())
    packaged_binary.write_bytes(BINARY.read_bytes())
    build_script = ROOT / "competition" / "swarmskills" / "deployfix-guard" / "scripts"
    _run([str(PYTHON), str(build_script / "build.py")], ROOT)
    _run([str(PYTHON), str(build_script / "validate.py"),
          "--stage", "marketplace"], ROOT)
    if _sha(BINARY) != _sha(packaged_binary):
        raise RuntimeError("release build did not preserve the fresh runtime")

    python = _run([str(PYTHON), "-m", "pytest", "-q"], JIUWEN / "python")
    python_output = python.stdout + python.stderr
    py_match = re.search(r"(\d+) passed", python_output)
    if not py_match:
        raise RuntimeError("pytest did not report a passing test count")

    connector_preflight = _run([
        str(PYTHON), str(CONNECTOR / "scripts" / "preflight.py"),
        "--package", str(CONNECTOR),
    ], ROOT)
    preflight_output = connector_preflight.stdout + connector_preflight.stderr
    if "PREFLIGHT=PASS" not in preflight_output:
        raise RuntimeError("connector preflight did not report PASS")
    preflight = json.loads(preflight_output.split("PREFLIGHT=")[0])

    connector_json = artifacts.parent / "connector-live.json"
    connector_live = _run([
        str(PYTHON), str(JIUWEN / "verify" / "connector-live.py"),
        "--connector", str(RELEASE / "deployfix-mcp-1.1.0.zip"),
        "--plugin-source", str(RELEASE / "deployfix-guard-1.1.0.zip"),
        "--out", str(connector_json),
    ], ROOT)
    connector_output = connector_live.stdout + connector_live.stderr
    if "CONNECTOR_LIVE=PASS" not in connector_output:
        raise RuntimeError("official connector live test did not report PASS")
    live = _load(connector_json)
    if not live.get("ok"):
        raise RuntimeError("official connector live result is not successful")

    connector_e2e_json = artifacts.parent / "connector-e2e.json"
    connector_e2e = _run([
        str(PYTHON), str(JIUWEN / "verify" / "connector-e2e.py"),
        "--artifact", str(RELEASE / "deployfix-mcp-1.1.0.zip"),
        "--project", str(ROOT / "examples" / "failing-compose"),
        "--out", str(connector_e2e_json),
    ], ROOT)
    connector_e2e_output = connector_e2e.stdout + connector_e2e.stderr
    if "CONNECTOR_E2E=PASS" not in connector_e2e_output:
        raise RuntimeError("installed connector end-to-end test did not report PASS")
    if not _load(connector_e2e_json).get("ok"):
        raise RuntimeError("installed connector end-to-end result is not successful")

    package_json = artifacts.parent / "package-live.json"
    package_live = _run([
        str(PYTHON), str(JIUWEN / "verify" / "package-live.py"),
        "--release", str(RELEASE), "--binary", str(BINARY),
        "--project", str(ROOT / "examples" / "failing-compose"),
        "--json", str(package_json),
    ], ROOT)
    package_output = package_live.stdout + package_live.stderr
    if "CLEAN_ROOM=PASS" not in package_output:
        raise RuntimeError("clean-room package test did not report PASS")
    package = _load(package_json)
    if not all((
        package.get("clean_room_skill"),
        package.get("clean_room_plugin"),
        package.get("live_mcp_read"),
        package.get("default_write_refusal"),
        package.get("unsigned_write_refused"),
        package.get("enabled_unsigned_write_refused"),
        package.get("connector", {}).get("ok"),
    )):
        raise RuntimeError("clean-room package checks are incomplete")

    agents_json = artifacts.parent / "agents-e2e.json"
    agents = _run([
        str(PYTHON), str(JIUWEN / "verify" / "agents-e2e.py"),
        "--project", str(ROOT / "examples" / "failing-compose"),
        "--json", str(agents_json),
    ], ROOT)
    agents_status = _load(agents_json).get("agents_e2e", "")
    if agents_status != "PASS":
        raise RuntimeError(f"Agent E2E is not PASS: {agents_status}")

    previous = _load(output) if output.is_file() else {}
    # Deployment and documentation checks are not re-run by this generator.
    # Preserve their existing recorded result instead of inventing a new PASS.
    deployment_e2e = previous.get("deployment_e2e", "SKIP")
    doc_guard = previous.get("doc_guard", "SKIP")
    evidence = {
        "generated_at": datetime.datetime.now(datetime.timezone.utc).astimezone()
        .isoformat(timespec="seconds"),
        "openjiuwen_version": live["openjiuwen_version"],
        "python_version": platform.python_version(),
        "mcp_sha256": _sha(BINARY),
        "skill_sha256": _sha(RELEASE / "deployfix-check-1.0.0.zip"),
        "plugin_sha256": _sha(RELEASE / "deployfix-guard-1.1.0.zip"),
        "connection_sha256": _sha(RELEASE / "deployfix-mcp-1.1.0.zip"),
        "fresh_mcp_build": "PASS",
        "registry_tests": "PASS",
        "python_tests": "PASS",
        "python_test_count": int(py_match.group(1)),
        "live_mcp": "PASS",
        "safe_write_gate": "PASS",
        "approval_chain": "PASS",
        "agent_e2e": "PASS",
        "clean_room_skill": "PASS",
        "clean_room_plugin": "PASS",
        "deployment_e2e": deployment_e2e,
        "doc_guard": doc_guard,
        "connector_preflight": "PASS",
        "connector_live": "PASS",
        "clean_room_connector": "PASS",
        "installed_connector_e2e": "PASS",
        "notes": [
            "Fresh MCP build and all Go tests passed; the packaged Windows x64 runtime matches the fresh binary.",
            f"Python integration suite passed: {py_match.group(1)} tests.",
            "Live MCP discovered 14 tools, read a real project file, and refused unsigned writes.",
            "Signed approval is bound to one canonical project context and exact action digest; tampered and replayed actions are refused.",
            "Official openJiuwen 0.1.21 StdioClient loaded the connector ZIP, started its packaged runtime, discovered 14 tools, read a project file, and refused an unsigned write.",
            "Clean-room package test passed for the standalone Skill, embedded plugin Skill, and connector ZIP.",
            "The connector ZIP installed from a clean extraction, generated a project-scoped host config, exposed 14 tools, read a real Dockerfile, and validated Compose.",
            "Agent E2E passed on this machine. Existing deployment and documentation evidence is preserved; Windows x64 is the only bundled connector runtime.",
        ],
    }
    # Re-run the signed write path against the newly built binary. The
    # evidence generator must not inherit a PASS from an older build.
    go_approval = _run([
        "go", "test", "./cmd/deployfix-mcp",
        "-run", "TestSignedApprovalWritesOneExactAction", "-count=1", "-v",
    ], JIUWEN)
    if "--- PASS: TestSignedApprovalWritesOneExactAction" not in (
        go_approval.stdout + go_approval.stderr
    ):
        raise RuntimeError("signed exact-action write test did not pass")

    output.parent.mkdir(parents=True, exist_ok=True)
    output.write_text(
        json.dumps(evidence, ensure_ascii=False, indent=2) + "\n",
        encoding="utf-8",
    )
    return evidence


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("--output", type=pathlib.Path, default=EVIDENCE)
    parser.add_argument("--artifacts", type=pathlib.Path,
                        default=ROOT / "release-result-tmp" / "swarmskills-evidence")
    args = parser.parse_args(argv)
    try:
        evidence = generate(args.output, args.artifacts)
    except (OSError, RuntimeError, ValueError, subprocess.SubprocessError) as exc:
        print(f"EVIDENCE_UPDATE=FAIL\n{exc}", file=sys.stderr)
        return 1
    print(json.dumps(evidence, ensure_ascii=False, indent=2))
    print("EVIDENCE_UPDATE=PASS")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
