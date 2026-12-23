r"""`sandbox/{analyzer,policy,snapshot}.py`（416 行）金标的参考侧生成器。

用法（ext4 沙盒里跑，输出写回 D:）：

    python3 testdata/golden/sandbox/regen.py --out-dir /mnt/d/.new_project/deployfix/testdata/golden/sandbox

Go 侧对位的包是 `internal/sandbox`（三个文件一个包：analyzer / policy / snapshot —— 它们是
同一条链：**解析命令 → 分级 → 定审批 → 快照/回滚**，彼此没有循环依赖）。

**这是安全敏感的一层**，所以本域的第一条纪律是**判据逐字照抄**：

- **T3 真值表**：`tier == 3` 时 `setting` 先被强制成 `danger`，**无快照直接拒绝**，
  有快照也要用户显式确认（`Decision("user", …)`）；**永不自动放行**。
- **危险模式**（`DANGER_PATTERNS`）命中 → `tier = 3`（只在 `tier < 3` 时提升）+ `danger=True`；
  `sudo` / `su` 出现在 argv 里 → **直接 deny**（在族记忆与档位之前）。
- 会话级族记忆**只对 `tier <= 1` 且非 danger 生效** —— 免得"批准一次 compose up"顺带放过
  `docker rm` / `rm -rf`。

**注入面清单**（全部成对 `finally` 还原 + `_assert_restored()` 自检）：

| 被换掉的模块级名字 | 假件回答什么 |
|---|---|
| `shellenv.split_command_line` | 真实现（已迁）—— 只换它读的 `shellenv.sys.platform` |
| `shellenv.sys` | 用例声明的 `platform`（`linux` / `win32`）→ 决定 POSIX 词法还是 Windows 词法 |
| `pathlib.Path.exists` / `is_file` | 用例声明的假文件树 |
| `pathlib.Path.mkdir` | 假件里建目录（**真盘一个字节都不写**） |
| `pathlib.Path.unlink` | 假件里删文件 |
| `pathlib.Path.open` | 捕获 `_append` 写进去的每一行 |
| `pathlib.Path.read_text` | 用例声明的 `snapshots.jsonl` 内容 |
| `shutil.copy2` | 假件里复制（记 `[src, dst]`） |
| `subprocess.run` | `git rev-parse` / `git status` 的 rc/stdout（argv + timeout 逐字进 `calls`） |
| `snapshot.datetime` | 固定时刻（`ts` 是 `SnapshotEntry` 的一个字段，会进 `snapshots.jsonl`） |

**一次真写盘、一次真子进程都没有。**
"""
from __future__ import annotations

import argparse
import contextlib
import json
import pathlib
import shutil
import subprocess
import sys
import types

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]
sys.path.insert(0, str(ROOT.parent / "python-reference"))   # `_ref`（参考实现已归档）
from _ref import ensure_on_path  # noqa: E402  （找不到会响亮回错，绝不静默）

ensure_on_path()

from deployfix import shellenv as SH  # noqa: E402
from deployfix.sandbox import analyzer as AN  # noqa: E402
from deployfix.sandbox import policy as PO  # noqa: E402
from deployfix.sandbox import snapshot as SN  # noqa: E402

CALLS: list = []


def jsonable(value):
    if isinstance(value, pathlib.PurePath):
        return str(value)
    if isinstance(value, tuple):
        return [jsonable(item) for item in value]
    if isinstance(value, dict):
        return {str(key): jsonable(item) for key, item in value.items()}
    if isinstance(value, (set, frozenset)):
        return sorted(jsonable(item) for item in value)
    if isinstance(value, list):
        return [jsonable(item) for item in value]
    if hasattr(value, "__dict__") and not isinstance(value, type):
        return {key: jsonable(item) for key, item in vars(value).items()}
    return value


# ── 假平台（只影响 `shellenv._is_windows`）────────────────────────────────────
PLATFORM = "linux"
REAL_SYS = SH.sys


def _fake_sys():
    return types.SimpleNamespace(platform=PLATFORM)


# ── 假文件系统（`snapshot` 的读写两面）────────────────────────────────────────
class Tree:
    """一棵假文件树：`files`（路径 → 文本）+ `dirs`（集合）。**不碰真盘。**"""

    def __init__(self, case: dict) -> None:
        spec = case.get("fs") or {}
        self.files: dict[str, str] = {str(k): str(v) for k, v in (spec.get("files") or {}).items()}
        self.dirs: set[str] = {str(item) for item in (spec.get("dirs") or [])}
        self.appends: dict[str, str] = {}

    def exists(self, path: str) -> bool:
        return path in self.files or path in self.dirs

    def is_file(self, path: str) -> bool:
        return path in self.files

    def mkdir(self, path: str) -> None:
        self.dirs.add(path)

    def unlink(self, path: str) -> None:
        self.files.pop(path, None)

    def read(self, path: str) -> str:
        if path not in self.files:
            raise FileNotFoundError(2, "No such file or directory", path)
        return self.files[path]

    def copy(self, src: str, dst: str) -> None:
        if src not in self.files:
            raise FileNotFoundError(2, "No such file or directory", src)
        self.files[dst] = self.files[src]


TREE = None


def fake_exists(self):
    CALLS.append({"exists": str(self)})
    return bool(TREE.exists(str(self)))


def fake_is_file(self):
    CALLS.append({"is_file": str(self)})
    return bool(TREE.is_file(str(self)))


def fake_mkdir(self, mode=0o777, parents=False, exist_ok=False):
    CALLS.append({"mkdir": str(self), "parents": bool(parents), "exist_ok": bool(exist_ok)})
    target = str(self)
    TREE.mkdir(target)
    if parents:
        parent = pathlib.PurePosixPath(target).parent
        while str(parent) not in (".", "/", ""):
            TREE.mkdir(str(parent))
            parent = parent.parent


def fake_unlink(self, missing_ok=False):
    CALLS.append({"unlink": str(self)})
    if not TREE.exists(str(self)) and not missing_ok:
        raise FileNotFoundError(2, "No such file or directory", str(self))
    TREE.unlink(str(self))


class _AppendWriter:
    def __init__(self, path: str) -> None:
        self._path = path

    def __enter__(self):
        return self

    def __exit__(self, *exc):
        return False

    def write(self, text: str) -> int:
        TREE.appends[self._path] = TREE.appends.get(self._path, "") + str(text)
        TREE.files[self._path] = TREE.appends[self._path]
        return len(str(text))


def fake_open(self, mode="r", *args, **kwargs):
    CALLS.append({"open": str(self), "mode": str(mode)})
    if "a" in str(mode):
        return _AppendWriter(str(self))
    raise FileNotFoundError(2, "No such file or directory", str(self))


def fake_read_text(self, encoding=None, errors=None):
    CALLS.append({"read": str(self)})
    return TREE.read(str(self))


def fake_copy2(src, dst, **kwargs):
    CALLS.append({"copy2": [str(src), str(dst)]})
    TREE.copy(str(src), str(dst))


# ── 假 subprocess.run（`record_exec_pre` 的两条 git 命令）────────────────────
class _FakeCompleted:
    def __init__(self, spec: dict) -> None:
        self.returncode = int(spec.get("rc") or 0)
        self.stdout = str(spec.get("stdout") or "")
        self.stderr = str(spec.get("stderr") or "")


RUN: dict = {}
RUN_RAISE: dict = {}


def fake_subprocess_run(argv, **kwargs):
    key = " ".join(str(item) for item in argv)
    CALLS.append({"run": [str(item) for item in argv],
                  "timeout": int(kwargs.get("timeout") or 0)})
    kind = RUN_RAISE.get(key)
    if kind == "timeout":
        raise subprocess.TimeoutExpired(cmd=list(argv), timeout=kwargs.get("timeout"))
    if kind == "oserror":
        raise OSError("runner 起不来（金标里冻结的异常分支）")
    return _FakeCompleted(RUN.get(key) or {"rc": 1})


# ── 假时钟（`SnapshotEntry.ts`）───────────────────────────────────────────────
NOW = "2026-01-02T03:04:05.123456+00:00"


class _FakeDatetime:
    @staticmethod
    def now(tz=None):
        return types.SimpleNamespace(isoformat=lambda: NOW)


# ── 注入 / 还原 ───────────────────────────────────────────────────────────────
def _snapshot() -> dict:
    return {
        "split": SH.split_command_line,
        "shellenv_sys": SH.sys,
        "exists": pathlib.Path.exists,
        "is_file": pathlib.Path.is_file,
        "mkdir": pathlib.Path.mkdir,
        "unlink": pathlib.Path.unlink,
        "open": pathlib.Path.open,
        "read_text": pathlib.Path.read_text,
        "copy2": shutil.copy2,
        "run": subprocess.run,
        "datetime": SN.datetime,
    }


ORIGINALS = _snapshot()


@contextlib.contextmanager
def injected(case: dict):
    global TREE, PLATFORM, RUN, RUN_RAISE, NOW
    saved = _snapshot()
    TREE = Tree(case)
    PLATFORM = str(case.get("platform") or "linux")
    RUN = {str(k): dict(v) for k, v in (case.get("run") or {}).items()}
    RUN_RAISE = {str(k): str(v) for k, v in (case.get("run_raise") or {}).items()}
    NOW = str(case.get("now") or "2026-01-02T03:04:05.123456+00:00")
    SH.sys = _fake_sys()
    pathlib.Path.exists = fake_exists
    pathlib.Path.is_file = fake_is_file
    pathlib.Path.mkdir = fake_mkdir
    pathlib.Path.unlink = fake_unlink
    pathlib.Path.open = fake_open
    pathlib.Path.read_text = fake_read_text
    shutil.copy2 = fake_copy2
    subprocess.run = fake_subprocess_run
    SN.datetime = _FakeDatetime
    try:
        yield
    finally:
        SH.sys = saved["shellenv_sys"]
        pathlib.Path.exists = saved["exists"]
        pathlib.Path.is_file = saved["is_file"]
        pathlib.Path.mkdir = saved["mkdir"]
        pathlib.Path.unlink = saved["unlink"]
        pathlib.Path.open = saved["open"]
        pathlib.Path.read_text = saved["read_text"]
        shutil.copy2 = saved["copy2"]
        subprocess.run = saved["run"]
        SN.datetime = saved["datetime"]
        TREE = None
        PLATFORM = "linux"
        RUN = {}
        RUN_RAISE = {}
        NOW = "2026-01-02T03:04:05.123456+00:00"
        CALLS.clear()


def _assert_restored() -> None:
    """收尾自检：**十一个模块级名字 + 四个用例输入全局**必须都回到开跑前的身份。"""
    now = _snapshot()
    leaked = [name for name, value in ORIGINALS.items() if now[name] is not value]
    if TREE is not None:
        leaked.append("TREE")
    if PLATFORM != "linux":
        leaked.append("PLATFORM")
    if RUN or RUN_RAISE:
        leaked.append("RUN")
    if NOW != "2026-01-02T03:04:05.123456+00:00":
        leaked.append("NOW")
    if leaked:
        raise AssertionError("regen 没有还原这些模块级名字：" + "、".join(leaked))


# ── 逐条用例 ─────────────────────────────────────────────────────────────────
def _project_root(case: dict):
    raw = case.get("project_root")
    return pathlib.Path(str(raw)) if raw is not None else None


def _analysis(case: dict):
    spec = case.get("analysis")
    if spec is None:
        return None
    return AN.CommandAnalysis(argv=[str(item) for item in (spec.get("argv") or [])],
                              segments=[[str(item) for item in seg]
                                        for seg in (spec.get("segments") or [])],
                              tier=int(spec.get("tier") or 0),
                              danger=bool(spec.get("danger")),
                              reason=str(spec.get("reason") or "T0"),
                              family=str(spec.get("family") or ""))


def _analysis_json(analysis) -> dict:
    return {"argv": list(analysis.argv), "segments": [list(seg) for seg in analysis.segments],
            "tier": int(analysis.tier), "danger": bool(analysis.danger),
            "reason": str(analysis.reason), "family": str(analysis.family),
            "display": analysis.display()}


def _manager(case: dict):
    return SN.SnapshotManager(pathlib.Path(str(case.get("session_dir") or "/sess")),
                              pathlib.Path(str(case.get("project_root") or "/proj")))


def _snapshot_scenario(case: dict) -> list:
    """一串操作（backup / exec_pre / entries / rollback）→ 每步的结果。"""
    manager = _manager(case)
    out: list = []
    for step in case.get("steps") or []:
        op = str(step.get("op"))
        if op == "backup":
            out.append(jsonable(manager.backup_file(pathlib.Path(str(step.get("path"))))))
        elif op == "exec_pre":
            out.append(jsonable(manager.record_exec_pre([str(i) for i in step.get("argv") or []])))
        elif op == "entries":
            out.append([jsonable(entry) for entry in manager.entries()])
        elif op == "rollback":
            out.append(list(manager.rollback_files()))
        elif op == "appends":
            out.append(dict(TREE.appends))
        else:
            raise AssertionError(f"未知 step：{op}")
    return out


def _command_of(case: dict):
    """命令可以是 `list[str]`（已解析 argv）也可以是 `str`（要走切词）——两处都要认。"""
    command = case.get("command")
    if isinstance(command, list):
        return [str(item) for item in command]
    if command is None:
        return []
    return str(command)


def dispatch(case: dict):
    fn = case["fn"]
    if fn == "analyze":
        return _analysis_json(AN.analyze_command(_command_of(case), _project_root(case)))
    if fn == "analysis_error":
        try:
            AN.analyze_command(_command_of(case), _project_root(case))
        except AN.AnalysisError as exc:
            return {"error": f"<EXC>: {exc}"}
        return {"error": None}
    if fn == "decide":
        analysis = _analysis(case) if case.get("analysis") is not None else AN.analyze_command(
            _command_of(case), _project_root(case))
        decision = PO.decide_approval(
            analysis,
            dict(case.get("approval_cfg") or {}),
            approved_types=set(case.get("approved_types") or []),
            has_snapshot=bool(case.get("has_snapshot")),
            approved_families=set(case.get("approved_families") or []))
        return {"action": decision.action, "reason": decision.reason}
    if fn == "family_of":
        return AN._family_of([str(item) for item in (case.get("argv") or [])])
    if fn == "split_segments":
        return AN._split_segments(str(case.get("command") or ""))
    if fn == "classify":
        return list(AN._classify([str(item) for item in (case.get("argv") or [])]))
    if fn == "display":
        return AN.CommandAnalysis(argv=[str(i) for i in (case.get("argv") or [])]).display()
    if fn == "snapshot_scenario":
        return _snapshot_scenario(case)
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
        "rules": [[tier, pattern.pattern] for tier, pattern in AN.RULES],
        "danger_patterns": [pattern.pattern for pattern in AN.DANGER_PATTERNS],
        "compound": AN._COMPOUND.pattern,
        "win_flag": AN._WIN_FLAG_RE.pattern,
        "windows_cmds": sorted(AN._WINDOWS_CMDS),
        "path_exempt": sorted(AN._PATH_EXEMPT),
        "policy": {"AUTO": PO.AUTO, "CONFIRM_ONCE": PO.CONFIRM_ONCE,
                   "CONFIRM_ALWAYS": PO.CONFIRM_ALWAYS, "DANGER": PO.DANGER},
        "tier_keys": {str(key): value for key, value in sorted(PO.TIER_KEYS.items())},
    }
    _assert_restored()
    return {
        "note": "由 regen.py 跑参考实现（`sandbox/analyzer.py` + `policy.py` + `snapshot.py`）生成；"
                "假 shellenv.sys.platform / 假文件树（读**写**两面）/ 假 subprocess.run / 假时钟。"
                "**不写盘、不起子进程、不执行任何命令**。判据逐字照抄，"
                "**T3 永不自动放行**。**不要手改**",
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
