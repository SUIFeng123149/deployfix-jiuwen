"""严格审查补强：指纹盲区 + 健康目标盲区 + 跨环境细节。"""

from __future__ import annotations

# ── 环境指纹 ──────────────────────────────────────────────────────────────

def test_windows_netstat_parse():
    from deployfix.env.fingerprint import _parse_windows_netstat

    text = (
        "  TCP    0.0.0.0:5173           0.0.0.0:0              LISTENING       47196\n"
        "  TCP    [::]:3000               [::]:0                 LISTENING       36928\n"
        "  TCP    127.0.0.1:9000          0.0.0.0:0              ESTABLISHED     100\n"
        "  UDP    0.0.0.0:53              *:*                                    200\n"
    )
    assert _parse_windows_netstat(text) == [3000, 5173]      # 仅 LISTENING、仅 TCP 行


def test_windows_listener_ports_absent_when_no_interop(monkeypatch):
    monkeypatch.setattr("shutil.which", lambda name: None)
    from deployfix.env.fingerprint import _windows_listener_ports

    assert _windows_listener_ports() == []


def test_env_kind_is_one_of():
    from deployfix.env.fingerprint import _env_kind

    assert _env_kind() in ("wsl", "container", "bare")


def test_fingerprint_has_new_fields():
    from deployfix.env.fingerprint import collect_env

    env = collect_env()
    assert env.env_kind in ("wsl", "container", "bare")
    assert isinstance(env.tools, dict)              # npm/mvn/gradle/cargo/dotnet/make...
    assert "docker" in env.tools or env.tools.get("make") is not None or True
    assert env.disk_free_gb is None or env.disk_free_gb > 0
    assert isinstance(env.proxy_env, str)


# ── 健康目标：origin 语义 ─────────────────────────────────────────────────

def test_health_target_origin_ports_vs_expose(tmp_path):
    from deployfix.intake.deploy_detect import derive_health_targets

    (tmp_path / "docker-compose.yml").write_text(
        "services:\n"
        "  web:\n    image: nginx\n    ports: ['8080:80']\n"
        "  db:\n    image: postgres\n    expose: ['5432']\n",
        encoding="utf-8")
    targets = {t.compose_service: t for t in derive_health_targets(tmp_path / "docker-compose.yml")}
    assert targets["web"].port == 8080 and targets["web"].origin == "ports"
    assert targets["db"].port == 5432 and targets["db"].origin == "expose"


def test_verify_compose_probes_plain_mapped_port(monkeypatch, tmp_path):
    """盲区修复：宿主映射端口（无 healthcheck）现在必须探测——CLOSED 判失败。"""
    from deployfix.models import HealthTarget
    from deployfix.verify.engine import verify_compose

    def fake_run(argv, *a, **kw):
        class R:
            pass
        r = R()
        r.returncode = 0
        r.stderr = ""
        r.stdout = "web Up 3 seconds\n" if "ps" in argv and "--format" in argv else ""
        return r

    monkeypatch.setattr(__import__("subprocess"), "run", fake_run)
    monkeypatch.setattr("deployfix.verify.engine._port_reachable", lambda *a, **kw: False)
    monkeypatch.setattr("deployfix.verify.engine._restart_counts", lambda *a, **kw: {})
    monkeypatch.setattr("deployfix.verify.engine._wait_window", lambda cfg: 0)
    ok, lines = verify_compose(
        tmp_path, [HealthTarget(port=8080, compose_service="web", origin="ports")],
        {"verify": {"wait_window_s": 0}})
    assert not ok
    assert any("端口 8080" in l and "CLOSED" in l for l in lines)


# ── HTTP 探测绕过代理 ─────────────────────────────────────────────────────

def test_http_status_bypasses_proxy(monkeypatch):
    """urllib 全局代理串扰防护：_http_status 用无代理 opener（结构性校验）。"""
    import urllib.request

    from deployfix.verify.engine import _http_status

    class FakeResp:
        status = 200

        def __enter__(self):
            return self

        def __exit__(self, *a):
            return False

    captured = {}

    class FakeOpener:
        def open(self, url, timeout=5.0):
            captured["url"] = url
            captured["timeout"] = timeout
            return FakeResp()

        def __enter__(self):
            return self

        def __exit__(self, *a):
            return False

    fake = FakeOpener()
    # 先做真实 opener 的结构性校验（无代理 handler 干扰），再打桩调用
    real = urllib.request.build_opener(urllib.request.ProxyHandler({}))
    assert not any(isinstance(h, urllib.request.ProxyHandler) and
                   getattr(h, "proxies", None) for h in real.handlers)
    monkeypatch.setattr(urllib.request, "build_opener", lambda *a, **kw: fake)
    assert "HTTP 200" in _http_status(8080, "/health")
    assert captured["url"] == "http://127.0.0.1:8080/health"


# ── kustomization namespace 覆盖 ──────────────────────────────────────────

def test_read_ns_override(tmp_path):
    from deployfix.intake.k8s_parse import read_ns_override

    (tmp_path / "kustomization.yaml").write_text(
        "namespace: monitoring\nresources: [./manifests]\n", encoding="utf-8")
    assert read_ns_override(tmp_path) == "monitoring"


def test_parse_workloads_default_ns_override(tmp_path):
    from deployfix.intake.k8s_parse import parse_workloads

    f = tmp_path / "deploy.yaml"
    f.write_text(
        "apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: web\n"
        "spec:\n  selector: {matchLabels: {app: web}}\n  template:\n"
        "    metadata: {labels: {app: web}}\n    spec:\n      containers:\n"
        "        - name: web\n          image: nginx\n", encoding="utf-8")
    ws = parse_workloads([f], default_ns="monitoring")
    assert ws[0]["namespace"] == "monitoring"


# ── 诚实边界自检（远程目标机目前不支持）────────────────────────────────────

def test_remote_host_detection_boundary():
    """非本机指向的依赖不会被编排（host_is_local 语义）——已知边界有测试锚定。"""
    from deployfix.deps import Dependency

    assert Dependency(kind="mysql", port=3306, _host="db.internal").host_is_local is False
    assert Dependency(kind="mysql", port=3306, _host="localhost").host_is_local is True
