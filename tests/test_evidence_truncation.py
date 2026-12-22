"""证据优先截断回归（v0.46.0 真机验收第二次跑出来的**卡点**）。

现场（会话 `s678e6c683e`，20 次工具调用、12 轮 LLM）：

- 模型已经拿到 `http_probe` 的 500 与 `known_issue_lookup` 的判定，也自己说出
  「This is a project-side view resolver assembly issue」（归因正确）；
- 但它反复抱怨 **The output is truncated from the front, so I'm missing the exception header**
  —— java 容器日志里异常头在前、栈帧在后，"只留尾部"的截断恰好把 `Circular view path [...]`
  那一行砍掉；它连换 `--tail 400/600/800` 重取 5 轮都没拿到首行，
  最后探索护栏判「连续 10 轮未推进」直接转人工。

修法：`_tail` 改为**证据优先截断**——命中报错标记时保留"标记处上下文 + 末尾"，
未命中时首尾各留一段，省略处显式标注字符数。附带修掉 `logs_fetch` 把
「grep 过滤后无匹配」说成「日志命令无输出」的误导。
"""

from __future__ import annotations

from pathlib import Path

from deployfix.tools import builtin as bl

EXCEPTION_HEADER = (
    "javax.servlet.ServletException: Circular view path [/templates/default/pc/message]: "
    "would dispatch back to the current handler URL [/templates/default/pc/message] again. "
    "Check your ViewResolver setup!"
)


def _long_java_log() -> str:
    frames = "\n".join(
        f"\tat org.springframework.web.servlet.Frame{i}(Frame{i}.java:{100 + i})"
        for i in range(400))
    return ("03:12:56 INFO  com.zaxxer.hikari.HikariDataSource - HikariPool-1 - Start completed.\n"
            "03:13:41 ERROR ContainerBase.[Tomcat].[localhost].[/].[dispatcherServlet] - "
            "Servlet.service() for servlet [dispatcherServlet] threw exception\n"
            f"{EXCEPTION_HEADER}\n{frames}")


# ── 截断策略 ─────────────────────────────────────────────────────────────
def test_tail_keeps_exception_header_of_long_log():
    out = bl._tail(_long_java_log(), 1200)
    assert "Circular view path" in out, "异常首行必须保留（这是根因证据）"
    assert "Check your ViewResolver setup" in out
    assert "省略" in out, "省略必须显式标注，不许静默丢内容"
    assert "Frame399" in out, "末尾（最新状态）也要保留"


def test_tail_short_text_untouched():
    assert bl._tail("hello", 1200) == "hello"


def test_tail_without_marker_keeps_head_and_tail():
    text = "HEAD-MARK" + "x" * 5000 + "TAIL-MARK"
    out = bl._tail(text, 800)
    assert "HEAD-MARK" in out and "TAIL-MARK" in out
    assert "中间省略" in out


def test_tail_reports_omitted_size():
    out = bl._tail("y" * 9000, 1000)
    assert "8000" in out, "要写明省略了多少字符（便于模型判断是否需要换命令重取）"


# ── logs_fetch：区分"没输出"与"被 grep 过滤掉" ───────────────────────────
class _Ctx:
    def __init__(self, root: Path) -> None:
        self.project = type("P", (), {"root": root})()
        self.config: dict = {}
        self.tool_output_chars = 4000


def test_logs_fetch_distinguishes_grep_filtered_from_empty(monkeypatch, tmp_path: Path):
    class _Proc:
        returncode = 0
        stdout = "\n".join(f"2026-09-13 INFO line-{i}" for i in range(30))
        stderr = ""

    monkeypatch.setattr(bl, "run_text", lambda *a, **kw: _Proc())
    r = bl._logs_fetch({"source": "docker", "service": "java", "grep": "Exception"},
                       _Ctx(tmp_path))
    assert r.ok is False
    assert "grep 过滤后无匹配" in r.output
    assert "30 行" in r.output, "要给出原始行数（据此判断 tail 够不够）"
    assert "日志命令无输出" not in r.output, "不许把「被 grep 过滤」说成「命令没输出」"
    assert "tail" in r.output, "要提示可能报错更早、需要提高 tail"


def test_logs_fetch_grep_hit_still_works(monkeypatch, tmp_path: Path):
    class _Proc:
        returncode = 0
        stdout = "INFO ok\nException: boom\nINFO ok"
        stderr = ""

    monkeypatch.setattr(bl, "run_text", lambda *a, **kw: _Proc())
    r = bl._logs_fetch({"source": "docker", "service": "java", "grep": "Exception"},
                       _Ctx(tmp_path))
    assert r.ok is True and "Exception: boom" in r.output and "INFO ok" not in r.output
