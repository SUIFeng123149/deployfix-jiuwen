"""设置项目录（`settings.py`）金标的参考侧生成器。

用法（ext4 沙盒里跑，输出写回 D:）：
  python3 testdata/golden/settings/regen.py --out-dir /mnt/d/.new_project/deployfix/testdata/golden/settings

**范围**：`GROUPS`/`ITEMS`（白名单目录）、`SCOPE_TEXT`、`coerce`（校验与"给人看"的报错）、
`normalize_providers`（含 v0.50.0 那条"空列表拒绝覆盖"的安全网）、`snapshot`、
`apply`（**只记录交给 config 写入器的参数** —— 文件字节由 `config` 域自己的金标冻住）。

注入点（`finally` 逐项还原 —— §11.1 的规矩）：`settings.cfg.load_config` / `cfg.DEFAULTS` /
`cfg.config_path` / `cfg.write_config_values`。

另外把白名单目录落成 `internal/settings/catalog.json`（Go 侧 `//go:embed`，**sha256 进金标**）——
40+ 条设置的文案不该手抄一遍（同 `kb/known/issues.json` 的做法）。
"""
from __future__ import annotations

import argparse
import contextlib
import hashlib
import json
import os
import pathlib
import sys
import tempfile

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]
sys.path.insert(0, str(ROOT.parent / "python-reference"))   # `_ref`（参考实现已归档）
from _ref import ensure_on_path  # noqa: E402  （找不到会响亮回错，绝不静默）

ensure_on_path()

from deployfix import settings as S  # noqa: E402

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


def catalog() -> dict:
    """白名单目录（逐字段导出，顺序即声明序）。"""
    groups = []
    for group in S.GROUPS:
        items = []
        for item in group.items:
            entry = {"path": item.path, "label": item.label, "kind": item.kind,
                     "hint": item.hint, "scope": item.scope}
            if item.choices:
                entry["choices"] = list(item.choices)
            if item.minimum is not None:
                entry["minimum"] = item.minimum
            if item.maximum is not None:
                entry["maximum"] = item.maximum
            if item.aliases:
                entry["aliases"] = list(item.aliases)
            items.append(entry)
        groups.append({"key": group.key, "title": group.title, "hint": group.hint,
                       "items": items})
    return {"groups": groups, "scopes": dict(S.SCOPE_TEXT),
            "providers_path": S.PROVIDERS_PATH}


@contextlib.contextmanager
def patched(case: dict, tmp: str):
    """换掉配置读取 / 默认值 / 配置文件路径 / 写入器（**全部还原**）。"""
    case = case or {}
    home = pathlib.Path(tmp) / ("cfg-" + str(case.get("id") or "case"))
    home.mkdir(parents=True, exist_ok=True)
    config_path = home / "config.toml"
    user_toml = case.get("user_toml")
    if user_toml is None:
        with contextlib.suppress(OSError):
            config_path.unlink()
    else:
        config_path.write_text(user_toml, encoding="utf-8")

    real = {"load": S.cfg.load_config, "defaults": S.cfg.DEFAULTS,
            "path": S.cfg.config_path, "write": S.cfg.write_config_values}
    config = subst(case.get("config"), tmp) if case.get("config") is not None else {}
    S.cfg.load_config = lambda *a, **k: dict(config)
    S.cfg.DEFAULTS = subst(case.get("defaults"), tmp) if case.get("defaults") is not None else {}
    S.cfg.config_path = lambda *a, **k: config_path
    written: list = []

    def fake_write(path=None, *, scalars=None, providers=None):
        written.append({"path": str(path) if path else "", "scalars": jsonable(scalars or []),
                        "providers": jsonable(providers)})
        changed = [f"{section}.{key}" for section, key, _value in (scalars or [])]
        if providers is not None:
            changed.append(S.PROVIDERS_PATH)
        return changed

    S.cfg.write_config_values = fake_write
    try:
        yield written
    finally:
        S.cfg.load_config = real["load"]
        S.cfg.DEFAULTS = real["defaults"]
        S.cfg.config_path = real["path"]
        S.cfg.write_config_values = real["write"]


def coerce_case(case: dict, tmp: str) -> dict:
    with patched(case, tmp):
        item = S.ITEMS.get(case["path"])
        if item is None:
            return {"ok": False, "message": "未知设置项"}
        try:
            return {"ok": True, "value": jsonable(S.coerce(item, case.get("value")))}
        except S.SettingsError as exc:
            return {"ok": False, "message": str(exc)}


def providers_case(case: dict, tmp: str) -> dict:
    with patched(case, tmp):
        try:
            rows = S.normalize_providers(case.get("rows") or [], dict(case.get("config") or {}))
            return {"ok": True, "rows": jsonable(rows)}
        except S.SettingsError as exc:
            return {"ok": False, "message": str(exc)}


def snapshot_case(case: dict, tmp: str) -> dict:
    with patched(case, tmp):
        return jsonable(S.snapshot(dict(subst(case.get("config"), tmp)
                                        if case.get("config") is not None else {})))


def apply_case(case: dict, tmp: str) -> dict:
    with patched(case, tmp) as written:
        try:
            result = jsonable(S.apply(subst(case.get("items"), tmp)))
            return {"ok": True, "result": result, "written": written}
        except S.SettingsError as exc:
            return {"ok": False, "message": str(exc), "written": written}


def build(cases: dict) -> dict:
    out: dict = {}
    data = catalog()
    rendered = json.dumps(data, ensure_ascii=False, indent=2) + "\n"
    out["constants"] = {
        "catalog_sha256": hashlib.sha256(rendered.encode("utf-8")).hexdigest(),
        "catalog": data,
    }
    with tempfile.TemporaryDirectory(prefix="df-settings-") as tmp:
        out["coerce"] = {case["id"]: coerce_case(case, tmp) for case in cases["coerce_cases"]}
        out["normalize_providers"] = {case["id"]: providers_case(case, tmp)
                                      for case in cases["provider_cases"]}
        out["snapshot"] = {case["id"]: mask(snapshot_case(case, tmp), tmp)
                           for case in cases["snapshot_cases"]}
        out["apply"] = {case["id"]: mask(apply_case(case, tmp), tmp)
                        for case in cases["apply_cases"]}
    return {"note": "由 regen.py 跑参考实现（配置读取/默认值/写入器全注入）生成，**不要手改**", **out}


def render(expected: dict) -> str:
    return json.dumps(expected, ensure_ascii=False, indent=2, sort_keys=True) + "\n"


def artifacts(cases: dict, *, out_dir: pathlib.Path | None = None) -> dict:
    target = pathlib.Path(out_dir) if out_dir else HERE
    return {target / "expected.json": render(build(cases))}


def write_catalog(out_dir: pathlib.Path) -> pathlib.Path:
    """把白名单目录落到**权威副本**的 `internal/settings/catalog.json`（`//go:embed` 用）。

    路径按 `--out-dir` 推（`…/testdata/golden/settings` → `…/internal/settings/catalog.json`），
    这样在沙盒里跑 `--out-dir /mnt/d/...` 时写的是 **D: 权威副本**，不会被下一次同步覆盖。
    """
    out_dir = pathlib.Path(out_dir).resolve()
    repo = out_dir.parents[2]
    path = repo / "internal" / "settings" / "catalog.json"
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(json.dumps(catalog(), ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    return path


def check_catalog(out_dir: pathlib.Path, expected: dict) -> list[str]:
    """自检：`internal/settings/catalog.json` 的 sha256 必须等于金标里那个。"""
    out_dir = pathlib.Path(out_dir).resolve()
    path = out_dir.parents[2] / "internal" / "settings" / "catalog.json"
    want = (expected.get("constants") or {}).get("catalog_sha256", "")
    if not path.exists():
        return [str(path)]
    got = hashlib.sha256(path.read_text(encoding="utf-8").encode("utf-8")).hexdigest()
    return [] if got == want else [str(path)]


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--out-dir", default=str(HERE))
    ap.add_argument("--check", action="store_true")
    opts = ap.parse_args()

    cases = json.loads((HERE / "cases.json").read_text(encoding="utf-8"))
    out_dir = pathlib.Path(opts.out_dir)
    files = artifacts(cases, out_dir=out_dir)
    if opts.check:
        bad = [str(p) for p, want in files.items()
               if not p.exists() or p.read_text(encoding="utf-8") != want]
        if files:
            first = next(iter(files.values()))
            expected = json.loads(first)
            bad += check_catalog(out_dir, expected)
        if bad:
            print(f"与参考实现不一致：{bad}（跑 regen.py 重新生成）", file=sys.stderr)
            return 1
        print(f"金标与参考实现一致（{len(files)} 个文件 + catalog）")
        return 0
    for path, content in files.items():
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(content, encoding="utf-8")
    catalog_path = write_catalog(out_dir)
    expected = json.loads(files[out_dir / "expected.json"])
    print("已写 expected.json：" + "、".join(
        f"{key} {len(expected[key])}" for key in
        ("coerce", "normalize_providers", "snapshot", "apply")) +
        f"；catalog {len(expected['constants']['catalog']['groups'])} 组 → {catalog_path}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
