#!/usr/bin/env python3
"""Build deterministic SwarmSkills release archives from canonical sources."""
from __future__ import annotations

import argparse
import hashlib
import json
import pathlib
import shutil
import subprocess
import zipfile


HERE = pathlib.Path(__file__).resolve().parents[1]
ROOT = pathlib.Path(__file__).resolve().parents[4]
SWARMS = HERE.parent
SKILL_SOURCE = SWARMS / "deployfix-check"
OUTPUT = HERE / "release"


def _copy_skill(target: pathlib.Path) -> None:
    if target.exists():
        shutil.rmtree(target)
    shutil.copytree(SKILL_SOURCE, target,
                    ignore=shutil.ignore_patterns("__pycache__", "*.pyc"))


def _zip_root(target: pathlib.Path, files: list[pathlib.Path],
              base: pathlib.Path = HERE, prefix: str = "") -> None:
    target.parent.mkdir(parents=True, exist_ok=True)
    with zipfile.ZipFile(target, "w", compression=zipfile.ZIP_DEFLATED) as archive:
        for path in sorted(files):
            relative = path.relative_to(base).as_posix()
            info = zipfile.ZipInfo(prefix + relative, (2026, 12, 23, 0, 0, 0))
            info.compress_type = zipfile.ZIP_DEFLATED
            info.external_attr = (0o755 if path.suffix in ("", ".py", ".sh")
                                  else 0o644) << 16
            archive.writestr(info, path.read_bytes())


def _source_commit() -> str:
    result = subprocess.run(
        ["git", "rev-parse", "HEAD"], cwd=ROOT, text=True,
        capture_output=True, check=False,
    )
    return result.stdout.strip() if result.returncode == 0 else "unknown"


def _zip_skill(target: pathlib.Path) -> None:
    files = [path for path in SKILL_SOURCE.rglob("*")
             if path.is_file() and "__pycache__" not in path.parts]
    _zip_root(target, files, base=SKILL_SOURCE, prefix="deployfix-check/")


def _write_connection(directory: pathlib.Path) -> None:
    if directory.exists():
        shutil.rmtree(directory)
    directory.mkdir(parents=True)
    manifest = {
        "version": "1.0.0",
        "package_type": "mcp",
        "id": "deployfix-mcp",
        "name": "deployfix-mcp",
        "description": "DeployFix deployment, diagnostics, and verification tools over stdio MCP",
        "display_name": {"en": "DeployFix MCP", "zh": "DeployFix MCP 连接器"},
        "display_description": {
            "en": "Connects an Agent to DeployFix's 14-tool deployment and troubleshooting surface. Install the MCP runtime and use the packaged safe launcher.",
            "zh": "通过 stdio MCP 接入 DeployFix 的 14 个部署与排障工具；连接前需安装 MCP 运行时并复用安全启动器。",
        },
        "category": "Engineering",
        "source": "local",
        "tags": [
            {"en": "Deployment", "zh": "部署"},
            {"en": "Troubleshooting", "zh": "排障"},
            {"en": "MCP", "zh": "MCP"},
        ],
    }
    (directory / "manifest.json").write_text(
        json.dumps(manifest, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    (directory / "mcp.json").write_text(json.dumps({
        "mcpServers": {
            "deployfix-mcp": {
                "command": "safe-deployfix-mcp",
                "args": ["--bootstrap"],
            }
        }
    }, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")


def build() -> dict[str, pathlib.Path]:
    nested = HERE / "skills" / "deployfix-check"
    _copy_skill(nested)
    assets = HERE / "assets"
    for name in ("avatar.png", "preview.png"):
        if not (assets / name).is_file():
            raise SystemExit(f"missing asset: {assets / name}")
    OUTPUT.mkdir(parents=True, exist_ok=True)
    skill_zip = OUTPUT / "deployfix-check-1.0.0.zip"
    _zip_skill(skill_zip)
    plugin_files = [path for path in HERE.rglob("*")
                    if path.is_file() and
                    not {"release", "__pycache__"}.intersection(
                        path.relative_to(HERE).parts)]
    plugin_zip = OUTPUT / "deployfix-guard-1.0.0.zip"
    _zip_root(plugin_zip, plugin_files)
    connection = OUTPUT / "deployfix-mcp"
    _write_connection(connection)
    connection_zip = OUTPUT / "deployfix-mcp-1.0.0.zip"
    _zip_root(connection_zip, sorted(
        path for path in connection.rglob("*") if path.is_file()), base=connection)
    artifacts = [skill_zip, plugin_zip, connection_zip]
    metadata = {
        "skill": "deployfix-check",
        "plugin": "deployfix-guard",
        "connection": "deployfix-mcp",
        "version": "1.0.0",
        "source_commit": _source_commit(),
        "artifacts": [
            {"file": path.name,
             "sha256": hashlib.sha256(path.read_bytes()).hexdigest()}
            for path in artifacts
        ],
    }
    (OUTPUT / "submission.json").write_text(
        json.dumps(metadata, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    return dict(zip(("skill", "plugin", "connection"), artifacts))


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.parse_args()
    for name, path in build().items():
        print(f"{name}: {path}")
    print("BUILD=PASS")
