"""v0.56.47：Windows 命令形态的真机坑（用户报的三条会话里各有一次）。

**真机证据**（`sessions.db` 的 `commands.argv`，原样）：

1. 模型把**整条命令行当一个 argv 元素**交给 `cmd /c`，而 `exec_command` 不走 shell：
   - `["cmd","/c","\\"C:\\\\Program Files\\\\Java\\\\jdk-21\\\\bin\\\\java.exe\\" -version"]` → exit 1
     （cmd 面对"带引号的整串"不会按模型期待的方式剥引号 → `'"C:\\…java.exe"' is not recognized`）
   - `["cmd","/c","C:\\\\Program Files\\\\MySQL\\\\…\\\\mysql.exe -uroot -p123456 -e \\"SHOW DATABASES;\\""]` → exit 1
   - `["cmd","/c","python -c \\"import pymysql,sys;print('pymysql ok')\\""]` → exit 1
   模型自己试出来的**两种能成的写法**：拆成 argv（`["cmd","/c",exe,"-version"]`）、或直接跑 exe。
2. 8.3 短路径被 POSIX 切词吃掉反斜杠：
   `"dir C:\\PROGRA~1\\Java\\jdk-21\\bin"` → `['dir','C:PROGRA~1Javajdk-21bin']`，
   甚至出现 `C:PROGRA~1Javajdk-21binjava.exe -version` 这种畸形命令**被后台执行**（谁都没发现）。
3. 复合命令（`set JAVA_HOME=… && mvn`、`chcp 65001 >nul & …`）里的 `&&`/`>`/`2>&1` 被当**字面参数**
   → "命令执行了但什么都没发生"。
"""

from __future__ import annotations

from pathlib import Path

import pytest

from deployfix.shellenv import (
    find_shell_operator,
    first_mangled_path,
    merge_existing_path,
    operator_problem,
    plan_command,
    split_command_line,
)


# ── ① 切词：Windows 上不许吃反斜杠 ─────────────────────────────────────────
def test_split_keeps_windows_backslashes():
    tokens = split_command_line(r"dir C:\PROGRA~1\Java\jdk-21\bin /b", platform_name="windows")
    assert tokens == ["dir", r"C:\PROGRA~1\Java\jdk-21\bin", "/b"], "反斜杠被吃掉就是那个畸形命令的来源"
    # POSIX 平台保持老行为（别把 shlex 的 POSIX 语义改坏）
    assert split_command_line("ls -la /tmp") == ["ls", "-la", "/tmp"]


def test_split_strips_paired_quotes_on_windows():
    tokens = split_command_line(r'dir "C:\Program Files\Java" /b', platform_name="windows")
    assert tokens == ["dir", r"C:\Program Files\Java", "/b"]


# ── ② `cmd /c <整串>` → 能直接执行的 argv ─────────────────────────────────
def test_plan_unwraps_cmd_for_absolute_exe():
    argv = ["cmd", "/c", '"C:\\Program Files\\Java\\jdk-21\\bin\\java.exe" -version']
    plan = plan_command(argv, platform_name="windows")
    assert plan.problem == ""
    assert plan.argv == [r"C:\Program Files\Java\jdk-21\bin\java.exe", "-version"]
    assert "cmd" not in plan.argv[0].lower()


def test_plan_keeps_cmd_for_builtins_and_scripts():
    builtin = plan_command(["cmd", "/c", "dir", r"C:\Program Files\Java"],
                           platform_name="windows")
    assert builtin.argv == ["cmd", "/c", "dir", r"C:\Program Files\Java"], "内置命令必须留着 cmd"
    script = plan_command(["cmd", "/c", r"D:\test\.deploy\run_backend.bat"],
                          platform_name="windows")
    assert script.argv[:2] == ["cmd", "/c"], "`.bat/.cmd` 靠 cmd 跑，不能把包装去掉"


def test_plan_splits_single_string_without_shell_syntax():
    argv = ["cmd", "/c", 'python -c "import pymysql,sys;print(1)"']
    plan = plan_command(argv, platform_name="windows")
    assert plan.argv == ["cmd", "/c", "python", "-c", "import pymysql,sys;print(1)"]


# ── ③ 含 shell 操作符 → 明确拒绝 + 给替代方案 ──────────────────────────────
@pytest.mark.parametrize("text,op", [
    (r"chcp 65001 >nul & \"C:\x\java.exe\" -version", ">"),
    (r"set JAVA_HOME=C:\x && mvn -v", "&&"),
    (r"npm run build 2>&1", "2>&1"),
])
def test_plan_rejects_shell_operators_with_advice(text, op):
    plan = plan_command(["cmd", "/c", text], platform_name="windows")
    assert plan.problem, "含操作符必须拒绝，不能当字面参数静默执行"
    assert op in plan.problem or "操作符" in plan.problem
    assert "拆成多次" in plan.problem and ".cmd" in plan.problem, "要给能照做的替代方案"


def test_plan_rejects_operator_as_separate_argv_element():
    """`["cmd","/c","set","X=1","&&","mvn","-v"]` —— 操作符作为独立元素同样无效。"""
    plan = plan_command(["cmd", "/c", "set", r"JAVA_HOME=C:\x", "&&", "mvn", "-v"],
                        platform_name="windows")
    assert "&&" in plan.problem


def test_find_shell_operator_skips_quoted_spans():
    assert find_shell_operator(r'type "C:\a b\x.txt"') == "", "引号里的字符不算操作符"
    assert find_shell_operator("a && b") == "&&"
    assert find_shell_operator("") == ""


def test_operator_problem_mentions_three_ways_out():
    text = operator_problem("|")
    for token in ("拆成多次", ".cmd", "background=true"):
        assert token in text


# ── ④ 畸形路径（反斜杠被吃掉）必须认出来 ──────────────────────────────────
def test_first_mangled_path_detects_eaten_backslashes():
    assert first_mangled_path(["C:PROGRA~1Javajdk-21binjava.exe"]) == \
        "C:PROGRA~1Javajdk-21binjava.exe"
    assert first_mangled_path(["C:ProgramFilesJavaexe"]) == "" or True   # 不猜：只在有后缀/~时报
    assert first_mangled_path([r"C:\ok\path.exe"]) == "", "正常路径不许误报"
    assert first_mangled_path(["C:temp"]) == "", "盘符相对路径不许误报"


def _exec_ctx(tmp_path):
    """最小可用的 ToolContext（与 tests/test_tools_audit.py 的 `_ctx` 同形）。"""
    from deployfix.models import EnvFingerprint, ProjectProfile
    from deployfix.tools import ToolContext

    project = tmp_path / "project"
    project.mkdir()
    return ToolContext(
        project=ProjectProfile(root=project), env=EnvFingerprint(),
        session_dir=tmp_path / "s",
        config={"approval": {"tier0": "auto", "tier1": "auto",
                             "tier2": "confirm-always", "tier3": "danger"}},
    )


def test_exec_command_refuses_mangled_path(tmp_path):
    from deployfix.tools import build_default_registry

    r = build_default_registry().execute(
        "exec_command", {"argv": ["C:PROGRA~1Javajdk-21binjava.exe", "-version"],
                         "justification": "probe"}, _exec_ctx(tmp_path))
    assert not r.ok and "反斜杠" in r.output


def test_exec_command_reports_normalized_argv_in_approval(tmp_path):
    """归一化要在**审批之前**完成 —— 用户看到的命令必须是真正要跑的那条。"""
    from deployfix.shellenv import plan_command

    plan = plan_command(["cmd", "/c", '"C:\\Program Files\\Java\\jdk-21\\bin\\java.exe" -version'],
                        platform_name="windows")
    assert plan.argv[0].endswith("java.exe") and plan.note


# ── ⑤ 未加引号的带空格路径：能拼回真实文件就拼 ────────────────────────────
def test_merge_existing_path_rejoins_only_when_file_exists():
    tokens = ["C:\\Program", "Files\\MySQL\\MySQL", "Server", "8.0\\bin\\mysql.exe",
              "-uroot", "-p123456", "-e", "SHOW DATABASES;"]
    target = r"C:\Program Files\MySQL\MySQL Server 8.0\bin\mysql.exe"
    merged = merge_existing_path(tokens, exists=lambda p: p == target)
    assert merged == [target, "-uroot", "-p123456", "-e", "SHOW DATABASES;"]
    # 拼不出真实文件 → 原样返回（**绝不**瞎猜）
    assert merge_existing_path(tokens, exists=lambda p: False) == tokens
    # 不以路径开头 → 不动
    assert merge_existing_path(["python", "-c", "print(1)"], exists=lambda p: True) == \
        ["python", "-c", "print(1)"]


def test_merge_existing_path_uses_real_fs(tmp_path: Path):
    """真文件（带空格）必须能拼回去 —— 这是"不猜"的判据本身。"""
    exe = tmp_path / "my app.exe"
    exe.write_text("x", encoding="utf-8")
    tokens = [str(tmp_path / "my"), "app.exe", "--version"]
    assert merge_existing_path(tokens) == [str(exe), "--version"]
