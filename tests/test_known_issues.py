"""已知故障模式库与排障工具回归（v0.46.0）。

覆盖三件事（都来自真机复盘）：
1. 模式库能命中真机报错串，并且**归因正确**（"命令形态/工具"不许被记成项目缺陷）；
2. 未命中时给出取证清单（不是"没问题"）；
3. 新工具 known_issue_lookup / http_probe 的行为（含"服务在跑但 500"的证据判定）。
"""

from __future__ import annotations

import threading
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

import pytest

from deployfix import known_issues as ki
from deployfix.llm.prompts import SYSTEM_PROMPT_UP, SYSTEM_PROMPT_V1
from deployfix.models import EnvFingerprint, ProjectProfile
from deployfix.tools import ToolContext, build_default_registry

# 真机原文（不可改写：这些串就是现场证据）
CIRCULAR = (
    "03:29:15 ERROR org.apache.catalina.core.ContainerBase.[Tomcat].[localhost].[/]."
    "[dispatcherServlet] - Servlet.service() for servlet [dispatcherServlet] threw exception\n"
    "javax.servlet.ServletException: Circular view path [/templates/default/pc/message]: "
    "would dispatch back to the current handler URL [/templates/default/pc/message] again. "
    "Check your ViewResolver setup! (Hint: This may be the result of an unspecified view, "
    "due to default view name generation.)\n"
    "\tat org.springframework.web.servlet.view.InternalResourceView.prepareForRendering("
    "InternalResourceView.java:210) ~[spring-webmvc-5.3.31.jar!/:5.3.31]"
)
COMPOSE_FLAG = "unknown shorthand flag: 'd' in -d\nSee 'docker --help'"
COMPOSE_CMD = "docker: 'compose' is not a docker command.\nSee 'docker --help'"
HTTP500 = ('{"timestamp":1789271068361,"status":500,"error":"Internal Server Error",'
           '"path":"/message"}')
GARBLED = "������ D �еľ���\r\n������к��� 0000-0000"


def _ctx(tmp_path):
    project = tmp_path / "project"
    project.mkdir()
    return ToolContext(project=ProjectProfile(root=project), env=EnvFingerprint(),
                       session_dir=tmp_path / "s", config={"approval": {}})


# ── 1. 命中与归因 ────────────────────────────────────────────────────────
def test_circular_view_path_matched_as_project_issue():
    ms = ki.match(CIRCULAR)
    assert ms and ms[0].issue.key == "circular_view_path"
    assert ms[0].issue.scope == "project", "视图装配错误属项目自身（要修好它）"
    assert ms[0].groups.get("view") == "/templates/default/pc/message"


def test_circular_fix_steps_lead_with_deployment_level_mount():
    """真机验证过的正确路径：**先补外部模板目录挂载**（不改代码、不重建产物）。

    教训：早期版本把"改源码 + 重建 jar"当主路径，真机证明根因是部署缺项
    （compose 没挂应用期望的外部模板目录），一行 volume 就解决 —— 全部路由 500→200。
    """
    issue = next(i for i in ki.KNOWN_ISSUES if i.key == "circular_view_path")
    first_fix = issue.fixes[1]
    assert "不改代码" in first_fix and "挂载" in first_fix
    joined = "\n".join(issue.fixes)
    assert "备份" in joined, "改文件前必须备份（可回滚）"
    assert "--force-recreate" in joined, "改 compose 后 up -d 不会重建（真机踩过）"
    assert any("重建产物" in s for s in issue.fixes), "仅在挂载无效时才轮到重建产物"
    assert "不要改 nginx/端口/数据库" in issue.fixes[0], "先排除环境，别乱改"
    # 外部配置注入无效的反证必须写进证据（否则下一轮还会去试外部属性）
    assert any("逐字节相同" in s for s in issue.evidence)
    assert any("200" in s for s in issue.verify), "验证必须落到状态码"


def test_compose_command_form_is_tooling_not_project_defect():
    for text in (COMPOSE_FLAG, COMPOSE_CMD):
        ms = ki.match(text)
        assert ms and ms[0].issue.key == "compose_command_form"
        assert ms[0].issue.scope == "tooling"
        joined = "\n".join(ms[0].issue.fixes)
        assert "不是项目缺陷" in ms[0].issue.meaning
        assert "不要把这类报错写进根因" in joined


def test_garbled_output_flagged_as_evidence_untrustworthy():
    ms = ki.match(GARBLED)
    assert ms and ms[0].issue.key == "garbled_output"
    assert ms[0].issue.scope == "tooling"
    assert "乱码文本不能当作证据" in ms[0].issue.meaning


def test_http_500_is_running_but_not_ok():
    ms = ki.match(HTTP500)
    assert ms and ms[0].issue.key == "http_error_while_running"
    assert "不等于部署成功" in ms[0].issue.title
    assert any("异常首行" in s for s in ms[0].issue.evidence)


@pytest.mark.parametrize(("text", "key"), [
    ("java.nio.file.NoSuchFileException: /app/config/application.yml", "path_missing"),
    ("java.sql.SQLException: Access denied for user 'root'@'172.18.0.5'", "db_unreachable"),
    ("bind() to 0.0.0.0:8085 failed: Address already in use", "port_conflict"),
    ("manifest unknown: manifest unknown", "image_pull"),
    ("npm ERR! code ERESOLVE could not resolve", "dependency_resolve"),
    ("container exited with exit code 137 (OOMKilled)", "oom_or_killed"),
    ("wsl: 未找到 (0x8007019e)", "container_env_missing"),
    ("日志命令无输出（exit=0）：docker compose logs java", "logs_empty_but_running"),
])
def test_other_patterns_match(text, key):
    assert key in [m.issue.key for m in ki.match(text)]


def test_match_ranking_prefers_stronger_signature_hits():
    text = CIRCULAR + "\n" + COMPOSE_FLAG
    ms = ki.match(text)
    assert ms[0].issue.key == "circular_view_path", "命中 3 个信号应排在命中 1 个之前"


def test_unmatched_returns_evidence_checklist_not_reassurance():
    out = ki.render(ki.match("一切正常，服务已启动"))
    assert "未命中已知模式" in out
    assert "不代表没问题" in out
    for frag in ("异常首行", "响应体", "docker ps", "归因"):
        assert frag in out


def test_catalog_entries_are_wellformed():
    assert len(ki.KNOWN_ISSUES) >= 10
    for issue in ki.KNOWN_ISSUES:
        assert issue.scope in ki.SCOPES, issue.key
        assert issue.signals, issue.key
        for pat in issue.patterns():                 # 正则必须可编译
            assert pat.search("") is None
        assert len(issue.evidence) >= 2, issue.key
        assert len(issue.fixes) >= 2, issue.key
        assert issue.verify, issue.key
        assert issue.meaning.strip(), issue.key


def test_prompt_carries_diagnosis_discipline():
    for prompt in (SYSTEM_PROMPT_UP, SYSTEM_PROMPT_V1):
        assert "known_issue_lookup" in prompt
        assert "http_probe" in prompt
        assert "异常首行" in prompt
        assert "不要记成项目缺陷" in prompt or "绝对不要记成项目缺陷" in prompt
    assert "访问" in SYSTEM_PROMPT_UP, "最小干预要覆盖'访问'（不只是构建/启动）"


# ── 2. 工具：known_issue_lookup ──────────────────────────────────────────
def test_tool_known_issue_lookup_hits(tmp_path):
    ctx = _ctx(tmp_path)
    r = build_default_registry().execute("known_issue_lookup", {"text": CIRCULAR}, ctx)
    assert r.ok
    assert r.data["keys"][0] == "circular_view_path"
    for frag in ("类别", "判定", "最小修复", "验证"):
        assert frag in r.output


def test_tool_known_issue_lookup_requires_text(tmp_path):
    r = build_default_registry().execute("known_issue_lookup", {"text": "  "}, _ctx(tmp_path))
    assert not r.ok
    assert "报错原文" in r.output


def test_tool_known_issue_lookup_no_match_gives_checklist(tmp_path):
    r = build_default_registry().execute(
        "known_issue_lookup", {"text": "hello world", "context": "compose 项目"}, _ctx(tmp_path))
    assert r.ok, "未命中不是工具失败（避免模型以为调用出错而重试）"
    assert r.data["matched"] == 0
    assert "取证" in r.output or "清单" in r.output


# ── 3. 工具：http_probe ────────────────────────────────────────────────
class _Handler(BaseHTTPRequestHandler):
    def do_GET(self):
        if self.path == "/ok":
            body = b"<html>rendered</html>"
            self.send_response(200)
        elif self.path == "/bad":
            body = HTTP500.encode()
            self.send_response(500)
        else:
            body = b"nope"
            self.send_response(404)
        self.send_header("Content-Type", "text/html;charset=UTF-8")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def log_message(self, *a):                        # 静音
        return


@pytest.fixture()
def http_server():
    srv = ThreadingHTTPServer(("127.0.0.1", 0), _Handler)
    thread = threading.Thread(target=srv.serve_forever, daemon=True)
    thread.start()
    yield f"http://127.0.0.1:{srv.server_address[1]}"
    srv.shutdown()
    srv.server_close()


def test_tool_http_probe_ok(tmp_path, http_server):
    r = build_default_registry().execute("http_probe", {"url": f"{http_server}/ok"}, _ctx(tmp_path))
    assert r.ok
    assert r.data["status"] == 200
    assert "rendered" in r.output
    assert "符合预期" in r.output


def test_tool_http_probe_5xx_still_returns_body(tmp_path, http_server):
    """5xx 不能只报"失败"——必须把响应体（证据）带回给模型。"""
    r = build_default_registry().execute("http_probe", {"url": f"{http_server}/bad"}, _ctx(tmp_path))
    assert not r.ok
    assert r.data["status"] == 500
    assert "Internal Server Error" in r.output
    assert "不符合预期" in r.output


def test_tool_http_probe_expect_status(tmp_path, http_server):
    r = build_default_registry().execute(
        "http_probe", {"url": f"{http_server}/bad", "expect_status": 500}, _ctx(tmp_path))
    assert r.ok, "期望 500 时就是符合预期"


def test_tool_http_probe_connection_refused(tmp_path):
    r = build_default_registry().execute(
        "http_probe", {"url": "http://127.0.0.1:1/nope", "timeout_s": 2}, _ctx(tmp_path))
    assert not r.ok
    assert r.data["status"] is None
    assert "未拿到状态码" in r.output
    assert "监听" in r.output, "要给出排查方向（端口/容器）"


def test_tool_http_probe_requires_url(tmp_path):
    r = build_default_registry().execute("http_probe", {}, _ctx(tmp_path))
    assert not r.ok and "url" in r.output.lower()
