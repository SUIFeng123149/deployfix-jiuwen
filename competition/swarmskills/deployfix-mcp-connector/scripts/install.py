#!/usr/bin/env python3
"""Install the packaged MCP launcher into a user-managed command directory."""
from __future__ import annotations

import argparse
import os
import pathlib
import shutil
import sys


PACKAGE = pathlib.Path(__file__).resolve().parents[1]
LAUNCHER = PACKAGE / "scripts" / "safe-deployfix-mcp"
CHECK = PACKAGE / "scripts" / "preflight.py"


def _executable_scripts_dir() -> pathlib.Path:
    if os.name == "nt":
        return pathlib.Path.home() / "AppData" / "Roaming" / "Python" / (
            f"Python{sys.version_info.major}{sys.version_info.minor}"
        ) / "Scripts"
    return pathlib.Path.home() / ".local" / "bin"


def _user_bin() -> pathlib.Path:
    home = pathlib.Path.home()
    if os.name == "nt":
        base = os.environ.get("LOCALAPPDATA")
        return pathlib.Path(base) / "DeployFix" / "bin" if base \
            else home / ".deployfix" / "bin"
    return home / ".local" / "bin"


def install(scope: str) -> pathlib.Path:
    if scope == "path":
        return _executable_scripts_dir()
    if scope == "user":
        return _user_bin()
    raise ValueError(f"unsupported installation scope: {scope}")


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("--scope", choices=("path", "user"), default="user")
    args = parser.parse_args(argv)
    for path in (LAUNCHER, CHECK):
        if not path.is_file():
            print(f"PACKAGE_INVALID: missing {path.name}", file=sys.stderr)
            return 1
    destination = install(args.scope)
    destination.mkdir(parents=True, exist_ok=True)
    shutil.copy2(LAUNCHER, destination / LAUNCHER.name)
    shutil.copy2(CHECK, destination / CHECK.name)
    if os.name == "nt":
        command = destination / "safe-deployfix-mcp.cmd"
        command.write_text(
            '@echo off\r\n'
            f'"{sys.executable}" "{destination / LAUNCHER.name}" %*\r\n',
            encoding="utf-8",
        )
    else:
        (destination / LAUNCHER.name).chmod(0o755)
    print(f"LAUNCHER_DIR={destination}")
    if args.scope == "user":
        print(f"PATH_ADDITION={destination}")
    print("INSTALL=PASS")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
