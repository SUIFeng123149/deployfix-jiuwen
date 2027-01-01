from __future__ import annotations

import argparse
import json
import pathlib
import sys
import types

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]

M = json

_ALLOWED_MODULES = ("argparse", "json", "pathlib", "sys", "types")

# 出现任何一个都说明"这一层是纯函数"这句话已经不成立了。
_MACHINE_MODULES = ("os", "subprocess", "socket", "shutil", "tempfile", "time", "sqlite3",
                    "urllib", "http", "ssl", "ctypes", "multiprocessing", "threading",
                    "random", "platform", "getpass")

CALLS: list = []


def _reference_float_text(value: float) -> dict:
    return {"repr": repr(value), "dumps": json.dumps(value)}


def _reference_in_object(value: float) -> dict:
    """`in_object`：浮点嵌进对象后的真路径（`Serialize` / `SerializeCompact` 两种分隔符）。"""
    return {
        "spaced": json.dumps({"v": value}, ensure_ascii=False, separators=(", ", ": ")),
        "compact": json.dumps({"v": value}, ensure_ascii=False, separators=(",", ":")),
    }


def _reference_nonfinite(value: float) -> dict:
    return {
        "dumps": json.dumps(value),
        "in_object": json.dumps({"v": value}, ensure_ascii=False, separators=(", ", ": ")),
    }


# ── 自检器 ───────────────────────────────────────────────────────────────────
def _assert_no_machine_face() -> None:
    imported = sorted({value.__name__ for name, value in vars(sys.modules[__name__]).items()
                       if not name.startswith("__") and isinstance(value, types.ModuleType)})
    machine = [name for name in imported if name.split(".")[0] in _MACHINE_MODULES]
    if machine:
        raise AssertionError("本模块 import 了机器模块：" + "、".join(machine)
                             + "（internal/pyjson 是纯函数层，参考侧不许碰机器；"
                               "—— 这也是本域**不新增闸门**的理由，go-lessons 第 176 / 193 条）")
    extra = [name for name in imported if name.split(".")[0] not in _ALLOWED_MODULES]
    if extra:
        raise AssertionError("本模块出现了未放行的模块：" + "、".join(extra)
                             + "（放行清单见 _ALLOWED_MODULES：json 是参考实现本身，"
                               "pathlib 读放行的仓库数据文件，其余是 CLI/类型工具）")
    if CALLS:
        raise AssertionError(f"本域注入面为空，calls 必须是空表，实际 {len(CALLS)} 条")


def _sensitive_values() -> list:
    return []


DISPATCH: dict = {}


def _register(name):
    def wrapper(fn):
        DISPATCH[name] = fn
        return fn
    return wrapper


def _value(case: dict) -> float:
    return float(case["value"])


@_register("float_text")
def _c_float_text(case):
    return _reference_float_text(_value(case))


@_register("in_object")
def _c_in_object(case):
    """浮点嵌进对象后的真路径（两种分隔符各一份）。"""
    return _reference_in_object(_value(case))


@_register("nonfinite_text")
def _c_nonfinite_text(case):
    """非有限值：`NaN` / `Infinity` / `-Infinity`（`allow_nan=True` 的默认字面量）。"""
    return _reference_nonfinite(float(case["literal"]))


@_register("bad_literal")
def _c_bad_literal(case):
    return {"parsed": float(case["literal"])}


def run_case(case: dict) -> dict:
    fn = case["fn"]
    if fn not in DISPATCH:
        raise AssertionError(f"未知 fn：{fn}")
    try:
        result = DISPATCH[fn](case)
    except Exception:
        result = {"error": "<EXC>"}
    calls = list(CALLS)
    CALLS.clear()
    return {"result": result, "calls": calls}


def build(cases: dict) -> dict:
    out = {}
    leaked = []
    forbidden = _sensitive_values()
    for case in cases.get("cases", []):
        row = run_case(case)
        out[case["id"]] = row
        blob = json.dumps(row, ensure_ascii=False)
        leaked.extend(f"{case['id']}:<敏感值 {len(needle)} 字符>"
                      for needle in forbidden if needle in blob)
    _assert_no_machine_face()
    if leaked:
        raise AssertionError("敏感值泄漏进金标：" + "、".join(leaked))
    return {
        "note": "由 regen.py 跑参考实现（标准库 `json.dumps` 的浮点分支 = CPython "
                "`json/encoder.py::floatstr` → `float.__repr__`）生成；"
                "注入面：**没有**（这一层是纯函数，`calls` 恒为空表，且由 "
                "`_assert_no_machine_face()` 从结构上核对本模块没有 import 任何机器模块）。"
                "**一次真子进程、一次真连接、一次真写盘都没有。**"
                "异常分支只冻类名（掩码成 `<EXC>`）。**不要手改**",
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
    print(f"已写 expected.json：cases {len(expected['cases'])} 条（本域无资源表）")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
