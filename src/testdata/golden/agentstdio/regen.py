from __future__ import annotations

import argparse
import contextlib
import io
import json
import pathlib
import re
import sys
import threading as _real_threading

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]
sys.path.insert(0, str(ROOT.parent / "python-reference"))
from _ref import ensure_on_path  # noqa: E402  （找不到会响亮回错，绝不静默）

ensure_on_path()

from deployfix import agent_stdio as M  # noqa: E402
from deployfix import protocol as PROTO  # noqa: E402
from deployfix.core import session as SESSION_MODULE  # noqa: E402

RESOURCES: tuple = ()

# ── 记账（`calls`）────────────────────────────────────────────────────────────
CALLS: list = []
CLOCK = {"now": 0.0}
UUID_COUNTER = {"n": 1}
WORKERS: list = []
CAPS = {"mode": "object", "value": None}
STORE = {"rows": [], "error": False}
CONFIG_FALLBACK = {"value": {}}
CLASSIFY = {"intent": "", "location": None}
SELFCHECK = {"payload": {}, "error": False}
NORMALIZE = {"map": {}}
PID = 4242
DEFAULT_CAPS = None
PYHOME = str(pathlib.Path.home())


def rec(op: str, *payload) -> None:
    if len(payload) == 0:
        CALLS.append({op: True})
    elif len(payload) == 1:
        CALLS.append({op: jsonable(payload[0])})
    else:
        CALLS.append({op: [jsonable(item) for item in payload]})


def jsonable(value):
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


# ── 假件 ─────────────────────────────────────────────────────────────────────
class FakeUUID:
    def __init__(self, hex_text: str) -> None:
        self.hex = hex_text


class FakeOs:
    @staticmethod
    def getpid() -> int:
        rec("getpid")
        return PID


class FakeSys:

    version = "3.11.4 (agentstdio-golden)"
    stderr = io.StringIO()
    stdin = io.StringIO()
    stdout = io.StringIO()


class FakeTime:
    @staticmethod
    def time() -> float:
        rec("time_time")
        return CLOCK["now"]

    @staticmethod
    def sleep(seconds) -> None:
        rec("sleep", float(seconds))


class FakeThread:

    def __init__(self, target=None, args=(), kwargs=None, name=None, daemon=None):
        self._target = target
        self._args = tuple(args or ())
        self._kwargs = dict(kwargs or {})
        self.name = name
        self.daemon = daemon

    def start(self) -> None:
        rec("spawn")
        if self._target is not None:
            self._target(*self._args, **self._kwargs)

    def join(self, timeout=None) -> None:
        rec("thread_join", timeout)


class FakeThreading:
    Thread = FakeThread
    Lock = _real_threading.Lock  # 锁本身没有可观测差异，用真锁（不引入假语义）


class FakeWorker:
    """`web.app.SessionWorker` 的假件：队列与三个动作由用例的 `workers` 声明。"""

    def __init__(self, session_id: str, spec: dict) -> None:
        self.session_id = session_id
        self._spec = spec
        self.queue = [dict(item) for item in (spec.get("queue") or [])]
        self.done = bool(spec.get("done", True))

    def start(self) -> None:
        rec("worker_start", self.session_id)

    def cancel(self) -> bool:
        rec("worker_cancel", self.session_id)
        return bool(self._spec.get("cancel", True))

    def resolve_approval(self, req_id: str, approved: bool) -> bool:
        rec("resolve_approval", req_id, bool(approved))
        table = self._spec.get("resolve") or {}
        by_id = table.get("by_id") or {}
        if req_id in by_id:
            return bool(by_id[req_id])
        return bool(table.get("default", False))


class FakeSessionStore:
    def __init__(self, path) -> None:  # 路径不进契约（Go 侧的同名接口只有 list）
        self._path = path

    def list(self, limit: int):
        rec("store_list", limit)
        if STORE["error"]:
            raise RuntimeError("会话库打不开（假件）")
        return [dict(row) for row in STORE["rows"]]


def fake_worker_factory(session_id, location, mission, auto_deploy):
    rec("worker_factory", session_id, location, mission, auto_deploy)
    spec = WORKERS.pop(0) if WORKERS else {}
    return FakeWorker(session_id, spec)


def fake_capabilities_provider():
    rec("capabilities")
    if CAPS["mode"] == "raise":
        raise ValueError("能力探测炸了（假件）")
    if CAPS["mode"] == "non_object":
        return ["not", "an", "object"]
    return CAPS["value"]


def fake_selfcheck(location: str, fix: bool):
    rec("selfcheck", location, fix)
    if SELFCHECK["error"]:
        raise RuntimeError("自检炸了（假件）")
    return dict(SELFCHECK["payload"])


def fake_normalize_location(location: str) -> str:
    rec("normalize_location", location)
    return str(NORMALIZE["map"].get(location, location))


def fake_classify(text: str, app_cfg):
    rec("classify", text, jsonable(app_cfg))
    return CLASSIFY["intent"], CLASSIFY["location"]


def fake_load_config():
    rec("load_config")
    return dict(CONFIG_FALLBACK["value"])


def fake_uuid4() -> FakeUUID:
    rec("uuid4")
    counter = UUID_COUNTER["n"]
    UUID_COUNTER["n"] = counter + 1
    return FakeUUID(f"{counter:08x}" * 4)


# ── 注入 / 还原 ──────────────────────────────────────────────────────────────
def _snapshot() -> dict:
    saved: dict = {}
    _put(saved, "version", M.__version__)
    _put(saved, "os", M.os)
    _put(saved, "sys", M.sys)
    _put(saved, "time", M.time)
    _put(saved, "uuid", M.uuid)
    _put(saved, "threading", M.threading)
    _put(saved, "capabilities_provider", M._default_capabilities_provider)
    _put(saved, "selfcheck_payload", M._selfcheck_payload)
    _put(saved, "normalize_location", M._normalize_location)
    _put(saved, "classify", M._classify)
    _put(saved, "load_config", M._load_config)
    _put(saved, "worker_factory", M.StdioAgent._worker_factory)
    _put(saved, "session_store", SESSION_MODULE.SessionStore)
    return saved


ORIGINALS = _snapshot()


@contextlib.contextmanager
def injected(case: dict):
    global CLOCK, UUID_COUNTER, WORKERS, CAPS, STORE, CONFIG_FALLBACK, CLASSIFY
    global SELFCHECK, NORMALIZE, PID
    saved = _snapshot()
    CLOCK = {"now": float(case.get("now", 1234.5))}
    UUID_COUNTER = {"n": 1}
    WORKERS = [dict(item) for item in (case.get("workers") or [])]
    CAPS = {"mode": str(case.get("caps_mode", "object")),
            "value": case.get("caps", DEFAULT_CAPS)}
    STORE = {"rows": [dict(row) for row in (case.get("store") or [])],
             "error": bool(case.get("store_error", False))}
    CONFIG_FALLBACK = {"value": dict(case.get("load_config") or {})}
    CLASSIFY = {"intent": case.get("classify_intent", ""),
                "location": case.get("classify_location")}
    SELFCHECK = {"payload": dict(case.get("selfcheck") or {}),
                 "error": bool(case.get("selfcheck_error", False))}
    NORMALIZE = {"map": dict(case.get("normalize") or {})}
    PID = int(case.get("pid", 4242))

    M.__version__ = str(case.get("version", "9.9.9"))
    M.os = FakeOs
    M.sys = FakeSys
    M.time = FakeTime
    M.uuid = type("FakeUUIDModule", (), {"uuid4": staticmethod(fake_uuid4)})
    M.threading = FakeThreading
    M._default_capabilities_provider = fake_capabilities_provider
    M._selfcheck_payload = fake_selfcheck
    M._normalize_location = fake_normalize_location
    M._classify = fake_classify
    M._load_config = fake_load_config
    M.StdioAgent._worker_factory = staticmethod(fake_worker_factory)
    SESSION_MODULE.SessionStore = FakeSessionStore
    try:
        yield
    finally:
        M.__version__ = saved["version"]
        M.os = saved["os"]
        M.sys = saved["sys"]
        M.time = saved["time"]
        M.uuid = saved["uuid"]
        M.threading = saved["threading"]
        M._default_capabilities_provider = saved["capabilities_provider"]
        M._selfcheck_payload = saved["selfcheck_payload"]
        M._normalize_location = saved["normalize_location"]
        M._classify = saved["classify"]
        M._load_config = saved["load_config"]
        M.StdioAgent._worker_factory = saved["worker_factory"]
        SESSION_MODULE.SessionStore = saved["session_store"]
        CLOCK = {"now": 0.0}
        UUID_COUNTER = {"n": 1}
        WORKERS = []
        CAPS = {"mode": "object", "value": None}
        STORE = {"rows": [], "error": False}
        CONFIG_FALLBACK = {"value": {}}
        CLASSIFY = {"intent": "", "location": None}
        SELFCHECK = {"payload": {}, "error": False}
        NORMALIZE = {"map": {}}
        CALLS.clear()


def _assert_restored() -> None:
    now = _snapshot()
    if set(now) != set(ORIGINALS):
        raise AssertionError("_snapshot 的键集变了："
                             + "、".join(sorted(set(now) ^ set(ORIGINALS))))
    leaked = [name for name, value in ORIGINALS.items() if now[name] is not value]
    for name, value in (("CALLS", CALLS), ("WORKERS", WORKERS)):
        if value:
            leaked.append(name)
    if leaked:
        raise AssertionError("regen 没有还原这些模块级名字：" + "、".join(leaked))


_PARSE_ERROR_RE = re.compile(r"帧无法解析: [^\"]*")


def _mask_parse_error(value):
    if isinstance(value, str):
        return _PARSE_ERROR_RE.sub("帧无法解析: <JSONERR>", value)
    if isinstance(value, dict):
        return {key: _mask_parse_error(item) for key, item in value.items()}
    if isinstance(value, list):
        return [_mask_parse_error(item) for item in value]
    return value


DISPATCH: dict = {}


def _register(name):
    def wrapper(fn):
        DISPATCH[name] = fn
        return fn
    return wrapper


@_register("run")
def _c_run(case):
    parts = [PROTO.dumps(frame) for frame in case.get("frames") or []]
    if case.get("raw"):
        parts.append(str(case["raw"]))
    fill = case.get("stdin_fill")
    if fill:
        parts.append(str(fill.get("char", "a")) * int(fill.get("count", 0)))
    stdin = io.StringIO("".join(parts))
    stdout = io.StringIO()
    rc = M.run_stdio_agent(config=case.get("config"), stdin=stdin, stdout=stdout)
    return {"rc": rc, "stdout": stdout.getvalue()}


@_register("constants")
def _c_constants(case):
    return {
        "protocol_version": PROTO.PROTOCOL_VERSION,
        "max_line_bytes": PROTO.MAX_LINE_BYTES,
        "replay_buffer": M._REPLAY_BUFFER,
        "max_sessions": M._MAX_SESSIONS,
        "keep_finished": M._KEEP_FINISHED,
        "known_methods": list(M._KNOWN_METHODS),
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
    if case.get("mask_parse_error"):
        result = _mask_parse_error(result)
    return {"result": _mask_obj(jsonable(result), home), "calls": _mask_obj(calls, home)}


def build(cases: dict) -> dict:
    global DEFAULT_CAPS
    home = str(cases.get("home") or "/home/tester")
    DEFAULT_CAPS = cases.get("caps")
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
        "note": "由 regen.py 跑参考实现（`agent_stdio.py` 662 行 + `protocol.py` 316 行 + "
                "`core/session.py::SessionStore`）生成；"
                "注入面：假 stdin/stdout（`io.StringIO`，喂字节序列 → 逐字节断言输出帧）、"
                "假时钟（`time()` / `sleep()`）、假 uuid、假线程（**就地跑** ⇒ 单线程确定性）、"
                "假能力表 / 假自检 / 假意图判定 / 假配置、假会话执行器、假 `SessionStore`。"
                "**一次真子进程、一次真连接、一次真写盘都没有**。"
                "解码器措辞（`mask_parse_error`）与异常类名（`<EXC>`）已掩码；敏感值已掩码，"
                "**不要手改**",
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


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--out-dir", default=str(HERE))
    ap.add_argument("--res-dir", default="", help="资源表输出目录（本域没有资源文件）")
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
    res_dir = pathlib.Path(opts.res_dir) if opts.res_dir else (ROOT / "internal/agentstdio")
    copy_resources(res_dir)
    expected = json.loads(files[pathlib.Path(opts.out_dir) / "expected.json"])
    print(f"已写 expected.json：cases {len(expected['cases'])} 条"
          + (f"；资源表 {len(RESOURCES)} 个已拷到 {res_dir}" if RESOURCES else ""))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
