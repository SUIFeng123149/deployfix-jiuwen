r"""`clientshell` 金标的参考侧生成器（P4 第四块）。

用法（**在 ext4 沙盒里跑**，输出写回 D: 权威副本）：

    # 一致性检查（内循环最常用 —— 走 inner.sh；别手敲 uv run：那会去校验/同步依赖）
    bash /mnt/d/.new_project/_scratch/inner.sh regen clientshell

    # 重新生成（改完 cases.json 或参考实现之后）
    bash /mnt/d/.new_project/_scratch/inner.sh regen clientshell \
        --out-dir /mnt/d/.new_project/deployfix/testdata/golden/clientshell

Go 侧对位的包是 `internal/clientshell`（`client.py`）与 `internal/packaging`
（`client_packaging.py` 那一面）：守卫在各自的 `*assembly_test.go`，重放在
`internal/clientshell/golden_test.go`（一个文件里重放**两个模块** —— 它们共用同一份假件）。

**这一层冻的是什么**（判据 | 参考实现 | 冻住的是）：

| 判据 | 参考实现 | 冻住的是 |
|---|---|---|
| **降级链三档** | `client.ClientShell.open_ui` / `run` | 原生窗（pywebview）→ 系统浏览器 → **只打印 URL**：三档各自的**判据与产物**（`session.window` 的取值、`say` 的措辞、哪一档之后不再尝试下一档） |
| **引擎 URL 发现** | `client.ui_url` / `engine_health_ok` / `ClientShell.start_engine` / `_run_windowed._swap` | token 查询参数的拼法、health 探活（200 + JSON）、**切进界面时用的那个 URL** |
| **启动器流程** | `ClientShell.run` / `_run_windowed` / `_open_window` / `_force_foreground` / `_ensure_window_shown` | 窗口优先流程的四条出口（缺 webview / 建窗失败 / 就绪 / 超时）、`splash` 轮询与 `min_show_s`、前台化的**调用次序**（含 Windows 那一段） |
| **客户端产物** | `client_packaging.tree_assets/render_spec/find_pyinstaller/default_icon/build_client/_find_exe/_tree_stats/smoke_test/zip_client` | `client.spec` 全文、`client-bundle.json` 的**键序与字节**、资产遍历口径、PyInstaller argv、冒烟两条命令与 env、zip 落点 |
| **产物命名矩阵** | `artifacts.artifact_name/artifact_path/build_dir/normalize_platform/platform_candidates` + `client_packaging.platform_key` | `deployfix-client-<平台>-<架构>-<版本>.zip` 一族、`dist/artifacts/` vs `dist/build/`、**老键别名读取侧仍认**（`darwin-*` / `*-aarch64`） |
| **平台分支** | `client._force_foreground`（`os.name`）、`client_packaging.default_icon`（`os.name`）、`platform_key` | 哪些行为只在 Windows 上发生 |

**注入面**（每一条都是"读机器 / 写机器 / 起子进程 / 出网 / 读时钟"）：

| 参考实现里的名字 | 换成 |
|---|---|
| `client.webbrowser` | 假 `open(url)`（返回 `browser_ok` 或按 `browser_raise` 抛） |
| `client.threading` | 假 `Thread(name=…, kwargs=…)`：`.start()` **同步**跑 target 并记 `thread`（否则线程时序不可复现） |
| `client.winhost` | 假 `ensure_hidden_console()` / `show_hidden_gui_window(title=…)` / `native_windows()`（**取值原语不进 calls**） |
| `client.os` | 假 `os.name`（其余转发真 `os`） |
| `client._load_config` | 假件（返回用例给的配置 / 按 `load_config_raises` 抛 `ConfigError`） |
| `client.engine_health_ok` | 假件（记 `urlopen(url, timeout)`；结果由 `health` 决定）—— `open_ui` 的 `ready` 闭包与 `_open_window` 都走它 |
| `sys.modules["webview"]` | 假模块（`create_window` / `start`；**不真建窗**） |
| `sys.modules["time"]` | 假时钟（`sleep(s)` **进 calls**、`monotonic()` 是取值原语**不进 calls**） |
| `sys.modules["ctypes"]` | 假 `WinDLL` → 假 `user32`（`ShowWindow` / `SetForegroundWindow` 进 calls） |
| `sys.modules["urllib.request"]` / `urllib.error` | 假 `urlopen`（URL + timeout 进 calls；**一次真连接都没有**） |
| `client_packaging.Path` | 假 `Path`（读**写**两面：`is_file`/`is_dir`/`exists`/`stat`/`read_text`/`write_text`/`mkdir`/`rglob`/`glob`/`resolve`/`cwd`） |
| `client_packaging.shutil` | 假 `which`（其余转发真 `shutil`） |
| `client_packaging.subprocess` | 假 `run`（argv + timeout + env 逐字进 `calls`；`TimeoutExpired` 照真类留着） |
| `client_packaging.os` | 假 `os.name` / `environ` / `access`（其余转发真 `os`） |
| `client_packaging.sys` | 假 `sys.executable`（其余转发真 `sys`） |
| `client_packaging.time` | 假时钟（`gmtime` / `strftime` → 固定 stamp） |
| `client_packaging.__file__` | **固定路径**（否则它会顺着真仓库走 ⇒ 金标跟着机器变） |
| `deployfix.__version__` | 固定版本号（用例给） |
| `artifacts._platform` | 假 `system()` / `machine()`（`platform_key` 的平台分支） |
| `deployfix.packaging.zip_bundle` | 假件（记 `zip_bundle(src, dst)`，**不真打包**） |

**一次真子进程、一次真连接、一次真写盘、一次真打包、一次真建窗都没有。**
生产闸门（默认关着的那几道）**不进本域契约**：重放走的永远是**注入的假件**；
"闸门关着时一次都不碰机器 + 措辞是'这一步没做'而不是'试过了但失败'"
由 `internal/clientshell` / `internal/packaging` 的哨兵单测（`*assembly_test.go`）与真机验收
`acceptance/44` 单独钉。

**三条记账口径（写在这里，Go 侧假件逐条对齐）**：

1. **取值原语不进 `calls`**：`native_windows` / `os.name` / `os.environ` / `sys.executable` /
   `Path.cwd()` / `time.monotonic()` / `__file__` / `__version__` / `_platform` 是**输入**
   （由 `cases.json` 喂），契约由**结果**证明；进 `calls` 的只有"动作"。
2. **线程是同步跑的**：假 `Thread.start()` 先记 `thread`、再**当场**跑 target —— 真线程的
   交错顺序不可复现，而"哪几个动作被放进后台"这一条仍然被 `thread` 记账冻住。
3. **`Path` 的纯词法方法不进 `calls`**（`parts` / `suffix` / `name` / `parent` / `relative_to` /
   `as_posix` / `expanduser` / `__truediv__`）：它们是构造，不是 I/O。进 `calls` 的是
   `is_file` / `is_dir` / `exists` / `stat` / `read_text` / `write_text` / `mkdir` / `rglob` /
   `glob` / `resolve`。

**异常分支只冻类名**（掩码成 `<EXC>`，不带正文）：Go 的 `error` 文本本来就不该逐字对齐
Python 的异常形状；金标冻的是"这一条会**响亮报错**，而不是静默返回一个成功值"。

**敏感值一律掩码**：`_mask()` + `build()` 里的泄漏自查（掩码必须被真值喂过，
否则"掩码坏了"与"没有敏感值"长得一模一样）—— 本域有一条用例把 `<REAL_HOME>` 真喂进
`__file__` 与假文件系统。
"""
from __future__ import annotations

import argparse
import contextlib
import json
import os as real_os
import pathlib
import shutil as real_shutil
import subprocess as real_subprocess
import sys
import time as real_time
import urllib
import urllib.error as real_urllib_error
import urllib.request as real_urllib_request

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]  # testdata/golden/<域>/regen.py → deployfix/
sys.path.insert(0, str(ROOT.parent / "python-reference"))   # `_ref`（参考实现已归档）
from _ref import ensure_on_path  # noqa: E402  （找不到会响亮回错，绝不静默）

ensure_on_path()

# ── 参考实现（**逐文件 import**，不许 `import deployfix`）──────────────────────
from deployfix import artifacts as A  # noqa: E402
from deployfix import client as CL  # noqa: E402
from deployfix import client_packaging as CP  # noqa: E402
from deployfix import config as CFG  # noqa: E402
from deployfix import packaging as PK  # noqa: E402

# ── 资源表（这一域没有真资源文件要拷）────────────────────────────────────────
RESOURCES: tuple = ()

_Missing = object()

# ── 记账（`calls`）────────────────────────────────────────────────────────────
CALLS: list = []
PYHOME = str(pathlib.Path.home())

# 虚拟机器状态（每一条用例重装一次）
FS_FILES: dict = {}
FS_DIRS: set = set()
FS_GLOB: dict = {}
FS_STAT_FAIL: set = set()
RUNS: dict = {}
RUN_RAISE: set = set()
WHICH: dict = {}
ACCESS: set = set()
ENVIRON: dict = {}
CLOCK = {"now": 0.0, "stamp": "2026-09-20T12:00:00Z"}
MACHINE = {
    "osname": "posix", "native_windows": False, "cwd": "/proj", "home": PYHOME,
    "executable": "/usr/bin/python3", "system": "Linux", "machine_name": "x86_64",
    "hwnd": 0, "version": "9.9.9",
    "module_file": "/repo/src/deployfix/client_packaging.py",
}
HEALTH = {"status": 200, "body": "{}", "raise": False, "seq": []}
HEALTH_SEEN = [0]
WEBVIEW = {"present": True, "create_raises": False}
TRAY = {"mode": "ok"}
UPDATE = {"mode": "none"}


def rec(op: str, *payload) -> None:
    """`calls` 记账宏：一条调用 = `{op: 参数}`（一个参数）或 `{op: [参数, …]}`（多个）。"""
    if len(payload) == 0:
        CALLS.append({op: True})
    elif len(payload) == 1:
        CALLS.append({op: jsonable(payload[0])})
    else:
        CALLS.append({op: [jsonable(item) for item in payload]})


# ── 通用小工具（照抄已有域，别改口径）────────────────────────────────────────
def jsonable(value):
    if isinstance(value, FakePath):
        return str(value)
    if isinstance(value, pathlib.PurePath):
        return str(value)
    if isinstance(value, tuple):
        return [jsonable(item) for item in value]
    if isinstance(value, (set, frozenset)):
        return sorted([jsonable(item) for item in value], key=lambda item: str(item))
    if isinstance(value, bytes):
        return value.decode("utf-8", "replace")
    if isinstance(value, dict):
        return {str(key): jsonable(item) for key, item in value.items()}
    if isinstance(value, list):
        return [jsonable(item) for item in value]
    return value


def _mask(text, home: str) -> str:
    out = str(text)
    pairs = [(home, "<HOME>"), (PYHOME, "<HOME>")]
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
        return {str(_mask(key, home)): _mask_obj(item, home) for key, item in value.items()}
    if isinstance(value, list):
        return [_mask_obj(item, home) for item in value]
    if isinstance(value, str):
        return _mask(value, home)
    return value


def live_expand(value, home: str):
    """`<LIVE_HOME>` → 固定 home；`<REAL_HOME>` → 跑 regen 这台机器的真 home（掩码被真值喂过）。"""
    if isinstance(value, str):
        return value.replace("<LIVE_HOME>", home).replace("<REAL_HOME>", PYHOME)
    if isinstance(value, dict):
        return {live_expand(key, home): live_expand(item, home) for key, item in value.items()}
    if isinstance(value, list):
        return [live_expand(item, home) for item in value]
    return value


def _live_sensitive() -> list:
    out = [PYHOME]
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


def _put(table: dict, key: str, value) -> None:
    """**显式 put**：键名撞车当场抛（字典静默去重会让自检器失明）。"""
    if key in table:
        raise AssertionError(f"_snapshot 键名撞车：{key}")
    table[key] = value


# ── 假路径（`pathlib.Path` 的读写两面）──────────────────────────────────────
def _norm(value: str) -> str:
    """构造期归一（照 pathlib：去掉重复分隔符与 `.`，**保留 `..`**）。"""
    text = str(value)
    if not text:
        return "."
    rooted = text.startswith("/")
    parts = [item for item in text.split("/") if item not in ("", ".")]
    if rooted:
        return "/" + "/".join(parts)
    return "/".join(parts) if parts else "."


def _resolve(value: str) -> str:
    """`Path.resolve()` 的词法那一半（消 `.` / `..`；相对路径接到用例给的 cwd 上）。"""
    text = _norm(value)
    if not text.startswith("/"):
        base = MACHINE["cwd"]
        text = (base.rstrip("/") + "/" + text) if text != "." else base
    stack: list = []
    for part in text.split("/"):
        if part in ("", "."):
            continue
        if part == "..":
            if stack:
                stack.pop()
            continue
        stack.append(part)
    return "/" + "/".join(stack)


def _parts(value: str) -> tuple:
    text = _norm(value)
    out: list = []
    if text.startswith("/"):
        out.append("/")
    for part in text.split("/"):
        if part in ("", "."):
            continue
        out.append(part)
    return tuple(out)


def _parent(value: str) -> str:
    parts = _parts(value)
    if not parts or parts == ("/",):
        return "/"
    body = list(parts[1:]) if parts[0] == "/" else list(parts)
    if len(body) <= 1:
        return "/" if parts[0] == "/" else "."
    joined = "/".join(body[:-1])
    return "/" + joined if parts[0] == "/" else joined


def _dir_chain(path: str) -> list:
    """`mkdir(parents=True)` 会建出整条父链 —— 假件的 `dirs` 声明按同一条口径展开。"""
    out: list = []
    current = _norm(path)
    while True:
        out.append(current)
        if current in ("/", "."):
            break
        nxt = _parent(current)
        if nxt == current:
            break
        current = nxt
    return out


class _Stat:
    def __init__(self, size: int):
        self.st_size = size


class FakePath:
    def __init__(self, value):
        self._value = _norm(value)

    def __str__(self):
        return self._value

    def __repr__(self):
        return "FakePath(" + repr(self._value) + ")"

    def __fspath__(self):
        return self._value

    def __eq__(self, other):
        return str(self) == str(other)

    def __ne__(self, other):
        return not self.__eq__(other)

    def __hash__(self):
        return hash(self._value)

    def __lt__(self, other):
        return self._value < str(other)

    def __truediv__(self, other):
        base = self._value
        if base.endswith("/"):
            return FakePath(base + str(other))
        return FakePath(base + "/" + str(other))

    @classmethod
    def cwd(cls):
        return FakePath(MACHINE["cwd"])

    @classmethod
    def home(cls):
        return FakePath(MACHINE["home"])

    @property
    def name(self):
        parts = _parts(self._value)
        if not parts or parts == ("/",):
            return ""
        return parts[-1]

    @property
    def parent(self):
        return FakePath(_parent(self._value))

    @property
    def parents(self):
        out: list = []
        current = self._value
        while True:
            nxt = _parent(current)
            out.append(FakePath(nxt))
            if nxt == current:
                break
            current = nxt
        return tuple(out)

    @property
    def parts(self):
        return _parts(self._value)

    @property
    def suffix(self):
        name = self.name
        index = name.rfind(".")
        if index <= 0:
            return ""
        return name[index:]

    def as_posix(self):
        return self._value

    def is_absolute(self):
        return self._value.startswith("/")

    def expanduser(self):
        text = self._value
        if text == "~":
            return FakePath(MACHINE["home"])
        if text.startswith("~/"):
            return FakePath(MACHINE["home"].rstrip("/") + text[1:])
        return self

    def resolve(self):
        rec("resolve", self._value)
        return FakePath(_resolve(self._value))

    def is_file(self):
        rec("is_file", self._value)
        return self._value in FS_FILES

    def is_dir(self):
        rec("is_dir", self._value)
        return self._value in FS_DIRS

    def exists(self):
        rec("exists", self._value)
        return self._value in FS_FILES or self._value in FS_DIRS

    def stat(self):
        rec("stat", self._value)
        if self._value in FS_FILES and self._value not in FS_STAT_FAIL:
            return _Stat(len(FS_FILES[self._value].encode("utf-8")))
        raise FileNotFoundError(2, "No such file or directory")

    def read_text(self, encoding="utf-8", errors=None):
        # 只记路径：encoding / errors 是 Python 侧的调用细节，Go 侧没有这两个参数。
        rec("read_text", self._value)
        if self._value not in FS_FILES:
            raise FileNotFoundError(2, "No such file or directory")
        return FS_FILES[self._value]

    def write_text(self, text, encoding="utf-8", newline=None):
        text = str(text)
        if newline == "\r\n":
            text = text.replace("\n", "\r\n")
        rec("write_text", self._value, text)
        FS_FILES[self._value] = text

    def mkdir(self, parents=False, exist_ok=False):
        rec("mkdir", self._value, bool(parents), bool(exist_ok))
        for item in _dir_chain(self._value):
            FS_DIRS.add(item)

    def glob(self, pattern):
        rec("glob", self._value, str(pattern))
        return [FakePath(item) for item in FS_GLOB.get((self._value, str(pattern)), [])]

    def rglob(self, pattern):
        rec("rglob", self._value, str(pattern))
        return [FakePath(item) for item in FS_GLOB.get((self._value, str(pattern)), [])]

    def relative_to(self, root):
        target = self._value
        base = str(root).rstrip("/")
        if target == base:
            return FakePath(".")
        if target.startswith(base + "/"):
            return FakePath(target[len(base) + 1:])
        raise ValueError(f"{target!r} is not in the subpath of {base!r}")


# ── 假 shutil / subprocess ──────────────────────────────────────────────────
def fake_which(name):
    rec("which", str(name))
    return WHICH.get(str(name), "")


class _FakeShutil:
    which = staticmethod(fake_which)
    copy2 = staticmethod(real_shutil.copy2)
    rmtree = staticmethod(real_shutil.rmtree)
    copyfileobj = staticmethod(real_shutil.copyfileobj)


class _Completed:
    def __init__(self, code: int, out: str, err: str):
        self.returncode = code
        self.stdout = out
        self.stderr = err


def fake_run(args, **kwargs):
    argv = [str(item) for item in args]
    key = " ".join(argv)
    env = kwargs.get("env")
    CALLS.append({"run": jsonable(argv), "timeout": kwargs.get("timeout"),
                  "env": jsonable(env) if env is not None else None})
    if key in RUN_RAISE:
        raise FileNotFoundError(2, "No such file or directory")
    row = RUNS.get(key) or {}
    return _Completed(int(row.get("rc") or 0), str(row.get("stdout") or ""),
                      str(row.get("stderr") or ""))


class _FakeSubprocess:
    TimeoutExpired = real_subprocess.TimeoutExpired
    CalledProcessError = real_subprocess.CalledProcessError
    run = staticmethod(fake_run)


# ── 假 os / sys / time / threading / winhost ────────────────────────────────
class _FakeOS:
    def __init__(self):
        self.name = MACHINE["osname"]
        self.environ = dict(ENVIRON)

    def access(self, path, mode):
        rec("access", str(path), int(mode))
        return str(path) in ACCESS

    def __getattr__(self, name):
        return getattr(real_os, name)


class _FakeSys:
    def __init__(self):
        self.executable = MACHINE["executable"]

    def __getattr__(self, name):
        return getattr(sys, name)


class _FakeTime:
    def __getattr__(self, name):
        return getattr(real_time, name)

    def monotonic(self):
        # 取值原语：**不进 calls**（见文件头口径 ①）；只有 `sleep` 是动作。
        return float(CLOCK["now"])

    def sleep(self, seconds):
        rec("sleep", float(seconds))
        CLOCK["now"] = float(CLOCK["now"]) + float(seconds)

    def gmtime(self, seconds=None):
        return real_time.gmtime(seconds)

    def localtime(self, seconds=None):
        return real_time.localtime(seconds)

    def strftime(self, fmt, parts=None):
        return str(CLOCK["stamp"])


THREADS: list = []


class _FakeThread:
    def __init__(self, target=None, name=None, args=(), kwargs=None, daemon=None):
        self._target = target
        self._name = str(name or "")
        self._args = tuple(args)
        self._kwargs = dict(kwargs or {})
        self._daemon = daemon

    def start(self):
        rec("thread", self._name, str(self._kwargs.get("title") or ""))
        THREADS.append(self._name)
        if self._target is not None:
            self._target(*self._args, **self._kwargs)

    def join(self, timeout=None):
        rec("thread_join", self._name, timeout)


class _FakeThreading:
    Thread = _FakeThread


def fake_ensure_hidden_console():
    rec("ensure_hidden_console")


def fake_show_hidden_gui_window(title=""):
    rec("show_hidden_gui_window", str(title))


def fake_native_windows():
    # 取值原语：**不进 calls**（见文件头口径 ①）。
    return bool(MACHINE["native_windows"])


class _FakeWinhost:
    ensure_hidden_console = staticmethod(fake_ensure_hidden_console)
    show_hidden_gui_window = staticmethod(fake_show_hidden_gui_window)
    native_windows = staticmethod(fake_native_windows)


def fake_load_config():
    rec("load_config")
    if LOADS["mode"] == "error":
        raise CONFIG_ERROR()
    return dict(CONFIG)


LOADS = {"mode": "ok"}
CONFIG: dict = {}
CAPS: dict = {}
CONFIG_ERROR: type = Exception


# ── 假 webview / 假窗口 ─────────────────────────────────────────────────────
class _FakeWindow:
    def __init__(self):
        self._on_top = False

    @property
    def on_top(self):
        return self._on_top

    @on_top.setter
    def on_top(self, value):
        self._on_top = bool(value)
        rec("win_on_top", bool(value))

    @property
    def hwnd(self):
        return int(MACHINE["hwnd"])

    def show(self):
        rec("win_show")

    def restore(self):
        rec("win_restore")

    def load_url(self, url):
        rec("win_load_url", str(url))

    def resize(self, width, height):
        rec("win_resize", int(width), int(height))

    def evaluate_js(self, script):
        rec("win_evaluate_js", str(script))


def fake_create_window(title, **kwargs):
    rec("create_window", str(title), int(kwargs.get("width") or 0),
        int(kwargs.get("height") or 0), [int(item) for item in (kwargs.get("min_size") or ())])
    if WEBVIEW["create_raises"]:
        raise RuntimeError("建窗失败")
    return _FakeWindow()


def fake_webview_start():
    rec("webview_start")


class _FakeWebview:
    create_window = staticmethod(fake_create_window)
    start = staticmethod(fake_webview_start)


# ── 假 ctypes（Windows 前台化那一段）───────────────────────────────────────
class _FakeUser32:
    def ShowWindow(self, hwnd, command):
        rec("user32_show_window", int(hwnd), int(command))

    def SetForegroundWindow(self, hwnd):
        rec("user32_set_foreground", int(hwnd))


class _FakeCtypes:
    def WinDLL(self, name, **kwargs):
        rec("windll", str(name))
        return _FakeUser32()

    def __getattr__(self, name):
        return getattr(real_ctypes, name)


def _import_real_ctypes():
    """真 `ctypes` 模块（假件只在用例内顶替它）。"""
    import ctypes as module

    return module


real_ctypes = _import_real_ctypes()


# ── 假 urllib ───────────────────────────────────────────────────────────────
class URLLIB_ERROR(OSError):
    pass


class _FakeResponse:
    def __init__(self, status, body):
        self.status = status
        self._body = str(body).encode("utf-8")

    def __enter__(self):
        return self

    def __exit__(self, *_exc):
        return False

    def read(self, limit=None):
        return self._body[:limit] if limit else self._body


def fake_urlopen(url, timeout=None, **kwargs):
    rec("urlopen", str(url), timeout)
    if HEALTH["raise"]:
        raise URLLIB_ERROR("probe failed")
    seq = [int(item) for item in (HEALTH.get("seq") or [])]
    index = HEALTH_SEEN[0]
    HEALTH_SEEN[0] = index + 1
    if seq:
        status = seq[index] if index < len(seq) else seq[-1]
    else:
        status = int(HEALTH.get("status") or 0)
    return _FakeResponse(status, HEALTH.get("body") or "")


class _FakeUrllibRequestModule:
    """假 `urllib.request`：只顶掉 `urlopen`，其余转发真模块。

    **做成实例**（不是类）：`urllib.request.urlopen` 是**属性查找**，而类的 `__getattr__`
    只对实例生效 —— 用类的话，未顶掉的属性会直接 AttributeError，把"假件没盖住"
    伪装成"参考实现抛异常"。
    """

    def __init__(self, real):
        self._real = real

    def urlopen(self, url, timeout=None, **kwargs):
        return fake_urlopen(url, timeout, **kwargs)

    def __getattr__(self, name):
        return getattr(self._real, name)


class _FakeUrllibErrorModule:
    URLError = URLLIB_ERROR

    def __init__(self, real):
        self._real = real

    def __getattr__(self, name):
        return getattr(self._real, name)


# ── 假平台（`artifacts._platform`）──────────────────────────────────────────
class _FakePlatform:
    def system(self):
        return str(MACHINE["system"])

    def machine(self):
        return str(MACHINE["machine_name"])


# ── 假 zip_bundle / 假更新检查 ──────────────────────────────────────────────
def fake_zip_bundle(src, dst=None):
    rec("zip_bundle", str(src), str(dst) if dst is not None else None)
    return pathlib.Path(str(dst))


class _FakeUpdate:
    def __init__(self, payload: dict):
        self._payload = dict(payload)

    def to_dict(self):
        return dict(self._payload)


def fake_update_checker(config):
    rec("check_update", jsonable(config))
    mode = str(UPDATE.get("mode") or "none")
    if mode == "raise":
        raise RuntimeError("更新服务不可用")
    if mode == "none":
        return None
    return _FakeUpdate(UPDATE.get("payload") or {})


# ── 假配置对象（引擎会话 / 托盘参数）─────────────────────────────────────────
class _FakeInfo:
    def __init__(self, base_url: str, token: str, log_path: str = ""):
        self.base_url = base_url
        self.token = token
        self.log_path = log_path


def fake_engine_starter(config):
    rec("start_engine", jsonable(config))
    if str(ENGINE.get("raise") or ""):
        raise RuntimeError(str(ENGINE["raise"]))
    return _FakeInfo(str(ENGINE.get("base_url") or ""), str(ENGINE.get("token") or ""),
                     str(ENGINE.get("log_path") or ""))


ENGINE: dict = {}
WINDOW_MODE = {"mode": "native"}
BROWSER = {"ok": True, "raise": False}
TRAY = {"mode": "ok"}


def fake_caps_builder(config):
    rec("capabilities", jsonable(config))
    return dict(CAPS)


def fake_browser_open(url):
    rec("browser_open", str(url))
    if BROWSER.get("raise"):
        raise OSError("no browser")
    return bool(BROWSER.get("ok"))


def _make_window_opener(case: dict):
    """`open_ui` 的 `window_opener` 注入点（三档降级的第一档）。"""
    mode = str(WINDOW_MODE.get("mode") or "native")

    def opener(url, title, ready=None, log_hint=""):
        rec("window_open", str(url), str(title), ready is not None, str(log_hint))
        if mode == "raise":
            raise RuntimeError("建窗失败")
        if mode == "empty":
            return ""
        return "pywebview"

    return opener


def fake_tray_runner(session, shell, **kwargs):
    rec("tray_runner", bool(kwargs.get("block")))
    mode = str(TRAY.get("mode") or "ok")
    if mode == "raise":
        raise RuntimeError("pystray 不可用")
    return mode != "false"


# ── 注入 / 还原 ──────────────────────────────────────────────────────────────
def _snapshot() -> dict:
    """开跑前把**这一域要顶掉的每一个模块级名字**存下来（身份比对用）。"""
    saved: dict = {}
    _put(saved, "CL_webbrowser", CL.webbrowser)
    _put(saved, "CL_threading", CL.threading)
    _put(saved, "CL_winhost", CL.winhost)
    _put(saved, "CL_os", CL.os)
    _put(saved, "CFG_load_config", CFG.load_config)
    _put(saved, "CFG_ConfigError", CFG.ConfigError)
    _put(saved, "CP_Path", CP.Path)
    _put(saved, "CP_shutil", CP.shutil)
    _put(saved, "CP_subprocess", CP.subprocess)
    _put(saved, "CP_os", CP.os)
    _put(saved, "CP_sys", CP.sys)
    _put(saved, "CP_time", CP.time)
    _put(saved, "CP_file", CP.__file__)
    _put(saved, "PK_zip_bundle", PK.zip_bundle)
    _put(saved, "A_platform", A._platform)
    _put(saved, "PKG_version", sys.modules["deployfix"].__version__)
    # `client.run()` 里写的是 `from deployfix import winhost`（**不是**模块顶层的那个名字）
    # ⇒ 只顶 `CL.winhost` 的话，那次 `ensure_hidden_console()` 打的是**真** winhost
    # （第一版金标实测：`cl_run_*` 的 `calls` 里没有 `ensure_hidden_console`）。
    _put(saved, "PKG_winhost", sys.modules["deployfix"].winhost)
    _put(saved, "SYS_time", sys.modules.get("time", _Missing))
    _put(saved, "SYS_webview", sys.modules.get("webview", _Missing))
    _put(saved, "SYS_ctypes", sys.modules.get("ctypes", _Missing))
    _put(saved, "SYS_urllib_request", sys.modules.get("urllib.request", _Missing))
    _put(saved, "SYS_urllib_error", sys.modules.get("urllib.error", _Missing))
    # **`import urllib.request` 绑的是父包上的属性，不是 `sys.modules` 那张表** ——
    # 只顶掉 `sys.modules["urllib.request"]` 的话，参考实现里的 `urllib.request.urlopen`
    # 照样打到**真** urllib（第一版金标实测：`cl_engine_health_ok_200` 的 `calls` 是空的、
    # 结果是 false —— 它真的去连了一次 `127.0.0.1:8988`，而那儿什么都没在听）。
    _put(saved, "UL_request_attr", urllib.request)
    _put(saved, "UL_error_attr", urllib.error)
    return saved


ORIGINALS = _snapshot()


@contextlib.contextmanager
def injected(case: dict):
    global FS_FILES, FS_DIRS, FS_GLOB, FS_STAT_FAIL, RUNS, RUN_RAISE, WHICH, ACCESS, ENVIRON
    global CLOCK, MACHINE, HEALTH, HEALTH_SEEN, WEBVIEW, TRAY, UPDATE
    global THREADS, CONFIG, LOADS, CAPS, CONFIG_ERROR, ENGINE
    global WINDOW_MODE, BROWSER
    saved = _snapshot()
    fs = case.get("fs") or {}
    FS_FILES = {str(k): str(v) for k, v in (fs.get("files") or {}).items()}
    FS_DIRS = set()
    for item in (fs.get("dirs") or []):
        FS_DIRS.update(_dir_chain(str(item)))
    FS_GLOB = {(str(item[0]), str(item[1])): [str(x) for x in (item[2] or [])]
               for item in (fs.get("glob") or [])}
    FS_STAT_FAIL = {str(item) for item in (fs.get("stat_fail") or [])}
    RUNS = {str(k): dict(v) for k, v in (case.get("runs") or {}).items()}
    RUN_RAISE = {str(item) for item in (case.get("run_raise") or [])}
    WHICH = {str(k): str(v) for k, v in (case.get("which") or {}).items()}
    ACCESS = {str(item) for item in (case.get("access") or [])}
    ENVIRON = {str(k): str(v) for k, v in (case.get("env") or {}).items()}
    CLOCK = {"now": float(case.get("now") or 0.0),
             "stamp": str(case.get("stamp") or "2026-09-20T12:00:00Z")}
    machine = case.get("machine") or {}
    MACHINE = {
        "osname": str(machine.get("osname") or "posix"),
        "native_windows": bool(machine.get("native_windows")),
        "cwd": str(machine.get("cwd") or "/proj"),
        "home": str(machine.get("home") or PYHOME),
        "executable": str(machine.get("executable") or "/usr/bin/python3"),
        "system": str(machine.get("system") or "Linux"),
        "machine_name": str(machine.get("machine_name") or "x86_64"),
        "hwnd": int(machine.get("hwnd") or 0),
        "version": str(machine.get("version") or "9.9.9"),
        "module_file": str(machine.get("module_file")
                           or "/repo/src/deployfix/client_packaging.py"),
    }
    health = case.get("health") or {}
    HEALTH = {"status": int(health.get("status") or 0), "body": str(health.get("body") or ""),
              "raise": bool(health.get("raise")),
              "seq": [int(item) for item in (health.get("seq") or [])]}
    HEALTH_SEEN = [0]
    webview = case.get("webview") or {}
    WEBVIEW = {"present": bool(webview.get("present", True)),
               "create_raises": bool(webview.get("create_raises"))}
    TRAY = {"mode": str(case.get("tray_mode") or "ok")}
    UPDATE = {"mode": str(case.get("update_mode") or "none"),
              "payload": dict(case.get("update_payload") or {})}
    THREADS = []
    CONFIG = dict(case.get("config") or {})
    LOADS = {"mode": str(case.get("load_config_mode") or "ok")}
    CAPS = dict(case.get("caps") or {})
    CONFIG_ERROR = CFG.ConfigError
    ENGINE = dict(case.get("engine") or {})
    WINDOW_MODE = {"mode": str(case.get("window_mode") or "native")}
    BROWSER = {"ok": bool(case.get("browser_ok", True)), "raise": bool(case.get("browser_raise"))}

    fake_os = _FakeOS()
    fake_sys = _FakeSys()
    fake_urllib_request = _FakeUrllibRequestModule(real_urllib_request)
    fake_urllib_error = _FakeUrllibErrorModule(real_urllib_error)
    CL.webbrowser = _FakeWebbrowser
    CL.threading = _FakeThreading
    CL.winhost = _FakeWinhost
    CL.os = fake_os
    CFG.load_config = fake_load_config
    CFG.ConfigError = CONFIG_ERROR
    CP.Path = FakePath
    CP.shutil = _FakeShutil
    CP.subprocess = _FakeSubprocess
    CP.os = fake_os
    CP.sys = fake_sys
    CP.time = _FakeTime()
    CP.__file__ = MACHINE["module_file"]
    PK.zip_bundle = fake_zip_bundle
    A._platform = _FakePlatform()
    sys.modules["deployfix"].__version__ = MACHINE["version"]
    sys.modules["deployfix"].winhost = _FakeWinhost
    sys.modules["time"] = _FakeTime()
    if WEBVIEW["present"]:
        sys.modules["webview"] = _FakeWebview
    else:
        sys.modules["webview"] = None
    sys.modules["ctypes"] = _FakeCtypes()
    sys.modules["urllib.request"] = fake_urllib_request
    sys.modules["urllib.error"] = fake_urllib_error
    urllib.request = fake_urllib_request
    urllib.error = fake_urllib_error
    try:
        yield
    finally:
        CL.webbrowser = saved["CL_webbrowser"]
        CL.threading = saved["CL_threading"]
        CL.winhost = saved["CL_winhost"]
        CL.os = saved["CL_os"]
        CFG.load_config = saved["CFG_load_config"]
        CFG.ConfigError = saved["CFG_ConfigError"]
        CP.Path = saved["CP_Path"]
        CP.shutil = saved["CP_shutil"]
        CP.subprocess = saved["CP_subprocess"]
        CP.os = saved["CP_os"]
        CP.sys = saved["CP_sys"]
        CP.time = saved["CP_time"]
        CP.__file__ = saved["CP_file"]
        PK.zip_bundle = saved["PK_zip_bundle"]
        A._platform = saved["A_platform"]
        sys.modules["deployfix"].__version__ = saved["PKG_version"]
        sys.modules["deployfix"].winhost = saved["PKG_winhost"]
        for name, key in (("time", "SYS_time"), ("webview", "SYS_webview"),
                          ("ctypes", "SYS_ctypes"),
                          ("urllib.request", "SYS_urllib_request"),
                          ("urllib.error", "SYS_urllib_error")):
            if saved[key] is _Missing:
                sys.modules.pop(name, None)
            else:
                sys.modules[name] = saved[key]
        urllib.request = saved["UL_request_attr"]
        urllib.error = saved["UL_error_attr"]
        FS_FILES, FS_DIRS, FS_GLOB, FS_STAT_FAIL = {}, set(), {}, set()
        RUNS, RUN_RAISE, WHICH, ACCESS, ENVIRON = {}, set(), {}, set(), {}
        CLOCK = {"now": 0.0, "stamp": "2026-09-20T12:00:00Z"}
        CALLS.clear()
        THREADS.clear()


def _assert_restored() -> None:
    """收尾自检：注入面必须回到开跑前的**身份**，同域全局也必须清空。

    `sys.modules["time"]` / `threading` / `ctypes` 这类名字**pytest 自己也会用**，所以这一条是
    **同一次运行里唯一**能把矛头指向泄漏者的警报 —— **不许省，也不许为了让它变绿而放宽**。
    """
    now = _snapshot()
    if set(now) != set(ORIGINALS):
        raise AssertionError("_snapshot 的键集变了："
                             + "、".join(sorted(set(now) ^ set(ORIGINALS))))
    leaked = [name for name, value in ORIGINALS.items() if now[name] is not value]
    for name, value in (("FS_FILES", FS_FILES), ("FS_DIRS", FS_DIRS), ("FS_GLOB", FS_GLOB),
                        ("FS_STAT_FAIL", FS_STAT_FAIL), ("RUNS", RUNS),
                        ("RUN_RAISE", RUN_RAISE), ("WHICH", WHICH),
                        ("ACCESS", ACCESS), ("ENVIRON", ENVIRON), ("CALLS", CALLS),
                        ("THREADS", THREADS)):
        if value:
            leaked.append(name)
    if leaked:
        raise AssertionError("regen 没有还原这些模块级名字：" + "、".join(leaked))


class _FakeWebbrowser:
    open = staticmethod(fake_browser_open)


# ── 逐条用例（`fn` 分派）────────────────────────────────────────────────────
DISPATCH: dict = {}


def _register(name):
    def wrapper(fn):
        DISPATCH[name] = fn
        return fn
    return wrapper


def _say_capture() -> tuple:
    said: list = []
    return said, (lambda message: said.append(str(message)))


class _Shell(CL.ClientShell):
    """`client.py` 的壳 + 一个**只记账**的 `stop_engine`。

    `ClientShell.__init__` 没有 `stop_engine` 这个注入点（参考实现里它直接调
    `deployfix.engine.stop`）—— 金标里**绝不能**真去停引擎，所以用子类覆盖它。
    """

    def stop_engine(self):
        rec("stop_engine")
        return False


def _make_shell(case: dict):
    said, say = _say_capture()
    shell = _Shell(
        config=(dict(CONFIG) if case.get("config_given", True) else None),
        engine_starter=fake_engine_starter,
        caps_builder=fake_caps_builder,
        window_opener=_make_window_opener(case),
        browser_opener=fake_browser_open,
        tray_runner=fake_tray_runner,
        update_checker=fake_update_checker,
        say=say,
    )
    return shell, said


def _run_options(case: dict) -> dict:
    run = case.get("run") or {}
    return {
        "window": bool(run.get("window", True)),
        "tray": bool(run.get("tray", False)),
        "block": bool(run.get("block", False)),
        "stop_on_exit": bool(run.get("stop_on_exit", False)),
        "url_only": bool(run.get("url_only", False)),
        "check_update": bool(run.get("check_update", False)),
        "title": str(run.get("title") or CL.WINDOW_TITLE),
    }


# ── A. 降级链（三档）────────────────────────────────────────────────────────
@_register("cl_ui_url")
def _c_cl_ui_url(case):
    return CL.ui_url(str(case.get("base") or ""), str(case.get("token") or ""))


@_register("cl_session_to_dict")
def _c_cl_session_to_dict(case):
    session = CL.ClientSession(base_url=str(case.get("base") or ""),
                              token=str(case.get("token") or ""))
    session.window = str(case.get("window") or "none")
    session.tray = bool(case.get("tray"))
    session.hints = [str(item) for item in (case.get("hints") or [])]
    session.update = case.get("update")
    return session.to_dict()


@_register("cl_preflight_hints")
def _c_cl_preflight_hints(case):
    return CL.preflight_hints(dict(case.get("caps") or {}))


@_register("cl_open_ui")
def _c_cl_open_ui(case):
    shell, said = _make_shell(case)
    session = CL.ClientSession(base_url=str(case.get("base") or ""),
                              token=str(case.get("token") or ""))
    backend = shell.open_ui(session, title=str(case.get("title") or CL.WINDOW_TITLE))
    return {"backend": backend, "window": session.window, "said": said}


@_register("cl_run")
def _c_cl_run(case):
    shell, said = _make_shell(case)
    session = shell.run(**_run_options(case))
    return {"session": session.to_dict(), "said": said}


@_register("cl_run_windowed")
def _c_cl_run_windowed(case):
    """窗口优先流程（`webview` 假件 + **同步**线程 + 假时钟）。"""
    shell, said = _make_shell(case)
    shell._window_opener = None            # 让 `_run_windowed` 那条分支真的走到
    session = shell.run(**_run_options(case))
    return {"session": session.to_dict(), "said": said}


@_register("cl_open_ui_real")
def _c_cl_open_ui_real(case):
    """打 `open_ui` 的**真**后端（`self._window_opener` 为空 → 走 `_open_window`）。"""
    shell, said = _make_shell(case)
    shell._window_opener = None
    session = CL.ClientSession(base_url=str(case.get("base") or ""),
                              token=str(case.get("token") or ""))
    backend = shell.open_ui(session, title=str(case.get("title") or CL.WINDOW_TITLE))
    return {"backend": backend, "window": session.window, "said": said}


@_register("cl_open_window_direct")
def _c_cl_open_window_direct(case):
    """直接打 `_open_window`（`timeout_s` / `min_show_s` 由用例给，轮询次数才可控）。"""
    base = str(case.get("base") or "")
    url = CL.ui_url(base, str(case.get("token") or ""))
    ready = (lambda: CL.engine_health_ok(base)) if base else None
    backend = CL._open_window(url, str(case.get("title") or CL.WINDOW_TITLE), ready=ready,
                              log_hint=str(case.get("log_hint") or ""),
                              timeout_s=float(case.get("timeout_s") or 45.0),
                              min_show_s=float(case.get("min_show_s") or 0.9))
    return {"backend": backend}


@_register("cl_force_foreground")
def _c_cl_force_foreground(case):
    window = _FakeWindow()
    CL._force_foreground(window)
    return {"ok": True}


@_register("cl_engine_health_ok")
def _c_cl_engine_health_ok(case):
    return CL.engine_health_ok(str(case.get("base") or ""),
                               timeout=float(case.get("timeout") or 1.0))


@_register("cl_update_notice")
def _c_cl_update_notice(case):
    shell, said = _make_shell(case)
    update = shell.update_notice(background=bool(case.get("background")),
                                 timeout=float(case.get("timeout") or 5.0))
    return {"update": update, "said": said}


@_register("cl_load_config")
def _c_cl_load_config(case):
    shell, said = _make_shell(case)
    return {"config": jsonable(shell.config), "said": said}


# ── B. 客户端产物（`client_packaging.py`）────────────────────────────────────
@_register("cp_tree_assets")
def _c_cp_tree_assets(case):
    return [str(item) for item in CP.tree_assets(case["src"])]


@_register("cp_hidden_imports")
def _c_cp_hidden_imports(case):
    return CP.hidden_imports(client=bool(case.get("client", True)))


@_register("cp_render_spec")
def _c_cp_render_spec(case):
    return CP.render_spec(case["src"], name=str(case.get("name") or CP.DEFAULT_NAME),
                          client=bool(case.get("client", True)),
                          console=bool(case.get("console", True)),
                          icon=str(case.get("icon") or ""))


@_register("cp_find_pyinstaller")
def _c_cp_find_pyinstaller(case):
    return CP.find_pyinstaller(case.get("python_exe") or None)


@_register("cp_default_icon")
def _c_cp_default_icon(case):
    return CP.default_icon(str(case.get("name") or CP.DEFAULT_NAME))


@_register("cp_find_exe")
def _c_cp_find_exe(case):
    found = CP._find_exe(CP.Path(case["dist"]), str(case.get("name") or CP.DEFAULT_NAME))
    return "" if found is None else str(found)


@_register("cp_tree_stats")
def _c_cp_tree_stats(case):
    count, size = CP._tree_stats(CP.Path(case["root"]))
    return {"count": count, "size": size}


@_register("cp_platform_key")
def _c_cp_platform_key(case):
    return CP.platform_key()


@_register("cp_artifact_matrix")
def _c_cp_artifact_matrix(case):
    """产物命名矩阵（含**老键别名读取侧仍认** —— 与 `artifacts` 域同一份口径）。"""
    version = str(case.get("version") or "0.56.55")
    return {
        "client_win": A.artifact_name("client", version=version, platform="windows-x86_64"),
        "client_mac_old_key": A.artifact_name("client", version="v" + version,
                                              platform="darwin-arm64"),
        "setup_win_arm": A.artifact_name("setup", version=version, platform="windows-aarch64"),
        "engine_flat": A.artifact_name("engine", version=version),
        "path_client": str(A.artifact_path("client", version=version,
                                           platform="linux-x86_64", root="/proj")),
        "path_idempotent": str(A.artifact_path("client", version=version,
                                               platform="linux-x86_64",
                                               root="/proj/dist/artifacts")),
        "build_dir_client": str(A.build_dir("client", platform="windows-x86_64",
                                            root="/proj")),
        "normalize_darwin": A.normalize_platform("darwin-x86_64"),
        "normalize_aarch64": A.normalize_platform("linux-aarch64"),
        "normalize_macos_aarch64": A.normalize_platform("macos-aarch64"),
        "candidates_arm": A.platform_candidates("linux-arm64"),
        "candidates_mac": A.platform_candidates("macos-x86_64"),
        "cp_platform_key": CP.platform_key(),
    }


@_register("cp_templates_ok")
def _c_cp_templates_ok(case):
    return CP._templates_ok(str(case.get("output") or ""))


@_register("cp_first_url")
def _c_cp_first_url(case):
    return CP._first_url(str(case.get("text") or ""))


@_register("cp_zip_client")
def _c_cp_zip_client(case):
    target = case.get("zip_path") or None
    return str(CP.zip_client(case["out"], target))


@_register("cp_smoke_test")
def _c_cp_smoke_test(case):
    rows = CP.smoke_test(case["exe"], timeout=int(case.get("timeout") or 600),
                         live=False)
    return [{"cmd": cmd, "passed": passed, "output": output} for cmd, passed, output in rows]


@_register("cp_build_result_to_dict")
def _c_cp_build_result_to_dict(case):
    result = CP.ClientBuildResult(out_dir=CP.Path(case["out"]), exe=CP.Path(case["exe"]),
                                  platform=str(case.get("platform") or ""),
                                  version=str(case.get("version") or ""),
                                  file_count=int(case.get("file_count") or 0),
                                  size_bytes=int(case.get("size_bytes") or 0),
                                  data_files=int(case.get("data_files") or 0),
                                  smoke=[(str(row[0]), bool(row[1]), str(row[2]))
                                         for row in (case.get("smoke") or [])])
    payload = result.to_dict()
    return payload


@_register("cp_build_client")
def _c_cp_build_client(case):
    result = CP.build_client(case["out"], src_dir=case["src"],
                             name=str(case.get("name") or CP.DEFAULT_NAME),
                             client=bool(case.get("client", True)),
                             console=bool(case.get("console", True)),
                             clean=bool(case.get("clean", True)),
                             smoke=bool(case.get("smoke", True)),
                             live=False,
                             timeout=int(case.get("timeout") or 1800),
                             python_exe=case.get("python_exe") or None,
                             icon=str(case.get("icon") or ""))
    return {"result": result.to_dict(), "files": sorted(FS_FILES)}


@_register("constants")
def _c_constants(case):
    """常量表：把这一层所有会被用户看见的口径常量逐个列出来（缺一个就是一个漂移入口）。"""
    return {
        "WINDOW_TITLE": CL.WINDOW_TITLE,
        "TRAY_ICON_NAME": CL.TRAY_ICON_NAME,
        "SPLASH_HTML": CL._SPLASH_HTML,
        "SPEC_NAME": CP.SPEC_NAME,
        "MANIFEST_NAME": CP.MANIFEST_NAME,
        "MANIFEST_SCHEMA": CP.MANIFEST_SCHEMA,
        "DEFAULT_NAME": CP.DEFAULT_NAME,
        "ASSET_ROOTS": list(CP.ASSET_ROOTS),
        "HIDDEN_IMPORTS": list(CP.HIDDEN_IMPORTS),
        "PLATFORM_ALIASES": dict(A.PLATFORM_ALIASES),
        "ARTIFACTS_DIR": A.ARTIFACTS_DIR,
        "BUILD_DIR": A.BUILD_DIR,
        "PRODUCT": A.PRODUCT,
        "KINDS": list(A.KINDS),
    }


def run_case(case: dict, home: str) -> dict:
    case = live_expand(case, home or "/home/tester")
    CALLS.clear()
    with injected(case):
        fn = case["fn"]
        if fn not in DISPATCH:
            raise AssertionError(f"未知 fn：{fn}")
        try:
            result = DISPATCH[fn](case)
        except Exception:  # noqa: BLE001 —— 异常分支**只冻类名**（见文件头）
            result = {"error": "<EXC>"}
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
        "note": "由 regen.py 跑参考实现（`client.py` 563 行 + `client_packaging.py` 525 行）生成；"
                "注入面：假 `webbrowser` / **同步**假 `threading` / 假 `winhost` / 假 `os` / "
                "假 `_load_config` / 假 `engine_health_ok` / 假 `webview`（不真建窗）/ "
                "假时钟（`sleep` 进 calls、`monotonic` 不进）/ 假 `ctypes`（Windows 前台化）/ "
                "假 `urllib`（URL + timeout 进 calls）/ 假 `Path`（读写两面）/ 假 `shutil.which` / "
                "假 `subprocess.run`（argv + timeout + env）/ 假 `sys` / 固定 `__file__` 与 "
                "`__version__` / 假 `artifacts._platform` / 假 `packaging.zip_bundle`。"
                "**一次真子进程、一次真连接、一次真写盘、一次真打包、一次真建窗都没有**。"
                "异常分支只冻类名（掩码成 `<EXC>`）。敏感值已掩码，**不要手改**",
        "cases": out,
    }


def render(expected: dict) -> str:
    return json.dumps(expected, ensure_ascii=False, indent=2, sort_keys=True) + "\n"


def copy_resources(res_dir: pathlib.Path) -> None:
    """把真实资源文件拷到 Go 侧的包目录（这一域没有真资源文件）。"""
    if not RESOURCES:
        return
    res_dir.mkdir(parents=True, exist_ok=True)
    for name in RESOURCES:
        source = pathlib.Path(CL.__file__).with_name(name)
        (res_dir / name).write_text(source.read_text(encoding="utf-8"), encoding="utf-8")


def artifacts(cases: dict, *, out_dir: pathlib.Path | None = None) -> dict:
    target = pathlib.Path(out_dir) if out_dir else HERE
    return {target / "expected.json": render(build(cases))}


def _require_reference() -> None:
    """**默认红的闸门**：参考实现还没 import 就退出。"""
    if CL is None or CP is None or A is None or PK is None:
        raise SystemExit("【必须填】参考实现尚未 import：见 regen.py 文件头与 import 段")


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--out-dir", default=str(HERE))
    ap.add_argument("--res-dir", default="", help="资源表输出目录（这一域为空）")
    ap.add_argument("--check", action="store_true")
    opts = ap.parse_args()

    _require_reference()
    res_dir = pathlib.Path(opts.res_dir) if opts.res_dir else (ROOT / "internal/clientshell")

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
    copy_resources(res_dir)
    expected = json.loads(files[pathlib.Path(opts.out_dir) / "expected.json"])
    print(f"已写 expected.json：cases {len(expected['cases'])} 条"
          + (f"；资源表 {len(RESOURCES)} 个已拷到 {res_dir}" if RESOURCES else ""))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
