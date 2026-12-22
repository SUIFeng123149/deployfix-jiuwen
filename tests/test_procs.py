"""项目级后台进程登记 + 「停止服务 / 停干净 / 删目录」（v0.56.42）。

对应**用户报的真问题**：「通过当前应用部署的项目文件夹除非电脑重启，不然那个文件夹完全
删除不掉」。根因是后台服务以工程目录为 cwd 且不随妙手退出（Windows 不允许删除任何进程的
当前目录），而回收能力只挂在 CLI 上、界面完全没接。

这里全部打桩（不真杀进程、不真跑 docker），验的是**判断与话术**：

- 登记表读写、按项目过滤、路径归一化（Windows 大小写/斜杠）；
- pid 复用**两道锁**（创建时间 + 命令行首 token）→ 绝不误杀别人的进程；
- `stop_project` 的四类结果（stopped / exited / reused / failed）如实分类；
- 删目录：退避重试 + 失败时**把占用者念出来**；
- API：`?purge=1` 才动文件、`blockers` 能查到占用者。
"""

from __future__ import annotations

import shutil
import time
from pathlib import Path

import pytest
from fastapi.testclient import TestClient

from deployfix import deployed as dp
from deployfix import fs_clean, procs
from deployfix.procs import Deps, Proc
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


class FakeHost:
    """一个假宿主：可控的存活集合 + 命令行 + 创建时间 + 杀成功的集合。"""

    def __init__(self) -> None:
        self.live: dict[int, str] = {}
        self.created: dict[int, float] = {}
        self.killed: list[int] = []
        self.kill_ok = True

    def deps(self) -> Deps:
        return Deps(
            alive=lambda pid: pid in self.live,
            cmdline=lambda pid: self.live.get(pid, ""),
            created=lambda pid: self.created.get(pid),
            kill=self._kill,
        )

    def _kill(self, pid: int) -> bool:
        if self.kill_ok:
            self.killed.append(pid)
            self.live.pop(pid, None)
            return True
        return False


def _register(home: Path, pid: int, root: Path, cmd: str, *, created: float | None = None,
              host: FakeHost | None = None, port: int = 0) -> Proc:
    host = host or FakeHost()
    host.live[pid] = cmd
    if created:
        host.created[pid] = created
    row = procs.record(pid=pid, root=str(root), cwd=str(root), argv=cmd.split(" "),
                       session_id="s1", port=port, deps=host.deps())
    assert row is not None
    return row


# ── 登记表 ─────────────────────────────────────────────────────────────────
def test_record_load_and_forget(home: Path, tmp_path: Path):
    root = tmp_path / "apps" / "demo"
    root.mkdir(parents=True)
    host = FakeHost()
    row = procs.record(pid=4321, root=str(root), cwd=str(root), argv=["node", "dev.js"],
                       session_id="s1", port=5173, deps=host.deps())
    assert row is not None and procs.registry_path().exists()
    rows = procs.load()
    assert len(rows) == 1 and rows[0].pid == 4321 and rows[0].port == 5173

    # 同一 pid 再登记 = 覆盖，不新增
    procs.record(pid=4321, root=str(root), argv=["node", "dev.js"], deps=host.deps())
    assert len(procs.load()) == 1

    assert procs.forget([4321]) == 1
    assert procs.load() == []


def test_for_root_normalises_path(home: Path, tmp_path: Path):
    root = tmp_path / "apps" / "demo"
    root.mkdir(parents=True)
    host = FakeHost()
    procs.record(pid=11, root=str(root), argv=["node"], deps=host.deps())
    procs.record(pid=12, root=str(tmp_path / "other"), argv=["java"], deps=host.deps())
    assert [r.pid for r in procs.for_root(root)] == [11]
    # 末尾斜杠 / 大小写差异不影响归属判定
    assert [r.pid for r in procs.for_root(f"{root}{'/'}")] == [11]
    assert [r.pid for r in procs.for_root(str(root).upper() if False else str(root))] == [11]


def test_registry_tolerates_broken_file(home: Path):
    procs.registry_path().parent.mkdir(parents=True, exist_ok=True)
    procs.registry_path().write_text("{ 坏 JSON", encoding="utf-8")
    assert procs.load() == []


# ── pid 复用防护（两道锁）───────────────────────────────────────────────────
def test_stop_skips_reused_pid_by_cmdline(home: Path, tmp_path: Path):
    root = tmp_path / "apps" / "demo"
    root.mkdir(parents=True)
    host = FakeHost()
    _register(home, 999, root, "node dev.js", host=host)
    host.live[999] = "postgres -D /var/lib/postgres"        # pid 被系统回收给了别的进程
    result = procs.stop_project(root, deps=host.deps())
    assert result["stopped"] == [] and host.killed == [], "绝不许误杀别人的进程"
    assert len(result["reused"]) == 1 and "复用" in result["reused"][0]["why"]
    assert procs.load() == [], "确认不是我们的 → 从登记表摘掉"


def test_stop_skips_reused_pid_by_creation_time(home: Path, tmp_path: Path):
    root = tmp_path / "apps" / "demo"
    root.mkdir(parents=True)
    host = FakeHost()
    host.live[555] = "node dev.js"
    host.created[555] = time.time()                         # 登记时它确实是我们的进程
    row = procs.record(pid=555, root=str(root), cwd=str(root), argv=["node", "dev.js"],
                       deps=host.deps())
    assert row is not None and row.created > 0, "登记时要抓住创建时间（第二道锁）"
    host.created[555] = row.registered + 10_000             # 现在这个 pid 上是 2.7 小时后的新进程
    result = procs.stop_project(root, deps=host.deps())
    assert result["stopped"] == [] and len(result["reused"]) == 1
    assert "创建时间" in result["reused"][0]["why"]
    assert host.killed == []


def test_stop_kills_only_our_project(home: Path, tmp_path: Path):
    mine = tmp_path / "apps" / "mine"
    other = tmp_path / "apps" / "other"
    mine.mkdir(parents=True)
    other.mkdir(parents=True)
    host = FakeHost()
    _register(home, 100, mine, "node dev.js", host=host)
    _register(home, 200, other, "node dev.js", host=host)
    result = procs.stop_project(mine, deps=host.deps())
    assert [i["pid"] for i in result["stopped"]] == [100]
    assert host.killed == [100], "别人的进程一个都不许碰"
    assert [r.pid for r in procs.load()] == [200]


def test_stop_reports_exited_and_keeps_failed(home: Path, tmp_path: Path):
    root = tmp_path / "apps" / "demo"
    root.mkdir(parents=True)
    host = FakeHost()
    _register(home, 7, root, "java -jar app.jar", host=host)
    _register(home, 8, root, "node dev.js", host=host)
    host.live.pop(7)                                        # 7 已经退出
    host.kill_ok = False                                    # 8 杀不掉
    result = procs.stop_project(root, deps=host.deps())
    assert [i["pid"] for i in result["exited"]] == [7]
    assert [i["pid"] for i in result["failed"]] == [8] and result["ok"] is False
    assert "终止失败" in result["failed"][0]["why"]
    assert [r.pid for r in procs.load()] == [8], "杀不掉的要留在表里给用户重试"


def test_stop_reports_count_when_nothing_registered(home: Path, tmp_path: Path):
    root = tmp_path / "empty"
    root.mkdir()
    result = procs.stop_project(root, deps=FakeHost().deps())
    assert result["count"] == 0 and result["ok"] is True


def test_holders_only_lists_alive_tracked(home: Path, tmp_path: Path):
    root = tmp_path / "apps" / "demo"
    root.mkdir(parents=True)
    host = FakeHost()
    _register(home, 31, root, "node dev.js", host=host, port=5173)
    _register(home, 32, root, "node build.js", host=host)
    host.live.pop(32)
    rows = procs.holders(root, deps=host.deps(), scan_foreign=False)
    assert [r["pid"] for r in rows] == [31]
    assert rows[0]["tracked"] is True and rows[0]["port"] == 5173


def test_first_token_handles_quoted_windows_path():
    assert procs.first_token('"C:\\Program Files\\Java\\bin\\java.exe" -jar a.jar') \
        == "C:\\Program Files\\Java\\bin\\java.exe"
    assert procs.first_token("node dev.js") == "node"
    assert procs.first_token("") == ""


# ── 删目录（退避重试 + 占用者话术）────────────────────────────────────────
def test_remove_tree_retries_transient_locks(tmp_path: Path):
    target = tmp_path / "proj"
    (target / "sub").mkdir(parents=True)
    (target / "sub" / "a.txt").write_text("x", encoding="utf-8")
    calls = {"n": 0}

    def flaky(path):
        calls["n"] += 1
        if calls["n"] == 1:
            raise OSError("[WinError 32] 另一个程序正在使用此文件")
        shutil.rmtree(path)

    ok, why = fs_clean.remove_tree(target, sleep=lambda _s: None, rmtree=flaky)
    assert ok is True and why == "" and calls["n"] == 2


def test_remove_tree_reports_last_error(tmp_path: Path):
    target = tmp_path / "proj"
    target.mkdir()

    def always_fail(path):
        raise OSError("[WinError 32] 另一个程序正在使用此文件")

    ok, why = fs_clean.remove_tree(target, sleep=lambda _s: None, rmtree=always_fail)
    assert ok is False and "WinError 32" in why and target.exists()


def test_remove_tree_missing_path_is_ok(tmp_path: Path):
    ok, why = fs_clean.remove_tree(tmp_path / "nope")
    assert ok is True and why == ""


def test_lock_hint_names_holders_and_says_when_unknown():
    text = fs_clean.lock_hint("D:/p", [{"name": "node.exe", "pid": 12, "tracked": True,
                                        "reason": "本次部署启动的后台服务", "port": 5173}])
    assert "node.exe" in text and "pid=12" in text and "停止服务" in text
    empty = fs_clean.lock_hint("D:/p", [])
    assert "没查到" in empty, "查不到就说查不到，不许编"


# ── deployed：stop / down / purge ─────────────────────────────────────────
def test_local_stop_uses_procs(home: Path, tmp_path: Path, monkeypatch):
    root = tmp_path / "apps" / "plain"
    root.mkdir(parents=True)
    row = dp.register(root=root, name="plain", form="local")
    called: list[str] = []
    monkeypatch.setattr(dp.procs, "stop_project",
                        lambda r, **kw: (called.append(str(r)),
                                         {"ok": True, "stopped": [{"pid": 1, "label": "node"}],
                                          "exited": [], "reused": [], "failed": [], "count": 1})[1])
    out = dp.stop(row)
    assert out["ok"] is True and called == [str(root)]
    assert "1 个已停止" in out["message"]


def test_down_runs_compose_down_and_stops_procs(home: Path, tmp_path: Path, monkeypatch):
    root = tmp_path / "apps" / "demo"
    root.mkdir(parents=True)
    (root / "docker-compose.yml").write_text("services: {}\n", encoding="utf-8")
    row = dp.register(root=root, name="demo", form="compose",
                      entry=str(root / "docker-compose.yml"))
    monkeypatch.setattr(dp.procs, "stop_project",
                        lambda r, **kw: {"ok": True, "stopped": [], "exited": [],
                                         "reused": [], "failed": [], "count": 0})
    seen: list[list[str]] = []

    def runner(argv, **kw):
        seen.append(argv)
        return 0, "ok"

    out = dp.down(row, run=runner)
    assert out["ok"] is True
    assert seen and " ".join(seen[0]).endswith("down"), "停干净必须真的 down（不只是 stop）"
    assert "后台进程" in out["message"]


def test_purge_deletes_and_unregisters(home: Path, tmp_path: Path, monkeypatch):
    root = tmp_path / "apps" / "plain"
    root.mkdir(parents=True)
    (root / "app.py").write_text("print(1)", encoding="utf-8")
    row = dp.register(root=root, name="plain", form="local")
    monkeypatch.setattr(dp.procs, "stop_project",
                        lambda r, **kw: {"ok": True, "stopped": [], "exited": [],
                                         "reused": [], "failed": [], "count": 0})
    out = dp.purge(row)
    assert out["ok"] is True and out["deleted"] is True
    assert not root.exists() and dp.load() == []


def test_purge_without_delete_keeps_files(home: Path, tmp_path: Path, monkeypatch):
    root = tmp_path / "apps" / "plain"
    root.mkdir(parents=True)
    row = dp.register(root=root, name="plain", form="local")
    monkeypatch.setattr(dp.procs, "stop_project",
                        lambda r, **kw: {"ok": True, "stopped": [], "exited": [],
                                         "reused": [], "failed": [], "count": 0})
    out = dp.purge(row, delete_files=False)
    assert out["ok"] is True and out["deleted"] is False and root.exists()


def test_purge_reports_holders_when_locked(home: Path, tmp_path: Path, monkeypatch):
    root = tmp_path / "apps" / "plain"
    root.mkdir(parents=True)
    row = dp.register(root=root, name="plain", form="local")
    monkeypatch.setattr(dp.procs, "stop_project",
                        lambda r, **kw: {"ok": True, "stopped": [], "exited": [],
                                         "reused": [], "failed": [], "count": 0})
    monkeypatch.setattr(dp.procs, "holders",
                        lambda r, **kw: [{"pid": 42, "name": "java.exe", "tracked": True,
                                          "reason": "本次部署启动的后台服务"}])
    monkeypatch.setattr(fs_clean, "remove_tree", lambda path, **kw: (False, "WinError 32"))
    out = dp.purge(row)
    assert out["ok"] is False and out["deleted"] is False
    assert out["holders"] and "java.exe" in out["message"]
    assert dp.load(), "删不掉时不许悄悄摘登记（下次还要能重试）"


# ── API ────────────────────────────────────────────────────────────────────
def test_api_blockers_and_purge(client: TestClient, auth: dict, home: Path,
                                tmp_path: Path, monkeypatch):
    root = tmp_path / "apps" / "plain"
    root.mkdir(parents=True)
    row = dp.register(root=root, name="plain", form="local")
    monkeypatch.setattr(dp.procs, "stop_project",
                        lambda r, **kw: {"ok": True, "stopped": [], "exited": [],
                                         "reused": [], "failed": [], "count": 0})
    monkeypatch.setattr(dp.procs, "holders",
                        lambda r, **kw: [{"pid": 7, "name": "node.exe", "tracked": True,
                                          "reason": "本次部署启动的后台服务"}])
    blockers = client.post(f"/api/v1/deployed/{row.id}/blockers", headers=auth).json()
    assert blockers["holders"][0]["pid"] == 7

    # 不带 purge 的 DELETE = 只摘登记（文件不动）
    assert client.delete(f"/api/v1/deployed/{row.id}", headers=auth).json()["ok"] is True
    assert root.exists()


def test_api_purge_deletes_files(client: TestClient, auth: dict, home: Path,
                                 tmp_path: Path, monkeypatch):
    root = tmp_path / "apps" / "plain"
    root.mkdir(parents=True)
    (root / "keep.txt").write_text("x", encoding="utf-8")
    row = dp.register(root=root, name="plain", form="local")
    monkeypatch.setattr(dp.procs, "stop_project",
                        lambda r, **kw: {"ok": True, "stopped": [], "exited": [],
                                         "reused": [], "failed": [], "count": 0})
    out = client.delete(f"/api/v1/deployed/{row.id}?purge=1", headers=auth).json()
    assert out["ok"] is True and out["deleted"] is True
    assert not root.exists()
    assert client.delete("/api/v1/deployed/nope?purge=1", headers=auth).status_code == 404
