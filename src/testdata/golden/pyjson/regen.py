r"""`pyjson/*` 金标的参考侧生成器（P3 第七块）。

用法（**在 ext4 沙盒里跑**，输出写回 D: 权威副本）：

    # 一致性检查（内循环最常用 —— 走 inner.sh；别手敲 uv run：那会去校验/同步依赖）
    bash /mnt/d/.new_project/_scratch/inner.sh regen pyjson

    # 重新生成（改完 cases.json 或参考实现之后）
    bash /mnt/d/.new_project/_scratch/inner.sh regen pyjson \
        --out-dir /mnt/d/.new_project/deployfix/testdata/golden/pyjson

Go 侧对位的包是 `internal/pyjson`：守卫在 `assembly_test.go`，重放在 `golden_test.go`。

**这一层冻的是什么**（判据 | 参考实现 | 冻住的是）：

| 判据 | 参考实现 | 冻住的是 |
|---|---|---|
| `float_text` | `float.__repr__` + `json.dumps(float)` | 有限 float → 文本的**每一个字节**：最短往返数字串、定点/指数的**阈值**（`1e15`/`1e16`、`1e-4`/`1e-5` 两侧）、指数写法（`e+16` / `e-05` / `e+308`）、整数取值补 `.0`、`-0.0`、非规格化极小值 |
| `in_object` | `json.dumps({...}, separators=…)` | 浮点**嵌进对象**之后的那条真路径（`Serialize` 的 `(", ", ": ")` 与 `SerializeCompact` 的 `(",", ":")`） |
| `nonfinite_text` | `json.dumps` 的 `NaN` / `Infinity` / `-Infinity` | 非有限值的字面量（**不是** `repr()` 的小写 `nan`/`inf` —— 两层契约不同，见 ④） |
| `bad_literal` | `float("not-a-float")` 抛 `ValueError` | 垃圾输入**响亮报错**（掩码成 `<EXC>`），不许静默给 0 |

**注入面：没有。** 这一层是纯函数（不读机器 / 不写机器 / 不起子进程 / 不出网 / 不读时钟），
所以**一个假件都没有** —— `calls` 恒为空表，`_assert_no_machine_face()` 从**结构上**守住这句话
（本模块的全局命名空间里只许出现 `_ALLOWED_MODULES` 那几个模块）。
这不是"漏了写假件"：`go-lessons.md` 第 176 / 193 条 —— **没有原语可挂的闸门不许造**；
这里的同义句是"没有原语可挂的假件"。

**唯一放行的文件面**：读本域的用例文件 `cases.json`（仓库数据文件；本模块只读这一个路径）。

**异常分支只冻类名**（掩码成 `<EXC>`，不带正文）：Go 的 `error` 文本本来就不该逐字对齐
Python 的异常形状；金标冻的是"这一条会**响亮报错**，而不是静默返回一个成功值"。

**为什么没有掩码**：本域没有任何机器值（连 home 都不进结果）⇒ 掩码没有可掩之物，
"掩码坏了"与"没有敏感值"在本域**必然**长得一样，留着它是自欺。取而代之的是结构自检器
（`_assert_no_machine_face`）与真机验收 ④ 的泄漏自查（已提交金标里不许出现跑那台机器的
home / 用户名 / 主机名）。
"""
from __future__ import annotations

import argparse
import json
import pathlib
import sys
import types

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]  # testdata/golden/<域>/regen.py → deployfix/

# ── 参考实现（**逐文件 import**，不许 `import deployfix`）──────────────────────
# 这一域的参考实现**不是** deployfix 里的某个 .py，而是标准库 `json.dumps` 的浮点分支：
# CPython `json/encoder.py::floatstr` —— 有限值委托给 `float.__repr__`（= `Python/pystrtod.c`
# 的 `format_float_short(..., 'r', ...)`），非有限值写 `NaN` / `Infinity` / `-Infinity`。
M = json

# 本模块**自己**只许出现的模块（自检器逐字核对；见 `_assert_no_machine_face`）。
_ALLOWED_MODULES = ("argparse", "json", "pathlib", "sys", "types")

# 出现任何一个都说明"这一层是纯函数"这句话已经不成立了。
_MACHINE_MODULES = ("os", "subprocess", "socket", "shutil", "tempfile", "time", "sqlite3",
                    "urllib", "http", "ssl", "ctypes", "multiprocessing", "threading",
                    "random", "platform", "getpass")

# 这一域**没有注入面** ⇒ 记账表恒空（`run_case` 每条用例都断言它为空）。
CALLS: list = []


# ── 参考实现的两条口径（逐字照抄 CPython 的行为，别"顺手统一")──────────────────
def _reference_float_text(value: float) -> dict:
    """`float_text`：`repr(float)` 与 `json.dumps(float)` 两条**用户可见**的文本。

    有限值两者必然相同（`json.dumps` 就是委托给 `float.__repr__`）；这一条同时冻住
    "pyjson.FormatFloat 服务的是哪一层"。
    """
    return {"repr": repr(value), "dumps": json.dumps(value)}


def _reference_in_object(value: float) -> dict:
    """`in_object`：浮点嵌进对象后的真路径（`Serialize` / `SerializeCompact` 两种分隔符）。"""
    return {
        "spaced": json.dumps({"v": value}, ensure_ascii=False, separators=(", ", ": ")),
        "compact": json.dumps({"v": value}, ensure_ascii=False, separators=(",", ":")),
    }


def _reference_nonfinite(value: float) -> dict:
    """`nonfinite_text`：非有限值走 `json.dumps` 的**字面量**（`allow_nan=True` 的默认）。

    **不是** `repr()` 的 `'nan'` / `'inf'` —— 那两层契约不同：
    `repr(float('nan')) == 'nan'`，而 `json.dumps(float('nan')) == 'NaN'`。
    本层实现的是后者（`Serialize` / `Indent` 等价于 `json.dumps`）。
    """
    return {
        "dumps": json.dumps(value),
        "in_object": json.dumps({"v": value}, ensure_ascii=False, separators=(", ", ": ")),
    }


# ── 自检器 ───────────────────────────────────────────────────────────────────
def _assert_no_machine_face() -> None:
    """**结构上**守住"本层是纯函数"（不是口号，是逐字核对）。

    判据：本模块全局命名空间里出现的模块对象只能是 `_ALLOWED_MODULES`；
    任何一个 `_MACHINE_MODULES` 出现 ⇒ 当场抛（"零机器面"这句话就不成立了，
    而它正是本域**不新增闸门**的理由 —— go-lessons 第 176 / 193 条）。

    另外 `CALLS` 必须为空：没有假件 ⇒ 没有任何一次"被记账的机器访问"。
    """
    # `__builtins__` 是解释器自己塞进来的（名字以 `__` 开头）—— 只看本模块**自己**绑定的名字。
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
    """**空表**：本域没有任何机器值可泄漏（连 home 都不进结果）。

    也就是说：这一域**不做掩码**（掩码没有可掩之物，"掩码坏了"与"没有敏感值"必然长得一样
    ⇒ 留着它是自欺）。真正的泄漏防线在两条**不在这份文件里**的地方：

    ① 结构自检器 `_assert_no_machine_face()` —— 本模块一次机器读数都没有（没有渠道）；
    ② 真机验收 `acceptance/37` 的 ④ —— 在**真机**上用那台机器的 home / 用户名 / 主机名
       扫已提交的 `expected.json`（那是唯一知道"这台机器是什么"的地方）。
    """
    return []


# ── 逐条用例（`fn` 分派：cases.json 的 `fn` 与下面 _register 的名字**一一对应**）──
DISPATCH: dict = {}


def _register(name):
    def wrapper(fn):
        DISPATCH[name] = fn
        return fn
    return wrapper


def _value(case: dict) -> float:
    """用例真值：JSON number → float。

    **显式 `float()`**：这一层冻的是"float → 文本"，不是"JSON 数字的类型"
    （`2` 与 `2.0` 在 JSON 里是两种形状，在 Python 里分别是 int/float）——
    用例里一律当 float 喂进去（`go-lessons.md` 第 158 条的"入径形状"问句）。
    """
    return float(case["value"])


@_register("float_text")
def _c_float_text(case):
    """有限 float → `repr` / `json.dumps` 两条文本（阈值 / 指数 / 最短表示 / `.0` / `-0.0`）。"""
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
    """垃圾输入：参考实现抛 `ValueError`（`run_case` 把它掩码成 `<EXC>`）。"""
    return {"parsed": float(case["literal"])}


def run_case(case: dict) -> dict:
    fn = case["fn"]
    if fn not in DISPATCH:
        raise AssertionError(f"未知 fn：{fn}")
    try:
        result = DISPATCH[fn](case)
    except Exception:  # noqa: BLE001 —— 异常分支**只冻类名**（见文件头）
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
