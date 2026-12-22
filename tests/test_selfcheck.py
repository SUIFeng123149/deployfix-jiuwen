"""部署前环境自检（v0.9.3 / v0.9.4）：三态判定、自动修复、需人工中止、compose 事实提取。"""

from __future__ import annotations

from pathlib import Path

from deployfix.intake.scaffold import find_template, generate_project, read_meta
from deployfix.models import EnvFingerprint
from deployfix.preflight.selfcheck import (
    BLOCK,
    OK,
    WARN,
    compose_facts,
    registry_candidates,
    run_selfcheck,
)


def _cfg(key: str = "sk-" + "a" * 30) -> dict:
    return {"llm": {"providers": [
        {"name": "api", "api_key": key, "base_url": "https://api.deepseek.com/v1"},
    ]}}


def _placeholder_cfg() -> dict:
    return {"llm": {"providers": [
        {"name": "api", "api_key": "sk-...", "base_url": "https://api.deepseek.com/v1"},
        {"name": "ollama", "base_url": "http://localhost:11434/v1", "model": "qwen2.5:14b"},
    ]}}


def _env(**kw) -> EnvFingerprint:
    base = {"env_kind": "wsl", "ports_in_use": [], "free_mem_mb": 8192,
            "disk_free_gb": 50.0, "proxy_env": ""}
    base.update(kw)
    return EnvFingerprint(**base)


def _runner(images_ok: bool = True, fail: tuple[str, ...] = (), pull_ok: bool = True,
            ostype: str = "linux", server: str = "27.0.3", compose: bool = True):
    """假的外部命令执行器：按命令前缀返回结果。

    `ostype` 模拟 `docker info --format {{.OSType}}` 的答案（v0.42.0：Windows 上的
    执行环境判据从"宿主 OS"改成"本机 Docker 能跑什么容器"）；
    `compose=False` 模拟 compose 完全不可用。
    """

    def run(args, timeout=15, env=None, stream=False):
        joined = " ".join(args)
        for pattern in fail:
            if pattern in joined:
                return 1, f"fail: {pattern}"
        if args[:2] == ["docker", "info"]:
            if not ostype:                       # 守护进程不可达：两种 info 都失败
                return 1, "daemon unreachable"
            if any("OSType" in str(a) for a in args):
                return 0, f"{ostype}|{server}"
            return 0, server
        if args[:3] == ["docker", "compose", "version"]:
            return (0, f"Docker Compose version v{server}") if compose else (127, "not found")
        if args[:3] == ["docker", "image", "inspect"]:
            return (0, "ok") if images_ok else (1, "no such image")
        if args[:2] == ["docker", "pull"]:
            return (0, "pulled") if pull_ok else (1, "denied")
        # 未登记的 compose 探针（v0.25.0：解析器会试 `docker-compose` standalone 等）一律当"没有"，
        # 否则万能兜底会让"compose 缺失"的用例变成"compose 可用"
        if "compose" in " ".join(args):
            return 127, f"command not found: {args[0]}"
        return 0, "ok"

    return run


def _which_docker(monkeypatch):
    monkeypatch.setattr("deployfix.preflight.selfcheck.shutil.which",
                        lambda name: "/usr/bin/docker")


def _no_sleep(_seconds):
    return None


def _fake_desktop_installed(monkeypatch, tmp_path=None):
    """让 `container_env.launch_desktop` 认为本机有**真实存在**的 Docker Desktop.exe。

    v0.56.42 起"启动 Docker"只用探测到的真实 exe（别名启动会让 Windows 弹
    「找不到应用」并跳应用商店，本机实测 `Get-Command 'Docker Desktop'` 是 alias-missing），
    所以"自动启动守护进程"这类用例必须给出一个真实存在的路径 —— 否则它**故意**什么都不启动。
    """
    import tempfile

    import deployfix.container_env as env_mod

    exe = Path(tmp_path or tempfile.mkdtemp()) / "Docker Desktop.exe"
    exe.parent.mkdir(parents=True, exist_ok=True)
    exe.write_text("", encoding="utf-8")
    fake = env_mod.ContainerEnv(platform="win32", docker_cli=True, daemon_ok=False,
                                desktop_installed=True, desktop_path=str(exe))
    monkeypatch.setattr(env_mod, "probe", lambda *a, **k: fake)
    return fake


def _prober_ok(_base_url, timeout=2.0):
    return 200, '{"object": "list", "data": [{"id": "qwen2.5:14b"}]}'


def _prober_empty(_base_url, timeout=2.0):
    return 200, '{"object": "list", "data": []}'


def _prober_down(_base_url, timeout=2.0):
    return 0, ""


def _check(report, key: str):
    for check in report.checks:
        if check.key == key:
            return check
    raise AssertionError(f"没有 {key} 检查项：{[c.key for c in report.checks]}")


def _status(report, key: str) -> str:
    return _check(report, key).status


# ── 基础三态 ───────────────────────────────────────────────────────────────

def test_windows_native_container_form_with_linux_docker_passes(monkeypatch):
    """**v0.42.0 的修正（用户报的实病）**：Windows 原生 + Docker Desktop（OSType=linux）
    跑容器形态**不该阻断** —— 以前只看宿主 OS，于是模板库这条路被整条挡住。"""
    _which_docker(monkeypatch)
    report = run_selfcheck(platform="win32", config=_cfg(),
                           runner=_runner(ostype="linux", server="29.7.2"),
                           deploy_method="compose")
    check = _check(report, "platform")
    assert check.status == OK and not check.manual
    assert "Linux 容器" in check.detail and "OSType=linux" in check.detail
    assert not report.blocked, f"不该阻断：{[c.title for c in report.manual]}"


def test_windows_native_windows_container_mode_blocks_with_switch_hint(monkeypatch):
    """真的跑不了才阻断：Docker 处于 Windows 容器模式 → 给"切到 Linux 容器"的真指令。"""
    _which_docker(monkeypatch)
    report = run_selfcheck(platform="win32", config=_cfg(), runner=_runner(ostype="windows"),
                           deploy_method="compose")
    check = _check(report, "platform")
    assert check.status == BLOCK and check.manual
    assert "Switch to Linux containers" in check.fix


def test_windows_native_unknown_docker_kind_only_warns(monkeypatch):
    """探不到容器类型（守护进程不可达）→ 平台项只 WARN：准确原因由守护进程检查说，
    免得给出"Windows 不能跑 Linux 容器"这种误导性理由。"""
    _which_docker(monkeypatch)
    report = run_selfcheck(platform="win32", config=_cfg(), runner=_runner(ostype=""),
                           deploy_method="compose")
    check = _check(report, "platform")
    assert check.status == WARN and not check.manual
    assert _status(report, "docker_daemon") == BLOCK      # 真原因在这里
    assert "Windows 容器" not in check.detail


def test_windows_native_allows_local_forms(monkeypatch):
    """**v0.25.0 的行为修正**：Windows 原生 + local/脚本形态**不再阻断**。

    原先只要 `sys.platform` 是 win 就一律 BLOCK —— 真机实测（v0.24.0）时发现，
    这会让「没有 WSL 的 Windows 上跑通 local 与脚本形态」（P3 达成标志）根本走不到。
    """
    _which_docker(monkeypatch)
    report = run_selfcheck(platform="win32", config=_cfg(), runner=_runner(),
                           deploy_method="local")
    check = _check(report, "platform")
    assert check.status == OK and not check.manual
    assert "不需要 Linux 容器" in check.detail


def test_windows_native_without_method_stays_conservative(monkeypatch):
    """没给形态且没有容器证据：不阻断（local 是默认可行路径）；
    但只要出现镜像/ compose 证据就仍按容器处理（见 test_selfcheck 的 windows_deployable 组）。"""
    _which_docker(monkeypatch)
    report = run_selfcheck(platform="win32", config=_cfg(), runner=_runner())
    assert _check(report, "platform").status == OK
    report2 = run_selfcheck(platform="win32", config=_cfg(), runner=_runner(ostype="windows"),
                            images=("redis:7-alpine",))
    assert _check(report2, "platform").status == BLOCK


def test_docker_cli_missing_blocks(monkeypatch):
    monkeypatch.setattr("deployfix.preflight.selfcheck.shutil.which", lambda name: None)
    report = run_selfcheck(platform="linux", config=_cfg(), runner=_runner())
    assert report.blocked and _status(report, "docker_cli") == BLOCK


def test_compose_missing_blocks_only_when_required(monkeypatch):
    _which_docker(monkeypatch)
    fail = ("docker compose version",)
    assert _status(run_selfcheck(platform="linux", config=_cfg(), runner=_runner(fail=fail),
                                 compose_required=True), "compose") == BLOCK
    assert _status(run_selfcheck(platform="linux", config=_cfg(), runner=_runner(fail=fail)),
                   "compose") == WARN


def test_memory_and_disk_block_with_manual_steps(monkeypatch):
    """改 .wslconfig 要重启 WSL、清镜像是破坏性操作 → 不自动做，列手动步骤。"""
    _which_docker(monkeypatch)
    report = run_selfcheck(platform="linux", config=_cfg(),
                           env=_env(free_mem_mb=1024, disk_free_gb=1.0),
                           mem_mb=4096, disk_gb=2.0, runner=_runner())
    assert _check(report, "memory").manual and _status(report, "memory") == BLOCK
    assert _check(report, "disk").manual and _status(report, "disk") == BLOCK
    assert "wsl --shutdown" in _check(report, "memory").fix


def test_project_on_windows_mount_warns(monkeypatch):
    _which_docker(monkeypatch)
    report = run_selfcheck(platform="linux", config=_cfg(),
                           project_root=Path("/mnt/d/flink-deploy"), runner=_runner())
    assert _status(report, "path_io") == WARN


# ── 自动修复：镜像 ─────────────────────────────────────────────────────────

def test_missing_image_auto_pull_success(monkeypatch):
    _which_docker(monkeypatch)
    report = run_selfcheck(platform="linux", config=_cfg(),
                           images=("flink:1.20.5-scala_2.12",),
                           runner=_runner(images_ok=False))
    check = _check(report, "images")
    assert check.status == OK and check.fixed and "已自动拉取" in check.detail


def test_image_auto_pull_failure_blocks_and_lists_command(monkeypatch):
    _which_docker(monkeypatch)
    report = run_selfcheck(platform="linux", config=_cfg(),
                           images=("flink:1.20.5-scala_2.12",),
                           runner=_runner(images_ok=False, pull_ok=False))
    check = _check(report, "images")
    assert check.status == BLOCK and check.manual
    assert "docker pull flink:1.20.5-scala_2.12" in check.fix


def test_image_pull_retries_without_proxy(monkeypatch):
    """所有候选源都失败且检测到 shell 代理 → 带 NO_PROXY 再试一次。"""
    _which_docker(monkeypatch)
    _fake_desktop_installed(monkeypatch)          # v0.56.42：启动只用真实 exe
    seen: list[dict | None] = []

    def run(args, timeout=15, env=None, stream=False):
        if args[:3] == ["docker", "image", "inspect"]:
            return 1, "no such image"
        if args[:2] == ["docker", "pull"]:
            seen.append(env)
            return (1, "proxy error") if env is None else (0, "pulled")
        if args[:2] == ["docker", "info"]:
            return 0, "27.0.3"
        return 0, "ok"

    report = run_selfcheck(platform="linux", config=_cfg(), images=("redis:7.4-alpine",),
                           env=_env(proxy_env="http://127.0.0.1:7890"), runner=run,
                           mirrors=("docker.1panel.live",))
    assert _check(report, "images").fixed
    assert seen[-1] and seen[-1]["NO_PROXY"] == "*"      # 最后一次是 NO_PROXY 重试


def test_auto_pull_disabled_reports_warn(monkeypatch):
    _which_docker(monkeypatch)
    report = run_selfcheck(platform="linux", config=_cfg(), auto_pull=False,
                           images=("flink:1.20.5-scala_2.12",),
                           runner=_runner(images_ok=False))
    check = _check(report, "images")
    assert check.status == WARN and not check.fixed


# ── 加速源：候选引用 / 逐个换源 / 打回标签 ─────────────────────────────────

def test_registry_candidates_official_vs_namespaced():
    """官方镜像补 library/；带命名空间的保持不变；原始引用永远兜底在最后。"""
    assert registry_candidates("flink:1.20.5-scala_2.12", ["docker.1panel.live"]) == [
        "docker.1panel.live/library/flink:1.20.5-scala_2.12", "flink:1.20.5-scala_2.12"]
    assert registry_candidates("apache/kafka:3.9.0", ["https://docker.1panel.live/"]) == [
        "docker.1panel.live/apache/kafka:3.9.0", "apache/kafka:3.9.0"]
    assert registry_candidates("redis:7.4", ()) == ["redis:7.4"]


def test_pull_tries_mirrors_in_order_and_tags_back(monkeypatch):
    """实测教训：Docker 卡住时不会换源，所以自己按源逐个试，成功后打回原始标签。"""
    _which_docker(monkeypatch)
    _fake_desktop_installed(monkeypatch)          # v0.56.42：启动只用真实 exe
    calls: list[list[str]] = []

    def run(args, timeout=15, env=None, stream=False):
        calls.append(args)
        if args[:3] == ["docker", "image", "inspect"]:
            return 1, "no such image"
        if args[:2] == ["docker", "pull"]:
            ref = args[2]
            if ref.startswith("docker.m.daocloud.io"):     # 第一个源卡住/失败
                return 124, "timeout > 300s"
            return 0, "pulled"
        if args[:2] == ["docker", "info"]:
            return 0, "27.0.3"
        return 0, "ok"

    report = run_selfcheck(platform="linux", config=_cfg(),
                           images=("flink:1.20.5-scala_2.12",), runner=run,
                           mirrors=("docker.m.daocloud.io", "docker.1panel.live"))
    check = _check(report, "images")
    assert check.status == OK and check.fixed
    assert "docker.1panel.live" in check.detail
    pulls = [c[2] for c in calls if c[:2] == ["docker", "pull"]]
    assert pulls == ["docker.m.daocloud.io/library/flink:1.20.5-scala_2.12",
                     "docker.1panel.live/library/flink:1.20.5-scala_2.12"]
    assert ["docker", "tag", "docker.1panel.live/library/flink:1.20.5-scala_2.12",
            "flink:1.20.5-scala_2.12"] in calls


def test_pull_all_sources_fail_blocks_with_guidance(monkeypatch):
    _which_docker(monkeypatch)
    report = run_selfcheck(platform="linux", config=_cfg(),
                           images=("flink:1.20.5-scala_2.12",),
                           runner=_runner(images_ok=False, pull_ok=False),
                           mirrors=("docker.1panel.live",))
    check = _check(report, "images")
    assert check.status == BLOCK and check.manual
    assert "docker pull flink:1.20.5-scala_2.12" in check.fix


def test_progress_reports_long_operations(monkeypatch):
    _which_docker(monkeypatch)
    messages: list[str] = []
    run_selfcheck(platform="linux", config=_cfg(),
                  images=("flink:1.20.5-scala_2.12",),
                  runner=_runner(images_ok=False), mirrors=("docker.1panel.live",),
                  progress=messages.append)
    assert any("拉取" in m and "docker.1panel.live" in m for m in messages)


# ── 自动修复：端口 ─────────────────────────────────────────────────────────

def test_port_conflict_auto_remap_and_backup(monkeypatch, tmp_path):
    _which_docker(monkeypatch)
    result = generate_project(find_template("部署 flink"), {"ui_port": "8081"},
                              tmp_path / "flink")
    compose = result.root / "docker-compose.yml"
    report = run_selfcheck(platform="linux", config=_cfg(), project_root=result.root,
                           compose_path=compose, ports=(8081,), images=(),
                           env=_env(ports_in_use=[8081]), runner=_runner())
    check = _check(report, "ports")
    assert check.status == OK and check.fixed and "8081→8082" in check.detail
    assert "8082:8081" in compose.read_text(encoding="utf-8")
    assert (result.root / "docker-compose.yml.bak").is_file()
    assert read_meta(result.root)["ports"] == [8082]      # meta 同步


def test_port_conflict_without_compose_warns(monkeypatch):
    _which_docker(monkeypatch)
    report = run_selfcheck(platform="linux", config=_cfg(), env=_env(ports_in_use=[8081]),
                           ports=(8081,), runner=_runner())
    check = _check(report, "ports")
    assert check.status == WARN and not check.fixed


# ── 自动修复：docker 守护进程 ───────────────────────────────────────────────

def test_daemon_unreachable_auto_start_success(monkeypatch):
    _which_docker(monkeypatch)
    _fake_desktop_installed(monkeypatch)          # v0.56.42：启动只用真实 exe
    state = {"info": 0}

    def run(args, timeout=15, env=None, stream=False):
        if args[:2] == ["docker", "info"]:
            state["info"] += 1
            return (1, "Cannot connect") if state["info"] == 1 else (0, "27.0.3")
        if args[0].endswith(("powershell.exe", "cmd.exe")):
            return 0, ""
        if args[:3] == ["docker", "compose", "version"]:
            return 0, "2.30.0"
        return 0, "ok"

    report = run_selfcheck(platform="linux", config=_cfg(), runner=run,
                           daemon_wait_s=10, sleeper=_no_sleep)
    check = _check(report, "docker_daemon")
    assert check.status == OK and check.fixed and "已自动启动" in check.detail


def test_daemon_auto_start_failure_blocks_manual(monkeypatch):
    _which_docker(monkeypatch)

    def run(args, timeout=15, env=None, stream=False):
        if args[:2] == ["docker", "info"]:
            return 1, "Cannot connect"
        if args[0].endswith(("powershell.exe", "cmd.exe")):
            return 127, "not found"
        return 0, "ok"

    report = run_selfcheck(platform="linux", config=_cfg(), runner=run,
                           daemon_wait_s=0, sleeper=_no_sleep)
    check = _check(report, "docker_daemon")
    assert check.status == BLOCK and check.manual
    assert "Docker Desktop" in check.fix


def test_daemon_down_skips_image_check(monkeypatch):
    _which_docker(monkeypatch)
    report = run_selfcheck(platform="linux", config=_cfg(),
                           images=("flink:1.20.5-scala_2.12",), auto_start_docker=False,
                           runner=_runner(fail=("docker info",)))
    assert report.blocked
    assert all(c.key != "images" for c in report.checks)


# ── 自动修复：CRLF ─────────────────────────────────────────────────────────

def test_crlf_autofix_and_no_fix(monkeypatch, tmp_path):
    _which_docker(monkeypatch)
    script = tmp_path / "deploy.sh"
    script.write_bytes(b"#!/bin/sh\r\necho hi\r\n")
    report = run_selfcheck(platform="linux", config=_cfg(), project_root=tmp_path,
                           auto_fix=True, runner=_runner())
    check = _check(report, "files")
    assert check.fixed and check.status == OK
    assert b"\r\n" not in script.read_bytes()

    script.write_bytes(b"#!/bin/sh\r\necho hi\r\n")
    report = run_selfcheck(platform="linux", config=_cfg(), project_root=tmp_path,
                           auto_fix=False, runner=_runner())
    check = _check(report, "files")
    assert check.status == WARN and not check.fixed
    assert b"\r\n" in script.read_bytes()


# ── LLM：自动探测本地兜底 ───────────────────────────────────────────────────

def _no_env_key(monkeypatch):
    """清掉环境变量里的 DEPLOYFIX_API_KEY，保证"占位符"用例不被真实 shell 环境影响。"""
    monkeypatch.delenv("DEPLOYFIX_API_KEY", raising=False)


def test_llm_real_key_ok(monkeypatch):
    _which_docker(monkeypatch)
    assert _status(run_selfcheck(platform="linux", config=_cfg(), runner=_runner()),
                   "llm") == OK


def test_llm_accepts_key_from_env_var(monkeypatch):
    """实测：用户的 key 放在 ~/.bashrc 的 DEPLOYFIX_API_KEY，自检只读配置会误拦。"""
    _which_docker(monkeypatch)
    monkeypatch.setenv("DEPLOYFIX_API_KEY", "sk-" + "b" * 30)
    cfg = {"llm": {"providers": [
        {"name": "api", "api_key": "sk-...", "base_url": "https://api.deepseek.com/v1"},
    ]}}
    report = run_selfcheck(platform="linux", config=cfg, runner=_runner(), prober=_prober_down)
    check = _check(report, "llm")
    assert check.status == OK and "DEPLOYFIX_API_KEY" in check.detail


def test_llm_detects_running_ollama(monkeypatch):
    _which_docker(monkeypatch)
    _no_env_key(monkeypatch)
    report = run_selfcheck(platform="linux", config=_placeholder_cfg(), runner=_runner(),
                           prober=_prober_ok)
    check = _check(report, "llm")
    assert check.status == OK and "qwen2.5:14b" in check.detail


def test_llm_ollama_running_but_configured_model_missing_blocks(monkeypatch):
    """实测教训：只探到"服务在跑"不够——配置的模型没拉会 404，Agent 循环白退避几分钟。"""
    _which_docker(monkeypatch)
    _no_env_key(monkeypatch)

    def prober(_base_url, timeout=2.0):
        return 200, '{"object": "list", "data": [{"id": "llama3:8b"}]}'

    report = run_selfcheck(platform="linux", config=_placeholder_cfg(), runner=_runner(),
                           prober=prober)
    check = _check(report, "llm")
    assert check.status == BLOCK and check.manual
    assert "ollama pull qwen2.5:14b" in check.fix and "llama3:8b" in check.fix


def test_llm_ollama_without_model_blocks(monkeypatch):
    _which_docker(monkeypatch)
    _no_env_key(monkeypatch)
    report = run_selfcheck(platform="linux", config=_placeholder_cfg(), runner=_runner(),
                           prober=_prober_empty)
    check = _check(report, "llm")
    assert check.status == BLOCK and check.manual and "ollama pull" in check.fix


def test_llm_unavailable_blocks_with_two_options(monkeypatch):
    _which_docker(monkeypatch)
    _no_env_key(monkeypatch)
    report = run_selfcheck(platform="linux", config=_placeholder_cfg(), runner=_runner(),
                           prober=_prober_down)
    check = _check(report, "llm")
    assert check.status == BLOCK and check.manual
    assert "api_key" in check.fix and "Ollama" in check.fix


def test_no_provider_blocks(monkeypatch):
    _which_docker(monkeypatch)
    report = run_selfcheck(platform="linux", config={"llm": {"providers": []}},
                           runner=_runner())
    assert report.blocked and _check(report, "llm").manual


# ── 汇总 ───────────────────────────────────────────────────────────────────

def test_summary_reports_fixed_and_manual(monkeypatch, tmp_path):
    _which_docker(monkeypatch)
    _no_env_key(monkeypatch)
    (tmp_path / "deploy.sh").write_bytes(b"#!/bin/sh\r\necho hi\r\n")
    report = run_selfcheck(platform="linux", config=_placeholder_cfg(), runner=_runner(),
                           project_root=tmp_path, prober=_prober_down)
    summary = report.summary()
    assert "已自动修复" in summary and "需人工" in summary
    assert len(report.fixed) == 1 and len(report.manual) >= 1
    assert report.blocked


# ── compose 事实提取 ───────────────────────────────────────────────────────

def test_compose_facts_parses_ports_and_images(tmp_path):
    compose = tmp_path / "docker-compose.yml"
    compose.write_text(
        "services:\n"
        "  a:\n"
        "    image: nginx:1.27\n"
        "    ports:\n"
        "      - \"8080:80\"\n"
        "      - \"127.0.0.1:9090:90\"\n"
        "  b:\n"
        "    image: redis:7\n"
        "    ports:\n"
        "      - target: 6379\n"
        "        published: 6380\n",
        encoding="utf-8",
    )
    ports, images = compose_facts(compose)
    assert ports == [8080, 9090, 6380]
    assert images == ["nginx:1.27", "redis:7"]


def test_compose_facts_bad_input(tmp_path):
    assert compose_facts(None) == ([], [])
    assert compose_facts(tmp_path / "nope.yml") == ([], [])
    broken = tmp_path / "bad.yml"
    broken.write_text("services: [", encoding="utf-8")
    assert compose_facts(broken) == ([], [])
