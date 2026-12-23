r"""`winsetup/*` 金标的参考侧生成器（P4 第七块）。

用法（**在 ext4 沙盒里跑**，输出写回 D: 权威副本）：

    # 一致性检查（内循环最常用 —— 走 inner.sh；别手敲 uv run：那会去校验/同步依赖）
    bash /mnt/d/.new_project/_scratch/inner.sh regen winsetup

    # 重新生成（改完 cases.json 或参考实现之后）
    bash /mnt/d/.new_project/_scratch/inner.sh regen winsetup \
        --out-dir /mnt/d/.new_project/deployfix/testdata/golden/winsetup

Go 侧对位的包是 `internal/install/win`：守卫在 `assembly_test.go`，重放在
`setup_golden_test.go`（`winFake` 复用 `golden_test.go` 里那一份）。

**为什么单开一个域（不并进 `wininstall`）**：拆域判据是**假件面**（§10.4）。
`wininstall`（P4 第五块，91 例）的假件面是"安装器本体"——文件系统 / zip / 注册表 /
子进程 / `client_installer` / `docker_setup`；本域（P4 第七块）冻的是**入口编排**，
它多出四样 `wininstall` 根本没有的东西：**标准输入（`sys.stdin.isatty`）/ 标准输出
（`sys.stdout`）/ 父控制台原语（`ctypes` 的 `AttachConsole`）/ 图形界面模块
（`win_setup_gui`）**。并进去会让那 91 例都背上"stdin 该不该是终端"这种与它们无关的输入。

**这一层冻的是什么**（判据 | 参考实现 | 冻住的是）：

| 判据 | 参考实现 | 冻住的是 |
|---|---|---|
| 父控制台 | `win_setup.attach_parent_console` | 两条短路的**次序**（非 Windows → 已经有输出通道就别动它）+ 平台原语那一次调用 |
| 入口编排 | `win_setup.main` | **五个分支的次序与条件**：向导（`not silent and not uninstall and stdin.isatty()`）→ 预演（`dry_run and not uninstall and not gui`）→ 卸载 → 内嵌产物（缺 ⇒ **退出码 2**）→ GUI（`not silent and not console`）→ 控制台安装 |
| 退出码 | 同上 | `0` 成功/取消、`1` 失败、`2` 产物缺失 —— winget 与脚本按它判成败 |
| 结果 JSON | `main` 里五次 `_write_result` | 每一档写的是**哪一份** payload（`cancelled` / `dry-run` / `uninstall + result` / `payload missing` / 界面那份）、以及 `--json` 覆盖环境变量 |
| 向导的**调用** | `interactive_wizard(args, say=…)` | 走的是**真实现**（`wininstall` 域已逐字冻过它）；本域冻的是"main 什么时候调它、拿回来的三个键怎么并回 args" |
| 界面的**决定** | `win_setup_gui.gui_available` / `run_gui` | `--gui` ⇒ **跳过可用性检查**；不可用 ⇒ 退回控制台；`--gui` 起不来 ⇒ **响亮**（不静默退到控制台）；`docker_plan` 是**实参求值**、在起界面之前 |
| 安装编排的**调用** | `main` 里那一句 `perform_install(...)` | 形参（`root` / `shortcut` / `docker` / `dry_run`）与**次序**（在"安装包：… MB"那一行之后） |

**注入面**（每一条都是"读机器 / 走界面 / 调下层"）：

| 参考实现里的名字 | 换成 |
|---|---|
| `win_setup.Path` | 假 `Path`（`name` / `stat` / `is_file` / `glob` / `write_text` / `mkdir` / `parent`） |
| `win_setup.os` | 假 `os`（`name` + `environ`；其余属性转发真 `os`） |
| `win_setup.sys` | 假 `sys`（`_MEIPASS` / `stdin.isatty()` / `stdout`；其余转发真 `sys`） |
| `sys.modules["ctypes"]` | 假 `ctypes`（只一个 `windll.kernel32.AttachConsole`，**记一次调用**） |
| `builtins.open` | 只在 `CONOUT$` 上折成假句柄 —— 参考实现接回控制台那一句要它（**不记账**） |
| `builtins.input` | 假 `input`（记 `ask` + 按用例给答案；答案用完抛 `EOFError`） |
| `sys.modules["winreg"]` | 假 winreg（`OpenKey` / `DeleteKeyEx` 只记账）—— 卸载时那句 `unregister_arp()` 要它 |
| `sys.modules["zipfile"]` | 假 `ZipFile`（**只记条目名**，判"里面有没有 `DeployFix.exe`"） |
| `sys.modules["deployfix.client_installer"]` | 假模块（`default_root` / `uninstall` 只记账）—— **不碰真安装器** |
| `sys.modules["deployfix.docker_setup"]` | 假模块（`plan_docker`）—— **绝不真去装 Docker**（D4） |
| `sys.modules["deployfix.win_setup_gui"]` | 假模块（`gui_available` / `run_gui`）—— **绝不开窗口** |
| `sys.modules["deployfix.ui.console_safe"]` | 假模块（`safe_print` 记账 / `harden_streams` 空操作） |
| `win_setup.perform_install` | **记录形参的假件**（返回用例声明的 dict）—— 判据只有一份（`wininstall` 域 91 例） |

**一次真子进程、一次真连接、一次真写盘、一次真改注册表、一次真开窗口都没有。**
生产闸门（写盘 / 注册表 / 子进程三道，默认关着）**不进本域契约**：重放走的永远是注入的假件；
"闸门关着时一次都不碰机器"由 `internal/install/win` 的守卫单测（`assembly_test.go`）与
真机验收 `acceptance/49` 单独钉。

**五条记账口径（写在这里，Go 侧假件逐条对齐）**：

1. **取值原语不进 `calls`**：`Environ` / `OSName` / `HomeDir` / `EmbeddedBase` /
   `StdinIsTTY` / `StdoutPresent` 是**输入**（由 `cases.json` 的 `env` / `machine` 喂），
   契约由**结果**证明。
2. **平台原语内部的动作不进 `calls`**：`AttachConsole` 那一次**调用**进 calls（`attach_console`），
   但"重开 `CONOUT$`"是它内部的事（与 `wininstall` 域把 `winreg.KEY_WRITE` 之类的访问级别
   排除在契约外同一条口径）。
3. **`harden_streams` 不记**：它在 Go 版**不存在**（登记在 `NotNeededModules`）——
   两侧都不记，`calls` 才逐条对得上（见下面"有意差异"第一条）。
4. **`say` 一条一行**：两侧的 `safe_print` / `say` 都是"一次调用 = 一条 `{"say": <文本>}`"。
5. **`run_gui` 的 `installer=` 只记 `"<callable>"`**：那是一个**函数对象**（`perform_install`
   本身），不是数据；"它到底是不是同一份实现"由 Go 侧 `assembly_test.go` 的结构断言与
   真机 `acceptance/49` 钉，不塞进金标（塞进去就是 fake 对 fake）。

**两条有意差异（金标里不出现它们，各由谁断言写在括号里）**：

- **`harden_streams()` 在 Go 版没有对位**（CPython 的 `reconfigure(errors="replace")`）：
  两侧都不记，Go 侧登记在 `notmigrated.go` 的 `NotNeededModules`。
  （断言：`internal/install/win/assembly_test.go` 的 `TestNotMigratedAndNotNeededAreLoud`。）
- **`界面诊断：` 那一行**：参考实现打 `str(outcome.get("gui") or {})`，即 **Python 的 dict repr**；
  Go 侧 `pyFmt` 对 dict 回 `<dict>`。所以**金标只用字符串形态的 `gui` 字段**（喂一个真 dict
  就等于在冻 Python 的 repr 形状，那是 `ui/*` 与 pyvalue 那一轮的事）。
  （断言：真机 `acceptance/49` 的 ③.3 —— 它拿一个 dict 形态的界面结果，断言打出的是 `<dict>`。）

**异常分支只冻类名**（掩码成 `<EXC>`，不带正文）：Go 的 `error` 文本本来就不该逐字对齐
Python 的异常形状。

**敏感值一律掩码**：`_mask()` + `build()` 里的泄漏自查（掩码必须被真值喂过，
否则"掩码坏了"与"没有敏感值"长得一模一样）；`cases.json` 里用 `<LIVE_HOME>` 占位。
"""
from __future__ import annotations

import argparse
import builtins
import contextlib
import json
import os as real_os
import pathlib
import sys
import zipfile as real_zipfile

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]  # testdata/golden/<域>/regen.py → deployfix/
sys.path.insert(0, str(ROOT.parent / "python-reference"))   # `_ref`（参考实现已归档）
from _ref import ensure_on_path  # noqa: E402  （找不到会响亮回错，绝不静默）

ensure_on_path()

# ── 参考实现（**逐文件 import**，不许 `import deployfix`）──────────────────────
import deployfix as PKG  # noqa: E402
from deployfix import win_setup as WS  # noqa: E402

# ── 资源表（这一域没有真资源文件要拷）────────────────────────────────────────
RESOURCES: tuple = ()

# ── 记账（`calls`）────────────────────────────────────────────────────────────
CALLS: list = []
PYHOME = str(pathlib.Path.home())

# 虚拟机器状态（每一条用例重装一次）
FS_FILES: dict = {}
FS_GLOB: dict = {}
ZIPS: dict = {}
MACHINE = {"osname": "posix", "home": PYHOME, "embed": "/app/meipass",
           "stdin_tty": False, "stdout_present": True, "attach_ok": True}
ENVIRON: dict = {}
CLIENT: dict = {}
DOCKER: dict = {}
GUI: dict = {}
PERFORM: dict = {}
ASKS: list = []

_ABSENT = object()

_MODULE_KEYS = (
    ("mod_winreg", "winreg"),
    ("mod_zipfile", "zipfile"),
    # ⚠ `ctypes` **必须**在这张表里（v0.56.57 修的漏项）：`_install()` 会把它顶成 `_FakeCtypes`，
    # 而这张表是**唯一的还原清单** —— 漏了它就等于把这个假模块留在 `sys.modules` 里给后面所有
    # 用例用。真红现场：全量里 `test_go_golden` 跑完本域之后，`test_kb_modes` 的
    # `test_vector_mode_when_deps_present` 红成
    # `ImportError: cannot import name 'c_double' from '_FakeCtypes'`
    # （`import chromadb` → opentelemetry → `from ctypes import c_double`）。
    # `_snapshot()` 的 docstring 本来就写着"这一域要顶掉的**每一个**名字" —— 这是漏项，不是设计。
    ("mod_ctypes", "ctypes"),
    ("mod_client_installer", "deployfix.client_installer"),
    ("mod_docker_setup", "deployfix.docker_setup"),
    ("mod_win_setup_gui", "deployfix.win_setup_gui"),
    ("mod_console_safe", "deployfix.ui.console_safe"),
)
_ATTR_KEYS = (
    ("attr_client_installer", "client_installer"),
    ("attr_docker_setup", "docker_setup"),
    ("attr_win_setup_gui", "win_setup_gui"),
    ("attr_console_safe", "console_safe"),
)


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
    """把用例里的两个占位符换成真值（与 `wininstall` 域同一口径）。"""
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
    text = str(value)
    if not text:
        return "."
    rooted = text.startswith("/")
    parts = [item for item in text.split("/") if item not in ("", ".")]
    if rooted:
        return "/" + "/".join(parts)
    return "/".join(parts) if parts else "."


def _parent(value: str) -> str:
    text = _norm(value)
    if text in ("/", "."):
        return text
    parts = text.split("/")
    if len(parts) <= 1:
        return "."
    head = "/".join(parts[:-1])
    return head if head else "/"


class _Stat:
    def __init__(self, size: int):
        self.st_size = size


class FakePath:
    def __init__(self, value):
        self._value = _norm(value)

    def __str__(self):
        return self._value

    def __fspath__(self):
        return self._value

    def __eq__(self, other):
        return str(self) == str(other)

    def __hash__(self):
        return hash(self._value)

    @property
    def name(self):
        text = self._value
        if text in ("/", "."):
            return ""
        return text.rsplit("/", 1)[-1]

    @property
    def parent(self):
        return FakePath(_parent(self._value))

    def resolve(self):
        """`Path(p).resolve()` —— **只在 `payload_zip` 的"默认参数求值"里被碰到**。

        参考实现那一行是 `getattr(sys, "_MEIPASS", Path(__file__).resolve().parent)`
        —— Python **先把默认值算出来再传给 `getattr`**（`_MEIPASS` 在不在都一样）。
        所以这条缝必须存在，否则假件上会抛 `AttributeError`（`wininstall` 域实测抓到过：
        整组用例全变成 `{"error": "<EXC>"}`，而且 `calls` 是空的 —— 因为它在第一次
        `glob` 之前就炸了）。

        **不记账**：那个默认值在所有用例里都不会被用到（用例总给 `_MEIPASS`）。
        """
        return self

    def is_file(self):
        rec("is_file", self._value)
        return self._value in FS_FILES

    def stat(self):
        rec("stat", self._value)
        if self._value in FS_FILES:
            return _Stat(len(FS_FILES[self._value].encode("utf-8")))
        raise FileNotFoundError(2, "No such file or directory")

    def write_text(self, text, encoding="utf-8", newline=None):
        text = str(text)
        if newline == "\r\n":
            text = text.replace("\n", "\r\n")
        rec("write_text", self._value, text)
        FS_FILES[self._value] = text

    def mkdir(self, parents=False, exist_ok=False):
        rec("mkdir", self._value, bool(parents), bool(exist_ok))

    def glob(self, pattern):
        rec("glob", self._value, str(pattern))
        return [FakePath(item) for item in sorted(FS_GLOB.get((self._value, str(pattern)), []))]


# ── 假 os / sys（**sys 是本域独有的面**）────────────────────────────────────
class _FakeOS:
    def __init__(self):
        self.environ = ENVIRON
        self.name = MACHINE["osname"]

    def __getattr__(self, item):
        return getattr(real_os, item)


class _FakeStdin:
    def isatty(self):
        return bool(MACHINE["stdin_tty"])


class _FakeStdout:
    """`stdout` 的占位（只要**不是 None** 就够 —— `attach_parent_console` 只判这个）。"""


class _FakeSys:
    def __init__(self):
        self._MEIPASS = MACHINE["embed"]
        self.stdin = _FakeStdin()
        self.stdout = _FakeStdout() if MACHINE["stdout_present"] else None

    def __getattr__(self, item):
        return getattr(sys, item)


# ── 假 ctypes（**只有 AttachConsole 一个原语**）──────────────────────────────
class _FakeKernel32:
    @staticmethod
    def AttachConsole(_flag):
        rec("attach_console", True)
        return 1 if MACHINE["attach_ok"] else 0


class _FakeWindll:
    kernel32 = _FakeKernel32


class _FakeCtypes:
    windll = _FakeWindll


class _ConsoleStream:
    """`open("CONOUT$", "w", …)` 的假句柄：**不记账**（口径 ②）。"""

    def write(self, _text):
        return 0

    def flush(self):
        return None


_REAL_OPEN = builtins.open


def _fake_open(file, *args, **kwargs):
    if str(file) == "CONOUT$":
        return _ConsoleStream()
    return _REAL_OPEN(file, *args, **kwargs)


# ── 假 zipfile / winreg ─────────────────────────────────────────────────────
class _ZipHandle:
    def __enter__(self):
        return self

    def __exit__(self, *_exc):
        return False


class _FakeZipFile(_ZipHandle):
    def __init__(self, path, *args, **kwargs):
        self._path = _norm(path)
        if self._path not in ZIPS:
            raise FileNotFoundError(2, "No such file or directory")

    def namelist(self):
        rec("zip", self._path)
        return list(ZIPS[self._path]["names"])


class _FakeZipfile:
    ZipFile = _FakeZipFile
    BadZipFile = real_zipfile.BadZipFile
    LargeZipFile = real_zipfile.LargeZipFile


class _RegistryKeyHandle:
    def __init__(self, hive: str, key: str):
        self.hive = hive
        self.key = key

    def __enter__(self):
        return self

    def __exit__(self, *_exc):
        return False


class _FakeWinreg:
    HKEY_CURRENT_USER = "HKEY_CURRENT_USER"
    KEY_ALL_ACCESS = 0xF003F
    REG_SZ = "REG_SZ"
    REG_DWORD = "REG_DWORD"

    @staticmethod
    def OpenKey(hive, key, reserved=0, access=0):
        return _RegistryKeyHandle(str(hive), str(key))

    @staticmethod
    def DeleteKeyEx(handle, sub=""):
        rec("delete_registry_key", handle.hive, handle.key)


# ── 假 deployfix.* 四件（**薄转发面，绝不碰真实现**）────────────────────────
class _FakeClientInstaller:
    @staticmethod
    def default_root(platform_name=None, *, environ=None):
        rec("client_default_root", None if platform_name is None else str(platform_name))
        return FakePath(CLIENT.get("default_root") or "/home/tester/AppData/Local/DeployFix")

    @staticmethod
    def uninstall(root=None, *, purge=False, say=None, environ=None):
        rec("client_uninstall", None if root is None else str(root), bool(purge), "<callable>")
        error = CLIENT.get("uninstall_error")
        if error:
            raise RuntimeError(error)
        return dict(CLIENT.get("uninstall") or {"removed": True})


class _FakeDockerSetup:
    @staticmethod
    def plan_docker():
        rec("docker_plan", True)
        error = DOCKER.get("plan_error")
        if error:
            raise RuntimeError(error)
        return dict(DOCKER.get("plan") or {"kind": "ready", "message": "已就绪", "blocked": False})


class _FakeWinSetupGUI:
    @staticmethod
    def gui_available():
        rec("gui_available", True)
        error = GUI.get("available_error")
        if error:
            raise RuntimeError(error)
        return bool(GUI.get("available", True))

    @staticmethod
    def run_gui(payload, *, defaults=None, dry_run=False, docker_plan=None,
                installer=None, diag_path=""):
        rec("run_gui", str(payload), jsonable(defaults or {}), bool(dry_run),
            jsonable(docker_plan or {}), "<callable>", str(diag_path))
        error = GUI.get("run_error")
        if error:
            raise RuntimeError(error)
        return dict(GUI.get("run") or {"ok": True, "action": "install", "gui": ""})


class _FakeConsoleSafe:
    @staticmethod
    def harden_streams():
        # **不记账**（口径 ③）：Go 版没有这一步（登记在 `NotNeededModules`）。
        return []

    @staticmethod
    def safe_print(*objects, **kwargs):
        rec("say", " ".join(str(item) for item in objects))


def _fake_input(prompt=""):
    rec("ask", str(prompt))
    if not ASKS:
        raise EOFError()
    return ASKS.pop(0)


def _fake_perform_install(payload, *, root="", shortcut=False, docker="",
                          dry_run=False, say=None, progress=None):
    rec("perform_install", str(payload), str(root), bool(shortcut), str(docker), bool(dry_run))
    error = PERFORM.get("error")
    if error:
        raise RuntimeError(error)
    return dict(PERFORM.get("result") or {"action": "install", "ok": True})


# ── 注入 / 还原 ──────────────────────────────────────────────────────────────
def _snapshot() -> dict:
    """开跑前把**这一域要顶掉的每一个名字与 sys.modules 条目**存下来（身份比对用）。"""
    saved: dict = {}
    _put(saved, "WS_Path", WS.Path)
    _put(saved, "WS_os", WS.os)
    _put(saved, "WS_sys", WS.sys)
    _put(saved, "WS_perform_install", WS.perform_install)
    _put(saved, "builtins_input", builtins.input)
    _put(saved, "builtins_open", builtins.open)
    for key, name in _MODULE_KEYS:
        _put(saved, key, sys.modules.get(name, _ABSENT))
    for key, attr in _ATTR_KEYS:
        _put(saved, key, _attr_of(attr))
    return saved


def _attr_of(attr: str):
    """`console_safe` 那一格挂在 `deployfix.ui` 上，其余挂在 `deployfix` 上。"""
    if attr == "console_safe":
        ui = sys.modules.get("deployfix.ui")
        return _ABSENT if ui is None else getattr(ui, attr, _ABSENT)
    return getattr(PKG, attr, _ABSENT)


def _set_attr(attr: str, value) -> None:
    if attr == "console_safe":
        ui = sys.modules.get("deployfix.ui")
        if ui is not None:
            setattr(ui, attr, value)
        return
    setattr(PKG, attr, value)


def _del_attr(attr: str) -> None:
    if attr == "console_safe":
        ui = sys.modules.get("deployfix.ui")
        if ui is not None:
            with contextlib.suppress(AttributeError):
                delattr(ui, attr)
        return
    with contextlib.suppress(AttributeError):
        delattr(PKG, attr)


ORIGINALS = _snapshot()


@contextlib.contextmanager
def injected(case: dict):
    global FS_FILES, FS_GLOB, ZIPS, MACHINE, ENVIRON, CLIENT, DOCKER, GUI, PERFORM, ASKS
    saved = _snapshot()
    fs = case.get("fs") or {}
    FS_FILES = {str(k): str(v) for k, v in (fs.get("files") or {}).items()}
    FS_GLOB = {(str(item[0]), str(item[1])): [str(x) for x in (item[2] or [])]
               for item in (fs.get("glob") or [])}
    ZIPS = {str(k): {"names": [str(x) for x in (v.get("names") or [])]}
            for k, v in (case.get("zips") or {}).items()}
    machine = case.get("machine") or {}
    MACHINE = {"osname": str(machine.get("osname") or "posix"),
               "home": str(machine.get("home") or "/home/tester"),
               "embed": str(machine.get("embed") or "/app/meipass"),
               "stdin_tty": bool(machine.get("stdin_tty")),
               "stdout_present": bool(machine.get("stdout_present", True)),
               "attach_ok": bool(machine.get("attach_ok", True))}
    ENVIRON = dict(case.get("env") or {})
    CLIENT = dict(case.get("client") or {})
    DOCKER = dict(case.get("docker") or {})
    GUI = dict(case.get("gui") or {})
    PERFORM = dict(case.get("perform") or {})
    ASKS = list(case.get("ask") or [])

    WS.Path = FakePath
    WS.os = _FakeOS()
    WS.sys = _FakeSys()
    WS.perform_install = _fake_perform_install
    builtins.input = _fake_input
    builtins.open = _fake_open
    sys.modules["winreg"] = _FakeWinreg
    sys.modules["zipfile"] = _FakeZipfile
    sys.modules["ctypes"] = _FakeCtypes
    sys.modules["deployfix.client_installer"] = _FakeClientInstaller
    sys.modules["deployfix.docker_setup"] = _FakeDockerSetup
    sys.modules["deployfix.win_setup_gui"] = _FakeWinSetupGUI
    sys.modules["deployfix.ui.console_safe"] = _FakeConsoleSafe
    _set_attr("client_installer", _FakeClientInstaller)
    _set_attr("docker_setup", _FakeDockerSetup)
    _set_attr("win_setup_gui", _FakeWinSetupGUI)
    _set_attr("console_safe", _FakeConsoleSafe)
    try:
        yield
    finally:
        WS.Path = saved["WS_Path"]
        WS.os = saved["WS_os"]
        WS.sys = saved["WS_sys"]
        WS.perform_install = saved["WS_perform_install"]
        builtins.input = saved["builtins_input"]
        builtins.open = saved["builtins_open"]
        for key, name in _MODULE_KEYS:
            value = saved[key]
            if value is _ABSENT:
                sys.modules.pop(name, None)
            else:
                sys.modules[name] = value
        for key, attr in _ATTR_KEYS:
            value = saved[key]
            if value is _ABSENT:
                _del_attr(attr)
            else:
                _set_attr(attr, value)
        FS_FILES = {}
        FS_GLOB = {}
        ZIPS = {}
        MACHINE = {"osname": "posix", "home": PYHOME, "embed": "/app/meipass",
                   "stdin_tty": False, "stdout_present": True, "attach_ok": True}
        ENVIRON = {}
        CLIENT = {}
        DOCKER = {}
        GUI = {}
        PERFORM = {}
        ASKS = []
        CALLS.clear()


def _assert_restored() -> None:
    """收尾自检：注入面必须回到开跑前的**身份**，同域全局也必须清空。"""
    now = _snapshot()
    if set(now) != set(ORIGINALS):
        raise AssertionError("_snapshot 的键集变了："
                             + "、".join(sorted(set(now) ^ set(ORIGINALS))))
    leaked = [name for name, value in ORIGINALS.items() if now[name] is not value]
    for name, value in (("FS_FILES", FS_FILES), ("FS_GLOB", FS_GLOB), ("CALLS", CALLS),
                        ("ZIPS", ZIPS), ("ENVIRON", ENVIRON), ("CLIENT", CLIENT),
                        ("DOCKER", DOCKER), ("GUI", GUI), ("PERFORM", PERFORM),
                        ("ASKS", ASKS)):
        if value:
            leaked.append(name)
    if leaked:
        raise AssertionError("regen 没有还原这些模块级名字：" + "、".join(leaked))


# ── 逐条用例（`fn` 分派：cases.json 的 `fn` 与下面 _register 的名字**一一对应**）──
DISPATCH: dict = {}


def _register(name):
    def wrapper(fn):
        DISPATCH[name] = fn
        return fn
    return wrapper


@_register("attach_parent_console")
def _c_attach_parent_console(case):
    return {"ok": bool(WS.attach_parent_console())}


@_register("main")
def _c_main(case):
    return WS.main([str(item) for item in (case.get("argv") or [])])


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


def selfcheck(cases: dict) -> None:
    """`cases` id ↔ `expected` 键**逐个相等且唯一**（生成前自核，别等守卫来发现）。"""
    ids = [str(item.get("id") or "") for item in cases.get("cases", [])]
    if not ids or any(not item for item in ids):
        raise AssertionError("cases.json 里有空 id")
    if len(set(ids)) != len(ids):
        duplicated = sorted({item for item in ids if ids.count(item) > 1})
        raise AssertionError("cases.json 里有重复 id：" + "、".join(duplicated))
    fns = sorted({str(item.get("fn") or "") for item in cases.get("cases", [])})
    known = sorted(DISPATCH)
    unknown = [item for item in fns if item not in known]
    if unknown:
        raise AssertionError("cases.json 用了没注册的 fn：" + "、".join(unknown))


def build(cases: dict) -> dict:
    selfcheck(cases)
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
    if set(out) != {str(item["id"]) for item in cases.get("cases", [])}:
        raise AssertionError("expected 的键与 cases 的 id 不是逐个相等")
    return {
        "note": "由 regen.py 跑参考实现（`win_setup.py` 628 行的**入口面**：`main` + "
                "`attach_parent_console`）生成；注入面：假 Path（读写两面）/ 假 os+sys（含 "
                "stdin/stdout）/ 假 ctypes（AttachConsole）/ 假 builtins.input / 假 winreg / "
                "假 zipfile / 假 client_installer / 假 docker_setup / 假 win_setup_gui / "
                "假 ui.console_safe / **记录形参的假 perform_install**。"
                "**一次真子进程、一次真连接、一次真写盘、一次真改注册表、一次真开窗口都没有**。"
                "异常分支只冻类名（掩码成 `<EXC>`）。敏感值已掩码，**不要手改**",
        "cases": out,
    }


def render(expected: dict) -> str:
    return json.dumps(expected, ensure_ascii=False, indent=2, sort_keys=True) + "\n"


def copy_resources(res_dir: pathlib.Path) -> None:
    if not RESOURCES:
        return
    res_dir.mkdir(parents=True, exist_ok=True)
    for name in RESOURCES:
        source = pathlib.Path(WS.__file__).with_name(name)
        (res_dir / name).write_text(source.read_text(encoding="utf-8"), encoding="utf-8")


def artifacts(cases: dict, *, out_dir: pathlib.Path | None = None) -> dict:
    target = pathlib.Path(out_dir) if out_dir else HERE
    return {target / "expected.json": render(build(cases))}


def _require_reference() -> None:
    if not hasattr(WS, "main") or not hasattr(WS, "attach_parent_console"):
        raise SystemExit("【必须填】参考实现尚未 import：见 regen.py 文件头与 import 段")


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--out-dir", default=str(HERE))
    ap.add_argument("--res-dir", default="", help="资源表输出目录（本域没有资源表）")
    ap.add_argument("--check", action="store_true")
    opts = ap.parse_args()

    _require_reference()
    res_dir = pathlib.Path(opts.res_dir) if opts.res_dir else (ROOT / "internal/install/win")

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
    print(f"已写 expected.json：cases {len(expected['cases'])} 条")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
