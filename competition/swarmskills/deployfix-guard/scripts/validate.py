#!/usr/bin/env python3
"""Validate SwarmSkills package structure, evidence, and release hashes."""
from __future__ import annotations

import argparse
import hashlib
import json
import pathlib
import re
import struct
import zipfile


HERE = pathlib.Path(__file__).resolve().parents[1]
ROOT = pathlib.Path(__file__).resolve().parents[4]
SWARMS = HERE.parent
SKILL = SWARMS / "deployfix-check"
CONNECTOR = SWARMS / "deployfix-mcp-connector"
RELEASE = HERE / "release"
EVIDENCE = ROOT / "docs" / "jiuwen-demo" / "swarmskills-evidence.json"
EXPECTED_TOOLS = [
    "read_file", "list_dir", "search", "env_info", "logs_fetch",
    "exec_command", "fs_patch", "verify_probe", "env_plan",
    "wait_service_ready", "service_events", "kb_search",
    "known_issue_lookup", "http_probe",
]
DEFAULT_CONNECTOR_SERVERS = {
    "deployfix-mcp": {
        "command": "safe-deployfix-mcp",
        "args": [],
    }
}
BUNDLED_CONNECTOR_SERVERS = {
    "deployfix-mcp": {
        "command": "python",
        "args": [],
    }
}


def _sha(path: pathlib.Path) -> str:
    return hashlib.sha256(path.read_bytes()).hexdigest()


def _png_size(path: pathlib.Path) -> tuple[int, int] | None:
    data = path.read_bytes()[:24]
    if len(data) < 24 or data[:8] != b"\x89PNG\r\n\x1a\n":
        return None
    return struct.unpack(">II", data[16:24])


def _links(path: pathlib.Path) -> list[str]:
    text = path.read_text(encoding="utf-8")
    return re.findall(r"`((?:references|scripts)/[^`]+)`", text)


def _read_json_from_zip(archive: pathlib.Path, name: str) -> dict:
    with zipfile.ZipFile(archive) as package:
        return json.loads(package.read(name).decode("utf-8"))


def _release_evidence(problems: list[str]) -> None:
    if not EVIDENCE.is_file():
        problems.append("release evidence is unavailable")
        return
    evidence = json.loads(EVIDENCE.read_text(encoding="utf-8"))
    checks = (
        "fresh_mcp_build", "registry_tests", "python_tests", "live_mcp",
        "safe_write_gate", "approval_chain", "agent_e2e",
        "clean_room_skill", "clean_room_plugin", "deployment_e2e", "doc_guard",
    )
    for key in checks:
        if evidence.get(key) != "PASS":
            problems.append(f"release evidence {key} is not PASS")
    binary = ROOT / "integrations" / "jiuwen" / "bin" / "deployfix-mcp.exe"
    if not binary.is_file():
        problems.append("release evidence points to a missing MCP binary")
    elif _sha(binary) != evidence.get("mcp_sha256"):
        problems.append("release evidence MCP SHA-256 is stale")
    metadata_path = RELEASE / "submission.json"
    try:
        metadata = json.loads(metadata_path.read_text(encoding="utf-8"))
    except (OSError, json.JSONDecodeError) as exc:
        problems.append(f"release artifact checksum record is unavailable: {exc}")
        return
    for item in metadata.get("artifacts", []):
        path = RELEASE / item["file"]
        if not path.is_file():
            problems.append(f"missing release artifact: {item['file']}")
        elif _sha(path) != item.get("sha256"):
            problems.append(f"release metadata hash mismatch: {item['file']}")


def validate(stage: str) -> dict:
    problems: list[str] = []
    required = [
        SWARMS / "README.md",
        SKILL / "SKILL.md",
        SKILL / "tools.yaml",
        SKILL / "scripts" / "preflight.py",
        SKILL / "scripts" / "safe-deployfix-mcp",
        HERE / "manifest.json",
        HERE / "README.md",
        HERE / "assets" / "avatar.png",
        HERE / "assets" / "preview.png",
    ]
    for path in required:
        if not path.is_file():
            problems.append(f"missing {path.relative_to(ROOT)}")
    connector_required = [
        CONNECTOR / "manifest.json",
        CONNECTOR / "mcp.json",
        CONNECTOR / "README.md",
        CONNECTOR / "scripts" / "safe-deployfix-mcp",
        CONNECTOR / "scripts" / "install.py",
        CONNECTOR / "scripts" / "preflight.py",
    ]
    for path in connector_required:
        if not path.is_file():
            problems.append(f"missing {path.relative_to(ROOT)}")
    manifest: dict = {}
    if (HERE / "manifest.json").is_file():
        try:
            manifest = json.loads((HERE / "manifest.json").read_text(encoding="utf-8"))
        except json.JSONDecodeError as exc:
            problems.append(f"manifest.json is invalid: {exc}")
    if manifest:
        if manifest.get("package_type") != "plugin":
            problems.append("package_type must be plugin")
        if manifest.get("version") != "1.0.0":
            problems.append("plugin version must be 1.0.0")
        skill_dirs = [item.get("dir") for item in manifest.get("skills", [])]
        if skill_dirs != ["./skills/deployfix-check"]:
            problems.append("manifest Skill path must be ./skills/deployfix-check")
        if not manifest.get("display_name", {}).get("zh"):
            problems.append("manifest is missing Chinese display name")
    frontmatter = ""
    if (SKILL / "SKILL.md").is_file():
        frontmatter = (SKILL / "SKILL.md").read_text(encoding="utf-8")
    if not frontmatter.startswith("---\n"):
        problems.append("Skill frontmatter must be first")
    if "name: deployfix-check" not in frontmatter:
        problems.append("Skill name must be deployfix-check")
    for path in (SKILL / "SKILL.md", HERE / "README.md"):
        if path.is_file():
            for link in _links(path):
                if not (path.parent / link).is_file():
                    problems.append(f"broken package reference {link} in {path.name}")
    tools_text = (SKILL / "tools.yaml").read_text(encoding="utf-8") \
        if (SKILL / "tools.yaml").is_file() else ""
    tools = [line.strip()[2:] for line in tools_text.splitlines()
             if line.strip().startswith("- ")]
    if tools != EXPECTED_TOOLS:
        problems.append("Skill tools.yaml is not the 14-tool contract")
    avatar = HERE / "assets" / "avatar.png"
    preview = HERE / "assets" / "preview.png"
    if avatar.is_file() and _png_size(avatar) != (512, 512):
        problems.append("avatar.png must be 512x512")
    if preview.is_file():
        size = _png_size(preview)
        if size is None or size[0] < 1200 or size[1] < 600:
            problems.append("preview.png dimensions are invalid")
    nested = HERE / "skills" / "deployfix-check"
    if stage == "release":
        if not nested.is_dir():
            problems.append("nested plugin Skill is missing; run build.py")
        else:
            for path in SKILL.rglob("*"):
                if path.is_file() and "__pycache__" not in path.parts:
                    relative = path.relative_to(SKILL)
                    if not (nested / relative).is_file():
                        problems.append(f"nested plugin Skill is missing {relative}")
                    elif _sha(path) != _sha(nested / relative):
                        problems.append(f"nested plugin Skill is stale: {relative}")
        for name, roots in {
            "deployfix-check-1.0.0.zip": {"deployfix-check/SKILL.md"},
            "deployfix-guard-1.0.0.zip": {"manifest.json",
                                           "skills/deployfix-check/SKILL.md"},
            "deployfix-mcp-1.0.0.zip": {"manifest.json", "mcp.json"},
        }.items():
            archive = RELEASE / name
            if not archive.is_file():
                problems.append(f"release archive is missing: {name}")
                continue
            with zipfile.ZipFile(archive) as package:
                names = set(package.namelist())
            for root in roots:
                if root not in names:
                    problems.append(f"{name} is missing root {root}")
        connection = RELEASE / "deployfix-mcp-1.0.0.zip"
        if connection.is_file():
            try:
                connection_manifest = _read_json_from_zip(connection, "manifest.json")
                connection_mcp = _read_json_from_zip(connection, "mcp.json")
                if connection_manifest.get("package_type") != "mcp":
                    problems.append("connection package_type must be mcp")
                if connection_manifest.get("id") != "deployfix-mcp":
                    problems.append("connection id must be deployfix-mcp")
                integration = connection_manifest.get("integration")
                if not isinstance(integration, dict):
                    problems.append("connection integration must be an object")
                elif integration.get("type") != "stdio-mcp":
                    problems.append("connection integration type must be stdio-mcp")
                integration_file = integration.get("file") \
                    if isinstance(integration, dict) else ""
                if integration_file != "mcp.json":
                    problems.append(
                        "connection integration.file must be relative mcp.json"
                    )
                servers = connection_mcp.get("mcpServers", {})
                if servers != BUNDLED_CONNECTOR_SERVERS:
                    problems.append("connection must use the packaged launcher")
                with zipfile.ZipFile(connection) as package:
                    names = set(package.namelist())
                for required in {
                    "mcp.example.json",
                    "README.md",
                    "scripts/install.py",
                    "scripts/preflight.py",
                    "scripts/safe-deployfix-mcp",
                }:
                    if required not in names:
                        problems.append(
                            f"connection archive is missing {required}"
                        )
            except (KeyError, json.JSONDecodeError, zipfile.BadZipFile) as exc:
                problems.append(f"connection metadata is invalid: {exc}")
        _release_evidence(problems)
    return {"ok": not problems, "problems": problems, "stage": stage}


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("--stage", choices=("marketplace", "release"),
                        default="marketplace")
    args = parser.parse_args(argv)
    result = validate(args.stage)
    print(json.dumps(result, ensure_ascii=False, indent=2))
    print("VALIDATE=PASS" if result["ok"] else "VALIDATE=FAIL")
    return 0 if result["ok"] else 1


if __name__ == "__main__":
    raise SystemExit(main())
