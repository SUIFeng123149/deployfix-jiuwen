"""容器环境前置提示的接线单测（v0.45.0）。

用户场景：Windows 上既没装 WSL 也没装 Docker Desktop，却选了 docker 模板 —— 老实现一路走到
「开始部署」才在自检里被拦，而且那条提示假设 Docker Desktop 已装。现在：
1. `/api/meta` 带 `container_env`（前端首屏/模板库据此提示）；
2. `/api/ask` 的**确认卡**带 `container_env_warning`（含分层步骤）；
3. 前端三处（卡片标注 + 点击提示 + 首屏横幅）都接着这份数据。
"""

from __future__ import annotations

from pathlib import Path
from typing import ClassVar

from fastapi.testclient import TestClient

import deployfix.web.app as web_app
from deployfix.web.app import create_app

client = TestClient(create_app())

NOT_READY = {
    "ready": False, "state": "wsl_missing",
    "headline": "本机既没有 Docker Desktop，也没有可用的 WSL",
    "steps": ["① 先启用 WSL2：以管理员身份执行 `wsl --install`，然后重启电脑；",
              "③ 再装 Docker Desktop；"],
    "actions": ["install_wsl", "install_docker_desktop"],
    "platform": "win32", "detail": "", "wsl_available": False, "desktop_installed": False,
    "ostype": "",
}
READY = {"ready": True, "state": "ready", "headline": "容器环境就绪：本机 Docker 跑的是 Linux 容器",
         "steps": [], "actions": [], "platform": "win32", "detail": "", "wsl_available": True,
         "desktop_installed": True, "ostype": "linux"}


def _decision(intent: str, location=None, note=""):
    from deployfix.intake.intent import IntentDecision

    return IntentDecision(intent=intent, location=location, note=note, confidence="llm")


class _FakeWorker:
    captured: ClassVar[dict] = {}

    def __init__(self, location, app_cfg, session_id, resume_of=None, mission="",
                 deploy_options=None, deploy_mode=""):
        _FakeWorker.captured.update({"location": location, "mission": mission})

    def start(self):
        _FakeWorker.captured["started"] = True


# ── ① /api/meta ───────────────────────────────────────────────────────────
def test_meta_reports_container_env(monkeypatch):
    monkeypatch.setattr(web_app, "_container_env_summary", lambda *a, **kw: dict(NOT_READY))
    body = client.get("/api/meta").json()
    env = body["container_env"]
    assert env["ready"] is False and env["state"] == "wsl_missing"
    assert env["headline"] and env["steps"]


def test_meta_container_env_failure_does_not_break_meta(monkeypatch):
    """探测炸了也不能让 /api/meta 塌掉（前端首屏全靠它）。"""

    def boom(*a, **kw):
        raise RuntimeError("probe exploded")

    monkeypatch.setattr("deployfix.container_env.summary_for_ui", boom)
    body = client.get("/api/meta")
    assert body.status_code == 200
    env = body.json()["container_env"]
    assert env["ready"] is False and env["state"] == "unknown"
    assert env["steps"] and "exploded" in env["detail"]


# ── ② 确认卡上的警示 ───────────────────────────────────────────────────────
def _ask_setup(monkeypatch, tmp_path: Path) -> None:
    (tmp_path / "docker-compose.yml").write_text("services: {}\n", encoding="utf-8")
    monkeypatch.setattr("deployfix.intake.intent.classify_intent",
                        lambda text, config=None: _decision("deploy", str(tmp_path)))
    monkeypatch.setattr(web_app, "_load_cfg", dict)
    monkeypatch.setattr(web_app, "SessionWorker", _FakeWorker)


def test_confirm_payload_warns_when_container_env_missing(monkeypatch, tmp_path):
    _ask_setup(monkeypatch, tmp_path)
    monkeypatch.setattr(web_app, "_container_env_warning", lambda *a, **kw: dict(NOT_READY))
    body = client.post("/api/ask", json={"text": "部署这个项目", "project": str(tmp_path)}).json()
    assert body["needs_input"] is True                    # 仍然先问路径/端口
    warn = body["container_env_warning"]
    assert warn["state"] == "wsl_missing" and warn["steps"]
    assert "wsl --install" in " ".join(warn["steps"])
    assert any("容器环境未就绪" in w for w in body["warnings"])


def test_confirm_payload_silent_when_env_ready(monkeypatch, tmp_path):
    _ask_setup(monkeypatch, tmp_path)
    monkeypatch.setattr(web_app, "_container_env_warning", lambda *a, **kw: None)
    body = client.post("/api/ask", json={"text": "部署这个项目", "project": str(tmp_path)}).json()
    assert body["container_env_warning"] is None
    assert not any("容器环境" in w for w in body["warnings"])


def test_warning_skipped_for_local_mode(monkeypatch, tmp_path):
    """本地部署模式不需要容器：没有必须提示的容器缺口（探测就绪时也不提示）。"""
    (tmp_path / "package.json").write_text('{"name":"x"}', encoding="utf-8")
    monkeypatch.setattr("deployfix.intake.intent.classify_intent",
                        lambda text, config=None: _decision("deploy", str(tmp_path)))
    monkeypatch.setattr(web_app, "_load_cfg", lambda: {"deploy": {"mode": "local"}})
    monkeypatch.setattr(web_app, "SessionWorker", _FakeWorker)
    monkeypatch.setattr(web_app, "_container_env_warning", lambda *a, **kw: dict(NOT_READY))
    body = client.post("/api/ask", json={"text": "部署这个项目", "project": str(tmp_path)}).json()
    # local 模式 + local 形态项目：不涉及容器 → 不该拿容器缺口吓人
    assert body.get("container_env_warning") is None


# ── ③ 前端接线（源码守卫；前端无构建、无 DOM 测试）────────────────────────
def _html() -> str:
    return (Path(web_app.STATIC_DIR) / "index.html").read_text(encoding="utf-8")


def test_ui_reads_container_env_and_wires_prompts():
    html = _html()
    assert "S.meta.container_env" in html or "meta.container_env" in html
    for marker in ("containerEnvWarning", "containerEnvNotice", "showEnvSteps",
                   "checkContainerEnvFirstRun", "container_env_warning", "env-warn", "lib-warn"):
        assert marker in html, f"前端缺少 {marker}"
    assert "checkContainerEnvFirstRun()" in html, "首屏没调它（要在 boot 里）"


def test_ui_env_warning_block_is_opaque_and_readable():
    """警示块用 warn 语义 token（不许写死颜色，深/浅两套都要能看）。"""
    html = _html()
    for css in (".lib-warn {", ".confirm .env-warn {"):
        start = html.index(css)
        rule = html[start:html.index("}", start)]
        assert "var(--warn" in rule, f"{css} 必须用 warn 主题 token"
        assert "#" not in rule and "rgba(" not in rule


def test_ui_template_card_warns_before_deploy():
    """模板卡片上就要有警示（而不是等用户点了部署）。"""
    html = _html()
    start = html.index("function renderLibrary()")
    body = html[start:start + 4200]
    assert "containerEnvWarning()" in body, "模板卡片没读容器环境状态"
    assert "lib-warn" in body and "envfix" in body
    assert "本机容器环境未就绪" in body
