"""让 **Python** 写一个会话库（给 Go 侧读）—— "Python 写 → Go 读"方向的工具。

用法：python3 make_py_db.py <db 路径> <sequence id>
"""
from __future__ import annotations

import json
import pathlib
import sys

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]
sys.path.insert(0, str(HERE))
sys.path.insert(0, str(ROOT.parent / "python-reference"))   # `_ref`（参考实现已归档）
from _ref import ensure_on_path  # noqa: E402  （找不到会响亮回错，绝不静默）

ensure_on_path()

import _ops  # noqa: E402

from deployfix.core.session import SessionStore  # noqa: E402


def main() -> int:
    db = pathlib.Path(sys.argv[1])
    seq_id = sys.argv[2]
    cases = json.loads((HERE / "cases.json").read_text(encoding="utf-8"))
    case = next(c for c in cases["sequences"] if c["id"] == seq_id)
    store = SessionStore(db)
    _ops.apply_ops(store, case["ops"])
    store._conn.commit()
    store._conn.execute("PRAGMA wal_checkpoint(TRUNCATE)")
    store._conn.close()
    print(f"python-wrote {db} ({seq_id})")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
