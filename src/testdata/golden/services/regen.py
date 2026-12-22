"""服务定义金标的参考侧生成器（python: src/deployfix/services/）。

用法（ext4 沙盒里跑，输出写回 D:）：
  python3 testdata/golden/services/regen.py --out-dir /mnt/d/.new_project/deployfix/testdata/golden/services \
      --res-dir /mnt/d/.new_project/deployfix/internal/services
"""
from __future__ import annotations

import argparse
import hashlib
import json
import pathlib
import shutil
import sys

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]
sys.path.insert(0, str(HERE.parent))             # golden 根（`_canon` 在那儿）
sys.path.insert(0, str(ROOT.parent / "python-reference"))   # `_ref`（参考实现已归档）
from _ref import ensure_on_path  # noqa: E402  （找不到会响亮回错，绝不静默）

ensure_on_path()


from deployfix.services import registry as R  # noqa: E402

# 三个资源表：逐字节拷进 Go 包做 embed（sha256 写进 expected.json 防漂移）
RESOURCES = ("versions.toml", "toolchains.toml", "container_backends.toml")


def spec_dump(spec) -> dict:
    health = None
    if spec.health is not None:
        health = {"test": list(spec.health.test), "interval": spec.health.interval,
                  "timeout": spec.health.timeout, "retries": spec.health.retries}
    return {
        "key": spec.key, "title": spec.title, "category": spec.category, "image": spec.image,
        "ports": list(spec.ports), "aliases": list(spec.aliases), "health": health, "dep": spec.dep,
    }


def run_accessor(case: dict) -> dict:
    fn = getattr(R, case["fn"])
    value = fn(case["key"])
    if value is None:
        return {"result": "none"}
    if isinstance(value, R.ServiceSpec):
        return {"result": "spec", "spec": spec_dump(value)}
    if isinstance(value, tuple):
        return {"result": "tuple", "value": [str(v) for v in value]}
    return {"result": "scalar", "value": str(value)}


def run_placeholder(case: dict) -> dict:
    return {"text": R.render_placeholders(case["text"], case.get("values"))}


def build(cases: dict, res_dir: pathlib.Path) -> dict:
    services = {key: spec_dump(spec) for key, spec in R.SERVICES.items()}
    toml_sha = {}
    for name in RESOURCES:
        source = pathlib.Path(R.__file__).with_name(name)
        toml_sha[name] = hashlib.sha256(source.read_bytes()).hexdigest()
    return {
        "note": "由 regen.py 从 src/deployfix/services/ 生成，**不要手改**",
        "resources_sha256": toml_sha,
        "images": {str(k): str(v) for k, v in R._IMAGES.items()},
        "dep_keys": list(R.DEP_KEYS),
        "services": services,
        "services_canon_keys": list(services.keys()),
        "accessor": {c["id"]: run_accessor(c) for c in cases["accessor_cases"]},
        "placeholder": {c["id"]: run_placeholder(c) for c in cases["placeholder_cases"]},
    }


def render(expected: dict) -> str:
    return json.dumps(expected, ensure_ascii=False, indent=2, sort_keys=True) + "\n"


def copy_resources(res_dir: pathlib.Path) -> None:
    res_dir.mkdir(parents=True, exist_ok=True)
    for name in RESOURCES:
        shutil.copyfile(pathlib.Path(R.__file__).with_name(name), res_dir / name)


def artifacts(cases: dict, *, out_dir: pathlib.Path | None = None) -> dict:
    target = pathlib.Path(out_dir) if out_dir else HERE
    return {target / "expected.json": render(build(cases, target))}


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--out-dir", default=str(HERE))
    ap.add_argument("--res-dir", default=str(ROOT / "internal" / "services"))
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
    copy_resources(pathlib.Path(opts.res_dir))
    expected = json.loads(files[pathlib.Path(opts.out_dir) / "expected.json"])
    print(f"已写 expected.json：services {len(expected['services'])}、dep_keys {len(expected['dep_keys'])}、"
          f"accessor {len(expected['accessor'])}、placeholder {len(expected['placeholder'])}；"
          f"资源表已拷到 {opts.res_dir}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
