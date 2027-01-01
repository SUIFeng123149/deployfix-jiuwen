from __future__ import annotations

import argparse
import contextlib
import json
import pathlib
import subprocess as _subprocess_mod
import sys
import types

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]
sys.path.insert(0, str(ROOT.parent / "python-reference"))
from _ref import ensure_on_path  # noqa: E402  （找不到会响亮回错，绝不静默）

ensure_on_path()

import yaml  # noqa: E402

from deployfix.deps import detect as D  # noqa: E402
from deployfix.deps import manager as M  # noqa: E402
from deployfix.verify import engine as VE  # noqa: E402

CALLS: list = []
FS_FILES: dict = {}
FS_DIRS: set = set()
FS_GLOB: dict = {}
FS_UNREADABLE: set = set()
FS_UNWRITABLE: set = set()
RUNS: dict = {}
RUN_RAISE: dict = {}
RESOLVE: list = []
PORTS: dict = {}
PORT_SEEN: dict = {}
CLOCK = {"now": 0.0}
PYHOME = str(pathlib.Path.home())


# ── 通用小工具 ──────────────────────────────────────────────────────────────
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


# ── 假文件系统 ──────────────────────────────────────────────────────────────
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

    @property
    def name(self):
        return self._value.rsplit("/", 1)[-1]

    @property
    def parent(self):
        head = self._value.rsplit("/", 1)[0]
        return FakePath(head)

    def is_file(self):
        CALLS.append({"is_file": self._value})
        return self._value in FS_FILES and self._value not in FS_UNREADABLE

    def is_dir(self):
        CALLS.append({"is_dir": self._value})
        return self._value in FS_DIRS

    def exists(self):
        CALLS.append({"exists": self._value})
        return self._value in FS_FILES or self._value in FS_DIRS

    def read_text(self, encoding="utf-8", errors=None):
        CALLS.append({"read_text": self._value})
        if self._value in FS_UNREADABLE or self._value not in FS_FILES:
            raise OSError(2, "No such file or directory")
        return FS_FILES[self._value]

    def write_text(self, text, encoding="utf-8", newline=None):
        CALLS.append({"write_text": [self._value, str(text)]})
        if self._value in FS_UNWRITABLE:
            raise OSError(13, "Permission denied")
        FS_FILES[self._value] = str(text)

    def mkdir(self, parents=False, exist_ok=False):
        CALLS.append({"mkdir": [self._value, bool(parents), bool(exist_ok)]})
        if self._value in FS_UNWRITABLE:
            raise OSError(13, "Permission denied")
        FS_DIRS.add(self._value)

    def rglob(self, pattern):
        CALLS.append({"rglob": [self._value, str(pattern)]})
        return [FakePath(item) for item in FS_GLOB.get((self._value, str(pattern)), [])]


# ── 假子进程 / 假 compose 解析 / 假端口探测 / 假时钟 ─────────────────────────
class _Completed:
    def __init__(self, rc, out, err):
        self.returncode = rc
        self.stdout = out
        self.stderr = err


def _key(argv) -> str:
    return " ".join(str(item) for item in argv)


def fake_subprocess_run(args, **kwargs):
    argv = [str(item) for item in args]
    CALLS.append({"run": argv, "timeout": kwargs.get("timeout"),
                  "cwd": kwargs.get("cwd"), "env": kwargs.get("env")})
    if RUN_RAISE.get(_key(argv)):
        raise OSError(13, "Permission denied")
    spec = RUNS.get(_key(argv)) or {"rc": 0, "stdout": "", "stderr": ""}
    return _Completed(int(spec.get("rc") or 0), str(spec.get("stdout") or ""),
                      str(spec.get("stderr") or ""))


def fake_resolve_compose(config=None, runner=None):
    CALLS.append({"resolve_compose": True})
    return list(RESOLVE or ["docker", "compose"])


def fake_port_reachable(port, host="127.0.0.1", timeout=3.0):
    CALLS.append({"port_reachable": [int(port), float(timeout)]})
    seq = PORTS.get(str(int(port))) or [False]
    index = PORT_SEEN.get(str(int(port)), 0)
    PORT_SEEN[str(int(port))] = index + 1
    if index >= len(seq):
        index = len(seq) - 1
    return bool(seq[index])


def fake_monotonic():
    CALLS.append({"monotonic": CLOCK["now"]})
    return CLOCK["now"]


def fake_sleep(seconds):
    CALLS.append({"sleep": float(seconds)})
    CLOCK["now"] += float(seconds)


# ── 注入 / 还原 ─────────────────────────────────────────────────────────────
def _snapshot() -> dict:
    saved: dict = {}
    _put(saved, "manager_subprocess", M.subprocess)
    _put(saved, "manager_time", M.time)
    _put(saved, "manager_resolve_compose", M.resolve_compose)
    _put(saved, "verify_engine_port_reachable", VE._port_reachable)
    return saved


ORIGINALS = _snapshot()


@contextlib.contextmanager
def injected(case: dict):
    global FS_FILES, FS_DIRS, FS_GLOB, FS_UNREADABLE, FS_UNWRITABLE
    global RUNS, RUN_RAISE, RESOLVE, PORTS, PORT_SEEN, CLOCK
    saved = _snapshot()
    fs = case.get("fs") or {}
    FS_FILES = {str(k): str(v) for k, v in (fs.get("files") or {}).items()}
    FS_DIRS = {str(item) for item in (fs.get("dirs") or [])}
    FS_GLOB = {(str(item[0]), str(item[1])): [str(x) for x in (item[2] or [])]
               for item in (fs.get("glob") or [])}
    FS_UNREADABLE = {str(item) for item in (fs.get("unreadable") or [])}
    FS_UNWRITABLE = {str(item) for item in (fs.get("unwritable") or [])}
    RUNS = {str(k): dict(v) for k, v in (case.get("runs") or {}).items()}
    RUN_RAISE = {str(k): True for k in (case.get("run_raise") or [])}
    RESOLVE = [str(item) for item in (case.get("resolve") or [])]
    PORTS = {str(k): [bool(x) for x in (v or [])] for k, v in (case.get("ports") or {}).items()}
    PORT_SEEN = {}
    CLOCK = {"now": float(case.get("now") or 0.0)}

    M.subprocess = types.SimpleNamespace(run=fake_subprocess_run,
                                         TimeoutExpired=_subprocess_mod.TimeoutExpired)
    M.time = types.SimpleNamespace(monotonic=fake_monotonic, sleep=fake_sleep)
    M.resolve_compose = fake_resolve_compose
    VE._port_reachable = fake_port_reachable
    try:
        yield
    finally:
        M.subprocess = saved["manager_subprocess"]
        M.time = saved["manager_time"]
        M.resolve_compose = saved["manager_resolve_compose"]
        VE._port_reachable = saved["verify_engine_port_reachable"]
        FS_FILES = {}
        FS_DIRS = set()
        FS_GLOB = {}
        FS_UNREADABLE = set()
        FS_UNWRITABLE = set()
        RUNS = {}
        RUN_RAISE = {}
        RESOLVE = []
        PORTS = {}
        PORT_SEEN = {}
        CLOCK = {"now": 0.0}
        CALLS.clear()


def _assert_restored() -> None:
    now = _snapshot()
    if set(now) != set(ORIGINALS):
        raise AssertionError("_snapshot 的键集变了："
                             + "、".join(sorted(set(now) ^ set(ORIGINALS))))
    leaked = [name for name, value in ORIGINALS.items() if now[name] is not value]
    for name, value in (("FS_FILES", FS_FILES), ("FS_DIRS", FS_DIRS), ("FS_GLOB", FS_GLOB),
                        ("FS_UNREADABLE", FS_UNREADABLE), ("FS_UNWRITABLE", FS_UNWRITABLE),
                        ("RUNS", RUNS), ("RUN_RAISE", RUN_RAISE), ("RESOLVE", RESOLVE),
                        ("PORTS", PORTS), ("PORT_SEEN", PORT_SEEN)):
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


def dep_of(row) -> D.Dependency:
    row = dict(row or {})
    return D.Dependency(kind=str(row.get("kind") or ""),
                        port=int(row.get("port") or 0),
                        database=str(row.get("database") or ""),
                        user=str(row.get("user") or ""),
                        password=str(row.get("password") or ""),
                        version=str(row.get("version") or ""),
                        source=str(row.get("source") or ""),
                        _host=str(row.get("host") or ""))


def dep_obj(dep: D.Dependency) -> dict:
    return {"kind": dep.kind, "port": int(dep.port), "database": dep.database,
            "user": dep.user, "password": dep.password, "version": dep.version,
            "source": dep.source, "host": dep._host,
            "host_is_local": bool(dep.host_is_local)}


def deps_obj(items) -> list:
    return [dep_obj(item) for item in items]


def root_of(case) -> FakePath:
    return FakePath(str(case["root"]))


@_register("parse_simple_kv")
def _c_parse_simple_kv(case):
    pairs = list(D._parse_simple_kv(str(case.get("raw") or "")).items())
    return {"kv": [[str(k), str(v)] for k, v in pairs]}


@_register("host_is_local")
def _c_host_is_local(case):
    return {"results": [[str(host), bool(dep_of({"host": host}).host_is_local)]
                        for host in (case.get("hosts") or [])]}


@_register("scan_spring_configs")
def _c_scan_spring_configs(case):
    return {"deps": deps_obj(D.scan_spring_configs(root_of(case)))}


@_register("scan_maven_pom")
def _c_scan_maven_pom(case):
    return {"deps": deps_obj(D.scan_maven_pom(root_of(case)))}


@_register("scan_requirements")
def _c_scan_requirements(case):
    return {"deps": deps_obj(D.scan_requirements(root_of(case)))}


@_register("scan_node_deps")
def _c_scan_node_deps(case):
    return {"deps": deps_obj(D.scan_node_deps(root_of(case)))}


@_register("detect_dependencies")
def _c_detect_dependencies(case):
    items = D.detect_dependencies(root_of(case), str(case.get("stack") or ""),
                                  str(case.get("deploy_method") or "local"))
    return {"deps": deps_obj(items)}


@_register("merge_prefer_exact")
def _c_merge_prefer_exact(case):
    exact = [dep_of(row) for row in (case.get("exact") or [])]
    hints = [dep_of(row) for row in (case.get("hints") or [])]
    return {"deps": deps_obj(D._merge_prefer_exact(exact, hints))}


@_register("dedupe")
def _c_dedupe(case):
    items = [dep_of(row) for row in (case.get("deps") or [])]
    return {"deps": deps_obj(D._dedupe(items))}


@_register("compose_path_for")
def _c_compose_path_for(case):
    return {"path": str(D.compose_path_for(root_of(case)))}


@_register("service_block")
def _c_service_block(case):
    host_base = case.get("host_base")
    block = M.service_block(str(case["kind"]), dep_of(case.get("dep")),
                            str(case.get("service_name") or case["kind"]),
                            None if host_base is None else int(host_base))
    return {"block": jsonable(block)}


@_register("generate_deps_compose")
def _c_generate_deps_compose(case):
    items = [dep_of(row) for row in (case.get("deps") or [])]
    out_path = FakePath(str(case["out"]))
    out = M.generate_deps_compose(items, out_path)
    text = FS_FILES.get(str(out_path))
    order = list(yaml.safe_load(text)["services"]) if text is not None else None
    return {"path": str(out), "text": text, "service_order": order}


@_register("wait_port")
def _c_wait_port(case):
    timeout = float(case["timeout_s"]) if "timeout_s" in case else 90.0
    ok = M._wait_port(int(case["port"]), timeout_s=timeout)
    return {"ok": bool(ok)}


@_register("ensure_deps")
def _c_ensure_deps(case):
    items = [dep_of(row) for row in (case.get("deps") or [])]
    ready = M.ensure_deps(items, root_of(case))
    return {"ready": [str(line) for line in ready]}


@_register("down_deps")
def _c_down_deps(case):
    return {"text": str(M.down_deps(root_of(case)))}


@_register("constants")
def _c_constants(case):
    return {"DEP_KINDS": [[str(k), [str(v[0]), int(v[1])]] for k, v in D.DEP_KINDS.items()],
            "JDBC_KIND": [[str(k), str(v)] for k, v in D.JDBC_KIND.items()],
            "_URL_PORTS": [[str(k), int(v)] for k, v in D._URL_PORTS.items()],
            "LOCAL_SUBDIRS": [str(item) for item in
                              __import__("deployfix.intake.deploy_detect",
                                         fromlist=["x"]).LOCAL_SUBDIRS],
            "DEP_KEYS": [str(item) for item in
                         __import__("deployfix.services.registry",
                                    fromlist=["x"]).DEP_KEYS]}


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
        "note": "由 regen.py 跑参考实现（`deps/detect.py` 322 行 + `deps/manager.py` 226 行）生成；"
                "假子进程（argv+超时+cwd+env 逐字进 calls）/ **假时钟**（等待窗口的轮询次数进契约）/ "
                "假 compose 命令解析 / 假端口探测（port+timeout）/ 假文件系统（读写两面 + rglob + "
                "exists）。**一次真子进程、一次真连接、一次真写盘都没有**。"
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
