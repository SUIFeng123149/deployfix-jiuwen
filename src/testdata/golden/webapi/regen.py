r"""`webapi/*` 金标的参考侧生成器（P3 第六块）。

用法（**在 ext4 沙盒里跑**，输出写回 D: 权威副本）：

    # 一致性检查（内循环最常用 —— 走 inner.sh；别手敲 uv run：那会去校验/同步依赖）
    bash /mnt/d/.new_project/_scratch/inner.sh regen webapi

    # 重新生成（改完 cases.json 或参考实现之后）
    bash /mnt/d/.new_project/_scratch/inner.sh regen webapi \
        --out-dir /mnt/d/.new_project/deployfix/testdata/golden/webapi

Go 侧对位的包是 `internal/web`：装配守卫在 `assembly_test.go`，重放在 `golden_test.go`。

**这一层冻的是什么**（判据 | 参考实现 | 冻住的是）：

| 判据 | 参考实现 | 冻住的是 |
|---|---|---|
| `deploy_mode` | `deploy_mode.normalize` | 用户可见的部署方式取值与**别名表**、非法值的人话文案 |
| `deploy_options` | `intake/deploy_options.normalize` | 部署目录/端口的**清洗与校验**（含 `Path` 的归一与"目录被文件占"那条） |
| `selfcheck_payload` | `web/app.py::_selfcheck_payload` | 交给自检引擎的那份 **kwargs**（含 `or` 的假值语义与镜像表）+ 渲染出的**键序** |
| `worker_pending` | `SessionWorker.pending` | 未决询问载荷（审批 + 预算，键序与计数） |
| `worker_approval` | `SessionWorker.request_approval` / `resolve_approval` | 审批卡字段、分片等待的**心跳次序**、超时=拒绝、取消=拒绝 |
| `worker_budget` | `SessionWorker.request_budget` / `resolve_budget` / `take_budget_choice` | 预算**非阻塞**语义（D16）、迟到点选、伪造 req_id 被拒 |
| `worker_events` | `SessionWorker.event_stream` | 会话 SSE 的**帧字节**与 `Last-Event-ID` 补发（与 http 域的 `sse_session_*` 同口径，这里走真 worker） |
| `session_worker_init` | `SessionWorker.__init__` / `_spawn_session` 的 id 形状 | 部署方式落定（`deploy_mode or 配置`）与 `s{10 hex}` 的 id 形状 |

**注入面**（每一条都是"读机器 / 写机器 / 起子进程 / 出网 / 读时钟"）：

| 参考实现里的名字 | 换成 |
|---|---|
| `web.app.cfg` | 假件（`APP_DIR` / `load_config`；配置整份进 `calls`） |
| `web.app.threading` | 假件（**只换 `Event`**：`wait(timeout)` 的切片值进 `calls`，并支持脚本化的"有人点了确认"） |
| `web.app.uuid` | 假件（`uuid4().hex` 来自用例给的固定串 → 会话 id / req_id 可复现） |
| `web.app.collect_env` | 假件（五个字段逐字进 `calls`） |
| `web.app.prepare_project` | 假件（入参进 `calls`，返回用例给的画像） |
| `intake.deploy_options.Path` | 假件 `FakePath`（`exists` / `is_dir` 进 `calls`，不碰真文件系统） |
| `preflight.selfcheck.run_selfcheck` | 假件（收到的 kwargs 进 `calls`，返回用例给的报告） |
| `preflight.selfcheck.compose_facts` | 假件（路径进 `calls`） |
| `intake.scaffold.read_meta` | 假件（root 进 `calls`） |

**一次真子进程、一次真连接、一次真写盘都没有。**
生产闸门（默认关着的那几道）**不进本域契约**：重放走的永远是**注入的假件**；
"闸门关着时一次都不碰机器 + 措辞是'这一步没做'而不是'试过了但失败'"
由 `internal/web` 的哨兵单测（`assembly_test.go`）与真机验收 `acceptance/36` 单独钉。

**异常分支只冻类名**（掩码成 `<EXC>`，不带正文）：Go 的 `error` 文本本来就不该逐字对齐
Python 的异常形状；金标冻的是"这一条会**响亮报错**，而不是静默返回一个成功值"。

**敏感值一律掩码**：`_mask()` + `build()` 里的泄漏自查（掩码必须被真值喂过，
否则"掩码坏了"与"没有敏感值"长得一模一样）。
"""
from __future__ import annotations

import argparse
import contextlib
import json
import os
import pathlib
import sys
import threading as real_threading
import traceback
from typing import ClassVar

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]  # testdata/golden/<域>/regen.py → deployfix/
sys.path.insert(0, str(ROOT.parent / "python-reference"))   # `_ref`（参考实现已归档）
from _ref import ensure_on_path  # noqa: E402  （找不到会响亮回错，绝不静默）

ensure_on_path()

# ── 参考实现（**逐文件 import**，不许 `import deployfix`）──────────────────────
from deployfix import config as CFG  # noqa: E402
from deployfix import deploy_mode as DM  # noqa: E402
from deployfix.intake import deploy_options as DOPT  # noqa: E402
from deployfix.intake import discover as DISC  # noqa: E402
from deployfix.intake import scaffold as SCAFFOLD  # noqa: E402
from deployfix.preflight import selfcheck as SC  # noqa: E402
from deployfix.web import app as A  # noqa: E402

RESOURCES: tuple = ()

# ── 记账（`calls`）────────────────────────────────────────────────────────────
CALLS: list = []
PROGRESS: list = []
CLOCK = {"now": 0.0}
PYHOME = str(pathlib.Path.home())

# 用例给的"报告 / 画像"喂进来的地方（`injected()` 每条例程重装）
CASE: dict = {}
WAIT_SCRIPT: list = []


def rec(op: str, *payload) -> None:
    """`calls` 记账宏：一条调用 = `{op: 参数}`（一个参数）或 `{op: [参数, …]}`（多个）。

    **注入面里不许直接 `CALLS.append`**：手写容易漏字段，而"哪一条没记账"是看不出来的洞。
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
    """把用例里的两个占位符换成真值（`<LIVE_HOME>` = 固定 home；`<REAL_HOME>` = 这台机器）。

    掩码必须被真值喂过：掩码坏了 → `expected.json` 里出现真 home → `build()` 自查当场抛。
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


# ── 假文件系统（`intake/deploy_options` 的 `Path`）─────────────────────────────
class FakePath:
    """`deploy_options.py` 里 `Path(...)` 的替身（只实现用到的四个面）。

    `Path` 在那一层是**模块级名字**（`from pathlib import Path`）→ 可以整份顶掉。
    """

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

    @property
    def name(self):
        return self._value.rsplit("/", 1)[-1]

    @property
    def parent(self):
        return FakePath(self._value.rsplit("/", 1)[0])

    def expanduser(self):
        # **不记账**：`~` 展开是字符串改写（home 由用例给），不是"读这台机器"。
        # 这一域真正的机器读只有 `exists` / `is_dir` 两条。
        text = self._value
        if text == "~":
            return FakePath(PYHOME)
        if text.startswith("~/"):
            return FakePath(PYHOME + text[1:])
        return FakePath(text)

    def is_absolute(self):
        return self._value.startswith("/")

    def __truediv__(self, other):
        base = self._value
        if base.endswith("/"):
            return FakePath(base + str(other))
        return FakePath(base + "/" + str(other))

    def exists(self):
        rec("exists", self._value)
        return self._value in set(CASE.get("fs_files") or []) | set(CASE.get("fs_dirs") or [])

    def is_dir(self):
        rec("is_dir", self._value)
        return self._value in set(CASE.get("fs_dirs") or [])


# ── 其它假件 ─────────────────────────────────────────────────────────────────
class FakeEnv:
    """`collect_env()` 的替身（自检只读那五个字段）。"""

    def __init__(self, spec: dict):
        self.ports_in_use = list(spec.get("ports_in_use") or [])
        self.free_mem_mb = spec.get("free_mem_mb")
        self.disk_free_gb = spec.get("disk_free_gb")
        self.proxy_env = spec.get("proxy_env") or ""
        self.env_kind = spec.get("env_kind") or "bare"


class FakeCheck:
    def __init__(self, spec: dict):
        self.key = spec.get("key") or ""
        self.title = spec.get("title") or ""
        self.status = spec.get("status") or "ok"
        self.detail = spec.get("detail") or ""
        self.fix = spec.get("fix") or ""
        self.fixed = bool(spec.get("fixed"))
        self.manual = bool(spec.get("manual"))


class FakeReport:
    """`Report` 的替身。

    `blocked` / `fixed` / `manual` / `summary()` **按真 `Report` 的算法算**（不是直接读用例）：
    这样 Go 侧用真 `selfcheck.Report` 时两边才会一致 —— 那四个算法本身由 `selfcheck` 域
    自己的金标（`TestSummaryText` / `TestReportCountsKeyOrder`）另外钉住。
    """

    ICON: ClassVar[dict] = {"ok": "✔", "warn": "⚠", "block": "✖"}

    def __init__(self, spec: dict):
        self.checks = [FakeCheck(item) for item in (spec.get("checks") or [])]
        declared = bool(spec.get("blocked"))
        if declared != self.blocked:
            raise AssertionError("用例的 report.blocked 与 checks 不一致（那一格由 checks 现算）")

    @property
    def blocked(self) -> bool:
        return any(check.status == "block" for check in self.checks)

    def counts(self) -> dict:
        out = {"ok": 0, "warn": 0, "block": 0}
        for check in self.checks:
            out[check.status] = out.get(check.status, 0) + 1
        return out

    def summary(self) -> str:
        counts = self.counts()
        text = (f"{self.ICON['ok']} {counts['ok']} 通过 / {self.ICON['warn']} {counts['warn']} "
                f"警告 / {self.ICON['block']} {counts['block']} 阻断")
        if self.fixed:
            text += f"｜已自动修复 {len(self.fixed)} 项"
        if self.manual:
            text += f"｜需人工 {len(self.manual)} 项"
        return text

    @property
    def fixed(self):
        return [check for check in self.checks if check.fixed]

    @property
    def manual(self):
        return [check for check in self.checks if check.manual]


class FakeProfile:
    """`prepare_project(...)` 的返回（`ProjectProfile` 的替身）。"""

    def __init__(self, spec: dict):
        self.root = spec.get("root") or ""
        self.stack = spec.get("stack") or "unknown"
        self.deploy_method = spec.get("deploy_method") or "unknown"
        self.compose_file = spec.get("compose_file")
        self.local_hint = spec.get("local_hint") or ""
        self.health_targets = []
        self.warnings = list(spec.get("warnings") or [])


class FakeEvent:
    """`threading.Event` 的替身：`wait(timeout)` 的切片值进 `calls`。

    `script` 是"每一次 `wait` 之后的动作"的清单：
      - `False` → 这一片超时（推一条 `waiting` 心跳）；
      - `True`  → 有人应答；
      - `{"resolve": [req_id 的下标, approved]}` → **在返回之前**替前端点一下
        （走真 `resolve_approval`，于是审批桥那几条分支全被走到）。
    """

    def __init__(self):
        self._set = False

    def set(self):
        self._set = True

    def is_set(self):
        return self._set

    def wait(self, timeout=None):
        rec("event_wait", timeout)
        if not WAIT_SCRIPT:
            # 脚本耗尽必须**响亮**停下：否则 `while True` 会一直等到 300s 超时 ——
            # 那是"用例没写全"变成"金标挂住"，最难查的一类假红。
            raise AssertionError("等待脚本耗尽（用例的 `waits` 没写完）")
        action = WAIT_SCRIPT.pop(0)
        if isinstance(action, dict):
            # `{"resolve": [req_id, approved]}`：**在返回之前**替前端点一下
            # （走真 `resolve_approval`，于是审批桥那几条分支全被走到）。
            worker = CASE.get("_worker")
            target, approved = action["resolve"][0], bool(action["resolve"][1])
            worker.resolve_approval(target, approved)
            return True
        return bool(action)


class FakeThreading:
    """只换 `Event`（其余整份透传真 `threading` —— `Condition` / `Thread` 语义不能动）。"""

    Event = FakeEvent
    Condition = real_threading.Condition
    Thread = real_threading.Thread

    @staticmethod
    def Lock():
        return real_threading.Lock()


class FakeUUID:
    """`uuid.uuid4().hex` 的替身：用例给一串固定 hex，逐个取。"""

    def __init__(self, stream: list):
        self._stream = list(stream)
        self._index = 0

    def uuid4(self):
        value = self._stream[self._index % len(self._stream)] if self._stream else "0" * 32
        self._index += 1
        return type("U", (), {"hex": value})()


class FakeConfigModule:
    """`web.app.cfg` 的替身：`APP_DIR` 与会话目录布局都指向用例给的路径。"""

    def __init__(self, spec: dict):
        self.APP_DIR = FakePath(spec.get("app_dir") or "/home/tester/.deployfix")
        self._config = spec.get("config") or {}

    def load_config(self):
        rec("load_config")
        return dict(self._config)


def fake_collect_env():
    rec("collect_env")
    return FakeEnv(CASE.get("env") or {})


def fake_prepare_project(location, dest_dir=None):
    rec("prepare_project", location, dest_dir)
    if CASE.get("prepare_error"):
        raise RuntimeError(CASE["prepare_error"])
    return FakeProfile(CASE.get("profile") or {})


def fake_run_selfcheck(**kwargs):
    recorded = {}
    for key in ("env", "config", "auto_fix", "mirrors", "deploy_mode", "project_root",
                "compose_path", "images", "ports", "mem_mb", "disk_gb",
                "compose_required", "deploy_method", "local_viable"):
        if key not in kwargs:
            continue
        value = kwargs[key]
        if key == "env":
            value = {"env_kind": value.env_kind, "ports_in_use": list(value.ports_in_use),
                     "free_mem_mb": value.free_mem_mb, "disk_free_gb": value.disk_free_gb,
                     "proxy_env": value.proxy_env}
        recorded[key] = value
    rec("run_selfcheck", recorded)
    return FakeReport(CASE.get("report") or {})


def fake_compose_facts(compose_path):
    rec("compose_facts", compose_path)
    spec = CASE.get("compose_facts") or {}
    return tuple(spec.get("ports") or []), tuple(spec.get("images") or [])


def fake_read_meta(root):
    rec("read_meta", root)
    return dict(CASE.get("meta") or {})


# ── 注入 / 还原 ──────────────────────────────────────────────────────────────
def _snapshot() -> dict:
    """开跑前把**这一域要顶掉的每一个模块级名字**存下来（身份比对用）。"""
    saved: dict = {}
    _put(saved, "app_cfg", A.cfg)
    _put(saved, "app_threading", A.threading)
    _put(saved, "app_uuid", A.uuid)
    _put(saved, "app_collect_env", A.collect_env)
    _put(saved, "app_prepare_project", A.prepare_project)
    _put(saved, "deploy_options_Path", DOPT.Path)
    _put(saved, "selfcheck_run_selfcheck", SC.run_selfcheck)
    _put(saved, "selfcheck_compose_facts", SC.compose_facts)
    _put(saved, "scaffold_read_meta", SCAFFOLD.read_meta)
    _put(saved, "discover_prepare_project", DISC.prepare_project)
    return saved


ORIGINALS = _snapshot()


@contextlib.contextmanager
def injected(case: dict):
    global CASE, WAIT_SCRIPT
    saved = _snapshot()
    CASE = case
    WAIT_SCRIPT = list(case.get("waits") or [])
    A.cfg = FakeConfigModule(case)
    A.threading = FakeThreading
    A.uuid = FakeUUID(case.get("uuid_stream") or [])
    A.collect_env = fake_collect_env
    A.prepare_project = fake_prepare_project
    DOPT.Path = FakePath
    SC.run_selfcheck = fake_run_selfcheck
    SC.compose_facts = fake_compose_facts
    SCAFFOLD.read_meta = fake_read_meta
    DISC.prepare_project = fake_prepare_project
    try:
        yield
    finally:
        A.cfg = saved["app_cfg"]
        A.threading = saved["app_threading"]
        A.uuid = saved["app_uuid"]
        A.collect_env = saved["app_collect_env"]
        A.prepare_project = saved["app_prepare_project"]
        DOPT.Path = saved["deploy_options_Path"]
        SC.run_selfcheck = saved["selfcheck_run_selfcheck"]
        SC.compose_facts = saved["selfcheck_compose_facts"]
        SCAFFOLD.read_meta = saved["scaffold_read_meta"]
        DISC.prepare_project = saved["discover_prepare_project"]
        CASE = {}
        WAIT_SCRIPT = []


def _assert_restored() -> None:
    """收尾自检：注入面必须回到开跑前的**身份**，同域全局也必须清空。

    `threading` / `uuid` 这类模块级名字**pytest 自己也会用**，所以这一条是
    **同一次运行里唯一**能把矛头指向泄漏者的警报 —— **不许省，也不许为了让它变绿而放宽**。
    """
    now = _snapshot()
    if set(now) != set(ORIGINALS):
        raise AssertionError("_snapshot 的键集变了："
                             + "、".join(sorted(set(now) ^ set(ORIGINALS))))
    leaked = [name for name, value in ORIGINALS.items() if now[name] is not value]
    for name, value in (("CALLS", CALLS), ("PROGRESS", PROGRESS)):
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


def _selfcheck_payload_for(case: dict):
    """跑一次真的 `_selfcheck_payload`（progress 记账进 `PROGRESS`）。"""
    env = A.collect_env()
    app_cfg = FakeConfigModule(case).load_config()
    profile = None
    if case.get("with_profile"):
        profile = fake_prepare_project(case.get("location") or "/proj")
    return A._selfcheck_payload(env, app_cfg, profile=profile,
                                auto_fix=bool(case.get("auto_fix", True)),
                                progress=PROGRESS.append,
                                deploy_mode=case.get("deploy_mode") or "")


@_register("constants")
def _c_constants(case):
    """常量表：把这一层所有会被用户看见的口径常量逐个列出来（缺一个就是一个漂移入口）。"""
    return {
        "modes": list(DM.MODES),
        "mode_text": dict(DM.MODE_TEXT),
        "container_forms": sorted(DM.CONTAINER_FORMS),
        "local_forms": sorted(DM.LOCAL_FORMS),
        "mode_error": "部署方式只能是 auto / container / local（收到「nope」）",
        "selfcheck_progress": "开始环境自检（docker / 端口 / 资源 / 镜像 / LLM）…",
        "payload_keys": ["blocked", "summary", "fixed", "manual", "checks"],
        "check_keys": ["key", "title", "status", "detail", "fix", "fixed", "manual"],
        "manual_keys": ["title", "detail", "fix"],
        "pending_keys": ["session_id", "approvals", "budgets", "count", "done"],
        "approval_card_keys": ["req_id", "kind", "tier", "danger", "description",
                               "command", "diff", "plan_steps"],
        "budget_card_keys": ["req_id", "kind", "choices", "nonblocking"],
        "budget_choices": ["continue", "close", "stop"],
        "status_keys": ["session_id", "done", "result"],
        "session_id_prefix": "s",
        "session_id_hex": 10,
        "job_ttl_s": A._JOB_TTL_S,
        "empty_location_text": "location 不能为空",
        "stale_approval_text": "审批请求不存在或已过期",
        "stale_budget_text": "预算请求不存在或已过期",
        "running_delete_text": "会话正在运行，请先停止再删除",
        "session_missing_text": "会话不存在",
        "project_failed_prefix": "项目接入失败: ",
    }


@_register("deploy_mode")
def _c_deploy_mode(case):
    """`deploy_mode.normalize`：别名表 / 空值 / 非法值的人话文案。"""
    try:
        value = DM.normalize(case.get("value"))
    except DM.ModeError:
        return {"error": "<EXC>"}
    return {"mode": value, "text": DM.MODE_TEXT[value]}


@_register("deploy_options")
def _c_deploy_options(case):
    """`deploy_options.normalize`：目录归一 + 端口校验（**不碰真文件系统**）。"""
    try:
        value = DOPT.normalize({"deploy_dir": case.get("deploy_dir"), "port": case.get("port")},
                               base_dir=case.get("base_dir"))
    except DOPT.OptionsError:
        return {"error": "<EXC>"}
    return value


@_register("selfcheck_payload")
def _c_selfcheck_payload(case):
    """`_selfcheck_payload`：交给自检引擎的 kwargs + 渲染出的载荷。"""
    payload = _selfcheck_payload_for(case)
    return {"payload": payload, "progress": list(PROGRESS)}


@_register("session_worker_init")
def _c_session_worker_init(case):
    """`SessionWorker.__init__`：部署方式落定（`deploy_mode or 配置`）+ 初始 `pending()`。

    **不测 `_spawn_session` / `_run`**：那两条会 `threading.Thread.start()` 去跑 Agent 主循环
    （真模型 / 真子进程 / 真写盘），本域一条真操作都不做 —— 它们由真机验收
    `acceptance/36` 用假 Runner 钉（Go 侧）。
    """
    cfg = FakeConfigModule(case).load_config()
    worker = A.SessionWorker(case.get("location") or "/proj", cfg,
                             case.get("session_id") or "s0000000001",
                             mission=case.get("mission") or "",
                             deploy_mode=case.get("deploy_mode") or "")
    CASE["_worker"] = worker
    return {"deploy_mode": worker.deploy_mode, "timeout_s": worker.timeout_s,
            "heartbeat_s": worker.heartbeat_s, "pending": worker.pending()}


@_register("worker_pending")
def _c_worker_pending(case):
    """未决询问载荷：审批 + 预算两条同时挂着时的形状与计数。"""
    worker = A.SessionWorker("/proj", FakeConfigModule(case).load_config(), "s0000000001")
    CASE["_worker"] = worker
    for spec in case.get("budgets") or []:
        worker.request_budget(dict(spec))
    for spec in case.get("approvals") or []:
        worker._approval_current[spec["req_id"]] = dict(spec)
    return {"pending": worker.pending(), "frames": worker.queue}


@_register("worker_approval")
def _c_worker_approval(case):
    """审批桥：卡片字段 + 分片等待的心跳次序 + 超时/取消两条竞态路径。"""
    worker = A.SessionWorker("/proj", FakeConfigModule(case).load_config(), "s0000000001")
    CASE["_worker"] = worker
    request = type("Req", (), {})()
    request.kind = case.get("kind") or "command"
    request.tier = int(case.get("tier") or 0)
    request.danger = bool(case.get("danger"))
    request.description = case.get("description") or ""
    request.command = case.get("command") or ""
    request.diff = case.get("diff") or ""
    request.plan_steps = list(case.get("plan_steps") or [])
    approved = worker.request_approval(request)
    return {"approved": approved, "frames": worker.queue,
            "pending_after": worker.pending(),
            "unknown_resolve": worker.resolve_approval("nope", True)}


@_register("worker_budget")
def _c_worker_budget(case):
    """预算检查点：**非阻塞**返回 + 迟到点选 + 伪造 req_id 被拒。"""
    worker = A.SessionWorker("/proj", FakeConfigModule(case).load_config(), "s0000000001")
    CASE["_worker"] = worker
    first = worker.request_budget(dict(case.get("budget") or {}))
    if case.get("late_choice"):
        # 用户在卡片上点了一下（**迟到也有效**）
        budget_id = next(iter(worker._budget_pending.keys()))
        worker.resolve_budget(budget_id, case["late_choice"])
    req_id = next(iter(worker._budget_choices), "")
    bogus = worker.resolve_budget("nope", "stop") if case.get("bogus_resolve") else None
    choice = worker.take_budget_choice()
    return {"first": first, "req_id": req_id, "late": choice, "bogus": bogus,
            "frames": worker.queue, "pending_after": worker.pending()}


@_register("worker_events")
def _c_worker_events(case):
    """会话 SSE 帧字节 + `Last-Event-ID` 补发（真 worker 的 `event_stream`）。"""
    worker = A.SessionWorker("/proj", FakeConfigModule(case).load_config(), "s0000000001")
    CASE["_worker"] = worker
    for index in range(int(case.get("pushed") or 0)):
        worker._push({"type": "state", "payload": {"state": "DIAGNOSE", "n": index + 1}})
    # 参考实现的 `_run` 的 `finally`：先推 `session_done` 再置 `done`（顺序是契约）。
    worker._push({"type": "session_done", "payload": {}})
    worker.done = True
    frames = list(worker.event_stream(case.get("last_event_id")))
    return {"frames": frames}


@_register("worker_cancel")
def _c_worker_cancel(case):
    """取消：置标志 + 挂起审批全部按拒绝出队 + `session_cancelled` 帧。"""
    worker = A.SessionWorker("/proj", FakeConfigModule(case).load_config(), "s0000000001")
    CASE["_worker"] = worker
    worker._approval_current["abc"] = {"req_id": "abc", "kind": "command"}
    waiter = real_threading.Event()
    worker._approval_waiters["abc"] = waiter
    first = worker.cancel()
    second = worker.cancel()
    return {"first": first, "second": second, "cancelled": worker.cancelled,
            "waiter_set": waiter.is_set(), "frames": worker.queue}


def run_case(case: dict, home: str) -> dict:
    case = live_expand(case, home or "/home/tester")
    CALLS.clear()
    PROGRESS.clear()
    with injected(case):
        fn = case["fn"]
        if fn not in DISPATCH:
            raise AssertionError(f"未知 fn：{fn}")
        try:
            result = DISPATCH[fn](case)
        except Exception:  # noqa: BLE001 —— 异常分支**只冻类名**（见文件头）
            if os.environ.get("DEPLOYFIX_REGEN_DEBUG"):
                # 「用例写错了」与「参考实现真抛了」长得一样 —— 调试开关把它分开
                # （生成器自己的 bug 必须响亮，不能悄悄被 `<EXC>` 吞掉）。
                traceback.print_exc()
            result = {"error": "<EXC>"}
        calls = jsonable([dict(item) for item in CALLS])
        progress = jsonable(list(PROGRESS))
    CALLS.clear()
    PROGRESS.clear()
    row = {"result": _mask_obj(jsonable(result), home), "calls": _mask_obj(calls, home)}
    if progress:
        row["progress"] = _mask_obj(progress, home)
    return row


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
        "note": "由 regen.py 跑参考实现（`web/app.py` 2804 行 + `deploy_mode.py` 140 行 + "
                "`intake/deploy_options.py` 的 normalize 面）生成；"
                "注入面：`web.app.cfg/threading/uuid/collect_env/prepare_project`、"
                "`intake.deploy_options.Path`（假文件系统）、`preflight.selfcheck.run_selfcheck/"
                "compose_facts`、`intake.scaffold.read_meta`。"
                "**一次真子进程、一次真连接、一次真写盘都没有**。"
                "异常分支只冻类名（掩码成 `<EXC>`）。敏感值已掩码，**不要手改**",
        "cases": out,
    }


def render(expected: dict) -> str:
    return json.dumps(expected, ensure_ascii=False, indent=2, sort_keys=True) + "\n"


def copy_resources(res_dir: pathlib.Path) -> None:
    if not RESOURCES:
        return
    res_dir.mkdir(parents=True, exist_ok=True)
    for name in RESOURCES:
        source = pathlib.Path(CFG.__file__).with_name(name)
        (res_dir / name).write_text(source.read_text(encoding="utf-8"), encoding="utf-8")


def artifacts(cases: dict, *, out_dir: pathlib.Path | None = None) -> dict:
    target = pathlib.Path(out_dir) if out_dir else HERE
    return {target / "expected.json": render(build(cases))}


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--out-dir", default=str(HERE))
    ap.add_argument("--res-dir", default="", help="资源表输出目录（本域没有资源）")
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
