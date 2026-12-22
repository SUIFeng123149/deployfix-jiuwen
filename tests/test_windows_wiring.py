"""P3 接线单测（v0.22.0）：`gc` 与 `env/fingerprint` 在 Windows 上走 `winhost`。

**为什么要这些测试**：平台适配的价值全在"调用点真的换过去了"。这里把
`winhost.native_windows()` 打成 True 并注入假实现，直接断言"Windows 分支被走到、
POSIX 分支没被走"——不依赖真 Windows 就能锁住接线。

另有一组对着**真 Windows**（interop）的验收在 `tests/test_winhost.py`。
"""

from __future__ import annotations

import signal
from pathlib import Path

import pytest

from deployfix import gc, winhost
from deployfix.env import fingerprint
from deployfix.verify import engine as ve


@pytest.fixture
def as_windows(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setattr(winhost, "native_windows", lambda: True)


# ── gc：pid 复用防护 + 终止（Windows 走 CIM/taskkill） ─────────────────────

def test_cmdline_first_uses_cim_on_windows(as_windows: None, monkeypatch: pytest.MonkeyPatch):
    monkeypatch.setattr(winhost, "process_command",
                        lambda pid: '"C:\\Program Files\\java\\bin\\java.exe" -jar app.jar')
    assert gc._cmdline_first(1234) == "C:\\Program Files\\java\\bin\\java.exe"


def test_cmdline_first_handles_unquoted_windows_path(as_windows: None,
                                                     monkeypatch: pytest.MonkeyPatch):
    monkeypatch.setattr(winhost, "process_command",
                        lambda pid: "C:\\Windows\\System32\\cmd.exe /c run.bat")
    assert gc._cmdline_first(1234) == "C:\\Windows\\System32\\cmd.exe"


def test_cmdline_first_handles_broken_quotes(as_windows: None,
                                             monkeypatch: pytest.MonkeyPatch):
    """只有开引号没有闭引号（脏数据）→ 返回去引号后的原串，不崩、不吞。"""
    monkeypatch.setattr(winhost, "process_command", lambda pid: '"C:\\odd path\\a.exe')
    assert gc._cmdline_first(1234) == "C:\\odd path\\a.exe"


def test_cmdline_first_returns_empty_when_cim_unavailable(as_windows: None,
                                                          monkeypatch: pytest.MonkeyPatch):
    """取不到命令行 → 空串（调用方据此**保守不杀**，绝不误杀）。"""
    monkeypatch.setattr(winhost, "process_command", lambda pid: "")
    assert gc._cmdline_first(1234) == ""


def test_kill_pids_skips_when_no_trusted_correspondence(as_windows: None,
                                                        monkeypatch: pytest.MonkeyPatch,
                                                        tmp_path: Path):
    """**核心纪律**：Windows 上同样不能凭"进程还在"就杀 —— 必须有 bg 日志对应。"""
    killed: list[int] = []
    monkeypatch.setattr(winhost, "pid_alive", lambda pid: True)
    monkeypatch.setattr(winhost, "process_command", lambda pid: "java.exe")
    monkeypatch.setattr(winhost, "kill_pid", lambda pid, **_k: killed.append(pid) or True)

    session_dir = tmp_path / "s1"
    (session_dir / "logs").mkdir(parents=True)
    result = gc.kill_pids([4242], session_dir)

    assert result == {4242: False}, "没有对应日志 → 跳过（防 pid 复用误杀）"
    assert killed == [], "绝不能真杀"


def test_kill_pids_kills_when_log_matches(as_windows: None, monkeypatch: pytest.MonkeyPatch,
                                          tmp_path: Path):
    killed: list[int] = []
    monkeypatch.setattr(winhost, "pid_alive", lambda pid: True)
    monkeypatch.setattr(winhost, "process_command", lambda pid: "java.exe")
    monkeypatch.setattr(winhost, "kill_pid", lambda pid, **_k: killed.append(pid) or True)

    session_dir = tmp_path / "s1"
    (session_dir / "logs").mkdir(parents=True)
    (session_dir / "logs" / "bg-java.exe-123.log").write_text("x", encoding="utf-8")

    assert gc.kill_pids([4242], session_dir) == {4242: True}
    assert killed == [4242]


def test_kill_pids_marks_dead_pid_as_done(as_windows: None, monkeypatch: pytest.MonkeyPatch):
    monkeypatch.setattr(winhost, "pid_alive", lambda pid: False)
    assert gc.kill_pids([99]) == {99: True}, "已经不在 = 目标达成"


def test_kill_pids_without_session_dir_still_kills(as_windows: None,
                                                   monkeypatch: pytest.MonkeyPatch):
    killed: list[int] = []
    monkeypatch.setattr(winhost, "pid_alive", lambda pid: True)
    monkeypatch.setattr(winhost, "kill_pid", lambda pid, **_k: killed.append(pid) or True)
    assert gc.kill_pids([7]) == {7: True} and killed == [7]


def test_kill_pids_posix_path_unchanged(monkeypatch: pytest.MonkeyPatch):
    """POSIX 分支保持原样（`os.kill`），不受 Windows 适配影响。"""
    calls: list[tuple] = []
    monkeypatch.setattr(winhost, "native_windows", lambda: False)
    monkeypatch.setattr(gc.os, "kill", lambda pid, sig: calls.append((pid, sig)))
    assert gc.kill_pids([555]) == {555: True}
    assert [pid for pid, _sig in calls] == [555, 555]


# ── fingerprint：端口与内存（Windows 走 winhost） ──────────────────────────

def test_ports_use_winhost_on_windows(as_windows: None, monkeypatch: pytest.MonkeyPatch):
    monkeypatch.setattr(winhost, "listen_ports", lambda: [135, 445, 8988])
    monkeypatch.setattr(fingerprint, "_capture",
                        lambda *_a, **_k: pytest.fail("Windows 上不该调用 ss"))
    assert fingerprint._ports_from_ss() == [135, 445, 8988]


def test_ports_use_ss_on_posix(monkeypatch: pytest.MonkeyPatch):
    monkeypatch.setattr(winhost, "native_windows", lambda: False)
    monkeypatch.setattr(fingerprint, "_capture",
                        lambda *_a, **_k: "LISTEN 0 128 0.0.0.0:22 0.0.0.0:*\n"
                                          "LISTEN 0 128 127.0.0.1:8988 0.0.0.0:*\n")
    assert fingerprint._ports_from_ss() == [22, 8988]


def test_ports_empty_when_ss_missing(monkeypatch: pytest.MonkeyPatch):
    monkeypatch.setattr(winhost, "native_windows", lambda: False)
    monkeypatch.setattr(fingerprint, "_capture", lambda *_a, **_k: None)
    assert fingerprint._ports_from_ss() == []


def test_free_mem_uses_winhost_on_windows(as_windows: None, monkeypatch: pytest.MonkeyPatch):
    monkeypatch.setattr(winhost, "memory_mb", lambda: (32448, 15065))
    assert fingerprint._free_mem_mb() == 15065


def test_free_mem_none_when_windows_unavailable(as_windows: None,
                                                monkeypatch: pytest.MonkeyPatch):
    monkeypatch.setattr(winhost, "memory_mb", lambda: (None, None))
    assert fingerprint._free_mem_mb() is None, "取不到就是 None（不编造）"


def test_free_mem_posix_reads_proc(monkeypatch: pytest.MonkeyPatch):
    monkeypatch.setattr(winhost, "native_windows", lambda: False)
    real_open = open

    def fake_open(path, *args, **kwargs):
        if str(path) == "/proc/meminfo":
            import io

            return io.StringIO("MemTotal:       16000000 kB\nMemAvailable:    8000000 kB\n")
        return real_open(path, *args, **kwargs)

    monkeypatch.setattr("builtins.open", fake_open)
    assert fingerprint._free_mem_mb() == 8000000 // 1024


# ── engine / verify：进程存活与信号（Windows 不能走 os.kill） ──────────────
# **真机实测的 bug（v0.24.0）**：在真 Windows 上双击客户端产物，**第二次启动必崩**：
#   OSError: [WinError 87] 参数错误  ← engine._pid_alive 里的 os.kill(pid, 0)
#   SystemError: <built-in function kill> returned a result with an exception set
# `os.kill` 在 Windows 上只支持 CTRL_C_EVENT/CTRL_BREAK_EVENT，传 0 直接报错。
# 这条路径首次启动走不到（engine.json 还不存在），所以只有"启动第二次"才炸。

def test_engine_pid_alive_uses_winhost_on_windows(as_windows: None,
                                                  monkeypatch: pytest.MonkeyPatch):
    from deployfix import engine

    asked: list[int] = []
    monkeypatch.setattr(winhost, "pid_alive", lambda pid: asked.append(pid) or pid == 4)
    monkeypatch.setattr(engine.os, "kill",
                        lambda *_a: pytest.fail("Windows 上不该调用 os.kill（WinError 87）"))
    assert engine._pid_alive(4) is True
    assert engine._pid_alive(99) is False
    assert asked == [4, 99]


def test_engine_pid_alive_rejects_nonpositive_without_probe(as_windows: None):
    from deployfix import engine

    assert engine._pid_alive(0) is False
    assert engine._pid_alive(-1) is False


def test_engine_pid_alive_posix_path_unchanged(monkeypatch: pytest.MonkeyPatch):
    """POSIX 仍走 `os.kill(pid, 0)` + 僵尸判定（不能为了 Windows 改掉 Linux 的语义）。"""
    from deployfix import engine

    monkeypatch.setattr(winhost, "native_windows", lambda: False)
    monkeypatch.setattr(engine.os, "kill", lambda pid, sig: None)
    assert engine._pid_alive(1234) is True


def test_engine_signal_pid_uses_taskkill_on_windows(as_windows: None,
                                                    monkeypatch: pytest.MonkeyPatch):
    from deployfix import engine

    killed: list[tuple[int, bool]] = []
    monkeypatch.setattr(winhost, "kill_pid",
                        lambda pid, *, force=True, **_k: killed.append((pid, force)) or True)
    monkeypatch.setattr(engine.os, "kill",
                        lambda *_a: pytest.fail("Windows 上不该调用 os.kill"))
    engine._signal_pid(4321, signal.SIGTERM)
    engine._signal_pid(4322, signal.SIGKILL)
    assert killed == [(4321, False), (4322, True)]


def test_engine_signal_pid_posix_uses_os_kill(monkeypatch: pytest.MonkeyPatch):
    from deployfix import engine

    sent: list[tuple[int, int]] = []
    monkeypatch.setattr(winhost, "native_windows", lambda: False)
    monkeypatch.setattr(engine.os, "kill", lambda pid, sig: sent.append((pid, sig)))
    engine._signal_pid(777, signal.SIGTERM)
    assert sent == [(777, signal.SIGTERM)]


def test_verify_engine_pid_alive_uses_winhost_on_windows(as_windows: None,
                                                         monkeypatch: pytest.MonkeyPatch):
    """local 形态的"进程侧验证"在 Windows 上也必须给出正确答案（否则验证失真）。"""
    monkeypatch.setattr(winhost, "pid_alive", lambda pid: pid == 555)
    assert ve._pid_alive(555) is True
    assert ve._pid_alive(556) is False


def test_verify_engine_pid_alive_posix_path(monkeypatch: pytest.MonkeyPatch):
    """POSIX 分支照旧（给一个几乎不可能存在的 pid → False，且不抛）。"""
    monkeypatch.setattr(winhost, "native_windows", lambda: False)
    assert ve._pid_alive(999_999) is False


def test_source_guard_no_bare_os_kill_zero_outside_platform_layer():
    """**源码守卫**：`os.kill(pid, 0)` 这种"POSIX 存活探测"不该出现在**平台无关**的模块里。

    规则：模块里只要出现 `winhost`（说明它已经按平台分支了）就豁免；
    否则一旦有人在纯业务模块里写 `os.kill(pid, 0)`，Windows 上就是 WinError 87（实测崩过）。
    """
    import re

    root = Path(__file__).resolve().parents[1] / "python-reference" / "src" / "deployfix"
    pattern = re.compile(r"os\.kill\([^)]*,\s*0\s*\)")
    offenders: list[str] = []
    for path in sorted(root.rglob("*.py")):
        if "__pycache__" in path.parts or path.name == "winhost.py":
            continue                              # winhost 就是平台层本身（POSIX 分支在这）
        text = path.read_text(encoding="utf-8")
        if "winhost" in text:                     # 已按平台分支 → 豁免（gc/engine/verify/…）
            continue
        for index, line in enumerate(text.splitlines(), 1):
            stripped = line.strip()
            if stripped.startswith("#") or pattern.search(line) is None:
                continue
            offenders.append(f"{path.relative_to(root.parent.parent)}:{index}: {stripped}")
    assert not offenders, ("`os.kill(pid, 0)` 在 Windows 上会抛 WinError 87（不是存活探测）；"
                           "请改用 deployfix.winhost.pid_alive：\n" + "\n".join(offenders))


def test_platform_aware_modules_actually_have_the_branch():
    """上面那条守卫靠"文件里提到 winhost"豁免 —— 这里保证被豁免的模块**真的**有平台分支。"""
    root = Path(__file__).resolve().parents[1] / "python-reference" / "src" / "deployfix"
    for name in ("engine.py", "gc.py", "verify/engine.py", "env/fingerprint.py",
                 "eval_runner.py", "toolchain.py"):
        text = (root / name).read_text(encoding="utf-8")
        assert "winhost" in text, f"{name} 应当按平台分支（走 winhost），实际没有"
        assert "native_windows" in text or "host_os" in text, \
            f"{name} 提到 winhost 但没有平台判定调用"


# ── capabilities / summarize 集成（能力表要能报告 Windows 宿主） ──────────

def test_winhost_summarize_reports_windows_state():
    info = winhost.summarize()
    assert info["native_windows"] is False or info["native_windows"] is True
    assert info["wsl_interop"] is True or info["wsl_interop"] is False
    assert isinstance(info["tools"], dict) and len(info["tools"]) == 6


# ── v0.56.7：一闪而过的弹窗（用户报的）─────────────────────────────────────
def test_hidden_console_enabled_by_default(monkeypatch):
    """**默认要分配**隐藏控制台（v0.56.10 回滚 v0.56.7 的错误决定）。

    审计证据：26 个模块里 20+ 个 spawn 点没有 `hidden_kwargs()`（env/fingerprint、
    preflight/selfcheck、verify/engine、checker、toolchain、remote、secrets_store…），
    而这些在启动/体检时高频执行 → 关掉兜底就会「频繁闪控制台」（用户报的）。
    代价是启动时 AllocConsole 闪一次（先画后藏）—— 这个取舍是刻意选的。
    """
    from deployfix import winhost

    monkeypatch.setenv("DEPLOYFIX_NO_HIDDEN_CONSOLE", "1")
    assert winhost.ensure_hidden_console() is False, "诊断开关应能关掉兜底"
    monkeypatch.delenv("DEPLOYFIX_NO_HIDDEN_CONSOLE", raising=False)
    src = __import__("pathlib").Path(winhost.__file__).read_text(encoding="utf-8")
    assert "DEPLOYFIX_NO_HIDDEN_CONSOLE" in src, "开关名要写进实现"
    assert "DEPLOYFIX_HIDDEN_CONSOLE" not in src, "旧 opt-in 开关要清掉，避免两套语义"


def test_child_processes_still_suppress_windows():
    """回归底线：子进程"别开窗口"的能力不能因为上面这条而丢。"""
    from deployfix.proc import CREATE_NO_WINDOW, hidden_kwargs

    assert CREATE_NO_WINDOW == 0x08000000
    import os as _os

    if _os.name == "nt":                             # pragma: no cover - 真机 Windows
        assert hidden_kwargs().get("creationflags") == CREATE_NO_WINDOW
