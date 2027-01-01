from __future__ import annotations

import argparse
import contextlib
import json
import pathlib
import sys
import types

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]
sys.path.insert(0, str(ROOT.parent / "python-reference"))
from _ref import ensure_on_path  # noqa: E402  （找不到会响亮回错，绝不静默）

ensure_on_path()

from deployfix import docker_setup as DS  # noqa: E402

if DS.__name__ != "deployfix.docker_setup":
    raise SystemExit(f"参考实现 import 错了：{DS!r} != deployfix.docker_setup")

DESKTOP_PATH = str(DS.DOCKER_DESKTOP_EXE)

# ── 记账（`calls`）────────────────────────────────────────────────────────────
CALLS: list = []
CLOCK = {"now": 0.0}


def jsonable(value):
    if isinstance(value, pathlib.PurePath):
        return str(value)
    if isinstance(value, tuple):
        return [jsonable(item) for item in value]
    if isinstance(value, list):
        return [jsonable(item) for item in value]
    if isinstance(value, dict):
        return {str(key): jsonable(item) for key, item in value.items()}
    return value


def rec(op: str, *payload) -> None:
    if len(payload) == 0:
        CALLS.append({op: True})
    elif len(payload) == 1:
        CALLS.append({op: jsonable(payload[0])})
    else:
        CALLS.append({op: [jsonable(item) for item in payload]})


# ── 掩码 ──────────────────────────────────────────────────────────────────────
def _live_sensitive() -> list:
    out = []
    with contextlib.suppress(Exception):
        out.append(str(pathlib.Path.home()))
    import os
    for name in ("USERNAME", "USER", "LOGNAME"):
        value = os.environ.get(name) or ""
        if len(value) >= 3:
            out.append(value)
    with contextlib.suppress(Exception):
        import socket
        out.append(socket.gethostname())
    return [item for item in out if item]


def _mask(text) -> str:
    out = str(text)
    for needle in _live_sensitive():
        out = out.replace(needle, "<HOME>" if needle.startswith("/") or ":" in needle
                          else "<MASKED>")
    return out


def _mask_obj(value):
    if isinstance(value, str):
        return _mask(value)
    if isinstance(value, dict):
        return {_mask_obj(k): _mask_obj(v) for k, v in value.items()}
    if isinstance(value, list):
        return [_mask_obj(item) for item in value]
    return value


# ── 假件 ──────────────────────────────────────────────────────────────────────
def _put(table: dict, key: str, value) -> None:
    if key in table:
        raise AssertionError(f"_snapshot 键名撞车：{key}")
    table[key] = value


def _snapshot() -> dict:
    saved: dict = {}
    _put(saved, "DS.shutil", DS.shutil)
    _put(saved, "DS.os", DS.os)
    _put(saved, "DS.time", DS.time)
    _put(saved, "DS.DOCKER_DESKTOP_EXE", DS.DOCKER_DESKTOP_EXE)
    return saved


ORIGINALS = _snapshot()


def _assert_restored() -> None:
    now = _snapshot()
    if set(now) != set(ORIGINALS):
        raise AssertionError("_snapshot 的键集变了："
                             + "、".join(sorted(set(now) ^ set(ORIGINALS))))
    leaked = [name for name, value in ORIGINALS.items() if now[name] is not value]
    for name, value in (("CALLS", CALLS),):
        if value:
            leaked.append(name)
    if leaked:
        raise AssertionError("regen 没有还原这些模块级名字：" + "、".join(leaked))


class _FakeDesktop:

    def __init__(self, state: dict):
        self._state = state

    def exists(self) -> bool:
        rec("exists", DESKTOP_PATH)
        return bool(self._state.get("desktop"))

    def __str__(self) -> str:
        return DESKTOP_PATH

    def __fspath__(self) -> str:
        return DESKTOP_PATH


class _FakeEnviron:

    def __init__(self, values: dict):
        self._values = dict(values or {})

    def get(self, name, default=None):
        rec("environ", name)
        return self._values.get(name, default)


def _fake_which(state: dict):
    def which(name):
        rec("which", name)
        value = state.get(name)
        return value or None
    return which


def _fake_environ(state: dict):
    return _FakeEnviron(state.get("environ") or {})


def _after_install(state: dict) -> None:
    if state.get("docker_after"):
        state["docker"] = state["docker_after"]
    if state.get("desktop_after"):
        state["desktop"] = True
    if state.get("engine_ok_after"):
        state["engine_ok"] = True


def _fake_runner(state: dict):
    """假 `runner`：按用例声明的状态回答那几条命令，并把 argv + timeout 记进 `calls`。"""
    counter = {"version": 0}

    def run(argv, *, timeout=60):
        argv = [str(item) for item in argv]
        rec("run", argv, timeout)
        head = argv[0]
        docker_exe = state.get("docker") or ""
        if docker_exe and head == docker_exe and "version" in argv:
            counter["version"] += 1
            ready = bool(state.get("engine_ok"))
            after = int(state.get("ready_after") or 0)
            if after and counter["version"] >= after:
                ready = True
            if ready:
                return 0, state.get("engine_version") or ""
            return 1, state.get("engine_note") or ""
        if docker_exe and head == docker_exe and "compose" in argv:
            if state.get("compose_ok"):
                return 0, state.get("compose_version") or "Docker Compose version v2.29.0"
            return 1, ""
        if head == "sc":
            line = state.get("service_line") or ""
            return (0, line) if line else (1, "")
        if head == "net":
            return (0, "") if state.get("admin") else (2, "Access is denied.")
        if state.get("winget") and head == state["winget"]:
            _after_install(state)
            return int(state.get("winget_rc") or 0), state.get("winget_out") or ""
        if len(argv) >= 3 and argv[1] == "install" and argv[2] == "--quiet":
            _after_install(state)
            return int(state.get("installer_rc") or 0), state.get("installer_out") or ""
        return 1, ""

    return run


def _fake_downloader(state: dict):
    def downloader(url, target):
        rec("download", str(url), str(target))
        if state.get("download_fails"):
            raise OSError("连接被重置")
        return None
    return downloader


def _fake_launcher(state: dict):
    def launcher(path):
        rec("launch", str(path))
        if state.get("launch_fails"):
            raise OSError("Docker Desktop 起不来")
        return None
    return launcher


def _fake_say():
    def say(message):
        rec("say", str(message))
    return say


def _fake_sleep(seconds):
    CLOCK["now"] += float(seconds)


def _fake_time_module():
    return types.SimpleNamespace(time=lambda: CLOCK["now"], sleep=_fake_sleep)


@contextlib.contextmanager
def injected(state: dict):
    """把 `docker_setup` 的模块级机器面换成假件（`runner` 等由调用方传）。"""
    global CLOCK
    saved = _snapshot()
    CLOCK = {"now": 0.0}
    DS.shutil = types.SimpleNamespace(which=_fake_which(state))
    DS.os = types.SimpleNamespace(environ=_fake_environ(state), name=state.get("os_name") or "posix")
    DS.time = _fake_time_module()
    DS.DOCKER_DESKTOP_EXE = _FakeDesktop(state)
    try:
        yield
    finally:
        DS.shutil = saved["DS.shutil"]
        DS.os = saved["DS.os"]
        DS.time = saved["DS.time"]
        DS.DOCKER_DESKTOP_EXE = saved["DS.DOCKER_DESKTOP_EXE"]


DISPATCH: dict = {}


def _register(name):
    def wrapper(fn):
        DISPATCH[name] = fn
        return fn
    return wrapper


def _state(case: dict) -> dict:
    if "_state" not in case:
        case["_state"] = dict(case.get("state") or {})
    return case["_state"]


@_register("detect")
def _c_detect(case):
    state = _state(case)
    return DS.detect_docker(runner=_fake_runner(state),
                            environ=_fake_environ(state))


@_register("is_admin")
def _c_is_admin(case):
    state = _state(case)
    return DS.is_admin(runner=_fake_runner(state))


@_register("plan")
def _c_plan(case):
    """`plan_docker`（三档 + 文案 + 键序）。"""
    state = _state(case)
    return DS.plan_docker(runner=_fake_runner(state))


@_register("install")
def _c_install(case):
    """`install_docker`（五条出口 + `say` 逐字进度文本 + 结果 dict 的键序）。"""
    state = _state(case)
    wait = case.get("wait_s")
    kwargs = {"say": _fake_say(), "runner": _fake_runner(state),
              "downloader": _fake_downloader(state), "launcher": _fake_launcher(state)}
    if wait is not None:
        kwargs["wait_s"] = int(wait)
    return DS.install_docker(**kwargs)


@_register("relaunch")
def _c_relaunch(case):
    return DS.relaunch_as_admin([])


@_register("constants")
def _c_constants(case):
    return {
        "DOCKER_DESKTOP_EXE": str(DS.DOCKER_DESKTOP_EXE),
        "DOCKER_DESKTOP_URL": DS.DOCKER_DESKTOP_URL,
        "DOCKER_SERVICE": DS.DOCKER_SERVICE,
        "WINGET_ID": DS.WINGET_ID,
    }


def _run_case(case: dict) -> dict:
    CALLS.clear()
    state = _state(case)
    with injected(state):
        fn = case["fn"]
        if fn not in DISPATCH:
            raise AssertionError(f"未知 fn：{fn}")
        try:
            result = DISPATCH[fn](case)
        except Exception:
            result = {"error": "<EXC>"}
        calls = jsonable([dict(item) for item in CALLS])
    CALLS.clear()
    return {"result": jsonable(result), "calls": calls}


# ── 组装 ──────────────────────────────────────────────────────────────────────
GROUPS = (("detect_cases", "detect"), ("admin_cases", "admin"), ("plan_cases", "plan"),
          ("install_cases", "install"), ("misc_cases", "misc"))


def _assert_ids(cases: dict, groups: dict) -> None:
    for cases_key, expected_key in GROUPS:
        want = [str(case["id"]) for case in (cases.get(cases_key) or [])]
        if len(set(want)) != len(want):
            raise AssertionError(f"{cases_key}: cases 里有重复 id：{want}")
        got = list(groups[expected_key])
        if sorted(got) != sorted(want):
            raise AssertionError(
                f"{cases_key}: cases 与 expected 的键不相等：缺 {sorted(set(want) - set(got))}、"
                f"多 {sorted(set(got) - set(want))}")

        print(f"  自核 {expected_key}: {len(want)} 例（id ↔ expected 键逐个相等且唯一）")


def build(cases: dict) -> dict:
    home = str(cases.get("home") or "/home/tester")
    forbidden = [item for item in _live_sensitive() if item != home]
    buckets = {expected: {} for _, expected in GROUPS}
    for cases_key, expected_key in GROUPS:
        for case in cases.get(cases_key) or []:
            buckets[expected_key][str(case["id"])] = _mask_obj(_run_case(case))
    buckets["constants"] = _mask_obj({"result": _c_constants({}), "calls": []})
    _assert_restored()
    _assert_ids(cases, buckets)
    leaked = []
    for name, group in buckets.items():
        for case_id, row in group.items():
            blob = json.dumps(row, ensure_ascii=False)
            leaked.extend(f"{name}/{case_id}:<敏感值 {len(needle)} 字符>"
                          for needle in forbidden if needle in blob)
    if leaked:
        raise AssertionError("敏感值泄漏进金标：" + "、".join(leaked))
    return {
        "note": "由 regen.py 跑参考实现生成（`docker_setup.py` 242 行：真 detect_docker / "
                "is_admin / install_docker / plan_docker / relaunch_as_admin，"
                "**假 runner + 假下载器 + 假启动器 + 假 shutil/os/time/DOCKER_DESKTOP_EXE**）。"
                "**一次真子进程、一次真连接、一次真写盘都没有**；`calls` 冻的是**机器面的实参、"
                "次序与超时** + `say` 的逐字进度文本。时钟那一格不进 `calls`（口径见 regen.py 文件头 ①）。"
                "`relaunch_as_admin` 只冻非 Windows 那一支（Windows 那一支未迁，见文件头）。"
                "敏感值已掩码，**不要手改**",
        **buckets,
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
    total = sum(len(expected.get(key) or {}) for _, key in GROUPS)
    print(f"已写 expected.json：{total} 条（+ constants 1 条）")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
