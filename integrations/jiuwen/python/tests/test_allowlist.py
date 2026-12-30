"""白名单判据（N1-b）。

四张表必须与 spec 逐条一致，并且**合起来覆盖全部工具** —— 少一个说明有工具没人能用，
多一个说明有 Agent 拿到了它不该有的能力。
"""
from __future__ import annotations

import json

import pytest

from ojw.agents.allowlist import ALLOWLISTS, export_json, mcp_tool_names


def test_allowlists_match_spec():
    assert set(ALLOWLISTS) == {"IntakeScout", "DependencyPlanner", "Diagnoser", "Verifier"}
    assert ALLOWLISTS["IntakeScout"] == frozenset(
        {"read_file", "list_dir", "search", "env_info", "env_plan",
         "exec_command"})
    assert ALLOWLISTS["DependencyPlanner"] == frozenset(
        {"read_file", "list_dir", "search", "env_info", "env_plan",
         "exec_command", "logs_fetch", "wait_service_ready",
         "service_events", "http_probe"})
    assert ALLOWLISTS["Diagnoser"] == frozenset(
        {"logs_fetch", "exec_command", "fs_patch", "kb_search", "known_issue_lookup", "http_probe"})
    assert ALLOWLISTS["Verifier"] == frozenset(
        {"verify_probe", "wait_service_ready", "service_events", "http_probe"})


def test_union_covers_every_tool():
    union = set().union(*ALLOWLISTS.values())
    assert union == set(mcp_tool_names()), (
        f"白名单没覆盖全部工具：缺 {set(mcp_tool_names()) - union}，"
        f"多 {union - set(mcp_tool_names())}")


def test_intake_can_only_prepare_source_while_deployer_owns_deployment():
    """Intake fetches source; the deployment owner executes the project."""
    assert "exec_command" in ALLOWLISTS["IntakeScout"]
    assert "fs_patch" not in ALLOWLISTS["IntakeScout"]
    assert "exec_command" in ALLOWLISTS["DependencyPlanner"]
    assert "exec_command" not in ALLOWLISTS["Verifier"]


def test_export_is_stable_and_sorted(tmp_path):
    path = tmp_path / "allowlists.json"
    export_json(str(path))
    data = json.loads(path.read_text(encoding="utf-8"))
    assert list(data) == sorted(ALLOWLISTS)
    for name, tools in data.items():
        assert tools == sorted(ALLOWLISTS[name]), f"{name} 未排序，核对时会产生假 diff"
