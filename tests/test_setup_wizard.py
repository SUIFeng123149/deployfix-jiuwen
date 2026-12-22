"""开箱向导（v0.14.0）单测：LLM 步骤 / 容器后端引导 / 非交互只读纪律 / 配置写入。

为什么这些测试重要：向导会**改动用户环境**（写 config.toml、可能执行安装命令），
所以纪律必须被测试钉住 —— 非交互模式绝不写不改不装；需要提权的命令绝不代跑。
"""

from __future__ import annotations

from pathlib import Path

import pytest

import deployfix.config as cfg_mod
from deployfix.setup_wizard import (
    container_step,
    llm_step,
    os_key,
    provisioning_plan,
    run_setup,
    start_plan,
)

# ── 测试用 caps（形状与 §2.4 一致，不需要真实探测） ─────────────────────────

def caps_container(backend: str = "none", *, daemon: bool = False, version: str = "",
                   compose: str = "", candidates: list[dict] | None = None,
                   os_name: str = "linux") -> dict:
    return {
        "host": {"os": os_name},
        "container": {"backend": backend, "daemon": daemon, "version": version,
                      "compose": compose, "remote": False,
                      "candidates": candidates if candidates is not None else []},
        "llm": {"providers": [], "local_ollama": False, "key_env": False},
    }


CANDIDATES = [
    {"backend": "podman", "present": False,
     "install": {"windows": "winget install RedHat.Podman-Desktop",
                 "macos": "brew install podman",
                 "linux": "sudo apt install podman"},
     "note": "免费"},
    {"backend": "docker", "present": False,
     "install": {"windows": "winget install Docker.DockerDesktop",
                 "macos": "brew install --cask docker",
                 "linux": "sudo apt install docker.io && sudo usermod -aG docker $USER"},
     "note": "企业需订阅"},
]


def _which_all(name: str) -> str:
    return f"/usr/bin/{name}"


# ── 安装计划（平台 × 提权判定） ────────────────────────────────────────────

def test_os_key_normalizes():
    assert os_key("darwin") == "macos"
    assert os_key("win32") == "windows"
    assert os_key("linux") == "linux"
    assert os_key(None) == "linux"


@pytest.mark.parametrize("system,backend,expect_cmd,expect_elevation", [
    ("linux", "docker", "sudo apt install docker.io", True),
    ("linux", "podman", "sudo apt install podman", True),
    ("darwin", "podman", "brew install podman", False),
    ("darwin", "docker", "brew install --cask docker", True),      # cask 需要管理员
    ("windows", "podman", "winget install RedHat.Podman-Desktop", False),
    ("windows", "docker", "winget install Docker.DockerDesktop", True),  # UAC
])
def test_provisioning_plan_per_platform(caps_fixture, system, backend, expect_cmd,
                                        expect_elevation):
    caps = caps_fixture(os_name=system)
    plan = provisioning_plan(backend, caps, system=system, which=_which_all)
    assert plan is not None
    assert plan.command.startswith(expect_cmd)
    assert plan.needs_elevation is expect_elevation


def test_provisioning_plan_reads_recipe_for_selected_backend(caps_fixture):
    """当前生效的后端也要能拿到安装配方（能力表的 candidates 不含"选中的那个"）。"""
    caps = caps_fixture(backend="docker", daemon=True, version="29.7.2")
    plan = provisioning_plan("docker", caps, system="linux", which=_which_all)
    assert plan is not None and "docker.io" in plan.command


def test_provisioning_plan_treats_hint_text_as_not_runnable(caps_fixture):
    """数据表里 nerdctl 的"请装 Rancher Desktop"是说明文本，不是命令 → 不可自动执行。"""
    caps = caps_fixture()
    plan = provisioning_plan("nerdctl", caps, system="linux", which=lambda _n: None)
    assert plan is not None
    assert plan.available is False
    assert "手动" in plan.detail


def test_start_plan_only_where_no_elevation_needed(tmp_path):
    # v0.56.42：Windows + docker 不再用别名 `Start-Process 'Docker Desktop'`
    # （本机实测 Get-Command 'Docker Desktop' = alias-missing → Windows 弹「找不到应用」）。
    # 现在只认**真实存在**的 exe；用注入的探测结果验证这两条路。
    import deployfix.container_env as ce

    exe = tmp_path / "Docker Desktop.exe"
    exe.write_text("", encoding="utf-8")
    fake = ce.ContainerEnv(platform="win32", desktop_installed=True, desktop_path=str(exe))
    plan = start_plan("docker", caps_container(os_name="windows"), system="windows",
                      which=_which_all, probe_env=lambda: fake)
    assert plan[:2] == ["powershell.exe", "-NoProfile"] and str(exe) in plan[-1]

    empty = ce.ContainerEnv(platform="win32", desktop_installed=True, desktop_path="")
    assert start_plan("docker", caps_container(os_name="windows"), system="windows",
                      which=_which_all, probe_env=lambda: empty) is None

    assert start_plan("docker", caps_container(), system="darwin", which=_which_all)[0] == "open"
    assert start_plan("docker", caps_container(), system="linux", which=_which_all) is None


# ── LLM 步骤 ───────────────────────────────────────────────────────────────

def test_llm_step_ok_when_online_provider_configured():
    caps = caps_container()
    caps["llm"] = {"providers": [{"name": "api", "model": "deepseek-chat", "configured": True}],
                   "local_ollama": False, "key_env": False}
    step = llm_step(caps)
    assert step.status == "ok" and "deepseek-chat" in step.detail


def test_llm_step_warns_on_ollama_only():
    caps = caps_container()
    caps["llm"] = {"providers": [{"name": "ollama", "model": "qwen2.5", "configured": True}],
                   "local_ollama": True, "key_env": False}
    step = llm_step(caps)
    assert step.status == "warn"
    assert "config:llm.api_key" in step.actions


def test_llm_step_blocks_when_nothing_available():
    step = llm_step(caps_container())
    assert step.status == "block"
    assert {"config:llm.api_key", "use:local-ollama"} <= set(step.actions)
    assert any(a.startswith("help:") for a in step.actions)


def test_llm_step_interactive_writes_key():
    written: list[str] = []
    step = llm_step(caps_container(), interactive=True, say=lambda _m: None,
                    ask=lambda _p: "  sk-test-123  ",
                    set_key=lambda value: written.append(value) or Path("/tmp/config.toml"))
    assert written == ["sk-test-123"]
    assert step.status == "ok" and step.changed and step.applied


def test_llm_step_interactive_skip_writes_nothing():
    step = llm_step(caps_container(), interactive=True, say=lambda _m: None,
                    ask=lambda _p: "", set_key=lambda v: pytest.fail("不该写入"))
    assert step.status == "block" and not step.changed


def test_llm_step_survives_write_failure():
    def boom(_value):
        raise OSError("只读文件系统")

    step = llm_step(caps_container(), interactive=True, say=lambda _m: None,
                    ask=lambda _p: "sk-x", set_key=boom)
    assert "写入配置失败" in step.detail and not step.changed


# ── 容器后端步骤 ───────────────────────────────────────────────────────────

def test_container_step_ok_when_daemon_ready(caps_fixture):
    step = container_step(caps_fixture(backend="docker", daemon=True, version="29.7.2",
                                       compose="5.4.0"))
    assert step.status == "ok" and "compose 5.4.0" in step.detail


def test_container_step_warns_with_install_command_when_absent(caps_fixture):
    step = container_step(caps_fixture(candidates=CANDIDATES))
    assert step.status == "warn"
    assert any(a.startswith("install:") for a in step.actions)
    assert "continue:local-only" in step.actions      # 降级路径必须存在


def test_container_step_installed_but_down_offers_start(caps_fixture):
    cands = [{"backend": "podman", "present": True, "install": {}, "note": "已装未起"}]
    step = container_step(caps_fixture(candidates=cands), system="linux")
    assert step.status == "warn" and "start:podman" in step.actions


def test_container_step_never_runs_without_confirmation(caps_fixture):
    """非交互 / 用户拒绝 → 绝不执行安装。"""
    calls: list[str] = []
    caps = caps_fixture(candidates=CANDIDATES)
    step = container_step(caps, interactive=False,
                          provisioner=lambda key: calls.append(key) or (True, "ok"))
    assert step.status == "warn" and not calls and not step.applied

    step2 = container_step(caps, interactive=True, ask=lambda _p: "n",
                           say=lambda _m: None, provisioner=lambda key: calls.append(key) or (True, "ok"))
    assert "取消" in step2.detail or step2.status == "warn"
    assert not calls


def test_container_step_refuses_elevating_commands(caps_fixture):
    """linux 的安装命令带 sudo → 不代跑，只打印命令（与"sudo 被策略禁止"一致）。"""
    calls: list[str] = []
    caps = caps_fixture(candidates=CANDIDATES, os_name="linux")
    step = container_step(caps, interactive=True, system="linux", ask=lambda _p: "y",
                          say=lambda _m: None, which=_which_all,
                          provisioner=lambda key: calls.append(key) or (True, "ok"))
    assert calls == []
    assert "sudo" in step.detail and step.status == "warn"


def test_container_step_runs_when_no_elevation_and_confirmed(caps_fixture):
    """Windows + winget（不需要提权）→ 用户确认后真的执行。"""
    calls: list[str] = []
    caps = caps_fixture(candidates=CANDIDATES, os_name="windows")
    step = container_step(caps, interactive=True, system="windows", ask=lambda _p: "y",
                          say=lambda _m: None, which=_which_all,
                          provisioner=lambda key: calls.append(key) or (True, "已安装"))
    assert calls == ["podman"]                       # podman 优先（许可干净，ADR-3）
    assert step.status == "ok" and step.applied


# ── 编排：非交互必须纯只读 ─────────────────────────────────────────────────

def test_run_setup_non_interactive_is_read_only(monkeypatch):
    import deployfix.setup_wizard as wizard

    monkeypatch.setattr(wizard, "os_key", os_key)
    step = run_setup({"kb": {"path": "/tmp/x"}}, interactive=False, with_selfcheck=False,
                     build_caps=lambda _cfg: caps_fixture_docker())
    assert [s.key for s in step.steps] == ["llm", "container"]
    assert all(not s.applied and not s.changed for s in step.steps)
    assert step.to_dict()["blocked"] is False


def test_run_setup_reports_blocked_when_llm_missing():
    result = run_setup({}, interactive=False, with_selfcheck=False,
                       build_caps=lambda _cfg: caps_container(candidates=CANDIDATES))
    assert result.blocked is True
    assert "config:llm.api_key" in result.to_dict()["next"]


def test_run_setup_with_selfcheck(monkeypatch):
    from deployfix.preflight.selfcheck import OK, Check, Report

    def fake_selfcheck(**_kwargs):
        report = Report()
        report.add(Check("docker_cli", "Docker CLI", OK, "docker 命令可用"))
        return report

    monkeypatch.setattr("deployfix.preflight.selfcheck.run_selfcheck", fake_selfcheck)
    result = run_setup({}, interactive=False,
                       build_caps=lambda _cfg: caps_fixture_docker(), say=lambda _m: None)
    assert result.steps[-1].key == "selfcheck"
    assert result.steps[-1].status == "ok"
    assert result.steps[-1].extra["counts"]["ok"] == 1


def caps_fixture_docker() -> dict:
    caps = caps_container(backend="docker", daemon=True, version="29.7.2", compose="5.4.0")
    caps["llm"] = {"providers": [{"name": "api", "model": "deepseek-chat", "configured": True}],
                   "local_ollama": False, "key_env": True}
    return caps


@pytest.fixture
def caps_fixture():
    def make(*, backend: str = "none", daemon: bool = False, version: str = "",
             compose: str = "", candidates: list[dict] | None = None,
             os_name: str = "linux") -> dict:
        return caps_container(backend, daemon=daemon, version=version, compose=compose,
                              candidates=candidates, os_name=os_name)
    return make


# ── 配置写入（向导第 1 步的落盘） ──────────────────────────────────────────

SAMPLE_CONFIG = """\
# 我的配置（注释必须保留）
[llm]
timeout_s = 240

[[llm.providers]]
name = "api"
base_url = "https://api.deepseek.com/v1"
model = "deepseek-chat"
api_key = "sk-old"        # 老 key
priority = 1

[[llm.providers]]
name = "ollama"
base_url = "http://localhost:11434/v1"
priority = 2
"""


def test_set_llm_api_key_replaces_and_backs_up(tmp_path):
    path = tmp_path / "config.toml"
    path.write_text(SAMPLE_CONFIG, encoding="utf-8")
    returned = cfg_mod.set_llm_api_key("sk-new", path)
    assert returned == path
    text = path.read_text(encoding="utf-8")
    assert 'api_key = "sk-new"' in text
    assert "sk-old" not in text
    assert "# 我的配置（注释必须保留）" in text          # 注释与格式保留
    assert "priority = 1" in text
    assert (tmp_path / "config.toml.bak").read_text(encoding="utf-8") == SAMPLE_CONFIG


def test_set_llm_api_key_is_idempotent(tmp_path):
    path = tmp_path / "config.toml"
    path.write_text(SAMPLE_CONFIG, encoding="utf-8")
    cfg_mod.set_llm_api_key("sk-same", path)
    first = path.read_text(encoding="utf-8")
    backup_after_first = (tmp_path / "config.toml.bak").read_text(encoding="utf-8")
    cfg_mod.set_llm_api_key("sk-same", path)
    assert path.read_text(encoding="utf-8") == first
    assert (tmp_path / "config.toml.bak").read_text(encoding="utf-8") == backup_after_first


def test_set_llm_api_key_inserts_line_when_missing(tmp_path):
    path = tmp_path / "config.toml"
    path.write_text('[llm]\n\n[[llm.providers]]\nname = "api"\nmodel = "m"\n', encoding="utf-8")
    cfg_mod.set_llm_api_key("sk-fresh", path)
    text = path.read_text(encoding="utf-8")
    assert 'api_key = "sk-fresh"' in text
    assert cfg_mod.load_config(path)["llm"]["providers"][0]["api_key"] == "sk-fresh"


def test_set_llm_api_key_skips_ollama_block(tmp_path):
    path = tmp_path / "config.toml"
    path.write_text('[llm]\n\n[[llm.providers]]\nname = "ollama"\npriority = 1\n',
                    encoding="utf-8")
    with pytest.raises(cfg_mod.ConfigError):
        cfg_mod.set_llm_api_key("sk-x", path)


def test_set_llm_api_key_requires_existing_file(tmp_path):
    with pytest.raises(cfg_mod.ConfigError):
        cfg_mod.set_llm_api_key("sk-x", tmp_path / "nope.toml")


# ── CLI 接线：非 TTY 不得崩（typer.prompt 在管道上抛 Abort） ────────────────

@pytest.mark.slow
def test_cli_setup_read_only_without_tty(monkeypatch):
    from typer.testing import CliRunner

    import deployfix.setup_wizard as wizard
    from deployfix.cli.main import app

    monkeypatch.setattr(wizard, "run_setup",
                        lambda *a, **kw: wizard.SetupResult(steps=[
                            wizard.StepResult("llm", "ok", "LLM", "已配置"),
                            wizard.StepResult("container", "ok", "容器后端", "docker 29.7.2")],
                            config_path="/tmp/config.toml"))
    result = CliRunner().invoke(app, ["setup", "--no-selfcheck"])
    assert result.exit_code == 0, result.output
    assert "开箱向导" in result.output


@pytest.mark.slow
def test_cli_setup_json_output(monkeypatch):
    from typer.testing import CliRunner

    import deployfix.setup_wizard as wizard
    from deployfix.cli.main import app

    monkeypatch.setattr(wizard, "run_setup",
                        lambda *a, **kw: wizard.SetupResult(steps=[
                            wizard.StepResult("llm", "warn", "LLM", "只有 Ollama",
                                              actions=["config:llm.api_key"])],
                            config_path="/tmp/config.toml"))
    result = CliRunner().invoke(app, ["setup", "--json", "--no-selfcheck"])
    assert result.exit_code == 0
    assert '"steps"' in result.output and "config:llm.api_key" in result.output
