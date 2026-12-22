r"""compose 命令解析面（`services/compose.py`）金标的参考侧生成器。

用法（ext4 沙盒里跑，输出写回 D:）：

    python3 testdata/golden/compose/regen.py --out-dir /mnt/d/.new_project/deployfix/testdata/golden/compose

Go 侧对位的包是 `internal/compose`（入口 `Deps.ResolveCompose`）。

**这一层会真起子进程**（`docker compose version` / `docker-compose version` / …），
所以参考侧把它们全换成假件：假 `shutil.which`、假 `proc.run_text`（**argv 与 timeout 逐字进
`calls`**）、假 `time.monotonic`（TTL 缓存要能把"过期重探"冻进契约）、假 `_cache`（每个用例
开跑前清空）。**一次真子进程、一次真出网都没有。**

**生产闸门不进本域契约**：Go 侧 `internal/compose` 的生产原语挂
`DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS`（默认关着），而金标重放走的是**注入的假件**
（= "开着时走真原语（假件）"那一档）；"闸门关着时一个进程都不起"由
`internal/compose` 的单测与真机验收单独钉（`ProbeCalls()==0`）。

**四条纪律**：

1. **`calls` 是"读了哪些机器"的清单**：`which(name)` 每次问都记一笔（参考实现的 `_run`
   第一条就是它）；`run(argv, timeout)` 记 argv 与**整数秒**超时。
2. **`which` 落空 → 不跑命令**（参考实现：`if shutil.which(argv[0]) is None: return -1, ""`）——
   这条顺序也是契约（少问一次 which、多跑一条命令都会红）。
3. **缓存是模块级状态**：每个用例开跑前 `invalidate_cache()`，收尾 `finally` 里还原
   `_cache` / `time.monotonic` / `shutil.which` / `run_text` + `_assert_restored()` 自检。
4. **报错不冻正文**：参考实现的 `_run` 把 OSError / TimeoutExpired 折成 `(-1, "")`，
   异常正文**进不了任何结果**；所以本域没有 `<EXC>` 掩码，只有"折没折进去"。
"""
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
sys.path.insert(0, str(ROOT.parent / "python-reference"))   # `_ref`（参考实现已归档）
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
    """假 `proc.run_text`（`_run` 那条路）：回 `CompletedProcess` 子集。

    注意参考实现的两种调法：`_run` 走 `run_text(argv, timeout=timeout)` 且**读属性**
    （`proc.returncode` / `proc.stdout`），而注入的 `runner` 是**位置**调用且**要求元组**
    （`probe_compose` 里 `rc, out = run(probe, timeout)`）—— 所以这里有两个假件。
    """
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
    """把"读这台机器"的输入全换掉，**finally 里逐项还原**（docs §11.1 / §10.4 第 47 条）。"""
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
    """收尾自检：**四个模块级名字 + 缓存**必须都回到开跑前的身份。"""
    now = _snapshot()
    leaked = [name for name, value in ORIGINALS.items() if now[name] != value]
    if WHICH or RUN or RUN_RAISE or RUN_DEFAULT:
        leaked.append("case 输入表")
    if CLOCK != 1000.0:
        leaked.append("CLOCK")
    if leaked:
        raise AssertionError("regen 没有还原这些模块级名字：" + "、".join(leaked))


# ── 逐条用例 ─────────────────────────────────────────────────────────────────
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
    """一串操作（resolve / probe / reason / advance / invalidate）→ 每步的结果。"""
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
