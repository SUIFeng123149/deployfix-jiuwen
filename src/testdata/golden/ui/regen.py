from __future__ import annotations

import argparse
import contextlib
import json
import pathlib
import sys

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]
sys.path.insert(0, str(ROOT.parent / "python-reference"))
from _ref import ensure_on_path  # noqa: E402  （找不到会响亮回错，绝不静默）

ensure_on_path()

from rich.panel import Panel  # noqa: E402

from deployfix.core.agent import AgentReport  # noqa: E402
from deployfix.core.events import Event  # noqa: E402
from deployfix.core.state_machine import State  # noqa: E402
from deployfix.tools.ctx import ApprovalRequest  # noqa: E402
from deployfix.ui import approve as A  # noqa: E402
from deployfix.ui import console_safe as CS  # noqa: E402
from deployfix.ui import render as R  # noqa: E402

RESOURCES: tuple = ()

# ── 记账（`calls`）与假件全局 ────────────────────────────────────────────────
CALLS: list = []
CODECS: dict = {}          # 用例声明的"这台机器上这些编码能表示哪些非 ASCII 字符"
ANSWERS: list = []         # 假 Prompt / 假 input 的脚本答案
FS_FILES: dict = {}
STDOUT: object = None
MARKUP_FAILS = False
PRINT_FAILS = ""
MISSING: dict = {}         # 保留给"将来的诊断"（当前不用：判据改成与 CPython 逐问对账）
UNKNOWN: set = set()       # 用例当成"这台机器没有的编解码器"的那些名字（收尾核对）
PYHOME = str(pathlib.Path.home())

SLEEP_LOG_CAP = 50


def rec(op: str, *payload) -> None:
    """`calls` 记账宏：一条调用 = `{op: 参数}`（一个参数）或 `{op: [参数, …]}`（多个）。"""
    if len(payload) == 0:
        CALLS.append({op: True})
    elif len(payload) == 1:
        CALLS.append({op: jsonable(payload[0])})
    else:
        CALLS.append({op: [jsonable(item) for item in payload]})


def jsonable(value):
    if isinstance(value, FakePath):
        return str(value)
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
    pairs = [(home, "<HOME>"), (PYHOME, "<HOME>")]
    with contextlib.suppress(Exception):
        import getpass

        pairs.append((str(getpass.getuser()), "<USER>"))
    with contextlib.suppress(Exception):
        import socket

        pairs.append((str(socket.gethostname()), "<HOST>"))
    with contextlib.suppress(Exception):
        import platform as _pl

        pairs.append((str(_pl.node()), "<HOST>"))
    with contextlib.suppress(Exception):
        import tempfile

        temp = str(tempfile.gettempdir())
        if temp not in ("/tmp", "/var/tmp"):
            pairs.append((temp, "<TMP>"))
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


def _repeat_text(value):
    if not isinstance(value, dict) or "repeat" not in value or "times" not in value:
        return None
    return (str(value.get("prefix") or "") + str(value["repeat"]) * int(value["times"])
            + str(value.get("suffix") or ""))


def live_expand(value, home: str):
    repeated = _repeat_text(value)
    if repeated is not None:
        return repeated.replace("<LIVE_HOME>", home).replace("<REAL_HOME>", PYHOME)
    if isinstance(value, str):
        return value.replace("<LIVE_HOME>", home).replace("<REAL_HOME>", PYHOME)
    if isinstance(value, dict):
        return {live_expand(key, home): live_expand(item, home) for key, item in value.items()}
    if isinstance(value, list):
        return [live_expand(item, home) for item in value]
    return value


def _live_sensitive() -> list:
    out = [PYHOME]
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


# ── 假件①：stdout（读 `.encoding` / 写 `write`）──────────────────────────────
class FakeStream:

    def __init__(self, encoding, has_encoding: bool = True) -> None:
        self._encoding = encoding
        self._has_encoding = has_encoding

    def __getattr__(self, name):
        if name == "encoding" and self._has_encoding:
            rec("stream_encoding", self._encoding)
            return self._encoding
        raise AttributeError(name)

    def write(self, text) -> None:
        rec("write", str(text))

    def flush(self) -> None:
        rec("flush")


# ── 假件②：编解码器能力表（用例声明 + 与 CPython 对账）───────────────────────
def _real_can_encode(text: str, encoding: str) -> bool:
    """CPython 的真答案（`LookupError` / `UnicodeEncodeError` / `TypeError` 一律 false）。"""
    try:
        text.encode(encoding)
        return True
    except (UnicodeEncodeError, LookupError, TypeError):
        return False


def _table_can_encode(text: str, encoding: str):
    spec = CODECS.get(encoding)
    if spec is None:
        UNKNOWN.add(encoding)
        return False
    allowed = set(spec)
    for ch in text:
        if ord(ch) < 128:
            continue
        if ch not in allowed:
            return False
    return True


def fake_can_encode(text: str, encoding: str = "") -> bool:
    enc = encoding or CS.target_encoding()
    rec("can_encode", text, enc)
    answer = _table_can_encode(text, enc)
    if enc in CODECS and answer != _real_can_encode(text, enc):
        raise AssertionError(
            f"codec 表与 CPython 不一致：{enc!r} {text!r} 表={answer} 真={_real_can_encode(text, enc)}")
    return answer


def _verify_codec_table(cases: dict) -> None:
    for encoding, chars in (cases.get("codecs") or {}).items():
        for ch in chars:
            if not _real_can_encode(ch, encoding):
                raise AssertionError(
                    f"codec 表声明错了：{ch!r}（U+{ord(ch):04X}）在 {encoding!r} 里**不能**编码")


# ── 假件③：宿主的 Console（`rich.Console` 的替身）────────────────────────────
class FakePanel:  # pragma: no cover - 只在"真 Panel 传不进来"时兜底（不会走到）
    pass


class FakeConsole:

    def __init__(self) -> None:
        self.markup_fails = MARKUP_FAILS
        self.print_fails = PRINT_FAILS

    def _maybe_fail(self) -> None:
        if self.print_fails:
            message, self.print_fails = self.print_fails, ""
            raise RuntimeError(message)
        if self.markup_fails:
            self.markup_fails = False
            from rich.errors import MarkupError

            raise MarkupError("假 markup 错误：文本里出现了闭合标签")

    def print(self, *objects, **kwargs) -> None:
        self._maybe_fail()
        markup = kwargs.get("markup", True)
        texts = []
        for obj in objects:
            if isinstance(obj, Panel):
                if texts:
                    _emit_console_text(texts, markup)
                    texts = []
                rec("panel", {"body": str(obj.renderable),
                              "title": obj.title,
                              "border_style": obj.border_style})
                continue
            texts.append(str(obj))
        if texts:
            _emit_console_text(texts, markup)

    def print_json(self, json_data=None, **kwargs) -> None:
        self._maybe_fail()
        rec("print_json", json_data)

    def input(self, prompt="", **kwargs) -> str:
        rec("input", prompt)
        return _next_answer()


def _emit_console_text(texts, markup) -> None:
    joined = " ".join(texts)
    if markup is False:
        rec("print_no_markup", joined)
        return
    rec("print", joined)


# ── 假件④：rich 的 Prompt（问答通道）─────────────────────────────────────────
def _next_answer() -> str:
    if not ANSWERS:
        raise EOFError()
    answer = ANSWERS.pop(0)
    if answer == "<EOF>":
        raise EOFError()
    return str(answer)


class FakePrompt:

    @staticmethod
    def ask(prompt, choices=None, default=None, **kwargs) -> str:
        rec("ask", {"prompt": prompt,
                    "choices": list(choices) if choices else None,
                    "default": default})
        while True:
            value = _next_answer().strip()
            if value == "" and default is not None:
                return default
            if choices is None:
                return value
            lowered = [str(item).lower() for item in choices]
            if value.lower() in lowered:
                return list(choices)[lowered.index(value.lower())]
            rec("invalid_choice", value)


# ── 假件⑤：假文件系统（只 `read_text` 进 calls）─────────────────────────────
class FakePath:
    def __init__(self, value) -> None:
        self._value = str(value)

    def __str__(self) -> str:
        return self._value

    def __repr__(self) -> str:
        return "FakePath(" + repr(self._value) + ")"

    def __eq__(self, other) -> bool:
        return str(self) == str(other)

    def __hash__(self) -> int:
        return hash(self._value)

    def __truediv__(self, other):
        base = self._value
        return FakePath(base + "/" + str(other) if not base.endswith("/") else base + str(other))

    def exists(self) -> bool:
        return self._value in FS_FILES

    def read_text(self, encoding="utf-8", errors=None) -> str:
        rec("read_text", self._value)
        if self._value not in FS_FILES:
            raise FileNotFoundError(2, "No such file or directory", self._value)
        return FS_FILES[self._value]


def fake_sleep(seconds) -> None:
    """假睡：进 `calls`（真睡会让回放用例跑成分钟级）。"""
    if len(CALLS) < SLEEP_LOG_CAP:
        rec("sleep", seconds)
    else:
        rec("sleep_capped", seconds)


# ── 注入 / 还原 ──────────────────────────────────────────────────────────────
def _snapshot() -> dict:
    saved: dict = {}
    _put(saved, "approve_Prompt", A.Prompt)
    _put(saved, "console_can_encode", CS.can_encode)
    _put(saved, "sys_stdout", sys.stdout)
    _put(saved, "pathlib_Path", pathlib.Path)
    _put(saved, "time_sleep", __import__("time").sleep)
    return saved


ORIGINALS: dict = {}


def _ensure_originals() -> None:
    global ORIGINALS
    if not ORIGINALS:
        ORIGINALS = _snapshot()


@contextlib.contextmanager
def injected(case: dict):
    global FS_FILES, CALLS, STDOUT, ANSWERS, MARKUP_FAILS, PRINT_FAILS, CODECS
    _ensure_originals()
    saved = _snapshot()
    fs = case.get("fs") or {}
    FS_FILES = {str(k): str(v) for k, v in (fs.get("files") or {}).items()}
    ANSWERS = list(case.get("answers") or [])
    MARKUP_FAILS = bool(case.get("markup_error"))
    PRINT_FAILS = str(case.get("print_error") or "")
    CALLS.clear()
    STDOUT = FakeStream(case.get("stdout_encoding"),
                        has_encoding="stdout_encoding" in case)
    sys.stdout = STDOUT
    A.Prompt = FakePrompt
    CS.can_encode = fake_can_encode
    pathlib.Path = FakePath
    import time as _time

    _time.sleep = fake_sleep
    try:
        yield
    finally:
        A.Prompt = saved["approve_Prompt"]
        CS.can_encode = saved["console_can_encode"]
        sys.stdout = saved["sys_stdout"]
        pathlib.Path = saved["pathlib_Path"]
        _time.sleep = saved["time_sleep"]
        FS_FILES = {}
        ANSWERS = []
        MARKUP_FAILS = False
        PRINT_FAILS = ""
        CALLS.clear()


def _assert_restored() -> None:
    now = _snapshot()
    if set(now) != set(ORIGINALS):
        raise AssertionError("_snapshot 的键集变了："
                             + "、".join(sorted(set(now) ^ set(ORIGINALS))))
    leaked = [name for name, value in ORIGINALS.items() if now[name] is not value]
    for name, value in (("FS_FILES", FS_FILES), ("ANSWERS", ANSWERS), ("CALLS", CALLS)):
        if value:
            leaked.append(name)
    if MARKUP_FAILS or PRINT_FAILS:
        leaked.append("MARKUP_FAILS/PRINT_FAILS")
    if leaked:
        raise AssertionError("regen 没有还原这些模块级名字：" + "、".join(leaked))


DISPATCH: dict = {}


def _register(name):
    def wrapper(fn):
        DISPATCH[name] = fn
        return fn
    return wrapper


def _console():
    return CS.make_console(FakeConsole())


def _event(case) -> Event:
    return Event(type=str(case["event_type"]), payload=dict(case.get("payload") or {}))


def _report(case) -> AgentReport:
    spec = case.get("report") or {}
    usage = spec.get("usage", {})
    return AgentReport(
        session_id=str(spec.get("session_id") or ""),
        final_state=State(str(spec.get("final_state") or "ESCALATE")),
        summary=str(spec.get("summary") or ""),
        iterations=int(spec.get("iterations") or 0),
        tool_calls=[str(item) for item in (spec.get("tool_calls") or [])],
        usage=usage,
    )


def _request(case) -> ApprovalRequest:
    spec = case.get("request") or {}
    return ApprovalRequest(
        kind=str(spec.get("kind") or "command"),
        tier=int(spec.get("tier") or 0),
        danger=bool(spec.get("danger") or False),
        description=str(spec.get("description") or ""),
        command=str(spec.get("command") or ""),
        diff=str(spec.get("diff") or ""),
        plan_steps=[str(item) for item in (spec.get("plan_steps") or [])],
    )


@_register("constants")
def _c_constants(case):
    return {
        "danger_confirm_text": A.DANGER_CONFIRM_TEXT,
        "symbol_fallback": [[symbol, fallback] for symbol, fallback in CS.SYMBOL_FALLBACK.items()],
        "verdict_titles": [[tag, title] for tag, title in R._VERDICT_TITLES],
        "unrepro_keywords": list(R._UNREPRO_KEYWORDS),
        "tier_badges": {"0": "T0 只读", "1": "T1 项目内", "2": "T2 系统级", "3": "T3 危险"},
    }


@_register("target_encoding")
def _c_target_encoding(case):
    return CS.target_encoding()


@_register("can_encode")
def _c_can_encode(case):
    return CS.can_encode(case["text"], case.get("encoding", ""))


@_register("safe_text")
def _c_safe_text(case):
    if "encoding" in case:
        return CS.safe_text(case["text"], encoding=case["encoding"])
    return CS.safe_text(case["text"])


@_register("safe_print")
def _c_safe_print(case):
    CS.safe_print(*list(case.get("objects") or []))
    return None


@_register("make_console")
def _c_make_console(case):
    """`make_console()` + `print`：工厂出来的那一层也要过 `safe_text`。"""
    _console().print(case["text"])
    return None


@_register("console_print")
def _c_console_print(case):
    """`SafeConsole.print`：str 过 `safe_text`、`MarkupError` 降级重试、非 str 原样。"""
    _console().print(*list(case.get("objects") or []))
    return None


@_register("console_print_json")
def _c_console_print_json(case):
    """`SafeConsole.print_json`：JSON 文本同样先过 `safe_text`。"""
    _console().print_json(case.get("json"))
    return None


@_register("console_print_panel")
def _c_console_print_panel(case):
    spec = case.get("panel") or {}
    _console().print(Panel(spec.get("body") or "", title=spec.get("title") or None,
                           border_style=spec.get("border_style") or None))
    return None


@_register("renderer")
def _c_renderer(case):
    """`make_renderers(console)[kind](event)`：交给 Console 的 markup 原文。"""
    renderers = R.make_renderers(_console())
    renderers[str(case["event_type"])](_event(case))
    return None


@_register("render_report")
def _c_render_report(case):
    """`render_report(console, report)`：两个分支的面板（正文逐字 + 标题 + 边框色）。"""
    R.render_report(_console(), _report(case))
    return None


@_register("verdict_title")
def _c_verdict_title(case):
    return R.verdict_title(str(case.get("summary") or ""))


@_register("usage_text")
def _c_usage_text(case):
    return R._usage_text(case.get("usage"))


@_register("replay_transcript")
def _c_replay(case):
    """`replay_transcript(console, session_dir, fast=…)`：回放条数 + 每条的渲染。"""
    return R.replay_transcript(_console(), case["session_dir"], fast=bool(case.get("fast")))


@_register("interactive_approver")
def _c_interactive_approver(case):
    """`interactive_approver(console)(req)`：每一问 + 三条降级路的结论。"""
    return A.interactive_approver(_console())(_request(case))


@_register("yes_approver")
def _c_yes_approver(case):
    """`yes_approver(console)(req)`：`--yes` 对 T3 一律拒绝（并在终端明示）。"""
    return A.yes_approver(_console())(_request(case))


@_register("diff_block")
def _c_diff_block(case):
    return A.diff_block(str(case.get("diff") or ""))


@_register("budget_line")
def _c_budget_line(case):
    """`_budget_line(info)`：`or` 的假值语义 + 条件拼接 + 缺键打出 `None`。"""
    return A._budget_line(dict(case.get("info") or {}))


@_register("interactive_budget")
def _c_interactive_budget(case):
    """`interactive_budget(console)(info)`：`.strip().lower()` 归一 + 非法继续问 + EOF 不被捕。"""
    return A.interactive_budget(_console())(dict(case.get("info") or {}))


@_register("yes_budget")
def _c_yes_budget(case):
    """`yes_budget(console)(info)`：自动继续，只在终端留痕。"""
    return A.yes_budget(_console())(dict(case.get("info") or {}))


def run_case(case: dict, home: str) -> dict:
    case = live_expand(case, home or "/home/tester")
    with injected(case):
        fn = case["fn"]
        if fn not in DISPATCH:
            raise AssertionError(f"未知 fn：{fn}")
        try:
            result = DISPATCH[fn](case)
        except Exception:
            result = {"error": "<EXC>"}
        calls = jsonable([dict(item) for item in CALLS])
    return {"result": _mask_obj(jsonable(result), home), "calls": _mask_obj(calls, home)}


def build(cases: dict) -> dict:
    home = str(cases.get("home") or "/home/tester")
    global CODECS
    CODECS = {str(k): list(v) for k, v in (cases.get("codecs") or {}).items()}
    UNKNOWN.clear()
    _verify_codec_table(cases)
    forbidden = [item for item in _live_sensitive() if item != home]
    out = {}
    leaked = []
    for group in ("console_cases", "render_cases", "approve_cases"):
        bucket = {}
        for case in cases.get(group, []):
            row = run_case(case, home)
            bucket[case["id"]] = row
            blob = json.dumps(row, ensure_ascii=False)
            leaked.extend(f"{case['id']}:<敏感值 {len(needle)} 字符>"
                          for needle in forbidden if needle in blob)
        out[group] = bucket
    _assert_restored()
    for name in sorted(UNKNOWN):
        if _real_can_encode("abc", name) or _real_can_encode("状态", name):
            raise AssertionError(
                f"用例把 {name!r} 当成「这台机器没有的编解码器」，但 CPython 有它 —— "
                "要么把它加进 codecs 表，要么换一个真的不存在的名字")
    if leaked:
        raise AssertionError("敏感值泄漏进金标：" + "、".join(leaked))
    return {
        "note": "由 regen.py 跑参考实现（逐文件：`ui/console_safe.py` 167 行 / `ui/render.py` 152 行 / "
                "`ui/approve.py` 129 行 + `ui/__init__.py` 7 行）生成。多组域：console_cases / "
                "render_cases / approve_cases。注入面：假 stdout（读 `encoding` / 记 `write`）、"
                "用例声明的 codec 表（逐问与 CPython 对账）、假 `rich.prompt.Prompt`、假 Console、"
                "假 `pathlib.Path`、假 `time.sleep`。**一次真子进程、一次真连接、一次真写盘、"
                "一次真 sleep 都没有**。异常分支只冻类名（掩码成 `<EXC>`）。敏感值已掩码，"
                "**不要手改**",
        "console_cases": out["console_cases"],
        "render_cases": out["render_cases"],
        "approve_cases": out["approve_cases"],
    }


def render(expected: dict) -> str:
    return json.dumps(expected, ensure_ascii=False, indent=2, sort_keys=True) + "\n"


def copy_resources(res_dir: pathlib.Path) -> None:
    if not RESOURCES:
        return
    res_dir.mkdir(parents=True, exist_ok=True)
    for name in RESOURCES:
        source = pathlib.Path(CS.__file__).with_name(name)
        (res_dir / name).write_text(source.read_text(encoding="utf-8"), encoding="utf-8")


def artifacts(cases: dict, *, out_dir: pathlib.Path | None = None) -> dict:
    target = pathlib.Path(out_dir) if out_dir else HERE
    return {target / "expected.json": render(build(cases))}


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--out-dir", default=str(HERE))
    ap.add_argument("--res-dir", default="", help="资源表输出目录（本域没有资源表）")
    ap.add_argument("--check", action="store_true")
    opts = ap.parse_args()

    res_dir = pathlib.Path(opts.res_dir) if opts.res_dir else (ROOT / "internal/ui")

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
    copy_resources(res_dir)
    expected = json.loads(files[pathlib.Path(opts.out_dir) / "expected.json"])
    counts = {group: len(expected[group]) for group in
              ("console_cases", "render_cases", "approve_cases")}
    print(f"已写 expected.json：{counts} 共 {sum(counts.values())} 条")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
