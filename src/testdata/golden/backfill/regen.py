from __future__ import annotations

import argparse
import contextlib
import copy
import json
import pathlib
import sys
import tempfile

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]
sys.path.insert(0, str(ROOT.parent / "python-reference"))
from _ref import ensure_on_path  # noqa: E402  （找不到会响亮回错，绝不静默）

ensure_on_path()

from deployfix import deployed as dp_mod  # noqa: E402
from deployfix import procs as pr_mod  # noqa: E402
from deployfix.intake import deploy_detect as detect_mod  # noqa: E402
from deployfix.intake import discover as discover_mod  # noqa: E402
from deployfix.web import app as webapp  # noqa: E402

RESOURCES: tuple = ()

CALLS: list = []
PYHOME = str(pathlib.Path.home())
# 每一条用例换一次：这一条用例的真临时工程目录（掩码时换成 `<TMP>`）。
CASE_ROOT = ""


def rec(op: str, *payload) -> None:
    """`calls` 记账宏：一条调用 = `{op: 参数}`（一个参数）或 `{op: [参数, …]}`（多个）。"""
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
    if CASE_ROOT:
        pairs.append((str(CASE_ROOT), "<TMP>"))
        pairs.append((str(pathlib.Path(CASE_ROOT).resolve()), "<TMP>"))
    with contextlib.suppress(Exception):
        import getpass

        pairs.append((str(getpass.getuser()), "<USER>"))
    with contextlib.suppress(Exception):
        import socket

        pairs.append((str(socket.gethostname()), "<HOST>"))
    with contextlib.suppress(Exception):
        import platform as _pl

        pairs.append((str(_pl.node()), "<HOST>"))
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


def live_expand(value, root: str, home: str = "/home/tester"):
    if isinstance(value, str):
        return (value.replace("<TMP>", root).replace("<LIVE_HOME>", home)
                .replace("<REAL_HOME>", PYHOME))
    if isinstance(value, dict):
        return {live_expand(key, root, home): live_expand(item, root, home)
                for key, item in value.items()}
    if isinstance(value, list):
        return [live_expand(item, root, home) for item in value]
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


class _FakeCtx:
    """`ToolContext` 里这一层用得到的两格：`project` 与 `store`。"""

    def __init__(self, project, store):
        self.project = project
        self.store = store


class _FakeStore:
    def __init__(self, commands):
        self._commands = commands

    def commands(self, session_id):
        rec("commands", session_id)
        return copy.deepcopy(self._commands)


class _FakeReport:
    def __init__(self, summary):
        self.summary = summary


class _Project:
    """假项目对象：`facts_of` 与 `health_targets` 两处读它。"""

    def __init__(self, root, health_targets):
        self.root = root
        self.health_targets = [_Target(item) for item in health_targets]


class _Target:
    def __init__(self, item):
        self.compose_service = item.get("compose_service")
        self.port = item.get("port")
        self.origin = item.get("origin", "ports")


class _Profile:
    """`prepare_project` 的那一份：这一层只用它的 `.root`（`facts.root` 缺席时的兜底）。"""

    def __init__(self, root):
        self.root = root


def make_fakes(case: dict):
    root = str(case.get("root") or "")
    pids_alive = {int(pid) for pid in (case.get("alive_pids") or [])}
    procs = [
        pr_mod.Proc(pid=int(row.get("pid") or 0), root=str(row.get("root") or ""),
                    cwd=str(row.get("cwd") or ""),
                    argv=[str(a) for a in (row.get("argv") or [])],
                    session_id=str(row.get("session_id") or ""),
                    port=int(row.get("port") or 0),
                    label=str(row.get("label") or ""))
        for row in (case.get("procs") or [])
    ]

    def fake_for_root(root, *, deps=None, alive_only=False):
        rec("for_root", str(root), bool(alive_only))
        key = pr_mod._norm(root)
        rows = [row for row in procs if pr_mod._norm(row.root) == key]
        if not alive_only:
            return rows
        return [row for row in rows if row.pid in pids_alive]

    def fake_register(**kwargs):
        rec("register", {str(key): jsonable(value) for key, value in sorted(kwargs.items())})
        if case.get("register_raises"):
            raise RuntimeError("登记表写不进去（用例注入）")
        return dp_mod.Deployed(root=str(kwargs.get("root") or ""))

    def fake_load():
        rec("load")
        return [dp_mod.Deployed(id=str(row.get("id") or ""), root=str(row.get("root") or ""),
                                source=str(row.get("source") or ""))
                for row in case.get("rows") or []]

    def fake_remove(item_id):
        rec("remove", str(item_id))
        return True

    def fake_facts_of(project):
        rec("facts_of", str(getattr(project, "root", "")))
        return copy.deepcopy(case.get("facts") or {})

    def fake_find_run_script(root):
        rec("find_run_script", str(root))
        target = case.get("find_run_script")
        if not target:
            return None
        return pathlib.Path(str(target))

    store = _FakeStore(case.get("commands") or []) if case.get("store", True) else None
    ctx = _FakeCtx(_Project(root, case.get("health_targets") or []), store)
    profile = _Profile(str(case.get("profile_root") or root))
    summary = str(case.get("summary") or "")
    if case.get("summary_repeat"):
        char, count = case["summary_repeat"]
        summary = str(char) * int(count)
    report = _FakeReport(summary)
    return {
        "for_root": fake_for_root, "register": fake_register, "load": fake_load,
        "remove": fake_remove, "facts_of": fake_facts_of,
        "find_run_script": fake_find_run_script,
    }, ctx, profile, report


# ── 注入 / 还原 ──────────────────────────────────────────────────────────────
def _snapshot() -> dict:
    saved: dict = {}
    for name, module in (("deployed_register", dp_mod), ("deployed_load", dp_mod),
                         ("deployed_remove", dp_mod), ("procs_for_root", pr_mod),
                         ("discover_facts_of", discover_mod),
                         ("detect_find_run_script", detect_mod)):
        attribute = name.split("_", 1)[1]
        _put(saved, name, getattr(module, attribute))
    return saved


ORIGINALS = _snapshot()


@contextlib.contextmanager
def injected(case: dict):
    saved = _snapshot()
    fakes, ctx, profile, report = make_fakes(case)
    dp_mod.register = fakes["register"]
    dp_mod.load = fakes["load"]
    dp_mod.remove = fakes["remove"]
    pr_mod.for_root = fakes["for_root"]
    discover_mod.facts_of = fakes["facts_of"]
    detect_mod.find_run_script = fakes["find_run_script"]
    CALLS.clear()
    try:
        yield ctx, profile, report
    finally:
        dp_mod.register = saved["deployed_register"]
        dp_mod.load = saved["deployed_load"]
        dp_mod.remove = saved["deployed_remove"]
        pr_mod.for_root = saved["procs_for_root"]
        discover_mod.facts_of = saved["discover_facts_of"]
        detect_mod.find_run_script = saved["detect_find_run_script"]


def _assert_restored() -> None:
    now = _snapshot()
    if set(now) != set(ORIGINALS):
        raise AssertionError("_snapshot 的键集变了："
                             + "、".join(sorted(set(now) ^ set(ORIGINALS))))
    leaked = [name for name, value in ORIGINALS.items() if now[name] is not value]
    for name, value in (("CALLS", CALLS), ("CASE_ROOT", CASE_ROOT)):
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


@_register("backfill")
def _c_backfill(case):
    """整段 `SessionWorker._backfill_deployed`（判据 = `calls` 里那次 `register` 的 kwargs）。"""
    with injected(case) as (ctx, profile, report):
        worker = webapp.SessionWorker(str(case.get("location") or ""), {},
                                      str(case.get("session_id") or ""), mission="bringup")
        registered = False
        try:
            worker._backfill_deployed(ctx, profile, str(case.get("state") or ""), report)
            registered = True
        except Exception:
            registered = False
    return {"registered": registered}


def run_case(case: dict, home: str) -> dict:
    global CASE_ROOT
    CALLS.clear()
    CASE_ROOT = ""
    with tempfile.TemporaryDirectory(prefix="df-golden-backfill-") as tmp:
        root = pathlib.Path(tmp)
        CASE_ROOT = str(root)
        live = live_expand(copy.deepcopy(case), str(root), home)
        for name, text in (live.get("files") or {}).items():
            path = root / name
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_text(str(text), encoding="utf-8")
        facts_root = (live.get("facts") or {}).get("root") or ""
        if facts_root and facts_root != live["root"]:
            raise AssertionError(f"facts.root 与用例 root 对不上：{facts_root!r} "
                                 f"vs {live['root']!r}")
        fn = live["fn"]
        if fn not in DISPATCH:
            raise AssertionError(f"未知 fn：{fn}")
        try:
            result = DISPATCH[fn](live)
        except Exception:
            result = {"error": "<EXC>"}
        calls = jsonable([dict(item) for item in CALLS])
    CALLS.clear()
    row = {"result": _mask_obj(jsonable(result), home), "calls": _mask_obj(calls, home)}
    CASE_ROOT = ""
    return row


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
        "note": "由 regen.py 跑参考实现（`web/app.py:545-638` 的 `SessionWorker._backfill_deployed`）"
                "生成；注入面：`deployed.{register,load,remove}` + `procs.for_root` + "
                "`intake.discover.facts_of` + `intake.deploy_detect.find_run_script` 全部顶成假件"
                "（逐条进 calls），而 `deployed.looks_like_url` 与 `intake.reuse` 的三个函数"
                "走**真实现**（`env_patches_from_scripts` 真读临时工程目录里的真脚本）。"
                "**一次真子进程、一次真出网都没有；写盘只有临时目录里的用例脚本。**"
                "`p not in mine` 用的是**真 `Proc` dataclass**（字段值比较）。"
                "异常分支只冻类名（掩码成 `<EXC>`）；敏感值已掩码，**不要手改**",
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

    if not hasattr(webapp.SessionWorker, "_backfill_deployed"):
        raise SystemExit("参考实现里找不到 SessionWorker._backfill_deployed —— 参考实现换了？")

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
