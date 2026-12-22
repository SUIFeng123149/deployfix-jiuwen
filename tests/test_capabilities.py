"""capabilities v1 单测：三态世界（docker / 仅 podman / 什么都没有）+ schema + 缺项 + 摘要 + 防泄漏。

**不依赖真实 Docker / 网络**：容器后端探测全部走注入 runner（假世界），Ollama 探测被替换成
"不可用"；只有最后一条 `test_real_environment_smoke` 跑真实指纹（允许慢，但不联网）。
"""

from __future__ import annotations

import json
import re
import sqlite3
import sys
from types import SimpleNamespace

import pytest

from deployfix import capabilities
from deployfix.capabilities import build_capabilities, missing_capabilities, summarize

DOCKER_VERSION = "29.7.2"
COMPOSE_VERSION = "5.4.0"
PODMAN_VERSION = "5.1.2"
NERDCTL_VERSION = "nerdctl version 1.7.6"

FORM_KEYS = {"compose", "dockerfile", "local", "script", "systemd", "helm", "k8s"}
CONTAINER_KEYS = {"backend", "version", "compose", "daemon", "remote", "candidates"}
CANDIDATE_KEYS = {"backend", "present", "install", "note"}
HOST_KEYS = {"os", "distro", "arch", "is_wsl", "kernel", "shell", "python", "elevation"}
ENGINE_KEYS = {"version", "pid", "started_at", "home", "api"}
TOOLCHAIN_FIELDS = {"kind", "detail", "installable"}
MISSING_KEYS = {"key", "severity", "message", "actions"}

# 确定性工具链（避免用例去跑本机 `mvn -v`，也避免"这台机器装没装 mvn"影响结论）
OK_TOOLCHAINS = {
    "maven": {"kind": "host", "detail": "本机 mvn 3.9.9", "installable": False},
    "gradle": {"kind": "install", "detail": "将自动安装 gradle 8.10.2", "installable": True},
}


class FakeRunner:
    """假探测执行器：按 argv 回答；未登记的 argv 返回 127（命令不存在）。

    `installed`：命令存在且守护进程可用；`daemon_down`：命令存在但守护进程没起。
    """

    def __init__(self, installed=(), daemon_down=(), compose=True):
        """
        `compose`：
        - `True`  → `docker compose version --short` 可用（常规环境）
        - `False` → compose 插件不存在
        - `"no_short"` → **模拟真 Windows 实测**：不认 `--short`（`unknown flag: --short`），
          但不带 `--short` 的 `docker compose version` 是好的 → 应当被判为可用
        """
        self.installed = {str(x) for x in installed}
        self.daemon_down = {str(x) for x in daemon_down}
        self.compose = compose
        self.calls: list[list[str]] = []

    def __call__(self, argv, timeout=8):
        argv = [str(a) for a in argv]
        self.calls.append(argv)
        exe = argv[0]
        if exe in self.daemon_down:
            if exe == "nerdctl" and argv[1:] == ["--version"]:
                return 0, NERDCTL_VERSION          # 版本能问，只是守护进程没起
            return 1, f"Cannot connect to the {exe} daemon"
        if exe not in self.installed:
            return 127, "command not found"
        if argv[:2] == ["docker", "info"]:
            return 0, DOCKER_VERSION
        if argv[:2] == ["podman", "info"]:
            return 0, PODMAN_VERSION
        if argv[:2] == ["nerdctl", "info"]:
            return 0, "Client: nerdctl"
        if argv[:2] == ["nerdctl", "--version"]:
            return 0, NERDCTL_VERSION
        if argv == ["docker", "compose", "version", "--short"]:
            if self.compose == "no_short":         # 真 Windows：这个开关不被支持
                return 1, "unknown flag: --short"
            return (0, COMPOSE_VERSION) if self.compose else (1, "compose plugin not found")
        if argv == ["docker", "compose", "version"]:      # v0.25.0 的备用探针
            if self.compose == "no_short":
                return 0, f"Docker Compose version {COMPOSE_VERSION}"
            return (0, COMPOSE_VERSION) if self.compose else (1, "compose plugin not found")
        if argv == ["podman", "compose", "version"]:
            return ((0, f"podman-compose version {COMPOSE_VERSION}") if self.compose
                    else (1, "no compose"))
        if argv == ["podman", "compose", "version", "--short"]:
            # podman-compose 不认 `--short`（真实行为）→ 解析器会退到不带它的探针
            return 1, "unknown flag: --short"
        if argv == ["nerdctl", "compose", "--help"]:
            return (0, "Usage: nerdctl compose") if self.compose else (1, "unknown command")
        if argv[:3] == ["docker", "context", "show"]:
            return 0, "default"
        # v0.25.0：未登记的 compose 探针（解析器还会试 `docker-compose` standalone 等）
        # 一律当"没有这个命令" —— 空白兜底会让"compose 不可用"的用例变成"可用"。
        if "compose" in argv:
            return 127, f"command not found: {exe}"
        return 0, ""


def fake_env(**over) -> SimpleNamespace:
    """同形假指纹：字段显式给全（None = 探过且没有），用例结论与真实机器状态无关。"""
    base = {
        "system": "Linux",
        "distro": "Ubuntu 22.04",
        "machine": "x86_64",
        "platform": "Linux-6.18.33.2-microsoft-standard-WSL2-x86_64-with-glibc2.35",
        "kernel": "6.18.33.2-microsoft-standard-WSL2",
        "docker_version": None,
        "compose_version": None,
        "kubectl_version": None,
        "helm_version": None,
        "runtimes": {"python": "Python 3.10.12"},
        "runtime_exec": {},
        "tools": {},
        "env_kind": "bare",
        "disk_free_gb": 42.0,
        "proxy_env": "",
        "ports_in_use": [],
        "free_mem_mb": 4096,
        "cpu_count": 4,
        "systemd": False,
        "launchd": False,
        "windows_scm": False,
    }
    base.update(over)
    return SimpleNamespace(**base)


def cfg(**over) -> dict:
    """确定性配置：有真实 api_key、KB 指向不存在目录（只读 0 条，不会建库）。"""
    base = {
        "llm": {"providers": [{"name": "api", "model": "deepseek-chat",
                               "api_key": "sk-" + "k" * 32}]},
        "embedding": {"mode": "local"},
        "kb": {"path": "/nonexistent-deployfix-kb"},
    }
    base.update(over)
    return base


def build(runner, config=None, env=None, toolchains=None) -> dict:
    return build_capabilities(
        cfg() if config is None else config,
        env=fake_env() if env is None else env,
        runner=runner,
        toolchains=OK_TOOLCHAINS if toolchains is None else toolchains,
    )


@pytest.fixture(autouse=True)
def _no_network_and_no_ambient_env(monkeypatch):
    """默认世界：Ollama 不在跑、无 key 环境变量、无远程 Docker 指向。"""
    monkeypatch.setattr(capabilities, "_probe_ollama", lambda *a, **k: False)
    monkeypatch.delenv("DOCKER_HOST", raising=False)
    monkeypatch.delenv("DOCKER_CONTEXT", raising=False)
    monkeypatch.delenv("DEPLOYFIX_API_KEY", raising=False)


def _candidate(caps: dict, backend: str) -> dict:
    return next(c for c in caps["container"]["candidates"] if c["backend"] == backend)


def _missing(caps: dict, key: str) -> dict:
    return next(i for i in caps["capabilities_missing"] if i["key"] == key)


# ── ① 三种世界 ─────────────────────────────────────────────────────────────
def test_world_docker_available():
    caps = build(FakeRunner(installed=["docker"]))
    container = caps["container"]
    assert container["backend"] == "docker"
    assert container["daemon"] is True
    assert container["version"] == DOCKER_VERSION
    assert container["compose"] == COMPOSE_VERSION
    assert container["remote"] is False
    assert caps["forms"]["compose"] is True
    assert caps["forms"]["dockerfile"] is True
    # 其余后端进 candidates：present=false + 安装配方 + note（§2.4）
    podman = _candidate(caps, "podman")
    assert podman["present"] is False
    assert podman["install"]["windows"] == "winget install RedHat.Podman-Desktop"
    assert podman["install"]["macos"] == "brew install podman"
    assert "免费" in podman["note"]
    assert not any(i["key"] == "container" for i in caps["capabilities_missing"])


def test_world_podman_only():
    caps = build(FakeRunner(installed=["podman"]))
    container = caps["container"]
    assert container["backend"] == "podman"
    assert container["daemon"] is True
    assert container["version"] == PODMAN_VERSION
    assert container["compose"] == COMPOSE_VERSION          # podman compose 兼容层可用
    assert caps["forms"]["compose"] is True
    assert caps["forms"]["dockerfile"] is True
    docker = _candidate(caps, "docker")
    assert docker["present"] is False
    assert "Docker" in docker["note"]


def test_world_no_backend_at_all():
    caps = build(FakeRunner())
    container = caps["container"]
    assert container["backend"] == "none"
    assert container["daemon"] is False
    assert container["version"] == ""
    assert container["compose"] == ""
    assert caps["forms"]["compose"] is False
    assert caps["forms"]["dockerfile"] is False
    # script/local 与容器无关：平台判定（Linux/WSL 恒 true）
    assert caps["forms"]["local"] is True
    assert caps["forms"]["script"] is True
    item = _missing(caps, "container")
    assert item["severity"] == "warn"
    assert item["actions"] == ["install:podman", "use:remote-docker", "continue:local-only"]
    assert "未检测到容器后端" in item["message"]


def test_docker_installed_but_daemon_down():
    caps = build(FakeRunner(daemon_down=["docker"]))
    assert caps["container"]["backend"] == "none"      # 守护进程不可达 = 不可用
    assert caps["container"]["daemon"] is False
    assert caps["forms"]["compose"] is False
    docker = _candidate(caps, "docker")
    assert docker["present"] is True                    # 装了（CLI 在）
    assert "守护进程" in docker["note"]
    assert _missing(caps, "container")["actions"][0] == "start:docker"


def test_backend_available_but_compose_missing():
    caps = build(FakeRunner(installed=["docker"], compose=False))
    assert caps["container"]["backend"] == "docker"
    assert caps["container"]["compose"] == ""
    assert caps["forms"]["compose"] is False
    assert caps["forms"]["dockerfile"] is True          # 没 compose 也还能 build
    assert _missing(caps, "compose")["severity"] == "warn"


def test_compose_probe_falls_back_when_short_flag_unsupported():
    """**真 Windows 实测（v0.25.0）**：`docker compose version --short` 返回
    `unknown flag: --short`（退出码非零）。只用一个探针会把「compose 可用」误判成不可用
    → UI 藏起容器化部署、自检给假告警。所以必须退化到不带 `--short` 的探针。"""
    runner = FakeRunner(installed=["docker"], compose="no_short")
    caps = build(runner)
    assert caps["forms"]["compose"] is True, "compose 被误判成不可用（Windows 上就是这个症状）"
    assert caps["container"]["compose"], "版本串应当从备用探针解析出来"
    assert ["docker", "compose", "version"] in runner.calls
    assert ["docker", "compose", "version", "--short"] in runner.calls
    assert not [i for i in caps["capabilities_missing"] if i["key"] == "compose"], \
        "不该报 compose 缺口"


def test_remote_docker_via_env(monkeypatch):
    monkeypatch.setenv("DOCKER_HOST", "ssh://user@host")
    caps = build(FakeRunner(installed=["docker"]))
    assert caps["container"]["backend"] == "docker"
    assert caps["container"]["remote"] is True
    assert _candidate(caps, "remote")["present"] is True


def test_probe_argv_comes_from_backend_table():
    runner = FakeRunner(installed=["docker"])
    build(runner)
    assert ["docker", "info", "--format", "{{.ServerVersion}}"] in runner.calls
    assert ["docker", "compose", "version", "--short"] in runner.calls


def test_backend_table_is_single_source_of_truth():
    table = capabilities.load_backends()
    assert set(table) == {"docker", "podman", "nerdctl", "remote"}
    for key in ("docker", "podman", "nerdctl"):
        spec = table[key]
        for field in ("title", "probe", "compose_probe", "compose_cmd", "compose_style",
                      "recommended", "licensing", "install", "note"):
            assert spec.get(field), f"{key}.{field} 不能为空"
        assert set(spec["recommended"]) == {"windows", "macos", "linux"}
        assert spec["compose_style"] in ("v2", "v1", "podman", "nerdctl")
        assert set(spec["install"]) == {"windows", "macos", "linux"}
    assert table["podman"]["recommended"] == {"windows": True, "macos": True, "linux": True}
    assert table["podman"]["licensing"] == "免费（Apache-2.0）"
    assert table["remote"]["detect"] == ["env:DOCKER_HOST", "env:DOCKER_CONTEXT"]


# ── ② schema（§2.4 冻结契约） ──────────────────────────────────────────────
def test_schema_frozen_keys_and_types():
    caps = build(FakeRunner(installed=["docker"]))

    assert caps["protocol"] == 1
    # frozen 键必须都在；v0.14.1 增加了缓存说明字段、v0.45.0 增加了 container_env
    # （都是兼容扩展：老客户端忽略未知键即可，见 client-roadmap §2.4.1）
    assert {"protocol", "engine", "host", "container", "forms", "services",
            "toolchains", "llm", "kb", "capabilities_missing"} <= set(caps)
    assert set(caps) <= {"protocol", "engine", "host", "container", "container_env", "forms",
                         "services", "toolchains", "llm", "kb", "capabilities_missing",
                         "generated_at", "cache_ttl_s", "from_cache"}
    assert re.fullmatch(r"\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}Z", caps["generated_at"])
    assert caps["from_cache"] is False and caps["cache_ttl_s"] > 0

    engine = caps["engine"]
    assert set(engine) == ENGINE_KEYS
    assert engine["api"] == "v1" and isinstance(engine["pid"], int)
    assert re.fullmatch(r"\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}Z", engine["started_at"])

    host = caps["host"]
    assert set(host) == HOST_KEYS
    assert host["os"] in ("linux", "darwin", "windows")
    assert host["elevation"] in ("denied", "available", "unknown")
    assert isinstance(host["is_wsl"], bool)
    assert host["python"].startswith("3.")

    container = caps["container"]
    assert set(container) == CONTAINER_KEYS
    assert container["backend"] in ("docker", "podman", "nerdctl", "none")
    assert isinstance(container["version"], str) and isinstance(container["compose"], str)
    assert isinstance(container["daemon"], bool) and isinstance(container["remote"], bool)
    assert container["candidates"], "candidates 至少要有其余后端"
    for candidate in container["candidates"]:
        assert set(candidate) == CANDIDATE_KEYS
        assert isinstance(candidate["present"], bool)
        assert isinstance(candidate["install"], dict)
        assert isinstance(candidate["note"], str) and candidate["note"]

    assert set(caps["forms"]) == FORM_KEYS
    assert all(isinstance(v, bool) for v in caps["forms"].values())
    assert set(caps["services"]) == {"systemd", "launchd", "windows_scm"}
    assert all(isinstance(v, bool) for v in caps["services"].values())

    assert set(caps["toolchains"]) >= {"maven", "gradle"}
    for row in caps["toolchains"].values():
        assert set(row) == TOOLCHAIN_FIELDS
        assert row["kind"] in ("install", "host", "user", "container", "wrapper", "none")
        assert isinstance(row["installable"], bool)

    llm = caps["llm"]
    assert set(llm) == {"providers", "local_ollama", "key_env"}
    assert isinstance(llm["local_ollama"], bool) and isinstance(llm["key_env"], bool)
    for provider in llm["providers"]:
        assert set(provider) == {"name", "model", "configured"}
        assert isinstance(provider["configured"], bool)

    kb = caps["kb"]
    # v0.13.1：向量检索成为可选能力——frozen 键不变，另有说明性扩展字段
    # （vector_requested / vector_deps / vector_error），见 client-roadmap §2.4.1
    assert {"mode", "vector", "cases"} <= set(kb)
    assert set(kb) <= {"mode", "vector", "cases", "vector_requested", "vector_deps",
                       "vector_index_present", "vector_error"}
    assert kb["mode"] in ("bm25", "vector")
    assert isinstance(kb["vector"], bool) and isinstance(kb["cases"], int)
    assert (kb["mode"] == "vector") == kb["vector"]

    for item in caps["capabilities_missing"]:
        # v0.56.55：`steps` 是**兼容扩展**键（容器环境缺口会带上"怎么办"的步骤，而它取决于
        # **这台机器此刻 Docker 守护进程在不在跑**）—— 与上面 kb 那段同一个口径：
        # 必需键必须都在，允许的扩展键明确列出来；别把机器状态当成 schema 契约
        # （本轮全量就因为这个红过一次：金标生成时容器环境是"就绪"，跑的时候守护进程停了）。
        assert MISSING_KEYS.issubset(item)
        assert set(item) <= MISSING_KEYS | {"steps"}
        assert item["severity"] in ("block", "warn", "info")
        assert isinstance(item["message"], str) and item["message"]
        assert isinstance(item["actions"], list) and item["actions"]


def test_schema_types_hold_without_any_backend():
    """空世界也必须是合法 schema（UI 不允许"字段缺失"分支）。"""
    caps = build(FakeRunner())
    assert set(caps["container"]) == CONTAINER_KEYS
    assert set(caps["forms"]) == FORM_KEYS
    assert caps["protocol"] == 1
    assert json.dumps(caps, ensure_ascii=False)          # 可 JSON 序列化（HTTP 面直接返回）


# ── ③ 缺项派生 ────────────────────────────────────────────────────────────
def test_missing_without_container_has_three_actions():
    caps = build(FakeRunner())
    item = _missing(caps, "container")
    assert len(item["actions"]) == 3
    assert item["actions"][1] == "use:remote-docker"
    assert item["actions"][2] == "continue:local-only"
    assert item["actions"][0].startswith("install:")


def test_missing_llm_key_is_block():
    config = cfg(llm={"providers": [{"name": "api", "model": "deepseek-chat",
                                     "api_key": "sk-..."}]})
    caps = build(FakeRunner(installed=["docker"]), config=config)
    assert caps["llm"]["providers"][0]["configured"] is False
    item = _missing(caps, "llm")
    assert item["severity"] == "block"
    assert "config:llm.api_key" in item["actions"]
    # block 排在最前（UI 先看阻断项）
    assert caps["capabilities_missing"][0]["severity"] == "block"
    assert not any(i["key"] == "llm_key" for i in caps["capabilities_missing"])


def test_missing_with_no_providers_at_all_is_block():
    caps = build(FakeRunner(installed=["docker"]), config=cfg(llm={"providers": []}))
    assert _missing(caps, "llm")["severity"] == "block"


def test_ollama_provider_counts_as_configured():
    config = cfg(llm={"providers": [{"name": "ollama", "model": "qwen2.5:14b",
                                     "base_url": "http://localhost:11434/v1"}]})
    caps = build(FakeRunner(installed=["docker"]), config=config)
    assert caps["llm"]["providers"][0]["configured"] is True
    assert not any(i["key"] == "llm" for i in caps["capabilities_missing"])
    # 只有 Ollama 兜底、没有 key → 不是缺口，只是提示（不进 capabilities_missing）
    assert not any(i["key"] == "llm_key" for i in caps["capabilities_missing"])
    notes = capabilities.advisory_notes(caps)
    assert any(n["key"] == "llm_key" and n["severity"] == "info" for n in notes)
    assert "llm_key" in summarize(caps)


def test_env_key_makes_provider_configured(monkeypatch):
    monkeypatch.setenv("DEPLOYFIX_API_KEY", "sk-" + "e" * 32)
    config = cfg(llm={"providers": [{"name": "api", "model": "deepseek-chat",
                                     "api_key": "sk-..."}]})
    caps = build(FakeRunner(installed=["docker"]), config=config)
    assert caps["llm"]["key_env"] is True
    assert caps["llm"]["providers"][0]["configured"] is True
    assert not any(i["key"] == "llm" for i in caps["capabilities_missing"])


def test_missing_k8s_is_info_when_absent_and_not_a_gap_when_present():
    absent = build(FakeRunner(installed=["docker"]))
    assert absent["forms"]["k8s"] is False and absent["forms"]["helm"] is False
    item = _missing(absent, "k8s")
    assert item["severity"] == "info"
    assert "install:kubectl" in item["actions"]

    present = build(FakeRunner(installed=["docker"]),
                    env=fake_env(kubectl_version="Client Version: v1.36.1",
                                 helm_version="v3.14.0"))
    assert present["forms"]["k8s"] is True and present["forms"]["helm"] is True
    # "已就绪"不是缺口 → 不进 capabilities_missing，只作提示
    assert not any(i["key"] == "k8s" for i in present["capabilities_missing"])
    note = next(n for n in capabilities.advisory_notes(present) if n["key"] == "k8s")
    assert note["severity"] == "info"
    assert "kubectl、helm" in note["message"]            # 不能出现空的"已就绪： —— "
    assert "集群" in note["message"]                      # 连通性属运行时问题要有交代
    assert "已就绪" in summarize(present)


def test_missing_only_contains_actionable_gaps():
    """缺项列表只放可行动的缺口（block/warn + k8s 可装信息），"已就绪/纯提示"不进。"""
    caps = build(FakeRunner(installed=["docker"]),
                 env=fake_env(kubectl_version="Client Version: v1.36.1"))
    for item in caps["capabilities_missing"]:
        assert item["severity"] in ("block", "warn", "info")
        assert item["message"].strip()
        assert item["actions"], "缺项必须给出动作"
        assert "已就绪" not in item["message"]
    assert not any(i["key"] == "elevation" for i in caps["capabilities_missing"])
    assert any(n["key"] == "elevation" for n in capabilities.advisory_notes(caps))


def test_missing_toolchain_install_is_warn():
    caps = build(FakeRunner(installed=["docker"]), toolchains={
        "maven": {"kind": "install", "detail": "将自动安装 maven 3.9.9", "installable": True},
        "gradle": {"kind": "host", "detail": "本机 gradle 8.10.2", "installable": False},
    })
    item = _missing(caps, "toolchain:maven")
    assert item["severity"] == "warn"
    assert "install:maven" in item["actions"]
    assert not any(i["key"] == "toolchain:gradle" for i in caps["capabilities_missing"])


def test_missing_is_pure_idempotent_function():
    """web/app.py 会再调一次 missing_capabilities(caps)：纯函数 + 幂等。"""
    caps = build(FakeRunner())
    assert missing_capabilities(caps) == caps["capabilities_missing"]
    assert missing_capabilities({}) == [] or isinstance(missing_capabilities({}), list)


def test_missing_sorted_block_first():
    config = cfg(llm={"providers": []})
    caps = build(FakeRunner(), config=config)
    severities = [i["severity"] for i in caps["capabilities_missing"]]
    assert severities == sorted(severities, key=lambda s: {"block": 0, "warn": 1, "info": 2}[s])
    assert severities[0] == "block"


# ── ④ 形态 / 平台 / 服务管理器 ─────────────────────────────────────────────
def test_local_form_false_when_no_toolchain_usable():
    caps = build(FakeRunner(installed=["docker"]), toolchains={
        "maven": {"kind": "none", "detail": "本机无 mvn 且无兜底", "installable": False},
        "gradle": {"kind": "none", "detail": "本机无 gradle 且无兜底", "installable": False},
    })
    assert caps["forms"]["local"] is False
    assert caps["forms"]["script"] is True               # script 不看工具链
    assert _missing(caps, "toolchain:maven")["severity"] == "warn"


def test_script_local_on_linux_and_native_windows():
    linux = build(FakeRunner(installed=["docker"]), env=fake_env(env_kind="bare"))
    assert linux["forms"]["local"] is True and linux["forms"]["script"] is True

    windows = build(FakeRunner(installed=["docker"]),
                    env=fake_env(system="Windows", env_kind="bare", distro="",
                                 systemd=False, windows_scm=True))
    assert windows["host"]["os"] == "windows"
    assert windows["forms"]["local"] is False
    assert windows["forms"]["script"] is False
    assert windows["forms"]["compose"] is True           # 原生 Windows 也能走容器形态
    assert windows["services"]["windows_scm"] is True
    # v0.45.0：过去这里断言的是"原生 Windows 上 local/script 不可用"的 platform 缺口 ——
    # 那条文案已过时（v0.25.0 起原生 Windows 支持 local/script，见 test_windows_deployable）。
    # 现在缺口只报"本机能不能跑 Linux 容器"，键名 `container_env`，且**就绪时不该出现**。
    assert not any(item["key"] == "platform" for item in windows["capabilities_missing"]), \
        "过时的 platform 缺口文案不该再出现"
    env = windows["container_env"]
    assert env["state"] in ("ready", "daemon_down", "windows_containers", "cli_missing",
                            "desktop_missing", "wsl_missing", "unknown")
    assert isinstance(env["headline"], str) and env["headline"]
    if not env["ready"] and env["state"] != "unknown":
        missing = _missing(windows, "container_env")
        assert missing["severity"] == "warn" and missing["steps"], "未就绪时要给可执行步骤"


def test_systemd_form_follows_services():
    on = build(FakeRunner(installed=["docker"]), env=fake_env(systemd=True))
    assert on["services"]["systemd"] is True and on["forms"]["systemd"] is True
    off = build(FakeRunner(installed=["docker"]), env=fake_env(systemd=False))
    assert off["services"]["systemd"] is False and off["forms"]["systemd"] is False


def test_host_mapping_and_wsl_fallback(monkeypatch):
    monkeypatch.setenv("SHELL", "/bin/zsh")
    caps = build(FakeRunner(installed=["docker"]),
                 env=fake_env(env_kind="wsl", machine="aarch64"))
    assert caps["host"]["shell"] == "zsh"
    assert caps["host"]["is_wsl"] is True
    assert caps["host"]["arch"] == "aarch64"
    assert caps["host"]["distro"] == "Ubuntu 22.04"
    assert caps["host"]["elevation"] == "denied"
    # 提权被禁是"提示"（不是缺口）
    assert not any(i["key"] == "elevation" for i in caps["capabilities_missing"])
    note = next(n for n in capabilities.advisory_notes(caps) if n["key"] == "elevation")
    assert note["severity"] == "info" and "sudo" in note["message"]

    # 指纹没给 env_kind（远程上报/假 env）→ 环境变量兜底
    monkeypatch.setenv("WSL_DISTRO_NAME", "Ubuntu-22.04")
    fallback = build(FakeRunner(installed=["docker"]), env=fake_env(env_kind=""))
    assert fallback["host"]["is_wsl"] is True


def test_elevation_available_when_explicitly_allowed():
    caps = build(FakeRunner(installed=["docker"]), config=cfg(sandbox={"allow_elevation": True}))
    assert caps["host"]["elevation"] == "available"
    assert not any(n["key"] == "elevation" for n in capabilities.advisory_notes(caps))


def test_broken_runner_degrades_to_none():
    class Boom:
        def __call__(self, argv, timeout=8):
            raise RuntimeError("探测实现炸了")

    caps = build(Boom())
    assert caps["container"]["backend"] == "none"
    assert caps["forms"]["compose"] is False


# ── ⑤′ 能力表 TTL 缓存（v0.14.1：客户端 UI 会频繁拉取，探测含 subprocess） ──
@pytest.fixture
def cheap_probes(monkeypatch):
    """缓存测试要走"非注入"的真实路径，但没必要真去跑 5 秒探测：只换探测实现。"""
    import deployfix.capabilities as caps_mod
    from deployfix.env.fingerprint import EnvFingerprint

    monkeypatch.setattr(caps_mod, "collect_env", lambda: EnvFingerprint())
    monkeypatch.setattr(caps_mod, "_run", lambda argv, timeout=8: (127, ""))
    monkeypatch.setattr(caps_mod, "_probe_ollama", lambda *_a, **_kw: False)
    monkeypatch.setattr(caps_mod, "_toolchain_rows", lambda _cfg, _inj: {})


def test_caps_cache_hits_and_refresh(cheap_probes, monkeypatch):
    """真实环境路径第二次调用命中缓存（不再重复探测）；use_cache=False 强制重探。"""
    import deployfix.capabilities as caps_mod

    calls: list[int] = []
    real_collect = caps_mod.collect_env

    def counting_env():
        calls.append(1)
        return real_collect()

    monkeypatch.setattr(caps_mod, "collect_env", counting_env)
    caps_mod.invalidate_cache()
    first = caps_mod.build_capabilities({"kb": {"path": "/tmp/df-cache-a"}})
    second = caps_mod.build_capabilities({"kb": {"path": "/tmp/df-cache-a"}})
    assert len(calls) == 1, "第二次应命中缓存，不该再探测"
    assert first["generated_at"] and second["from_cache"] is True
    third = caps_mod.build_capabilities({"kb": {"path": "/tmp/df-cache-a"}}, use_cache=False)
    assert len(calls) == 2 and third["from_cache"] is False


def test_caps_cache_is_skipped_when_injecting(cheap_probes):
    """注入 runner/env（测试与自检常用）时必须现算：否则会读到真环境或别的测试的缓存。"""
    import deployfix.capabilities as caps_mod

    caps_mod.invalidate_cache()
    runner_a = lambda argv, timeout=8: (0, "29.7.2")            # noqa: E731
    runner_b = lambda argv, timeout=8: (127, "")                # noqa: E731
    first = caps_mod.build_capabilities({}, runner=runner_a)
    second = caps_mod.build_capabilities({}, runner=runner_b)
    assert first["container"]["backend"] == "docker"
    assert second["container"]["backend"] == "none"


def test_caps_cache_isolated_by_config(cheap_probes, monkeypatch):
    import deployfix.capabilities as caps_mod

    monkeypatch.setattr(caps_mod, "_vector_deps_available", lambda: False)
    caps_mod.invalidate_cache()
    plain = caps_mod.build_capabilities({"kb": {"path": "/tmp/df-cache-b", "vector": False}})
    want_vector = caps_mod.build_capabilities({"kb": {"path": "/tmp/df-cache-b", "vector": True}})
    assert plain["kb"]["vector_requested"] is False
    assert want_vector["kb"]["vector_requested"] is True      # 配置不同 → 不同缓存键


# ── ⑤ 知识库（只读） ──────────────────────────────────────────────────────
def test_kb_missing_store_is_zero_and_never_created(tmp_path):
    missing = tmp_path / "no-kb"
    caps = build(FakeRunner(installed=["docker"]), config=cfg(kb={"path": str(missing)}))
    # v0.13.1：默认纯 BM25（向量是可选能力）；`vector_requested/vector_deps` 是新增的
    # 说明性字段（frozen 键 mode/vector/cases 仍在，见 client-roadmap §2.4）
    assert {k: caps["kb"][k] for k in ("mode", "vector", "cases")} == {
        "mode": "bm25", "vector": False, "cases": 0}
    assert caps["kb"]["vector_requested"] is False
    assert not missing.exists(), "能力上报不得建库/建目录（只读）"


def test_kb_counts_cases_and_vector_mode(tmp_path):
    """三件事齐了才算 vector：`[kb].vector=true` + 可选依赖已装 + 向量库目录存在。"""
    kb_dir = tmp_path / "kb"
    kb_dir.mkdir()
    conn = sqlite3.connect(kb_dir / "kb.db")
    conn.execute("CREATE TABLE cases (id TEXT PRIMARY KEY)")
    conn.executemany("INSERT INTO cases (id) VALUES (?)", [("c1",), ("c2",), ("c3",)])
    conn.commit()
    conn.close()
    (kb_dir / "chroma").mkdir()
    caps = build(FakeRunner(installed=["docker"]),
                 config=cfg(kb={"path": str(kb_dir), "vector": True}))
    assert caps["kb"]["cases"] == 3
    assert caps["kb"]["mode"] == "vector" and caps["kb"]["vector"] is True

    # 未显式开启时即便有向量库目录，也走默认 bm25（可选能力必须显式打开）
    caps_off = build(FakeRunner(installed=["docker"]), config=cfg(kb={"path": str(kb_dir)}))
    assert caps_off["kb"]["mode"] == "bm25"


# ── ⑥ 摘要（`deployfix setup`） ───────────────────────────────────────────
def test_summarize_contains_key_lines():
    caps = build(FakeRunner(installed=["docker"]),
                 env=fake_env(kubectl_version="Client Version: v1.36.1"))
    text = summarize(caps)
    assert "容器后端：docker 29.7.2" in text
    assert "compose 5.4.0" in text
    assert "部署形态：" in text and "compose ✔" in text and "systemd ✖" in text
    assert "工具链：" in text and "maven host" in text
    assert "LLM：" in text and "api/deepseek-chat" in text
    assert "知识库：" in text
    assert "缺项（" in text and "提示（" in text
    # 非阻断提示（kubectl 已就绪 / 提权被禁）落在"提示"段，不在"缺项"里
    assert "已就绪" in text and "提权被策略禁止" in text
    gaps_section = text.split("提示（")[0]
    assert "k8s — " not in gaps_section          # 已就绪不当缺口
    assert "install:kubectl" not in gaps_section


def test_summarize_lists_actions_when_container_missing():
    text = summarize(build(FakeRunner()))
    assert "容器后端：未检测到" in text
    assert "install:podman" in text and "use:remote-docker" in text
    assert "compose ✖" in text


def test_summarize_lines_fit_narrow_panel():
    """每行 ≤ 100 字符：客户端壳窄面板硬折行会把能力表读成乱码（长 detail 必须截断）。"""
    long_detail = ("将自动安装 maven 3.9.9 到 /home/somebody/.deployfix/tools/maven-3.9.9"
                   "（免 root，约 9MB；下载后校验 sha512，仅注入本次命令 PATH，"
                   "不动 /usr、不写 ~/.bashrc）")
    caps = build(FakeRunner(), toolchains={
        "maven": {"kind": "install", "detail": long_detail, "installable": True},
        "gradle": {"kind": "none", "detail": "本机无 gradle，且自动安装与容器兜底都不可用",
                   "installable": False},
    }, env=fake_env(kernel="6.18.33.2-microsoft-standard-WSL2",
                    kubectl_version="Client Version: v1.36.1"))
    text = summarize(caps)
    lines = text.splitlines()
    assert lines
    for line in lines:
        assert len(line) <= capabilities._SUMMARY_WIDTH, line
    assert "…" in text                                  # 超长行确实走了截断
    assert "内核 6.18" in text                           # 内核在摘要里短化，完整值看 JSON
    assert caps["host"]["kernel"] == "6.18.33.2-microsoft-standard-WSL2"


# ── ⑦ 防泄漏回归（能力表里绝不出现任何 key） ───────────────────────────────
def test_capabilities_never_leak_api_keys(monkeypatch):
    config_secret = "sk-config-SECRET-abcdefghijklmnop"
    env_secret = "sk-env-SECRET-zyxwvutsrqponmlk"
    monkeypatch.setenv("DEPLOYFIX_API_KEY", env_secret)
    config = cfg(llm={"providers": [{"name": "api", "model": "deepseek-chat",
                                     "api_key": config_secret}]})
    caps = build(FakeRunner(installed=["docker"]), config=config)

    assert caps["llm"]["key_env"] is True
    assert caps["llm"]["providers"][0]["configured"] is True
    blob = json.dumps(caps, ensure_ascii=False)
    assert config_secret not in blob
    assert env_secret not in blob
    assert "api_key" not in blob                     # §2.4 无该字段，连键名都不该出现
    assert config_secret not in summarize(caps)
    assert env_secret not in summarize(caps)
    assert list(caps["llm"]["providers"][0]) == ["name", "model", "configured"]


# ── ⑧ 真实环境冒烟（允许慢，但绝不联网） ─────────────────────────────────
@pytest.mark.skipif(sys.platform != "linux", reason="冒烟断言 Linux/WSL 宿主（施工环境）")
@pytest.mark.slow
def test_real_environment_smoke():
    caps = build_capabilities({})
    assert caps["protocol"] == 1
    assert caps["host"]["os"] == "linux"
    assert caps["host"]["is_wsl"] is True             # 施工环境是 WSL2
    assert caps["host"]["python"].startswith("3.")
    assert set(caps["forms"]) == FORM_KEYS
    assert caps["container"]["backend"] in ("docker", "podman", "nerdctl", "none")
    assert set(caps["toolchains"]) >= {"maven", "gradle"}
    assert isinstance(caps["kb"]["cases"], int)
    for item in caps["capabilities_missing"]:
        assert item["severity"] in ("block", "warn", "info")
    assert summarize(caps).startswith("能力矩阵（protocol 1")
    assert json.dumps(caps, ensure_ascii=False)
