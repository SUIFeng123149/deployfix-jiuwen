"""v0.45.1 回归：命令输出解码 / 本机 compose 命令注入 / logs_fetch 不再吞诊断。

三件事都来自用户会话 `s14acd3a196` + `sed112b839c` 的真实故障：
1. `exec_command` 的输出解码是 utf-8-only，把中文 Windows 的 GBK 输出打成 U+FFFD（该会话 144 处）；
2. 部署策略提示词写死 `docker compose`，而本机只有 standalone `docker-compose` → `exit=125`；
3. `logs_fetch` 无输出时只猜"容器可能未启动过"，不报退出码/stderr（容器其实在 Up）。
"""

from __future__ import annotations

import sys
from pathlib import Path

from deployfix.core.agent import _compose_command_hint
from deployfix.llm.prompts import SYSTEM_PROMPT_UP, build_context_message
from deployfix.tools.builtin import _run_streaming


# ── ① 解码：GBK 输出必须读得懂 ────────────────────────────────────────────
def test_streaming_decodes_gbk_output(tmp_path: Path):
    """同一条命令按字节输出 GBK 中文 → `_run_streaming` 必须原样读出来。

    原来 `text=True, encoding="utf-8", errors="replace"` 会把它变成 `�`（真机会话里 144 处）。
    """
    script = ("import sys; sys.stdout.buffer.write('找不到文件'.encode('gbk')); "
              "sys.stdout.buffer.flush()")
    proc, out = _run_streaming([sys.executable, "-c", script], tmp_path, {},
                               timeout=60, events=None)
    assert proc.returncode == 0
    assert "找不到文件" in out, f"GBK 输出没被正确解码：{out!r}"
    assert "\ufffd" not in out, "不该出现替换字符"


def test_streaming_decodes_utf8_output(tmp_path: Path):
    script = "print('驱动器 D 中的卷是 文档'); print('已复制 1 个文件。')"
    _, out = _run_streaming([sys.executable, "-c", script], tmp_path, {}, timeout=60, events=None)
    assert "文档" in out and "已复制" in out and "\ufffd" not in out


def test_streaming_emits_decoded_log_lines(tmp_path: Path):
    """流式 log_line 事件里也必须是解码后的文本（Web 控制台按它打字）。"""
    class _Bus:
        def __init__(self) -> None:
            self.lines: list[str] = []

        def emit(self, event) -> None:
            self.lines.append(event.payload.get("line", ""))

    bus = _Bus()
    script = "import sys; sys.stdout.buffer.write('卷是 文档\\n'.encode('gbk'))"
    _run_streaming([sys.executable, "-c", script], tmp_path, {}, timeout=60, events=bus)
    assert any("文档" in line for line in bus.lines), bus.lines
    assert not any("\ufffd" in line for line in bus.lines)


def test_no_utf8_only_capture_in_tools():
    """源码守卫：tools/ 下不许再出现 utf-8-only 的子进程捕获（本轮的根因）。

    用 AST 找 `subprocess.run/Popen(..., encoding="utf-8")` —— 比扫文本可靠
    （文档字符串里提到旧代码不算违规）。
    """
    import ast

    root = Path(__file__).resolve().parents[1] / "python-reference" / "src" / "deployfix" / "tools"
    offenders: list[str] = []
    for path in root.rglob("*.py"):
        tree = ast.parse(path.read_text(encoding="utf-8"), str(path))
        for node in ast.walk(tree):
            if not isinstance(node, ast.Call):
                continue
            name = getattr(node.func, "attr", "") or getattr(node.func, "id", "")
            if name not in ("run", "Popen", "check_output", "check_call"):
                continue
            bad = any(keyword.arg == "encoding"
                      and isinstance(keyword.value, ast.Constant)
                      and keyword.value.value == "utf-8" for keyword in node.keywords)
            if bad:
                offenders.append(f"{path.name}:{node.lineno}")
    assert not offenders, ("子进程输出要走 proc.decode_output / run_text（GBK 也能读）："
                          + "、".join(offenders))


# ── ② 本机 compose 命令必须进上下文、提示词不许写死 ────────────────────────
def test_system_prompt_no_longer_hardcodes_docker_compose():
    assert "docker compose up -d --build" not in SYSTEM_PROMPT_UP
    assert "本机 compose 命令" in SYSTEM_PROMPT_UP
    assert "unknown shorthand flag" in SYSTEM_PROMPT_UP     # 明确"这是命令形态问题"
    assert "不是项目缺陷" in SYSTEM_PROMPT_UP


def test_context_carries_resolved_compose_command():
    hint = _compose_command_hint()
    assert hint, "本机没解析出 compose 命令（自检用同一个解析器，不该为空）"
    msg = build_context_message({"project_root": "/x", "deploy_method": "compose",
                                 "compose_cmd": hint})
    text = msg["content"]
    assert "# 本机 compose 命令" in text and hint.split("（")[0] in text


def test_context_omits_compose_line_when_unknown():
    msg = build_context_message({"project_root": "/x", "deploy_method": "local",
                                 "compose_cmd": ""})
    assert "# 本机 compose 命令" not in msg["content"]


# ── ③ logs_fetch：无输出时必须给退出码与 stderr ────────────────────────────
class _Ctx:
    def __init__(self, root: Path) -> None:
        self.project = type("P", (), {"root": root})()
        self.config: dict = {}
        self.tool_output_chars = 4000


def test_logs_fetch_reports_exit_code_and_stderr(monkeypatch, tmp_path: Path):
    """容器在跑但日志命令**一点输出都没有**时，把原始诊断摆出来（原来只猜"可能未启动过"）。"""
    from deployfix.tools import builtin

    class _Proc:
        returncode = 0
        stdout = ""
        stderr = ""

    monkeypatch.setattr(builtin, "run_text", lambda *a, **kw: _Proc())
    result = builtin._logs_fetch({"source": "docker", "service": "api"}, _Ctx(tmp_path))
    assert result.ok is False
    assert "exit=0" in result.output, result.output
    assert "logs" in result.output and "api" in result.output, "要把真实命令打出来"
    assert "容器可能未启动过" not in result.output, "不许再猜（容器可能正在跑）"
    assert "stderr" in result.output


def test_logs_fetch_file_source_reads_gbk(tmp_path: Path):
    from deployfix.tools import builtin

    log = tmp_path / "app.log"
    log.write_bytes("错误：找不到文件\n".encode("gbk"))
    result = builtin._logs_fetch({"source": "file", "path": str(log)}, _Ctx(tmp_path))
    assert result.ok is True and "找不到文件" in result.output


def test_logs_fetch_docker_uses_resolved_compose(monkeypatch, tmp_path: Path):
    """compose 命令必须来自统一解析器（本机可能只有 standalone docker-compose）。"""
    from deployfix.tools import builtin

    seen: dict = {}

    class _Proc:
        returncode = 0
        stdout = "2026-09-13 Started BbsApplication in 12.3 seconds"
        stderr = ""

    def fake_run_text(cmd, **kw):
        seen["cmd"] = list(cmd)
        return _Proc()

    monkeypatch.setattr(builtin, "run_text", fake_run_text)
    result = builtin._logs_fetch({"source": "docker", "service": "java", "tail": 50},
                                 _Ctx(tmp_path))
    assert result.ok is True and "Started BbsApplication" in result.output
    assert seen["cmd"] == [*builtin.resolve_compose(), "logs", "--no-color", "--tail", "50",
                           "java"]
