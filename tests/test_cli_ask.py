"""自然语言入口 CLI 层回归（v0.9.0）：意图路由 / 项目定位优先级 / 自动部署决策 / EOF 兜底。

单测 `test_intent.py` / `test_env_requirements.py` 只覆盖两个纯函数模块；本文件补上
`cli/main.py::ask` 这一层——此前完全没有回归保护（v0.9.2 补）。
"""

from __future__ import annotations

import io
from pathlib import Path

import pytest
import typer
from rich.console import Console
from typer.testing import CliRunner

from deployfix.cli.main import (
    _ask_auto_deploy,
    _resolve_location,
    _run_preflight,
    _scaffold_flow,
    _selfcheck_gate,
    app,
)
from deployfix.intake.intent import IntentDecision
from deployfix.models import EnvFingerprint, ProjectProfile
from deployfix.preflight.selfcheck import Check, Report

runner = CliRunner()


class _Recorder:
    """替代 main.console：记录 print 文本（`_ask_auto_deploy` 的提示断言用）。"""

    def __init__(self) -> None:
        self.text = ""

    def print(self, *args, **kwargs) -> None:
        self.text += " ".join(str(a) for a in args) + "\n"


def _decision(intent: str, location: str | None = None, note: str = "") -> IntentDecision:
    return IntentDecision(intent=intent, location=location, note=note, confidence="llm")


# 部署托底调用的固定 kwargs（v0.41.0 起多了 --deploy-dir/--port；v0.44.0 多了 --deploy-mode）
_DEPLOY_KW = {"yes": False, "mission": "bringup", "deploy_dir": None, "port": None,
              "deploy_mode": None}


def _invoke_ask(monkeypatch, natural: str, decision: IntentDecision,
                extra: list[str] | None = None):
    """打桩意图判定 + 两条下游流程，返回 (CliRunner 结果, 调用记录)。

    路径校验（`_looks_like_project`）在这里一律放行：本组用例验证的是路由，
    真实的路径判定由 `test_ask_hallucinated_location_falls_back_to_scaffold` 覆盖。
    """
    calls: dict[str, list] = {"diagnose": [], "preflight": []}
    monkeypatch.setattr("deployfix.intake.intent.classify_intent", lambda *a, **kw: decision)
    monkeypatch.setattr("deployfix.cli.main._looks_like_project", lambda location: True)
    monkeypatch.setattr("deployfix.cli.main._run_diagnose",
                        lambda location, **kw: calls["diagnose"].append((location, kw)))
    monkeypatch.setattr("deployfix.cli.main._run_preflight",
                        lambda location, **kw: calls["preflight"].append((location, kw)))
    result = runner.invoke(app, ["ask", natural, *(extra or [])])
    return result, calls


# ── 三分支路由 ────────────────────────────────────────────────────────────

def test_deploy_intent_routes_to_bringup(monkeypatch):
    result, calls = _invoke_ask(monkeypatch, "把这个项目部署起来",
                                _decision("deploy", location="/opt/app"))
    assert result.exit_code == 0
    assert calls["diagnose"] == [("/opt/app", _DEPLOY_KW)]
    assert calls["preflight"] == []


def test_debug_intent_routes_to_diagnose_and_prints_note(monkeypatch):
    result, calls = _invoke_ask(monkeypatch, "项目部署到一半卡住了",
                                _decision("debug", location="/opt/app", note="卡在启动脚本"))
    assert result.exit_code == 0
    assert calls["diagnose"] == [("/opt/app", {"yes": False, "mission": ""})]
    assert calls["preflight"] == []
    assert "卡在启动脚本" in result.output


def test_preflight_intent_routes_to_preflight_and_callback_deploys(monkeypatch):
    result, calls = _invoke_ask(monkeypatch, "部署这个项目需要什么环境",
                                _decision("preflight", location="/opt/app"), ["--no-auto"])
    assert result.exit_code == 0
    assert calls["diagnose"] == []                     # preflight 本身不进部署循环
    (location, kw), = calls["preflight"]
    assert location == "/opt/app" and kw["yes"] is False and kw["no_auto"] is True
    kw["auto_deploy_callback"]()                       # 确认回调落到部署托底
    assert calls["diagnose"] == [("/opt/app", _DEPLOY_KW)]


def test_project_option_overrides_natural_language_location(monkeypatch):
    result, calls = _invoke_ask(monkeypatch, "把 /nl/path 部署起来",
                                _decision("deploy", location="/nl/path"),
                                ["--project", "/explicit"])
    assert result.exit_code == 0
    assert calls["diagnose"][0][0] == "/explicit"


def test_missing_location_non_interactive_exits_1(monkeypatch):
    """非交互 stdin：typer.prompt 抛 Abort（不是 EOFError）→ 必须给可行动提示 + 退出码 1。"""
    result, calls = _invoke_ask(monkeypatch, "把这个项目部署起来", _decision("deploy"))
    assert result.exit_code == 1
    assert "未提供项目路径" in result.output
    assert calls["diagnose"] == [] and calls["preflight"] == []


# ── 项目定位 / 自动部署决策 ────────────────────────────────────────────────

def test_resolve_location_priority():
    assert _resolve_location("/nl", "/explicit") == "/explicit"
    assert _resolve_location("/nl", None) == "/nl"
    assert _resolve_location(None, None) is None


def test_auto_deploy_truth_table():
    console = _Recorder()
    assert _ask_auto_deploy(yes=True, no_auto=False, console=console) is True
    assert _ask_auto_deploy(yes=False, no_auto=True, console=console) is False


def test_no_auto_wins_over_yes_and_warns():
    """--yes 与 --no-auto 同时给出：按更保守的 --no-auto 处理并提示（v0.9.2 修复）。"""
    console = _Recorder()
    assert _ask_auto_deploy(yes=True, no_auto=True, console=console) is False
    assert "--no-auto" in console.text and "同时给出" in console.text


def test_auto_deploy_interactive_answers(monkeypatch):
    monkeypatch.setattr("rich.prompt.Confirm.ask", lambda *a, **kw: True)
    assert _ask_auto_deploy(yes=False, no_auto=False, console=_Recorder()) is True
    monkeypatch.setattr("rich.prompt.Confirm.ask", lambda *a, **kw: False)
    assert _ask_auto_deploy(yes=False, no_auto=False, console=_Recorder()) is False


def test_auto_deploy_eof_falls_back_to_no(monkeypatch):
    def _eof(*args, **kwargs):
        raise EOFError

    monkeypatch.setattr("rich.prompt.Confirm.ask", _eof)
    console = _Recorder()
    assert _ask_auto_deploy(yes=False, no_auto=False, console=console) is False
    assert "输入流关闭" in console.text


# ── preflight 对比表：同组件多来源只出一行 ─────────────────────────────────

def test_preflight_merges_duplicate_component_rows(monkeypatch, tmp_path):
    buf = io.StringIO()
    monkeypatch.setattr("deployfix.cli.main.console",
                        Console(file=buf, width=250, no_color=True))
    monkeypatch.setattr(
        "deployfix.cli.main.prepare_project",
        lambda location, **kw: ProjectProfile(root=tmp_path, stack="node",
                                              stacks=["node"], deploy_method="local"),
    )
    monkeypatch.setattr(
        "deployfix.cli.main.collect_env",
        lambda: EnvFingerprint(docker_version="27.0.3", runtimes={"node": "v22.19.0"}),
    )
    monkeypatch.setattr(
        "deployfix.intake.env_requirements.extract_requirements",
        lambda root: [
            {"name": "node", "spec": ">=24", "source": "package.json engines"},
            {"name": "node", "spec": "24.4.0", "source": ".nvmrc"},
            {"name": "node", "spec": "24", "source": "Dockerfile FROM"},
        ],
    )
    _run_preflight(str(tmp_path), yes=False, no_auto=True,
                   auto_deploy_callback=lambda: None)
    out = buf.getvalue()
    assert out.count("版本低/不一致：需") == 1          # 三来源 → 一行缺口（此前 3 行）
    assert ">=24 / 24.4.0 / 24" in out
    assert out.count("需要准备：node") == 1            # "需要准备"清单也不再重复
    assert "是否自动部署" not in out                   # --no-auto 不再询问


def test_preflight_no_requirements_hint(monkeypatch, tmp_path):
    """无机器可读需求源 → 如实提示，不空转。"""
    buf = io.StringIO()
    monkeypatch.setattr("deployfix.cli.main.console",
                        Console(file=buf, width=250, no_color=True))
    monkeypatch.setattr(
        "deployfix.cli.main.prepare_project",
        lambda location: ProjectProfile(root=tmp_path, stack="unknown", deploy_method="script"),
    )
    monkeypatch.setattr("deployfix.cli.main.collect_env", lambda: EnvFingerprint())
    monkeypatch.setattr("deployfix.intake.env_requirements.extract_requirements",
                        lambda root: [])
    _run_preflight(str(tmp_path), yes=True, no_auto=False,
                   auto_deploy_callback=lambda: None)
    assert "未从项目识别到机器可读的环境需求" in buf.getvalue()


# ── 零项目入口：自然语言建工程（v0.9.3） ───────────────────────────────────

def test_ask_without_location_scaffolds_then_deploys(monkeypatch):
    calls: dict = {}

    def _fake_scaffold(natural, *, yes, console, template_key=None):
        calls["scaffold"] = (natural, yes, template_key)
        return "/tmp/generated-flink"

    monkeypatch.setattr("deployfix.intake.intent.classify_intent",
                        lambda *a, **kw: _decision("deploy"))
    monkeypatch.setattr("deployfix.cli.main._scaffold_flow", _fake_scaffold)
    monkeypatch.setattr("deployfix.cli.main._run_diagnose",
                        lambda location, **kw: calls.setdefault("diagnose", (location, kw)))
    result = runner.invoke(app, ["ask", "帮我把 flink 用 docker 部署起来"])
    assert result.exit_code == 0
    assert calls["scaffold"] == ("帮我把 flink 用 docker 部署起来", False, None)
    assert calls["diagnose"] == ("/tmp/generated-flink", _DEPLOY_KW)


def test_ask_template_option_bypasses_matching(monkeypatch):
    calls: dict = {}

    def _fake_scaffold(natural, *, yes, console, template_key=None):
        calls["template"] = template_key
        return "/tmp/generated"

    monkeypatch.setattr("deployfix.intake.intent.classify_intent",
                        lambda *a, **kw: _decision("deploy"))
    monkeypatch.setattr("deployfix.cli.main._scaffold_flow", _fake_scaffold)
    monkeypatch.setattr("deployfix.cli.main._run_diagnose", lambda location, **kw: None)
    result = runner.invoke(app, ["ask", "随便说点什么", "--template", "flink", "--yes"])
    assert result.exit_code == 0 and calls["template"] == "flink"


def test_ask_scaffold_declined_falls_back_to_prompt(monkeypatch):
    monkeypatch.setattr("deployfix.intake.intent.classify_intent",
                        lambda *a, **kw: _decision("deploy"))
    monkeypatch.setattr("deployfix.cli.main._scaffold_flow",
                        lambda natural, *, yes, console, template_key=None: None)
    result = runner.invoke(app, ["ask", "帮我把 flink 部署起来"])
    assert result.exit_code == 1
    assert "未提供项目路径" in result.output


def test_ask_hallucinated_location_falls_back_to_scaffold(monkeypatch):
    """LLM 把组件名/占位词当路径时，不能拿它去 prepare_project，应转建工程流程。"""
    calls: dict = {}

    def _fake_scaffold(natural, *, yes, console, template_key=None):
        calls["scaffold"] = natural
        return "/tmp/generated"

    monkeypatch.setattr("deployfix.intake.intent.classify_intent",
                        lambda *a, **kw: _decision("deploy", location="flink"))
    monkeypatch.setattr("deployfix.cli.main._scaffold_flow", _fake_scaffold)
    monkeypatch.setattr("deployfix.cli.main._run_diagnose",
                        lambda location, **kw: calls.setdefault("diagnose", location))
    result = runner.invoke(app, ["ask", "帮我把 flink 用 docker 部署起来"])
    assert result.exit_code == 0
    assert calls["scaffold"] == "帮我把 flink 用 docker 部署起来"
    assert calls["diagnose"] == "/tmp/generated"
    assert "不是有效项目路径" in result.output


def test_ask_explicit_project_is_not_redirected(monkeypatch):
    """--project 显式指定（哪怕不存在）不该被改道去建工程。"""
    calls: dict = {}
    monkeypatch.setattr("deployfix.intake.intent.classify_intent",
                        lambda *a, **kw: _decision("deploy"))
    monkeypatch.setattr("deployfix.cli.main._scaffold_flow",
                        lambda natural, *, yes, console, template_key=None:
                        pytest.fail("显式 --project 不应建工程"))
    monkeypatch.setattr("deployfix.cli.main._run_diagnose",
                        lambda location, **kw: calls.setdefault("diagnose", location))
    result = runner.invoke(app, ["ask", "部署这个项目", "--project", "/nope/missing"])
    assert result.exit_code == 0
    assert calls["diagnose"] == "/nope/missing"


def test_scaffold_flow_yes_uses_defaults(monkeypatch, tmp_path):
    """--yes：不提问、取模板默认值、落到配置的工作目录。"""
    monkeypatch.setattr("deployfix.cli.main.load_config",
                        lambda: {"scaffold": {"workspace": str(tmp_path)}})
    console = Console(file=io.StringIO(), width=200, no_color=True)
    out = _scaffold_flow("帮我把 flink 用 docker 部署起来", yes=True, console=console)
    assert out == str(tmp_path / "flink")
    assert (tmp_path / "flink" / "docker-compose.yml").is_file()
    assert (tmp_path / "flink" / ".deployfix-scaffold.json").is_file()
    assert "flink" in console.file.getvalue()


def test_scaffold_flow_no_template_no_llm_fallback(monkeypatch, tmp_path):
    monkeypatch.setattr("deployfix.cli.main.load_config",
                        lambda: {"scaffold": {"llm_fallback": False}})
    console = Console(file=io.StringIO(), width=200, no_color=True)
    assert _scaffold_flow("部署一个自研中间件", yes=True, console=console) is None
    assert "没有匹配的内置组件模板" in console.file.getvalue()


def test_scaffold_flow_unknown_template_key(monkeypatch, tmp_path):
    monkeypatch.setattr("deployfix.cli.main.load_config",
                        lambda: {"scaffold": {"workspace": str(tmp_path)}})
    console = Console(file=io.StringIO(), width=200, no_color=True)
    assert _scaffold_flow("部署点东西", yes=True, console=console,
                          template_key="nope") is None
    out = console.file.getvalue()
    assert "未知组件模板" in out and "flink" in out


def test_scaffold_flow_template_key_skips_matching(monkeypatch, tmp_path):
    """--template 显式指定时，即使自然语言里没有任何组件名也能生成。"""
    monkeypatch.setattr("deployfix.cli.main.load_config",
                        lambda: {"scaffold": {"workspace": str(tmp_path)}})
    console = Console(file=io.StringIO(), width=200, no_color=True)
    out = _scaffold_flow("部署点东西", yes=True, console=console, template_key="redis")
    assert out == str(tmp_path / "redis")
    assert (tmp_path / "redis" / "docker-compose.yml").is_file()


# ── 多组件匹配：让用户选（v0.10.0） ────────────────────────────────────────

def test_choose_template_unit(monkeypatch):
    from deployfix.cli.main import _choose_template
    from deployfix.intake.scaffold import match_templates

    matches = match_templates("flink 消费 kafka")
    assert [m.template.key for m in matches] == ["flink", "kafka"]

    monkeypatch.setattr("deployfix.cli.main.typer.prompt", _fake_prompt({"请选择": "2"}))
    assert _choose_template(matches, _mk_console()).key == "kafka"

    answers = iter(["9", "1"])
    monkeypatch.setattr("deployfix.cli.main.typer.prompt", lambda *a, **kw: next(answers))
    console = _mk_console()
    assert _choose_template(matches, console).key == "flink"
    assert "请输入 1-2 或 0" in console.file.getvalue()

    monkeypatch.setattr("deployfix.cli.main.typer.prompt", _fake_prompt({"请选择": "0"}))
    assert _choose_template(matches, _mk_console()) is None


def test_scaffold_flow_multi_match_asks_and_builds_chosen(monkeypatch, tmp_path):
    monkeypatch.setattr("deployfix.cli.main.load_config",
                        lambda: {"scaffold": {"workspace": str(tmp_path)}})
    monkeypatch.setattr("deployfix.cli.main.typer.prompt",
                        _fake_prompt({"请选择": "2", "生成目录": str(tmp_path / "kafka")}))
    monkeypatch.setattr("rich.prompt.Confirm.ask", lambda *a, **kw: True)
    console = _mk_console()
    out = _scaffold_flow("帮我把 flink 消费 kafka 的数据跑起来", yes=False, console=console)
    assert out == str(tmp_path / "kafka") and (tmp_path / "kafka" / "docker-compose.yml").is_file()
    assert "匹配到多个组件" in console.file.getvalue()


def test_scaffold_flow_multi_match_yes_picks_top(monkeypatch, tmp_path):
    monkeypatch.setattr("deployfix.cli.main.load_config",
                        lambda: {"scaffold": {"workspace": str(tmp_path)}})
    console = _mk_console()
    out = _scaffold_flow("帮我把 flink 消费 kafka 的数据跑起来", yes=True, console=console)
    assert out == str(tmp_path / "flink")
    assert "按得分最高的 flink" in console.file.getvalue()


# ── 目录已存在：复用 / 覆盖 / 换目录 / 取消（v0.9.7） ──────────────────────

def _fake_prompt(mapping: dict[str, str]):
    """按提问文本前缀返回答案；未命中则回默认值（参数问答走默认）。"""

    def prompt(text, **kwargs):
        for key, value in mapping.items():
            if key in str(text):
                return value
        return kwargs.get("default", "") or ""

    return prompt


def _mk_console() -> Console:
    return Console(file=io.StringIO(), width=200, no_color=True)


def test_scaffold_existing_dir_reuse_keeps_user_files(monkeypatch, tmp_path):
    monkeypatch.setattr("deployfix.cli.main.load_config",
                        lambda: {"scaffold": {"workspace": str(tmp_path)}})
    first = _scaffold_flow("部署 flink", yes=True, console=_mk_console())
    compose = Path(first) / "docker-compose.yml"
    compose.write_text("# 用户手改过\n", encoding="utf-8")

    monkeypatch.setattr("deployfix.cli.main.typer.prompt", _fake_prompt({"请选择": "1"}))
    monkeypatch.setattr("rich.prompt.Confirm.ask", lambda *a, **kw: True)
    again = _scaffold_flow("部署 flink", yes=False, console=_mk_console())
    assert again == first
    assert compose.read_text(encoding="utf-8") == "# 用户手改过\n"     # 复用不覆盖


def test_scaffold_existing_dir_overwrite(monkeypatch, tmp_path):
    monkeypatch.setattr("deployfix.cli.main.load_config",
                        lambda: {"scaffold": {"workspace": str(tmp_path)}})
    first = _scaffold_flow("部署 flink", yes=True, console=_mk_console())
    compose = Path(first) / "docker-compose.yml"
    compose.write_text("# 用户手改过\n", encoding="utf-8")

    monkeypatch.setattr("deployfix.cli.main.typer.prompt", _fake_prompt({"请选择": "2"}))
    monkeypatch.setattr("rich.prompt.Confirm.ask", lambda *a, **kw: True)
    assert _scaffold_flow("部署 flink", yes=False, console=_mk_console()) == first
    assert "FLINK_PROPERTIES" in compose.read_text(encoding="utf-8")   # 重建覆盖


def test_scaffold_existing_dir_other_dir(monkeypatch, tmp_path):
    monkeypatch.setattr("deployfix.cli.main.load_config",
                        lambda: {"scaffold": {"workspace": str(tmp_path)}})
    first = _scaffold_flow("部署 flink", yes=True, console=_mk_console())
    other = str(tmp_path / "flink-2")
    monkeypatch.setattr("deployfix.cli.main.typer.prompt",
                        _fake_prompt({"请选择": "3", "生成目录": other}))
    monkeypatch.setattr("rich.prompt.Confirm.ask", lambda *a, **kw: True)
    again = _scaffold_flow("部署 flink", yes=False, console=_mk_console())
    assert again == other and (Path(other) / "docker-compose.yml").is_file()
    assert first != other


def test_scaffold_existing_dir_cancel(monkeypatch, tmp_path):
    monkeypatch.setattr("deployfix.cli.main.load_config",
                        lambda: {"scaffold": {"workspace": str(tmp_path)}})
    _scaffold_flow("部署 flink", yes=True, console=_mk_console())
    monkeypatch.setattr("deployfix.cli.main.typer.prompt", _fake_prompt({"请选择": "0"}))
    assert _scaffold_flow("部署 flink", yes=False, console=_mk_console()) is None


def test_ask_existing_dir_choices(monkeypatch, tmp_path):
    from deployfix.cli.main import _ask_existing_dir

    for answer, expected in [("1", "reuse"), ("2", "overwrite"), ("3", "other"),
                             ("0", None), ("取消", None)]:
        monkeypatch.setattr("deployfix.cli.main.typer.prompt", _fake_prompt({"请选择": answer}))
        assert _ask_existing_dir(tmp_path, _mk_console()) == expected


def test_ask_existing_dir_reprompts_on_bad_input(monkeypatch, tmp_path):
    from deployfix.cli.main import _ask_existing_dir

    answers = iter(["随便", "2"])
    monkeypatch.setattr("deployfix.cli.main.typer.prompt", lambda *a, **kw: next(answers))
    console = _mk_console()
    assert _ask_existing_dir(tmp_path, console) == "overwrite"
    assert "请输入 1 / 2 / 3 / 0" in console.file.getvalue()


# ── 无效路径：循环重问，而不是退出进程（v0.9.7） ───────────────────────────

def test_prompt_project_path_reprompts_until_valid(monkeypatch, tmp_path):
    from deployfix.cli.main import _prompt_project_path

    answers = iter(["/nope/missing", "  ", str(tmp_path)])
    monkeypatch.setattr("deployfix.cli.main.typer.prompt", lambda *a, **kw: next(answers))
    console = _mk_console()
    assert _prompt_project_path(console) == str(tmp_path)
    assert "不是有效目录或 git URL" in console.file.getvalue()


def test_prompt_project_path_accepts_git_url(monkeypatch):
    from deployfix.cli.main import _prompt_project_path

    monkeypatch.setattr("deployfix.cli.main.typer.prompt",
                        lambda *a, **kw: "https://github.com/apache/flink-docker.git")
    assert _prompt_project_path(_mk_console()) == "https://github.com/apache/flink-docker.git"


def test_prompt_project_path_eof_returns_none(monkeypatch):
    from deployfix.cli.main import _prompt_project_path

    def _eof(*args, **kwargs):
        raise typer.Abort()

    monkeypatch.setattr("deployfix.cli.main.typer.prompt", _eof)
    console = _mk_console()
    assert _prompt_project_path(console) is None
    assert "未提供项目路径" in console.file.getvalue()


def test_ask_reprompts_on_invalid_path_then_deploys(monkeypatch, tmp_path):
    """用户输错路径 → 重新询问；给出有效路径后正常进入部署。"""
    calls: dict = {}
    answers = iter(["/nope/missing", str(tmp_path)])
    monkeypatch.setattr("deployfix.intake.intent.classify_intent",
                        lambda *a, **kw: _decision("deploy"))
    monkeypatch.setattr("deployfix.cli.main.typer.prompt", lambda *a, **kw: next(answers))
    monkeypatch.setattr("deployfix.cli.main._run_diagnose",
                        lambda location, **kw: calls.setdefault("diagnose", location))
    result = runner.invoke(app, ["ask", "把这个项目部署起来"])
    assert result.exit_code == 0
    assert calls["diagnose"] == str(tmp_path)
    assert "不是有效目录或 git URL" in result.output


# ── 部署前自检闸门（v0.9.3） ───────────────────────────────────────────────

def _report(status: str) -> Report:
    """构造自检报告：block 项带 manual（模拟"自动修不了、需人工"）。"""
    manual = status == "block"
    return Report(checks=[Check("docker_daemon", "Docker 守护进程", status, "细节",
                                fix="手动启动 Docker Desktop", manual=manual)])


def test_selfcheck_gate_blocks_and_prints_manual_steps(monkeypatch, tmp_path):
    profile = ProjectProfile(root=tmp_path, deploy_method="compose", stack="unknown")
    monkeypatch.setattr("deployfix.cli.main.run_selfcheck", lambda **kw: _report("block"))
    console = Console(file=io.StringIO(), width=200, no_color=True)
    assert _selfcheck_gate(profile, EnvFingerprint(), {}, console) is False
    out = console.file.getvalue()
    assert "需要你手动完成" in out and "手动启动 Docker Desktop" in out
    assert "已中止" in out


def test_selfcheck_gate_passes_on_warn(monkeypatch, tmp_path):
    profile = ProjectProfile(root=tmp_path, deploy_method="compose", stack="unknown")
    monkeypatch.setattr("deployfix.cli.main.run_selfcheck", lambda **kw: _report("warn"))
    console = Console(file=io.StringIO(), width=200, no_color=True)
    assert _selfcheck_gate(profile, EnvFingerprint(), {}, console) is True


def test_selfcheck_gate_can_be_disabled(monkeypatch, tmp_path):
    profile = ProjectProfile(root=tmp_path, deploy_method="compose", stack="unknown")
    monkeypatch.setattr("deployfix.cli.main.run_selfcheck",
                        lambda **kw: pytest.fail("自检被禁用时不应执行"))
    console = Console(file=io.StringIO(), width=200, no_color=True)
    assert _selfcheck_gate(profile, EnvFingerprint(), {"selfcheck": {"enabled": False}},
                           console) is True


def test_up_blocked_by_selfcheck_exits_1(monkeypatch, tmp_path):
    monkeypatch.setattr(
        "deployfix.cli.main.prepare_project",
        lambda location, **kw: ProjectProfile(root=tmp_path, deploy_method="compose",
                                              stack="unknown"),
    )
    monkeypatch.setattr("deployfix.cli.main.collect_env", EnvFingerprint)
    monkeypatch.setattr("deployfix.cli.main.load_config", dict)
    monkeypatch.setattr("deployfix.cli.main.run_selfcheck", lambda **kw: _report("block"))
    monkeypatch.setattr("deployfix.cli.main.Agent",
                        lambda *a, **kw: pytest.fail("阻断后不应进入 Agent 循环"))
    result = runner.invoke(app, ["up", str(tmp_path)])
    assert result.exit_code == 1
    assert "需要你手动完成" in result.output


def test_selfcheck_command_system_only(monkeypatch):
    monkeypatch.setattr("deployfix.cli.main.load_config", dict)
    monkeypatch.setattr("deployfix.cli.main.collect_env", EnvFingerprint)
    monkeypatch.setattr("deployfix.cli.main.run_selfcheck",
                        lambda **kw: Report(checks=[Check("platform", "执行环境", "ok", "linux")]))
    result = runner.invoke(app, ["selfcheck"])
    assert result.exit_code == 0
    assert "部署前环境自检" in result.output


def test_selfcheck_command_exits_1_when_blocked(monkeypatch):
    monkeypatch.setattr("deployfix.cli.main.load_config", dict)
    monkeypatch.setattr("deployfix.cli.main.collect_env", EnvFingerprint)
    monkeypatch.setattr("deployfix.cli.main.run_selfcheck", lambda **kw: _report("block"))
    result = runner.invoke(app, ["selfcheck"])
    assert result.exit_code == 1


# ── 可发现性：deployfix templates（v0.10.0） ───────────────────────────────

def test_templates_command_lists_all():
    result = runner.invoke(app, ["templates"])
    assert result.exit_code == 0
    for key in ("flink", "kafka", "redis", "nginx"):
        assert key in result.output
    assert "内置组件模板" in result.output


def test_templates_command_search_and_category():
    result = runner.invoke(app, ["templates", "--search", "缓存"])
    assert result.exit_code == 0 and "redis" in result.output and "nginx" not in result.output
    result = runner.invoke(app, ["templates", "--category", "queue"])
    assert result.exit_code == 0 and "kafka" in result.output and "redis" not in result.output
    result = runner.invoke(app, ["templates", "--search", "不存在的组件"])
    assert "没有匹配的组件模板" in result.output


def test_templates_command_json_output():
    import json

    result = runner.invoke(app, ["templates", "--json"])
    assert result.exit_code == 0
    payload = json.loads(result.output)
    by_key = {row["key"]: row for row in payload}
    assert by_key["flink"]["port"] == 8081
    assert by_key["redis"]["images"] == ["redis:7-alpine"]
    assert "缓存服务" in by_key["redis"]["aliases"]
