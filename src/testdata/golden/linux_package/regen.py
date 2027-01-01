from __future__ import annotations

import argparse
import contextlib
import fnmatch
import json
import pathlib
import sys
import time as real_time
import types

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]
sys.path.insert(0, str(ROOT.parent / "python-reference"))
from _ref import ensure_on_path  # noqa: E402  （找不到会响亮回错，绝不静默）

ensure_on_path()

from deployfix import artifacts as A  # noqa: E402
from deployfix import linux_package as M  # noqa: E402
from deployfix import packaging as PK  # noqa: E402

# ── 域内全局（用例之间必须清空；自检器盯着它们）──────────────────────────────
CALLS: list = []
FS_NODES: dict = {}
FS_ORDER: list = []
FS_CWD = "/repo"
FS_HOME = "/home/tester"
FS_SYMLINKS: set = set()
WHICH: dict = {}
RUNS: dict = {}
RUN_FAIL: set = set()
FETCH: dict = {}
FETCH_FAIL: set = set()
TEMPDIR = "/tmp/deployfix-work"
ZIP_WRITTEN: dict = {}
CLOCK = 1600000000.0
MACHINE = "x86_64"
SYSTEM = "Linux"
ENVIRON: dict = {}
PATHSEP = ":"
OS_SEP = "/"
PYHOME = str(pathlib.Path.home())

REAL_TIME = real_time


def rec(op: str, *payload) -> None:
    if len(payload) == 0:
        CALLS.append({op: True})
    elif len(payload) == 1:
        CALLS.append({op: jsonable(payload[0])})
    else:
        CALLS.append({op: [jsonable(item) for item in payload]})


# ── 通用小工具 ───────────────────────────────────────────────────────────────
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
    if isinstance(value, bytearray):
        return bytes(value).decode("utf-8", "replace")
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
        return (value.replace("<LIVE_HOME>", home).replace("<REAL_HOME>", PYHOME)
                .replace("<LIVE_TMP>", "/tmp/deployfix-work"))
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
def _clean(text: str) -> str:
    while "//" in text:
        text = text.replace("//", "/")
    if len(text) > 1 and text.endswith("/"):
        text = text.rstrip("/") or "/"
    return text


class FakePath:
    def __init__(self, *parts):
        if len(parts) == 1 and isinstance(parts[0], FakePath):
            text = str(parts[0])
        else:
            text = ""
            for part in parts:
                piece = str(part)
                if piece.startswith("/"):
                    text = piece
                elif text == "" or text.endswith("/"):
                    text = text + piece
                else:
                    text = text + "/" + piece
            if text == "":
                text = "."
        self._value = _clean(text)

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
        return str(self) < str(other)

    def __truediv__(self, other):
        base = self._value
        if base.endswith("/"):
            return FakePath(base + str(other))
        return FakePath(base + "/" + str(other))

    # ── 纯属性（不记账）─────────────────────────────────────────────────────
    @property
    def name(self):
        return self._value.rsplit("/", 1)[-1]

    @property
    def suffix(self):
        name = self.name
        if name.startswith(".") and "." not in name[1:]:
            return ""
        index = name.rfind(".")
        return name[index:] if index > 0 else ""

    @property
    def parent(self):
        return FakePath(self._value.rsplit("/", 1)[0] or "/")

    @property
    def parents(self):
        out = []
        current = self._value
        while True:
            head = current.rsplit("/", 1)[0]
            if not head:
                head = "/"
            out.append(FakePath(head))
            if head == "/" or head == current:
                break
            current = head
        return tuple(out)

    @property
    def parts(self):
        return tuple(self._value.split("/"))

    def expanduser(self):
        if self._value == "~" or self._value.startswith("~/"):
            return FakePath(FS_HOME + self._value[1:])
        return FakePath(self._value)

    def relative_to(self, other):
        base = str(other).rstrip("/")
        if not self._value.startswith(base + "/"):
            raise ValueError(f"{self._value!r} is not in the subpath of {base!r}")
        return FakePath(self._value[len(base) + 1:])

    def with_suffix(self, suffix):
        name = self.name
        index = name.rfind(".")
        stem = name[:index] if index > 0 else name
        parent = self._value[: len(self._value) - len(name)]
        return FakePath(parent + stem + str(suffix))

    # ── 类方法（读机器：记账）──────────────────────────────────────────────
    @classmethod
    def cwd(cls):
        rec("cwd", True)
        return FakePath(FS_CWD)

    @classmethod
    def home(cls):
        rec("home", True)
        return FakePath(FS_HOME)

    # ── 读面（记账）────────────────────────────────────────────────────────
    def is_file(self):
        rec("is_file", self._value)
        node = FS_NODES.get(self._value)
        return node is not None and node.get("kind") == "file"

    def is_dir(self):
        rec("is_dir", self._value)
        node = FS_NODES.get(self._value)
        return node is not None and node.get("kind") == "dir"

    def exists(self):
        rec("exists", self._value)
        return self._value in FS_NODES

    def is_symlink(self):
        rec("is_symlink", self._value)
        return self._value in FS_SYMLINKS

    def stat(self):
        rec("stat", self._value)
        node = FS_NODES.get(self._value)
        if node is None:
            raise FileNotFoundError(2, "No such file or directory", self._value)
        return types.SimpleNamespace(st_size=int(node.get("size") or 0),
                                     st_mode=int(node.get("mode") or 0o644),
                                     st_mtime=float(node.get("mtime") or 0.0))

    def read_text(self, encoding="utf-8", errors=None):
        rec("read_text", self._value)
        node = FS_NODES.get(self._value)
        if node is None or node.get("kind") != "file":
            raise FileNotFoundError(2, "No such file or directory", self._value)
        return str(node.get("text") or "")

    def read_bytes(self):
        rec("read_bytes", self._value)
        node = FS_NODES.get(self._value)
        if node is None or node.get("kind") != "file":
            raise FileNotFoundError(2, "No such file or directory", self._value)
        data = node.get("data")
        if data is None:
            data = str(node.get("text") or "").encode("utf-8")
        return bytes(data)

    def open(self, mode="r", *args, **kwargs):
        return _FakeFile(self._value, mode)

    def resolve(self, strict=False):
        rec("resolve", self._value)
        return FakePath(self._value)

    def rglob(self, pattern):
        rec("rglob", self._value, str(pattern))
        prefix = self._value.rstrip("/") + "/"
        out = []
        for item in FS_ORDER:
            if not item.startswith(prefix):
                continue
            if fnmatch.fnmatch(item[len(prefix):], str(pattern)):
                out.append(FakePath(item))
        return out

    def glob(self, pattern, **kwargs):
        rec("glob", self._value, str(pattern))
        prefix = self._value.rstrip("/") + "/"
        out = []
        for item in FS_ORDER:
            if not item.startswith(prefix):
                continue
            rel = item[len(prefix):]
            if "/" in rel:
                continue
            if fnmatch.fnmatch(rel, str(pattern)):
                out.append(FakePath(item))
        return sorted(out)

    def write_text(self, text, encoding="utf-8", newline=None):
        text = str(text)
        if newline == "\r\n":
            text = text.replace("\n", "\r\n")
        elif newline == "\r":
            text = text.replace("\n", "\r")
        rec("write_text", self._value, text)
        _put_file(self._value, text.encode("utf-8"),
                  mode=int((FS_NODES.get(self._value) or {}).get("mode") or 0o100644))
        FS_NODES[self._value]["text"] = text

    def write_bytes(self, data):
        payload = bytes(data)
        rec("write_bytes", self._value, len(payload))
        _put_file(self._value, payload,
                  mode=int((FS_NODES.get(self._value) or {}).get("mode") or 0o100644))

    def chmod(self, mode):
        rec("chmod", self._value, int(mode))
        node = FS_NODES.get(self._value)
        if node is None:
            raise FileNotFoundError(2, "No such file or directory", self._value)
        node["mode"] = (int(node.get("mode") or 0) & 0o170000) | (int(mode) & 0o7777)

    def mkdir(self, parents=False, exist_ok=False):
        rec("mkdir", self._value, bool(parents), bool(exist_ok))
        if parents:
            pieces = [piece for piece in self._value.split("/") if piece]
            current = "/" if self._value.startswith("/") else ""
            for piece in pieces:
                current = (current.rstrip("/") + "/" + piece) if current else piece
                _put_dir(_clean(current))
        _put_dir(self._value)


def _put_dir(path: str) -> None:
    if path in FS_NODES:
        return
    FS_NODES[path] = {"kind": "dir", "mode": 0o40755, "size": 0, "mtime": 0.0}
    FS_ORDER.append(path)


def _put_file(path: str, data: bytes, mode: int = 0o100644, mtime: float = 0.0,
              size: int | None = None) -> None:
    FS_NODES[path] = {"kind": "file", "data": bytes(data), "text": "",
                      "mode": int(mode), "size": (len(data) if size is None else int(size)),
                      "mtime": float(mtime)}
    if path not in FS_ORDER:
        FS_ORDER.append(path)


class _FakeFile:

    def __init__(self, path, mode):
        self._path = str(path)
        self._mode = str(mode)
        self._pos = 0
        rec("open", self._path, self._mode)
        if "w" in self._mode or "a" in self._mode:
            self._data = bytearray()
            node = FS_NODES.get(self._path)
            self._mode_bits = int((node or {}).get("mode") or 0o100644)
            if "w" in self._mode:
                _put_file(self._path, b"", self._mode_bits)
        else:
            node = FS_NODES.get(self._path)
            if node is None or node.get("kind") != "file":
                raise FileNotFoundError(2, "No such file or directory", self._path)
            data = node.get("data")
            if data is None:
                data = str(node.get("text") or "").encode("utf-8")
            self._data = bytearray(data)
            self._mode_bits = int(node.get("mode") or 0o100644)

    def read(self, size=-1):
        if size is None or size < 0:
            chunk = bytes(self._data[self._pos:])
        else:
            chunk = bytes(self._data[self._pos:self._pos + int(size)])
        self._pos += len(chunk)
        rec("read", self._path, len(chunk))
        return chunk

    def write(self, data):
        payload = data.encode("utf-8") if isinstance(data, str) else bytes(data)
        rec("write", self._path, len(payload))
        self._data.extend(payload)
        _put_file(self._path, bytes(self._data), self._mode_bits)
        return len(payload)

    def close(self):
        return None

    def __enter__(self):
        return self

    def __exit__(self, *exc):
        return False


# ── 其它假件 ─────────────────────────────────────────────────────────────────
class FakeShutil:
    """`shutil` 的四个被用到的名字（`which` / `copy2` / `rmtree` / `copyfileobj`）。"""

    def which(self, name):
        rec("which", str(name))
        return WHICH.get(str(name))

    def copy2(self, src, dst):
        src_s, dst_s = str(src), str(dst)
        rec("copy2", src_s, dst_s)
        node = FS_NODES.get(src_s)
        if node is None or node.get("kind") != "file":
            raise FileNotFoundError(2, "No such file or directory", src_s)
        _put_file(dst_s, node.get("data") or b"", int(node.get("mode") or 0o100644),
                  float(node.get("mtime") or 0.0),
                  size=int(node.get("size") if node.get("size") is not None else 0))

    def rmtree(self, path, ignore_errors=False):
        rec("rmtree", str(path))
        target = str(path).rstrip("/")
        prefix = target + "/"
        for key in [item for item in list(FS_NODES) if item == target or item.startswith(prefix)]:
            FS_NODES.pop(key, None)
        FS_ORDER[:] = [item for item in FS_ORDER
                       if not (item == target or item.startswith(prefix))]

    def copyfileobj(self, fsrc, fdst, length=0):
        src = str(getattr(fsrc, "_path", ""))
        dst = str(getattr(fdst, "_path", ""))
        data = bytes(fsrc._data[fsrc._pos:])
        fsrc._pos += len(data)
        fdst._data.extend(data)
        _put_file(dst, bytes(fdst._data), int(getattr(fdst, "_mode_bits", 0o100644)))
        rec("copyfileobj", src, dst, len(data))


class FakeSubprocess:

    def run(self, args, **kwargs):
        argv = [str(item) for item in args]
        env = kwargs.get("env")
        if isinstance(env, dict):
            env = {str(key): str(value) for key, value in env.items()}
        rec("run", argv, kwargs.get("timeout"), kwargs.get("cwd"), env)
        key = " ".join(argv)
        if key in RUN_FAIL:
            raise OSError(2, "No such file or directory", argv[0])
        spec = RUNS.get(key) or {}
        for item in (spec.get("creates") or []):
            _put_file(str(item[0]), bytes.fromhex(str(item[2])) if len(item) > 2 else b"",
                      int(item[3]) if len(item) > 3 else 0o100644, size=int(item[1]))
        return types.SimpleNamespace(returncode=int(spec.get("rc") or 0),
                                     stdout=str(spec.get("stdout") or ""),
                                     stderr=str(spec.get("stderr") or ""))


class FakeTempfile:
    def mkdtemp(self, prefix="tmp", suffix="", dir=None):
        rec("mkdtemp", str(prefix))
        return TEMPDIR


class FakePlatform:
    def machine(self):
        rec("machine", MACHINE)
        return MACHINE

    def system(self):
        rec("system", SYSTEM)
        return SYSTEM


def fake_environ_get(name, default=None):
    rec("environ", str(name))
    if str(name) in ENVIRON:
        return ENVIRON[str(name)]
    return default


def _fake_os():
    return types.SimpleNamespace(environ=types.SimpleNamespace(get=fake_environ_get),
                                 pathsep=PATHSEP, sep=OS_SEP)


class _ZipInfo:
    def __init__(self, filename, date_time=(1980, 1, 1, 0, 0, 0)):
        self.filename = str(filename)
        self.date_time = tuple(date_time)
        self.external_attr = 0
        self.compress_type = 0


class _FakeZipFile:

    def __init__(self, path, mode="r", compression=0, *args, **kwargs):
        rec("zip", str(path), str(mode), int(compression))
        self._path = str(path)
        self._entries = []
        ZIP_WRITTEN[self._path] = self._entries

    def __enter__(self):
        return self

    def __exit__(self, *exc):
        return False

    def writestr(self, info, data):
        payload = data.encode("utf-8") if isinstance(data, str) else bytes(data)
        rec("zip_writestr", str(info.filename), list(info.date_time),
            int(info.external_attr), int(info.compress_type), len(payload))
        self._entries.append({"name": str(info.filename), "size": len(payload),
                              "external_attr": int(info.external_attr),
                              "compress_type": int(info.compress_type)})


class _FakeZipModule:
    ZIP_DEFLATED = 8
    ZIP_STORED = 0
    ZipInfo = _ZipInfo
    ZipFile = _FakeZipFile
    BadZipFile = OSError


class FakeTime:
    """假时钟（`packaging.time`）：`strftime` / `gmtime` / `localtime` 都从 `CLOCK` 推。"""

    def gmtime(self, seconds=None):
        rec("gmtime", CLOCK if seconds is None else float(seconds))
        return REAL_TIME.gmtime(CLOCK if seconds is None else float(seconds))

    def localtime(self, seconds=None):
        value = CLOCK if seconds is None else float(seconds)
        rec("localtime", value)
        return REAL_TIME.gmtime(value)

    def strftime(self, fmt, tm=None):
        out = REAL_TIME.strftime(str(fmt), tm)
        rec("strftime", str(fmt), out)
        return out


def fake_http_get(url, timeout=60.0):
    rec("http_get", str(url), float(timeout))
    if str(url) in FETCH_FAIL:
        raise OSError("connection reset")
    spec = FETCH.get(str(url))
    if spec is None:
        raise OSError("connection reset")
    return bytes.fromhex(str(spec))


def make_fetcher():

    def fetcher(url, timeout):
        rec("fetch", str(url), float(timeout))
        if str(url) in FETCH_FAIL:
            raise OSError("connection reset")
        spec = FETCH.get(str(url))
        if spec is None:
            raise OSError("connection reset")
        return bytes.fromhex(str(spec))

    return fetcher


# ── 注入 / 还原 ──────────────────────────────────────────────────────────────
INJECTED = ("M.Path", "M.shutil", "M.subprocess", "M.tempfile", "M.platform", "M.os",
            "M._http_get_bytes", "A.Path", "A._platform",
            "PK.Path", "PK.shutil", "PK.subprocess", "PK.zipfile", "PK.time", "PK.os", "PK.sys")


def _snapshot() -> dict:
    saved: dict = {}
    _put(saved, "M.Path", M.Path)
    _put(saved, "M.shutil", M.shutil)
    _put(saved, "M.subprocess", M.subprocess)
    _put(saved, "M.tempfile", M.tempfile)
    _put(saved, "M.platform", M.platform)
    _put(saved, "M.os", M.os)
    _put(saved, "M._http_get_bytes", M._http_get_bytes)
    _put(saved, "A.Path", A.Path)
    _put(saved, "A._platform", A._platform)
    _put(saved, "PK.Path", PK.Path)
    _put(saved, "PK.shutil", PK.shutil)
    _put(saved, "PK.subprocess", PK.subprocess)
    _put(saved, "PK.zipfile", PK.zipfile)
    _put(saved, "PK.time", PK.time)
    _put(saved, "PK.os", PK.os)
    _put(saved, "PK.sys", PK.sys)
    return saved


ORIGINALS = _snapshot()


def _load_fs(spec: dict) -> None:
    global FS_CWD, FS_HOME, FS_SYMLINKS
    FS_CWD = str(spec.get("cwd") or "/repo")
    FS_HOME = str(spec.get("home") or "/home/tester")
    FS_SYMLINKS = {str(item) for item in (spec.get("symlinks") or [])}
    for item in (spec.get("dirs") or []):
        _put_dir(_clean(str(item)))
    for path, meta in (spec.get("files") or {}).items():
        meta = dict(meta or {})
        if "data_hex" in meta:
            data = bytes.fromhex(str(meta["data_hex"]))
        elif "text" in meta:
            data = str(meta["text"]).encode("utf-8")
        else:
            data = b""
        mode = int(meta.get("mode") if meta.get("mode") is not None else 0o100644)
        key = _clean(str(path))
        FS_NODES[key] = {
            "kind": "file", "data": data, "text": str(meta.get("text") or ""),
            "mode": mode,
            "size": int(meta["size"]) if meta.get("size") is not None else len(data),
            "mtime": float(meta.get("mtime") or 0.0),
        }
        FS_ORDER.append(key)


@contextlib.contextmanager
def injected(case: dict):
    global WHICH, RUNS, RUN_FAIL, FETCH, FETCH_FAIL, TEMPDIR, ZIP_WRITTEN, CLOCK
    global MACHINE, SYSTEM, ENVIRON, PATHSEP, OS_SEP, FS_NODES, FS_ORDER
    global FS_SYMLINKS, FS_CWD, FS_HOME
    saved = _snapshot()
    FS_NODES = {}
    FS_ORDER = []
    _load_fs(case.get("fs") or {})
    WHICH = {str(k): (None if v is None else str(v))
             for k, v in (case.get("which") or {}).items()}
    RUNS = {str(k): dict(v or {}) for k, v in (case.get("runs") or {}).items()}
    RUN_FAIL = {str(item) for item in (case.get("run_fail") or [])}
    FETCH = {str(k): str(v) for k, v in (case.get("fetch") or {}).items()}
    FETCH_FAIL = {str(item) for item in (case.get("fetch_fail") or [])}
    TEMPDIR = str(case.get("tempdir") or "/tmp/deployfix-work")
    ZIP_WRITTEN = {}
    CLOCK = float(case.get("now") if case.get("now") is not None else 1600000000.0)
    MACHINE = str(case.get("machine") or "x86_64")
    SYSTEM = str(case.get("system") or "Linux")
    ENVIRON = {str(k): str(v) for k, v in (case.get("env") or {}).items()}
    PATHSEP = str(case.get("pathsep") or ":")
    OS_SEP = str(case.get("sep") or "/")

    fake_platform = FakePlatform()
    fake_shutil = FakeShutil()
    fake_os = _fake_os()
    M.Path = FakePath
    M.shutil = fake_shutil
    M.subprocess = FakeSubprocess()
    M.tempfile = FakeTempfile()
    M.platform = fake_platform
    M.os = fake_os
    M._http_get_bytes = fake_http_get
    A.Path = FakePath
    A._platform = fake_platform
    PK.Path = FakePath
    PK.shutil = fake_shutil
    PK.subprocess = FakeSubprocess()
    PK.zipfile = _FakeZipModule
    PK.time = FakeTime()
    PK.os = fake_os
    PK.sys = types.SimpleNamespace(executable=str(case.get("executable") or "/usr/bin/python3"))
    try:
        yield
    finally:
        M.Path = saved["M.Path"]
        M.shutil = saved["M.shutil"]
        M.subprocess = saved["M.subprocess"]
        M.tempfile = saved["M.tempfile"]
        M.platform = saved["M.platform"]
        M.os = saved["M.os"]
        M._http_get_bytes = saved["M._http_get_bytes"]
        A.Path = saved["A.Path"]
        A._platform = saved["A._platform"]
        PK.Path = saved["PK.Path"]
        PK.shutil = saved["PK.shutil"]
        PK.subprocess = saved["PK.subprocess"]
        PK.zipfile = saved["PK.zipfile"]
        PK.time = saved["PK.time"]
        PK.os = saved["PK.os"]
        PK.sys = saved["PK.sys"]
        FS_NODES = {}
        FS_ORDER = []
        FS_SYMLINKS = set()
        FS_CWD = "/repo"
        FS_HOME = "/home/tester"
        WHICH = {}
        RUNS = {}
        RUN_FAIL = set()
        FETCH = {}
        FETCH_FAIL = set()
        TEMPDIR = "/tmp/deployfix-work"
        ZIP_WRITTEN = {}
        CLOCK = 1600000000.0
        MACHINE = "x86_64"
        SYSTEM = "Linux"
        ENVIRON = {}
        PATHSEP = ":"
        OS_SEP = "/"
        CALLS.clear()


def _assert_restored() -> None:
    now = _snapshot()
    if set(now) != set(ORIGINALS):
        raise AssertionError("_snapshot 的键集变了："
                             + "、".join(sorted(set(now) ^ set(ORIGINALS))))
    leaked = [name for name, value in ORIGINALS.items() if now[name] is not value]
    for name, value in (("FS_NODES", FS_NODES), ("FS_ORDER", FS_ORDER), ("WHICH", WHICH),
                        ("RUNS", RUNS), ("RUN_FAIL", RUN_FAIL), ("FETCH", FETCH),
                        ("FETCH_FAIL", FETCH_FAIL), ("ZIP_WRITTEN", ZIP_WRITTEN),
                        ("ENVIRON", ENVIRON), ("FS_SYMLINKS", FS_SYMLINKS), ("CALLS", CALLS)):
        if value:
            leaked.append(name)
    if TEMPDIR != "/tmp/deployfix-work":
        leaked.append("TEMPDIR")
    if CLOCK != 1600000000.0:
        leaked.append("CLOCK")
    if MACHINE != "x86_64" or SYSTEM != "Linux":
        leaked.append("PLATFORM")
    if PATHSEP != ":" or OS_SEP != "/":
        leaked.append("OS_CONST")
    if FS_CWD != "/repo" or FS_HOME != "/home/tester":
        leaked.append("FS_CWD/HOME")
    if leaked:
        raise AssertionError("regen 没有还原这些模块级名字：" + "、".join(leaked))


DISPATCH: dict = {}


def _register(name):
    def wrapper(fn):
        DISPATCH[name] = fn
        return fn
    return wrapper


def _tree_rows(tree: dict) -> list:
    return [{"target": target,
             "source": ("" if source is None else str(source)),
             "text": text}
            for target, (source, text) in tree.items()]


@_register("deb_arch")
def _c_deb_arch(case):
    return {"arch": M.deb_arch(case.get("machine_arg"))}


@_register("deb_version")
def _c_deb_version(case):
    """包版本号的兜底清理。"""
    return {"version": M.deb_version(case.get("version"))}


@_register("control_text")
def _c_control_text(case):
    return {"text": M.control_text(version=case.get("version") or "",
                                   arch=case.get("arch") or "amd64",
                                   installed_kb=int(case.get("installed_kb") or 0),
                                   maintainer=case.get("maintainer") or "",
                                   description=case.get("description") or "")}


@_register("launcher_text")
def _c_launcher_text(case):
    """`/usr/bin/deployfix` 薄包装（参数原样转发、退出码透传）。"""
    return {"text": M.launcher_text()}


@_register("desktop_text")
def _c_desktop_text(case):
    """桌面入口（有版本写 `X-DeployFix-Version`，否则写 `X-DeployFix-Package=deb`）。"""
    return {"text": M.desktop_text(version=case.get("version") or "")}


@_register("readme_text")
def _c_readme_text(case):
    return {"text": M.readme_text(version=case.get("version") or "0.0.0")}


@_register("staging_tree")
def _c_staging_tree(case):
    return {"entries": _tree_rows(M.staging_tree(
        case["artifact"], version=case.get("version") or "",
        arch=case.get("arch") or "amd64",
        installed_kb=case.get("installed_kb"),
        maintainer=case.get("maintainer") or ""))}


@_register("populate")
def _c_populate(case):
    tree = {}
    for row in case.get("tree") or []:
        source = row.get("source") or None
        tree[str(row["target"])] = (FakePath(source) if source else None, str(row.get("text") or ""))
    return {"files": M._populate(FakePath(case["staging"]), tree)}


@_register("artifact_version")
def _c_artifact_version(case):
    return {"version": M.artifact_version(case["artifact"], timeout=int(case.get("timeout") or 120))}


@_register("sane_permissions")
def _c_sane_permissions(case):
    """`DEBIAN` 目录权限必须 0755..0775（挂载盘上 chmod 无效 = 打包当场报错）。"""
    M._assert_sane_permissions(FakePath(case["control_dir"]))
    return {"ok": True}


@_register("build_deb")
def _c_build_deb(case):
    result = M.build_deb(case["artifact"], out_dir=case.get("out_dir") or "",
                         version=case.get("version") or "",
                         maintainer=case.get("maintainer") or "",
                         work_dir=case.get("work_dir"))
    return {**result.to_dict(), "steps": list(result.steps)}


@_register("inspect_deb")
def _c_inspect_deb(case):
    return M.inspect_deb(case["deb"])


@_register("appimage_arch")
def _c_appimage_arch(case):
    return {"arch": M.appimage_arch(case.get("machine_arg"))}


@_register("runtime_url")
def _c_runtime_url(case):
    """runtime 的下载地址（代码里钉死的那一条）。"""
    return {"url": M.runtime_url(case.get("arch") or "x86_64")}


@_register("runtime_cache_dir")
def _c_runtime_cache_dir(case):
    """runtime 缓存目录：`$XDG_CACHE_HOME/deployfix/appimage` > `~/.cache/deployfix/appimage`。"""
    return {"dir": str(M.runtime_cache_dir())}


@_register("fetch_runtime")
def _c_fetch_runtime(case):
    fetcher = None if case.get("use_default_http") else make_fetcher()
    return {"path": str(M.fetch_runtime(
        arch=case.get("arch") or "",
        cache_dir=case.get("cache_dir"),
        expected_sha256=case.get("expected_sha256") or "",
        fetcher=fetcher,
        timeout=float(case.get("timeout") or 180.0),
        attempts=int(case.get("attempts") or 2)))}


@_register("apprun_text")
def _c_apprun_text(case):
    return {"text": M.apprun_text()}


@_register("appimage_desktop_text")
def _c_appimage_desktop_text(case):
    """AppDir 里的桌面入口（`Exec=AppRun` + `Icon=deployfix`）。"""
    return {"text": M.appimage_desktop_text(version=case.get("version") or "")}


@_register("appdir_tree")
def _c_appdir_tree(case):
    """AppDir 布局：`AppRun` + `.desktop` + 图标（可选）+ `opt/deployfix/` 整份产物。"""
    return {"entries": _tree_rows(M.appdir_tree(
        case["artifact"], version=case.get("version") or "",
        icon=case.get("icon") or None))}


@_register("normalize_modes")
def _c_normalize_modes(case):
    return {"changed": M._normalize_modes(FakePath(case["appdir"]))}


@_register("build_appimage")
def _c_build_appimage(case):
    result = M.build_appimage(case["artifact"], out_dir=case.get("out_dir") or "",
                              version=case.get("version") or "",
                              icon=case.get("icon") or None,
                              runtime=case.get("runtime") or None,
                              work_dir=case.get("work_dir"),
                              allow_unpinned_runtime=bool(case.get("allow_unpinned")),
                              runner=None)
    return {**result.to_dict(), "steps": list(result.steps)}


@_register("appimage_offset")
def _c_appimage_offset(case):
    return {"offset": M.appimage_offset(case["image"])}


@_register("inspect_appimage")
def _c_inspect_appimage(case):
    """看 AppImage：大小 / ELF / sha256 / 偏移 / `unsquashfs -o <offset> -ll` 清单与权限。"""
    return M.inspect_appimage(case["image"])


@_register("pack_runtime_closure")
def _c_pack_runtime_closure(case):
    return {"names": PK.runtime_closure(PK.Path(case["lock"]), case.get("root") or "deployfix")}


@_register("pack_package_versions")
def _c_pack_package_versions(case):
    """闭包里每个包的版本（uv.lock 是单一事实来源）。"""
    return {"versions": PK.package_versions(PK.Path(case["lock"]),
                                            [str(item) for item in case.get("names") or []])}


@_register("pack_collect_files")
def _c_pack_collect_files(case):
    """按 `.dist-info/RECORD` 精确取文件 + 无 RECORD 时的按名兜底 + "没找到的包"清单。"""
    files, missing = PK.collect_files(PK.Path(case["site_packages"]),
                                      [str(item) for item in case.get("names") or []])
    return {"files": {str(key): str(value) for key, value in files.items()},
            "missing": list(missing)}


@_register("pack_tree_stats")
def _c_pack_tree_stats(case):
    count, size, digest = PK._tree_stats(PK.Path(case["root"]))
    return {"count": count, "size": size, "sha256": digest}


@_register("pack_manifest_dict")
def _c_pack_manifest_dict(case):
    manifest = PK.BundleManifest(
        version=str(case.get("version") or ""),
        created_at=str(case.get("created_at") or ""),
        python_requires=str(case.get("python_requires") or ""),
        packages={str(k): str(v) for k, v in (case.get("packages") or {}).items()},
        file_count=int(case.get("file_count") or 0),
        size_bytes=int(case.get("size_bytes") or 0),
        tree_sha256=str(case.get("tree_sha256") or ""),
        entrypoints={str(k): str(v) for k, v in (case.get("entrypoints") or {}).items()},
        verified=bool(case.get("verified")),
    )
    payload = manifest.to_dict()
    return {"dict": payload, "order": list(payload.keys()),
            "packages_order": list(payload["packages"].keys())}


@_register("pack_verify_bundle")
def _c_pack_verify_bundle(case):
    ok, output = PK.verify_bundle(case["out"], python_exe=case.get("python_exe") or None,
                                  timeout=int(case.get("timeout") or 120))
    return {"ok": ok, "output": output}


@_register("pack_zip_bundle")
def _c_pack_zip_bundle(case):
    target = PK.zip_bundle(case["out"], case.get("zip_path") or None)
    return {"target": str(target), "entries": list(ZIP_WRITTEN.get(str(target)) or [])}


@_register("constants")
def _c_constants(case):
    return {
        "PACKAGE_NAME": M.PACKAGE_NAME,
        "PAYLOAD_DIR": M.PAYLOAD_DIR,
        "BIN_DIR": M.BIN_DIR,
        "DESKTOP_DIR": M.DESKTOP_DIR,
        "DOC_DIR": M.DOC_DIR,
        "LAUNCHER_NAME": M.LAUNCHER_NAME,
        "EXE_NAME": M.EXE_NAME,
        "APPDIR_PAYLOAD": M.APPDIR_PAYLOAD,
        "APPIMAGE_RUNTIME_BASE": M.APPIMAGE_RUNTIME_BASE,
        "APPIMAGE_RUNTIME_SHA256": dict(M.APPIMAGE_RUNTIME_SHA256),
        "APPIMAGE_MAGIC": bytes(M.APPIMAGE_MAGIC).decode("utf-8", "replace"),
        "SUGGESTS": M.SUGGESTS,
        "DEB_ARCH_ALIASES": {"x86_64": "amd64", "amd64": "amd64",
                             "aarch64": "arm64", "arm64": "arm64"},
        "APPIMAGE_ARCH_ALIASES": {"amd64": "x86_64", "x64": "x86_64", "arm64": "aarch64"},
        "BUNDLE_SCHEMA": PK.BUNDLE_SCHEMA,
        "MANIFEST_NAME": PK.MANIFEST_NAME,
        "ROOT_PACKAGE": PK.ROOT_PACKAGE,
        "LAUNCHER_SH": PK._LAUNCHER_SH,
        "LAUNCHER_CMD": PK._LAUNCHER_CMD,
        "ENGINE_ENTRYPOINTS": {"posix": "engine", "windows": "engine.cmd"},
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
        "note": "由 regen.py 跑参考实现（`linux_package.py` 877 行 + `packaging.py` 的构建面："
                "`runtime_closure` / `package_versions` / `collect_files` / `_tree_stats` / "
                "`BundleManifest` / `verify_bundle` / `zip_bundle`）生成；"
                "注入面：假 `Path`（读**写**两面 + 枚举顺序显式排序）/ 假 `shutil` / 假 `subprocess.run`"
                "（argv + timeout + cwd + env 逐字进 calls）/ 假 `tempfile.mkdtemp` / 假 `platform` / "
                "假 `os`（environ.get + pathsep + sep）/ 假 `_http_get_bytes` / 假 `zipfile`"
                "（只记条目名与元数据，**不真打包**）/ 假时钟。"
                "**一次真子进程、一次真连接、一次真写盘、一次真打包都没有**。"
                "异常分支只冻类名（掩码成 `<EXC>`）。敏感值已掩码，**不要手改**",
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
