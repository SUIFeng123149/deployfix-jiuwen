"""部署方式识别与健康目标推导单测。"""

from __future__ import annotations

from deployfix.intake.deploy_detect import (
    _parse_port,
    derive_health_targets,
    detect_deploy_method,
    find_systemd_units,
)


def test_compose_detected(fixture_projects):
    method, compose_file, dockerfile = detect_deploy_method(fixture_projects / "compose-basic")
    assert method == "compose"
    assert compose_file is not None and compose_file.name == "docker-compose.yml"
    assert dockerfile is None


def test_dockerfile_only_detected(fixture_projects):
    method, compose_file, dockerfile = detect_deploy_method(fixture_projects / "dockerfile-only")
    assert method == "dockerfile"
    assert compose_file is None
    assert dockerfile is not None and dockerfile.name == "Dockerfile"


def test_script_detected(fixture_projects):
    method, compose_file, dockerfile = detect_deploy_method(fixture_projects / "script")
    assert method == "script"
    assert compose_file is None and dockerfile is None


def test_unknown_detected(fixture_projects):
    method, _, _ = detect_deploy_method(fixture_projects / "unknown")
    assert method == "unknown"


def test_compose_priority_over_dockerfile(fixture_projects):
    # compose-basic 无 Dockerfile；此处验证优先级规则（compose 优先于 dockerfile/script）
    method, _, _ = detect_deploy_method(fixture_projects / "compose-basic")
    assert method == "compose"


def test_health_targets_derived(fixture_projects):
    targets = derive_health_targets(fixture_projects / "compose-basic" / "docker-compose.yml")
    by_service = {t.compose_service: t for t in targets}
    assert "web" in by_service and "db" in by_service
    web = by_service["web"]
    assert web.port == 8080
    assert web.use_healthcheck is True
    db = by_service["db"]
    assert db.port == 5432          # 来自 expose
    assert db.use_healthcheck is False


def test_health_targets_none_compose():
    assert derive_health_targets(None) == []


def test_parse_port_variants():
    assert _parse_port("8080:80") == 8080
    assert _parse_port("127.0.0.1:3000:3000") == 3000
    assert _parse_port("5432") == 5432
    assert _parse_port(5432) == 5432
    assert _parse_port("") is None
    assert _parse_port("80:80/udp") is None or _parse_port("80:80/udp") == 80


# ── v0.8.1 子目录 / 变体 / 扩展检测 ────────────────────────────────────────

def test_compose_in_subdir_detected(tmp_path):
    deploy = tmp_path / "deploy"
    deploy.mkdir()
    (deploy / "docker-compose.yml").write_text("services: {web: {image: nginx}}",
                                              encoding="utf-8")
    method, compose_file, _ = detect_deploy_method(tmp_path)
    assert method == "compose"
    assert compose_file == deploy / "docker-compose.yml"


def test_dockerfile_variant_and_subdir(tmp_path):
    (tmp_path / "Containerfile").write_text("FROM scratch\n", encoding="utf-8")
    method, _, dockerfile = detect_deploy_method(tmp_path)
    assert method == "dockerfile" and dockerfile.name == "Containerfile"

    backend = tmp_path / "backend"
    backend.mkdir()
    (backend / "Dockerfile.dev").write_text("FROM scratch\n", encoding="utf-8")
    (tmp_path / "Containerfile").unlink()
    method, _, dockerfile = detect_deploy_method(tmp_path)
    assert method == "dockerfile" and dockerfile == backend / "Dockerfile.dev"


def test_script_names_and_subdir(tmp_path):
    scripts = tmp_path / "scripts"
    scripts.mkdir()
    (scripts / "bootstrap.sh").write_text("#!/bin/sh\n", encoding="utf-8")
    method, _, _ = detect_deploy_method(tmp_path)
    assert method == "script"

    (scripts / "bootstrap.sh").unlink()
    (scripts / "setup.sh").write_text("#!/bin/sh\n", encoding="utf-8")
    assert detect_deploy_method(tmp_path)[0] == "script"


def test_makefile_only_project_is_local_make(tmp_path):
    from deployfix.intake.deploy_detect import derive_local_steps

    (tmp_path / "Makefile").write_text(
        "build:\n\tgcc -o app main.c\nrun: build\n\t./app\n", encoding="utf-8")
    method, _, _ = detect_deploy_method(tmp_path)
    assert method == "local"
    steps, port = derive_local_steps("make", tmp_path)
    assert any("make run" in s for s in steps) and port is None


def test_systemd_packaging_dir(tmp_path):

    pkg = tmp_path / "packaging" / "systemd"
    pkg.mkdir(parents=True)
    (pkg / "myapp.service").write_text("[Unit]\n", encoding="utf-8")
    assert "myapp" in find_systemd_units(tmp_path)
    assert detect_deploy_method(tmp_path)[0] == "systemd"


def test_library_warning_for_node_without_service(tmp_path):
    """无服务脚本/无 bin 的 node 纯库 → 显式提示（不误判为可部署服务）。"""
    from deployfix.intake.discover import prepare_project

    (tmp_path / "package.json").write_text('{"name": "axios-like", "main": "index.js"}',
                                          encoding="utf-8")
    profile = prepare_project(str(tmp_path))
    assert any("疑似纯库项目" in w for w in profile.warnings)


def test_serverless_boundary_warning(tmp_path):
    from deployfix.intake.discover import prepare_project

    (tmp_path / "serverless.yml").write_text("service: fn\n", encoding="utf-8")
    profile = prepare_project(str(tmp_path))
    assert any("serverless" in w.lower() for w in profile.warnings)


# ── script 形态的平台分流（v0.28.0）：选对脚本 + 给对命令 ────────────────────

def test_find_script_prefers_platform_script(tmp_path):
    """项目里同时有 deploy.sh 与 deploy.ps1 时：Windows 选 `.ps1`、POSIX 选 `.sh`。

    否则会先撞到"这个平台跑不了的那个"，然后报一个用户看不懂的错。
    """
    from deployfix.intake.deploy_detect import find_script

    (tmp_path / "deploy.sh").write_text("echo sh\n", encoding="utf-8")
    (tmp_path / "deploy.ps1").write_text("Write-Output ps\n", encoding="utf-8")
    assert find_script(tmp_path, platform_name="linux").name == "deploy.sh"
    assert find_script(tmp_path, platform_name="win32").name == "deploy.ps1"
    # 默认（不指定平台）= 当前平台：本仓库的开发环境是 Linux → .sh
    assert find_script(tmp_path).name == "deploy.sh"


def test_derive_script_steps_gives_platform_command(tmp_path, monkeypatch):
    """script 形态的步骤：POSIX 给 `sh deploy.sh`，Windows 给 `powershell -File deploy.ps1`。"""
    from deployfix import shellenv
    from deployfix.intake.deploy_detect import derive_script_steps

    (tmp_path / "deploy.sh").write_text("#!/bin/sh\nPORT=8080\necho up\n", encoding="utf-8")
    steps, port = derive_script_steps(tmp_path, platform_name="linux")
    assert steps and steps[0].startswith("sh ") and "deploy.sh" in steps[0]
    assert port == 8080, "端口推断照旧（脚本里写了 PORT=8080）"

    tools = {"powershell": r"C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe"}
    monkeypatch.setattr(shellenv, "_which", lambda name: tools.get(name))
    (tmp_path / "deploy.ps1").write_text("Write-Output up\n", encoding="utf-8")
    win_steps, _ = derive_script_steps(tmp_path, platform_name="win32")
    # 包装形式（`& '<脚本>'`）而不是 `-File`：后者会把脚本里的失败报成成功（真机实测）
    assert win_steps and "powershell" in win_steps[0] and "& 'deploy.ps1'" in win_steps[0]
    assert "-File" not in win_steps[0]


def test_derive_script_steps_says_why_when_unrunnable(tmp_path):
    """跑不了时给**原因**而不是一条注定失败的命令（把失败命令塞给用户比说清更糟）。"""
    from deployfix.intake.deploy_detect import derive_script_steps

    (tmp_path / "deploy.sh").write_text("echo sh\n", encoding="utf-8")
    steps, _ = derive_script_steps(tmp_path, platform_name="win32")
    assert steps and steps[0].startswith("# 无法执行")
    assert "Git Bash" in steps[0]


def test_prepare_project_script_form_has_steps(tmp_path):
    """端到端：script 形态的项目现在**有步骤**了（以前只有 local 才推导）。"""
    from deployfix.intake.discover import prepare_project

    (tmp_path / "deploy.sh").write_text("#!/bin/sh\nPORT=9090\necho up\n", encoding="utf-8")
    profile = prepare_project(str(tmp_path))
    assert profile.deploy_method == "script"
    assert profile.local_steps, "script 形态必须给出怎么跑"
    assert any("deploy.sh" in step for step in profile.local_steps)
    assert any(t.port == 9090 for t in profile.health_targets), \
        "脚本文本里的端口要变成健康目标"
