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
ROOT = HERE.parents[2]
sys.path.insert(0, str(ROOT.parent / "python-reference"))
from _ref import ensure_on_path  # noqa: E402  （找不到会响亮回错，绝不静默）

ensure_on_path()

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
    pass


class _FakeSys:
    def __init__(self):
        self._MEIPASS = MACHINE["embed"]
        self.stdin = _FakeStdin()
        self.stdout = _FakeStdout() if MACHINE["stdout_present"] else None

    def __getattr__(self, item):
        return getattr(sys, item)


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
        except Exception:
            result = {"error": "<EXC>"}
        calls = jsonable([dict(item) for item in CALLS])
    CALLS.clear()
    return {"result": _mask_obj(jsonable(result), home), "calls": _mask_obj(calls, home)}


def selfcheck(cases: dict) -> None:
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
