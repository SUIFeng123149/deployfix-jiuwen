from __future__ import annotations

import argparse
import contextlib
import json
import pathlib
import shutil
import subprocess
import sys
import types

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]
sys.path.insert(0, str(ROOT.parent / "python-reference"))
from _ref import ensure_on_path  # noqa: E402  （找不到会响亮回错，绝不静默）

ensure_on_path()

from deployfix import winhost as WH  # noqa: E402
from deployfix.env import fingerprint as FP  # noqa: E402
from deployfix.services import compose as CP  # noqa: E402

CALLS: list = []
WHICH: dict = {}
RUN: dict = {}
RUN_RAISE: dict = {}
RUN_DEFAULT: dict = {}
PLATFORM: dict = {}
ENVIRON: dict = {}
CPU_COUNT = None
MEMINFO = None
OSRELEASE = None
MARKERS: dict = {}
COMPOSE_BASE: list = []
WIN_NATIVE = False
WIN_PORTS: list = []
WIN_MEM: list = []
REAL_OPEN = open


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


# ── 假件 ─────────────────────────────────────────────────────────────────────
def fake_which(name):
    CALLS.append({"which": str(name)})
    return WHICH.get(str(name))


class _FakeCompleted:
    def __init__(self, *, rc: int, out: bytes, err: bytes) -> None:
        self.returncode = rc
        self.stdout = out
        self.stderr = err


def _payload(spec: dict, key: str) -> bytes:
    hexed = spec.get(key + "_hex")
    if hexed is not None:
        return bytes.fromhex(str(hexed))
    return str(spec.get(key) or "").encode("utf-8")


def fake_run(argv, **kwargs):
    key = " ".join(str(item) for item in argv)
    CALLS.append({"run": [str(item) for item in argv],
                  "timeout": int(kwargs.get("timeout") or 0)})
    kind = RUN_RAISE.get(key)
    if kind == "timeout":
        raise subprocess.TimeoutExpired(cmd=list(argv), timeout=kwargs.get("timeout"))
    if kind == "oserror":
        raise OSError("runner 起不来（金标里冻结的异常分支）")
    spec = RUN.get(key) or RUN_DEFAULT or {"rc": 1}
    return _FakeCompleted(rc=int(spec.get("rc") or 0),
                          out=_payload(spec, "stdout"), err=_payload(spec, "stderr"))


def fake_platform_system():
    CALLS.append({"platform": "system"})
    return PLATFORM.get("system", "")


def fake_platform_machine():
    CALLS.append({"platform": "machine"})
    return PLATFORM.get("machine", "")


def fake_platform_platform():
    CALLS.append({"platform": "platform"})
    return PLATFORM.get("platform", "")


def fake_platform_release():
    CALLS.append({"platform": "release"})
    return PLATFORM.get("release", "")


FAKE_OS = types.SimpleNamespace()


def fake_read_text(self, encoding=None, errors=None):
    CALLS.append({"read": str(self)})
    if OSRELEASE is None:
        raise FileNotFoundError(2, "No such file or directory", str(self))
    return OSRELEASE


def fake_exists(self):
    CALLS.append({"exists": str(self)})
    return bool(MARKERS.get(str(self)))


def fake_open(path, *args, **kwargs):
    CALLS.append({"open": str(path)})
    if MEMINFO is None:
        raise FileNotFoundError(2, "No such file or directory", str(path))
    return _LineReader(str(MEMINFO))


class _LineReader:
    """`open(...)` 的最小上下文管理器（`_free_mem_mb` 只做 `for line in fh`）。"""

    def __init__(self, text: str) -> None:
        self._lines = text.splitlines(keepends=True)
        self._index = 0

    def __enter__(self):
        return self

    def __exit__(self, *exc):
        return False

    def __iter__(self):
        return self

    def __next__(self):
        if self._index >= len(self._lines):
            raise StopIteration
        line = self._lines[self._index]
        self._index += 1
        return line


def fake_environ_get(name, default=None):
    CALLS.append({"environ": str(name)})
    return ENVIRON.get(str(name), default)


def fake_cpu_count():
    CALLS.append({"cpu_count": True})
    return CPU_COUNT


def fake_resolve_compose(**kwargs):
    CALLS.append({"resolve_compose": True})
    return list(COMPOSE_BASE)


def fake_native_windows():
    CALLS.append({"winhost": "native_windows"})
    return WIN_NATIVE


def fake_listen_ports():
    CALLS.append({"winhost": "listen_ports"})
    return list(WIN_PORTS)


def fake_memory_mb():
    CALLS.append({"winhost": "memory_mb"})
    return (WIN_MEM[0], WIN_MEM[1])


# ── 注入 / 还原 ───────────────────────────────────────────────────────────────
def _snapshot() -> dict:
    return {
        "which": shutil.which,
        "run": subprocess.run,
        "p_system": FP.platform.system,
        "p_machine": FP.platform.machine,
        "p_platform": FP.platform.platform,
        "p_release": FP.platform.release,
        "read_text": pathlib.Path.read_text,
        "exists": pathlib.Path.exists,
        "os": FP.os,
        "open": getattr(FP, "open", None),
        "resolve_compose": CP.resolve_compose,
        "win_native": WH.native_windows,
        "win_ports": WH.listen_ports,
        "win_mem": WH.memory_mb,
    }


ORIGINALS = _snapshot()


@contextlib.contextmanager
def injected(case: dict):
    global WHICH, RUN, RUN_RAISE, RUN_DEFAULT, PLATFORM, ENVIRON, CPU_COUNT
    global MEMINFO, OSRELEASE, MARKERS, COMPOSE_BASE, WIN_NATIVE, WIN_PORTS, WIN_MEM
    saved = _snapshot()
    WHICH = {str(k): str(v) for k, v in (case.get("which") or {}).items()}
    RUN = {str(k): dict(v) for k, v in (case.get("run") or {}).items()}
    RUN_RAISE = {str(k): str(v) for k, v in (case.get("run_raise") or {}).items()}
    RUN_DEFAULT = dict(case.get("run_default") or {})
    PLATFORM = {str(k): str(v) for k, v in (case.get("platform") or {}).items()}
    ENVIRON = {str(k): str(v) for k, v in (case.get("environ") or {}).items()}
    CPU_COUNT = case.get("cpu_count")
    MEMINFO = case.get("meminfo")
    OSRELEASE = case.get("osrelease")
    MARKERS = {str(k): bool(v) for k, v in (case.get("markers") or {}).items()}
    COMPOSE_BASE = [str(item) for item in (case.get("compose_base") or [])]
    WIN_NATIVE = bool(case.get("win_native"))
    WIN_PORTS = [int(item) for item in (case.get("win_ports") or [])]
    WIN_MEM = [case.get("win_total"), case.get("win_free")]

    shutil.which = fake_which
    subprocess.run = fake_run
    FP.platform.system = fake_platform_system
    FP.platform.machine = fake_platform_machine
    FP.platform.platform = fake_platform_platform
    FP.platform.release = fake_platform_release
    pathlib.Path.read_text = fake_read_text
    pathlib.Path.exists = fake_exists
    fake_os = types.SimpleNamespace(environ=types.SimpleNamespace(get=fake_environ_get),
                                    cpu_count=fake_cpu_count)
    FP.os = fake_os
    FAKE_OS.environ = fake_os.environ
    FP.open = fake_open
    CP.resolve_compose = fake_resolve_compose
    WH.native_windows = fake_native_windows
    WH.listen_ports = fake_listen_ports
    WH.memory_mb = fake_memory_mb
    try:
        yield
    finally:
        shutil.which = saved["which"]
        subprocess.run = saved["run"]
        FP.platform.system = saved["p_system"]
        FP.platform.machine = saved["p_machine"]
        FP.platform.platform = saved["p_platform"]
        FP.platform.release = saved["p_release"]
        pathlib.Path.read_text = saved["read_text"]
        pathlib.Path.exists = saved["exists"]
        FP.os = saved["os"]
        if saved["open"] is None:
            with contextlib.suppress(AttributeError):
                del FP.open
        else:
            FP.open = saved["open"]
        CP.resolve_compose = saved["resolve_compose"]
        WH.native_windows = saved["win_native"]
        WH.listen_ports = saved["win_ports"]
        WH.memory_mb = saved["win_mem"]
        WHICH = {}
        RUN = {}
        RUN_RAISE = {}
        RUN_DEFAULT = {}
        PLATFORM = {}
        ENVIRON = {}
        CPU_COUNT = None
        MEMINFO = None
        OSRELEASE = None
        MARKERS = {}
        COMPOSE_BASE = []
        WIN_NATIVE = False
        WIN_PORTS = []
        WIN_MEM = []
        CALLS.clear()


def _assert_restored() -> None:
    now = _snapshot()
    leaked = [name for name, value in ORIGINALS.items() if now[name] is not value]
    for name, value, default in (("WHICH", WHICH, {}), ("RUN", RUN, {}),
                                 ("RUN_RAISE", RUN_RAISE, {}), ("RUN_DEFAULT", RUN_DEFAULT, {}),
                                 ("PLATFORM", PLATFORM, {}), ("ENVIRON", ENVIRON, {}),
                                 ("MARKERS", MARKERS, {}), ("COMPOSE_BASE", COMPOSE_BASE, []),
                                 ("WIN_PORTS", WIN_PORTS, [])):
        if value != default:
            leaked.append(name)
    for name, value in (("CPU_COUNT", CPU_COUNT), ("MEMINFO", MEMINFO), ("OSRELEASE", OSRELEASE)):
        if value is not None:
            leaked.append(name)
    if WIN_NATIVE or WIN_MEM != []:
        leaked.append("WIN_*")
    if leaked:
        raise AssertionError("regen 没有还原这些模块级名字：" + "、".join(leaked))


# ── 掩码 ─────────────────────────────────────────────────────────────────────
def _mask(text: str, home: str, extra: dict | None = None) -> str:
    out = str(text)
    pairs = [(home, "<HOME>"), (str(pathlib.Path.home()), "<HOME>")]
    username = str(__import__("getpass").getuser())
    pairs += [(username, "<USER>")]
    for host in (str(__import__("socket").gethostname()),
                 str(__import__("platform").node())):
        if host:
            pairs.append((host, "<HOST>"))
    for temp in (str(__import__("tempfile").gettempdir()), "/tmp", "/var/tmp"):
        if temp:
            pairs.append((temp, "<TMP>"))
    for key, value in (extra or {}).items():
        pairs.append((str(key), str(value)))
    pairs.sort(key=lambda item: -len(item[0]))
    for needle, replacement in pairs:
        if needle:
            out = out.replace(needle, replacement)
    return out


def _mask_obj(value, home: str, extra: dict | None = None):
    if isinstance(value, dict):
        return {str(_mask(k, home, extra)): _mask_obj(v, home, extra) for k, v in value.items()}
    if isinstance(value, list):
        return [_mask_obj(item, home, extra) for item in value]
    if isinstance(value, str):
        return _mask(value, home, extra)
    return value


def _argv(case: dict) -> list:
    return [str(item) for item in (case.get("argv") or [])]


def _timeout(case: dict) -> int:
    return int(case.get("timeout") if case.get("timeout") is not None else 5)


def dispatch(case: dict) -> object:
    fn = case["fn"]
    if fn == "parse_ss_output":
        return FP._parse_ss_output(str(case.get("text") or ""))
    if fn == "parse_windows_netstat":
        return FP._parse_windows_netstat(str(case.get("text") or ""))
    if fn == "capture":
        return FP._capture(_argv(case), _timeout(case))
    if fn == "capture_first_line":
        return FP._capture_first_line(_argv(case), _timeout(case))
    if fn == "ports_from_ss":
        return FP._ports_from_ss()
    if fn == "windows_listener_ports":
        return FP._windows_listener_ports()
    if fn == "free_mem_mb":
        return FP._free_mem_mb()
    if fn == "disk_free_gb":
        return FP._disk_free_gb()
    if fn == "env_kind":
        return FP._env_kind()
    if fn == "proxy_env":
        return FP._proxy_env()
    if fn == "docker_version":
        return FP._docker_version()
    if fn == "compose_version":
        return FP._compose_version()
    if fn == "kubectl_version":
        return FP._kubectl_version()
    if fn == "helm_version":
        return FP._helm_version()
    if fn == "runtime_exec":
        return jsonable(FP._runtime_exec())
    if fn == "constants":
        return {"runtime_cmds": jsonable(FP.RUNTIME_CMDS), "tool_cmds": jsonable(FP.TOOL_CMDS),
                "docker_re": FP.DOCKER_VERSION_RE.pattern,
                "compose_re": FP.COMPOSE_VERSION_RE.pattern}
    if fn == "collect_env":
        return FP.collect_env().model_dump()
    raise AssertionError(f"未知 fn：{fn}")


def _live_sensitive() -> list:
    import getpass
    import socket
    import tempfile

    out = [str(pathlib.Path.home()), str(tempfile.gettempdir()), "/tmp", "/var/tmp"]
    with contextlib.suppress(Exception):
        out.append(str(getpass.getuser()))
    with contextlib.suppress(Exception):
        out.append(str(socket.gethostname()))
    import platform as _pl

    with contextlib.suppress(Exception):
        out.append(str(_pl.node()))
    return [item for item in out if item and len(item) >= 3]


def live_expand(value, home: str):
    if isinstance(value, str):
        return value.replace("<LIVE_HOME>", home)
    if isinstance(value, dict):
        return {live_expand(key, home): live_expand(item, home) for key, item in value.items()}
    if isinstance(value, list):
        return [live_expand(item, home) for item in value]
    return value


def run_case(case: dict, home: str) -> dict:
    case = live_expand(case, home or "/home/tester")
    CALLS.clear()
    with injected(case):
        result = dispatch(case)
        calls = jsonable([dict(item) for item in CALLS])
    CALLS.clear()
    return {"result": _mask_obj(jsonable(result), home),
            "calls": _mask_obj(calls, home)}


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
        "note": "由 regen.py 跑参考实现（`env/fingerprint.py`）生成；假 which / 假 subprocess.run"
                "（argv 与整数秒超时逐字进 calls）/ 假 platform.* / 假 os.environ+cpu_count / "
                "假 /proc 读 / 假 winhost.* / 假 resolve_compose。**不起真子进程、不出网、"
                "不读这台机器的盘**。生产闸门（DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS）不进本域契约。"
                "敏感值（home/主机名/用户名/临时目录）已掩码，**不要手改**",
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
