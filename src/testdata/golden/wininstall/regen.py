r"""`wininstall/*` 金标的参考侧生成器（P4 第五块）。

用法（**在 ext4 沙盒里跑**，输出写回 D: 权威副本）：

    # 一致性检查（内循环最常用 —— 走 inner.sh；别手敲 uv run：那会去校验/同步依赖）
    bash /mnt/d/.new_project/_scratch/inner.sh regen wininstall

    # 重新生成（改完 cases.json 或参考实现之后）
    bash /mnt/d/.new_project/_scratch/inner.sh regen wininstall \
        --out-dir /mnt/d/.new_project/deployfix/testdata/golden/wininstall

Go 侧对位的包是 `internal/install/win`：守卫在 `assembly_test.go`，重放在 `golden_test.go`。

**这一层冻的是什么**（判据 | 参考实现 | 冻住的是）：

| 判据 | 参考实现 | 冻住的是 |
|---|---|---|
| 静默/交互参数 | `win_setup.parse_args` | 11 个开关的**顺序扫描**语义（`/S` 家族、`--dir` 别名、`--root=` 取**原串**、末尾悬空的 `--root`/`--json` 整个忽略） |
| ARP 条目 | `win_setup.register_arp` / `unregister_arp` / `arp_last_error` | **八个值的键名 / 类型 / 正文与写入次序**、`EstimatedSize` 只在 `size_kb` 非零时**追加在最后**、两条卸载命令的二选一、HKCU（D4 免提权）、三条短路的**次序**与措辞 |
| 内嵌产物认法 | `win_setup.payload_zip` / `_looks_like_payload` | 四个 glob 的**优先级**、以及"里面真有 `DeployFix.exe`"这条确认（PyInstaller 自己的 `base_library.zip` 就排在里面） |
| 内嵌引擎包 | `win_setup.bundled_engine_zip` | 标准名 + 两个老名字的兜底、`_version_key` 用 **stem** 的数字串、`or (0,)`、`max` 的 `(key, name)` 次序 |
| 产物版本 | `win_installer._version_from_zip` | 三步的**次序**：包里清单 → 摊开问 `<exe> version`（正则取**最后**个）→ 文件名（正则取**第一个**）；第一步打不开包**不吞** |
| 逐文件哈希 | `win_installer.file_sha256` | 分块读（`1 << 20`）之后那份 hex（与 `client_installer._sha256` 同一口径） |
| winget 三件套 | `win_installer.winget_manifests` | 三份 YAML 的**逐字节正文**（schema 行、`InstallerSwitches` 三处同名开关、`AppsAndFeaturesEntries` 三个字段、`InstallerSha256` 大写）、`newline="\n"` 写盘、`安装器不存在：` 的文案 |
| 微软校验器 | `win_installer.validate_manifest` / `install_from_manifest` | 判定用**退出码 + 输出里没有 warning/error**（不匹配本地化文案）、没有 winget 时的两条不同措辞（一条带"没法校验"、一条不带）、`--accept-*` 三个固定开关与追加的 extra |
| 引擎包定位 | `win_installer.find_engine_bundle` | **两个根**的先后（`payload.parent.parent` → `...parent`）、每个根里"标准名优先、老布局兜底"、找不到不是错误 |
| 安装根环境变量 | `win_setup.default_root_from_env` | `DEPLOYFIX_SETUP_ROOT`（winget 场景下没法传命令行参数） |
| 结果 JSON | `win_setup._write_result` | `--json` 优先于 `DEPLOYFIX_SETUP_RESULT`、两者都空则**什么都不做**、`json.dumps(indent=2)` 的字节、写失败**吞掉** |
| 装完前置检查 | `win_setup.check_prereqs` | 四项的**次序与文案**（LLM key 的四个占位前缀、Docker 三档 detail、git 的 `PATH 上没有 git`、引擎包的两句话）、只报事实不猜 |
| 安装编排 | `win_setup.perform_install` | 结果 dict 的**十个键**、进度五档文案、`--dry-run` 的两条路（给了开关 vs 实地探一次）、ARP 成败两种日志、引擎包拷贝成败两种日志、Docker 三档 |
| 安装向导 | `win_setup.interactive_wizard` + `_ask_yes_no` | 三段标题与每一问的**提示语逐字**、回车取默认、`q` 取消、Docker 五种分支（ready / `--with-docker` / `--no-docker` / blocked / 现场问）、摘要六行、最终确认 |
| 口径常量 | 两个模块的模块级常量 | 14 项会被 winget / 微软校验器 / 「应用和功能」读到的口径 |

**注入面**（每一条都是"读机器 / 写机器 / 起子进程 / 读注册表 / 读时钟"）：

| 参考实现里的名字 | 换成 |
|---|---|
| `win_setup.Path` / `win_installer.Path` | 假 `Path`（读**写**两面：`is_file` / `is_dir` / `exists` / `stat` / `read_text` / `glob` / `rglob` / `write_text` / `open` / `mkdir` / `expanduser`） |
| `win_setup.os` / `win_installer.os` | 假 `os`（`name` + `environ`；其余属性转发真 `os`） |
| `win_setup.sys` | 假 `sys`（`_MEIPASS` 由用例给；其余转发真 `sys`） |
| ~~`win_setup.bundled_engine_zip`~~ | **不注入**：`perform_install` 里那一句走**真实现**（它的输入全是假件：假 `sys` 的 `_MEIPASS` + 假 `Path.glob`）—— 于是"引擎包怎么被认出来"这一条判据**只有一份实现**，`perform_install` 那几条用例里也**逐条**看得到 `glob` / `is_file` |
| `win_installer.shutil` / `win_installer.subprocess` | 假 `shutil`（`which` / `copy2` / `rmtree`）/ 假 `subprocess.run` |
| `sys.modules["winreg"]` | 假 winreg（`CreateKeyEx` / `SetValueEx` / `OpenKey` / `DeleteKeyEx` 只记账；`KEY_*` / `REG_*` 与 `HKEY_CURRENT_USER` 照真值） |
| `sys.modules["shutil"]` | **函数内 import 的那一份**（`check_prereqs` / `perform_install` 里 `import shutil`） |
| `sys.modules["tempfile"]` | 假 `mkdtemp`（返回用例给的固定路径） |
| `sys.modules["zipfile"]` | 假 `ZipFile`（**只记条目名与单条内容，不真解包**；`extractall` 按用例声明铺进假文件系统） |
| `sys.modules["deployfix.client_installer"]` | 假模块（`install` / `status` / `default_root` 只记账）—— **不碰真安装器** |
| `sys.modules["deployfix.docker_setup"]` | 假模块（`plan_docker` / `detect_docker` / `install_docker`）—— **绝不真去装 Docker**（D4） |
| `sys.modules["deployfix.artifacts"]` | 假模块（`find_artifacts` 只记账；真索引那一份由金标域 `artifacts` 冻） |

**一次真子进程、一次真连接、一次真写盘、一次真改注册表、一次真解包都没有。**
生产闸门（默认关着的那三道）**不进本域契约**：重放走的永远是**注入的假件**；
"闸门关着时一次都不碰机器 + 措辞是'这一步没做'而不是'试过了但失败'"
由 `internal/install/win` 的守卫单测（`assembly_test.go`）与真机验收 `acceptance/45` 单独钉。

**六条记账口径（写在这里，Go 侧假件逐条对齐）**：

1. **取值原语不进 `calls`**：`Environ` / `OSName` / `HomeDir` / `EmbeddedBase` / `GateEnv` /
   `ErrorType` 是**输入**（由 `cases.json` 的 `env` / `machine` 字段喂），契约由**结果**证明；
   进 `calls` 的只有"动作"：文件系统读写、glob/rglob、zip 开包与取条目、解包、子进程、
   `which`、`mkdtemp`、注册表三件事、以及四个"薄转发"（`client_*` / `docker_*` / `artifacts`）。
2. **`file_sha256` 的最后一次空读不进契约**：`while block := fh.read(chunk)` 的终止那次
   `read()` 返回空串，它只是循环条件；假 `Path.open("rb")` 的 `read()` **只在返回非空时记账**。
   所以 Go 侧假件记 `open` + **一次** `read`。
3. **`write_text` 记的是换行翻译之后**的文本。
4. **假 `glob` 返回排序后的候选**（真 `pathlib.glob` 是 OS 顺序）：参考实现自己 `sorted` 的
   那两处（`payload_zip`）与**没带 `sorted`** 的那一处（`bundled_engine_zip`）因此都稳定；
   `rglob` **不排序**（`_version_from_zip` 取第一个，用例里显式声明顺序）。
5. **假 `ZipFile` 在"第一次真的用到"时记 `zip`**（`namelist` / `open` / `extractall`），
   `__init__` 不记账 —— 于是 `_version_from_zip` 的第二步（解包）在两侧都只多出
   `zip` + `extractzip` 两条（Go 侧的 `ExtractZip` 假件照同一条口径记）。
6. **`register_arp` 写注册表的次序 = dict 的插入序**：`create_registry_key` 一条 +
   每个值一条 `set_registry_value`（**值名 / 类型名 / 值**三字段）。
   `KEY_WRITE` 之类的**访问级别不进契约**（Python 的 `winreg` 常量在 Go 侧没有对位）；
   它由真机验收 `acceptance/45` 的源码层断言钉住。

**两条路径的"有意差异"（Go 侧实现时逐条写清，金标里不出现它们）**：

- `winget_manifests` 的 **`out_dir` 缺省值**（`artifacts.artifacts_dir() / "winget"`）在 Go 侧
  走 `internal/artifacts` 的**当前工作目录**口径 —— 金标一律**显式给 out_dir**，
  缺省那条路只在真机验收里跑。
- `_ask_yes_no` 的"无效输入 → 再问一次"那句提示，参考实现走的是**内建 `print`**（不是传进来的
  `say`），Go 侧走 `say` —— 所以金标里**不喂无效输入**，那条语义由单测
  `TestAskYesNoRepromptsOnGarbage` 冻。

**异常分支只冻类名**（掩码成 `<EXC>`，不带正文）：Go 的 `error` 文本本来就不该逐字对齐
Python 的异常形状。**例外**：`register_arp` 的错误文案是**用户会看到的实话**
（`f"{type(exc).__name__}: {exc}"`），所以它连正文一起冻 —— 两侧都由**注入的假件**提供
（Go 侧 `ErrorType` 与 `err.Error()` 都来自用例声明）。

**敏感值一律掩码**：`_mask()` + `build()` 里的泄漏自查（掩码必须被真值喂过，
否则"掩码坏了"与"没有敏感值"长得一模一样）。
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
import tempfile as real_tempfile
import zipfile as real_zipfile

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]  # testdata/golden/<域>/regen.py → deployfix/
sys.path.insert(0, str(ROOT.parent / "python-reference"))   # `_ref`（参考实现已归档）
from _ref import ensure_on_path  # noqa: E402  （找不到会响亮回错，绝不静默）

ensure_on_path()

# ── 参考实现（**逐文件 import**，不许 `import deployfix`）──────────────────────
# import 次序按 isort 口径（`import X` 在 `from X import …` 之前）——
# **纯风格等价改写**（第六批合并轮修的 `ruff I001`）：两侧跑出来的 `expected.json` 逐字节相同
# （sha256 前后都是 `c64fd61e…`，证据见 `_scratch/merge6/regen_sha_before.sh`）。
import deployfix as PKG  # noqa: E402
from deployfix import win_installer as WI  # noqa: E402
from deployfix import win_setup as WS  # noqa: E402

# ── 资源表（这一域没有真资源文件要拷）────────────────────────────────────────
RESOURCES: tuple = ()

# ── 记账（`calls`）────────────────────────────────────────────────────────────
CALLS: list = []
PYHOME = str(pathlib.Path.home())

# 虚拟机器状态（每一条用例重装一次）
FS_FILES: dict = {}
FS_DIRS: set = set()
FS_GLOB: dict = {}
FS_RGLOB: dict = {}
ZIPS: dict = {}
RUNS: dict = {}
WHICH: dict = {}
MACHINE = {"osname": "posix", "home": PYHOME, "embed": "/app/meipass", "mkdtemp": []}
ENVIRON: dict = {}
REGISTRY: dict = {}
CLIENT: dict = {}
DOCKER: dict = {}
ARTIFACTS: dict = {}
COPIES: dict = {}
ASKS: list = []
_ABSENT = object()

_MODULE_KEYS = (
    ("mod_winreg", "winreg"),
    ("mod_shutil", "shutil"),
    ("mod_tempfile", "tempfile"),
    ("mod_zipfile", "zipfile"),
    ("mod_client_installer", "deployfix.client_installer"),
    ("mod_docker_setup", "deployfix.docker_setup"),
    ("mod_artifacts", "deployfix.artifacts"),
)
_ATTR_KEYS = (
    ("attr_client_installer", "client_installer"),
    ("attr_docker_setup", "docker_setup"),
    ("attr_artifacts", "artifacts"),
)


def rec(op: str, *payload) -> None:
    """`calls` 记账宏：一条调用 = `{op: 参数}`（一个参数）或 `{op: [参数, …]}`（多个）。"""
    if len(payload) == 0:
        CALLS.append({op: True})
    elif len(payload) == 1:
        CALLS.append({op: jsonable(payload[0])})
    else:
        CALLS.append({op: [jsonable(item) for item in payload]})


def rec_run(argv, timeout, env) -> None:
    """子进程那一类**三条平铺字段**（与金标域 `install` 的口径逐字相同）。"""
    CALLS.append({"run": jsonable(list(argv)), "timeout": jsonable(timeout),
                  "env": jsonable(env) if env is not None else None})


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


class _ReadHandle:
    """`Path.open("rb")` 的句柄：`read(chunk)` **只在返回非空时记账**（口径 ②）。"""

    def __init__(self, path: str):
        self._path = path
        self._pos = 0

    def __enter__(self):
        return self

    def __exit__(self, *_exc):
        return False

    def read(self, chunk=None):
        data = FS_FILES.get(self._path, "").encode("utf-8")
        size = chunk if chunk else len(data)
        out = data[self._pos:self._pos + size]
        if out:
            rec("read", self._path)
        self._pos += len(out)
        return out

    def close(self):
        return None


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
        text = self._value
        if text in ("/", "."):
            return ""
        return text.rsplit("/", 1)[-1]

    @property
    def parent(self):
        return FakePath(_parent(self._value))

    @property
    def stem(self):
        name = self.name
        index = name.rfind(".")
        if index <= 0:
            return name
        return name[:index]

    def expanduser(self):
        text = self._value
        if text == "~":
            return FakePath(MACHINE["home"])
        if text.startswith("~/"):
            return FakePath(MACHINE["home"].rstrip("/") + text[1:])
        return self

    def resolve(self):
        """`Path(p).resolve()` —— **只在 `payload_zip` 的"默认参数求值"里被碰到**。

        参考实现那一行是 `getattr(sys, "_MEIPASS", Path(__file__).resolve().parent)`
        —— Python **先把默认值算出来再传给 `getattr`**（`_MEIPASS` 在不在都一样）。
        所以这条缝必须存在，否则假件上会抛 `AttributeError`（实测抓到过：整组
        `payload_zip_*` 用例全变成 `{"error": "<EXC>"}`）。

        **不记账**：那个默认值在所有用例里都不会被用到（用例总给 `_MEIPASS`），
        让假件在这里记一笔只会把"真读机器"与"白算一次"混在一起。
        """
        return self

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
        if self._value in FS_FILES:
            return _Stat(len(FS_FILES[self._value].encode("utf-8")))
        raise FileNotFoundError(2, "No such file or directory")

    def read_text(self, encoding="utf-8", errors=None):
        rec("read_text", self._value)
        if self._value not in FS_FILES:
            raise FileNotFoundError(2, "No such file or directory")
        text = FS_FILES[self._value]
        if encoding == "utf-8-sig" and text.startswith("\ufeff"):
            text = text[1:]
        return text

    def write_text(self, text, encoding="utf-8", newline=None):
        text = str(text)
        if newline == "\r\n":
            text = text.replace("\n", "\r\n")
        rec("write_text", self._value, text)
        FS_FILES[self._value] = text

    def open(self, mode="r", *args, **kwargs):
        rec("open", self._value, mode)
        return _ReadHandle(self._value)

    def mkdir(self, parents=False, exist_ok=False):
        rec("mkdir", self._value, bool(parents), bool(exist_ok))
        chain = []
        current = self._value
        while current and current != "/":
            chain.append(current)
            current = _parent(current)
        if self._value.startswith("/"):
            chain.append("/")
        FS_DIRS.update(chain)

    def glob(self, pattern):
        rec("glob", self._value, str(pattern))
        return [FakePath(item) for item in sorted(FS_GLOB.get((self._value, str(pattern)), []))]

    def rglob(self, pattern):
        rec("rglob", self._value, str(pattern))
        return [FakePath(item) for item in FS_RGLOB.get((self._value, str(pattern)), [])]


# ── 假 shutil / subprocess ──────────────────────────────────────────────────
def fake_which(name):
    rec("which", str(name))
    return WHICH.get(str(name), "")


def fake_copy2(src, dst, **kwargs):
    rec("copy2", str(src), str(dst))
    error = COPIES.get(str(src))
    if error:
        raise OSError(error)
    FS_FILES[str(dst)] = FS_FILES.get(str(src), "")
    return str(dst)


def fake_rmtree(path, ignore_errors=False):
    rec("rmtree", str(path))
    prefix = _norm(path).rstrip("/") + "/"
    for key in [item for item in FS_FILES if item == _norm(path) or item.startswith(prefix)]:
        FS_FILES.pop(key, None)
    FS_DIRS.difference_update([item for item in FS_DIRS
                               if item == _norm(path) or item.startswith(prefix)])


class _FakeShutil:
    which = staticmethod(fake_which)
    copy2 = staticmethod(fake_copy2)
    rmtree = staticmethod(fake_rmtree)
    copy = staticmethod(real_shutil.copy)
    copytree = staticmethod(real_shutil.copytree)


class _Completed:
    def __init__(self, code: int, out: str, err: str):
        self.returncode = code
        self.stdout = out
        self.stderr = err


def fake_run(args, **kwargs):
    argv = [str(item) for item in args]
    key = " ".join(argv)
    env = kwargs.get("env")
    rec_run(argv, kwargs.get("timeout"), env)
    if key in RUNS and RUNS[key] is None:
        raise FileNotFoundError(2, "No such file or directory")
    row = RUNS.get(key) or {}
    return _Completed(int(row.get("rc") or 0), str(row.get("stdout") or ""),
                      str(row.get("stderr") or ""))


class _FakeSubprocess:
    TimeoutExpired = real_subprocess.TimeoutExpired
    CalledProcessError = real_subprocess.CalledProcessError
    run = staticmethod(fake_run)


# ── 假 os / sys ─────────────────────────────────────────────────────────────
class _FakeOS:
    def __init__(self):
        self.environ = ENVIRON
        self.name = MACHINE["osname"]

    def __getattr__(self, item):
        return getattr(real_os, item)


class _FakeSys:
    def __init__(self, meipass):
        self._MEIPASS = meipass

    def __getattr__(self, item):
        return getattr(sys, item)


# ── 假 tempfile ─────────────────────────────────────────────────────────────
class _FakeTempfile:
    @staticmethod
    def mkdtemp(prefix="tmp", suffix="", dir=None):
        rec("mkdtemp", str(prefix))
        if not MACHINE["mkdtemp"]:
            raise AssertionError("用例没有声明 mkdtemp 的返回路径")
        return MACHINE["mkdtemp"].pop(0)

    @staticmethod
    def gettempdir():
        # **这一条没有被任何用例走到**（参考实现只用 `mkdtemp`）；留着是为了让
        # 真 `tempfile` 与假件同形。另外它也是"真 `tempfile` 必须留在 `sys.modules` 里"
        # 的那条**身份约束**的落点：`_mask()` 在注入窗口之外会 `import tempfile`
        # —— 若这里不是真模块，`_assert_restored()` 会当场看见"多出来一条"。
        return real_tempfile.gettempdir()


# ── 假 zipfile（**只记条目名与单条内容，不真解包**）────────────────────────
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
    """`__init__` **不记账** —— 口径 ⑤：第一次真的用到时才记 `zip`。"""

    def __init__(self, path, *args, **kwargs):
        self._path = _norm(path)
        self._recorded = False
        if self._path not in ZIPS:
            raise FileNotFoundError(2, "No such file or directory")

    def _touch(self):
        if not self._recorded:
            rec("zip", self._path)
            self._recorded = True

    def __enter__(self):
        return self

    def __exit__(self, *_exc):
        return False

    def namelist(self):
        self._touch()
        return list(ZIPS[self._path]["names"])

    def open(self, info):
        self._touch()
        name = getattr(info, "filename", str(info))
        rec("zip_open", name)
        entries = ZIPS[self._path]["read"]
        if name not in entries:
            raise KeyError(name)
        return _ZipHandle(str(entries[name]).encode("utf-8"))

    def extractall(self, target):
        self._touch()
        rec("extractzip", self._path, str(target))
        base = _norm(target)
        FS_DIRS.add(base)
        for rel, text in (ZIPS[self._path]["extract"] or {}).items():
            FS_FILES[base + "/" + rel.lstrip("/")] = str(text)


class _FakeZipfile:
    ZipFile = _FakeZipFile
    ZIP_DEFLATED = real_zipfile.ZIP_DEFLATED
    # **`_looks_like_payload` 的 `except (OSError, zipfile.BadZipFile)` 会读这个名字**：
    # 假模块上少一个属性 ⇒ 那句 `except` 自己抛 `AttributeError`（实测抓到过一次：
    # 结果变成 `{"error": "<EXC>"}`，看着像"参考实现在这一条上坏了"）。
    BadZipFile = real_zipfile.BadZipFile
    LargeZipFile = real_zipfile.LargeZipFile


# ── 假 winreg ───────────────────────────────────────────────────────────────
class _FakeOSError(OSError):
    pass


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
    KEY_WRITE = 0x20006
    KEY_ALL_ACCESS = 0xF003F
    REG_SZ = "REG_SZ"
    REG_DWORD = "REG_DWORD"

    @staticmethod
    def CreateKeyEx(hive, key, reserved=0, access=0):
        rec("create_registry_key", str(hive), str(key))
        error = REGISTRY.get("create_error")
        if error:
            raise _FakeOSError(error)
        return _RegistryKeyHandle(str(hive), str(key))

    @staticmethod
    def SetValueEx(handle, name, reserved=0, kind=0, value=None):
        index = len([item for item in CALLS if "set_registry_value" in item])
        error = REGISTRY.get("set_error")
        error_index = REGISTRY.get("set_error_index", -1)
        if error and index == error_index:
            raise _FakeOSError(error)
        rec("set_registry_value", str(name), str(kind), value)

    @staticmethod
    def OpenKey(hive, key, reserved=0, access=0):
        return _RegistryKeyHandle(str(hive), str(key))

    @staticmethod
    def DeleteKeyEx(handle, sub=""):
        if REGISTRY.get("delete_notfound"):
            raise FileNotFoundError(2, "系统找不到指定的文件。")
        error = REGISTRY.get("delete_error")
        if error:
            raise _FakeOSError(error)
        rec("delete_registry_key", handle.hive, handle.key)


# ── 假 deployfix.* 三件（**薄转发面**，绝不碰真实现）──────────────────────
class _FakeInstallResult:
    def __init__(self, root: str):
        self.root = FakePath(root)


class _FakeClientInstaller:
    @staticmethod
    def install(payload, *, root=None, force=False, shortcut=False, verify=True,
                timeout=300, say=None, platform_name=None, keep_root=False):
        rec("client_install", str(payload), None if root is None else str(root),
            bool(force), bool(shortcut), bool(verify), int(timeout), bool(keep_root))
        error = CLIENT.get("install_error")
        if error:
            raise RuntimeError(error)
        return _FakeInstallResult(str(root) if root else CLIENT["root"])

    @staticmethod
    def status(root=None, *, environ=None):
        rec("client_status", str(root))
        return dict(CLIENT.get("status") or {"root": str(root), "installed": False})

    @staticmethod
    def default_root(platform_name=None, *, environ=None):
        rec("client_default_root", None if platform_name is None else str(platform_name))
        return FakePath(CLIENT.get("default_root") or "/home/tester/AppData/Local/DeployFix")

    @staticmethod
    def uninstall(root=None, *, purge=False, say=None, environ=None):
        rec("client_uninstall", None if root is None else str(root), bool(purge))
        return dict(CLIENT.get("uninstall") or {"removed": True})


class _FakeDockerSetup:
    @staticmethod
    def plan_docker():
        rec("docker_plan", True)
        error = DOCKER.get("plan_error")
        if error:
            raise RuntimeError(error)
        return dict(DOCKER.get("plan") or {"kind": "ready", "message": "已就绪", "blocked": False})

    @staticmethod
    def detect_docker():
        rec("docker_detect", True)
        error = DOCKER.get("detect_error")
        if error:
            raise _FakeDetectError(error)
        return dict(DOCKER.get("detect") or {"installed": False, "engine_ok": False})

    @staticmethod
    def install_docker(*, say=None):
        rec("docker_install", True)
        error = DOCKER.get("install_error")
        if error:
            raise RuntimeError(error)
        return dict(DOCKER.get("install") or {"ok": True})


class _FakeDetectError(RuntimeError):
    pass


class _FakeArtifacts:
    @staticmethod
    def find_artifacts(kind, *, root="", version=""):
        rec("find_artifacts", str(kind), str(root))
        return list(ARTIFACTS.get(str(root), []))

    @staticmethod
    def artifacts_dir(root=""):
        rec("artifacts_dir", str(root))
        return FakePath("/proj/dist/artifacts")


# ── 注入 / 还原 ──────────────────────────────────────────────────────────────
def _snapshot() -> dict:
    """开跑前把**这一域要顶掉的每一个模块级名字与 sys.modules 条目**存下来（身份比对用）。"""
    saved: dict = {}
    _put(saved, "WS_Path", WS.Path)
    _put(saved, "WS_os", WS.os)
    _put(saved, "WS_sys", WS.sys)
    _put(saved, "WI_Path", WI.Path)
    _put(saved, "WI_os", WI.os)
    _put(saved, "WI_shutil", WI.shutil)
    _put(saved, "WI_subprocess", WI.subprocess)
    for key, name in _MODULE_KEYS:
        _put(saved, key, sys.modules.get(name, _ABSENT))
    for key, attr in _ATTR_KEYS:
        _put(saved, key, getattr(PKG, attr, _ABSENT))
    return saved


ORIGINALS = _snapshot()


def _install_modules(getenv) -> None:
    sys.modules["winreg"] = getenv["winreg"]
    sys.modules["shutil"] = getenv["shutil"]
    sys.modules["tempfile"] = getenv["tempfile"]
    sys.modules["zipfile"] = getenv["zipfile"]
    sys.modules["deployfix.client_installer"] = getenv["client_installer"]
    sys.modules["deployfix.docker_setup"] = getenv["docker_setup"]
    sys.modules["deployfix.artifacts"] = getenv["artifacts"]
    PKG.client_installer = getenv["client_installer"]
    PKG.docker_setup = getenv["docker_setup"]
    PKG.artifacts = getenv["artifacts"]


def _restore_modules(saved: dict) -> None:
    for key, name in _MODULE_KEYS:
        value = saved[key]
        if value is _ABSENT:
            sys.modules.pop(name, None)
        else:
            sys.modules[name] = value
    for key, attr in _ATTR_KEYS:
        value = saved[key]
        if value is _ABSENT:
            with contextlib.suppress(AttributeError):
                delattr(PKG, attr)
        else:
            setattr(PKG, attr, value)


@contextlib.contextmanager
def injected(case: dict):
    global FS_FILES, FS_DIRS, FS_GLOB, FS_RGLOB, ZIPS, RUNS, WHICH, MACHINE
    global ENVIRON, REGISTRY, CLIENT, DOCKER, ARTIFACTS, COPIES, ASKS
    saved = _snapshot()
    fs = case.get("fs") or {}
    FS_FILES = {str(k): str(v) for k, v in (fs.get("files") or {}).items()}
    FS_DIRS = {str(item) for item in (fs.get("dirs") or [])}
    FS_GLOB = {(str(item[0]), str(item[1])): [str(x) for x in (item[2] or [])]
               for item in (fs.get("glob") or [])}
    FS_RGLOB = {(str(item[0]), str(item[1])): [str(x) for x in (item[2] or [])]
                for item in (fs.get("rglob") or [])}
    ZIPS = {str(k): {"names": [str(x) for x in (v.get("names") or [])],
                     "read": {str(a): str(b) for a, b in (v.get("read") or {}).items()},
                     "extract": {str(a): str(b) for a, b in (v.get("extract") or {}).items()}}
            for k, v in (case.get("zips") or {}).items()}
    RUNS = dict(case.get("runs") or {})
    WHICH = dict(case.get("which") or {})
    machine = case.get("machine") or {}
    MACHINE = {"osname": str(machine.get("osname") or "posix"),
               "home": str(machine.get("home") or "/home/tester"),
               "embed": str(machine.get("embed") or "/app/meipass"),
               "mkdtemp": [str(x) for x in (machine.get("mkdtemp") or [])]}
    ENVIRON = dict(case.get("env") or {})
    REGISTRY = dict(case.get("registry") or {})
    CLIENT = dict(case.get("client") or {})
    DOCKER = dict(case.get("docker") or {})
    ARTIFACTS = {str(k): [str(x) for x in (v or [])]
                 for k, v in (case.get("artifacts") or {}).items()}
    COPIES = dict(case.get("copies") or {})
    ASKS = list(case.get("ask") or [])

    fake_shutil = _FakeShutil()
    fake_client = _FakeClientInstaller()
    fake_docker = _FakeDockerSetup()
    fake_artifacts = _FakeArtifacts()
    winreg_mode = str(case.get("winreg") or "ok")
    fake_winreg = None
    if winreg_mode == "ok":
        fake_winreg = _FakeWinreg()
    elif winreg_mode == "none":
        fake_winreg = None
    else:
        raise AssertionError(f"未知 winreg 模式：{winreg_mode}")

    WS.Path = FakePath
    WS.os = _FakeOS()
    WS.sys = _FakeSys(MACHINE["embed"])
    WI.Path = FakePath
    WI.os = _FakeOS()
    WI.shutil = fake_shutil
    WI.subprocess = _FakeSubprocess
    _install_modules({
        "winreg": fake_winreg,
        "shutil": fake_shutil,
        "tempfile": _FakeTempfile,
        "zipfile": _FakeZipfile,
        "client_installer": fake_client,
        "docker_setup": fake_docker,
        "artifacts": fake_artifacts,
    })
    try:
        yield
    finally:
        WS.Path = saved["WS_Path"]
        WS.os = saved["WS_os"]
        WS.sys = saved["WS_sys"]
        WI.Path = saved["WI_Path"]
        WI.os = saved["WI_os"]
        WI.shutil = saved["WI_shutil"]
        WI.subprocess = saved["WI_subprocess"]
        _restore_modules(saved)
        FS_FILES = {}
        FS_DIRS = set()
        FS_GLOB = {}
        FS_RGLOB = {}
        ZIPS = {}
        RUNS = {}
        WHICH = {}
        MACHINE = {"osname": "posix", "home": PYHOME, "embed": "/app/meipass", "mkdtemp": []}
        ENVIRON = {}
        REGISTRY = {}
        CLIENT = {}
        DOCKER = {}
        ARTIFACTS = {}
        COPIES = {}
        ASKS = []
        CALLS.clear()


def _assert_restored() -> None:
    """收尾自检：注入面必须回到开跑前的**身份**，同域全局也必须清空。

    `sys.modules` 那七条与 `deployfix` 包上那三个属性**都在这一份检查里** ——
    少还原一条，下一条用例就会拿到上一条的假件，而**唯一**能看见它的是这里
    （阴性对照：漏还原 + 关掉本函数 ⇒ `--check` 照样报「一致」，第 163 条同族）。
    """
    now = _snapshot()
    if set(now) != set(ORIGINALS):
        raise AssertionError("_snapshot 的键集变了："
                             + "、".join(sorted(set(now) ^ set(ORIGINALS))))
    leaked = [name for name, value in ORIGINALS.items() if now[name] is not value]
    for name, value in (("FS_FILES", FS_FILES), ("FS_DIRS", FS_DIRS),
                        ("FS_GLOB", FS_GLOB), ("FS_RGLOB", FS_RGLOB), ("CALLS", CALLS),
                        ("ZIPS", ZIPS), ("RUNS", RUNS), ("WHICH", WHICH),
                        ("ENVIRON", ENVIRON), ("REGISTRY", REGISTRY), ("CLIENT", CLIENT),
                        ("DOCKER", DOCKER), ("ARTIFACTS", ARTIFACTS), ("COPIES", COPIES),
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


def _sayer():
    def say(text):
        rec("say", str(text))
    return say


def _asker():
    def ask(prompt):
        rec("ask", str(prompt))
        if not ASKS:
            raise EOFError()
        return ASKS.pop(0)
    return ask


def _arp_opts(case: dict):
    opts = case.get("opts") or {}
    return {
        "root": FakePath(opts.get("root") or "/home/tester/AppData/Local/DeployFix"),
        "version": str(opts.get("version") or ""),
        "size_kb": int(opts.get("size_kb") or 0),
        "uninstall_cmd": str(opts.get("uninstall_cmd") or ""),
    }


@_register("parse_args")
def _c_parse_args(case):
    return WS.parse_args([str(item) for item in (case.get("argv") or [])])


@_register("register_arp")
def _c_register_arp(case):
    opts = _arp_opts(case)
    registered = WS.register_arp(opts["root"], version=opts["version"],
                                 size_kb=opts["size_kb"],
                                 uninstall_cmd=opts["uninstall_cmd"])
    return {"registered": registered, "last_error": WS.arp_last_error()}


@_register("unregister_arp")
def _c_unregister_arp(case):
    return {"ok": WS.unregister_arp()}


@_register("looks_like_payload")
def _c_looks_like_payload(case):
    return WS._looks_like_payload(FakePath(str(case.get("zip") or "/x/a.zip")))


@_register("payload_zip")
def _c_payload_zip(case):
    found = WS.payload_zip()
    return None if found is None else str(found)


@_register("bundled_engine_zip")
def _c_bundled_engine_zip(case):
    found = WS.bundled_engine_zip()
    return None if found is None else str(found)


@_register("version_from_zip")
def _c_version_from_zip(case):
    return WI._version_from_zip(FakePath(str(case.get("zip") or "/x/a.zip")))


@_register("file_sha256")
def _c_file_sha256(case):
    return WI.file_sha256(FakePath(str(case.get("path") or "/x/a.bin")))


@_register("winget_manifests")
def _c_winget_manifests(case):
    opts = case.get("opts") or {}
    files = WI.winget_manifests(
        FakePath(str(opts.get("setup") or "/x/setup.exe")),
        version=str(opts.get("version") or ""),
        url=str(opts.get("url") or ""),
        out_dir=str(opts.get("out_dir") or ""),
        sha256=str(opts.get("sha256") or ""),
        silent_switch=str(opts.get("silent_switch") or "/S"))
    return {str(kind): str(path) for kind, path in files.items()}


@_register("validate_manifest")
def _c_validate_manifest(case):
    ok, output = WI.validate_manifest(str(case.get("dir") or "/x/manifest"))
    return {"ok": ok, "output": output}


@_register("install_from_manifest")
def _c_install_from_manifest(case):
    ok, output = WI.install_from_manifest(str(case.get("dir") or "/x/manifest"),
                                          extra=list(case.get("extra") or []))
    return {"ok": ok, "output": output}


@_register("find_engine_bundle")
def _c_find_engine_bundle(case):
    found = WI.find_engine_bundle(FakePath(str(case.get("payload") or "/x/payload.zip")))
    return None if found is None else str(found)


@_register("default_root_from_env")
def _c_default_root_from_env(case):
    return WS.default_root_from_env()


@_register("write_result")
def _c_write_result(case):
    args = WS.parse_args([str(item) for item in (case.get("argv") or [])])
    WS._write_result(args, case.get("payload") or {})
    return None


@_register("check_prereqs")
def _c_check_prereqs(case):
    return WS.check_prereqs(str(case.get("root") or ""))


@_register("perform_install")
def _c_perform_install(case):
    opts = case.get("opts") or {}
    return WS.perform_install(FakePath(str(case.get("payload") or "/x/payload.zip")),
                              root=str(opts.get("root") or ""),
                              shortcut=bool(opts.get("shortcut")),
                              docker=str(opts.get("docker") or ""),
                              dry_run=bool(opts.get("dry_run")),
                              say=_sayer())


@_register("interactive_wizard")
def _c_interactive_wizard(case):
    args = WS.parse_args([str(item) for item in (case.get("argv") or [])])
    plan = case.get("plan")
    result = WS.interactive_wizard(args, ask=_asker(), say=_sayer(),
                                   docker_plan=None if plan is None else dict(plan))
    return result


@_register("constants")
def _c_constants(case):
    """常量表：把这一层会被 winget / 微软校验器 / 「应用和功能」读到的口径逐个列出来。"""
    return {
        "PACKAGE_IDENTIFIER": WI.PACKAGE_IDENTIFIER,
        "PUBLISHER": WI.PUBLISHER,
        "LICENSE": WI.LICENSE,
        "SHORT_DESCRIPTION": WI.SHORT_DESCRIPTION,
        "MANIFEST_VERSION": WI.MANIFEST_VERSION,
        "ARP_KEY": WS.ARP_KEY,
        "ARP_DISPLAY_NAME": WI.ARP_DISPLAY_NAME,
        # ARP_PUBLISHER 在参考实现里是 `register_arp` 里 values 字典的**内联字面量**
        # （不是模块级常量）⇒ 这行的值由 `register_arp_*` 那组用例的
        # `set_registry_value("Publisher", "REG_SZ", …)` 逐字钉住；这里与它同值。
        "ARP_PUBLISHER": "DeployFix",
        # ARP_HIVE / REGISTRY_KIND_* 是 Go 侧对 `winreg.HKEY_CURRENT_USER` /
        # `winreg.REG_SZ` / `winreg.REG_DWORD` 的**命名**（假 winreg 用同名串记账，
        # 所以两侧对得上）；真实赋值由 `register_arp_*` / `unregister_arp_*` 用例钉住。
        "ARP_HIVE": "HKEY_CURRENT_USER",
        # 读的是**参考实现的函数默认值**（不许手抄）。
        "ARP_SILENT_SWITCH": _winget_silent_default(),
        "REGISTRY_KIND_SZ": "REG_SZ",
        "REGISTRY_KIND_DWORD": "REG_DWORD",
        "ENV_SETUP_ROOT": "DEPLOYFIX_SETUP_ROOT",
        "ENV_SETUP_RESULT": "DEPLOYFIX_SETUP_RESULT",
    }


def _winget_silent_default() -> str:
    import inspect

    return str(inspect.signature(WI.winget_manifests).parameters["silent_switch"].default)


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
        "note": "由 regen.py 跑参考实现（`win_installer.py` 478 行 + `win_setup.py` 628 行）生成；"
                "注入面：假 Path（读写两面）/ 假 os+sys / 假 winreg / 假 shutil+subprocess / "
                "假 tempfile / 假 zipfile（只记条目名与单条内容）/ 假 client_installer / "
                "假 docker_setup / 假 artifacts / 假 bundled_engine_zip。"
                "**一次真子进程、一次真连接、一次真写盘、一次真改注册表、一次真解包都没有**。"
                "异常分支只冻类名（掩码成 `<EXC>`），register_arp 的用户可见错误文案除外。"
                "敏感值已掩码，**不要手改**",
        "cases": out,
    }


def render(expected: dict) -> str:
    return json.dumps(expected, ensure_ascii=False, indent=2, sort_keys=True) + "\n"


def copy_resources(res_dir: pathlib.Path) -> None:
    if not RESOURCES:
        return
    res_dir.mkdir(parents=True, exist_ok=True)
    for name in RESOURCES:
        source = pathlib.Path(WI.__file__).with_name(name)
        (res_dir / name).write_text(source.read_text(encoding="utf-8"), encoding="utf-8")


def artifacts(cases: dict, *, out_dir: pathlib.Path | None = None) -> dict:
    target = pathlib.Path(out_dir) if out_dir else HERE
    return {target / "expected.json": render(build(cases))}


def _require_reference() -> None:
    if not hasattr(WS, "register_arp") or not hasattr(WI, "winget_manifests"):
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
