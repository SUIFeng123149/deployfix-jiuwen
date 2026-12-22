"""v0.56.42 #2：「自动」部署方式不再强迫用户启动 Docker + 启动 Docker 绝不用别名。

用户原话：「选用自动识别部署方式时会强制要求用户启动 docker，不然会在系统中显示找不到应用」。

两层根因（都在代码里）：

1. `web/app.py` 把 `auto` 当成 `container`（`needs_container = ... or mode == "container"` 之外
   还无条件带上"项目像容器形态"），自检里 `compose_required=True` → 容器不可用就 **BLOCK**，
   用户被逼着去启动 Docker；
2. 启动 Docker 的兜底用的是**别名**：`Start-Process 'Docker Desktop'` /
   `cmd.exe /c start "" "Docker Desktop"`。本机实测 `Get-Command 'Docker Desktop'` 是
   **alias-missing** → Windows 会弹「找不到应用（在 Microsoft Store 中查找应用）」。
   一个"启动应用"的动作不该把用户带去商店。
"""

from __future__ import annotations

import re
from pathlib import Path

import pytest

from deployfix import container_env as ce
from deployfix.preflight.selfcheck import BLOCK, OK, WARN, run_selfcheck

ROOT = Path(__file__).resolve().parents[1]
SRC = ROOT / "src" / "deployfix"


def _cfg() -> dict:
    return {"llm": {"providers": [
        {"name": "api", "api_key": "sk-" + "a" * 30, "base_url": "https://api.deepseek.com/v1"}]}}


def _env():
    from deployfix.models import EnvFingerprint

    return EnvFingerprint(env_kind="wsl", ports_in_use=[], free_mem_mb=8192,
                          disk_free_gb=50.0, proxy_env="")


def _runner(ostype: str = "", compose: bool = True):
    def run(args, timeout=15, env=None, stream=False):
        joined = " ".join(args)
        if args[:2] == ["docker", "info"]:
            if not ostype:
                return 1, "Cannot connect to the Docker daemon"
            if any("OSType" in str(a) for a in args):
                return 0, f"{ostype}|29.7.2"
            return 0, "29.7.2"
        if "compose" in joined:
            return (0, "Docker Compose version v5.4.0") if compose else (127, "command not found")
        return 0, "ok"

    return run


def _check(report, key: str):
    return next(c for c in report.checks if c.key == key)


@pytest.fixture
def no_docker_desktop(monkeypatch):
    """模拟"本机没有 Docker Desktop 可执行文件"（真机 alias-missing 的场景）。"""
    import deployfix.container_env as env_mod

    fake = ce.ContainerEnv(platform="win32", docker_cli=True, daemon_ok=False,
                           desktop_installed=False, desktop_path="", state=ce.DAEMON_DOWN)
    fake.headline = ce.STATE_HEADLINE.get(ce.DAEMON_DOWN, "守护进程不可达")
    fake.steps = ["启动 Docker Desktop（开始菜单搜 “Docker Desktop”）"]
    monkeypatch.setattr(env_mod, "probe", lambda *a, **k: fake)
    return fake


# ── ①「自动」不再被当成「容器」 ────────────────────────────────────────────
def test_auto_mode_downgrades_to_local_instead_of_blocking(monkeypatch, no_docker_desktop):
    """auto + 容器形态 + 容器不可用 + **项目里有可本机直跑的源码** → 不阻断，降级本地。"""
    monkeypatch.setattr("deployfix.preflight.selfcheck.shutil.which", lambda name: "/usr/bin/docker")
    report = run_selfcheck(platform="win32", config=_cfg(), runner=_runner(ostype=""),
                           deploy_method="compose", compose_required=True,
                           deploy_mode="auto", local_viable=True, auto_fix=False)
    mode_check = _check(report, "deploy_mode_auto")
    assert mode_check.status == WARN
    assert "本地直跑" in mode_check.detail and "容器化部署" in mode_check.detail
    assert not report.blocked, f"「自动」不该把用户卡在 Docker 上：{[c.title for c in report.manual]}"
    assert _check(report, "docker_cli").status == OK, "降级后不该再去查/阻断 docker"


def test_auto_mode_container_only_project_explains_both_ways(monkeypatch, no_docker_desktop):
    """auto + 只有容器产物（例如内置模板生成的 compose）→ 仍拦下，但**两条出路都写清楚**。

    诚实优先：这时候"降级本地直跑"只是把用户从"缺 Docker"推到"缺可执行的东西"，不叫修好。
    """
    monkeypatch.setattr("deployfix.preflight.selfcheck.shutil.which", lambda name: "/usr/bin/docker")
    report = run_selfcheck(platform="win32", config=_cfg(), runner=_runner(ostype=""),
                           deploy_method="compose", compose_required=True,
                           deploy_mode="auto", local_viable=False, auto_fix=False)
    detail = _check(report, "deploy_mode_auto").detail
    assert "没有可本机直跑的形态" in detail
    assert "启动 Docker Desktop" in detail and "换成能本机直跑的项目目录" in detail
    assert report.blocked, "没有本地可跑的路时仍然要拦（并由 docker 检查给出真因）"


def test_container_mode_still_blocks_without_docker(monkeypatch, no_docker_desktop):
    """用户**明确**选了容器化 → 容器不可用仍然 BLOCK（这是他的意图，不该被我们改）。"""
    monkeypatch.setattr("deployfix.preflight.selfcheck.shutil.which", lambda name: "/usr/bin/docker")
    report = run_selfcheck(platform="win32", config=_cfg(), runner=_runner(ostype=""),
                           deploy_method="compose", compose_required=True,
                           deploy_mode="container", auto_fix=False)
    assert report.blocked
    assert _check(report, "docker_daemon").status == BLOCK
    assert not any(c.key == "deploy_mode_auto" for c in report.checks), "明确要容器就不该有降级项"


def test_auto_mode_skips_docker_checks_for_local_projects(monkeypatch):
    """auto + **确知**是 local/脚本形态 → 连 docker 都不查（"自动"就该按项目来）。"""
    monkeypatch.setattr("deployfix.preflight.selfcheck.shutil.which",
                        lambda name: (_ for _ in ()).throw(AssertionError("不该查 docker")))
    report = run_selfcheck(platform="win32", config=_cfg(), runner=_runner(ostype=""),
                           deploy_method="local", deploy_mode="auto", auto_fix=False)
    assert _check(report, "docker_cli").status == OK
    assert "不需要容器" in _check(report, "docker_cli").detail
    assert not report.blocked


# ── ② 启动 Docker 只用真实 exe（别名会弹「找不到应用」）────────────────────
def test_launch_desktop_without_real_exe_does_nothing(monkeypatch, tmp_path: Path):
    """没有确定的 exe → **一条命令都不发**（绝不退到别名）。"""
    calls: list[list[str]] = []
    env = ce.ContainerEnv(platform="win32", docker_cli=True, desktop_installed=True,
                          desktop_path=str(tmp_path / "不存在的 Docker Desktop.exe"))
    ok, why = ce.launch_desktop(env=env,
                                run=lambda argv, timeout=20: (calls.append(list(argv)), (0, ""))[1])
    assert ok is False and calls == []
    assert "找不到应用" in why, "要说清为什么不用别名启动（用户看到的就是那个系统框）"


def test_launch_desktop_uses_real_exe_path(tmp_path: Path):
    exe = tmp_path / "Docker Desktop.exe"
    exe.write_text("", encoding="utf-8")
    calls: list[list[str]] = []
    env = ce.ContainerEnv(platform="win32", desktop_installed=True, desktop_path=str(exe))
    ok, _why = ce.launch_desktop(env=env,
                                 run=lambda argv, timeout=20: (calls.append(list(argv)),
                                                               (0, ""))[1])
    assert ok is True and calls and str(exe) in " ".join(calls[0])
    assert "Start-Process" in " ".join(calls[0])


def _code_only(text: str) -> str:
    """去掉注释与文档字符串后的源码（守卫只该盯**代码**，注释里写"以前用过别名"不算）。

    这个坑本仓库踩过：`test_compose_command` 的守卫把注释里的字面量也当违规。
    """
    import ast
    import io
    import tokenize

    doc_lines: set[int] = set()
    try:
        tree = ast.parse(text)
    except SyntaxError:
        return text
    for node in ast.walk(tree):
        if isinstance(node, (ast.Module, ast.ClassDef, ast.FunctionDef, ast.AsyncFunctionDef)):
            body = getattr(node, "body", [])
            if (body and isinstance(body[0], ast.Expr)
                    and isinstance(body[0].value, ast.Constant)
                    and isinstance(body[0].value.value, str)):
                doc_lines.update(range(body[0].lineno, (body[0].end_lineno or 0) + 1))
    keep = [tok for tok in tokenize.generate_tokens(io.StringIO(text).readline)
            if tok.type != tokenize.COMMENT
            and not (tok.type == tokenize.STRING and tok.start[0] in doc_lines)]
    return tokenize.untokenize(keep)


def test_no_alias_launch_anywhere_in_src():
    """源码守卫：**任何地方**都不许再用别名启动 Docker Desktop。

    这条是本会话真机踩点（`Get-Command 'Docker Desktop'` = alias-missing）的直接固化 ——
    旧的 `_start_docker` 与 `setup_wizard._START_CMD` 都曾在这里翻车。
    """
    patterns = (r"Start-Process\s+'Docker Desktop'",
                r'"start",\s*"",\s*"Docker Desktop"',
                r'\{\s*"windows",\s*"docker"\s*\}\s*:\s*\[\s*"powershell')
    bad: list[str] = []
    for path in SRC.rglob("*.py"):
        code = _code_only(path.read_text(encoding="utf-8", errors="replace"))
        bad.extend(f"{path.relative_to(ROOT)}: {pattern}"
                   for pattern in patterns if re.search(pattern, code))
    assert not bad, f"不许用别名启动 Docker（会弹「找不到应用」）：{bad}"


def test_setup_wizard_start_plan_has_no_windows_alias(monkeypatch, no_docker_desktop):
    """开箱向导的"启动容器后端"命令同样不能是别名。"""
    from deployfix import setup_wizard as sw

    plan = sw.start_plan("docker", {"host": {"os": "windows"}}, system="windows")
    assert plan is None, "拿不到真实 exe 就该返回 None（界面显示「手动启动」），而不是别名命令"
