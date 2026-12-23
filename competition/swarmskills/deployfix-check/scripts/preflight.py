#!/usr/bin/env python3
"""Validate package structure and exercise the packaged MCP launcher."""
from __future__ import annotations

import argparse
import json
import pathlib
import re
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


def _frontmatter(skill: pathlib.Path) -> tuple[str, str]:
    text = skill.read_text(encoding="utf-8")
    match = re.match(r"^---\r?\n(.*?)\r?\n---\r?\n", text, re.S)
    if not match:
        return "", text
    name = ""
    for line in match.group(1).splitlines():
        if line.startswith("name:"):
            name = line.split(":", 1)[1].strip()
    return name, text


def _tools_text(path: pathlib.Path) -> list[str]:
    tools: list[str] = []
    active = False
    for raw in path.read_text(encoding="utf-8").splitlines():
        if raw.startswith("tools:"):
            active = True
            continue
        if active and raw.startswith("  - "):
            tools.append(raw[4:].strip())
        elif active and raw and not raw.startswith(" "):
            break
    return tools


def inspect_package(package: pathlib.Path) -> dict:
    problems: list[str] = []
    skill = package / "SKILL.md"
    tools_path = package / "tools.yaml"
    launch = package / "scripts" / "safe-deployfix-mcp"
    preflight = package / "scripts" / "preflight.py"
    for required in (skill, tools_path, launch, preflight):
        if not required.is_file():
            problems.append(f"missing {required.relative_to(package).as_posix()}")
    name = ""
    text = ""
    tools: list[str] = []
    if skill.is_file():
        name, text = _frontmatter(skill)
        if name != package.name:
            problems.append(f"frontmatter name {name!r} does not match {package.name!r}")
        if not text.startswith("---\n"):
            problems.append("SKILL.md frontmatter is not first")
    if tools_path.is_file():
        tools = _tools_text(tools_path)
        if tools != EXPECTED:
            problems.append("tools.yaml does not declare the 14-tool contract")
    for ref in sorted(re.findall(r"`(references/[^`]+\.md)`", text)):
        if not (package / ref).is_file():
            problems.append(f"missing referenced file: {ref}")
    return {
        "ok": not problems,
        "package": str(package.resolve()),
        "name": name,
        "tools": len(tools),
        "link_files": len(list(package.rglob("*"))),
        "problems": problems,
    }


def run_launcher(package: pathlib.Path, binary: pathlib.Path | None) -> dict:
    launcher = package / "scripts" / "safe-deployfix-mcp"
    command = [sys.executable, str(launcher), "--list-names"]
    if binary is not None:
        command.extend(["--binary", str(binary.resolve())])
    else:
        with tempfile.TemporaryDirectory(prefix="deployfix-mcp-stub-") as tmp:
            stub = pathlib.Path(tmp) / "deployfix-mcp"
            stub.write_text(
                "#!/usr/bin/env python3\nimport sys\n"
                "print('read_file')\n"
                "raise SystemExit(0 if '--list-names' in sys.argv else 2)\n",
                encoding="utf-8",
            )
            if sys.platform != "win32":
                stub.chmod(0o755)
            command.extend(["--binary", str(stub)])
            result = subprocess.run(
                command, text=True, capture_output=True, encoding="utf-8",
                errors="replace", timeout=30, check=False,
            )
    if binary is not None:
        result = subprocess.run(
            command, text=True, capture_output=True, encoding="utf-8",
            errors="replace", timeout=30, check=False,
        )
    return {
        "ok": result.returncode == 0,
        "returncode": result.returncode,
        "stdout": result.stdout.strip(),
        "stderr": result.stderr.strip(),
    }


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("--package", type=pathlib.Path,
                        default=pathlib.Path(__file__).resolve().parents[1])
    parser.add_argument("--binary", type=pathlib.Path)
    args = parser.parse_args(argv)
    result = inspect_package(args.package.resolve())
    result["launcher"] = run_launcher(args.package.resolve(), args.binary)
    if args.binary is not None:
        names = result["launcher"]["stdout"].splitlines()
        if names != EXPECTED:
            result["launcher"]["ok"] = False
            result["problems"].append("live launcher tool list does not match the 14-tool contract")
    if not result["launcher"]["ok"]:
        label = "live" if args.binary is not None else "smoke"
        result["problems"].append(f"safe-deployfix-mcp launcher {label} test failed")
    result["ok"] = not result["problems"]
    print(json.dumps(result, ensure_ascii=False, indent=2))
    print("PREFLIGHT=PASS" if result["ok"] else "PREFLIGHT=FAIL")
    return 0 if result["ok"] else 1


if __name__ == "__main__":
    raise SystemExit(main())
