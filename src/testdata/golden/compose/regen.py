from __future__ import annotations

import argparse
import contextlib
import json
import pathlib
import subprocess
import sys
import time

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]
sys.path.insert(0, str(ROOT.parent / "python-reference"))
from _ref import ensure_on_path  # noqa: E402  （找不到会响亮回错，绝不静默）

ensure_on_path()

from deployfix.services import compose as CP  # noqa: E402

CALLS: list = []
WHICH: dict = {}
RUN: dict = {}
RUN_RAISE: dict = {}
RUN_DEFAULT: dict = {}
CLOCK = 1000.0
REAL_MONOTONIC = time.monotonic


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


def fake_which(name):
    CALLS.append({"which": str(name)})
    return WHICH.get(str(name))


def _record_run(argv, timeout):
    """记一笔 `run` 调用并回答用例声明的 `(rc, out)`（异常分支在这里抛）。"""
    key = " ".join(str(item) for item in argv)
    CALLS.append({"run": [str(item) for item in argv],
                  "timeout": int(timeout if timeout is not None else 0)})
    if RUN_RAISE.get(key) == "timeout":
        raise subprocess.TimeoutExpired(cmd=list(argv), timeout=timeout)
    if RUN_RAISE.get(key) == "oserror":
        raise OSError("runner 起不来（金标里冻结的异常分支）")
    spec = RUN.get(key) or RUN_DEFAULT or {"rc": 1, "out": ""}
    return int(spec.get("rc") or 0), str(spec.get("out") or "")


def fake_run_text(argv, timeout=None, **kwargs):
    code, out = _record_run(argv, timeout)
    return _FakeCompleted(rc=code, out=out)


def fake_runner(argv, timeout=None):
    """假 `runner`（`probe_compose(runner=…)` 那条路）：回 `(rc, out)` 元组。"""
    return _record_run(argv, timeout)


class _FakeCompleted:
    """`subprocess.CompletedProcess` 的子集（`_run` 只读 returncode / stdout / stderr）。"""

    def __init__(self, *, rc: int, out: str) -> None:
        self.returncode = rc
        self.stdout = out
        self.stderr = ""


def fake_monotonic():
    return CLOCK


def _snapshot() -> dict:
    return {
        "which": CP.shutil.which,
        "run_text": CP.run_text,
        "monotonic": time.monotonic,
        "cache": dict(CP._cache),
    }


ORIGINALS = _snapshot()


@contextlib.contextmanager
def injected(case: dict):
    global WHICH, RUN, RUN_RAISE, RUN_DEFAULT, CLOCK
    saved = _snapshot()
    WHICH = {str(k): str(v) for k, v in (case.get("which") or {}).items()}
    RUN = {str(k): dict(v) for k, v in (case.get("run") or {}).items()}
    RUN_RAISE = {str(k): str(v) for k, v in (case.get("run_raise") or {}).items()}
    RUN_DEFAULT = dict(case.get("run_default") or {})
    CLOCK = float(case.get("clock") or 1000.0)
    CP.shutil.which = fake_which
    CP.run_text = fake_run_text
    time.monotonic = fake_monotonic
    CP.invalidate_cache()
    try:
        yield
    finally:
        CP.shutil.which = saved["which"]
        CP.run_text = saved["run_text"]
        time.monotonic = saved["monotonic"]
        CP._cache.update(saved["cache"])
        WHICH = {}
        RUN = {}
        RUN_RAISE = {}
        RUN_DEFAULT = {}
        CLOCK = 1000.0
        CALLS.clear()


def _assert_restored() -> None:
    now = _snapshot()
    leaked = [name for name, value in ORIGINALS.items() if now[name] != value]
    if WHICH or RUN or RUN_RAISE or RUN_DEFAULT:
        leaked.append("case 输入表")
    if CLOCK != 1000.0:
        leaked.append("CLOCK")
    if leaked:
        raise AssertionError("regen 没有还原这些模块级名字：" + "、".join(leaked))


def _probe_kwargs(case: dict) -> dict:
    kwargs: dict = {"timeout": int(case.get("timeout") or 20),
                    "use_cache": bool(case.get("use_cache"))}
    if case.get("use_runner_param"):
        kwargs["runner"] = fake_runner
    return kwargs


def _probe_result(probe) -> dict:
    data = probe.to_dict()
    return {"probe": jsonable(data), "keys": list(data.keys()), "ok": bool(probe.ok)}


def dispatch(case: dict):
    fn = case["fn"]
    if fn == "probe_compose":
        return _probe_result(CP.probe_compose(**_probe_kwargs(case)))
    if fn == "resolve_compose":
        return jsonable(CP.resolve_compose(config=case.get("config")))
    if fn == "compose_reason":
        return CP.compose_reason()
    if fn == "with_file":
        return jsonable(CP.with_file([str(item) for item in case.get("base") or []],
                                     case.get("compose_file")))
    if fn == "parse_version":
        return CP._parse_version(str(case.get("output") or ""))
    if fn == "candidates":
        return jsonable([[label, list(cmd)] for label, cmd in CP._candidates()])
    if fn == "cache_scenario":
        return _cache_scenario(case)
    raise AssertionError(f"未知 fn：{fn}")


def _cache_scenario(case: dict) -> list:
    global CLOCK
    out: list = []
    for step in case.get("steps") or []:
        op = str(step.get("op"))
        if op == "resolve":
            out.append(jsonable(CP.resolve_compose()))
        elif op == "probe":
            out.append(_probe_result(CP.probe_compose(**_probe_kwargs(step))))
        elif op == "reason":
            out.append(CP.compose_reason())
        elif op == "invalidate":
            CP.invalidate_cache()
            out.append(None)
        elif op == "advance":
            CLOCK += float(step.get("seconds") or 0)
            out.append(None)
        else:
            raise AssertionError(f"未知 step：{op}")
    return out


def run_case(case: dict) -> dict:
    CALLS.clear()
    with injected(case):
        result = dispatch(case)
        calls = jsonable([dict(item) for item in CALLS])
    CALLS.clear()
    return {"result": jsonable(result), "calls": calls}


def build(cases: dict) -> dict:
    out = {"cases": {case["id"]: run_case(case) for case in cases.get("cases", [])}}
    out["constants"] = {
        "DEFAULT_COMPOSE": list(CP.DEFAULT_COMPOSE),
        "CACHE_TTL_S": float(CP._CACHE_TTL_S),
        "CANDIDATES": jsonable([[label, list(cmd)] for label, cmd in CP._candidates()]),
    }
    _assert_restored()
    return {
        "note": "由 regen.py 跑参考实现（`services/compose.py`）生成；假 shutil.which / 假 "
                "proc.run_text（argv 与 timeout 逐字进 calls）/ 假 time.monotonic / 每例清空 "
                "`_cache`。**不起真子进程、不出网**。生产闸门（DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS）"
                "不进本域契约。**不要手改**",
        **out,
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
