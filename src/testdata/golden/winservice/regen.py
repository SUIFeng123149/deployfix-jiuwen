from __future__ import annotations

import argparse
import contextlib
import json
import pathlib
import sys
import types

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]
sys.path.insert(0, str(ROOT.parent / "python-reference"))
from _ref import ensure_on_path  # noqa: E402  （找不到会响亮回错，绝不静默）

ensure_on_path()

from deployfix import winservice as M  # noqa: E402

REAL_SYS = sys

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


# ── 假文件系统 ───────────────────────────────────────────────────────────────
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

    def __init__(self, environ, cwd):
        self.environ = dict(environ)
        self._cwd = cwd

    def getcwd(self):
        return self._cwd


class _FakeSys:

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
    argv = [str(item) for item in argv]
    rec("run_text", argv, timeout)
    key = " ".join(argv)
    if key in RUN_RAISE:
        raise OSError(RUN_RAISE[key])
    spec = RUNS.get(key) or {}
    return _FakeCompletedProcess(int(spec.get("rc") or 0), spec.get("out") or "")


def fake_runner(argv, timeout=120):
    argv = [str(item) for item in argv]
    rec("run", argv)
    key = " ".join(argv)
    if key in RUN_RAISE:
        raise OSError(RUN_RAISE[key])
    spec = RUNS.get(key) or {}
    return int(spec.get("rc") or 0), spec.get("out") or ""


def fake_write_file(path, content):
    text = str(path)
    rec("write_file", text, str(content))
    if text in WRITE_RAISE:
        raise OSError(WRITE_RAISE[text])


def fake_service_state(name):
    rec("service_state", str(name))
    return dict(SERVICE_STATE.get(str(name)) or {})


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

_ABSENT = object()


def _restore_module(name, value) -> None:
    if value is None:
        REAL_SYS.modules.pop(name, None)
        return
    REAL_SYS.modules[name] = value


def _snapshot() -> dict:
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


DISPATCH: dict = {}


def _register(name):
    def wrapper(fn):
        DISPATCH[name] = fn
        return fn
    return wrapper


def _platform(case):
    return case.get("platform")


def _elevated(case):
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
