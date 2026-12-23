r"""YAML 解析面（`PyYAML yaml.safe_load` 的语义）金标的参考侧生成器。

用法（ext4 沙盒里跑，输出写回 D:）：

    python3 testdata/golden/yaml/regen.py --out-dir /mnt/d/.new_project/deployfix/testdata/golden/yaml

**这一域的"参考实现"就是 PyYAML 本身**（与别的域不同：别的域跑 `src/deployfix/...`，
本域跑 `yaml.safe_load`）—— 因为参考实现的三条链都直接调它：

| 参考实现的调用点 | 用途 |
|---|---|
| `intake/deploy_detect.derive_health_targets` | compose 的 `services` → 健康目标（`ports`/`expose`/`healthcheck`） |
| `intake/k8s_parse.parse_workloads` / `read_ns_override` | k8s/helm 清单的工作负载名与命名空间 |
| `intake/scaffold.generate_with_llm` | LLM 生成的 compose 文本 |

Go 侧对位的包是 `internal/pyyaml`（唯一入口 `SafeLoad`）。

**期望值的形状**：每条用例的结果是那棵值的**形状树**（`shape()`）—— 类型 + 值 + 键序
三件事一次说清。为什么不用 JSON 值直接比：`pyjson.CanonicalString` 会按 key 排序、
按值归一数字（`1` 与 `1.0` 都成 `1`），于是"类型"与"顺序"两类判据在金标里是隐形的
（docs §10.4 第 107 条的同族）。形状树把它们显式化：

    ["none"] / ["bool", "true"] / ["int", "90"] / ["float", "1.0"] / ["str", "yes"]
    ["list", …] / ["dict", ["k", …], ["k2", …]]   ← dict 按**声明序**展开

**注入面：无**。本域一次机器都不读（纯文本 → 值），所以 `calls` 恒为空
（这不是"忘了记"，而是没有可记的读）。`_assert_restored()` 的自检内容因此是"本域
**没有**碰过 PyYAML 的任何表"（真 PyYAML 就是被测面，改它等于改参考实现）。

**报错只冻类名**（掩码成 `<EXC>`，不带正文）：三条调用链**都把解析异常吞掉**
（`derive_health_targets` 回到空表、`k8s_parse` 跳过这一份、`generate_with_llm` 回 `None`），
而 PyYAML 的报错正文（行列号 + `unicode string` 措辞）是 CPython 实现细节 ——
冻它只会把噪声写成契约。**"会不会抛"才是契约**（那是"这一份清单算不算数"的判据）。

**登记在案的差异**（见 `allowed_differences.json` 与 docs §12.17）：
`!!timestamp`（PyYAML → `datetime`）、`!!binary`（PyYAML → `bytes`）、
`!!set` / `!!omap` / `!!pairs`（PyYAML → Python 专有对象、Go 侧报错）、
非法日期（PyYAML 的 `datetime.date()` 抛 ValueError）、
`1` 与 `true` 在 Python dict 里是同一个键（Go 侧按 `str(key)` 分开存）。
"""
from __future__ import annotations

import argparse
import datetime
import json
import pathlib
import sys

import yaml

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]
sys.path.insert(0, str(ROOT.parent / "python-reference"))   # `_ref`（参考实现已归档）
from _ref import ensure_on_path  # noqa: E402  （找不到会响亮回错，绝不静默）

ensure_on_path()

# 收尾自检要用的"原装身份"（本域**不注入任何东西**，所以自检的是"没被改过"）。
_ORIGINALS = {
    "safe_load": yaml.safe_load,
    "SafeLoader": yaml.SafeLoader,
    "Resolver": yaml.resolver.Resolver,
    "resolver_table": dict(yaml.resolver.Resolver.yaml_implicit_resolvers),
    "bool_values": dict(yaml.constructor.SafeConstructor.bool_values),
    "construct_mapping": yaml.constructor.SafeConstructor.construct_mapping,
    "flatten_mapping": yaml.constructor.SafeConstructor.flatten_mapping,
}

TAG_PREFIX = "tag:yaml.org,2002:"


def shape(value):
    """把一个 Python 值折成"形状树"（与 Go 侧 `pyyaml.ShapeOf` 一一对应）。"""
    if value is None:
        return ["none"]
    if isinstance(value, bool):                      # **必须在 int 之前**（bool 是 int 的子类）
        return ["bool", "true" if value else "false"]
    if isinstance(value, int):
        return ["int", str(value)]
    if isinstance(value, float):
        return ["float", repr(value)]
    if isinstance(value, str):
        return ["str", value]
    if isinstance(value, bytes):
        return ["bytes", value.hex()]
    if isinstance(value, (datetime.date, datetime.datetime)):
        return ["date", value.isoformat()]
    if isinstance(value, (set, frozenset)):
        return ["set", *sorted(shape(item) for item in value)]
    if isinstance(value, (list, tuple)):
        return ["list", *[shape(item) for item in value]]
    if isinstance(value, dict):
        return ["dict", *[[str(key), shape(item)] for key, item in value.items()]]
    raise AssertionError(f"shape() 不认识的类型：{type(value).__name__}")


def error_shape(exc: BaseException) -> dict:
    """异常分支：**只冻类名**（掩码成 `<EXC>`），不冻正文（见文件头）。"""
    return {"error": "<EXC>"}


def dispatch(case: dict) -> object:
    text = str(case.get("text") or "")
    try:
        return shape(yaml.safe_load(text))
    except Exception as exc:                          # noqa: BLE001 —— 冻结"会不会抛"
        return error_shape(exc)


def constants() -> dict:
    """照抄 PyYAML 的常量表（Go 侧 `pyyaml.Constants()` 逐条对账）。"""
    return {
        "TAG_PREFIX": TAG_PREFIX,
        "IMPLICIT_PATTERNS": dict(_implicit_patterns()),
        "BOOL_WORDS": [[word, bool(flag)]
                       for word, flag in yaml.constructor.SafeConstructor.bool_values.items()],
    }


def _implicit_patterns() -> dict:
    """PyYAML 的隐式解析器表：短标签 → 正则**归一后的原文**。

    PyYAML 的正则是 `re.X` 多行写法（模式里的空白被正则忽略），而 `[ \\t]` 这类
    **字符类里的空格是语义**。所以不能无脑 `"".join(split())` —— 按**字符类深度**
    归一是唯一同时保住"无意义空白被丢掉"与"类内空格留住"的做法（Go 侧的常量表是
    单行写法，两侧就此逐字节可比）。
    """
    found: dict[str, str] = {}
    for resolvers in yaml.resolver.Resolver.yaml_implicit_resolvers.values():
        for tag, regexp in resolvers:
            short = tag[len(TAG_PREFIX):] if tag.startswith(TAG_PREFIX) else tag
            found.setdefault(short, _collapse(regexp.pattern))
    return found


def _collapse(pattern: str) -> str:
    """丢掉字符类外的一切空白（字符类内原样保留 —— 那里的空格是语义）。"""
    out: list[str] = []
    depth = 0
    escaped = False
    for char in pattern:
        if escaped:
            out.append(char)
            escaped = False
            continue
        if char == "\\":
            out.append(char)
            escaped = True
            continue
        if char == "[":
            depth += 1
        elif char == "]":
            depth = max(0, depth - 1)
        if char.isspace() and depth == 0:
            continue
        out.append(char)
    return "".join(out)


def run_case(case: dict) -> dict:
    return {"result": dispatch(case), "calls": []}


def build(cases: dict) -> dict:
    out = {"cases": {case["id"]: run_case(case) for case in cases.get("cases", [])}}
    out["constants"] = constants()
    _assert_restored()
    return {
        "note": "由 regen.py 跑**真 PyYAML** 生成（本域不读机器：没有文件系统 / 子进程 / 网络 / 时钟，"
                "`calls` 恒为空）。期望值是形状树（类型 + 值 + 键序）。**不要手改**",
        **out,
    }


def _assert_restored() -> None:
    """收尾自检：本域**没有**碰过 PyYAML 的任何表/函数（真 PyYAML 就是被测面）。"""
    leaked = []
    if yaml.safe_load is not _ORIGINALS["safe_load"]:
        leaked.append("yaml.safe_load")
    if yaml.SafeLoader is not _ORIGINALS["SafeLoader"]:
        leaked.append("yaml.SafeLoader")
    if yaml.resolver.Resolver is not _ORIGINALS["Resolver"]:
        leaked.append("Resolver")
    if dict(yaml.resolver.Resolver.yaml_implicit_resolvers) != _ORIGINALS["resolver_table"]:
        leaked.append("yaml_implicit_resolvers")
    if dict(yaml.constructor.SafeConstructor.bool_values) != _ORIGINALS["bool_values"]:
        leaked.append("bool_values")
    if yaml.constructor.SafeConstructor.construct_mapping is not _ORIGINALS["construct_mapping"]:
        leaked.append("construct_mapping")
    if yaml.constructor.SafeConstructor.flatten_mapping is not _ORIGINALS["flatten_mapping"]:
        leaked.append("flatten_mapping")
    if leaked:
        raise AssertionError("regen 改动了参考实现（PyYAML）的这些表/函数：" + "、".join(leaked))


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
