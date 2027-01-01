from __future__ import annotations

import argparse
import contextlib
import json
import os
import pathlib
import sys
import tempfile
import types

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]
sys.path.insert(0, str(ROOT.parent / "python-reference"))
from _ref import ensure_on_path  # noqa: E402  （找不到会响亮回错，绝不静默）

ensure_on_path()

from deployfix import config as CFG  # noqa: E402
from deployfix import storage as S  # noqa: E402

TMP_TOKEN = "<TMP>"


def subst(value, tmp: str):
    if isinstance(value, str):
        return value.replace(TMP_TOKEN, tmp)
    if isinstance(value, list):
        return [subst(item, tmp) for item in value]
    if isinstance(value, dict):
        return {key: subst(item, tmp) for key, item in value.items()}
    return value


def mask(value, tmp: str):
    if isinstance(value, str):
        out = value.replace(tmp, TMP_TOKEN)
        real_home = os.path.expanduser("~")
        if real_home and real_home != "/":
            out = out.replace(real_home, "<HOME>")
        return out
    if isinstance(value, list):
        return [mask(item, tmp) for item in value]
    if isinstance(value, dict):
        return {str(key): mask(item, tmp) for key, item in value.items()}
    return value


def jsonable(value):
    if isinstance(value, pathlib.Path):
        return str(value)
    if isinstance(value, dict):
        return {str(key): jsonable(item) for key, item in value.items()}
    if isinstance(value, (list, tuple)):
        return [jsonable(item) for item in value]
    return value


@contextlib.contextmanager
def patched(case: dict):
    case = case or {}
    real = {
        "temp_dir": S._temp_dir,
        "app_dir": CFG.APP_DIR,
        "pointer": CFG.HOME_POINTER,
        "default_home": CFG.DEFAULT_HOME,
        "set_pointer": CFG.set_home_pointer,
        "os_module": S.os,
    }
    if "temp_dir" in case:
        S._temp_dir = lambda: pathlib.Path(case["temp_dir"])
    environ = dict(os.environ)
    if case.get("environ_home"):
        environ["DEPLOYFIX_HOME"] = case["environ_home"]
    if "localappdata" in case:
        if case["localappdata"] is None:
            environ.pop("LOCALAPPDATA", None)
        else:
            environ["LOCALAPPDATA"] = case["localappdata"]
    S.os = types.SimpleNamespace(environ=environ, walk=os.walk, path=os.path,
                                 getsize=os.path.getsize)
    if "app_dir" in case:
        CFG.APP_DIR = case["app_dir"]
    if "pointer" in case:
        CFG.HOME_POINTER = pathlib.Path(case["pointer"])
    if "default_home" in case:
        CFG.DEFAULT_HOME = pathlib.Path(case["default_home"])
    pointer_calls: list = []
    CFG.set_home_pointer = lambda path: pointer_calls.append(str(path))
    try:
        yield pointer_calls
    finally:
        S._temp_dir = real["temp_dir"]
        S.os = real["os_module"]
        CFG.APP_DIR = real["app_dir"]
        CFG.HOME_POINTER = real["pointer"]
        CFG.DEFAULT_HOME = real["default_home"]
        CFG.set_home_pointer = real["set_pointer"]


@contextlib.contextmanager
def patched_busy(case: dict):
    real_sys, real_sub = S.sys, S.subprocess
    S.sys = types.SimpleNamespace(platform=case["platform"])
    S.subprocess = types.SimpleNamespace(
        run=lambda *a, **k: types.SimpleNamespace(stdout=case.get("cim", "")))
    try:
        yield
    finally:
        S.sys = real_sys
        S.subprocess = real_sub


def make_tree(root: pathlib.Path, spec: dict):
    for name, size in spec.items():
        path = root / name
        if isinstance(size, dict):
            path.mkdir(parents=True, exist_ok=True)
            make_tree(path, size)
            continue
        if size is None:
            path.mkdir(parents=True, exist_ok=True)
            continue
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_bytes(b"x" * int(size))


def call_footprint(case: dict, tmp: str) -> dict:
    real_junk = S._junk_dirs
    S._junk_dirs = lambda: sorted(real_junk(), key=lambda path: str(path.name))
    try:
        with patched(subst(case, tmp)):
            if case.get("pointer_exists"):
                pathlib.Path(case["pointer"]).write_text("pointer", encoding="utf-8")
            return jsonable(S.footprint())
    finally:
        S._junk_dirs = real_junk


def call_cleanup(case: dict, tmp: str) -> dict:
    busy = dict(case.get("busy") or {})
    real_busy = S._busy_names
    real_junk = S._junk_dirs
    S._busy_names = lambda: dict(busy)
    S._junk_dirs = lambda: sorted(real_junk(), key=lambda path: str(path.name))
    try:
        with patched(subst(case, tmp)):
            result = S.cleanup_temp(dry_run=bool(case.get("dry_run")))
            leftovers = sorted(p.name for p in pathlib.Path(case["temp_dir"]).iterdir())
        result = jsonable(result)
        result["leftovers"] = leftovers
        return result
    finally:
        S._busy_names = real_busy
        S._junk_dirs = real_junk


def call_migrate(case: dict, tmp: str) -> dict:
    with patched(subst(case, tmp)) as pointer_calls:
        result = S.migrate(subst(case["target"], tmp), move=bool(case.get("move", True)),
                           dry_run=bool(case.get("dry_run", False)))
        result = jsonable(result)
        result["pointer_calls"] = list(pointer_calls)
        dst = pathlib.Path(subst(case["target"], tmp))
        if dst.is_dir():
            result["target_tree"] = sorted(
                str(p.relative_to(dst)) for p in dst.rglob("*"))
        src = pathlib.Path(case["app_dir"])
        if src.is_dir():
            result["source_tree"] = sorted(str(p.relative_to(src)) for p in src.rglob("*"))
    return result


def build(cases: dict) -> dict:
    out: dict = {}
    with tempfile.TemporaryDirectory(prefix="df-storage-") as tmp:
        out["constants"] = {"MIGRATE_ITEMS": list(S.MIGRATE_ITEMS)}

        out["human"] = {str(case["size"]): S._human(int(case["size"]))
                        for case in cases["human_cases"]}

        out["dir_size"] = {}
        for case in cases["dir_size_cases"]:
            root = pathlib.Path(tmp) / ("size-" + case["id"])
            root.mkdir(parents=True, exist_ok=True)
            make_tree(root, case["tree"])
            out["dir_size"][case["id"]] = {"size": S._dir_size(root)}

        out["junk_dirs"] = {}
        for case in cases["junk_dirs_cases"]:
            root = pathlib.Path(tmp) / ("junk-" + case["id"])
            root.mkdir(parents=True, exist_ok=True)
            make_tree(root, case["tree"])
            with patched({"temp_dir": str(root)}):
                out["junk_dirs"][case["id"]] = sorted(p.name for p in S._junk_dirs())

        out["busy_names"] = {}
        for case in cases["busy_names_cases"]:
            with patched_busy(case):
                out["busy_names"][case["id"]] = S._busy_names()

        out["footprint"] = {}
        for case in cases["footprint_cases"]:
            root = pathlib.Path(tmp) / ("fp-" + case["id"])
            (root / "home").mkdir(parents=True, exist_ok=True)
            (root / "install").mkdir(parents=True, exist_ok=True)
            (root / "temp").mkdir(parents=True, exist_ok=True)
            make_tree(root / "home", case.get("home_tree") or {})
            make_tree(root / "install", case.get("install_tree") or {})
            make_tree(root / "temp", case.get("temp_tree") or {})
            case = dict(case)
            case["temp_dir"] = str(root / "temp")
            case.setdefault("app_dir", str(root / "home"))
            case.setdefault("pointer", str(root / "home.txt"))
            case.setdefault("default_home", str(root / "default-home"))
            if "install" in case:
                case["localappdata"] = str(root)
            out["footprint"][case["id"]] = mask(call_footprint(case, tmp), tmp)

        out["cleanup"] = {}
        for case in cases["cleanup_cases"]:
            root = pathlib.Path(tmp) / ("cl-" + case["id"])
            (root / "temp").mkdir(parents=True, exist_ok=True)
            make_tree(root / "temp", case.get("temp_tree") or {})
            case = dict(case)
            case["temp_dir"] = str(root / "temp")
            out["cleanup"][case["id"]] = mask(call_cleanup(case, tmp), tmp)

        out["migrate"] = {}
        for case in cases["migrate_cases"]:
            root = pathlib.Path(tmp) / ("mg-" + case["id"])
            (root / "src").mkdir(parents=True, exist_ok=True)
            make_tree(root / "src", case.get("source_tree") or {})
            case = dict(case)
            case["app_dir"] = str(root / "src")
            case["pointer"] = str(root / "home.txt")
            case["default_home"] = str(root / "default-home")
            out["migrate"][case["id"]] = mask(call_migrate(case, tmp), tmp)
    return {
        "note": "由 regen.py 跑参考实现（数据目录/安装根/临时目录/指针写入注入）生成，**不要手改**",
        **out,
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
    print("已写 expected.json：" + "、".join(
        f"{key} {len(expected[key])}" for key in
        ("human", "dir_size", "junk_dirs", "busy_names", "footprint", "cleanup", "migrate")))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
