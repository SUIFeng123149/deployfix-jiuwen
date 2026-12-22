"""v0.56.29 测试（_scratch）：代理自动探测 + 克隆回落。

**全部打桩**：不联网、不真克隆。验的是决策与话术：
- 系统代理（注册表）两种写法都能解析；
- 候选顺序：环境变量 → 系统代理 → 本机在监听的常见端口（只收"真有人在监听"的）；
- 克隆：直连成功就不碰代理；直连网络失败 → 用代理重试成功 → 回报"用了哪个代理"；
- 认证类失败（仓库不存在）**不去试代理**（省时间且不误导）；
- 全失败时把"试过哪些"如实回报；提示怎么配。
"""
from __future__ import annotations

import subprocess
from pathlib import Path

from deployfix import netproxy as np


def _proc(code: int = 0, err: str = "") -> subprocess.CompletedProcess:
    return subprocess.CompletedProcess(["git"], code, stdout="", stderr=err)


# ── 系统代理解析 ───────────────────────────────────────────────────────────
def test_system_proxy_parses_single_form(monkeypatch):
    # 打模块内判定（**不要** patch 全局 os.name —— 那会让 pytest 自己选到 WindowsPath 而崩）
    monkeypatch.setattr(np, "is_windows", lambda: True)
    fake = _FakeWinreg({"ProxyEnable": 1, "ProxyServer": "127.0.0.1:7890"})
    monkeypatch.setitem(__import__("sys").modules, "winreg", fake)
    got = np.system_proxy({})
    assert "http://127.0.0.1:7890" in got and "socks5h://127.0.0.1:7890" in got


def test_system_proxy_parses_per_protocol_form(monkeypatch):
    monkeypatch.setattr(np, "is_windows", lambda: True)
    fake = _FakeWinreg({"ProxyEnable": 1,
                        "ProxyServer": "http=127.0.0.1:8080;https=127.0.0.1:8443;socks=127.0.0.1:1080"})
    monkeypatch.setitem(__import__("sys").modules, "winreg", fake)
    got = np.system_proxy({})
    assert "http://127.0.0.1:8443" in got          # https 优先
    assert "http://127.0.0.1:8080" in got
    assert "socks5h://127.0.0.1:1080" in got


def test_system_proxy_disabled_or_opt_out(monkeypatch):
    monkeypatch.setattr(np, "is_windows", lambda: True)
    monkeypatch.setitem(__import__("sys").modules, "winreg",
                        _FakeWinreg({"ProxyEnable": 0, "ProxyServer": "127.0.0.1:7890"}))
    assert np.system_proxy({}) == []
    monkeypatch.setitem(__import__("sys").modules, "winreg",
                        _FakeWinreg({"ProxyEnable": 1, "ProxyServer": "127.0.0.1:7890"}))
    assert np.system_proxy({"DEPLOYFIX_NO_SYSTEM_PROXY": "1"}) == []


class _FakeWinreg:
    """最小 winreg 替身（读 `Internet Settings` 用）。"""

    HKEY_CURRENT_USER = 0

    def __init__(self, values: dict) -> None:
        self.values = values

    def OpenKey(self, *_a):
        return _FakeKey(self.values)

    def QueryValueEx(self, key, name):
        return key.get(name)


class _FakeKey:
    def __init__(self, values: dict) -> None:
        self.values = values

    def __enter__(self):
        return self                              # with 里拿到的是 key 对象（不是内部 dict）

    def __exit__(self, *exc):
        return False

    def get(self, name):
        if name not in self.values:
            raise OSError("no such value")
        return self.values[name], 4              # winreg 的返回值形如 (值, 类型)


# ── 候选顺序 ───────────────────────────────────────────────────────────────
def test_candidates_order_env_then_system_then_probed_ports(monkeypatch):
    monkeypatch.setattr(np, "system_proxy", lambda environ=None: ["http://sys:8080"])
    listening = {7890, 10809}
    got = np.candidate_proxies(environ={"https_proxy": "http://env:1234"},
                               prober=lambda host, port: port in listening,
                               hosts=["127.0.0.1"], ports=[7890, 7897, 10809])
    assert got[0] == "http://env:1234", "环境变量优先"
    assert got[1] == "http://sys:8080", "其次系统代理"
    assert "http://127.0.0.1:7890" in got and "http://127.0.0.1:10809" in got


def test_candidates_skip_ports_nobody_listens_on(monkeypatch):
    monkeypatch.setattr(np, "system_proxy", lambda environ=None: [])
    got = np.candidate_proxies(environ={}, prober=lambda host, port: False,
                               hosts=["127.0.0.1"], ports=[7890, 7897])
    assert got == [], "没有监听者就不该把死端口塞进候选（免得白等）"


def test_host_candidates_include_wsl_host_ip(monkeypatch, tmp_path):
    resolv = tmp_path / "resolv.conf"
    resolv.write_text("nameserver 172.29.240.1\n", encoding="utf-8")
    monkeypatch.setattr(np, "is_linux", lambda: True)
    monkeypatch.setattr(np, "Path", _FakePath(resolv))
    hosts = np.host_candidates()
    assert "127.0.0.1" in hosts and "172.29.240.1" in hosts


class _FakePath:
    """把 `np.Path('/etc/resolv.conf')` 指到临时文件（只为这一条用例）。"""

    def __init__(self, target: Path) -> None:
        self.target = target

    def __call__(self, *_a, **_kw):
        return self.target


# ── 克隆回落 ───────────────────────────────────────────────────────────────
def test_clone_direct_success_never_touches_proxy():
    calls: list[list[str]] = []

    def run(argv, **kw):
        calls.append(argv)
        return _proc(0)

    out = np.clone("https://github.com/a/b.git", Path("/tmp/x"), run=run, say=lambda _m: None,
                   candidates=["http://127.0.0.1:7890"])
    assert out["ok"] is True and out["proxy"] == ""
    assert len(calls) == 1 and "http.proxy" not in " ".join(calls[0]), "直连成功不该带代理参数"


def test_clone_falls_back_to_detected_proxy():
    """用户的核心诉求：直连不通 → 自动用代理克隆成功。"""
    calls: list[list[str]] = []

    def run(argv, **kw):
        calls.append(argv)
        joined = " ".join(argv)
        if "http.proxy=http://127.0.0.1:7890" in joined:
            return _proc(0)                       # 代理这条路成功
        return _proc(128, "fatal: unable to access 'https://github.com/a/b.git/': "
                          "Failed to connect to github.com port 443: Timed out")

    logs: list[str] = []
    out = np.clone("https://github.com/a/b.git", Path("/tmp/x"), run=run, say=logs.append,
                   candidates=["http://127.0.0.1:7890"])
    assert out["ok"] is True
    assert out["proxy"] == "http://127.0.0.1:7890"
    assert any("http.proxy=http://127.0.0.1:7890" in " ".join(c) for c in calls)
    assert any("代理" in line for line in logs), "要让日志说清走了代理"


def test_clone_retries_socks_when_http_fails():
    """同一端口常同时开 http 与 socks：http 失败要自动换 socks5h 再试。"""
    def run(argv, **kw):
        joined = " ".join(argv)
        if "socks5h://127.0.0.1:7890" in joined:
            return _proc(0)
        return _proc(128, "fatal: Failed to connect to github.com port 443: Timed out")

    out = np.clone("https://github.com/a/b.git", Path("/tmp/x"), run=run, say=lambda _m: None,
                   candidates=["http://127.0.0.1:7890"])
    assert out["ok"] is True and out["proxy"] == "socks5h://127.0.0.1:7890"


def test_clone_does_not_try_proxy_for_auth_errors():
    """仓库不存在/认证失败：换代理也解决不了 → 不该把候选代理跑一遍（省时间、不误导）。"""
    tried: list[list[str]] = []

    def run(argv, **kw):
        tried.append(argv)
        return _proc(128, "remote: Repository not found.\nfatal: repository 'https://github.com/a/x.git/' "
                          "not found")

    out = np.clone("https://github.com/a/x.git", Path("/tmp/x"), run=run, say=lambda _m: None,
                   candidates=["http://127.0.0.1:7890", "http://127.0.0.1:10809"])
    assert out["ok"] is False
    assert len(tried) == 1, "认证类失败只该试一次直连"
    assert out["attempts"][0]["proxy"] == ""


def test_clone_reports_all_failures_and_hint():
    logs: list[str] = []

    def run(argv, **kw):
        return _proc(128, "fatal: Failed to connect to github.com port 443: Timed out")

    out = np.clone("https://github.com/a/b.git", Path("/tmp/x"), run=run, say=logs.append,
                   candidates=["http://127.0.0.1:7890"])
    assert out["ok"] is False
    proxies = [a["proxy"] for a in out["attempts"]]
    assert "" in proxies and "http://127.0.0.1:7890" in proxies
    assert any("都失败" in line for line in logs)


def test_patching_platform_flags_does_not_touch_global_os():
    """回归防线：这些用例只打模块内判定，**绝不**去改全局 `os.name` / `sys.platform`。

    改全局的后果不是"测试不准"，而是 pytest 自己崩（`WindowsPath` on Linux）——
    v0.56.27 在 test_proc/test_winhost 上刚修过一次，v0.56.29 我写新测试时又犯了一次。
    """
    import os as _os
    import sys as _sys

    assert _os.name == "posix", "全局 os.name 不该被改"
    assert not _sys.platform.startswith("win"), "全局 sys.platform 不该被改"


def test_clone_without_candidates_tells_user_how_to_configure():
    def run(argv, **kw):
        return _proc(128, "fatal: Could not resolve host: github.com")

    logs: list[str] = []
    out = np.clone("https://github.com/a/b.git", Path("/tmp/x"), run=run, say=logs.append,
                   candidates=[])
    assert out["ok"] is False
    assert "HTTPS_PROXY" in out["error"] or "http.proxy" in out["error"], "要给出怎么配代理"
    assert any("没找到可用代理" in line for line in logs)
