"""已部署项目登记表（v0.56.34）：用户报的"部署成功没有持久化，下次不知道怎么启动"。

验的是**持久化 + 现算状态 + 操作回路**，全部打桩（不真跑 docker）：
- 登记/去重（同一 root 更新而不是新增）、读回、删除；
- 状态：compose ps 输出 → running/stopped/部分在跑；文件不在了 → unknown；
- start/stop/restart/logs：命令拼得对（含 `-f compose文件`）、失败如实回报；
- API：列表带状态、详情/动作/删除、不存在的 id → 404。
"""

from __future__ import annotations

from pathlib import Path

import pytest
from fastapi.testclient import TestClient

from deployfix import deployed as dp
from deployfix.web.app import create_app

TOKEN_HEADER = "X-DeployFix-Token"


@pytest.fixture
def home(tmp_path, monkeypatch) -> Path:
    monkeypatch.setenv("DEPLOYFIX_HOME", str(tmp_path))
    return tmp_path


@pytest.fixture
def client(home: Path) -> TestClient:
    return TestClient(create_app())


@pytest.fixture
def auth(home: Path) -> dict:
    import deployfix.engine as engine_mod

    return {TOKEN_HEADER: engine_mod.write_token()}


def _project(tmp_path: Path) -> Path:
    root = tmp_path / "apps" / "demo"
    root.mkdir(parents=True)
    (root / "docker-compose.yml").write_text("services:\n  web:\n    image: nginx\n",
                                             encoding="utf-8")
    return root


# ── 持久化 ─────────────────────────────────────────────────────────────────
def test_register_reads_back_and_dedupes(home: Path, tmp_path: Path):
    root = _project(tmp_path)
    first = dp.register(root=root, name="demo", form="compose",
                        entry=str(root / "docker-compose.yml"), port=8080,
                        images=["nginx:alpine"], source="https://github.com/a/demo.git")
    assert first.id and dp.registry_path().exists()
    # 同一 root 再登记 = 更新，不新增
    again = dp.register(root=root, name="demo", form="compose", port=9090, last_result="ok")
    assert again.id == first.id
    rows = dp.load()
    assert len(rows) == 1 and rows[0].port == 9090
    assert rows[0].images == ["nginx:alpine"], "没传的字段要保留"
    assert dp.get("demo").id == first.id, "按名字也能取到"


def test_remove_only_drops_registry(home: Path, tmp_path: Path):
    root = _project(tmp_path)
    row = dp.register(root=root, name="demo")
    assert dp.remove(row.id) is True
    assert dp.load() == []
    assert root.exists(), "移除登记不许动文件/容器"
    assert dp.remove("不存在") is False


# ── 现算状态 ───────────────────────────────────────────────────────────────
def test_status_running_and_stopped(home: Path, tmp_path: Path):
    root = _project(tmp_path)
    row = dp.register(root=root, name="demo", form="compose",
                      entry=str(root / "docker-compose.yml"))

    def runner(argv, **kw):
        return 0, "web running\nredis exited"

    st = dp.status(row, run=runner)
    assert st["state"] == "running" and "1/2" in st["detail"]

    def runner_stopped(argv, **kw):
        return 0, "web exited\nredis exited"

    assert dp.status(row, run=runner_stopped)["state"] == "stopped"


def test_status_unknown_when_ps_fails(home: Path, tmp_path: Path):
    root = _project(tmp_path)
    row = dp.register(root=root, name="demo", form="compose")
    st = dp.status(row, run=lambda argv, **kw: (1, "Cannot connect to the Docker daemon"))
    assert st["state"] == "unknown" and "Docker" in st["detail"]


def test_status_local_uses_port_probe(home: Path, tmp_path: Path, monkeypatch):
    row = dp.register(root=tmp_path / "plain", name="plain", form="local", port=0)
    st = dp.status(row, run=lambda argv, **kw: (0, ""))
    assert st["state"] == "unknown" and "端口" in st["detail"]


# ── 操作 ───────────────────────────────────────────────────────────────────
def test_start_stop_use_compose_file(home: Path, tmp_path: Path):
    root = _project(tmp_path)
    row = dp.register(root=root, name="demo", form="compose",
                      entry=str(root / "docker-compose.yml"))
    seen: list[list[str]] = []

    def runner(argv, **kw):
        seen.append(argv)
        return 0, "ok"

    assert dp.start(row, run=runner)["ok"] is True
    assert dp.stop(row, run=runner)["ok"] is True
    joined = " ".join(seen[0])
    assert "-f" in seen[0] and "docker-compose.yml" in joined and joined.endswith("up -d")


def test_compose_action_reports_failure(home: Path, tmp_path: Path):
    root = _project(tmp_path)
    row = dp.register(root=root, name="demo", form="compose")
    out = dp.start(row, run=lambda argv, **kw: (1, "port is already allocated"))
    assert out["ok"] is False and "already allocated" in out["message"]


def test_local_form_actions_tell_user_what_to_do(home: Path):
    row = dp.register(root="/tmp/whatever", name="plain", form="local")
    for fn in (dp.start, dp.restart):
        out = fn(row, run=lambda argv, **kw: (0, ""))
        assert out["ok"] is False and "启动脚本" in out["message"]
    # v0.56.42：本地形态的「停止」不再是"请自己看启动脚本" —— 它真的去停登记的后台进程
    # （用户报的"目录删不掉，除非重启"根因就是这些进程一直占着工程目录）。
    stopped = dp.stop(row, run=lambda argv, **kw: (0, ""))
    assert stopped["ok"] is True and "后台进程" in stopped["message"]


# ── API ────────────────────────────────────────────────────────────────────
def test_api_list_detail_actions_and_404(client: TestClient, auth: dict, home: Path,
                                        tmp_path: Path, monkeypatch):
    root = _project(tmp_path)
    row = dp.register(root=root, name="demo", form="compose", port=8080)
    # v0.56.53：这两个真函数多了 `listeners`/`parents` 形参（端口归属判定要用监听表快照），
    # 替身也要跟着收 **kw —— 否则接口层一传新参数就 TypeError（这正是它们该暴露的）
    monkeypatch.setattr(dp, "status", lambda r, run=None, **kw: {"state": "running", "detail": "1/1 个服务在跑"})
    monkeypatch.setattr(dp, "start", lambda r, run=None, **kw: {"ok": True, "message": "started"})

    lst = client.get("/api/v1/deployed", headers=auth).json()["deployed"]
    assert len(lst) == 1 and lst[0]["name"] == "demo"
    assert lst[0]["status"]["state"] == "running", "列表要带现算状态"

    detail = client.get(f"/api/v1/deployed/{row.id}", headers=auth).json()
    assert detail["item"]["port"] == 8080

    started = client.post(f"/api/v1/deployed/{row.id}/start", headers=auth).json()
    assert started["ok"] is True

    assert client.post("/api/v1/deployed/nope/start", headers=auth).status_code == 404
    assert client.post(f"/api/v1/deployed/{row.id}/不存在的动作", headers=auth).status_code == 400

    assert client.delete(f"/api/v1/deployed/{row.id}", headers=auth).json()["ok"] is True
    assert client.get("/api/v1/deployed", headers=auth).json()["deployed"] == []


def test_api_requires_token(client: TestClient, home: Path):
    assert client.get("/api/v1/deployed").status_code == 401


def test_compose_command_uses_shared_resolver(home: Path, monkeypatch):
    """v0.56.41：`deployed.py` 必须走 `services.compose.resolve_compose()`。

    守卫测试（test_compose_command.py）盯的是"不许硬编码子命令"；这条补上"**确实调了解析器**"——
    因为本机没有 compose 插件，硬编码会让「我的项目」里的 start/stop/logs 全部失败（真机踩点）。
    """
    from deployfix.services import compose as compose_mod

    monkeypatch.setattr(compose_mod, "resolve_compose", lambda **kw: ["docker-compose"])
    assert dp._compose_cmd() == ["docker-compose"]

    def boom(**kw):
        raise RuntimeError("探测炸了")

    monkeypatch.setattr(compose_mod, "resolve_compose", boom)
    assert dp._compose_cmd() == ["docker-compose"], "解析器异常时要退到独立命令，不能什么都不做"
