from __future__ import annotations

import argparse
import contextlib
import json
import os
import pathlib
import sys
import types

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]
sys.path.insert(0, str(ROOT.parent / "python-reference"))
from _ref import ensure_on_path  # noqa: E402  （找不到会响亮回错，绝不静默）

ensure_on_path()

from deployfix import capabilities as CAP  # noqa: E402
from deployfix import config as CFG  # noqa: E402
from deployfix import container_env as CE  # noqa: E402
from deployfix import proc as PROC  # noqa: E402
from deployfix import setup_wizard as M  # noqa: E402
from deployfix.preflight import selfcheck as SC  # noqa: E402

RESOURCES: tuple = ()

# ── 记账（`calls`）────────────────────────────────────────────────────────────
CALLS: list = []
PYHOME = str(pathlib.Path.home())
EXE = str(sys.executable)
DEFAULT_HOME = "/home/tester"


def rec(op: str, *payload) -> None:
    """`calls` 记账宏：一条调用 = `{op: 参数}`（一个参数）或 `{op: [参数, …]}`（多个）。"""
    if len(payload) == 0:
        CALLS.append({op: True})
    elif len(payload) == 1:
        CALLS.append({op: jsonable(payload[0])})
    else:
        CALLS.append({op: [jsonable(item) for item in payload]})


def jsonable(value):
    if isinstance(value, pathlib.PurePath):
        return str(value)
    if isinstance(value, tuple):
        return [jsonable(item) for item in value]
    if isinstance(value, (set, frozenset)):
        return sorted([jsonable(item) for item in value], key=lambda item: str(item))
    if isinstance(value, bytes):
        return value.decode("utf-8", "replace")
    if isinstance(value, dict):
        return {str(key): jsonable(item) for key, item in value.items()}
    if isinstance(value, list):
        return [jsonable(item) for item in value]
    return value


def _mask(text, home: str) -> str:
    out = str(text)
    pairs = [(home, "<HOME>"), (PYHOME, "<HOME>"), (EXE, "<EXE>")]
    interpreter = pathlib.Path(EXE)
    pairs.extend((str(interpreter.parent / stem), "<EXE>")
                 for stem in ("python", "python3",
                              f"python{sys.version_info.major}.{sys.version_info.minor}"))
    with contextlib.suppress(Exception):
        pairs.append((str(interpreter.resolve()), "<EXE>"))
    with contextlib.suppress(Exception):
        import getpass

        pairs.append((str(getpass.getuser()), "<USER>"))
    with contextlib.suppress(Exception):
        import socket

        pairs.append((str(socket.gethostname()), "<HOST>"))
    with contextlib.suppress(Exception):
        import platform as _pl

        pairs.append((str(_pl.node()), "<HOST>"))
    pairs.sort(key=lambda item: -len(item[0]))
    for needle, replacement in pairs:
        if needle:
            out = out.replace(needle, replacement)
    return out


def _mask_obj(value, home: str):
    if isinstance(value, dict):
        return {str(_mask(key, home)): _mask_obj(item, home) for key, item in value.items()}
    if isinstance(value, list):
        return [_mask_obj(item, home) for item in value]
    if isinstance(value, str):
        return _mask(value, home)
    return value


def _live_sensitive() -> list:
    out = [PYHOME, EXE]
    with contextlib.suppress(Exception):
        import getpass

        out.append(str(getpass.getuser()))
    with contextlib.suppress(Exception):
        import socket

        out.append(str(socket.gethostname()))
    with contextlib.suppress(Exception):
        import platform as _pl

        out.append(str(_pl.node()))
    return [item for item in out if item and len(item) >= 3]


def _put(table: dict, key: str, value) -> None:
    if key in table:
        raise AssertionError(f"_snapshot 键名撞车：{key}")
    table[key] = value


# ── 假件 ────────────────────────────────────────────────────────────────────

class _FakeEnv:
    """假 `container_env.ContainerEnv`：本模块只读它的 `desktop_path` 一格。"""

    def __init__(self, desktop_path: str):
        self.desktop_path = desktop_path


_ISFILE = {"armed": False, "value": False, "real": os.path.isfile}


def _fake_isfile(path):
    if _ISFILE["armed"]:
        rec("isfile", str(path))
        return bool(_ISFILE["value"])
    return _ISFILE["real"](path)


def _make_which(case: dict):
    found = [str(name) for name in (case.get("which") or [])]

    def which(name):
        rec("which", str(name))
        return ("/fake/bin/" + str(name)) if str(name) in found else None

    return which


def _make_probe(case: dict):
    probe = case.get("probe") or {}

    def prober():
        rec("probe", True)
        if probe.get("raise"):
            raise RuntimeError("容器环境探测失败")
        return _FakeEnv(str(probe.get("desktop_path") or ""))

    return prober


def _make_say():
    def say(message):
        rec("say", str(message))

    return say


def _make_ask(answer: str):
    def ask(prompt):
        rec("ask", str(prompt))
        return answer

    return ask


def _make_set_key(case: dict):
    path = pathlib.Path(str(case.get("set_key_path") or (DEFAULT_HOME + "/.config/deployfix/"
                                                         "config.toml")))

    def set_key(value):
        rec("set_key", str(value))
        if case.get("set_key_raises"):
            raise RuntimeError(str(case["set_key_raises"]))
        return path

    return set_key


def _make_run_text(case: dict):
    def run_text(argv, **kwargs):
        rec("run_text", [str(item) for item in argv], kwargs.get("timeout"))
        spec = case.get("proc") or {}
        if spec.get("raise"):
            raise RuntimeError(str(spec["raise"]))
        return types.SimpleNamespace(returncode=int(spec.get("rc") or 0),
                                     stdout=str(spec.get("stdout") or ""),
                                     stderr=str(spec.get("stderr") or ""))

    return run_text


def _make_run_selfcheck(case: dict):
    spec = case.get("report") or {}
    checks = [SC.Check(key=str(item.get("key") or ""), title=str(item.get("title") or ""),
                       status=str(item.get("status") or ""), detail=str(item.get("detail") or ""),
                       fix=str(item.get("fix") or ""), fixed=bool(item.get("fixed")),
                       manual=bool(item.get("manual")))
              for item in (spec.get("checks") or [])]
    report = SC.Report(checks=checks)

    def run_selfcheck(*, project_root=None, env=None, config=None, compose_path=None, images=(),
                      ports=(), mem_mb=0, disk_gb=0.0, compose_required=False, auto_fix=True,
                      auto_pull=True, auto_remap_ports=True, auto_start_docker=True,
                      auto_install_tools=True, tool_installer=None, pull_timeout_s=600,
                      daemon_wait_s=120, mirrors=(), platform=None, deploy_method="",
                      deploy_mode="auto", local_viable=False, runner=None, prober=None,
                      sleeper=None, progress=None):
        rec("selfcheck", {"project_root": project_root, "auto_fix": auto_fix,
                          "has_config": config is not None})
        if progress is not None and spec.get("progress"):
            progress(str(spec["progress"]))
        return report

    return run_selfcheck


def _make_build_caps(case: dict):
    def build_caps(config):
        rec("build_caps", True)
        return dict(case.get("caps") or {})

    return build_caps


def _make_load_config(case: dict):
    def load_config():
        rec("load_config", True)
        return dict(case.get("load_config") or {})

    return load_config


# ── 注入 / 还原 ──────────────────────────────────────────────────────────────
def _snapshot() -> dict:
    saved: dict = {}
    _put(saved, "sc_run_selfcheck", SC.run_selfcheck)
    _put(saved, "proc_run_text", PROC.run_text)
    _put(saved, "cfg_set_llm_api_key", CFG.set_llm_api_key)
    _put(saved, "cfg_load_config", CFG.load_config)
    _put(saved, "cfg_config_file", CFG.CONFIG_FILE)
    _put(saved, "ce_probe", CE.probe)
    _put(saved, "cap_build_capabilities", CAP.build_capabilities)
    _put(saved, "os_path_isfile", os.path.isfile)
    return saved


ORIGINALS = _snapshot()


@contextlib.contextmanager
def injected(case: dict):
    saved = _snapshot()
    SC.run_selfcheck = _make_run_selfcheck(case)
    PROC.run_text = _make_run_text(case)
    CFG.set_llm_api_key = _make_set_key(case)
    CFG.load_config = _make_load_config(case)
    CFG.CONFIG_FILE = str(case.get("config_file")
                          or (DEFAULT_HOME + "/.config/deployfix/config.toml"))
    CE.probe = _make_probe(case)
    CAP.build_capabilities = _make_build_caps(case)
    os.path.isfile = _fake_isfile
    CALLS.clear()
    try:
        yield
    finally:
        SC.run_selfcheck = saved["sc_run_selfcheck"]
        PROC.run_text = saved["proc_run_text"]
        CFG.set_llm_api_key = saved["cfg_set_llm_api_key"]
        CFG.load_config = saved["cfg_load_config"]
        CFG.CONFIG_FILE = saved["cfg_config_file"]
        CE.probe = saved["ce_probe"]
        CAP.build_capabilities = saved["cap_build_capabilities"]
        os.path.isfile = saved["os_path_isfile"]
        _ISFILE["armed"] = False
        CALLS.clear()


def _assert_restored() -> None:
    now = _snapshot()
    if set(now) != set(ORIGINALS):
        raise AssertionError("_snapshot 的键集变了："
                             + "、".join(sorted(set(now) ^ set(ORIGINALS))))
    leaked = [name for name, value in ORIGINALS.items() if now[name] is not value]
    if CALLS:
        leaked.append("CALLS")
    if leaked:
        raise AssertionError("regen 没有还原这些模块级名字：" + "、".join(leaked))


DISPATCH: dict = {}


def _register(name):
    def wrapper(fn):
        DISPATCH[name] = fn
        return fn
    return wrapper


@_register("os_key")
def _c_os_key(case):
    """平台归一：`darwin/mac/macos/osx` / `win*` / 其余（空串与 None 都落到 linux）。"""
    return M.os_key(case.get("system"))


@_register("backend_spec")
def _c_backend_spec(case):
    return M._backend_spec(str(case.get("backend") or ""))


@_register("backend_row")
def _c_backend_row(case):
    return M._backend_row(dict(case.get("caps") or {}), str(case.get("backend") or ""))


@_register("provisioning_plan")
def _c_provisioning_plan(case):
    plan = M.provisioning_plan(str(case.get("backend") or ""), dict(case.get("caps") or {}),
                               system=case.get("system"), which=_make_which(case))
    return None if plan is None else plan.to_dict()


@_register("start_plan")
def _c_start_plan(case):
    _ISFILE["armed"] = True
    _ISFILE["value"] = bool((case.get("probe") or {}).get("isfile", True))
    try:
        out = M.start_plan(str(case.get("backend") or ""), dict(case.get("caps") or {}),
                           system=case.get("system"), which=_make_which(case),
                           probe_env=_make_probe(case))
    finally:
        _ISFILE["armed"] = False
    return out


@_register("llm_step")
def _c_llm_step(case):
    answer = case.get("ask")
    result = M.llm_step(dict(case.get("caps") or {}), config=dict(case.get("config") or {}),
                        interactive=bool(case.get("interactive")),
                        ask=None if answer is None else _make_ask(str(answer)),
                        say=_make_say())
    return result.to_dict()


@_register("container_step")
def _c_container_step(case):
    provisioner = None
    if case.get("provisioner") is not None:
        spec = case["provisioner"]

        def provisioner(key, _spec=spec):
            rec("provisioner", str(key))
            if _spec.get("raise"):
                raise RuntimeError(str(_spec["raise"]))
            return bool(_spec.get("ok")), str(_spec.get("message") or "")

    runner = None
    if case.get("runner") is not None:
        spec = case["runner"]

        def runner(argv, timeout, _spec=spec):
            rec("runner", [str(item) for item in argv], int(timeout))
            if _spec.get("raise"):
                raise RuntimeError(str(_spec["raise"]))
            return None

    answer = case.get("ask")
    result = M.container_step(dict(case.get("caps") or {}),
                              interactive=bool(case.get("interactive")),
                              ask=None if answer is None else _make_ask(str(answer)),
                              say=_make_say(), runner=runner, provisioner=provisioner,
                              system=case.get("system"), which=_make_which(case))
    return result.to_dict()


@_register("selfcheck_step")
def _c_selfcheck_step(case):
    config = case.get("config")
    result = M.selfcheck_step(dict(config) if isinstance(config, dict) else None,
                              say=_make_say(), fix=bool(case.get("fix", True)), runner=None)
    return result.to_dict()


@_register("run_setup")
def _c_run_setup(case):
    provisioner = None
    if case.get("provisioner") is not None:
        spec = case["provisioner"]

        def provisioner(key, _spec=spec):
            rec("provisioner", str(key))
            if _spec.get("raise"):
                raise RuntimeError(str(_spec["raise"]))
            return bool(_spec.get("ok")), str(_spec.get("message") or "")

    answer = case.get("ask")
    config = case.get("config")
    result = M.run_setup(dict(config) if isinstance(config, dict) else None,
                         interactive=bool(case.get("interactive")),
                         say=_make_say(),
                         ask=None if answer is None else _make_ask(str(answer)),
                         runner=None, provisioner=provisioner,
                         system=case.get("system"),
                         with_selfcheck=bool(case.get("with_selfcheck", True)),
                         build_caps=_make_build_caps(case))
    return result.to_dict()


@_register("run_provision")
def _c_run_provision(case):
    runner = None
    if case.get("runner") is not None:
        spec = case["runner"]

        def runner(argv, _spec=spec):
            rec("runner", [str(item) for item in argv])
            if _spec.get("raise"):
                raise RuntimeError(str(_spec["raise"]))
            out = str(_spec.get("stdout") or "") + str(_spec.get("stderr") or "")
            return int(_spec.get("rc") or 0), out

    ok, message = M.run_provision(str(case.get("backend") or ""), case.get("command"),
                                  runner=runner, timeout=int(case.get("timeout") or 900))
    return [bool(ok), str(message)]


def run_case(case: dict, home: str) -> dict:
    CALLS.clear()
    with injected(case):
        fn = case["fn"]
        if fn not in DISPATCH:
            raise AssertionError(f"未知 fn：{fn}")
        try:
            result = DISPATCH[fn](case)
        except Exception:
            result = {"error": "<EXC>"}
        calls = jsonable([dict(item) for item in CALLS])
    CALLS.clear()
    return {"result": _mask_obj(jsonable(result), home), "calls": _mask_obj(calls, home)}


def _self_check(cases: dict, expected: dict) -> None:
    ids = [str(case.get("id") or "") for case in cases.get("cases", [])]
    if any(not item for item in ids):
        raise AssertionError("有用例没有 id")
    duplicates = sorted({item for item in ids if ids.count(item) > 1})
    if duplicates:
        raise AssertionError("用例 id 重复：" + "、".join(duplicates))
    got = set(expected.get("cases", {}))
    want = set(ids)
    if got != want:
        raise AssertionError(f"expected 与 cases 的键不相等：缺失 {sorted(want - got)}；"
                             f"多余 {sorted(got - want)}")
    if len(ids) != len(want):
        raise AssertionError(f"用例条数对不上：cases {len(ids)} / 唯一 {len(want)}")


def build(cases: dict) -> dict:
    home = str(cases.get("home") or DEFAULT_HOME)
    forbidden = [item for item in _live_sensitive() if item != home]
    out = {}
    leaked = []
    for case in cases.get("cases", []):
        row = run_case(case, home)
        out[str(case["id"])] = row
        blob = json.dumps(row, ensure_ascii=False)
        leaked.extend(f"{case['id']}:<敏感值 {len(needle)} 字符>"
                      for needle in forbidden if needle in blob)
    _assert_restored()
    if leaked:
        raise AssertionError("敏感值泄漏进金标：" + "、".join(leaked))
    return {
        "note": "由 regen.py 跑参考实现（`src/deployfix/setup_wizard.py`，11 个公开名）生成；"
                "注入面：假 which / 假 `container_env.probe` / 假 `os.path.isfile`（只在 "
                "start_plan 期间武装）/ 假 `config.set_llm_api_key` / 假 "
                "`preflight.selfcheck.run_selfcheck`（喂**真** `Report`）/ 假 `proc.run_text` / "
                "假 `capabilities.build_capabilities`（安全网）/ 假 `config.load_config` + "
                "覆写 `config.CONFIG_FILE`。**一次真子进程、一次真写盘、一次真出网、一次真探测"
                "都没有**。生产闸门（`DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS` / "
                "`DEPLOYFIX_SETUPWIZARD_ALLOW_WRITE`）**不进本域契约**：重放走的永远是注入的假件，"
                "闸门关着时零落痕由 `assembly_test.go` 与真机 `acceptance/50` 单独钉。"
                "敏感值已掩码，**不要手改**",
        "cases": out,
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

    if M.__name__ != "deployfix.setup_wizard" or not hasattr(M, "run_setup"):
        raise SystemExit(f"参考实现 import 错了：{M!r}")

    cases = json.loads((HERE / "cases.json").read_text(encoding="utf-8"))
    files = artifacts(cases, out_dir=pathlib.Path(opts.out_dir))
    expected = json.loads(files[pathlib.Path(opts.out_dir) / "expected.json"])
    _self_check(cases, expected)
    print(f"自核：cases {len(expected['cases'])} 条，id 唯一 + expected 键逐个相等 ✓")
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
    print(f"已写 expected.json：cases {len(expected['cases'])} 条")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
