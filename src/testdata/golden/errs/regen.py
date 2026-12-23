"""错误归一化/签名金标的参考侧生成器（python: src/deployfix/errors/）。

用法（ext4 沙盒里跑，输出写回 D:）：
  python3 testdata/golden/errs/regen.py --out-dir /mnt/d/.new_project/deployfix/testdata/golden/errs
  python3 testdata/golden/errs/regen.py --check --out-dir <同上>
"""
from __future__ import annotations

import argparse
import json
import pathlib
import sys

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]
sys.path.insert(0, str(HERE.parent))             # golden 根（`_canon` 在那儿）
sys.path.insert(0, str(ROOT.parent / "python-reference"))   # `_ref`（参考实现已归档）
from _ref import ensure_on_path  # noqa: E402  （找不到会响亮回错，绝不静默）

ensure_on_path()

from _canon import canon  # noqa: E402

from deployfix.errors.normalizer import find_error_lines, normalize  # noqa: E402
from deployfix.errors.signature import extract_signature  # noqa: E402


def case_text(case: dict) -> str:
    """用例文本：直接给 `text`，或用 `text_prefix` + `repeat_char`×`repeat_times` 生成
    （避免在 JSON 里写几百字的字面量）。"""
    if "text" in case:
        return case["text"]
    return case.get("text_prefix", "") + case["repeat_char"] * case["repeat_times"]


def run_normalize(case: dict) -> dict:
    return {"text": normalize(case_text(case))}


def run_error_lines(case: dict) -> dict:
    return {"lines": find_error_lines(case_text(case), limit=case.get("limit", 5))}


def run_signature(case: dict) -> dict:
    sig = extract_signature(case_text(case))
    return {
        "sig_hash": sig.sig_hash,
        "kind": sig.kind,
        "normalized_text": sig.normalized_text,
        "structured": sig.structured,
        "structured_canon": canon(sig.structured),
        "raw_text": sig.raw_text,
    }


def build(cases: dict) -> dict:
    return {
        "note": "由 regen.py 从 src/deployfix/errors/{normalizer,signature}.py 生成，**不要手改**",
        "normalize": {c["id"]: run_normalize(c) for c in cases["normalize_cases"]},
        "error_lines": {c["id"]: run_error_lines(c) for c in cases["error_lines_cases"]},
        "signature": {c["id"]: run_signature(c) for c in cases["signature_cases"]},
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
    print(f"已写 expected.json：normalize {len(expected['normalize'])}、"
          f"error_lines {len(expected['error_lines'])}、signature {len(expected['signature'])}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
