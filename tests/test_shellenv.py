"""Shell 语义分流单测（v0.28.0 / P3 第五片）。

**为什么这份测试重要**：这一层决定"一条命令/一个脚本到底怎么被执行"，而两个平台上
"跑起来"根本不是同一件事。三个真机实测出来的坑必须被钉住 ——

1. **PowerShell 退出码不天然透传** → 命令尾必须补 `exit $LASTEXITCODE`（否则部署失败了
   程序却报成功，最危险的假绿）；
2. **不能拿 interop 露出来的 Windows 二进制当 POSIX 工具**（WSL 里 `which("cmd")`
   会命中 `/mnt/c/Windows/system32/cmd.exe`）—— 与 winhost 里记的 netstat 事故同类；
3. **脚本扩展名是平台绑定的**：`.ps1`/`.cmd` 在 POSIX 上跑不了、`.sh` 在 Windows 上要
   Git Bash/WSL —— 说"跑不了"时必须给下一步，不能塞给用户一条注定失败的命令。
"""

from __future__ import annotations

import subprocess
import sys
from pathlib import Path

import pytest

from deployfix import shellenv as se


# 一个可控的 which 替身：只在给定表里命中
def _which_from(mapping: dict[str, str]):
    def find(name: str) -> str | None:
        return mapping.get(name)
    return find


WINDOWS_TOOLS = _which_from({"pwsh": r"C:\Program Files\PowerShell\7\pwsh.exe",
                             "powershell": r"C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe",
                             "cmd": r"C:\Windows\System32\cmd.EXE"})
WINDOWS_NO_PS = _which_from({"cmd": r"C:\Windows\System32\cmd.EXE"})
POSIX_TOOLS = _which_from({"sh": "/bin/sh", "bash": "/usr/bin/bash"})
INTEROP_TOOLS = _which_from({"sh": "/usr/bin/sh", "cmd": "/mnt/c/Windows/system32/cmd.exe",
                             "powershell": "/mnt/c/Windows/System32/WindowsPowerShell/v1.0/powershell.exe",
                             "bash": "/usr/bin/bash"})


# ── shell_kind / describe ──────────────────────────────────────────────────

def test_shell_kind_per_platform():
    assert se.shell_kind(platform_name="linux") == "posix"
    assert se.shell_kind(platform_name="darwin") == "posix"
    assert se.shell_kind(platform_name="win32", which=WINDOWS_TOOLS) == "powershell"
    assert se.shell_kind(platform_name="win32", which=WINDOWS_NO_PS) == "cmd"


def test_describe_never_reports_interop_windows_binaries_as_posix():
    """**回归**（v0.28.0 实测踩到）：WSL 里 `which("cmd")` 会命中 `/mnt/c/.../cmd.exe` ——
    Linux 上的 describe 绝不能把它报成"可用"，否则"在 Linux 上跑 .cmd"会被判成可行。"""
    info = se.describe(platform_name="linux", which=INTEROP_TOOLS)
    assert info["kind"] == "posix" and info["on_windows"] is False
    assert info["cmd"] == "", "interop 的 cmd.exe 不是 POSIX 工具"
    assert info["powershell"] == "", "interop 的 powershell.exe 也不是 POSIX 工具"
    assert info["sh"] == "/usr/bin/sh" and info["bash"] == "/usr/bin/bash"


def test_describe_on_windows_reports_windows_tools():
    info = se.describe(platform_name="win32", which=WINDOWS_TOOLS)
    assert info["kind"] == "powershell" and info["on_windows"] is True
    assert info["powershell"].endswith("pwsh.exe") and info["cmd"].endswith("cmd.EXE")
    assert info["sh"] == "", "Windows 上不报 POSIX sh"


def test_is_windows_binary_detection():
    assert se._is_windows_binary(r"C:\Windows\System32\cmd.exe") is True
    assert se._is_windows_binary("/mnt/c/Windows/system32/cmd.exe") is True
    assert se._is_windows_binary(r"\\wsl$\x\tool.cmd") is True
    assert se._is_windows_binary("/usr/bin/sh") is False
    assert se._is_windows_binary("") is False and se._is_windows_binary(None) is False


# ── pick_shell：PowerShell 5.1 没有 `&&`，所以 cmd 风格命令必须走 cmd ───────

@pytest.mark.parametrize("command,expected", [
    ("echo hi", "powershell"),
    ("npm install", "powershell"),
    ("Get-ChildItem C:\\ | Select-Object -First 3", "powershell"),
    ("$env:PATH = 'x'; Write-Host ok", "powershell"),
    ("npm install && npm run build", "cmd"),          # PS 5.1 不支持 &&
    ("if exist C:\\Windows echo yes", "cmd"),
    ("set X=1&&echo %X%", "cmd"),
    ("for /f %i in (a.txt) do echo %i", "cmd"),
    ("dir > nul", "cmd"),
    ("tasklist | findstr node", "cmd"),
    ("build.cmd && exit /b 2", "cmd"),
])
def test_pick_shell_on_windows(command: str, expected: str):
    assert se.pick_shell(command, platform_name="win32", which=WINDOWS_TOOLS) == expected


def test_pick_shell_posix_always_posix():
    for command in ("echo hi", "npm install && npm run build", "$env:PATH", "if exist x"):
        assert se.pick_shell(command, platform_name="linux") == "posix"


def test_pick_shell_printf_not_mistaken_for_cmd():
    """`%` 太泛会误判（`printf '%s'` 不是 cmd 变量）—— 这条钉住收紧后的正则。"""
    assert se.pick_shell("printf '%s\\n' hello", platform_name="win32",
                         which=WINDOWS_TOOLS) == "powershell"


# ── shell_argv：平台分流 + 退出码尾巴 ─────────────────────────────────────

def test_shell_argv_posix_uses_sh_dash_c():
    assert se.shell_argv("echo hi", platform_name="linux", which=POSIX_TOOLS) == \
        ["/bin/sh", "-c", "echo hi"]
    assert se.shell_argv("echo hi", platform_name="linux", which=_which_from({})) == []


def test_shell_argv_powershell_carries_exit_code_tail():
    """**核心**：没有这个尾巴，`powershell -Command "cmd /c exit 7"` 的退出码是 0 ——
    部署失败会被报成成功。"""
    argv = se.shell_argv("cmd /c exit 7", platform_name="win32", shell="powershell",
                         which=WINDOWS_TOOLS)
    assert argv[0].endswith("pwsh.exe")
    assert argv[1:5] == ["-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass"]
    assert argv[-2] == "-Command"
    assert argv[-1].endswith(se.PS_EXIT_TAIL)
    assert "exit $LASTEXITCODE" in se.PS_EXIT_TAIL
    assert "$?" in se.PS_EXIT_TAIL, "cmdlet 失败（原生命令没跑）也要能报失败"


def test_shell_argv_cmd_and_no_cmd_on_posix():
    argv = se.shell_argv("dir", platform_name="win32", shell="cmd", which=WINDOWS_NO_PS)
    assert argv[1:3] == ["/d", "/c"] and argv[-1] == "dir"
    assert se.shell_argv("dir", platform_name="linux", shell="cmd") == [], \
        "POSIX 上没有 cmd.exe（interop 露出来的不算）"
    assert se.shell_argv("x", platform_name="win32", shell="powershell",
                         which=WINDOWS_NO_PS) == [], "找不到 PowerShell → 空（调用方明说做不到）"


# ── script_argv：脚本怎么跑 ───────────────────────────────────────────────

def test_script_argv_ps1_on_windows(tmp_path: Path):
    script = tmp_path / "deploy.ps1"
    script.write_text("Write-Output hi\n", encoding="utf-8")
    plan = se.script_argv(script, platform_name="win32", which=WINDOWS_TOOLS)
    assert plan.ok and plan.kind == "powershell"
    assert plan.argv[1:5] == ["-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass"]
    assert "-ExecutionPolicy" in plan.argv, "默认策略会拦未签名脚本"


def test_ps1_uses_wrapper_not_dash_file(tmp_path: Path):
    """**回归（真机实测的假绿）**：`-File` 跑一个"最后一句原生命令失败"的脚本会返回 **0**，
    而 `& '<脚本>'` + 退出码尾巴返回真实退出码。

    真机对照（Windows PowerShell 5.1）：`exit 5`→5/5、`cmd /c exit 5`→**0**/5、`throw`→1/1、
    全成功→0/0。所以 `.ps1` 一律走包装形式。
    """
    script = tmp_path / "deploy.ps1"
    script.write_text("cmd /c exit 5\n", encoding="utf-8")
    argv = se.script_argv(script, platform_name="win32", which=WINDOWS_TOOLS).argv
    assert "-File" not in argv, "`-File` 会把脚本里的失败报成成功"
    command = argv[-1]
    assert command.startswith(se.PS_UTF8_PREFIX), "输出固定 UTF-8（中文 Windows 上才不乱码）"
    assert f"& '{script}'" in command
    assert command.endswith(se.PS_EXIT_TAIL)


def test_ps1_path_with_single_quote_is_escaped(tmp_path: Path):
    """路径里有单引号时，PowerShell 单引号字符串要写成两个（否则命令被截断）。"""
    script = tmp_path / "it's.ps1"
    script.write_text("Write-Output x\n", encoding="utf-8")
    argv = se.script_argv(script, platform_name="win32", which=WINDOWS_TOOLS).argv
    assert "it''s.ps1" in argv[-1]


def test_script_encoding_hint_flags_bomless_non_ascii_ps1(tmp_path: Path):
    """**真机实测**：PS 5.1 把无 BOM 的 .ps1 按 ANSI 读 → 含中文就乱码（`中文`→`涓?枃`）。
    要**提示**（不改用户文件）；有 BOM / 纯 ASCII / pwsh 都不提示。"""
    bomless = tmp_path / "zh.ps1"
    bomless.write_bytes("Write-Output '中文'\n".encode())
    # 用 Windows PowerShell 5.1（不是 pwsh）：BOM 问题只在 5.1 上存在
    ps51 = _which_from({"powershell":
                        r"C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe"})
    plan = se.script_argv(bomless, platform_name="win32", which=ps51)
    assert "ANSI" in se.script_encoding_hint(bomless, plan)

    with_bom = tmp_path / "zh-bom.ps1"
    with_bom.write_bytes(b"\xef\xbb\xbf" + "Write-Output '中文'\n".encode())
    assert se.script_encoding_hint(with_bom, plan) == ""

    ascii_only = tmp_path / "ascii.ps1"
    ascii_only.write_text("Write-Output ok\n", encoding="utf-8")
    assert se.script_encoding_hint(ascii_only, plan) == ""

    pwsh_plan = se.script_argv(bomless, platform_name="win32",
                               which=_which_from({"pwsh": r"C:\pwsh.exe"}))
    assert se.script_encoding_hint(bomless, pwsh_plan) == "", "pwsh 默认 UTF-8，不是问题"
    assert se.script_encoding_hint(tmp_path / "nope.ps1", plan) == ""


def test_looks_like_ps_error():
    """假绿检测：识别 PowerShell 的报错字样（非终止错误不改退出码）。"""
    assert se.looks_like_ps_error("Get-Item : Cannot find path 'C:\\nope' because it does not exist.")
    assert se.looks_like_ps_error("+ CategoryInfo          : ObjectNotFound: (C:\\nope:String)")
    assert se.looks_like_ps_error("mvn : The term 'mvn' is not recognized as the name of a cmdlet")
    assert se.looks_like_ps_error("    + FullyQualifiedErrorId : PathNotFound")
    assert not se.looks_like_ps_error("BUILD SUCCESS\nTotal time: 3.2 s")
    assert not se.looks_like_ps_error("")


def test_script_argv_cmd_and_bat_on_windows(tmp_path: Path):
    for name in ("deploy.cmd", "deploy.bat"):
        script = tmp_path / name
        script.write_text("@echo off\r\n", encoding="utf-8", newline="")
        plan = se.script_argv(script, platform_name="win32", which=WINDOWS_TOOLS)
        assert plan.ok and plan.kind == "cmd"
        assert plan.argv[1:3] == ["/d", "/c"] and plan.argv[-1] == str(script)


def test_script_argv_cmd_refused_on_posix_with_next_step(tmp_path: Path):
    """**回归**：Linux 上 `.cmd` 必须明说跑不了（interop 有 cmd.exe 也不算）。"""
    script = tmp_path / "deploy.cmd"
    script.write_text("@echo off\r\n", encoding="utf-8", newline="")
    plan = se.script_argv(script, platform_name="linux", which=INTEROP_TOOLS)
    assert plan.ok is False and "Windows 专用" in plan.reason
    assert ".sh" in plan.reason, "要给下一步（改用 .sh 或 Git Bash/WSL）"


def test_script_argv_sh_on_posix_and_refused_on_windows(tmp_path: Path):
    script = tmp_path / "deploy.sh"
    script.write_text("#!/bin/sh\necho hi\n", encoding="utf-8")
    ok = se.script_argv(script, platform_name="linux", which=POSIX_TOOLS)
    assert ok.ok and ok.kind == "posix" and ok.argv == ["/bin/sh", str(script)]
    bad = se.script_argv(script, platform_name="win32", which=WINDOWS_TOOLS)
    assert bad.ok is False and "Git Bash" in bad.reason


def test_script_argv_sh_on_windows_uses_git_bash_when_present(tmp_path: Path):
    script = tmp_path / "deploy.sh"
    script.write_text("echo hi\n", encoding="utf-8")
    tools = _which_from({"bash": r"C:\Program Files\Git\bin\bash.exe",
                         "cmd": r"C:\Windows\System32\cmd.EXE"})
    plan = se.script_argv(script, platform_name="win32", which=tools)
    assert plan.ok and plan.tool.endswith("bash.exe")


def test_script_argv_python_and_shebang(tmp_path: Path):
    py = tmp_path / "run.py"
    py.write_text("print('hi')\n", encoding="utf-8")
    plan = se.script_argv(py, platform_name="linux", which=POSIX_TOOLS)
    assert plan.ok and plan.kind == "py" and plan.argv[0] == sys.executable

    bare = tmp_path / "runme"
    bare.write_text("#!/usr/bin/env python3\nprint('x')\n", encoding="utf-8")
    plan2 = se.script_argv(bare, platform_name="linux", which=_which_from({"python3": "/usr/bin/python3"}))
    assert plan2.ok and plan2.kind == "python3" and plan2.argv[0] == "/usr/bin/python3"


def test_script_argv_unknown_and_missing_tool(tmp_path: Path):
    unknown = tmp_path / "mystery"
    unknown.write_text("no shebang here\n", encoding="utf-8")
    plan = se.script_argv(unknown, platform_name="linux", which=POSIX_TOOLS)
    assert plan.ok is False and "认不出" in plan.reason

    ps1 = tmp_path / "x.ps1"
    ps1.write_text("Write-Output x\n", encoding="utf-8")
    assert se.script_argv(ps1, platform_name="win32", which=_which_from({})).ok is False


def test_script_argv_to_dict_and_display(tmp_path: Path):
    script = tmp_path / "deploy.sh"
    script.write_text("echo hi\n", encoding="utf-8")
    plan = se.script_argv(script, platform_name="linux", which=POSIX_TOOLS)
    assert set(plan.to_dict()) == {"path", "argv", "kind", "tool", "ok", "reason"}
    assert plan.to_dict()["ok"] is True


# ── default_script_names：平台自己的排前面（否则先撞到跑不了的那个） ────────

def test_default_script_names_order_per_platform():
    posix = se.default_script_names(platform_name="linux")
    assert posix[0] == "install.sh" and "deploy.sh" in posix[:3]
    assert posix.index("deploy.sh") < posix.index("deploy.ps1")
    win = se.default_script_names(platform_name="win32")
    assert win[0] == "deploy.ps1" and win.index("deploy.ps1") < win.index("deploy.sh")
    assert set(posix) == set(win), "两个平台看到的候选名是同一集合，只是顺序不同"


# ── 真执行（POSIX 侧；Windows 侧由真机验收覆盖） ───────────────────────────

@pytest.mark.integration
def test_shell_argv_real_execution_propagates_exit_code():
    argv = se.shell_argv("echo ok; exit 4", platform_name="linux")
    assert argv, "本机该有 sh"
    proc = subprocess.run(argv, capture_output=True, text=True, check=False, timeout=60)
    assert proc.returncode == 4 and proc.stdout.strip() == "ok"


@pytest.mark.integration
def test_script_argv_real_execution_of_shell_script(tmp_path: Path):
    script = tmp_path / "run.sh"
    script.write_text("#!/bin/sh\necho script-ok\nexit 3\n", encoding="utf-8")
    plan = se.script_argv(script, platform_name="linux")
    assert plan.ok
    proc = subprocess.run(plan.argv, capture_output=True, text=True, check=False, timeout=60)
    assert proc.returncode == 3 and proc.stdout.strip() == "script-ok"

    py = tmp_path / "run.py"
    py.write_text("print('py-ok')\n", encoding="utf-8")
    plan2 = se.script_argv(py, platform_name="linux")
    proc2 = subprocess.run(plan2.argv, capture_output=True, text=True, check=False, timeout=60)
    assert proc2.returncode == 0 and proc2.stdout.strip() == "py-ok"


@pytest.mark.integration
def test_describe_on_this_machine():
    info = se.describe()
    assert info["kind"] in ("posix", "powershell", "cmd")
    assert info["kind"] == se.shell_kind()
    if info["kind"] == "posix":
        assert info["sh"] and info["cmd"] == ""
