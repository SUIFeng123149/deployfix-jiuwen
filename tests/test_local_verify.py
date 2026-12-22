"""local 评测支撑单测：python 端口扫描 + verify_local 进程存活。"""

from __future__ import annotations

import subprocess
import time

from deployfix.intake.deploy_detect import derive_local_steps
from deployfix.verify.engine import _pid_alive, verify_local


def test_python_port_scan(tmp_path):
    (tmp_path / "app.py").write_text(
        'import http.server\nPORT = 5088\n', encoding="utf-8")
    steps, port = derive_local_steps("python", tmp_path)
    assert port == 5088
    assert steps


def test_python_port_scan_missing(tmp_path):
    steps, port = derive_local_steps("python", tmp_path)
    assert port is None and steps


def test_verify_local_pid_alive_and_dead():
    proc = subprocess.Popen(["sleep", "5"])
    ok, lines = verify_local([], "python", [proc.pid])
    assert ok
    assert "存活" in "\n".join(lines)
    proc.terminate()
    proc.wait(timeout=5)
    time.sleep(0.3)
    ok, lines = verify_local([], "python", [proc.pid])
    assert not ok
    assert "已退出" in "\n".join(lines)


def test_verify_local_port_is_authoritative_with_dead_pid(monkeypatch):
    """真实事故（json-server + Windows node interop）：bg pid 全死但端口 OPEN
    → 必须以端口为准判通过（服务可访问 = 成功）。"""
    from deployfix.models import HealthTarget

    monkeypatch.setattr("deployfix.verify.engine._port_reachable", lambda p, *a, **kw: True)
    monkeypatch.setattr("deployfix.verify.engine._pid_alive", lambda pid: False)
    ok, lines = verify_local([HealthTarget(port=5173)], "node", [798, 813])
    assert ok, "\n".join(lines)
    text = "\n".join(lines)
    assert "0/2 存活" in text and "以端口为准" in text


def test_verify_local_dead_pid_decides_when_no_port():
    """无端口目标时：进程存活仍负责判定（原语义保留）。"""
    monkeypatch = __import__("pytest").MonkeyPatch()
    monkeypatch.setattr("deployfix.verify.engine._pid_alive", lambda pid: False)
    try:
        ok, lines = verify_local([], "python", [12345])
        assert not ok
        assert "已退出" in "\n".join(lines)
    finally:
        monkeypatch.undo()


def test_pid_alive_helper():
    proc = subprocess.Popen(["sleep", "5"])
    assert _pid_alive(proc.pid)
    proc.terminate()
    proc.wait(timeout=5)
    assert not _pid_alive(proc.pid)


def test_verify_local_no_observables_fails():
    """空转成功漏洞（v0.8.10）：无端口目标且无后台进程 = 什么都没启动 → 不能算成功。"""
    ok, lines = verify_local([], "python", [])
    assert not ok, "\n".join(lines)
    assert "无任何可观测目标" in "\n".join(lines)
