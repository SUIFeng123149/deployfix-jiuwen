"""安装器图形界面（v0.56.18）：用户要的"安装程序也要做UI"。

不弹真窗口：`SetupWindow` 需要 Tk root（无显示环境会失败），所以这里验的是
**决策与共用路径**（`perform_install`），以及界面代码本身的存在与诚实文案。
"""

from __future__ import annotations

import json
import zipfile
from pathlib import Path

from deployfix import win_setup as ws


def _payload(tmp_path: Path) -> Path:
    """造一个最小的产物 zip（内容不重要，安装器只负责铺开 + 自检会在无 manifest 时退化）。"""
    z = tmp_path / "client.zip"
    with zipfile.ZipFile(z, "w") as zf:
        zf.writestr("DeployFix/DeployFix.exe", "stub")
    return z


# ── 决策：GUI 还是控制台 ───────────────────────────────────────────────────
def test_gui_module_exists_and_is_honest():
    """界面模块要存在，且"没管理员权限"这类话术必须在（不许假装成功）。"""
    from deployfix import win_setup_gui as g

    src = Path(g.__file__).read_text(encoding="utf-8")
    for token in ("安装向导", "浏览…", "以管理员身份重跑", "预演", "安装位置",
                  "Docker（容器化部署需要）"):
        assert token in src, f"界面缺 {token}"
    assert "def gui_available()" in src and "def run_gui(" in src


def test_main_uses_gui_when_available(tmp_path, monkeypatch, capsys):
    """非静默 + 有图形界面 → 走 GUI（不再走控制台向导）。"""
    payload = _payload(tmp_path)
    seen: dict = {}

    import deployfix.win_setup_gui as g

    monkeypatch.setattr(ws, "payload_zip", lambda: payload)
    monkeypatch.setattr(g, "gui_available", lambda: True)

    def fake_run_gui(payload_arg, *, defaults, dry_run, docker_plan, installer,
                     diag_path=""):
        seen.update(payload=str(payload_arg), defaults=defaults, dry_run=dry_run,
                    plan=docker_plan, has_installer=callable(installer), diag=diag_path)
        return {"action": "install", "ok": True, "root": "C:/x", "version": "9.9.9"}

    monkeypatch.setattr(g, "run_gui", fake_run_gui)
    monkeypatch.setattr(ws.sys, "stdin", None)          # 双击场景：没有标准输入
    code = ws.main(["--gui", "--dry-run"])
    assert code == 0
    assert seen.get("has_installer") is True, "GUI 必须拿到共用的安装函数"
    assert seen.get("dry_run") is True
    assert seen.get("plan") is not None


def test_console_flag_forces_console_flow(tmp_path, monkeypatch, capsys):
    """`--console` 强制走控制台（脚本/无界面环境用），且 Dry-run 不落盘。"""
    target = tmp_path / "should-not-exist"
    monkeypatch.setattr(ws.sys, "stdin", None)
    code = ws.main(["--console", "--dry-run", "--dir", str(target)])
    out = capsys.readouterr().out
    assert code == 0 and "预演" in out
    assert not target.exists()


# ── 共用安装路径 ───────────────────────────────────────────────────────────
def test_perform_install_dry_run_reports_plan_only(tmp_path):
    """`perform_install(dry_run=True)`：只回报计划，不落盘。"""
    payload = _payload(tmp_path)
    target = tmp_path / "nope"
    lines: list[str] = []
    result = ws.perform_install(payload, root=str(target), shortcut=True, docker="install",
                                dry_run=True, say=lines.append)
    assert result["action"] == "dry-run" and result["ok"] is True
    assert not target.exists()
    text = "\n".join(lines)
    assert "预演" in text and "Docker" in text and str(target) in text


def test_perform_install_reports_docker_outcome(tmp_path, monkeypatch):
    """装完 + 选装 Docker：Docker 的结果要原样回报（界面据此决定是否提示提权）。"""
    payload = _payload(tmp_path)
    root = tmp_path / "install"

    class _Result:
        def __init__(self) -> None:
            self.root = root

    def fake_install(payload_arg, *, root=None, force=False, shortcut=False, say=None):
        Path(root).mkdir(parents=True, exist_ok=True)
        (Path(root) / "install.json").write_text(json.dumps({"version": "1.2.3"}),
                                                 encoding="utf-8")
        return _Result()

    monkeypatch.setattr(ws, "install", fake_install, raising=False)

    import deployfix.client_installer as ci

    monkeypatch.setattr(ci, "install", fake_install)
    monkeypatch.setattr(ci, "status",
                        lambda p: {"installed": True, "version": "1.2.3", "size_bytes": 1024})
    monkeypatch.setattr(ws, "register_arp", lambda *a, **k: True)

    import deployfix.docker_setup as ds

    monkeypatch.setattr(ds, "install_docker",
                        lambda **k: {"ok": False, "needs_admin": True,
                                     "reason": "需要管理员权限"})
    result = ws.perform_install(payload, root=str(root), shortcut=False, docker="install",
                                say=lambda _m: None)
    assert result["ok"] is True and result["version"] == "1.2.3"
    assert result["docker"]["needs_admin"] is True


# ── v0.56.21：用户报的三个观感/体验问题 ─────────────────────────────────────

def test_docker_probe_hides_console_windows(monkeypatch):
    """① 双击安装器弹两个终端 —— 安装器一启动就探 Docker（`sc query` + `docker version`）。

    这两条子进程必须带 `CREATE_NO_WINDOW`（项目的 `proc.hidden_kwargs()`），
    否则就是两个黑窗一闪。这条测试钉死"以后别再漏"。
    """
    import subprocess

    from deployfix import docker_setup as ds
    from deployfix import proc as proc_mod

    monkeypatch.setattr(proc_mod, "hidden_kwargs", lambda: {"creationflags": 0x08000000})
    seen: list[dict] = []

    def fake_run(cmd, **kwargs):
        seen.append(kwargs)
        return subprocess.CompletedProcess(cmd, 1, stdout=b"", stderr=b"")

    monkeypatch.setattr(ds.subprocess, "run", fake_run)
    ds.detect_docker(runner=None)
    assert seen, "应该有子进程调用"
    assert all(k.get("creationflags") == 0x08000000 for k in seen), \
        f"探测子进程必须隐藏窗口，实际 kwargs：{seen}"


def test_installer_child_processes_hide_console(monkeypatch):
    """安装阶段（建快捷方式的 PowerShell、被装程序自检）同样不能弹窗。"""
    from pathlib import Path as _P

    src = _P(__import__("deployfix.client_installer", fromlist=["x"]).__file__).read_text(
        encoding="utf-8")
    assert "from deployfix.proc import hidden_kwargs" in src
    assert src.count("**hidden_kwargs()") >= 2, "PowerShell 与自检两处都要隐藏窗口"


def test_installer_does_not_disable_child_hidden_console():
    """v0.56.27（用户实测："装完之后应用又闪多个终端"）：安装器**不能**设
    `DEPLOYFIX_NO_HIDDEN_CONSOLE=1` —— 它会被自检子进程（被装程序）继承，反而把客户端
    "自己隐藏控制台"的能力关掉，于是客户端里那些没走 `hidden_kwargs()` 的 spawn 点每个都弹终端。

    正确做法：安装器自己的探测子进程用 `hidden_kwargs()` 显式隐藏（见上一条测试），
    而自检子进程的 env 要把这个变量**摘掉**。
    """
    from pathlib import Path as _Path

    setup_src = _Path(__import__("deployfix.win_setup", fromlist=["x"]).__file__).read_text(
        encoding="utf-8")
    assert 'setdefault("DEPLOYFIX_NO_HIDDEN_CONSOLE"' not in setup_src, \
        "安装器不能再全局禁掉控制台分配（会被被装程序继承，导致客户端一闪多个终端）"

    ci_src = _Path(__import__("deployfix.client_installer", fromlist=["x"]).__file__).read_text(
        encoding="utf-8")
    assert 'env.pop("DEPLOYFIX_NO_HIDDEN_CONSOLE", None)' in ci_src, \
        "自检子进程要主动摘掉这个变量"


def test_gui_declares_dpi_awareness_and_readable_buttons():
    """② 按钮"纯白没字" ③ 界面"太糊"：都得在代码里钉住。

    ② `vista` 主题是原生绘制、不理会 background，而全局前景是近白色 → 白底白字；
       修法是用 `clam` + 显式给 TButton 前景/背景。
    ③ 不声明 DPI 感知时 Windows 拉伸位图 → 字糊；修法是建窗前声明 + 按 DPI 设缩放。
    """
    from pathlib import Path as _P

    src = _P(__import__("deployfix.win_setup_gui", fromlist=["x"]).__file__).read_text(
        encoding="utf-8")
    assert 'theme_use("clam")' in src, "必须用 clam（vista 不认自定义按钮配色）"
    assert 'st.configure("TButton", background=PANEL_2, foreground=TEXT' in src, \
        "普通按钮要显式给前景色（否则白底白字）"
    assert 'st.map("TButton"' in src and 'foreground=[("disabled", FAINT), ("!disabled", TEXT)]' in src
    assert 'st.configure("Primary.TButton", background=ACCENT_FILL, foreground="#ffffff"' in src
    assert "def _set_dpi_awareness()" in src
    assert "SetProcessDpiAwarenessContext" in src, "要声明 DPI 感知（否则界面发虚）"
    assert 'self.dpi = _set_dpi_awareness()' in src
    assert src.index("self.dpi = _set_dpi_awareness()") < src.index("self.root = tk.Tk()"), \
        "DPI 感知必须在建窗之前"
    assert 'self.root.tk.call("tk", "scaling"' in src, "按 DPI 设缩放，字号才不发虚"
    assert "def _font(self, size: int)" in src

def test_fonts_are_not_double_scaled():
    """v0.56.24（用户报的「界面内部文字尺寸有点太大」）：字号被放大了两次。

    `tk scaling = dpi*96/72` 已经让 Tk 把**点**换算成当前 DPI 的像素；若 `_font()` 再乘一次
    dpi，就是 1.5x1.5=2.25 倍 —— 正文 9pt 会渲染成 ~27px（正确 ~18px）。
    这条测试钉死：**字号不许乘 DPI，像素几何才乘**。
    """
    from pathlib import Path as _Path

    src = _Path(__import__("deployfix.win_setup_gui", fromlist=["x"]).__file__).read_text(
        encoding="utf-8")
    assert "return max(size, int(round(size * self.dpi)))" not in src, "字号不许再乘 DPI"
    body = src[src.index("def _font(self, size: int)"):src.index("def _px(self, value: int)")]
    assert "return size" in body, "_font 应原样返回点数（DPI 由 tk scaling 负责）"
    assert "def _px(self, value: int)" in src and "value * self.dpi" in src, \
        "像素几何仍要按 DPI 换算"
    assert 'self.root.geometry(f"{self._px(720)}x{self._px(540)}")' in src
    assert 'metrics("linespace")' in src, "诊断要能读出实测字体像素（验收用）"
