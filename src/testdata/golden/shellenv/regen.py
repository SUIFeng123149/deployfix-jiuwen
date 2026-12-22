"""Shell 语义分流金标的参考侧生成器（python: src/deployfix/shellenv.py）。

用法（ext4 沙盒里跑，输出写回 D:）：
  python3 testdata/golden/shellenv/regen.py \
      --out-dir /mnt/d/.new_project/deployfix/testdata/golden/shellenv

**所有平台判定都靠注入的 which 表**：金标因此不依赖"跑生成器的机器装了什么"。
两处路径类输出做归一（否则每次跑都不同）：
  - 临时目录前缀 → `<TMP>`（脚本夹具放在临时目录里）；
  - `sys.executable` → `<PYTHON>`（Python 用它跑 `.py`；Go 侧没有对应物，见下）。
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

from deployfix import shellenv as S  # noqa: E402

TMP_PREFIX = "<TMP>"


def make_which(table):
    """假 which：查表（找不到返回 None，与 shutil.which 一致）。"""
    return lambda name: table.get(name) or None


def table_of(cases: dict, case: dict):
    which = case.get("which")
    if which is None:
        return {}
    if isinstance(which, dict):          # 内联小表
        return which
    return cases["which_tables"][which]


def normalize(text: str, tmp_dir: str) -> str:
    """把临时目录与 Python 解释器路径归一成 `<TMP>` / `<PYTHON>`。"""
    out = str(text).replace(tmp_dir, TMP_PREFIX)
    out = out.replace(tmp_dir.replace("\\", "/"), TMP_PREFIX)
    out = out.replace(str(pathlib.Path(sys.executable)), "<PYTHON>")
    out = out.replace(str(pathlib.Path(sys.executable).resolve()), "<PYTHON>")
    return out


def normalize_value(value, tmp_dir: str):
    if isinstance(value, str):
        return normalize(value, tmp_dir)
    if isinstance(value, list):
        return [normalize_value(item, tmp_dir) for item in value]
    if isinstance(value, dict):
        return {key: normalize_value(item, tmp_dir) for key, item in value.items()}
    return value


def case_text(case: dict) -> str:
    """`text` 或 `text_repeat`（造"刚好在 [:20000] 边界两侧"的长文本）。"""
    if "text" in case:
        return case["text"]
    repeat = case["text_repeat"]
    return repeat["char"] * repeat["count"] + repeat.get("suffix", "")


def err(exc: BaseException) -> dict:
    """报错只记**类型**（文案不进契约，见 docs/go-architecture.md §10.2）。"""
    return {"result": "error", "error": type(exc).__name__}


def call(fn, *args, **kwargs) -> dict:
    try:
        value = fn(*args, **kwargs)
    except Exception as exc:                      # noqa: BLE001 — 如实记录
        return err(exc)
    if isinstance(value, tuple):
        return {"result": "tuple", "value": [str(v) for v in value]}
    if isinstance(value, list):
        return {"result": "list", "value": [str(v) for v in value]}
    if isinstance(value, dict):
        return {"result": "dict", "value": {str(k): str(v) for k, v in value.items()}}
    if value is None:
        return {"result": "none"}
    if isinstance(value, bool):
        return {"result": "bool", "value": value}
    return {"result": "scalar", "value": str(value)}


def build_fixtures(root: pathlib.Path, files: dict) -> None:
    for name, content in files.items():
        (root / name).write_text(content, encoding="utf-8")


def build(cases: dict) -> dict:
    with tempfile.TemporaryDirectory(prefix="df-shellenv-") as tmp:
        tmp_dir = str(pathlib.Path(tmp))
        fixtures = pathlib.Path(tmp)
        build_fixtures(fixtures, cases["fixture_files"])

        def w(case):
            return make_which(table_of(cases, case))

        def path_of(case) -> pathlib.Path:
            return fixtures / case["file"]

        def norm(value):
            return normalize_value(value, tmp_dir)

        expected: dict = {
            "note": "由 regen.py 从 src/deployfix/shellenv.py 生成，**不要手改**",
            "constants": {
                name: getattr(S, name) for name in cases["constant_names"]
            },
            "ps_error": {c["id"]: S.looks_like_ps_error(case_text(c))
                         for c in cases["ps_error_cases"]},
            "shell_kind": {c["id"]: S.shell_kind(platform_name=c["platform"], which=w(c))
                           for c in cases["shell_kind_cases"]},
            "powershell_exe": {c["id"]: S.powershell_exe(platform_name=c["platform"], which=w(c))
                               for c in cases["powershell_exe_cases"]},
            "pick_shell": {c["id"]: S.pick_shell(c["command"], platform_name=c["platform"], which=w(c))
                           for c in cases["pick_shell_cases"]},
            "shell_argv": {c["id"]: S.shell_argv(c["command"], platform_name=c["platform"],
                                                 shell=c["shell"], which=w(c))
                           for c in cases["shell_argv_cases"]},
            "split": {c["id"]: call(S.split_command_line, c["text"], platform_name=c["platform"])
                      for c in cases["split_cases"]},
            "operator": {c["id"]: S.find_shell_operator(c["text"])
                         for c in cases["operator_cases"]},
            "operator_problem": {c["id"]: S.operator_problem(c["operator"])
                                 for c in cases["operator_problem_cases"]},
            "mangled": {c["id"]: S.first_mangled_path(c["argv"]) for c in cases["mangled_cases"]},
            "merge": {c["id"]: call(S.merge_existing_path, c["tokens"],
                                    exists=lambda p, allowed=set(c["existing"]): p in allowed)
                      for c in cases["merge_cases"]},
            "plan": {c["id"]: plan_case(S, c) for c in cases["plan_cases"]},
            "script": {c["id"]: norm(S.script_argv(path_of(c), platform_name=c["platform"],
                                                   which=w(c)).to_dict())
                       for c in cases["script_cases"]},
            "script_display": {c["id"]: norm(S.script_argv(path_of(c), platform_name=c["platform"],
                                                           which=w(c)).display())
                               for c in cases["script_cases"]},
            "encoding_hint": {c["id"]: norm(S.script_encoding_hint(path_of(c),
                                                                   plan_with_tool(c, fixtures, w)))
                              for c in cases["encoding_hint_cases"]},
            "script_names": {c["id"]: list(S.default_script_names(platform_name=c["platform"]))
                             for c in cases["script_names_cases"]},
            "describe": {c["id"]: norm(S.describe(which=w(c), platform_name=c["platform"]))
                         for c in cases["describe_cases"]},
        }
        return expected


def plan_case(module, case: dict) -> dict:
    """`plan_command` 可能抛 ValueError（未闭合引号 / 结尾反斜杠）—— 如实记成 error 用例。"""
    try:
        plan = module.plan_command(case["argv"], platform_name=case["platform"],
                                   exists=lambda p, allowed=set(case["existing"]): p in allowed)
    except Exception as exc:                      # noqa: BLE001
        return err(exc)
    return plan_dump(plan)


def plan_with_tool(case: dict, fixtures: pathlib.Path, which):
    """`script_encoding_hint` 只看 plan.tool，这里造一个最小 plan（避免依赖别的分支）。"""
    return S.ScriptPlan(path=fixtures / case["file"], tool=case["tool"])


def plan_dump(plan) -> dict:
    return {"argv": list(plan.argv), "note": plan.note, "problem": plan.problem, "ok": plan.ok}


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
    counts = "、".join(f"{key} {len(value)}" if isinstance(value, dict) else f"{key}"
                       for key, value in expected.items() if key != "note")
    print(f"已写 expected.json：{counts}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
