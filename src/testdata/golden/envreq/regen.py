r"""`intake/env_requirements.py`（277 行）金标的参考侧生成器。

用法（ext4 沙盒里跑，输出写回 D:）：

    python3 testdata/golden/envreq/regen.py --out-dir /mnt/d/.new_project/deployfix/testdata/golden/envreq

Go 侧对位的包是 `internal/intake`（`envreq.go`）。

**这一层唯一的机器读是只读文件系统**，参考侧把它整个换掉：

| 注入面 | 换成 | 记进 `calls` 的字段 |
|---|---|---|
| `intake.env_requirements.Path` | 假件 `FakePath`（`is_file` / `read_text` / `glob`） | `is_file` / `read` / `glob` |

**一次真读盘都没有**（也没有子进程 / 网络 / 时钟 —— 版本比较全是纯函数）。
用例声明的树只有"文件在不在 + 正文是什么"两件事。

**两条纪律**：

1. **顺序也是契约**：`extract_requirements` 的需求源顺序 = `package.json → .nvmrc →
   pom.xml → build.gradle → Dockerfile FROM → go.mod → pyproject.toml`；去重键是
   `(name, spec)`，**第一次出现的出处赢**。`calls` 把每一问逐条记下来。
2. **一处如实登记的差异**：`package.json` 顶层不是对象时，参考实现抛**未捕获的**
   `AttributeError`（`list.get` 不存在）⇒ 这里按仓库既有口径冻成 `{"error": "<EXC>"}`
   （只冻类名，与 `docs` §10.2 一致）；Go 侧改成返回 error 交调用方，不静默当空。
"""
from __future__ import annotations

import argparse
import contextlib
import fnmatch
import json
import pathlib
import sys

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]
sys.path.insert(0, str(ROOT.parent / "python-reference"))   # `_ref`（参考实现已归档）
from _ref import ensure_on_path  # noqa: E402  （找不到会响亮回错，绝不静默）

ensure_on_path()

from deployfix.intake import env_requirements as ER  # noqa: E402

CALLS: list = []
TREE = None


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


def _norm(path) -> str:
    return str(path).rstrip("/") or "/"


# ── 假文件系统 ────────────────────────────────────────────────────────────────
class Tree:
    def __init__(self, case: dict) -> None:
        spec = case.get("fs") or {}
        self.kind: dict[str, str] = {}
        self.order: list[str] = []
        self.meta: dict[str, dict] = {}
        for path in spec.get("dirs") or []:
            self._put(_norm(path), "dir", {})
        for path, meta in (spec.get("files") or {}).items():
            self._put(_norm(path), "file", dict(meta or {}))

    def _put(self, path: str, kind: str, meta: dict) -> None:
        if path not in self.kind:
            self.order.append(path)
        self.kind[path] = kind
        self.meta[path] = meta

    def children(self, path: str) -> list[str]:
        prefix = (path.rstrip("/") or "") + "/"
        return [item for item in self.order
                if item.startswith(prefix) and "/" not in item[len(prefix):]]


class FakePath:
    """`env_requirements.py` 里 `Path(...)` 的替身（只实现用到的三个面）。"""

    def __init__(self, value):
        self._value = _norm(value)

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

    def is_file(self):
        rec("is_file", self._value)
        return TREE.kind.get(self._value) == "file"

    def glob(self, pattern):
        rec("glob", [self._value, str(pattern)])
        return [FakePath(item) for item in TREE.children(self._value)
                if fnmatch.fnmatch(item.rsplit("/", 1)[-1], str(pattern))]

    def read_text(self, encoding=None, errors=None):
        rec("read", self._value)
        meta = TREE.meta.get(self._value) or {}
        if meta.get("read_fail"):
            raise OSError(5, "Input/output error", self._value)
        if "text" not in meta:
            raise FileNotFoundError(2, "No such file or directory", self._value)
        return str(meta["text"])


# ── 注入 / 还原 ───────────────────────────────────────────────────────────────
def _snapshot() -> dict:
    return {"path": ER.Path}


ORIGINALS = _snapshot()


@contextlib.contextmanager
def injected(case: dict):
    global TREE
    saved = _snapshot()
    TREE = Tree(case)
    ER.Path = FakePath
    try:
        yield
    finally:
        ER.Path = saved["path"]
        TREE = None
        CALLS.clear()


def _assert_restored() -> None:
    now = _snapshot()
    leaked = [name for name, value in ORIGINALS.items() if now[name] is not value]
    if TREE is not None:
        leaked.append("TREE")
    if leaked:
        raise AssertionError("regen 没有还原这些模块级名字：" + "、".join(leaked))


# ── 逐条用例 ─────────────────────────────────────────────────────────────────
def _root(case: dict) -> FakePath:
    return FakePath(str(case.get("root") or "/proj"))


def _call(fn, *args, **kwargs) -> dict:
    try:
        return {"result": jsonable(fn(*args, **kwargs)), "error": None}
    except Exception as exc:                      # noqa: BLE001 —— 只冻类名（见文件头）
        return {"result": None, "error": "<EXC>", "message": str(exc)}


def dispatch(case: dict):
    fn = case["fn"]
    if fn == "parse_nvmrc":
        return _call(ER._parse_nvmrc, _root(case))
    if fn == "parse_package_json":
        return _call(ER._parse_package_json, _root(case))
    if fn == "parse_pom":
        return _call(ER._parse_pom, _root(case))
    if fn == "parse_gradle":
        return _call(ER._parse_gradle, _root(case))
    if fn == "parse_dockerfiles":
        return _call(ER._parse_dockerfiles, _root(case))
    if fn == "extract_requirements":
        return _call(ER.extract_requirements, _root(case))
    if fn == "version_tuple":
        return _call(ER._version_tuple, str(case.get("spec") or ""))
    if fn == "satisfied":
        return _call(ER._satisfied, str(case.get("need") or ""), case.get("have"))
    if fn == "is_absent":
        return _call(ER._is_absent, str(case.get("have") or ""))
    if fn == "compare_requirements":
        return _call(ER.compare_requirements, list(case.get("reqs") or []),
                     _env(case))
    if fn == "merge_requirements":
        return _call(ER.merge_requirements, list(case.get("rows") or []))
    raise AssertionError(f"未知 fn：{fn}")


class _Env:
    """`env` 的替身：只要 `runtimes` / `tools` 两张表。"""

    def __init__(self, case: dict) -> None:
        self.runtimes = dict(case.get("runtimes") or {})
        self.tools = dict(case.get("tools") or {})


def _env(case: dict) -> _Env:
    return _Env(case)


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
        "IMAGE_KIND": {key: ER._IMAGE_KIND[key] for key in sorted(ER._IMAGE_KIND)},
        "RT_KIND_USED": False,
        "JAVA_VERSION": ER._JAVA_VERSION_RE.pattern,
        "GRADLE_SOURCE": ER._GRADLE_SOURCE_RE.pattern,
        "FROM": ER._FROM_RE.pattern,
        "GO_MOD": ER._GO_MOD_RE.pattern,
        "PY_REQUIRES": ER._PY_REQUIRES_RE.pattern,
    }
    _assert_restored()
    return {
        "note": "由 regen.py 跑参考实现（`intake/env_requirements.py`）生成；注入面 = 假 "
                "`intake.env_requirements.Path`（is_file / read_text / glob 逐条进 calls）。"
                "**一次真读盘、一次子进程、一次出网都没有**。`_RT_KIND` 是参考实现里的**死常量**"
                "（全模块没人用）⇒ 按 `_SafeDict` 的先例不搬，只在 constants 里记一句。"
                "**不要手改**",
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
