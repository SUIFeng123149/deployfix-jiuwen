"""子进程输出解码（v0.11.1 真实故障回归）：GBK 输出不得把请求打成 500。"""

from __future__ import annotations

import pathlib
import re
import subprocess
from pathlib import Path

import pytest

from deployfix import proc
from deployfix.proc import decode_output, run_text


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

_SRC = pathlib.Path(__file__).resolve().parents[1] / "python-reference" / "src" / "deployfix"


def test_decode_output_utf8_and_gbk():
    assert decode_output("中文".encode()) == "中文"
    assert decode_output("中文输出".encode("gbk")) == "中文输出"      # 中文 Windows interop
    assert decode_output(b"") == "" and decode_output(None) == ""
    assert decode_output("已经是 str") == "已经是 str"


def test_decode_output_never_raises_on_garbage():
    """非法字节流也不抛异常（宁可替换字符）。"""
    assert isinstance(decode_output(b"\xd3\xff\xfe\x00garbage"), str)


def test_run_text_decodes_gbk_stdout(monkeypatch):
    """回归：自检自动拉起 Docker Desktop 时 powershell 输出 GBK → 曾 UnicodeDecodeError 500。"""
    def fake_run(args, **kwargs):
        return subprocess.CompletedProcess(
            args, 1, stdout="系统找不到指定的文件。".encode("gbk"),
            stderr="错误: 拒绝访问".encode("gbk"))

    monkeypatch.setattr(subprocess, "run", fake_run)
    proc = run_text(["powershell.exe", "-Command", "x"], timeout=5)
    assert proc.returncode == 1
    assert proc.stdout == "系统找不到指定的文件。"
    assert proc.stderr == "错误: 拒绝访问"


def test_selfcheck_run_survives_gbk(monkeypatch):
    """`_run` 是崩溃点：GBK 输出必须变成可读文本而不是异常。"""
    from deployfix.preflight.selfcheck import _run

    def fake_run(args, **kwargs):
        return subprocess.CompletedProcess(args, 1, stdout="拒绝访问。\n".encode("gbk"), stderr=b"")

    monkeypatch.setattr(subprocess, "run", fake_run)
    rc, first = _run(["powershell.exe", "-Command", "Start-Process 'Docker Desktop'"])
    assert rc == 1 and first == "拒绝访问。"


def test_fingerprint_capture_survives_gbk(monkeypatch):
    """环境指纹会喂给 LLM：既要能读中文，也不能崩。"""
    from deployfix.env import fingerprint

    def fake_run(args, **kwargs):
        return subprocess.CompletedProcess(args, 0, stdout="openjdk 版本 21".encode("gbk"),
                                           stderr=b"")

    monkeypatch.setattr(fingerprint.shutil, "which", lambda name: "/usr/bin/fake")
    monkeypatch.setattr(fingerprint.subprocess, "run", fake_run)
    assert fingerprint._capture(["java", "-version"]) == "openjdk 版本 21"


def test_no_bare_text_true_remains():
    """守卫：src 下任何 `text=True` **关键字实参**都必须带 `errors=`，否则中文 Windows 上会崩。

    这是 v0.11.1 的根因（preflight/selfcheck 的 `text=True` 无 errors=）。
    只看真正的 kwarg 形态（`text=True,` / `text=True)`），跳过文档里的引用。
    """
    pattern = re.compile(r"text=True\s*[,)]")
    offenders: list[str] = []
    for path in sorted(_SRC.rglob("*.py")):
        lines = path.read_text(encoding="utf-8").splitlines()
        for index, line in enumerate(lines):
            if not pattern.search(line):
                continue
            window = "\n".join(lines[index:index + 4])
            if "errors=" not in window:
                offenders.append(f"{path.relative_to(_SRC.parent.parent)}:{index + 1}")
    assert not offenders, f"这些 text=True 缺少 errors=（会 UnicodeDecodeError）：{offenders}"


@pytest.mark.parametrize("encoding", ["utf-8", "gbk"])
def test_run_text_roundtrip(monkeypatch, encoding):
    payload = "构建完成 ✓" if encoding == "utf-8" else "构建完成"

    def fake_run(args, **kwargs):
        return subprocess.CompletedProcess(args, 0, stdout=payload.encode(encoding), stderr=b"")

    monkeypatch.setattr(subprocess, "run", fake_run)
    assert run_text(["echo"]).stdout == payload


# ── v0.39.0：窗口版产物里"终端一直闪"（子进程控制台窗口） ────────────────────
#
# 现场：双击 `DeployFix.exe`（PyInstaller `console=False`，**自己没有控制台**），
# 终端窗口反复闪；客户端窗口出来之后还在闪。原因是客户端每跑一次
# `tasklist`/`netstat`/`sc`/`powershell`（探活、查端口、查服务，**而且都在轮询里**），
# Windows 就给那个子进程**新建一个控制台窗口**。从命令行手动跑时子进程继承已有控制台，
# 所以开发态完全看不见。

def test_hidden_kwargs_only_on_native_windows(monkeypatch: pytest.MonkeyPatch):
    """`creationflags` 是 Windows 专属参数：Linux 上传了会 ValueError，所以只在 nt 上给。"""
    monkeypatch.setattr(proc, "os", _fake_os("posix"))
    assert proc.hidden_kwargs() == {}
    monkeypatch.setattr(proc, "os", _fake_os("nt"))
    assert proc.hidden_kwargs() == {"creationflags": proc.CREATE_NO_WINDOW}
    assert proc.CREATE_NO_WINDOW == 0x08000000, "CREATE_NO_WINDOW 的值不能写错"


def test_run_text_hides_console_on_windows(monkeypatch: pytest.MonkeyPatch):
    """`run_text` 在原生 Windows 上必须带上"别开窗口"的标志。"""
    seen: dict = {}

    class _Done:
        returncode = 0
        stdout = b""
        stderr = b""

    def fake_run(args, **kwargs):
        seen.update(kwargs)
        return _Done()

    monkeypatch.setattr(proc.subprocess, "run", fake_run)
    monkeypatch.setattr(proc, "os", _fake_os("nt"))
    proc.run_text(["tasklist", "/FI", "PID eq 1"])
    assert seen.get("creationflags") == proc.CREATE_NO_WINDOW

    seen.clear()
    monkeypatch.setattr(proc, "os", _fake_os("posix"))
    proc.run_text(["tasklist"])
    assert "creationflags" not in seen, "Linux 上不许传 creationflags"


def test_run_text_can_opt_out_for_visible_commands(monkeypatch: pytest.MonkeyPatch):
    """要用户看得见窗口时（例如跑他们自己的交互式命令）能显式关掉。"""
    seen: dict = {}

    class _Done:
        returncode = 0
        stdout = b""
        stderr = b""

    monkeypatch.setattr(proc.subprocess, "run",
                        lambda args, **kwargs: (seen.update(kwargs), _Done())[1])
    monkeypatch.setattr(proc, "os", _fake_os("nt"))
    proc.run_text(["cmd", "/c", "echo hi"], hide_window=False)
    assert "creationflags" not in seen


def test_console_spawning_sites_use_the_hidden_flag():
    """源码守卫：会起**控制台工具**的地方必须带 `hidden_kwargs()`。

    这些调用点在轮询里（探活/查端口/查服务/跑用户命令），漏一个就是一个闪窗。
    （`winhost.run_windows` 走 `run_text`，由上面那条测试覆盖。）
    """
    import ast

    targets = {
        "capabilities.py": {"powershell", "cmd", "tasklist", "netstat", "sc"},
        "client_installer.py": {"powershell"},
    }
    root = Path(proc.__file__).resolve().parent
    for name, tools in targets.items():
        source = (root / name).read_text(encoding="utf-8")
        tree = ast.parse(source)
        for node in ast.walk(tree):
            if not isinstance(node, ast.Call):
                continue
            func = node.func
            fname = getattr(func, "attr", "") or getattr(func, "id", "")
            if fname not in ("run", "Popen", "check_output"):
                continue
            text = ast.get_source_segment(source, func) or ""
            if "subprocess" not in text:
                continue
            argv_dump = ast.dump(node)
            if not any(tool in argv_dump for tool in tools):
                continue
            has_expansion = any(kw.arg is None for kw in node.keywords)
            assert has_expansion or "hidden_kwargs" in "".join(
                ast.get_source_segment(source, kw) or "" for kw in node.keywords), \
                f"{name} 里有一处起控制台工具的子进程没带 hidden_kwargs()（会闪窗）"


def test_tool_executor_spawns_hidden_windows():
    """跑用户命令的两处 Popen（后台 + 流式）也要隐藏窗口 —— 从界面里跑部署时不该闪窗。"""
    source = (Path(proc.__file__).resolve().parent / "tools" / "builtin.py").read_text(
        encoding="utf-8")
    assert source.count("**hidden_kwargs()") >= 2, "builtin.py 里两处 Popen 都要带标志"
