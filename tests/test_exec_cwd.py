"""exec_command 的 cwd 解析单测（真实项目子目录布局）。"""

from __future__ import annotations

from deployfix.models import EnvFingerprint, ProjectProfile
from deployfix.tools import ToolContext, build_default_registry


def _ctx(tmp_path):
    project = tmp_path / "project"
    (project / "backend").mkdir(parents=True)
    return ToolContext(
        project=ProjectProfile(root=project),
        env=EnvFingerprint(),
        session_dir=tmp_path / "s",
        config={"approval": {"tier0": "auto", "tier1": "auto",
                             "tier2": "confirm-always", "tier3": "danger"},
                "agent": {"command_timeout_s": 30}},
    )


def test_relative_cwd_resolves_against_project_root(tmp_path):
    ctx = _ctx(tmp_path)
    result = build_default_registry().execute(
        "exec_command", {"argv": ["pwd"], "justification": "验证 cwd", "cwd": "backend"}, ctx)
    assert result.ok
    assert result.output.strip().endswith("/project/backend")


def test_absolute_cwd_within_project_ok(tmp_path):
    ctx = _ctx(tmp_path)
    result = build_default_registry().execute(
        "exec_command", {"argv": ["pwd"], "justification": "验证 cwd",
                         "cwd": str(ctx.project.root / "backend")}, ctx)
    assert result.ok


def test_cwd_escape_blocked(tmp_path):
    ctx = _ctx(tmp_path)
    result = build_default_registry().execute(
        "exec_command", {"argv": ["pwd"], "justification": "越界尝试",
                         "cwd": "/tmp"}, ctx)
    assert not result.ok
    assert "越界" in result.output


def test_cwd_escape_rejected_before_approval(tmp_path):
    """越界必须在审批之前判定：用户不应先收到弹窗、批准后才被告知越界。"""
    ctx = _ctx(tmp_path)
    asked: list = []
    ctx.request_approval = lambda req: asked.append(req) or True
    result = build_default_registry().execute(
        "exec_command", {"argv": ["pwd"], "justification": "越界尝试",
                         "cwd": "/tmp"}, ctx)
    assert not result.ok
    assert "越界" in result.output
    assert asked == []          # 关键：审批回调从未被调用


def test_cwd_nonexistent_dir_rejected(tmp_path):
    ctx = _ctx(tmp_path)
    result = build_default_registry().execute(
        "exec_command", {"argv": ["pwd"], "justification": "不存在目录",
                         "cwd": "no-such-dir"}, ctx)
    assert not result.ok
    assert "目录不存在" in result.output


def test_background_start_returns_pid(tmp_path):
    """后台启动：立即返回 pid，阻塞 3 秒即自清理的 sleep 进程。"""
    ctx = _ctx(tmp_path)
    result = build_default_registry().execute(
        "exec_command", {"argv": ["sleep", "3"], "justification": "后台测试",
                         "background": True}, ctx)
    assert result.ok
    assert "pid=" in result.output
    assert result.data.get("pid") is not None
    import time as _t

    _t.sleep(4)      # 等进程自清理，避免残留


# ── 流式执行通道：**不许用 select**（v0.30.0 真机抓到的严重 bug） ────────────

def test_no_select_on_pipes_in_builtin():
    """**回归（原生 Windows 上一条命令都跑不起来）**：`_run_streaming` 曾用
    `select.select([proc.stdout], …)` 做超时轮询 —— 而 **Windows 的 `select()` 只接受套接字**，
    对管道会抛 `OSError: [WinError 10038] 在一个非套接字上尝试了一个操作`（WSAENOTSOCK）。
    后果：原生 Windows 上 `exec_command` 全部失败（连 `python --version` 都不行），
    agent 只能报"命令执行通道完全不可用"并 ESCALATE（真机实测，见 windows.md §15）。

    这条源码守卫钉住"执行通道不许再用平台受限的 select/selectors"。
    """
    from pathlib import Path as _Path

    source = _Path("python-reference/src/deployfix/tools/builtin.py").read_text(encoding="utf-8")
    # 注意：**不能**直接断言 `"select.select(" not in source` —— 修复后的 docstring 里
    # 特意写了这个模式来解释 bug（"原先用 select.select(...)"），那会自己命中自己。
    # 守卫要盯的是"真的用了"：import 与调用前缀。
    assert "import select" not in source, "`select` 在 Windows 上不能用于管道"
    assert "_select." not in source and "selectors." not in source
    assert "threading.Thread" in source, "应该用读线程接管流式读取"


def test_run_streaming_streams_lines_and_exit_code(tmp_path):
    """读线程版的行为：逐行进事件、合并输出完整、退出码透传。"""
    import os
    import sys

    from deployfix.tools.builtin import _run_streaming

    class _Events:
        def __init__(self) -> None:
            self.lines: list[str] = []

        def emit(self, event) -> None:
            self.lines.append(event.payload["line"])

    events = _Events()
    argv = [sys.executable, "-c", (
        "import sys\n"
        "print('one')\n"
        "print('two')\n"
        "sys.stderr.write('err-line\\n')\n"
        "sys.exit(7)\n")]
    proc, combined = _run_streaming(argv, tmp_path, dict(os.environ), 60, events)
    assert proc.returncode == 7, "退出码必须透传"
    assert "one" in combined and "two" in combined and "err-line" in combined, combined
    # **顺序不保证**：stdout 接管道时是块缓冲、stderr 不带缓冲 → 跨流先后天然不确定。
    # 这里只断言"三行都到齐了"（钉住真的有流式推送，而不是批量返回）。
    assert sorted(events.lines) == ["err-line", "one", "two"], events.lines


def test_run_streaming_kills_on_timeout(tmp_path):
    import os
    import subprocess as _sp
    import sys

    import pytest as _pytest

    from deployfix.tools.builtin import _run_streaming

    argv = [sys.executable, "-c", "import time; print('start', flush=True); time.sleep(30)"]
    with _pytest.raises(_sp.TimeoutExpired):
        _run_streaming(argv, tmp_path, dict(os.environ), 1, None)


def test_run_streaming_without_events_still_returns_output(tmp_path):
    import os
    import sys

    from deployfix.tools.builtin import _run_streaming

    argv = [sys.executable, "-c", "print('solo')"]
    proc, combined = _run_streaming(argv, tmp_path, dict(os.environ), 60, None)
    assert proc.returncode == 0 and "solo" in combined
