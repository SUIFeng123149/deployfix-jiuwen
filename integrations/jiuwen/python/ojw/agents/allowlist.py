from __future__ import annotations

import json
from typing import Iterable

TOOL_NAMES: tuple[str, ...] = (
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

ALLOWLISTS: dict[str, frozenset[str]] = {
    "IntakeScout": frozenset(
        {"read_file", "list_dir", "search", "env_info", "env_plan",
         "exec_command"}),
    "DependencyPlanner": frozenset(
        {"read_file", "list_dir", "search", "env_info", "env_plan",
         "exec_command", "logs_fetch", "wait_service_ready",
         "service_events", "http_probe"}),
    "Diagnoser": frozenset(
        {"logs_fetch", "exec_command", "fs_patch", "kb_search", "known_issue_lookup", "http_probe"}),
    "Verifier": frozenset({"verify_probe", "wait_service_ready", "service_events", "http_probe"}),
}

HANDOFF_TOOLS: dict[str, str] = {
    "INTAKE": "list_dir",
    "PLAN": "exec_command",
    "DIAGNOSE": "fs_patch",
    "VERIFY": "verify_probe",
}


def mcp_tool_names() -> Iterable[str]:
    """全部工具名（顺序与注册表一致）。"""
    return TOOL_NAMES


def runtime_name(tool_name: str) -> str:
    """Normalize openJiuwen's qualified MCP name to the registry name."""
    name = str(tool_name).strip()
    if name.startswith("mcp_deployfix_"):
        return name[len("mcp_deployfix_"):]
    return name


def tools_for(agent: str) -> list[str]:
    """某个 Agent 的工具清单（按名字排序，便于逐行核对）。"""
    return sorted(ALLOWLISTS[agent])


def export_json(path: str) -> None:
    """把四张白名单导出成 JSON（键序固定 = 排序，避免核对时产生假 diff）。"""
    payload = {name: sorted(tools) for name, tools in sorted(ALLOWLISTS.items())}
    with open(path, "w", encoding="utf-8") as handle:
        json.dump(payload, handle, ensure_ascii=False, indent=2, sort_keys=True)
        handle.write("\n")


def main(argv: list[str] | None = None) -> int:
    import argparse

    parser = argparse.ArgumentParser(description="导出四个 Agent 的工具白名单")
    parser.add_argument("--export", metavar="PATH", help="写到这个文件（默认打印到 stdout）")
    args = parser.parse_args(argv)
    payload = {name: sorted(tools) for name, tools in sorted(ALLOWLISTS.items())}
    text = json.dumps(payload, ensure_ascii=False, indent=2, sort_keys=True)
    if args.export:
        with open(args.export, "w", encoding="utf-8") as handle:
            handle.write(text + "\n")
        return 0
    print(text)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
