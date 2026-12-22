"""渲染安全回归（v0.46.0 真机验收抓到的**致命** bug）。

现场（`deployfix ask ... --yes` 对真实项目排障）：

```
rich.errors.MarkupError: closing tag '[/templates/default/pc/message]'
  at position 68 doesn't match any open tag
  File ".../ui/render.py", line 39, in render_log_line
    console.print(f"      [dim]┃ {line}[/dim]")
```

一条日志里出现 `[/templates/default/pc/message]`（Spring 的 `Circular view path` 异常原文，
**恰好就是根因证据**），rich 把它当成闭合标签 → MarkupError；读线程当场死掉
（之后的日志再也收不到），并且异常穿透到 `_run_diagnose` 的兜底 except，
整场排障以「内部错误」退出（exit=1）。

结论：**渲染层不能吃掉证据，更不能中断排障**。这里锁死三件事：
1. `SafeConsole.print` 遇到 MarkupError 降级为纯文本重打（兜住所有调用点）；
2. `ui/render.py` 对一切外部文本 escape（日志/工具输出/模型文本）；
3. `_run_streaming` 的读线程绝不因订阅者异常而中断采集。
"""

from __future__ import annotations

import io
import sys
from pathlib import Path

from rich.console import Console

from deployfix.core.events import Event
from deployfix.models import EnvFingerprint, ProjectProfile
from deployfix.tools import ToolContext, build_default_registry
from deployfix.tools import builtin as bl
from deployfix.ui.console_safe import SafeConsole
from deployfix.ui.render import make_renderers

# 真机原文（含被 rich 误判为闭合标签的片段）
EVIDENCE_LINE = (
    "javax.servlet.ServletException: Circular view path [/templates/default/pc/message]: "
    "would dispatch back to the current handler URL [/templates/default/pc/message] again. "
    "Check your ViewResolver setup!"
)
MARKUP_HOSTILE = "[/templates/default/pc/message]"


def _console() -> tuple[Console, io.StringIO]:
    buf = io.StringIO()
    return Console(file=buf, force_terminal=False, width=200, markup=True), buf


# ── ① SafeConsole：MarkupError 必须降级而不是穿透 ─────────────────────────
def test_safe_console_survives_markup_hostile_text():
    console, buf = _console()
    SafeConsole(console).print(f"      [dim]┃ {EVIDENCE_LINE}[/dim]")
    assert "Circular view path" in buf.getvalue(), "证据行必须真的打出来"
    assert "[/templates/default/pc/message]" in buf.getvalue()


def test_safe_console_keeps_normal_markup():
    console, buf = _console()
    SafeConsole(console).print("[green]✓ 验证通过[/green]")
    assert "✓ 验证通过" in buf.getvalue()
    assert "[green]" not in buf.getvalue(), "正常标记仍应被渲染（不能一刀切关掉 markup）"


def test_safe_console_reraises_unrelated_errors():
    class _Boom:
        def print(self, *a, **kw):
            raise RuntimeError("boom")

    import pytest

    with pytest.raises(RuntimeError):
        SafeConsole(_Boom()).print("x")


# ── ② render_log_line / tool_call / report：外部文本必须 escape ───────────
def test_render_log_line_escapes_hostile_line():
    console, buf = _console()
    make_renderers(console)["log_line"](Event("log_line", {"line": EVIDENCE_LINE}))
    text = buf.getvalue()
    assert "Circular view path" in text and MARKUP_HOSTILE in text


def test_render_tool_call_escapes_output_tail():
    console, buf = _console()
    make_renderers(console)["tool_call"](Event("tool_call", {
        "name": "logs_fetch", "ok": False, "output_tail": f"ERROR {MARKUP_HOSTILE}",
    }))
    assert "logs_fetch" in buf.getvalue() and MARKUP_HOSTILE in buf.getvalue()


def test_render_report_escapes_summary():
    from deployfix.core.agent import AgentReport
    from deployfix.core.state_machine import State
    from deployfix.ui.render import render_report

    console, buf = _console()
    report = AgentReport(session_id="s1", final_state=State.ESCALATE,
                         summary=f"根因是视图解析：{MARKUP_HOSTILE}",
                         tool_calls=[], iterations=3, usage={})
    render_report(console, report)
    assert "视图解析" in buf.getvalue() and MARKUP_HOSTILE in buf.getvalue()


# ── ③ 读线程：订阅者异常不得中断日志采集 ────────────────────────────────
class _ExplodingEvents:
    def emit(self, event: Event) -> None:            # 模拟渲染层抛 MarkupError
        raise RuntimeError("render exploded")


def test_streaming_reader_survives_exploding_subscriber(tmp_path: Path):
    code, out = bl._run_streaming(
        [sys.executable, "-c", f"print({MARKUP_HOSTILE!r}); print('AFTER-EVIDENCE')"],
        tmp_path, {}, 30, _ExplodingEvents())
    assert code.returncode == 0
    assert "AFTER-EVIDENCE" in out, "渲染层炸了也要把后面的日志收完（否则证据链断在半路）"


# ── ④ exec_command：可执行文件不存在要给可行动提示 ───────────────────────
def _ctx(tmp_path: Path) -> ToolContext:
    project = tmp_path / "project"
    project.mkdir(exist_ok=True)
    return ToolContext(
        project=ProjectProfile(root=project),
        env=EnvFingerprint(),
        session_dir=tmp_path / "s",
        config={"approval": {"tier0": "auto", "tier1": "auto",
                             "tier2": "confirm-always", "tier3": "danger"}},
        request_approval=lambda req: True,
    )


def test_exec_command_missing_binary_gives_actionable_hint(tmp_path: Path):
    r = build_default_registry().execute(
        "exec_command", {"argv": ["definitely-not-a-real-binary-xyz", "--help"],
                         "justification": "probe"}, _ctx(tmp_path))
    assert not r.ok
    assert "命令无法启动" in r.output
    assert "在本机不存在" in r.output
    assert "search 工具" in r.output, "要告诉模型改用内置 search/findstr/docker exec"
    # 真机缺口：Windows 上没有 unzip/jar，Agent 得有条路把模板从 171MB jar 里取出来
    assert "tar -xf" in r.output and "zipfile" in r.output, "要给出可行的解压路线"
