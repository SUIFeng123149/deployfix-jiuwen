"""v0.56.47：端口占用者识别 —— **不许静默 kill 别的已登记项目**。

真机现场（会话 `se65fe85162`，2026-09-16 14:40，`sessions.db` 原样）：
新部署 `D:\test2` 要 8080/9527，而这两个端口被**另一个已登记项目 `D:\test`** 的
java(pid 27096)/node(pid 21128) 占着，模型直接：

    taskkill /PID 27096 /F
    taskkill /PID 21128 /F

把旧项目的服务杀了 —— 用户没被告知、也没有选择（摘要里写得很坦白："已终止这两个旧进程"）。
这一层把占用者查清楚（含"是不是妙手自己的项目"），让界面/提示词能**先问用户**。
"""

from __future__ import annotations

from pathlib import Path

import pytest

from deployfix import deployed as dp
from deployfix import procs


@pytest.fixture
def home(tmp_path, monkeypatch) -> Path:
    import deployfix.config as cfg_mod

    monkeypatch.setenv("DEPLOYFIX_HOME", str(tmp_path))
    monkeypatch.setattr(cfg_mod, "APP_DIR", tmp_path)
    return tmp_path


def _listener(port: int, pid: int, local: str = "0.0.0.0") -> dict:
    return {"proto": "tcp", "local": f"{local}:{port}", "port": port, "pid": pid}


def test_port_owner_marks_registered_project(home: Path, tmp_path: Path, monkeypatch):
    """占用者是**已登记项目**（procs.json 里的 pid）→ 报告里必须点名那个项目。"""
    root = tmp_path / "test"
    root.mkdir()
    other = tmp_path / "test2"
    other.mkdir()
    dp.register(root=root, name="test", form="local", ports=[8080, 9527])
    dp.register(root=other, name="test2", form="local", ports=[8080, 9527])
    procs.record(pid=27096, root=str(root), cwd=str(root),
                 argv=["java", "-jar", "music.jar"], port=8080)
    monkeypatch.setattr(dp, "_process_cmdline", lambda pid: f"java -jar {root}\\music.jar")

    report = dp.port_conflict_report(8080, listeners=[_listener(8080, 27096)])
    assert report["registered"] is True and report["project"] == "test"
    assert str(root) in report["message"]
    for token in ("不要直接 taskkill", "停掉", "换一个端口", "取消", "另一个已登记项目"):
        assert token in report["message"], f"给用户的三个选择里缺 {token}"


def test_port_owner_unknown_process_is_not_claimed_as_project(home: Path, tmp_path: Path,
                                                             monkeypatch):
    root = tmp_path / "proj"
    root.mkdir()
    dp.register(root=root, name="proj", form="local", ports=[8080])
    monkeypatch.setattr(dp, "_process_cmdline", lambda pid: r"C:\Other\tool.exe --serve")
    report = dp.port_conflict_report(8080, listeners=[_listener(8080, 4242)])
    assert report["registered"] is False and report["project"] == ""
    assert "其它进程" in report["message"] and "不要直接杀" in report["message"]


def test_port_owner_matches_by_project_dir_in_cmdline(home: Path, tmp_path: Path,
                                                     monkeypatch):
    """pid 不在 procs.json 里时，退回按"命令行里出现工程目录"匹配（旧实例常见）。"""
    root = tmp_path / "test"
    root.mkdir()
    dp.register(root=root, name="test", form="local", ports=[8080])
    monkeypatch.setattr(dp, "_process_cmdline",
                        lambda pid: f'java -jar "{root}\\backend\\target\\music.jar"')
    report = dp.port_conflict_report(8080, listeners=[_listener(8080, 99999)])
    assert report["registered"] is True and report["project"] == "test"


def test_port_owner_walks_up_to_registered_parent(home: Path, tmp_path: Path, monkeypatch):
    """**真机形态**：监听端口的是子进程（java），登记的是我们起的 cmd —— 顺父链上溯。"""
    root = tmp_path / "test"
    root.mkdir()
    dp.register(root=root, name="test", form="local", ports=[8080])
    procs.record(pid=17956, root=str(root), cwd=str(root),
                 argv=["cmd", "/c", r"D:\test\.deploy\run_backend.bat"], port=8080)
    # java(34404) → cmd(33580) → cmd(17956，登记在册)
    monkeypatch.setattr(dp, "_process_cmdline",
                        lambda pid: r'"C:\Program Files\Java\jdk-21\bin\java.exe" -jar target\music-1.0.0.jar')
    report = dp.port_conflict_report(8080, listeners=[_listener(8080, 34404)],
                                     parents={34404: 33580, 33580: 17956, 17956: 20076})
    assert report["registered"] is True and report["project"] == "test"
    assert "test" in report["message"]


def test_port_owner_empty_when_nobody_listens(home: Path, tmp_path: Path):
    assert dp.port_owners(8080, listeners=[_listener(9527, 1)]) == []
    assert dp.port_conflict_report(8080, listeners=[]) == {}
    assert dp.port_owners(0) == []


def test_start_warns_when_holder_is_not_attributable(home: Path, tmp_path: Path,
                                                     monkeypatch):
    """占用者**认不出是哪个登记项目**时：仍然启动，但结果里先说清（不替用户决定）。

    v0.56.53 起的契约分两半：
    - 占用者是**别的已登记项目**（`port_attribution` 能认定）→ **不启动**，给三条出路
      （见 `test_start_refuses_when_port_held_by_another_project`）；
    - 占用者认不出来（可能是本项目自己没登记的残留进程）→ 只提示、照常启动 —— 就是这条。
    """
    mine = tmp_path / "mine"
    mine.mkdir()
    theirs = tmp_path / "theirs"
    theirs.mkdir()
    dp.register(root=theirs, name="theirs", form="local", ports=[8080])
    row = dp.register(root=mine, name="mine", form="local",
                      start_cmd=["cmd", "/c", "run.bat"], ports=[8080])
    monkeypatch.setattr(dp.procs, "Deps",
                        lambda: __import__("deployfix.procs", fromlist=["Deps"]).Deps(
                            alive=lambda pid: False, cmdline=lambda pid: "",
                            created=lambda pid: None, kill=lambda pid: True))
    monkeypatch.setattr(dp, "_port_open", lambda port, **kw: False)
    dp._invalidate_runtime_caches()
    monkeypatch.setattr(dp, "port_conflict_report",
                        lambda port, **kw: {"port": port, "registered": True, "project": "theirs",
                                            "root": str(theirs), "pid": 1,
                                            "message": "端口 8080 被已登记项目「theirs」占用"})
    out = dp.start(row, listeners=[], spawn=lambda a, c, r: (True, "ok", 1))
    assert out["ok"] is True, "认不出占用者时只是提示，不该拦住启动"
    assert "theirs" in out["message"] and out["message"].startswith("⚠")


def test_start_does_not_warn_about_own_root(home: Path, tmp_path: Path, monkeypatch):
    """端口被**自己**占着（服务已经在跑）不算冲突，别自己警告自己。"""
    root = tmp_path / "mine"
    root.mkdir()
    row = dp.register(root=root, name="mine", form="local",
                      start_cmd=["cmd", "/c", "run.bat"], ports=[8080])
    monkeypatch.setattr(dp, "port_conflict_report",
                        lambda port, **kw: {"port": port, "registered": True, "project": "mine",
                                            "root": str(root), "pid": 1, "message": "x"})
    monkeypatch.setattr(dp, "_port_open", lambda port, **kw: False)
    dp._invalidate_runtime_caches()
    out = dp.start(row, listeners=[], spawn=lambda a, c, r: (True, "ok", 1))
    assert not out["message"].startswith("⚠")


def test_requirements_block_has_the_no_silent_kill_rule():
    """提示词里要有硬规矩：占用者是已登记项目 → 先问用户，不许直接 taskkill。"""
    from deployfix.intake import deploy_options as dopt

    block = dopt.requirements_block({"deploy_dir": "/opt/apps/demo", "port": 8080})
    assert "已登记的项目" in block and "taskkill" in block and "必须先让用户选" in block


# ── v0.56.52（用户报的第三件事）：两个项目端口重合要在「我的项目」里明显发现 ──────
def _two_projects(tmp_path: Path):
    """真机现场的原样复刻：test(8080/9527) 与 test2(8080/5173) 都登记了 8080。"""
    first = tmp_path / "test"
    first.mkdir()
    second = tmp_path / "test2"
    second.mkdir()
    dp.register(root=first, name="test", form="local", ports=[8080, 9527])
    dp.register(root=second, name="test2", form="local", ports=[8080, 5173])
    return first, second


def test_declared_conflicts_finds_overlapping_ports(home: Path, tmp_path: Path):
    """**登记重叠**：两个项目都声明了 8080 → 一眼看出谁跟谁撞（纯比较，不起子进程）。"""
    _two_projects(tmp_path)
    declared = dp.declared_conflicts()
    assert 8080 in declared and len(declared[8080]) == 2
    assert {owner["name"] for owner in declared[8080]} == {"test", "test2"}
    assert 9527 not in declared and 5173 not in declared, "各自独有的端口不算冲突"


def test_list_with_status_reports_conflicts(home: Path, tmp_path: Path):
    """「我的项目」列表接口拿到的每一行都带 `conflicts`（界面据此显示红字/标签）。"""
    _two_projects(tmp_path)
    listed = {item["name"]: item for item in dp.list_with_status()}
    first = listed["test"]["conflicts"]
    assert [c["port"] for c in first] == [8080], first
    assert first[0]["kind"] == "registry"
    assert first[0]["others"][0]["name"] == "test2"
    assert "重叠" in first[0]["message"] and "不能同时跑" in first[0]["message"]
    # 没有任何重叠的端口不出现
    assert all(c["port"] != 9527 for c in first)


def test_list_with_status_survives_no_conflicts(home: Path, tmp_path: Path):
    root = tmp_path / "solo"
    root.mkdir()
    dp.register(root=root, name="solo", form="local", ports=[8080])
    item = dp.list_with_status()[0]
    assert item["conflicts"] == []


def test_remote_target_rows_do_not_conflict_with_local_ports(home: Path, tmp_path: Path):
    """远程目标的端口在**对方机器**上，不该与本机登记"撞车"。"""
    local = tmp_path / "local"
    local.mkdir()
    remote = tmp_path / "remote"
    remote.mkdir()
    dp.register(root=local, name="local", form="local", ports=[8080])
    dp.register(root=remote, name="remote", form="local", ports=[8080], target="aliyun")
    assert dp.declared_conflicts() == {}
    assert all(item["conflicts"] == [] for item in dp.list_with_status())


def test_port_conflicts_marks_real_holder(home: Path, tmp_path: Path, monkeypatch):
    """**真占用者**：给了监听表快照时，要说清"现在被谁占着"（含是不是妙手自己的项目）。"""
    root = tmp_path / "test"
    root.mkdir()
    dp.register(root=root, name="test", form="local", ports=[8080])
    monkeypatch.setattr(dp, "_port_open", lambda port, **kw: True)
    monkeypatch.setattr(dp, "_process_cmdline", lambda pid: "C:\\jdk-21\\bin\\java.exe -jar app.jar")
    row = dp.load()[0]
    conflicts = dp.port_conflicts(row, listeners=[_listener(8080, 4242)])
    assert len(conflicts) == 1 and conflicts[0]["kind"] == "process"
    assert conflicts[0]["holders"][0]["pid"] == 4242
    assert "现在被" in conflicts[0]["message"]


def test_port_conflicts_skips_holder_scan_when_port_is_closed(home: Path, tmp_path: Path,
                                                              monkeypatch):
    """端口没人应答就不去查 pid/命令行（列表页不能为每个端口都跑 netstat+CIM）。"""
    root = tmp_path / "test"
    root.mkdir()
    dp.register(root=root, name="test", form="local", ports=[8080])
    monkeypatch.setattr(dp, "_port_open", lambda port, **kw: False)
    called: list[int] = []
    monkeypatch.setattr(dp, "port_owners", lambda port, **kw: (called.append(port), [])[1])
    assert dp.port_conflicts(dp.load()[0], listeners=[_listener(8080, 4242)]) == []
    assert called == [], "端口没响应时不该去问占用者"


def test_port_conflicts_ignores_own_service(home: Path, tmp_path: Path, monkeypatch):
    """自己占着自己的端口不算冲突（服务正在跑的正常状态）。"""
    root = tmp_path / "mine"
    root.mkdir()
    dp.register(root=root, name="mine", form="local", ports=[8080])
    procs.record(pid=5150, root=str(root), cwd=str(root), argv=["java", "-jar", "app.jar"],
                 port=8080)
    monkeypatch.setattr(dp, "_port_open", lambda port, **kw: True)
    monkeypatch.setattr(dp, "_process_cmdline", lambda pid: f"java -jar {root}\\app.jar")
    assert dp.port_conflicts(dp.load()[0], listeners=[_listener(8080, 5150)]) == []


# ── v0.56.53（用户报的）：端口冲突的两个项目，启动/停止与"在跑没在跑"不能互相污染 ──
def _alive_deps(monkeypatch, live_pids: set[int]) -> None:
    """把"进程还活着"钉成可控集合（`for_root(alive_only=True)` 走的就是这个 Deps）。"""
    from deployfix.procs import Deps

    monkeypatch.setattr(dp.procs, "Deps",
                        lambda: Deps(alive=lambda pid: int(pid) in live_pids,
                                     cmdline=lambda pid: "", created=lambda pid: None,
                                     kill=lambda pid: True))


def test_status_says_conflict_not_running_when_other_project_holds_the_port(
        home: Path, tmp_path: Path, monkeypatch):
    """**用户报的**：「启动了第一个 test 的项目，第二个也会显示运行中且按钮变成停止」。

    根因：本地形态的"在跑没在跑"只看端口有没有人应 —— 两个项目端口重合时，
    起了 A 必然让 B 也显示"运行中"（那端口不是它的，点停止当然停不掉）。
    """
    first = tmp_path / "test"
    first.mkdir()
    second = tmp_path / "test2"
    second.mkdir()
    dp.register(root=first, name="test", form="local", ports=[8080, 9527])
    row2 = dp.register(root=second, name="test2", form="local", ports=[8080, 5173])
    procs.record(pid=27096, root=str(first), cwd=str(first), argv=["java", "-jar", "app.jar"],
                 port=8080)
    _alive_deps(monkeypatch, {27096})
    monkeypatch.setattr(dp, "_port_open", lambda port, **kw: int(port) == 8080)
    dp._invalidate_runtime_caches()

    st2 = dp.status(row2, listeners=[])
    assert st2["state"] == "conflict", st2
    assert "被项目「test」占着" in st2["detail"] and "本项目没在跑" in st2["detail"], st2

    row1 = dp.row_for_root(first) if hasattr(dp, "row_for_root") else next(
        r for r in dp.load() if r.name == "test")
    st1 = dp.status(row1, listeners=[])
    assert st1["state"] == "running", st1
    assert "1/2" in st1["detail"], "自己的服务在 8080 上 → 照常报「运行中」（9527 没起要点名）"


def test_status_stays_running_when_nobody_else_is_registered(
        home: Path, tmp_path: Path, monkeypatch):
    """端口有人应、但**不是别的登记项目** → 保持老语义（很可能是本项目自己起的、只是没登记）。"""
    root = tmp_path / "solo"
    root.mkdir()
    row = dp.register(root=root, name="solo", form="local", ports=[8080])
    _alive_deps(monkeypatch, set())
    monkeypatch.setattr(dp, "_port_open", lambda port, **kw: True)
    dp._invalidate_runtime_caches()
    assert dp.status(row, listeners=[])["state"] == "running"


def test_status_conflict_when_holder_is_unclear_but_registry_overlaps(
        home: Path, tmp_path: Path, monkeypatch):
    """真机最常见的模糊形态：端口有响应、占用者**认不出是谁**（手工起的 / `procs.json` 空的），
    而**另一个登记项目也声明了**这个端口 → 不能报"本项目在跑"，如实说"认不出，请核对"。"""
    first = tmp_path / "test"
    first.mkdir()
    second = tmp_path / "test2"
    second.mkdir()
    dp.register(root=first, name="test", form="local", ports=[8080])
    row2 = dp.register(root=second, name="test2", form="local", ports=[8080])
    _alive_deps(monkeypatch, set())                    # 没有任何活着的登记进程
    monkeypatch.setattr(dp, "_port_open", lambda port, **kw: True)
    dp._invalidate_runtime_caches()
    st = dp.status(row2, listeners=[])
    assert st["state"] == "conflict", st
    assert "认不出是不是本项目" in st["detail"] and "test" in st["detail"], st
    # 同一个模糊形态下点「启动」→ 也不能硬起（起了必然抢不到端口）
    called: list[list[str]] = []
    out = dp.start(row2, listeners=[],
                   spawn=lambda argv, cwd, r: (called.append(list(argv)), (True, "ok", 1))[1])
    assert out["ok"] is False and called == [], out
    assert "看谁占着端口" in out["message"], out["message"]


def test_start_refuses_when_port_held_by_another_project(home: Path, tmp_path: Path,
                                                         monkeypatch):
    """**用户报的**「启动和停止行为存在冲突」：端口被别的项目占着 → **不启动**并给三条出路。

    v0.56.47 的老契约是"只提示、仍然启动"—— 真机结果是起了半死（后端抢不到端口）、
    还容易滑向"去动别人的进程"。现在起之前就拦下（不替用户决定，也不制造半成品）。
    """
    other = tmp_path / "test"
    other.mkdir()
    mine = tmp_path / "test2"
    mine.mkdir()
    dp.register(root=other, name="test", form="local", ports=[8080])
    row = dp.register(root=mine, name="test2", form="local", ports=[8080],
                      start_cmd=["cmd", "/c", "run.bat"])
    procs.record(pid=27096, root=str(other), cwd=str(other), argv=["java", "-jar", "app.jar"],
                 port=8080)
    _alive_deps(monkeypatch, {27096})
    monkeypatch.setattr(dp, "_port_open", lambda port, **kw: True)
    dp._invalidate_runtime_caches()
    named: list[list[str]] = []
    out = dp.start(row, listeners=[],
                   spawn=lambda argv, cwd, r: (named.append(list(argv)), (True, "ok", 1))[1])
    assert out["ok"] is False and out.get("blocked") == "port_conflict", out
    assert named == [], "被别的项目占着时**一个进程都不许起**"
    assert "test" in out["message"] and "换端口" in out["message"], out["message"]
    assert out["conflicts"][0]["port"] == 8080


def test_start_skips_when_this_project_is_already_running(home: Path, tmp_path: Path,
                                                          monkeypatch):
    """本项目已经在跑 → 不重复起（真机上会起出两份、抢同一个端口与日志）。"""
    root = tmp_path / "app"
    root.mkdir()
    row = dp.register(root=root, name="app", form="local", ports=[8080],
                      start_cmd=["cmd", "/c", "run.bat"])
    procs.record(pid=5150, root=str(root), cwd=str(root), argv=["cmd", "/c", "run.bat"],
                 port=8080)
    _alive_deps(monkeypatch, {5150})
    monkeypatch.setattr(dp, "_port_open", lambda port, **kw: True)
    dp._invalidate_runtime_caches()
    called: list[list[str]] = []
    out = dp.start(row, listeners=[],
                   spawn=lambda argv, cwd, r: (called.append(list(argv)), (True, "ok", 1))[1])
    assert out["ok"] is True and out.get("already_running") is True, out
    assert called == [], "已经在跑就别再起一份"
    assert "已经在跑" in out["message"]


def test_start_still_starts_when_port_is_free(home: Path, tmp_path: Path, monkeypatch):
    """端口空着（或占用者不是登记项目）→ 照常启动（别把拦阻变成"点不动"）。"""
    root = tmp_path / "fresh"
    root.mkdir()
    row = dp.register(root=root, name="fresh", form="local", ports=[8080],
                      start_cmd=["cmd", "/c", "run.bat"])
    _alive_deps(monkeypatch, set())
    monkeypatch.setattr(dp, "_port_open", lambda port, **kw: False)
    dp._invalidate_runtime_caches()
    called: list[list[str]] = []
    out = dp.start(row, listeners=[],
                   spawn=lambda argv, cwd, r: (called.append(list(argv)), (True, "ok", 1))[1])
    assert out["ok"] is True and called, out


def test_deployed_endpoints_expose_conflicts(home: Path, tmp_path: Path, monkeypatch):
    """接口面：列表与详情都要带 `conflicts`（界面红字与「看谁占着端口」按钮的数据源）。

    `_port_open` 钉成 False：这条测的是**登记重叠**这一层（列表页只做纯比较）；
    有端口真在监听时才去查占用者 —— 那条路要 netstat + 逐 pid 取命令行，
    在 WSL interop 下要十几秒，测试里不该依赖机器上到底有没有服务在跑。
    """
    from fastapi.testclient import TestClient

    import deployfix.engine as engine_mod
    from deployfix.web.app import create_app

    monkeypatch.setattr(dp, "_port_open", lambda port, **kw: False)
    _two_projects(tmp_path)
    auth = {"X-DeployFix-Token": engine_mod.write_token()}
    client = TestClient(create_app())
    listed = client.get("/api/v1/deployed", headers=auth).json()["deployed"]
    assert any(item["conflicts"] for item in listed), listed
    row_id = next(item["id"] for item in listed if item["name"] == "test")
    detail = client.get(f"/api/v1/deployed/{row_id}", headers=auth).json()
    assert [c["port"] for c in detail["conflicts"]] == [8080]
    assert detail["conflicts"][0]["others"][0]["name"] == "test2"
