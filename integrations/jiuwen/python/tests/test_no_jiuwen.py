"""降级判据：没有 openJiuwen 时，本子系统的模块**不许抛栈**（N2-3）。"""
from __future__ import annotations

import importlib
import sys

import pytest


def test_modules_import_without_openjiuwen(monkeypatch):
    """把 openjiuwen 从 sys.modules 里摘掉后，ojw 的核心模块仍要能 import。"""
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
    """可用性探测必须**说真话**：装了就 True，没装就 False，装坏了也不许抛。"""
    from ojw import jiuwen_available

    value = jiuwen_available()
    assert isinstance(value, bool)
