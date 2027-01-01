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
ROOT = HERE.parents[2]
sys.path.insert(0, str(ROOT.parent / "python-reference"))
from _ref import ensure_on_path  # noqa: E402  （找不到会响亮回错，绝不静默）

ensure_on_path()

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
    CALLS.append({"run": jsonable(list(argv)), "timeout": jsonable(timeout),
                  "env": jsonable(env) if env is not None else None})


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
        return real_tempfile.gettempdir()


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
    return {
        "PACKAGE_IDENTIFIER": WI.PACKAGE_IDENTIFIER,
        "PUBLISHER": WI.PUBLISHER,
        "LICENSE": WI.LICENSE,
        "SHORT_DESCRIPTION": WI.SHORT_DESCRIPTION,
        "MANIFEST_VERSION": WI.MANIFEST_VERSION,
        "ARP_KEY": WS.ARP_KEY,
        "ARP_DISPLAY_NAME": WI.ARP_DISPLAY_NAME,
        "ARP_PUBLISHER": "DeployFix",
        "ARP_HIVE": "HKEY_CURRENT_USER",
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
