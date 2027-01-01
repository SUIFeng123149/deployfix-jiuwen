from __future__ import annotations

import json
import pathlib
import sys

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]
sys.path.insert(0, str(HERE))
sys.path.insert(0, str(HERE.parent))             # golden 根（`_canon` 在那儿）
sys.path.insert(0, str(ROOT.parent / "python-reference"))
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
    payload = {
        "bundle": _ops.canon_bundle(store, case["ops"]),
        "schema": _ops.schema_digest(store._conn),
    }
    store._conn.close()
    print(json.dumps(payload, ensure_ascii=False, sort_keys=True))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
