"""v0.56.43 #2：部署地址的「浏览…」= 系统自带的目录选择器。

用户原话：「部署项目开头的部署地址只能手动输入，需要再额外做一个浏览按钮来让用户使用
系统自带的文件管理器进行选择地址」。

设计取舍（都钉在测试里）：
- 选择器跑在**引擎侧**（短命子进程弹原生对话框）：界面既可能在客户端窗口里，也可能直接
  在浏览器里打开 —— 只有服务端方案两种情况都可用；
- **远程目标**如实拒绝：目录在对方机器上，本机选出来的是本机路径（选了反而误导）；
- 拿不到 GUI（无桌面/无 tkinter）→ 明确的"请手动输入"，绝不假装成功；
- 冻结产物里 `sys.executable` 是 `DeployFix.exe`（`-m` 不生效）→ 必须有 `pick-folder` 子命令。
"""

from __future__ import annotations

import json
from pathlib import Path

import pytest
from fastapi.testclient import TestClient

from deployfix import folder_pick as fp
from deployfix.web.app import create_app

TOKEN_HEADER = "X-DeployFix-Token"
SRC = Path(__file__).resolve().parents[1] / "python-reference" / "src" / "deployfix"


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


class _Proc:
    def __init__(self, stdout: str = "", code: int = 0) -> None:
        self.stdout = stdout
        self.stderr = ""
        self.returncode = code


# ── 子进程命令构造 ────────────────────────────────────────────────────────
def test_picker_command_source_and_frozen(monkeypatch):
    monkeypatch.delattr(__import__("sys"), "frozen", raising=False)
    argv = fp.picker_command("D:\\apps")
    assert argv[0].endswith("python") or "python" in argv[0]
    assert argv[1:3] == ["-m", "deployfix.folder_pick"] and argv[3] == "D:\\apps"

    import sys

    monkeypatch.setattr(sys, "frozen", True, raising=False)
    frozen = fp.picker_command("D:\\apps")
    assert frozen[1] == "pick-folder" and frozen[2] == "D:\\apps", \
        "冻结产物必须走 `DeployFix.exe pick-folder` 子命令（-m 不生效）"


def test_choose_folder_parses_last_json_line():
    calls: list[list[str]] = []

    def runner(cmd, **kw):
        calls.append(list(cmd))
        return _Proc('tkinter 警告\n{"path": "D:\\\\apps\\\\demo"}\n')

    out = fp.choose_folder("D:\\", runner=runner)
    assert out["ok"] is True and out["path"] == "D:\\apps\\demo"
    assert calls and calls[0][-1] == "D:\\"


def test_choose_folder_cancelled_and_unavailable():
    assert fp.choose_folder(runner=lambda c, **kw: _Proc('{"cancelled": true}'))["cancelled"] is True
    bad = fp.choose_folder(runner=lambda c, **kw: _Proc('{"error": "没有图形界面"}', 2))
    assert bad["ok"] is False and "弹不出目录选择器" in bad["message"]
    assert "手动输入" in bad["message"]
    empty = fp.choose_folder(runner=lambda c, **kw: _Proc(""))
    assert empty["ok"] is False and "没有返回结果" in empty["message"]


def test_choose_folder_timeout_is_honest():
    import subprocess

    def runner(cmd, **kw):
        raise subprocess.TimeoutExpired(cmd, 1)

    out = fp.choose_folder(runner=runner, timeout=1)
    assert out["ok"] is False and "手动输入" in out["message"]


def test_pick_main_json_contract(monkeypatch, capsys):
    monkeypatch.setattr(fp, "pick", lambda initial="": "D:\\chosen")
    assert fp.main(["/tmp"]) == 0
    assert json.loads(capsys.readouterr().out.strip())["path"] == "D:\\chosen"

    monkeypatch.setattr(fp, "pick", lambda initial="": "")
    assert fp.main([]) == 0
    assert json.loads(capsys.readouterr().out.strip())["cancelled"] is True

    def boom(initial=""):
        raise fp.PickUnavailable("没有 tkinter")

    monkeypatch.setattr(fp, "pick", boom)
    assert fp.main([]) == 2
    assert "没有 tkinter" in json.loads(capsys.readouterr().out.strip())["error"]


# ── 接口 ──────────────────────────────────────────────────────────────────
def test_api_pick_folder_local(client: TestClient, auth: dict, monkeypatch):
    monkeypatch.setattr(fp, "choose_folder",
                        lambda initial="", **kw: {"ok": True, "path": "D:\\picked"})
    out = client.post("/api/v1/pick-folder", headers=auth,
                      json={"initial": "D:\\", "remote": False}).json()
    assert out["ok"] is True and out["path"] == "D:\\picked"


def test_api_pick_folder_rejects_remote(client: TestClient, auth: dict):
    out = client.post("/api/v1/pick-folder", headers=auth,
                      json={"initial": "/opt", "remote": True}).json()
    assert out["ok"] is False and out["supported"] is False
    assert "远程" in out["message"] and "对方机器" in out["message"]


def test_api_pick_folder_requires_token(client: TestClient, home: Path):
    import deployfix.engine as engine_mod

    engine_mod.write_token()             # 先让 token 存在，才能验证"没带就 401"
    assert client.post("/api/v1/pick-folder", json={}).status_code == 401


# ── 冻结 CLI 子命令必须存在（否则装好的客户端弹不出选择器）────────────────
def test_cli_has_pick_folder_subcommand():
    text = (SRC / "cli" / "main.py").read_text(encoding="utf-8")
    assert '@app.command("pick-folder", hidden=True)' in text
    assert "folder_pick" in text
