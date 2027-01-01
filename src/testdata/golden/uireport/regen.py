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
sys.path.insert(0, str(ROOT.parent / "python-reference"))
from _ref import ensure_on_path  # noqa: E402  （找不到会响亮回错，绝不静默）

ensure_on_path()

from deployfix.cli import main as M
from deployfix.core import session as SESSION  # noqa: E402
from deployfix.core.session import SessionStore as RealSessionStore  # noqa: E402
from deployfix.kb import db as KBDB  # noqa: E402

REAL_SESSION_STORE = M.SessionStore
FIXED_TS = "2026-01-01T00:00:00+00:00"

# ── 记账（`calls`）────────────────────────────────────────────────────────────
CALLS: list = []
PRINTED: list = []
DIFF_SPEC: list = [{}]
KB_CASES: list = [[]]
STORE_DATA: list = [{}]
PYHOME = str(pathlib.Path.home())


def rec(op: str, *payload) -> None:
    """`calls` 记账宏（一条调用 = `{op: 参数}` 或 `{op: [参数, …]}`）。"""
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
        import tempfile as _tf

        temp = str(_tf.gettempdir())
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
        return (str(value.get("prefix") or "") + unit * int(value["times"])
                + str(value.get("suffix") or ""))
    if isinstance(value, dict):
        return {key: _expand_repeat(item) for key, item in value.items()}
    if isinstance(value, list):
        return [_expand_repeat(item) for item in value]
    return value


def _put(table: dict, key: str, value) -> None:
    if key in table:
        raise AssertionError(f"_snapshot 键名撞车：{key}")
    table[key] = value


# ── 假件 ─────────────────────────────────────────────────────────────────────
class FakeConsole:
    def print(self, *objects, **kwargs):
        for obj in objects:
            rec("print", str(obj))
            PRINTED.append(str(obj))

    def input(self, prompt=""):
        rec("input", prompt)
        return ""


class FakeStore:

    def __init__(self, path):
        rec("SessionStore", str(path))

    def get(self, session_id):
        rec("store_get", session_id)
        return None if STORE_DATA[0].get("missing") else dict(STORE_DATA[0]["record"])

    def commands(self, session_id):
        rec("store_commands", session_id)
        rows = []
        for row in STORE_DATA[0].get("command_rows") or []:
            argv, tier, approval, exit_code, ts = row
            rows.append({"argv": argv, "tier": tier, "approval": approval,
                         "exit_code": exit_code, "ts": ts})
        return rows

    def patches(self, session_id):
        rec("store_patches", session_id)
        rows = []
        for row in STORE_DATA[0].get("patch_rows") or []:
            path, approved, diff, ts = row
            rows.append({"path": path, "approved": approved, "diff": diff, "ts": ts})
        return rows


class FakeKBStore:
    def __init__(self, path):
        rec("KBStore", str(path))

    def list_cases(self, limit=100):
        rec("list_cases", limit)
        return [types.SimpleNamespace(**item) for item in KB_CASES[0]]


def fake_subprocess_run(args, **kwargs):
    argv = [str(item) for item in args]
    rec("subprocess_run", argv, kwargs.get("timeout"))
    spec = DIFF_SPEC[0]
    if spec.get("raise"):
        raise OSError(2, "No such file or directory: 'git'")
    return types.SimpleNamespace(returncode=int(spec.get("returncode", -1)),
                                 stdout=str(spec.get("stdout", "")))


# ── 注入 / 还原 ──────────────────────────────────────────────────────────────
def _targets() -> list:
    return [
        (M, "console"), (M, "cfg"), (M, "SessionStore"), (M, "subprocess"),
        (M, "load_config"), (KBDB, "KBStore"), (SESSION, "_now"),
    ]


def _snapshot() -> dict:
    saved: dict = {}
    for index, (module, name) in enumerate(_targets()):
        _put(saved, f"{index}:{module.__name__}.{name}", (module, name, getattr(module, name)))
    return saved


ORIGINALS = _snapshot()


@contextlib.contextmanager
def injected(case: dict):
    global CALLS, PRINTED
    saved = _snapshot()
    CALLS = []
    PRINTED = []
    STORE_DATA[0] = case
    DIFF_SPEC[0] = case.get("diff_stat") or {}
    KB_CASES[0] = [case["kb_case"]] if case.get("kb_case") else []
    M.console = FakeConsole()
    M.cfg = types.SimpleNamespace(APP_DIR=pathlib.Path(case.get("_app_dir") or "/tmp"))
    M.SessionStore = FakeStore
    M.subprocess = types.SimpleNamespace(run=fake_subprocess_run)
    M.load_config = lambda: {"kb": {"path": "/srv/kb"}}
    KBDB.KBStore = FakeKBStore
    SESSION._now = lambda: FIXED_TS
    try:
        yield
    finally:
        for module, name, value in saved.values():
            setattr(module, name, value)
        CALLS.clear()
        PRINTED.clear()


def _assert_restored() -> None:
    now = _snapshot()
    if set(now) != set(ORIGINALS):
        raise AssertionError("_snapshot 的键集变了："
                             + "、".join(sorted(set(now) ^ set(ORIGINALS))))
    leaked = [name for name, entry in ORIGINALS.items() if now[name][2] is not entry[2]]
    for name, value in (("CALLS", CALLS), ("PRINTED", PRINTED), ("KB_CASES", KB_CASES[0])):
        if value:
            leaked.append(name)
    if leaked:
        raise AssertionError("regen 没有还原这些模块级名字：" + "、".join(leaked))


# ── 真会话库（`use_real_db` 那一条）──────────────────────────────────────────
def _seed_real_db(case: dict, tmp: str, session_id: str) -> str:
    record = case["record"]
    store = RealSessionStore(pathlib.Path(tmp) / "sessions.db")
    store.create(session_id, pathlib.Path(str(record["project_root"])),
                 str(record.get("deploy_method") or ""), {"stack": "compose"})
    if record.get("state") is not None:
        iteration = record.get("iteration")
        if iteration is None:
            store.set_state(session_id, str(record["state"]))
        else:
            store.set_state(session_id, str(record["state"]), int(iteration))
    if record.get("summary"):
        store.set_summary(session_id, str(record["summary"]))
    if record.get("tokens"):
        store.set_tokens(session_id, json.loads(str(record["tokens"])))
    for row in case.get("command_rows") or []:
        argv, tier, approval, exit_code, _ts = row
        store.add_command(session_id, list(argv), int(tier), str(approval), exit_code)
    for row in case.get("patch_rows") or []:
        path, approved, diff, _ts = row
        store.add_patch(session_id, str(path), bool(approved), "" if diff is None else str(diff))
    store._conn.commit()
    store._conn.close()
    return str(pathlib.Path(tmp))


DISPATCH: dict = {}


def _register(name):
    def wrapper(fn):
        DISPATCH[name] = fn
        return fn
    return wrapper


@_register("tokens_text")
def _c_tokens_text(case):
    raw = case.get("raw")
    if isinstance(raw, dict):
        raw = json.dumps(raw, ensure_ascii=False)
    return {"text": M._tokens_text(raw)}


@_register("patch_diff_summary")
def _c_patch_diff_summary(case):
    """`_patch_diff_summary(diff)`（57–61）：首三条增删行、每行 ≤80 码点。"""
    if case.get("diff") is None and "diff" not in case:
        raise AssertionError("用例缺 diff 字段")
    return {"text": M._patch_diff_summary(case.get("diff"))}


@_register("session_report")
def _c_session_report(case):
    """`report(session_id, out=None)` 的正文（1026–1065）：交给 Console 的那段 Markdown。"""
    session_id = str(case.get("session_id") or "s-report-1")
    if case.get("use_real_db"):
        with tempfile.TemporaryDirectory(prefix="df-golden-uireport-") as tmp:
            app_dir = _seed_real_db(case, tmp, session_id)
            M.SessionStore = REAL_SESSION_STORE
            M.cfg = types.SimpleNamespace(APP_DIR=pathlib.Path(app_dir))
            M.report(session_id, out=None)
    else:
        M.report(session_id, out=None)
    return {"markdown": "\n".join(PRINTED)}


def run_case(case: dict, home: str) -> dict:
    case = _expand_repeat(live_expand(case, home or "/home/tester"))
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
        "note": "由 regen.py 跑参考实现（`src/deployfix/cli/main.py` 2604 行："
                "`report` 1013–1070 / `_patch_diff_summary` 57–61 / `_tokens_text` 64–75）生成；"
                "注入面：console / cfg.APP_DIR / SessionStore / subprocess / load_config / KBStore。"
                "`session_report_real_db_argv_text` 走**真的** `core.session.SessionStore`"
                "（临时目录里的真 sqlite）。**一次真子进程、一次真出网都没有**。"
                "异常分支只冻类名（掩码成 `<EXC>`）。`result` 是 Go 侧逐条对位的面；"
                "`calls` 是参考实现侧的现场证据（那些调用属于 CLI 接线层）。敏感值已掩码，**不要手改**",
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
