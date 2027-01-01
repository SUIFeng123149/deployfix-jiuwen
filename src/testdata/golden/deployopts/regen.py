from __future__ import annotations

import argparse
import contextlib
import json
import pathlib
import re
import socket
import sys
import types

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]
sys.path.insert(0, str(ROOT.parent / "python-reference"))
from _ref import ensure_on_path  # noqa: E402  （找不到会响亮回错，绝不静默）

ensure_on_path()

from deployfix.intake import deploy_options as DO  # noqa: E402
from deployfix.intake import scaffold as SCAFFOLD  # noqa: E402

DEFAULT_HOME = "/home/tester"

CALLS: list = []
TREE = None
HOME_DIR = DEFAULT_HOME
IN_USE: set = set()
CASE: dict = {}


def jsonable(value):
    if isinstance(value, pathlib.PurePath):
        return str(value)
    if isinstance(value, tuple):
        return [jsonable(item) for item in value]
    if isinstance(value, dict):
        return {str(key): jsonable(item) for key, item in value.items()}
    if isinstance(value, list):
        return [jsonable(item) for item in value]
    return value


def rec(kind: str, value) -> None:
    CALLS.append({kind: value})


# ── 假文件系统 ────────────────────────────────────────────────────────────────
class Tree:
    """一棵只读的假文件系统树（`dirs` / `files`；`files` 的值是 `{"text": …}`）。"""

    def __init__(self, case: dict) -> None:
        spec = case.get("fs") or {}
        self.kind: dict[str, str] = {}
        self.order: list[str] = []
        self.meta: dict[str, dict] = {}
        for path in spec.get("dirs") or []:
            self._put(str(path), "dir", {})
        for path, meta in (spec.get("files") or {}).items():
            self._put(str(path), "file", dict(meta or {}))

    def _put(self, path: str, kind: str, meta: dict) -> None:
        path = path.rstrip("/") or "/"
        if path not in self.kind:
            self.order.append(path)
        self.kind[path] = kind
        self.meta[path] = meta

    def children(self, path: str) -> list[str]:
        prefix = (path.rstrip("/") or "") + "/"
        return [item for item in self.order
                if item.startswith(prefix) and "/" not in item[len(prefix):]]

    def text(self, path: str) -> str:
        meta = self.meta.get(path) or {}
        if meta.get("read_fail"):
            raise OSError(5, "Input/output error", path)
        if "text" not in meta:
            raise FileNotFoundError(2, "No such file or directory", path)
        return str(meta["text"])


class FakePath:

    def __init__(self, value):
        self._value = str(value)

    def __str__(self):
        return self._value

    def __fspath__(self):
        return self._value

    def __eq__(self, other):
        return str(self) == str(other)

    def __hash__(self):
        return hash(self._value)

    def __truediv__(self, other):
        base = self._value
        return FakePath(base + "/" + str(other) if not base.endswith("/") else base + str(other))

    def is_absolute(self):
        return self._value.startswith("/")

    def expanduser(self):
        rec("expanduser", self._value)
        text = self._value
        if text == "~":
            return FakePath(HOME_DIR)
        if text.startswith("~/"):
            return FakePath(HOME_DIR + text[1:])
        return FakePath(text)

    def exists(self):
        rec("exists", self._value)
        return self._value in TREE.kind

    def is_dir(self):
        rec("is_dir", self._value)
        return TREE.kind.get(self._value) == "dir"

    def is_file(self):
        rec("is_file", self._value)
        return TREE.kind.get(self._value) == "file"

    def iterdir(self):
        rec("iterdir", self._value)
        return [FakePath(item) for item in TREE.children(self._value)]

    def glob(self, pattern):
        rec("glob", [self._value, str(pattern)])
        import fnmatch
        return [FakePath(item) for item in TREE.children(self._value)
                if fnmatch.fnmatch(item.rsplit("/", 1)[-1], str(pattern))]

    def read_text(self, encoding=None, errors=None):
        rec("read", self._value)
        return TREE.text(self._value)

    def mkdir(self, parents=True, exist_ok=True):
        rec("mkdir", self._value)
        if CASE.get("mkdir_fail"):
            raise PermissionError(13, "Permission denied", self._value)
        TREE._put(self._value, "dir", {})


# ── 假 socket（`probe_port_in_use`）──────────────────────────────────────────
class FakeSocket:
    def __init__(self, family=None, type=None, proto=0, fileno=None):
        self._closed = False

    def bind(self, address):
        rec("bind", [str(address[0]), int(address[1])])
        if int(address[1]) in IN_USE:
            raise OSError(98, "Address already in use")

    def close(self):
        rec("close", True)
        self._closed = True


# ── 注入 / 还原 ───────────────────────────────────────────────────────────────
def _snapshot() -> dict:
    return {"do_path": DO.Path, "scaffold_path": SCAFFOLD.Path,
            "socket": socket.socket}


ORIGINALS = _snapshot()


@contextlib.contextmanager
def injected(case: dict):
    global TREE, HOME_DIR, IN_USE, CASE
    saved = _snapshot()
    TREE = Tree(case)
    HOME_DIR = str(case.get("home") or DEFAULT_HOME)
    IN_USE = {int(item) for item in (case.get("ports_in_use") or [])}
    CASE = dict(case)
    DO.Path = FakePath
    SCAFFOLD.Path = FakePath
    socket.socket = FakeSocket
    try:
        yield
    finally:
        DO.Path = saved["do_path"]
        SCAFFOLD.Path = saved["scaffold_path"]
        socket.socket = saved["socket"]
        TREE = None
        HOME_DIR = DEFAULT_HOME
        IN_USE = set()
        CASE = {}
        CALLS.clear()


def _assert_restored() -> None:
    """收尾自检：三个模块级名字 + 四个用例输入全局必须都回到开跑前的身份。"""
    now = _snapshot()
    leaked = [name for name, value in ORIGINALS.items() if now[name] is not value]
    for name, value in (("TREE", TREE), ("CASE", CASE)):
        if value:
            leaked.append(name)
    if HOME_DIR != DEFAULT_HOME:
        leaked.append("HOME_DIR")
    if IN_USE:
        leaked.append("IN_USE")
    if leaked:
        raise AssertionError("regen 没有还原这些模块级名字：" + "、".join(leaked))


_MASK_PAREN = re.compile(r"（[^（）]*）\s*$")


def _mask_exc(text: str) -> str:
    """把"嵌在文案末尾的异常细节"掩码成 `（<EXC>）`（`ensure_dir` 那一档）。"""
    return _MASK_PAREN.sub("（<EXC>）", text)


def _error(exc: BaseException, *, mask: bool = False) -> dict:
    message = str(exc)
    return {"error": "<EXC>", "message": _mask_exc(message) if mask else message}


def _tpl(spec) -> types.SimpleNamespace:
    params = [types.SimpleNamespace(key=str(item.get("key") or ""),
                                    default=item.get("default"))
              for item in spec or []]
    return types.SimpleNamespace(params=params)


def _call(fn, *args, mask=False, **kwargs):
    try:
        return {"result": jsonable(fn(*args, **kwargs)), "error": None}
    except Exception as exc:
        return {"result": None, **_error(exc, mask=mask)}


def dispatch(case: dict):
    fn = case["fn"]
    if fn == "parse_port":
        return _call(DO.parse_port, case.get("value"))
    if fn == "normalize_dir":
        return _call(DO.normalize_dir, case.get("value"),
                     base_dir=case.get("base_dir"))
    if fn == "normalize":
        return _call(DO.normalize, case.get("raw"), base_dir=case.get("base_dir"))
    if fn == "ensure_dir":
        return _call(DO.ensure_dir, str(case.get("path") or ""), mask=True)
    if fn == "compose_host_port":
        return {"result": DO._compose_host_port(str(case.get("text") or "")), "error": None}
    if fn == "meta_port":
        return {"result": DO._meta_port(FakePath(str(case.get("root") or "/proj"))),
                "error": None}
    if fn == "detect_port":
        root = case.get("root")
        return {"result": DO.detect_port(None if root is None else FakePath(str(root))),
                "error": None}
    if fn == "port_conflict":
        return {"result": DO.port_conflict(case.get("port"), case.get("ports_in_use")),
                "error": None}
    if fn == "probe_port_in_use":
        return {"result": DO.probe_port_in_use(case.get("port")), "error": None}
    if fn == "location_kind":
        return {"result": DO.location_kind(case.get("location")), "error": None}
    if fn == "is_url_source":
        return {"result": DO.is_url_source(case.get("location")), "error": None}
    if fn == "is_remote":
        return {"result": DO.is_remote(case.get("location")), "error": None}
    if fn == "suggest":
        return {"result": jsonable(DO.suggest(
            case.get("location"), scaffold_dir=case.get("scaffold_dir"),
            scaffold_port=case.get("scaffold_port"))), "error": None}
    if fn == "primary_port_param":
        return {"result": DO.primary_port_param(_tpl(case.get("params"))), "error": None}
    if fn == "template_default_port":
        return {"result": DO.template_default_port(_tpl(case.get("params"))), "error": None}
    if fn == "apply_scaffold_port":
        return {"result": jsonable(DO.apply_scaffold_port(
            case.get("opts"), case.get("params"), _tpl(case.get("params_spec")))), "error": None}
    if fn == "is_empty":
        return {"result": DO.is_empty(case.get("opts")), "error": None}
    if fn == "summary":
        return {"result": DO.summary(case.get("opts")), "error": None}
    if fn == "requirements_block":
        return {"result": DO.requirements_block(case.get("opts")), "error": None}
    raise AssertionError(f"未知 fn：{fn}")


def run_case(case: dict) -> dict:
    CALLS.clear()
    with injected(case):
        payload = dispatch(case)
        calls = jsonable([dict(item) for item in CALLS])
    CALLS.clear()
    return {"result": jsonable(payload), "calls": calls}


def build(cases: dict) -> dict:
    out = {"cases": {case["id"]: run_case(case) for case in cases.get("cases", [])}}
    out["constants"] = {
        "PORT_MIN": DO.PORT_MIN,
        "PORT_MAX": DO.PORT_MAX,
        "COMPOSE_NAMES": list(DO._COMPOSE_NAMES),
        "PORT_ENTRY": DO._PORT_ENTRY.pattern,
        "PORTS_KEY": DO._PORTS_KEY.pattern,
        "EXPOSE": DO._EXPOSE.pattern,
    }
    _assert_restored()
    return {
        "note": "由 regen.py 跑参考实现（`intake/deploy_options.py`）生成；三处注入面 = "
                "假 `intake.deploy_options.Path` + 假 `intake.scaffold.Path`（同一个 FakePath）"
                "+ 假 `socket.socket`（bind 命中用例声明的占用端口就抛 OSError）。"
                "**一次真读盘/真写盘/真 bind 都没有**；复用段走真 `reuse.render`（纯函数）。"
                "`ensure_dir` 的失败文案里异常细节掩码成 `（<EXC>）`。**不要手改**",
        **out,
    }


def render_expected(expected: dict) -> str:
    return json.dumps(expected, ensure_ascii=False, indent=2, sort_keys=True) + "\n"


def artifacts(cases: dict, *, out_dir: pathlib.Path | None = None) -> dict:
    target = pathlib.Path(out_dir) if out_dir else HERE
    return {target / "expected.json": render_expected(build(cases))}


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
    print(f"已写 expected.json：cases {len(expected['cases'])} 条")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
