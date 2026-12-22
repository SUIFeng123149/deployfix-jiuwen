"""v0.56.42：#4 的服务端一半 —— 项目事实落库、随终局回报下发、能现场重识别。

用户报的现象是「成功卡上的部署方式和技术栈都识别不出来」。两个叠加的根因：
①探测只在**接入那一刻**跑一次（项目常常是之后 agent 自己 clone 出来的）；
②`session_done` 的 payload 里**没有项目事实**，卡片只能读 live 的 `project_ready` 事件
（刷新页面 / 从历史打开 / 断线期间错过 → 那两行就是空的）。
"""

from __future__ import annotations

from pathlib import Path

import pytest
from fastapi.testclient import TestClient

from deployfix.core.session import SessionStore
from deployfix.web.app import create_app

TOKEN_HEADER = "X-DeployFix-Token"


@pytest.fixture
def home(tmp_path, monkeypatch) -> Path:
    # `cfg.APP_DIR` 是**导入时**算出来的常量（项目里其他测试也是这么处理的）——
    # 只设 env 的话接口仍会去读真实用户目录，测试就变成"查不到这个会话"的假失败。
    import deployfix.config as cfg_mod

    monkeypatch.setenv("DEPLOYFIX_HOME", str(tmp_path))
    monkeypatch.setattr(cfg_mod, "APP_DIR", tmp_path)
    return tmp_path


@pytest.fixture
def client(home: Path) -> TestClient:
    return TestClient(create_app())


@pytest.fixture
def auth(home: Path) -> dict:
    import deployfix.engine as engine_mod

    return {TOKEN_HEADER: engine_mod.write_token()}


# ── 会话库 ────────────────────────────────────────────────────────────────
def test_store_project_facts_roundtrip(home: Path, tmp_path: Path):
    store = SessionStore(home / "sessions.db")
    store.create("s1", tmp_path, "unknown", payload={"stack": "unknown"})
    store.set_project_facts("s1", {"stack": "java", "stacks": ["java", "node"],
                                   "deploy_method": "local", "port": 8091,
                                   "root": str(tmp_path), "blank": ""})
    facts = store.project_facts("s1")
    assert facts["stack"] == "java" and facts["deploy_method"] == "local"
    assert facts["port"] == 8091 and facts["stacks"] == ["java", "node"]
    assert "blank" not in facts, "空值不写进去（免得把已有的事实覆盖成空）"

    rec = store.get("s1")
    assert rec["facts"]["stack"] == "java" and rec["stack"] == "java"
    assert "payload" not in rec, "payload 要摊平成 facts，别把原始 JSON 漏给调用方"

    row = next(r for r in store.list() if r["id"] == "s1")
    assert row["stack"] == "java", "历史列表也要带技术栈（从历史打开才有得显示）"


# ── 接口 ──────────────────────────────────────────────────────────────────
def test_detect_endpoint_recomputes(client: TestClient, auth: dict, tmp_path: Path):
    root = tmp_path / "app"
    (root / "backend").mkdir(parents=True)
    (root / "backend" / "pom.xml").write_text("<project/>", encoding="utf-8")
    out = client.post("/api/v1/detect", headers=auth, json={"location": str(root)}).json()
    assert out["ok"] is True and out["stack"] == "java"
    assert out["deploy_method"] in ("local", "script", "unknown")

    bad = client.post("/api/v1/detect", headers=auth, json={"location": str(tmp_path / "nope")})
    assert bad.status_code == 400 and "已存在的目录" in bad.json()["message"]


def test_history_session_detail_falls_back_to_live_detect(client: TestClient, auth: dict,
                                                          home: Path, tmp_path: Path):
    """历史会话：库里没事实 → 现场重识别（项目现在就在本机）。"""
    root = tmp_path / "proj"
    (root / "frontend").mkdir(parents=True)
    (root / "frontend" / "package.json").write_text('{"name":"web"}', encoding="utf-8")
    store = SessionStore(home / "sessions.db")
    store.create("s_hist", root, "unknown", payload={"stack": "unknown"})
    store.set_state("s_hist", "HARVEST")

    detail = client.get("/api/sessions/s_hist", headers=auth).json()
    project = detail["result"]["project"]
    assert project["stack"] == "node", "库里是 unknown → 现场识别出 node"
    assert project["deploy_method"] != "", "部署方式不能是空白"


# ── v0.56.52：可访问地址（用户报的「访问地址显示成 local:8080」）──────────────
def test_access_points_local_multi_component(tmp_path: Path):
    """本地形态：后端 8080 + 前端 9527 → 两个**能打开**的地址（不是服务标签）。"""
    from deployfix.intake.discover import access_points, facts_of, prepare_project

    root = tmp_path / "proj"
    (root / "backend").mkdir(parents=True)
    (root / "backend" / "pom.xml").write_text("<project/>", encoding="utf-8")
    (root / "frontend").mkdir(parents=True)
    (root / "frontend" / "package.json").write_text(
        '{"name":"web","scripts":{"dev":"vite --port 9527"}}', encoding="utf-8")

    profile = prepare_project(str(root))
    points = access_points(profile)
    urls = [p["url"] for p in points]
    assert urls, f"本地形态必须有可访问地址（实测 points={points}）"
    assert all(url.startswith("http://localhost:") for url in urls), urls
    labels = {p["label"] for p in points}
    assert labels <= {"local", "backend", "frontend", "script"}, labels
    facts = facts_of(profile)
    assert facts["endpoints"] == points
    # 健康目标仍是"服务标签:端口"（容器/服务语义），**不**当地址用
    assert all("://" not in t for t in facts["health_targets"]), facts["health_targets"]


def test_access_points_skips_non_host_ports(tmp_path: Path):
    """k8s / systemd / 只有 expose 的容器：**不给**地址（拿不准就不给点不开的链接）。"""
    from deployfix.intake.discover import access_points
    from deployfix.models import HealthTarget, ProjectProfile

    k8s = ProjectProfile(root=tmp_path, deploy_method="k8s",
                         health_targets=[HealthTarget(compose_service="k8s:web", port=80)])
    assert access_points(k8s) == [], "k8s 的 80 不是宿主 HTTP 端口"

    compose_expose = ProjectProfile(
        root=tmp_path, deploy_method="compose",
        health_targets=[HealthTarget(compose_service="web", port=8080, origin="expose")])
    assert access_points(compose_expose) == [], "expose 是镜像内部端口，宿主访问不了"

    compose_ports = ProjectProfile(
        root=tmp_path, deploy_method="compose",
        health_targets=[HealthTarget(compose_service="web", port=8080, origin="ports")])
    assert [p["url"] for p in access_points(compose_ports)] == ["http://localhost:8080"]

    https = ProjectProfile(root=tmp_path, deploy_method="local",
                           health_targets=[HealthTarget(compose_service="local", port=8443)])
    assert [p["url"] for p in access_points(https)] == ["https://localhost:8443"]


def test_facts_of_carries_warnings_so_they_can_be_retracted(tmp_path: Path):
    """用户问的「未识别到 docker-compose.yml…是残留还是设计」：接入时是实话，
    项目就位后必须能被撤掉 —— 所以 `facts_of` 必须带 warnings（以前没有，
    刷新后的告警到不了界面/历史，那句旧话就永远挂着）。"""
    from deployfix.intake.discover import (
        WARN_EMPTY_UNKNOWN,
        facts_of,
        prepare_project,
        refresh_facts,
    )

    empty = tmp_path / "empty"
    empty.mkdir()
    profile = prepare_project(str(empty))
    assert WARN_EMPTY_UNKNOWN in profile.warnings, profile.warnings
    assert facts_of(profile)["warnings"] == profile.warnings

    # 项目就位（会话里 clone 进来的那种）→ 重新识别后旧告警消失，事实里也带新 warnings
    (empty / "pom.xml").write_text("<project/>", encoding="utf-8")
    fresh = refresh_facts(profile)
    assert WARN_EMPTY_UNKNOWN not in fresh.warnings, fresh.warnings
    assert fresh.deploy_method != "unknown", fresh.deploy_method
    assert facts_of(fresh)["warnings"] == fresh.warnings


def test_non_empty_unknown_dir_keeps_the_original_sentence(tmp_path: Path):
    """非空但真认不出形态的目录 → 保留原句（那是真的"暂不支持"，不是"代码还没到"）。"""
    from deployfix.intake.discover import WARN_NO_MANIFEST, prepare_project

    root = tmp_path / "weird"
    root.mkdir()
    (root / "notes.txt").write_text("hello", encoding="utf-8")
    profile = prepare_project(str(root))
    assert WARN_NO_MANIFEST in profile.warnings, profile.warnings
