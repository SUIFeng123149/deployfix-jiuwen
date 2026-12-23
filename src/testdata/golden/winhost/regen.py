"""Windows 宿主原语金标的参考侧生成器（python: src/deployfix/winhost.py）。

用法（ext4 沙盒里跑，输出写回 D:）：
  python3 testdata/golden/winhost/regen.py \
      --out-dir /mnt/d/.new_project/deployfix/testdata/golden/winhost

三段：
  - **宿主事实 / 工具定位**：monkeypatch `native_windows`、`_is_wsl`、`shutil.which`，
    矩阵式地钉住 `is_windows`/`interop_only`/`host_os`/`windows_exe`/`which_tool`；
  - **解析器**：纯函数 + 真样本（中文 Windows 11 实测）；
  - **命令形态**：monkeypatch `run_windows` 成"按 argv 命中罐头输出"的假 runner，并**记录 argv** ——
    于是"taskkill 到底带不带 /T /F""第一次 netstat 解析不出会不会重试 TCP-only"这类
    只能在 Windows 上看到的行为，在这里就是可对账的字节。
另外 `TZ=UTC` 固定住（`_parse_cim_datetime` 的本地时间串要折成 epoch，两边都用 UTC 才确定）。
"""
from __future__ import annotations

import argparse
import contextlib
import json
import os
import pathlib
import sys
import tempfile
import time
import types

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]
sys.path.insert(0, str(ROOT.parent / "python-reference"))   # `_ref`（参考实现已归档）
from _ref import ensure_on_path  # noqa: E402  （找不到会响亮回错，绝不静默）

ensure_on_path()

from deployfix import winhost as W  # noqa: E402

FACTS: dict = {}
CALLS: list = []


def facts_of(cases: dict, case: dict) -> dict:
    if "facts" not in case:
        return {}
    for item in cases["host_facts"]:
        if item["id"] == case["facts"]:
            return item
    raise SystemExit(f"未知 facts：{case['facts']}")


@contextlib.contextmanager
def patched(facts: dict):
    """把宿主事实与命令执行都换成注入版（宿主事实为空 = 保持真实宿主）。"""
    global FACTS, CALLS
    saved = (W.native_windows, W._is_wsl, W.shutil.which, W.run_windows)
    table = dict(facts.get("which") or {})
    canned = {}

    def fake_which(name):                       # Python 的 shutil.which 找不到返回 None
        return table.get(name)

    def fake_run_windows(args, *, timeout=15):
        CALLS.append(list(args))
        key = tuple(args)
        if not table:
            return -1, ""                        # 工具都找不到 → 与真实现一致（不装样子）
        return canned.get(key, (-1, ""))

    if facts:
        W.native_windows = lambda: bool(facts.get("native"))
        W._is_wsl = lambda: bool(facts.get("is_wsl"))
        W.shutil.which = fake_which
    W.run_windows = fake_run_windows
    FACTS = facts
    try:
        yield canned
    finally:
        W.native_windows, W._is_wsl, W.shutil.which, W.run_windows = saved
        FACTS, CALLS = {}, []


def load_canned(case: dict) -> dict:
    out = {}
    for item in case.get("canned", []):
        argv = [item["argv"][0]]
        out[tuple(item["argv"])] = (item["code"], item["output"])
        _ = argv
    return out


def facts_dump(facts: dict) -> dict:
    """宿主事实的结论（注意 `is_windows` 与 `native_windows` 是两件事）。"""
    return {
        "native_windows": W.native_windows(),
        "is_wsl": W._is_wsl(),
        "interop_only": W.interop_only(),
        "is_windows": W.is_windows(),
        "host_os": W.host_os(),
        "interop_available": W.interop_available(),
    }


def command_case(cases: dict, case: dict) -> dict:
    facts = facts_of(cases, case)
    with patched(facts) as canned:
        canned.update(load_canned(case))
        fn = getattr(W, case["fn"])
        args = dict(case.get("args") or {})
        if case["fn"] == "_int_or_none":
            result = [fn(value) for value in args.pop("values")]
        elif case["fn"] == "summarize":
            result = fn()
        else:
            result = fn(**args)
        argvs = list(CALLS)
        CALLS.clear()
    return {"argv": argvs, "result": jsonable(result)}


def jsonable(value):
    """把结果折成可 JSON 化的形状（None 保留为 null —— 它是契约的一部分）。"""
    if isinstance(value, tuple):
        return [jsonable(item) for item in value]
    if isinstance(value, dict):
        return {str(key): jsonable(item) for key, item in value.items()}
    if isinstance(value, list):
        return [jsonable(item) for item in value]
    return value


class _FakeDLL:
    """假的 `kernel32`/`user32`（只够 `console_state` / `ensure_hidden_console` 用）。"""

    def __init__(self, state: dict):
        self._state = state

    def GetConsoleWindow(self):
        if self._state.get("get_console_raises"):
            raise OSError("查不到控制台")
        return int(self._state.get("console_hwnd") or 0)

    def IsWindowVisible(self, _hwnd):
        return bool(self._state.get("window_visible"))

    def AllocConsole(self):
        if not self._state.get("alloc_ok"):
            return 0
        self._state["console_hwnd"] = int(self._state.get("alloc_hwnd") or 0)
        return 1

    def ShowWindow(self, hwnd, command):
        self._state.setdefault("show_calls", []).append([int(hwnd), int(command)])
        return 1


class _FakeCtypes(types.ModuleType):
    """假的 `ctypes` 模块（`WinDLL` 返回假 DLL）—— 真机行为由 Windows 上的验收兜底。"""

    def __init__(self, state: dict):
        super().__init__("ctypes")
        self._state = state

    def WinDLL(self, _name, use_last_error=False):
        _ = use_last_error
        return _FakeDLL(self._state)


@contextlib.contextmanager
def patched_gui(case: dict):
    """换掉 GUI 原语的输入面：`os`（name/environ/getpid）、`sys`（frozen）、`ctypes`、native_windows。"""
    state = {
        "console_hwnd": int(case.get("console_hwnd") or 0),
        "window_visible": bool(case.get("window_visible")),
        "alloc_ok": bool(case.get("alloc_ok")),
        "alloc_hwnd": int(case.get("alloc_hwnd") or 0),
        "get_console_raises": bool(case.get("get_console_raises")),
    }
    saved = (W.os, W.sys, W.native_windows, sys.modules.get("ctypes"))
    native = bool(case.get("native", True))
    W.os = types.SimpleNamespace(name=("nt" if native else "posix"),
                                 environ=dict(case.get("environ") or {}),
                                 getpid=lambda: int(case.get("getpid") or 4321))
    frozen = case.get("frozen")
    W.sys = types.SimpleNamespace(**({"frozen": frozen} if frozen is not None else {}))
    W.native_windows = lambda: native
    sys.modules["ctypes"] = _FakeCtypes(state)
    try:
        yield state
    finally:
        W.os, W.sys, W.native_windows = saved[0], saved[1], saved[2]
        if saved[3] is None:
            sys.modules.pop("ctypes", None)
        else:
            sys.modules["ctypes"] = saved[3]


def gui_show_case(case: dict) -> dict:
    """`show_hidden_gui_window`：枚举/显示/睡/钟全注入，于是"等到超时"也能确定性地跑。"""
    rows = [dict(row) for row in (case.get("windows") or [])]
    shown: list = []
    sleeps: list = []
    ticks = {"now": 0.0}

    def show_window(hwnd):
        shown.append(int(hwnd))
        return bool(case.get("show_ok", True))

    def sleep(seconds):
        sleeps.append(round(float(seconds), 4))
        ticks["now"] += float(case.get("tick", 1.0))

    kwargs: dict = {
        "pid": case.get("pid"),
        "title": case.get("title") or "",
        "class_prefix": case.get("class_prefix", "WindowsForms10"),
        "timeout": float(case.get("timeout", 20.0)),
        "interval": float(case.get("interval", 0.4)),
        "show_window": show_window,
        "sleep": sleep,
        "clock": lambda: ticks["now"],
    }
    if case.get("inject_enumerate", True):
        kwargs["enumerate_windows"] = lambda: [dict(row) for row in rows]
    with patched_gui(case):
        result = W.show_hidden_gui_window(**kwargs)
    return {"result": result, "shown": shown, "sleeps": sleeps}


def crlf_case(case: dict) -> dict:
    with tempfile.TemporaryDirectory(prefix="df-crlf-") as tmp:
        home = pathlib.Path(tmp)
        paths = []
        for name, content in case["files"].items():
            path = home / name
            path.write_bytes(content.encode("utf-8"))
            paths.append(path)
        messages = []
        fixed = W.enable_crlf_safe_scripts(paths, say=messages.append)
        contents = {
            name: (home / name).read_bytes().decode("utf-8")
            for name in case["files"]
        }
        return {
            "fixed": [path.name for path in fixed],
            "messages": messages,
            "contents": contents,
        }


def build(cases: dict) -> dict:
    """跑一遍参考实现。

    **TZ 必须还原**：`_parse_cim_datetime` 会把本地时间串折成 epoch，所以这里固定成 UTC；
    但这个函数也会被 `tests/test_go_golden.py` 在**同一个 pytest 进程**里调用 ——
    不还原就会把后面所有域（http/cli 的金标里有本地时间字符串）一起带偏（本轮踩到过一次）。
    """
    saved_tz = os.environ.get("TZ")
    os.environ["TZ"] = "UTC"
    with contextlib.suppress(AttributeError):
        time.tzset()
    try:
        host = {}
        for facts in cases["host_facts"]:
            with patched(facts):
                host[facts["id"]] = facts_dump(facts)

        exe = {}
        for case in cases["exe_cases"]:
            facts = facts_of(cases, case)
            with patched(facts):
                exe[case["id"]] = {
                    "windows_exe": W.windows_exe(case["name"]) or "",
                    "which_tool": W.which_tool(case["name"]) or "",
                }

        parsers = {}
        for case in cases["parser_cases"]:
            fn = getattr(W, case["fn"])
            parsers[case["id"]] = jsonable(fn(case["text"]))

        commands = {case["id"]: command_case(cases, case) for case in cases["command_cases"]}
        crlf = {case["id"]: crlf_case(case) for case in cases["crlf_cases"]}

        gui_console = {}
        for case in cases["gui_console_cases"]:
            with patched_gui(case):
                gui_console[case["id"]] = jsonable(W.console_state())
        gui_ensure = {}
        for case in cases["gui_ensure_cases"]:
            with patched_gui(case) as state:
                result = bool(W.ensure_hidden_console())
                gui_ensure[case["id"]] = {"result": result,
                                          "show_calls": state.get("show_calls") or []}
        gui_show = {case["id"]: gui_show_case(case) for case in cases["gui_show_cases"]}
    finally:
        if saved_tz is None:
            os.environ.pop("TZ", None)
        else:
            os.environ["TZ"] = saved_tz
        with contextlib.suppress(AttributeError):
            time.tzset()

    return {
        "note": "由 regen.py monkeypatch 参考实现生成（宿主事实/命令执行都是注入的），**不要手改**",
        "timezone": "UTC",
        "host": host,
        "exe": exe,
        "parsers": parsers,
        "commands": commands,
        "crlf": crlf,
        "gui_console": gui_console,
        "gui_ensure": gui_ensure,
        "gui_show": gui_show,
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
    print(f"已写 expected.json：host {len(expected['host'])}、exe {len(expected['exe'])}、"
          f"parsers {len(expected['parsers'])}、commands {len(expected['commands'])}、"
          f"crlf {len(expected['crlf'])}、gui_console {len(expected['gui_console'])}、"
          f"gui_ensure {len(expected['gui_ensure'])}、gui_show {len(expected['gui_show'])}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
