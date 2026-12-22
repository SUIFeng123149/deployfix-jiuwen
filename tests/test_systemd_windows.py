"""④ systemd / Windows 原生桥接：部署方式识别 + 健康目标 + 校验引擎单测。"""

from __future__ import annotations

import subprocess

from deployfix.intake.deploy_detect import (
    derive_script_port,
    detect_deploy_method,
    find_systemd_units,
)
from deployfix.intake.discover import prepare_project
from deployfix.verify.engine import verify_systemd


def test_systemd_units_found_at_root(tmp_path):
    (tmp_path / "myapp.service").write_text("[Unit]\nName=myapp\n", encoding="utf-8")
    assert find_systemd_units(tmp_path) == ["myapp"]


def test_systemd_units_found_in_deploy_dir(tmp_path):
    deploy = tmp_path / "deploy" / "systemd"
    deploy.mkdir(parents=True)
    (deploy / "web.service").write_text("[Service]\n", encoding="utf-8")
    (deploy / "worker.service").write_text("[Service]\n", encoding="utf-8")
    assert find_systemd_units(tmp_path) == ["web", "worker"]


def test_systemd_method_detected_priority_over_local(tmp_path):
    """*.service 存在 → systemd（优先级高于 local 的散落技术栈文件）。"""
    (tmp_path / "myapp.service").write_text("[Unit]\n", encoding="utf-8")
    (tmp_path / "package.json").write_text("{}", encoding="utf-8")
    method, _, _ = detect_deploy_method(tmp_path)
    assert method == "systemd"


def test_systemd_profile_health_targets(tmp_path):
    (tmp_path / "myapp.service").write_text("[Unit]\n", encoding="utf-8")
    deploy = tmp_path / "deploy"
    deploy.mkdir()
    # v0.8.1：deploy/start.sh 会命中"script 子目录识别"（优先于 systemd），
    # 因此用不在脚本名单里的 srv.sh 验证 systemd 路径的端口推断
    (deploy / "srv.sh").write_text("#!/bin/sh\nexec node dist/main.js --port 9099\n",
                                   encoding="utf-8")
    profile = prepare_project(str(tmp_path))
    assert profile.deploy_method == "systemd"
    assert any(t.service_unit == "myapp" for t in profile.health_targets)
    assert any(t.port == 9099 for t in profile.health_targets)   # 从脚本推断端口


def test_windows_ps1_script_detected(tmp_path):
    (tmp_path / "deploy.ps1").write_text("Write-Host 'start'\n", encoding="utf-8")
    method, _, _ = detect_deploy_method(tmp_path)
    assert method == "script"
    profile = prepare_project(str(tmp_path))
    assert any("Windows" in w for w in profile.warnings)


def test_windows_bat_detected(tmp_path):
    (tmp_path / "start.bat").write_text("@echo off\r\n", encoding="utf-8")
    method, _, _ = detect_deploy_method(tmp_path)
    assert method == "script"


def test_iis_webconfig_warning(tmp_path):
    """web.config（IIS 托管标记）→ 诚实提示，不冒充自动排障能力。"""
    (tmp_path / "web.config").write_text("<configuration/>", encoding="utf-8")
    (tmp_path / "package.json").write_text("{}", encoding="utf-8")
    profile = prepare_project(str(tmp_path))
    assert any("IIS" in w for w in profile.warnings)
    # IIS 标记不改变部署方式判定（仍是 unknown，交给提示层）
    assert profile.deploy_method in ("unknown", "local")


def test_warnings_reach_prompt_context():
    from deployfix.llm.prompts import build_context_message

    msg = build_context_message({
        "project_root": "/p", "deploy_method": "script",
        "warnings": ["检测到 IIS 托管标记（web.config）"],
    })
    assert "# 项目提示（接入时检测）" in msg["content"]
    assert "IIS" in msg["content"]


def test_no_warning_section_when_empty():
    from deployfix.llm.prompts import build_context_message

    content = build_context_message({"project_root": "/p", "deploy_method": "local"})["content"]
    assert "项目提示" not in content


def test_derive_script_port_patterns(tmp_path):
    cases = {
        "deploy.ps1": "Start-Process node -ArgumentList 'dist/main.js','--port','8188'",
        "start.bat": "set PORT=8388\r\n",
        "start.sh": "exec python app.py --port 8588",
    }
    for name, text in cases.items():
        f = tmp_path / name
        f.write_text(text, encoding="utf-8")
        port = derive_script_port(f)
        assert port, name
        assert port in (8188, 8388, 8588)


def test_verify_systemd_active(monkeypatch):
    def fake_run(*args, **kwargs):
        class R:
            returncode = 0
            stdout = "active\n"
        return R()

    monkeypatch.setattr(subprocess, "run", fake_run)
    monkeypatch.setattr("deployfix.verify.engine._systemd_running", lambda: True)
    ok, lines = verify_systemd([type("T", (), {"service_unit": "myapp", "port": None})()])
    assert ok
    assert any("myapp: active ✓" in l for l in lines)


def test_verify_systemd_failed_not_installed(monkeypatch):
    """inactive + systemctl cat 找不到 → 明确提示单元未安装。"""

    def fake_run(argv, *a, **kw):
        class R:
            pass
        r = R()
        if argv[:2] == ["systemctl", "is-active"]:
            r.returncode, r.stdout, r.stderr = 3, "inactive\n", ""
        else:                       # systemctl cat → 单元不存在
            r.returncode, r.stdout, r.stderr = 4, "", "Unit myapp.service could not be found."
        return r

    monkeypatch.setattr(subprocess, "run", fake_run)
    monkeypatch.setattr("deployfix.verify.engine._systemd_running", lambda: True)
    ok, lines = verify_systemd([type("T", (), {"service_unit": "myapp", "port": None})()])
    assert not ok
    assert any("myapp: inactive ✗" in l for l in lines)
    assert any("单元未安装" in l for l in lines)


def test_verify_systemd_failed_installed(monkeypatch):
    """inactive 但单元文件存在（已安装未启动）→ 不带"未安装"提示。"""

    def fake_run(argv, *a, **kw):
        class R:
            pass
        r = R()
        if argv[:2] == ["systemctl", "is-active"]:
            r.returncode, r.stdout, r.stderr = 3, "inactive\n", ""
        else:
            r.returncode, r.stdout, r.stderr = 0, "# /etc/systemd/system/myapp.service\n", ""
        return r

    monkeypatch.setattr(subprocess, "run", fake_run)
    monkeypatch.setattr("deployfix.verify.engine._systemd_running", lambda: True)
    ok, lines = verify_systemd([type("T", (), {"service_unit": "myapp", "port": None})()])
    assert not ok
    assert not any("单元未安装" in l for l in lines)


def test_verify_systemd_degrades_on_non_systemd_host(monkeypatch):
    """宿主无 systemd（WSL/容器）→ 跳过单元检查，端口探测为准。"""
    monkeypatch.setattr("deployfix.verify.engine._systemd_running", lambda: False)
    monkeypatch.setattr("deployfix.verify.engine._port_reachable", lambda p: True)
    ok, lines = verify_systemd([type("T", (), {"service_unit": "myapp", "port": 9999})()])
    assert ok                       # 不因"无法查单元"而判失败
    assert any("未运行 systemd" in l for l in lines)
    assert any("端口 9999: OPEN" in l for l in lines)


def test_verify_systemd_degraded_port_failure(monkeypatch):
    monkeypatch.setattr("deployfix.verify.engine._systemd_running", lambda: False)
    monkeypatch.setattr("deployfix.verify.engine._port_reachable", lambda p: False)
    ok, lines = verify_systemd([type("T", (), {"service_unit": "myapp", "port": 9999})()])
    assert not ok
    assert any("端口 9999: CLOSED" in l for l in lines)


def test_verify_systemd_systemctl_missing(monkeypatch):
    """systemd 在跑但 systemctl 不可用 → 记失败并提示。"""
    def fake_run(*args, **kwargs):
        raise FileNotFoundError("systemctl")

    monkeypatch.setattr(subprocess, "run", fake_run)
    monkeypatch.setattr("deployfix.verify.engine._systemd_running", lambda: True)
    ok, lines = verify_systemd([type("T", (), {"service_unit": "myapp", "port": None})()])
    assert not ok
    assert any("无法查询" in l for l in lines)


def test_verify_systemd_no_targets(monkeypatch):
    monkeypatch.setattr("deployfix.verify.engine._systemd_running", lambda: True)
    ok, lines = verify_systemd([])
    assert ok
    assert any("跳过状态检查" in l for l in lines)
