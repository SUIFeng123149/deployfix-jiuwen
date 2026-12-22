r"""`verify/engine.py`（825 行）金标的参考侧生成器。

用法（ext4 沙盒里跑，输出写回 D:）：

    python3 testdata/golden/verify/regen.py --out-dir /mnt/d/.new_project/deployfix/testdata/golden/verify

Go 侧对位的包是 `internal/verify`。

**这一层冻的是什么** —— 它是"**部署到底算不算成功**"的判据来源（`prompt.md` §3.6：
**8 种验证策略的成功判据写死**）：

| 策略 | 成功判据（逐字照抄参考实现，一条都不许放宽） |
|---|---|
| `verify_compose` | `up -d` 退出码 0；稳定性窗口内**全部 Up/healthy**（`(unhealthy)`/`(health: starting)`/`(paused)` 判不健康、`ps` 输出为空判不健康）+ **重启计数不增长**；`origin=ports` 的每个 `target.port` 必须 OPEN，有 `http_path` 还要打一次 HTTP |
| `verify_dockerfile` | `docker build` 退出码 0；容器 10s 后仍 `Up`；镜像声明 EXPOSE 时映射空闲端口 → 端口必须 OPEN → HTTP 必须**不是** "失败…" 也不是 `HTTP 5xx`（401/404/3xx 算活） |
| `verify_script` | 有端口目标 → 每个端口 OPEN；**一个目标都没有 → 直接失败**（不许空转成功） |
| `verify_local` | **有端口目标 → 端口是权威**（pid 只作提示）；只有 pid 时 → 至少一个存活；**既无端口也无 pid → 直接失败**（"什么都没启动"不算成功） |
| `verify_services`（Windows SCM）/ `verify_systemd` | 单元 `active`（Windows `RUNNING`）+ 端口 OPEN；宿主没跑 systemd → 降级为纯端口探测（**环境限制不算部署失败**） |
| `verify_k8s` | 匹配到的 Pod **全部 Ready**；无 kubectl / 集群不可达 → 降级提示（不算失败）；集群可达但 Pod 未就绪 → 失败 |
| `verify_helm` | 每个 release `status == deployed`；且（release 判定通过时）各 release 命名空间的 Pod 无"未就绪且非 Succeeded" |

**注入面**（每一条都是"读机器 / 起子进程 / 出网 / 读时钟"）：

| 参考实现里的名字 | 换成 |
|---|---|
| `engine.subprocess.run` | 假 run（argv + cwd + 整数秒超时**逐字进 `calls`**；可声明超时/ENOENT） |
| `engine.socket.create_connection` | 假连接（host + port + 超时逐字进 `calls`；可声明拒绝/超时） |
| `engine.socket.socket`（`_free_host_port`） | 假 socket（bind 地址进 `calls`，端口由用例给定） |
| `urllib.request.build_opener(...).open` | 假 opener（完整 URL + 超时逐字进 `calls`） |
| `engine.shutil.which` | 假 which |
| `engine.time.monotonic` / `engine.time.sleep` | **假时钟**（每次读数与每次 sleep 都进 `calls`；**轮询/重试次数由此进契约**） |
| `engine.Path`（只用于 `_systemd_running` 的 `/run/systemd/system`） | 假 Path（`is_dir` 进 `calls`） |
| `deployfix.winhost.{native_windows,pid_alive,service_state}` | 假件 |
| `deployfix.winservice.{is_elevated,plan_install}` | 假件（**纯函数，不写盘**） |
| `os.kill`（`_pid_alive` 的 POSIX 分支） | 假 kill（只接管的 pid 生效，其余**转发真实现** —— 免得踩到 pytest 自己） |
| `engine.resolve_compose` | 假 compose 命令（`with_file` 是纯函数，**用真实现**） |

**一次真子进程、一次真连接、一次真端口探测、一次真写盘都没有。**

**生产闸门不进本域契约**：Go 侧生产原语（子进程 / TCP 连接 / HTTP / 取空闲端口）各自挂闸门
（默认关着），金标重放走的永远是**注入的假件**；"闸门关着时一次都不碰机器"由
`internal/verify` 的哨兵单测与真机验收单独钉。
"""
from __future__ import annotations

import argparse
import contextlib
import io
import json
import os as _os_mod
import pathlib
import subprocess as _subprocess_mod
import sys
import types
import urllib.error
import urllib.request

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]
sys.path.insert(0, str(ROOT.parent / "python-reference"))   # `_ref`（参考实现已归档）
from _ref import ensure_on_path  # noqa: E402  （找不到会响亮回错，绝不静默）

ensure_on_path()

from deployfix import winhost as WH  # noqa: E402
from deployfix import winservice as WS  # noqa: E402
from deployfix.models import HealthTarget  # noqa: E402
from deployfix.verify import engine as VE  # noqa: E402

CALLS: list = []
WHICH: dict = {}
RUNS: dict = {}
RUN_RAISE: dict = {}
OPEN_PORTS: set = set()
CONNECT_RAISE: dict = {}
CONNECT_AFTER: dict = {}
CONNECT_SEEN: dict = {}
HTTP_SPEC: dict = {}
HTTP_RAISE: dict = {}
HTTP_CURRENT = {"url": ""}
COMPOSE_BASE: list = []
FREE_PORT = 49152
NATIVE_WINDOWS = False
PIDS: dict = {}
SERVICE_STATE: dict = {}
ELEVATED = None
DIRS: set = set()
CLOCK = {"now": 0.0}


def jsonable(value):
    if isinstance(value, pathlib.PurePath):
        return str(value)
    if isinstance(value, tuple):
        return [jsonable(item) for item in value]
    if isinstance(value, bytes):
        return value.decode("utf-8", "replace")
    if isinstance(value, (set, frozenset)):
        return sorted([jsonable(item) for item in value], key=lambda item: str(item))
    if isinstance(value, dict):
        return {str(key): jsonable(item) for key, item in value.items()}
    if isinstance(value, list):
        return [jsonable(item) for item in value]
    return value


def parts(value) -> str:
    """用例里的长文本用 `[[字符, 次数], ...]` 表达。"""
    if isinstance(value, list):
        return "".join(str(item[0]) * int(item[1]) for item in value)
    return str(value)


# ── 掩码 ────────────────────────────────────────────────────────────────────
def _mask(text, home: str) -> str:
    """home / 用户名 / 主机名 / **机器相关**临时目录按词表掩码。

    **不掩 `/tmp` / `/var/tmp`**：参考实现里那些是源码字面量（不是这台机器的临时目录）。
    """
    out = str(text)
    pairs = [(home, "<HOME>"), (str(pathlib.Path.home()), "<HOME>")]
    with contextlib.suppress(Exception):
        import getpass

        pairs.append((str(getpass.getuser()), "<USER>"))
    with contextlib.suppress(Exception):
        import socket

        pairs.append((str(socket.gethostname()), "<HOST>"))
    with contextlib.suppress(Exception):
        import platform as _pl

        pairs.append((str(_pl.node()), "<HOST>"))
    with contextlib.suppress(Exception):
        import tempfile

        temp = str(tempfile.gettempdir())
        if temp not in ("/tmp", "/var/tmp"):
            pairs.append((temp, "<TMP>"))
    pairs.sort(key=lambda item: -len(item[0]))
    for needle, replacement in pairs:
        if needle:
            out = out.replace(needle, replacement)
    return out


def _mask_obj(value, home: str):
    if isinstance(value, dict):
        return {str(_mask(k, home)): _mask_obj(v, home) for k, v in value.items()}
    if isinstance(value, list):
        return [_mask_obj(item, home) for item in value]
    if isinstance(value, str):
        return _mask(value, home)
    return value


def live_expand(value, home: str):
    if isinstance(value, str):
        return value.replace("<LIVE_HOME>", home)
    if isinstance(value, dict):
        return {live_expand(k, home): live_expand(v, home) for k, v in value.items()}
    if isinstance(value, list):
        return [live_expand(item, home) for item in value]
    return value


def _live_sensitive() -> list:
    out = [str(pathlib.Path.home())]
    with contextlib.suppress(Exception):
        import getpass

        out.append(str(getpass.getuser()))
    with contextlib.suppress(Exception):
        import socket

        out.append(str(socket.gethostname()))
    with contextlib.suppress(Exception):
        import platform as _pl

        out.append(str(_pl.node()))
    return [item for item in out if item and len(item) >= 3]


# ── 假子进程 ────────────────────────────────────────────────────────────────
class _Completed:
    def __init__(self, rc, out, err):
        self.returncode = rc
        self.stdout = out
        self.stderr = err


def _key(argv) -> str:
    return " ".join(str(item) for item in argv)


def fake_run(args, **kwargs):
    argv = [str(item) for item in args]
    CALLS.append({"run": argv, "cwd": None if kwargs.get("cwd") is None else str(kwargs.get("cwd")),
                  "timeout": kwargs.get("timeout"), "check": bool(kwargs.get("check")),
                  "errors": kwargs.get("errors")})
    kind = RUN_RAISE.get(_key(argv))
    if kind == "timeout":
        raise _subprocess_mod.TimeoutExpired(cmd=argv, timeout=kwargs.get("timeout"))
    if kind == "oserror":
        raise OSError(2, "No such file or directory")
    spec = RUNS.get(_key(argv)) or {"rc": 0, "stdout": "", "stderr": ""}
    return _Completed(int(spec.get("rc") or 0), str(spec.get("stdout") or ""),
                      str(spec.get("stderr") or ""))


# ── 假 socket ───────────────────────────────────────────────────────────────
class _FakeConn:
    def __enter__(self):
        return self

    def __exit__(self, *exc):
        return False


class FakeSocket:
    def bind(self, address):
        CALLS.append({"bind": [str(address[0]), int(address[1])]})

    def getsockname(self):
        CALLS.append({"getsockname": True})
        return ("127.0.0.1", int(FREE_PORT))

    def close(self):
        CALLS.append({"sock_close": True})


class _Refused(OSError):
    pass


class _ConnTimeout(OSError):
    pass


def fake_create_connection(address, timeout=None):
    host, port = str(address[0]), int(address[1])
    CALLS.append({"connect": [host, port, None if timeout is None else float(timeout)]})
    key = f"{host}:{port}"
    kind = CONNECT_RAISE.get(key)
    if kind == "refused":
        raise _Refused(111, "Connection refused")
    if kind == "timeout":
        raise _ConnTimeout("timed out")
    if key in CONNECT_AFTER:
        # "第 N 次才连上"（轮询类用例：`wait_port_ready` 的**次数**是契约）。
        CONNECT_SEEN[key] = CONNECT_SEEN.get(key, 0) + 1
        if CONNECT_SEEN[key] < int(CONNECT_AFTER[key]):
            raise _Refused(111, "Connection refused")
        return _FakeConn()
    if key in OPEN_PORTS:
        return _FakeConn()
    raise _Refused(111, "Connection refused")


# ── 假 HTTP ─────────────────────────────────────────────────────────────────
class FakeHeaders:
    def __init__(self, items) -> None:
        self._items = [(str(k), str(v)) for k, v in items]

    def items(self):
        return list(self._items)


class FakeResponse:
    def __init__(self, status) -> None:
        self.status = status

    def __enter__(self):
        return self

    def __exit__(self, *exc):
        return False


class BadStatusLine(Exception):
    pass


class RemoteDisconnected(Exception):
    pass


class IncompleteRead(Exception):
    pass


class ConnectionResetError(Exception):
    pass


class ConnectionClosedError(Exception):
    pass


class ConnectionRefusedError(Exception):
    pass


class ProxyError(Exception):
    pass


_HTTP_EXC = {"badstatus": BadStatusLine, "remote_disconnected": RemoteDisconnected,
             "incomplete_read": IncompleteRead, "reset": ConnectionResetError,
             "closed": ConnectionClosedError, "refused": ConnectionRefusedError,
             "proxy": ProxyError}


class FakeOpener:
    def open(self, url, timeout=None):
        target = str(url)
        CALLS.append({"http_open": [target, None if timeout is None else float(timeout)]})
        kind = HTTP_RAISE.get(target)
        if kind:
            raise _HTTP_EXC[kind]("金标里冻结的异常分支")
        spec = HTTP_SPEC.get(target) or {"status": 200}
        status = int(spec.get("status") or 200)
        if status >= 300:
            # **照 CPython 默认 opener 的语义**：`HTTPRedirectHandler.http_error_302` 在响应里
            # 没有 `location` 时 `return None` → 落到 `HTTPDefaultErrorHandler.http_error_default`
            # → **抛 `HTTPError`**（读的是本机 `/usr/lib/python3.10/urllib/request.py:691,642`）。
            # 所以参考实现的 `_http_status` 对 3xx/4xx/5xx **永远**回 `失败: http:HTTPError`，
            # 而不是 `HTTP 500` —— 注释里那句"401/404/3xx 算活"**不是**代码的行为
            # （§10.4 新增条：注释不是契约）。
            raise urllib.error.HTTPError(target, status, "error", FakeHeaders([]), io.BytesIO(b""))
        return FakeResponse(status)


class FakeProxyHandler:
    def __init__(self, proxies=None) -> None:
        self.proxies = proxies


def fake_build_opener(*handlers):
    names = [type(item).__name__ for item in handlers]
    CALLS.append({"http_opener": {"ignore_proxy": "FakeProxyHandler" in names,
                                  "handler_count": len(names)}})
    return FakeOpener()


# ── 假 which / winhost / winservice / 时钟 / Path ────────────────────────────
def fake_which(name):
    CALLS.append({"which": str(name)})
    return WHICH.get(str(name)) or None


def fake_native_windows():
    CALLS.append({"native_windows": NATIVE_WINDOWS})
    return NATIVE_WINDOWS


def fake_pid_alive(pid):
    CALLS.append({"pid_alive": int(pid)})
    return bool(PIDS.get(str(int(pid))))


def fake_service_state(name):
    CALLS.append({"service_state": str(name)})
    return dict(SERVICE_STATE.get(str(name)) or {"exists": False, "state": "unknown"})


def fake_is_elevated():
    CALLS.append({"is_elevated": True})
    return ELEVATED


class FakeInstallPlan:
    def __init__(self, name, command, mechanism, files, steps, elevated_steps) -> None:
        self.name = name
        self.command = command
        self.mechanism = mechanism
        self.files = files
        self.steps = steps
        self.elevated_steps = elevated_steps


def fake_plan_install(name, command, **kwargs):
    """纯函数替身（**绝不写盘**）：只回 `_verify_windows_services` 读的那几个字段。

    两个机制由用例显式给定（`plan_install` 自己那套分支选择不在本域契约里 ——
    它属于 `winservice.py`，本层只消费它的**结果**）。
    """
    elevated = kwargs.get("elevated")
    prefer = kwargs.get("prefer") or ""
    CALLS.append({"plan_install": {"name": str(name), "command": str(command),
                                   "platform": kwargs.get("platform_name"),
                                   "elevated": elevated, "prefer": prefer}})
    mechanism = prefer or ("scm" if elevated else "startup-folder")
    files: dict = {}
    steps: list = []
    elevated_steps: list = []
    if mechanism == "scm":
        elevated_steps = [["sc", "create", str(name), "binPath=", str(command), "start=", "auto"]]
    else:
        files = {f"/startup/deployfix-{name}.cmd": f"@echo off\r\n{command}\r\n"}
    return FakeInstallPlan(str(name), str(command), mechanism, files, steps, elevated_steps)


def fake_monotonic():
    CALLS.append({"monotonic": CLOCK["now"]})
    return CLOCK["now"]


def fake_sleep(seconds):
    CALLS.append({"sleep": float(seconds)})
    CLOCK["now"] += float(seconds)


class FakePath:
    def __init__(self, value) -> None:
        self._value = str(value)

    def is_dir(self):
        CALLS.append({"is_dir": self._value})
        return self._value in DIRS


def fake_resolve_compose(*args, **kwargs):
    CALLS.append({"resolve_compose": True})
    return list(COMPOSE_BASE)


_ORIG_OS_KILL = _os_mod.kill


def fake_os_kill(pid, sig):
    """只接管用例声明的 pid；其余**转发真实现**（pytest 自己也可能用 `os.kill`）。"""
    key = str(int(pid))
    if key in PIDS:
        CALLS.append({"os_kill": [int(pid), int(sig)]})
        if not PIDS[key]:
            raise ProcessLookupError(3, "No such process")
        return None
    return _ORIG_OS_KILL(pid, sig)


# ── 注入 / 还原 ─────────────────────────────────────────────────────────────
def _snapshot() -> dict:
    return {
        "engine_subprocess": VE.subprocess,
        "engine_socket": VE.socket,
        "engine_shutil": VE.shutil,
        "engine_time": VE.time,
        "engine_Path": VE.Path,
        "engine_resolve_compose": VE.resolve_compose,
        "winhost_native_windows": WH.native_windows,
        "winhost_pid_alive": WH.pid_alive,
        "winhost_service_state": WH.service_state,
        "winservice_is_elevated": WS.is_elevated,
        "winservice_plan_install": WS.plan_install,
        "os_kill": _os_mod.kill,
        "build_opener": urllib.request.build_opener,
        "ProxyHandler": urllib.request.ProxyHandler,
    }


ORIGINALS = _snapshot()


@contextlib.contextmanager
def injected(case: dict):
    global WHICH, RUNS, RUN_RAISE, OPEN_PORTS, CONNECT_RAISE, HTTP_SPEC, HTTP_RAISE
    global COMPOSE_BASE, FREE_PORT, NATIVE_WINDOWS, PIDS, SERVICE_STATE, ELEVATED, DIRS, CLOCK
    global CONNECT_AFTER, CONNECT_SEEN
    saved = _snapshot()
    WHICH = {str(k): str(v) for k, v in (case.get("which") or {}).items() if v}
    RUNS = {str(k): dict(v) for k, v in (case.get("run") or {}).items()}
    RUN_RAISE = {str(k): str(v) for k, v in (case.get("run_raise") or {}).items()}
    OPEN_PORTS = {str(item) for item in (case.get("open_ports") or [])}
    CONNECT_RAISE = {str(k): str(v) for k, v in (case.get("connect_raise") or {}).items()}
    CONNECT_AFTER = {str(k): int(v) for k, v in (case.get("connect_after") or {}).items()}
    CONNECT_SEEN = {}
    HTTP_SPEC = {str(k): dict(v) for k, v in (case.get("http") or {}).items()}
    HTTP_RAISE = {str(k): str(v) for k, v in (case.get("http_raise") or {}).items()}
    COMPOSE_BASE = [str(item) for item in (case.get("compose_base") or ["docker", "compose"])]
    FREE_PORT = int(case.get("free_port") or 49152)
    NATIVE_WINDOWS = bool(case.get("native_windows"))
    PIDS = {str(k): bool(v) for k, v in (case.get("pids") or {}).items()}
    SERVICE_STATE = {str(k): dict(v) for k, v in (case.get("service_state") or {}).items()}
    ELEVATED = case.get("elevated")
    DIRS = {str(item) for item in (case.get("dirs") or [])}
    CLOCK = {"now": float(case.get("now") or 0.0)}

    VE.subprocess = types.SimpleNamespace(run=fake_run,
                                          TimeoutExpired=_subprocess_mod.TimeoutExpired)
    VE.socket = types.SimpleNamespace(create_connection=fake_create_connection,
                                      socket=lambda *args, **kwargs: FakeSocket())
    VE.shutil = types.SimpleNamespace(which=fake_which)
    VE.time = types.SimpleNamespace(monotonic=fake_monotonic, sleep=fake_sleep)
    VE.Path = FakePath
    VE.resolve_compose = fake_resolve_compose
    WH.native_windows = fake_native_windows
    WH.pid_alive = fake_pid_alive
    WH.service_state = fake_service_state
    WS.is_elevated = fake_is_elevated
    WS.plan_install = fake_plan_install
    _os_mod.kill = fake_os_kill
    urllib.request.build_opener = fake_build_opener
    urllib.request.ProxyHandler = FakeProxyHandler
    try:
        yield
    finally:
        VE.subprocess = saved["engine_subprocess"]
        VE.socket = saved["engine_socket"]
        VE.shutil = saved["engine_shutil"]
        VE.time = saved["engine_time"]
        VE.Path = saved["engine_Path"]
        VE.resolve_compose = saved["engine_resolve_compose"]
        WH.native_windows = saved["winhost_native_windows"]
        WH.pid_alive = saved["winhost_pid_alive"]
        WH.service_state = saved["winhost_service_state"]
        WS.is_elevated = saved["winservice_is_elevated"]
        WS.plan_install = saved["winservice_plan_install"]
        _os_mod.kill = saved["os_kill"]
        urllib.request.build_opener = saved["build_opener"]
        urllib.request.ProxyHandler = saved["ProxyHandler"]
        WHICH = {}
        RUNS = {}
        RUN_RAISE = {}
        OPEN_PORTS = set()
        CONNECT_RAISE = {}
        CONNECT_AFTER = {}
        CONNECT_SEEN = {}
        HTTP_SPEC = {}
        HTTP_RAISE = {}
        COMPOSE_BASE = []
        PIDS = {}
        SERVICE_STATE = {}
        DIRS = set()
        CLOCK = {"now": 0.0}
        CALLS.clear()


def _assert_restored() -> None:
    """收尾自检：十四个模块级名字必须回到开跑前的身份（同域内的全局也要清空）。

    `subprocess` / `os.kill` / `urllib.request.build_opener` 都是 **pytest 自己也会用**的
    模块级名字（`INTERNALERROR` 的先例见 §10.4 第 115 条），所以这一条是**同一次运行里唯一**
    能把矛头指向泄漏者的警报。
    """
    now = _snapshot()
    leaked = [name for name, value in ORIGINALS.items() if now[name] is not value]
    for name, value in (("WHICH", WHICH), ("RUNS", RUNS), ("RUN_RAISE", RUN_RAISE),
                        ("OPEN_PORTS", OPEN_PORTS), ("CONNECT_RAISE", CONNECT_RAISE),
                        ("HTTP_SPEC", HTTP_SPEC), ("HTTP_RAISE", HTTP_RAISE),
                        ("COMPOSE_BASE", COMPOSE_BASE), ("PIDS", PIDS),
                        ("SERVICE_STATE", SERVICE_STATE), ("DIRS", DIRS)):
        if value:
            leaked.append(name)
    if leaked:
        raise AssertionError("regen 没有还原这些模块级名字：" + "、".join(leaked))


# ── 逐条用例 ────────────────────────────────────────────────────────────────
def _targets(case: dict) -> list:
    rows = case.get("health_targets")
    if rows is None:
        return None
    return [HealthTarget(**dict(row)) for row in rows]


def _ok_lines(result) -> dict:
    ok, lines = result
    return {"ok": bool(ok), "lines": [str(item) for item in lines]}


def _health_targets_arg(case: dict) -> list:
    rows = _targets(case)
    return [] if rows is None else rows


DISPATCH: dict = {}


def _register(name):
    def wrapper(fn):
        DISPATCH[name] = fn
        return fn
    return wrapper


@_register("compose_healthy")
def _c_compose_healthy(case):
    ok, bad = VE._compose_healthy(parts(case.get("text") or ""))
    return {"ok": bool(ok), "bad": list(bad)}


@_register("restart_counts")
def _c_restart_counts(case):
    return VE._parse_restart_counts(parts(case.get("text") or ""))


@_register("wait_window")
def _c_wait_window(case):
    return {"window": VE._wait_window(dict(case.get("cfg") or {}))}


@_register("port_reachable")
def _c_port_reachable(case):
    timeout = case.get("timeout")
    return {"ok": bool(VE._port_reachable(int(case.get("port") or 0),
                                          str(case.get("host") or "127.0.0.1"),
                                          float(timeout if timeout is not None else 3.0)))}


@_register("http_status")
def _c_http_status(case):
    timeout = case.get("timeout")
    return {"status": VE._http_status(int(case.get("port") or 0), str(case.get("path") or "/"),
                                      float(timeout if timeout is not None else 5.0))}


@_register("free_host_port")
def _c_free_host_port(case):
    return {"port": int(VE._free_host_port())}


@_register("image_exposed")
def _c_image_exposed(case):
    return {"ports": list(VE._image_exposed_tcp_ports(str(case.get("image") or "")))}


@_register("systemd_running")
def _c_systemd_running(case):
    return {"running": bool(VE._systemd_running())}


@_register("windows_service_state")
def _c_windows_service_state(case):
    state, exists, note = VE._windows_service_state(str(case.get("unit") or ""))
    return {"state": state, "exists": bool(exists), "note": note}


@_register("pid_alive")
def _c_pid_alive(case):
    return {"alive": bool(VE._pid_alive(int(case.get("pid") or 0)))}


@_register("pod_states")
def _c_pod_states(case):
    return {"pods": jsonable(VE._parse_pod_states(parts(case.get("text") or "")))}


@_register("match_pods")
def _c_match_pods(case):
    pods = [dict(row) for row in (case.get("pods") or [])]
    return {"pods": jsonable(VE._match_pods(pods, str(case.get("app") or "")))}


@_register("events_semantic")
def _c_events_semantic(case):
    return {"lines": list(VE.events_semantic(parts(case.get("text") or "")))}


@_register("verify_compose")
def _c_verify_compose(case):
    return _ok_lines(VE.verify_compose(pathlib.Path(str(case.get("root") or "/proj")),
                                       _health_targets_arg(case), dict(case.get("cfg") or {}),
                                       pathlib.Path(str(case["compose_file"]))
                                       if case.get("compose_file") else None,
                                       bool(case.get("ensure", True))))


@_register("verify_dockerfile")
def _c_verify_dockerfile(case):
    return _ok_lines(VE.verify_dockerfile(pathlib.Path(str(case.get("root") or "/proj")),
                                          pathlib.Path(str(case["dockerfile"]))
                                          if case.get("dockerfile") else None,
                                          bool(case.get("ensure", True))))


@_register("verify_script")
def _c_verify_script(case):
    return _ok_lines(VE.verify_script(_targets(case)))


@_register("verify_local")
def _c_verify_local(case):
    return _ok_lines(VE.verify_local(_targets(case), str(case.get("hint") or ""),
                                     [int(item) for item in (case.get("bg_pids") or [])]))


@_register("verify_services")
def _c_verify_services(case):
    return _ok_lines(VE.verify_services(_health_targets_arg(case)))


@_register("verify_systemd")
def _c_verify_systemd(case):
    return _ok_lines(VE.verify_systemd(_health_targets_arg(case)))


@_register("verify_k8s")
def _c_verify_k8s(case):
    return _ok_lines(VE.verify_k8s(_health_targets_arg(case)))


@_register("verify_helm")
def _c_verify_helm(case):
    return _ok_lines(VE.verify_helm(_health_targets_arg(case)))


@_register("k8s_events")
def _c_k8s_events(case):
    return _ok_lines(VE.k8s_events(str(case.get("namespace") or "default")))


@_register("wait_k8s_pods")
def _c_wait_k8s_pods(case):
    return _ok_lines(VE.wait_k8s_pods(str(case.get("app") or ""), case.get("namespace"),
                                      float(case.get("timeout_s") or 180.0),
                                      float(case.get("poll_s") or 5.0)))


@_register("wait_port_ready")
def _c_wait_port_ready(case):
    return _ok_lines(VE.wait_port_ready(int(case.get("port") or 0),
                                        str(case.get("host") or "127.0.0.1"),
                                        float(case.get("timeout_s") or 60.0),
                                        float(case.get("poll_s") or 3.0)))


@_register("constants")
def _c_constants(case):
    return {
        "http_retry_https": [str(item) for item in VE._HTTP_RETRY_HTTPS],
        "event_actions": {str(k): str(v) for k, v in VE._EVENT_ACTIONS.items()},
        "kubectl_connect_errors": [str(item) for item in VE._KUBECTL_CONNECT_ERRORS],
        "helm_connect_errors": [str(item) for item in VE._HELM_CONNECT_ERRORS],
    }


def run_case(case: dict, home: str) -> dict:
    case = live_expand(case, home or "/home/tester")
    CALLS.clear()
    with injected(case):
        fn = case["fn"]
        if fn not in DISPATCH:
            raise AssertionError(f"未知 fn：{fn}")
        result = DISPATCH[fn](case)
        calls = jsonable([dict(item) for item in CALLS])
    CALLS.clear()
    return {"result": _mask_obj(jsonable(result), home), "calls": _mask_obj(calls, home)}


def build(cases: dict) -> dict:
    home = str(cases.get("home") or "/home/tester")
    forbidden = [item for item in _live_sensitive() if item != home]
    out = {}
    leaked = []
    for case in cases.get("cases", []):
        row = run_case(case, home)
        out[case["id"]] = row
        blob = json.dumps(row, ensure_ascii=False)
        leaked.extend(f"{case['id']}:<敏感值 {len(needle)} 字符>"
                      for needle in forbidden if needle in blob)
    _assert_restored()
    if leaked:
        raise AssertionError("敏感值泄漏进金标：" + "、".join(leaked))
    return {
        "note": "由 regen.py 跑参考实现（`verify/engine.py`，825 行）生成；假 subprocess.run"
                "（argv+cwd+整数秒超时逐字进 calls）/ 假 socket（TCP 连接与取空闲端口）/ "
                "假 urllib opener（完整 URL + 超时）/ 假 which / **假时钟**（每次读数与 sleep"
                " 都进 calls → 轮询/重试次数进契约）/ 假 winhost 与 winservice / 假 Path。"
                "**一次真子进程、一次真连接、一次真探端口、一次真写盘都没有**。"
                "敏感值已掩码，**不要手改**",
        "cases": out,
    }


def render(expected: dict) -> str:
    return json.dumps(expected, ensure_ascii=False, indent=2, sort_keys=True) + "\n"


def artifacts(cases: dict, *, out_dir: pathlib.Path | None = None) -> dict:
    target = pathlib.Path(out_dir) if out_dir else HERE
    return {target / "expected.json": render(build(cases))}


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--out-dir", default=str(HERE))
    ap.add_argument("--check", action="store_true")
    opts = ap.parse_args()

    cases = json.loads((HERE / "cases.json").read_text(encoding="utf-8"))
    files = artifacts(cases, out_dir=pathlib.Path(opts.out_dir))
    if opts.check:
        bad = [str(p) for p, want in files.items()
               if not p.exists() or p.read_text(encoding="utf-8") != want]
        if bad:
            print(f"与参考实现不一致：{bad}（跑 regen.py 重新生成）", file=sys.stderr)
            return 1
        print(f"金标与参考实现一致（{len(files)} 个文件）")
        return 0
    for path, content in files.items():
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(content, encoding="utf-8")
    expected = json.loads(files[pathlib.Path(opts.out_dir) / "expected.json"])
    print(f"已写 expected.json：cases {len(expected['cases'])} 条")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
