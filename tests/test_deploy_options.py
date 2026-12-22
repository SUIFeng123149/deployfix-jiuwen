"""部署要求（v0.41.0）：路径/端口的建议、校验、渲染与落盘单测。

用户诉求：「部署的时候要向用户询问部署到哪个端口，哪个路径下」——
本模块是这条要求的公共部件，回归重点：
- 建议默认值只做"建议"（探测不到就 None，不假装知道 8080）；
- 非法输入给**人话**原因（端口越界/目录被文件占）；
- 内置模板工程：确认的端口要真的写进生成的文件（比提示词更硬的保证）；
- 渲染成会话要求时把"不许静默换端口/目录"写清楚。
"""

from __future__ import annotations

from pathlib import Path

import pytest

from deployfix.intake import deploy_options as dopt
from deployfix.intake.scaffold import (
    default_params,
    generate_project,
    get_template,
    read_meta,
)


# ── 端口解析 ──────────────────────────────────────────────────────────────
def test_parse_port_accepts_numbers_and_placeholders():
    assert dopt.parse_port("8080") == 8080
    assert dopt.parse_port(8080) == 8080
    assert dopt.parse_port('"8090"') == 8090
    for blank in (None, "", "  ", "自动", "auto", "默认", "-"):
        assert dopt.parse_port(blank) is None


def test_parse_port_rejects_garbage_with_human_reason():
    for bad in ("8080a", 0, 65536, -1, True):
        with pytest.raises(dopt.OptionsError) as exc:
            dopt.parse_port(bad)
        assert "端口" in str(exc.value)


# ── 端口探测（探测不到返回 None，不猜） ───────────────────────────────────
def test_detect_port_from_generated_project_meta(tmp_path):
    tpl = get_template("redis")
    generate_project(tpl, {"port": "6390"}, out_dir=tmp_path / "redis")
    assert read_meta(tmp_path / "redis")["ports"] == [6390]
    assert dopt.detect_port(tmp_path / "redis") == 6390


def test_detect_port_from_compose_ports_section(tmp_path):
    (tmp_path / "docker-compose.yml").write_text(
        "services:\n"
        "  web:\n"
        "    image: nginx:1.27\n"
        "    command: [\"sh\", \"-c\", \"echo 1:2\"]\n"      # 干扰项：不在 ports 段
        "    ports:\n"
        "      - \"18080:80\"\n"
        "      - 19090:90\n",
        encoding="utf-8")
    assert dopt.detect_port(tmp_path) == 18080


def test_detect_port_from_dockerfile_expose(tmp_path):
    (tmp_path / "Dockerfile").write_text("FROM python:3.12\nEXPOSE 5000\n", encoding="utf-8")
    assert dopt.detect_port(tmp_path) == 5000


def test_detect_port_unknown_and_missing_dir():
    assert dopt.detect_port(None) is None
    assert dopt.detect_port("/nonexistent-path-xyz") is None


def test_detect_port_ignores_variable_ports(tmp_path):
    """`${PORT}:80` 这种没法当数字用 → 不猜（交给用户/Agent）。"""
    (tmp_path / "docker-compose.yml").write_text(
        "services:\n  web:\n    ports:\n      - \"${PORT}:80\"\n", encoding="utf-8")
    assert dopt.detect_port(tmp_path) is None


# ── 目录校验 ──────────────────────────────────────────────────────────────
def test_normalize_dir_expands_and_rejects_file(tmp_path):
    assert dopt.normalize_dir("") == ""
    assert dopt.normalize_dir(None) == ""
    assert dopt.normalize_dir(str(tmp_path)) == str(tmp_path)
    assert dopt.normalize_dir("sub", base_dir=tmp_path) == str(tmp_path / "sub")
    file = tmp_path / "a.txt"
    file.write_text("x", encoding="utf-8")
    with pytest.raises(dopt.OptionsError) as exc:
        dopt.normalize_dir(str(file))
    assert "文件" in str(exc.value)


def test_ensure_dir_creates_and_reports_failure(tmp_path):
    target = tmp_path / "a" / "b"
    assert dopt.ensure_dir(target) == str(target) and target.is_dir()
    file = tmp_path / "f"
    file.write_text("x", encoding="utf-8")
    with pytest.raises(dopt.OptionsError):
        dopt.ensure_dir(file)


def test_normalize_combines_dir_and_port(tmp_path):
    assert dopt.normalize({"deploy_dir": str(tmp_path), "port": "8081"}) == {
        "deploy_dir": str(tmp_path), "port": 8081}
    assert dopt.normalize(None) == {"deploy_dir": "", "port": None}


def test_is_empty_and_summary():
    assert dopt.is_empty({}) and dopt.is_empty({"deploy_dir": "", "port": None})
    assert not dopt.is_empty({"port": 80})
    assert dopt.summary({}) == "使用默认部署参数"
    assert dopt.summary({"deploy_dir": "/a", "port": 80}) == "部署目录 /a；对外端口 80"


# ── 建议默认值 ────────────────────────────────────────────────────────────
def test_suggest_uses_scaffold_dir_and_template_port(tmp_path):
    tpl = get_template("nginx")
    suggest = dopt.suggest(str(tmp_path), scaffold_dir=str(tmp_path / "nginx"),
                           scaffold_port=dopt.template_default_port(tpl))
    assert suggest == {"deploy_dir": str(tmp_path / "nginx"), "port": 8080}


def test_suggest_does_not_invent_port_for_plain_dir(tmp_path):
    suggest = dopt.suggest(str(tmp_path))
    assert suggest == {"deploy_dir": str(tmp_path), "port": None}


def test_suggest_keeps_remote_location_out_of_deploy_dir():
    assert dopt.suggest("https://github.com/a/b")["deploy_dir"] == ""


# ── 模板端口落盘（硬保证） ────────────────────────────────────────────────
def test_apply_scaffold_port_maps_to_declared_param():
    assert dopt.primary_port_param(get_template("redis")) == "port"
    assert dopt.primary_port_param(get_template("flink")) == "ui_port"   # flink 用 ui_port
    assert dopt.apply_scaffold_port({"port": 6390}, {}, get_template("redis")) == {"port": "6390"}
    assert dopt.apply_scaffold_port({"port": 8082}, {}, get_template("flink")) == {"ui_port": "8082"}


def test_apply_scaffold_port_keeps_user_params_when_no_answer():
    assert dopt.apply_scaffold_port({}, {"port": "6390"}, get_template("redis")) == {"port": "6390"}


def test_confirmed_port_lands_in_generated_compose(tmp_path):
    tpl = get_template("redis")
    params = dopt.apply_scaffold_port({"port": 6391}, default_params(tpl), tpl)
    generate_project(tpl, params, out_dir=tmp_path / "redis")
    compose = (tmp_path / "redis" / "docker-compose.yml").read_text(encoding="utf-8")
    assert "6391:6379" in compose
    assert dopt.detect_port(tmp_path / "redis") == 6391


# ── 会话要求渲染 ──────────────────────────────────────────────────────────
def test_requirements_block_renders_hard_constraints():
    block = dopt.requirements_block({"deploy_dir": "/opt/apps/x", "port": 8080})
    assert "用户指定的部署要求" in block
    assert "/opt/apps/x" in block and "8080" in block
    assert "静默换端口" in block            # 不许悄悄换端口
    assert "project-directory" in block     # 目录怎么用要写清楚


def test_requirements_block_empty_when_nothing_asked():
    assert dopt.requirements_block({}) == ""
    assert dopt.requirements_block(None) == ""
    assert dopt.requirements_block({"deploy_dir": "", "port": None}) == ""


# ── 端口占用提示 ──────────────────────────────────────────────────────────
def test_port_conflict_and_probe():
    assert dopt.port_conflict(8080, [8080]) != ""
    assert dopt.port_conflict(8080, [80]) == ""
    assert dopt.port_conflict(None, [8080]) == ""
    assert dopt.probe_port_in_use(None) is False
    assert dopt.probe_port_in_use(65001) is False        # 基本没人占用


def test_no_subprocess_used_for_probing(monkeypatch):
    """确认卡当场探测端口**不能**起子进程（Windows 无控制台时会闪窗）。"""
    import subprocess

    def boom(*a, **kw):
        raise AssertionError("探测端口不该起子进程")

    monkeypatch.setattr(subprocess, "run", boom)
    monkeypatch.setattr(subprocess, "Popen", boom)
    dopt.probe_port_in_use(65002)


def test_pathlib_only_for_detect(monkeypatch, tmp_path):
    """`detect_port` 也是纯读文件（不跑 docker/git）。"""
    import subprocess

    monkeypatch.setattr(subprocess, "run", lambda *a, **kw: pytest.fail("不该起子进程"))
    (tmp_path / "docker-compose.yml").write_text(
        "services:\n  a:\n    ports:\n      - \"8080:80\"\n", encoding="utf-8")
    assert dopt.detect_port(Path(tmp_path)) == 8080
