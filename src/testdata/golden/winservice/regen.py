r"""`winservice/*` 金标的参考侧生成器（P4 第六块）。

用法（**在 ext4 沙盒里跑**，输出写回 D: 权威副本）：

    # 一致性检查（内循环最常用 —— 走 inner.sh；别手敲 uv run：那会去校验/同步依赖）
    bash /mnt/d/.new_project/_scratch/inner.sh regen winservice

    # 重新生成（改完 cases.json 或参考实现之后）
    bash /mnt/d/.new_project/_scratch/inner.sh regen winservice \
        --out-dir /mnt/d/.new_project/deployfix/testdata/golden/winservice

Go 侧对位的包是 `internal/winservice`：守卫在 `assembly_test.go` / `guard_test.go`，
重放在 `golden_test.go`。

**这一层冻的是什么**（判据 | 参考实现 | 冻住的是）：

| 判据 | 参考实现 | 冻住的是 |
|---|---|---|
| 机制选择（含 `prefer` 六档与"不认识的机制"） | `choose_mechanism` | Windows 已提权 → SCM / 未提权 → **启动文件夹**（不是任务计划：真机实测 `onlogon` 要管理员）；POSIX → XDG autostart；**理由文本逐字** |
| 计划全貌（`to_dict` + `display` + `ok` + `requires_elevation`） | `plan_install` / `plan_uninstall` | 六种机制的 `steps` / `elevated_steps` / `files` / `removals` / `manual` 的**形状与文案**；启动文件夹的落点与 `.cmd` 正文；`sc` 的 `选项= 值` 两 token；`nssm` 的 argv 展开 |
| **D4：提权步骤永不代跑** | `apply_plan` | `elevated_steps` 只出现在 `blocked` 里（**一次都没进 `ran`**），且 `manual` 是**可复制的一行**；`--dry-run` 连免提权步骤也不跑 |
| 执行面（写盘两步 / removals / 步骤失败即停 / 提示语） | `apply_plan` | `_write_file` = `mkdir(parents=True, exist_ok=True)` + `write_text(newline="\n")`；`removals` 先 `is_file()` 再 `unlink()`；失败**立即返回**（后面的步骤不跑） |
| 现状查询（只读三/两格） | `status` | Windows 三格（启动文件夹 `is_file` / 计划任务退出码 / SCM `exists+state+raw_state`）；POSIX 两格（autostart `is_file` + systemd `is-active` 退出码 + 单元文件） |
| 能力自述（三态 `elevated`） | `describe` + `is_elevated` | `elevated` 是 `true`/`false`/`null` 三态；`tools` 四个查找的**次序**；`user_scope_dir` 是启动项文件的父目录 |
| 路径与文本代数 | `task_name` / `unit_name` / 三个目录 / 三个正文 | Windows 启动文件夹一档不差、POSIX 三档落点、`.cmd` 的 CRLF、`.desktop` / unit 的 LF 与逐行正文 |
| 常量表 | 模块级常量 | 9 项会被用户/系统读到的口径 |

**注入面**（每一条都是"读机器 / 写机器 / 起子进程 / 读时钟"）：

| 参考实现里的名字 | 换成 |
|---|---|
| `winservice.Path` | 假 `Path`（读**写**两面：`home` / `is_file` / `mkdir` / `write_text` / `unlink`） |
| `winservice.os` | 假 `os`（`environ` + `getcwd`；**不记**：取值原语是输入） |
| `winservice.sys` | 假 `sys`（只 `platform` —— **Windows 语义在 Linux 上冻出来**） |
| `winservice.shutil` | 假 `shutil.which` | `which(name)` |
| `sys.modules["deployfix.proc"]` | 假 `proc.run_text`（`_default_run` 唯一的下游） | `run_text(argv, 120)` |
| `sys.modules["deployfix.winhost"]` | 假 `service_state` | `service_state(name)` |
| `sys.modules["ctypes"]` + `["ctypes.wintypes"]` | 假 `ctypes`（`WinDLL` / `byref` / `sizeof` / `HANDLE` / `DWORD`） | **不记**（见下面的登记） |
| （`apply_plan` 的 `runner` 形参） | 假 runner | `run(argv)` |
| （`apply_plan` 的 `write_file` 形参） | 假 writer | `write_file(path, content)` |

**两条记账口径**（写在这里，Go 侧照抄）：

1. **取值原语不进 `calls`**：`os.environ` / `Path.home()` / `os.getcwd()` 是**输入**
   （契约由结果证明）—— 这与 `wininstall` 域的口径一致。
2. **`write_text` 记 `newline`**：`_write_file` 恒传 `newline="\n"`（= 不做平台换行翻译），
   少了它就等于在 Windows 上把 `.cmd` 的 CRLF 再翻一遍 —— 那是**用户可见字节**，必须进契约。

**`is_elevated` 的 token 检查**：假 `ctypes` **不记 `calls`**（Python 走 `ctypes`、
Go 走 `syscall`/`x/sys` —— 两侧的**系统调用序列**不可能逐字相同，硬冻就是 fake 对 fake）。
本域冻的是**它的三态语义**（`true`/`false`/`null`）以及三态怎么流进
`choose_mechanism` / `plan_install` / `describe` 的输出；原语本身由
`acceptance/46` 在 **Windows 真机**上按三档钉（提权 / 未提权 / 拿不到）。

**一次真子进程、一次真连接、一次真写盘、一次真改注册表、一次真装服务都没有。**
生产闸门（默认关着的那两道）**不进本域契约**：重放走的永远是**注入的假件**；
"闸门关着时一次都不碰机器 + 措辞是'未执行'而不是'试过了但失败'"
由 `internal/winservice` 的哨兵单测（`assembly_test.go`）与真机验收 `acceptance/46` 单独钉。

**异常分支只冻类名**（掩码成 `<EXC>`，不带正文）：Go 的 `error` 文本本来就不该逐字对齐
Python 的异常形状；金标冻的是"这一条会**响亮报错**，而不是静默返回一个成功值"。

**敏感值一律掩码**：`_mask()` + `build()` 里的泄漏自查（掩码必须被真值喂过，
否则"掩码坏了"与"没有敏感值"长得一模一样）。
"""
from __future__ import annotations

import argparse
import contextlib
import json
import pathlib
import sys
import types

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]  # testdata/golden/<域>/regen.py → deployfix/
sys.path.insert(0, str(ROOT.parent / "python-reference"))   # `_ref`（参考实现已归档）
from _ref import ensure_on_path  # noqa: E402  （找不到会响亮回错，绝不静默）

ensure_on_path()

# ── 参考实现（**逐文件 import**，不许 `import deployfix`）──────────────────────
from deployfix import winservice as M  # noqa: E402

REAL_SYS = sys

# ── 资源表 ───────────────────────────────────────────────────────────────────
# 本域不拷任何资源文件（口径常量在 Go 侧 `constants.go`，由 `constants` 那条用例对账）。
RESOURCES: tuple = ()

# ── 记账（`calls`）────────────────────────────────────────────────────────────
CALLS: list = []
FS_FILES: dict = {}
FS_DIRS: set = set()

# ── 假件用的可变量（每条用例重设）────────────────────────────────────────────
ENVIRON: dict = {}
CWD = "/work"
PATH_HOME = "/home/tester"
WHICH: dict = {}
RUNS: dict = {}
RUN_RAISE: dict = {}
SERVICE_STATE: dict = {}
TOKEN_STATE: dict = {}
SYS_PLATFORM = "linux"
WRITE_RAISE: dict = {}
UNLINK_RAISE: dict = {}
MKDIR_RAISE: dict = {}

PYHOME = str(pathlib.Path.home())


def rec(op: str, *payload) -> None:
    """`calls` 记账宏：一条调用 = `{op: 参数}`（一个参数）或 `{op: [参数, …]}`（多个）。

    **注入面里不许直接 `CALLS.append`**：手写容易漏字段，而"哪一条没记账"是看不出来的洞。
    `calls` 是契约的一半 —— 参考实现"读机器"的**顺序与实参**逐字冻在这里。
    """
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
    """把用例里的两个占位符换成真值。

    - `<LIVE_HOME>` → 固定的 `home`（默认 `/home/tester`，与其余域口径一致，金标与机器无关）；
    - `<REAL_HOME>` → **跑 regen 这台机器**的真 home（掩码必须被真值喂过：
      掩码坏了 → `expected.json` 里出现真 home → `build()` 的敏感值自查当场抛）。
    """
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


# ── 假文件系统 ───────────────────────────────────────────────────────────────
class FakePath:
    """假 `pathlib.Path`（**读写两面**）。

    只实现参考实现在本模块真的用到的那些：`home()` / `__truediv__` / `name` / `parent` /
    `is_file` / `mkdir` / `write_text` / `unlink`。`WriteText` 的 `newline` **进 `calls`**
    （口径 2：它是用户可见字节的一部分）。
    """

    def __init__(self, value):
        self._value = str(value)

    def __str__(self):
        return self._value

    def __repr__(self):
        return "FakePath(" + repr(self._value) + ")"

    def __fspath__(self):
        return self._value

    def __eq__(self, other):
        return str(self) == str(other)

    def __hash__(self):
        return hash(self._value)

    def __lt__(self, other):
        return str(self) < str(other)

    def __truediv__(self, other):
        base = self._value
        if base.endswith("/"):
            return FakePath(base + str(other))
        return FakePath(base + "/" + str(other))

    @classmethod
    def home(cls):
        return cls(PATH_HOME)

    @property
    def name(self):
        return self._value.rsplit("/", 1)[-1]

    @property
    def parent(self):
        return FakePath(self._value.rsplit("/", 1)[0])

    def is_file(self):
        rec("is_file", self._value)
        return self._value in FS_FILES

    def mkdir(self, parents=False, exist_ok=False):
        rec("mkdir", self._value, bool(parents), bool(exist_ok))
        if self._value in MKDIR_RAISE:
            raise OSError(MKDIR_RAISE[self._value])
        FS_DIRS.add(self._value)

    def write_text(self, text, encoding="utf-8", newline=None):
        rec("write_text", self._value, str(text), newline)
        if self._value in WRITE_RAISE:
            raise OSError(WRITE_RAISE[self._value])
        FS_FILES[self._value] = str(text)

    def unlink(self, missing_ok=False):
        rec("unlink", self._value)
        if self._value in UNLINK_RAISE:
            raise OSError(UNLINK_RAISE[self._value])
        FS_FILES.pop(self._value, None)


# ── 其它假件 ─────────────────────────────────────────────────────────────────
class _FakeOS:
    """假 `os`：只 `environ` + `getcwd`（**都不记** —— 取值原语是输入）。"""

    def __init__(self, environ, cwd):
        self.environ = dict(environ)
        self._cwd = cwd

    def getcwd(self):
        return self._cwd


class _FakeSys:
    """假 `sys`：只 `platform` —— **Windows 语义要能在 Linux 上冻出来**。"""

    def __init__(self, platform):
        self.platform = platform


class _FakeShutil:
    """假 `shutil.which`（找不到回 `None`，与真实现同形）。"""

    @staticmethod
    def which(name):
        rec("which", str(name))
        return WHICH.get(str(name)) or None


class _FakeCompletedProcess:
    def __init__(self, returncode, stdout, stderr=""):
        self.returncode = returncode
        self.stdout = stdout
        self.stderr = stderr


def _fake_run_text(argv, timeout=None, **kwargs):
    """假 `deployfix.proc.run_text`：`_default_run` 唯一的下游。

    **记 `(argv, timeout)`** —— `timeout` 就是 `_default_run` 的 `timeout=120`。
    """
    argv = [str(item) for item in argv]
    rec("run_text", argv, timeout)
    key = " ".join(argv)
    if key in RUN_RAISE:
        raise OSError(RUN_RAISE[key])
    spec = RUNS.get(key) or {}
    return _FakeCompletedProcess(int(spec.get("rc") or 0), spec.get("out") or "")


def fake_runner(argv, timeout=120):
    """假 `runner`（`apply_plan` / `status` 的形参）：**记 `argv`**（没有 timeout）。"""
    argv = [str(item) for item in argv]
    rec("run", argv)
    key = " ".join(argv)
    if key in RUN_RAISE:
        raise OSError(RUN_RAISE[key])
    spec = RUNS.get(key) or {}
    return int(spec.get("rc") or 0), spec.get("out") or ""


def fake_write_file(path, content):
    """假 `write_file` 形参：**记 `(path, content)`**（不落盘）。"""
    text = str(path)
    rec("write_file", text, str(content))
    if text in WRITE_RAISE:
        raise OSError(WRITE_RAISE[text])


def fake_service_state(name):
    """假 `winhost.service_state(name)`（回一个 dict，与参考实现同形）。"""
    rec("service_state", str(name))
    return dict(SERVICE_STATE.get(str(name)) or {})


# ── 假平台原语：`ctypes`（**不记 calls**，只决定 `is_elevated` 的三态）──────────
class _FakeRef:
    def __init__(self, obj):
        self.obj = obj


class _FakeHandle:
    def __init__(self):
        self.value = 0


class _FakeDword:
    def __init__(self):
        self.value = 0


class _FakeDLL:
    def __init__(self, name, **kwargs):
        self.name = name

    def GetCurrentProcess(self):
        return 0xFFFFFFFF

    def OpenProcessToken(self, process, access, token_ref):
        if TOKEN_STATE.get("open_fails"):
            return False
        token_ref.obj.value = 1
        return True

    def GetTokenInformation(self, token, info_class, elevation_ref, size, returned_ref):
        if TOKEN_STATE.get("info_fails"):
            return False
        elevation_ref.obj.value = 1 if TOKEN_STATE.get("elevated") else 0
        returned_ref.obj.value = size
        return True

    def CloseHandle(self, handle):
        return True


_FAKE_WINTYPES = types.ModuleType("ctypes.wintypes")
_FAKE_WINTYPES.HANDLE = _FakeHandle
_FAKE_WINTYPES.DWORD = _FakeDword

_FAKE_CTYPES = types.ModuleType("ctypes")
_FAKE_CTYPES.WinDLL = lambda name, **kwargs: _FakeDLL(name, **kwargs)
_FAKE_CTYPES.byref = lambda obj: _FakeRef(obj)
_FAKE_CTYPES.sizeof = lambda obj: 4
_FAKE_CTYPES.wintypes = _FAKE_WINTYPES

_FAKE_PROC = types.ModuleType("deployfix.proc")
_FAKE_PROC.run_text = _fake_run_text

_FAKE_WINHOST = types.ModuleType("deployfix.winhost")
_FAKE_WINHOST.service_state = fake_service_state


# ── 注入 / 还原 ──────────────────────────────────────────────────────────────
_MODULE_NAMES = ("ctypes", "ctypes.wintypes", "deployfix.proc", "deployfix.winhost")

# `winservice.status()` 里写的是 `from deployfix import winhost`（**不是**模块顶层的名字）。
# 只顶 `sys.modules["deployfix.winhost"]` **不够**：`from <包> import <子模块>` 走的是
# **包对象上的属性**（属性命中就**不查** `sys.modules`）—— 只要这一趟里**别的域**先
# `import` 过真的 `deployfix.winhost`，`deployfix` 包上就留了那个属性 ⇒ `status()` 打的是
# **真** winhost（Linux 上回 `NOT_INSTALLED`）⇒ 本域金标红。
# 这正是"全量 pytest 才红、单域跑是绿的"那种顺序依赖（第七批合并轮把本域注册进 `DOMAINS`
# 之后第一次实测到；`docs/go-lessons.md` 第 47 / 151 / 163 条同族，本条进**第 216 条**）。
# ⇒ 包属性与 `sys.modules` 两项**都要顶、都要还原**（照抄 `clientshell` 域的同一条处置）。
_ABSENT = object()


def _restore_module(name, value) -> None:
    if value is None:
        REAL_SYS.modules.pop(name, None)
        return
    REAL_SYS.modules[name] = value


def _snapshot() -> dict:
    """开跑前把**这一域要顶掉的每一个模块级名字**存下来（身份比对用）。

    10 项：`M` 上的 4 个模块级名字 + `sys.modules` 里的 4 个（`ctypes` 两项）
    + `deployfix` **包上**的 `winhost` 属性（`from deployfix import winhost` 走的是它）。
    少一个，泄漏就没人看得见。
    """
    saved: dict = {}
    _put(saved, "Path", M.Path)
    _put(saved, "os", M.os)
    _put(saved, "sys", M.sys)
    _put(saved, "shutil", M.shutil)
    _put(saved, "mod_ctypes", REAL_SYS.modules.get("ctypes"))
    _put(saved, "mod_ctypes_wintypes", REAL_SYS.modules.get("ctypes.wintypes"))
    _put(saved, "mod_proc", REAL_SYS.modules.get("deployfix.proc"))
    _put(saved, "mod_winhost", REAL_SYS.modules.get("deployfix.winhost"))
    _put(saved, "pkg_winhost",
         getattr(REAL_SYS.modules["deployfix"], "winhost", _ABSENT))
    return saved


def _restore_pkg_winhost(value) -> None:
    """还 `deployfix.winhost` **包属性**：原来没有这个属性就删掉（不是塞一个 `None`）。"""
    if value is _ABSENT:
        with contextlib.suppress(AttributeError):
            delattr(REAL_SYS.modules["deployfix"], "winhost")
        return
    REAL_SYS.modules["deployfix"].winhost = value


ORIGINALS = _snapshot()


@contextlib.contextmanager
def injected(case: dict):
    global FS_FILES, FS_DIRS, ENVIRON, CWD, PATH_HOME, WHICH, RUNS, RUN_RAISE
    global SERVICE_STATE, TOKEN_STATE, SYS_PLATFORM, WRITE_RAISE, UNLINK_RAISE, MKDIR_RAISE
    saved = _snapshot()
    fs = case.get("fs") or {}
    FS_FILES = {str(k): str(v) for k, v in (fs.get("files") or {}).items()}
    FS_DIRS = {str(item) for item in (fs.get("dirs") or [])}
    ENVIRON = dict(case.get("environ") or {})
    CWD = case.get("cwd") or "/work"
    PATH_HOME = case.get("path_home") or "/home/tester"
    WHICH = dict(case.get("which") or {})
    RUNS = dict(case.get("runs") or {})
    RUN_RAISE = dict(case.get("run_raise") or {})
    SERVICE_STATE = dict(case.get("service_state") or {})
    TOKEN_STATE = dict(case.get("token") or {})
    SYS_PLATFORM = case.get("sys_platform") or "linux"
    WRITE_RAISE = dict(case.get("write_raise") or {})
    UNLINK_RAISE = dict(case.get("unlink_raise") or {})
    MKDIR_RAISE = dict(case.get("mkdir_raise") or {})

    M.Path = FakePath
    M.os = _FakeOS(ENVIRON, CWD)
    M.sys = _FakeSys(SYS_PLATFORM)
    M.shutil = _FakeShutil()
    REAL_SYS.modules["ctypes"] = _FAKE_CTYPES
    REAL_SYS.modules["ctypes.wintypes"] = _FAKE_WINTYPES
    REAL_SYS.modules["deployfix.proc"] = _FAKE_PROC
    REAL_SYS.modules["deployfix.winhost"] = _FAKE_WINHOST
    # 包属性也要顶（否则 `from deployfix import winhost` 命中真模块，见上面的长注释）。
    REAL_SYS.modules["deployfix"].winhost = _FAKE_WINHOST
    try:
        yield
    finally:
        M.Path = saved["Path"]
        M.os = saved["os"]
        M.sys = saved["sys"]
        M.shutil = saved["shutil"]
        _restore_module("ctypes", saved["mod_ctypes"])
        _restore_module("ctypes.wintypes", saved["mod_ctypes_wintypes"])
        _restore_module("deployfix.proc", saved["mod_proc"])
        _restore_module("deployfix.winhost", saved["mod_winhost"])
        _restore_pkg_winhost(saved["pkg_winhost"])
        FS_FILES = {}
        FS_DIRS = set()
        ENVIRON = {}
        CWD = "/work"
        PATH_HOME = "/home/tester"
        WHICH = {}
        RUNS = {}
        RUN_RAISE = {}
        SERVICE_STATE = {}
        TOKEN_STATE = {}
        SYS_PLATFORM = "linux"
        WRITE_RAISE = {}
        UNLINK_RAISE = {}
        MKDIR_RAISE = {}
        CALLS.clear()


def _assert_restored() -> None:
    """收尾自检：注入面必须回到开跑前的**身份**，同域全局也必须清空。

    `sys` / `os` / `shutil` / `ctypes` 这类模块级名字**pytest 自己也会用**，所以这一条是
    **同一次运行里唯一**能把矛头指向泄漏者的警报 —— **不许省，也不许为了让它变绿而放宽**。

    键集必须一致（字典静默压缩会让自检器失明）：`_snapshot()` 少登记一项，
    这里就少看见一项。
    """
    now = _snapshot()
    if set(now) != set(ORIGINALS):
        raise AssertionError("_snapshot 的键集变了："
                             + "、".join(sorted(set(now) ^ set(ORIGINALS))))
    leaked = [name for name, value in ORIGINALS.items() if now[name] is not value]
    for name, value in (("FS_FILES", FS_FILES), ("FS_DIRS", FS_DIRS),
                        ("ENVIRON", ENVIRON), ("WHICH", WHICH), ("RUNS", RUNS),
                        ("RUN_RAISE", RUN_RAISE), ("SERVICE_STATE", SERVICE_STATE),
                        ("TOKEN_STATE", TOKEN_STATE), ("WRITE_RAISE", WRITE_RAISE),
                        ("UNLINK_RAISE", UNLINK_RAISE), ("MKDIR_RAISE", MKDIR_RAISE),
                        ("CALLS", CALLS)):
        if value:
            leaked.append(name)
    if SYS_PLATFORM != "linux":
        leaked.append("SYS_PLATFORM")
    if CWD != "/work":
        leaked.append("CWD")
    if PATH_HOME != "/home/tester":
        leaked.append("PATH_HOME")
    if leaked:
        raise AssertionError("regen 没有还原这些模块级名字：" + "、".join(leaked))


# ── 逐条用例（`fn` 分派：cases.json 的 `fn` 与下面 _register 的名字**一一对应**）──
DISPATCH: dict = {}


def _register(name):
    def wrapper(fn):
        DISPATCH[name] = fn
        return fn
    return wrapper


def _platform(case):
    """`platform_name` 形参：缺 → `None`（走假 `sys.platform`）。"""
    return case.get("platform")


def _elevated(case):
    """`elevated` 形参：`true` / `false` / 缺 → `None`。"""
    return case.get("elevated")


def _plan_from_case(case):
    """从用例显式构造一个 `ServicePlan`（把 `apply_plan` 的判据与 `plan_install` 隔开）。"""
    plan = M.ServicePlan(name=case.get("plan_name", "web"),
                         command=case.get("plan_command", "cmd /c run.cmd"),
                         mechanism=case.get("mechanism", "startup-folder"),
                         reason=case.get("reason", "（用例给定）"),
                         workdir=case.get("workdir", ""))
    plan.steps = [list(step) for step in (case.get("steps") or [])]
    plan.elevated_steps = [list(step) for step in (case.get("elevated_steps") or [])]
    plan.removals = list(case.get("removals") or [])
    plan.manual = case.get("manual", "")
    plan.files = dict(case.get("files") or {})
    return plan


@_register("constants")
def _c_constants(case):
    """常量表：把这一层所有会被用户看见的口径常量逐个列出来（缺一个就是一个漂移入口）。"""
    return {
        "TASK_PREFIX": M.TASK_PREFIX,
        "MECHANISM_STARTUP": M.MECHANISM_STARTUP,
        "MECHANISM_SCHEDULED_TASK": M.MECHANISM_SCHEDULED_TASK,
        "MECHANISM_SCM": M.MECHANISM_SCM,
        "MECHANISM_NSSM": M.MECHANISM_NSSM,
        "MECHANISM_XDG_AUTOSTART": M.MECHANISM_XDG_AUTOSTART,
        "MECHANISM_SYSTEMD_USER": M.MECHANISM_SYSTEMD_USER,
        "STARTUP_EVIDENCE": M.STARTUP_EVIDENCE,
        "SC_OPTION_NOTE": M.SC_OPTION_NOTE,
    }


@_register("is_windows")
def _c_is_windows(case):
    """平台判定：`win*` / `nt` / 大小写 / 空串（回落到假 `sys.platform`）。"""
    return {"result": M.is_windows(_platform(case))}


@_register("is_elevated")
def _c_is_elevated(case):
    """token 检查的**三态**：`true` / `false` / `null`（拿不到 = 如实说不知道）。

    非 Windows 上参考实现**根本不 import ctypes**（假 ctypes 装了也没被碰到）。
    """
    return {"result": M.is_elevated()}


@_register("name_helpers")
def _c_name_helpers(case):
    """计划任务名（`DeployFix\\` 前缀）与 systemd 单元名（`deployfix-` 前缀）。"""
    name = case.get("name", "web")
    return {"task": M.task_name(name), "unit": M.unit_name(name)}


@_register("paths")
def _c_paths(case):
    """五个路径构造器：启动文件夹两档 + autostart 两档 + 用户单元（含三处环境兜底）。"""
    name = case.get("name", "web")
    home = case.get("home")
    xdg = case.get("xdg_config")
    appdata = case.get("appdata")
    return {
        "startup_dir": str(M.startup_dir(appdata=appdata)),
        "startup_entry": str(M.startup_entry_path(name, appdata=appdata)),
        "autostart_dir": str(M.autostart_dir(home=home, xdg_config=xdg)),
        "autostart_entry": str(M.autostart_entry_path(name, home=home, xdg_config=xdg)),
        "user_unit": str(M.user_unit_path(name, home=home)),
    }


@_register("texts")
def _c_texts(case):
    """三个正文：启动文件夹 `.cmd`（CRLF）/ XDG `.desktop`（LF）/ systemd 用户单元（LF）。"""
    name = case.get("name", "web")
    command = case.get("command", "cmd /c run.cmd")
    workdir = case.get("workdir", "")
    description = case.get("description", "")
    return {
        "script": M.startup_entry_script(name=name, command=command, workdir=workdir),
        "desktop": M.desktop_entry(name=name, command=command, workdir=workdir,
                                   description=description),
        "unit": M.systemd_user_unit(name=name, command=command, workdir=workdir,
                                    description=description),
    }


@_register("join")
def _c_join(case):
    """给人看的命令行拼装（含空格的段加引号；已经带引号的不再加）。"""
    return {"result": M._join(case.get("argv") or [])}


@_register("nssm_available")
def _c_nssm_available(case):
    """`nssm_available()`：走假 `shutil.which`。"""
    return {"result": M.nssm_available()}


@_register("choose_mechanism")
def _c_choose_mechanism(case):
    """机制选择 → `(mechanism, 理由)`：六档 `prefer` + 一格"不认识的机制"。"""
    mechanism, reason = M.choose_mechanism(platform_name=_platform(case),
                                           elevated=_elevated(case),
                                           prefer=case.get("prefer", ""))
    return {"mechanism": mechanism, "reason": reason}


@_register("split_first")
def _c_split_first(case):
    """`_split_first`（`shlex.split(posix=False)`）：引号保留、反斜杠不是转义、不配对整个回。"""
    return {"result": M._split_first(case.get("command", ""))}


@_register("plan_install")
def _c_plan_install(case):
    """`plan_install` 的全貌：`to_dict` + `display` + `ok` + `requires_elevation`。"""
    plan = M.plan_install(str(case.get("name", "web")),
                          str(case.get("command", "cmd /c run.cmd")),
                          workdir=case.get("workdir", ""),
                          platform_name=_platform(case),
                          elevated=_elevated(case),
                          prefer=case.get("prefer", ""),
                          description=case.get("description", ""))
    return {"plan": plan.to_dict(), "display": plan.display(), "ok": plan.ok,
            "requires_elevation": plan.requires_elevation}


@_register("plan_uninstall")
def _c_plan_uninstall(case):
    """`plan_uninstall` 的全貌（Windows 三支提权命令 / POSIX 自动清两处）。"""
    plan = M.plan_uninstall(str(case.get("name", "web")),
                            platform_name=_platform(case),
                            elevated=_elevated(case),
                            mechanism=case.get("mechanism", ""))
    return {"plan": plan.to_dict(), "display": plan.display(), "ok": plan.ok,
            "requires_elevation": plan.requires_elevation}


@_register("apply_plan")
def _c_apply_plan(case):
    """`apply_plan`：**提权步骤永不代跑**（只进 `blocked`）+ 写盘两步 + removals + 失败即停。"""
    plan = _plan_from_case(case)
    runner = fake_runner if case.get("runner", "fake") == "fake" else None
    write_file = fake_write_file if case.get("write_file", "default") == "fake" else None
    result = M.apply_plan(plan, runner=runner, write_file=write_file,
                          dry_run=bool(case.get("dry_run")),
                          elevated=_elevated(case))
    return {"result": result.to_dict(), "display": result.display()}


@_register("status")
def _c_status(case):
    """`status`（只读）：Windows 三格 / POSIX 两格。"""
    runner = fake_runner if case.get("runner", "fake") == "fake" else None
    return {"result": M.status(str(case.get("name", "web")),
                               platform_name=_platform(case), runner=runner)}


@_register("describe")
def _c_describe(case):
    """`describe`：三态 `elevated` + 机制理由 + `tools` 四个查找的次序 + `user_scope_dir`。"""
    return {"result": M.describe(platform_name=_platform(case))}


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
        "note": "由 regen.py 跑参考实现（逐文件 `winservice.py` 544 行）生成；"
                "注入面：假 `Path`（读写两面）/ 假 `os`（environ+cwd，不记）/ 假 `sys`（platform）/"
                "假 `shutil.which` / 假 `deployfix.proc.run_text` / 假 `deployfix.winhost.service_state` / "
                "假 `ctypes`（三态 token，不记）/ 假 runner / 假 writer。"
                "**一次真子进程、一次真连接、一次真写盘、一次真改注册表都没有**。"
                "异常分支只冻类名（掩码成 `<EXC>`）。敏感值已掩码，**不要手改**",
        "cases": out,
    }


def render(expected: dict) -> str:
    return json.dumps(expected, ensure_ascii=False, indent=2, sort_keys=True) + "\n"


def copy_resources(res_dir: pathlib.Path) -> None:
    """把真实资源文件拷到 Go 侧的包目录（`--res-dir` 的**推算默认值**就是包目录）。"""
    if not RESOURCES:
        return
    res_dir.mkdir(parents=True, exist_ok=True)
    for name in RESOURCES:
        source = pathlib.Path(M.__file__).with_name(name)
        (res_dir / name).write_text(source.read_text(encoding="utf-8"), encoding="utf-8")


def artifacts(cases: dict, *, out_dir: pathlib.Path | None = None) -> dict:
    target = pathlib.Path(out_dir) if out_dir else HERE
    return {target / "expected.json": render(build(cases))}


def _require_reference() -> None:
    """**默认红的闸门**：参考实现还没 import 就退出。

    防止"填了一半就去生成金标"——那样会得到一个看起来正常的空/错金标。
    """
    if M is None:
        raise SystemExit("【必须填】参考实现尚未 import：见 regen.py 文件头与 import 段")


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--out-dir", default=str(HERE))
    ap.add_argument("--res-dir", default="", help="资源表输出目录（缺省推算到 Go 包目录）")
    ap.add_argument("--check", action="store_true")
    opts = ap.parse_args()

    _require_reference()
    res_dir = pathlib.Path(opts.res_dir) if opts.res_dir else (ROOT / "internal/winservice")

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
