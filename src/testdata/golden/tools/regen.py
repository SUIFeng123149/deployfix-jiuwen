r"""`tools/{ctx,registry,builtin}.py`（1,273 行）金标的参考侧生成器。

用法（ext4 沙盒里跑，输出写回 D:）：

    python3 testdata/golden/tools/regen.py --out-dir /mnt/d/.new_project/deployfix/testdata/golden/tools

Go 侧对位的包是 `internal/tools`（`ctx.go` / `registry.go` / `builtin.go` / `exec.go` /
`registry_default.go` / `system.go`）。

**这一层是"Agent 真正干活的地方"**，它冻的是四类判据：

1. **给 LLM 的契约**：13 个内置工具的名字、描述、参数 JSON Schema、注册顺序
   （`prompt.md` §3.5 —— **工具名逐字不许改**）；注册表的未知工具回执、异常折成
   `ok=false`（不打断循环）、工具名正则。
2. **输出证据优先截断**（`_tail` / `_cap` / `MAX_OUTPUT` / `MAX_TOOL_OUTPUT` /
   `_EVIDENCE_RE`）：命中报错标记时保留"标记处上下文 + 末尾"并**显式标注省略字符数**；
   未命中时首 25% + 末 75%。
3. **`log_index` 同源编号**（`RunIO.write` / `RunIO.index_of`，v0.56.48 用户报的
   「很多工具点详情显示无输出」）：编号取**工具调用序号**（`tool_index`），
   `_counter` 只作兜底 —— 两个号对不上就是"点开看到别人的输出 / 404"。
4. **执行类工具的**全部前置判定：命令形态归一化、shell 操作符拒绝、畸形路径拒绝、
   `cwd` 严格限定项目根内（**在审批之前**校验）、T0–T3 分级与审批、`sudo` 直接拒、
   超时钳位、注入的环境、后台启动、审计落库、`suspect_success`（退出码 0 但输出像
   PowerShell 报错）。**分级与审批走的是已迁的 `sandbox.analyzer` / `sandbox.policy`
   真实现**（参考实现怎么串就怎么串，一个 T 级都没放宽）。

**注入面**（每一条都是"读机器 / 写机器 / 起子进程 / 出网"）：

| 参考实现里的名字 | 换成 |
|---|---|
| `pathlib.Path.{expanduser,resolve,exists,is_file,is_dir,read_bytes,read_text,write_text,mkdir,unlink,rename,rglob}` | 假文件树（读**写**两面；枚举顺序 = 声明序，**不是契约**） |
| `builtin.subprocess.Popen`（+ `PIPE`/`STDOUT`/`DEVNULL`） | 假 Popen（argv / cwd / env / timeout **逐字进 `calls`**） |
| `builtin.run_text`（`logs_fetch`） | 假 run_text（argv + cwd + 秒超时逐字进 `calls`） |
| `builtin.os`（`os.environ`） | 假 environ |
| `builtin.resolve_compose` | 假 compose 命令 |
| `builtin.toolchain_env` | 假工具链 PATH 注入 |
| `builtin.hidden_kwargs` | 空字典（平台无关） |
| `builtin.time` / `uuid.uuid4` | 假时钟 / 假 uuid（后台日志名是契约） |
| `deployfix.procs.record` | 假登记（**绝不写 `~/.deployfix/procs.json`**） |
| `urllib.request.build_opener` / `.Request` | 假 opener / 假 Request —— **一次真连接都不发** |
| `shellenv.sys.platform` | 用例声明的平台（只影响切词） |
| `deployfix.Ok`… `known_issues` | **真实现**（纯函数：本地正则库，无网络无 LLM） |
| `sandbox.analyzer` / `sandbox.policy` | **真实现**（纯函数：分级与审批真值表） |

**一次真子进程、一次真连接、一次真写盘、一次真读这台机器的盘都没有。**

**生产闸门不进本域契约**：Go 侧生产原语（子进程 / 出网）各自挂闸门（默认关着），
金标重放走的永远是**注入的假件**（= "闸门开着时走真原语（假件）"那一档）；
"闸门关着时一个进程都不起 / 一个字节都不出网"由 `internal/tools` 的哨兵单测与真机验收
单独钉（`ExternalCalls()==0` / `NetworkCalls()==0`）。

**四条纪律**（与既有域一致）：① 成对 `finally` 还原 + `_assert_restored()` 自检；
② 异常**类名**掩码成 `<EXC>`、正文逐字（§10.2）；③ 敏感值（home / 用户名 / 主机名 /
临时目录）掩码成 `<HOME>` / `<USER>` / `<HOST>` / `<TMP>`，并**有一条用例真的把
`<LIVE_HOME>` 喂进去**（否则"有掩码代码"等于"没测过"，§10.4 第 124 条）；
④ 常量表（`MAX_OUTPUT` / 证据正则 / 工具名正则 / 工具链清单）也是契约。
"""
from __future__ import annotations

import argparse
import contextlib
import io
import json
import pathlib
import posixpath
import subprocess
import sys
import types
import urllib.error
import urllib.request
import uuid as _uuid_mod

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]
sys.path.insert(0, str(ROOT.parent / "python-reference"))   # `_ref`（参考实现已归档）
from _ref import ensure_on_path  # noqa: E402  （找不到会响亮回错，绝不静默）

ensure_on_path()

from deployfix import k8s_env as KE  # noqa: E402
from deployfix import procs as PR  # noqa: E402
from deployfix import shellenv as SH  # noqa: E402
from deployfix.kb import models as KM  # noqa: E402
from deployfix.kb import search as KS  # noqa: E402
from deployfix.models import EnvFingerprint, HealthTarget, ProjectProfile  # noqa: E402
from deployfix.tools import builtin as BT  # noqa: E402
from deployfix.tools import ctx as CX  # noqa: E402
from deployfix.tools import registry as RG  # noqa: E402
from deployfix.verify import engine as VE  # noqa: E402

CALLS: list = []
TREE = None
TEXT: dict = {}
RUNS: dict = {}
RUN_RAISE: dict = {}
POPEN_SPEC: dict = {}
POPEN_RAISE: dict = {}
ENVIRON: dict = {}
TOOLCHAIN: dict = {}
COMPOSE_BASE: list = []
APPROVAL_ANSWER = True
NOW = 1700000000.0
UUID_HEX = "abcdef123456"
FIXED_HOME = "/home/tester"
BYTES_RAISE: dict = {}
HTTP_SPEC: dict = {}
HTTP_RAISE: dict = {}
VERIFY_RESULTS: dict = {}
VERIFY_RAISE: dict = {}
CLUSTER_PLAN: dict = {}
CLUSTER_RAISE: str = ""
TOOL_PLANS: dict = {}
RESOLVE_RAISE: str = ""
# P2 第二十四块：`kb_search` 接上真实现之后的注入面（知识库入口 + 项目自身 Issue 检索）。
KB_SPEC: dict = {}
KB_RAISE: str = ""
KB_ISSUES: list = []
KB_ISSUES_RAISE: str = ""


def _py_exc(name: str, message: str = "") -> Exception:
    """造一个**类名可控**的异常（`type(exc).__name__` 会进用户可见文本）。"""
    return type(str(name), (Exception,), {})(message)


class _FakeKB:
    """假知识库入口（`get_kb(config)` 的返回物）。

    只实现 `_kb_search` 用到的 `search(query, top_k=5)`；返回体与
    `KnowledgeBase.search` 同形（`signature` / `case` / `hits` / `mode`），
    其中 `case` 用**真的** `FixCase`（pydantic）——`_kb_search` 读它的
    `root_cause` / `steps` / `status` / `session_id` 字段，形状必须是真的。
    """

    def __init__(self, spec: dict) -> None:
        self.spec = dict(spec or {})

    def search(self, raw_error, top_k=5):
        CALLS.append({"kb_search": [str(raw_error), int(top_k)]})
        raise_spec = self.spec.get("raise") or {}
        if raise_spec.get("search"):
            raise _py_exc(str(raise_spec["search"]), str(raise_spec.get("message") or "boom"))
        row = self.spec.get("case")
        return {
            "signature": dict(self.spec.get("signature") or {}),
            "case": KM.FixCase(**row) if row else None,
            "hits": [dict(item) for item in (self.spec.get("hits") or [])],
            "mode": str(self.spec.get("mode") or "bm25"),
        }


def fake_get_kb(config=None):
    CALLS.append({"get_kb": True})
    if KB_RAISE:
        raise _py_exc(KB_RAISE, "no such table: kb_fts")
    return _FakeKB(KB_SPEC)


def fake_search_project_issues(repo, raw_error, top_k=3, token=None):
    CALLS.append({"search_project_issues": [str(repo), str(raw_error), int(top_k)]})
    if KB_ISSUES_RAISE:
        raise _py_exc(KB_ISSUES_RAISE, "rate limited")
    return [dict(item) for item in KB_ISSUES]


# ── 小工具 ──────────────────────────────────────────────────────────────────
def norm(value) -> str:
    return posixpath.normpath(str(value))


def parts(value) -> str:
    """用例里的长文本用 `[[字符, 次数], ...]` 表达（省得手写几百个字符还写错一个）。"""
    if isinstance(value, list):
        return "".join(str(item[0]) * int(item[1]) for item in value)
    return str(value)


def jsonable(value):
    if isinstance(value, pathlib.PurePath):
        return str(value)
    if isinstance(value, tuple):
        return [jsonable(item) for item in value]
    if isinstance(value, bytes):
        return value.decode("utf-8", "replace")
    if isinstance(value, dict):
        return {str(key): jsonable(item) for key, item in value.items()}
    if isinstance(value, (list, set)):
        return [jsonable(item) for item in value]
    return value


def _mask(text: str, home: str) -> str:
    out = str(text)
    pairs = [(home, "<HOME>"), (str(pathlib.Path.home()), "<HOME>")]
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

        pairs.append((str(tempfile.gettempdir()), "<TMP>"))
    pairs += [("/tmp", "<TMP>"), ("/var/tmp", "<TMP>")]
    pairs.sort(key=lambda item: -len(item[0]))
    for needle, replacement in pairs:
        if needle:
            out = out.replace(needle, replacement)
    return out


def _mask_obj(value, home: str):
    if isinstance(value, dict):
        return {str(_mask(k, home)): _mask_obj(v, home) for k, v in value.items()}
    if isinstance(value, list):
        return [_mask_obj(item, home) for item in value]
    if isinstance(value, str):
        return _mask(value, home)
    return value


def live_expand(value, home: str):
    if isinstance(value, str):
        return value.replace("<LIVE_HOME>", home)
    if isinstance(value, dict):
        return {live_expand(k, home): live_expand(v, home) for k, v in value.items()}
    if isinstance(value, list):
        return [live_expand(item, home) for item in value]
    return value


def _live_sensitive() -> list:
    out = [str(pathlib.Path.home()), "/tmp", "/var/tmp"]
    with contextlib.suppress(Exception):
        import tempfile

        out.append(str(tempfile.gettempdir()))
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


# ── 假文件树 ────────────────────────────────────────────────────────────────
class Tree:
    def __init__(self, case: dict) -> None:
        self.files: dict = {}
        self.binary: dict = {}
        self.dirs: set = set()
        for path, text in (case.get("fs") or {}).items():
            self.files[norm(path)] = parts(text)
            self.add_dir(posixpath.dirname(norm(path)))
        for path, text in (case.get("fs_parts") or {}).items():
            self.files[norm(path)] = parts(text)
            self.add_dir(posixpath.dirname(norm(path)))
        for path, hexed in (case.get("bins") or {}).items():
            self.binary[norm(path)] = bytes.fromhex(str(hexed))
            self.add_dir(posixpath.dirname(norm(path)))
        for path in case.get("dirs") or []:
            self.add_dir(norm(path))

    def add_dir(self, path: str) -> None:
        current = norm(path)
        while current and current not in self.dirs:
            self.dirs.add(current)
            parent = posixpath.dirname(current)
            if parent == current:
                break
            current = parent

    def files_under(self, root: str, pattern: str) -> list:
        import fnmatch

        prefix = norm(root).rstrip("/") + "/"
        out = []
        for path in list(self.files) + list(self.binary):
            if not path.startswith(prefix):
                continue
            if fnmatch.fnmatch(posixpath.basename(path), pattern):
                out.append(path)
        return out


def fake_expanduser(self):
    text = str(self)
    if text == "~":
        return pathlib.Path(FIXED_HOME)
    if text.startswith("~/"):
        return pathlib.Path(FIXED_HOME + text[1:])
    return pathlib.Path(text)


def fake_resolve(self, strict=False):
    return pathlib.Path(norm(self))


def fake_exists(self):
    CALLS.append({"exists": str(self)})
    key = norm(self)
    return key in TREE.files or key in TREE.binary or key in TREE.dirs


def fake_is_file(self):
    CALLS.append({"is_file": str(self)})
    key = norm(self)
    return key in TREE.files or key in TREE.binary


def fake_is_dir(self):
    CALLS.append({"is_dir": str(self)})
    return norm(self) in TREE.dirs


def fake_read_bytes(self):
    CALLS.append({"read_bytes": str(self)})
    key = norm(self)
    if key in BYTES_RAISE:
        raise OSError(5, "Input/output error", str(self))
    if key in TREE.binary:
        return TREE.binary[key]
    if key in TREE.files:
        return TREE.files[key].encode("utf-8")
    raise FileNotFoundError(2, "No such file or directory", str(self))


def fake_read_text(self, encoding=None, errors=None, **kwargs):
    CALLS.append({"read_text": str(self)})
    key = norm(self)
    if key in TREE.files:
        return TREE.files[key]
    if key in TREE.binary:
        return TREE.binary[key].decode("utf-8", "replace")
    raise FileNotFoundError(2, "No such file or directory", str(self))


def fake_write_text(self, text, encoding=None, errors=None, **kwargs):
    CALLS.append({"write_text": str(self), "text": str(text)})
    TREE.files[norm(self)] = str(text)
    TREE.add_dir(posixpath.dirname(norm(self)))
    return len(str(text))


def fake_mkdir(self, mode=0o777, parents=False, exist_ok=False):
    CALLS.append({"mkdir": str(self), "parents": bool(parents), "exist_ok": bool(exist_ok)})
    TREE.add_dir(norm(self))


def fake_unlink(self, missing_ok=False):
    CALLS.append({"unlink": str(self)})
    key = norm(self)
    if key not in TREE.files and key not in TREE.binary and not missing_ok:
        raise FileNotFoundError(2, "No such file or directory", str(self))
    TREE.files.pop(key, None)
    TREE.binary.pop(key, None)


def fake_rename(self, target):
    CALLS.append({"rename": [str(self), str(target)]})
    key, into = norm(self), norm(target)
    if key in TREE.files:
        TREE.files[into] = TREE.files.pop(key)
    elif key in TREE.binary:
        TREE.binary[into] = TREE.binary.pop(key)
    else:
        raise FileNotFoundError(2, "No such file or directory", str(self))
    return pathlib.Path(target)


def fake_rglob(self, pattern):
    CALLS.append({"rglob": str(pattern), "root": str(self)})
    return iter([pathlib.Path(path) for path in TREE.files_under(str(self), str(pattern))])


# ── 假子进程 ────────────────────────────────────────────────────────────────
class _Completed:
    def __init__(self, rc, out, err):
        self.returncode = rc
        self.stdout = out
        self.stderr = err


def _run_key(argv) -> str:
    return " ".join(str(item) for item in argv)


def _io_marker(value):
    """把 `Popen` 的 stdio 参数折成可序列化的小标记（`-1/-2/-3` 是 PIPE/STDOUT/DEVNULL）。"""
    if value is None or isinstance(value, int):
        return value
    return "<fh>"


def fake_run_text(argv, *, timeout=None, cwd=None, env=None, check=False,
                  input_text=None, hide_window=True):
    CALLS.append({"run_text": [str(item) for item in argv], "cwd": None if cwd is None else str(cwd),
                  "timeout": timeout})
    key = _run_key(argv)
    kind = RUN_RAISE.get(key)
    if kind == "timeout":
        raise subprocess.TimeoutExpired(cmd=list(argv), timeout=timeout)
    if kind == "filenotfound":
        raise FileNotFoundError(2, "No such file or directory", str(argv[0]))
    if kind == "oserror":
        raise OSError("runner 起不来（金标里冻结的异常分支）")
    spec = RUNS.get(key) or {"rc": 0, "stdout": "", "stderr": ""}
    return _Completed(int(spec.get("rc") or 0), str(spec.get("stdout") or ""),
                      str(spec.get("stderr") or ""))


def fake_open(path, mode="r", *args, **kwargs):
    CALLS.append({"open": str(path), "mode": str(mode)})
    if "w" in str(mode) or "a" in str(mode):
        TREE.files[norm(path)] = ""
        TREE.add_dir(posixpath.dirname(norm(path)))
    return FakeHandle(str(path))


class FakeStream:
    """假管道：可迭代（逐行 bytes）且带 `close()`（`_run_streaming` 收尾会 close）。"""

    def __init__(self, lines) -> None:
        self._lines = list(lines)

    def __iter__(self):
        return iter(self._lines)

    def close(self):
        return None


class FakeHandle:
    """`open(tmp_log, "w", ...)` 的最小上下文管理器（只记写入，绝不落盘）。"""
    def __init__(self, path: str) -> None:
        self.path = path

    def __enter__(self):
        return self

    def __exit__(self, *exc):
        return False

    def write(self, text):
        CALLS.append({"fh_write": [self.path, str(text)]})
        return len(str(text))

    def flush(self):
        return None

    def close(self):
        return None


class FakePopen:
    def __init__(self, argv, **kwargs) -> None:
        self.argv = [str(item) for item in argv]
        key = _run_key(argv)
        base = dict(ENVIRON)
        base.update(TOOLCHAIN)
        env = kwargs.get("env") or {}
        added = {str(k): str(v) for k, v in env.items() if base.get(str(k)) != str(v)}
        CALLS.append({"popen": self.argv, "cwd": None if kwargs.get("cwd") is None
                      else str(kwargs.get("cwd")), "env_added": added,
                      "stdin": _io_marker(kwargs.get("stdin")),
                      "stdout": _io_marker(kwargs.get("stdout")),
                      "stderr": _io_marker(kwargs.get("stderr")),
                      "bufsize": kwargs.get("bufsize")})
        kind = POPEN_RAISE.get(key)
        if kind == "filenotfound":
            raise FileNotFoundError(2, "No such file or directory", self.argv[0])
        if kind == "oserror":
            raise OSError("[WinError 2] 系统找不到指定的文件。")
        spec = POPEN_SPEC.get(key) or {"rc": 0, "lines": []}
        self._spec = spec
        self._waits = 0
        self.pid = int(spec.get("pid") or 4242)
        self.killed = False
        self.returncode = None
        self.stdout = FakeStream([str(line).encode("utf-8") for line in (spec.get("lines") or [])])

    def wait(self, timeout=None):
        self._waits += 1
        if self._spec.get("timeout") and self._waits == 1:
            CALLS.append({"popen_timeout": timeout})
            raise subprocess.TimeoutExpired(cmd=self.argv, timeout=timeout)
        self.returncode = int(self._spec.get("rc") or 0)
        return self.returncode

    def kill(self):
        CALLS.append({"kill": self.argv[0]})
        self.killed = True


def fake_popen(argv, **kwargs):
    return FakePopen(argv, **kwargs)


def fake_hidden_kwargs():
    return {}


def fake_time():
    CALLS.append({"time": NOW})
    return NOW


def fake_uuid4():
    return types.SimpleNamespace(hex=UUID_HEX)


def fake_toolchain_env(config=None, *, platform_name=""):
    CALLS.append({"toolchain_env": bool(config is not None)})
    return dict(TOOLCHAIN)


def fake_resolve_compose(**kwargs):
    CALLS.append({"resolve_compose": True})
    return list(COMPOSE_BASE)


def fake_procs_record(**kwargs):
    CALLS.append({"procs_record": {str(k): jsonable(v) for k, v in kwargs.items()}})
    return True


# ── 假 verify 引擎 / 假 k8s_env / 假 toolchain.resolve（P2 第二十一块）────────
# `verify_probe` / `wait_service_ready` / `service_events` / `env_plan` 四个工具这一轮
# 从"响亮登记"换成真实现 —— 它们的**策略分派**（用哪条策略、参数是什么）是这一域新冻的契约：
# "用错策略"在真机上表现为"验证通过了但什么都没查"（假绿）。

def _health_target_dict(target) -> dict:
    return {
        "compose_service": target.compose_service,
        "port": target.port,
        "http_path": target.http_path,
        "use_healthcheck": bool(target.use_healthcheck),
        "service_unit": target.service_unit,
        "k8s_app": target.k8s_app,
        "k8s_namespace": target.k8s_namespace,
        "origin": target.origin,
    }


def _arg_repr(value):
    if isinstance(value, HealthTarget):
        return _health_target_dict(value)
    if isinstance(value, (list, tuple)):
        return [_arg_repr(item) for item in value]
    return jsonable(value)


def _verify_recorder(name: str):
    def fn(*args, **kwargs):
        CALLS.append({"verify": {"fn": name, "args": [_arg_repr(item) for item in args],
                                 "kwargs": {str(k): _arg_repr(v) for k, v in kwargs.items()}}})
        kind = VERIFY_RAISE.get(name)
        if kind:
            raise RuntimeError("verify 策略失败（金标里冻结的异常分支）")
        spec = VERIFY_RESULTS.get(name) or {"ok": True, "lines": ["验证通过（假件）"]}
        return bool(spec.get("ok")), [str(item) for item in (spec.get("lines") or [])]
    return fn


def fake_cluster_plan(config=None):
    CALLS.append({"cluster_plan": bool(config is not None)})
    if CLUSTER_RAISE:
        raise RuntimeError("闸门关着（金标里冻结的异常分支）")
    return dict(CLUSTER_PLAN)


class FakePlan:
    """`toolchain.Plan` 的替身（只带 `_env_plan` 读的那几个字段）。"""

    def __init__(self, key, title, kind, detail, notes=None) -> None:
        self.key = key
        self.title = title
        self.kind = kind
        self.detail = detail
        self.notes = list(notes or [])
        self.label = {"wrapper": "项目自带 wrapper", "host": "本机", "user": "用户级安装",
                      "install": "待自动安装", "container": "容器兜底",
                      "none": "不可用"}.get(kind, kind)


def fake_resolve_tool(key, root=None, config=None):
    """`toolchain.resolve` 的替身（**名字不能叫 `fake_resolve`** —— 那是
    `pathlib.Path.resolve` 的假件，同名会把它覆盖掉）。"""
    CALLS.append({"resolve": {"key": str(key),
                              "root": None if root is None else str(root)}})
    if RESOLVE_RAISE:
        raise RuntimeError("工具链表读不出来（金标里冻结的异常分支）")
    spec = TOOL_PLANS.get(str(key))
    if not spec:
        return None
    return FakePlan(str(key), str(spec.get("title") or key), str(spec.get("kind") or "none"),
                    str(spec.get("detail") or ""), [str(n) for n in (spec.get("notes") or [])])


# ── 假 HTTP ─────────────────────────────────────────────────────────────────
class FakeHeaders:
    def __init__(self, items) -> None:
        self._items = [(str(k), str(v)) for k, v in items]

    def items(self):
        return list(self._items)


class FakeResponse:
    def __init__(self, status, headers, body: bytes) -> None:
        self.status = status
        self.headers = FakeHeaders(headers)
        self._body = body

    def read(self, amount=None):
        CALLS.append({"http_read": amount})
        if amount is None or amount < 0:
            return self._body
        return self._body[:amount]

    def __enter__(self):
        return self

    def __exit__(self, *exc):
        return False


class FakeOpener:
    def __init__(self, url) -> None:
        self._url = url

    def open(self, request, timeout=None):
        CALLS.append({"http_open": [str(request.full_url), dict(request.headers),
                                    float(timeout) if timeout is not None else None]})
        key = str(self._url)
        kind = HTTP_RAISE.get(key)
        if kind == "connrefused":
            raise ConnectionRefusedError(111, "Connection refused")
        spec = HTTP_SPEC.get(key) or {"status": 200, "headers": [], "body": ""}
        headers = [(str(k), str(v)) for k, v in (spec.get("headers") or [])]
        body = bytes.fromhex(str(spec["body_hex"])) if spec.get("body_hex") is not None \
            else parts(spec.get("body")).encode("utf-8")
        if spec.get("error_status"):
            raise urllib.error.HTTPError(key, int(spec["error_status"]), "error",
                                         FakeHeaders(headers), io.BytesIO(body))
        return FakeResponse(int(spec.get("status") or 200), headers, body)


class FakeRequest:
    def __init__(self, url, headers=None, **kwargs) -> None:
        self.full_url = str(url)
        self.headers = {str(k): str(v) for k, v in (headers or {}).items()}


def fake_build_opener(*handlers):
    names = [type(item).__name__ for item in handlers]
    # 只记**语义**（忽略代理 / 不跟随重定向）—— Python 的类名不是契约。
    CALLS.append({"http_opener": {"ignore_proxy": "ProxyHandler" in names,
                                  "no_redirect": "_NoRedirect" in names}})
    return FakeOpener(HTTP_CURRENT["url"])


HTTP_CURRENT = {"url": ""}


# ── 假上下文件 ───────────────────────────────────────────────────────────────
class FakeBus:
    def emit(self, event) -> None:
        payload = getattr(event, "payload", None) or {}
        CALLS.append({"emit": [str(getattr(event, "type", "")), jsonable(payload.get("line"))]})


class FakeStore:
    def add_command(self, session_id, argv, tier, approval, exit_code) -> None:
        CALLS.append({"audit_command": [str(session_id), [str(a) for a in argv], int(tier),
                                        str(approval), exit_code]})

    def add_patch(self, session_id, path, approved=True, diff="") -> None:
        CALLS.append({"audit_patch": [str(session_id), str(path), bool(approved)]})


class FakeSnapshot:
    def __init__(self, entries=None) -> None:
        self._entries = list(entries or [])

    def entries(self):
        CALLS.append({"snapshot_entries": True})
        return list(self._entries)

    def record_exec_pre(self, argv):
        CALLS.append({"record_exec_pre": [str(a) for a in argv]})
        entry = {"argv": [str(a) for a in argv]}
        self._entries.append(entry)
        return entry

    def backup_file(self, path):
        CALLS.append({"backup_file": str(path)})
        return {"path": str(path)}


def _project(case: dict) -> ProjectProfile:
    spec = dict(case.get("project") or {})
    spec.setdefault("root", "/proj")
    rows = spec.pop("health_targets", None)
    profile = ProjectProfile(**spec)
    if rows:
        profile.health_targets = [HealthTarget(**row) for row in rows]
    return profile


def _envfp(case: dict) -> EnvFingerprint:
    return EnvFingerprint(**(case.get("envfp") or {}))


class FakeCancel:
    def is_set(self):
        return True


def _ctx(case: dict) -> CX.ToolContext:
    snapshot = None
    if case.get("snapshot"):
        snapshot = FakeSnapshot(case.get("entries"))
    io_obj = None
    if case.get("io"):
        io_obj = CX.RunIO(session_dir=pathlib.Path(case.get("session_dir") or "/sess/s1"),
                          tool_index=int(case.get("index") or 0))
    ctx = CX.ToolContext(
        project=_project(case),
        env=_envfp(case),
        session_dir=pathlib.Path(case.get("session_dir") or "/sess/s1"),
        config=dict(case.get("config") or {}),
        events=FakeBus(),
        snapshot=snapshot,
        io=io_obj,
        request_approval=_request_approval,
        store=FakeStore(),
        session_id=str(case.get("session") or "s-test"),
        approval_timeout_s=float(case.get("approval_timeout") or 300.0),
        tool_output_chars=int(case.get("tool_output_chars") or CX.ToolContext.__dataclass_fields__[
            "tool_output_chars"].default),
        log_tail_lines=int(case.get("log_tail_lines") or 30),
        deploy_options=dict(case.get("deploy_options") or {}),
        deploy_mode=str(case.get("deploy_mode") or "auto"),
        mission=str(case.get("mission") or ""),
        bg_pids=[int(item) for item in (case.get("bg_pids") or [])],
    )
    if case.get("cancel"):
        ctx.cancel_event = FakeCancel()
    return ctx


def _request_approval(request):
    CALLS.append({"approval": {"kind": request.kind, "tier": request.tier,
                               "danger": request.danger, "description": request.description,
                               "command": request.command, "diff": request.diff}})
    return APPROVAL_ANSWER


def _result(result) -> dict:
    return {"ok": bool(result.ok), "output": result.output, "data": jsonable(result.data),
            "approval_used": bool(result.approval_used)}


# ── 注入 / 还原 ──────────────────────────────────────────────────────────────
def _snapshot() -> dict:
    """记下全部模块级名字的**原始身份**（还原与自检都以它为准）。

    **键名必须唯一**：`pathlib.Path.resolve` 与 `BT.resolve` 是两个不同的模块级名字，
    用同一个键名会被字典**静默去重**（只剩后一个）→ 还原时把假件装到另一个位置上，
    而自检器比的是**同一张表**，所以它**看不见**（P2 第二十一块实测踩到，见 §10.4）。
    这里用 `put()` 显式拒绝撞车。
    """
    out: dict = {}

    def put(key: str, value) -> None:
        if key in out:
            raise AssertionError("_snapshot 键名撞车（会静默覆盖，自检器也看不见）：" + key)
        out[key] = value

    put("expanduser", pathlib.Path.expanduser)
    put("path_resolve", pathlib.Path.resolve)
    put("exists", pathlib.Path.exists)
    put("is_file", pathlib.Path.is_file)
    put("is_dir", pathlib.Path.is_dir)
    put("read_bytes", pathlib.Path.read_bytes)
    put("read_text", pathlib.Path.read_text)
    put("write_text", pathlib.Path.write_text)
    put("mkdir", pathlib.Path.mkdir)
    put("unlink", pathlib.Path.unlink)
    put("rename", pathlib.Path.rename)
    put("rglob", pathlib.Path.rglob)
    put("run_text", BT.run_text)
    put("subprocess", BT.subprocess)
    put("os", BT.os)
    put("resolve_compose", BT.resolve_compose)
    put("toolchain_env", BT.toolchain_env)
    put("hidden_kwargs", BT.hidden_kwargs)
    put("time", BT.time)
    put("open", getattr(BT, "open", None))
    put("uuid4", _uuid_mod.uuid4)
    put("procs_record", PR.record)
    put("shellenv_sys", SH.sys)
    put("build_opener", urllib.request.build_opener)
    put("request", urllib.request.Request)
    # P2 第二十一块新增：verify 引擎的 8 条策略 + 两个等待 + 事件语义化；
    # `k8s_env.cluster_plan`；`toolchain.resolve`。
    put("verify_compose", VE.verify_compose)
    put("verify_dockerfile", VE.verify_dockerfile)
    put("verify_script", VE.verify_script)
    put("verify_local", VE.verify_local)
    put("verify_services", VE.verify_services)
    put("verify_k8s", VE.verify_k8s)
    put("verify_helm", VE.verify_helm)
    put("wait_k8s_pods", VE.wait_k8s_pods)
    put("wait_port_ready", VE.wait_port_ready)
    put("k8s_events", VE.k8s_events)
    put("cluster_plan", KE.cluster_plan)
    put("tool_resolve", BT.resolve)
    # P2 第二十四块：`kb_search` 的知识库入口与项目自身 Issue 检索（**真出网**那一半）。
    put("kb_get_kb", KS.get_kb)
    put("kb_search_project_issues", KS.search_project_issues)
    return out


ORIGINALS = _snapshot()

FAKE_OS = types.SimpleNamespace(environ={})


@contextlib.contextmanager
def injected(case: dict):
    global TREE, TEXT, RUNS, RUN_RAISE, POPEN_SPEC, POPEN_RAISE, ENVIRON, TOOLCHAIN
    global COMPOSE_BASE, APPROVAL_ANSWER, NOW, UUID_HEX, FIXED_HOME, HTTP_SPEC, HTTP_RAISE
    global BYTES_RAISE
    global VERIFY_RESULTS, VERIFY_RAISE, CLUSTER_PLAN, CLUSTER_RAISE, TOOL_PLANS, RESOLVE_RAISE
    global KB_SPEC, KB_RAISE, KB_ISSUES, KB_ISSUES_RAISE
    saved = _snapshot()
    TREE = Tree(case)
    TREE.add_dir(norm((case.get("project") or {}).get("root") or "/proj"))
    TEXT = {}
    RUNS = {str(k): dict(v) for k, v in (case.get("run") or {}).items()}
    RUN_RAISE = {str(k): str(v) for k, v in (case.get("run_raise") or {}).items()}
    POPEN_SPEC = {str(k): dict(v) for k, v in (case.get("popen") or {}).items()}
    POPEN_RAISE = {str(k): str(v) for k, v in (case.get("popen_raise") or {}).items()}
    ENVIRON = {str(k): str(v) for k, v in (case.get("environ") or {}).items()}
    TOOLCHAIN = {str(k): str(v) for k, v in (case.get("toolchain") or {}).items()}
    COMPOSE_BASE = [str(item) for item in (case.get("compose_base") or ["docker", "compose"])]
    APPROVAL_ANSWER = bool(case.get("approval", True))
    NOW = float(case.get("now") or 1700000000.0)
    UUID_HEX = str(case.get("uuid") or "abcdef123456")
    FIXED_HOME = str(case.get("home") or "/home/tester")
    HTTP_SPEC = {str(k): dict(v) for k, v in (case.get("http") or {}).items()}
    HTTP_RAISE = {str(k): str(v) for k, v in (case.get("http_raise") or {}).items()}
    BYTES_RAISE = {norm(k): str(v) for k, v in (case.get("bytes_raise") or {}).items()}
    VERIFY_RESULTS = {str(k): dict(v) for k, v in (case.get("verify_results") or {}).items()}
    VERIFY_RAISE = {str(k): str(v) for k, v in (case.get("verify_raise") or {}).items()}
    CLUSTER_PLAN = dict(case.get("cluster_plan") or {})
    CLUSTER_RAISE = str(case.get("cluster_raise") or "")
    TOOL_PLANS = {str(k): dict(v) for k, v in (case.get("tool_plans") or {}).items()}
    RESOLVE_RAISE = str(case.get("resolve_raise") or "")
    KB_SPEC = dict(case.get("kb") or {})
    KB_RAISE = str(case.get("kb_raise") or "")
    KB_ISSUES = [dict(item) for item in (case.get("kb_issues") or [])]
    KB_ISSUES_RAISE = str(case.get("kb_issues_raise") or "")

    pathlib.Path.expanduser = fake_expanduser
    pathlib.Path.resolve = fake_resolve
    pathlib.Path.exists = fake_exists
    pathlib.Path.is_file = fake_is_file
    pathlib.Path.is_dir = fake_is_dir
    pathlib.Path.read_bytes = fake_read_bytes
    pathlib.Path.read_text = fake_read_text
    pathlib.Path.write_text = fake_write_text
    pathlib.Path.mkdir = fake_mkdir
    pathlib.Path.unlink = fake_unlink
    pathlib.Path.rename = fake_rename
    pathlib.Path.rglob = fake_rglob
    BT.run_text = fake_run_text
    BT.subprocess = types.SimpleNamespace(Popen=fake_popen, PIPE=-1, STDOUT=-2, DEVNULL=-3,
                                          TimeoutExpired=subprocess.TimeoutExpired)
    FAKE_OS.environ = dict(ENVIRON)
    BT.os = types.SimpleNamespace(environ=FAKE_OS.environ)
    BT.resolve_compose = fake_resolve_compose
    BT.toolchain_env = fake_toolchain_env
    BT.hidden_kwargs = fake_hidden_kwargs
    BT.time = types.SimpleNamespace(time=fake_time)
    BT.open = fake_open
    _uuid_mod.uuid4 = fake_uuid4
    PR.record = fake_procs_record
    SH.sys = types.SimpleNamespace(platform=str(case.get("platform") or "linux"))
    urllib.request.build_opener = fake_build_opener
    urllib.request.Request = FakeRequest
    VE.verify_compose = _verify_recorder("verify_compose")
    VE.verify_dockerfile = _verify_recorder("verify_dockerfile")
    VE.verify_script = _verify_recorder("verify_script")
    VE.verify_local = _verify_recorder("verify_local")
    VE.verify_services = _verify_recorder("verify_services")
    VE.verify_k8s = _verify_recorder("verify_k8s")
    VE.verify_helm = _verify_recorder("verify_helm")
    VE.wait_k8s_pods = _verify_recorder("wait_k8s_pods")
    VE.wait_port_ready = _verify_recorder("wait_port_ready")
    VE.k8s_events = _verify_recorder("k8s_events")
    KE.cluster_plan = fake_cluster_plan
    BT.resolve = fake_resolve_tool
    KS.get_kb = fake_get_kb
    KS.search_project_issues = fake_search_project_issues
    try:
        yield
    finally:
        pathlib.Path.expanduser = saved["expanduser"]
        pathlib.Path.resolve = saved["path_resolve"]
        pathlib.Path.exists = saved["exists"]
        pathlib.Path.is_file = saved["is_file"]
        pathlib.Path.is_dir = saved["is_dir"]
        pathlib.Path.read_bytes = saved["read_bytes"]
        pathlib.Path.read_text = saved["read_text"]
        pathlib.Path.write_text = saved["write_text"]
        pathlib.Path.mkdir = saved["mkdir"]
        pathlib.Path.unlink = saved["unlink"]
        pathlib.Path.rename = saved["rename"]
        pathlib.Path.rglob = saved["rglob"]
        BT.run_text = saved["run_text"]
        BT.subprocess = saved["subprocess"]
        BT.os = saved["os"]
        BT.resolve_compose = saved["resolve_compose"]
        BT.toolchain_env = saved["toolchain_env"]
        BT.hidden_kwargs = saved["hidden_kwargs"]
        BT.time = saved["time"]
        if saved["open"] is None:
            with contextlib.suppress(AttributeError):
                del BT.open
        else:
            BT.open = saved["open"]
        _uuid_mod.uuid4 = saved["uuid4"]
        PR.record = saved["procs_record"]
        SH.sys = saved["shellenv_sys"]
        urllib.request.build_opener = saved["build_opener"]
        urllib.request.Request = saved["request"]
        VE.verify_compose = saved["verify_compose"]
        VE.verify_dockerfile = saved["verify_dockerfile"]
        VE.verify_script = saved["verify_script"]
        VE.verify_local = saved["verify_local"]
        VE.verify_services = saved["verify_services"]
        VE.verify_k8s = saved["verify_k8s"]
        VE.verify_helm = saved["verify_helm"]
        VE.wait_k8s_pods = saved["wait_k8s_pods"]
        VE.wait_port_ready = saved["wait_port_ready"]
        VE.k8s_events = saved["k8s_events"]
        KE.cluster_plan = saved["cluster_plan"]
        BT.resolve = saved["tool_resolve"]
        KS.get_kb = saved["kb_get_kb"]
        KS.search_project_issues = saved["kb_search_project_issues"]
        TREE = None
        TEXT = {}
        RUNS = {}
        RUN_RAISE = {}
        POPEN_SPEC = {}
        POPEN_RAISE = {}
        ENVIRON = {}
        TOOLCHAIN = {}
        COMPOSE_BASE = []
        HTTP_SPEC = {}
        HTTP_RAISE = {}
        BYTES_RAISE = {}
        VERIFY_RESULTS = {}
        VERIFY_RAISE = {}
        CLUSTER_PLAN = {}
        CLUSTER_RAISE = ""
        TOOL_PLANS = {}
        RESOLVE_RAISE = ""
        KB_SPEC = {}
        KB_RAISE = ""
        KB_ISSUES = []
        KB_ISSUES_RAISE = ""
        CALLS.clear()


def _assert_restored() -> None:
    """收尾自检：**十九个模块级名字**必须都回到开跑前的身份（同域内的全局也要清空）。

    pytest 自己也在用 `pathlib.Path.{exists,stat,mkdir,read_text}` —— 漏还原一个
    轻则"后面的域迟到地红"、重则 `INTERNALERROR`（§10.4 第 115 条），
    所以这一条是**同一次运行里唯一**能把矛头指向泄漏者的警报。
    """
    now = _snapshot()
    leaked = [name for name, value in ORIGINALS.items() if now[name] is not value]
    if set(now) != set(ORIGINALS):
        leaked.append("（快照键集本身变了 —— 有键名撞车 → 自检器失明）")
    for name, value in (("TREE", TREE), ("RUNS", RUNS), ("RUN_RAISE", RUN_RAISE),
                        ("POPEN_SPEC", POPEN_SPEC), ("ENVIRON", ENVIRON),
                        ("TOOLCHAIN", TOOLCHAIN), ("COMPOSE_BASE", COMPOSE_BASE),
                        ("VERIFY_RESULTS", VERIFY_RESULTS), ("VERIFY_RAISE", VERIFY_RAISE),
                        ("CLUSTER_PLAN", CLUSTER_PLAN), ("TOOL_PLANS", TOOL_PLANS),
                        ("KB_SPEC", KB_SPEC), ("KB_ISSUES", KB_ISSUES)):
        if value:
            leaked.append(name)
    if leaked:
        raise AssertionError("regen 没有还原这些模块级名字：" + "、".join(leaked))


# ── 逐条用例 ────────────────────────────────────────────────────────────────
def _registry_case(case: dict) -> dict:
    registry = RG.ToolRegistry()

    def ok_handler(args, ctx):
        return RG.ToolResult(ok=True, output=f"keys:{','.join(sorted(args))}",
                             data={"n": len(args)})

    def boom_handler(args, ctx):
        raise ValueError("boom")

    def echo_handler(args, ctx):
        return RG.ToolResult(ok=True, output="keys:" + ",".join(sorted(args)),
                             data={"n": len(args)})

    registry.register(RG.ToolSpec(name="alpha", description="A", parameters={"type": "object"},
                                  handler=ok_handler))
    registry.register(RG.ToolSpec(name="beta", description="B",
                                  parameters={"type": "object", "properties": {}},
                                  handler=boom_handler))
    registry.register(RG.ToolSpec(name="gamma", description="C", parameters={"type": "object"},
                                  handler=echo_handler))
    ctx = _ctx(case)
    rows = []
    for call in case.get("exec") or []:
        result = registry.execute(str(call.get("name")), call.get("args") or {}, ctx)
        rows.append(_result(result))
    return {"names": registry.names(), "rows": rows}


def _register_reject(case: dict) -> dict:
    registry = RG.ToolRegistry()
    out = []
    for name in case.get("names") or []:
        try:
            registry.register(RG.ToolSpec(name=str(name), description="x",
                                          parameters={"type": "object"},
                                          handler=lambda args, ctx: None))
            out.append({"name": str(name), "error": None})
        except ValueError as exc:
            out.append({"name": str(name), "error": "<EXC>: " + str(exc)})
    return out


def _runio(case: dict) -> dict:
    io_obj = CX.RunIO(session_dir=pathlib.Path(case.get("session_dir") or "/sess/s1"),
                      tool_index=int(case.get("index") or 0))
    rows = []
    for call in case.get("writes") or []:
        out, err = io_obj.write(str(call.get("kind") or "run"),
                                [str(a) for a in (call.get("argv") or [])],
                                int(call.get("rc") or 0),
                                str(call.get("stdout") or ""), str(call.get("stderr") or ""))
        rows.append({"out": str(out), "err": str(err), "index": CX.RunIO.index_of(out)})
    rows.extend({"index_of": str(path), "index": CX.RunIO.index_of(pathlib.Path(path))}
                for path in case.get("index_of") or [])
    return {"index": io_obj.tool_index, "counter": io_obj._counter, "rows": rows}


def _logs(case: dict) -> dict:
    return _result(BT._logs_fetch(dict(case.get("args") or {}), _ctx(case)))


def _read(case: dict) -> dict:
    return _result(BT._read_file(dict(case.get("args") or {}), _ctx(case)))


def _search(case: dict) -> dict:
    return _result(BT._search(dict(case.get("args") or {}), _ctx(case)))


def _env_info(case: dict) -> dict:
    return _result(BT._env_info(dict(case.get("args") or {}), _ctx(case)))


def _exec(case: dict) -> dict:
    calls = case.get("seq")
    if not calls:
        return _result(BT._exec_command(dict(case.get("args") or {}), _ctx(case)))
    ctx = _ctx(case)
    rows = [_result(BT._exec_command(dict(item), ctx)) for item in calls]
    return {"rows": rows, "approved_t1": sorted(ctx.approved_t1),
            "approved_families": sorted(ctx.approved_families)}


def _patch(case: dict) -> dict:
    return _result(BT._fs_patch(dict(case.get("args") or {}), _ctx(case)))


def _known(case: dict) -> dict:
    return _result(BT._known_issue_lookup(dict(case.get("args") or {}), _ctx(case)))


def _http(case: dict) -> dict:
    HTTP_CURRENT["url"] = str((case.get("args") or {}).get("url") or "")
    if HTTP_CURRENT["url"] and "://" not in HTTP_CURRENT["url"]:
        HTTP_CURRENT["url"] = "http://" + HTTP_CURRENT["url"]
    return _result(BT._http_probe(dict(case.get("args") or {}), _ctx(case)))


def _resolve_path(case: dict) -> dict:
    path = CX.resolve_project_path(_ctx(case), str(case.get("raw") or ""))
    return {"path": None if path is None else str(path)}


def _default_names(case: dict) -> dict:
    return {"with_kb": BT.build_default_registry(True).names(),
            "without_kb": BT.build_default_registry(False).names()}


def _default_schemas(case: dict) -> dict:
    """13 个 schema + **键序**。

    为什么要单独给 `order`：`render()` 用 `json.dumps(..., sort_keys=True)` 写金标 ——
    对象**键序在金标文件里已经丢了**（§10.4 第 107 条）。键序是 LLM 看到的契约的一部分，
    所以把它编码成**数组里的字符串**（数组顺序不会被 sort_keys 动）。
    """
    schemas = BT.build_default_registry(True).schemas()
    order = [[list(schema.keys()), list(schema["function"].keys())] for schema in schemas]
    return {"schemas": schemas, "order": order}


def _run_tool(name: str, case: dict) -> tuple:
    """按**真调用路径**跑一次工具（过 `registry.execute`）—— 于是"工具实现抛异常 →
    `ok=false` + `工具 X 执行异常: <类名>: <正文>`"这一条也被冻住。"""
    ctx = _ctx(case)
    registry = RG.ToolRegistry()
    registry.register(RG.ToolSpec(name=name, description="x", parameters={"type": "object"},
                                  handler=getattr(BT, "_" + name)))
    result = registry.execute(name, dict(case.get("args") or {}), ctx)
    return _result(result), ctx


def _verify_probe_case(case: dict) -> dict:
    row, ctx = _run_tool("verify_probe", case)
    return {"row": row, "approved_t1": sorted(ctx.approved_t1)}


def _wait_service_ready_case(case: dict) -> dict:
    row, _ = _run_tool("wait_service_ready", case)
    return row


def _service_events_case(case: dict) -> dict:
    row, _ = _run_tool("service_events", case)
    return row


def _env_plan_case(case: dict) -> dict:
    row, _ = _run_tool("env_plan", case)
    return row


def _kb_search_case(case: dict) -> dict:
    """`kb_search`（P2 第二十四块接真实现；**走真注册表调用路径**）。"""
    row, _ = _run_tool("kb_search", case)
    return row


def _constants(case: dict) -> dict:
    defaults = CX.ToolContext.__dataclass_fields__
    return {
        "max_output": BT.MAX_OUTPUT,
        "max_tool_output": BT.MAX_TOOL_OUTPUT,
        "evidence_re": BT._EVIDENCE_RE.pattern,
        "tool_name_re": RG._TOOL_NAME_RE.pattern,
        "tool_output_chars": defaults["tool_output_chars"].default,
        "log_tail_lines": defaults["log_tail_lines"].default,
        "approval_timeout_s": defaults["approval_timeout_s"].default,
        "verify_write_methods": [str(item) for item in BT._VERIFY_WRITE_METHODS],
        "tail_marker_context": 120,
        "tail_head_ratio": 0.55,
        "tail_tail_ratio": 0.4,
        "readfile_head_ratio": 0.25,
        "search_line_chars": 160,
        "search_skip_parts": [".git", "node_modules", ".venv", "__pycache__", ".eval-session"],
    }


DISPATCH = {
    "registry": _registry_case,
    "register_reject": _register_reject,
    "runio": _runio,
    "tail": lambda case: {"text": BT._tail(parts(case.get("text") or ""),
                                           int(case.get("limit") or BT.MAX_TOOL_OUTPUT))},
    "default_names": _default_names,
    "default_schemas": _default_schemas,
    "constants": _constants,
    "resolve_path": _resolve_path,
    "read_file": _read,
    "search": _search,
    "env_info": _env_info,
    "logs_fetch": _logs,
    "exec_command": _exec,
    "fs_patch": _patch,
    "known_issue_lookup": _known,
    "http_probe": _http,
    "verify_probe": _verify_probe_case,
    "wait_service_ready": _wait_service_ready_case,
    "service_events": _service_events_case,
    "env_plan": _env_plan_case,
    "kb_search": _kb_search_case,
}


def run_case(case: dict, home: str) -> dict:
    case = live_expand(case, home or "/home/tester")
    CALLS.clear()
    with injected(case):
        fn = case["fn"]
        if fn not in DISPATCH:
            raise AssertionError(f"未知 fn：{fn}")
        result = DISPATCH[fn](case)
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
        "note": "由 regen.py 跑参考实现（`tools/ctx.py` + `registry.py` + `builtin.py`）生成；"
                "假文件树（读写两面）/ 假 Popen 与假 run_text（argv+cwd+env+超时逐字进 calls）/ "
                "假 os.environ / 假 resolve_compose / 假 toolchain_env / 假时钟与 uuid / "
                "假 procs.record / 假 urllib opener。**一次真子进程、一次真连接、一次真写盘、"
                "一次真读这台机器的盘都没有**。分级与审批走**真的** sandbox.analyzer/policy。"
                "枚举顺序（rglob）不是契约（假件按声明序返回）。敏感值已掩码，**不要手改**",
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
