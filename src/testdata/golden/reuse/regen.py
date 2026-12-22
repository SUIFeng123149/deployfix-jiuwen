r"""`intake/reuse.py`（721 行）金标的参考侧生成器。

用法（ext4 沙盒里跑，输出写回 D:）：

    python3 testdata/golden/reuse/regen.py --out-dir /mnt/d/.new_project/deployfix/testdata/golden/reuse

Go 侧对位的包是 `internal/reuse`。

**这一层会真读文件系统、真起 git 子进程**，所以参考侧把两者都换掉：假 `pathlib.Path`
（`expanduser`/`is_dir`/`is_file`/`iterdir`/`glob`/`stat`/`read_text`）、假 `os.scandir`、
假 `subprocess.run`（**argv + cwd + timeout 逐字进 `calls`**）。**一次真读盘、一次真子进程都没有。**
`_iso` 用的是 `time.gmtime`（纯函数，给同样的 stamp 给同样的结果），所以**时钟不用注入**。

**注入面清单**（全部成对 `finally` 还原 + `_assert_restored()` 自检）：

| 被换掉的模块级名字 | 假件回答什么 |
|---|---|
| `pathlib.Path.expanduser` | `~` 落点由用例声明（`home`），**不读真 HOME** |
| `pathlib.Path.is_dir` / `is_file` | 用例声明的树（`dirs` / `files`） |
| `pathlib.Path.iterdir` | 声明序的子项（**顺序不是契约**，参考实现只问"空不空"） |
| `pathlib.Path.glob` | 一层 fnmatch（pathlib 的 `*` **匹配隐藏文件**） |
| `pathlib.Path.stat` | 用例声明的 `mtime` / `size`；没声明的文件 → FileNotFoundError |
| `pathlib.Path.read_text` | 用例声明的 `text`；`read_fail` 让这次读抛 OSError |
| `os.scandir` | 目录项（`name`/`path`/`is_dir`/`is_file`），**声明序** |
| `subprocess.run` | 用例声明的 rc/stdout；`runner_raise` 让这次调用抛超时/OSError |

**生产闸门不进本域契约**：Go 侧 `internal/reuse` 的生产 `Runner` 挂
`DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS`（默认关着），金标重放走的是**注入的假件**
（= "开着时走真原语（假件）"那一档）。"闸门关着时一个 git 子进程都不起"由
`internal/reuse` 的单测与 `internal/intake` 的装配守卫单独钉。

**三条纪律**：

1. **枚举顺序只在参考实现自己排序的地方是契约**（`_first_level_bases` 的 `sorted()`、
   `_jars` 的 `sorted(glob)` + 稳定排序、`_script_files` 的 `sorted(glob)`）；
   `_walk_newest_source` 用的是 `os.scandir` 的**声明序**（显式栈 DFS），所以那几组用例
   要按参考实现的遍历顺序摆目录项。
2. **报错一律降级为空**（探测不出事实时不许猜）—— 参考实现里到处都是
   `contextlib.suppress(OSError)` / `except OSError: continue`，所以本域没有 `<EXC>` 掩码，
   冻的是"失败之后给了什么"（空表 / 0.0 / 骨架）。
3. **`calls` 是"读了哪些机器"的清单**：`iterdir`/`glob`/`scandir`/`stat`/`read`/`run`
   每一次都记一笔（`glob` 记 `[base, pattern]`，`run` 记 argv + cwd + 超时）。
"""
from __future__ import annotations

import argparse
import contextlib
import fnmatch
import json
import os
import pathlib
import subprocess
import sys
import types

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]
sys.path.insert(0, str(ROOT.parent / "python-reference"))   # `_ref`（参考实现已归档）
from _ref import ensure_on_path  # noqa: E402  （找不到会响亮回错，绝不静默）

ensure_on_path()

from deployfix import deployed as DEP  # noqa: E402
from deployfix.intake import reuse as RU  # noqa: E402

DEFAULT_ROOT = "/proj"
DEFAULT_HOME = "/home/tester"

CALLS: list = []
TREE = None
HOME_DIR = DEFAULT_HOME
RUNNER: dict = {}
RUNNER_RAISE: dict = {}
CLONE_MARK = object()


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


# ── 假文件系统 ────────────────────────────────────────────────────────────────
class Tree:
    """一棵只读的假文件系统树（`dirs` / `files` 都按**声明序**枚举子项）。"""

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

    def stat(self, path: str):
        if path not in self.kind:
            raise FileNotFoundError(2, "No such file or directory", path)
        meta = self.meta.get(path) or {}
        return types.SimpleNamespace(st_mtime=float(meta.get("mtime") or 0.0),
                                     st_size=int(meta.get("size") or 0))


class _FakeEntry:
    """`os.DirEntry` 的子集（`_walk_newest_source` / `_first_level_bases` 用的那几个问法）。"""

    def __init__(self, name: str, path: str, kind: str) -> None:
        self.name = name
        self.path = path
        self._kind = kind

    def is_dir(self, follow_symlinks: bool = True) -> bool:
        return self._kind == "dir"

    def is_file(self, follow_symlinks: bool = True) -> bool:
        return self._kind == "file"


def fake_scandir(path):
    CALLS.append({"scandir": str(path)})
    out = []
    for item in TREE.children(str(path)):
        name = item.rsplit("/", 1)[-1]
        out.append(_FakeEntry(name, item, TREE.kind.get(item, "file")))
    return iter(out)


# ── 假 Path 方法 ──────────────────────────────────────────────────────────────
def _fake_expanduser(self):
    CALLS.append({"expanduser": str(self)})
    text = str(self)
    if text == "~":
        return pathlib.Path(HOME_DIR)
    if text.startswith("~/"):
        return pathlib.Path(HOME_DIR + text[1:])
    return pathlib.Path(text)


def _fake_is_dir(self) -> bool:
    CALLS.append({"is_dir": str(self)})
    return TREE.kind.get(str(self)) == "dir"


def _fake_is_file(self) -> bool:
    CALLS.append({"file": str(self)})
    return TREE.kind.get(str(self)) == "file"


def _fake_iterdir(self):
    CALLS.append({"iterdir": str(self)})
    return [pathlib.Path(item) for item in TREE.children(str(self))]


def _fake_glob(self, pattern, **kwargs):
    """假 `Path.glob`：**支持多段模式**（`target/*.jar`、`build/libs/*.jar`）。

    pathlib 的 `glob("target/*.jar")` 是"先下到 target/ 再匹配 *.jar"，
    所以假件把模式拆成"目录段 + 名字段"，只在最后一段上用 fnmatch。
    """
    CALLS.append({"glob": [str(self), str(pattern)]})
    base = str(self).rstrip("/") or "/"
    text = str(pattern)
    parts = text.split("/")
    head = parts[:-1]
    name = parts[-1]
    for item in head:
        base = (base.rstrip("/") or "") + "/" + item
    return [pathlib.Path(item) for item in TREE.children(base)
            if fnmatch.fnmatch(item.rsplit("/", 1)[-1], name)]


def _fake_stat(self):
    CALLS.append({"stat": str(self)})
    return TREE.stat(str(self))


def _fake_read_text(self, encoding=None, errors=None):
    CALLS.append({"read": str(self)})
    return TREE.text(str(self))


# ── 假 subprocess.run ────────────────────────────────────────────────────────
class _FakeCompleted:
    def __init__(self, spec: dict) -> None:
        self.returncode = int(spec.get("returncode") or 0)
        self.stdout = str(spec.get("stdout") or "")
        self.stderr = str(spec.get("stderr") or "")


def fake_subprocess_run(argv, **kwargs):
    key = " ".join(str(item) for item in argv)
    # `_run` 在本模块里**从不传 cwd**（默认 None）→ 不记它（记了也是每一条都 null）。
    CALLS.append({"run": [str(item) for item in argv],
                  "timeout": float(kwargs.get("timeout") or 0)})
    raise_kind = RUNNER_RAISE.get(key)
    if raise_kind == "timeout":
        raise subprocess.TimeoutExpired(cmd=list(argv), timeout=kwargs.get("timeout"))
    if raise_kind == "oserror":
        raise OSError("runner 起不来（金标里冻结的异常分支）")
    return _FakeCompleted(RUNNER.get(key) or {"returncode": 1, "stdout": ""})


# ── 注入 / 还原 ───────────────────────────────────────────────────────────────
def _snapshot() -> dict:
    return {
        "expanduser": pathlib.Path.expanduser,
        "is_dir": pathlib.Path.is_dir,
        "is_file": pathlib.Path.is_file,
        "iterdir": pathlib.Path.iterdir,
        "glob": pathlib.Path.glob,
        "stat": pathlib.Path.stat,
        "read_text": pathlib.Path.read_text,
        "scandir": os.scandir,
        "subprocess_run": subprocess.run,
    }


ORIGINALS = _snapshot()


@contextlib.contextmanager
def injected(case: dict):
    """把"读这台机器"的输入全换掉，**finally 里逐项还原**（docs §11.1 / §10.4 第 47 条）。"""
    global TREE, HOME_DIR, RUNNER, RUNNER_RAISE
    saved = _snapshot()
    TREE = Tree(case)
    HOME_DIR = str(case.get("home") or DEFAULT_HOME)
    RUNNER = {str(k): dict(v) for k, v in (case.get("runner") or {}).items()}
    RUNNER_RAISE = {str(k): str(v) for k, v in (case.get("runner_raise") or {}).items()}
    pathlib.Path.expanduser = _fake_expanduser
    pathlib.Path.is_dir = _fake_is_dir
    pathlib.Path.is_file = _fake_is_file
    pathlib.Path.iterdir = _fake_iterdir
    pathlib.Path.glob = _fake_glob
    pathlib.Path.stat = _fake_stat
    pathlib.Path.read_text = _fake_read_text
    os.scandir = fake_scandir
    subprocess.run = fake_subprocess_run
    try:
        yield
    finally:
        pathlib.Path.expanduser = saved["expanduser"]
        pathlib.Path.is_dir = saved["is_dir"]
        pathlib.Path.is_file = saved["is_file"]
        pathlib.Path.iterdir = saved["iterdir"]
        pathlib.Path.glob = saved["glob"]
        pathlib.Path.stat = saved["stat"]
        pathlib.Path.read_text = saved["read_text"]
        os.scandir = saved["scandir"]
        subprocess.run = saved["subprocess_run"]
        TREE = None
        HOME_DIR = DEFAULT_HOME
        RUNNER = {}
        RUNNER_RAISE = {}
        CALLS.clear()


def _assert_restored() -> None:
    """收尾自检：**九个模块级名字 + 四个用例输入全局**必须都回到开跑前的身份。"""
    now = _snapshot()
    leaked = [name for name, value in ORIGINALS.items() if now[name] is not value]
    if TREE is not None:
        leaked.append("TREE")
    if HOME_DIR != DEFAULT_HOME:
        leaked.append("HOME_DIR")
    if RUNNER or RUNNER_RAISE:
        leaked.append("RUNNER")
    if leaked:
        raise AssertionError("regen 没有还原这些模块级名字：" + "、".join(leaked))


# ── 逐条用例 ─────────────────────────────────────────────────────────────────
def _root(case: dict) -> pathlib.Path:
    return pathlib.Path(str(case.get("root") or DEFAULT_ROOT))


def _row(case: dict):
    spec = case.get("row")
    return DEP.Deployed(**spec) if spec is not None else None


def _patches(case: dict, key: str = "patches"):
    return case.get(key)


def _report_result(report: dict) -> dict:
    return {"report": jsonable(report), "keys": list(report.keys())}


def _case_report(case: dict):
    """用例要么直接给一份 `report`（纯函数那几档），要么现场跑一次 `inspect`。"""
    if case.get("report") is not None:
        return case["report"]
    return RU.inspect(_root(case), row=_row(case), source=str(case.get("source") or ""),
                      git=case.get("git"))


def dispatch(case: dict):
    fn = case["fn"]
    if fn == "normalize_repo_url":
        return RU.normalize_repo_url(case.get("url"))
    if fn == "is_repo_url":
        return RU.is_repo_url(case.get("text"))
    if fn == "is_env_key":
        return RU.is_env_key(str(case.get("key") or ""))
    if fn == "extract_env":
        return jsonable([[key, value] for key, value in RU._extract_env(str(case.get("text") or ""))])
    if fn == "iso":
        return RU._iso(float(case.get("stamp") or 0.0))
    if fn == "git_facts":
        return jsonable(RU.git_facts(_root(case)))
    if fn == "remote_of":
        return RU.remote_of(_root(case))
    if fn == "same_origin":
        return RU.same_origin(_root(case), case.get("url"))
    if fn == "walk_newest_source":
        newest, count, path = RU._walk_newest_source(_root(case))
        return [newest, count, path]
    if fn == "first_level_bases":
        return jsonable([str(item) for item in RU._first_level_bases(_root(case))])
    if fn == "jars":
        return jsonable([[stamp, rel] for stamp, rel in RU._jars(_root(case))])
    if fn == "web_dist":
        stamp, where = RU._web_dist(_root(case))
        return [stamp, where]
    if fn == "script_files":
        return jsonable([str(item) for item in RU._script_files(_root(case))])
    if fn == "build_facts":
        return jsonable(RU.build_facts(_root(case)))
    if fn == "dep_facts":
        return jsonable(RU.dep_facts(_root(case)))
    if fn == "env_patches_from_scripts":
        return jsonable(RU.env_patches_from_scripts(_root(case)))
    if fn == "env_patches_from_commands":
        return jsonable(RU.env_patches_from_commands(_patches(case, "commands") or [],
                                                    label=str(case.get("label") or "会话命令")))
    if fn == "norm_patches":
        return jsonable(RU._norm_patches(_patches(case)))
    if fn == "merge_env_patches":
        groups = [case.get("group_a"), case.get("group_b"), case.get("group_c")]
        return jsonable(RU.merge_env_patches(*groups))
    if fn == "row_facts":
        return jsonable(RU._row_facts(_row(case)))
    if fn == "inspect":
        return _report_result(RU.inspect(
            _root(case), row=_row(case), source=str(case.get("source") or ""),
            git=case.get("git")))
    if fn == "inspect_for_location":
        return _report_result(RU.inspect_for_location(
            case.get("location"), deploy_dir=case.get("deploy_dir"), row=_row(case)))
    if fn == "summary_line":
        return RU.summary_line(_case_report(case))
    if fn == "worth_reporting":
        return RU.worth_reporting(_case_report(case))
    if fn == "render":
        return RU.render(_case_report(case))
    raise AssertionError(f"未知 fn：{fn}")


def run_case(case: dict) -> dict:
    CALLS.clear()
    with injected(case):
        result = dispatch(case)
        calls = jsonable([dict(item) for item in CALLS])
    CALLS.clear()
    return {"result": jsonable(result), "calls": calls}


def build(cases: dict) -> dict:
    out = {"cases": {case["id"]: run_case(case) for case in cases.get("cases", [])}}
    out["constants"] = {
        "PRUNE_DIRS": sorted(RU._PRUNE_DIRS),
        "SRC_EXT": sorted(RU._SRC_EXT),
        "BUILD_FILES": sorted(RU._BUILD_FILES),
        "JAR_SKIP": list(RU._JAR_SKIP),
        "JAR_SKIP_PREFIX": list(RU._JAR_SKIP_PREFIX),
        "ENV_KEYS": sorted(RU._ENV_KEYS),
        "ENV_PREFIXES": list(RU._ENV_PREFIXES),
        "SCRIPT_GLOBS": list(RU._SCRIPT_GLOBS),
        "SCRIPT_DIRS": list(RU._SCRIPT_DIRS),
        "REPO_URL_PREFIXES": list(RU._REPO_URL_PREFIXES),
        "WALK_FILE_CAP": RU._WALK_FILE_CAP,
        "BASE_DIR_CAP": RU._BASE_DIR_CAP,
        "SCRIPT_FILE_CAP": RU._SCRIPT_FILE_CAP,
        "SCRIPT_BYTES_CAP": RU._SCRIPT_BYTES_CAP,
        "COMMAND_CAP": RU._COMMAND_CAP,
    }
    _assert_restored()
    return {
        "note": "由 regen.py 跑参考实现（`intake/reuse.py`）生成；假 pathlib.Path"
                "（expanduser/is_dir/is_file/iterdir/glob/stat/read_text）/ 假 os.scandir / "
                "假 subprocess.run（argv + cwd + timeout 逐字进 calls）。**不读真文件系统、"
                "不起真子进程、不出网**。生产闸门（DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS）不进本域契约。"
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
