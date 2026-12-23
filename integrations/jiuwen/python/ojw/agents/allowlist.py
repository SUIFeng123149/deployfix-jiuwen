"""四个专职 Agent 的工具白名单（N1 的判据之一：可导出核对）。

## 为什么白名单是本子系统的一部分，而不是 internal/tools 的一部分

既有引擎里 14 个工具是**一份**注册表，单体 Agent 全拿。拆成四个专职 Agent 之后，
「谁拿哪些工具」是新增的设计决策，落在新增代码里；注册表本身一个字不改。

## 边界（写死，判据钉着）

- 侦察阶段**不许** exec_command / fs_patch —— 只看，不动；
- 验证阶段**不许** exec_command —— 验证只认探针，不认「我跑一下看看」；
- 四张表**合起来必须等于**全部工具（少了说明有工具没人用，多了说明越权）。
"""
from __future__ import annotations

import json
from typing import Iterable

#: 工具名的**唯一来源**：与 deployfix-mcp --list-names 的输出一致。
#: 这里写成常量而不是运行时去问 MCP：白名单是**设计**，不是运行时发现 ——
#: 运行时才发现等于「工具加了没人管」，判据也就失去意义。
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
    "IntakeScout": frozenset({"read_file", "list_dir", "search", "env_info", "env_plan"}),
    "DependencyPlanner": frozenset(
        {"env_plan", "wait_service_ready", "service_events", "logs_fetch"}),
    "Diagnoser": frozenset(
        {"logs_fetch", "exec_command", "fs_patch", "kb_search", "known_issue_lookup", "http_probe"}),
    "Verifier": frozenset({"verify_probe", "wait_service_ready", "service_events", "http_probe"}),
}


def mcp_tool_names() -> Iterable[str]:
    """全部工具名（顺序与注册表一致）。"""
    return TOOL_NAMES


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
