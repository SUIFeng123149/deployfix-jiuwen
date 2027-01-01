from __future__ import annotations

import argparse
import json
import os
import pathlib
import sys
import tempfile

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]
sys.path.insert(0, str(HERE.parent))             # golden 根（`_canon` 在那儿）
sys.path.insert(0, str(ROOT.parent / "python-reference"))
from _ref import ensure_on_path  # noqa: E402  （找不到会响亮回错，绝不静默）

ensure_on_path()

from _canon import canon  # noqa: E402

from deployfix import deployed as _deployed  # noqa: E402
from deployfix import procs as _procs  # noqa: E402

MODULES = {"deployed": _deployed, "procs": _procs}
CLASSES = {"deployed": _deployed.Deployed, "procs": _procs.Proc}


def row_views(kind: str, rows: list) -> list[dict]:
    """读侧的派生语义（只有 deployed 有）：全部启动命令 + 全部已知端口。"""
    if kind != "deployed":
        return []
    return [
        {"start_commands": _deployed.start_commands(row),
         "known_ports": _deployed.known_ports(row)}
        for row in rows
    ]


def load_with_raw(kind: str, raw: str | None, home: pathlib.Path, name: str) -> list:
    path = home / name
    if raw is None:
        if path.exists():
            path.unlink()
    else:
        path.write_text(raw, encoding="utf-8")
    return MODULES[kind].load()


def dump_rows(rows: list, home: pathlib.Path) -> list:
    return [row.to_dict() for row in rows]


def build(cases: dict) -> dict:
    saved_env = os.environ.get("DEPLOYFIX_HOME")
    with tempfile.TemporaryDirectory(prefix="df-reg-") as tmp:
        home = pathlib.Path(tmp)
        try:
            os.environ["DEPLOYFIX_HOME"] = str(home)
            read: dict = {}
            for case in cases["read_cases"]:
                name = f"{case['kind']}.json"
                rows = load_with_raw(case["kind"], case["raw"], home, name)
                read[case["id"]] = {
                    "kind": case["kind"],
                    "rows": dump_rows(rows, home),
                    "views": row_views(case["kind"], rows),
                    "resaved_canon": resave_canon(case["kind"], rows, home, name),
                }

            write: dict = {}
            for case in cases["write_cases"]:
                cls = CLASSES[case["kind"]]
                rows = [cls(**{k: v for k, v in item.items() if k in cls.__dataclass_fields__})
                        for item in case["items"]]
                MODULES[case["kind"]].save(rows)
                reloaded = MODULES[case["kind"]].load()
                write[case["id"]] = {
                    "kind": case["kind"],
                    "rows": dump_rows(reloaded, home),
                    "views": row_views(case["kind"], reloaded),
                    "saved_canon": resave_canon(case["kind"], rows, home,
                                                f"{case['kind']}.json"),
                }
        finally:
            if saved_env is None:
                os.environ.pop("DEPLOYFIX_HOME", None)
            else:
                os.environ["DEPLOYFIX_HOME"] = saved_env

    return {
        "note": "由 regen.py 跑**真实现**（deployed.py / procs.py）生成，**不要手改**",
        "masks": {"value": ["（无）— 用例值全是手写字面量；文件顶层的 updated_at 被去掉"]},
        "read": read,
        "write": write,
    }


def resave_canon(kind: str, rows: list, home: pathlib.Path, name: str) -> str:
    MODULES[kind].save(rows)
    text = (home / name).read_text(encoding="utf-8")
    data = json.loads(text)
    data.pop("updated_at", None)
    return canon(data)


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
    print(f"已写 expected.json：读用例 {len(expected['read'])}、写用例 {len(expected['write'])}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
