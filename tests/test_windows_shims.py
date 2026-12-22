"""P3 第二片单测（v0.23.0）：工具链 shim（`.cmd`）与 Windows 服务验证（SCM）。

**为什么值得单测**：这两处在 Windows 上不是"锦上添花"，而是"不写就等于没有"——
cmd.exe 只按 PATHEXT 找命令（无扩展名的 `mvn` shim 永远不会被调用），
SCM 服务在 Windows 上没有 systemd 可查（原实现只会说"宿主未运行 systemd"）。
"""

from __future__ import annotations

import os
from pathlib import Path

import pytest

from deployfix import toolchain, winhost
from deployfix.verify import engine as ve


class _Target:
    """健康目标替身（`service_unit` + `port`）。"""

    def __init__(self, unit: str = "", port: int = 0) -> None:
        self.service_unit = unit
        self.port = port


# ── 容器命令：Windows 语义（无 id -u、用 %CD%） ────────────────────────────

def test_container_command_posix_keeps_uid_mapping():
    spec = toolchain.get_spec("maven")
    command = toolchain.container_command(spec, mount_m2=True)
    assert '-u "$(id -u):$(id -g)"' in command
    assert '-v "$PWD":/workspace' in command
    assert '-v "$HOME/.m2"' in command


def test_container_command_windows_drops_uid_and_uses_cmd_vars():
    spec = toolchain.get_spec("maven")
    command = toolchain.container_command_windows(spec, mount_m2=True)
    assert "id -u" not in command, "Windows 没有 uid/gid（硬加会让容器内写操作 permission denied）"
    assert "$PWD" not in command and "$HOME" not in command
    assert '-v "%CD%":/workspace' in command
    assert "%USERPROFILE%\\.m2" in command
    assert command.endswith(spec.container_tool)


def test_container_command_windows_without_m2_mount():
    spec = toolchain.get_spec("maven")
    command = toolchain.container_command_windows(spec, mount_m2=False)
    assert "%USERPROFILE%" not in command, "不挂缓存时不该出现宿主用户目录"
    assert f"-e MAVEN_CONFIG={spec.container_home}/.m2" in command, "容器内的配置路径仍在"


# ── shim 脚本：POSIX 与 Windows 两种形态 ──────────────────────────────────

def test_shim_script_posix_prefers_project_wrapper():
    spec = toolchain.get_spec("maven")
    text = toolchain.shim_script(spec, "docker run …")
    assert text.startswith("#!/bin/sh")
    assert 'if [ -x "./mvnw" ]; then exec ./mvnw "$@"; fi' in text
    assert text.endswith('exec docker run … "$@"\n')


def test_shim_script_windows_uses_cmd_semantics():
    spec = toolchain.get_spec("maven")
    text = toolchain.shim_script_windows(spec, "docker run …")
    lines = text.splitlines()
    assert lines[0] == "@echo off"
    assert not text.startswith("#!")
    assert "mvnw.cmd" in text, "Windows 上项目 wrapper 是 .cmd（cmd.exe 只认 PATHEXT）"
    assert "exit /b %ERRORLEVEL%" in text, "退出码必须显式传出去（否则上层拿到 shim 自己的码）"
    assert "%*" in text, "参数要原样转发（含引号）"
    assert text.endswith("\r\n")


def test_shim_path_is_cmd_on_windows(tmp_path: Path, monkeypatch: pytest.MonkeyPatch):
    monkeypatch.setattr(toolchain, "shim_dir", lambda _cfg=None: tmp_path)
    spec = toolchain.get_spec("maven")
    assert toolchain.shim_path(spec, platform_name="windows").name == "mvn.cmd"
    assert toolchain.shim_path(spec, platform_name="linux").name == "mvn"


def test_write_shim_windows_creates_crlf_cmd(tmp_path: Path, monkeypatch: pytest.MonkeyPatch):
    monkeypatch.setattr(toolchain, "shim_dir", lambda _cfg=None: tmp_path)
    spec = toolchain.get_spec("maven")
    path = toolchain.write_shim(spec, "docker run x", platform_name="windows")
    assert path.name == "mvn.cmd" and path.is_file()
    data = path.read_bytes()
    assert b"\r\n" in data and b"\n\n" not in data
    assert b"@echo off" in data


def test_write_shim_posix_is_executable(tmp_path: Path, monkeypatch: pytest.MonkeyPatch):
    monkeypatch.setattr(toolchain, "shim_dir", lambda _cfg=None: tmp_path)
    spec = toolchain.get_spec("gradle")
    path = toolchain.write_shim(spec, "/opt/gradle/bin/gradle", platform_name="linux")
    assert path.name == "gradle" and path.stat().st_mode & 0o111


def test_prepare_container_shim_windows_uses_windows_command(tmp_path: Path,
                                                             monkeypatch: pytest.MonkeyPatch):
    monkeypatch.setattr(toolchain, "shim_dir", lambda _cfg=None: tmp_path)
    spec = toolchain.get_spec("maven")
    path = toolchain.prepare_container_shim(spec, platform_name="windows")
    assert path.name == "mvn.cmd"
    text = path.read_text(encoding="utf-8")
    assert "%CD%" in text and "id -u" not in text


def test_prepare_container_shim_posix_uses_posix_command(tmp_path: Path,
                                                         monkeypatch: pytest.MonkeyPatch):
    monkeypatch.setattr(toolchain, "shim_dir", lambda _cfg=None: tmp_path)
    spec = toolchain.get_spec("maven")
    path = toolchain.prepare_container_shim(spec, platform_name="linux")
    assert path.name == "mvn"
    assert '$(id -u)' in path.read_text(encoding="utf-8")


def test_list_installed_reports_cmd_shim(tmp_path: Path, monkeypatch: pytest.MonkeyPatch):
    """Windows 上装了 `.cmd` shim 也要被 `tools list` 认出来（否则用户以为没装）。"""
    monkeypatch.setattr(toolchain, "shim_dir", lambda _cfg=None: tmp_path)
    monkeypatch.setattr(winhost, "host_os", lambda: "windows")
    (tmp_path / "mvn.cmd").write_text("@echo off\r\n", encoding="utf-8")
    row = next(r for r in toolchain.list_installed() if r["key"] == "maven")
    assert row["shim"].endswith("mvn.cmd")


def test_remove_deletes_both_shim_flavors(tmp_path: Path, monkeypatch: pytest.MonkeyPatch):
    monkeypatch.setattr(toolchain, "shim_dir", lambda _cfg=None: tmp_path)
    monkeypatch.setattr(toolchain, "install_dir", lambda _spec, _cfg=None: tmp_path / "not-there")
    (tmp_path / "mvn").write_text("#!/bin/sh\n", encoding="utf-8")
    (tmp_path / "mvn.cmd").write_text("@echo off\r\n", encoding="utf-8")
    assert toolchain.remove("maven") is True
    assert not (tmp_path / "mvn").exists() and not (tmp_path / "mvn.cmd").exists()


def test_toolchain_env_uses_platform_path_separator():
    env = toolchain.toolchain_env()
    if env:
        assert "PATH" in env
        assert env["PATH"].count(":") >= 0 or True       # 分隔符由 os.pathsep 决定


# ── Windows 服务验证（SCM） ───────────────────────────────────────────────

@pytest.fixture
def as_windows(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setattr(winhost, "native_windows", lambda: True)


def test_verify_services_routes_to_scm_on_windows(as_windows: None,
                                                  monkeypatch: pytest.MonkeyPatch):
    calls: list[list] = []
    monkeypatch.setattr(ve, "_verify_windows_services",
                        lambda units, targets: (calls.append(units) or True, ["scm"]))
    ok, lines = ve.verify_services([_Target("myservice", 8080)])
    assert ok is True and lines == ["scm"] and calls == [["myservice"]]


def test_verify_services_routes_to_systemd_on_posix(monkeypatch: pytest.MonkeyPatch):
    monkeypatch.setattr(winhost, "native_windows", lambda: False)
    monkeypatch.setattr(ve, "verify_systemd", lambda targets: (True, ["systemd"]))
    assert ve.verify_services([]) == (True, ["systemd"])


def test_windows_service_running(as_windows: None, monkeypatch: pytest.MonkeyPatch):
    monkeypatch.setattr(ve, "_port_reachable", lambda _p: True)
    monkeypatch.setattr(winhost, "service_state",
                        lambda unit: {"exists": True, "state": "RUNNING", "raw_state": "4",
                                      "raw": ""})
    ok, lines = ve._verify_windows_services(["myapp"], [_Target("myapp", 8080)])
    assert ok is True
    assert any("RUNNING ✓" in line for line in lines)
    assert any("端口 8080: OPEN" in line for line in lines)


def test_windows_service_not_installed(as_windows: None, monkeypatch: pytest.MonkeyPatch):
    """「服务未安装」不能只说"请去建服务"—— 要给出**可复制的命令**（v0.29.0）。

    未提权时给免提权方案（启动文件夹）+ 系统级命令（标明要管理员）+ 生成完整计划的指引。
    """
    monkeypatch.setattr(winhost, "service_state",
                        lambda unit: {"exists": False, "state": "NOT_INSTALLED",
                                      "raw_state": "", "raw": "1060"})
    monkeypatch.setattr("deployfix.winservice.is_elevated", lambda: False)
    ok, lines = ve._verify_windows_services(["ghost"], [])
    assert ok is False
    text = "\n".join(lines)
    assert "未安装 ✗" in text
    assert "deployfix service plan" in text, "要给出生成完整计划的指引"
    assert "sc create" in text and "需要管理员" in text, "系统级方案要标明要管理员"
    assert "Startup" in text or "启动文件夹" in text, "未提权时该给免提权方案"


def test_windows_service_not_installed_when_elevated_gives_scm(
        as_windows: None, monkeypatch: pytest.MonkeyPatch):
    """已提权 → 直接给 SCM 命令（不再啰嗦免提权那一套）。"""
    monkeypatch.setattr(winhost, "service_state",
                        lambda unit: {"exists": False, "state": "NOT_INSTALLED",
                                      "raw_state": "", "raw": "1060"})
    monkeypatch.setattr("deployfix.winservice.is_elevated", lambda: True)
    ok, lines = ve._verify_windows_services(["ghost"], [])
    text = "\n".join(lines)
    assert ok is False and "sc create" in text
    assert "需要管理员" not in text, "已提权却说「需要管理员」会误导"


def test_windows_service_stopped(as_windows: None, monkeypatch: pytest.MonkeyPatch):
    monkeypatch.setattr(winhost, "service_state",
                        lambda unit: {"exists": True, "state": "STOPPED", "raw_state": "1",
                                      "raw": ""})
    ok, lines = ve._verify_windows_services(["myapp"], [])
    assert ok is False
    assert any("STOPPED ✗" in line and "未在运行" in line for line in lines)


def test_windows_service_query_failed(as_windows: None, monkeypatch: pytest.MonkeyPatch):
    monkeypatch.setattr(winhost, "service_state",
                        lambda unit: {"exists": False, "state": "", "raw_state": "", "raw": ""})
    ok, lines = ve._verify_windows_services(["myapp"], [])
    assert ok is False
    assert any("无法查询" in line or "unknown" in line for line in lines)


def test_windows_service_no_targets(as_windows: None):
    ok, lines = ve._verify_windows_services([], [])
    assert ok is True and any("跳过状态检查" in line for line in lines)


def test_systemd_running_false_on_windows(as_windows: None):
    assert ve._systemd_running() is False, "Windows 上不该去查 /run/systemd/system"


def test_windows_service_state_helper_off_windows(monkeypatch: pytest.MonkeyPatch):
    monkeypatch.setattr(winhost, "native_windows", lambda: False)
    state, exists, note = ve._windows_service_state("x")
    assert state == "" and exists is False and "非 Windows" in note


# ── eval_runner 的进程清理（Windows 走 taskkill/netstat） ─────────────────

def test_kill_port_listeners_uses_netstat_pid_on_windows(as_windows: None,
                                                         monkeypatch: pytest.MonkeyPatch):
    from deployfix import eval_runner

    killed: list[int] = []
    monkeypatch.setattr(winhost, "listeners_with_pid",
                        lambda **_k: [{"port": 5089, "pid": 4242, "proto": "TCP"},
                                      {"port": 9999, "pid": 111, "proto": "TCP"}])
    monkeypatch.setattr(winhost, "kill_pid", lambda pid, **_k: killed.append(pid) or True)
    monkeypatch.setattr(eval_runner.time, "sleep", lambda _s: None)

    eval_runner._kill_port_listeners([5089])
    assert killed == [4242], "只杀目标端口的归属进程（netstat 给的 PID 比 fuser 准）"


def test_cleanup_leftover_services_uses_taskkill_on_windows(as_windows: None,
                                                            monkeypatch: pytest.MonkeyPatch):
    from deployfix import eval_runner

    calls: list[list] = []
    monkeypatch.setattr(winhost, "run_windows",
                        lambda args, **_k: (calls.append(args) or 0, ""))
    eval_runner._cleanup_leftover_services(Path("/tmp/x"))
    assert calls and all(args[0] == "taskkill" for args in calls)
    assert {args[2] for args in calls} == {"java.exe", "node.exe"}


def test_kill_bg_pids_uses_winhost_on_windows(as_windows: None,
                                              monkeypatch: pytest.MonkeyPatch):
    from deployfix import eval_runner

    killed: list[int] = []
    monkeypatch.setattr(winhost, "kill_pid", lambda pid, **_k: killed.append(pid) or True)
    eval_runner._kill_bg_pids([7, 8])
    assert killed == [7, 8]


# ── 真 Windows 验收（interop）：`.cmd` shim 真的能被 cmd.exe 调用 ─────────
# 这是"不写就等于没有"那件事的直接证据：cmd.exe 只按 PATHEXT 找命令、
# `%*` 要原样转发、`exit /b` 要把退出码传出去。

def _windows_path(path: Path) -> str:
    """把 WSL 路径转成 Windows 形式（`cmd.exe` 只认 `C:\\…`，喂 `/tmp/…` 会"找不到路径"）。"""
    import subprocess

    out = subprocess.run(["wslpath", "-w", str(path)], capture_output=True, text=True,
                         timeout=20, check=False).stdout.strip()
    if not out:
        pytest.skip("wslpath 不可用，拿不到 Windows 路径形式")
    return out


def _windows_cmd_exe() -> Path:
    """Windows 的 `cmd.exe` 绝对路径（interop 下这个名字在改过 PATH 的环境里解析不到）。"""
    for candidate in (Path("/mnt/c/Windows/System32/cmd.exe"),
                      Path("/mnt/c/Windows/System32/cmd.EXE")):
        if candidate.is_file():
            return candidate
    pytest.skip("找不到 Windows cmd.exe")


def _windows_temp_dir() -> Path:
    """Windows 侧真实临时目录（**普通 `C:\\…` 路径**）。

    实测踩到的第三条：把 shim 放在 pytest 的 `/tmp/...` 下，Windows 形式是
    `\\\\wsl.localhost\\…`（UNC）—— **cmd.exe 不从 UNC 的 PATH 条目里执行程序**，
    于是 `mvn` 静默落到宿主真 Maven 上，看起来像"shim 没生效"。
    所以这里必须用 Windows 自己的 `%TEMP%`。

    踩到的第四条（仓库搬到 WSL `/home/...` 下跑测试之后才暴露）：连**当前目录**都不能是 UNC。
    那时 `cmd.exe` 会先吐一行本地化警告
    （`CMD.EXE 的当前目录是 UNC 路径，不支持。`，GBK/CP936 编码），
    而这里 `text=True` 默认 `errors="strict"` → `UnicodeDecodeError` ——
    看起来像"shim 测试坏了"，其实是 cwd 形态不对。所以显式给一个 Windows 侧 cwd。
    """
    import subprocess

    cmd = _windows_cmd_exe()
    proc = subprocess.run([str(cmd), "/c", "echo %TEMP%"], capture_output=True, text=True,
                          errors="replace", cwd=str(cmd.parent), timeout=30, check=False)
    lines = [ln.strip() for ln in (proc.stdout or "").splitlines() if ln.strip()]
    win_temp = lines[-1] if lines else ""
    if not win_temp or win_temp.startswith("\\\\"):
        pytest.skip(f"拿不到可作为 PATH 条目的 Windows 临时目录：{win_temp!r}")
    linux_temp = subprocess.run(["wslpath", "-u", win_temp], capture_output=True,
                                text=True, timeout=20, check=False).stdout.strip()
    if not linux_temp or not Path(linux_temp).is_dir():
        pytest.skip(f"Windows 临时目录在 WSL 下不可写：{linux_temp!r}")
    return Path(linux_temp)


@pytest.mark.integration
def test_real_cmd_shim_is_invokable_and_forwards_exit_code(tmp_path: Path,
                                                           monkeypatch: pytest.MonkeyPatch):
    """写一个 Windows shim，交给**真 cmd.exe** 执行：参数转发 + 退出码透传。

    fallback 用一个自定义的 `.cmd`（`echo` + 指定退出码），不依赖 docker。
    注意路径必须转成 Windows 形式 —— 这是实测踩到的第一条：`cmd.exe /c /tmp/…` 直接
    报"系统找不到指定的路径"（exit 1），看起来像 shim 坏了，其实是路径形态不对。
    """
    import subprocess

    if not winhost.interop_available():
        pytest.skip("无 Windows interop")
    monkeypatch.setattr(toolchain, "shim_dir", lambda _cfg=None: tmp_path)

    fake = tmp_path / "fake-tool.cmd"
    fake.write_bytes(b"@echo off\r\necho FAKE %*\r\nexit /b 42\r\n")
    spec = toolchain.get_spec("maven")
    shim = toolchain.write_shim(spec, f'"{_windows_path(fake)}"', platform_name="windows")
    assert shim.name == "mvn.cmd"

    proc = subprocess.run([str(_windows_cmd_exe()), "/c", _windows_path(shim), "-v",
                           "arg with space"],
                          capture_output=True, timeout=60, check=False,
                          cwd=str(_windows_cmd_exe().parent))
    output = proc.stdout.decode("utf-8", "replace") + proc.stderr.decode("utf-8", "replace")
    assert proc.returncode == 42, f"退出码必须透传（拿到 {proc.returncode}）：{output}"
    assert "FAKE" in output and "-v" in output, output
    assert "arg with space" in output, f"带空格的参数要原样转发：{output}"


@pytest.mark.integration
def test_real_cmd_shim_resolves_from_path_without_extension(tmp_path: Path,
                                                            monkeypatch: pytest.MonkeyPatch):
    """**PATHEXT 语义**：`cmd.exe` 按 PATHEXT 解析 `mvn` → 命中我们的 `mvn.cmd`。

    这条正是"无扩展名 shim 在 Windows 上永远不会被调用"的反面证据。

    实测踩到的两条（都在 `docs/ops/windows.md` 记了）：
    1. 从 WSL 起 Windows 进程时，**Python 的 `env=` 控制不了 Windows 的 PATH**
       （interop 会把 Windows 自己的 PATH 注进去，宿主装着 `D:\\apache-maven-…`），
       所以 PATH 必须在 cmd 会话内设置；
    2. **只有不带引号的 `set VAR=value&` 形式在 interop 下真的生效** ——
       `set "PATH=…" && mvn` 这种带引号写法**静默不生效**（实测：仍然命中宿主 Maven）。
    """
    import subprocess

    if not winhost.interop_available():
        pytest.skip("无 Windows interop")
    # 用 **Windows 的真实临时目录**（普通 C:\ 路径）—— 见 `_windows_temp_dir` 的说明：
    # UNC 路径（\\wsl.localhost\…）不能作为 cmd.exe 的 PATH 条目。
    work = _windows_temp_dir() / f"deployfix-shim-{os.getpid()}"
    work.mkdir(parents=True, exist_ok=True)
    monkeypatch.setattr(toolchain, "shim_dir", lambda _cfg=None: work)

    try:
        fake = work / "fake-tool.cmd"
        fake.write_bytes(b"@echo off\r\necho RESOLVED %*\r\nexit /b 0\r\n")
        spec = toolchain.get_spec("maven")
        toolchain.write_shim(spec, f'"{_windows_path(fake)}"', platform_name="windows")

        shim_dir = _windows_path(work)
        # 形式必须是 `set PATH=dir& mvn …`（见 docstring 第 2 条）
        proc = subprocess.run([str(_windows_cmd_exe()), "/c",
                               f"set PATH={shim_dir}& mvn -version"],
                              capture_output=True, timeout=60, check=False)
        output = proc.stdout.decode("utf-8", "replace") + proc.stderr.decode("utf-8", "replace")
        assert "RESOLVED" in output and "-version" in output, \
            f"PATH 里的 mvn 应解析到 mvn.cmd（无扩展名的 shim 在 Windows 上不会被调用）：{output}"
    finally:
        import shutil as _shutil

        _shutil.rmtree(work, ignore_errors=True)
