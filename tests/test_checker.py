"""③ 回归保护（deployfix-check.yml）单测。"""

from __future__ import annotations

import subprocess

from deployfix.checker import CHECK_FILE, init_check, run_check


def _simple_profile(tmp_path, deploy_method="compose"):
    from pathlib import Path

    from deployfix.models import HealthTarget, ProjectProfile

    targets = []
    if deploy_method == "compose":
        targets = [HealthTarget(port=8080, compose_service="web")]
    if deploy_method == "systemd":
        targets = [HealthTarget(service_unit="myapp", port=9090)]
    return ProjectProfile(
        root=Path(tmp_path),
        deploy_method=deploy_method,
        health_targets=targets,
        local_steps=[],
    )


def test_init_check_writes_file(tmp_path):
    profile = _simple_profile(tmp_path, "compose")
    path = init_check(profile)
    assert path == tmp_path / CHECK_FILE
    assert path.exists()
    text = path.read_text(encoding="utf-8")
    assert "compose_ps" in text and "port: 8080" in text


def test_init_check_systemd_uses_service_unit(tmp_path):
    profile = _simple_profile(tmp_path, "systemd")
    path = init_check(profile)
    text = path.read_text(encoding="utf-8")
    assert "type: service" in text and "name: myapp" in text
    # 端口目标也应生成 port 探针（而非误判为 service）
    assert "type: port" in text and "port: 9090" in text
    assert "name: script" not in text


def test_run_check_missing_file(tmp_path):
    ok, lines = run_check(tmp_path)
    assert not ok
    assert any(CHECK_FILE in l for l in lines)


def test_run_check_compose_ok(monkeypatch, tmp_path):
    _simple_profile(tmp_path, "compose")
    init_check(_simple_profile(tmp_path, "compose"))

    def fake_run(args, *a, **kw):
        class R:
            returncode = 0
            stdout = "web Up 5 seconds\n"
            stderr = ""
        return R()

    monkeypatch.setattr(subprocess, "run", fake_run)
    monkeypatch.setattr("deployfix.verify.engine._port_reachable", lambda p: True)
    ok, lines = run_check(tmp_path)
    assert ok
    assert any("compose 服务运行" in l for l in lines)


def test_run_check_port_probe(monkeypatch, tmp_path):
    _simple_profile(tmp_path, "compose")
    init_check(_simple_profile(tmp_path, "compose"))

    def fake_run(args, *a, **kw):
        class R:
            returncode = 0
            stdout = "web Up 5 seconds\n"
            stderr = ""
        return R()

    monkeypatch.setattr(subprocess, "run", fake_run)
    monkeypatch.setattr("deployfix.verify.engine._port_reachable", lambda p: True)
    ok, lines = run_check(tmp_path)
    assert ok
    assert any("端口 8080 监听中" in l for l in lines)


def test_init_check_generates_http_probe(tmp_path):
    """带 healthcheck URL 的目标 → 生成 http 探针（而非裸 port）。"""
    from deployfix.models import HealthTarget, ProjectProfile

    profile = ProjectProfile(
        root=tmp_path, deploy_method="compose",
        health_targets=[HealthTarget(port=8080, http_path="/health", compose_service="web")],
    )
    init_check(profile)
    text = (tmp_path / CHECK_FILE).read_text(encoding="utf-8")
    assert "type: http" in text and "path: /health" in text and "expect: 200" in text


def test_run_check_http_ok_and_fail(monkeypatch, tmp_path):
    from deployfix.models import HealthTarget, ProjectProfile

    profile = ProjectProfile(
        root=tmp_path, deploy_method="compose",
        health_targets=[HealthTarget(port=8080, http_path="/health")],
    )
    init_check(profile)

    def fake_run(args, *a, **kw):
        class R:
            returncode = 0
            stdout = ""
            stderr = ""
        r = R()
        if "ps" in args:                       # compose ps 应表示健康栈（空输出 = 无容器 = 不健康）
            r.stdout = "app Up 10 seconds"
        return r

    monkeypatch.setattr(subprocess, "run", fake_run)      # 打桩 compose ps（真实 docker 不可用）
    monkeypatch.setattr("deployfix.checker._http_ok", lambda *a, **kw: 200)
    ok, lines = run_check(tmp_path)
    assert ok
    assert any("HTTP /health @8080 → 200" in l for l in lines)

    monkeypatch.setattr("deployfix.checker._http_ok", lambda *a, **kw: 503)
    ok, lines = run_check(tmp_path)
    assert not ok
    assert any("503" in l and "期望 200" in l for l in lines)

    monkeypatch.setattr("deployfix.checker._http_ok", lambda *a, **kw: -1)
    ok, lines = run_check(tmp_path)
    assert not ok
    assert any("不可达" in l for l in lines)


def test_write_ci_workflow(tmp_path):
    from deployfix.checker import CI_FILE, write_ci_workflow

    out = write_ci_workflow(tmp_path)
    assert out == tmp_path / CI_FILE
    text = out.read_text(encoding="utf-8")
    assert "deployfix check ." in text and "workflow_dispatch" in text


# ── v0.8.15 回归保护审查回归 ──────────────────────────────────────────────

def test_run_check_missing_docker_does_not_crash(monkeypatch, tmp_path):
    """工具缺失（docker 未安装）：不再裸崩——[!] 环境提示并跳过（可执行性）。"""
    from deployfix.checker import CHECK_FILE

    (tmp_path / CHECK_FILE).write_text(
        "project: p\ndeploy_method: compose\nprobes:\n  - {type: compose_ps}\n",
        encoding="utf-8")

    def raise_run(*a, **kw):
        raise FileNotFoundError("docker")

    monkeypatch.setattr("subprocess.run", raise_run)
    ok, lines = run_check(tmp_path)
    assert ok                                    # 环境缺失 = 降级，不判失败
    assert any("docker 未安装" in l for l in lines)
    assert any("[!]" in l for l in lines)


def test_run_check_placeholder_probe_fails(tmp_path):
    """占位探针（无有效目标）→ 判失败："没查"不能算"通过"（原空转全绿漏洞）。"""
    from deployfix.checker import CHECK_FILE

    (tmp_path / CHECK_FILE).write_text(
        "project: p\ndeploy_method: unknown\nprobes:\n"
        "  - {type: port, port: null, note: 无自动探针，请人工补充}\n",
        encoding="utf-8")
    ok, lines = run_check(tmp_path)
    assert not ok
    assert any("未配置任何有效探针" in l for l in lines)


def test_run_check_helm_uses_deep_verify(monkeypatch, tmp_path):
    """helm_releases 探针深检：release=deployed 但 Pod CrashLoopBackOff → 必须失败
    （原浅验证"deployed 即过"与 verify 引擎 v0.8.9 深检不一致）。"""
    import json

    from deployfix.checker import CHECK_FILE

    (tmp_path / CHECK_FILE).write_text(
        "project: p\ndeploy_method: helm\nprobes:\n  - {type: helm_releases}\n",
        encoding="utf-8")

    def fake_run(cmd, **kw):
        if cmd[0] == "helm":
            return type("R", (), {"returncode": 0, "stdout": json.dumps(
                [{"name": "prom", "namespace": "monitoring", "status": "deployed"}]),
                "stderr": ""})()
        return type("R", (), {"returncode": 0, "stdout": json.dumps({"items": [{
            "metadata": {"name": "prom-0", "labels": {}},
            "status": {"phase": "Running", "containerStatuses": [
                {"ready": False, "restartCount": 7,
                 "state": {"waiting": {"reason": "CrashLoopBackOff"}}}]}}]}),
            "stderr": ""})()

    monkeypatch.setattr("subprocess.run", fake_run)
    monkeypatch.setattr("shutil.which", lambda n: "/usr/bin/kubectl")
    ok, lines = run_check(tmp_path)
    assert not ok
    assert any("未就绪" in l for l in lines)


def test_run_check_service_degrade_without_systemd(monkeypatch, tmp_path):
    """宿主无 systemd（WSL/容器）：service 探针降级提示，不判失败（与 verify_systemd 一致）。"""
    from deployfix.checker import CHECK_FILE

    (tmp_path / CHECK_FILE).write_text(
        "project: p\ndeploy_method: systemd\nprobes:\n  - {type: service, name: app.service}\n",
        encoding="utf-8")
    monkeypatch.setattr("deployfix.verify.engine._systemd_running", lambda: False)
    ok, lines = run_check(tmp_path)
    assert ok
    assert any("未运行 systemd" in l for l in lines)


def test_run_check_shows_steps_hint(tmp_path):
    from deployfix.checker import CHECK_FILE

    (tmp_path / CHECK_FILE).write_text(
        "project: p\ndeploy_method: local\n"
        "steps: ['npm ci', 'node app.js']\n"
        "probes:\n  - {type: port, port: 8000}\n",
        encoding="utf-8")
    _, lines = run_check(tmp_path)
    assert any("检查步骤" in l and "npm ci" in l for l in lines)


def test_ci_template_installs_deployfix_not_project(tmp_path):
    """CI 模板：安装的是 deployfix（git），不是把待部署项目当包装（原 pip install -e . 语义错误）。"""
    from deployfix.checker import write_ci_workflow

    out = write_ci_workflow(tmp_path)
    text = out.read_text(encoding="utf-8")
    assert "pip install -q git+https://github.com/your-org/deployfix.git" in text
    assert "pip install -q -e ." not in text
