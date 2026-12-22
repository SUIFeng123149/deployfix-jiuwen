"""Windows 宿主适配层单测（v0.22.0 / P3）：解析器 + 真 Windows 路径（interop 验收）。

两类证据：

1. **解析器**：喂**真样本**（本机 Windows 11 中文版实测抓下来的原文，含 GBK 中文与
   本地化表头）—— 解析逻辑不靠猜格式；
2. **Windows 代码路径**：把 `is_windows()` 打成 True，**经 WSL interop 真执行**
   `tasklist.exe`/`netstat.exe`/`sc.exe`/PowerShell —— 这是"没有 WSL 的 Windows 上能不能跑"
   在当前环境下能得到的最强证据（`@pytest.mark.integration`；无 interop 自动跳过）。
"""

from __future__ import annotations

import sys
from pathlib import Path

import pytest

from deployfix import winhost as w


def _fake_os(name: str = "nt"):
    """除 `name` 外与真实 os 完全一样的 shim。

    v0.56.27：原来这些用例直接 `monkeypatch.setattr(proc.os, "name", ...)` —— `proc.os` 就是
    **全局 os 模块**，补丁期间 pytest 自己看到的 `os.name` 也跟着变，会选到 `WindowsPath`，
    于是会话收尾清理临时目录时 `INTERNALERROR`（收集 1893 项只跑了 1862 项）。
    改成替换**被测模块里的引用**：真实 os 一字不动。
    """
    import os as _os
    import types

    return types.SimpleNamespace(**{**vars(_os), "name": name})

# ── 真样本（本机 Windows 11 家庭中文版实测；GBK 已由 proc.decode_output 解成中文）───
_TASKLIST_CSV = '''"System Idle Process","0","Services","0","8 K"
"System","4","Services","0","148 K"
"Secure System","300","Services","0","76,840 K"
"Registry","336","Services","0","53,592 K"
'''

_TASKLIST_EMPTY = "信息: 没有运行的任务匹配指定标准。\r\n"

_NETSTAT = """
活动连接

  协议  本地地址          外部地址        状态           PID
  TCP    0.0.0.0:135            0.0.0.0:0              LISTENING       2064
  TCP    0.0.0.0:445            0.0.0.0:0              LISTENING       4
  TCP    0.0.0.0:902            0.0.0.0:0              LISTENING       8552
  TCP    127.0.0.1:8988         0.0.0.0:0              LISTENING       12345
  TCP    [::]:135               [::]:0                 LISTENING       2064
  TCP    [fe80::1%23]:1900      *:*                    LISTENING       12612
  UDP    [fe80::1%23]:1900      *:*                                    12612
  TCP    127.0.0.1:52345        127.0.0.1:8988         ESTABLISHED     999
  TCP    0.0.0.0:49664          0.0.0.0:0              TIME_WAIT       0
"""

_SC_QUERY_RUNNING = """
SERVICE_NAME: wuauserv
        TYPE               : 30  WIN32
        STATE              : 4  RUNNING
        WIN32_EXIT_CODE    : 0  (0x0)
"""

_SC_QUERY_STOPPED = "SERVICE_NAME: wuauserv \r\n        STATE              : 1  STOPPED \r\n"

_SC_QUERY_MISSING = ("[SC] EnumQueryServicesStatus:OpenService 失败 1060:\r\n\r\n"
                     "指定的服务未安装。\r\n")

_CIM_OS = ('{"Caption":"Microsoft Windows 11 家庭中文版","Version":"10.0.22631",'
           '"TotalVisibleMemorySize":33227292,"FreePhysicalMemory":16465920,'
           '"BuildNumber":"22631"}')


# ── 平台判定 ───────────────────────────────────────────────────────────────

def test_host_os_values():
    assert w.host_os() in {"windows", "linux", "darwin"}


def test_is_windows_false_on_linux():
    if w.is_windows():                                  # pragma: no cover - 在 Windows 上跑时跳过
        pytest.skip("在 Windows 上运行")
    assert w.host_os() == "linux"


def test_windows_exe_none_for_unknown_tool():
    assert w.windows_exe("notepad") is None, "只认白名单里的 Windows 工具（避免误调）"


def test_windows_exe_prefers_dot_exe_under_interop():
    """**回归（v0.22.0 实测 bug）**：interop 下必须只认 `.exe`。

    裸名在 WSL 里会命中同名 Linux 程序（`/usr/bin/netstat`）—— 它的状态词是 `LISTEN`
    而不是 `LISTENING`，一解析就是 0 行，看起来像"Windows 上没有任何监听端口"。
    """
    if not w.interop_available() or w.native_windows():
        pytest.skip("需要 WSL interop 且非原生 Windows")
    resolved = w.windows_exe("netstat")
    assert resolved and resolved.lower().endswith(".exe"), \
        f"interop 下不能命中 Linux 的同名程序：{resolved}"
    assert "system32" in resolved.lower() or "windows" in resolved.lower(), resolved


def test_windows_exe_resolves_tasklist_when_interop():
    if not w.interop_available():
        pytest.skip("无 interop")
    found = w.windows_exe("tasklist")
    assert found and found.lower().endswith("tasklist.exe")


# ── 解析器（真样本） ───────────────────────────────────────────────────────

def test_parse_tasklist_csv_real_sample():
    rows = w.parse_tasklist_csv(_TASKLIST_CSV)
    assert [row["name"] for row in rows] == ["System Idle Process", "System",
                                             "Secure System", "Registry"]
    assert rows[1]["pid"] == 4 and rows[1]["session"] == "Services"
    assert rows[2]["mem"] == "76,840 K"


def test_parse_tasklist_csv_ignores_header_and_garbage():
    text = '映像名称,PID,会话名,会话#,内存使用\n不是 CSV 行\n\n"x","y","z","w","v"\n'
    assert w.parse_tasklist_csv(text) == []


def test_parse_tasklist_table_real_samples():
    alive = ("System                           4 Services                   0     "
             "148 K\n")
    assert [row["pid"] for row in w.parse_tasklist_table(alive)] == [4]
    assert w.parse_tasklist_table(_TASKLIST_EMPTY) == [], "中文『没有任务』提示不能解析成进程"


def test_netstat_only_listening_rows():
    rows = w.parse_netstat_ano(_NETSTAT)
    assert [row["port"] for row in rows] == [135, 445, 902, 8988, 135, 1900]
    assert rows[0] == {"proto": "TCP", "local": "0.0.0.0:135", "port": 135, "pid": 2064}
    assert rows[-1]["pid"] == 12612, "IPv6 行（[::] / %zone）也要认"
    protocols = {row["proto"] for row in rows}
    assert "UDP" not in protocols, "只取 LISTENING（UDP 行没有状态列）"


def test_netstat_ignores_established_and_time_wait():
    rows = w.parse_netstat_ano(_NETSTAT)
    ports = [row["port"] for row in rows]
    assert 52345 not in ports, "ESTABLISHED 不是监听"
    assert 49664 not in ports, "TIME_WAIT 不是监听"


def test_netstat_empty_or_localized_header():
    assert w.parse_netstat_ano("") == []
    assert w.parse_netstat_ano("活动连接\n\n  协议  本地地址  外部地址  状态  PID\n") == []


def test_netstat_does_not_confuse_linux_listen_word():
    """Linux netstat 用 `LISTEN`（没有 ING）：**不能**被当成 Windows 输出解析。"""
    linux_style = "tcp  0  0 0.0.0.0:22  0.0.0.0:*  LISTEN  1234/sshd\n"
    assert w.parse_netstat_ano(linux_style) == []


def test_parse_sc_query_running_and_stopped():
    running = w.parse_sc_query(_SC_QUERY_RUNNING)
    assert running["exists"] is True and running["state"] == "RUNNING"
    assert running["raw_state"] == "4"
    stopped = w.parse_sc_query(_SC_QUERY_STOPPED)
    assert stopped["exists"] is True and stopped["state"] == "STOPPED"


def test_parse_sc_query_not_installed():
    missing = w.parse_sc_query(_SC_QUERY_MISSING)
    assert missing["exists"] is False and missing["state"] == "NOT_INSTALLED"
    assert "未安装" in missing["raw"], "原始输出要留着（排查时有用）"


def test_parse_cim_json():
    data = w.parse_cim_json(_CIM_OS)
    assert data["BuildNumber"] == "22631" and data["TotalVisibleMemorySize"] == 33227292
    assert w.parse_cim_json("") == {}
    assert w.parse_cim_json("不是 JSON") == {}
    assert w.parse_cim_json("[1,2,3]") == {}, "数组不是我们要的形状"


# ── 真 Windows 路径（interop） ─────────────────────────────────────────────

@pytest.fixture
def as_windows(monkeypatch: pytest.MonkeyPatch) -> None:
    """把平台判定打成 Windows（interop 下真执行 Windows 命令）。"""
    if not w.interop_available():
        pytest.skip("本环境没有 Windows interop（非 WSL 或未启用）")
    monkeypatch.setattr(w, "is_windows", lambda: True)


@pytest.mark.integration
def test_real_windows_os_caption(as_windows: None):
    info = w.os_caption()
    assert info["caption"].startswith("Microsoft Windows"), info
    assert info["version"].startswith("10.") and info["build"].isdigit()


@pytest.mark.integration
def test_real_windows_memory(as_windows: None):
    total, free = w.memory_mb()
    assert total and total > 1024, f"总内存应 > 1GB：{total}"
    assert free is not None and 0 < free <= total


@pytest.mark.integration
def test_real_windows_pid_alive(as_windows: None):
    assert w.pid_alive(4) is True, "Windows 的 System 进程（pid 4）必须存在"
    assert w.pid_alive(0) is False
    assert w.pid_alive(999_999) is False


@pytest.mark.integration
def test_real_windows_listeners(as_windows: None):
    """真 `netstat -ano`：能解析出监听端口，且能拿到归属进程（Windows 独有信息）。"""
    rows = w.listeners_with_pid()
    assert rows, "真 Windows 上必须能列出监听端口（interop 抖动时重试 TCP-only）"
    assert {row["proto"] for row in rows} <= {"TCP", "TCPv6"}
    assert all(row["pid"] >= 0 for row in rows)
    ports = w.listen_ports()
    assert ports == sorted({row["port"] for row in rows})
    assert 445 in ports or 135 in ports, f"Windows 的 135/445 应当在其中：{ports[:15]}"


@pytest.mark.integration
def test_real_windows_service_state(as_windows: None):
    state = w.service_state("wuauserv")
    assert state["exists"] is True
    assert state["state"] in {"RUNNING", "STOPPED", "START_PENDING", "STOP_PENDING"}, state
    missing = w.service_state("deployfix-not-exist-xyz")
    assert missing["exists"] is False


@pytest.mark.integration
def test_real_windows_process_command(as_windows: None):
    """`process_command` 用于 pid 复用防护：拿不到就必须是空串（保守跳过），不能编造。"""
    command = w.process_command(4)                      # System 进程没有命令行
    assert command == "", f"System 进程不该有命令行：{command!r}"
    assert w.process_command(999_999) == ""


@pytest.mark.integration
def test_real_windows_kill_pid_on_own_child(as_windows: None):
    """真杀一个 Windows 进程。

    注意：从 WSL 用 `Popen(["cmd.exe", ...])` 拿到的是**Linux 侧 pid**（interop 中间进程），
    `tasklist` 里看不到 —— 所以这里直接从 **Windows 的 system32** 起 `PING.EXE`，
    再从 `tasklist` 按镜像名取**真 Windows PID**（这才是引擎会在 Windows 上处理的 pid）。
    """
    import subprocess
    import time

    tasklist = w.windows_exe("tasklist")
    if not tasklist:
        pytest.skip("找不到 Windows tasklist.exe")
    ping = str(Path(tasklist).parent / "PING.EXE")
    if not Path(ping).is_file():
        pytest.skip(f"找不到 Windows ping：{ping}")

    subprocess.Popen([ping, "-n", "90", "127.0.0.1"],
                     stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    pid = None
    deadline = time.monotonic() + 20
    while time.monotonic() < deadline:
        _code, output = w.run_windows(["tasklist", "/FI", "IMAGENAME eq PING.EXE",
                                       "/FO", "CSV", "/NH"], timeout=20)
        rows = [row for row in w.parse_tasklist_csv(output) if row["name"].upper() == "PING.EXE"]
        if rows:
            pid = rows[0]["pid"]
            break
        time.sleep(0.5)
    if pid is None:
        pytest.skip("interop 下没能起出可观测的 Windows 进程（环境限制，不是代码问题）")

    try:
        assert w.pid_alive(pid) is True
        assert w.kill_pid(pid, force=True) is True
        assert w.pid_alive(pid) is False
    finally:
        w.run_windows(["taskkill", "/IM", "PING.EXE", "/F"], timeout=20)


# ── 换行修正（Windows 上 .cmd 必须 CRLF） ─────────────────────────────────

def test_enable_crlf_safe_scripts(tmp_path: Path):
    sh = tmp_path / "run.sh"
    sh.write_bytes(b"#!/bin/sh\necho a\necho b\n")
    cmd = tmp_path / "run.cmd"
    cmd.write_bytes(b"@echo off\necho a\n")
    ps1 = tmp_path / "run.ps1"
    ps1.write_bytes(b"Write-Host a\r\n")

    fixed = w.enable_crlf_safe_scripts([sh, cmd, ps1])
    assert sh.read_bytes() == b"#!/bin/sh\necho a\necho b\n", "POSIX 脚本保持 LF"
    assert cmd.read_bytes() == b"@echo off\r\necho a\r\n", ".cmd 必须 CRLF（cmd.exe 按 CRLF 断行）"
    assert ps1.read_bytes() == b"Write-Host a\r\n", ".ps1 保持 CRLF"
    assert set(fixed) == {cmd}


def test_enable_crlf_safe_scripts_idempotent(tmp_path: Path):
    cmd = tmp_path / "a.cmd"
    cmd.write_bytes(b"@echo off\r\necho ok\r\n")
    assert w.enable_crlf_safe_scripts([cmd]) == []
    assert cmd.read_bytes() == b"@echo off\r\necho ok\r\n"


def test_enable_crlf_safe_scripts_skips_missing(tmp_path: Path):
    assert w.enable_crlf_safe_scripts([tmp_path / "没有这个文件"]) == []


# ── 降级纪律（绝不抛、绝不编造） ───────────────────────────────────────────

def test_api_never_raises_without_windows_tools(monkeypatch: pytest.MonkeyPatch):
    monkeypatch.setattr(w, "windows_exe", lambda _name: None)
    monkeypatch.setattr(w, "is_windows", lambda: True)
    assert w.pid_alive(4) is False
    assert w.process_command(4) == ""
    assert w.listen_ports() == [] and w.listeners_with_pid() == []
    assert w.service_state("x")["exists"] is False
    assert w.memory_mb() == (None, None)
    assert w.os_caption() == {"caption": "", "version": "", "build": ""}


def test_run_windows_returns_minus_one_without_tool(monkeypatch: pytest.MonkeyPatch):
    monkeypatch.setattr(w, "windows_exe", lambda _name: None)
    assert w.run_windows(["tasklist", "/NH"]) == (-1, "")


def test_run_windows_survives_timeout(monkeypatch: pytest.MonkeyPatch):
    """命令超时 → `(-1, "")`（当成"拿不到"），不能把异常抛给调用方。"""
    import subprocess

    def boom(*_a, **_k):
        raise subprocess.TimeoutExpired(cmd="tasklist", timeout=1)

    monkeypatch.setattr(w, "run_text", boom)
    monkeypatch.setattr(w, "windows_exe", lambda _name: "/usr/bin/true")
    assert w.run_windows(["tasklist", "/NH"]) == (-1, "")


def test_summarize_shape():
    info = w.summarize()
    assert set(info) == {"os", "native_windows", "wsl_interop", "tools", "memory_mb", "system"}
    assert set(info["tools"]) == {"tasklist", "netstat", "sc", "taskkill", "powershell", "wmic"}
    assert set(info["memory_mb"]) == {"total", "free"}


# ── GUI 窗口：被 STARTUPINFO 藏起来的窗口要显出来（v0.26.0 真机故障） ─────────

def _win(hwnd=100, pid=7, cls="WindowsForms10.Window.8.app.0.x", title="妙手（DeployFix）",
         visible=False) -> dict:
    return {"hwnd": hwnd, "pid": pid, "cls": cls, "title": title, "visible": visible}


def _no_windows() -> list:
    """"枚举不到任何窗口"（比 `lambda: []` 好读，也不要 ruff 的 `list` 缩写）。"""
    return []


def test_show_hidden_gui_window_shows_hidden_own_window():
    """**回归**：`.vbs` 用 `WshShell.Run(cmd, 0, ...)` 拉起时窗口是隐形的 → 必须显出来。"""
    shown: list[int] = []
    result = w.show_hidden_gui_window(pid=7, title="妙手（DeployFix）", timeout=1,
                                      enumerate_windows=lambda: [_win(hwnd=42, pid=7)],
                                      show_window=lambda hwnd: shown.append(hwnd) or True,
                                      sleep=lambda _s: None)
    assert result == "shown"
    assert shown == [42], "隐藏的自家窗口要 ShowWindow"


def test_show_hidden_gui_window_leaves_visible_window_alone():
    """窗口本来就可见（直接启动的正路）→ 什么都不做，**不许抢焦点**。"""
    called: list[int] = []
    result = w.show_hidden_gui_window(pid=7, title="妙手（DeployFix）", timeout=1,
                                      enumerate_windows=lambda: [_win(pid=7, visible=True)],
                                      show_window=lambda hwnd: called.append(hwnd) or True,
                                      sleep=lambda _s: None)
    assert result == "visible" and called == []


def test_show_hidden_gui_window_ignores_other_processes_and_classes():
    """别的进程的窗口、别的窗口类（IME/控制台/WebView2 内部窗口）都不许碰。"""
    rows = [_win(hwnd=1, pid=999),                                   # 别的进程
            _win(hwnd=2, pid=7, cls="ConsoleWindowClass"),           # 控制台
            _win(hwnd=3, pid=7, cls="Chrome_WidgetWin_1"),           # WebView2 内部窗口
            _win(hwnd=4, pid=7, title="别的标题")]
    called: list[int] = []
    result = w.show_hidden_gui_window(pid=7, title="妙手（DeployFix）", timeout=0,
                                      enumerate_windows=lambda: rows,
                                      show_window=lambda hwnd: called.append(hwnd) or True,
                                      sleep=lambda _s: None)
    assert result == "no-window" and called == []


def test_show_hidden_gui_window_waits_then_gives_up():
    """窗口还没建出来（比如降级去浏览器了）→ 轮询到 timeout 就返回，"绝不抛"。"""
    ticks = {"n": 0}

    def clock() -> float:
        ticks["n"] += 1
        return float(ticks["n"])                                  # 每次问时间都往前走

    result = w.show_hidden_gui_window(pid=7, timeout=2.0, interval=0.01,
                                      enumerate_windows=_no_windows,
                                      show_window=lambda _h: True,
                                      sleep=lambda _s: None, clock=clock)
    assert result == "no-window"


def test_show_hidden_gui_window_unsupported_off_windows():
    """非原生 Windows（WSL / Linux / macOS）：明确说"做不到"，不去动别的平台的窗口。"""
    if w.native_windows():                                        # 真 Windows 上无从"不支持"
        pytest.skip("原生 Windows 上该分支不存在")
    assert w.show_hidden_gui_window(pid=7) == "unsupported"
    assert w._enum_windows() == []


def test_show_window_failure_is_reported_not_raised():
    result = w.show_hidden_gui_window(pid=7, timeout=0, enumerate_windows=lambda: [_win(pid=7)],
                                      show_window=lambda _h: False, sleep=lambda _s: None)
    assert result == "no-window"


@pytest.mark.integration
def test_enum_windows_on_real_windows_finds_something():
    """真机：枚举要能跑通（拿得到至少一个窗口，且字段齐全）。无 Windows 时自动跳过。"""
    if not w.native_windows():
        pytest.skip("需要原生 Windows（WSL interop 下是另一个桌面的窗口）")
    rows = w._enum_windows()
    assert rows, "真 Windows 上至少该枚举出若干顶层窗口"
    assert {"hwnd", "pid", "cls", "title", "visible"} <= set(rows[0])


# ── v0.39.0：窗口版产物"终端一直闪"（控制台子进程各自弹窗） ──────────────────
#
# 现场（用户报的）：双击 `DeployFix.exe`（PyInstaller console=False，自己没有控制台）→
# 终端窗口反复闪、客户端出来了还闪。采样器查到闪窗宿主是 Windows Terminal：
# 每次 `tasklist`/`netstat`/`sc`/`powershell` 探测都会新建一个控制台窗口，而探测在轮询里。
# 修法：给父进程分一个**隐藏**控制台，子进程继承它 → 谁都不弹窗。

def test_ensure_hidden_console_is_noop_off_windows(monkeypatch: pytest.MonkeyPatch):
    monkeypatch.setattr(w, "os", _fake_os("posix"))
    assert w.ensure_hidden_console() is False


def test_ensure_hidden_console_leaves_existing_console_alone(monkeypatch: pytest.MonkeyPatch):
    """已经有控制台（命令行里跑）→ **什么都不做**：抢占用户的控制台是坏事。"""
    alloc: list[str] = []

    class _Kernel:
        def GetConsoleWindow(self):
            return 4242                                  # 已经有窗口句柄

        def AllocConsole(self):
            alloc.append("called")
            return 1

    class _Ctypes:
        @staticmethod
        def WinDLL(name, **_kw):
            return _Kernel()

    monkeypatch.setattr(w, "os", _fake_os("nt"))
    monkeypatch.setitem(sys.modules, "ctypes", _Ctypes)
    assert w.ensure_hidden_console() is False
    assert alloc == [], "不该再分配一个控制台"


def test_ensure_hidden_console_allocates_then_hides(monkeypatch: pytest.MonkeyPatch):
    """没有控制台 → 分配一个，并**立刻隐藏它的窗口**（SW_HIDE=0）。"""
    state: dict = {"hwnd": 0}
    shown: list[tuple] = []

    class _Kernel:
        def GetConsoleWindow(self):
            return state["hwnd"]

        def AllocConsole(self):
            state["hwnd"] = 777
            return 1

    class _User:
        def ShowWindow(self, hwnd, cmd):
            shown.append((hwnd, cmd))
            return 1

    class _Ctypes:
        @staticmethod
        def WinDLL(name, **_kw):
            return _Kernel() if "kernel32" in name else _User()

    monkeypatch.setattr(w, "os", _fake_os("nt"))
    monkeypatch.setitem(sys.modules, "ctypes", _Ctypes)
    assert w.ensure_hidden_console() is True
    assert shown == [(777, 0)], "必须把新控制台窗口隐藏起来"


def test_ensure_hidden_console_never_raises(monkeypatch: pytest.MonkeyPatch):
    """体验修复不许把启动搞崩：ctypes 出任何问题都当"没做成"。"""
    class _Boom:
        @staticmethod
        def WinDLL(*_a, **_kw):
            raise OSError("no win32 here")

    monkeypatch.setattr(w, "os", _fake_os("nt"))
    monkeypatch.setitem(sys.modules, "ctypes", _Boom)
    assert w.ensure_hidden_console() is False


def test_hidden_console_is_installed_on_both_start_paths():
    """源码守卫：**客户端壳**与**引擎拉起**两条路都要先把隐藏控制台装好。

    漏掉任一条，对应那条路上的探测子进程就还会弹窗（客户端一条、引擎一条，各闪各的）。
    """
    root = Path(w.__file__).resolve().parent
    for name in ("client.py", "engine.py"):
        source = (root / name).read_text(encoding="utf-8")
        assert "ensure_hidden_console()" in source, f"{name} 没装隐藏控制台（会闪窗）"
    proc_source = (root / "proc.py").read_text(encoding="utf-8")
    assert "CREATE_NO_WINDOW" in proc_source, "proc.run_text 的隐藏窗口标志没了"


def test_console_state_reports_off_windows(monkeypatch: pytest.MonkeyPatch):
    """非 Windows：如实说"没有控制台这回事"（`platform` 字段能看出来）。"""
    monkeypatch.setattr(w, "os", _fake_os("posix"))
    state = w.console_state()
    assert state["has_console"] is False and state["platform"] == "posix"


def test_console_state_reports_handle_and_visibility(monkeypatch: pytest.MonkeyPatch):
    """Windows：把"有没有控制台""那个窗口可不可见"直接报出来（诊断用，不猜）。"""
    class _Kernel:
        def GetConsoleWindow(self):
            return 999

    class _User:
        def IsWindowVisible(self, _hwnd):
            return 1

    class _Ctypes:
        @staticmethod
        def WinDLL(name, **_kw):
            return _Kernel() if "kernel32" in name else _User()

    monkeypatch.setattr(w, "os", _fake_os("nt"))
    monkeypatch.setitem(sys.modules, "ctypes", _Ctypes)
    state = w.console_state()
    assert state["has_console"] is True and state["window_visible"] is True


def test_console_state_survives_ctypes_failure(monkeypatch: pytest.MonkeyPatch):
    class _Boom:
        @staticmethod
        def WinDLL(*_a, **_kw):
            raise OSError("nope")

    monkeypatch.setattr(w, "os", _fake_os("nt"))
    monkeypatch.setitem(sys.modules, "ctypes", _Boom)
    assert w.console_state()["has_console"] is False        # 不抛


def test_engine_serve_also_installs_hidden_console():
    """**引擎自己也要装**（v0.39.1）：它可能被旧版客户端拉起、被手工启动，
    继承不到客户端那个隐藏控制台 —— 那样它每探测一次就弹一个终端窗口
    （用户报的"点环境立即自检也闪"就是这么来的）。"""
    from deployfix import engine

    source = Path(engine.__file__).read_text(encoding="utf-8")
    serve = source[source.index("def serve("):]
    assert "ensure_hidden_console()" in serve, "engine.serve 必须自己装隐藏控制台"
