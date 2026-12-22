"""安装向导与 Docker 检测/安装（v0.56.17）：用户要的"安装程序要能装 Docker 并选路径"。

**全部打桩**：不联网、不装任何东西。验的是决策与话术（该问什么、失败怎么说、不许假装成功）。
"""

from __future__ import annotations

from deployfix import docker_setup as ds
from deployfix import win_setup as ws


def _runner(table: dict) -> object:
    """按命令前缀返回预置结果；没配的返回 (127, 'not found')。"""
    def run(cmd, *, timeout: int = 60):
        key = " ".join(cmd)
        for pattern, value in table.items():
            if pattern in key:
                return value
        return 127, "not found"

    return run


# ── 检测 ───────────────────────────────────────────────────────────────────
def test_detect_reports_engine_ok_only_when_version_answers():
    """`docker version` 能返回服务端版本才算"引擎在跑"（只装了文件不算）。"""
    state = ds.detect_docker(runner=_runner({"docker version --format": (0, "29.7.2")}),
                             environ={"LOCALAPPDATA": "C:/tmp"})
    assert state["engine_ok"] is True and state["engine_version"] == "29.7.2"


def test_detect_engine_down_when_version_fails():
    state = ds.detect_docker(runner=_runner({"docker version --format": (1, "error during connect")}),
                             environ={})
    assert state["engine_ok"] is False
    assert "error during connect" in state["engine_note"]


def test_plan_docker_asks_install_when_missing(monkeypatch, tmp_path):
    monkeypatch.setattr(ds.shutil, "which", lambda name: "")
    monkeypatch.setattr(ds, "DOCKER_DESKTOP_EXE", tmp_path / "Docker Desktop.exe")
    plan = ds.plan_docker(runner=_runner({}))
    assert plan["need_ask"] is True and plan["kind"] == "install"
    assert "Docker" in plan["message"]


# ── 安装动作 ───────────────────────────────────────────────────────────────
def test_install_docker_blocked_without_admin(monkeypatch):
    """没管理员权限 → 明确说清要提权，**不许假装装成功**。"""
    monkeypatch.setattr(ds, "is_admin", lambda **kw: False)
    out = ds.install_docker(say=lambda _m: None,
                            runner=_runner({"net session": (2, "access denied"),
                                            "docker version --format": (1, "not running")}),
                            wait_s=0)
    assert out["ok"] is False and out["action"] == "blocked"
    assert out["needs_admin"] is True
    assert "管理员" in out["reason"]


def test_install_docker_reuses_running_engine():
    out = ds.install_docker(say=lambda _m: None,
                            runner=_runner({"docker version --format": (0, "29.7.2")}))
    assert out["ok"] is True and out["action"] == "reuse"


def test_install_docker_uses_winget_when_available(monkeypatch, tmp_path):
    """有 winget 走 winget（它自己弹 UAC）；装完等引擎就绪 → 成功。"""
    calls: list[str] = []

    def run(cmd, *, timeout: int = 60):
        key = " ".join(cmd)
        calls.append(key)
        if "net session" in key:
            return 0, ""                      # 假装是管理员
        if "docker version --format" in key:
            return (0, "29.7.2") if any("winget" in c for c in calls) else (1, "not running")
        if "winget" in key:
            return 0, "Successfully installed"
        return 127, "not found"

    monkeypatch.setattr(ds, "is_admin", lambda **kw: True)      # Linux 上跑不到管理员分支
    # 假的 which 必须**有状态**：装之前 PATH 上没有 docker，装完才有 —— 否则一开头就被
    # 判成"已装但没跑"，根本走不到 winget 分支。用 "C:/docker"（不带 .exe）让假 runner 能按
    # "docker version --format" 命中。
    monkeypatch.setattr(ds.shutil, "which", lambda name: (
        "C:/winget.exe" if name == "winget"
        else ("C:/docker" if (name == "docker"
                                 and any("winget" in c and "install" in c for c in calls))
              else "")))
    monkeypatch.setattr(ds, "DOCKER_DESKTOP_EXE", tmp_path / "Docker Desktop.exe")
    out = ds.install_docker(say=lambda _m: None, runner=run, wait_s=5)
    assert out["ok"] is True and out["action"] == "installed"
    assert any("winget" in c and "install" in c for c in calls), "应该用 winget 装"


def test_install_docker_downloads_when_no_winget(monkeypatch, tmp_path):
    """没有 winget → 下载官方安装器静默装（这里只验"确实调了 downloader + 安装命令"）。"""
    calls: list[str] = []
    downloaded: list[str] = []

    def run(cmd, *, timeout: int = 60):
        key = " ".join(cmd)
        calls.append(key)
        if "net session" in key:
            return 0, ""
        if "docker version --format" in key:
            return (0, "29.7.2") if any("DockerDesktopInstaller" in c for c in calls) else (1, "no")
        if "DockerDesktopInstaller" in key:
            return 0, "installed"
        return 127, "not found"

    monkeypatch.setattr(ds, "is_admin", lambda **kw: True)
    # 同上：装之前没有 docker，跑过官方安装器之后才有
    monkeypatch.setattr(ds.shutil, "which", lambda name: (
        "C:/docker" if (name == "docker"
                        and any("DockerDesktopInstaller" in c for c in calls)) else ""))
    monkeypatch.setattr(ds, "DOCKER_DESKTOP_EXE", tmp_path / "Docker Desktop.exe")
    out = ds.install_docker(say=lambda _m: None, runner=run, wait_s=5,
                            downloader=lambda url, dest: downloaded.append(url))
    assert out["ok"] is True
    assert downloaded and "desktop.docker.com" in downloaded[0]
    assert any("--accept-license" in c for c in calls)


def test_install_docker_reports_not_ready_honestly(monkeypatch, tmp_path):
    """装完但引擎一直不就绪 → 如实回报（含"首次要手动点/重启"），不谎报成功。"""
    def run(cmd, *, timeout: int = 60):
        key = " ".join(cmd)
        if "net session" in key:
            return 0, ""
        if "docker version --format" in key:
            return 1, "error during connect"
        if "winget install" in key:
            return 0, "ok"
        return 127, "not found"

    monkeypatch.setattr(ds, "is_admin", lambda **kw: True)
    monkeypatch.setattr(ds.shutil, "which", lambda name: "winget" if name == "winget" else "")
    monkeypatch.setattr(ds, "DOCKER_DESKTOP_EXE", tmp_path / "Docker Desktop.exe")
    out = ds.install_docker(say=lambda _m: None, runner=run, wait_s=1)
    assert out["ok"] is False
    assert "还没就绪" in out["reason"]


# ── 向导 ───────────────────────────────────────────────────────────────────
def test_wizard_asks_path_shortcut_and_docker():
    answers = iter(["D:\\apps\\deployfix", "y", "y", "y"])
    seen: list[str] = []
    out = ws.interactive_wizard(
        {"root": "", "docker": "", "shortcut": False, "yes": False},
        ask=lambda prompt: (seen.append(prompt), next(answers))[1],
        say=lambda m: None,
        docker_plan={"need_ask": True, "kind": "install", "state": {}, "blocked": False,
                     "message": "本机没有 Docker"})
    assert out["root"] == "D:\\apps\\deployfix"
    assert out["shortcut"] is True and out["docker"] == "install"
    assert any("目录" in p for p in seen), "要问安装目录"


def test_wizard_can_cancel_with_q():
    out = ws.interactive_wizard({"root": "", "docker": "", "shortcut": False, "yes": False},
                                ask=lambda prompt: "q", say=lambda m: None,
                                docker_plan={"need_ask": False, "kind": "ready", "state": {},
                                             "blocked": False, "message": "已就绪"})
    assert out.get("cancelled") is True


def test_wizard_defaults_on_empty_input():
    """一路回车 = 默认：默认目录 + 建快捷方式 + 缺 Docker 就装。"""
    out = ws.interactive_wizard({"root": "", "docker": "", "shortcut": False, "yes": False},
                                ask=lambda prompt: "", say=lambda m: None,
                                docker_plan={"need_ask": True, "kind": "start", "state": {},
                                             "blocked": False, "message": "Docker 没在跑"})
    assert out["root"], "要给出默认安装目录"
    assert out["shortcut"] is True
    assert out["docker"] == "yes", "已安装只是没跑 → 启动"


def test_parse_args_supports_dir_and_docker_flags():
    opts = ws.parse_args(["--dir", "D:\\x", "--yes", "--with-docker"])
    assert opts["root"] == "D:\\x" and opts["yes"] is True and opts["docker"] == "yes"
    assert ws.parse_args(["--no-docker"])["docker"] == "no"
    assert ws.parse_args(["/S"])["silent"] is True


def test_dry_run_changes_nothing(tmp_path, monkeypatch, capsys):
    """`--dry-run`：只说将要做什么；不装、不登记（用户与验收都需要一条安全路径）。"""
    called: list[str] = []
    monkeypatch.setattr(ws, "install", lambda *a, **k: called.append("install"),
                        raising=False)
    monkeypatch.setattr(ws, "register_arp", lambda *a, **k: called.append("arp"),
                        raising=False)
    code = ws.main(["--dry-run", "--dir", str(tmp_path / "x"), "--with-docker", "--shortcut"])
    out = capsys.readouterr().out
    assert code == 0
    assert "预演" in out and str(tmp_path / "x") in out
    assert "Docker" in out
    assert called == [], "预演不许真的动手"
    assert not (tmp_path / "x").exists()


def test_no_duplicate_hidden_kwargs_in_spawns():
    """v0.56.26：同一处 `subprocess.run(...)` 里 `**hidden_kwargs()` 只能出现一次。

    真机撞到的错误：`TypeError: subprocess.run() got multiple values for keyword argument
    'creationflags'` —— 我给"隐藏窗口"机械加 kwargs 时，没注意那两处**原来末尾已经有了**。
    这条测试按"每个 subprocess 调用块"检查，防再犯。
    """
    import re
    from pathlib import Path as _Path

    src = _Path(__import__("deployfix.client_installer", fromlist=["x"]).__file__).read_text(
        encoding="utf-8")
    # 抓 subprocess.run(...) 的括号块（多行），统计每块里的 hidden_kwargs 次数
    for match in re.finditer(r"subprocess\.run\(", src):
        start = match.end()
        depth, end = 1, start
        while depth and end < len(src):
            if src[end] == "(":
                depth += 1
            elif src[end] == ")":
                depth -= 1
            end += 1
        block = src[start:end]
        assert block.count("**hidden_kwargs()") <= 1, \
            f"同一个调用里 repeated hidden_kwargs：\n{block[:200]}"
