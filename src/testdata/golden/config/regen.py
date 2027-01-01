from __future__ import annotations

import argparse
import hashlib
import json
import pathlib
import re
import sys
import tempfile

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]
sys.path.insert(0, str(HERE.parent))             # golden 根（`_canon` 在那儿）
sys.path.insert(0, str(ROOT.parent / "python-reference"))
from _ref import ensure_on_path  # noqa: E402  （找不到会响亮回错，绝不静默）

ensure_on_path()

from _canon import canon  # noqa: E402

from deployfix import config as C  # noqa: E402


def _err(exc: BaseException) -> dict:
    message = re.sub(r"/tmp/df-[A-Za-z0-9_-]+", "<TMP>", str(exc))
    return {"result": "error", "error": type(exc).__name__, "prefix": message[:24]}


def run_edit(case: dict) -> dict:
    """在临时文件上跑一次写操作；返回最终全文 / 改动清单 / 备份内容。"""
    tmp = pathlib.Path(tempfile.mkdtemp(prefix="df-cfg-"))
    path = tmp / "config.toml"
    path.write_text(case["input"], encoding="utf-8")
    try:
        changed: list[str] = []
        if "api_key" in case:
            C.set_llm_api_key(case["api_key"], path, provider_name=case.get("provider_name", ""))
        else:
            changed = C.write_config_values(
                path,
                scalars=[tuple(s) for s in case.get("scalars", [])] or None,
                providers=case.get("providers"),
                create_sections=case.get("create_sections", True),
            )
            if "then_scalars" in case:
                changed += C.write_config_values(
                    path, scalars=[tuple(s) for s in case["then_scalars"]])
        backup = path.with_suffix(path.suffix + ".bak")
        return {
            "result": "ok",
            "text": path.read_text(encoding="utf-8"),
            "changed": changed,
            "backup": backup.read_text(encoding="utf-8") if backup.exists() else None,
        }
    except Exception as exc:                      # noqa: BLE001 — ConfigError 等如实记录
        return _err(exc)
    finally:
        for p in sorted(tmp.rglob("*"), reverse=True):
            p.unlink() if p.is_file() else p.rmdir()
        tmp.rmdir()


def run_home(case: dict) -> dict:
    with tempfile.TemporaryDirectory(prefix="df-home-") as tmp:
        pointer = pathlib.Path(tmp) / "home.txt"
        if case.get("pointer") is not None:
            pointer.write_text(case["pointer"], encoding="utf-8")
        default_home = pathlib.Path(tmp) / "default-home"
        old_pointer, old_default = C.HOME_POINTER, C.DEFAULT_HOME
        C.HOME_POINTER, C.DEFAULT_HOME = pointer, default_home
        try:
            env = dict(case.get("env", {}))
            resolved = C.data_home(env)
        finally:
            C.HOME_POINTER, C.DEFAULT_HOME = old_pointer, old_default
        return {"resolved": "DEFAULT" if resolved == default_home else str(resolved)}


def build(cases: dict) -> tuple[bytes, dict]:
    default_toml = C.DEFAULT_CONFIG_TOML.encode("utf-8")
    expected = {
        "note": "由 regen.py 从 src/deployfix/config.py 生成，**不要手改**",
        "default_toml_sha256": hashlib.sha256(default_toml).hexdigest(),
        "default_toml_bytes": len(default_toml),
        "defaults_canon": canon(C.DEFAULTS),
        "edit": {c["id"]: run_edit(c) for c in cases["edit_cases"]},
        "home": {c["id"]: run_home(c) for c in cases.get("home_cases", [])},
    }
    return default_toml, expected


def render(expected: dict) -> str:
    return json.dumps(expected, ensure_ascii=False, indent=2, sort_keys=True) + "\n"


def artifacts(cases: dict, *, toml_out: pathlib.Path | None = None,
              expected_out: pathlib.Path | None = None) -> dict:
    default_toml, expected = build(cases)
    return {
        pathlib.Path(toml_out) if toml_out else (ROOT / "internal" / "config" / "default_config.toml"):
            default_toml.decode("utf-8"),
        pathlib.Path(expected_out) if expected_out else (HERE / "expected.json"):
            render(expected),
    }


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--out-dir", default=str(HERE), help="expected.json 的落点")
    ap.add_argument("--toml-out", default=str(ROOT / "internal" / "config" / "default_config.toml"),
                    help="默认模板落点（Go 侧 `//go:embed` 的就是它 —— embed 不能跨包目录）")
    ap.add_argument("--check", action="store_true")
    opts = ap.parse_args()

    cases = json.loads((HERE / "cases.json").read_text(encoding="utf-8"))
    files = artifacts(
        cases,
        toml_out=pathlib.Path(opts.toml_out) if opts.toml_out else None,
        expected_out=pathlib.Path(opts.out_dir) / "expected.json",
    )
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
    toml_path = next(p for p in files if p.name == "default_config.toml")
    expected = json.loads(files[pathlib.Path(opts.out_dir) / "expected.json"])
    print(f"已写 expected.json（{len(expected['edit'])} 个写操作用例、{len(expected['home'])} 个目录解析用例）"
          f" + default_config.toml（{len(files[toml_path].encode('utf-8'))} 字节 → {toml_path}）")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
