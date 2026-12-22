r"""`packaging.py::find_engine_bundle` 金标的参考侧生成器（P2 第十九块）。

用法（ext4 沙盒里跑，输出写回 D:）：

    python3 testdata/golden/packaging/regen.py --out-dir /mnt/d/.new_project/deployfix/testdata/golden/packaging

Go 侧对位的包是 `internal/packaging`（入口 `Deps.FindEngineBundle`）。

**这一块会真读这台机器的文件系统**（找 `engine.zip` / `engine/bundle.json` 的候选，
`rglob` 求和、读 `bundle.json`、开 zip）——所以参考侧把"读机器"全换掉：
假 `pathlib.Path.cwd/resolve/is_dir/is_file/exists/glob/rglob/stat/read_text`、
假 `os.environ`、假 `sys.executable`、假 `packaging.__file__`、假 `zipfile.ZipFile`。
**一次真读盘都没有。**

**三条纪律**：

1. **候选顺序是契约**：`环境变量 → 冻结客户端安装根 → LOCALAPPDATA → 仓库 dist/artifacts
   （按名字**倒序**）→ 老布局 dist/engine.zip / dist/engine → 当前目录 → extra`。
   每一段的先后、以及 `sorted(..., reverse=True)` 都在 `calls` + `candidates` 里逐字冻住。
2. **`roots` 给定时只走那一档**（参考实现：`roots = []` + `env = None` 两个赋值把默认搜索整个跳过）
   —— 本域大半用例走这一档（确定性最高，且不碰 `sys.executable` / `__file__`）。
3. **找不到不是错误**：返回 `found=False` + 完整候选清单 + "怎么生成一个"的提示
   （远端可能已经装过引擎了）。
"""
from __future__ import annotations

import argparse
import contextlib
import fnmatch
import io
import json
import os
import pathlib
import sys
import types
import zipfile

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]
sys.path.insert(0, str(ROOT.parent / "python-reference"))   # `_ref`（参考实现已归档）
from _ref import ensure_on_path  # noqa: E402  （找不到会响亮回错，绝不静默）

ensure_on_path()

from deployfix import packaging as PK  # noqa: E402

CALLS: list = []
TREE = None
ZIPS: dict = {}
ENVIRON: dict = {}
EXECUTABLE = "/usr/bin/python3"
MODULE_FILE = "/repo/src/deployfix/packaging.py"
CWD = "/repo"
REAL_OS_ENVIRON = os.environ
REAL_EXECUTABLE = sys.executable
REAL_ZIPFILE = zipfile.ZipFile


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


# ── 假文件树 ─────────────────────────────────────────────────────────────────
class Tree:
    def __init__(self, case: dict) -> None:
        spec = case.get("fs") or {}
        self.dirs: set[str] = {str(item) for item in (spec.get("dirs") or [])}
        self.files: dict[str, dict] = {str(k): dict(v or {})
                                       for k, v in (spec.get("files") or {}).items()}
        self.order: list[str] = [str(item) for item in (spec.get("dirs") or [])] + list(self.files)

    def is_dir(self, path: str) -> bool:
        return path in self.dirs

    def is_file(self, path: str) -> bool:
        return path in self.files

    def exists(self, path: str) -> bool:
        return path in self.dirs or path in self.files

    def stat_size(self, path: str) -> int:
        meta = self.files.get(path)
        if meta is None:
            raise FileNotFoundError(2, "No such file or directory", path)
        return int(meta.get("size") or 0)

    def read(self, path: str) -> str:
        meta = self.files.get(path)
        if meta is None or "text" not in meta:
            raise FileNotFoundError(2, "No such file or directory", path)
        return str(meta["text"])

    def _children(self, base: str) -> list:
        prefix = (base.rstrip("/") or "") + "/"
        return [item for item in self.order
                if item.startswith(prefix) and "/" not in item[len(prefix):]]

    def glob(self, base: str, pattern: str) -> list:
        return sorted(item for item in self._children(base)
                      if fnmatch.fnmatch(item.rsplit("/", 1)[-1], pattern))

    def rglob(self, base: str) -> list:
        prefix = (base.rstrip("/") or "") + "/"
        return [item for item in self.order if item.startswith(prefix)]


def _fake_is_dir(self) -> bool:
    CALLS.append({"is_dir": str(self)})
    return TREE.is_dir(str(self))


def _fake_is_file(self) -> bool:
    CALLS.append({"file": str(self)})
    return TREE.is_file(str(self))


def _fake_exists(self) -> bool:
    CALLS.append({"exists": str(self)})
    return TREE.exists(str(self))


def _fake_stat(self):
    CALLS.append({"stat": str(self)})
    return types.SimpleNamespace(st_size=TREE.stat_size(str(self)))


def _fake_read_text(self, encoding=None, errors=None):
    CALLS.append({"read": str(self)})
    return TREE.read(str(self))


def _fake_glob(self, pattern, **kwargs):
    CALLS.append({"glob": [str(self), str(pattern)]})
    # 实测（Python 3.10.12）：`Path("/不存在").glob("*.zip")` 给 **[]**（pathlib 内部
    # `_ignore_error` 吞掉 OSError）—— 不抛。假件照样给空表（"目录不存在"不是异常分支）。
    if not TREE.is_dir(str(self)):
        return []
    return [pathlib.Path(item) for item in TREE.glob(str(self), str(pattern))]


def _fake_rglob(self, pattern, **kwargs):
    CALLS.append({"rglob": [str(self), str(pattern)]})
    return [pathlib.Path(item) for item in TREE.rglob(str(self))]


def _fake_resolve(self, strict=False):
    return pathlib.Path(str(self))


def _fake_cwd(cls=None):
    """假 `Path.cwd()`。

    签名收 `cls`：`classmethod(f)` 的调用约定就是 `f(cls)`（`Path.cwd` 本身是
    `@classmethod def cwd(cls)`）。自检器比的是**底层函数**（`__func__`）——
    classmethod 每次属性访问都会新建一个绑定方法，`is` 比较对不上。
    """
    CALLS.append({"cwd": True})
    return pathlib.Path(CWD)


def fake_environ_get(name, default=None):
    CALLS.append({"environ": str(name)})
    if str(name) in ENVIRON:
        return ENVIRON[str(name)]
    return default


class _FakeZipFile:
    """`zipfile.ZipFile` 的最小上下文管理器（`open(name)` + `read()`）。"""

    def __init__(self, path, *args, **kwargs) -> None:
        CALLS.append({"zip": [str(path)]})
        self._entries = ZIPS.get(str(path))
        if self._entries is None:
            raise zipfile.BadZipFile(f"File is not a zip file: {path}")

    def __enter__(self):
        return self

    def __exit__(self, *exc):
        return False

    def open(self, name, *args, **kwargs):
        CALLS.append({"zip_open": [str(name)]})
        if str(name) not in self._entries:
            raise KeyError(f"There is no item named {name!r} in the archive")
        return io.BytesIO(str(self._entries[str(name)]).encode("utf-8"))


# ── 注入 / 还原 ───────────────────────────────────────────────────────────────
def _snapshot() -> dict:
    return {
        "is_dir": pathlib.Path.is_dir,
        "is_file": pathlib.Path.is_file,
        "exists": pathlib.Path.exists,
        "stat": pathlib.Path.stat,
        "read_text": pathlib.Path.read_text,
        "glob": pathlib.Path.glob,
        "rglob": pathlib.Path.rglob,
        "resolve": pathlib.Path.resolve,
        # `Path.cwd` 是 classmethod：每次属性访问都是一个**新的绑定方法**，
        # 所以自检器拿底层函数（`__func__`）比身份。
        "cwd": pathlib.Path.cwd.__func__,
        "environ": os.environ,
        "executable": sys.executable,
        "module_file": PK.__file__,
        "zipfile": zipfile.ZipFile,
    }


ORIGINALS = _snapshot()


@contextlib.contextmanager
def injected(case: dict):
    global TREE, ZIPS, ENVIRON, EXECUTABLE, MODULE_FILE, CWD
    saved = _snapshot()
    TREE = Tree(case)
    # `zips` 在**用例顶层**（与 `fs` 平级）：它描述的是"这个 zip 路径里有哪些条目"，
    # 不是文件树的一部分。
    ZIPS = {str(k): dict(v or {}) for k, v in (case.get("zips") or {}).items()}
    ENVIRON = {str(k): str(v) for k, v in (case.get("env") or {}).items()}
    EXECUTABLE = str(case.get("executable") or "/usr/bin/python3")
    MODULE_FILE = str(case.get("module_file") or "/repo/src/deployfix/packaging.py")
    CWD = str(case.get("cwd") or "/repo")
    pathlib.Path.is_dir = _fake_is_dir
    pathlib.Path.is_file = _fake_is_file
    pathlib.Path.exists = _fake_exists
    pathlib.Path.stat = _fake_stat
    pathlib.Path.read_text = _fake_read_text
    pathlib.Path.glob = _fake_glob
    pathlib.Path.rglob = _fake_rglob
    pathlib.Path.resolve = _fake_resolve
    pathlib.Path.cwd = classmethod(_fake_cwd)
    # 换掉 `os.environ` 是这一域的**注入面本身**（参考实现读 `DEPLOYFIX_ENGINE_BUNDLE` /
    # `LOCALAPPDATA`）；ruff 的 B003 针对的是"想清空环境变量"的误用，这里是**成对
    # `finally` 还原**的假件，语义不同。
    os.environ = types.SimpleNamespace(get=fake_environ_get)  # noqa: B003
    sys.executable = EXECUTABLE
    PK.__file__ = MODULE_FILE
    zipfile.ZipFile = _FakeZipFile
    try:
        yield
    finally:
        pathlib.Path.is_dir = saved["is_dir"]
        pathlib.Path.is_file = saved["is_file"]
        pathlib.Path.exists = saved["exists"]
        pathlib.Path.stat = saved["stat"]
        pathlib.Path.read_text = saved["read_text"]
        pathlib.Path.glob = saved["glob"]
        pathlib.Path.rglob = saved["rglob"]
        pathlib.Path.resolve = saved["resolve"]
        pathlib.Path.cwd = classmethod(saved["cwd"])
        os.environ = saved["environ"]  # noqa: B003 —— 与上面那处成对的还原
        sys.executable = saved["executable"]
        PK.__file__ = saved["module_file"]
        zipfile.ZipFile = saved["zipfile"]
        TREE = None
        ZIPS = {}
        ENVIRON = {}
        EXECUTABLE = "/usr/bin/python3"
        MODULE_FILE = "/repo/src/deployfix/packaging.py"
        CWD = "/repo"
        CALLS.clear()


def _assert_restored() -> None:
    """收尾自检：**十三个模块级名字 + 六个用例输入全局**必须都回到开跑前的身份。

    注意 `os.environ` / `sys.executable` / `pathlib.Path.stat` 三个是**全局**共享的
    （pytest 自己也在用 `Path.stat`）—— 漏还原的后果按 docs §10.4 第 115 条那次实测，
    可能是"后面的域迟到地红"，也可能是 **pytest INTERNALERROR**。见反证脚本的阴性对照。
    """
    now = _snapshot()
    leaked = [name for name, value in ORIGINALS.items() if now[name] is not value]
    if TREE is not None:
        leaked.append("TREE")
    if ZIPS or ENVIRON:
        leaked.append("ZIPS/ENVIRON")
    if EXECUTABLE != "/usr/bin/python3":
        leaked.append("EXECUTABLE")
    if MODULE_FILE != "/repo/src/deployfix/packaging.py":
        leaked.append("MODULE_FILE")
    if CWD != "/repo":
        leaked.append("CWD")
    if leaked:
        raise AssertionError("regen 没有还原这些模块级名字：" + "、".join(leaked))


# ── 逐条用例 ─────────────────────────────────────────────────────────────────
def dispatch(case: dict):
    fn = case["fn"]
    if fn == "find_engine_bundle":
        roots = case.get("roots")
        kwargs = {}
        if roots is not None:
            kwargs["roots"] = [str(item) for item in roots]
        if case.get("extra") is not None:
            kwargs["extra"] = [str(item) for item in case["extra"]]
        return PK.find_engine_bundle(**kwargs)
    raise AssertionError(f"未知 fn：{fn}")


def run_case(case: dict) -> dict:
    CALLS.clear()
    with injected(case):
        result = dispatch(case)
        calls = jsonable([dict(item) for item in CALLS])
    CALLS.clear()
    return {"result": jsonable(result), "calls": calls}


FIND_HINT = ("远端没装引擎时先推它（推一次就够，之后会复用）")


def build(cases: dict) -> dict:
    out = {"cases": {case["id"]: run_case(case) for case in cases.get("cases", [])}}
    out["constants"] = {"BUNDLE_SCHEMA": PK.BUNDLE_SCHEMA, "MANIFEST_NAME": PK.MANIFEST_NAME,
                        "ROOT_PACKAGE": PK.ROOT_PACKAGE}
    _assert_restored()
    return {
        "note": "由 regen.py 跑参考实现（`packaging.py::find_engine_bundle`）生成；"
                "假 pathlib（cwd/resolve/is_dir/is_file/exists/glob/rglob/stat/read_text）/ "
                "假 os.environ / 假 sys.executable / 假 __file__ / 假 zipfile.ZipFile。"
                "**一次真读盘都没有**。候选顺序与 `size_mb` 的舍入口径都逐字冻住。**不要手改**",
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
    print(f"已写 expected.json：cases {len(expected['cases'])} 条")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
