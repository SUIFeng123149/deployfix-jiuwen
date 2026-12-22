"""一键诊断包（`diagnostics.py`）金标的参考侧生成器。

用法（ext4 沙盒里跑，输出写回 D:）：
  python3 testdata/golden/diag/regen.py --out-dir /mnt/d/.new_project/deployfix/testdata/golden/diag

**这一域的判据重心是"绝不打包密钥"**（模块 docstring 里那条纪律）：脱敏两道防线
（按**值形态**抹 + 按**键名**逐行兜底）、递归脱敏、`--anonymize` 抹用户名、
以及 `collect()` 的**降级**（任何一步失败 → 记 `missing`，绝不因为某个文件读不到就产不出包）。

注入点（`finally` 逐项还原 —— §11.1 的规矩）：配置/版本/时间/平台/解释器/控制台状态/
引擎信息/工具链/会话库/自检 —— 全是"读这台机器"的东西，不冻就不可复现。
"""
from __future__ import annotations

import argparse
import contextlib
import json
import os
import pathlib
import sys
import tempfile
import types
import zipfile

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]
sys.path.insert(0, str(ROOT.parent / "python-reference"))   # `_ref`（参考实现已归档）
from _ref import ensure_on_path  # noqa: E402  （找不到会响亮回错，绝不静默）

ensure_on_path()

from deployfix import config as CFG  # noqa: E402
from deployfix import diagnostics as D  # noqa: E402

TMP_TOKEN = "<TMP>"
FIXED_STAMP = "20260919-000000"
FIXED_ISO = "2026-09-19T00:00:00Z"
# 异常类名不进契约（§10.2）：`missing[].reason` 里那个注入异常的类名两侧不同 → 只掩前缀
EXC_PREFIX_RE = __import__("re").compile(r"(^|[：:])[A-Za-z_*][A-Za-z0-9_.*]*: ")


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
    if isinstance(value, bytes):
        return value.decode("utf-8", "replace")
    if isinstance(value, dict):
        return {str(key): jsonable(item) for key, item in value.items()}
    if isinstance(value, (list, tuple)):
        return [jsonable(item) for item in value]
    return value


class FakeDatetime:
    """`datetime.now(timezone.utc).strftime(...)` 的替身（固定时间戳）。"""

    @staticmethod
    def now(tz=None):
        class _Stamp:
            def strftime(self, fmt):
                return FIXED_STAMP if "%Y%m%d" in fmt else FIXED_ISO
        return _Stamp()


class FakeStore:
    """会话库替身：只有 `list(limit)`。"""

    def __init__(self, rows):
        self.rows = list(rows)
        self.limit_seen = None

    def list(self, limit=20):
        self.limit_seen = limit
        return self.rows[:limit]


@contextlib.contextmanager
def patched(case: dict, tmp: str):
    """把"读这台机器"的那些输入全换成 case 给的（**全部还原**）。"""
    from deployfix import engine as engine_mod
    from deployfix import toolchain as toolchain_mod
    from deployfix import winhost as winhost_mod
    from deployfix.preflight import selfcheck as selfcheck_mod

    real = {
        "app_dir": CFG.APP_DIR, "config_file": CFG.CONFIG_FILE,
        "load_config": CFG.load_config, "version": D.__version__,
        "datetime": D.datetime, "platform": D.platform, "sys": D.sys,
        "console": winhost_mod.console_state,
        "engine_info": engine_mod.read_info, "engine_log": engine_mod.log_path,
        "list_installed": toolchain_mod.list_installed,
        "run_selfcheck": selfcheck_mod.run_selfcheck,
        "getuser": D.getpass.getuser,
    }
    CFG.APP_DIR = pathlib.Path(subst(case.get("app_dir") or (tmp + "/home"), tmp))
    CFG.CONFIG_FILE = pathlib.Path(subst(case.get("config_file") or (tmp + "/home/config.toml"), tmp))
    CFG.load_config = lambda *a, **k: dict(case.get("config") or {})
    D.__version__ = "9.9.9"
    D.datetime = FakeDatetime
    D.platform = types.SimpleNamespace(platform=lambda: "FrozenOS-9.9-x86_64",
                                       system=lambda: "FrozenOS", release=lambda: "9.9")
    D.sys = types.SimpleNamespace(version="3.10.12 (frozen)", executable="/opt/py/python3")
    D.getpass = types.SimpleNamespace(getuser=lambda: case.get("user") or "tester")
    winhost_mod.console_state = lambda: dict(case.get("console") or
                                             {"platform": "posix", "frozen": False,
                                              "has_console": False, "window_visible": False})
    engine_mod.read_info = lambda cfg: (dict(case["engine"]) if case.get("engine") else None)
    engine_mod.log_path = lambda cfg: subst(case.get("engine_log") or (tmp + "/home/engine.log"), tmp)
    toolchain_mod.list_installed = lambda cfg: list(case.get("toolchains") or [])
    selfcheck_mod.run_selfcheck = lambda **kw: types.SimpleNamespace(
        counts=lambda: dict(case.get("selfcheck_counts") or {}),
        checks=[types.SimpleNamespace(**item) for item in (case.get("selfcheck_checks") or [])])
    try:
        yield
    finally:
        CFG.APP_DIR = real["app_dir"]
        CFG.CONFIG_FILE = real["config_file"]
        CFG.load_config = real["load_config"]
        D.__version__ = real["version"]
        D.datetime = real["datetime"]
        D.platform = real["platform"]
        D.sys = real["sys"]
        D.getpass = types.SimpleNamespace(getuser=real["getuser"])
        winhost_mod.console_state = real["console"]
        engine_mod.read_info = real["engine_info"]
        engine_mod.log_path = real["engine_log"]
        toolchain_mod.list_installed = real["list_installed"]
        selfcheck_mod.run_selfcheck = real["run_selfcheck"]


def bundle_to_dict(bundle: D.Bundle) -> dict:
    return {"files": {name: payload.decode("utf-8", "replace")
                      for name, payload in bundle.files.items()},
            "missing": list(bundle.missing), "meta": jsonable(bundle.meta)}


def call_collect(case: dict, tmp: str) -> dict:
    config_file = pathlib.Path(subst(case.get("config_file") or (tmp + "/home/config.toml"), tmp))
    config_file.parent.mkdir(parents=True, exist_ok=True)
    if case.get("config_text") is not None:
        config_file.write_text(case["config_text"], encoding="utf-8")
    elif config_file.exists():
        config_file.unlink()
    log_file = pathlib.Path(subst(case.get("engine_log") or (tmp + "/home/engine.log"), tmp))
    if case.get("engine_log_text") is not None:
        log_file.parent.mkdir(parents=True, exist_ok=True)
        log_file.write_text(case["engine_log_text"], encoding="utf-8")

    store = FakeStore(case.get("sessions") or [])
    if "caps" in case:
        def caps_builder(cfg):
            return dict(case["caps"])
    else:
        def caps_builder(cfg):
            # **永远注入**：真 `capabilities.build_capabilities` 会读这台机器的真实状态
            # （版本/pid/home…），不冻就把机器信息写进金标了。缺 `caps` = 让"取不到"那条路现形。
            raise RuntimeError("本机能力表在金标里被冻结成「取不到」")

    with patched(case, tmp):
        bundle = D.collect(config=dict(case.get("config") or {"port": 8760}),
                           with_selfcheck=bool(case.get("with_selfcheck")),
                           sessions=int(case.get("sessions_limit", 20)),
                           log_tail_bytes=int(case.get("log_tail_bytes", 200000)),
                           anonymize=bool(case.get("anonymize")),
                           build_caps=caps_builder,
                           store=store)
    return {"bundle": bundle_to_dict(bundle), "summary": D.summary(bundle),
            "store_limit": store.limit_seen}


def call_write_bundle(case: dict, tmp: str) -> dict:
    bundle = D.Bundle(meta={"deployfix": "9.9.9"})
    for name, text in (case.get("files") or {}).items():
        bundle.add_text(name, text)
    for item in (case.get("missing") or []):
        bundle.skip(item["item"], item["reason"])
    out_dir = pathlib.Path(tmp) / ("wb-" + case["id"])
    out_dir.mkdir(parents=True, exist_ok=True)
    path = D.write_bundle(bundle, out_dir, case.get("name") or "")
    with zipfile.ZipFile(path) as archive:
        names = archive.namelist()
        manifest = json.loads(archive.read("manifest.json").decode("utf-8"))
    return {"filename_kind": ("custom" if case.get("name") else "stamped"),
            "names": sorted(names), "manifest": manifest,
            "exists": path.exists()}


def build(cases: dict) -> dict:
    out: dict = {}
    with tempfile.TemporaryDirectory(prefix="df-diag-") as tmp:
        out["constants"] = {"DEFAULT_LOG_TAIL_BYTES": D.DEFAULT_LOG_TAIL_BYTES,
                            "DEFAULT_SESSIONS": D.DEFAULT_SESSIONS,
                            "SECRET_KEYS": list(D.SECRET_KEYS),
                            "REDACTED": D._REDACTED,
                            "README_SHA256": __import__("hashlib").sha256(
                                D._README.encode("utf-8")).hexdigest()}

        out["redact_toml"] = {case["id"]: D.redact_toml_text(case["text"])
                              for case in cases["redact_toml_cases"]}
        out["redact"] = {case["id"]: jsonable(D.redact(case["value"]))
                         for case in cases["redact_cases"]}
        out["anonymize"] = {case["id"]: D.anonymize_paths(case["text"], case.get("username"))
                            for case in cases["anonymize_cases"]}

        out["tail_bytes"] = {}
        for case in cases["tail_bytes_cases"]:
            root = pathlib.Path(tmp) / ("tb-" + case["id"])
            root.mkdir(parents=True, exist_ok=True)
            path = root / "engine.log"
            if case.get("hex"):
                path.write_bytes(bytes.fromhex(case["hex"]))
            else:
                path.write_text(case.get("text") or "", encoding="utf-8")
            out["tail_bytes"][case["id"]] = mask(
                D._tail_bytes(path, int(case.get("limit", 200000))), tmp)

        out["collect"] = {}
        for case in cases["collect_cases"]:
            root = pathlib.Path(tmp) / ("co-" + case["id"])
            (root / "home").mkdir(parents=True, exist_ok=True)
            case = dict(case)
            case.setdefault("app_dir", str(root / "home"))
            case.setdefault("config_file", str(root / "home" / "config.toml"))
            case.setdefault("engine_log", str(root / "home" / "engine.log"))
            payload = mask(call_collect(case, tmp), tmp)
            # 异常类名不进契约（§10.2）：`missing[].reason` 里的 `RuntimeError: …` 只掩前缀
            for item in payload["bundle"]["missing"]:
                item["reason"] = EXC_PREFIX_RE.sub(r"\1<ERR>: ", item["reason"])
            out["collect"][case["id"]] = payload

        out["write_bundle"] = {}
        for case in cases["write_bundle_cases"]:
            out["write_bundle"][case["id"]] = mask(call_write_bundle(case, tmp), tmp)

        out["summary"] = {}
        for case in cases["summary_cases"]:
            bundle = D.Bundle()
            for name, text in (case.get("files") or {}).items():
                if case.get("pad") and name == "a.txt":
                    text = text + "x" * int(case["pad"])
                bundle.add_text(name, text)
            for item in (case.get("missing") or []):
                bundle.skip(item["item"], item["reason"])
            out["summary"][case["id"]] = D.summary(bundle)

        out["is_empty_dir"] = {}
        for case in cases["is_empty_dir_cases"]:
            root = pathlib.Path(tmp) / ("ed-" + case["id"])
            root.mkdir(parents=True, exist_ok=True)
            if case.get("file"):
                (root / "f.txt").write_text("x", encoding="utf-8")
            if case.get("missing"):
                root = root / "nope"
            out["is_empty_dir"][case["id"]] = D.is_empty_dir(root)

        with patched({"environ": {"DEPLOYFIX_HOME": "<TMP>/custom"}}, tmp):
            out["env_hint"] = D._env_hint()
    return {
        "note": "由 regen.py 跑参考实现（配置/版本/时间/平台/控制台/引擎/工具链/会话/自检注入）生成，"
                "**不要手改**",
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
        ("redact_toml", "redact", "anonymize", "tail_bytes", "collect", "write_bundle",
         "summary", "is_empty_dir")))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
