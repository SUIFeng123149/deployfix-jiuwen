"""核心数据模型金标的参考侧生成器（python: src/deployfix/models.py）。

用法（ext4 沙盒里跑，输出写回 D:）：
  python3 testdata/golden/models/regen.py --out-dir /mnt/d/.new_project/deployfix/testdata/golden/models
  python3 testdata/golden/models/regen.py --check --out-dir <同上>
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
from pydantic import ValidationError  # noqa: E402

from deployfix import models as M  # noqa: E402

MODELS = {
    "HealthTarget": M.HealthTarget,
    "ProjectProfile": M.ProjectProfile,
    "EnvFingerprint": M.EnvFingerprint,
}
# "ProfileInput" 不是真模型：这个用例专门验"缺 root 要报错"，用 ProjectProfile 跑
ALIASES = {"ProfileInput": "ProjectProfile"}


def field_list(model) -> list[dict]:
    out = []
    for name, info in model.model_fields.items():
        if info.is_required():
            rendered = "<required>"
        elif getattr(info, "default_factory", None) is not None:
            # 可变默认走工厂（空容器）→ 具体值由 validate 组的 dump 覆盖
            rendered = "<factory>"
        elif repr(info.default) == "PydanticUndefined":
            rendered = "<undefined>"
        else:
            rendered = canon(json.loads(json.dumps(info.default, default=str)))
        out.append({"name": name, "required": info.is_required(), "default_canon": rendered})
    return out


def run_validate(case: dict) -> dict:
    key = ALIASES.get(case["model"], case["model"])
    model = MODELS[key]
    try:
        instance = model.model_validate(case["input"])
    except ValidationError as exc:
        first = exc.errors()[0] if exc.errors() else {}
        return {"result": "error", "error": "ValidationError",
                "error_kind": str(first.get("type", ""))[:40]}
    dumped = instance.model_dump(mode="json")
    return {
        "result": "ok",
        "dump_canon": canon(dumped),
        "json_canon": canon(json.loads(instance.model_dump_json())),
        "keys": list(dumped.keys()),
    }


def build(cases: dict) -> dict:
    return {
        "note": "由 regen.py 从 src/deployfix/models.py 生成，**不要手改**",
        "constants": {
            "DEPLOY_METHODS": list(M.DEPLOY_METHODS),
            "STACK_PRIORITY": list(M.STACK_PRIORITY),
            "LOCAL_KINDS": list(M.LOCAL_KINDS),
        },
        "fields": {name: field_list(model) for name, model in MODELS.items()},
        "validate": {c["id"]: run_validate(c) for c in cases["validate_cases"]},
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
    print(f"已写 expected.json：fields {len(expected['fields'])} 个模型、"
          f"validate {len(expected['validate'])} 个用例")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
