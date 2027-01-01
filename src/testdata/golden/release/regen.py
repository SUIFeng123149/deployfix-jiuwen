from __future__ import annotations

import argparse
import contextlib
import copy
import gzip
import hashlib
import json
import pathlib
import sys
import zlib

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]
sys.path.insert(0, str(ROOT.parent / "python-reference"))
from _ref import ensure_on_path  # noqa: E402  （找不到会响亮回错，绝不静默）

ensure_on_path()

from deployfix import client_installer as CI  # noqa: E402
from deployfix import release as M  # noqa: E402
from deployfix import release_repo as R  # noqa: E402

PATH_NAMESPACES = (M, R, CI)

# 冻结的"现在"（节流窗口与发布时间都按它算）。
FROZEN_NOW = 1758370000.0
FROZEN_STAMP = "2026-09-20T12:00:00Z"
FROZEN_DATE = "Sat, 20 Sep 2026 12:00:00 +0000"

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
PROC: dict = {}
PROC_RAISE: set = set()
WHICH: dict = {}
HTTP: dict = {}
HTTP_FAIL: set = set()
DOWNLOADS: dict = {}
RUNS: dict = {}
EXE = "/fake/bin/DeployFix"
ARGV0 = "/fake/bin/DeployFix"
PYHOME = str(pathlib.Path.home())


def rec(op: str, *payload) -> None:
    if len(payload) == 0:
        CALLS.append({op: True})
    elif len(payload) == 1:
        CALLS.append({op: jsonable(payload[0])})
    else:
        CALLS.append({op: [jsonable(item) for item in payload]})


def jsonable(value):
    if isinstance(value, M.PackageEntry):
        return jsonable(value.to_dict())
    if isinstance(value, FakePath):
        return str(value)
    if isinstance(value, pathlib.PurePath):
        return str(value)
    if isinstance(value, bytes):
        return value.decode("utf-8", "replace")
    if isinstance(value, tuple):
        return [jsonable(item) for item in value]
    if isinstance(value, (set, frozenset)):
        return sorted([jsonable(item) for item in value], key=lambda item: str(item))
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
    if key in table:
        raise AssertionError(f"_snapshot 键名撞车：{key}")
    table[key] = value


# ── 假文件系统 ───────────────────────────────────────────────────────────────
class FakeStat:

    def __init__(self, size: int):
        self.st_size = size


class FakePath:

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
        # 只记路径：encoding/errors 是 Python 侧的调用细节，Go 侧没有这两个参数。
        rec("read_text", self._value)
        if self._value in FS_UNREADABLE:
            raise OSError(13, "Permission denied")
        if self._value in FS_FILES:
            return FS_FILES[self._value]
        if self._value in FS_BYTES:
            return FS_BYTES[self._value].decode(encoding or "utf-8", "replace")
        raise OSError(2, "No such file or directory")

    def read_bytes(self):
        rec("read_bytes", self._value)
        if self._value in FS_UNREADABLE:
            raise OSError(13, "Permission denied")
        return self._bytes_of()

    def write_text(self, text, encoding="utf-8", newline=None):
        rec("write_text", self._value)
        if self._value in FS_UNWRITABLE:
            raise OSError(13, "Permission denied")
        FS_FILES[self._value] = str(text)
        FS_BYTES.pop(self._value, None)
        return len(str(text))

    def write_bytes(self, data):
        rec("write_bytes", self._value)
        if self._value in FS_UNWRITABLE:
            raise OSError(13, "Permission denied")
        FS_BYTES[self._value] = bytes(data)
        FS_FILES.pop(self._value, None)
        return len(data)

    def open(self, mode="r", *args, **kwargs):
        # 只记路径与模式（Go 侧没有 buffer/encoding 这些参数）。
        rec("open", self._value, str(mode))
        if self._value in FS_UNREADABLE:
            raise OSError(13, "Permission denied")
        if "b" in mode:
            if "w" in mode or "a" in mode:
                return _FakeBinaryHandle(self._value)
            return _FakeBinaryReader(self._bytes_of())
        if "w" in mode or "a" in mode:
            return _FakeTextHandle(self._value)
        return _FakeTextReader(self.read_text())

    def mkdir(self, parents=False, exist_ok=False):
        rec("mkdir", self._value, bool(parents), bool(exist_ok))
        if self._value in FS_UNWRITABLE:
            raise OSError(13, "Permission denied")
        if parents:
            parts = [part for part in self._value.split("/") if part and part != "."]
            current = "/" if self._value.startswith("/") else ""
            for part in parts:
                current = (current + "/" + part) if current not in ("", "/") else (
                    "/" + part if current == "/" else part)
                FS_DIRS.add(current)
            if self._value.startswith("/"):
                FS_DIRS.add(self._value)
        else:
            FS_DIRS.add(self._value)

    def rglob(self, pattern):
        rec("rglob", self._value, str(pattern))
        return [FakePath(item) for item in FS_GLOB.get((self._value, str(pattern)), [])]

    def glob(self, pattern):
        rec("glob", self._value, str(pattern))
        return [FakePath(item) for item in FS_GLOB.get((self._value, str(pattern)), [])]

    def stat(self):
        rec("stat", self._value)
        if self._value in FS_FILES:
            return FakeStat(len(FS_FILES[self._value].encode("utf-8")))
        if self._value in FS_BYTES:
            return FakeStat(len(FS_BYTES[self._value]))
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
        return FakePath(mine[len(base.rstrip("/")) + 1 :])

    def unlink(self, missing_ok=False):
        rec("unlink", self._value)
        if self._value in FS_UNWRITABLE:
            raise OSError(13, "Permission denied")
        existed = self._value in FS_FILES or self._value in FS_BYTES
        FS_FILES.pop(self._value, None)
        FS_BYTES.pop(self._value, None)
        if not existed and not missing_ok:
            raise OSError(2, "No such file or directory")

    def chmod(self, mode):
        rec("chmod", self._value, int(mode))

    def is_symlink(self):
        return False

    def rename(self, target):
        rec("rename", self._value, str(target))
        if self._value in FS_UNWRITABLE:
            raise OSError(13, "Permission denied")
        if self._value in FS_FILES:
            FS_FILES[str(target)] = FS_FILES.pop(self._value)
        elif self._value in FS_BYTES:
            FS_BYTES[str(target)] = FS_BYTES.pop(self._value)
        else:
            raise OSError(2, "No such file or directory")

    def __enter__(self):
        return self

    def __exit__(self, *exc):
        return False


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


class _FakeTextHandle:
    def __init__(self, path):
        self._path = path
        self._chunks = []

    def write(self, text):
        self._chunks.append(str(text))
        return len(str(text))

    def close(self):
        FS_FILES[self._path] = "".join(self._chunks)
        FS_BYTES.pop(self._path, None)

    def __enter__(self):
        return self

    def __exit__(self, *exc):
        self.close()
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
class _Completed:
    """`subprocess.CompletedProcess` 的最小替身。"""

    def __init__(self, code=0, stdout="", stderr=""):
        self.returncode = code
        self.stdout = stdout
        self.stderr = stderr


def fake_run(args, **kwargs):
    argv = [str(item) for item in args]
    key = " ".join(argv)
    CALLS.append({"run": jsonable(argv), "timeout": kwargs.get("timeout"),
                  "cwd": kwargs.get("cwd")})
    if key in PROC_RAISE:
        raise OSError(2, "No such file or directory")
    row = PROC.get(key) or {}
    return _Completed(int(row.get("rc") or 0), str(row.get("stdout") or ""),
                      str(row.get("stderr") or ""))


def fake_which(name):
    rec("which", str(name))
    return WHICH.get(str(name)) or None


class FakeConnectError(ConnectionError):
    pass


def fake_http_get(url, timeout):
    rec("http_get", url, timeout)
    if url in HTTP_FAIL:
        raise FakeConnectError(f"假的连接失败：{url}")
    if url not in HTTP:
        raise ConnectionError(f"假的 404：{url}")
    return HTTP[url]


def fake_http_download(url, target, timeout):
    rec("http_download", url, str(target), timeout)
    if url in HTTP_FAIL:
        raise FakeConnectError(f"假的连接失败：{url}")
    data = DOWNLOADS.get(url, "")
    FS_BYTES[str(target)] = data.encode("utf-8")
    FS_FILES.pop(str(target), None)


def fake_copy2(source, target, **kwargs):
    src, dst = str(source), str(target)
    rec("copy2", src, dst)
    if src in FS_BYTES:
        FS_BYTES[dst] = FS_BYTES[src]
        FS_FILES.pop(dst, None)
    elif src in FS_FILES:
        FS_FILES[dst] = FS_FILES[src]
        FS_BYTES.pop(dst, None)
    else:
        raise OSError(2, "No such file or directory")


def fake_rmtree(path, **kwargs):
    target = str(path)
    rec("rmtree", target)
    prefix = target.rstrip("/") + "/"
    for key in [key for key in FS_FILES if key == target or key.startswith(prefix)]:
        FS_FILES.pop(key, None)
    for key in [key for key in FS_BYTES if key == target or key.startswith(prefix)]:
        FS_BYTES.pop(key, None)
    for key in [key for key in FS_DIRS if key == target or key.startswith(prefix)]:
        FS_DIRS.discard(key)


def fake_move(source, target):
    rec("move", str(source), str(target))
    fake_copy2(source, target)
    fake_rmtree(source)


def fake_clock_time():
    rec("time", FROZEN_NOW)
    return FROZEN_NOW


def fake_clock_monotonic():
    rec("monotonic", FROZEN_NOW)
    return FROZEN_NOW


def fake_sleep(seconds):
    rec("sleep", seconds)


def fake_strftime(fmt, moment=None):
    rec("strftime", str(fmt))
    if fmt == "%Y-%m-%dT%H:%M:%SZ":
        return FROZEN_STAMP
    if fmt == "%a, %d %b %Y %H:%M:%S +0000":
        return FROZEN_DATE
    return str(fmt)


def fake_gmtime(seconds=None):
    rec("gmtime", seconds)
    return "fake-struct-time"


class _FakeGzipFile:

    def __init__(self, filename="", mode="wb", fileobj=None, mtime=0, **kwargs):
        rec("gzip", str(filename), str(mode), mtime)
        self._fileobj = fileobj
        self._buffer = bytearray()

    def write(self, data):
        self._buffer.extend(bytes(data))
        return len(data)

    def close(self):
        raw = bytes(self._buffer)
        header = b"\x1f\x8b\x08\x00" + (0).to_bytes(4, "little") + b"\x00\xff"
        deflated = zlib.compressobj(9, zlib.DEFLATED, -zlib.MAX_WBITS)
        body = deflated.compress(raw) + deflated.flush()
        trailer = (zlib.crc32(raw) & 0xFFFFFFFF).to_bytes(4, "little") + \
            (len(raw) & 0xFFFFFFFF).to_bytes(4, "little")
        self._fileobj.write(header + body + trailer)
        self._fileobj.close()

    def __enter__(self):
        return self

    def __exit__(self, *exc):
        self.close()
        return False


def fake_sha256_env():
    """假 environ（`os.environ.get` 走它）。"""
    return ENVIRON


PATCHES_TABLE = (
    ("M", "Path", "fake_path_factory"),
    ("R", "Path", "fake_path_factory"),
    ("CI", "Path", "fake_path_factory"),
    ("M", "shutil", "shutil_proxy"),
    ("R", "shutil", "shutil_proxy"),
    ("M", "subprocess", "subprocess_proxy"),
    ("R", "subprocess", "subprocess_proxy"),
    ("M", "time", "time_proxy"),
    ("R", "time", "time_proxy"),
    ("M", "os", "os_proxy"),
    ("M", "_http_get", "fake_http_get"),
    ("M", "_http_download", "fake_http_download"),
    ("M", "state_path", "state_path_callable"),
    ("M", "_platform_key", "platform_key_callable"),
    ("M", "_is_deferred_package", "is_deferred_callable"),
    ("M", "sha256_file", "fake_sha256_file"),
    ("R", "sha256_file", "fake_sha256_file"),
    ("CI", "read_manifest", "read_manifest_callable"),
    ("CI", "default_root", "default_root_callable"),
    ("R", "find_tool", "fake_which"),
    ("GZ", "GzipFile", "gzip_file_class"),
)

INJECTED_TABLE = (
    ("M", "_dpkg_has_package", "dpkg_has_package_callable"),
)

_MODULE_OF = {"M": M, "R": R, "CI": CI, "GZ": gzip}


_ABSENT = object()


def _snapshot() -> dict:
    saved: dict = {}
    for module_key, name, _ in PATCHES_TABLE:
        module = _MODULE_OF[module_key]
        _put(saved, module_key + "." + name, getattr(module, name))
    for module_key, name, _ in INJECTED_TABLE:
        module = _MODULE_OF[module_key]
        _put(saved, module_key + "." + name, module.__dict__.get(name, _ABSENT))
    return saved


ORIGINALS = _snapshot()


def _patch_value(token: str):
    """把 `PATCHES_TABLE` 里的记号换成真值（每条用例现算的那几个走这里）。"""
    table = {
        "fake_path_factory": fake_path_factory,
        "shutil_proxy": _ShutilProxy(),
        "subprocess_proxy": _SubprocessProxy(),
        "time_proxy": _TimeProxy(),
        "os_proxy": _OsProxy(),
        "sys_proxy": _SysProxy(),
        "fake_http_get": fake_http_get,
        "fake_http_download": fake_http_download,
        "fake_sha256_file": _fake_sha256_file,
        "fake_which": fake_which,
        "gzip_file_class": _FakeGzipFile,
    }
    if token in table:
        return table[token]
    if token == "state_path_callable":
        return lambda config=None: FakePath(CURRENT["state_path"])
    if token == "platform_key_callable":
        return lambda: CURRENT["platform_key"]
    if token == "is_deferred_callable":
        return lambda root, package: bool(CURRENT["is_deferred"])
    if token == "dpkg_has_package_callable":
        return lambda name: _fake_dpkg_has_package(str(name))
    if token == "read_manifest_callable":
        return _fake_read_manifest
    if token == "default_root_callable":
        return lambda platform_name=None, environ=None: FakePath(CURRENT["default_root"])
    raise AssertionError("未知的注入记号：" + token)


# 每条用例的"现算"取值（`injected()` 开头填）。
CURRENT: dict = {}


def _apply_patches() -> None:
    for module_key, name, token in PATCHES_TABLE:
        setattr(_MODULE_OF[module_key], name, _patch_value(token))
    for module_key, name, token in INJECTED_TABLE:
        setattr(_MODULE_OF[module_key], name, _patch_value(token))


def _restore_patches(saved: dict) -> None:
    for module_key, name, _ in PATCHES_TABLE:
        setattr(_MODULE_OF[module_key], name, saved[module_key + "." + name])
    for module_key, name, _ in INJECTED_TABLE:
        original = saved[module_key + "." + name]
        if original is _ABSENT:
            _MODULE_OF[module_key].__dict__.pop(name, None)
            continue
        setattr(_MODULE_OF[module_key], name, original)


@contextlib.contextmanager
def injected(case: dict):
    global FS_FILES, FS_DIRS, FS_GLOB, FS_BYTES, FS_UNREADABLE, FS_UNWRITABLE
    global ENVIRON, PROC, PROC_RAISE, WHICH, HTTP, HTTP_FAIL, DOWNLOADS, CURRENT
    saved = _snapshot()
    fs = case.get("fs") or {}
    FS_FILES = {str(key): str(value) for key, value in (fs.get("files") or {}).items()}
    FS_BYTES = {}
    for key, value in (fs.get("binaries") or {}).items():
        FS_BYTES[str(key)] = str(value).encode("utf-8")
    FS_DIRS = {str(item) for item in (fs.get("dirs") or [])}
    FS_GLOB = {(str(item[0]), str(item[1])): [str(x) for x in (item[2] or [])]
               for item in (fs.get("glob") or [])}
    FS_UNREADABLE = {str(item) for item in (fs.get("unreadable") or [])}
    FS_UNWRITABLE = {str(item) for item in (fs.get("unwritable") or [])}
    ENVIRON = {str(key): str(value) for key, value in (case.get("environ") or {}).items()}
    PROC = {str(key): dict(value or {}) for key, value in (case.get("proc") or {}).items()}
    PROC_RAISE = {str(item) for item in (case.get("proc_raise") or [])}
    WHICH = {str(key): str(value) for key, value in (case.get("which") or {}).items()}
    HTTP = {str(key): str(value) for key, value in (case.get("http") or {}).items()}
    HTTP_FAIL = {str(item) for item in (case.get("http_fail") or [])}
    DOWNLOADS = {str(key): str(value) for key, value in (case.get("downloads") or {}).items()}
    CURRENT = {
        "exe": str(case.get("exe") or "/fake/bin/DeployFix"),
        "argv0": str(case.get("argv0") or "/fake/bin/DeployFix"),
        "state_path": str(case.get("state_path") or "/fake/home/update.json"),
        "platform_key": str(case.get("platform_key") or "linux-x86_64"),
        "running_root": case.get("running_root"),
        "default_root": str(case.get("default_root") or "/fake/default-root"),
        "is_deferred": bool(case.get("is_deferred")),
    }
    _apply_patches()
    try:
        yield
    finally:
        _restore_patches(saved)
        FS_FILES = {}
        FS_BYTES = {}
        FS_DIRS = set()
        FS_GLOB = {}
        FS_UNREADABLE = set()
        FS_UNWRITABLE = set()
        ENVIRON = {}
        PROC = {}
        PROC_RAISE = set()
        WHICH = {}
        HTTP = {}
        HTTP_FAIL = set()
        DOWNLOADS = {}
        CURRENT = {}
        CALLS.clear()


# ── 模块级代理（只顶掉"读机器"的那几个名字）────────────────────────────────
class _ShutilProxy:
    """`shutil` 的替身：`which` / `copy2` / `rmtree` / `move` 走假件，其余转发真实现。"""

    def __getattr__(self, name):
        if name == "which":
            return fake_which
        if name == "copy2":
            return fake_copy2
        if name == "rmtree":
            return fake_rmtree
        if name == "move":
            return fake_move
        import shutil as real

        return getattr(real, name)


class _SubprocessProxy:
    """`subprocess` 的替身：`run` 走假件，`TimeoutExpired` 等转发真实现。"""

    def __getattr__(self, name):
        if name == "run":
            return fake_run
        import subprocess as real

        return getattr(real, name)


class _TimeProxy:
    """`time` 的替身：`time` / `monotonic` / `sleep` / `strftime` / `gmtime` 走假件。"""

    def __getattr__(self, name):
        if name == "time":
            return fake_clock_time
        if name == "monotonic":
            return fake_clock_monotonic
        if name == "sleep":
            return fake_sleep
        if name == "strftime":
            return fake_strftime
        if name == "gmtime":
            return fake_gmtime
        import time as real

        return getattr(real, name)


class _OsProxy:
    """`os` 的替身：`environ` 走假件、`replace` 走假件，其余转发真实现。"""

    def __init__(self):
        self.environ = _FakeEnviron()

    def __getattr__(self, name):
        if name == "replace":
            return fake_move
        import os as real

        return getattr(real, name)


class _FakeEnviron(dict):

    def __init__(self, *args, **kwargs):
        super().__init__(*args, **kwargs)

    def get(self, key, default=None):
        return ENVIRON.get(str(key), default)

    def __contains__(self, key):
        return str(key) in ENVIRON

    def __getitem__(self, key):
        return ENVIRON[str(key)]


class _SysProxy:

    def __getattr__(self, name):
        if name == "executable":
            return CURRENT["exe"]
        if name == "argv":
            return [CURRENT["argv0"]]
        import sys as real

        return getattr(real, name)


def _fake_dpkg_has_package(name: str) -> bool:
    dpkg = fake_which("dpkg")
    if not dpkg:
        return False
    try:
        result = fake_run([dpkg, "-s", str(name)], timeout=10)
    except OSError:
        return False
    return result.returncode == 0 and "Status: install ok installed" in (result.stdout or "")


def _fake_sha256_file(path, *args, **kwargs):
    rec("read_bytes", str(path))
    target = str(path)
    if target in FS_BYTES:
        return hashlib.sha256(FS_BYTES[target]).hexdigest()
    if target in FS_FILES:
        return hashlib.sha256(FS_FILES[target].encode("utf-8")).hexdigest()
    raise OSError(2, "No such file or directory")


def _fake_read_manifest(root):
    rec("read_install_manifest", str(root))
    path = str(root).rstrip("/") + "/install.json"
    if path not in FS_FILES:
        return None
    with contextlib.suppress(ValueError):
        return json.loads(FS_FILES[path].lstrip("\ufeff"))
    return None


def _assert_restored() -> None:
    now = _snapshot()
    if set(now) != set(ORIGINALS):
        raise AssertionError("_snapshot 的键集变了："
                             + "、".join(sorted(set(now) ^ set(ORIGINALS))))
    leaked = [name for name, value in ORIGINALS.items() if now[name] is not value]
    for name, value in (("FS_FILES", FS_FILES), ("FS_BYTES", FS_BYTES), ("FS_DIRS", FS_DIRS),
                        ("FS_GLOB", FS_GLOB), ("ENVIRON", ENVIRON), ("PROC", PROC),
                        ("WHICH", WHICH), ("HTTP", HTTP), ("DOWNLOADS", DOWNLOADS),
                        ("CALLS", CALLS)):
        if value:
            leaked.append(name)
    if leaked:
        raise AssertionError("regen 没有还原这些模块级名字：" + "、".join(leaked))


DISPATCH: dict = {}


def _register(name):
    def wrapper(fn):
        DISPATCH[name] = fn
        return fn
    return wrapper


def _manifest_from(case, key="manifest"):
    return M.ReleaseManifest.from_dict(_case_dict(case, key))


def _case_dict(case, key):
    value = case.get(key)
    return copy.deepcopy(value) if value is not None else {}


def _dump_manifest(manifest):
    return manifest.to_dict()


def _entry_view(entry):
    if entry is None:
        return None
    return entry.to_dict()


def _fs_view(names=None):
    out = {"files": {key: FS_FILES[key] for key in sorted(FS_FILES)}}
    out["binaries"] = {key: "<" + str(len(FS_BYTES[key])) + " 字节>" for key in sorted(FS_BYTES)}
    out["dirs"] = sorted(FS_DIRS)
    return out


# ── ① 纯函数：形态 / 版本 ───────────────────────────────────────────────────
@_register("format_of")
def _c_format_of(case):
    results = [[name, M.format_of(name)] for name in case.get("names") or []]
    return {"results": results}


@_register("parse_version")
def _c_parse_version(case):
    results = [[text, list(M.parse_version(text))] for text in case.get("versions") or []]
    return {"results": results}


@_register("is_newer")
def _c_is_newer(case):
    results = []
    for candidate, current in case.get("pairs") or []:
        results.append([candidate, current, bool(M.is_newer(candidate, current))])
    return {"results": results}


# ── ② 清单：schema / 键序 / 老键兼容 ────────────────────────────────────────
@_register("package_entry_roundtrip")
def _c_package_entry_roundtrip(case):
    """`PackageEntry.to_dict` / `from_dict`：`name`/`notes` 为空时不进载荷；
    `format` 的推导链是 `data["format"] or format_of(name) or FORMAT_ZIP`。"""
    results = []
    for row in case.get("entries") or []:
        entry = M.PackageEntry.from_dict(str(row.get("platform") or ""),
                                         _case_dict(row, "data"))
        payload = entry.to_dict()
        again = M.PackageEntry.from_dict(str(row.get("platform") or ""), payload)
        results.append({"platform": entry.platform, "payload": payload,
                        "roundtrip": again.to_dict()})
    return {"results": results}


@_register("manifest_to_dict")
def _c_manifest_to_dict(case):
    """`ReleaseManifest.to_dict()`：顶层键序 + `formats` 的形态序 +
    "只有形态没有默认包"的平台也要能被读出来。"""
    manifest = _manifest_from(case)
    return {"payload": _dump_manifest(manifest)}


@_register("manifest_from_dict")
def _c_manifest_from_dict(case):
    manifest = _manifest_from(case)
    packages = {key: _entry_view(value) for key, value in manifest.packages.items()}
    variants = {key: dict(table) for key, table in manifest.variants.items()}
    return {"version": manifest.version, "channel": manifest.channel,
            "base_url": manifest.base_url, "min_version": manifest.min_version,
            "packages": packages, "variants": variants}


@_register("package_for")
def _c_package_for(case):
    manifest = _manifest_from(case)
    results = []
    for row in case.get("queries") or []:
        entry = manifest.package_for(str(row.get("platform") or ""),
                                     str(row.get("format") or ""))
        results.append({"platform": row.get("platform"), "format": row.get("format"),
                        "found": entry is not None,
                        "entry": _entry_view(entry)})
    return {"results": results}


@_register("available_formats")
def _c_available_formats(case):
    """这个平台在清单里有哪些形态（默认包算一种，去重后按字典序）。"""
    manifest = _manifest_from(case)
    results = [
        [platform, list(manifest.available_formats(str(platform)))]
        for platform in case.get("platforms") or []
    ]
    return {"results": results}


@_register("write_manifest")
def _c_write_manifest(case):
    manifest = _manifest_from(case)
    path = str(case.get("path") or "/fake/out/versions.json")
    M.write_manifest(manifest, FakePath(path))
    return {"path": path, "fs": _fs_view()}


@_register("read_manifest")
def _c_read_manifest(case):
    manifest = M.read_manifest(FakePath(str(case.get("path") or "/fake/out/versions.json")))
    return {"payload": _dump_manifest(manifest)}


# ── ③ 更新检查（纯函数 + 节流 + 落盘）───────────────────────────────────────
@_register("update_from_manifest")
def _c_update_from_manifest(case):
    manifest = _manifest_from(case)
    info = M.update_from_manifest(manifest, str(case.get("current") or ""),
                                  str(case.get("platform") or ""),
                                  str(case.get("format") or ""))
    return {"info": info.to_dict() if info else None,
            "summary": info.summary() if info else None}


@_register("manifest_url")
def _c_manifest_url(case):
    """`[update].manifest_url` 读取（空 = 关闭更新检查）。"""
    config = _case_dict(case, "config")
    return {"url": M.manifest_url(config), "enabled": bool(M.is_enabled(config))}


@_register("last_check")
def _c_last_check(case):
    return {"state": M.last_check(_case_dict(case, "config"))}


@_register("check_update")
def _c_check_update(case):
    """查一次更新：节流窗口 / 失败当没更新 / 状态文件落盘（`checked_at` 进契约）。"""
    config = _case_dict(case, "config")
    info = M.check_update(config, current=str(case.get("current") or ""),
                          platform_key=str(case.get("platform") or ""),
                          ttl_s=float(case.get("ttl_s") or 0),
                          force=bool(case.get("force")),
                          timeout=float(case.get("timeout") or 3.0),
                          format=str(case.get("format") or ""))
    return {"info": info.to_dict() if info else None,
            "state": _read_state_view(str(case.get("state_path") or "/fake/home/update.json")),
            "fs": _fs_view()}


def _read_state_view(path):
    if path in FS_FILES:
        with contextlib.suppress(ValueError):
            return json.loads(FS_FILES[path])
    return None


@_register("update_info_summary")
def _c_update_info_summary(case):
    """`UpdateInfo.summary()`：用户可见文案（措辞 / 空格 / 全角标点都是契约）。"""
    return {"summary": M.UpdateInfo(**_case_dict(case, "info")).summary()}


@_register("apply_result_summary")
def _c_apply_result_summary(case):
    """`UpdateApplyResult.summary()` / `to_dict()`：三条分支的文案与键序。"""
    result = M.UpdateApplyResult(**_case_dict(case, "result"))
    return {"summary": result.summary(), "payload": result.to_dict()}


# ── ④ 安装形态判定 ─────────────────────────────────────────────────────────
def installation_form_with(case):
    if ENVIRON.get("APPIMAGE"):
        return M.FORMAT_APPIMAGE
    root = case.get("root")
    if root:
        candidates = [FakePath(str(root))]
    else:
        candidates = []
        inputs = [str(case.get("exe") or ""), str(case.get("argv0") or "")]
        running = running_install_root_with(inputs, ENVIRON)
        if running is not None:
            candidates.append(running)
        candidates.append(FakePath(CURRENT["default_root"]))
    for candidate in candidates:
        if candidate is not None and CI.read_manifest(candidate) is not None:
            return M.FORMAT_ZIP
    if (FakePath(M.DEB_PAYLOAD_DIR) / M._ARTIFACT_NAME).is_file():
        return M.FORMAT_DEB
    if _fake_dpkg_has_package(M.DEB_PACKAGE_NAME):
        return M.FORMAT_DEB
    return ""


@_register("installation_form")
def _c_installation_form(case):
    return {"form": installation_form_with(case)}


def running_install_root_with(inputs, environ):
    seen: list = []
    for raw in list(inputs) + [environ.get("DEPLOYFIX_ROOT", "")]:
        if not raw:
            continue
        path = FakePath(raw)
        seen.extend(list(path.parents)[:4])
    for candidate in seen:
        if (candidate / "install.json").is_file():
            return candidate
    return None


@_register("running_install_root")
def _c_running_install_root(case):
    inputs = []
    if case.get("exe"):
        inputs.append(str(case["exe"]))
    if case.get("argv0"):
        inputs.append(str(case["argv0"]))
    found = running_install_root_with(inputs, ENVIRON)
    return {"root": str(found) if found is not None else None}


@_register("dpkg_has_package")
def _c_dpkg_has_package(case):
    """`dpkg -s <name>` 说装好了没有（只读；找不到 dpkg / 超时都当没有）。"""
    return {"installed": bool(M._dpkg_has_package(str(case.get("name") or "deployfix")))}


# ── ⑤ sha256 / 校验 / 下载 ─────────────────────────────────────────────────
@_register("sha256_file")
def _c_sha256_file(case):
    return {"digest": M.sha256_file(FakePath(str(case.get("path") or "/fake/x.bin")))}


@_register("verify_package")
def _c_verify_package(case):
    ok, detail = M.verify_package(FakePath(str(case.get("path") or "/fake/x.bin")),
                                 str(case.get("sha256") or ""))
    return {"ok": bool(ok), "detail": detail}


@_register("download_package")
def _c_download_package(case):
    info = M.UpdateInfo(**_case_dict(case, "info"))
    path, detail = M.download_package(info, FakePath(str(case.get("out") or "/fake/out")),
                                      timeout=float(case.get("timeout") or 300.0))
    return {"path": str(path) if path is not None else None, "detail": detail,
            "fs": _fs_view()}


@_register("stage_and_probe")
def _c_stage_and_probe(case):
    stage, version, note = M._stage_and_probe(
        FakePath(str(case.get("package") or "/fake/pkg")),
        runner=(lambda argv: (0, str(case.get("output") or ""))) if case.get("runner") else None,
        timeout=int(case.get("timeout") or 180))
    return {"staging": str(stage) if stage is not None else None,
            "version": version, "note": note}


# ── ⑥ 发布（清单合并）──────────────────────────────────────────────────────
@_register("publish")
def _c_publish(case):
    """发布产物：包文件 + `versions.json`；`merge_existing` 保留别的平台 / 形态。"""
    manifest, path, target = M.publish(
        FakePath(str(case.get("artifact") or "/fake/artifact.zip")),
        FakePath(str(case.get("out") or "/fake/out")),
        version=str(case.get("version") or ""),
        base_url=str(case.get("base_url") or ""),
        platform_key=str(case.get("platform") or ""),
        channel=str(case.get("channel") or M.DEFAULT_CHANNEL),
        notes=str(case.get("notes") or ""),
        min_version=str(case.get("min_version") or ""),
        file_count=int(case.get("file_count") or 0),
        merge_existing=bool(case.get("merge_existing", True)),
        format=str(case.get("format") or ""))
    return {"manifest": _dump_manifest(manifest), "path": str(path), "target": str(target),
            "fs": _fs_view()}


# ── ⑦ apt：control / pool / Packages ───────────────────────────────────────
@_register("control_fields")
def _c_control_fields(case):
    """读 `.deb` 的 control 字段（续行、无冒号行跳过、键与值都 strip）。"""
    fields = R.control_fields(FakePath(str(case.get("deb") or "/fake/a.deb")))
    return {"fields": fields}


@_register("deb_file_name")
def _c_deb_file_name(case):
    return {"name": R.deb_file_name(FakePath(str(case.get("deb") or "/fake/a.deb")))}


@_register("pool_path")
def _c_pool_path(case):
    return {"path": R.pool_path(FakePath(str(case.get("deb") or "/fake/a.deb")),
                                component=str(case.get("component") or R.DEFAULT_COMPONENT),
                                name=str(case.get("name") or ""))}


@_register("packages_entry")
def _c_packages_entry(case):
    """一条 `Packages` 记录：control 字段 + `Filename`/`Size`/`SHA256`；
    多行值的续行要补前导空格。"""
    return {"entry": R.packages_entry(FakePath(str(case.get("deb") or "/fake/a.deb")),
                                      component=str(case.get("component")
                                                    or R.DEFAULT_COMPONENT))}


@_register("guess_arch")
def _c_guess_arch(case):
    debs = [FakePath(str(item)) for item in (case.get("debs") or [])]
    return {"arch": R.guess_arch(debs)}


# ── ⑧ apt：Release / 索引清洗 / 建仓库 / 成形判定 ───────────────────────────
@_register("release_text")
def _c_release_text(case):
    return {"text": R.release_text(suite=str(case.get("suite") or R.DEFAULT_SUITE),
                                   component=str(case.get("component")
                                                 or R.DEFAULT_COMPONENT),
                                   arch=str(case.get("arch") or "amd64"),
                                   hashes=_case_dict(case, "hashes"),
                                   origin=str(case.get("origin") or R.DEFAULT_ORIGIN),
                                   label=str(case.get("label") or R.DEFAULT_LABEL),
                                   description=str(case.get("description")
                                                   or R.DEFAULT_DESCRIPTION))}


@_register("clean_index")
def _c_clean_index(case):
    return {"text": R.clean_index(str(case.get("output") or ""))}


@_register("build_repo")
def _c_build_repo(case):
    """建仓库：pool + `Packages`(.gz) + `Release` + README；索引器优先
    `dpkg-scanpackages`（找不到就用内置生成）。"""
    result = R.build_repo([FakePath(str(item)) for item in (case.get("debs") or [])],
                          FakePath(str(case.get("out") or "/fake/apt")),
                          suite=str(case.get("suite") or R.DEFAULT_SUITE),
                          component=str(case.get("component") or R.DEFAULT_COMPONENT),
                          clean=bool(case.get("clean", True)))
    payload = result.to_dict()
    payload["steps"] = list(result.steps)
    return {"result": payload, "fs": _fs_view()}


@_register("readme_text")
def _c_readme_text(case):
    """仓库自带的 `README.txt`（用户会照抄里面的 sources.list 行）。"""
    result = R.RepoResult(path=FakePath(str(case.get("path") or "/fake/apt")),
                          suite=str(case.get("suite") or R.DEFAULT_SUITE),
                          component=str(case.get("component") or R.DEFAULT_COMPONENT),
                          arch=str(case.get("arch") or "amd64"),
                          packages=list(case.get("packages") or []),
                          versions=list(case.get("versions") or []))
    return {"text": R.readme_text(result)}


@_register("inspect_repo")
def _c_inspect_repo(case):
    return {"payload": R.inspect_repo(FakePath(str(case.get("path") or "/fake/apt")))}


# ── ⑨ 常量表 ───────────────────────────────────────────────────────────────
@_register("constants")
def _c_constants(case):
    return {
        "MANIFEST_SCHEMA": M.MANIFEST_SCHEMA,
        "MANIFEST_NAME": M.MANIFEST_NAME,
        "STATE_NAME": M.STATE_NAME,
        "DEFAULT_CHANNEL": M.DEFAULT_CHANNEL,
        "DEFAULT_TTL_S": M.DEFAULT_TTL_S,
        "ARTIFACT_NAME": M._ARTIFACT_NAME,
        "PENDING_DIR": M._PENDING_DIR,
        "FORMATS": list(M.FORMATS),
        "DEB_PACKAGE_NAME": M.DEB_PACKAGE_NAME,
        "DEB_PAYLOAD_DIR": M.DEB_PAYLOAD_DIR,
        "DEFAULT_SUITE": R.DEFAULT_SUITE,
        "DEFAULT_COMPONENT": R.DEFAULT_COMPONENT,
        "DEFAULT_ORIGIN": R.DEFAULT_ORIGIN,
        "DEFAULT_LABEL": R.DEFAULT_LABEL,
        "DEFAULT_DESCRIPTION": R.DEFAULT_DESCRIPTION,
        "REPO_KIND": "apt-repo",
        "APP_SUBDIR": CI.APP_DIR,
        "INSTALL_MANIFEST_NAME": CI.MANIFEST_NAME,
        "GATE_NETWORK": "DEPLOYFIX_RELEASE_ALLOW_NETWORK",
        "GATE_WRITE": "DEPLOYFIX_RELEASE_ALLOW_WRITE",
        "GATE_SUBPROCESS": "DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS",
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
        except Exception:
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
        "note": "由 regen.py 跑参考实现（`release.py` 1186 行 + `release_repo.py` 440 行）生成；"
                "注入面：假文件系统（三个 Path 命名空间 + shutil 的 copy2/rmtree/move）/ "
                "假 HTTP（url + timeout + 落点）/ 假子进程（argv + 超时 + cwd）/ 假 which / "
                "假 gzip（mtime=0 的字节确定性照旧）/ 假时钟（节流窗口 + 冻结发布时间）/ "
                "假 environ / 假进程自身信息（sys.executable / sys.argv）。"
                "**一次真子进程、一次真连接、一次真写盘都没有**。"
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
        source = pathlib.Path(M.__file__).with_name(name)
        (res_dir / name).write_text(source.read_text(encoding="utf-8"), encoding="utf-8")


def artifacts(cases: dict, *, out_dir: pathlib.Path | None = None) -> dict:
    target = pathlib.Path(out_dir) if out_dir else HERE
    return {target / "expected.json": render(build(cases))}


def _require_reference() -> None:
    if M is None or R is None or CI is None:  # pragma: no cover - 不可达
        raise SystemExit("【必须填】参考实现尚未 import：见 regen.py 文件头与 import 段")


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--out-dir", default=str(HERE))
    ap.add_argument("--res-dir", default="", help="资源表输出目录（缺省推算到 Go 包目录）")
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
    print(f"已写 expected.json：cases {len(expected['cases'])} 条"
          + (f"；资源表 {len(RESOURCES)} 个已拷到 {res_dir}" if RESOURCES else ""))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
