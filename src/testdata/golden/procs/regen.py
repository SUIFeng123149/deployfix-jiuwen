"""后台进程登记与归属金标的参考侧生成器（python: src/deployfix/procs.py）。

用法（ext4 沙盒里跑，输出写回 D:）：
  python3 testdata/golden/procs/regen.py --out-dir /mnt/d/.new_project/deployfix/testdata/golden/procs

平台原语全部注入（`Deps(alive=…, cmdline=…, created=…, kill=…)`），mtime/pid 这类易变值不进口径：
- `Verdict` 两道锁（创建时间 + 命令行首 token）的每条分支；
- `for_root` / `stop_project` / `holders` / `record` / `forget` 的**结果 + 登记表变化**；
- `_foreign_processes` / `parent_map` 的解析（CIM JSON 单对象/数组/脏行）。
"""
from __future__ import annotations

import argparse
import contextlib
import json
import os
import pathlib
import sys
import tempfile

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]
sys.path.insert(0, str(ROOT.parent / "python-reference"))   # `_ref`（参考实现已归档）
from _ref import ensure_on_path  # noqa: E402  （找不到会响亮回错，绝不静默）

ensure_on_path()

from deployfix import procs as P  # noqa: E402


def make_deps(facts: dict) -> P.Deps:
    """把 cases.json 里的事实折成注入版 Deps（表里没有 = 取不到）。"""
    alive = {int(pid) for pid in facts.get("alive", [])}
    cmdline = {int(k): v for k, v in (facts.get("cmdline") or {}).items()}
    created = {int(k): float(v) for k, v in (facts.get("created") or {}).items()}
    kill_ok = {int(pid) for pid in facts.get("kill_ok", [])}
    return P.Deps(
        alive=lambda pid: pid in alive,
        cmdline=lambda pid: cmdline.get(pid, ""),
        created=lambda pid: created.get(pid),
        kill=lambda pid: pid in kill_ok,
    )


@contextlib.contextmanager
def patched_globals(facts: dict):
    """`_foreign_processes`（本机进程清单）与 `_now`（登记时刻）也注入 —— 它们不是 Deps 的字段。

    **必须还原**：这个 regen 与别的域跑在同一个 pytest 进程里（§11.1 的规矩）。
    """
    cim = facts.get("cim")
    now = float(facts.get("now", 1758180500.0))
    saved = (P._foreign_processes, P._now)
    P._foreign_processes = (lambda: foreign_rows(cim)) if cim is not None else list
    P._now = lambda: now
    try:
        yield
    finally:
        P._foreign_processes, P._now = saved


def with_registry(rows: list, fn):
    """在临时 HOME 里造一份 procs.json，跑 fn，返回 (结果, 跑完之后的表)。"""
    saved = os.environ.get("DEPLOYFIX_HOME")
    with tempfile.TemporaryDirectory(prefix="df-procs-") as tmp:
        try:
            os.environ["DEPLOYFIX_HOME"] = tmp
            P.save([P.Proc(**{k: v for k, v in row.items() if k in P.Proc.__dataclass_fields__})
                    for row in rows])
            result = fn()
            after = [row.to_dict() for row in P.load()]
        finally:
            if saved is None:
                os.environ.pop("DEPLOYFIX_HOME", None)
            else:
                os.environ["DEPLOYFIX_HOME"] = saved
    return result, after


def jsonable(value):
    if isinstance(value, dict):
        return {str(key): jsonable(item) for key, item in value.items()}
    if isinstance(value, (list, tuple)):
        return [jsonable(item) for item in value]
    if isinstance(value, P.Proc):
        return value.to_dict()
    return value


def registry_case(case: dict) -> dict:
    deps = make_deps(case.get("facts") or {})
    args = dict(case.get("args") or {})
    fn_name = case["fn"]

    def run():
        with patched_globals(case.get("facts") or {}):
            if fn_name == "for_root":
                return [row.to_dict() for row in P.for_root(args["root"], deps=deps,
                                                            alive_only=bool(args.get("alive_only")))]
            if fn_name == "stop_project":
                return P.stop_project(args["root"], deps=deps)
            if fn_name == "holders":
                return P.holders(args["root"], deps=deps,
                                 scan_foreign=bool(args.get("scan_foreign", True)))
            if fn_name == "record":
                row = P.record(pid=int(args["pid"]), root=args["root"], cwd=args.get("cwd", ""),
                               argv=list(args.get("argv") or []),
                               session_id=args.get("session_id", ""),
                               session_dir=args.get("session_dir", ""),
                               port=int(args.get("port") or 0), label=args.get("label", ""),
                               log_path=args.get("log_path", ""), deps=deps)
                return None if row is None else row.to_dict()
            if fn_name == "forget":
                return P.forget([int(pid) for pid in args["pids"]])
        raise SystemExit(f"未知 fn：{fn_name}")

    result, after = with_registry(case.get("rows") or [], run)
    return {"result": jsonable(result), "rows_after": after}


def build(cases: dict) -> dict:
    first_token = {c["id"]: P.first_token(c["text"]) for c in cases["first_token_cases"]}
    norm = {c["id"]: P._norm(c["path"]) for c in cases["norm_cases"]}
    verdict = {}
    for case in cases["verdict_cases"]:
        deps = make_deps(case["facts"])
        row = P.Proc(**{k: v for k, v in case["row"].items() if k in P.Proc.__dataclass_fields__})
        got, why = P._verdict(row, deps)
        verdict[case["id"]] = {"verdict": got, "why": why}
    registry = {c["id"]: registry_case(c) for c in cases["registry_cases"]}
    foreign = {}
    for case in cases["foreign_cases"]:
        with patched_globals({"cim": case["cim"]}):
            rows = P._foreign_processes()
            foreign[case["id"]] = {"rows": jsonable(rows),
                                   "parent_map": jsonable(P.parent_map(rows))}
    return {
        "note": "由 regen.py 跑参考实现（平台原语注入）生成，**不要手改**",
        "first_token": first_token,
        "norm": norm,
        "verdict": verdict,
        "registry": registry,
        "foreign": foreign,
    }


def foreign_rows(cim: str, deps: P.Deps | None = None) -> list[dict]:
    """复刻 `_foreign_processes` 的解析（拿到原始输出之后的那一段）。"""
    if not (cim or "").strip():
        return []
    try:
        data = json.loads(cim.strip())
    except ValueError:
        return []
    if isinstance(data, dict):
        data = [data]
    rows = []
    for item in data or []:
        if not isinstance(item, dict):
            continue
        with contextlib.suppress(TypeError, ValueError):
            rows.append({"pid": int(item.get("ProcessId") or 0),
                         "ppid": int(item.get("ParentProcessId") or 0),
                         "name": str(item.get("Name") or ""),
                         "cmdline": str(item.get("CommandLine") or "")})
    return [row for row in rows if row["pid"]]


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
    print(f"已写 expected.json：first_token {len(expected['first_token'])}、norm {len(expected['norm'])}、"
          f"verdict {len(expected['verdict'])}、registry {len(expected['registry'])}、"
          f"foreign {len(expected['foreign'])}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
