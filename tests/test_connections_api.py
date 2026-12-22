"""连接管理 v1 面 + 跨连接审批桥（v0.21.0 / P2）：`/api/v1/connections*`、`/api/v1/remote/*`。

这层是"能力矩阵与远程审批接进 UI"的桥：UI 只需要 HTTP + SSE，不必知道 ssh/协议细节。
测试全部**不碰网络、不碰真 ssh**：注册表落 tmp、通道注入假实现。
"""

from __future__ import annotations

import base64
import json
import threading
import time
from pathlib import Path

import pytest
from fastapi.testclient import TestClient

from deployfix import connections as cx
from deployfix import remote_deploy as rd
from deployfix.web.app import _REMOTE_BRIDGES, create_app

_TOKEN_HEADER = "X-DeployFix-Token"


@pytest.fixture
def home(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> Path:
    from deployfix import config as cfg

    monkeypatch.setattr(cfg, "APP_DIR", tmp_path)
    monkeypatch.setenv("DEPLOYFIX_HOME", str(tmp_path))
    _REMOTE_BRIDGES.clear()
    yield tmp_path
    _REMOTE_BRIDGES.clear()


@pytest.fixture
def client(home: Path) -> TestClient:
    return TestClient(create_app())


@pytest.fixture
def auth(home: Path) -> dict:
    """v1 面除 health 外都要 token：这里拿一份合法 token 的请求头。"""
    import deployfix.engine as engine_mod

    return {_TOKEN_HEADER: engine_mod.write_token()}


# ── 目标清单（不含凭据值） ─────────────────────────────────────────────────

def test_connections_list_empty(home: Path, client: TestClient, auth: dict):
    r = client.get("/api/v1/connections", headers=auth)
    assert r.status_code == 200 and r.json()["connections"] == []


def test_connections_list_has_no_secret_values(home: Path, client: TestClient, auth: dict):
    """接口只给"凭据种类"，**连私钥路径都不出**（路径会泄漏用户主目录布局）。"""
    cx.add_remote("deploy@prod-web:2222", name="prod-web", identity="~/.ssh/id_ed25519",
                  tags=["生产"])
    cx.add_remote("deploy@box5", name="box5", password="s3cret-value")
    r = client.get("/api/v1/connections", headers=auth)
    body = r.json()
    assert [row["name"] for row in body["connections"]] == ["box5", "prod-web"]
    raw = json.dumps(body, ensure_ascii=False)
    assert "s3cret-value" not in raw, "接口绝不能带凭据值"
    assert "id_ed25519" not in raw, "私钥路径也不出接口（只出 credential_kind）"
    assert "password_ref" not in raw, "keychain 引用是内部记账，不必给 UI"
    prod = next(row for row in body["connections"] if row["name"] == "prod-web")
    assert prod["credential_kind"] == "key" and prod["port"] == 2222


def test_connections_requires_token_when_engine_locked(home: Path, client: TestClient):
    """引擎有 token 文件时（= 真正在跑），不带 token 一律 401。

    注：没有 token 文件时 v1 面是开放的（开发态例外，见 docs/dev/engine.md §4）——
    所以"鉴权"这条必须**先写 token 再测**，否则测的是那个例外。
    """
    import deployfix.engine as engine_mod

    engine_mod.write_token()
    assert client.get("/api/v1/connections").status_code == 401
    token = engine_mod.read_token()
    assert client.get("/api/v1/connections",
                      headers={_TOKEN_HEADER: token}).status_code == 200


def test_connections_corrupt_registry_reports_500(home: Path, client: TestClient, auth: dict):
    cx.registry_path().write_text("{ 坏 json", encoding="utf-8")
    r = client.get("/api/v1/connections", headers=auth)
    assert r.status_code == 500 and "注册表读取失败" in r.json()["error"]["message"]


# ── 多目标能力矩阵 ─────────────────────────────────────────────────────────

def test_connection_capabilities_matrix(home: Path, client: TestClient, auth: dict,
                                        monkeypatch: pytest.MonkeyPatch):
    """矩阵端点：本机 + 远端（远端连不上 → unknown 列 + 告警）。"""
    cx.add_remote("deploy@prod-web", name="prod-web")

    def fake_collect(*_a, **kwargs):
        assert kwargs["include_local"] is True
        return cx.merge_capabilities({
            "local": {"host": {"os": "linux", "python": "3.11.2"},
                      "container": {"daemon": True, "compose": True},
                      "forms": {"systemd": True},
                      "toolchains": {"maven": {"kind": "install", "installable": True}},
                      "kb": {"mode": "bm25"}},
            "prod-web": None})

    monkeypatch.setattr(cx, "collect_capabilities", fake_collect)
    body = client.get("/api/v1/connections/capabilities", headers=auth).json()
    assert body["names"] == ["local", "prod-web"]
    assert body["dimensions"]["local"]["container"] == "yes"
    assert body["dimensions"]["local"]["toolchain"] == "maven:install"
    assert body["dimensions"]["prod-web"]["container"] == "unknown"
    assert "prod-web" in body["errors"]


def test_connections_with_capabilities_flag(home: Path, client: TestClient, auth: dict,
                                            monkeypatch: pytest.MonkeyPatch):
    monkeypatch.setattr(cx, "collect_capabilities",
                        lambda *_a, **_k: cx.merge_capabilities({"local": {}}))
    body = client.get("/api/v1/connections?capabilities=true", headers=auth).json()
    assert "capabilities" in body and body["capabilities"]["names"] == ["local"]
    plain = client.get("/api/v1/connections", headers=auth).json()
    assert "capabilities" not in plain, "默认不取能力（远端要开通道，由 UI 显式请求）"


def test_connection_capabilities_can_exclude_local(home: Path, client: TestClient, auth: dict,
                                                   monkeypatch: pytest.MonkeyPatch):
    seen: dict = {}

    def fake_collect(*_a, **kwargs):
        seen.update(kwargs)
        return cx.merge_capabilities({})

    monkeypatch.setattr(cx, "collect_capabilities", fake_collect)
    client.get("/api/v1/connections/capabilities?local=false&name=prod", headers=auth)
    assert seen["include_local"] is False and seen["remote_names"] == ["prod"]


# ── 远程会话桥：开工 + 事件流 ──────────────────────────────────────────────

def _stub_deploy(events: list[dict] | None = None, *, state: str = "DONE",
                 approval: bool = False, block: float = 0.0):
    """假编排线：把事件推给 `on_event`，必要时走一次审批，然后返回结果。"""
    def fake(entry, location, **kwargs):
        for event in (events or []):
            kwargs["on_event"](event)
        approvals = []
        if approval:
            params = {"request_id": "req-1", "tier": 2, "command": "docker compose up -d"}
            allow = kwargs["decide"](params)
            approvals.append({"request_id": "req-1", "tier": 2, "allow": allow,
                              "command": params["command"]})
        if block:
            time.sleep(block)
        return rd.RemoteDeployResult(name=entry.name, session_id="s1", location=location,
                                     state=state, summary="部署完成",
                                     events=[dict(e) for e in (events or [])],
                                     approvals=approvals)
    return fake


def test_remote_session_requires_params(home: Path, client: TestClient, auth: dict):
    r = client.post("/api/v1/remote/sessions", headers=auth, json={"connection": "prod"})
    assert r.status_code == 400 and "location" in r.json()["error"]["message"]
    r = client.post("/api/v1/remote/sessions", headers=auth, json={})
    assert r.status_code == 400


def test_remote_session_unknown_connection_404(home: Path, client: TestClient, auth: dict):
    r = client.post("/api/v1/remote/sessions", headers=auth,
                    json={"connection": "nope", "location": "/srv/app"})
    assert r.status_code == 404 and "没有这个目标" in r.json()["error"]["message"]


def test_remote_session_streams_events_and_final_result(home: Path, client: TestClient,
                                                        auth: dict,
                                                        monkeypatch: pytest.MonkeyPatch):
    cx.add_remote("deploy@prod-web", name="prod-web")
    monkeypatch.setattr(rd, "deploy", _stub_deploy([
        {"seq": 1, "type": "project_ready", "payload": {"stack": "compose"}},
        {"seq": 2, "type": "session_done", "payload": {"state": "DONE"}}]))

    started = client.post("/api/v1/remote/sessions", headers=auth,
                          json={"connection": "prod-web", "location": "/srv/app"}).json()
    bridge_id = started["bridge_id"]
    assert started["connection"] == "prod-web" and started["mission"] == "bringup"

    with client.stream("GET", f"/api/v1/remote/sessions/{bridge_id}/events",
                       headers=auth) as response:
        assert response.status_code == 200
        body = "".join(response.iter_text())
    assert "project_ready" in body and "session_done" in body
    assert "_remote_done" in body                       # 收尾帧（含最终结果）
    assert '"state": "DONE"' in body or '"state":"DONE"' in body


def test_remote_session_events_cursor_replay(home: Path, client: TestClient, auth: dict,
                                             monkeypatch: pytest.MonkeyPatch):
    """`?after=` 断线续传：只补发游标之后的事件（与本地 SSE 同语义）。"""
    cx.add_remote("deploy@prod-web", name="prod-web")
    monkeypatch.setattr(rd, "deploy", _stub_deploy([
        {"seq": 1, "type": "a", "payload": {}},
        {"seq": 2, "type": "b", "payload": {}},
        {"seq": 3, "type": "c", "payload": {}}]))
    bridge_id = client.post("/api/v1/remote/sessions", headers=auth,
                            json={"connection": "prod-web", "location": "/srv/app"}).json()["bridge_id"]
    _wait_done(bridge_id)
    with client.stream("GET", f"/api/v1/remote/sessions/{bridge_id}/events?after=2",
                       headers=auth) as response:
        body = "".join(response.iter_text())
    assert '"type": "c"' in body or '"type":"c"' in body
    assert '"type": "a"' not in body and '"type":"a"' not in body, "游标之前的不能重发"


def test_remote_session_events_unknown_bridge_404(home: Path, client: TestClient, auth: dict):
    assert client.get("/api/v1/remote/sessions/nope/events", headers=auth).status_code == 404


def test_remote_session_deploy_failure_is_reported_in_stream(home: Path, client: TestClient,
                                                             auth: dict,
                                                             monkeypatch: pytest.MonkeyPatch):
    cx.add_remote("deploy@prod-web", name="prod-web")

    def boom(*_a, **_k):
        raise OSError("ssh 不通")

    monkeypatch.setattr(rd, "deploy", boom)
    bridge_id = client.post("/api/v1/remote/sessions", headers=auth,
                            json={"connection": "prod-web", "location": "/srv/app"}).json()["bridge_id"]
    _wait_done(bridge_id)
    with client.stream("GET", f"/api/v1/remote/sessions/{bridge_id}/events",
                       headers=auth) as response:
        body = "".join(response.iter_text())
    assert "_remote_done" in body and "ssh 不通" in body


# ── 跨连接审批桥 ───────────────────────────────────────────────────────────

def test_approval_bridge_round_trip(home: Path, client: TestClient, auth: dict,
                                    monkeypatch: pytest.MonkeyPatch):
    """**核心**：远端审批请求 → 本机 UI 看到 → UI 点"允许" → 远端收到 allow=True。"""
    cx.add_remote("deploy@prod-web", name="prod-web")
    seen: list[dict] = []

    def fake(entry, location, **kwargs):
        allow = kwargs["decide"]({"request_id": "req-1", "tier": 2,
                                  "command": "docker compose up -d"})
        return rd.RemoteDeployResult(name=entry.name, session_id="s1", state="DONE",
                                     approvals=[{"request_id": "req-1", "tier": 2,
                                                 "allow": allow}])

    monkeypatch.setattr(rd, "deploy", fake)
    bridge_id = client.post("/api/v1/remote/sessions", headers=auth,
                            json={"connection": "prod-web", "location": "/srv/app"}).json()["bridge_id"]

    pending = _wait_for_approval(bridge_id)
    assert pending["request_id"] == "req-1" and pending["tier"] == 2
    assert pending["command"].startswith("docker compose") and pending["resolved"] is False

    resolved = client.post(f"/api/v1/remote/sessions/{bridge_id}/approve", headers=auth,
                           json={"request_id": "req-1", "allow": True}).json()
    assert resolved == {"resolved": True}
    _wait_done(bridge_id)
    record = _REMOTE_BRIDGES[bridge_id].approvals["req-1"]
    assert record["allow"] is True and record["resolved"] is True
    assert seen == [], "没往别处写东西"
    assert _REMOTE_BRIDGES[bridge_id].result["approvals"][0]["allow"] is True


def test_approval_bridge_rejects_unknown_request_id(home: Path, client: TestClient, auth: dict,
                                                    monkeypatch: pytest.MonkeyPatch):
    """过期/未知 `request_id` → `resolved: false`（**不报错**，与本地审批同语义）。"""
    cx.add_remote("deploy@prod-web", name="prod-web")
    monkeypatch.setattr(rd, "deploy", _stub_deploy([{"seq": 1, "type": "x", "payload": {}}]))
    bridge_id = client.post("/api/v1/remote/sessions", headers=auth,
                            json={"connection": "prod-web", "location": "/srv/app"}).json()["bridge_id"]
    _wait_done(bridge_id)
    body = client.post(f"/api/v1/remote/sessions/{bridge_id}/approve", headers=auth,
                       json={"request_id": "已经过期了", "allow": True}).json()
    assert body == {"resolved": False}


def test_approval_bridge_requires_request_id(home: Path, client: TestClient, auth: dict,
                                             monkeypatch: pytest.MonkeyPatch):
    cx.add_remote("deploy@prod-web", name="prod-web")
    monkeypatch.setattr(rd, "deploy", _stub_deploy([]))
    bridge_id = client.post("/api/v1/remote/sessions", headers=auth,
                            json={"connection": "prod-web", "location": "/srv/app"}).json()["bridge_id"]
    r = client.post(f"/api/v1/remote/sessions/{bridge_id}/approve", headers=auth, json={})
    assert r.status_code == 400 and "request_id" in r.json()["error"]["message"]


def test_approval_bridge_defaults_to_deny_when_unanswered(home: Path, client: TestClient,
                                                          auth: dict,
                                                          monkeypatch: pytest.MonkeyPatch):
    """**没人应答就拒绝**（与本地审批一致）：把超时压到极短来验证。"""
    from deployfix.web.app import _RemoteBridge

    monkeypatch.setattr(_RemoteBridge, "APPROVAL_TTL_S", 0.2)
    cx.add_remote("deploy@prod-web", name="prod-web")

    def fake(entry, location, **kwargs):
        allow = kwargs["decide"]({"request_id": "req-9", "tier": 3, "danger": True,
                                  "command": "rm -rf /srv/data"})
        return rd.RemoteDeployResult(name=entry.name, session_id="s1", state="DONE",
                                     approvals=[{"request_id": "req-9", "allow": allow}])

    monkeypatch.setattr(rd, "deploy", fake)
    bridge_id = client.post("/api/v1/remote/sessions", headers=auth,
                            json={"connection": "prod-web", "location": "/srv/app"}).json()["bridge_id"]
    _wait_done(bridge_id)
    assert _REMOTE_BRIDGES[bridge_id].approvals["req-9"]["allow"] is False


def test_approval_bridge_stop_denies_pending(home: Path, client: TestClient, auth: dict,
                                             monkeypatch: pytest.MonkeyPatch):
    """停止跟随时，**挂起的审批不能变成放行**。"""
    cx.add_remote("deploy@prod-web", name="prod-web")
    monkeypatch.setattr(rd, "deploy", _stub_deploy([], approval=True))
    bridge_id = client.post("/api/v1/remote/sessions", headers=auth,
                            json={"connection": "prod-web", "location": "/srv/app"}).json()["bridge_id"]
    _wait_for_approval(bridge_id)
    assert client.post(f"/api/v1/remote/sessions/{bridge_id}/stop", headers=auth).json() \
        == {"stopping": True, "bridge_id": bridge_id}
    _wait_done(bridge_id, timeout=10)
    assert _REMOTE_BRIDGES[bridge_id].approvals["req-1"]["allow"] is False


def test_remote_endpoints_require_token(home: Path, client: TestClient):
    """引擎锁上之后，远程会话/审批/事件流三个端点都要 token。"""
    import deployfix.engine as engine_mod

    engine_mod.write_token()
    assert client.post("/api/v1/remote/sessions", json={}).status_code == 401
    assert client.post("/api/v1/remote/sessions/x/approve", json={}).status_code == 401
    assert client.get("/api/v1/remote/sessions/x/events").status_code == 401


# ── 桥的回收 ───────────────────────────────────────────────────────────────

def test_finished_bridges_are_pruned(home: Path):
    """结束超过 TTL 的桥要回收（长跑引擎里不能无限堆积）。"""
    from deployfix.web.app import _prune_remote_bridges

    bridge = _RemoteBridge_factory()
    bridge.done = True
    bridge.finished_at = time.time() - bridge.TTL_S - 1
    _REMOTE_BRIDGES[bridge.id] = bridge
    _prune_remote_bridges()
    assert bridge.id not in _REMOTE_BRIDGES


def test_bridge_buffer_is_bounded(home: Path):
    bridge = _RemoteBridge_factory()
    for index in range(bridge.BUFFER_MAX + 50):
        bridge._on_event({"seq": index, "type": "log", "payload": {}})
    assert len(bridge.events) == bridge.BUFFER_MAX, "环形缓冲必须封顶"


# ── 小工具 ────────────────────────────────────────────────────────────────

def _RemoteBridge_factory():
    from deployfix import config as cfg
    from deployfix.web.app import _RemoteBridge

    return _RemoteBridge(cfg.load_config())


def _wait_done(bridge_id: str, *, timeout: float = 10.0) -> None:
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        bridge = _REMOTE_BRIDGES.get(bridge_id)
        if bridge is not None and bridge.done:
            return
        time.sleep(0.02)
    raise AssertionError(f"桥 {bridge_id} 没在 {timeout}s 内结束")


def _wait_for_approval(bridge_id: str, *, timeout: float = 10.0) -> dict:
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        bridge = _REMOTE_BRIDGES.get(bridge_id)
        if bridge and bridge.approvals:
            return dict(next(iter(bridge.approvals.values())))
        time.sleep(0.02)
    raise AssertionError(f"桥 {bridge_id} 没有出现待审批请求")


def test_bridge_sse_emits_heartbeat_while_waiting(home: Path, client: TestClient, auth: dict,
                                                 monkeypatch: pytest.MonkeyPatch):
    """会话还在跑时，SSE 要有心跳（否则经代理会被掐断）。

    心跳间隔是 10s（与本地 SSE 一致），所以这里让假编排线阻塞得比它久一点，
    保证流在"还没结束"的状态下至少走过一次心跳。
    """
    cx.add_remote("deploy@prod-web", name="prod-web")
    monkeypatch.setattr(rd, "deploy", _stub_deploy([{"seq": 1, "type": "x", "payload": {}}],
                                                   block=11.0))
    bridge_id = client.post("/api/v1/remote/sessions", headers=auth,
                            json={"connection": "prod-web", "location": "/srv/app"}).json()["bridge_id"]
    bridge = _REMOTE_BRIDGES[bridge_id]
    chunks: list[str] = []

    def consume() -> None:
        for chunk in bridge.sse():
            chunks.append(chunk)
            if "_remote_done" in chunk:
                break

    thread = threading.Thread(target=consume, daemon=True)
    thread.start()
    thread.join(timeout=30)
    assert not thread.is_alive(), "SSE 必须能收尾"
    assert any("_hb" in chunk for chunk in chunks), "等待期间要有心跳"


# ── v0.56.5：WebUI 登记远程目标的写接口（用户报的"界面里没法登记"）────────────
def test_connection_add_and_remove_endpoints(client, auth, monkeypatch):
    """后端能力本就有，缺的是 HTTP —— 这两条守住"界面能登记/删除"。"""
    from deployfix import connections as cx

    calls: list[tuple] = []

    class _Entry:
        name = "prod-web"

    monkeypatch.setattr(cx, "add_remote",
                        lambda spec, **kw: (calls.append(("add", spec, kw)), _Entry())[1])
    monkeypatch.setattr(cx, "list_remotes", lambda **kw: [{"name": "prod-web"}])
    monkeypatch.setattr(cx, "remove_remote",
                        lambda name, **kw: (calls.append(("remove", name)), True)[1])

    r = client.post("/api/v1/connections", json={"spec": "root@10.0.0.5:22"},
                    headers=auth)
    assert r.status_code == 200, r.text
    body = r.json()
    assert body["ok"] is True and body["name"] == "prod-web"
    assert body["connections"] == [{"name": "prod-web"}]
    assert calls[0][0] == "add" and calls[0][1] == "root@10.0.0.5:22"

    d = client.delete("/api/v1/connections/prod-web", headers=auth)
    assert d.status_code == 200 and d.json()["ok"] is True
    assert calls[-1] == ("remove", "prod-web")


def test_connection_add_requires_spec(client, auth, monkeypatch):
    from deployfix import connections as cx

    monkeypatch.setattr(cx, "add_remote", lambda *a, **k: pytest.fail("没 spec 不该去登记"))
    r = client.post("/api/v1/connections", json={"spec": ""}, headers=auth)
    assert r.status_code == 400
    assert "user@host" in r.json()["message"]


def test_connection_remove_unknown_returns_404(client, auth, monkeypatch):
    from deployfix import connections as cx

    monkeypatch.setattr(cx, "remove_remote", lambda name, **kw: False)
    r = client.delete("/api/v1/connections/nope", headers=auth)
    assert r.status_code == 404 and "没有这个连接" in r.json()["message"]


# ── v0.56.8：结构化字段（用户要的表单：名称/主机/端口/用户名/私钥/跳板机）─────────
def test_connection_add_accepts_structured_fields(client, auth, monkeypatch):
    """界面不该自己拼 `user@host:port` —— 给结构化字段，服务端拼，并透传私钥/跳板机。"""
    from deployfix import connections as cx

    seen: dict = {}

    class _Cred:
        identity = "/home/me/.deployfix/keys/prod.pem"
        password_ref = ""

    class _Entry:
        name = "prod-web"
        credential = _Cred()

    def fake_add(spec, **kw):
        seen["spec"] = spec
        seen.update(kw)
        return _Entry()

    monkeypatch.setattr(cx, "add_remote", fake_add)
    monkeypatch.setattr(cx, "list_remotes", lambda **kw: [])

    r = client.post("/api/v1/connections", headers=auth, json={
        "name": "prod-web", "host": "10.0.0.5", "port": "2222", "user": "root",
        "identity": "/home/me/.deployfix/keys/prod.pem",
        "proxy_jump": "ops@bastion.example.com:22",
    })
    assert r.status_code == 200, r.text
    assert seen["spec"] == "root@10.0.0.5:2222", "服务端应拼出 user@host:port"
    assert seen["name"] == "prod-web"
    assert seen["identity"].endswith("prod.pem"), "私钥路径要透传（对应公钥认证）"
    assert seen["proxy_jump"] == "ops@bastion.example.com:22", "跳板机要透传"
    body = r.json()
    assert body["auth"] == "key", "带私钥 → 认证方式归类为公钥"
    assert body["proxy_jump"] == "ops@bastion.example.com:22"


def test_connection_add_validates_structured_fields(client, auth, monkeypatch):
    from deployfix import connections as cx

    monkeypatch.setattr(cx, "add_remote", lambda *a, **k: pytest.fail("参数不合法不该落库"))
    for payload, frag in (
        ({"host": "1.2.3.4", "port": "70000"}, "端口"),
        ({"host": "1.2.3.4", "port": "abc"}, "端口"),
        # 跳板机校验在 host 之后：带 host 才能走到那一步
        ({"host": "1.2.3.4", "proxy_jump": "ops@bastion with space"}, "跳板机"),
        ({}, "host"),
    ):
        r = client.post("/api/v1/connections", headers=auth, json=payload)
        assert r.status_code == 400, payload
        assert frag in r.json()["message"], (payload, r.json())


def test_connection_auth_kind_reflects_credential(client, auth, monkeypatch):
    """界面要能显示"认证方式"：公钥 / 密码(keychain 引用) / agent。"""
    from deployfix.web.app import _auth_kind

    class _Key:
        identity = "/k.pem"
        password_ref = ""

    class _Pwd:
        identity = ""
        password_ref = "keychain:deployfix/x"

    class _Agent:
        identity = ""
        password_ref = ""

    assert _auth_kind(_Key()) == "key"
    assert _auth_kind(_Pwd()) == "password"
    assert _auth_kind(_Agent()) == "agent"
    assert _auth_kind(None) == "agent"


# ── v0.56.9：三种认证方式（用户要的表单）────────────────────────────────────
def test_connection_password_goes_to_keychain(client, auth, monkeypatch, tmp_path):
    """密码认证：注册表只留引用，**明文写 OS keychain**，响应不含明文。"""
    from deployfix import connections as cx
    from deployfix.web import app as app_mod

    seen: dict = {}

    class _Cred:
        identity = ""
        password_ref = "keychain:deployfix/prod"

    class _Entry:
        name = "prod"
        credential = _Cred()

    monkeypatch.setattr(cx, "add_remote",
                        lambda spec, **kw: (seen.update(kw), _Entry())[1])
    monkeypatch.setattr(cx, "list_remotes", lambda **kw: [])
    monkeypatch.setattr(app_mod, "_store_secret",
                        lambda ref, secret: (seen.update({"ref": ref, "secret": secret}), True)[1])

    r = client.post("/api/v1/connections", headers=auth, json={
        "name": "prod", "host": "10.0.0.5", "user": "root", "auth": "password",
        "password": "Sup3r-Secret-1",
    })
    assert r.status_code == 200, r.text
    assert seen["password"] == "Sup3r-Secret-1", "密码要透传给 add_remote（生成引用）"
    assert seen["secret"] == "Sup3r-Secret-1" and seen["ref"].endswith("prod"), "明文要写 keychain"
    body = r.json()
    assert body["auth"] == "password" and body["secrets_stored"]["password"] is True
    assert "Sup3r-Secret-1" not in str(body), "响应里不许出现明文"


def test_connection_password_auth_requires_password(client, auth, monkeypatch):
    from deployfix import connections as cx

    monkeypatch.setattr(cx, "add_remote", lambda *a, **k: pytest.fail("没密码不该登记"))
    r = client.post("/api/v1/connections", headers=auth,
                    json={"host": "1.2.3.4", "auth": "password", "password": ""})
    assert r.status_code == 400 and "密码" in r.json()["message"]


def test_connection_key_auth_imports_pem(client, auth, monkeypatch, tmp_path):
    """公钥认证：导入 .pem → 落 ~/.deployfix/keys（权限收紧）→ identity 指向它。"""
    from deployfix import connections as cx
    from deployfix.web import app as app_mod

    keys = tmp_path / "keys"
    monkeypatch.setattr(app_mod, "_keys_dir", lambda: keys)
    seen: dict = {}

    class _Cred:
        identity = str(keys / "prod.pem")
        password_ref = "keychain:deployfix/prod"

    class _Entry:
        name = "prod"
        credential = _Cred()

    monkeypatch.setattr(cx, "add_remote",
                        lambda spec, **kw: (seen.update(kw), _Entry())[1])
    monkeypatch.setattr(cx, "list_remotes", lambda **kw: [])
    monkeypatch.setattr(app_mod, "_store_secret", lambda ref, secret: True)

    pem = "-----BEGIN OPENSSH PRIVATE KEY-----\nabc\n-----END OPENSSH PRIVATE KEY-----"
    r = client.post("/api/v1/connections", headers=auth, json={
        "host": "10.0.0.5", "user": "root", "auth": "key",
        "key_name": "prod key", "key_pem": pem, "key_passphrase": "pp-123456",
    })
    assert r.status_code == 200, r.text
    assert seen["identity"].endswith("prod-key.pem"), f"私钥要落到 keys 目录：{seen}"
    assert (keys / "prod-key.pem").read_text(encoding="utf-8").startswith("-----BEGIN")
    mode = (keys / "prod-key.pem").stat().st_mode & 0o777
    if __import__("sys").platform != "win32":
        assert mode == 0o600, f"私钥必须只有本人可读写，实际 {oct(mode)}"
    assert r.json()["auth"] == "key"
    assert "PRIVATE KEY" not in str(r.json()), "响应里不回显私钥内容"


def test_connection_key_auth_rejects_non_pem(client, auth, monkeypatch):
    from deployfix import connections as cx

    monkeypatch.setattr(cx, "add_remote", lambda *a, **k: pytest.fail("非私钥不该登记"))
    r = client.post("/api/v1/connections", headers=auth,
                    json={"host": "1.2.3.4", "auth": "key", "key_name": "x", "key_pem": "hello"})
    assert r.status_code == 400 and "私钥" in r.json()["message"]


def test_connection_keyboard_interactive_maps_to_password(client, auth, monkeypatch):
    """keyboard-interactive 与密码走同一通道（OpenSSH 下都是 askpass）。"""
    from deployfix import connections as cx
    from deployfix.web import app as app_mod

    class _Cred:
        identity = ""
        password_ref = "keychain:deployfix/x"

    class _Entry:
        name = "x"
        credential = _Cred()

    monkeypatch.setattr(cx, "add_remote", lambda spec, **kw: _Entry())
    monkeypatch.setattr(cx, "list_remotes", lambda **kw: [])
    monkeypatch.setattr(app_mod, "_store_secret", lambda ref, secret: True)
    r = client.post("/api/v1/connections", headers=auth, json={
        "host": "1.2.3.4", "auth": "keyboard-interactive", "password": "pwd-123456"})
    assert r.status_code == 200 and r.json()["auth"] == "password"


# ── v0.56.13：测试连接（连没连上 / 对面是谁 / 是不是目标机器） ──────────────

# 主机公钥的 base64 部分必须是**合法 base64**（否则 `b64decode` 抛异常，指纹恒为空）
_KEY_BLOB = base64.b64encode(b"deployfix-test-host-key-blob-0001").decode()
_OTHER_BLOB = base64.b64encode(b"deployfix-other-host-key-blob-02").decode()


def _expected_fp(blob: str = _KEY_BLOB) -> str:
    import hashlib

    return "SHA256:" + base64.b64encode(hashlib.sha256(base64.b64decode(blob)).digest()).decode().rstrip("=")


def _fake_health(monkeypatch, *, ok: bool, detail: str = "linux/x86_64｜python 3.11.9",
                 error: str = "", advice: str = ""):
    """把 `check_health` 换成假实现（不碰网络），只考端点契约与指纹逻辑。"""
    from deployfix.connections import HealthResult

    def fake(entry, *, runner=None, timeout=30):
        return HealthResult(name=entry.name, ok=ok, detail=detail if ok else error,
                            advice="" if ok else (advice or "先手工 ssh 连一次"),
                            elapsed_ms=42,
                            probe={"reachable": ok, "os": "linux", "arch": "x86_64",
                                   "python": "/usr/bin/python3", "python_version": "3.11.9",
                                   "installed": True, "installed_version": "0.56.13",
                                   "error": "" if ok else error})

    monkeypatch.setattr(cx, "check_health", fake)


def _fake_keyscan(monkeypatch, *, line: str | None = None, missing: bool = False,
                  ssh_ok: bool = True):
    """假的 `ssh` / `ssh-keyscan`：默认本机 ssh 正常，keyscan 返回一行 ed25519 主机公钥。"""
    import subprocess

    def fake_run(argv, **kwargs):
        if missing:
            raise FileNotFoundError(argv[0] if argv else "ssh")
        if argv and argv[0] == "ssh":            # 本机 ssh 存活自检（`ssh -V`）
            if not ssh_ok:
                return subprocess.CompletedProcess(argv, 255, stdout=b"", stderr=b"")
            return subprocess.CompletedProcess(argv, 0, stdout=b"", stderr=b"OpenSSH_9.6p1")
        out = "" if line is None else (line + "\n")
        return subprocess.CompletedProcess(argv, 0, stdout=out.encode(), stderr=b"")

    monkeypatch.setattr(subprocess, "run", fake_run)


def test_probe_unknown_connection_404(home: Path, client: TestClient, auth: dict):
    r = client.post("/api/v1/connections/nope/probe", headers=auth)
    assert r.status_code == 404 and "没有这个连接" in r.json()["message"]


def test_probe_requires_token(home: Path, client: TestClient):
    """探针会去连远端 —— 绝不能无 token 触发（先写 token 才测得到真实的鉴权）。"""
    import deployfix.engine as engine_mod

    engine_mod.write_token()
    assert client.post("/api/v1/connections/x/probe").status_code == 401


def test_probe_reports_reachability_and_identity(home: Path, client: TestClient, auth: dict,
                                                 monkeypatch: pytest.MonkeyPatch):
    """可达时要说清：目标、远端 python、耗时、主机指纹（供与已知指纹比对）。"""
    cx.add_remote("deploy@box5:2222", name="box5")
    _fake_health(monkeypatch, ok=True)
    _fake_keyscan(monkeypatch, line=f"box5 ssh-ed25519 {_KEY_BLOB}")
    r = client.post("/api/v1/connections/box5/probe", headers=auth)
    assert r.status_code == 200, r.text
    d = r.json()
    assert d["reachable"] is True and d["target"] == "deploy@box5" and d["port"] == 2222
    assert d["probe"]["python_version"] == "3.11.9", "远端事实要带回来"
    assert d["host_key"] == _expected_fp() and d["host_key_type"] == "ssh-ed25519"
    assert d["host_key_changed"] is False, "首次探测只记录，不该报变化"
    assert d["elapsed_s"] >= 0

    # 写回登记表：下次开列表就能看到"上次可达 ✓"和指纹
    stored = cx.get_remote("box5")
    assert stored.last_probe.get("host_key") == _expected_fp()
    assert stored.last_probe.get("reachable") is True and stored.last_seen_at
    row = next(x for x in cx.list_remotes() if x["name"] == "box5")
    assert row["last_probe"]["host_key"] == _expected_fp()


def test_probe_unreachable_keeps_human_advice(home: Path, client: TestClient, auth: dict,
                                              monkeypatch: pytest.MonkeyPatch):
    """连不上时必须有"下一步怎么办"，且仍然 HTTP 200（这是体检结论，不是接口错误）。"""
    cx.add_remote("deploy@box5", name="box5")
    _fake_health(monkeypatch, ok=False, error="Permission denied (publickey).",
                 advice="认证失败：把公钥加到目标机（ssh-copy-id deploy@box5）")
    _fake_keyscan(monkeypatch, line=f"box5 ssh-ed25519 {_KEY_BLOB}")
    r = client.post("/api/v1/connections/box5/probe", headers=auth)
    assert r.status_code == 200
    d = r.json()
    assert d["reachable"] is False and "Permission denied" in d["detail"]
    assert "ssh-copy-id" in d["advice"], "建议要能直接照做"
    assert d["host_key"] == _expected_fp(), "连不上也要记指纹（下次才比得出来）"


def test_probe_alerts_when_host_key_changes(home: Path, client: TestClient, auth: dict,
                                            monkeypatch: pytest.MonkeyPatch):
    """指纹变了 = 中间人或机器重装：必须显式告警并保留上一次的值。"""
    cx.add_remote("deploy@box5", name="box5")
    _fake_health(monkeypatch, ok=True)
    _fake_keyscan(monkeypatch, line=f"box5 ssh-ed25519 {_KEY_BLOB}")
    assert client.post("/api/v1/connections/box5/probe", headers=auth).json()["host_key_changed"] is False

    # 换了主机密钥（另一台机器冒充 / 目标机重装）
    other = _OTHER_BLOB
    _fake_keyscan(monkeypatch, line=f"box5 ssh-ed25519 {other}")
    d = client.post("/api/v1/connections/box5/probe", headers=auth).json()
    assert d["host_key_changed"] is True
    assert d["host_key"] == _expected_fp(other) and d["host_key_before"] == _expected_fp()
    assert cx.get_remote("box5").last_probe.get("host_key_changed") is True, "告警要落盘，列表才标得出来"


def test_probe_survives_missing_keyscan(home: Path, client: TestClient, auth: dict,
                                        monkeypatch: pytest.MonkeyPatch):
    """没有 ssh-keyscan（或取指纹失败）不能毁掉连通性结论，只降级说明。"""
    cx.add_remote("deploy@box5", name="box5")
    _fake_health(monkeypatch, ok=True)
    _fake_keyscan(monkeypatch, missing=True)
    r = client.post("/api/v1/connections/box5/probe", headers=auth)
    assert r.status_code == 200
    d = r.json()
    assert d["reachable"] is True and d["host_key"] == ""
    assert "ssh-keyscan" in d.get("fingerprint_note", "")
    assert d["host_key_changed"] is False


def test_probe_never_echoes_secret(home: Path, client: TestClient, auth: dict,
                                   monkeypatch: pytest.MonkeyPatch):
    """响应是给界面看的：**不许回显任何密钥/密码**（私钥路径也不出）。"""
    cx.add_remote("deploy@box5", name="box5", password="s3cret-value")
    _fake_health(monkeypatch, ok=True)
    _fake_keyscan(monkeypatch, line=f"box5 ssh-ed25519 {_KEY_BLOB}")
    body = client.post("/api/v1/connections/box5/probe", headers=auth).text
    assert "s3cret-value" not in body
    assert "PRIVATE KEY" not in body and "id_ed25519" not in body


def test_probe_prefers_ed25519_among_host_keys(home: Path, client: TestClient, auth: dict,
                                               monkeypatch: pytest.MonkeyPatch):
    """`ssh-keyscan` 默认每台机器给多种密钥：指纹要**优先 ed25519**（同一台机器换密钥类型
    会让指纹对不上，用户就白比对了）。"""
    cx.add_remote("deploy@box5", name="box5")
    _fake_health(monkeypatch, ok=True)
    rsa = base64.b64encode(b"deployfix-test-rsa-host-key-0001").decode()
    line = f"box5 ssh-rsa {rsa}\nbox5 ssh-ed25519 {_KEY_BLOB}"
    _fake_keyscan(monkeypatch, line=line)
    d = client.post("/api/v1/connections/box5/probe", headers=auth).json()
    assert d["host_key_type"] == "ssh-ed25519"
    assert d["host_key"] == _expected_fp()


def test_probe_blames_local_ssh_when_it_is_broken(home: Path, client: TestClient, auth: dict,
                                                  monkeypatch: pytest.MonkeyPatch):
    """真机踩到（Windows）：`ssh` 退出码 255 且**零输出** → 界面只剩「SSH 失败（退出码 255）：」。

    探针现在要先做本机自检（`ssh -V`），并在"失败原因其实是空的"时给出可执行的下一步 ——
    否则用户分不清"目标连不上"还是"本机 ssh 坏了"（这正是用户报的那个困惑）。
    """
    cx.add_remote("deploy@box5", name="box5")
    _fake_health(monkeypatch, ok=False, error="SSH 失败（退出码 255）：", advice="")
    _fake_keyscan(monkeypatch, line=None, ssh_ok=False)
    d = client.post("/api/v1/connections/box5/probe", headers=auth).json()
    assert "本机 ssh 客户端跑不起来" in d["ssh_local_note"], "要把'本机 ssh 坏了'说出来"
    assert "ssh deploy@box5 -p 22" in d["advice"], "要给能直接照做的手工命令"
    assert d["ssh_local"] == "", "自检没输出就是没输出，不编"
    assert "本机 ssh" in d["fingerprint_note"], "指纹拿不到的原因里也要提到本机工具这一支"


def test_probe_reports_healthy_local_ssh(home: Path, client: TestClient, auth: dict,
                                        monkeypatch: pytest.MonkeyPatch):
    """本机 ssh 正常时不打扰用户（只把版本放进 ssh_local，不加任何 note）。"""
    cx.add_remote("deploy@box5", name="box5")
    _fake_health(monkeypatch, ok=True)
    _fake_keyscan(monkeypatch, line=f"box5 ssh-ed25519 {_KEY_BLOB}")
    d = client.post("/api/v1/connections/box5/probe", headers=auth).json()
    assert d["ssh_local"] == "OpenSSH_9.6p1"
    assert "ssh_local_note" not in d


def test_v1_accepts_token_via_query_for_sse(home: Path, client: TestClient):
    """v0.56.15：浏览器 `EventSource` **不能设请求头** → SSE 只能靠 `?token=`。

    修之前中间件只认头 ⇒ 远程会话的事件流从浏览器里**永远 401**（用户报的"连上之后看不到
    远端状态、没有正经的会话窗口"，界面只会立刻显示"事件流断开"）。
    """
    import deployfix.engine as engine_mod

    token = engine_mod.write_token()
    assert client.get("/api/v1/connections").status_code == 401
    assert client.get("/api/v1/connections", headers={_TOKEN_HEADER: token}).status_code == 200
    assert client.get(f"/api/v1/connections?token={token}").status_code == 200
    assert client.get("/api/v1/connections?token=wrong").status_code == 401
    assert client.get("/api/v1/health").status_code == 200, "health 仍免鉴权"


def test_remote_session_events_stream_requires_token(home: Path, client: TestClient):
    """事件流也要鉴权：没 token 401，带 `?token=` 才拿得到流（404 之外的正常路径）。"""
    import deployfix.engine as engine_mod

    token = engine_mod.write_token()
    assert client.get("/api/v1/remote/sessions/nope/events").status_code == 401
    r = client.get(f"/api/v1/remote/sessions/nope/events?token={token}")
    assert r.status_code == 404, "带 token 后应走到「没有这个会话」而不是 401"
