"""store 金标的参考侧生成器：跑真实 `src/deployfix/core/session.py`，产出 expected.json。

用法（ext4 沙盒里跑，输出写回 D:）：
  python3 testdata/golden/store/regen.py --out-dir /mnt/d/.new_project/deployfix/testdata/golden/store
  python3 testdata/golden/store/regen.py --check --out-dir <同上>
"""
from __future__ import annotations

import argparse
import json
import pathlib
import sys
import tempfile

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]
sys.path.insert(0, str(HERE))
sys.path.insert(0, str(HERE.parent))             # golden 根（`_canon` 在那儿）

import _ops  # noqa: E402

from deployfix.core.session import SessionStore  # noqa: E402


def run_sequence(case: dict) -> dict:
    with tempfile.TemporaryDirectory(prefix="df-store-") as tmp:
        db = pathlib.Path(tmp) / "sessions.db"
        store = SessionStore(db)
        _ops.apply_ops(store, case["ops"])
        bundle = _ops.canon_bundle(store, case["ops"])
        schema = _ops.schema_digest(store._conn)
        store._conn.commit()
        store._conn.execute("PRAGMA wal_checkpoint(TRUNCATE)")
        # 重新打开再读一遍：确认"写盘 → 再读"这一路也一致（WAL 里没丢东西）
        store2 = SessionStore(db)
        reopen = _ops.canon_bundle(store2, case["ops"])
        store2._conn.close()
        store._conn.close()
        return {"bundle": bundle, "reopen_bundle": reopen, "schema": schema}


def build(cases: dict) -> dict:
    sequences = {c["id"]: run_sequence(c) for c in cases["sequences"]}
    schema = next(iter(sequences.values()))["schema"] if sequences else {}
    # 所有序列建出来的结构必须一样（同一份 DDL）
    for cid, rec in sequences.items():
        if rec["schema"] != schema:
            raise SystemExit(f"序列 {cid} 建出来的 schema 与首个不同：{rec['schema']}")
    return {
        "note": "由 regen.py 从 src/deployfix/core/session.py 生成，**不要手改**",
        "ts_regex": _ops.TS_RE.pattern,
        "schema": schema,
        "sequence": {cid: {"bundle": rec["bundle"], "reopen_bundle": rec["reopen_bundle"]}
                     for cid, rec in sequences.items()},
        "duration": {c["id"]: SessionStore.duration_text(c["created"], c["updated"])
                     for c in cases["duration_cases"]},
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
    print(f"已写 expected.json：{len(expected['sequence'])} 个操作序列、"
          f"{len(expected['duration'])} 个耗时格式化用例、schema {len(expected['schema'])} 张表")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
