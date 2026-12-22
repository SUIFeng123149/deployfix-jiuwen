"""服务形态单测（v0.29.0 / P3 第七片）：机制选择 / 计划内容 / 提权边界。

**为什么值得一整份测试**：这一层会真的**改机器状态**（建计划任务、装系统服务），
所以三条纪律必须被钉住 ——

1. **默认免提权**：Windows 未提权走用户级计划任务、POSIX 走用户 systemd（都不需要管理员）；
2. **提权步骤永不代跑**：需要管理员的命令只**列出来**给用户复制（ADR-7：不提供提权 helper），
   真机验证过未提权时 `sc create` 会 Access Denied —— 我们在动手之前就拦住；
3. **计划先摊开**：`plan_install` 不执行任何东西；`--dry-run` 一个改动都不做。

Windows 侧的真机行为（真建/真查/真删计划任务）由真机验收覆盖，见 docs/ops/windows.md §13。
"""

from __future__ import annotations

from pathlib import Path

import pytest

from deployfix import winservice as ws


# 一个可控的 which 替身
def _which_from(mapping: dict[str, str]):
    def find(name: str) -> str | None:
        return mapping.get(name)
    return find


WINDOWS_TOOLS = _which_from({"sc": r"C:\Windows\System32\sc.exe",
                             "schtasks": r"C:\Windows\System32\schtasks.exe",
                             "nssm": r"C:\tools\nssm.exe"})
WINDOWS_MINIMAL = _which_from({"sc": r"C:\Windows\System32\sc.exe",
                               "schtasks": r"C:\Windows\System32\schtasks.exe"})


class _FakeRun:
    def __init__(self, codes: dict[str, int] | None = None) -> None:
        self.calls: list[list[str]] = []
        self.codes = codes or {}

    def __call__(self, argv, *, timeout=None):
        self.calls.append(list(argv))
        return self.codes.get(argv[0], 0), "ok"


# ── 机制选择：默认免提权 ───────────────────────────────────────────────────

def test_windows_not_elevated_defaults_to_startup_folder():
    r"""**核心纪律**：没提权就用**真能用的**免提权形态 —— 启动文件夹。

    **回归（真机实测推翻了第一版）**：第一版把 `schtasks /sc onlogon` 当免提权方案，真机验收
    直接证伪 —— 未提权时它返回 `Access is denied`（根目录、子目录、带 `/ru` 都一样），
    只有 `schtasks /create /sc once` 这种"定时"任务普通用户才建得出来。
    Windows 上真正的免提权自启是**启动文件夹**（`%APPDATA%\…\Startup\*.cmd`，登录即运行）。
    """
    mech, reason = ws.choose_mechanism(platform_name="win32", elevated=False,
                                       which=WINDOWS_TOOLS)
    assert mech == ws.MECHANISM_STARTUP, "有 nssm 也不能选（它要管理员）"
    assert "启动文件夹" in reason and "免管理员" in reason
    assert "Access is denied" in reason, "真机结论要写进理由（用户才知道为什么不用计划任务）"


def test_scheduled_task_mechanism_requires_elevation():
    """`schtasks /sc onlogon` 要管理员（真机实测）→ 只能作为**提权方案**出现。"""
    plan = ws.plan_install("myapp", "cmd /c x", platform_name="win32", elevated=False,
                           prefer=ws.MECHANISM_SCHEDULED_TASK)
    assert plan.requires_elevation is True and plan.steps == []
    assert plan.elevated_steps[0][:4] == ["schtasks", "/create", "/tn", r"DeployFix\myapp"]
    assert "onlogon" in plan.elevated_steps[0]
    assert "Access is denied" in plan.reason


def test_windows_elevated_uses_scm():
    mech, reason = ws.choose_mechanism(platform_name="win32", elevated=True, which=WINDOWS_TOOLS)
    assert mech == ws.MECHANISM_SCM and "SCM" in reason


def test_posix_uses_xdg_autostart():
    mech, reason = ws.choose_mechanism(platform_name="linux", which=WINDOWS_TOOLS)
    assert mech == ws.MECHANISM_XDG_AUTOSTART and "免 root" in reason


def test_explicit_prefer_wins_and_unknown_is_reported():
    for prefer in (ws.MECHANISM_SCM, ws.MECHANISM_SCHEDULED_TASK, ws.MECHANISM_NSSM,
                   ws.MECHANISM_SYSTEMD_USER, ws.MECHANISM_STARTUP, ws.MECHANISM_XDG_AUTOSTART):
        assert ws.choose_mechanism(platform_name="win32", elevated=False, prefer=prefer)[0] \
            == prefer
    mech, reason = ws.choose_mechanism(prefer="wat")
    assert mech == "" and "不认识" in reason


# ── 计划内容 ───────────────────────────────────────────────────────────────

def test_plan_startup_folder_writes_cmd(tmp_path: Path, monkeypatch: pytest.MonkeyPatch):
    """免提权默认形态：启动文件夹里的 `.cmd`（**不跑任何命令**，只写文件）。"""
    monkeypatch.setenv("APPDATA", str(tmp_path))
    plan = ws.plan_install("myapp", "cmd /c deploy.cmd", workdir=r"D:\proj",
                           platform_name="win32", elevated=False)
    assert plan.ok and plan.requires_elevation is False
    assert plan.steps == [], "写文件就够，不需要跑命令"
    path = next(iter(plan.files))
    assert path.replace("\\", "/").endswith("Programs/Startup/deployfix-myapp.cmd")
    content = plan.files[path]
    assert content.startswith("@echo off")
    assert 'cd /d "D:\\proj"' in content
    assert "cmd /c deploy.cmd" in content
    assert "删掉本文件即取消" in content, "自启项要自带卸载说明"


def test_plan_xdg_autostart_writes_desktop(tmp_path: Path, monkeypatch: pytest.MonkeyPatch):
    monkeypatch.setenv("XDG_CONFIG_HOME", str(tmp_path))
    plan = ws.plan_install("myapp", "sh deploy.sh", workdir="/srv/myapp",
                           platform_name="linux")
    assert plan.ok and plan.requires_elevation is False
    path = next(iter(plan.files))
    assert path.endswith("autostart/deployfix-myapp.desktop")
    content = plan.files[path]
    assert "Type=Application" in content and "Exec=sh deploy.sh" in content
    assert "Path=/srv/myapp" in content
    assert "X-GNOME-Autostart-enabled=true" in content


def test_plan_scm_has_space_after_equals_and_needs_admin():
    """sc.exe 的坑：`binPath=` 后必须有空格（argv 拆两个 token 正好满足）。"""
    plan = ws.plan_install("myapp", "cmd /c deploy.cmd", platform_name="win32", elevated=True)
    create = plan.elevated_steps[0]
    assert create[:3] == ["sc", "create", "myapp"]
    assert create[3] == "binPath=" and create[4] == "cmd /c deploy.cmd"
    assert create[5] == "start=" and create[6] == "auto"
    assert plan.requires_elevation is True and plan.steps == [], "SCM 步骤一律不自动跑"
    assert "binPath=" in plan.manual


def test_plan_scm_never_automatic_even_when_elevated():
    """**纪律**：即使当前已提权，SCM 步骤仍然放在 `elevated_steps`（由调用方决定，不默认代跑）。"""
    plan = ws.plan_install("myapp", "x", platform_name="win32", elevated=True)
    assert plan.steps == [] and len(plan.elevated_steps) == 3


def test_plan_nssm_requires_admin_and_tool():
    plan = ws.plan_install("myapp", "cmd /c x", platform_name="win32", elevated=False,
                           prefer=ws.MECHANISM_NSSM)
    assert plan.requires_elevation is True
    assert plan.elevated_steps[0][:3] == ["nssm", "install", "myapp"]
    assert "自己下载" in plan.reason


def test_plan_systemd_user_unit_content():
    plan = ws.plan_install("myapp", "sh deploy.sh", workdir="/srv/myapp",
                           platform_name="linux", prefer=ws.MECHANISM_SYSTEMD_USER)
    assert plan.requires_elevation is False
    assert plan.steps[0] == ["systemctl", "--user", "daemon-reload"]
    assert plan.steps[1] == ["systemctl", "--user", "enable", "--now", "deployfix-myapp.service"]
    assert len(plan.files) == 1
    content = next(iter(plan.files.values()))
    assert "ExecStart=sh deploy.sh" in content
    assert "WorkingDirectory=/srv/myapp" in content
    assert "WantedBy=default.target" in content, "用户级单元要挂在 default.target"
    assert "Restart=on-failure" in content


def test_plan_rejects_empty_name_or_command():
    assert ws.plan_install("", "x", platform_name="win32").ok is False
    assert ws.plan_install("name", "  ", platform_name="win32").ok is False


def test_name_helpers():
    assert ws.task_name("myapp") == r"DeployFix\myapp"
    assert ws.task_name(r"\myapp") == r"DeployFix\myapp", "多余的反斜杠要清掉"
    assert ws.unit_name("myapp") == "deployfix-myapp.service"
    assert ws.unit_name("deployfix-myapp") == "deployfix-myapp.service", "幂等"
    assert ws.user_unit_path("myapp", home="/home/u") == \
        Path("/home/u/.config/systemd/user/deployfix-myapp.service")


# ── 执行：提权步骤永不代跑 ─────────────────────────────────────────────────

def test_apply_dry_run_does_nothing(tmp_path: Path, monkeypatch: pytest.MonkeyPatch):
    monkeypatch.setenv("APPDATA", str(tmp_path))
    plan = ws.plan_install("myapp", "cmd /c x", platform_name="win32", elevated=False)
    run = _FakeRun()
    result = ws.apply_plan(plan, runner=run, dry_run=True)
    assert run.calls == [], "dry-run 不许真跑"
    assert result.dry_run is True and result.ok
    assert "未真的写入" in result.display()
    assert not ws.startup_entry_path("myapp").exists(), "dry-run 不许留下文件"


def test_apply_runs_user_level_steps_and_blocks_elevated(tmp_path: Path,
                                                        monkeypatch: pytest.MonkeyPatch):
    """**核心纪律**：不需要提权的步骤照跑（删自启文件）；需要提权的步骤**列出来不跑**。"""
    monkeypatch.setenv("APPDATA", str(tmp_path))
    entry = ws.startup_entry_path("myapp")
    entry.parent.mkdir(parents=True, exist_ok=True)
    entry.write_text("@echo off\r\n", encoding="utf-8", newline="")
    plan = ws.plan_uninstall("myapp", platform_name="win32")
    run = _FakeRun()
    result = ws.apply_plan(plan, runner=run)
    assert entry.exists() is False, "用户级那条要真的删掉文件"
    assert [step[0] for step in result.blocked] == ["schtasks", "sc", "sc"], "系统级只列不跑"
    assert run.calls == [], "卸载自启项不需要跑命令"
    assert "已删除" in result.display()


def test_apply_uninstall_is_idempotent_when_nothing_installed(tmp_path: Path,
                                                              monkeypatch: pytest.MonkeyPatch):
    monkeypatch.setenv("APPDATA", str(tmp_path))
    result = ws.apply_plan(ws.plan_uninstall("ghost", platform_name="win32"), runner=_FakeRun())
    assert result.ok is True
    assert any("本来就没有" in note for note in result.notes), "没装过也要说清楚，不能装作删了"


def test_apply_scm_plan_runs_nothing_and_reports_manual():
    plan = ws.plan_install("myapp", "x", platform_name="win32", elevated=False,
                           prefer=ws.MECHANISM_SCM)
    run = _FakeRun()
    result = ws.apply_plan(plan, runner=run)
    assert run.calls == [], "**sc create 绝不能代跑**（会弹 UAC 或 Access Denied）"
    assert len(result.blocked) == 3 and result.ok is True
    assert "提权终端" in result.display()


def test_apply_stops_on_first_failure(tmp_path: Path, monkeypatch: pytest.MonkeyPatch):
    monkeypatch.setenv("HOME", str(tmp_path))
    monkeypatch.setenv("XDG_CONFIG_HOME", str(tmp_path / ".config"))
    plan = ws.plan_install("myapp", "sh deploy.sh", platform_name="linux",
                           prefer=ws.MECHANISM_SYSTEMD_USER)
    run = _FakeRun({"systemctl": 1})
    result = ws.apply_plan(plan, runner=run)
    assert result.ok is False
    assert len(result.failed) == 1 and len(run.calls) == 1, "失败即停，别继续往下跑"


def test_apply_writes_unit_file(tmp_path: Path, monkeypatch: pytest.MonkeyPatch):
    monkeypatch.setenv("XDG_CONFIG_HOME", str(tmp_path))
    plan = ws.plan_install("myapp", "sh deploy.sh", platform_name="linux")
    target = tmp_path / "unit.service"
    plan.files = {str(target): next(iter(plan.files.values()))}
    run = _FakeRun()
    result = ws.apply_plan(plan, runner=run)
    assert target.is_file() and "Exec=sh deploy.sh" in target.read_text(encoding="utf-8")
    assert any("已写入" in note for note in result.notes)


def test_apply_reports_write_failure(tmp_path: Path):
    plan = ws.plan_install("myapp", "sh deploy.sh", platform_name="linux")
    plan.files = {"/nope/denied/x.service": "content"}

    def boom(_path, _content):
        raise OSError("permission denied")

    result = ws.apply_plan(plan, runner=_FakeRun(), write_file=boom)
    assert result.ok is False and result.failed


# ── status / describe ──────────────────────────────────────────────────────

def test_status_checks_startup_task_and_scm_on_windows(tmp_path: Path,
                                                       monkeypatch: pytest.MonkeyPatch):
    monkeypatch.setenv("APPDATA", str(tmp_path))
    entry = ws.startup_entry_path("myapp")
    entry.parent.mkdir(parents=True, exist_ok=True)
    entry.write_text("@echo off\r\n", encoding="utf-8", newline="")
    run = _FakeRun({"schtasks": 1})
    monkeypatch.setattr("deployfix.winhost.service_state",
                        lambda _name: {"exists": False, "state": "", "raw_state": ""})
    info = ws.status("myapp", platform_name="win32", runner=run)
    assert info["checks"][ws.MECHANISM_STARTUP]["exists"] is True, "启动文件夹里有没有"
    assert info["checks"][ws.MECHANISM_SCHEDULED_TASK]["exists"] is False
    assert info["checks"][ws.MECHANISM_SCM]["exists"] is False
    assert run.calls[0][:3] == ["schtasks", "/query", "/tn"]


def test_status_posix_reports_autostart_file(tmp_path: Path, monkeypatch: pytest.MonkeyPatch):
    monkeypatch.setenv("XDG_CONFIG_HOME", str(tmp_path))
    run = _FakeRun({"systemctl": 1})
    info = ws.status("myapp", platform_name="linux", runner=run)
    assert info["checks"][ws.MECHANISM_XDG_AUTOSTART]["exists"] is False
    assert info["checks"][ws.MECHANISM_SYSTEMD_USER]["exists"] is False


def test_describe_shape_posix_and_windows():
    posix = ws.describe(platform_name="linux", which=WINDOWS_TOOLS)
    assert set(posix) == {"platform", "elevated", "default_mechanism", "reason",
                          "user_scope_dir", "tools"}
    assert posix["default_mechanism"] == ws.MECHANISM_XDG_AUTOSTART
    win = ws.describe(platform_name="win32", which=WINDOWS_TOOLS)
    assert win["tools"]["nssm"].endswith("nssm.exe")
    assert win["user_scope_dir"].endswith("Startup")


def test_is_elevated_returns_none_off_windows():
    if ws.is_windows():
        pytest.skip("原生 Windows 上不适用")
    assert ws.is_elevated() is None, "非 Windows：如实说不知道，而不是猜 False"


def test_plan_and_result_serialization():
    plan = ws.plan_install("myapp", "cmd /c x", platform_name="win32", elevated=False)
    payload = plan.to_dict()
    assert set(payload) == {"name", "mechanism", "ok", "steps", "elevated_steps", "files",
                            "removals", "requires_elevation", "manual", "reason", "workdir",
                            "command"}
    result = ws.apply_plan(plan, runner=_FakeRun(), dry_run=True)
    assert set(result.to_dict()) == {"name", "mechanism", "ok", "dry_run", "ran", "blocked",
                                     "wrote", "failed", "notes"}
