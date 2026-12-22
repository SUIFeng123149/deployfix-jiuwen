r"""`intake/deploy_options.py`（329 行）金标的参考侧生成器。

用法（ext4 沙盒里跑，输出写回 D:）：

    python3 testdata/golden/deployopts/regen.py --out-dir /mnt/d/.new_project/deployfix/testdata/golden/deployopts

Go 侧对位的包是 `internal/intake`（`deployopts.go`）。

**这一层读机器的面只有两处**，参考侧把它们都换掉：

| 注入面 | 换成 | 记进 `calls` 的字段 |
|---|---|---|
| `intake.deploy_options.Path` | 假件 `FakePath`（`expanduser` / `exists` / `is_dir` / `is_file` / `read_text` / `glob` / `iterdir` / `mkdir`） | `expanduser` / `exists` / `is_dir` / `is_file` / `read` / `glob` / `iterdir` / `mkdir` |
| `intake.scaffold.Path` | **同一份** `FakePath`（`_meta_port` → `read_meta` 走的是 scaffold 的 `Path`） | 同上 |
| `socket.socket` | 假件（`bind` 命中 `ports_in_use` 就抛 `OSError`） | `bind` / `close` |

**一次真读盘、一次真写盘、一次真 bind 都没有。** `_reuse_section` 走的是**真
`reuse.render`**（它是纯函数：dict → 文本，不读机器），所以复用段的文案是真参考实现给的。

**三条纪律**：

1. **短路语义也是契约**：`normalize_dir` 那句 `path.exists() and not path.is_dir()` ——
   `exists()` 为假时参考实现**不问** `is_dir()`；Go 侧那个 `StatFunc` 假件按同一顺序记账
   （`exists` → 有才 `is_dir`），与 `webapi` 域的既有写法一致。
2. **`calls` 是"读了哪些机器"的清单**（docs §10.4 第 87 / 105 条）：顺序逐字进金标
   （`meta → compose 四个名字 → Dockerfile 两个名字` 这条顺序就是 `detect_port` 的证据链）。
3. **异常正文一律掩码**：`ensure_dir` 的失败文案里嵌着 CPython 的 `type(exc).__name__ + exc`
   （Go 不可能逐字节复现）⇒ 掩码成 `（<EXC>）`；`OptionsError` 那几档**全是确定文案**
   （端口/目录那几句），**不掩码**。
"""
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
sys.path.insert(0, str(ROOT.parent / "python-reference"))   # `_ref`（参考实现已归档）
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
    """`deploy_options.py` / `scaffold.py` 里 `Path(...)` 的替身。

    两个模块的 `Path` 都是**模块级名字**（`from pathlib import Path`）⇒ 各自整份顶掉；
    `read_meta` 走的是 `scaffold.Path`，所以两处都要换（否则它会去读**真**文件系统）。
    """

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
        # **不记账**：判"是不是绝对路径"是纯字符串判定（与 webapi 域的 FakePath 同口径）。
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


# ── 逐条用例 ─────────────────────────────────────────────────────────────────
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
    except Exception as exc:                      # noqa: BLE001 —— 失败分支是用户可见文案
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
