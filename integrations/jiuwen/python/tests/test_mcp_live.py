"""真机判据：Python 侧通过 MCP 发现并调用 Go 侧的 14 个工具（N2-a）。

二进制不在就 **skip**（不是 pass）——「没跑」不许被报成「通过」。
"""
from __future__ import annotations

import asyncio
import os
import pathlib
import shutil
import subprocess

import pytest

from openjiuwen.core.foundation.tool import McpServerConfig
from openjiuwen.core.foundation.tool.mcp.client.stdio_client import StdioClient

from ojw.mcp_client import MCPClient

REPO = pathlib.Path(__file__).resolve().parents[4]  # tests → python → jiuwen → integrations → 仓库根
BINARY = REPO / "integrations" / "jiuwen" / "bin" / "deployfix-mcp.exe"
BINARY_POSIX = REPO / "integrations" / "jiuwen" / "bin" / "deployfix-mcp"


def _binary() -> pathlib.Path | None:
    for candidate in (BINARY, BINARY_POSIX):
        if candidate.is_file():
            return candidate
    return None


@pytest.fixture(scope="module")
def client(tmp_path_factory):
    binary = _binary()
    if binary is None:
        pytest.skip("deployfix-mcp 未构建（先跑 go build -o bin/deployfix-mcp ./cmd/deployfix-mcp）")
    project = tmp_path_factory.mktemp("project")
    (project / "anti.txt").write_text("via-mcp\n", encoding="utf-8")
    mcp = MCPClient([str(binary), "--project-root", str(project)]).open()
    yield mcp
    mcp.close()


def test_agent_discovers_all_tools_over_mcp(client):
    tools = client.list_tools()
    assert len(tools) == 14
    names = [t["name"] for t in tools]
    assert names[0] == "read_file", "顺序是契约（与注册表一致）"
    assert "exec_command" in names
    assert not {"submit_plan", "mark_done", "mark_stuck", "ask_user"} & set(names), (
        "Agent 控制工具必须由状态机与审批链处理，不得出现在 MCP 工具面"
    )
    for tool in tools:
        assert tool["inputSchema"]["type"] == "object"


def test_agent_calls_a_read_only_tool_over_mcp(client):
    result = client.call("read_file", {"path": "anti.txt"})
    assert result["ok"]
    assert "via-mcp" in result["text"]


def test_write_tools_are_refused_without_gate(client):
    result = client.call("exec_command", {"command": "echo should-not-run"})
    assert not result["ok"]
    assert "DEPLOYFIX_JIUWEN_MCP_WRITE" in result["text"]


def test_official_stdio_client_calls_real_runtime():
    binary = _binary()
    if binary is None:
        pytest.skip("deployfix-mcp is not built")

    async def exchange():
        config = McpServerConfig(
            server_id="deployfix-python-live",
            server_name="deployfix-mcp",
            server_path=str(binary),
            client_type="stdio",
            params={"command": str(binary), "args": [], "cwd": str(binary.parent)},
        )
        client = StdioClient(config)
        try:
            assert await client.connect(timeout=20)
            names = [tool.name for tool in await client.list_tools()]
            assert names == [
                "read_file", "list_dir", "search", "env_info", "logs_fetch",
                "exec_command", "fs_patch", "verify_probe", "env_plan",
                "wait_service_ready", "service_events", "kb_search",
                "known_issue_lookup", "http_probe",
            ]
            result = await client.call_tool("list_dir", {"path": "."})
            assert result is not None
        finally:
            await client.disconnect(timeout=10)

    asyncio.run(exchange())
