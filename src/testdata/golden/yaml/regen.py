from __future__ import annotations

import argparse
import datetime
import json
import pathlib
import sys

import yaml

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]
sys.path.insert(0, str(ROOT.parent / "python-reference"))
from _ref import ensure_on_path  # noqa: E402  （找不到会响亮回错，绝不静默）

ensure_on_path()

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
    if isinstance(value, bool):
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
    return {"error": "<EXC>"}


def dispatch(case: dict) -> object:
    text = str(case.get("text") or "")
    try:
        return shape(yaml.safe_load(text))
    except Exception as exc:
        return error_shape(exc)


def constants() -> dict:
    return {
        "TAG_PREFIX": TAG_PREFIX,
        "IMPLICIT_PATTERNS": dict(_implicit_patterns()),
        "BOOL_WORDS": [[word, bool(flag)]
                       for word, flag in yaml.constructor.SafeConstructor.bool_values.items()],
    }


def _implicit_patterns() -> dict:
    found: dict[str, str] = {}
    for resolvers in yaml.resolver.Resolver.yaml_implicit_resolvers.values():
        for tag, regexp in resolvers:
            short = tag[len(TAG_PREFIX):] if tag.startswith(TAG_PREFIX) else tag
            found.setdefault(short, _collapse(regexp.pattern))
    return found


def _collapse(pattern: str) -> str:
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
