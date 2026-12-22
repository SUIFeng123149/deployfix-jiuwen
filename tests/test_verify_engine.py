"""验证引擎解析单测（M4：状态/重启计数解析函数）。"""

from __future__ import annotations

import json
from http.client import BadStatusLine

import pytest

from deployfix.verify.engine import (
    _compose_healthy,
    _image_exposed_tcp_ports,
    _parse_restart_counts,
    _port_reachable,
    verify_dockerfile,
    verify_helm,
    verify_script,
)


def test_up_prefix_is_healthy():
    healthy, bad = _compose_healthy("app Up 4 seconds")
    assert healthy and bad == []


def test_running_is_healthy():
    healthy, _ = _compose_healthy("db running\napp up (healthy)")
    assert healthy


def test_exited_is_bad():
    healthy, bad = _compose_healthy("app Exited (0) 2 minutes ago")
    assert not healthy
    assert "app" in bad[0]


def test_restarting_is_bad():
    healthy, bad = _compose_healthy("app Restarting (1) 3 seconds ago")
    assert not healthy
    assert bad == ["app (Restarting (1) 3 seconds ago)"]


def test_unhealthy_detected():
    healthy, bad = _compose_healthy("app Up 5 seconds (unhealthy)")
    assert not healthy and "unhealthy" in bad[0]
    healthy, _ = _compose_healthy("app Up 5 seconds (healthy)")
    assert healthy


def test_mixed_services():
    healthy, bad = _compose_healthy("app Up 4 seconds\ndb Exited (1) 10 minutes ago")
    assert not healthy
    assert len(bad) == 1 and bad[0].startswith("db")


def test_parse_restart_counts():
    text = "/myapp-web-1 0\n/myapp-db-1 3\n"
    counts = _parse_restart_counts(text)
    assert counts == {"myapp-web-1": 0, "myapp-db-1": 3}


def test_parse_restart_counts_ignores_garbage():
    assert _parse_restart_counts("unexpected\ndocker also lines here\n") == {}


# ── v0.8.9 深度审查回归 ──────────────────────────────────────────────────
def test_compose_healthy_paused_and_empty_bad():
    """paused 容器显示 Up 前缀但不可服务 → 必须判不健康；ps 空输出 = 假通过漏洞。"""
    healthy, bad = _compose_healthy("app Up 2 minutes (paused)")
    assert not healthy and "paused" in bad[0]
    healthy, bad = _compose_healthy("")
    assert not healthy and "无容器" in bad[0]
    healthy, _ = _compose_healthy("app Up 4 seconds (healthy)")
    assert healthy


def test_port_reachable_falls_back_to_ipv6(monkeypatch):
    """IPv6-only 监听（Node/Python bind localhost 的 ::1 语义）→ 不误报 CLOSED。"""
    engine = __import__("deployfix.verify.engine", fromlist=["engine"])
    attempted: list[str] = []

    def fake_connect(addr, timeout=None):
        attempted.append(addr[0])
        if addr[0] == "127.0.0.1":
            raise OSError("v4 refused")
        return type("S", (), {"__enter__": lambda s: s, "__exit__": lambda *a: None})()

    monkeypatch.setattr(engine.socket, "create_connection", fake_connect)
    assert _port_reachable(8080) is True
    assert attempted == ["127.0.0.1", "::1"]


def test_port_reachable_explicit_host_no_fallback(monkeypatch):
    engine = __import__("deployfix.verify.engine", fromlist=["engine"])
    attempted: list[str] = []

    def fake_connect(addr, timeout=None):
        attempted.append(addr[0])
        raise OSError("refused")

    monkeypatch.setattr(engine.socket, "create_connection", fake_connect)
    assert _port_reachable(8080, host="10.0.0.5") is False
    assert attempted == ["10.0.0.5"]                 # 显式主机不猜测回退


def test_http_status_retries_https_on_tls_garbled(monkeypatch):
    """服务只开 https（按 http 探测得到 BadStatusLine）→ 回退 https 成功。"""
    engine = __import__("deployfix.verify.engine", fromlist=["engine"])
    schemes: list[str] = []

    class _Resp:
        status = 200

        def __enter__(self):
            return self

        def __exit__(self, *a):
            return False

    class _Opener:
        def open(self, url, timeout=None):
            schemes.append(url.split("://")[0])
            if url.startswith("http://"):
                raise BadStatusLine("garbled data")
            return _Resp()

    monkeypatch.setattr(engine.urllib.request, "build_opener", lambda *a, **kw: _Opener())
    assert engine._http_status(8443, "/") == "HTTP 200"
    assert schemes == ["http", "https"]


def test_http_status_no_retry_on_connection_refused(monkeypatch):
    """连接级失败（拒绝/超时）与协议无关 → 不回退 https。"""
    engine = __import__("deployfix.verify.engine", fromlist=["engine"])
    schemes: list[str] = []

    class _Opener:
        def open(self, url, timeout=None):
            schemes.append(url.split("://")[0])
            raise ConnectionRefusedError("refused")

    monkeypatch.setattr(engine.urllib.request, "build_opener", lambda *a, **kw: _Opener())
    assert engine._http_status(1, "/").startswith("失败")
    assert schemes == ["http"]


def test_image_exposed_tcp_ports_parse(monkeypatch):
    exposed = {"8080/tcp": {}, "9090/udp": {}, "not-a-port": {}}

    def fake_run(cmd, **kw):
        assert cmd[:3] == ["docker", "image", "inspect"]
        return type("R", (), {"returncode": 0, "stdout": json.dumps(exposed), "stderr": ""})()

    monkeypatch.setattr("subprocess.run", fake_run)
    assert _image_exposed_tcp_ports("img:latest") == [8080]


@pytest.mark.slow
def test_verify_dockerfile_maps_exposed_port(monkeypatch):
    """深度验证：EXPOSE 端口被映射到宿主 → 端口+HTTP 探测通过才成功（原仅 10s 存活）。"""
    engine = __import__("deployfix.verify.engine", fromlist=["engine"])
    calls: list[list[str]] = []

    def fake_run(cmd, **kw):
        calls.append(list(cmd))
        out = {"build": "", "image": json.dumps({"8080/tcp": {}}),
               "ps": "Up 10 seconds", "logs": "hello from app", "rm": ""}.get(cmd[1], "")
        return type("R", (), {"returncode": 0, "stdout": out, "stderr": ""})()

    monkeypatch.setattr("subprocess.run", fake_run)
    monkeypatch.setattr(engine, "_port_reachable", lambda p, **kw: True)
    monkeypatch.setattr(engine, "_http_status", lambda p, path: "HTTP 200")
    ok, lines = verify_dockerfile(__import__("pathlib").Path("/tmp"))
    assert ok
    run_cmd = next(c for c in calls if c[0] == "docker" and c[1] == "run")
    assert "-p" in run_cmd and "127.0.0.1:" in run_cmd[run_cmd.index("-p") + 1]
    joined = "\n".join(lines)
    assert "端口" in joined and "HTTP 200" in joined


@pytest.mark.slow
def test_verify_dockerfile_http_5xx_fails(monkeypatch):
    """应用层故障（HTTP 500）→ 不能再靠"容器没崩"通过（太浅的验证漏洞）。"""
    engine = __import__("deployfix.verify.engine", fromlist=["engine"])

    def fake_run(cmd, **kw):
        out = {"build": "", "image": json.dumps({"8080/tcp": {}}),
               "ps": "Up 10 seconds", "logs": "traceback", "rm": ""}.get(cmd[1], "")
        return type("R", (), {"returncode": 0, "stdout": out, "stderr": ""})()

    monkeypatch.setattr("subprocess.run", fake_run)
    monkeypatch.setattr(engine, "_port_reachable", lambda p, **kw: True)
    monkeypatch.setattr(engine, "_http_status", lambda p, path: "HTTP 500")
    ok, lines = verify_dockerfile(__import__("pathlib").Path("/tmp"))
    assert not ok
    assert any("HTTP" in l for l in lines)


def test_verify_helm_checks_pod_health(monkeypatch):
    """深度验证：release=deployed 但 Pod CrashLoopBackOff → 必须失败。"""
    pods_json = json.dumps({"items": [{
        "metadata": {"name": "prom-0", "labels": {}},
        "status": {"phase": "Running", "containerStatuses": [
            {"ready": False, "restartCount": 7,
             "state": {"waiting": {"reason": "CrashLoopBackOff"}}}]}}]})

    def fake_run(cmd, **kw):
        if cmd[0] == "helm":
            return type("R", (), {"returncode": 0, "stdout": json.dumps(
                [{"name": "prom", "namespace": "monitoring", "status": "deployed"}]),
                "stderr": ""})()
        return type("R", (), {"returncode": 0, "stdout": pods_json, "stderr": ""})()

    monkeypatch.setattr("subprocess.run", fake_run)
    monkeypatch.setattr("shutil.which", lambda n: f"/usr/bin/{n}")
    ok, lines = verify_helm([])
    joined = "\n".join(lines)
    assert not ok and "未就绪" in joined and "CrashLoopBackOff" in joined


def test_verify_helm_degrade_on_cluster_unreachable(monkeypatch):
    """集群不可达 → 环境限制降级（release 判定仍通过，不算部署失败）。"""

    def fake_run(cmd, **kw):
        if cmd[0] == "helm":
            return type("R", (), {"returncode": 0, "stdout": json.dumps(
                [{"name": "prom", "namespace": "monitoring", "status": "deployed"}]),
                "stderr": ""})()
        return type("R", (), {"returncode": 1, "stdout": "",
                              "stderr": "the connection to the server localhost:8080 was refused"})()

    monkeypatch.setattr("subprocess.run", fake_run)
    monkeypatch.setattr("shutil.which", lambda n: f"/usr/bin/{n}")
    ok, lines = verify_helm([])
    assert ok and any("降级" in l for l in lines)


def test_verify_script_no_targets_honest_caveat():
    """无观测目标 → 如实声明未真正验证（原空转返回 True 的"表面成功"漏洞）。

    ⚠ 这是对**已归档参考实现**（`python-reference/`，D52 冻结）的断言，记录它当时的
    行为。**Go 侧已不再照抄这一条**（v0.56.99）：`internal/verify.VerifyScript` 在
    `probed == false` 时回 **false**，否则 `deploy_method=unknown` 的真机会话会拿着
    "一行端口都没探过"的成功去 `mark_done`（事故 `se10b382021`）。
    """
    ok, lines = verify_script([])
    assert ok                       # 参考实现口径：仍报成功（Go 侧已收紧为 False）
    assert any("无端口观测目标" in l for l in lines)
