"""子进程层金标的**参考侧生成器**：跑真实 `src/deployfix/proc.py`，产出 expected.json。

用法（ext4 沙盒里跑，输出写回 D:）：
  python3 testdata/golden/proc/regen.py --out-dir /mnt/d/.new_project/deployfix/testdata/golden/proc
  python3 testdata/golden/proc/regen.py --check --out-dir <同上>
"""
from __future__ import annotations

import argparse
import json
import os
import pathlib
import subprocess
import sys
import tempfile

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]
sys.path.insert(0, str(ROOT.parent / "python-reference"))   # `_ref`（参考实现已归档）
from _ref import ensure_on_path  # noqa: E402  （找不到会响亮回错，绝不静默）

ensure_on_path()

from deployfix import proc as P  # noqa: E402


def raw_bytes(case: dict) -> bytes:
    """派生字节样本：hex 优先，其次 parts（多段拼接），最后 text+encoding。

    派生结果会记进 expected.json（`hex` 字段）—— Go 侧只认那里的 hex，
    所以"两边各写一套派生逻辑"这种漂移不会发生。
    """
    if "hex" in case:
        return bytes.fromhex(case["hex"])
    if "parts" in case:
        return b"".join(p["text"].encode(p["encoding"]) for p in case["parts"])
    return case["text"].encode(case["encoding"])


def run_decode(case: dict) -> dict:
    raw = raw_bytes(case)
    text = P.decode_output(raw)
    return {"hex": raw.hex(), "text": text, "is_str": isinstance(text, str),
            "byte_len": len(raw)}


def run_run(case: dict) -> dict:
    """跑一次 run_text，把结果归类成可跨语言比对的形状。"""
    kwargs: dict = {"timeout": case.get("timeout", 60)}
    if "input_text" in case:
        kwargs["input_text"] = case["input_text"]
    if case.get("check"):
        kwargs["check"] = True
    if "env_probe" in case:
        kwargs["env"] = {**os.environ, "DF_PROC_PROBE": case["env_probe"]}

    tmp_holder = None
    if "cwd_marker" in case:
        tmp_holder = tempfile.TemporaryDirectory(prefix="df-proc-")
        marker = pathlib.Path(tmp_holder.name) / case["cwd_marker"]
        marker.mkdir()
        kwargs["cwd"] = str(marker)

    try:
        done = P.run_text(case["args"], **kwargs)
    except subprocess.TimeoutExpired:
        return {"result": "timeout"}
    except subprocess.CalledProcessError as exc:
        return {"result": "check_error", "returncode": exc.returncode,
                "stdout": P.decode_output(exc.stdout), "stderr": P.decode_output(exc.stderr)}
    finally:
        if tmp_holder is not None:
            tmp_holder.cleanup()
    return {"result": "ok", "returncode": done.returncode,
            "stdout": done.stdout, "stderr": done.stderr}


def build(cases: dict) -> dict:
    return {
        "note": "由 regen.py 从 src/deployfix/proc.py 生成，**不要手改**",
        "fallback_encodings": list(P._FALLBACK_ENCODINGS),
        "create_no_window": P.CREATE_NO_WINDOW,
        "platform": os.name,
        "decode": {c["id"]: run_decode(c) for c in cases["decode_cases"]},
        "run": {c["id"]: run_run(c) for c in cases["run_cases"]},
        "hidden_kwargs": P.hidden_kwargs(),
    }


def render(expected: dict) -> str:
    return json.dumps(expected, ensure_ascii=False, indent=2, sort_keys=True) + "\n"


def artifacts(cases: dict, *, out_dir: pathlib.Path | None = None) -> dict:
    """契约域的全部产物：`{路径: 文本}`（CLI 与守卫测试共用同一条代码路径）。"""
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
    print(f"已写 expected.json：{len(expected['decode'])} 个解码用例、"
          f"{len(expected['run'])} 个 run 用例（平台 {expected['platform']}）")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
