"""v0.56.46：用户报的六件事里的 #1–#4（本地多服务 / 工程目录 / 仓库来源 / 端口）。

用户原话：

1. 「打开目录的目录应该是部署时用户指定的目录，而不是克隆的项目的地址」
2. 「确认一下本地形态部署的项目是都没有记端口吗，还是后续改造已经做完了这部分」
3. 「从远程仓库克隆的项目不应该被误认为是目录在对方机器上输入对方机器上的路径」
4. 「在我的项目中针对当前我已经部署好的项目，点击启动只能拉起前端，后端跑不起来，
   结果显示是未知状态」

根因（全部先落成代码事实，再修）：

- **#4**：`_backfill_deployed` 只取 `starts[-1].argv`（会话里**最后**启动的那一条 = 前端），
  而登记的端口是**第一个**健康目标的端口（后端）→ 点启动只起前端，端口没响应 + 有进程
  在跑 = `unknown`。真机登记（用户机器 `~/.deployfix/deployed.json`）就是证据：
  `port=8080`（后端）、`start_cmd=cmd /c D:\\test2\\deployfix-frontend-run.cmd`（前端）。
- **#1**：确认卡那一步 `_root = str(location)` —— location 是 git URL 时就登记了一条
  "工程目录 = https://…" 的假项目，界面显示出来、点「打开目录」必然打不开。
- **#3**：`deploy_options.is_remote()` 的语义是"URL 来源"，却被界面当成"另一台机器"
  （`data.remote` → 「浏览…」被禁用、提示输入对方机器上的路径）。
- **#2**：端口**有**记，但只记一个（第一个健康目标），且旧登记（v0.56.43 之前）压根没有。
"""

from __future__ import annotations

import sys
from pathlib import Path
from typing import ClassVar

import pytest
from fastapi.testclient import TestClient

import deployfix.web.app as web_app
from deployfix import deployed as dp
from deployfix import procs


@pytest.fixture
def home(tmp_path, monkeypatch) -> Path:
    import deployfix.config as cfg_mod

    monkeypatch.setenv("DEPLOYFIX_HOME", str(tmp_path))
    monkeypatch.setattr(cfg_mod, "APP_DIR", tmp_path)
    return tmp_path


def _root(tmp_path: Path, name: str = "proj") -> Path:
    root = tmp_path / name
    root.mkdir(parents=True, exist_ok=True)
    return root


def _decision(intent: str, location=None, note=""):
    from deployfix.intake.intent import IntentDecision

    return IntentDecision(intent=intent, location=location, note=note, confidence="llm")


class _FakeWorker:
    """记录构造参数的假 worker（不启动线程）。"""

    captured: ClassVar[dict] = {}

    def __init__(self, location, app_cfg, session_id, resume_of=None, mission="",
                 deploy_options=None, deploy_mode=""):
        _FakeWorker.captured.update(location=location, mission=mission)

    def start(self):
        _FakeWorker.captured["started"] = True


class _Report:
    summary = "ok"


def _profile_for(root: Path):
    """真造一个 ProjectProfile（`_backfill_deployed` 会读它的全部字段）。"""
    from deployfix.intake.discover import prepare_project

    return prepare_project(str(root))


class _Ctx:
    def __init__(self, profile):
        self.project = profile


# ── ④ 多条启动命令：都要起 ────────────────────────────────────────────────
def test_register_keeps_all_start_commands(home: Path, tmp_path: Path):
    root = _root(tmp_path)
    back = ["cmd", "/c", str(root / "deployfix-backend-run.cmd")]
    front = ["cmd", "/c", str(root / "deployfix-frontend-run.cmd")]
    row = dp.register(root=root, name="p", form="local", start_cmds=[back, front],
                      ports=[8080, 9527], start_cwd=str(root))
    assert dp.start_commands(row) == [back, front], "两条都要留下（顺序 = 启动顺序）"
    assert row.start_cmd == back, "老字段 = 第一条（老界面/老代码继续可用）"
    assert dp.known_ports(row) == [8080, 9527]
    assert row.port == 8080, "`port` 仍然是第一个（兼容）"


def test_start_commands_reads_legacy_single_command(home: Path, tmp_path: Path):
    """老登记只有 `start_cmd`（v0.56.43 写的）：读取侧必须照样能用。"""
    row = dp.register(root=_root(tmp_path), name="p", form="local",
                      start_cmd=["python", "app.py"])
    assert dp.start_commands(row) == [["python", "app.py"]]


def test_local_start_starts_every_recorded_command(home: Path, tmp_path: Path):
    """**这是用户报的那条 bug**：点「启动」必须把后端和前端都拉起来。"""
    root = _root(tmp_path)
    back = ["cmd", "/c", str(root / "backend.cmd")]
    front = ["cmd", "/c", str(root / "frontend.cmd")]
    row = dp.register(root=root, name="p", form="local", start_cmds=[back, front])
    seen: list[list[str]] = []

    def spawn(argv, cwd, r):
        seen.append(list(argv))
        return True, f"已启动 [pid={100 + len(seen)}]", 100 + len(seen)

    out = dp.start(row, spawn=spawn)
    assert seen == [back, front], "两条命令都要起，且按登记顺序"
    assert out["ok"] is True and len(out["starts"]) == 2
    assert out["pid"] == 101
    assert "成功 2 条" in out["message"]


def test_local_start_reports_partial_failure(home: Path, tmp_path: Path):
    root = _root(tmp_path)
    row = dp.register(root=root, name="p", form="local",
                      start_cmds=[["cmd", "/c", "back.cmd"], ["cmd", "/c", "front.cmd"]])

    def spawn(argv, cwd, r):
        ok = "back" in argv[-1]
        return ok, ("起好了" if ok else "端口被占用"), (1 if ok else 0)

    out = dp.start(row, spawn=spawn)
    assert out["ok"] is False, "有一条失败就不能报成功"
    assert len(out["starts"]) == 1 and len(out["failed"]) == 1
    assert "端口被占用" in out["message"]


# ── ④/#2 状态：**全部**端口都探 ───────────────────────────────────────────
def test_status_probes_every_port(home: Path, tmp_path: Path, monkeypatch):
    """前端起来了、后端没起 → 以前显示 unknown（用户看到的"未知状态"）。"""
    root = _root(tmp_path)
    row = dp.register(root=root, name="p", form="local", port=8080, ports=[8080, 9527])
    monkeypatch.setattr(dp, "_port_open", lambda port, **kw: int(port) == 9527)
    st = dp.status(row)
    assert st["state"] == "running", "只要有一个端口在监听就算在跑（不再一律 unknown）"
    assert "1/2" in st["detail"] and "8080" in st["detail"], "没响应的端口要点名"


def test_status_reports_unknown_only_when_process_without_port(home, tmp_path, monkeypatch):
    root = _root(tmp_path)
    row = dp.register(root=root, name="p", form="local", ports=[8080])
    monkeypatch.setattr(dp, "_port_open", lambda port, **kw: False)
    monkeypatch.setattr(dp.procs, "for_root", lambda r, **kw: [object()])
    st = dp.status(row)
    assert st["state"] == "unknown"
    assert "没响应" in st["detail"]


# ── ④ 老登记（只记了一半）自愈：从会话记录里补齐 ─────────────────────────────
def _session_with_services(home: Path, root: Path, session_id: str) -> None:
    """造一个真会话库：两条常驻服务（exit_code=NULL）+ 一条普通命令（exit_code=0）。"""
    from deployfix.core.session import SessionStore

    store = SessionStore(Path(home) / "sessions.db")
    store.create(session_id, root, "local", {})
    store.add_command(session_id, ["cmd", "/c", str(root / "deployfix-backend-run.cmd")],
                      2, "user_yes", None)
    store.add_command(session_id, ["cmd", "/c", str(root / "deployfix-frontend-run.cmd")],
                      2, "user_yes", None)
    store.add_command(session_id, ["cmd", "/c", "dir"], 0, "auto", 0)


def test_start_backfills_missing_commands_from_session(home: Path, tmp_path: Path):
    """**用户 `D:\\test2` 的真实场景**：老登记只有前端一条，第一次点启动要把后端补上。

    事实来源 = 会话库 `commands` 表里 `exit_code IS NULL`（会话结束时仍在跑 = 常驻服务）。
    """
    root = _root(tmp_path)
    _session_with_services(home, root, "s1")
    back = ["cmd", "/c", str(root / "deployfix-backend-run.cmd")]
    front = ["cmd", "/c", str(root / "deployfix-frontend-run.cmd")]
    row = dp.register(root=root, name="p", form="local", session_id="s1",
                      start_cmd=front)          # 老登记：只有前端
    seen: list[list[str]] = []

    def spawn(argv, cwd, r):
        seen.append(list(argv))
        return True, "ok", 1

    out = dp.start(row, spawn=spawn)
    assert seen == [back, front], "会话顺序 = 真实启动顺序（后端在前），两条都要起"
    assert out["ok"] is True
    # 补完要**落盘**：下次不用再补（幂等）
    again = next(r for r in dp.load() if Path(r.root) == root)
    assert dp.start_commands(again) == [back, front]
    assert dp.refresh_start_commands(again) == [back, front]


def test_session_open_commands_ignores_finished_and_missing(home: Path, tmp_path: Path):
    root = _root(tmp_path)
    _session_with_services(home, root, "s1")
    cmds = dp.session_open_commands("s1")
    assert len(cmds) == 2, "有退出码的命令（dir）不算常驻服务"
    assert dp.session_open_commands("") == []
    assert dp.session_open_commands("nope") == [], "读不到就当没有，绝不抛"


# ── v0.56.47：启动命令归一化（用户报的「点启动报 ✗ 但其实起来了」）──────────────
def test_dedupe_start_commands_ignores_shell_redirection():
    """真机现场：同一次重试的两条（带 `> … 2>&1` / 不带）被当成两个服务。"""
    back = ["cmd", "/c", r"D:\test\.deploy\run_backend.bat"]
    back_redir = [*back, ">", r"D:\test\backend\logs\bootstrap.log", "2>&1"]
    front = ["cmd", "/c", r"D:\test\.deploy\run_frontend.bat"]
    out = dp.dedupe_start_commands([back_redir, back, front])
    assert out == [back, front], "同一条服务只留一次，且优先留**不带重定向**的那条"
    assert dp.dedupe_start_commands([]) == []
    assert dp.dedupe_start_commands([[], ["python"]]) == [["python"]], "空命令丢弃"


def test_start_commands_cleans_dirty_registry_row(home: Path, tmp_path: Path):
    """0.56.46 写脏的登记（同一条服务记两遍）在**读**的时候就被归一化 —— 不必等重新部署。"""
    root = _root(tmp_path)
    back = ["cmd", "/c", str(root / "run_backend.bat")]
    back_redir = [*back, ">", str(root / "bootstrap.log"), "2>&1"]
    front = ["cmd", "/c", str(root / "run_frontend.bat")]
    row = dp.register(root=root, name="p", form="local", start_cmds=[back_redir, back, front])
    assert dp.start_commands(row) == [back, front]
    listed = next(item for item in dp.list_with_status() if Path(item["root"]) == root)
    assert listed["start_cmds"] == [back, front], "给界面的也必须是干净的（界面不必再实现去重）"


def test_start_only_spawns_each_service_once(home: Path, tmp_path: Path):
    """用户点一次「启动」→ 每条**服务**只起一次（以前 3 条里有 2 条是同一个后端）。"""
    root = _root(tmp_path)
    back = ["cmd", "/c", str(root / "run_backend.bat")]
    back_redir = [*back, ">", str(root / "bootstrap.log"), "2>&1"]
    front = ["cmd", "/c", str(root / "run_frontend.bat")]
    row = dp.register(root=root, name="p", form="local", start_cmds=[back_redir, back, front])
    seen: list[list[str]] = []
    dp.start(row, spawn=lambda a, c, r: (seen.append(list(a)), (True, "ok", 1))[1])
    assert seen == [back, front]


def test_refresh_start_commands_writes_back_cleaned_list(home: Path, tmp_path: Path):
    """脏登记在第一次点「启动」时被**写回**（落盘），下次连读都不用再清。"""
    root = _root(tmp_path)
    _session_with_services(home, root, "s1")
    back = ["cmd", "/c", str(root / "deployfix-backend-run.cmd")]
    front = ["cmd", "/c", str(root / "deployfix-frontend-run.cmd")]
    row = dp.register(root=root, name="p", form="local", session_id="s1",
                      start_cmds=[[*back, ">", str(root / "x.log"), "2>&1"], back, front])
    dp.refresh_start_commands(row)
    stored = next(r for r in dp.load() if Path(r.root) == root)
    assert stored.start_cmds == [back, front], "写回落盘的是归一化后的两条"
    assert stored.start_cmd == back


def test_spawn_background_reports_instant_death(home: Path, tmp_path: Path):
    """**v0.56.47**：命令"起"了却秒死（端口被占/路径不存在）必须如实报失败 —— 以前报成功。

    真机现场：会话 s4180653e13 的 #28 把 stdout 重定向到当时不存在的目录，直接秒死，
    而界面显示"已启动"；现在会拿到退出码 + 日志尾部，并且**不登记**这个死进程。
    """
    root = _root(tmp_path)
    row = dp.register(root=root, name="p", form="local")
    ok, message, pid = dp._spawn_background(
        [sys.executable, "-c", "import sys;sys.stderr.write('boom: 端口被占\\n');sys.exit(7)"],
        root, row)
    assert ok is False, "秒死不许报成功"
    assert pid > 0 and ("退出" in message or "退出了" in message)
    assert "boom" in message, "要把日志尾部当原因带回来"
    assert [p for p in procs.load() if p.pid == pid] == [], "死进程不许登记（否则「停止」会去杀空 pid）"


# ── ① 工程目录永远不能是"仓库地址" ────────────────────────────────────────
def test_register_refuses_url_as_root(home: Path, tmp_path: Path):
    """老版本把 git URL 当 root 登记了进来 —— 这条防线不许再破。"""
    with pytest.raises(ValueError) as exc:
        dp.register(root="https://gitee.com/group/app",
                    source="https://gitee.com/group/app")
    assert "必须是本机目录" in str(exc.value)


def test_open_path_refuses_url(home: Path, tmp_path: Path):
    out = dp.open_path("https://gitee.com/group/app")
    assert out["ok"] is False
    assert "不是本机目录" in out["message"]


# ── ①/#2 会话收尾回填：全部命令 + 全部端口 ───────────────────────────────
def test_backfill_records_all_started_services(home: Path, tmp_path: Path, monkeypatch):
    """真机复现：会话里先后起了 backend / frontend，回填必须两条都记下。"""
    from deployfix.web.app import SessionWorker

    root = _root(tmp_path)
    procs.record(pid=111, root=str(root), cwd=str(root),
                 argv=["cmd", "/c", str(root / "deployfix-backend-run.cmd")], port=8080)
    procs.record(pid=222, root=str(root), cwd=str(root),
                 argv=["cmd", "/c", str(root / "deployfix-frontend-run.cmd")], port=9527)
    monkeypatch.setattr(dp.procs, "for_root",
                        lambda r, **kw: [p for p in procs.load() if p.root == str(root)])

    worker = SessionWorker.__new__(SessionWorker)      # 不跑 __init__（不起线程）
    worker.location = "https://gitee.com/group/app"
    worker.session_id = "s-test"
    worker._backfill_deployed(_Ctx(_profile_for(root)), _profile_for(root), "HARVEST", _Report())

    rows = [r for r in dp.load() if Path(r.root) == root]
    assert rows, "回填必须留下登记"
    row = rows[0]
    assert len(dp.start_commands(row)) == 2, "两条启动命令都要记下来（否则点启动只起前端）"
    assert dp.known_ports(row) == [8080, 9527], "两个端口都要记下来"
    assert row.source.startswith("https://"), "仓库地址只进 source"
    assert not str(row.root).startswith("http"), "root 必须是目录"


def test_backfill_never_registers_url_root(home: Path, tmp_path: Path):
    """`self.location` 是 git URL 时，回填要用**项目真实目录**，不是 URL。"""
    from deployfix.web.app import SessionWorker

    root = _root(tmp_path)
    worker = SessionWorker.__new__(SessionWorker)
    worker.location = "git@github.com:group/app.git"
    worker.session_id = "s-test-2"
    worker._backfill_deployed(_Ctx(_profile_for(root)), _profile_for(root), "HARVEST",
                              _Report())
    assert dp.load(), "要留下登记"
    assert all(not str(r.root).startswith("git@") for r in dp.load())


# ── ③ location 的"来源类型"必须能与"远程目标"分开 ────────────────────────
def test_location_kind_separates_git_source_from_remote_target():
    from deployfix.intake import deploy_options as dopt

    assert dopt.location_kind("https://github.com/a/b") == "git"
    assert dopt.location_kind("git@github.com:a/b.git") == "git"
    assert dopt.location_kind("ssh://git@host/a") == "git"
    assert dopt.location_kind(r"D:\work\demo") == "path"
    assert dopt.location_kind("/opt/apps/demo") == "path"
    assert dopt.location_kind("") == ""
    assert dopt.is_url_source("https://github.com/a/b") is True
    assert dopt.is_url_source(r"D:\work\demo") is False
    # 历史名保留（老调用方/老文档还在用）
    assert dopt.is_remote("https://github.com/a/b") is True


def test_ask_git_url_is_not_a_remote_target(monkeypatch, tmp_path):
    """**用户报的 #3**：给一个仓库地址，界面不该说"目录在对方机器上"。"""
    monkeypatch.setenv("DEPLOYFIX_HOME", str(tmp_path / "dfhome"))
    monkeypatch.setattr("deployfix.intake.intent.classify_intent",
                        lambda text, config=None: _decision("deploy",
                                                            "https://gitee.com/g/app"))
    monkeypatch.setattr(web_app, "_load_cfg", dict)
    client = TestClient(web_app.create_app())
    body = client.post("/api/ask", json={"text": "把这个仓库部署起来"}).json()
    assert body["needs_input"] is True
    assert body["source_kind"] == "git", "来源是仓库"
    assert body["remote"] is False, "仓库地址 ≠ 另一台机器（「浏览…」必须可用）"
    dir_q = [q for q in body["questions"] if q["id"] == "deploy_dir"]
    assert dir_q and dir_q[0]["browse"] is True, "目录选择器要能用（克隆到本机）"
    assert "本机" in dir_q[0]["hint"], '话术要说清「克隆到本机」'
    assert body.get("source_note") and "本机" in body["source_note"]


def test_ask_git_url_registers_deploy_dir_not_url(monkeypatch, tmp_path):
    """**用户报的 #1**：从仓库部署时，「我的项目」里登记的必须是用户指定目录。"""
    deploy_dir = tmp_path / "deployed-here"
    monkeypatch.setenv("DEPLOYFIX_HOME", str(tmp_path / "dfhome"))
    monkeypatch.setattr("deployfix.intake.intent.classify_intent",
                        lambda text, config=None: _decision("deploy",
                                                            "https://gitee.com/g/app"))
    monkeypatch.setattr(web_app, "_load_cfg", dict)
    monkeypatch.setattr(web_app, "SessionWorker", _FakeWorker)
    client = TestClient(web_app.create_app())
    body = client.post("/api/ask", json={"text": "部署这个仓库", "confirm": True,
                                         "deploy_dir": str(deploy_dir)}).json()
    assert body.get("session_id"), body
    rows = dp.load()
    assert rows, "确认后要登记（用户指定的部署目录）"
    assert all(not str(r.root).startswith(("http", "git@")) for r in rows), \
        "绝不能把仓库地址当成工程目录登记"
    assert any(Path(r.root) == deploy_dir for r in rows), "登记的应该是用户指定的部署目录"
