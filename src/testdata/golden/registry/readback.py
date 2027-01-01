from __future__ import annotations

import argparse
import json
import os
import pathlib
import sys

ROOT = pathlib.Path(__file__).resolve().parents[3]
sys.path.insert(0, str(ROOT.parent / "python-reference"))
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
