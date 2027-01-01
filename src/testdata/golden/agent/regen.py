from __future__ import annotations

import argparse
import contextlib
import copy
import json
import pathlib
import subprocess as _sp
import sys
import uuid as _uuid

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]
sys.path.insert(0, str(ROOT.parent / "python-reference"))
from _ref import ensure_on_path  # noqa: E402  （找不到会响亮回错，绝不静默）

ensure_on_path()

from deployfix.core import agent as M  # noqa: E402
from deployfix.core import rollback as RB  # noqa: E402
from deployfix.core import state_machine as SM  # noqa: E402
from deployfix.intake import deploy_detect as DD  # noqa: E402
from deployfix.intake import discover as DISC  # noqa: E402
from deployfix.kb import db as KBDB  # noqa: E402
from deployfix.kb import harvest as KBH  # noqa: E402
from deployfix.kb import search as KBS  # noqa: E402
from deployfix.llm.gateway import LLMError, LLMResult, ToolCall  # noqa: E402
from deployfix.models import EnvFingerprint, HealthTarget, ProjectProfile  # noqa: E402
from deployfix.sandbox.analyzer import analyze_command  # noqa: E402
from deployfix.sandbox.policy import decide_approval  # noqa: E402
from deployfix.tools.registry import ToolResult  # noqa: E402

# ── 资源表 ───────────────────────────────────────────────────────────────────
# 这一域不往 Go 侧拷任何资源文件（提示词在 `internal/llm/prompts/*.txt`，已由 llm 域管）。
RESOURCES: tuple = ()

# ── 记账（`calls`）────────────────────────────────────────────────────────────
CALLS: list = []
CLOCK = {"mono": 0.0}
PYHOME = str(pathlib.Path.home())

SCHEMAS = [
    {"type": "function", "function": {"name": "exec_command"}},
    {"type": "function", "function": {"name": "verify_probe"}},
]
FIXED_ISO = "2026-01-01T00:00:00Z"
FIXED_HEX = "00112233445566778899aabbccddeeff"
KB_DIR = "/kbroot"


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
    """把用例里的两个占位符换成真值（`<LIVE_HOME>` 固定 home、`<REAL_HOME>` 真 home）。"""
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


# ── 假文件系统（只有 `transcript.jsonl` 与 `bg_pids.json` 两条路径）────────────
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

    def __truediv__(self, other):
        base = self._value
        if base.endswith("/"):
            return FakePath(base + str(other))
        return FakePath(base + "/" + str(other))

    @property
    def name(self):
        return self._value.rsplit("/", 1)[-1]

    def read_text(self, encoding="utf-8", errors=None):
        rec("read_text", self._value)
        if self._value not in FS_FILES:
            raise OSError(2, "No such file or directory")
        return FS_FILES[self._value]

    def open(self, mode="r", encoding=None, errors=None):
        rec("open", self._value, str(mode))
        return FakeHandle(self._value)


class FakeHandle:
    """`Path.open("a")` 的返回值（`with` 块里 write 一次）。"""

    def __init__(self, path):
        self.path = path

    def __enter__(self):
        return self

    def __exit__(self, *exc_info):
        rec("close", self.path)
        return False

    def write(self, text):
        rec("write", self.path, str(text))
        FS_FILES[self.path] = FS_FILES.get(self.path, "") + str(text)

    def close(self):
        rec("close", self.path)


FS_FILES: dict = {}


# ── 其它假件 ─────────────────────────────────────────────────────────────────
class FakeTime:

    def monotonic(self):
        CLOCK["mono"] += 1.0
        rec("monotonic", CLOCK["mono"])
        return CLOCK["mono"]

    def sleep(self, seconds):
        rec("sleep", float(seconds))
        CLOCK["mono"] += float(seconds)

    def gmtime(self):
        return None

    def strftime(self, fmt, value=None):
        rec("now_utc_iso", FIXED_ISO)
        return FIXED_ISO


class FakeUuid:
    def uuid4(self):
        rec("uuid")
        return _uuid.UUID(hex=FIXED_HEX)


class FakeOs:
    class _Path:
        @staticmethod
        def expanduser(value):
            return KB_DIR

    path = _Path()


class FakeBus:

    def __init__(self, op):
        self.op = op

    def emit(self, event):
        rec(self.op, event.type, event.payload)


class FakeStore:
    def __init__(self, commands, patches):
        self.commands_data = commands
        self.patches_data = patches

    def create(self, session_id, project_root, deploy_method, payload=None):
        rec("store_create", session_id, str(project_root), deploy_method, payload)

    def set_state(self, session_id, state, iteration=None):
        value = state.value if isinstance(state, SM.State) else state
        rec("store_set_state", session_id, value, iteration)

    def set_summary(self, session_id, summary):
        rec("store_set_summary", session_id, summary)

    def set_tokens(self, session_id, usage):
        rec("store_set_tokens", session_id, usage)

    def set_project_facts(self, session_id, facts):
        rec("store_set_project_facts", session_id, facts)

    def commands(self, session_id):
        rec("store_commands", session_id)
        return copy.deepcopy(self.commands_data)

    def patches(self, session_id):
        rec("store_patches", session_id)
        return copy.deepcopy(self.patches_data)


class FakeRegistry:
    def __init__(self, tools):
        self.tools = tools
        self.index = 0

    def schemas(self):
        rec("schemas")
        return copy.deepcopy(SCHEMAS)

    def execute(self, name, args, ctx):
        entry = self.tools[self.index] if self.index < len(self.tools) else {}
        self.index += 1
        tier = 0
        danger = False
        family = ""
        approval = ""
        approval_reason = ""
        if name in ("exec_command", "fs_patch"):
            raw = args.get("argv") or args.get("command")
            if isinstance(raw, list) and raw:
                analysis = analyze_command([str(item) for item in raw], project_root=None)
                decision = decide_approval(
                    analysis, APPROVAL_CFG, set(APPROVED_T1), HAS_SNAPSHOT,
                    set(APPROVED_FAMILIES))
                tier = analysis.tier
                danger = analysis.danger
                family = analysis.family
                approval = decision.action
                approval_reason = decision.reason
        data = {"tier": tier, "danger": danger, "family": family,
                "approval": approval, "approval_reason": approval_reason}
        data.update(entry.get("data") or {})
        rec("execute", name, dict(args or {}), data)
        return ToolResult(ok=bool(entry.get("ok", True)),
                          output=str(entry.get("output", "")), data=data)


class FakeGateway:

    def __init__(self, script, verdict_script):
        self.script = script
        self.verdict_script = verdict_script
        self.index = 0

    def chat(self, messages, tools=None, stream=False, on_delta=None, **kwargs):
        rec("chat", messages, tools, bool(stream))
        entry = self.script[self.index] if self.index < len(self.script) else None
        self.index += 1
        if entry is None:
            raise LLMError(f"用例脚本已用尽（第 {self.index} 次 chat）")
        if entry.get("stream_unsupported") and stream:
            raise TypeError("chat() got an unexpected keyword argument 'stream'")
        if entry.get("error"):
            raise LLMError(str(entry["error"]))
        if on_delta is not None:
            for chunk in entry.get("deltas") or []:
                on_delta(chunk)
        calls = []
        for position, item in enumerate(entry.get("tool_calls") or []):
            args = item.get("args") or {}
            calls.append(ToolCall(id=f"call_{position}", name=str(item["name"]),
                                  arguments=json.dumps(args, ensure_ascii=False),
                                  parsed_arguments=dict(args)))
        return LLMResult(content=entry.get("content"),
                         tool_calls=calls,
                         provider=str(entry.get("provider", "api")),
                         usage=dict(entry.get("usage") or {}))

    def verdict(self, prompt):
        rec("verdict", [{"role": "user", "content": prompt}])
        entry = self.verdict_script or {}
        if entry.get("error"):
            raise LLMError(str(entry["error"]))
        return LLMResult(content=entry.get("content"), provider="api")


class FakeCancel:
    def __init__(self, after):
        self.after = after
        self.count = 0

    def is_set(self):
        self.count += 1
        return self.after is not None and self.count >= self.after


class FakeApproval:
    def __init__(self, answers):
        self.answers = list(answers or [])

    def __call__(self, req):
        rec("request_approval", {"kind": req.kind, "tier": req.tier, "danger": req.danger,
                                 "description": req.description, "command": req.command,
                                 "diff": req.diff, "plan_steps": req.plan_steps})
        if self.answers:
            value = self.answers.pop(0)
            return value if isinstance(value, bool) else True
        return True


class FakeBudget:
    def __init__(self, answers, late):
        self.answers = list(answers or [])
        self.late = list(late or [])

    def __call__(self, info):
        rec("request_budget", info)
        if self.answers:
            return str(self.answers.pop(0))
        return "continue"

    def take(self):
        rec("take_budget_choice")
        if self.late:
            return str(self.late.pop(0))
        return ""


class FakeOsShimmedHarvest:
    pass


def _exc(name: str, message: str) -> Exception:
    cls = type(name, (Exception,), {})
    return cls(message)


# ── 注入 / 还原 ──────────────────────────────────────────────────────────────
def _snapshot() -> dict:
    saved: dict = {}
    _put(saved, "M_time", M.time)
    _put(saved, "M_uuid", M.uuid)
    _put(saved, "M_os", M.os)
    _put(saved, "M_compose_hint", M._compose_command_hint)
    _put(saved, "M_run_verdict", M.Agent._run_verdict)
    _put(saved, "DISC_refresh_facts", DISC.refresh_facts)
    _put(saved, "DISC_facts_of", DISC.facts_of)
    _put(saved, "KBDB_KBStore", KBDB.KBStore)
    _put(saved, "KBH_harvest_session", KBH.harvest_session)
    _put(saved, "KBS_harvest_index_case", KBS.harvest_index_case)
    _put(saved, "SP_run", _sp.run)
    _put(saved, "RB_resolve_compose", RB.resolve_compose)
    _put(saved, "RB_with_file", RB.with_file)
    _put(saved, "DD_find_compose", DD.find_compose)
    return saved


ORIGINALS = _snapshot()

APPROVAL_CFG: dict = {}
APPROVED_T1: list = []
APPROVED_FAMILIES: list = []
HAS_SNAPSHOT = True
FACTS: dict = {}
HARVEST: dict = {}
TOOL_SCRIPT: list = []


@contextlib.contextmanager
def injected(case: dict):
    global FS_FILES, CLOCK, APPROVAL_CFG, APPROVED_T1, APPROVED_FAMILIES
    global HAS_SNAPSHOT, FACTS, HARVEST, TOOL_SCRIPT
    saved = _snapshot()
    FS_FILES = {str(key): str(value) for key, value in (case.get("fs") or {}).items()}
    CLOCK = {"mono": 0.0}
    config = _config_of(case)
    APPROVAL_CFG = dict(config.get("approval") or {})
    APPROVED_T1 = list(case.get("approved_t1") or [])
    APPROVED_FAMILIES = list(case.get("approved_families") or [])
    HAS_SNAPSHOT = bool(case.get("has_snapshot", True))
    FACTS = dict(case.get("facts") or {})
    HARVEST = dict(case.get("harvest") or {})
    TOOL_SCRIPT = list(case.get("tools") or [])
    M.time = FakeTime()
    M.uuid = FakeUuid()
    M.os = FakeOs()
    M._compose_command_hint = lambda: (rec("compose_hint", case.get("compose_hint", ""))
                                       or str(case.get("compose_hint", "")))
    M.Agent._run_verdict = lambda self, prompt: _fake_verdict(prompt, case)
    DISC.refresh_facts = lambda project: _fake_refresh(project)
    DISC.facts_of = lambda project: _fake_facts(project)
    KBDB.KBStore = lambda path: FakeOsShimmedHarvest()
    KBH.harvest_session = lambda **kwargs: _fake_harvest(kwargs)
    KBS.harvest_index_case = lambda config, case_obj: rec(
        "harvest_index_case", getattr(case_obj, "id", None))
    _sp.run = _FakeRollbackSubprocess(case)
    RB.resolve_compose = lambda **kwargs: (rec("resolve_compose", []) or ["docker", "compose"])
    RB.with_file = lambda base, compose_file: _fake_with_file(base, compose_file)
    DD.find_compose = lambda root: _fake_find_compose(root, case)
    try:
        yield
    finally:
        M.time = saved["M_time"]
        M.uuid = saved["M_uuid"]
        M.os = saved["M_os"]
        M._compose_command_hint = saved["M_compose_hint"]
        M.Agent._run_verdict = saved["M_run_verdict"]
        DISC.refresh_facts = saved["DISC_refresh_facts"]
        DISC.facts_of = saved["DISC_facts_of"]
        KBDB.KBStore = saved["KBDB_KBStore"]
        KBH.harvest_session = saved["KBH_harvest_session"]
        KBS.harvest_index_case = saved["KBS_harvest_index_case"]
        _sp.run = saved["SP_run"]
        RB.resolve_compose = saved["RB_resolve_compose"]
        RB.with_file = saved["RB_with_file"]
        DD.find_compose = saved["DD_find_compose"]
        FS_FILES = {}
        CLOCK = {"mono": 0.0}
        TOOL_SCRIPT = []
        CALLS.clear()


def _config_of(case: dict) -> dict:
    from deployfix.config import DEFAULTS

    config = copy.deepcopy(DEFAULTS)
    for section, values in (case.get("config") or {}).items():
        current = config.get(section)
        if isinstance(current, dict) and isinstance(values, dict):
            current.update(copy.deepcopy(values))
        else:
            config[section] = copy.deepcopy(values)
    return config


def _fake_verdict(prompt: str, case: dict):
    return FakeGateway([], case.get("verdict") or {}).verdict(prompt)


def _project_of(case: dict) -> ProjectProfile:
    data = dict(case.get("project") or {})
    targets = [HealthTarget(**item) for item in data.pop("health_targets", [])]
    return ProjectProfile(root=pathlib.Path(str(data.pop("root", "/proj"))),
                          health_targets=targets, **data)


def _env_of(case: dict) -> EnvFingerprint:
    return EnvFingerprint(**(case.get("env") or {}))


def _fake_refresh(project):
    rec("refresh_facts", {"root": str(project.root), "stack": project.stack,
                          "deploy_method": project.deploy_method})
    if FACTS.get("refresh_error"):
        raise _exc("DiscoverNotMigrated", str(FACTS["refresh_error"]))
    update = FACTS.get("project") or {}
    if update:
        project = project.model_copy(update=update)
    return project


def _fake_facts(project):
    rec("facts_of", {"root": str(project.root), "stack": project.stack,
                     "deploy_method": project.deploy_method})
    if FACTS.get("facts_error"):
        raise _exc("DiscoverNotMigrated", str(FACTS["facts_error"]))
    return copy.deepcopy(FACTS.get("facts") or {})


def _fake_harvest(kwargs):
    rec("harvest_session", {
        "session_id": kwargs.get("session_id"),
        "project_root": str(kwargs.get("project_root")),
        "deploy_method": kwargs.get("deploy_method"),
        "stack": kwargs.get("stack"),
        "commands": kwargs.get("command_records"),
        "patches": kwargs.get("patch_records"),
        "session_dir": str(kwargs.get("session_dir")),
        "summary": kwargs.get("summary"),
        "failing_output": kwargs.get("failing_output"),
        "env_snapshot": kwargs.get("env_snapshot"),
    })
    if HARVEST.get("error"):
        raise _exc("HarvestNotMigrated", str(HARVEST["error"]))
    return _HarvestedCase(str(HARVEST.get("id", "case-golden")),
                          str(HARVEST.get("sig_hash", "sig-golden")))


class _HarvestedCase:
    def __init__(self, case_id, sig_hash):
        self.id = case_id
        self.sig_hash = sig_hash


def _fake_with_file(base, compose_file):
    rec("with_file", list(base), compose_file)
    if compose_file:
        return [*base, "-f", str(compose_file)]
    return [*base]


def _fake_find_compose(root, case: dict):
    rec("find_compose", str(root))
    value = case.get("compose_file")
    return str(value) if value else None


class _FakeRollbackSubprocess:
    def __init__(self, case):
        self.case = case
        self.count = 0

    def __call__(self, argv, **kwargs):
        rec("run", [str(item) for item in argv], kwargs.get("cwd"), kwargs.get("timeout"))
        plan = self.case.get("subprocess") or [{}]
        entry = plan[self.count] if self.count < len(plan) else {}
        self.count += 1
        return _Completed(int(entry.get("rc") or 0), str(entry.get("stderr") or ""))


class _Completed:
    def __init__(self, returncode, stderr):
        self.returncode = returncode
        self.stderr = stderr
        self.stdout = ""


def _assert_restored() -> None:
    now = _snapshot()
    if set(now) != set(ORIGINALS):
        raise AssertionError("_snapshot 的键集变了："
                             + "、".join(sorted(set(now) ^ set(ORIGINALS))))
    leaked = [name for name, value in ORIGINALS.items() if now[name] is not value]
    for name, value in (("FS_FILES", FS_FILES), ("CALLS", CALLS),
                        ("TOOL_SCRIPT", TOOL_SCRIPT)):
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


def _report_obj(report) -> dict:
    return {
        "session_id": report.session_id,
        "final_state": report.final_state.value if hasattr(report.final_state, "value")
        else str(report.final_state),
        "summary": report.summary,
        "iterations": report.iterations,
        "tool_calls": list(report.tool_calls),
        "usage": dict(report.usage),
        "transcript": [jsonable(item) for item in report.transcript],
    }


@_register("constants")
def _c_constants(case):
    from deployfix.config import DEFAULTS

    agent_defaults = DEFAULTS.get("agent") or {}
    return {
        "states": [state.value for state in SM.State],
        "terminal_states": sorted(state.value for state in SM.TERMINAL_STATES),
        "default_state": SM.State.DIAGNOSE.value,
        "control_tool_names": list(M.CONTROL_TOOL_NAMES),
        "control_tool_schemas": jsonable(M.CONTROL_TOOL_SCHEMAS),
        "nudge": M.NUDGE,
        "agent_defaults": {key: jsonable(agent_defaults[key])
                           for key in sorted(agent_defaults)},
    }


@_register("state_row")
def _c_state_row(case):
    """某个源状态 × 每一个目标状态的去向（11 格）。"""
    src = SM.State(case["src"])
    return {
        "src": src.value,
        "allowed": sorted(dst.value for dst in SM.ALLOWED_TRANSITIONS.get(src, frozenset())),
        "can": {dst.value: SM.can_transition(src, dst) for dst in SM.State},
        "terminal": src in SM.TERMINAL_STATES,
    }


@_register("state_assert")
def _c_state_assert(case):
    src = SM.State(case["src"])
    dst = SM.State(case["dst"])
    try:
        SM.assert_transition(src, dst)
    except ValueError as exc:
        return {"ok": False, "error": str(exc), "type": type(exc).__name__}
    return {"ok": True, "error": "", "type": ""}


@_register("flow")
def _c_flow(case):
    """`_StateFlow.go`：同态短路 / 合法落库 + 事件 / 非法只告警不崩。"""
    store = FakeStore([], [])
    bus = FakeBus("emit")
    flow = M._StateFlow(SM.State(case["src"]), store, bus)
    flow.go(SM.State(case["target"]), case.get("session_id") or "s1", case.get("iteration"))
    return {"state": flow.state.value}


@_register("text_blocks")
def _c_text_blocks(case):
    from deployfix.deploy_mode import requirement_block as mode_block

    options = case.get("deploy_options") or {}
    return {
        "requirements": M.requirements_block(options),
        "deploy_mode": mode_block(str(case.get("deploy_mode") or "auto"),
                                  str(case.get("deploy_method") or "")),
    }


@_register("run")
def _c_run(case):
    """主循环重放：脚本化 LLM + 脚本化工具 + 假审批/预算/文件系统。"""
    session_id = case.get("session_id")
    context = _context_of(case)
    gateway = FakeGateway(list(case.get("chat") or []), case.get("verdict") or {})
    registry = FakeRegistry(list(case.get("tools") or []))
    store = FakeStore(case.get("store_commands") or [], case.get("store_patches") or [])
    agent_bus = FakeBus("emit")
    ctx_bus = FakeBus("emit_ctx")
    context.events = ctx_bus
    session = M.Agent(gateway=gateway, registry=registry, ctx=context, store=store,
                      events=agent_bus,
                      stream_llm=case.get("stream_llm"))
    report = session.run(session_id)
    return {"report": _report_obj(report)}


def _context_of(case):
    from deployfix.tools.ctx import RunIO, ToolContext

    config = _config_of(case)
    context = ToolContext(project=_project_of(case), env=_env_of(case),
                          session_dir=FakePath(str(case.get("session_dir") or "/proj/sessions/s1")),
                          config=config)
    context.request_approval = FakeApproval(case.get("approvals"))
    budget = FakeBudget(case.get("budget"), case.get("late"))
    context.request_budget = budget
    context.take_budget_choice = budget.take
    context.cancel_event = FakeCancel(case.get("cancel_after"))
    context.mission = str(case.get("mission") or "")
    context.deploy_options = dict(case.get("deploy_options") or {})
    context.deploy_mode = str(case.get("deploy_mode") or "auto")
    context.deps_ready = list(case.get("deps_ready") or [])
    context.resume_info = str(case.get("resume_info") or "")
    context.io = None if case.get("io") is None else RunIO(session_dir=context.session_dir)
    context.session_id = ""
    return context


@_register("rollback")
def _c_rollback(case):
    """`perform_rollback`：回滚点与动作（含带 `-f` 的 compose down）。"""
    snapshot = _FakeSnapshot(list(case.get("restored") or []))
    lines = RB.perform_rollback(FakePath(str(case.get("session_dir") or "/proj/sessions/s1")),
                                str(case.get("project_root") or "/proj"),
                                str(case.get("deploy_method") or "unknown"),
                                snapshot)
    return {"lines": list(lines)}


class _FakeSnapshot:
    def __init__(self, restored):
        self.restored = restored

    def rollback_files(self):
        return list(self.restored)


def run_case(case: dict, home: str) -> dict:
    case = live_expand(case, home or "/home/tester")
    CALLS.clear()
    with injected(case):
        fn = case["fn"]
        if fn not in DISPATCH:
            raise AssertionError(f"未知 fn：{fn}")
        result = DISPATCH[fn](case)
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
        "note": "由 regen.py 跑参考实现（core/agent.py 1068 行 + core/state_machine.py 58 行 + "
                "core/rollback.py 71 行）生成；注入面：假 LLM 网关（消息序列逐字进 calls）、"
                "假工具执行器（每次调用的名字+参数+档位进 calls）、假时钟（monotonic/sleep/"
                "now_utc_iso）、假文件系统（transcript.jsonl / bg_pids.json）、假会话库、"
                "假审批/预算应答器、假 compose 探测与假 KB 沉淀。"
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


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--out-dir", default=str(HERE))
    ap.add_argument("--res-dir", default="", help="资源表输出目录（缺省推算到 Go 包目录）")
    ap.add_argument("--check", action="store_true")
    opts = ap.parse_args()

    res_dir = pathlib.Path(opts.res_dir) if opts.res_dir else (ROOT / "internal/agent")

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
