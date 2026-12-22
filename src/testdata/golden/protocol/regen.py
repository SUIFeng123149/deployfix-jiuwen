"""协议金标的**参考侧生成器**：跑真实 `src/deployfix/protocol.py`，把行为写成 expected.json。

用法（仓库根，**在 ext4 沙盒里跑**）：
  python3 testdata/golden/protocol/regen.py --out /mnt/d/.new_project/deployfix/testdata/golden/protocol/expected.json
  python3 testdata/golden/protocol/regen.py --check --out <同上>      # 只比对，不写（守卫用）

> 沙盒是 D: 的副本（`_scratch/ext4.sh`），生成物必须显式写回 D: —— 所以有 `--out`。

纪律：expected.json **不许手改** —— 它是参考实现的输出；参考实现改了它就跟着变，
Go 侧要跟着对齐（差异会被 golden_test.go 抓出来）。
"""
from __future__ import annotations

import argparse
import io
import json
import pathlib
import sys

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]                      # deployfix/
sys.path.insert(0, str(HERE.parent))             # golden 根（`_canon` 在那儿）
sys.path.insert(0, str(ROOT.parent / "python-reference"))   # `_ref`（参考实现已归档）
from _ref import ensure_on_path  # noqa: E402  （找不到会响亮回错，绝不静默）

ensure_on_path()

from _canon import canon  # noqa: E402

from deployfix import protocol as P  # noqa: E402


def _err(exc: BaseException) -> dict:
    return {"result": "error", "error": type(exc).__name__, "prefix": str(exc)[:24]}


def run_decode(case: dict) -> dict:
    try:
        msg = P.loads(case["input"])
    except ValueError as exc:
        return _err(exc)
    return {"result": "ok", "canon": canon(msg)}


def run_construct(case: dict) -> dict:
    fn = case["fn"]
    args = case.get("args", [])
    kwargs = case.get("kwargs", {})
    try:
        if fn == "dumps_error":
            message = P.dumps(*args)          # 名字叫 dumps_error，但参考实现不一定真报错
        else:
            message = P.dumps(getattr(P, fn)(*args, **kwargs))
    except Exception as exc:                  # noqa: BLE001 — 参考实现的实际行为：ValueError/TypeError 都如实记录
        return _err(exc)
    # 构造成功：把**逐字节**的帧（含末尾换行）存下来 —— 这一路要求两侧一模一样
    return {"result": "ok", "frame": message,
            "single_line": "\n" not in message.rstrip("\n"),
            "canon": canon(P.loads(message))}


def run_check_protocol(case: dict) -> dict:
    value = case["value"]
    try:
        P.check_protocol(value)
    except P.UnsupportedProtocol as exc:
        return {"result": "error", "error": "UnsupportedProtocol",
                "required_canon": canon(exc.required), "supported": exc.supported,
                "code": exc.code}
    return {"result": "ok"}


def run_kind_of(case: dict) -> dict:
    return {"kinds": {str(c): P.ErrorCode.kind_of(c) for c in case["codes"]}}


def run_read_message(case: dict) -> dict:
    stream = io.StringIO(case["input"])
    try:
        msg = P.read_message(stream)
    except ValueError as exc:
        return _err(exc)
    if msg is None:
        return {"result": "eof"}
    return {"result": "ok", "canon": canon(msg)}


def build_expected(cases: dict) -> dict:
    """跑参考实现，产出 expected.json 的内容（供 CLI 与守卫测试共用）。"""
    expected: dict = {
        "note": "由 regen.py 从 src/deployfix/protocol.py 生成，**不要手改**",
        "protocol_version": cases["protocol_version"],
        "max_line_bytes": P.MAX_LINE_BYTES,
        "error_codes": {
            name: getattr(P.ErrorCode, name)
            for name in ("PARSE", "INVALID_REQUEST", "METHOD_NOT_FOUND", "INVALID_PARAMS",
                         "INTERNAL", "AUTH", "NOT_FOUND", "STATE", "UNSUPPORTED_PROTOCOL")
        },
        "decode": {}, "construct": {}, "check_protocol": {}, "kind_of": {}, "read_message": {},
    }
    for c in cases["decode_cases"]:
        expected["decode"][c["id"]] = run_decode(c)
    for c in cases["construct_cases"]:
        expected["construct"][c["id"]] = run_construct(c)
    for c in cases["check_protocol_cases"]:
        expected["check_protocol"][c["id"]] = run_check_protocol(c)
    for c in cases["kind_of_cases"]:
        expected["kind_of"][c["id"]] = run_kind_of(c)
    for c in cases["read_message_cases"]:
        expected["read_message"][c["id"]] = run_read_message(c)
    return expected


def render(expected: dict) -> str:
    """expected.json 的最终文本（排序键 + 2 空格缩进 + 末尾换行）。"""
    return json.dumps(expected, ensure_ascii=False, indent=2, sort_keys=True) + "\n"


def artifacts(cases: dict) -> dict:
    """契约域的全部产物：`{路径: 文本}`（CLI 与守卫测试共用同一条代码路径）。"""
    return {HERE / "expected.json": render(build_expected(cases))}


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--out", default=str(HERE / "expected.json"),
                    help="expected.json 的落点（沙盒里跑时显式指回 D:）")
    ap.add_argument("--check", action="store_true", help="只比对，不写")
    opts = ap.parse_args()

    cases = json.loads((HERE / "cases.json").read_text(encoding="utf-8"))
    expected = build_expected(cases)
    text = render(expected)
    out = pathlib.Path(opts.out)
    if opts.check:
        if out.exists() and out.read_text(encoding="utf-8") == text:
            print(f"{out} 与参考实现一致")
            return 0
        print(f"{out} 与参考实现不一致（跑 regen.py 重新生成）", file=sys.stderr)
        return 1
    out.write_text(text, encoding="utf-8")
    n = sum(len(expected[k]) for k in ("decode", "construct", "check_protocol", "kind_of", "read_message"))
    print(f"已写 {out}：{n} 个用例")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
