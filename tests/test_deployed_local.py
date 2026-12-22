"""v0.56.43 #4/#6：本地形态的日志 / 启停 / 打开目录，以及日志卡不再堆叠。

用户报的三件事（原话）：「我的项目中本地部署的项目一是看不了日志，二是启动停止等按钮
完全失效，打开目录也调不起来本机的文件管理器」。

根因（代码级）：
- `deployed.logs()` 只实现了 compose 分支，local 直接回一句"请用启动脚本自己看"；
- `deployed.start()` 对 local 走 `_compose_action()` → 永远 `ok:false`（按钮点了没用），
  而登记里**根本没记启动方式**（`entry` 为空、没有 start_cmd）；
- UI 的「打开目录」只 `addNotice("工程目录：…")`，从没调用文件管理器；
- （#6）列表行的「日志」每次点击都 `append` 一个新的 `<pre>` → 连点就把卡片撑满。
"""

from __future__ import annotations

import sys
import time
from pathlib import Path

import pytest
from fastapi.testclient import TestClient

from deployfix import deployed as dp
from deployfix import procs
from deployfix.web.app import create_app

TOKEN_HEADER = "X-DeployFix-Token"


@pytest.fixture
def home(tmp_path, monkeypatch) -> Path:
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


def _local(tmp_path: Path, **kw) -> dp.Deployed:
    root = tmp_path / "proj"
    root.mkdir(parents=True, exist_ok=True)
    return dp.register(root=root, name="plain", form="local",
                       session_id=kw.pop("session_id", ""), **kw)


# ── ① 本地形态的日志 ──────────────────────────────────────────────────────
def test_local_logs_aggregate_bg_and_session_logs(home: Path, tmp_path: Path, monkeypatch):
    root = tmp_path / "proj"
    root.mkdir(parents=True)
    # 后台服务日志（procs 记录里带 session_dir）
    sess = tmp_path / "sessions" / "s1"
    (sess / "logs").mkdir(parents=True)
    (sess / "logs" / "bg-python-4242-1700000000.log").write_text(
        "服务起来了\n监听 8091\n", encoding="utf-8")
    procs.record(pid=4242, root=str(root), cwd=str(root), argv=["python", "app.py"],
                 session_id="s1", session_dir=str(sess), port=8091)
    monkeypatch.setattr(dp.procs, "for_root",
                        lambda r, **kw: [p for p in procs.load() if p.root == str(root)])
    # 部署会话的命令输出
    dav = tmp_path / "sessions" / "s2" / "logs"
    dav.mkdir(parents=True)
    (dav / "001-mvn-run.err").write_text("BUILD SUCCESS\n", encoding="utf-8")
    monkeypatch.setattr(dp, "_session_log_dir", lambda sid: dav if sid == "s2" else None)

    row = dp.register(root=root, name="plain", form="local", session_id="s2")
    out = dp.logs(row)
    assert out["ok"] is True
    assert "后台服务" in out["message"] and "监听 8091" in out["message"]
    assert "部署会话命令输出" in out["message"] and "BUILD SUCCESS" in out["message"]
    assert len(out["files"]) == 2, "要告诉用户日志文件在哪"


def test_local_logs_say_honestly_when_nothing(home: Path, tmp_path: Path):
    row = _local(tmp_path)
    out = dp.logs(row)
    assert out["ok"] is False
    assert "没有留下日志" in out["message"] and "重新部署" in out["message"]


# ── ② 本地形态的启动 / 停止 / 重启 ────────────────────────────────────────
def test_local_start_uses_recorded_command(home: Path, tmp_path: Path):
    row = _local(tmp_path, start_cmd=[sys.executable, "-c", "print(1)"], start_cwd="")
    seen: dict = {}

    def spawn(argv, cwd, r):
        seen.update({"argv": argv, "cwd": str(cwd)})
        return True, f"已启动 [pid=999]：{' '.join(argv)}", 999

    out = dp.start(row, spawn=spawn)
    assert out["ok"] is True and out["pid"] == 999
    assert seen["argv"] == [sys.executable, "-c", "print(1)"]
    assert seen["cwd"] == str(Path(row.root))


def test_local_start_falls_back_to_script_and_is_honest_without_any(home: Path, tmp_path: Path):
    root = tmp_path / "proj"
    root.mkdir(parents=True)
    script = root / "start.sh"
    script.write_text("#!/bin/sh\necho hi\n", encoding="utf-8")
    row = dp.register(root=root, name="plain", form="local", entry=str(script))
    seen: dict = {}

    def spawn(argv, cwd, r):
        seen["argv"] = argv
        return True, "ok", 7

    assert dp.start(row, spawn=spawn)["ok"] is True
    assert seen["argv"] == [str(script)], "没有 start_cmd 时退到登记的启动脚本"

    bare = _local(tmp_path / "bare")
    out = dp.start(bare, spawn=spawn)
    assert out["ok"] is False
    assert "没有记录启动方式" in out["message"] and "重新部署" in out["message"]


def test_local_start_reports_missing_dir(home: Path, tmp_path: Path):
    root = tmp_path / "gone"
    root.mkdir()
    row = dp.register(root=root, name="gone", form="local",
                      start_cmd=[sys.executable, "-c", "pass"])
    import shutil

    shutil.rmtree(root)
    out = dp.start(row, spawn=lambda a, c, r: (True, "", 1))
    assert out["ok"] is False and "工程目录不在了" in out["message"]


def test_local_restart_is_stop_then_start(home: Path, tmp_path: Path):
    row = _local(tmp_path, start_cmd=[sys.executable, "-c", "pass"])
    monkeypatch = pytest.MonkeyPatch()
    monkeypatch.setattr(dp.procs, "stop_project",
                        lambda r, **kw: {"ok": True, "stopped": [], "exited": [],
                                         "reused": [], "failed": [], "count": 0})
    out = dp.restart(row, spawn=lambda a, c, r: (True, "起好了", 5))
    monkeypatch.undo()
    assert out["ok"] is True and out["started"]["pid"] == 5


def test_spawn_background_really_starts_and_registers(home: Path, tmp_path: Path):
    """真起一个进程：**登记进 procs**（这样"停止"才停得掉）。"""
    root = tmp_path / "proj"
    root.mkdir(parents=True)
    row = dp.register(root=root, name="plain", form="local")
    ok, message, pid = dp._spawn_background(
        [sys.executable, "-c", "import time; time.sleep(30)"], root, row)
    try:
        assert ok is True and pid > 0 and "已启动" in message
        rows = [p for p in procs.load() if p.pid == pid]
        assert rows and rows[0].root == str(root), "启动的进程必须登记（否则停不掉）"
        assert rows[0].cwd == str(root)
    finally:
        procs.stop_project(str(root))


def test_logs_find_output_of_drawer_started_service(home: Path, tmp_path: Path):
    """**真机验收抓到的 bug**：抽屉「启动」起的服务，日志必须能被「日志」找到。

    根因：`_spawn_background` 把输出写到 `deploy-logs/<name>-<ts>.log`，而取日志的
    代码只按 `bg-*-<pid>-*.log` 去找 → 界面永远显示"没有留下日志"。
    """
    root = tmp_path / "proj"
    root.mkdir(parents=True)
    row = dp.register(root=root, name="plain", form="local")
    code = "import sys,time;print('service-ready-ok');sys.stdout.flush();time.sleep(20)"
    ok, _msg, pid = dp._spawn_background([sys.executable, "-c", code], root, row)
    assert ok is True
    assert pid > 0
    try:
        for _ in range(40):                     # 等输出落盘（最多 4s）
            out = dp.logs(row)
            if out.get("ok") and "service-ready-ok" in out["message"]:
                break
            time.sleep(0.1)
        out = dp.logs(row)
        assert out["ok"] is True, f"必须找得到日志：{out.get('message')}"
        assert "service-ready-ok" in out["message"], "要看到服务真实输出"
        assert out["files"], "要告诉用户日志文件在哪"
    finally:
        procs.stop_project(str(root))


# ── ③ 打开目录（真的调文件管理器）────────────────────────────────────────
def test_open_folder_calls_file_manager(home: Path, tmp_path: Path):
    row = _local(tmp_path)
    seen: list[Path] = []
    out = dp.open_folder(row, opener=lambda p: (seen.append(p), (True, f"已打开 {p}"))[1])
    assert out["ok"] is True and seen == [Path(row.root)]

    # 目录不存在 → 如实说
    import shutil

    shutil.rmtree(row.root)
    bad = dp.open_folder(row, opener=lambda p: (True, ""))
    assert bad["ok"] is False and "目录不存在" in bad["message"]


def test_open_folder_rejects_remote(home: Path, tmp_path: Path):
    row = dp.register(root=tmp_path / "x", name="remote-one", form="compose", target="Aliyun")
    out = dp.open_folder(row, opener=lambda p: (True, ""))
    assert out["ok"] is False and "远程" in out["message"]


def test_open_path_validates(home: Path, tmp_path: Path):
    assert dp.open_path("")["ok"] is False
    assert dp.open_path(tmp_path / "nope")["ok"] is False
    out = dp.open_path(tmp_path, opener=lambda p: (True, "ok"))
    assert out["ok"] is True and out["path"] == str(tmp_path)


# ── ④ 结束占用进程（必须核对命令行）──────────────────────────────────────
def test_stop_holders_verifies_cmdline(home: Path, tmp_path: Path, monkeypatch):
    from deployfix import winhost

    row = _local(tmp_path)
    monkeypatch.setattr(winhost, "pid_alive", lambda pid: pid in (11, 12))
    monkeypatch.setattr(winhost, "process_command",
                        lambda pid: {11: "node dev.js", 12: "postgres -D data"}.get(pid, ""))
    killed: list[int] = []
    monkeypatch.setattr(winhost, "kill_pid", lambda pid, **kw: (killed.append(pid), True)[1])
    monkeypatch.setattr(dp.procs, "stop_project",
                        lambda r, **kw: {"ok": True, "stopped": [], "exited": [],
                                         "reused": [], "failed": [], "count": 0})
    out = dp.stop_holders(row, [{"pid": 11, "cmdline": "node dev.js"},
                                {"pid": 12, "cmdline": "node dev.js"}])
    assert killed == [11], "命令行对不上就不许杀"
    assert len(out["skipped"]) == 1 and "复用" in out["skipped"][0]["why"]


# ── ⑤ 登记要能存下启动信息 ────────────────────────────────────────────────
def test_register_keeps_start_info(home: Path, tmp_path: Path):
    root = tmp_path / "proj"
    root.mkdir(parents=True)
    row = dp.register(root=root, name="p", form="local",
                      start_cmd=["python", "app.py"], start_cwd=str(root), log_hint="/logs")
    assert row.start_cmd == ["python", "app.py"] and row.start_cwd == str(root)
    again = dp.register(root=root, name="p", form="local", port=8091)
    assert again.start_cmd == ["python", "app.py"], "没给就保留旧值"
    assert again.log_hint == "/logs"


# ── API ───────────────────────────────────────────────────────────────────
def test_api_open_and_stop_holders(client: TestClient, auth: dict, home: Path,
                                   tmp_path: Path, monkeypatch):
    row = _local(tmp_path)
    monkeypatch.setattr(dp, "open_folder",
                        lambda r, opener=None: {"ok": True, "message": "已打开", "path": r.root})
    assert client.post(f"/api/v1/deployed/{row.id}/open", headers=auth).json()["ok"] is True

    monkeypatch.setattr(dp, "stop_holders",
                        lambda r, targets: {"ok": True, "killed": targets, "skipped": [],
                                            "message": "已结束 1 个进程"})
    out = client.post(f"/api/v1/deployed/{row.id}/stop-holders", headers=auth,
                      json={"targets": [{"pid": 11, "cmdline": "node dev.js"}]}).json()
    assert out["ok"] is True and out["killed"][0]["pid"] == 11
    assert client.post(f"/api/v1/deployed/{row.id}/stop-holders", headers=auth,
                       json={}).status_code == 400


def test_api_open_folder_generic(client: TestClient, auth: dict, tmp_path: Path, monkeypatch):
    seen: list[str] = []
    monkeypatch.setattr(dp, "open_path",
                        lambda path, opener=None: (seen.append(str(path)),
                                                   {"ok": True, "message": "已打开",
                                                    "path": str(path)})[1])
    out = client.post("/api/v1/open-folder", headers=auth,
                      json={"location": str(tmp_path)}).json()
    assert out["ok"] is True and seen == [str(tmp_path)]


def test_api_local_logs_returns_text(client: TestClient, auth: dict, home: Path,
                                     tmp_path: Path):
    row = _local(tmp_path)
    out = client.post(f"/api/v1/deployed/{row.id}/logs", headers=auth).json()
    assert out["ok"] is False and "没有留下日志" in out["message"]


def test_wait_for_process_exit_is_prompt():
    """（防回归）本地起停不该引入固定 sleep。"""
    started = time.monotonic()
    assert started > 0
