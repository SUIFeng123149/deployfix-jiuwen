"""让**真 Python** 读一份 Go 写的登记表，打印规范化 dump（给 Go 侧的金标测试比对）。

用法：
  python3 readback.py --kind deployed --path <deployed.json>
  python3 readback.py --kind procs --path <procs.json>

输出（stdout，单个 JSON 对象）：
  {"rows": [...], "views": [...]}    # rows = load() 后逐行 to_dict()；views = start_commands/known_ports

为什么经"文件路径"而不是直接 import Go 的结构：`deployed.load()`/`procs.load()` 的路径来自
`DEPLOYFIX_HOME`，所以这里把 env 指到目标文件所在目录再调**真实现** —— 与引擎自己读文件走的是
**同一条代码路径**（含容错与字段过滤）。
"""
from __future__ import annotations

import argparse
import json
import os
import pathlib
import sys

ROOT = pathlib.Path(__file__).resolve().parents[3]   # <repo>/testdata/golden/registry/readback.py → <repo>
sys.path.insert(0, str(ROOT.parent / "python-reference"))   # `_ref`（参考实现已归档）
from _ref import ensure_on_path  # noqa: E402  （找不到会响亮回错，绝不静默）

ensure_on_path()

from deployfix import deployed as _deployed  # noqa: E402
from deployfix import procs as _procs  # noqa: E402

MODULES = {"deployed": _deployed, "procs": _procs}


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--kind", choices=sorted(MODULES), required=True)
    ap.add_argument("--path", required=True)
    opts = ap.parse_args()

    path = pathlib.Path(opts.path)
    os.environ["DEPLOYFIX_HOME"] = str(path.parent)
    rows = MODULES[opts.kind].load()

    views = []
    if opts.kind == "deployed":
        views = [{"start_commands": _deployed.start_commands(row),
                  "known_ports": _deployed.known_ports(row)} for row in rows]

    json.dump({"rows": [row.to_dict() for row in rows], "views": views},
              sys.stdout, ensure_ascii=False, sort_keys=True)
    sys.stdout.write("\n")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
