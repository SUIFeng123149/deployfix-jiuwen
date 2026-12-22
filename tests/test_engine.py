"""引擎生命周期（`deployfix.engine`）测试。

分两类（见 P0 验收 docs/dev/client-roadmap.md §2.2/§2.5）：

1. **纯逻辑**：目录/token/info/端口顺延/幂等/陈旧清理——一律不真监听端口（fake spawn + fake health）；
2. **真实端到端**（`test_engine_end_to_end`，唯一会拉起真进程的用例）：临时 DEPLOYFIX_HOME
   下 `start()` 真引擎 → TCP 可连 + `/api/v1/health` 200 + **带 token 访问 `/api/v1/protocol`
   200（无/错 token → 401）** → `stop()` 后进程消失、engine.json 清理。

关于 health 断言：`/api/v1/health` 由 `web/app.py` 提供（P0 交付物 4，已合并），
`/api/v1/protocol`（需 token）也已就绪，故本文件按已就绪断言；`start()` 的就绪条件本身就是
"health 200 + token 被接受"，两处一致。
"""

from __future__ import annotations

import contextlib
import json
import logging
import re
import socket
import subprocess
import sys
import time
from pathlib import Path

import httpx
import pytest

from deployfix import config as cfg
from deployfix import engine


@pytest.fixture
def home(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> Path:
    """隔离数据目录：engine.* 全落 tmp_path，且子进程经 DEPLOYFIX_HOME 与父进程同源。"""
    monkeypatch.setattr(cfg, "APP_DIR", tmp_path)
    monkeypatch.setenv("DEPLOYFIX_HOME", str(tmp_path))
    monkeypatch.setattr(engine, "_CHILDREN", {})       # 不把测试进程的子进程表带出用例
    return tmp_path


class _FakeProc:
    """假子进程：start/_wait_ready/_terminate 只用到 pid/poll/terminate/kill/wait。"""

    def __init__(self, pid: int) -> None:
        self.pid = pid
        self.terminated = False

    def poll(self) -> None:
        return None

    def terminate(self) -> None:
        self.terminated = True

    def kill(self) -> None:
        self.terminated = True

    def wait(self, timeout: float | None = None) -> int:
        return 0


@contextlib.contextmanager
def _listen(port: int):
    """占用一个本地端口（模拟"端口被占"）。"""
    sock = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
    sock.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
    sock.bind(("127.0.0.1", port))
    sock.listen(1)
    try:
        yield sock
    finally:
        sock.close()


def _dead_pid() -> int:
    """一个确定已退出且被回收的 pid。"""
    proc = subprocess.Popen([sys.executable, "-c", "pass"])
    proc.wait()
    return proc.pid


def _fake_running_info(pid: int = 424242) -> engine.EngineInfo:
    return engine.EngineInfo(host="127.0.0.1", port=8988, pid=pid, token="a" * 32,
                             started_at="2026-01-01T00:00:00Z", version="0.13.0",
                             home="/tmp/home")


def _free_port() -> int:
    """让内核给一个当前空闲的端口（随即释放，仅供测试脚手架使用）。"""
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        return int(sock.getsockname()[1])


def _listener_pid(port: int) -> int | None:
    """该端口当前的监听进程 pid（`ss -tlnpH`，与 env/fingerprint.py 同数据源）；解析不到 → None。"""
    proc = subprocess.run(["ss", "-tlnpH"], capture_output=True, text=True, check=False)
    for line in proc.stdout.splitlines():
        found = re.search(r"pid=(\d+)", line) if f":{port} " in line else None
        if found:
            return int(found.group(1))
    return None


def _assert_port_released(info: engine.EngineInfo, timeout: float = 2.0) -> None:
    """stop() 后端口应已释放（能重新 bind）。

    默认端口段 8988-8998 是**共享**的：同机并发的另一个引擎/`deployfix web` 可能刚好接手
    该端口——那种情况不算残留（残留的权威判据是进程与 engine.json，见用例内断言），
    只有"监听者就是我们的 pid"才判失败。

    判定用 bind 而非 connect：connect 超时（对端 backlog 满）并不代表端口已释放，
    而 bind 失败才是"确实有人在 listen"（复用引擎自身的 `_port_free` 口径）。
    """
    deadline = time.monotonic() + timeout
    while True:
        if engine._port_free(info.host, info.port):
            return                                     # 正常路径：端口已释放
        owner = _listener_pid(info.port)
        if owner is not None and owner != info.pid:
            return                                     # 端口被别的进程接手 → 非残留
        if time.monotonic() >= deadline:
            pytest.fail(f"stop() 后端口 {info.port} 仍被监听"
                        f"（监听者 pid={owner}，本引擎 pid={info.pid}）")
        time.sleep(0.2)


# ── 目录与 token ────────────────────────────────────────────────────────
def test_engine_dir_created_and_paths(home: Path) -> None:
    path = engine.engine_dir()
    assert path == home / engine.ENGINE_DIR_NAME == home / "engine"
    assert path.is_dir()
    assert engine.token_path() == path / "token"
    assert engine.info_path() == path / "engine.json"
    assert engine.pid_path() == path / "engine.pid"
    assert engine.log_path() == path / "engine.log"
    # config["home"] 显式覆盖（测试/多实例场景）
    assert engine.engine_dir({"home": str(home / "alt")}) == home / "alt" / "engine"


def test_write_token_is_32_hex_and_0600(home: Path) -> None:
    assert engine.read_token() is None                 # 无文件 → None
    token = engine.write_token()
    assert len(token) == 32
    assert token == engine.read_token()
    assert (engine.token_path().stat().st_mode & 0o777) == 0o600


def test_write_token_rotates_and_tightens_loose_file(home: Path) -> None:
    first = engine.write_token()
    engine.token_path().chmod(0o644)                   # 模拟历史遗留的松权限
    second = engine.write_token()
    assert second != first                             # 每次 start 都换 token（旧 token 立即失效）
    assert (engine.token_path().stat().st_mode & 0o777) == 0o600


def test_read_token_empty_file_is_none(home: Path) -> None:
    engine.token_path().write_text("  \n", encoding="utf-8")
    assert engine.read_token() is None


# ── engine.json ─────────────────────────────────────────────────────────
def test_read_info_missing_and_corrupt(home: Path) -> None:
    assert engine.read_info() is None
    engine.info_path().write_text("{ not json", encoding="utf-8")
    assert engine.read_info() is None
    engine.info_path().write_text("[1, 2]", encoding="utf-8")
    assert engine.read_info() is None
    engine.info_path().write_text('{"host": "127.0.0.1"}', encoding="utf-8")   # 字段不全
    assert engine.read_info() is None


def test_read_info_roundtrip_and_as_dict(home: Path) -> None:
    engine.write_token()
    engine.info_path().write_text(json.dumps({
        "host": "127.0.0.1", "port": 8989, "pid": 123, "started_at": "2026-01-01T00:00:00Z",
        "version": "0.13.0", "home": str(home), "extra": "ignored",
    }), encoding="utf-8")
    info = engine.read_info()
    assert info is not None
    assert (info.host, info.port, info.pid, info.version) == ("127.0.0.1", 8989, 123, "0.13.0")
    assert info.token == engine.read_token()           # token 来自 0600 的 token 文件
    assert info.base_url == "http://127.0.0.1:8989"
    assert info.as_dict()["port"] == 8989
    assert info.as_dict()["home"] == str(home)


def test_engine_info_ipv6_base_url() -> None:
    assert _fake_running_info().as_dict()["token"] == "a" * 32
    v6 = engine.EngineInfo(host="::1", port=8988, pid=1, token="t", started_at="",
                           version="", home="")
    assert v6.base_url == "http://[::1]:8988"


# ── 探活与陈旧清理 ──────────────────────────────────────────────────────
def test_is_alive_false_for_none_and_dead_pid(home: Path) -> None:
    assert engine.is_alive(None) is False
    assert engine.is_alive(_fake_running_info(pid=_dead_pid())) is False   # pid 不存活 → 不发 HTTP


def test_status_none_when_pid_dead_and_cleans_files(home: Path) -> None:
    token = engine.write_token()
    engine.info_path().write_text(json.dumps({
        "host": "127.0.0.1", "port": 8988, "pid": _dead_pid(),
        "started_at": "2026-01-01T00:00:00Z", "version": "0.13.0", "home": str(home),
    }), encoding="utf-8")
    engine.pid_path().write_text("0\n", encoding="utf-8")

    assert engine.status() is None
    assert not engine.info_path().exists()             # 陈旧文件被清理
    assert not engine.pid_path().exists()
    assert engine.read_token() == token                # token 保留（排查/复用）


def test_status_keeps_info_when_alive_but_token_rejected(home: Path,
                                                         monkeypatch: pytest.MonkeyPatch) -> None:
    """pid 活着但 token 不被接受 → 报 None，但保留 engine.json（否则会留下拿不到 token 的孤儿引擎）。"""
    engine.write_token()
    engine.info_path().write_text(json.dumps({
        "host": "127.0.0.1", "port": 8988, "pid": 424242,
        "started_at": "2026-01-01T00:00:00Z", "version": "0.13.0", "home": str(home),
    }), encoding="utf-8")
    monkeypatch.setattr(engine, "_pid_alive", lambda pid: True)
    monkeypatch.setattr(engine, "_health_ok", lambda *a, **k: True)
    monkeypatch.setattr(engine, "_token_ok", lambda *a, **k: False)

    assert engine.status() is None
    assert engine.info_path().exists()                 # 保留：后续 start() 要按 pid 收掉它


# ── start / stop（纯逻辑：不真监听端口） ────────────────────────────────
def test_self_command_dev_mode_uses_python_c(monkeypatch: pytest.MonkeyPatch) -> None:
    """开发态：`python -c "…serve(...)"`（不需要 CLI 参数解析）。"""
    monkeypatch.delattr(sys, "frozen", raising=False)
    cmd = engine.self_command("127.0.0.1", 8988)
    assert cmd[0] == sys.executable and cmd[1] == "-c"
    assert "deployfix.engine import serve" in cmd[2]
    assert cmd[-2:] == ["127.0.0.1", "8988"]


def test_self_command_frozen_mode_uses_subcommand(monkeypatch: pytest.MonkeyPatch) -> None:
    """**冻结态（打包产物）必须走子命令**：`sys.executable` 是产物自己，不是 Python。

    回归（v0.16.0）：打包后 `sys.executable -c "…"` 会命中 `__main__` 的"无参数=起客户端壳"
    分支 —— 子进程又开一个壳、又去抢同一个端口，引擎永远起不来。实测部署产物时才发现。
    """
    monkeypatch.setattr(sys, "frozen", True, raising=False)
    cmd = engine.self_command("127.0.0.1", 8988)
    assert cmd == [sys.executable, "engine", "serve", "127.0.0.1", "8988"]
    assert "-c" not in cmd, "冻结态不能用 -c（产物不是解释器）"


def test_spawn_server_uses_self_command(home: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    """`_spawn_server` 的 argv 必须来自 `self_command`（一处决定、两处一致）。"""
    captured: dict = {}

    class _Proc:
        pid = 12345

    def fake_popen(cmd, **kwargs):
        captured["cmd"] = cmd
        captured["env"] = kwargs.get("env", {})
        return _Proc()

    monkeypatch.setattr(engine.subprocess, "Popen", fake_popen)
    monkeypatch.setattr(sys, "frozen", True, raising=False)

    engine._spawn_server(None, "127.0.0.1", 8988, log=False)

    assert captured["cmd"] == [sys.executable, "engine", "serve", "127.0.0.1", "8988"]
    assert captured["env"]["DEPLOYFIX_HOME"] == str(engine._app_dir(None))


def test_start_is_idempotent_when_alive(home: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    token = engine.write_token()
    engine.info_path().write_text(json.dumps({
        "host": "127.0.0.1", "port": 8988, "pid": 424242,
        "started_at": "2026-01-01T00:00:00Z", "version": "0.13.0", "home": str(home),
    }), encoding="utf-8")
    calls: list[tuple] = []
    monkeypatch.setattr(engine, "is_alive", lambda info, timeout=1.0: True)
    monkeypatch.setattr(engine, "_spawn_server", lambda *a, **k: calls.append(a) or _FakeProc(1))

    info = engine.start()

    assert calls == []                                 # 未重复 spawn
    assert info.pid == 424242 and info.port == 8988    # 返回既有实例
    assert info.token == token and engine.read_token() == token      # 未轮换 token


def test_start_shifts_port_when_default_busy(home: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setattr(engine, "is_alive", lambda info, timeout=1.0: False)
    monkeypatch.setattr(engine, "_wait_ready", lambda *a, **k: "")
    spawned: list[tuple] = []

    def fake_spawn(config, host, port, log):
        spawned.append((host, port))
        return _FakeProc(5150)

    monkeypatch.setattr(engine, "_spawn_server", fake_spawn)
    with contextlib.ExitStack() as stack:
        # 先占住默认端口（"8988 被占 → 顺延到 8989"）。若环境里已有别的引擎正占着 8988
        # （同机并发开发/手工验收很常见），本例退化为"选段内最小空闲端口"的通用断言，
        # 不因外部占用而假失败。
        if engine._port_free("127.0.0.1", engine.DEFAULT_PORT):
            stack.enter_context(_listen(engine.DEFAULT_PORT))
        free = [p for p in range(engine.DEFAULT_PORT, engine.PORT_SCAN_LAST + 1)
                if engine._port_free("127.0.0.1", p)]
        if not free:
            pytest.skip(f"{engine.DEFAULT_PORT}-{engine.PORT_SCAN_LAST} 全被占用（环境里已有其他引擎）")
        info = engine.start()

    assert spawned == [("127.0.0.1", free[0])]          # 顺延：不碰被占端口，取段内最小空闲
    assert [info.port, info.pid] == [free[0], 5150]
    assert json.loads(engine.info_path().read_text(encoding="utf-8"))["port"] == info.port


def test_start_raises_when_explicit_port_busy(home: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setattr(engine, "is_alive", lambda info, timeout=1.0: False)
    monkeypatch.setattr(engine, "_spawn_server", lambda *a, **k: _FakeProc(1))
    with _listen(_free_port()) as sock:                # 显式端口（非 0/8988）：被占即报错
        busy = int(sock.getsockname()[1])
        with pytest.raises(RuntimeError) as excinfo:
            engine.start(port=busy)

    message = str(excinfo.value)
    assert str(busy) in message and "占用" in message   # 明确报错，不静默换端口
    assert engine.read_token() is None                 # 失败路径无副作用（没写 token/engine.json）
    assert not engine.info_path().exists()


def test_start_timeout_kills_child_and_reports_log(home: Path,
                                                   monkeypatch: pytest.MonkeyPatch) -> None:
    engine.log_path().write_text("x" * 3000 + "BOOT-FAILURE\n", encoding="utf-8")
    sleeper = subprocess.Popen(                      # cmdline 含 deployfix：与真实引擎同族
        [sys.executable, "-c", "import time; time.sleep(60)  # deployfix.engine"],
        start_new_session=True)
    monkeypatch.setattr(engine, "is_alive", lambda info, timeout=1.0: False)
    monkeypatch.setattr(engine, "_spawn_server", lambda *a, **k: sleeper)
    monkeypatch.setattr(engine, "_wait_ready", lambda *a, **k: "引擎进程已退出（测试桩）")

    with pytest.raises(RuntimeError) as excinfo:
        engine.start(wait_s=0.5)

    sleeper.wait(timeout=10)
    assert sleeper.poll() is not None                  # 超时 → 子进程已被杀掉
    message = str(excinfo.value)
    assert "启动超时" in message and "引擎进程已退出（测试桩）" in message
    assert "BOOT-FAILURE" in message
    tail = message.split("引擎日志尾部")[-1]             # 只看日志尾部那段（错误信息自身含 'x'）
    assert tail.count("x") == 2000 - len("BOOT-FAILURE\n")      # 尾部只取末尾 2000 字符
    assert not engine.info_path().exists()             # 失败不留"看起来在跑"的 engine.json


def test_start_fails_when_token_not_accepted(home: Path,
                                            monkeypatch: pytest.MonkeyPatch) -> None:
    """回归（端到端联调实测）：health 通但 token 不被接受时，start 必须失败并杀掉子进程。

    否则客户端壳会拿到一个"start 成功、请求 401"的实例（端口上是别的/旧 token 的引擎）。
    """
    monkeypatch.setattr(engine, "is_alive", lambda info, timeout=1.0: False)
    monster = _FakeProc(777)
    monkeypatch.setattr(engine, "_spawn_server", lambda *a, **k: monster)
    monkeypatch.setattr(engine, "_health_ok", lambda *a, **k: True)
    monkeypatch.setattr(engine, "_token_ok", lambda *a, **k: False)

    with pytest.raises(RuntimeError) as excinfo:
        engine.start(wait_s=0.3)

    message = str(excinfo.value)
    assert "token" in message and engine.PROTOCOL_PATH in message   # 可行动：指明是 token 不被接受
    assert monster.terminated                          # 失败的子进程被回收
    assert not engine.info_path().exists()             # 不留"可用"的假象
    assert engine.status() is None


def test_is_alive_requires_token_accepted(home: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    info = _fake_running_info()
    monkeypatch.setattr(engine, "_pid_alive", lambda pid: True)
    monkeypatch.setattr(engine, "_health_ok", lambda *a, **k: True)

    monkeypatch.setattr(engine, "_token_ok", lambda *a, **k: False)
    assert engine.is_alive(info) is False              # 活着但 token 不匹配 → 不可用
    assert "token" in engine._ready_reason(info)

    monkeypatch.setattr(engine, "_token_ok", lambda *a, **k: True)
    assert engine.is_alive(info) is True
    assert engine._ready_reason(info) == ""


def test_port_shift_is_logged_with_occupant(home: Path, monkeypatch: pytest.MonkeyPatch,
                                            caplog: pytest.LogCaptureFixture) -> None:
    """顺延不静默：被占端口 + 占用者归因（无 engine.json → "未知进程"）必须出现在日志里。"""
    monkeypatch.setattr(engine, "is_alive", lambda info, timeout=1.0: False)
    monkeypatch.setattr(engine, "_wait_ready", lambda *a, **k: "")
    monkeypatch.setattr(engine, "_spawn_server", lambda *a, **k: _FakeProc(99))

    with contextlib.ExitStack() as stack:
        # 保证默认端口被占：本来就空闲则自己占住；已被外部进程占着（同机并发开发）也可用——
        # 两种情况下"未知进程占用 → 改用 N"这条 WARNING 都应出现。
        if engine._port_free("127.0.0.1", engine.DEFAULT_PORT):
            stack.enter_context(_listen(engine.DEFAULT_PORT))
        free = [p for p in range(engine.DEFAULT_PORT, engine.PORT_SCAN_LAST + 1)
                if engine._port_free("127.0.0.1", p)]
        if not free:
            pytest.skip(f"{engine.DEFAULT_PORT}-{engine.PORT_SCAN_LAST} 全被占用（环境里已有其他引擎）")
        with caplog.at_level(logging.WARNING, logger="deployfix.engine"):
            info = engine.start()

    assert info.port == free[0]
    assert str(engine.DEFAULT_PORT) in caplog.text
    assert "未知进程" in caplog.text                    # 占用者归因（engine.json 不存在）
    assert f"改用 {info.port}" in caplog.text            # 明确写出改用了哪个端口


def test_stop_without_instance_is_false(home: Path) -> None:
    assert engine.stop() is False
    assert engine.stop() is False                      # 幂等
    assert not engine.info_path().exists()


def test_stop_sigterm_and_cleanup(home: Path) -> None:
    engine.write_token()
    sleeper = subprocess.Popen(
        [sys.executable, "-c", "import time; time.sleep(60)  # deployfix.engine"],
        start_new_session=True)
    engine.info_path().write_text(json.dumps({
        "host": "127.0.0.1", "port": 8988, "pid": sleeper.pid,
        "started_at": "2026-01-01T00:00:00Z", "version": "0.13.0", "home": str(home),
    }), encoding="utf-8")
    engine.pid_path().write_text(f"{sleeper.pid}\n", encoding="utf-8")

    assert engine.stop(timeout=5.0) is True
    sleeper.wait(timeout=5)
    assert sleeper.poll() is not None
    assert not engine.info_path().exists()
    assert not engine.pid_path().exists()
    assert engine.read_token() is not None             # token 保留（下次 start 才轮换）
    assert engine.stop() is False                      # 已无实例


# ── 真实端到端（唯一会真起进程的用例，约 10-20s：引擎首启要导入 Web/工具链） ──
@pytest.mark.slow
def test_engine_end_to_end(home: Path) -> None:
    """P0 契约（§2.2）：start → /api/v1/health 200 → stop，全程无残留。"""
    if not any(engine._port_free("127.0.0.1", p)
               for p in range(engine.DEFAULT_PORT, engine.PORT_SCAN_LAST + 1)):
        pytest.skip(f"{engine.DEFAULT_PORT}-{engine.PORT_SCAN_LAST} 全被占用（环境里已有其他引擎）")
    info = engine.start(wait_s=60.0)
    try:
        assert info.pid > 0
        assert engine.DEFAULT_PORT <= info.port <= engine.PORT_SCAN_LAST
        with socket.create_connection((info.host, info.port), timeout=2.0):
            pass                                        # TCP 可连（/api/v1 未就绪时的下界断言）
        resp = httpx.get(f"{info.base_url}/api/v1/health", timeout=5.0, trust_env=False)
        assert resp.status_code == 200
        assert resp.json().get("version")

        # 回归（端到端联调实测的竞态）：start 之后**当前 token 必须立即可用**——
        # 客户端壳假定"start 成功 ⇒ 立刻能带 token 调 v1 接口"。
        with_token = httpx.get(f"{info.base_url}{engine.PROTOCOL_PATH}", timeout=5.0,
                               trust_env=False, headers={engine.TOKEN_HEADER: info.token})
        assert with_token.status_code == 200, with_token.text
        assert with_token.json().get("protocol")
        assert engine.read_token() == info.token            # 盘上的 token 就是它接受的那个
        without_token = httpx.get(f"{info.base_url}{engine.PROTOCOL_PATH}", timeout=5.0,
                                  trust_env=False)
        assert without_token.status_code == 401            # 鉴权确实生效（不是"没锁"）
        wrong_token = httpx.get(f"{info.base_url}{engine.PROTOCOL_PATH}", timeout=5.0,
                                trust_env=False, headers={engine.TOKEN_HEADER: "deadbeef"})
        assert wrong_token.status_code == 401

        assert engine.info_path().exists() and engine.token_path().exists()
        saved = json.loads(engine.info_path().read_text(encoding="utf-8"))
        assert saved["pid"] == info.pid and saved["port"] == info.port
        assert "token" not in saved                     # 机密只落 0600 的 token 文件
        assert engine.read_token() == info.token
        assert len(info.token) == 32
        assert engine.status().pid == info.pid          # status() 认这个实例
    finally:
        assert engine.stop() is True

    assert not engine.info_path().exists()
    assert not engine.pid_path().exists()
    assert not engine._pid_alive(info.pid)              # 进程真的没了（残留的权威判据）
    _assert_port_released(info)
    assert engine.token_path().exists()                 # token 与 log 保留供排查
    assert engine.log_path().exists()
    assert engine.status() is None


# ── 端口释放判定助手（防止上面的"无残留"断言被外来监听者误伤/误放） ──────
_LISTEN_SNIPPET = ("import socket, sys, time\n"
                   "s = socket.socket()\n"
                   "s.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)\n"
                   "s.bind(('127.0.0.1', int(sys.argv[1])))\n"
                   "s.listen(1)\n"
                   "time.sleep(30)\n")


def _wait_connectable(port: int, timeout: float = 5.0) -> None:
    deadline = time.monotonic() + timeout
    while True:
        try:
            socket.create_connection(("127.0.0.1", port), timeout=0.5).close()
            return
        except OSError:
            if time.monotonic() >= deadline:
                pytest.fail(f"测试脚手架：{port} 未被监听")
            time.sleep(0.1)


def test_port_release_helper_tolerates_foreign_listener() -> None:
    port = _free_port()
    info = engine.EngineInfo(host="127.0.0.1", port=port, pid=_dead_pid(), token="",
                             started_at="", version="", home="")
    with _listen(port):                                # 监听者是本测试进程，不是"我们的引擎"
        _assert_port_released(info, timeout=0.2)


def test_port_release_helper_fails_when_engine_pid_still_listens() -> None:
    port = _free_port()
    child = subprocess.Popen([sys.executable, "-c", _LISTEN_SNIPPET, str(port)],
                             start_new_session=True)
    try:
        _wait_connectable(port)
        info = engine.EngineInfo(host="127.0.0.1", port=port, pid=child.pid, token="",
                                 started_at="", version="", home="")
        with pytest.raises(pytest.fail.Exception):      # 我们的 pid 还在监听 → 必须判失败
            _assert_port_released(info, timeout=0.2)
    finally:
        child.kill()
        child.wait(timeout=5)


# ── Windows 上没有 signal.SIGKILL（v0.31.0 真机实测：engine stop 直接崩） ─────

def test_engine_module_never_touches_signal_attributes_directly() -> None:
    """**源码守卫**：`engine.py` 不许直接引用 `signal.SIGKILL` / `signal.SIGTERM`。

    真机现场（Windows 11，冻结产物 v0.31.0）：`DeployFix.exe engine stop` 抛
    `AttributeError: module 'signal' has no attribute 'SIGKILL'` —— **Windows 上没有 SIGKILL**
    （POSIX 专属）。后果不只是报错：引擎没停、`engine.json` 还留着，下一次 `start` 会以为
    引擎在跑。取值一律走 `_graceful_signal()` / `_force_signal()`（内部 `getattr(..., 0)`），
    由 `_signal_pid` 在 Windows 上转成 `taskkill`。

    用 `ast` 而不是正则：注释与 docstring 里**应该**提到这个名字（解释为什么不能用）。
    """
    import ast

    source = (Path(__file__).resolve().parents[1] / "python-reference" / "src" / "deployfix" / "engine.py")
    tree = ast.parse(source.read_text(encoding="utf-8"))
    offenders = [f"engine.py:{node.lineno}"
                 for node in ast.walk(tree)
                 if isinstance(node, ast.Attribute) and isinstance(node.value, ast.Name)
                 and node.value.id == "signal" and node.attr in ("SIGKILL", "SIGTERM")]
    assert not offenders, ("这些地方在 Windows 上会 AttributeError（改用 _graceful_signal/"
                           f"_force_signal）：{offenders}")


def test_signal_helpers_survive_platform_without_sigkill(monkeypatch: pytest.MonkeyPatch) -> None:
    """模拟"平台没有 SIGKILL/SIGTERM"（Windows 的真实情况）：包装函数不能崩。"""
    import signal as signal_mod

    monkeypatch.delattr(signal_mod, "SIGKILL", raising=False)
    monkeypatch.delattr(signal_mod, "SIGTERM", raising=False)
    assert engine._force_signal() == 0
    assert engine._graceful_signal() == 0


def test_stop_uses_force_helper_on_windows(monkeypatch: pytest.MonkeyPatch, home: Path) -> None:
    """Windows 上 `stop()` 走 taskkill 分支，且用 `_force_signal()` 的取值（不再碰 SIGKILL）。"""
    info = engine.EngineInfo(host="127.0.0.1", port=8988, pid=4242,
                             token="t", started_at="", version="", home=str(home))
    calls: list[tuple[int, int]] = []
    monkeypatch.setattr(engine, "read_info", lambda *_a, **_k: info)
    monkeypatch.setattr(engine, "_pid_alive", lambda _pid: True)
    monkeypatch.setattr(engine, "_cmdline", lambda _pid: "deployfix engine serve")
    monkeypatch.setattr(engine, "_signal_pid", lambda pid, sig: calls.append((pid, sig)))
    monkeypatch.setattr(engine, "_wait_pid_gone", lambda _pid, _t: True)

    assert engine.stop() is True
    assert calls == [(4242, engine._graceful_signal())], "第一次是优雅停"


def test_stop_falls_back_to_force_signal(monkeypatch: pytest.MonkeyPatch, home: Path) -> None:
    """优雅停没生效 → 用 `_force_signal()`；**Windows 上这个取值必须是 int**（不是 SIGKILL 属性）。"""
    info = engine.EngineInfo(host="127.0.0.1", port=8988, pid=4242,
                             token="t", started_at="", version="", home=str(home))
    calls: list[tuple[int, int]] = []
    waits = iter([False, True])                            # 第一次等不到消失，第二次等到
    monkeypatch.setattr(engine, "read_info", lambda *_a, **_k: info)
    monkeypatch.setattr(engine, "_pid_alive", lambda _pid: True)
    monkeypatch.setattr(engine, "_cmdline", lambda _pid: "deployfix engine serve")
    monkeypatch.setattr(engine, "_signal_pid", lambda pid, sig: calls.append((pid, sig)))
    monkeypatch.setattr(engine, "_wait_pid_gone", lambda _pid, _t: next(waits))

    assert engine.stop() is True
    assert [sig for _pid, sig in calls] == [engine._graceful_signal(), engine._force_signal()]
    assert isinstance(engine._force_signal(), int), "必须是 int（Windows 上 taskkill 分支要用）"
