"""工具链模块（`src/deployfix/toolchain.py`）金标的参考侧生成器。

用法（ext4 沙盒里跑，输出写回 D:）：
  python3 testdata/golden/toolchain/regen.py --out-dir /mnt/d/.new_project/deployfix/testdata/golden/toolchain

**本域冻 `toolchain.py` 的两半**（一个域，不新建域）：

| 组（`fn`） | 对应的参考实现 | 钉住的判据 |
|---|---|---|
| `load_specs` | `load_specs()` | 整张工具链表（字段名与顺序、`bin = ""` 的"显式空"语义、`version_urls` 的**声明顺序**） |
| `specs` | `specs()` / `get_spec()` / 模块级 `_SPECS` | 懒加载 + **缓存**（读了几次表 = 契约）+ 预置 `_SPECS` 的短路 |
| `tools_dir` | `tools_dir` / `shim_dir` / `install_dir` | `~` 展开（**注入**：HOME 属于跑测试那台机器）、`or` 兜底、自定义目录贯通 |
| `version` | `parse_version` / `version_ok` | 只取前三个数字段、空/认不出 → 按"满足"处理（宁可放行也不误判） |
| `platform` | `_platform_tokens` | `{os}`/`{arch}` 的取值（含 node 的 `win`/`darwin` 特例、`aarch64`/`x86`/`x64` 三档） |
| `urls` | `urls_for` | 多版本 URL 表 → `{os}`/`{arch}` 替换 → **过滤别的平台的包**（成组 keep token + 非字母边界 + 全滤空退回） |
| `probe` | `_probe_version` / `host_tool` | `which` 找不到就不起子进程、`argv[0]` 被解析出的 exe 覆盖、ANSI 颜色码、`utf-8/replace` 解码、OSError/超时 → None |
| `installed` | `installed_tool` | 用户级安装目录的判据是 **`bin/executable` 存在**（`bin=""` 时就是安装根） |
| `resolve` | `resolve()` | 四级策略 T0 wrapper → T1 本机 → T2 用户级 → 安装/容器/none；每条分支的**文案**（用户可见）+ 调用顺序 |
| `project` | `resolve_for_project` | `NEED_MAP` 的 needs/工具表、按 key 取 host、非 dict 的 host 原样忽略 |
| `plan` | `Plan.ok` / `Plan.label` | 六个 kind 的"可用"判定与中文标签（用户可见） |
| `archive_name` | `_archive_name` | 离线目录里按官方归档名找同名文件（`rstrip("/")` + `rsplit` + 空串兜底 `archive`） |
| `sha512` | `_sha512` | 校验和就是整份文件的 sha512（小写十六进制；"打开了哪个文件"进 calls） |
| `extract` | `_safe_extract_tar` / `_safe_extract_zip` | 归档项的**路径裁决**：绝对路径 / `..` → 报错；`strip_components` 的"剥几层、剥空了就跳过" |
| `install` | `install()`（含 `_sha512` / `_archive_name` / 离线目录） | 下载 → 校验 → 解包 → 原子改名；**每一步的用户可见文案**（进度 + 报错）+ 调用顺序 + 逐个源重试的短路 |
| `shim` | `container_command*` / `shim_script*` / `shim_path` | 两种平台形态的**逐字文本**（POSIX 的 `-u $(id -u)` 与 Windows 的 `%CD%`）/ 平台分流 / wrapper 名 |
| `shim_write` | `write_shim` / `prepare_user_tool` / `prepare_container_shim` | 写盘 + `chmod 0755`（POSIX）/ `.cmd` + CRLF 修正（Windows）、`~/.m2` 存在与否决定挂不挂缓存卷 |
| `project_version` | `normalize_java_version` / `java_version_for` / `node_version_for` / `go_version_for` / `python_version_for` | 项目文件里的**声明式**读取（四种工具各自的文件与正则、`${...}` 一律不猜） |
| `plans` | `installed_java_dirs` / `java_plan` / `node_plan` / `tool_plan`（`go_plan`/`python_plan`） | `{needed, host, installed, action, version, message}` 六种 action 的**判定顺序**与中文文案 |
| `env` | `toolchain_env` | 注入子进程的 `PATH` 拼装顺序、`JAVA_HOME`、版本化 JDK 的**挑选规则**（显式 > 项目声明 > 最高） |
| `listing` | `list_installed` / `remove` | 每行六个字段的来源（`shim` 两种名字的短路口径）+ 删安装/删 shim 的判据 |

**注入面（本域读/写的"机器"）**：`shutil.which`、`subprocess.run`（探版本）、**假文件系统**
（`read_text` / `is_file` / `exists` / `is_dir` / `iterdir` / `glob` / `open(rb)` / `mkdir` /
`write_text` / `chmod` / `stat` / `unlink` / `rename` —— 两种问法都显式实现）、
`shutil.rmtree` / `shutil.copyfile`、`os.path.expanduser`、**`os.environ`**（`toolchain_env` 读
`PATH`；§10.4 第 67 条：它本身也是"读机器"）、`os.pathsep`、`platform.system` / `machine`、
**假下载器**（`install(fetcher=…)` 的真入参 + `urllib.request.urlopen` 供 `<url>.sha512` 侧车）、
**假解包器**（`tarfile.open` / `zipfile.ZipFile`：只给"归档里有哪些条目"，绝不真解包）、
`winhost.host_os` / `winhost.enable_crlf_safe_scripts`、以及参考实现里那个**模块级缓存 `_SPECS`**。
**每一次读取都进 `calls`**（`which` / `argv`+`timeout` / `read` / `file` / `exists` / `is_dir` /
`iterdir` / `glob` / `open` / `mkdir` / `write` / `chmod` / `stat` / `unlink` / `rename` /
`rmtree` / `copyfile` / `expanduser` / `environ` / `platform` / `urlopen` / `tar_open` /
`tar_extract` / `zip_open` / `zip_extract` / `host_os` / `crlf` / `fetch` / `say`），
于是"该短路的地方短路了没有"也是契约（T1 命中就一次子进程都不起、`which` 找不到就不探版本、
`install` 命中就**不下载**、shim 第一种名字命中就**不问**第二种、`list_installed` 的 `which`
失败就**不探版本**、`verify=false` 就**不问** `.sha512` 侧车）。

**一个刻意的"不进 calls"**：`Path.as_uri()`（离线包折成 `file://` URI）**不注入**——
它是**纯计算**，不是"读机器"；而它的结果（含 `%20` 转义）已经逐字出现在
`say "下载 …：<uri>"` 与 `fetch [<uri>, …]` 里，进 calls 只是噪音。

**四条纪律**：

1. **仓库里的数据文件不许被假文件系统吃掉**（docs §10.4 第 68 条）：`SPECS_FILE`
   （`services/toolchains.toml`）是**单一事实来源**、Go 侧读它的 embed 副本 —— 所以假
   `read_text` 对它是**例外放行**（真读、且不进 `calls`，只有"读了几次"这个计数进结果）。
   假掉它 = 整张表变空 = 一切结论都塌。
2. **注入成对 `finally` 还原**（docs §11.1 / §10.4 第 47 条）：本域动了 **29 个模块级名字**
   （含参考实现自己的 `_SPECS` 与自己新引入的 `TREE`）—— 漏一个，**同一次 pytest 进程里排在
   后面的域**就跟着红。收尾另有 `_assert_restored()` 自检（它自己就是"漏还原"的第一道警报）。
3. **放行的仓库数据文件要单独计数**（docs §10.4 第 84 条）：`reads` / `reads_total` 进结果。
4. **报错只冻"给用户看的怎么办"那一半**（docs §10.2）：异常**类名前缀**一律掩码成 `<EXC>`
   （`OSError: boom` → `<EXC>: boom`），消息正文逐字保留。

**五条记录在案的"参考实现怪癖"（照抄，不进金标或已在用例里点名）**：

- `_probe_version` 只吞 `(OSError, subprocess.TimeoutExpired)`：其它异常（例如 `RuntimeError`）
  **会冒泡**出去 —— 这条是**用一次失败确认的**（regen 里写过一版 `raise: "RuntimeError: boom"`
  的用例，异常当场冲进 `main()` 炸掉）。换个说法：`ToolchainSpec.version_re` 若**没有捕获组**，
  `match.group(1)` 抛 `IndexError` 也会冒泡（真表里每个 `version_re` 都有第 1 组）。
- `parse_version` 的 `tuple(...) or ()`：`"0.0.0"` 给的是 `(0, 0, 0)`（**非空**，真值判定为真）。
- `urls_for` 的"全被过滤掉就退回原列表"（`kept or resolved`）**不是**死路：`[node.versions.*]`
  只登记了 Windows 包，在 Linux 上过滤后为空 → 原样退回（宁可试错也别空手）。
- `install` 的**进度文案用的是 `spec.version` 而不是 `version` 入参**
  （`say(f"下载 {spec.title} {spec.version}：{url}")`）—— 装 Node 18 时它照样念 "Node.js 20"。
  这是用户看得见的一句话，**照抄**（金标 `install_versioned_says_spec_version` 点名）。
- `install` 的离线目录分支给出的是 **`candidate.as_uri()`**（`file:///…`），而同一个函数里
  "本地路径就直接拷"的判据是 `Path(url).is_file()` —— `file://` 形式的 URI **不**满足它，
  于是离线包走的是 `fetch()`（Python 的 urlopen 认识 `file://`，能work）。照抄：金标
  `install_offline_dir_prefers_official_name` 的 `calls` 里那条是 `fetch`，不是 `copyfile`。
- `remove` 遍历的是一个 **set 字面量**（`{shim_path(...), shim_dir()/exe, shim_dir()/exe.cmd}`）
  → 迭代顺序**由哈希决定、进程间不确定**。所以这一组的 `calls` 由用例声明
  `"sort_calls": true` **排序后冻结**：这里"集合"是契约，**顺序不是**。

**Go 侧对位的包**：`internal/toolchain`（`toolchain.go` / `specs.go` / `value.go` / `version.go` /
`urls.go` / `resolve.go` / `extract.go` / `install.go` / `shim.go` / `plans.go` / `env.go` /
`listing.go` / `system.go`）。
"""
from __future__ import annotations

import argparse
import contextlib
import dataclasses
import fnmatch
import json
import pathlib
import platform
import re
import shutil
import subprocess
import sys
import types
import urllib.error
import urllib.request

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]
sys.path.insert(0, str(ROOT.parent / "python-reference"))   # `_ref`（参考实现已归档）
from _ref import ensure_on_path  # noqa: E402  （找不到会响亮回错，绝不静默）

ensure_on_path()

from deployfix import toolchain as T  # noqa: E402
from deployfix import winhost as W  # noqa: E402

PROBE_TIMEOUT_S = 20                      # `_probe_version` 的 `timeout=20`（记录进 calls）
INSTALL_TIMEOUT_S = 180                   # `_fetch` / `install` 的 `timeout=180`
CHECKSUM_TIMEOUT_S = 30                   # `_fetch_text` 的 `timeout=30`（`.sha512` 侧车）
HOME_DIR = "/home/tester"                 # 假 expanduser 的家目录（机器无关的具体值）
DEFAULT_PROBE = {"stdout": "", "stderr": ""}
DEFAULT_HOST_OS = "linux"

CALLS: list = []
READS = {"specs": 0}                      # 真读 `SPECS_FILE` 的次数（例外放行的那条路）
TREE = None                               # 当前用例的假文件系统（`tools_injected` 里装上）

# 例外放行的那份真表（在**任何注入之前**读一次；所有"合成 spec"都以它为底）。
REAL = T.load_specs()

_EXC_TYPES = {
    "OSError": OSError,
    "RuntimeError": RuntimeError,
    "KeyError": KeyError,
    "ValueError": ValueError,
    "TypeError": TypeError,
    "FileNotFoundError": FileNotFoundError,
    "FileExistsError": FileExistsError,
    "PermissionError": PermissionError,
    "URLError": urllib.error.URLError,
    "AttributeError": AttributeError,
    "IndexError": IndexError,
}

# 异常**类名前缀**掩码表（docs §10.2：两侧异常体系不同，类名属实现细节；消息正文保留）。
_EXC_NAMES = tuple(_EXC_TYPES) + ("TimeoutExpired", "TOMLDecodeError")
_MASK_EXC_RE = re.compile(r"\b(" + "|".join(_EXC_NAMES) + r"): ")


def mask_exc(text: str) -> str:
    """把 `OSError: boom` 掩码成 `<EXC>: boom`（消息正文逐字保留）。"""
    return _MASK_EXC_RE.sub("<EXC>: ", str(text))


def jsonable(value):
    if isinstance(value, tuple):
        return [jsonable(item) for item in value]
    if isinstance(value, pathlib.PurePath):
        return str(value)
    if isinstance(value, dict):
        return {str(key): jsonable(item) for key, item in value.items()}
    if isinstance(value, list):
        return [jsonable(item) for item in value]
    return value


def _raise_from(text: str) -> BaseException:
    """`"OSError: boom"` → `OSError("boom")`；`"TimeoutExpired: …"` → 真的 `TimeoutExpired`。"""
    name, _, message = str(text).partition(": ")
    if name == "TimeoutExpired":
        return subprocess.TimeoutExpired("probe", PROBE_TIMEOUT_S)
    return _EXC_TYPES.get(name, RuntimeError)(message)


def _blob(item: dict, text_key: str, bytes_key: str) -> bytes:
    """`stdout`（文本，按 utf-8 编码）或 `stdout_b`（**字节**列表：用来冻 `errors="replace"`）。"""
    if bytes_key in item:
        return bytes(int(byte) for byte in item[bytes_key])
    if text_key in item:
        return str(item[text_key]).encode("utf-8")
    return b""


# ── 假文件系统 ────────────────────────────────────────────────────────────────
class Tree:
    """一棵**可变**的假文件系统树（install 会 mkdir / rename / rmtree，后续问法必须看得见）。

    用例里的 `fs` 段：`dirs`（目录）/ `files`（文件）/ `read`（文件 + 文本内容）/
    `exists`（"存在但不知道是文件还是目录"：`exists()` 真、`is_file()`/`is_dir()` 假）/
    `modes`（`stat().st_mode`）。

    **`iterdir` 的顺序 = 声明（或创建）顺序** —— 真机上那是文件系统顺序、本来就不确定；
    参考实现在每条会把结果拿去 `sorted()` 的口径上都排过序，所以这里取一个确定的顺序即可
    （Go 侧的假件用同一条规则，两侧才对得上）。
    """

    def __init__(self, case: dict) -> None:
        spec = case.get("fs") or {}
        self.kind: dict[str, str] = {}
        self.order: list[str] = []
        self.content: dict[str, str] = {}
        self.extra_exists: set[str] = set()
        self.modes: dict[str, int] = {}
        for path in spec.get("dirs") or []:
            self._put(str(path), "dir")
        for path in spec.get("files") or []:
            self._put(str(path), "file")
        for path, text in (spec.get("read") or {}).items():
            self.content[str(path)] = str(text)
            self._put(str(path), "file")
        for path in spec.get("exists") or []:
            self.extra_exists.add(str(path))
        for path, mode in (spec.get("modes") or {}).items():
            self.modes[str(path)] = int(mode)

    def _put(self, path: str, kind: str) -> None:
        if path not in self.kind:
            self.order.append(path)
        self.kind[path] = kind

    def _children(self, path: str) -> list:
        prefix = path.rstrip("/") + "/"
        return [item for item in self.order
                if item.startswith(prefix) and "/" not in item[len(prefix):]]

    def _subtree(self, path: str) -> list:
        prefix = path.rstrip("/") + "/"
        return [item for item in self.order if item == path or item.startswith(prefix)]

    def _forget(self, path: str) -> None:
        for item in self._subtree(path):
            if item in self.order:
                self.order.remove(item)
            self.kind.pop(item, None)
            self.content.pop(item, None)

    # ── 问 ──
    def exists(self, path: str) -> bool:
        return path in self.kind or path in self.extra_exists

    def is_file(self, path: str) -> bool:
        return self.kind.get(path) == "file"

    def is_dir(self, path: str) -> bool:
        return self.kind.get(path) == "dir"

    def listdir(self, path: str) -> list:
        return self._children(path)

    def glob(self, pattern: str) -> list:
        return sorted(item for item in self.order if fnmatch.fnmatch(item, pattern))

    # ── 改 ──
    def mkdir(self, path: str, parents: bool = False, exist_ok: bool = False) -> None:
        if self.is_dir(path) and not exist_ok:
            raise FileExistsError(17, "File exists", path)
        if parents:
            for parent in reversed(list(pathlib.PurePosixPath(path).parents)):
                text = str(parent)
                if text not in ("", "/", "."):
                    self._put(text, "dir")
        self._put(path, "dir")

    def remove_all(self, path: str) -> None:
        self._forget(path)

    def remove(self, path: str) -> None:
        if not self.exists(path):
            raise FileNotFoundError(2, "No such file or directory", path)
        self._forget(path)

    def rename(self, source: str, target: str) -> None:
        for item in self._subtree(source):
            moved = target + item[len(source):]
            kind = self.kind.pop(item)
            if moved not in self.kind:
                self.order.append(moved)
            self.kind[moved] = kind
            if item in self.content:
                self.content[moved] = self.content.pop(item)
            self.order.remove(item)

    def write_text(self, path: str, data: str) -> None:
        self._put(path, "file")
        self.content[path] = str(data)

    def write_bytes(self, path: str, data: bytes) -> None:
        self._put(path, "file")
        self.content[path] = data.decode("utf-8", "replace")

    def mode(self, path: str) -> int:
        return self.modes.get(path, 0)


class _FakeHandle:
    """`Path.open("rb")` 的返回：只用到 `read`（一次性给完）+ 上下文管理器。"""

    def __init__(self, data: bytes) -> None:
        self.data = data

    def read(self, _size: int = -1) -> bytes:
        data, self.data = self.data, b""
        return data

    def close(self) -> None:
        return None

    def __enter__(self):
        return self

    def __exit__(self, *exc) -> bool:
        return False


def _read_content(path: str) -> bytes:
    if TREE is not None and str(path) in TREE.content:
        return str(TREE.content[str(path)]).encode("utf-8")
    raise FileNotFoundError(2, "No such file or directory", str(path))


# ── 假"读一台机器"的原语 ──────────────────────────────────────────────────────
def make_runner(case: dict):
    """假 `subprocess.run`：按 argv 命中罐头输出，并**记录每次调用（argv + timeout）**。"""
    table = {tuple(str(a) for a in item["argv"]): item for item in (case.get("probes") or [])}
    default = case.get("probe_default") or DEFAULT_PROBE

    def runner(argv, **kwargs):
        argv = [str(a) for a in argv]
        CALLS.append({"argv": argv, "timeout": int(kwargs.get("timeout", PROBE_TIMEOUT_S))})
        item = table.get(tuple(argv), default)
        if "raise" in item:
            raise _raise_from(item["raise"])
        return types.SimpleNamespace(
            stdout=_blob(item, "stdout", "stdout_b"),
            stderr=_blob(item, "stderr", "stderr_b"),
            returncode=int(item.get("rc", 0)),
        )

    return runner


def make_fetcher(case: dict):
    """假下载器（`install(fetcher=…)` 的**真入参**）：把 `body` 写进假文件系统。

    记录 `{"fetch": [url, dest, timeout]}` —— **下载的 URL、写到哪个路径、超时**全进契约。
    用例没登记的 URL 一律按 `download_default`（默认 `OSError`）—— 于是"金标里不可能有真出网"。
    """
    table = {str(item["url"]): item for item in (case.get("downloads") or [])}
    default = case.get("download_default") or {"raise": "OSError: no such source"}

    def fetcher(url, dest, timeout):
        CALLS.append({"fetch": [str(url), str(dest), int(timeout)]})
        item = table.get(str(url), default)
        if "raise" in item:
            raise _raise_from(item["raise"])
        TREE.write_bytes(str(dest), _blob(item, "body", "body_b"))
        return None

    return fetcher


class _FakeResponse:
    """`urllib.request.urlopen` 的返回（只用到 `read` + 上下文管理器）。"""

    def __init__(self, data: bytes) -> None:
        self.data = data

    def read(self, size: int = -1) -> bytes:
        return self.data if size is None or size < 0 else self.data[:size]

    def __enter__(self):
        return self

    def __exit__(self, *exc) -> bool:
        return False


def make_urlopen(case: dict):
    """假 `urllib.request.urlopen`（`_fetch_text` 用它取 `<url>.sha512` 侧车）。"""
    table = {str(item["url"]): item for item in (case.get("urlopens") or [])}

    def urlopen(url, timeout=None):
        CALLS.append({"urlopen": [str(url), timeout]})
        item = table.get(str(url))
        if item is None or "raise" in item:
            raise urllib.error.URLError("no checksum sidecar")
        return _FakeResponse(str(item.get("text", "")).encode("utf-8"))

    return urlopen


class _FakeMember:
    def __init__(self, name: str, prefix: str) -> None:
        setattr(self, prefix, str(name))


class _FakeArchive:
    """假归档：只给"里面有哪些条目"，`extract` 把条目**写进假文件系统**（绝不真解包）。"""

    def __init__(self, names: list, key: str, kind: str) -> None:
        self.names = [str(name) for name in names]
        self.key = key
        self.kind = kind

    def _entries(self):
        return [_FakeMember(name, self.key) for name in self.names]

    def getmembers(self):
        return self._entries()

    def infolist(self):
        return self._entries()

    def extract(self, member, dest):
        name = getattr(member, self.key)
        CALLS.append({f"{self.kind}_extract": [name, str(dest)]})
        target = pathlib.PurePosixPath(str(dest)) / name
        if name.endswith("/"):
            TREE._put(str(target).rstrip("/"), "dir")
            return None
        TREE._put(str(target), "file")
        return None

    def close(self) -> None:
        return None

    def __enter__(self):
        return self

    def __exit__(self, *exc) -> bool:
        return False


def make_archive_open(case: dict, kind: str):
    """假 `tarfile.open` / `zipfile.ZipFile`：只读"条目名"，不解包、不碰真磁盘。"""
    key = "name" if kind == "tar" else "filename"
    names = ((case.get("archive_members") or {}).get(kind)) or []

    def opener(archive, *args, **kwargs):
        CALLS.append({f"{kind}_open": str(archive)})
        return _FakeArchive(names, key, kind)

    return opener


def fake_expanduser(raw) -> str:
    """`os.path.expanduser` 的替身：只处理 `~` / `~/…`（其余原样透传），入参记进 calls。"""
    CALLS.append({"expanduser": str(raw)})
    text = str(raw)
    if text == "~":
        return HOME_DIR
    if text.startswith("~/"):
        return HOME_DIR + text[1:]
    return text


class FakeEnviron(dict):
    """`os.environ` 的替身：`.get` 也记进 calls（它同样是"读机器"，§10.4 第 67 条）。"""

    def get(self, key, default=None):
        CALLS.append({"environ": str(key)})
        return dict.get(self, key, default)


def make_spec(overrides: dict | None, base_key: str = "maven") -> T.ToolchainSpec:
    """以真表里的某条 spec 为底、按用例覆盖若干字段（合成 spec 用）。"""
    base = REAL[base_key]
    data = {field.name: getattr(base, field.name) for field in dataclasses.fields(base)}
    for key, value in (overrides or {}).items():
        if key.startswith("_"):        # `_base` 之类是本文件自己的指令，不是 spec 字段
            continue
        if key in ("requires", "probe", "urls"):
            value = tuple(str(item) for item in value)
        elif key == "version_urls":
            value = tuple((str(ver), tuple(str(u) for u in urls)) for ver, urls in value)
        data[key] = value
    return T.ToolchainSpec(**data)


def spec_for(case: dict, base_key: str | None = None) -> T.ToolchainSpec:
    key = base_key or case.get("spec_key") or "maven"
    if case.get("spec") is None:
        return REAL[key]
    return make_spec(case["spec"], key)


def seed_specs(case: dict) -> dict | None:
    """给 `_SPECS` 的准备值：`spec`（单条合成 spec，按 `key` 落位）或 `seed`（整张表）。

    两者都没有 → `None`（= 参考实现的"还没加载过"）。
    """
    if "spec" in case:
        key = str(case.get("key") or case.get("spec_key") or "maven")
        return {key: make_spec(case["spec"], str(case.get("spec_key") or "maven"))}
    if "seed" in case:
        return {str(key): make_spec(value, str(value.get("_base") or "maven"))
                for key, value in case["seed"].items()}
    return None


# ── 注入面 ───────────────────────────────────────────────────────────────────
def _snapshot() -> dict:
    return {
        "which": T.shutil.which,
        "run": T.subprocess.run,
        "read_text": pathlib.Path.read_text,
        "is_file": pathlib.Path.is_file,
        "exists": pathlib.Path.exists,
        "is_dir": pathlib.Path.is_dir,
        "iterdir": pathlib.Path.iterdir,
        "mkdir": pathlib.Path.mkdir,
        "write_text": pathlib.Path.write_text,
        "chmod": pathlib.Path.chmod,
        "stat": pathlib.Path.stat,
        "unlink": pathlib.Path.unlink,
        "rename": pathlib.Path.rename,
        "glob": pathlib.Path.glob,
        "open": pathlib.Path.open,
        "rmtree": shutil.rmtree,
        "copyfile": shutil.copyfile,
        "expanduser": T.os.path.expanduser,
        "pathsep": T.os.pathsep,
        "environ": T.os.environ,
        "urlopen": urllib.request.urlopen,
        "taropen": T.tarfile.open,
        "zipfile": T.zipfile.ZipFile,
        "system": platform.system,
        "machine": platform.machine,
        "specs": T._SPECS,
        "host_os": W.host_os,
        "crlf": W.enable_crlf_safe_scripts,
    }


ORIGINALS = _snapshot()


def _fake_read_text(self, encoding=None, errors=None):
    # 例外：工具链表（`SPECS_FILE`）**不是"这台机器"的状态**，而是仓库里的一份数据文件
    # （Go 侧读它的 embed 副本）→ 真读、不进 calls，只把"读了几次"记进结果
    # （docs §10.4 第 68 / 84 条；假掉它 = 整张表变空 = 一切结论都塌）。
    if pathlib.Path(str(self)) == T.SPECS_FILE:
        READS["specs"] += 1
        # 走**导入期**的 `Path.open`：`pathlib.Path.open` 本身也被换掉了，
        # 直接用 `ORIGINALS["read_text"]` 会绕回假 `open`（第一版就这么炸的）。
        with ORIGINALS["open"](self, mode="r", encoding=encoding, errors=errors) as handle:
            return handle.read()
    key = str(self)
    CALLS.append({"read": key})
    if key in TREE.content:
        return TREE.content[key]
    raise FileNotFoundError(2, "No such file or directory", key)


def _fake_is_file(self):
    CALLS.append({"file": str(self)})
    return TREE.is_file(str(self))


def _fake_exists(self):
    CALLS.append({"exists": str(self)})
    return TREE.exists(str(self))


def _fake_is_dir(self):
    CALLS.append({"is_dir": str(self)})
    return TREE.is_dir(str(self))


def _fake_iterdir(self):
    CALLS.append({"iterdir": str(self)})
    return [pathlib.Path(item) for item in TREE.listdir(str(self))]


def _fake_mkdir(self, mode=0o777, parents=False, exist_ok=False):
    CALLS.append({"mkdir": str(self)})
    return TREE.mkdir(str(self), parents=parents, exist_ok=exist_ok)


def _fake_write_text(self, data, encoding=None, errors=None, newline=None):
    CALLS.append({"write": [str(self), str(data)]})
    TREE.write_text(str(self), str(data))
    return len(str(data))


def _fake_chmod(self, mode):
    CALLS.append({"chmod": [str(self), int(mode)]})
    TREE.modes[str(self)] = int(mode)
    return None


def _fake_stat(self):
    CALLS.append({"stat": str(self)})
    if not TREE.exists(str(self)):
        raise FileNotFoundError(2, "No such file or directory", str(self))
    return types.SimpleNamespace(st_mode=TREE.mode(str(self)), st_size=len(
        str(TREE.content.get(str(self), ""))))


def _fake_unlink(self, missing_ok=False):
    CALLS.append({"unlink": str(self)})
    if not TREE.exists(str(self)):
        if missing_ok:
            return None
        raise FileNotFoundError(2, "No such file or directory", str(self))
    TREE.remove_all(str(self))
    return None


def _fake_rename(self, target):
    CALLS.append({"rename": [str(self), str(target)]})
    TREE.rename(str(self), str(target))
    return pathlib.Path(str(target))


def _fake_glob(self, pattern):
    CALLS.append({"glob": [str(self), str(pattern)]})
    base = str(self).rstrip("/")
    return [pathlib.Path(item) for item in TREE.glob(f"{base}/{pattern}")]


def _fake_open(self, mode="r", buffering=-1, encoding=None, errors=None, newline=None):
    CALLS.append({"open": [str(self), str(mode)]})
    return _FakeHandle(_read_content(str(self)))


def fake_rmtree(path, ignore_errors=False):
    CALLS.append({"rmtree": str(path)})
    TREE.remove_all(str(path))
    return None


def fake_copyfile(source, target, **kwargs):
    CALLS.append({"copyfile": [str(source), str(target)]})
    TREE.write_text(str(target), TREE.content.get(str(source), ""))
    return str(target)


def fake_host_os():
    CALLS.append({"host_os": True})
    return HOST_OS


def fake_crlf(paths, say=None):
    CALLS.append({"crlf": [str(path) for path in paths]})
    return [str(path) for path in paths]


HOST_OS = DEFAULT_HOST_OS


@contextlib.contextmanager
def tools_injected(case: dict):
    """把"读/写这台机器"的输入全换掉，**finally 里逐项还原**（docs §11.1 / §10.4 第 47 条）。"""
    global TREE, HOST_OS
    saved = _snapshot()
    TREE = Tree(case)
    HOST_OS = str(case.get("host_os") or DEFAULT_HOST_OS)
    which_table = {str(k): str(v) for k, v in (case.get("which") or {}).items()}
    plat = {"system": "Linux", "machine": "x86_64"}
    plat.update(case.get("platform") or {})
    environ = FakeEnviron({str(k): str(v) for k, v in (case.get("environ") or {}).items()})
    READS["specs"] = 0

    def fake_which(name):
        CALLS.append({"which": str(name)})
        return which_table.get(str(name))

    def fake_system():
        CALLS.append({"platform": "system"})
        return plat["system"]

    def fake_machine():
        CALLS.append({"platform": "machine"})
        return plat["machine"]

    T.shutil.which = fake_which
    T.shutil.rmtree = fake_rmtree
    T.shutil.copyfile = fake_copyfile
    T.subprocess.run = make_runner(case)
    pathlib.Path.read_text = _fake_read_text
    pathlib.Path.is_file = _fake_is_file
    pathlib.Path.exists = _fake_exists
    pathlib.Path.is_dir = _fake_is_dir
    pathlib.Path.iterdir = _fake_iterdir
    pathlib.Path.mkdir = _fake_mkdir
    pathlib.Path.write_text = _fake_write_text
    pathlib.Path.chmod = _fake_chmod
    pathlib.Path.stat = _fake_stat
    pathlib.Path.unlink = _fake_unlink
    pathlib.Path.rename = _fake_rename
    pathlib.Path.glob = _fake_glob
    pathlib.Path.open = _fake_open
    T.os.path.expanduser = fake_expanduser
    T.os.pathsep = str(case.get("pathsep", ":"))
    T.os.environ = environ
    urllib.request.urlopen = make_urlopen(case)
    T.tarfile.open = make_archive_open(case, "tar")
    T.zipfile.ZipFile = make_archive_open(case, "zip")
    platform.system = fake_system
    platform.machine = fake_machine
    W.host_os = fake_host_os
    W.enable_crlf_safe_scripts = fake_crlf
    T._SPECS = seed_specs(case)
    try:
        yield
    finally:
        T.shutil.which = saved["which"]
        T.shutil.rmtree = saved["rmtree"]
        T.shutil.copyfile = saved["copyfile"]
        T.subprocess.run = saved["run"]
        pathlib.Path.read_text = saved["read_text"]
        pathlib.Path.is_file = saved["is_file"]
        pathlib.Path.exists = saved["exists"]
        pathlib.Path.is_dir = saved["is_dir"]
        pathlib.Path.iterdir = saved["iterdir"]
        pathlib.Path.mkdir = saved["mkdir"]
        pathlib.Path.write_text = saved["write_text"]
        pathlib.Path.chmod = saved["chmod"]
        pathlib.Path.stat = saved["stat"]
        pathlib.Path.unlink = saved["unlink"]
        pathlib.Path.rename = saved["rename"]
        pathlib.Path.glob = saved["glob"]
        pathlib.Path.open = saved["open"]
        T.os.path.expanduser = saved["expanduser"]
        T.os.pathsep = saved["pathsep"]
        T.os.environ = saved["environ"]
        urllib.request.urlopen = saved["urlopen"]
        T.tarfile.open = saved["taropen"]
        T.zipfile.ZipFile = saved["zipfile"]
        platform.system = saved["system"]
        platform.machine = saved["machine"]
        W.host_os = saved["host_os"]
        W.enable_crlf_safe_scripts = saved["crlf"]
        T._SPECS = saved["specs"]
        TREE = None
        HOST_OS = DEFAULT_HOST_OS
        CALLS.clear()


def _assert_restored() -> None:
    """收尾自检：29 个模块级名字（含 `_SPECS` 与本文件自己的 `TREE`）必须都回到开跑前的身份。

    这条是"漏还原"的第一道警报 —— 漏了的话，同一次 pytest 进程里**排在后面的域**
    （字母序里 `toolchain` 之后是 `winhost`）会拿到假的文件系统 / 假的 PATH 而变红，
    而那种红看起来像"那个域自己坏了"（docs §10.4 第 47 / 84 条）。
    """
    now = _snapshot()
    leaked = [name for name, value in ORIGINALS.items() if now[name] is not value]
    if TREE is not None:
        leaked.append("TREE")
    if HOST_OS != DEFAULT_HOST_OS:
        leaked.append("HOST_OS")
    if leaked:
        raise AssertionError("regen 没有还原这些模块级名字：" + "、".join(leaked))


# ── 逐条用例 ─────────────────────────────────────────────────────────────────
def spec_dict(spec) -> dict | None:
    if spec is None:
        return None
    return {field.name: jsonable(getattr(spec, field.name))
            for field in dataclasses.fields(spec)}


def plan_dict(plan) -> dict | None:
    if plan is None:
        return None
    return {field.name: jsonable(getattr(plan, field.name))
            for field in dataclasses.fields(plan)}


def _paths(mapping) -> dict | None:
    """`{"17": "/tools/java-17"}` → `{"17": Path(…)}`（参考实现吃 Path）。"""
    if mapping is None:
        return None
    return {str(key): pathlib.Path(str(value)) for key, value in mapping.items()}


def _opt(case: dict, *names) -> dict:
    """只把用例里**真的写了**的关键字入参传下去（"没写" ≠ "写了 null"，§10.4 第 12/22 条）。"""
    return {name: case[name] for name in names if name in case}


def dispatch(case: dict):
    fn = case["fn"]
    if fn == "load_specs":
        table = T.load_specs()
        return {"keys": list(table), "reads": READS["specs"],
                "specs": {key: spec_dict(value) for key, value in table.items()}}
    if fn == "specs":
        def once() -> dict:
            if case.get("op", "specs") == "get_spec":
                value = T.get_spec(case["key"])
                return {"reads": READS["specs"], "spec": spec_dict(value)}
            table = T.specs()
            return {"keys": list(table), "reads": READS["specs"]}

        result = once()
        for _ in range(int(case.get("repeat", 1)) - 1):
            result = once()
        result["reads_total"] = READS["specs"]   # 调几次都只有"第一次"真读表（缓存生效）
        return result
    if fn == "tools_dir":
        return str(T.tools_dir(case.get("config")))
    if fn == "shim_dir":
        return str(T.shim_dir(case.get("config")))
    if fn == "install_dir":
        return str(T.install_dir(spec_for(case), case.get("config")))
    if fn == "supported_versions":
        return list(T.supported_versions(spec_for(case)))
    if fn == "parse_version":
        return list(T.parse_version(case.get("text")))
    if fn == "version_ok":
        return T.version_ok(case.get("version"), case.get("minimum"))
    if fn == "platform_tokens":
        return list(T._platform_tokens(case.get("platform_name", ""),
                                       spec_key=case.get("spec_key", "")))
    if fn == "urls_for":
        return list(T.urls_for(spec_for(case), case.get("version", ""),
                               platform_name=case.get("platform_name", "")))
    if fn == "probe_version":
        return T._probe_version(spec_for(case), case.get("exe"))
    if fn == "host_tool":
        return list(T.host_tool(spec_for(case)))
    if fn == "installed_tool":
        base = T.installed_tool(spec_for(case), case.get("config"))
        return str(base) if base is not None else None
    if fn == "resolve":
        root = case.get("root")
        host = case.get("host")
        plan = T.resolve(case["key"], pathlib.Path(root) if root is not None else None,
                         case.get("config"),
                         host=(host[0], host[1]) if host is not None else None,
                         docker_available=case.get("docker_available"),
                         runtime_ok=case.get("runtime_ok"))
        return plan_dict(plan)
    if fn == "resolve_for_project":
        root = case.get("root")
        host = case.get("host")
        plans = T.resolve_for_project(
            pathlib.Path(root) if root is not None else None, case.get("config"),
            case.get("local_hint", ""), host=host,
            docker_available=case.get("docker_available"),
            runtime_ok=case.get("runtime_ok"))
        return [plan_dict(plan) for plan in plans]
    if fn == "plan_ok":
        return T.Plan(key="k", title="t", kind=case["kind"], detail="").ok
    if fn == "plan_label":
        return T.Plan(key="k", title="t", kind=case["kind"], detail="").label

    # ── 安装面（P2 第十三块）────────────────────────────────────────────────
    # 这一半的每一组都统一成 `{"value": …, "error": …}`：成功给值、失败给**掩码过类名**的
    # 用户可见文案（参考实现这里是抛异常；两侧异常体系不同，见 docs §10.2）。
    if fn in INSTALL_FACE_FNS:
        try:
            return {"value": jsonable(_install_face(case)), "error": None}
        except Exception as exc:                 # noqa: BLE001 — 用户看到的就是这句话
            return {"value": None, "error": mask_exc(str(exc))}
    raise SystemExit(f"未知 fn：{fn}")           # pragma: no cover - 用例写错就当场炸，别静默


#: 安装面那些"会抛异常、于是结果要带 error 槽"的 fn。
INSTALL_FACE_FNS = frozenset({
    "archive_name", "extract_tar", "extract_zip", "sha512", "install",
    "container_command", "container_command_windows", "shim_script", "shim_script_windows",
    "shim_path", "write_shim", "prepare_user_tool", "prepare_container_shim",
    "normalize_java_version", "java_version_for", "node_version_for", "go_version_for",
    "python_version_for", "installed_java_dirs", "java_plan", "node_plan", "tool_plan",
    "go_plan", "python_plan", "toolchain_env", "list_installed", "remove",
})


def _install_face(case: dict):
    """安装面的逐条分发（返回**值**；抛出去的异常由 `dispatch` 折成 `error`）。"""
    fn = case["fn"]
    say = lambda msg: CALLS.append({"say": mask_exc(str(msg))})   # noqa: E731 — 进度文案也掩码
    if fn == "archive_name":
        return T._archive_name(str(case["url"]))
    if fn == "extract_tar":
        return _extract_names(T._safe_extract_tar, case)
    if fn == "extract_zip":
        return _extract_names(T._safe_extract_zip, case)
    if fn == "sha512":
        return T._sha512(pathlib.Path(str(case["path"])))
    if fn == "install":
        return str(T.install(spec_for(case), case.get("config"),
                             progress=say,
                             fetcher=make_fetcher(case),
                             timeout=int(case.get("timeout", INSTALL_TIMEOUT_S)),
                             version=str(case.get("version", ""))))
    if fn == "container_command":
        return T.container_command(spec_for(case), bool(case.get("mount_m2", False)))
    if fn == "container_command_windows":
        return T.container_command_windows(spec_for(case), bool(case.get("mount_m2", False)))
    if fn == "shim_script":
        return T.shim_script(spec_for(case), str(case.get("fallback", "")),
                             str(case.get("wrapper", "")))
    if fn == "shim_script_windows":
        return T.shim_script_windows(spec_for(case), str(case.get("fallback", "")),
                                     str(case.get("wrapper", "")))
    if fn == "shim_path":
        return str(T.shim_path(spec_for(case), case.get("config"),
                               platform_name=case.get("platform_name", "")))
    if fn == "write_shim":
        return str(T.write_shim(spec_for(case), str(case.get("fallback", "")),
                                case.get("config"),
                                platform_name=case.get("platform_name", "")))
    if fn == "prepare_user_tool":
        return str(T.prepare_user_tool(
            spec_for(case), case.get("config"), progress=say,
            fetcher=make_fetcher(case),
            timeout=int(case.get("timeout", INSTALL_TIMEOUT_S))))
    if fn == "prepare_container_shim":
        return str(T.prepare_container_shim(spec_for(case), case.get("config"),
                                            platform_name=case.get("platform_name", "")))
    if fn == "normalize_java_version":
        return T.normalize_java_version(case.get("text"))
    if fn == "java_version_for":
        return T.java_version_for(case.get("root"))
    if fn == "node_version_for":
        return T.node_version_for(case.get("root"))
    if fn == "go_version_for":
        return T.go_version_for(case.get("root"))
    if fn == "python_version_for":
        return T.python_version_for(case.get("root"))
    if fn == "installed_java_dirs":
        return {key: str(value) for key, value in
                T.installed_java_dirs(case.get("config")).items()}
    if fn in ("java_plan", "node_plan", "go_plan", "python_plan"):
        kw = _opt(case, "host_version")
        if "installed" in case:
            kw["installed"] = _paths(case["installed"])
        funcs = {"java_plan": T.java_plan, "node_plan": T.node_plan,
                 "go_plan": T.go_plan, "python_plan": T.python_plan}
        return funcs[fn](case.get("root"), case.get("config"), **kw)
    if fn == "tool_plan":
        kw = _opt(case, "host_version", "prefix")
        kw["needed"] = str(case.get("needed", ""))
        if "installed" in case:
            kw["installed"] = _paths(case["installed"])
        return T.tool_plan(str(case["key"]), case.get("root"), case.get("config"), **kw)
    if fn == "toolchain_env":
        return T.toolchain_env(case.get("config"),
                               platform_name=case.get("platform_name", ""))
    if fn == "list_installed":
        return T.list_installed(case.get("config"))
    if fn == "remove":
        return T.remove(str(case["key"]), case.get("config"))
    raise SystemExit(f"未知安装面 fn：{fn}")      # pragma: no cover


def _extract_names(func, case: dict) -> list:
    """`_safe_extract_tar` / `_safe_extract_zip`：把"哪些条目真的落了盘"记下来。

    归档访问原语（`tarfile.open` / `zipfile.ZipFile`）是第三方库的细节、**不是"读机器"**；
    这里冻的是**路径裁决**（绝对路径 / `..` → 报错；`strip_components` 剥几层）。
    "归档从哪来"由 `install` 组的假解包器承载（那一组的 `calls` 里有 `tar_open`/`tar_extract`）。
    """
    CALLS.clear()
    try:
        func(pathlib.Path(str(case["archive"])), pathlib.Path(str(case["dest"])),
             int(case.get("strip", 0)))
    except Exception:
        CALLS.clear()
        raise
    names = [item[key][0] for item in CALLS
             for key in ("tar_extract", "zip_extract") if key in item]
    CALLS.clear()
    return names


def run_case(case: dict) -> dict:
    """跑一条用例 → `{"result": ..., "calls": [...]}`（与其余域同形）。"""
    CALLS.clear()
    with tools_injected(case):
        result = dispatch(case)
        calls = jsonable([dict(item) for item in CALLS])
    CALLS.clear()
    if case.get("sort_calls"):
        # 参考实现这里遍历的是 set 字面量 → 顺序由哈希决定、进程间不确定。
        # 于是这一组冻的是**集合**、不是顺序（用例自己声明 `sort_calls`）。
        calls = sorted(calls, key=lambda item: json.dumps(item, sort_keys=True,
                                                          separators=(",", ":"),
                                                          ensure_ascii=False))
    return {"result": jsonable(result), "calls": calls}


PLAN_KINDS = ("wrapper", "host", "user", "install", "container", "none", "weird")


def build(cases: dict) -> dict:
    out: dict = {}
    out["constants"] = {
        "SPECS_FILE": T.SPECS_FILE.name,
        "PROBE_TIMEOUT_S": PROBE_TIMEOUT_S,
        "DEFAULT_TOOLS_DIR": "~/.deployfix/tools",
        "WRAPPER_FILES": dict(T.WRAPPER_FILES),
        "WRAPPER_FILES_WINDOWS": dict(T.WRAPPER_FILES_WINDOWS),
        "NEED_MAP": {str(key): {"requires": list(value[0]), "tools": list(value[1])}
                     for key, value in T.NEED_MAP.items()},
        "PLAN_LABELS": {kind: T.Plan(key="k", title="t", kind=kind, detail="").label
                        for kind in PLAN_KINDS},
        "INSTALL_TIMEOUT_S": INSTALL_TIMEOUT_S,
        "CHECKSUM_TIMEOUT_S": CHECKSUM_TIMEOUT_S,
        "JAVA_NORMALIZE": dict(T._JAVA_NORMALIZE),
    }
    groups = (
        ("load_specs_cases", "load_specs"),
        ("specs_cases", "specs"),
        ("tools_dir_cases", "tools_dir"),
        ("version_cases", "version"),
        ("platform_cases", "platform"),
        ("urls_cases", "urls"),
        ("probe_cases", "probe"),
        ("installed_cases", "installed"),
        ("resolve_cases", "resolve"),
        ("project_cases", "project"),
        ("plan_cases", "plan"),
        ("archive_name_cases", "archive_name"),
        ("sha512_cases", "sha512"),
        ("extract_cases", "extract"),
        ("install_cases", "install"),
        ("shim_cases", "shim"),
        ("shim_write_cases", "shim_write"),
        ("project_version_cases", "project_version"),
        ("plans_cases", "plans"),
        ("env_cases", "env"),
        ("listing_cases", "listing"),
    )
    for cases_group, expected_group in groups:
        out[expected_group] = {case["id"]: run_case(case)
                               for case in cases.get(cases_group, [])}
    _assert_restored()
    return {"note": "由 regen.py 跑参考实现生成（`which` / 子进程探版本 / 文件系统（读**写**两面）/ "
                    "expanduser / environ / pathsep / platform / 下载器 / `.sha512` 侧车 / 解包器 / "
                    "winhost.host_os / CRLF 修正 / 模块级 `_SPECS` 全是注入的，**不读本机状态、"
                    "不起任何子进程、不出网、不解包**；仓库里的 `services/toolchains.toml` 走真读"
                    "且只记次数 —— 它是单一事实来源，假掉它整张表就空了）。报错只冻'给用户看的"
                    "怎么办'那一半，异常类名前缀掩码成 `<EXC>`。**不要手改**", **out}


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
    print("已写 expected.json：" + "、".join(
        f"{key} {len(expected[key])}"
        for key, _ in (("load_specs", 0), ("specs", 0), ("tools_dir", 0), ("version", 0),
                       ("platform", 0), ("urls", 0), ("probe", 0), ("installed", 0),
                       ("resolve", 0), ("project", 0), ("plan", 0), ("archive_name", 0),
                       ("sha512", 0), ("extract", 0), ("install", 0), ("shim", 0),
                       ("shim_write", 0), ("project_version", 0), ("plans", 0), ("env", 0),
                       ("listing", 0))))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
