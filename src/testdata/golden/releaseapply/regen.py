r"""`releaseapply` 金标的参考侧生成器（P4 第十一块：更新/应用链）。

用法（**在 ext4 沙盒里跑**，输出写回 D: 权威副本）：

    # 一致性检查（内循环最常用 —— 走 inner.sh；别手敲 uv run：那会去校验/同步依赖）
    bash /mnt/d/.new_project/_scratch/inner.sh regen releaseapply

    # 重新生成（改完 cases.json 或参考实现之后）
    bash /mnt/d/.new_project/_scratch/inner.sh regen releaseapply \
        --out-dir /mnt/d/.new_project/deployfix/testdata/golden/releaseapply

Go 侧对位的包是 `internal/release`：重放在 `golden_apply_test.go`。

**为什么单独一个域**（而不是扩已注册的 `release` 域）：扩已注册域会让
`tests/test_go_golden.py` 的 `DOMAINS` 组清单**静默过期**（教训 **226**）；
而且 `acceptance/41` ⑦.1 把 `release` 域的条数钉死在 125 ⇒ 加一条就红。

**这一层冻的是什么**（判据 | 参考实现 | 冻住的是）：

| 判据 | 参考实现 | 冻住的是 |
|---|---|---|
| 延时替换脚本的**逐字节正文** | `release._deferred_script_text` | `\r\n` 换行、`%~dp0` / `%PAYLOAD%` 变量、**纯 ASCII**（cmd.exe 按当前代码页读，UTF-8 中文会变乱码）、末尾的 `pause` |
| 延时替换的**让位与落点** | `release._prepare_deferred_apply` | `.update/payload`（把摊开并自检过的包**搬**进去，不是原地留）、`apply.cmd` 的位置与写法 |
| "这次是不是从 `.update` 发起的" | `release._is_deferred_package` | 是的话**不许清 `.update`**（`apply.cmd` 正躺在里面被 cmd.exe 读着） |
| 备份目录的清理 | `release._cleanup_backups` / `_cleanup_pending` | `sorted(glob("app.old-*"))` 的**顺序**、`keep=` 跳过、删不掉就留给下次 |
| **先验后换**的第一步 | `release._stage_and_probe`（zip 那条路） | 摊到临时目录 → 找产物 → **真跑一次 `version`** → 取**最后一段**版本号；包不是产物 / 没有可执行文件就**如实报错** |
| **改名换位**的整条链 | `release.apply_update` | 没有清单就拒（APPIMAGE 另有一句）、已经是最新就不动、`app/` → `app.old-<旧版本>`、**keep_root** 装法、版本对不上就**回滚**（含清单改回）、挪不动就放弃 |
| AppImage 换文件 | `release.apply_appimage_update` | 同目录 `.new`（同文件系统才原子）、**ELF 头**结构检查、先跑一次再换、`.old` 只留一份、换位失败回滚 |
| deb 只给命令 | `release.apply_deb_update` | ar 头结构检查、**不代跑提权**（`delegate` = `sudo dpkg -i …`）、包内版本与期望不符就放弃 |

**注入面**（每一条都是"读机器 / 写机器 / 起子进程"）：

| 参考实现里的名字 | 换成 | 记账（逐字进 `calls`） |
|---|---|---|
| `pathlib.Path`（`release` / `release_appimage` 的命名空间） | 假文件系统 | `is_file` / `is_dir` / `exists` / `read_text` / `read_bytes` / `write_text` / `mkdir` / `stat` / `glob` / `rename` / `unlink` / `chmod` |
| `shutil.rmtree` / `copy2` / `move` | 假件（虚拟文件表上生效） | `rmtree` / `copy2` / `move` |
| `os.replace`（AppImage 换位） | 假件 | `rename`（Go 侧的对位是 `FS.Rename` —— **同为原子换位**，两侧记同一个名字） |
| `tempfile.mkdtemp` | 假件（返回**确定**路径，与 Go 侧 `stagingDirFor` 同形） | **不记**（临时目录不进契约，同 `RemoveTemp` 的口径） |
| `client_installer.extract_zip` | 假件（按用例声明填虚拟表） | `extract_zip` |
| `client_installer.read_manifest` | 假件（读 `<root>/install.json`，**容忍 BOM**） | `read_install_manifest` |
| `client_installer.install` | 假件（回一个版本号，模拟"装好了"） | `install`（source / root / force / keep_root） |
| `linux_package.inspect_deb` | 假件（回 `control` 文本） | `inspect_deb` |
| `runner`（`_stage_and_probe` / `apply_appimage_update` 的入参） | 假 runner（回用例声明的输出） | **不记**（它是入参不是读机器；产物 `version` 的输出进 `result`） |

**一次真子进程、一次真连接、一次真写盘都没有。**
生产闸门（`DEPLOYFIX_RELEASE_ALLOW_WRITE` / `…_NETWORK` / `DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS`）
**不进本域契约**：重放走的永远是**注入的假件**；"闸门关着时一次都不碰机器 + 措辞是
'未执行'而不是'试过了但失败'"由 `internal/release/assembly_test.go` 的哨兵单测与
真机验收 `acceptance/57` 单独钉。

**两处记账口径**（Go 侧没有对位的命名原语，所以本域把它们摊到等价的那一条上）：

1. `Path.open("rb")` 那一次读 → 记 `read_bytes`（Go 侧的对位就是 `FS.ReadBytes`）；
2. `Path.rglob(pat)` → 记 `glob [root, "**/" + pat]`（Go 侧的对位是 `FS.Glob(root, "**/" + pat)`）。

**异常分支只冻类名 + 正文**：本域的异常都来自**假件**（`PermissionError` /
`ClientInstallError` / `OSError`），所以两侧可以逐字对齐（`deps.ErrorType` 注入的
就是参考实现真正会给出的那个类名，`error.Error()` 与 `str(exc)` 逐字相同）——
这与 `release` 域"只冻类名"的口径不同，因为那里的异常来自 CPython stdlib。

**敏感值一律掩码**：`_mask()` + `build()` 里的泄漏自查（掩码必须被真值喂过，
否则"掩码坏了"与"没有敏感值"长得一模一样）。
"""
from __future__ import annotations

import argparse
import hashlib
import json
import os
import pathlib
import sys

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]  # testdata/golden/<域>/regen.py → deployfix/
sys.path.insert(0, str(ROOT.parent / "python-reference"))   # `_ref`（参考实现已归档）
from _ref import ensure_on_path  # noqa: E402  （找不到会响亮回错，绝不静默）

ensure_on_path()

# ── 参考实现（**逐文件 import**，不许 `import deployfix`）──────────────────────
from deployfix import client_installer as CI  # noqa: E402
from deployfix import linux_package as LP  # noqa: E402
from deployfix import release as M  # noqa: E402

# 被测模块里那几个 `Path` 名字（分属不同命名空间 → 必须逐个顶掉）。
PATH_NAMESPACES = (M, CI, LP)

# ── 资源表（本域没有要拷到 Go 侧的资源文件）──────────────────────────────────
RESOURCES: tuple = ()

# ── 记账（`calls`）────────────────────────────────────────────────────────────
CALLS: list = []
FS_FILES: dict = {}
FS_BYTES: dict = {}
FS_DIRS: set = set()
FS_GLOB: dict = {}
FS_UNREADABLE: set = set()
FS_UNWRITABLE: set = set()
ENVIRON: dict = {}
INSTALLS: dict = {}      # 用例声明：安装假件回什么版本
INSTALL_FAIL: set = set()
EXTRACTS: dict = {}      # archive → {相对路径: 文本}
ZIPS: set = set()
DEBS: dict = {}          # 包路径 → control 文本
DEB_FAIL: set = set()
RUNS: dict = {}          # " ".join(argv) → 输出


def rec(op: str, *payload) -> None:
    """`calls` 记账宏：一条调用 = `{op: 参数}`（一个参数）或 `{op: [参数, …]}`（多个）。"""
    if len(payload) == 0:
        CALLS.append({op: True})
    elif len(payload) == 1:
        CALLS.append({op: jsonable(payload[0])})
    else:
        CALLS.append({op: [jsonable(item) for item in payload]})


def jsonable(value):
    if isinstance(value, FakePath):
        return str(value)
    if isinstance(value, (list, tuple)):
        return [jsonable(item) for item in value]
    if isinstance(value, dict):
        return {str(key): jsonable(item) for key, item in value.items()}
    if isinstance(value, (str, int, float, bool)) or value is None:
        return value
    return str(value)


# ── 掩码（照抄既有域的口径：`<HOME>` / `<USER>` / `<HOST>` / `<EXC>`）────────
def _mask(text, home: str) -> str:
    if not isinstance(text, str):
        return text
    out = text.replace(home, "<HOME>")
    user = os.environ.get("USER") or os.environ.get("USERNAME") or ""
    if user:
        out = out.replace(user, "<USER>")
    with_host = os.environ.get("HOSTNAME") or ""
    if with_host:
        out = out.replace(with_host, "<HOST>")
    return out


def _mask_obj(value, home: str):
    if isinstance(value, str):
        return _mask(value, home)
    if isinstance(value, list):
        return [_mask_obj(item, home) for item in value]
    if isinstance(value, dict):
        return {_mask(key, home): _mask_obj(item, home) for key, item in value.items()}
    return value


def live_expand(value, home: str):
    if isinstance(value, str):
        return value.replace("<LIVE_HOME>", home or "/home/tester")
    if isinstance(value, list):
        return [live_expand(item, home) for item in value]
    if isinstance(value, dict):
        return {key: live_expand(item, home) for key, item in value.items()}
    return value


def _live_sensitive() -> list:
    out = [str(pathlib.Path.home())]
    user = os.environ.get("USER") or os.environ.get("USERNAME") or ""
    if user:
        out.append(user)
    host = os.environ.get("HOSTNAME") or ""
    if host:
        out.append(host)
    return out


def _put(table: dict, key: str, value) -> None:
    if key in table:
        raise AssertionError("注入面登记撞车：" + key)
    table[key] = value


# ── 假文件系统 ───────────────────────────────────────────────────────────────
class FakeStat:
    def __init__(self, size: int):
        self.st_size = size


class FakePath:
    """假路径（`pathlib.Path` 的那一半语义：`/`、`name`、读写、`glob`、`rename`）。"""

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
        if base in ("", "."):
            return FakePath(str(other))
        if base.endswith("/"):
            return FakePath(base + str(other))
        return FakePath(base + "/" + str(other))

    @property
    def name(self):
        return self._value.rstrip("/").rsplit("/", 1)[-1]

    @property
    def parent(self):
        trimmed = self._value.rstrip("/")
        if "/" not in trimmed:
            return FakePath(".")
        return FakePath(trimmed.rsplit("/", 1)[0])

    @property
    def parents(self):
        out = []
        current = self.parent
        while str(current) not in ("", "."):
            out.append(current)
            current = current.parent
        return out

    def with_name(self, name):
        return self.parent / str(name)

    def _bytes_of(self) -> bytes:
        if self._value in FS_BYTES:
            return FS_BYTES[self._value]
        if self._value in FS_FILES:
            return FS_FILES[self._value].encode("utf-8")
        raise OSError(2, "No such file or directory")

    def is_file(self):
        rec("is_file", self._value)
        return self._value in FS_FILES or self._value in FS_BYTES

    def is_dir(self):
        rec("is_dir", self._value)
        return self._value in FS_DIRS

    def exists(self):
        rec("exists", self._value)
        return self._value in FS_FILES or self._value in FS_BYTES or self._value in FS_DIRS

    def read_text(self, encoding="utf-8", errors=None):
        rec("read_text", self._value)
        if self._value in FS_UNREADABLE:
            raise OSError(13, "Permission denied")
        if self._value in FS_FILES:
            return FS_FILES[self._value]
        if self._value in FS_BYTES:
            return FS_BYTES[self._value].decode("utf-8", "replace")
        raise OSError(2, "No such file or directory")

    def read_bytes(self):
        rec("read_bytes", self._value)
        if self._value in FS_UNREADABLE:
            raise OSError(13, "Permission denied")
        return self._bytes_of()

    def write_text(self, text, encoding="utf-8", newline=None):
        rec("write_text", self._value)
        if self._value in FS_UNWRITABLE:
            raise PermissionError(13, "Permission denied")
        FS_FILES[self._value] = str(text)
        FS_BYTES.pop(self._value, None)
        return len(str(text))

    def write_bytes(self, data):
        rec("write_bytes", self._value)
        if self._value in FS_UNWRITABLE:
            raise PermissionError(13, "Permission denied")
        FS_BYTES[self._value] = bytes(data)
        FS_FILES.pop(self._value, None)
        return len(data)

    def open(self, mode="r", *args, **kwargs):
        # **本域口径**：`open("rb")` 那一次读记成 `read_bytes` —— Go 侧的对位就是
        # `FS.ReadBytes`（这一层没有 `open` 这条命名原语）。
        if "b" in mode:
            data = self.read_bytes()
            if "w" in mode or "a" in mode:
                return _FakeBinaryHandle(self._value)
            return _FakeBinaryReader(data)
        return _FakeTextReader(self.read_text())

    def mkdir(self, parents=False, exist_ok=False):
        rec("mkdir", self._value, bool(parents), bool(exist_ok))
        if self._value in FS_UNWRITABLE:
            raise PermissionError(13, "Permission denied")
        parts = [part for part in self._value.split("/") if part and part != "."]
        current = "/" if self._value.startswith("/") else ""
        for part in parts:
            if current in ("", "/"):
                current = ("/" if current == "/" else "") + part
            else:
                current = current + "/" + part
            FS_DIRS.add(current)

    def rglob(self, pattern):
        # **本域口径**：`rglob(pat)` 记成 `glob [root, "**/" + pat]`（Go 侧对位 = `FS.Glob`）。
        key = (self._value, "**/" + str(pattern))
        rec("glob", key[0], key[1])
        return [FakePath(item) for item in FS_GLOB.get(key, [])]

    def glob(self, pattern):
        rec("glob", self._value, str(pattern))
        return [FakePath(item) for item in FS_GLOB.get((self._value, str(pattern)), [])]

    def stat(self):
        rec("stat", self._value)
        if self._value in FS_FILES:
            return FakeStat(len(FS_FILES[self._value].encode("utf-8")))
        if self._value in FS_BYTES:
            return FakeStat(len(FS_BYTES[self._value]))
        if self._value in FS_DIRS:
            return FakeStat(0)
        raise OSError(2, "No such file or directory")

    def resolve(self):
        return self

    def absolute(self):
        return self

    def expanduser(self):
        return self

    def relative_to(self, other):
        base = str(other)
        mine = self._value
        if mine == base:
            return FakePath(".")
        if not mine.startswith(base.rstrip("/") + "/"):
            raise ValueError(f"{mine!r} is not in the subpath of {base!r}")
        return FakePath(mine[len(base.rstrip("/")) + 1:])

    def unlink(self, missing_ok=False):
        rec("unlink", self._value)
        if self._value in FS_UNWRITABLE:
            raise PermissionError(13, "Permission denied")
        existed = self._value in FS_FILES or self._value in FS_BYTES
        FS_FILES.pop(self._value, None)
        FS_BYTES.pop(self._value, None)
        if not existed and not missing_ok:
            raise OSError(2, "No such file or directory")

    def chmod(self, mode):
        rec("chmod", self._value, int(mode))
        if self._value in FS_UNWRITABLE:
            raise PermissionError(13, "Permission denied")

    def is_symlink(self):
        return False

    def rename(self, target):
        rec("rename", self._value, str(target))
        if self._value in FS_UNWRITABLE:
            raise PermissionError(13, "Permission denied")
        _move_tree(self._value, str(target))

    def __enter__(self):
        return self

    def __exit__(self, *exc):
        return False


def _move_tree(source: str, target: str) -> None:
    """虚拟表上的"改名换位"（**目录也要能挪** —— `app/` → `app.old-*` 就是目录级）。"""
    moved = False
    if source in FS_FILES:
        FS_FILES[target] = FS_FILES.pop(source)
        moved = True
    if source in FS_BYTES:
        FS_BYTES[target] = FS_BYTES.pop(source)
        moved = True
    if source in FS_DIRS:
        FS_DIRS.discard(source)
        FS_DIRS.add(target)
        moved = True
    prefix = source.rstrip("/") + "/"
    for key in [key for key in FS_FILES if key.startswith(prefix)]:
        FS_FILES[target + "/" + key[len(prefix):]] = FS_FILES.pop(key)
        moved = True
    for key in [key for key in FS_BYTES if key.startswith(prefix)]:
        FS_BYTES[target + "/" + key[len(prefix):]] = FS_BYTES.pop(key)
        moved = True
    for key in [key for key in FS_DIRS if key.startswith(prefix)]:
        FS_DIRS.discard(key)
        FS_DIRS.add(target + "/" + key[len(prefix):])
        moved = True
    if not moved:
        raise OSError(2, "No such file or directory")


class _FakeTextReader:
    def __init__(self, text):
        self._text = text

    def read(self):
        return self._text

    def __enter__(self):
        return self

    def __exit__(self, *exc):
        return False


class _FakeBinaryReader:
    def __init__(self, data):
        self._data = data

    def read(self, size=-1):
        if size is None or size < 0:
            return self._data
        return self._data[:size]

    def __enter__(self):
        return self

    def __exit__(self, *exc):
        return False


class _FakeBinaryHandle:
    def __init__(self, path):
        self._path = path
        self._chunks = []

    def write(self, data):
        self._chunks.append(bytes(data))
        return len(data)

    def close(self):
        FS_BYTES[self._path] = b"".join(self._chunks)
        FS_FILES.pop(self._path, None)

    def __enter__(self):
        return self

    def __exit__(self, *exc):
        self.close()
        return False


def fake_path_factory(*args, **kwargs):
    if len(args) == 1 and not kwargs and isinstance(args[0], FakePath):
        return args[0]
    if not args:
        return FakePath(".")
    return FakePath(args[0])


# ── 其它假件 ─────────────────────────────────────────────────────────────────
class _ShutilProxy:
    """`shutil` 代理：只顶掉 `release.py` 用到的那几个函数。

    **必须顶真模块**（`shutil.copy2/rmtree/move`），不是 `M.shutil`：参考实现的
    `_prepare_deferred_apply` / `_cleanup_pending` / `_cleanup_backups` /
    `apply_update` / `apply_appimage_update` **每一个都在函数内 `import shutil`**
    —— 那是绑定到 `sys.modules` 里的**真模块**的，顶 `M.shutil` 对它无效
    （实测：那样写会让真 `shutil.rmtree` 去碰真盘、`except OSError` 静静吞掉，
    于是金标看起来"清理没发生"）。

    本域把 `shutil.move` 记成**一条** `move`（Go 侧的对位是 `FS.Move` 这一条命名原语）——
    与 `release` 域"move 摊成 copy2 + rmtree"的记法不同，因为 Go 侧已经有 `Move` 了。
    """

    def copy2(self, source, target, **kwargs):
        rec("copy2", str(source), str(target))
        path = str(source)
        if path in FS_BYTES:
            FS_BYTES[str(target)] = FS_BYTES[path]
        elif path in FS_FILES:
            FS_FILES[str(target)] = FS_FILES[path]
        else:
            raise OSError(2, "No such file or directory")

    def rmtree(self, path, **kwargs):
        rec("rmtree", str(path))
        _drop_tree(str(path))

    def move(self, source, target):
        rec("move", str(source), str(target))
        _move_tree(str(source), str(target))

    def copytree(self, source, target, **kwargs):
        raise AssertionError("本域不使用目录源（`copytree` 不在注入面里）")

    def which(self, name):
        rec("which", str(name))
        return ""


def _drop_tree(path: str) -> None:
    if path in FS_UNWRITABLE:
        raise PermissionError(13, "Permission denied")
    FS_FILES.pop(path, None)
    FS_BYTES.pop(path, None)
    FS_DIRS.discard(path)
    prefix = path.rstrip("/") + "/"
    for key in [key for key in FS_FILES if key.startswith(prefix)]:
        FS_FILES.pop(key)
    for key in [key for key in FS_BYTES if key.startswith(prefix)]:
        FS_BYTES.pop(key)
    for key in [key for key in FS_DIRS if key.startswith(prefix)]:
        FS_DIRS.discard(key)


class _OsProxy:
    """`os` 代理：本域只用到 `os.replace`（AppImage 的原子换位）与 `os.environ`。"""

    name = os.name
    sep = os.sep
    path = os.path
    environ = ENVIRON

    def replace(self, source, target):
        # Go 侧的对位是 `FS.Rename`（**同为原子换位**）⇒ 两侧记同一个名字。
        rec("rename", str(source), str(target))
        _move_tree(str(source), str(target))

    def __getattr__(self, name):
        return getattr(os, name)


def _install_callable(source, **kwargs):
    """假 `ci.install(...)`：记账 + 按用例声明回一个"装好了"的结果。"""
    rec("install", str(source), str(kwargs.get("root") or ""),
        bool(kwargs.get("force")), bool(kwargs.get("keep_root")))
    key = str(source)
    if key in INSTALL_FAIL:
        raise CI.ClientInstallError("假的安装失败")
    return _InstallResult(version=str(INSTALLS.get(key) or ""))


class _InstallResult:
    def __init__(self, version=""):
        self.version = version
        self.file_count = 1
        self.size_bytes = 10
        self.shortcuts = []


def _extract_zip_callable(archive, target):
    rec("extract_zip", str(archive), str(target))
    entries = EXTRACTS.get(str(archive))
    if entries is None:
        raise OSError(2, "No such file or directory")
    for relative, text in entries.items():
        FS_FILES[str(target).rstrip("/") + "/" + relative] = text
        FS_DIRS.add(str(target))
    return None


def _read_manifest_callable(root):
    rec("read_install_manifest", str(root))
    path = str(root).rstrip("/") + "/" + CI.MANIFEST_NAME
    if path not in FS_FILES:
        return None
    try:
        return json.loads(FS_FILES[path].lstrip("\ufeff"))
    except ValueError:
        return None


def _inspect_deb_callable(path):
    rec("inspect_deb", str(path))
    if str(path) in DEB_FAIL:
        raise OSError(2, "No such file or directory")
    return {"control": str(DEBS.get(str(path)) or ""), "files": []}


def _mkdtemp_callable(prefix="", **kwargs):
    """假 `tempfile.mkdtemp(prefix=…)`：回一个**确定**路径（与 Go 侧 `stagingDirFor` 同形）。

    **不记账**：临时目录不进契约（与 Go 侧 `FS.MkdirTemp` 的口径一致）。

    **一处按 Go 侧口径对齐**：参考实现在 `tempfile.gettempdir()` 下建目录，
    Go 侧把它提成了显式落点（`<包所在的目录>/deployfix-update-stage`）—— 那一条是
    `internal/release/update.go` 里**已经登记在案的有意差异**（`tempfile.mkdtemp` 的
    随机后缀让金标冻不住，Go 侧改成确定路径）。本域把两侧对齐到**同一处**，
    否则冻的会是"这台机器上临时目录叫什么"。
    """
    package = str(CURRENT.get("package") or "/fake/pkg.zip")
    parent = package.rstrip("/").rsplit("/", 1)[0] if "/" in package.rstrip("/") else "."
    path = parent + "/deployfix-update-stage"
    FS_DIRS.add(path)
    return path


def _runner_for(case):
    """假 `runner`（`_stage_and_probe` / `apply_appimage_update` 的入参）。

    参考实现那两处是 `runner(argv)[1]`（取元组第二项）—— 形状照抄。
    """
    if not case.get("runner"):
        return None
    output = str(case.get("output") or "")

    def runner(argv):
        return (0, output)

    return runner


# ── 注入 / 还原 ──────────────────────────────────────────────────────────────
PATCHES_TABLE = (
    ("M", "Path", "fake_path_factory"),
    ("CI", "Path", "fake_path_factory"),
    ("LP", "Path", "fake_path_factory"),
    # **真 `shutil` 模块**（参考实现每个函数里都 `import shutil`）——
    # 顶 `M.shutil` 对它无效，见 `_ShutilProxy` 的说明。
    ("SH", "copy2", "shutil_copy2"),
    ("SH", "rmtree", "shutil_rmtree"),
    ("SH", "move", "shutil_move"),
    ("M", "os", "os_proxy"),
    ("CI", "install", "install_callable"),
    ("CI", "extract_zip", "extract_zip_callable"),
    ("CI", "read_manifest", "read_manifest_callable"),
    ("LP", "inspect_deb", "inspect_deb_callable"),
    ("CI", "default_root", "default_root_callable"),
    ("TMP", "mkdtemp", "mkdtemp_callable"),
)

_MODULE_OF = {"M": M, "CI": CI, "LP": LP, "TMP": __import__("tempfile"),
              "SH": __import__("shutil")}

_ABSENT = object()


def _snapshot() -> dict:
    saved: dict = {}
    for module_key, name, _ in PATCHES_TABLE:
        _put(saved, module_key + "." + name, getattr(_MODULE_OF[module_key], name))
    return saved


ORIGINALS = _snapshot()

CURRENT: dict = {}


def _patch_value(token: str):
    proxy = _ShutilProxy()
    table = {
        "fake_path_factory": fake_path_factory,
        "shutil_copy2": proxy.copy2,
        "shutil_rmtree": proxy.rmtree,
        "shutil_move": proxy.move,
        "os_proxy": _OsProxy(),
        "install_callable": _install_callable,
        "extract_zip_callable": _extract_zip_callable,
        "read_manifest_callable": _read_manifest_callable,
        "inspect_deb_callable": _inspect_deb_callable,
        "mkdtemp_callable": _mkdtemp_callable,
    }
    if token in table:
        return table[token]
    if token == "deferred_callable":
        raise AssertionError("本域不顶 `_deferred_supported`（Go 侧不是一条缝："
                             "它读 `runtime.GOOS`）")
    if token == "default_root_callable":
        return lambda platform_name=None, environ=None: FakePath(CURRENT["default_root"])
    raise AssertionError("未知的注入记号：" + token)


def _apply_patches() -> None:
    for module_key, name, token in PATCHES_TABLE:
        setattr(_MODULE_OF[module_key], name, _patch_value(token))


def _restore_patches(saved: dict) -> None:
    for module_key, name, _ in PATCHES_TABLE:
        value = saved[module_key + "." + name]
        if value is _ABSENT:
            _MODULE_OF[module_key].__dict__.pop(name, None)
        else:
            setattr(_MODULE_OF[module_key], name, value)


def _clear_tables() -> None:
    CALLS.clear()
    FS_FILES.clear()
    FS_BYTES.clear()
    FS_DIRS.clear()
    FS_GLOB.clear()
    FS_UNREADABLE.clear()
    FS_UNWRITABLE.clear()
    ENVIRON.clear()
    INSTALLS.clear()
    INSTALL_FAIL.clear()
    EXTRACTS.clear()
    ZIPS.clear()
    DEBS.clear()
    DEB_FAIL.clear()
    RUNS.clear()


class _Injected:
    def __init__(self, case: dict):
        self._case = case

    def __enter__(self):
        CURRENT.clear()
        CURRENT.update(self._case)
        _clear_tables()
        _apply_patches()
        return self

    def __exit__(self, *exc):
        _restore_patches(ORIGINALS)
        # **收尾也要清干净**：`_assert_restored()` 拿"这些表非空"当泄漏证据 ——
        # 只在开头清会让最后一条用例的残留被当成"没还原"（假红），
        # 而只在结尾清则会让上一条的泄漏**流进下一条**（假绿）。两处都要清。
        _clear_tables()
        return False


def injected(case: dict) -> _Injected:
    return _Injected(case)


def _fill(case: dict) -> None:
    """把用例声明的虚拟状态灌进模块级表（**在 `injected()` 之后**）。"""
    table = case.get("fs") or {}
    for path, text in (table.get("files") or {}).items():
        FS_FILES[str(path)] = str(text)
    for path, text in (table.get("binaries") or {}).items():
        FS_BYTES[str(path)] = str(text).encode("utf-8")
    for path in table.get("dirs") or []:
        FS_DIRS.add(str(path))
    for triple in table.get("glob") or []:
        FS_GLOB[(str(triple[0]), str(triple[1]))] = [str(item) for item in triple[2]]
    for path in table.get("unreadable") or []:
        FS_UNREADABLE.add(str(path))
    for path in table.get("unwritable") or []:
        FS_UNWRITABLE.add(str(path))
    ENVIRON.update({str(key): str(value) for key, value in (case.get("environ") or {}).items()})
    INSTALLS.update({str(key): str(value) for key, value in (case.get("installs") or {}).items()})
    INSTALL_FAIL.update(str(item) for item in (case.get("install_fail") or []))
    for archive, entries in (case.get("extracts") or {}).items():
        EXTRACTS[str(archive)] = {str(key): str(value) for key, value in entries.items()}
    DEBS.update({str(key): str(value) for key, value in (case.get("debs") or {}).items()})
    DEB_FAIL.update(str(item) for item in (case.get("deb_fail") or []))
    RUNS.update({str(key): str(value) for key, value in (case.get("runs") or {}).items()})


def _fs_view() -> dict:
    return {
        "files": {key: FS_FILES[key] for key in sorted(FS_FILES)},
        "binaries": {key: "<" + str(len(FS_BYTES[key])) + " 字节>" for key in sorted(FS_BYTES)},
        "dirs": sorted(FS_DIRS),
    }


def _assert_restored() -> None:
    """收尾自检：注入面必须回到开跑前的**身份**，同域全局也必须清空。

    这是**同一次运行里唯一**能把矛头指向泄漏者的警报（阴性对照实测 10 次：关掉它，
    `--check` 照样报"一致"）—— **不许省，也不许为了让它变绿而放宽**。
    """
    now = _snapshot()
    if set(now) != set(ORIGINALS):
        raise AssertionError("_snapshot 的键集变了："
                             + "、".join(sorted(set(now) ^ set(ORIGINALS))))
    leaked = [name for name, value in ORIGINALS.items() if now[name] is not value]
    for name, value in (("FS_FILES", FS_FILES), ("FS_BYTES", FS_BYTES), ("FS_DIRS", FS_DIRS),
                        ("FS_GLOB", FS_GLOB), ("ENVIRON", ENVIRON), ("CALLS", CALLS),
                        ("INSTALLS", INSTALLS), ("EXTRACTS", EXTRACTS), ("DEBS", DEBS),
                        ("RUNS", RUNS)):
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


def _apply_result_view(result) -> dict:
    return {
        "ok": bool(result.ok),
        "summary": result.summary(),
        "package": result.package,
        "root": result.root,
        "applied": bool(result.applied),
        "version_before": result.version_before,
        "version_after": result.version_after,
        "cleaned": list(result.cleaned),
        "steps": list(result.steps),
        "error": result.error,
        "pending": result.pending,
        "delegate": result.delegate,
    }


@_register("deferred_script_text")
def _c_deferred_script_text(case):
    """`apply.cmd` 的**逐字节正文**（纯 ASCII、`\\r\\n` 换行、末尾 `pause`）。"""
    text = M._deferred_script_text(str(case.get("exe_rel") or ""))
    return {
        "text": text,
        "is_ascii": all(ord(ch) < 128 for ch in text),
        "crlf_count": text.count("\r\n"),
        "lf_only": text.replace("\r\n", "").count("\n"),
        "sha256": hashlib.sha256(text.encode("ascii")).hexdigest(),
        "bytes": len(text.encode("ascii")),
    }


@_register("is_deferred_package")
def _c_is_deferred_package(case):
    """这次应用的包是不是来自 `<root>/.update/`（是的话不许清那个目录）。"""
    return {"is_deferred": bool(M._is_deferred_package(
        FakePath(str(case.get("root") or "")), FakePath(str(case.get("package") or ""))))}


@_register("cleanup_pending")
def _c_cleanup_pending(case):
    """清掉上次准备的 `.update/`（返回"真的清掉了"）。"""
    return {"cleaned": bool(M._cleanup_pending(FakePath(str(case.get("root") or "")))),
            "fs": _fs_view()}


@_register("cleanup_backups")
def _c_cleanup_backups(case):
    """清 `app.old-*`（**顺序是 `sorted(glob)`**；`keep=` 跳过那一份）。"""
    removed = M._cleanup_backups(FakePath(str(case.get("root") or "")),
                                 keep=str(case.get("keep") or ""))
    return {"removed": [str(item) for item in removed], "fs": _fs_view()}


@_register("prepare_deferred_apply")
def _c_prepare_deferred_apply(case):
    """把摊开并自检过的包搬进 `.update/payload` + 写 `apply.cmd`。"""
    script = M._prepare_deferred_apply(FakePath(str(case.get("root") or "")),
                                       FakePath(str(case.get("staging") or "")))
    return {"script": str(script) if script is not None else None, "fs": _fs_view()}


@_register("stage_and_probe")
def _c_stage_and_probe(case):
    """先验后换的第一步：摊开（**zip 那条路**）→ 找产物 → 真跑一次 `version`。"""
    staging, version, note = M._stage_and_probe(
        FakePath(str(case.get("package") or "/fake/pkg.zip")),
        runner=_runner_for(case), timeout=int(case.get("timeout") or 180))
    return {"staging": str(staging) if staging is not None else None,
            "version": version, "note": note, "fs": _fs_view()}


@_register("apply_update")
def _c_apply_update(case):
    """**改名换位**的整条链（zip 形态）：先验后换 + 回滚 + 让位 + 清理。"""
    result = M.apply_update(
        FakePath(str(case.get("package") or "/fake/pkg.zip")),
        root=str(case.get("root") or "") or None,
        expect_version=str(case.get("expect_version") or ""),
        runner=_runner_for(case),
        installer=_install_callable)
    return {"result": _apply_result_view(result), "fs": _fs_view()}


@_register("apply_appimage_update")
def _c_apply_appimage_update(case):
    """AppImage 形态：**换掉那个文件**（先验后换 + 原子换位 + 失败回滚）。"""
    result = M.apply_appimage_update(
        FakePath(str(case.get("current") or "/fake/DeployFix.AppImage")),
        FakePath(str(case.get("package") or "/fake/pkg.AppImage")),
        expect_version=str(case.get("expect_version") or ""),
        runner=_runner_for(case))
    return {"result": _apply_result_view(result), "fs": _fs_view()}


@_register("apply_deb_update")
def _c_apply_deb_update(case):
    """deb 形态：下载校验之后**把提权命令交给用户**（ADR-7：提权永不代跑）。"""
    result = M.apply_deb_update(
        FakePath(str(case.get("package") or "/fake/a.deb")),
        expect_version=str(case.get("expect_version") or ""))
    return {"result": _apply_result_view(result), "fs": _fs_view()}


def run_case(case: dict, home: str) -> dict:
    case = live_expand(case, home or "/home/tester")
    CALLS.clear()
    with injected(case):
        _fill(case)
        fn = case["fn"]
        if fn not in DISPATCH:
            raise AssertionError(f"未知 fn：{fn}")
        try:
            result = DISPATCH[fn](case)
        except Exception:  # noqa: BLE001 —— 异常分支只冻类名（见文件头）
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
        "note": "由 regen.py 跑参考实现（`release.py` 1186 行 —— 应用那一段 600+ 行）生成；"
                "注入面：假文件系统（三个 Path 命名空间 + shutil 的 rmtree/copy2/move + "
                "os.replace）/ 假 tempfile.mkdtemp（**确定**路径）/ 假 extract_zip / "
                "假 read_manifest（容忍 BOM）/ 假 install（回一个版本号）/ 假 inspect_deb / "
                "假 runner（产物 `version` 的输出）。**一次真子进程、一次真连接、"
                "一次真写盘都没有**。异常分支的类名与正文都能逐字对齐（异常来自假件，"
                "不是 CPython stdlib）。敏感值已掩码，**不要手改**",
        "cases": out,
    }


def render(expected: dict) -> str:
    return json.dumps(expected, ensure_ascii=False, indent=2, sort_keys=True) + "\n"


def copy_resources(res_dir: pathlib.Path) -> None:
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
    if M is None or CI is None or LP is None:  # pragma: no cover - 不可达
        raise SystemExit("参考实现尚未 import：见 regen.py 文件头与 import 段")


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--out-dir", default=str(HERE))
    ap.add_argument("--res-dir", default="", help="资源表输出目录（本域为空）")
    ap.add_argument("--check", action="store_true")
    opts = ap.parse_args()

    _require_reference()
    res_dir = pathlib.Path(opts.res_dir) if opts.res_dir else (ROOT / "internal/release")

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
