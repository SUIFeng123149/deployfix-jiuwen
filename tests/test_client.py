"""客户端壳单测（v0.15.0 / P1 交付物 2，ADR-8 选 A）。

**为什么要这些测试**：壳是用户唯一的入口，它挂掉 = 产品装完打不开。而 GUI 依赖
（`pywebview`/`pystray`）在离线/受限环境常常装不上 —— 所以**降级链必须被测住**：
三条后端（原生窗口 → 浏览器 → 只打印地址）都要能走通，且任何一步失败都不能让壳崩。

本文件全部**无 GUI 依赖**：窗口/浏览器/托盘/引擎启动器都是注入的替身。
"""

from __future__ import annotations

import sys
import threading

import pytest

from deployfix.client import (
    TRAY_ICON_NAME,
    WINDOW_TITLE,
    ClientSession,
    ClientShell,
    _ensure_window_shown,
    _open_window,
    preflight_hints,
    ui_url,
)


def _info(base_url: str = "http://127.0.0.1:8988", token: str = "tok123"):
    class _Info:
        pass

    info = _Info()
    info.base_url = base_url
    info.token = token
    return info


def _shell(**kwargs) -> ClientShell:
    kwargs.setdefault("config", {})
    kwargs.setdefault("engine_starter", lambda _cfg: _info())
    kwargs.setdefault("caps_builder", lambda _cfg: {"forms": {"local": True},
                                                    "llm": {"providers": [], "local_ollama": True},
                                                    "container": {"daemon": True}})
    kwargs.setdefault("say", lambda _m: None)
    return ClientShell(**kwargs)


# ── 界面地址与提示 ─────────────────────────────────────────────────────────

def test_ui_url_carries_token():
    assert ui_url("http://h:1", "abc") == "http://h:1/?token=abc"
    assert ui_url("http://h:1/", "") == "http://h:1/"


def test_preflight_hints_flags_missing_llm_and_container():
    caps = {"forms": {"local": True},
            "llm": {"providers": [{"name": "api", "configured": False}], "local_ollama": False},
            "container": {"daemon": False}}
    hints = preflight_hints(caps)
    assert any("LLM" in h and "setup" in h for h in hints)
    assert any("容器后端" in h for h in hints)


def test_preflight_hints_quiet_when_ready():
    caps = {"forms": {"local": True, "compose": True},
            "llm": {"providers": [{"name": "api", "configured": True}], "local_ollama": False},
            "container": {"daemon": True}}
    assert preflight_hints(caps) == []


def test_preflight_hints_without_caps():
    assert preflight_hints({})            # 读不到能力表也要给一句可行动提示


# ── 引擎管家 ───────────────────────────────────────────────────────────────

def test_start_engine_uses_injected_starter_and_passes_config():
    seen: list[dict] = []
    shell = _shell(config={"kb": {"vector": False}},
                   engine_starter=lambda cfg: seen.append(cfg) or _info())
    info = shell.start_engine()
    assert info.base_url.endswith("8988") and seen == [{"kb": {"vector": False}}]


# ── 降级链（三档） ─────────────────────────────────────────────────────────

def test_open_ui_prefers_native_window():
    opened: list[tuple[str, str]] = []
    shell = _shell(window_opener=lambda url, title: opened.append((url, title)) or "pywebview",
                   browser_opener=lambda _u: pytest.fail("有原生窗口就不该开浏览器"))
    session = ClientSession(base_url="http://h:1", token="t")
    assert shell.open_ui(session) == "pywebview"
    assert opened == [("http://h:1/?token=t", "妙手（DeployFix）")]


def test_open_ui_falls_back_to_browser_without_webview():
    opened: list[str] = []
    shell = _shell(window_opener=lambda _u, _t: "",             # 没装 pywebview
                   browser_opener=lambda url: opened.append(url) or True)
    session = ClientSession(base_url="http://h:1", token="")
    assert shell.open_ui(session) == "browser"
    assert opened == ["http://h:1/"]


def test_open_ui_survives_window_backend_exception():
    shell = _shell(window_opener=lambda _u, _t: (_ for _ in ()).throw(RuntimeError("没有显示环境")),
                   browser_opener=lambda _u: False)
    session = ClientSession(base_url="http://h:1", token="")
    assert shell.open_ui(session) == "none", "窗口和浏览器都失败时也不能崩，要报地址"


def test_open_ui_none_backend_still_reports_url():
    said: list[str] = []
    shell = _shell(window_opener=lambda _u, _t: "", browser_opener=lambda _u: False,
                   say=said.append)
    session = ClientSession(base_url="http://h:1", token="")
    shell.open_ui(session)
    assert any("http://h:1/" in line for line in said)


# ── 原生窗口"隐形"回归（v0.26.0 真 Windows 实测 bug） ────────────────────────

def test_ensure_window_shown_starts_worker_with_title():
    """**回归**：安装器的 `.vbs` 用隐藏窗口样式拉起产物 → 窗口隐形；
    开窗口时必须有一个后台线程负责把自家窗口显出来（见 winhost 里的根因注释）。"""
    seen: list[str] = []
    done = threading.Event()

    def worker(*, title: str) -> str:
        seen.append(title)
        done.set()
        return "shown"

    thread = _ensure_window_shown(WINDOW_TITLE, worker=worker)
    assert thread is not None
    assert done.wait(3), "worker 没被调用"
    assert seen == [WINDOW_TITLE]
    assert thread.daemon, "不能拦住进程退出"


def test_ensure_window_shown_skipped_off_native_windows(monkeypatch):
    """非原生 Windows（WSL/Linux/macOS）不启这个线程（那边是别的窗口系统）。"""
    monkeypatch.setattr("deployfix.winhost.native_windows", lambda: False)
    assert _ensure_window_shown(WINDOW_TITLE) is None


def test_open_window_asks_for_visibility_before_blocking(monkeypatch):
    """顺序很重要：要在 `webview.start()` **之前**起线程（start 会阻塞到窗口关闭）。"""
    order: list[str] = []

    class FakeWebview:
        @staticmethod
        def create_window(title, url=None, **kw):
            # v0.56.2：窗口初始内容是加载页（html=），就绪后再 load_url 换页
            order.append("create_window:html" if kw.get("html") else "create_window:url")
            return type("W", (), {"load_url": lambda self, u: None,
                                  "resize": lambda self, w, h: None,
                                  "evaluate_js": lambda self, js: None})()

        @staticmethod
        def start():
            order.append("start")

    monkeypatch.setitem(sys.modules, "webview", FakeWebview)
    monkeypatch.setattr("deployfix.client._ensure_window_shown",
                        lambda title, **_kw: order.append(f"ensure:{title}"))
    assert _open_window("http://h:1/", WINDOW_TITLE) == "pywebview"
    # 顺序：先让窗口可见 → 建窗口（内容=加载页）→ start（阻塞，必须最后）
    assert order == ["ensure:" + WINDOW_TITLE, "create_window:html", "start"]


def test_open_window_returns_empty_without_pywebview(monkeypatch):
    monkeypatch.setitem(sys.modules, "webview", None)         # import webview → 失败
    monkeypatch.setattr("deployfix.client._ensure_window_shown",
                        lambda *_a, **_k: pytest.fail("没窗口可开时不该起可见性线程"))
    assert _open_window("http://h:1/", WINDOW_TITLE) == ""


# ── 托盘（可选） ───────────────────────────────────────────────────────────

def test_tray_skipped_gracefully_without_pystray(monkeypatch):
    """缺 pystray 时**静默跳过**（返回 False、不抛、不阻塞）。

    真后端在本机装了 pystray（X11 无 systray 宿主时 `run_detached()` 会留个后台线程），
    故这里把 `_run_tray` 换成"缺依赖"的替身 —— 模拟的正是它在没装依赖/无托盘环境下的返回值。
    """
    monkeypatch.setattr("deployfix.client._run_tray", lambda *_a, **_k: False)
    shell = _shell(tray_runner=None)                      # 走真 ClientShell.run_tray 分支
    session = ClientSession(base_url="http://h:1", token="")
    assert shell.run_tray(session, block=False) is False
    assert session.tray is False


def test_tray_runner_injected():
    calls: list[bool] = []
    shell = _shell(tray_runner=lambda session, sh, block, say: calls.append(block) or True)
    session = ClientSession(base_url="http://h:1", token="")
    assert shell.run_tray(session, block=True) is True
    assert calls == [True]


def test_tray_icon_name_is_ascii_safe():
    """回归（v0.15.0 实测 bug）：pystray 的 X11 后端把 icon title 按 latin-1 编码，
    中文标题会在构造 `pystray.Icon(...)` 时就抛 UnicodeEncodeError。托盘标识必须纯 ASCII。"""
    assert TRAY_ICON_NAME.isascii(), "托盘图标名出现非 ASCII 字符：pystray/X11 会在构造时崩"
    assert TRAY_ICON_NAME, "托盘图标名不能为空"


def test_tray_real_backend_never_raises(monkeypatch):
    """真后端在没有托盘依赖时必须**返回 bool 且不抛异常**。

    `sys.modules[name] = None` 会让 import 抛 ImportError（标准做法），
    正好模拟"没装 pystray"的真实环境。
    """
    from deployfix.client import _run_tray

    monkeypatch.setitem(sys.modules, "pystray", None)
    said: list[str] = []
    result = _run_tray(ClientSession(base_url="http://h:1", token=""), _shell(),
                       block=False, say=said.append)
    assert result is False
    assert said == [], "缺依赖是正常降级，不该刷提示"


# ── 一站式 run ─────────────────────────────────────────────────────────────

def test_run_url_only_opens_nothing():
    shell = _shell(window_opener=lambda _u, _t: pytest.fail("url_only 不该开窗口"))
    session = shell.run(url_only=True)
    assert session.base_url.endswith("8988")
    assert session.window == "none"


def test_run_opens_window_and_reports_hints():
    caps = {"forms": {"local": True},
            "llm": {"providers": [], "local_ollama": False},
            "container": {"daemon": True}}
    said: list[str] = []
    shell = _shell(caps_builder=lambda _cfg: caps, window_opener=lambda _u, _t: "pywebview",
                   say=said.append)
    session = shell.run(window=True)
    assert session.window == "pywebview"
    assert session.hints and any("LLM" in h for h in session.hints)
    assert any("提示：" in line for line in said)


def test_run_no_window_prints_address():
    said: list[str] = []
    shell = _shell(window_opener=lambda _u, _t: pytest.fail("no_window 不该开窗口"),
                   say=said.append)
    session = shell.run(window=False)
    assert session.window == "none"
    assert any("界面地址" in line for line in said)


def test_run_stop_on_exit_calls_stop(monkeypatch):
    stopped: list[bool] = []
    shell = _shell(window_opener=lambda _u, _t: "")
    monkeypatch.setattr(shell, "stop_engine", lambda: stopped.append(True) or True)
    shell.run(window=False, stop_on_exit=True)
    assert stopped == [True]


def test_run_keeps_engine_by_default(monkeypatch):
    stopped: list[bool] = []
    shell = _shell(window_opener=lambda _u, _t: "")
    monkeypatch.setattr(shell, "stop_engine", lambda: stopped.append(True) or True)
    shell.run(window=False)
    assert stopped == [], "默认保留引擎（下次打开秒开）"


def test_session_serializable():
    payload = ClientSession(base_url="http://h:1", token="t", window="pywebview").to_dict()
    assert payload == {"base_url": "http://h:1", "token": "t", "window": "pywebview",
                       "tray": False, "hints": [], "update": None}


# ── `client --url-only` 的输出契约（脚本/CI 要能直接抓） ─────────────────────

def test_url_only_prints_bare_url_on_its_own_line(monkeypatch):
    """**回归（v0.32.0 Linux 验收实测）**：`--url-only` 的输出以前是
    `✓ 界面地址 http://127.0.0.1:8988（窗口后端：none）` —— 地址与中文括号连写，
    脚本按空格切词会把括号一起带上（`ValueError: netloc ... under NFKC normalization`）。

    既然这个开关存在的意义就是"给脚本用"，地址必须**单独一行、无任何后缀**。
    """
    from typer.testing import CliRunner

    from deployfix.cli.main import app as cli_app

    class _FakeShell:
        def __init__(self, **_kw) -> None:
            pass

        def run(self, **_kw) -> ClientSession:
            return ClientSession(base_url="http://127.0.0.1:8988", token="t", window="none")

    monkeypatch.setattr("deployfix.client.ClientShell", _FakeShell)
    monkeypatch.setattr("deployfix.cli.main.load_config", lambda *_a, **_k: {})
    result = CliRunner().invoke(cli_app, ["client", "--url-only"])
    assert result.exit_code == 0, result.output
    lines = [ln.strip() for ln in result.output.splitlines() if ln.strip()]
    assert "http://127.0.0.1:8988" in lines, f"地址要独占一行：{lines}"
    assert any(ln.startswith("窗口后端") for ln in lines), "后端信息单独一行（不污染地址）"


# ── 更新检查（不阻塞启动） ─────────────────────────────────────────────────

def test_check_update_injected_and_serialized():
    shell = _shell(update_checker=lambda _cfg: {"current": "0.16.0", "available": "0.17.0",
                                                "url": "https://dl.example.com/x.zip"})
    payload = shell.check_update()
    assert payload["available"] == "0.17.0"


def test_safe_check_swallows_errors():
    def boom(_cfg):
        raise RuntimeError("网络炸了")

    shell = _shell(update_checker=boom)
    assert shell._safe_check() is None, "后台线程里跑的那条路径必须吞掉异常"


def test_run_records_update_and_says_it():
    said: list[str] = []
    shell = _shell(window_opener=lambda _u, _t: "pywebview", say=said.append,
                   update_checker=lambda _cfg: {"current": "0.16.0", "available": "0.17.0",
                                                "url": "https://dl.example.com/x.zip"})
    session = shell.run(window=True, check_update=True)
    assert session.update and session.update["available"] == "0.17.0"
    assert any("有新版本" in line for line in said)


def test_run_without_check_leaves_update_none():
    shell = _shell(window_opener=lambda _u, _t: "")
    assert shell.run(window=False).update is None


def test_update_notice_background_does_not_block():
    """后台查更新：**慢检查不能拖住启动**（宁可这次没结论，下次启动再说）。"""
    import time as _time

    def slow(_cfg):
        _time.sleep(5)
        return {"available": "9.9.9"}

    shell = _shell(update_checker=slow)
    started = _time.monotonic()
    result = shell.update_notice(background=True, timeout=0.3)
    assert _time.monotonic() - started < 2.0, "update_notice 阻塞了启动"
    assert result is None, "超时就不给结论"


def test_update_notice_background_picks_up_fast_result():
    shell = _shell(update_checker=lambda _cfg: {"available": "0.17.0"})
    assert shell.update_notice(background=True, timeout=5) == {"available": "0.17.0"}


def test_update_notice_sync_mode():
    shell = _shell(update_checker=lambda _cfg: {"available": "0.17.0"})
    assert shell.update_notice(background=False) == {"available": "0.17.0"}


# ── v0.56.0：启动加载体验（用户报的"双击后像没反应"）────────────────────────
def test_splash_shows_before_engine_ready():
    """窗口层：先建 splash（纯本地 HTML，不依赖引擎）→ 主窗口 hidden → 就绪后切换。"""
    from deployfix import client as c

    assert "正在启动" in c._SPLASH_HTML and "__df_fail" in c._SPLASH_HTML, "splash 要有文案与失败入口"
    assert "引擎就绪后自动进入界面" in c._SPLASH_HTML, "要说清为什么要等"
    from pathlib import Path as _P

    src = _P(c.__file__).read_text(encoding="utf-8")
    # v0.56.2（用户报的"加载动画没显示"）：改**同一窗口两阶段** —— 先把窗口内容设成加载页，
    # 就绪后 load_url 换页。原来的 splash 独立小窗 + hidden 主窗依赖后端对多窗口的支持，不稳。
    assert 'create_window(title, html=_SPLASH_HTML' in src, "窗口初始内容就是加载页（必然可见）"
    assert "window.load_url(url)" in src, "就绪后在同一个窗口里换页"
    assert "window.resize(1280, 860)" in src, "换页后放大到主窗口尺寸"
    assert "hidden=" not in src, "不再依赖 hidden 主窗口"
    assert "splash.destroy()" not in src, "不再有独立 splash 窗口要销毁"
    assert "__df_fail" in src, "超时要在同一窗口里切成失败说明（不无限转圈）"
    assert "def _swap()" in src and "deployfix-splash-swap" in src, "切换要在后台线程做"


def test_engine_health_probe_is_fail_safe():
    """就绪探测：打不通的端口 → False（绝不抛，探测不能把启动带崩）。"""
    from deployfix.client import engine_health_ok

    assert engine_health_ok("http://127.0.0.1:1", timeout=0.3) is False
    assert engine_health_ok("http://127.0.0.1:1/nope", timeout=0.3) is False


def test_open_window_signature_accepts_ready_and_hint():
    import inspect

    from deployfix.client import _open_window

    params = inspect.signature(_open_window).parameters
    assert "ready" in params and "timeout_s" in params and "log_hint" in params


def test_splash_has_minimum_visible_duration():
    """用户报的"加载页闪一下就消失"：客户端先起引擎再开窗 → 开窗时已就绪 → 立即换页。

    修法：强制加载页至少展示 min_show_s 再切换。
    """
    import inspect

    from deployfix import client as c

    params = inspect.signature(c._open_window).parameters
    assert "min_show_s" in params, "要有最短展示时长参数"
    assert params["min_show_s"].default >= 0.5, "默认至少半秒，否则仍像闪一下"
    src = __import__("pathlib").Path(c.__file__).read_text(encoding="utf-8")
    assert "remain = min_show_s - (_t.monotonic() - started)" in src, "切换前要等满最短时长"


# ── v0.56.4：窗口优先启动（用户报的"窗口出现太晚 + 加载页闪一下"）──────────────
def test_window_first_startup_order(monkeypatch):
    """要窗口时：**先建窗口（加载页）**，引擎在后台线程起，就绪后同一窗口换页。

    根因回顾：原来主线程先 `start_engine()` 阻塞到就绪才建窗 —— 屏幕上空等几秒，
    加载页只能闪一下（用户报的）。pywebview 的 `start()` 必须在主线程，所以必须这样分工。
    """
    from deployfix import client as c

    src = __import__("pathlib").Path(c.__file__).read_text(encoding="utf-8")
    assert "_run_windowed" in src and "client-start-engine" in src, "引擎要在后台线程起"
    assert "deployfix-window-swap" in src, "换页要在后台线程等就绪"
    assert "self._window_boot" in src, "要有防重入标志（内部那次 run 不再开窗）"

    order: list[str] = []

    class FakeWebview:
        @staticmethod
        def create_window(title, url=None, **kw):
            order.append("create_window:html" if kw.get("html") else "create_window:url")
            return type("W", (), {"load_url": lambda self, u: order.append("load_url"),
                                  "resize": lambda self, w, h: None,
                                  "evaluate_js": lambda self, js: None})()

        @staticmethod
        def start():
            order.append("webview.start")

    monkeypatch.setitem(sys.modules, "webview", FakeWebview)
    monkeypatch.setattr("deployfix.client._ensure_window_shown", lambda *_a, **_k: None)

    shell = c.ClientShell(config={}, window_opener=lambda *a, **k: "pywebview")
    calls: list[str] = []

    def fake_run(**kw):
        calls.append(f"run(window={kw.get('window')})")
        return c.ClientSession(base_url="http://127.0.0.1:9/", token="tok")

    monkeypatch.setattr(shell, "run", fake_run)
    shell._window_boot = False
    shell._run_windowed()

    # 窗口必须先于引擎就绪出现（create_window 发生在 webview.start 之前，且内容是加载页）
    import time as _t

    for _ in range(50):                                  # 换页在后台线程，等它跑完（最多 5s）
        if "load_url" in order:
            break
        _t.sleep(0.1)
    # 核心保证：**窗口（加载页）先出现，GUI 循环随后进主线程**。
    # （测试里换页线程可能先记录到 order，所以只断言"都在"与"窗口最先"，
    #  不断言 load_url 与 start 的先后 —— 那属于调度细节，不是行为契约。）
    assert order[0] == "create_window:html", f"应先建加载页窗口，实际 {order}"
    assert "webview.start" in order, f"主线程要进 GUI 循环，实际 {order}"
    assert calls == ["run(window=False)"], "引擎启动要复用 run() 且不开窗（防重入）"
    assert "load_url" in order, "就绪后要在同一窗口换页进界面"


def test_splash_window_matches_main_size():
    """用户报的：加载页尺寸要和正常页面一致（否则换页时「小窗突然变大」）。"""

    from deployfix import client as c

    src = __import__("pathlib").Path(c.__file__).read_text(encoding="utf-8")
    assert "create_window(title, html=_SPLASH_HTML, width=1280, height=860" in src, \
        "加载页窗口要与主窗口同尺寸"
    assert "min_size=(900, 600)" in src, "最小尺寸也要与主窗口一致"


def test_window_is_not_shown_twice():
    """用户报的「两次一闪而过的弹窗」：pywebview 自己会显示窗口，不许再调一次显示辅助函数。"""
    from deployfix import client as c

    src = __import__("pathlib").Path(c.__file__).read_text(encoding="utf-8")
    body = src.split("def _run_windowed", 1)[1].split("def open_ui", 1)[0]
    # 注释里会提到这个函数名，所以断言"带参数的调用"不存在
    assert "_ensure_window_shown(title)" not in body, \
        "_run_windowed 里不该再调 _ensure_window_shown(title)（会二次显示 → 两次闪窗）"


def test_window_is_brought_to_foreground():
    """用户报的：双击后 UI 在后台，要自己去任务栏点。切进界面时要**强制前台**。"""
    from deployfix import client as c

    src = __import__("pathlib").Path(c.__file__).read_text(encoding="utf-8")
    assert "def _force_foreground(window)" in src, "要有置前台函数"
    assert "SetForegroundWindow" in src, "Windows 上要真的请求前台焦点"
    assert "window.on_top = True" in src and "window.on_top = False" in src, \
        "短暂置顶后必须取消（不能一直挡住别人）"
    body = src.split("def _run_windowed", 1)[1]
    assert "_force_foreground(win)" in body, "窗口优先流程里也要置前台"
