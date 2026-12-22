"""Windows 原生可部署性单测（v0.25.0 / P3 达成标志；v0.42.0 修正判据）。

**真机实测发现的阻断（v0.25.0，第一版修正）**：在真 Windows 上跑 `deployfix selfcheck` 得到

```
✗ 执行环境 | 需人工 | Windows 原生 Python（win32）——Docker 镜像里是 Linux 容器
   → 在 WSL2 里执行：wsl -d Ubuntu-22.04 -e bash -lc '<你的命令>'
```

第一版把判据从"平台是 win"改成"项目形态是否需要 Linux 容器"（compose/dockerfile/k8s/helm
需要；local/script/systemd 不需要）。但**容器形态在 Windows 上仍被一律阻断** ——

**v0.42.0（用户报的实病）**：用模板库的模板时自检直接卡在"执行环境"。真机复现（Windows 11 +
Docker Desktop 29.7.2）：

```
blocked = True｜✔ 9 通过 / ⚠ 1 警告 / ✖ 1 阻断
[BLOCK] 执行环境：Windows 原生 Python（win32）——Docker 镜像为 Linux 容器
[OK   ] Docker CLI / Docker 守护进程：可达（29.7.2）/ Compose 兼容层：docker-compose 5.4.0
$ docker info --format {{.OSType}} → linux           ← 本机 Docker 跑的就是 Linux 容器
```

即：**旁边几行自己写着"守护进程可达、compose 可用"，平台项却说跑不了**。判据改成
"本机 Docker 能跑什么容器"：`OSType=linux` → 放行；`OSType=windows`（Windows 容器模式）→
阻断并给"Switch to Linux containers"；探不到 → 只 WARN，准确原因交给守护进程检查说。
"""

from __future__ import annotations

from pathlib import Path

import pytest

from deployfix.preflight.selfcheck import _needs_linux_containers, run_selfcheck

# ── 判定本身（纯函数） ─────────────────────────────────────────────────────

@pytest.mark.parametrize("method", ["compose", "dockerfile", "k8s", "helm", "deps"])
def test_container_forms_need_linux_containers(method: str):
    assert _needs_linux_containers(method) is True


@pytest.mark.parametrize("method", ["local", "script", "systemd", ""])
def test_non_container_forms_do_not_need_containers(method: str):
    assert _needs_linux_containers(method) is False


def test_method_wins_over_loose_evidence():
    """给了明确形态就以它为准（compose 文件存在但形态是 local？以形态为准）。"""
    assert _needs_linux_containers("local", compose_required=True) is False
    assert _needs_linux_containers("compose", compose_required=False) is True


def test_falls_back_to_evidence_when_method_unknown(tmp_path: Path):
    assert _needs_linux_containers("", compose_required=True) is True
    compose = tmp_path / "docker-compose.yml"
    compose.write_text("services: {}\n", encoding="utf-8")
    assert _needs_linux_containers("", compose_path=compose) is True
    assert _needs_linux_containers("", images=("redis:7-alpine",)) is True
    assert _needs_linux_containers("", compose_path=tmp_path / "不存在.yml", images=()) is False


def test_method_is_case_and_space_insensitive():
    assert _needs_linux_containers("  Compose ") is True
    assert _needs_linux_containers(" LOCAL") is False


# ── run_selfcheck 的平台检查（Windows 分支） ──────────────────────────────

def _platform_check(report):
    return next(c for c in report.checks if c.key == "platform")


def _docker_runner(ostype: str = "linux", server: str = "29.7.2"):
    """模拟 Windows 上的 Docker Desktop：`docker info --format {{.OSType}}` 答得出类型。"""

    def run(args, timeout=15, env=None, stream=False):
        joined = " ".join(str(a) for a in args)
        if str(args[0]).startswith("docker") and "info" in joined:
            return (0, f"{ostype}|{server}") if ostype else (1, "daemon unreachable")
        if "compose" in joined and "version" in joined:
            return (0, f"Docker Compose version v{server}") if ostype else (127, "not found")
        if "images" in joined or "image inspect" in joined:
            return 0, "sha256:deadbeef"
        return 0, "ok"

    return run


def test_windows_local_project_is_not_blocked(monkeypatch: pytest.MonkeyPatch):
    """**核心**：Windows 原生 + local 形态 → 不再阻断（P3 达成标志的前提）。"""
    report = run_selfcheck(platform="win32", deploy_method="local", auto_fix=False,
                           runner=_docker_runner())
    check = _platform_check(report)
    assert check.status == "ok", f"local 项目在 Windows 上不该被平台检查阻断：{check.detail}"
    assert check.manual is False
    assert "不需要 Linux 容器" in check.detail


def test_windows_script_project_is_not_blocked(monkeypatch: pytest.MonkeyPatch):
    report = run_selfcheck(platform="win32", deploy_method="script", auto_fix=False,
                           runner=_docker_runner())
    assert _platform_check(report).status == "ok"


def _llm_cfg() -> dict:
    return {"llm": {"providers": [{"name": "api", "api_key": "sk-" + "a" * 30,
                                   "base_url": "https://api.deepseek.com/v1"}]}}


def test_windows_compose_project_with_linux_docker_passes():
    """**v0.42.0 修正（用户报的实病）**：Windows 原生 + Docker Desktop（OSType=linux）
    跑 compose **不该阻断** —— 以前判据是"宿主是不是 Windows"，把模板库整条路挡死了。"""
    report = run_selfcheck(platform="win32", deploy_method="compose", auto_fix=False,
                           config=_llm_cfg(), runner=_docker_runner(ostype="linux"))
    check = _platform_check(report)
    assert check.status == "ok", check.detail
    assert "OSType=linux" in check.detail
    assert not report.manual, f"不该有需人工项：{[c.title for c in report.manual]}"
    assert not report.blocked


def test_windows_compose_project_blocked_only_in_windows_container_mode():
    """真的跑不了才拦：Docker 在 Windows 容器模式下跑不了 Linux 镜像。"""
    report = run_selfcheck(platform="win32", deploy_method="compose", auto_fix=False,
                           config=_llm_cfg(), runner=_docker_runner(ostype="windows"))
    check = _platform_check(report)
    assert check.status == "block" and check.manual is True
    assert "Switch to Linux containers" in check.fix


def test_linux_platform_check_unchanged(monkeypatch: pytest.MonkeyPatch):
    class _Env:
        env_kind = "wsl"

    report = run_selfcheck(platform="linux", deploy_method="local", env=_Env(),
                           auto_fix=False, runner=_docker_runner())
    check = _platform_check(report)
    assert check.status == "ok" and "wsl" in check.detail


def test_windows_without_method_uses_evidence():
    """没给形态但带镜像证据（容器项目）→ 仍按容器判定（保守，不放松真约束）。"""
    report = run_selfcheck(platform="win32", images=("redis:7-alpine",), auto_fix=False,
                           runner=_docker_runner(ostype="windows"))
    assert _platform_check(report).status == "block"


# ── 调用点接线（真跑 CLI 的 selfcheck 命令路径） ──────────────────────────

def test_cli_selfcheck_passes_deploy_method(tmp_path: Path,
                                            monkeypatch: pytest.MonkeyPatch):
    """CLI 的 selfcheck 必须把**项目形态**传下去（否则 Windows 上还是无条件阻断）。"""
    from typer.testing import CliRunner

    from deployfix.cli.main import app

    seen: dict = {}

    def fake_selfcheck(**kwargs):
        seen.update(kwargs)
        from deployfix.preflight.selfcheck import Report

        return Report()

    monkeypatch.setattr("deployfix.cli.main.run_selfcheck", fake_selfcheck)
    project = tmp_path / "app"
    project.mkdir()
    (project / "package.json").write_text('{"name":"x","scripts":{"start":"node i.js"}}',
                                          encoding="utf-8")
    result = CliRunner().invoke(app, ["selfcheck", str(project), "--no-fix"])
    assert result.exit_code == 0, result.output
    assert seen.get("deploy_method") == "local", f"未传对形态：{seen.get('deploy_method')!r}"


def test_cli_selfcheck_without_project_passes_empty_method(tmp_path: Path,
                                                           monkeypatch: pytest.MonkeyPatch):
    """纯系统级自检（无项目）→ 形态为空 → 走证据判定（没有容器证据就不阻断）。"""
    from typer.testing import CliRunner

    from deployfix.cli.main import app

    seen: dict = {}

    def fake_selfcheck(**kwargs):
        seen.update(kwargs)
        from deployfix.preflight.selfcheck import Report

        return Report()

    monkeypatch.setattr("deployfix.cli.main.run_selfcheck", fake_selfcheck)
    result = CliRunner().invoke(app, ["selfcheck", "--no-fix"])
    assert result.exit_code == 0, result.output
    assert seen.get("deploy_method") == ""
