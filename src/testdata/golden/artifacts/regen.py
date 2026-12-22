"""产物命名金标的参考侧生成器：跑真实 `src/deployfix/artifacts.py`，产出 expected.json。

用法（ext4 沙盒里跑，输出写回 D:）：
  python3 testdata/golden/artifacts/regen.py --out-dir /mnt/d/.new_project/deployfix/testdata/golden/artifacts
  python3 testdata/golden/artifacts/regen.py --check --out-dir <同上>
"""
from __future__ import annotations

import argparse
import json
import pathlib
import sys
import tempfile

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]
sys.path.insert(0, str(ROOT.parent / "python-reference"))   # `_ref`（参考实现已归档）
from _ref import ensure_on_path  # noqa: E402  （找不到会响亮回错，绝不静默）

ensure_on_path()

from deployfix import artifacts as A  # noqa: E402


def run_name(case: dict) -> dict:
    kwargs = {}
    for key in ("platform", "ext"):
        if key in case:
            kwargs[key] = case[key]
    try:
        return {"result": "ok", "name": A.artifact_name(case["kind"], version=case["version"], **kwargs)}
    except A.ArtifactError as exc:
        return {"result": "error", "error": "ArtifactError", "prefix": str(exc)[:24]}


def run_path(case: dict, roots: dict) -> dict:
    kwargs = {}
    for key in ("platform", "arch", "ext"):
        if key in case:
            kwargs[key] = case[key]
    root = roots[case.get("root", "REPO")]
    path = A.artifact_path(case["kind"], version=case.get("version", ""), root=root, **kwargs)
    return {"path": relative_or_absolute(path, roots)}


def run_build_dir(case: dict, roots: dict) -> dict:
    root = roots[case.get("root", "REPO")]
    path = A.build_dir(case["kind"], platform=case.get("platform", ""), root=root)
    return {"path": relative_or_absolute(path, roots)}


def run_artifacts_dir(case: dict, roots: dict) -> dict:
    root = roots[case.get("root", "REPO")]
    return {"path": relative_or_absolute(A.artifacts_dir(root), roots)}


def relative_or_absolute(path: pathlib.Path, roots: dict) -> str:
    """把结果折成**可复现**的字符串：落在临时根里就记相对路径，否则记绝对路径。"""
    for name, root in sorted(roots.items(), key=lambda kv: -len(str(kv[1]))):
        try:
            return f"<{name}>/{path.relative_to(root)}"
        except ValueError:
            continue
    return str(path)


def dispatch(case: dict, roots: dict) -> dict:
    """path_cases 里混了三种调用（产物路径 / 中间目录 / 交付物目录）——按 id 前缀分派。"""
    if case["id"].startswith("path_build"):
        return run_build_dir(case, roots)
    if case["id"] == "path_artifacts_dir":
        return run_artifacts_dir(case, roots)
    return run_path(case, roots)


def run_find(case: dict, repo: pathlib.Path) -> dict:
    art = repo / "dist" / "artifacts"
    art.mkdir(parents=True, exist_ok=True)
    for name in case.get("files", []):
        (art / name).write_text("x", encoding="utf-8")
    for name in case.get("old_layout_files", []):
        (repo / "dist" / name).write_text("x", encoding="utf-8")
    found = A.find_artifacts(case["kind"], root=repo, version=case.get("version", ""))
    return {"found": [p.name for p in found]}


def build(cases: dict) -> dict:
    with tempfile.TemporaryDirectory(prefix="df-artifacts-") as tmp:
        base = pathlib.Path(tmp)
        roots = {
            "REPO": base / "repo",
            "REPO_DEEP": base / "deep" / "nested" / "repo",
            "ARTIFACTS": base / "repo" / "dist" / "artifacts",
        }
        for path in roots.values():
            path.mkdir(parents=True, exist_ok=True)

        expected = {
            "note": "由 regen.py 从 src/deployfix/artifacts.py 生成，**不要手改**",
            "constants": {
                "product": A.PRODUCT,
                "artifacts_dir": A.ARTIFACTS_DIR,
                "build_dir": A.BUILD_DIR,
                "kinds": list(A.KINDS),
                "platform_aliases": A.PLATFORM_ALIASES,
            },
            "arch": {c["id"]: {"key": A.arch_key(c["machine"])} for c in cases["arch_cases"]},
            "platform": {c["id"]: {"key": A.platform_key(c["system"], c["machine"])}
                         for c in cases["platform_cases"]},
            "normalize": {c["id"]: {"key": A.normalize_platform(c["key"])}
                          for c in cases["normalize_cases"]},
            "candidates": {c["id"]: {"keys": A.platform_candidates(c["key"])}
                           for c in cases["candidates_cases"]},
            "name": {c["id"]: run_name(c) for c in cases["name_cases"]},
            "path": {c["id"]: dispatch(c, roots) for c in cases["path_cases"]},
            "summary": {k: v for k, v in A.summary().items() if k != "platform_key_now"},
            "summary_platform_now": A.summary()["platform_key_now"],
        }
        for c in cases["find_cases"]:
            with tempfile.TemporaryDirectory(prefix="df-find-") as find_tmp:
                repo = pathlib.Path(find_tmp) / "repo"
                repo.mkdir(parents=True, exist_ok=True)
                expected.setdefault("find", {})[c["id"]] = run_find(c, repo)
        return expected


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
    print(f"已写 expected.json：arch {len(expected['arch'])}、platform {len(expected['platform'])}、"
          f"normalize {len(expected['normalize'])}、candidates {len(expected['candidates'])}、"
          f"name {len(expected['name'])}、path {len(expected['path'])}、find {len(expected['find'])}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
