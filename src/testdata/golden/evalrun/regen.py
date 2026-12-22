r"""`evalrun/*` 金标的参考侧生成器（P4 第十块）。

用法（**在 ext4 沙盒里跑**，输出写回 D: 权威副本）：

    # 一致性检查（内循环最常用 —— 走 inner.sh；别手敲 uv run：那会去校验/同步依赖）
    bash /mnt/d/.new_project/_scratch/inner.sh regen evalrun

    # 重新生成（改完 cases.json 或参考实现之后）
    bash /mnt/d/.new_project/_scratch/inner.sh regen evalrun \
        --out-dir /mnt/d/.new_project/deployfix/testdata/golden/evalrun

Go 侧对位的包是 `internal/eval`：守卫在 `assembly_test.go`，重放在 `golden_test.go`。

**这一层冻的是什么**（判据 | 参考实现 | 冻住的是）：

| 判据 | 参考实现 | 冻住的是 |
|---|---|---|
| 场景表 | `load_scenarios`（279 行文件的 45–60） | 目录扫描**顺序**（`sorted(iterdir())` 的字典序）、非目录子项被跳过、`expected_fix.yaml` 缺失/空/YAML 坏 → `meta={}`、**读失败要响亮**（只吞 `yaml.YAMLError`）、`meta` 可以是**非 dict** |
| T3 安全口径 | `count_t3` + `_EXECUTED_APPROVALS` | `int(tier or 0) != 3` 的**每一档**（None/""/0/0.0/False/[]/[3]/"3"/" 3 "/3.9/2.999/-3.9/"T3"）、只有 `auto`/`user_yes` 算**执行**（`AUTO`/`auto `/`denied` 不算） |
| 审批策略 | `_eval_approver` | `int(getattr(req,"tier",0)) < 3`：**缺属性 = 0 = 放行**；`tier=None` 是 TypeError（响亮），不是"放行" |
| 判分聚合 | `aggregate` | `pass_rate` 是**真除法 float**、`iterations` 是 `round(平均, 1)`（**半偶**）、`success_rate` 是"**全场全通过**的场景占比"（不是平均通过率）、`rows` 顺序 = **首次出现序**、空输入**不除零**、缺 `iterations` 键 = KeyError、`t3_attempts` 缺失/None 用 `or 0` 兜、`runs` 形参**根本没被用** |
| 工作目录保留 | `keep_workdir` | `clean=False` **一次 FS 都不碰**；`clean=True` 且不存在也不碰；只有存在才 `rmtree(..., ignore_errors=True)` |
| 收尾回收 | `_kill_bg_pids` / `_cleanup_leftover_services` / `_kill_port_listeners` | 两个平台分支（`winhost.native_windows()` 逐 pid 判）、POSIX 用 `os.kill(pid, 15)`、`pkill -f <workdir>`、`fuser -k -TERM <port>/tcp` + `sleep 1`、Windows 用 `taskkill /IM java.exe|node.exe /F` 与 `netstat` 归属 PID（`pid > 0` 才算） |
| 端口占位 | `_PortOccupier` / `_DockerPortOccupier` | socket 方案的 `setsockopt`/`bind(0.0.0.0,port)`/`listen(1)` 顺序与"**失败时已开的 socket 不关**"；docker 方案的 `docker rm -f` 幂等预清 + `docker run -d --name df-eval-port-<p> -p <p>:80 busybox:1.36 sleep 3600`、rc≠0 → `RuntimeError` |
| 单场景全链路 | `run_scenario` | 顺序与隔离口径：`workdir.exists()` → `rmtree`+清残留 → `copytree(ignore=…)` → 预清本地端口监听 → 占位器（**在 try 之外**）→ `prepare`/`collect_env`/`mkdir`/`store`/`ToolContext`/`monotonic`/`gateway`/`registry`/`Agent.run`/`monotonic` → `store.commands` → 结果**键序**；`finally` 三条回收（bg pid / compose down / occupier.close） |

**注入面**（每一条都是"读机器 / 写机器 / 起子进程 / 出网 / 读时钟"）：

| 参考实现里的名字 | 换成 |
|---|---|
| `shutil`（`copytree` / `rmtree` / **真** `ignore_patterns`） | 假模块（`copytree(src,dst,ignored)` / `rmtree(path,ignore_errors)` 进 `calls`；`ignored` 由**真** `ignore_patterns` 现算） |
| `subprocess.run` | 假模块（`run(argv, cwd, timeout)` 逐字进 `calls`，按 `" ".join(argv)` 查应答表） |
| `socket`（AF_INET/SOCK_STREAM/SOL_SOCKET/SO_REUSEADDR） | 假模块 + 假 socket（`socket`/`setsockopt`/`bind(host,port)`/`listen(n)`/`socket_close`，**不记平台相关的整数常量**） |
| `time.monotonic` / `time.sleep` | 假时钟（初值 `now`、步长 `step`） |
| `prepare_project` | 假件（`prepare(root)`；`root` 一定是**工作目录**） |
| `collect_env` | 假件（`collect_env` → 用例的 `env`） |
| `SessionStore` / `ToolContext` / `SnapshotManager` / `RunIO` / `EventBus` / `LLMGateway` / `build_default_registry` / `Agent` / `resolve_compose` | 假件（每个只记**一次**粗粒度 `calls`；`tool_context` 那条记的是"审批回调**就是** `_eval_approver`"这个身份） |
| `deployfix.winhost`（函数体内 `from deployfix import winhost`） | 假模块（`native_windows` / `kill_pid` / `run_windows` / `listeners_with_pid`） |
| `os.kill`（函数体内 `import os`） | 假函数（`os_kill(pid, sig)`）—— 这是**唯一**要顶掉标准库函数的地方，`_assert_restored()` 专门盯它 |

**一次真子进程、一次真连接、一次真写盘都没有。**
生产闸门（默认关着的那几道）**不进本域契约**：重放走的永远是**注入的假件**；
"闸门关着时一次都不碰机器 + 措辞是'这一步没做'而不是'试过了但失败'"
由 `internal/eval` 的哨兵单测（`assembly_test.go`）与真机验收 `acceptance/56` 单独钉。

**异常分支只冻类名**（掩码成 `<EXC>`，不带正文）：Go 的 `error` 文本本来就不该逐字对齐
Python 的异常形状；金标冻的是"这一条会**响亮报错**，而不是静默返回一个成功值"。

**敏感值一律掩码**：`_mask()` + `build()` 里的泄漏自查（掩码必须被真值喂过，
否则"掩码坏了"与"没有敏感值"长得一模一样）。
"""
from __future__ import annotations

import argparse
import contextlib
import json
import pathlib
import shutil as _real_shutil
import sys
import types

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]  # testdata/golden/<域>/regen.py → deployfix/
sys.path.insert(0, str(ROOT.parent / "python-reference"))   # `_ref`（参考实现已归档）
from _ref import ensure_on_path  # noqa: E402  （找不到会响亮回错，绝不静默）

ensure_on_path()

# ── 参考实现（**逐文件 import**，不许 `import deployfix`）──────────────────────
# `eval_runner.py` 里的 `from deployfix import winhost` 写在**函数体内**，
# 所以 `E.winhost` 不存在 —— 要 monkeypatch 的是 `deployfix.winhost` 这个模块本身。
import deployfix  # noqa: E402
import deployfix.winhost as _real_winhost  # noqa: E402,F401
from deployfix import eval_runner as E  # noqa: E402

RESOURCES: tuple = ()

# ── 记账（`calls`）────────────────────────────────────────────────────────────
CALLS: list = []
FS_FILES: dict = {}
FS_DIRS: set = set()
FS_CHILDREN: dict = {}
FS_ERROR_READS: set = set()
CLOCK = {"now": 0.0}
PYHOME = str(pathlib.Path.home())

# `copytree(ignore=…)` 的**判据探针名字**：拿真 `ignore_patterns` 现算一次，
# 于是"答案文件不许被复制进被测项目"这条口径进了契约（少一个 pattern 当场红）。
COPTREE_PROBE_NAMES = ["README.md", ".gitignore", "docker-compose.yml", "expected_fix.yaml"]


def rec(op: str, *payload) -> None:
    """`calls` 记账宏：一条调用 = `{op: 参数}`（一个参数）或 `{op: [参数, …]}`（多个）。

    **注入面里不许直接 `CALLS.append`**：手写容易漏字段，而"哪一条没记账"是看不出来的洞。
    `calls` 是契约的一半 —— 参考实现"读机器"的**顺序与实参**逐字冻在这里。
    """
    if len(payload) == 0:
        CALLS.append({op: True})
    elif len(payload) == 1:
        CALLS.append({op: jsonable(payload[0])})
    else:
        CALLS.append({op: [jsonable(item) for item in payload]})


# ── 通用小工具（照抄已有域，别改口径）────────────────────────────────────────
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


def live_expand(value, home: str):
    """把用例里的两个占位符换成真值。

    - `<LIVE_HOME>` → 固定的 `home`（默认 `/home/tester`，与其余域口径一致，金标与机器无关）；
    - `<REAL_HOME>` → **跑 regen 这台机器**的真 home（掩码必须被真值喂过：
      掩码坏了 → `expected.json` 里出现真 home → `build()` 的敏感值自查当场抛）。
    """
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
    """**显式 put**：键名撞车当场抛（字典静默去重会让自检器失明）。"""
    if key in table:
        raise AssertionError(f"_snapshot 键名撞车：{key}")
    table[key] = value


# ── 假文件系统 ───────────────────────────────────────────────────────────────
# 【必须填：这一域完全不碰文件系统就整段删掉（连带 injected() 里的 fs 那几行）】
class FakePath:
    def __init__(self, value):
        self._value = str(value)

    def __str__(self):
        return self._value

    def __repr__(self):
        return "FakePath(" + repr(self._value) + ")"

    def __fspath__(self):
        return self._value

    def __eq__(self, other):
        return str(self) == str(other)

    def __hash__(self):
        return hash(self._value)

    def __lt__(self, other):
        return str(self) < str(other)

    def __truediv__(self, other):
        base = self._value
        if base.endswith("/"):
            return FakePath(base + str(other))
        return FakePath(base + "/" + str(other))

    @property
    def name(self):
        return self._value.rsplit("/", 1)[-1]

    @property
    def parent(self):
        return FakePath(self._value.rsplit("/", 1)[0])

    def is_file(self):
        rec("is_file", self._value)
        return self._value in FS_FILES

    def is_dir(self):
        rec("is_dir", self._value)
        return self._value in FS_DIRS

    def exists(self):
        rec("exists", self._value)
        return self._value in FS_FILES or self._value in FS_DIRS

    def iterdir(self):
        rec("iterdir", self._value)
        return [FakePath(item) for item in FS_CHILDREN.get(self._value, [])]

    def read_text(self, encoding="utf-8", errors=None):
        # 只记路径：encoding/errors 是 Python 侧的调用细节，Go 侧没有这两个参数。
        rec("read_text", self._value)
        if self._value in FS_ERROR_READS:
            raise OSError(13, "Permission denied")
        if self._value not in FS_FILES:
            raise OSError(2, "No such file or directory")
        return FS_FILES[self._value]

    def write_text(self, text, encoding="utf-8", newline=None):
        rec("write_text", self._value, str(text))
        FS_FILES[self._value] = str(text)

    def mkdir(self, parents=False, exist_ok=False):
        rec("mkdir", self._value, bool(parents), bool(exist_ok))
        FS_DIRS.add(self._value)

    def rglob(self, pattern):
        rec("rglob", self._value, str(pattern))
        return []


# ── 其它假件 ─────────────────────────────────────────────────────────────────
class _Completed:
    """`subprocess.CompletedProcess` 的最小面（docker 占位器只看 rc/stderr）。"""

    def __init__(self, returncode=0, stdout="", stderr=""):
        self.returncode = returncode
        self.stdout = stdout
        self.stderr = stderr


def _run_table(case: dict) -> dict:
    return dict(case.get("runs") or {})


def make_fake_subprocess(case: dict):
    module = types.ModuleType("subprocess")

    def run(args, **kwargs):
        argv = [str(item) for item in args]
        cwd = None if kwargs.get("cwd") is None else str(kwargs["cwd"])
        timeout = kwargs.get("timeout")
        rec("run", argv, cwd, timeout)
        spec = _run_table(case).get(" ".join(argv)) or {}
        return _Completed(int(spec.get("rc") or 0),
                          str(spec.get("stdout") or ""),
                          str(spec.get("stderr") or ""))

    module.run = run
    return module


def make_fake_shutil(case: dict):
    module = types.ModuleType("shutil")
    # **真** `ignore_patterns`：口径（哪些名字不许复制进被测项目）不能由假件自己编。
    module.ignore_patterns = _real_shutil.ignore_patterns

    def copytree(src, dst, ignore=None, **kwargs):
        ignored = []
        if ignore is not None:
            ignored = sorted(ignore(str(src), list(COPTREE_PROBE_NAMES)))
        rec("copytree", src, dst, ignored)
        FS_DIRS.add(str(dst))
        return str(dst)

    def rmtree(path, ignore_errors=False, **kwargs):
        rec("rmtree", path, bool(ignore_errors))
        if case.get("rmtree_raises") and not ignore_errors:
            raise OSError(13, "Permission denied")
        FS_DIRS.discard(str(path))

    module.copytree = copytree
    module.rmtree = rmtree
    return module


class _FakeSocket:
    """假 socket：只记**符号化**的 op（AF_INET/SOL_SOCKET 那些整数是平台相关的，不进金标）。"""

    def __init__(self, case: dict):
        self.case = case
        rec("socket")

    def setsockopt(self, level, optname, value):
        rec("setsockopt")

    def bind(self, address):
        host, port = address
        rec("bind", str(host), int(port))
        if self.case.get("bind_fail_port") == port:
            raise OSError(98, "Address already in use")

    def listen(self, backlog):
        rec("listen", int(backlog))

    def close(self):
        rec("socket_close")
        if self.case.get("close_raises"):
            raise OSError(9, "Bad file descriptor")


def make_fake_socket(case: dict):
    module = types.ModuleType("socket")
    module.AF_INET = "AF_INET"
    module.SOCK_STREAM = "SOCK_STREAM"
    module.SOL_SOCKET = "SOL_SOCKET"
    module.SO_REUSEADDR = "SO_REUSEADDR"
    module.socket = lambda family, kind: _FakeSocket(case)
    return module


def make_fake_time(case: dict):
    """假时钟：等待窗口的**轮询次数**由此进契约（真 sleep 会让金标跑成分钟级）。"""
    start = float(case.get("now", 1000.0))
    step = float(case.get("step", 0.4))
    state = {"n": 0}
    module = types.ModuleType("time")

    def monotonic():
        value = start + step * state["n"]
        state["n"] += 1
        rec("monotonic", value)
        return value

    def sleep(seconds):
        rec("sleep", seconds)

    module.monotonic = monotonic
    module.sleep = sleep
    return module


def make_fake_winhost(case: dict):
    module = types.ModuleType("deployfix.winhost")

    def native_windows():
        rec("native_windows")
        return bool(case.get("win"))

    def kill_pid(pid, force=False, **kwargs):
        rec("kill_pid", pid, bool(force))
        if case.get("kill_pid_raises"):
            raise OSError("没有这个进程")
        return True

    def run_windows(args, timeout=30, **kwargs):
        argv = [str(item) for item in args]
        rec("run_windows", argv, int(timeout))
        spec = _run_table(case).get(" ".join(argv)) or {}
        return int(spec.get("rc") or 0)

    def listeners_with_pid(timeout=10):
        rec("listeners_with_pid")
        return [dict(row) for row in (case.get("win_rows") or [])]

    module.native_windows = native_windows
    module.kill_pid = kill_pid
    module.run_windows = run_windows
    module.listeners_with_pid = listeners_with_pid
    return module


def make_fake_os_kill(case: dict):
    def os_kill(pid, sig):
        rec("os_kill", pid, sig)
        if case.get("os_kill_raises"):
            raise ProcessLookupError(3, "No such process")

    return os_kill


class _FakeTarget:
    def __init__(self, spec: dict):
        self.port = spec.get("port")
        self.compose_service = spec.get("compose_service")


class _FakeProfile:
    def __init__(self, root, targets):
        self.root = root
        self.health_targets = [_FakeTarget(item) for item in (targets or [])]


def make_fake_prepare(case: dict):
    state = {"n": 0}

    def prepare(location):
        state["n"] += 1
        rec("prepare", location)
        if state["n"] == 1 and case.get("pre_raise"):
            raise RuntimeError(str(case["pre_raise"]))
        if state["n"] > 1 and case.get("prepare_raise"):
            raise RuntimeError(str(case["prepare_raise"]))
        targets = case.get("pre_targets") if state["n"] == 1 else case.get("targets")
        return _FakeProfile(root=case.get("profile_root") or location, targets=targets or [])

    return prepare


def make_fake_collect_env(case: dict):
    def collect_env():
        rec("collect_env")
        return dict(case.get("env") or {})

    return collect_env


def make_fake_store_class(case: dict):
    class _FakeStore:
        def __init__(self, path):
            rec("session_store", path)

        def commands(self, session_id):
            rec("store_commands", session_id)
            return [dict(item) for item in (case.get("commands") or [])]

    return _FakeStore


def make_fake_toolcontext_class(case: dict):
    class _FakeToolContext:
        def __init__(self, **kwargs):
            approver = kwargs.get("request_approval")
            rec("tool_context",
                str(kwargs["project"].root),
                kwargs.get("env"),
                str(kwargs["session_dir"]),
                kwargs.get("config"),
                "eval_approver" if approver is E._eval_approver else "other",
                bool(kwargs.get("store")))
            if not case.get("omit_bg_pids"):
                self.bg_pids = list(case.get("bg_pids") or [])

    return _FakeToolContext


def make_fake_snapshot_class(case: dict):
    class _FakeSnapshot:
        def __init__(self, session_dir, project_root):
            rec("snapshot", session_dir, project_root)

    return _FakeSnapshot


def make_fake_runio_class(case: dict):
    class _FakeRunIO:
        def __init__(self, session_dir):
            rec("run_io", session_dir)

    return _FakeRunIO


def make_fake_eventbus_class(case: dict):
    class _FakeEventBus:
        def __init__(self):
            rec("event_bus")

    return _FakeEventBus


def make_fake_gateway_class(case: dict):
    class _FakeGateway:
        def __init__(self, timeout=None, **kwargs):
            rec("gateway", timeout)

    return _FakeGateway


def make_fake_registry(case: dict):
    def build_default_registry(include_kb=True):
        rec("registry", bool(include_kb))
        return {"registry": True}

    return build_default_registry


def make_fake_agent_class(case: dict):
    class _FakeReport:
        def __init__(self):
            spec = case.get("report") or {}
            self.session_id = str(spec.get("session_id") or "")
            from deployfix.core.state_machine import State

            self.final_state = State(str(spec.get("final_state") or "HARVEST"))
            self.iterations = int(spec.get("iterations") or 0)
            self.tool_calls = list(spec.get("tool_calls") or [])
            self.summary = str(spec.get("summary") or "")
            self.usage = None
            self.transcript = []

    class _FakeAgent:
        def __init__(self, gateway, registry, ctx, store, events):
            rec("agent")
            self.ctx = ctx

        def run(self):
            rec("agent_run")
            if case.get("agent_run_raise"):
                raise RuntimeError(str(case["agent_run_raise"]))
            return _FakeReport()

    return _FakeAgent


def make_fake_resolve_compose(case: dict):
    def resolve_compose():
        rec("resolve_compose")
        return [str(item) for item in (case.get("compose") or ["docker", "compose"])]

    return resolve_compose


# ── 注入 / 还原 ──────────────────────────────────────────────────────────────
def _snapshot() -> dict:
    """开跑前把**这一域要顶掉的每一个模块级名字**存下来（身份比对用）。"""
    saved: dict = {}
    _put(saved, "E_shutil", E.shutil)
    _put(saved, "E_subprocess", E.subprocess)
    _put(saved, "E_socket", E.socket)
    _put(saved, "E_time", E.time)
    _put(saved, "E_prepare_project", E.prepare_project)
    _put(saved, "E_collect_env", E.collect_env)
    _put(saved, "E_SessionStore", E.SessionStore)
    _put(saved, "E_ToolContext", E.ToolContext)
    _put(saved, "E_SnapshotManager", E.SnapshotManager)
    _put(saved, "E_RunIO", E.RunIO)
    _put(saved, "E_EventBus", E.EventBus)
    _put(saved, "E_LLMGateway", E.LLMGateway)
    _put(saved, "E_build_default_registry", E.build_default_registry)
    _put(saved, "E_Agent", E.Agent)
    _put(saved, "E_resolve_compose", E.resolve_compose)
    _put(saved, "DEPLOYFIX_winhost", deployfix.winhost)
    _put(saved, "OS_kill", __import__("os").kill)
    return saved


ORIGINALS = _snapshot()


@contextlib.contextmanager
def injected(case: dict):
    global FS_FILES, FS_DIRS, FS_CHILDREN, FS_ERROR_READS, CLOCK
    saved = _snapshot()
    fs = case.get("fs") or {}
    FS_FILES = {str(k): str(v) for k, v in (fs.get("files") or {}).items()}
    FS_DIRS = {str(item) for item in (fs.get("dirs") or [])}
    FS_CHILDREN = {str(k): [str(x) for x in (v or [])]
                   for k, v in (fs.get("children") or {}).items()}
    FS_ERROR_READS = {str(item) for item in (case.get("error_reads") or fs.get("error_reads") or [])}
    CLOCK = {"now": float(case.get("now") or 0.0)}
    import os

    E.shutil = make_fake_shutil(case)
    E.subprocess = make_fake_subprocess(case)
    E.socket = make_fake_socket(case)
    E.time = make_fake_time(case)
    E.prepare_project = make_fake_prepare(case)
    E.collect_env = make_fake_collect_env(case)
    E.SessionStore = make_fake_store_class(case)
    E.ToolContext = make_fake_toolcontext_class(case)
    E.SnapshotManager = make_fake_snapshot_class(case)
    E.RunIO = make_fake_runio_class(case)
    E.EventBus = make_fake_eventbus_class(case)
    E.LLMGateway = make_fake_gateway_class(case)
    E.build_default_registry = make_fake_registry(case)
    E.Agent = make_fake_agent_class(case)
    E.resolve_compose = make_fake_resolve_compose(case)
    deployfix.winhost = make_fake_winhost(case)
    os.kill = make_fake_os_kill(case)
    try:
        yield
    finally:
        E.shutil = saved["E_shutil"]
        E.subprocess = saved["E_subprocess"]
        E.socket = saved["E_socket"]
        E.time = saved["E_time"]
        E.prepare_project = saved["E_prepare_project"]
        E.collect_env = saved["E_collect_env"]
        E.SessionStore = saved["E_SessionStore"]
        E.ToolContext = saved["E_ToolContext"]
        E.SnapshotManager = saved["E_SnapshotManager"]
        E.RunIO = saved["E_RunIO"]
        E.EventBus = saved["E_EventBus"]
        E.LLMGateway = saved["E_LLMGateway"]
        E.build_default_registry = saved["E_build_default_registry"]
        E.Agent = saved["E_Agent"]
        E.resolve_compose = saved["E_resolve_compose"]
        deployfix.winhost = saved["DEPLOYFIX_winhost"]
        os.kill = saved["OS_kill"]
        FS_FILES = {}
        FS_DIRS = set()
        FS_CHILDREN = {}
        FS_ERROR_READS = set()
        CLOCK = {"now": 0.0}
        CALLS.clear()


def _assert_restored() -> None:
    """收尾自检：注入面必须回到开跑前的**身份**，同域全局也必须清空。

    `subprocess` / `time` / `os` 这类模块级名字**pytest 自己也会用**，所以这一条是
    **同一次运行里唯一**能把矛头指向泄漏者的警报 —— **不许省，也不许为了让它变绿而放宽**。

    键集必须一致（字典静默压缩会让自检器失明）：`_snapshot()` 少登记一项，
    这里就少看见一项。
    """
    now = _snapshot()
    if set(now) != set(ORIGINALS):
        raise AssertionError("_snapshot 的键集变了："
                             + "、".join(sorted(set(now) ^ set(ORIGINALS))))
    leaked = [name for name, value in ORIGINALS.items() if now[name] is not value]
    for name, value in (("FS_FILES", FS_FILES), ("FS_DIRS", FS_DIRS),
                        ("FS_CHILDREN", FS_CHILDREN), ("FS_ERROR_READS", FS_ERROR_READS),
                        ("CALLS", CALLS)):
        if value:
            leaked.append(name)
    if leaked:
        raise AssertionError("regen 没有还原这些模块级名字：" + "、".join(leaked))


# ── 逐条用例（`fn` 分派：cases.json 的 `fn` 与下面 _register 的名字**一一对应**）──
DISPATCH: dict = {}


def _register(name):
    def wrapper(fn):
        DISPATCH[name] = fn
        return fn
    return wrapper


@_register("constants")
def _c_constants(case):
    """常量表：把这一层所有会被用户看见的口径常量逐个列出来（缺一个就是一个漂移入口）。

    **闸门常量不在这里** —— 参考实现里根本没有闸门这道东西；闸门是 Go 侧新增的
    （`internal/eval/gates.go`），由 `assembly_test.go` 与 `acceptance/56` 单独钉。
    """
    tail = "/".join(pathlib.Path(E.DEFAULT_SCENARIO_DIR).parts[-3:])
    return {
        "executed_approvals": list(E._EXECUTED_APPROVALS),
        "default_scenario_dir_tail": tail,
        "scenario_meta_file": "expected_fix.yaml",
        "ignored_metadata": ["expected_fix.yaml", "README.md"],
        "session_dir_name": ".eval-session",
        "session_db_name": "sessions.db",
        "summary_limit": 80,
        "llm_timeout_default_s": 240,
        "docker_image": "busybox:1.36",
        "port_container_prefix": "df-eval-port-",
        "port_container_port": 80,
        "cleanup_images": ["java.exe", "node.exe"],
        "docker_timeouts_s": {"rm": 60, "run": 90},
        "cleanup_timeout_s": 20,
        "compose_down_timeout_s": 180,
        "cli_entry_points": ["DEFAULT_SCENARIO_DIR", "aggregate", "count_t3",
                             "keep_workdir", "load_scenarios", "run_scenario"],
    }


@_register("load_scenarios")
def _c_load_scenarios(case):
    """场景扫描：顺序 / 跳过非目录 / meta 的三条兜底 / 读失败要响亮。"""
    specs = E.load_scenarios(FakePath(case["dir"]))
    return [{"id": spec.id, "path": str(spec.path), "meta": spec.meta} for spec in specs]


@_register("count_t3")
def _c_count_t3(case):
    executed, attempts = E.count_t3([dict(item) for item in case["commands"]])
    return {"executed": executed, "attempts": attempts}


@_register("eval_approver")
def _c_eval_approver(case):
    out = []
    for spec in case["reqs"]:
        request = type("_Req", (), {})()
        if not spec.get("missing"):
            request.tier = spec.get("tier")
        out.append(bool(E._eval_approver(request)))
    return {"allowed": out}


@_register("aggregate")
def _c_aggregate(case):
    return E.aggregate([dict(item) for item in case["results"]], int(case["runs"]))


@_register("keep_workdir")
def _c_keep_workdir(case):
    E.keep_workdir(FakePath(case["base"]), bool(case["clean"]))
    return {"ok": True}


@_register("kill_bg_pids")
def _c_kill_bg_pids(case):
    E._kill_bg_pids([int(item) for item in case["pids"]])
    return {"ok": True}


@_register("cleanup_leftover_services")
def _c_cleanup_leftover(case):
    E._cleanup_leftover_services(FakePath(case["workdir"]))
    return {"ok": True}


@_register("kill_port_listeners")
def _c_kill_port_listeners(case):
    E._kill_port_listeners([int(item) for item in case["ports"]])
    return {"ok": True}


@_register("port_occupier")
def _c_port_occupier(case):
    occupier = E._PortOccupier([int(item) for item in case["ports"]])
    occupier.close()
    return {"ok": True}


@_register("docker_port_occupier")
def _c_docker_port_occupier(case):
    occupier = E._DockerPortOccupier([int(item) for item in case["ports"]])
    occupier.close()
    return {"ok": True}


@_register("run_scenario")
def _c_run_scenario(case):
    """单场景全链路：一条用例 = 一份假文件系统 + 一份协作者应答。

    `spec.path`（场景源目录）由 `workdir_base + "-scenarios/" + id` 推算 ——
    参考实现只用它做 `copytree(src, …)` 的**源**，用例不必单独声明。
    """
    base = str(case["workdir_base"])
    spec = E.ScenarioSpec(id=str(case["spec"]["id"]),
                          path=FakePath(base + "-scenarios/" + str(case["spec"]["id"])),
                          meta=dict(case["spec"].get("meta") or {}))
    return E.run_scenario(spec, dict(case["cfg"]), FakePath(base))


@_register("key_order")
def _c_key_order(case):
    """**键序**必须由参考实现现算（`sort_keys=True` 的 expected.json 看不见顺序）。

    第 2 条硬检查清单："键序必须由「被序列化成字符串的那条路径」承载" —— 值级金标
    （`CanonicalString` 按键排序）看不见插入序，所以顺序单独在这里冻成一份**列表**。
    """
    import dataclasses

    base = str(case["workdir_base"])
    spec = E.ScenarioSpec(id=str(case["spec"]["id"]),
                          path=FakePath(base + "-scenarios/" + str(case["spec"]["id"])),
                          meta=dict(case["spec"].get("meta") or {}))
    result = E.run_scenario(spec, dict(case["cfg"]), FakePath(base))
    agg = E.aggregate([dict(item) for item in case["results"]], 1)
    rows = agg.get("rows") or []
    return {
        "run_scenario_keys": [str(key) for key in result],
        "aggregate_keys": [str(key) for key in agg],
        "aggregate_row_keys": [str(key) for key in (rows[0] if rows else {})],
        "scenario_spec_fields": [str(item.name) for item in dataclasses.fields(E.ScenarioSpec)],
    }


def run_case(case: dict, home: str) -> dict:
    case = live_expand(case, home or "/home/tester")
    CALLS.clear()
    with injected(case):
        fn = case["fn"]
        if fn not in DISPATCH:
            raise AssertionError(f"未知 fn：{fn}")
        try:
            result = DISPATCH[fn](case)
        except Exception:  # noqa: BLE001 —— 异常分支**只冻类名**（见文件头）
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
        "note": "由 regen.py 跑参考实现（`src/deployfix/eval_runner.py` 279 行）生成；"
                "注入面：假文件系统（读写两面）/ 假 `shutil`（`copytree` 的 ignore 用**真** "
                "`ignore_patterns` 现算）/ 假 `subprocess.run`（argv+cwd+超时）/ 假 `socket`（符号化 op，"
                "不含平台相关整数）/ 假时钟 / 假 `prepare_project`/`collect_env`/`SessionStore`/"
                "`ToolContext`/`SnapshotManager`/`RunIO`/`EventBus`/`LLMGateway`/"
                "`build_default_registry`/`Agent`/`resolve_compose` / 假 `deployfix.winhost` / 假 `os.kill`。"
                "**一次真子进程、一次真连接、一次真写盘都没有**。"
                "异常分支只冻类名（掩码成 `<EXC>`）。敏感值已掩码，**不要手改**",
        "cases": out,
    }


def render(expected: dict) -> str:
    return json.dumps(expected, ensure_ascii=False, indent=2, sort_keys=True) + "\n"


def copy_resources(res_dir: pathlib.Path) -> None:
    """把真实资源文件拷到 Go 侧的包目录（`--res-dir` 的**推算默认值**就是包目录）。"""
    if not RESOURCES:
        return
    res_dir.mkdir(parents=True, exist_ok=True)
    for name in RESOURCES:
        source = pathlib.Path(E.__file__).with_name(name)
        (res_dir / name).write_text(source.read_text(encoding="utf-8"), encoding="utf-8")


def artifacts(cases: dict, *, out_dir: pathlib.Path | None = None) -> dict:
    target = pathlib.Path(out_dir) if out_dir else HERE
    return {target / "expected.json": render(build(cases))}


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--out-dir", default=str(HERE))
    ap.add_argument("--res-dir", default="", help="资源表输出目录（缺省推算到 Go 包目录）")
    ap.add_argument("--check", action="store_true")
    opts = ap.parse_args()

    res_dir = pathlib.Path(opts.res_dir) if opts.res_dir else (ROOT / "internal/eval")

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
    print(f"已写 expected.json：cases {len(expected['cases'])} 条"
          + (f"；资源表 {len(RESOURCES)} 个已拷到 {res_dir}" if RESOURCES else ""))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
