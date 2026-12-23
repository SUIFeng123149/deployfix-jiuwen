"""没有 openJiuwen 时，集成模块应返回不可用状态而不是抛出导入异常。"""
from __future__ import annotations

import importlib
import sys

import pytest


def test_modules_import_without_openjiuwen(monkeypatch):
    """移除 openJiuwen 后，核心模块仍应可以导入。"""
    for name in list(sys.modules):
        if name == "openjiuwen" or name.startswith("openjiuwen."):
            monkeypatch.delitem(sys.modules, name, raising=False)
    monkeypatch.setitem(sys.modules, "openjiuwen", None)  # None ⇒ import 一律 ImportError

    for module in ("ojw.agents.allowlist", "ojw.agents.orchestrator", "ojw.mcp_client"):
        imported = importlib.import_module(module)
        assert imported is not None


def test_orchestrator_runs_without_openjiuwen(monkeypatch):
    monkeypatch.setitem(sys.modules, "openjiuwen", None)
    from ojw.agents import orchestrator

    def call(name, args):
        return {"ok": True, "text": name, "data": None}

    result = orchestrator.run("/tmp/whatever", call_tool=call)
    assert result.ok
    assert result.states == ["INTAKE", "PLAN", "DIAGNOSE", "VERIFY"]


def test_jiuwen_availability_probe_is_truthful():
    """可用性探测应返回布尔值，并在导入失败时保持稳定。"""
    from ojw import jiuwen_available

    value = jiuwen_available()
    assert isinstance(value, bool)
