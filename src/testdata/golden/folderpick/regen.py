from __future__ import annotations

import argparse
import contextlib
import io
import json
import pathlib
import sys
import types

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]
sys.path.insert(0, str(ROOT.parent / "python-reference"))
from _ref import ensure_on_path  # noqa: E402  （找不到会响亮回错，绝不静默）

ensure_on_path()

from deployfix import folder_pick as M  # noqa: E402

# 本域不拷任何资源文件（没有常量表要对账：`folder_pick.py` 的常量只有那句 prompt 文案，
# 它随 argv 逐字进契约）。
RESOURCES: tuple = ()

# ── 记账（`calls`）────────────────────────────────────────────────────────────
CALLS: list = []
PYHOME = str(pathlib.Path.home())
EXE = str(sys.executable)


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


def live_expand(value, home: str):
    """把用例里的 `<LIVE_HOME>` / `<REAL_HOME>` 换成真值（掩码必须被真值喂过）。"""
    if isinstance(value, str):
        return value.replace("<LIVE_HOME>", home).replace("<REAL_HOME>", PYHOME)
    if isinstance(value, dict):
        return {live_expand(key, home): live_expand(item, home) for key, item in value.items()}
    if isinstance(value, list):
        return [live_expand(item, home) for item in value]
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


class _FakeRoot:
    def __init__(self, case: dict):
        self._case = case

    def withdraw(self):
        return None

    def attributes(self, *_args, **_kwargs):
        if self._case.get("tk_attributes_raises"):
            raise RuntimeError("attributes 不支持")
        return None

    def destroy(self):
        if self._case.get("tk_destroy_raises"):
            raise RuntimeError("destroy 炸了")
        return None


def _fake_tkinter(case: dict) -> types.ModuleType:
    module = types.ModuleType("tkinter")

    def tk_factory():
        if case.get("tkinter") == "tk_raises":
            raise RuntimeError("no display name and no $DISPLAY environment variable")
        return _FakeRoot(case)

    filedialog = types.ModuleType("tkinter.filedialog")

    def askdirectory(initialdir=None, title="", mustexist=False):
        if case.get("askdirectory_raises"):
            raise RuntimeError("askdirectory 在坏掉的 Tk 上崩了")
        return case.get("askdirectory", "")

    filedialog.askdirectory = askdirectory
    module.Tk = tk_factory
    module.filedialog = filedialog
    return module


# ── 注入 / 还原 ──────────────────────────────────────────────────────────────
def _snapshot() -> dict:
    saved: dict = {}
    _put(saved, "mod_tkinter", sys.modules.get("tkinter"))
    _put(saved, "mod_tkinter_filedialog", sys.modules.get("tkinter.filedialog"))
    real_tk = sys.modules.get("tkinter")
    _put(saved, "attr_tkinter_filedialog",
         getattr(real_tk, "filedialog", None) if real_tk is not None else None)
    _put(saved, "sys_frozen", getattr(sys, "frozen", None))
    _put(saved, "sys_frozen_present", hasattr(sys, "frozen"))
    return saved


ORIGINALS = _snapshot()


@contextlib.contextmanager
def injected(case: dict):
    saved = _snapshot()
    real_tk = sys.modules.get("tkinter")
    mode = case.get("tkinter") or "ok"
    if mode == "missing":
        sys.modules["tkinter"] = None
        sys.modules.pop("tkinter.filedialog", None)
    else:
        fake = _fake_tkinter(case)
        sys.modules["tkinter"] = fake
        sys.modules["tkinter.filedialog"] = fake.filedialog
        if real_tk is not None:
            real_tk.filedialog = fake.filedialog   # 真包的属性也顶掉（属性命中的那条路）
    # 冻结产物那一支（`picker_command` 的两套 argv 里 Go 只有这一支）。
    sys.frozen = True
    CALLS.clear()
    try:
        yield
    finally:
        if saved["mod_tkinter"] is None:
            sys.modules.pop("tkinter", None)
        else:
            sys.modules["tkinter"] = saved["mod_tkinter"]
        if saved["mod_tkinter_filedialog"] is None:
            sys.modules.pop("tkinter.filedialog", None)
        else:
            sys.modules["tkinter.filedialog"] = saved["mod_tkinter_filedialog"]
        if real_tk is not None:
            if saved["attr_tkinter_filedialog"] is None:
                with contextlib.suppress(AttributeError):
                    del real_tk.filedialog
            else:
                real_tk.filedialog = saved["attr_tkinter_filedialog"]
        if saved["sys_frozen_present"]:
            sys.frozen = saved["sys_frozen"]
        else:
            with contextlib.suppress(AttributeError):
                del sys.frozen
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


class _Completed:
    def __init__(self, stdout: str, stderr: str, returncode: int):
        self.stdout = stdout
        self.stderr = stderr
        self.returncode = returncode


def make_runner(case: dict):
    def runner(argv, **kwargs):
        rec("run", [str(item) for item in argv], kwargs.get("timeout"))
        if case.get("raise") == "timeout":
            import subprocess

            raise subprocess.TimeoutExpired(cmd=argv, timeout=kwargs.get("timeout"))
        if case.get("raise") == "oserror":
            raise OSError("boom")
        run = case.get("run") or {}
        stdout = str(run.get("stdout") or "")
        if run.get("stdout_repeat"):
            char, count = run["stdout_repeat"]
            stdout = str(char) * int(count)
        return _Completed(stdout, str(run.get("stderr") or ""), int(run.get("rc") or 0))
    return runner


DISPATCH: dict = {}


def _register(name):
    def wrapper(fn):
        DISPATCH[name] = fn
        return fn
    return wrapper


@_register("picker_command")
def _c_picker_command(case):
    """选择器 argv（冻结产物那一支）：`initial` 原样传（空串也原样）。"""
    return M.picker_command(str(case.get("initial") or ""))


@_register("choose_folder")
def _c_choose_folder(case):
    timeout = int(case.get("timeout") or 300)
    return M.choose_folder(str(case.get("initial") or ""), timeout=timeout,
                           runner=make_runner(case))


@_register("pick")
def _c_pick(case):
    return M.pick(str(case.get("initial") or ""))


@_register("main")
def _c_main(case):
    buffer = io.StringIO()
    with contextlib.redirect_stdout(buffer):
        code = M.main(list(case.get("argv") or []))
    line = buffer.getvalue()
    out = {"rc": code}
    try:
        data = json.loads(line)
    except ValueError:
        out["text"] = line          # 不是 JSON = 契约坏了，原样冻住（红得越早越好）
        return out
    if list(data.keys()) == ["error"]:
        out["keys"] = ["error"]
        return out
    out["text"] = line
    return out


def run_case(case: dict, home: str) -> dict:
    case = live_expand(case, home or "/home/tester")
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


def build(cases: dict) -> dict:
    home = str(cases.get("home") or "/home/tester")
    forbidden = [item for item in _live_sensitive() if item != home]
    out = {}
    leaked = []
    for case in cases.get("cases", []):
        row = run_case(case, home)
        out[case["id"]] = row
        blob = json.dumps(row, ensure_ascii=False)
        leaked.extend(f"{case['id']}:<敏感值 {len(needle)} 字符>"
                      for needle in forbidden if needle in blob)
    _assert_restored()
    if leaked:
        raise AssertionError("敏感值泄漏进金标：" + "、".join(leaked))
    return {
        "note": "由 regen.py 跑参考实现（`src/deployfix/folder_pick.py`，124 行）生成；"
                "注入面：假 tkinter（sys.modules + 包属性 `tkinter.filedialog` 两处都顶）"
                "+ `sys.frozen=True` + `choose_folder` 的假 runner（argv 与 timeout 进 calls）。"
                "**一次真子进程、一次真弹框、一次真写盘都没有**。"
                "`pick`/`main` 的注入面与 Go 不同构（Python 进程内弹框、Go 起平台选择器命令）"
                "⇒ 那两维只冻结果与分支、calls 两侧都空。异常分支只冻类名（掩码成 `<EXC>`）。"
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

    if M.__name__ != "deployfix.folder_pick" or not hasattr(M, "choose_folder"):
        raise SystemExit(f"参考实现 import 错了：{M!r}")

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
    print(f"已写 expected.json：cases {len(expected['cases'])} 条")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
