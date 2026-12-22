"""① 续诊（resume）上下文种子与流式事件渲染单测。"""

from __future__ import annotations

from io import StringIO

from rich.console import Console

from deployfix.core.events import Event
from deployfix.llm.prompts import build_context_message
from deployfix.ui.render import make_renderers


def test_resume_from_seed_in_context():
    msg = build_context_message({
        "project_root": "/p", "deploy_method": "compose",
        "resume_from": "上次会话 s123 的状态为 ESCALATE；结论: 端口 8080 被占用",
    })
    content = msg["content"]
    assert "# 续诊上下文（上次会话结论）" in content
    assert "s123" in content and "8080 被占用" in content


def test_no_resume_section_without_seed():
    content = build_context_message({"project_root": "/p", "deploy_method": "compose"})["content"]
    assert "续诊上下文" not in content


def test_render_log_line_streams_checkmarks():
    # 流式行事件：每行独立输出，带续行前缀
    buf = StringIO()
    renderers = make_renderers(Console(file=buf, force_terminal=False))
    renderers["log_line"](Event("log_line", {"line": "building..."}))
    out = buf.getvalue()
    assert "┃" in out and "building..." in out
