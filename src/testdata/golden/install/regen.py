r"""`install` 金标的参考侧生成器（P4 第三块）。

用法（**在 ext4 沙盒里跑**，输出写回 D: 权威副本）：

    # 一致性检查（内循环最常用 —— 走 inner.sh；别手敲 uv run：那会去校验/同步依赖）
    bash /mnt/d/.new_project/_scratch/inner.sh regen install

    # 重新生成（改完 cases.json 或参考实现之后）
    bash /mnt/d/.new_project/_scratch/inner.sh regen install \
        --out-dir /mnt/d/.new_project/deployfix/testdata/golden/install

Go 侧对位的包是 `internal/install`：守卫在 `assembly_test.go`，重放在 `golden_test.go`。

**这一层冻的是什么**（判据 | 参考实现 | 冻住的是）：

| 判据 | 参考实现 | 冻住的是 |
|---|---|---|
| 路径与护栏 | `installer.default_root/data_root/_check_root_allowed`、`client_installer` 同名三个 | 安装到哪（平台分支 / 环境变量覆盖）、数据目录、**拒装系统目录**与"根过浅"（两份名单的差异 + 归一差异） |
| 源定位与解包 | `find_payload` / `_locate_exe` / `extract_zip` | 三种源形态（zip / 产物根 / 外层 `dist/`）、**非法路径拒收**、`external_attr` 权限位还原 |
| 安装与回滚 | `installer.install` / `client_installer.install` | `install.json` 的**键序与字节**、启动器/README/卸载脚本文本、`say` 进度文案、**装后自检失败必须回滚** |
| 让位替换 | `client_installer.install(keep_root=…)` + `_install_files` | 默认"整根清掉"会连 `app.old-*` 一起删（更新器的备份活不过 install）；`keep_root` 前置条件与清单**跳过** `app.old-*`/`.update/` |
| 清单与状态 | `_hash_files` / `_sha256` / `_iter_files` / `read_manifest` / `status` | 逐文件 sha256、**记账次序**（engine 交错、client 先物化）、清单容错（client 容忍 BOM / engine 不容忍） |
| 校验 | `verify_install`（两份）/ `_run_clean` / `_looks_like_templates` / `_installed_version` / `find_runtime` | **干净环境**（env 白名单逐字）、两条自检命令、模板自检的 JSON 形状、版本号正则取最后一段 |
| 卸载 | `uninstall`（两份） | `--purge` 删什么留什么、被改过的文件默认拒删、**正被本进程占用时"先让位"**、engine 有 `_check_root_allowed` 而 client 没有 |

**注入面**（每一条都是"读机器 / 写机器 / 起子进程 / 出网 / 读时钟"）：

| 参考实现里的名字 | 换成 |
|---|---|
| `installer.Path` / `client_installer.Path` | 假 `Path`（读**写**两面：`is_file`/`is_dir`/`exists`/`stat`/`read_text`/`read_bytes`/`write_text`/`open`/`mkdir`/`chmod`/`rglob`/`resolve`/`iterdir`/`unlink`/`relative_to`/`expanduser`/`parts`/`suffix`） |
| 两个模块的 `shutil` | 假 `which` / `copy2` / `rmtree` / `copyfileobj` |
| 两个模块的 `subprocess` | 假 `run`（argv + timeout + **env** 逐字进 `calls`；`TimeoutExpired` 照真类留着） |
| `deployfix.proc.run_text` | 假 `run_text`（**第十二批 V 轨新增的缝**）：`provision_runtime_with_uv` → `installer._run` 是**函数内 import** 的 `from deployfix.proc import run_text`，顶 `subprocess` 对它无效；记账形状与假 `run` 相同（`env` 恒 `None`） |
| 两个模块的 `zipfile` | 假 `ZipFile` / `infolist()` / `open(info)`（**只记条目名与 `external_attr`，不真解包**） |
| `installer.os` / `client_installer.os` | 假 `environ` / `name` / `access`（其余属性转发真 `os`） |
| `installer.sys` / `client_installer.sys` | 假 `platform` / `executable` / `frozen`（其余转发真 `sys`） |
| `installer.time` / `client_installer.time` | 假时钟（冻结 `time.gmtime`/`time.strftime`） |
| `client_installer.tempfile` | 假 `mkdtemp`（返回用例给的固定路径）/ `gettempdir` |
| `sys.modules["deployfix.win_setup"]` | 假模块（`unregister_arp` 只记账）—— **替换 sys.modules 而不是导入真模块**（真模块会碰 Windows 注册表） |
| `client_installer._make_shortcut` 那一族 | **不注入**：不在用例里调 `shortcut=True`（POSIX 上参考实现只 say 一句就回空表）；Windows 那一半本域**不覆盖** —— 它要 Windows 已知文件夹 API + PowerShell COM，判据在真机验收 `acceptance/64`（`internal/install` 的哨兵单测钉"闸门关着时零落点"） |

**一次真子进程、一次真连接、一次真写盘、一次真解包都没有。**
生产闸门（默认关着的那两道）**不进本域契约**：重放走的永远是**注入的假件**；
"闸门关着时一次都不碰机器 + 措辞是'这一步没做'而不是'试过了但失败'"
由 `internal/install` 的哨兵单测（`assembly_test.go`）与真机验收 `acceptance/43` 单独钉。

**四条记账口径（写在这里，Go 侧假件逐条对齐）**：

1. **取值原语不进 `calls`**：`Environ` / `HomeDir` / `Platform` / `OSName` / `Executable` /
   `Frozen` / `TempDir` / `PlatformKey` / `GateEnv` 是**输入**（由 `cases.json` 的
   `env` / `machine` 字段喂），契约由**结果**证明；进 `calls` 的只有"动作"：
   文件系统读写、zip 开包与取条目、子进程、`which`、`mkdtemp`、时钟。
2. **`_sha256` 的最后一次空读不进契约**：`while block := fh.read(chunk)` 的终止那次
   `read()` 返回空串，它只是循环条件；假 `Path.open("rb")` 的 `read()` **只在返回非空时记账**。
   所以 Go 侧 `SHA256Stream` 记 `open` + **一次** `read`。
3. **`write_text` 记的是换行翻译之后**的文本（`newline="\r\n"` 那一档在 Windows 启动器上
   真的会翻）；`encoding` / `newline` 参数本身不进契约（Go 没有它们）。
4. **`rglob` 返回用例声明的顺序**（真 `Path.rglob` 是 OS 顺序）：参考实现**自己带 `sorted`**
   的那几处由业务层排序（`_iter_files` / `_copy_payload` / `_extract_bundle` / `_find_installed_exe`），
   **没带 `sorted`** 的那两处（`_locate_exe` 的 rglob、`_bundle_version`）按声明顺序。

**异常分支**分两档（都写在这份文件里）：

- `_captured(...)`：**我们自己的**异常类型（`InstallError` / `ClientInstallError`）——
  文案会原样展示给用户，所以**连 message 一起冻**（`{"ok": false, "error": …, "message": …}`）；
- 其余：只冻类名（掩码成 `<EXC>`，不带正文）—— Go 的 `error` 文本本来就不该逐字对齐
  CPython 的异常形状。

**敏感值一律掩码**：`_mask()` + `build()` 里的泄漏自查（掩码必须被真值喂过）。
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
import zipfile as real_zipfile

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]  # testdata/golden/<域>/regen.py → deployfix/
sys.path.insert(0, str(ROOT.parent / "python-reference"))   # `_ref`（参考实现已归档）
from _ref import ensure_on_path  # noqa: E402  （找不到会响亮回错，绝不静默）

ensure_on_path()

# ── 参考实现（**逐文件 import**，不许 `import deployfix`）──────────────────────
from deployfix import client_installer as CI  # noqa: E402
from deployfix import installer as EI  # noqa: E402
from deployfix import proc as PR  # noqa: E402

# ── 资源表（这一域没有真资源文件要拷）────────────────────────────────────────
RESOURCES: tuple = ()

# ── 记账（`calls`）────────────────────────────────────────────────────────────
CALLS: list = []
PYHOME = str(pathlib.Path.home())

# 虚拟机器状态（每一条用例重装一次）
FS_FILES: dict = {}
FS_BIN: dict = {}
FS_DIRS: set = set()
FS_GLOB: dict = {}
FS_MODES: dict = {}
FS_EXEC: set = set()
ZIPS: dict = {}
RUNS: dict = {}
RUN_RAISE: set = set()
WHICH: dict = {}
MKDIR: list = []
ACCESS: set = set()
ENVIRON: dict = {}
CLOCK = {"now": 0.0, "stamp": "2026-09-20T12:00:00Z"}
MACHINE = {"platform": "linux", "osname": "posix", "executable": "/usr/bin/python3",
           "frozen": False, "tempdir": "/tmp", "home": PYHOME, "cwd": "/proj"}
WIN_SETUP_CALLS: list = []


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


class _ReadHandle:
    """`Path.open("rb")` 的句柄：`read(chunk)` **只在返回非空时记账**（见文件头口径 ②）。"""

    def __init__(self, path: str):
        self._path = path
        self._pos = 0

    def __enter__(self):
        return self

    def __exit__(self, *_exc):
        return False

    def read(self, chunk=None):
        # **读的是"这一个文件现在的内容"**：`copy2` / `write_text` 落进文本表，
        # zip 解包落进二进制表 —— 两面都要能读回（与假件字段 `files` / `bin` 对应）。
        if self._path in FS_BIN:
            data = FS_BIN[self._path]
        else:
            data = FS_FILES.get(self._path, "").encode("utf-8")
        size = chunk if chunk else len(data)
        out = data[self._pos:self._pos + size]
        if out:
            rec("read", self._path)
        self._pos += len(out)
        return out

    def close(self):
        return None


class _WriteHandle:
    """`Path.open("wb")` 的句柄：**不记账**（记的是 `open` 与 `copyfileobj`）。"""

    def __init__(self, path: str):
        self._path = path
        self._buf = bytearray()

    def __enter__(self):
        return self

    def __exit__(self, *_exc):
        FS_BIN[self._path] = bytes(self._buf)
        return False

    def write(self, data):
        self._buf.extend(data if isinstance(data, bytes) else str(data).encode("utf-8"))
        return len(data)

    def close(self):
        return None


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
    def parts(self):
        return _parts(self._value)

    @property
    def suffix(self):
        name = self.name
        index = name.rfind(".")
        if index <= 0:
            return ""
        return name[index:]

    def is_absolute(self):
        # **按 posix 语义判**：金标在 Linux 上生成（真 `Path` 在那边是 `PosixPath`）。
        # `/x` 是绝对、`c:/x` 不是 —— 与 `internal/install` 的 `zipPathIllegal` 同一条口径。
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
        return self._value in FS_FILES or self._value in FS_BIN

    def is_dir(self):
        rec("is_dir", self._value)
        return self._value in FS_DIRS

    def exists(self):
        rec("exists", self._value)
        return (self._value in FS_FILES or self._value in FS_BIN
                or self._value in FS_DIRS)

    def stat(self):
        rec("stat", self._value)
        if self._value in FS_FILES:
            return _Stat(len(FS_FILES[self._value].encode("utf-8")))
        if self._value in FS_BIN:
            return _Stat(len(FS_BIN[self._value]))
        raise FileNotFoundError(2, "No such file or directory")

    def read_text(self, encoding="utf-8", errors=None):
        rec("read_text", self._value)
        if self._value in FS_FILES:
            text = FS_FILES[self._value]
        elif self._value in FS_BIN:
            # zip 解包写进的是**二进制表** —— read_text 也要能读回它（Go 侧假件同形）。
            text = FS_BIN[self._value].decode("utf-8", "replace")
        else:
            raise FileNotFoundError(2, "No such file or directory")
        if encoding == "utf-8-sig" and text.startswith("\ufeff"):
            text = text[1:]
        return text

    def read_bytes(self):
        rec("read_bytes", self._value)
        if self._value in FS_FILES:
            return FS_FILES[self._value].encode("utf-8")
        if self._value in FS_BIN:
            return FS_BIN[self._value]
        raise FileNotFoundError(2, "No such file or directory")

    def write_text(self, text, encoding="utf-8", newline=None):
        text = str(text)
        if newline == "\r\n":
            text = text.replace("\n", "\r\n")
        # newline=None（默认）在 POSIX 上就是 no-op（os.linesep == "\n"）。
        rec("write_text", self._value, text)
        FS_FILES[self._value] = text
        FS_BIN.pop(self._value, None)

    def open(self, mode="r", *args, **kwargs):
        rec("open", self._value, mode)
        if "b" in mode and ("w" in mode or "a" in mode):
            return _WriteHandle(self._value)
        return _ReadHandle(self._value)

    def mkdir(self, parents=False, exist_ok=False):
        rec("mkdir", self._value, bool(parents), bool(exist_ok))
        target = self._value
        chain = []
        current = target
        while current and current != "/":
            chain.append(current)
            current = _parent(current)
        if target.startswith("/"):
            chain.append("/")
        for item in reversed(chain):
            FS_DIRS.add(item)

    def chmod(self, mode):
        rec("chmod", self._value, int(mode))
        FS_MODES[self._value] = int(mode)

    def rglob(self, pattern):
        rec("rglob", self._value, str(pattern))
        return [FakePath(item) for item in FS_GLOB.get((self._value, str(pattern)), [])]

    def iterdir(self):
        rec("iterdir", self._value)
        prefix = self._value.rstrip("/") + "/"
        names = set()
        for pool in (FS_FILES, FS_BIN):
            for key in pool:
                if key.startswith(prefix):
                    rest = key[len(prefix):]
                    names.add(prefix + rest.split("/")[0])
        for key in FS_DIRS:
            if key.startswith(prefix):
                rest = key[len(prefix):]
                if rest:
                    names.add(prefix + rest.split("/")[0])
        return [FakePath(item) for item in sorted(names)]

    def relative_to(self, root):
        target = self._value
        base = str(root).rstrip("/")
        if target == base:
            return FakePath(".")
        if target.startswith(base + "/"):
            return FakePath(target[len(base) + 1:])
        raise ValueError(f"{target!r} is not in the subpath of {base!r}")

    def unlink(self, missing_ok=False):
        rec("unlink", self._value)
        present = self._value in FS_FILES or self._value in FS_BIN
        if not present and not missing_ok:
            raise FileNotFoundError(2, "No such file or directory")
        FS_FILES.pop(self._value, None)
        FS_BIN.pop(self._value, None)


# ── 假 shutil ───────────────────────────────────────────────────────────────
def fake_which(name):
    rec("which", str(name))
    return WHICH.get(str(name), "")


def fake_copy2(src, dst, **kwargs):
    rec("copy2", str(src), str(dst))
    if str(src) in FS_FILES:
        FS_FILES[str(dst)] = FS_FILES[str(src)]
    elif str(src) in FS_BIN:
        FS_BIN[str(dst)] = FS_BIN[str(src)]
    else:
        raise FileNotFoundError(2, "No such file or directory")
    return str(dst)


def fake_rmtree(path, ignore_errors=False):
    rec("rmtree", str(path))
    prefix = str(path).rstrip("/") + "/"
    for pool in (FS_FILES, FS_BIN, FS_MODES):
        for key in [item for item in pool if item == str(path) or item.startswith(prefix)]:
            pool.pop(key, None)
    FS_DIRS.difference_update([item for item in FS_DIRS
                              if item == str(path) or item.startswith(prefix)])
    FS_EXEC.difference_update([item for item in FS_EXEC
                              if item == str(path) or item.startswith(prefix)])


def fake_copyfileobj(src, dst, length=0):
    data = src.read(length if length else -1)
    dst.write(data)
    rec("copyfileobj", getattr(dst, "_path", str(dst)))


class _FakeShutil:
    which = staticmethod(fake_which)
    copy2 = staticmethod(fake_copy2)
    rmtree = staticmethod(fake_rmtree)
    copyfileobj = staticmethod(fake_copyfileobj)
    move = staticmethod(real_shutil.move)
    copytree = staticmethod(real_shutil.copytree)


# ── 假子进程 ────────────────────────────────────────────────────────────────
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


def fake_run_text(argv, timeout=None, **_kwargs):
    """`deployfix.proc.run_text` 的替身（`installer._run` 走的就是它）。

    **记账形状与 `fake_run` 逐字相同**（`{run, timeout, env}`）—— 参考实现的 `_run`
    不传 `env`（子进程继承环境）⇒ 这里恒记 `None`，Go 侧那份假件也一样。
    返回 `subprocess.CompletedProcess` 的最小形状（`_run` 只取
    `returncode` / `stdout` / `stderr`）。
    """
    argv = [str(item) for item in argv]
    key = " ".join(argv)
    CALLS.append({"run": jsonable(argv), "timeout": timeout, "env": None})
    if key in RUN_RAISE:
        raise FileNotFoundError(2, "No such file or directory")
    row = RUNS.get(key) or {}
    return _Completed(int(row.get("rc") or 0), str(row.get("stdout") or ""),
                      str(row.get("stderr") or ""))


# ── 假 zip ──────────────────────────────────────────────────────────────────
class _ZipInfo:
    def __init__(self, name: str, is_dir: bool, attr: int):
        self.filename = name
        self.external_attr = attr
        self._is_dir = is_dir

    def is_dir(self):
        return self._is_dir


class _ZipHandle:
    def __init__(self, data: bytes):
        self._data = data

    def __enter__(self):
        return self

    def __exit__(self, *_exc):
        return False

    def read(self, length=-1):
        return self._data


class _FakeZipFile:
    def __init__(self, path, *args, **kwargs):
        self._path = str(path)
        rec("zip", self._path)
        if self._path not in ZIPS:
            raise FileNotFoundError(2, "No such file or directory")

    def __enter__(self):
        return self

    def __exit__(self, *_exc):
        return False

    def infolist(self):
        return [_ZipInfo(name, is_dir, attr)
                for name, is_dir, attr, _data in ZIPS.get(self._path, [])]

    def open(self, info):
        rec("zip_open", info.filename)
        for name, _is_dir, _attr, data in ZIPS.get(self._path, []):
            if name == info.filename:
                return _ZipHandle(str(data).encode("utf-8"))
        raise KeyError(info.filename)


class _FakeZipfile:
    ZipFile = _FakeZipFile
    ZIP_DEFLATED = real_zipfile.ZIP_DEFLATED


# ── 假 os / sys / time / tempfile ───────────────────────────────────────────
def fake_access(path, mode=0):
    rec("access", str(path))
    return str(path) in ACCESS


class _FakeOS:
    def __init__(self):
        self.environ = ENVIRON
        self.name = "posix"

    def access(self, path, mode=0):
        return fake_access(path, mode)

    def __getattr__(self, item):
        if item == "pathsep":
            return ";" if self.name == "nt" else ":"
        # `path` 转发：`os.path.normcase` 那一族在未迁移的 `_make_shortcut` 里才用到。
        return getattr(real_os, item)


class _FakeSys:
    def __init__(self):
        self.platform = "linux"
        self.executable = "/usr/bin/python3"

    def __getattr__(self, item):
        if item == "frozen":
            raise AttributeError(item)
        return getattr(sys, item)


class _FakeTime:
    @staticmethod
    def gmtime(seconds=None):
        rec("gmtime", True)
        return real_time.gmtime(CLOCK["now"] or 1758370000.0)

    @staticmethod
    def strftime(fmt, moment=None):
        rec("strftime", str(fmt))
        return CLOCK["stamp"]


class _FakeTempfile:
    @staticmethod
    def mkdtemp(prefix="tmp", suffix="", dir=None):
        rec("mkdtemp", str(prefix))
        if not MKDIR:
            raise AssertionError("用例没有声明 mkdtemp 的返回路径")
        return MKDIR.pop(0)

    @staticmethod
    def gettempdir():
        return MACHINE["tempdir"]


class _FakeWinSetup:
    @staticmethod
    def unregister_arp():
        rec("unregister_arp", True)


class _Captured(Exception):
    pass


def _captured(fn):
    """我们**自己的**异常（`InstallError` / `ClientInstallError`）：连文案一起冻。

    为什么这一类要冻文案：它会**原样展示给用户**（"拒绝安装到系统目录 …" /
    "已有安装且不是本安装器的目录 …"），改一个字就是一次静默的用户可见漂移。
    与之相对，CPython 自己的异常（OSError / TimeoutExpired）只冻类名 ——
    Go 的 `error` 文本本来就不该逐字对齐那个形状。
    """
    try:
        return {"ok": True, "value": jsonable(fn())}
    except (EI.InstallError, CI.ClientInstallError) as exc:
        return {"ok": False, "error": type(exc).__name__, "message": str(exc)}


# ── 注入 / 还原 ──────────────────────────────────────────────────────────────
def _snapshot() -> dict:
    """开跑前把**这一域要顶掉的每一个模块级名字**存下来（身份比对用）。"""
    saved: dict = {}
    _put(saved, "EI_Path", EI.Path)
    _put(saved, "EI_shutil", EI.shutil)
    _put(saved, "EI_subprocess", EI.subprocess)
    _put(saved, "EI_zipfile", EI.zipfile)
    _put(saved, "EI_os", EI.os)
    _put(saved, "EI_sys", EI.sys)
    _put(saved, "EI_time", EI.time)
    # **`which` 是"函数默认参数"那条缝，不是模块属性**：参考实现写的是
    # `def find_runtime(explicit="", *, which=shutil.which)` —— 默认值在**定义时**就绑定了
    # 真的 `shutil.which`，所以只顶掉 `EI.shutil` 对它**没有效果**（实测：第一版金标里
    # `find_runtime` 一条 `which` 都没有，而真 `which` 去查了**跑 regen 那台机器**的
    # Python ⇒ 金标跟着机器变、在 Windows 上重放必红）。§10.4 第 138 条：
    # 参考实现把什么当参数传进来，那就是一条缝 —— 这里把它的**默认值**也一起顶掉。
    _put(saved, "EI_find_runtime_kwdefaults", EI.find_runtime.__kwdefaults__)
    _put(saved, "CI_Path", CI.Path)
    _put(saved, "CI_shutil", CI.shutil)
    _put(saved, "CI_subprocess", CI.subprocess)
    _put(saved, "CI_zipfile", CI.zipfile)
    _put(saved, "CI_tempfile", CI.tempfile)
    _put(saved, "CI_os", CI.os)
    _put(saved, "CI_sys", CI.sys)
    _put(saved, "CI_time", CI.time)
    _put(saved, "SYS_MODULES_win_setup", sys.modules.get("deployfix.win_setup", _Captured))
    # **`_run` 那条缝**（第十二批 V 轨新增）：`provision_runtime_with_uv` 起子进程走的是
    # `installer._run`，而 `_run` 里是**函数内 import** 的 `from deployfix.proc import run_text`
    # ⇒ 顶掉 `EI.subprocess` 对它**完全无效**（`_run` 根本不看那个模块属性）。
    # 这是 §10.4 第 138 / 177 条那一族的又一形态："参考实现把什么当参数传进来 /
    # 模块级原语是哪些，那就是几条缝" —— 默认参数 `runner=None` 意味着**真正的原语**
    # 是 `deployfix.proc.run_text`。不顶它，regen 会去真起 `uv`（本机没有 uv 就
    # `FileNotFoundError` ⇒ 金标里那几条全是 `<EXC>`，等于没覆盖）。
    _put(saved, "PROC_run_text", PR.run_text)
    return saved


ORIGINALS = _snapshot()


@contextlib.contextmanager
def injected(case: dict):
    global FS_FILES, FS_BIN, FS_DIRS, FS_GLOB, FS_MODES, FS_EXEC
    global ZIPS, RUNS, RUN_RAISE, WHICH, MKDIR, ACCESS, ENVIRON, CLOCK, MACHINE
    saved = _snapshot()
    fs = case.get("fs") or {}
    FS_FILES = {str(k): str(v) for k, v in (fs.get("files") or {}).items()}
    FS_BIN = {str(k): str(v).encode("utf-8") for k, v in (fs.get("bin") or {}).items()}
    FS_DIRS = set()
    for item in (fs.get("dirs") or []):
        FS_DIRS.update(_dir_chain(str(item)))
    FS_GLOB = {(str(item[0]), str(item[1])): [str(x) for x in (item[2] or [])]
               for item in (fs.get("glob") or [])}
    FS_MODES = {str(k): int(v) for k, v in (fs.get("modes") or {}).items()}
    FS_EXEC = {str(item) for item in (fs.get("exec") or [])}
    ZIPS = {str(archive): [(str(row[0]), bool(row[1]), int(row[2]), str(row[3]))
                           for row in rows]
            for archive, rows in (case.get("zips") or {}).items()}
    RUNS = {str(k): dict(v) for k, v in (case.get("runs") or {}).items()}
    RUN_RAISE = {str(item) for item in (case.get("run_raise") or [])}
    WHICH = {str(k): str(v) for k, v in (case.get("which") or {}).items()}
    MKDIR = [str(item) for item in (case.get("mkdtemp") or [])]
    ACCESS = {str(item) for item in (case.get("access") or [])}
    ENVIRON = {str(k): str(v) for k, v in (case.get("env") or {}).items()}
    CLOCK = {"now": float(case.get("now") or 0.0),
             "stamp": str(case.get("stamp") or "2026-09-20T12:00:00Z")}
    machine = case.get("machine") or {}
    MACHINE = {
        "platform": str(machine.get("platform") or "linux"),
        "osname": str(machine.get("osname") or "posix"),
        "executable": str(machine.get("executable") or "/usr/bin/python3"),
        "frozen": bool(machine.get("frozen")),
        "tempdir": str(machine.get("tempdir") or "/tmp"),
        "home": str(machine.get("home") or PYHOME),
        "cwd": str(machine.get("cwd") or "/proj"),
    }

    fake_os = _FakeOS()
    fake_os.name = MACHINE["osname"]
    fake_sys = _FakeSys()
    fake_sys.platform = MACHINE["platform"]
    fake_sys.executable = MACHINE["executable"]
    if MACHINE["frozen"]:
        fake_sys.frozen = True

    EI.Path = FakePath
    EI.shutil = _FakeShutil
    EI.subprocess = _FakeSubprocess
    EI.zipfile = _FakeZipfile
    EI.os = fake_os
    EI.sys = fake_sys
    EI.time = _FakeTime
    EI.find_runtime.__kwdefaults__ = dict(EI.find_runtime.__kwdefaults__ or {}, which=fake_which)
    CI.Path = FakePath
    CI.shutil = _FakeShutil
    CI.subprocess = _FakeSubprocess
    CI.zipfile = _FakeZipfile
    CI.tempfile = _FakeTempfile
    CI.os = fake_os
    CI.sys = fake_sys
    CI.time = _FakeTime
    sys.modules["deployfix.win_setup"] = _FakeWinSetup
    PR.run_text = fake_run_text
    try:
        yield
    finally:
        EI.Path = saved["EI_Path"]
        EI.shutil = saved["EI_shutil"]
        EI.subprocess = saved["EI_subprocess"]
        EI.zipfile = saved["EI_zipfile"]
        EI.os = saved["EI_os"]
        EI.sys = saved["EI_sys"]
        EI.time = saved["EI_time"]
        EI.find_runtime.__kwdefaults__ = saved["EI_find_runtime_kwdefaults"]
        CI.Path = saved["CI_Path"]
        CI.shutil = saved["CI_shutil"]
        CI.subprocess = saved["CI_subprocess"]
        CI.zipfile = saved["CI_zipfile"]
        CI.tempfile = saved["CI_tempfile"]
        CI.os = saved["CI_os"]
        CI.sys = saved["CI_sys"]
        CI.time = saved["CI_time"]
        if saved["SYS_MODULES_win_setup"] is _Captured:
            sys.modules.pop("deployfix.win_setup", None)
        else:
            sys.modules["deployfix.win_setup"] = saved["SYS_MODULES_win_setup"]
        PR.run_text = saved["PROC_run_text"]
        FS_FILES, FS_BIN, FS_DIRS, FS_GLOB, FS_MODES, FS_EXEC = {}, {}, set(), {}, {}, set()
        ZIPS, RUNS, RUN_RAISE, WHICH, MKDIR, ACCESS, ENVIRON = {}, {}, set(), {}, [], set(), {}
        CLOCK = {"now": 0.0, "stamp": "2026-09-20T12:00:00Z"}
        CALLS.clear()
        WIN_SETUP_CALLS.clear()


def _assert_restored() -> None:
    """收尾自检：注入面必须回到开跑前的**身份**，同域全局也必须清空。"""
    now = _snapshot()
    if set(now) != set(ORIGINALS):
        raise AssertionError("_snapshot 的键集变了："
                             + "、".join(sorted(set(now) ^ set(ORIGINALS))))
    leaked = [name for name, value in ORIGINALS.items() if now[name] is not value]
    for name, value in (("FS_FILES", FS_FILES), ("FS_BIN", FS_BIN), ("FS_DIRS", FS_DIRS),
                        ("FS_GLOB", FS_GLOB), ("FS_MODES", FS_MODES), ("FS_EXEC", FS_EXEC),
                        ("ZIPS", ZIPS), ("RUNS", RUNS), ("RUN_RAISE", RUN_RAISE),
                        ("WHICH", WHICH), ("MKDIR", MKDIR), ("ACCESS", ACCESS),
                        ("ENVIRON", ENVIRON), ("CALLS", CALLS)):
        if value:
            leaked.append(name)
    if leaked:
        raise AssertionError("regen 没有还原这些模块级名字：" + "、".join(leaked))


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


# ── engine installer：路径与护栏 ────────────────────────────────────────────
@_register("eng_default_root")
def _c_eng_default_root(case):
    return str(EI.default_root(case.get("platform_value"), environ=ENVIRON))


@_register("eng_data_root")
def _c_eng_data_root(case):
    return str(EI.data_root(environ=ENVIRON))


@_register("eng_check_root_allowed")
def _c_eng_check_root_allowed(case):
    return _captured(lambda: EI._check_root_allowed(EI.Path(case["root"])))


# ── engine installer：运行时发现 ────────────────────────────────────────────
@_register("eng_find_runtime")
def _c_eng_find_runtime(case):
    return _captured(lambda: EI.find_runtime(case.get("explicit") or ""))


@_register("eng_runtime_ok")
def _c_eng_runtime_ok(case):
    return EI._runtime_ok(case["exe"], timeout=int(case.get("timeout") or 20))


@_register("eng_provision_uv")
def _c_eng_provision_uv(case):
    """`provision_runtime_with_uv`（第十二批 V 轨新增：它以前是"未迁移"，现在落地了）。

    判据：① `which("uv")` 找不到时的**逐字文案**；② `uv python install` 非 0 时的
    "退出码 + 前 300 字输出"；③ `uv python find` 回的路径**不可用**（不存在 / 版本太低）
    时的 `repr` 文案；④ 顺路那两句 `say`（"用 uv 自举…" / "运行时就绪：…"）。
    """
    said, say = _say_capture()

    def run():
        runtime = EI.provision_runtime_with_uv(EI.Path(case.get("root") or "/proj/inst"), say=say)
        return {"runtime": runtime, "said": said}
    return _captured(run)


# ── engine installer：规划与安装 ────────────────────────────────────────────
@_register("eng_plan_install")
def _c_eng_plan_install(case):
    def run():
        plan = EI.plan_install(case["bundle"], root=case.get("root") or None,
                              runtime=case.get("runtime") or "",
                              dry_run=bool(case.get("dry_run")),
                              platform=case.get("platform_value"))
        return plan.to_dict()
    return _captured(run)


@_register("eng_extract_bundle")
def _c_eng_extract_bundle(case):
    created: list = []

    def run():
        meta = EI._extract_bundle(EI.Path(case["bundle"]), EI.Path(case["engine_target"]),
                                 created, say=lambda _m: None)
        return {"meta": meta, "created": [str(item) for item in created]}
    return _captured(run)


@_register("eng_launcher")
def _c_eng_launcher(case):
    created = EI._write_launcher(EI.Path(case["root"]), case["runtime"])
    return str(created)


@_register("eng_install")
def _c_eng_install(case):
    said, say = _say_capture()

    def run():
        manifest = EI.install(case["bundle"], root=case.get("root") or None,
                              runtime=case.get("runtime") or "",
                              force=bool(case.get("force")),
                              from_uv=bool(case.get("from_uv")),
                              say=say, platform=case.get("platform_value"),
                              verify=case.get("verify", True))
        return {"manifest": manifest, "said": said}
    return _captured(run)


@_register("eng_hash_files")
def _c_eng_hash_files(case):
    return EI._hash_files(EI.Path(case["root"]))


@_register("eng_iter_files")
def _c_eng_iter_files(case):
    return [str(item) for item in EI._iter_files(EI.Path(case["root"]))]


# ── engine installer：校验 / 状态 / 卸载 ────────────────────────────────────
@_register("eng_read_manifest")
def _c_eng_read_manifest(case):
    return EI.read_manifest(EI.Path(case["root"]))


@_register("eng_verify_install")
def _c_eng_verify_install(case):
    ok, output = EI.verify_install(EI.Path(case["root"]), timeout=int(case.get("timeout") or 120))
    return {"ok": ok, "output": output}


@_register("eng_status")
def _c_eng_status(case):
    return EI.status(case.get("root") or None)


@_register("eng_uninstall")
def _c_eng_uninstall(case):
    said, say = _say_capture()

    def run():
        result = EI.uninstall(case.get("root") or None, purge=bool(case.get("purge")),
                              force=bool(case.get("force")), say=say)
        return {"result": result, "said": said}
    return _captured(run)


# ── client installer：路径与护栏 ────────────────────────────────────────────
@_register("cli_default_root")
def _c_cli_default_root(case):
    return str(CI.default_root(case.get("platform_value"), environ=ENVIRON))


@_register("cli_data_root")
def _c_cli_data_root(case):
    return str(CI.data_root(environ=ENVIRON))


@_register("cli_platform_key")
def _c_cli_platform_key(case):
    return CI.platform_key(str(case.get("system") or ""), str(case.get("machine_name") or ""))


@_register("cli_check_root_allowed")
def _c_cli_check_root_allowed(case):
    return _captured(lambda: CI.check_root_allowed(CI.Path(case["root"])))


@_register("cli_looks_like_our_install")
def _c_cli_looks_like_our_install(case):
    return CI.looks_like_our_install(CI.Path(case["target"]))


# ── client installer：源定位与解包 ──────────────────────────────────────────
@_register("cli_find_payload")
def _c_cli_find_payload(case):
    def run():
        exe, staging = CI.find_payload(case["source"], name=str(case.get("name") or "DeployFix"))
        if staging is not None:
            CI.shutil.rmtree(staging, ignore_errors=True)
        return {"exe": str(exe), "staged": staging is not None}
    return _captured(run)


@_register("cli_extract_zip")
def _c_cli_extract_zip(case):
    return _captured(lambda: CI.extract_zip(EI.Path(case["archive"]),
                                            EI.Path(case["target"])))


@_register("cli_plan_install")
def _c_cli_plan_install(case):
    return _captured(lambda: CI.plan_install(case["source"], root=case.get("root") or None,
                                             platform_name=case.get("platform_value")))


# ── client installer：安装与让位替换 ────────────────────────────────────────
@_register("cli_copy_payload")
def _c_cli_copy_payload(case):
    said, say = _say_capture()

    def run():
        CI._copy_payload(EI.Path(case["source_dir"]), EI.Path(case["app_target"]), say=say)
        return {"said": said}
    return _captured(run)


@_register("cli_install")
def _c_cli_install(case):
    said, say = _say_capture()

    def run():
        result = CI.install(case["source"], root=case.get("root") or None,
                            force=bool(case.get("force")),
                            shortcut=bool(case.get("shortcut")),
                            verify=case.get("verify", True),
                            timeout=int(case.get("timeout") or 300),
                            say=say, platform_name=case.get("platform_value"),
                            keep_root=bool(case.get("keep_root")))
        return {"result": result.to_dict(), "said": said, "steps": list(result.steps)}
    return _captured(run)


@_register("cli_install_files")
def _c_cli_install_files(case):
    return [str(item) for item in CI._install_files(EI.Path(case["root"]))]


@_register("cli_hash_files")
def _c_cli_hash_files(case):
    return CI._hash_files(EI.Path(case["root"]))


@_register("cli_bundle_version")
def _c_cli_bundle_version(case):
    return CI._bundle_version(EI.Path(case["root"]))


# ── client installer：校验 / 清单 / 卸载 ────────────────────────────────────
@_register("cli_verify_install")
def _c_cli_verify_install(case):
    ok, output = CI.verify_install(EI.Path(case["root"]),
                                   timeout=int(case.get("timeout") or 300))
    return {"ok": ok, "output": output}


@_register("cli_run_clean")
def _c_cli_run_clean(case):
    code, output = CI._run_clean(case["exe"], list(case.get("args") or []),
                                 int(case.get("timeout") or 60))
    return {"code": code, "output": output}


@_register("cli_installed_version")
def _c_cli_installed_version(case):
    return CI._installed_version(EI.Path(case["exe"]))


@_register("cli_looks_like_templates")
def _c_cli_looks_like_templates(case):
    return CI._looks_like_templates(str(case.get("output") or ""), int(case.get("code") or 0))


@_register("cli_read_manifest")
def _c_cli_read_manifest(case):
    return CI.read_manifest(EI.Path(case["root"]))


@_register("cli_status")
def _c_cli_status(case):
    return CI.status(case.get("root") or None, environ=ENVIRON)


@_register("cli_uninstall")
def _c_cli_uninstall(case):
    said, say = _say_capture()

    def run():
        result = CI.uninstall(case.get("root") or None, purge=bool(case.get("purge")),
                              say=say, environ=ENVIRON)
        return {"result": result, "said": said}
    return _captured(run)


@_register("constants")
def _c_constants(case):
    """常量表：把这一层所有会被用户看见的口径常量逐个列出来（缺一个就是一个漂移入口）。"""
    return {
        "INSTALL_SCHEMA": EI.INSTALL_SCHEMA,
        "MANIFEST_NAME": EI.MANIFEST_NAME,
        "BUNDLE_MANIFEST": EI.BUNDLE_MANIFEST,
        "ENGINE_DIR": EI.ENGINE_DIR,
        "RUNTIME_DIR": EI.RUNTIME_DIR,
        "ENGINE_FORBIDDEN_ROOTS": list(EI._FORBIDDEN_ROOTS),
        "ENGINE_LAUNCHER_SH": EI._LAUNCHER_SH,
        "ENGINE_LAUNCHER_CMD": EI._LAUNCHER_CMD,
        "ENGINE_UNINSTALL_SH": EI._UNINSTALL_SH,
        "CLIENT_BUNDLE_MANIFEST": CI.BUNDLE_MANIFEST,
        "APP_DIR": CI.APP_DIR,
        "LOG_NAME": CI.LOG_NAME,
        "CLIENT_FORBIDDEN_ROOTS": list(CI._FORBIDDEN_ROOTS),
        "CLIENT_MARKERS": ["DeployFix.cmd", "DeployFix.vbs", "deployfix", "uninstall.cmd",
                           "uninstall.sh", "README.txt", CI.LOG_NAME, CI.APP_DIR],
        "CLIENT_LAUNCHER_CMD": CI._LAUNCHER_CMD,
        "CLIENT_LAUNCHER_SH": CI._LAUNCHER_SH,
        "CLIENT_LAUNCHER_VBS": CI._LAUNCHER_VBS,
        "CLIENT_UNINSTALL_SH": CI._UNINSTALL_SH,
        "CLIENT_UNINSTALL_CMD": CI._UNINSTALL_CMD,
        "RUNNER_FROZEN": CI._RUNNER_FROZEN,
        "RUNNER_SOURCE": CI._RUNNER_SOURCE,
        "CMD_DIR": CI._CMD_DIR,
        "SH_DIR": CI._SH_DIR,
        "UNINSTALL_SH_NAME": "uninstall.sh",
        "UNINSTALL_CMD_NAME": "uninstall.cmd",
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
        "note": "由 regen.py 跑参考实现（`installer.py` 558 行 + `client_installer.py` 967 行）生成；"
                "注入面：假 `Path`（读写两面）/ 假 `shutil`（which/copy2/rmtree/copyfileobj）/ "
                "假 `subprocess.run`（argv+timeout+env）/ 假 `zipfile`（只记条目名与 external_attr）/ "
                "假 `os`（environ/name/access）/ 假 `sys`（platform/executable/frozen）/ "
                "假时钟 / 假 `tempfile` / 假 `deployfix.win_setup`。"
                "**一次真子进程、一次真连接、一次真写盘、一次真解包都没有**。"
                "异常分支只冻类名（掩码成 `<EXC>`），**我们自己的** `InstallError` 连文案一起冻。"
                "敏感值已掩码，**不要手改**",
        "cases": out,
    }


def render(expected: dict) -> str:
    return json.dumps(expected, ensure_ascii=False, indent=2, sort_keys=True) + "\n"


def copy_resources(res_dir: pathlib.Path) -> None:
    """把真实资源文件拷到 Go 侧的包目录（这一域没有资源文件）。"""
    if not RESOURCES:
        return
    res_dir.mkdir(parents=True, exist_ok=True)
    for name in RESOURCES:
        source = pathlib.Path(EI.__file__).with_name(name)
        (res_dir / name).write_text(source.read_text(encoding="utf-8"), encoding="utf-8")


def artifacts(cases: dict, *, out_dir: pathlib.Path | None = None) -> dict:
    target = pathlib.Path(out_dir) if out_dir else HERE
    return {target / "expected.json": render(build(cases))}


def _require_reference() -> None:
    """**默认红的闸门**：参考实现还没 import 就退出。"""
    if EI is None or CI is None:
        raise SystemExit("【必须填】参考实现尚未 import：见 regen.py 文件头与 import 段")


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--out-dir", default=str(HERE))
    ap.add_argument("--res-dir", default="", help="资源表输出目录（这一域为空）")
    ap.add_argument("--check", action="store_true")
    opts = ap.parse_args()

    _require_reference()
    res_dir = pathlib.Path(opts.res_dir) if opts.res_dir else (ROOT / "internal/install")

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
