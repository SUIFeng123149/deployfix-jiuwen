"""容器环境探测单测（v0.45.0）：状态判定 + **分层指引**（尤其"没装 WSL"这一支）。

用户场景：Windows 上既没装 WSL 也没装 Docker Desktop，却选了 docker 模板 ——
老实现只给「安装 Docker Desktop，并在 Settings → Resources → WSL Integration 勾选当前发行版」，
把"WSL 要先启用（需管理员 + 重启）"这条硬前置漏了。这份测试钉住：
1. 状态判定覆盖 7 种情形（就绪 / 守护进程没起 / Windows 容器模式 / CLI 不在 PATH /
   没装 Docker Desktop（有 WSL）/ 没装 Docker Desktop 且没 WSL / 未知）；
2. **每种状态的步骤里必须出现该状态真正需要的关键动作**（没 WSL 必须先 `wsl --install`）；
3. 探测绝不抛（runner 抛异常 → UNKNOWN，而不是把主流程带崩）。
"""

from __future__ import annotations

import pytest

from deployfix import container_env as ce


class FakeRunner:
    """按命令答话的假执行器（记录调用，便于断言"探了什么"）。"""

    def __init__(self, *, docker: str = "", ostype: str = "linux", server: str = "29.7.2",
                 wsl_out: str = "Ubuntu-22.04\n", wsl_rc: int = 0, raise_on: str = ""):
        self.docker = docker
        self.ostype = ostype
        self.server = server
        self.wsl_out = wsl_out
        self.wsl_rc = wsl_rc
        self.raise_on = raise_on
        self.calls: list[str] = []

    def __call__(self, argv, timeout=20):
        joined = " ".join(str(a) for a in argv)
        self.calls.append(joined)
        if self.raise_on and self.raise_on in joined:
            raise RuntimeError("boom")
        if joined.startswith("docker info"):
            if not self.docker:
                return 127, "command not found"
            if self.ostype == "down":
                return 1, "error during connect: Docker daemon is not running"
            return 0, f"{self.ostype}|{self.server}"
        if "wsl" in joined and "-l" in joined:
            if self.wsl_rc != 0:
                return self.wsl_rc, "适用于 Linux 的 Windows 子系统未安装 (0x8007019e)"
            return 0, self.wsl_out
        return 0, ""


@pytest.fixture(autouse=True)
def _clean_cache():
    ce.reset_cache()
    yield
    ce.reset_cache()


def _probe(monkeypatch, *, platform_win: bool, docker_path: str = "",
           desktop: tuple[bool, str] = (False, ""), runner: FakeRunner | None = None,
           wsl_exe: str = r"C:\Windows\system32\wsl.exe"):
    monkeypatch.setattr(ce.sys, "platform", "win32" if platform_win else "linux")

    def which(name: str):
        if name == "docker":
            return docker_path or None
        if name == "wsl":
            return wsl_exe or None
        return None

    monkeypatch.setattr(ce.shutil, "which", which)
    monkeypatch.setattr(ce, "_probe_desktop", lambda docker_path, run: desktop)
    return ce.probe(runner or FakeRunner(docker=docker_path), use_cache=False, force=True)


# ── 状态判定 ──────────────────────────────────────────────────────────────
def test_ready_when_linux_containers(monkeypatch):
    env = _probe(monkeypatch, platform_win=True, docker_path=r"C:\docker.exe",
                 runner=FakeRunner(docker="yes", ostype="linux"))
    assert env.state == ce.READY and env.ready is True
    assert env.steps == [] and env.ostype == "linux"


def test_daemon_down_has_auto_start_action(monkeypatch):
    env = _probe(monkeypatch, platform_win=True, docker_path=r"C:\docker.exe",
                 desktop=(True, r"C:\Program Files\Docker\Docker\Docker Desktop.exe"),
                 runner=FakeRunner(docker="yes", ostype="down"))
    assert env.state == ce.DAEMON_DOWN
    assert "auto_start_docker" in env.actions
    assert any("启动 Docker Desktop" in s for s in env.steps)


def test_windows_containers_mode_tells_user_to_switch(monkeypatch):
    env = _probe(monkeypatch, platform_win=True, docker_path=r"C:\docker.exe",
                 runner=FakeRunner(docker="yes", ostype="windows"))
    assert env.state == ce.WINDOWS_CONTAINERS
    assert any("Switch to Linux containers" in s for s in env.steps)


def test_installed_but_cli_missing_points_at_path(monkeypatch):
    env = _probe(monkeypatch, platform_win=True, docker_path="",
                 desktop=(True, r"C:\Program Files\Docker\Docker\Docker Desktop.exe"))
    assert env.state == ce.CLI_MISSING
    assert any("PATH" in s for s in env.steps)


def test_no_desktop_but_wsl_available_says_install_docker_desktop(monkeypatch):
    run = FakeRunner(docker="", wsl_out="Ubuntu-22.04\n")
    env = _probe(monkeypatch, platform_win=True, docker_path="", desktop=(False, ""), runner=run)
    assert env.state == ce.DESKTOP_MISSING
    assert env.wsl_available is True
    assert any("Docker Desktop" in s for s in env.steps)
    assert not any("wsl --install" in s for s in env.steps), "有 WSL 时不该让用户再装 WSL"


def test_no_desktop_and_no_wsl_must_install_wsl_first(monkeypatch):
    """**用户问的那个场景**：既没 WSL 也没 Docker Desktop → 必须先启用 WSL2。"""
    run = FakeRunner(docker="", wsl_rc=1)
    env = _probe(monkeypatch, platform_win=True, docker_path="", desktop=(False, ""), runner=run)
    assert env.state == ce.WSL_MISSING
    assert env.wsl_available is False
    joined = " ".join(env.steps)
    assert "wsl --install" in joined, "没 WSL 时必须先让用户装/启用 WSL"
    assert "管理员" in joined and "重启" in joined, "要说清需要管理员权限并重启"
    assert "Docker Desktop" in joined, "还要接着告诉他装 Docker Desktop"
    assert "WSL Integration" in joined
    assert env.actions == ["install_wsl", "install_docker_desktop"]
    assert "既没有 Docker Desktop" in env.headline


def test_linux_platform_without_cli_is_cli_missing(monkeypatch):
    env = _probe(monkeypatch, platform_win=False, docker_path="")
    assert env.state == ce.CLI_MISSING
    assert env.wsl_available is False            # 非 Windows 不探 WSL


def test_probe_never_raises(monkeypatch):
    monkeypatch.setattr(ce.sys, "platform", "win32")
    monkeypatch.setattr(ce.shutil, "which", lambda name: r"C:\docker.exe")
    run = FakeRunner(docker="yes", raise_on="docker info")
    env = ce.probe(runner=run, use_cache=False, force=True)
    assert env.state == ce.UNKNOWN and "boom" in env.detail
    assert env.steps, "未知状态也要给可行动的下一步"


# ── 探测细节 ──────────────────────────────────────────────────────────────
def test_wsl_detection_uses_distro_list_not_exe_presence(monkeypatch):
    """`wsl.exe` 存在 ≠ WSL 可用：未启用时会报 0x8007019e，这种情况必须判"不可用"。"""
    monkeypatch.setattr(ce.sys, "platform", "win32")
    monkeypatch.setattr(ce.shutil, "which", lambda name: "C:\\Windows\\system32\\wsl.exe"
                        if name == "wsl" else None)
    run = FakeRunner(docker="", wsl_rc=1)
    ok, detail = ce._probe_wsl(run)
    assert ok is False and "未启用" in detail
    run2 = FakeRunner(docker="", wsl_out="\x00Ubuntu-22.04\r\n")
    ok2, detail2 = ce._probe_wsl(run2)
    assert ok2 is True and "Ubuntu-22.04" in detail2


def test_desktop_path_inferred_from_docker_cli_location(tmp_path, monkeypatch):
    """PATH 里的 docker.exe 在 `...\\Docker\\Docker\\resources\\bin` → 反推 Docker Desktop.exe。"""
    fake = tmp_path / "Docker" / "Docker" / "resources" / "bin" / "docker.exe"
    fake.parent.mkdir(parents=True)
    fake.write_text("", encoding="utf-8")
    desktop = tmp_path / "Docker" / "Docker" / "Docker Desktop.exe"
    desktop.write_text("", encoding="utf-8")
    assert ce._desktop_from_docker_path(str(fake)) == str(desktop)


def test_summary_for_ui_shape(monkeypatch):
    run = FakeRunner(docker="", wsl_rc=1)
    env = _probe(monkeypatch, platform_win=True, docker_path="", desktop=(False, ""), runner=run)
    summary = ce.summary_for_ui(env)
    assert summary["ready"] is False and summary["state"] == ce.WSL_MISSING
    assert summary["headline"] and summary["steps"] and summary["actions"]
    assert summary["wsl_available"] is False and summary["desktop_installed"] is False


def test_cache_avoids_respawning(monkeypatch):
    """没注入 runner 时按 TTL 缓存：连续两次 probe 只起一轮子进程。"""
    calls: list[str] = []

    class CountingRunner:
        def __call__(self, argv, timeout=20):
            calls.append(" ".join(str(a) for a in argv))
            return 0, "linux|29.7.2"

    monkeypatch.setattr(ce.sys, "platform", "linux")
    monkeypatch.setattr(ce.shutil, "which", lambda name: "/usr/bin/docker")
    original = ce._run
    monkeypatch.setattr(ce, "_run", CountingRunner())
    try:
        first = ce.probe(force=True)
        second = ce.probe()                      # 命中缓存
    finally:
        monkeypatch.setattr(ce, "_run", original)
    assert first.state == second.state == ce.READY
    assert len(calls) <= 3, f"第二次不应再起子进程：{calls}"
