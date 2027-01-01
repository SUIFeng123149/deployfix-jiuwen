from __future__ import annotations

import argparse
import contextlib
import json
import os
import pathlib
import sys
import tempfile
import types

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]
sys.path.insert(0, str(HERE.parent))                        # golden 根（`_canon` 在那儿）
sys.path.insert(0, str(ROOT.parent / "python-reference"))
from _ref import ensure_on_path, ref_package_dir  # noqa: E402

ensure_on_path()
from deployfix import gc as GC  # noqa: E402
from deployfix.cli import main as M
from deployfix.core.session import SessionStore as RealSessionStore  # noqa: E402
from deployfix.intake import intent as INTENT  # noqa: E402
from deployfix.ui import render as RENDER  # noqa: E402

# 真的 `_run_diagnose`（`diagnose` 那三条用例要跑它；其余用例里它是记账假件）。
REAL_RUN_DIAGNOSE = M._run_diagnose
REAL_SESSION_STORE = M.SessionStore

# ── 记账（`calls`）────────────────────────────────────────────────────────────
CALLS: list = []
PYHOME = str(pathlib.Path.home())
EXISTS: set = set()
FAKE_EXISTS = [True]  # `FakePath.exists()` 的返回值（逐用例装）


def rec(op: str, *payload) -> None:
    """`calls` 记账宏（一条调用 = `{op: 参数}` 或 `{op: [参数, …]}`）。"""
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


def live_expand(value, home: str):
    if isinstance(value, str):
        return value.replace("<LIVE_HOME>", home).replace("<REAL_HOME>", PYHOME)
    if isinstance(value, dict):
        return {live_expand(key, home): live_expand(item, home) for key, item in value.items()}
    if isinstance(value, list):
        return [live_expand(item, home) for item in value]
    return value


def _expand_repeat(value):
    if isinstance(value, dict) and "repeat" in value:
        unit = str(value["repeat"])
        return str(value.get("prefix") or "") + unit * int(value["times"]) + str(value.get("suffix") or "")
    if isinstance(value, dict):
        return {key: _expand_repeat(item) for key, item in value.items()}
    if isinstance(value, list):
        return [_expand_repeat(item) for item in value]
    return value


def _put(table: dict, key: str, value) -> None:
    if key in table:
        raise AssertionError(f"_snapshot 键名撞车：{key}")
    table[key] = value


# ── 假路径（`cfg.APP_DIR`）：能记账、也能让真 sqlite3 用（`__fspath__`）────────
class FakePath:
    def __init__(self, value, exists: bool = True):
        self._value = str(value)
        self._exists = bool(exists)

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

    def __truediv__(self, other):
        base = self._value
        if base.endswith("/"):
            return FakePath(base + str(other), self._exists)
        return FakePath(base + "/" + str(other), self._exists)

    @property
    def name(self):
        return self._value.rsplit("/", 1)[-1]

    @property
    def parent(self):
        return FakePath(self._value.rsplit("/", 1)[0], self._exists)

    def exists(self):
        rec("exists", self._value)
        return self._exists

    def mkdir(self, parents=False, exist_ok=False):
        rec("mkdir", self._value, bool(parents), bool(exist_ok))
        if self._exists:
            return
        pathlib.Path(self._value).mkdir(parents=parents, exist_ok=True)


# ── 假件 ─────────────────────────────────────────────────────────────────────
class FakeConsole:
    def print(self, *objects, **kwargs):
        for obj in objects:
            rec("print", str(obj))

    def input(self, prompt=""):
        rec("input", prompt)
        return ""


class FakeProfile:
    def __init__(self, root="/srv/demo", deploy_method="docker-compose"):
        self.root = root
        self.stack = "compose"
        self.stacks = ["docker"]
        self.deploy_method = deploy_method
        self.local_hint = ""
        self.local_steps = []
        self.head_commit = ""
        self.health_targets = []
        self.warnings = []


class FakeEnv:
    docker_version = "27.0.0"
    compose_version = "v2.29.0"


class FakeBus:
    def __init__(self):
        rec("EventBus")
        self.subscribers = []

    def subscribe(self, handler):
        rec("subscribe")
        self.subscribers.append(handler)


class FakeCtx:
    def __init__(self, **kwargs):
        rec("ToolContext", sorted(kwargs))
        self.kwargs = kwargs
        self.bg_pids = []


class FakeStore:
    """`diagnose` 那三条用例用的假会话库（真库那一路留给 `resume`）。"""

    def __init__(self, path):
        rec("SessionStore", str(path))
        self.path = str(path)
        self._conn = types.SimpleNamespace(commit=lambda: None)

    def set_summary(self, *_args, **_kwargs):
        rec("set_summary")

    def set_state(self, *_args, **_kwargs):
        rec("set_state")


class FakeGateway:
    def __init__(self, *args, **kwargs):
        rec("LLMGateway", sorted(kwargs))
        self.args = args


class FakeReport:
    final_state = None
    summary = "已修复并验证"
    iterations = 3

    def __init__(self):
        self.tool_calls = ["a", "b"]
        self.usage = {}


class FakeAgent:
    def __init__(self, gateway, registry, ctx, store, events):
        rec("Agent", registry)
        self.ctx = ctx
        self.store = store

    def run(self, session_id=""):
        rec("agent_run", session_id)
        self.ctx.bg_pids = CURRENT_PIDS[0]
        return FakeReport()


CURRENT_PIDS = [[]]


def fake_uuid(hex_text: str):
    return types.SimpleNamespace(uuid4=lambda: types.SimpleNamespace(hex=hex_text))


def fake_approver(_console):
    return "APPROVER"


def fake_budget(_console):
    return "BUDGET"


# ── 注入 / 还原 ──────────────────────────────────────────────────────────────
def _targets() -> list:
    return [
        (M, "console"), (M, "cfg"), (M, "uuid"), (M, "load_config"),
        (M, "prepare_project"), (M, "collect_env"), (M, "_profile_table"),
        (M, "_preflight_table"), (M, "_selfcheck_gate"), (M, "_deploy_options_flow"),
        (M, "_run_diagnose"), (M, "_run_preflight"), (M, "_scaffold_flow"),
        (M, "_prompt_project_path"), (M, "_looks_like_project"), (M, "SessionStore"),
        (M, "EventBus"), (M, "make_renderers"), (M, "ToolContext"), (M, "SnapshotManager"),
        (M, "RunIO"), (M, "LLMGateway"), (M, "Agent"), (M, "build_default_registry"),
        (M, "render_report"), (M, "yes_approver"), (M, "interactive_approver"),
        (M, "yes_budget"), (M, "interactive_budget"),
        (GC, "write_bg_pids"), (GC, "prune_sessions"),
        (INTENT, "classify_intent"), (RENDER, "replay_transcript"),
    ]


def _snapshot() -> dict:
    saved: dict = {}
    for index, (module, name) in enumerate(_targets()):
        _put(saved, f"{index}:{module.__name__}.{name}", (module, name, getattr(module, name)))
    return saved


ORIGINALS = _snapshot()


@contextlib.contextmanager
def injected(case: dict):
    global CALLS, EXISTS
    saved = _snapshot()
    CALLS = []
    EXISTS = set()
    app_dir = str(case["app_dir"])
    FAKE_EXISTS[0] = bool(case.get("transcript", True))
    app_path = FakePath(app_dir, FAKE_EXISTS[0])
    hex_text = str(case.get("uuid_hex", "0" * 32))
    intent = _decision_from(case)
    scaffolded = str(case.get("scaffold") or "")
    prompted = str(case.get("prompt") or "")

    M.console = FakeConsole()
    M.cfg = types.SimpleNamespace(APP_DIR=app_path)
    M.uuid = fake_uuid(hex_text)
    M.load_config = dict
    M.prepare_project = lambda location, dest_dir=None: (
        rec("prepare_project", location, dest_dir) or FakeProfile()
    )
    M.collect_env = lambda: (rec("collect_env") or FakeEnv())
    M._profile_table = lambda profile, env: (rec("_profile_table") or "PROFILE_TABLE")
    M._preflight_table = lambda profile, env, deps_ready: (
        rec("_preflight_table") or "PREFLIGHT_TABLE"
    )
    M._selfcheck_gate = lambda profile, env, app_cfg, console, deploy_mode="": (
        rec("_selfcheck_gate", deploy_mode) or True
    )
    M._deploy_options_flow = lambda location, yes, deploy_dir, port, console: (
        rec("_deploy_options_flow", location) or {}
    )
    M._run_diagnose = lambda location, yes=False, resume_of=None, mission="", **kw: rec(
        "run_diagnose", location, bool(yes), mission,
        None if resume_of is None else str(resume_of.get("id")),
        None if resume_of is None else str(resume_of.get("state")),
    )
    M._run_preflight = lambda location, yes=False, no_auto=False, auto_deploy_callback=None: rec(
        "run_preflight", location, bool(yes), bool(no_auto)
    )
    M._scaffold_flow = lambda natural, yes=False, console=None, template_key=None: (
        rec("_scaffold_flow", natural, template_key) or (scaffolded or None)
    )
    M._prompt_project_path = lambda console: (rec("_prompt_project_path") or (prompted or None))
    M._looks_like_project = lambda location: (rec("_looks_like_project", location)
                                              or bool(case.get("looks_like", False)))
    M.SessionStore = FakeStore
    M.EventBus = FakeBus
    M.make_renderers = lambda console: {"state_changed": lambda event: None}
    M.ToolContext = FakeCtx
    M.SnapshotManager = lambda *a, **k: (rec("SnapshotManager", [str(x) for x in a]) or "SNAPSHOT")
    M.RunIO = lambda *a, **k: (rec("RunIO", [str(x) for x in a]) or "RUNIO")
    M.LLMGateway = FakeGateway
    M.Agent = FakeAgent
    M.build_default_registry = lambda: (rec("build_default_registry") or "REGISTRY")
    M.render_report = lambda console, report: rec("render_report", report.summary)
    M.yes_approver = fake_approver
    M.interactive_approver = fake_approver
    M.yes_budget = fake_budget
    M.interactive_budget = fake_budget
    GC.write_bg_pids = lambda session_dir, pids: rec(
        "write_bg_pids", str(session_dir), [int(pid) for pid in pids]
    )
    GC.prune_sessions = lambda store, sessions_dir, keep=20, max_age_days=14: rec(
        "prune_sessions", str(sessions_dir), int(keep), int(max_age_days)
    )
    INTENT.classify_intent = lambda natural, config=None: (rec("classify_intent", natural) or intent)
    RENDER.replay_transcript = lambda console, session_dir, fast=False: rec(
        "replay_transcript", str(session_dir), bool(fast)
    )
    CURRENT_PIDS[0] = [int(pid) for pid in (case.get("pids") or [])]
    try:
        yield
    finally:
        for module, name, value in saved.values():
            setattr(module, name, value)
        CURRENT_PIDS[0] = []
        CALLS.clear()


def _decision_from(case: dict):
    location = case.get("location")
    return INTENT.IntentDecision(
        intent=str(case.get("intent") or "deploy"),
        location=None if location in (None, "") else str(location),
        note=str(_expand_repeat(case.get("note") or "")),
        confidence=str(case.get("confidence") or "llm"),
        degrade_reason=str(case.get("degrade_reason") or ""),
    )


def _assert_restored() -> None:
    now = _snapshot()
    if set(now) != set(ORIGINALS):
        raise AssertionError("_snapshot 的键集变了："
                             + "、".join(sorted(set(now) ^ set(ORIGINALS))))
    leaked = [name for name, entry in ORIGINALS.items() if now[name][2] is not entry[2]]
    for name, value in (("CALLS", CALLS), ("CURRENT_PIDS", CURRENT_PIDS[0])):
        if value:
            leaked.append(name)
    if leaked:
        raise AssertionError("regen 没有还原这些模块级名字：" + "、".join(leaked))


# ── 会话库（`resume` 那三条用例用真 sqlite）───────────────────────────────────
def _seed_store(case: dict, tmp: str):
    db_path = pathlib.Path(tmp) / "sessions.db"
    store = RealSessionStore(db_path)
    row = case.get("row")
    if row:
        store.create(str(row["id"]), pathlib.Path(str(row["project_root"])),
                     str(row["deploy_method"]), {"stack": "compose"})
        store.set_state(str(row["id"]), str(row["state"]), int(row.get("iteration") or 0))
        store.set_summary(str(row["id"]), str(row.get("summary") or ""))
    store._conn.commit()
    store._conn.close()
    return db_path


DISPATCH: dict = {}


def _register(name):
    def wrapper(fn):
        DISPATCH[name] = fn
        return fn
    return wrapper


def _exit_code(exc) -> int | None:
    code = getattr(exc, "exit_code", None)
    if code is None:
        code = getattr(exc, "code", None)
    return None if code is None else int(code)


@_register("session_id")
def _c_session_id(case):
    import uuid as real_uuid

    sample = real_uuid.uuid4().hex
    if len(sample) != 32 or sample != sample.lower():
        raise AssertionError(f"uuid4().hex 的形状变了：{sample!r}")
    source = (ref_package_dir() / "cli" / "main.py").read_text(encoding="utf-8")
    if 'f"s{uuid.uuid4().hex[:10]}"' not in source:
        raise AssertionError("参考实现里那句会话 id 表达式变了（main.py:878）")
    hex_text = str(case.get("uuid_hex") or "")
    rec("expression", 'f"s{uuid.uuid4().hex[:10]}"')
    return {"id": "s" + hex_text[:10]}


@_register("replay_entry")
def _c_replay_entry(case):
    session_id = str(case["session_id"])
    session_dir = M.cfg.APP_DIR / "sessions" / session_id
    outcome = {"lines": [], "exit": None, "replay": None,
               "transcript_path": str(session_dir / "transcript.jsonl")}
    try:
        M.replay(session_id, fast=True)
    except Exception as exc:
        code = _exit_code(exc)
        if code is None:
            raise
        outcome["exit"] = code
    for item in CALLS:
        if "replay_transcript" in item:
            payload = item["replay_transcript"]
            outcome["replay"] = {"session_dir": payload[0], "fast": payload[1]}
        elif "print" in item:
            outcome["lines"].append(item["print"])
    return outcome


@_register("resume")
def _c_resume(case):
    session_id = str(case["session_id"])
    outcome = {"lines": [], "exit": None, "diagnose": None}
    M.SessionStore = REAL_SESSION_STORE
    with tempfile.TemporaryDirectory(prefix="df-golden-session-") as tmp:
        db_path = _seed_store(case, tmp)
        M.cfg = types.SimpleNamespace(APP_DIR=pathlib.Path(tmp))
        if not db_path.exists():
            raise AssertionError("用例的会话库没建起来")
        try:
            M.resume(session_id, yes=bool(case.get("yes")))
        except Exception as exc:
            code = _exit_code(exc)
            if code is None:
                raise
            outcome["exit"] = code
    for item in CALLS:
        if "print" in item:
            outcome["lines"].append(item["print"])
        elif "run_diagnose" in item:
            payload = item["run_diagnose"]
            outcome["diagnose"] = {"location": payload[0], "yes": payload[1],
                                   "mission": payload[2], "resume_of_id": payload[3],
                                   "resume_of_state": payload[4]}
    return outcome


@_register("ask")
def _c_ask(case):
    """`main.py::ask`（746-804）：进门四行 + 分支（会话 / 预检 / 诊断）。"""
    outcome = {"lines": [], "stop": False, "exit": None, "location": "",
               "branch": "", "mission": ""}
    try:
        M.ask(str(case.get("natural") or ""),
              project=case.get("project"),
              template=case.get("template"),
              yes=False, no_auto=False, deploy_dir=None, port=None, deploy_mode=None)
    except Exception as exc:
        code = _exit_code(exc)
        if code is None:
            raise
        outcome["exit"] = code
        outcome["stop"] = True
    for item in CALLS:
        if "print" in item:
            outcome["lines"].append(item["print"])
        elif "run_diagnose" in item:
            payload = item["run_diagnose"]
            outcome["location"] = payload[0]
            outcome["mission"] = payload[2]
            outcome["branch"] = "deploy" if payload[2] == "bringup" else "debug"
        elif "run_preflight" in item:
            payload = item["run_preflight"]
            outcome["location"] = payload[0]
            outcome["branch"] = "preflight"
    return outcome


@_register("diagnose")
def _c_diagnose(case):
    M._run_diagnose = REAL_RUN_DIAGNOSE
    session_id = "s" + str(case.get("uuid_hex") or "")[:10]
    resume_of = None
    if case.get("row"):
        resume_of = dict(case["row"])
    outcome = {"session_id": session_id, "session_dir": "", "db_path": "",
               "mkdir": [], "resumed": resume_of is not None,
               "write_bg_pids": [], "prune_sessions": []}
    M._run_diagnose("/srv/demo", yes=False, resume_of=resume_of,
                    mission=str(case.get("mission") or ""))
    outcome["session_dir"] = str(M.cfg.APP_DIR / "sessions" / session_id)
    outcome["db_path"] = str(M.cfg.APP_DIR / "sessions.db")
    for item in CALLS:
        if "mkdir" in item:
            outcome["mkdir"].append(item["mkdir"][0])
        elif "write_bg_pids" in item:
            outcome["write_bg_pids"].append(item["write_bg_pids"])
        elif "prune_sessions" in item:
            outcome["prune_sessions"].append(item["prune_sessions"])
    return outcome


@_register("constants")
def _c_constants(case):
    source = (ref_package_dir() / "cli" / "main.py").read_text(encoding="utf-8")
    gc_source = (ref_package_dir() / "gc.py").read_text(encoding="utf-8")
    if 'f"s{uuid.uuid4().hex[:10]}"' not in source:
        raise AssertionError("参考实现里那句会话 id 表达式变了（main.py:878）")
    if 'cfg.APP_DIR / "sessions" / session_id' not in source:
        raise AssertionError("参考实现里的会话目录表达式变了（main.py:879）")
    return {
        "session_id_prefix": "s",
        "session_id_hex_len": 10,
        "sessions_dir_name": "sessions",
        "session_db_name": "sessions.db",
        "prune_keep": 20 if "keep: int = 20" in gc_source else None,
        "prune_max_age_days": 14 if "max_age_days: int = 14" in gc_source else None,
        "write_gate_env": "DEPLOYFIX_AGENT_ALLOW_WRITE",
    }


def run_case(case: dict, home: str) -> dict:
    case = live_expand(case, home or "/home/tester")
    if not case.get("app_dir"):
        case["app_dir"] = home or "/home/tester"
    case["uuid_hex"] = _expand_repeat(case.get("uuid_hex", "0" * 32))
    case["note"] = _expand_repeat(case.get("note") or "")
    with injected(case):
        fn = case["fn"]
        if fn not in DISPATCH:
            raise AssertionError(f"未知 fn：{fn}")
        try:
            result = DISPATCH[fn](case)
        except Exception:
            if os.environ.get("DF_GOLDEN_DEBUG"):
                raise
            result = {"error": "<EXC>"}
        calls = jsonable([dict(item) for item in CALLS])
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
        "note": "由 regen.py 跑参考实现（`src/deployfix/cli/main.py` 2604 行 + "
                "`src/deployfix/core/session.py` 245 行 + `src/deployfix/gc.py`）生成；"
                "注入面见 regen.py 文件头的表（console / cfg.APP_DIR / uuid / 命令体入口 / "
                "装配件 / gc 两条 / classify_intent / replay_transcript）。"
                "`resume` 三条用例走**真的** `core.session.SessionStore`（临时目录里的真 sqlite）。"
                "**一次真子进程、一次真出网都没有**。异常分支只冻类名（掩码成 `<EXC>`）。"
                "`result` 是 Go 侧逐条对位的面；`calls` 是参考实现侧的现场证据。敏感值已掩码，**不要手改**",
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
    ap.add_argument("--res-dir", default="", help="本域没有资源表（保留参数以统一脚手架口径）")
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
