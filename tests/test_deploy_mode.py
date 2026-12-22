"""部署方式偏好单测（v0.44.0）：auto / container / local 三种取值怎么影响自检与入口。

用户诉求："…还有是否启用容器化部署方式等等，这几个基础选项都不存在"。

这份测试守住三条：
1. **取值归一 + 人话拒绝**：`container`/`容器`/`local`/`本地` 都认得，乱填要说清合法值；
2. **形态冲突要明说**（不偷偷换形态）：容器模式配 local 形态项目、本地模式配 compose 项目都要拦；
3. **local 模式真的不查 Docker**：自检跳过 docker/compose/镜像检查 —— 否则"我不想用 Docker"
   的用户会被"没装 Docker"这种噪音阻断拦住（这条以前真会拦人）。
"""

from __future__ import annotations

from pathlib import Path

import pytest

from deployfix import deploy_mode as dm
from deployfix.models import EnvFingerprint
from deployfix.preflight.selfcheck import OK, run_selfcheck


# ── 取值与文案 ────────────────────────────────────────────────────────────
def test_normalize_accepts_aliases():
    for raw, want in (("auto", "auto"), ("自动", "auto"), ("", "auto"), (None, "auto"),
                      ("container", "container"), ("容器化", "container"), ("docker", "container"),
                      ("local", "local"), ("本地", "local"), (" NATIVE ", "local")):
        assert dm.normalize(raw) == want


def test_normalize_rejects_garbage_with_choices():
    with pytest.raises(dm.ModeError) as exc:
        dm.normalize("随便")
    assert "auto" in str(exc.value) and "local" in str(exc.value)


def test_conflict_matrix():
    assert dm.conflict("container", "local").startswith("项目按「local」形态识别")
    assert dm.conflict("container", "script")
    assert dm.conflict("local", "compose").startswith("项目是「compose」形态")
    assert dm.conflict("local", "dockerfile")
    # 不冲突 / 不确定就不拦
    assert dm.conflict("auto", "compose") == ""
    assert dm.conflict("container", "compose") == ""
    assert dm.conflict("local", "local") == ""
    assert dm.conflict("container", "") == ""
    assert dm.conflict("local", "unknown") == ""


def test_requirement_block_only_for_explicit_modes():
    assert dm.requirement_block("auto") == ""
    container = dm.requirement_block("container", "compose")
    assert "容器化部署" in container and "不要" in container
    local = dm.requirement_block("local", "local")
    assert "本地部署" in local and "docker compose up" in local
    assert "compose" in container and "local" in local          # 形态写进去了


# ── 自检：local 模式跳过整套 Docker 检查 ──────────────────────────────────
def _env(**kw) -> EnvFingerprint:
    base = {"env_kind": "bare", "ports_in_use": [], "free_mem_mb": 8192,
            "disk_free_gb": 50.0, "proxy_env": ""}
    base.update(kw)
    return EnvFingerprint(**base)


def _llm_cfg() -> dict:
    """给一份"有 key"的配置：LLM 检查无关本组用例，别让它把 blocked 顶起来。"""
    return {"llm": {"providers": [
        {"name": "api", "api_key": "sk-" + "a" * 30,
         "base_url": "https://api.deepseek.com/v1"}]}}


def _runner(ostype="linux"):
    """假 runner：**故意**把 docker 说成不可用，用来看 local 模式是否还会去查它。"""
    calls: list[str] = []

    def run(args, timeout=15, env=None, stream=False):
        joined = " ".join(str(a) for a in args)
        calls.append(joined)
        if "docker" in joined:
            return 127, "command not found"          # 没装 docker
        return 0, "ok"

    run.calls = calls                                  # type: ignore[attr-defined]
    return run


def _docker_blockers(report) -> list[str]:
    """被 Docker 相关检查挡住的项（docker_cli / docker_daemon / compose / images / platform）。"""
    interesting = ("docker", "compose", "images", "platform")
    return [c.key for c in report.manual if c.key.startswith(interesting)]

def test_local_mode_skips_docker_entirely(tmp_path: Path):
    run = _runner()
    report = run_selfcheck(platform="win32", deploy_method="local", deploy_mode="local",
                           auto_fix=False, config=_llm_cfg(), env=_env(), runner=run,
                           project_root=tmp_path)
    keys = {c.key for c in report.checks}
    assert not _docker_blockers(report), f"本地模式不该被 Docker 相关项阻断：{_docker_blockers(report)}"
    assert "docker_cli" in keys and next(c for c in report.checks
                                        if c.key == "docker_cli").status == OK
    assert "docker_daemon" not in keys and "compose" not in keys and "images" not in keys
    platform_check = next(c for c in report.checks if c.key == "platform")
    assert "本地部署" in platform_check.detail and platform_check.status == OK
    assert not any("docker info" in call for call in run.calls), \
        f"本地模式不该再去跑 docker info：{run.calls}"


def test_auto_mode_still_checks_docker(tmp_path: Path):
    """对照：auto 模式下 docker 不可用仍然阻断（不能因为加了开关就把闸门放松）。"""
    run = _runner()
    report = run_selfcheck(platform="linux", deploy_method="compose", deploy_mode="auto",
                           auto_fix=False, config=_llm_cfg(), env=_env(), runner=run,
                           project_root=tmp_path, compose_required=True)
    assert report.blocked and _docker_blockers(report), "auto 模式下 docker 不可用必须拦"


def test_container_mode_checks_docker_even_without_form_evidence(tmp_path: Path):
    """用户明确要容器 → 即使项目形态未知也按容器检查（说了要容器就别指望放行）。"""
    run = _runner()
    report = run_selfcheck(platform="linux", deploy_method="", deploy_mode="container",
                           auto_fix=False, config=_llm_cfg(), env=_env(), runner=run,
                           project_root=tmp_path)
    assert report.blocked and _docker_blockers(report)
