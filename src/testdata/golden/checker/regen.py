r"""`checker` 金标的参考侧生成器（P4 第九块 · C 轨）。

用法（**在 ext4 沙盒里跑**，输出写回 D: 权威副本）：

    # 一致性检查（内循环最常用 —— 走 inner.sh；别手敲 uv run：那会去校验/同步依赖）
    bash /mnt/d/.new_project/_scratch/inner.sh regen checker

    # 重新生成（改完 cases.json 或参考实现之后）
    bash /mnt/d/.new_project/_scratch/inner.sh regen checker \
        --out-dir /mnt/d/.new_project/deployfix/testdata/golden/checker

Go 侧对位的包是 `internal/checker`：守卫在 `assembly_test.go`，重放在 `golden_test.go`。

**这一层冻的是什么**（判据 | 参考实现 | 冻住的是）：

| 判据 | 参考实现 | 冻住的是 |
|---|---|---|
| 检查项清单与顺序 | `checker.init_check` | 按画像生成的探针**类型与顺序**（`compose_ps` → 端口/http → `service` → `k8s_pods` → `helm_releases` → 占位），以及 `yaml.safe_dump` 的**逐字节正文**（`sort_keys=False`） |
| 三态结论与用户可见文案 | `checker.run_check` | 每一条探针产出的**那一行字**（`[✓]` / `[✗]` / `[!]` + 文案逐字），以及聚合结论 `ok_all` 的取法（逻辑与） |
| "没查 ≠ 通过" | `checker.run_check` | 整份清单全是无端口占位探针时**直接判失败**（含 `；说明: …` 那一档），以及"工具缺失 = 环境限制、不翻转结论" |
| 原语被碰过的证据 | 三个 `subprocess.run` + `_http_ok` + 文件读写 | `calls`：argv / cwd / **整数秒超时** 逐字，YAML 文本、路径、写盘正文逐字 |
| CI 模板 | `checker.write_ci_workflow` | 模板**逐字节正文** + 落点（`root/.github/workflows/deployfix-check.yml`）+ `mkdir` 的两个 flag |

**注入面**（每一条都是"读机器 / 写机器 / 起子进程 / 出网"）：

| 参考实现里的名字 | 换成 |
|---|---|
| `checker.subprocess`（模块级） | 假模块（`run` 记 `argv` + `cwd` + `timeout`；另备 `TimeoutExpired`，见第 211 条） |
| `checker._http_ok` | 假件（`port` / `path` / `expect` 逐字进 `calls`） |
| `checker.yaml`（模块级） | 假件（`safe_load` 记文本、`safe_dump` **走真 PyYAML** 并记被 dump 的值） |
| `checker.resolve_compose` / `checker.with_file`（模块级 import） | 假件（base / compose 文件逐字进 `calls`） |
| `deployfix.intake.deploy_detect.find_compose` | 假件（**顶模块属性** —— 它在函数体内 import，见第 216 条） |
| `deployfix.verify.engine._compose_healthy` / `_port_reachable` / `_systemd_running` / `_parse_pod_states` / `_match_pods` / `verify_helm` | 假件（同样顶模块属性：全都是函数体内 import） |
| 假 `Path`（`root` / 落点） | 假文件系统（`exists` / `read_text` / `write_text` / `mkdir` 逐字进 `calls`） |

**画像用 `SimpleNamespace` 假件，不用真 `ProjectProfile`**：后者是 pydantic 模型，
`root: Path` 会把假 `Path` 强制转成**真** `pathlib.Path` ⇒ `write_text` 会**真写盘**
—— 本域"一次真写盘都没有"的判据会当场破掉（第 208 条：假件喂错/喂少都会让判据空转）。

**一次真子进程、一次真连接、一次真写盘都没有。**
生产闸门（`DEPLOYFIX_CHECKER_ALLOW_NETWORK` / `DEPLOYFIX_CHECKER_ALLOW_WRITE`）**不进本域契约**：
重放走的永远是**注入的假件**；"闸门关着时一次都不碰机器 + 措辞是'未执行'而不是'试过了但失败'"
由 `internal/checker` 的哨兵单测（`assembly_test.go`）与真机验收 `acceptance/55` 单独钉。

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
import sys
import types

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]  # testdata/golden/<域>/regen.py → deployfix/
sys.path.insert(0, str(ROOT.parent / "python-reference"))   # `_ref`（参考实现已归档）
from _ref import ensure_on_path  # noqa: E402  （找不到会响亮回错，绝不静默）

ensure_on_path()

# ── 参考实现（**逐文件 import**，不许 `import deployfix`）──────────────────────
import yaml as real_yaml  # noqa: E402

from deployfix import checker as M  # noqa: E402
from deployfix.intake import deploy_detect as DD  # noqa: E402
from deployfix.verify import engine as VE  # noqa: E402

# ── 资源表 ───────────────────────────────────────────────────────────────────
# 这一域不需要把资源文件拷到 Go 侧（CI 模板与常量表都是**代码里的字面量**，
# 由 `checker.CITemplate` / `checker.Constants()` 单一事实来源提供）。
RESOURCES: tuple = ()

# ── 记账（`calls`）────────────────────────────────────────────────────────────
CALLS: list = []
FS_FILES: dict = {}
FS_DIRS: set = set()
CLOCK = {"now": 0.0}
PYHOME = str(pathlib.Path.home())

# 逐条用例的假件状态（`injected()` 里按 case 装填）。
RUNS: list = []
HTTP: dict = {}
PORTS: dict = {}
SYSTEMD_RUNNING = {"value": False}
COMPOSE_HEALTHY = {"healthy": True, "bad": []}
PODS: list = []
MATCHED: list = []
HELM = {"ok": True, "lines": []}
YAML_DATA = {"value": None}
YAML_ERROR = {"text": ""}
COMPOSE_FILE = {"value": None}
RESOLVE_COMPOSE = {"value": ["docker", "compose"]}


def rec(op: str, *payload) -> None:
    """`calls` 记账宏：一条调用 = `{op: 参数}`（一个参数）或 `{op: [参数, …]}`（多个）。

    记账口径：**只记调用点真的传了什么**（缺省参数（`_http_ok` 的 `timeout=6.0`、
    `_port_reachable` 的 host/timeout、`safe_dump` 的两个 kwarg）不进 `calls`，
    它们冻在 `checker.Constants()` 里 —— 两处各记一半，不会互相漂移）。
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
    """把用例里的两个占位符换成真值（`<LIVE_HOME>` 固定、`<REAL_HOME>` = 本机真 home）。"""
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

    def read_text(self, encoding="utf-8", errors=None):
        # 只记路径：encoding/errors 是 Python 侧的调用细节，Go 侧没有这两个参数。
        rec("read_text", self._value)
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
class FakeTimeoutExpired(Exception):
    """`subprocess.TimeoutExpired` 的替身（`except` 子句要它**可求值**，见第 211 条）。"""


class FakeSubprocess:
    """假 `checker.subprocess` 模块：只提供被**引用**的名字（`run` 与 `TimeoutExpired`）。"""

    TimeoutExpired = FakeTimeoutExpired

    @staticmethod
    def run(args, **kwargs):
        argv = [str(item) for item in args]
        cwd = kwargs.get("cwd")
        cwd_text = str(cwd) if cwd is not None else None
        rec("run", argv, cwd_text, kwargs.get("timeout"))
        row = RUNS.pop(0) if RUNS else {"rc": 0, "stdout": "", "stderr": ""}
        kind = row.get("raise")
        if kind == "FileNotFoundError":
            raise FileNotFoundError(2, "No such file or directory")
        if kind == "TimeoutExpired":
            raise FakeTimeoutExpired("timed out")
        if kind == "OSError":
            raise OSError("boom")
        return types.SimpleNamespace(returncode=int(row.get("rc") or 0),
                                     stdout=row.get("stdout") or "",
                                     stderr=row.get("stderr") or "")


class FakeYAML:
    """假 `checker.yaml` 模块：`safe_load` 走假件、`safe_dump` **走真 PyYAML**。"""

    YAMLError = real_yaml.YAMLError

    @staticmethod
    def safe_load(text):
        rec("safe_load", text)
        if YAML_ERROR["text"]:
            raise real_yaml.YAMLError(YAML_ERROR["text"])
        return YAML_DATA["value"]

    @staticmethod
    def safe_dump(value, allow_unicode=False, sort_keys=True, **kwargs):
        rec("safe_dump", value)
        return real_yaml.safe_dump(value, allow_unicode=allow_unicode, sort_keys=sort_keys)


def fake_http_ok(port, path, expect=None, timeout=6.0):
    rec("http_ok", port, path, expect)
    key = str(port) + "|" + str(path)
    return int(HTTP.get(key, -1))


def fake_resolve_compose(*, config=None, runner=None):
    rec("resolve_compose")
    return list(RESOLVE_COMPOSE["value"])


def fake_with_file(base, compose_file):
    rec("with_file", base, compose_file)
    out = list(base)
    if compose_file:
        out.extend(["-f", str(compose_file)])
    return out


def fake_find_compose(root):
    rec("find_compose", root)
    value = COMPOSE_FILE["value"]
    return FakePath(value) if value else None


def fake_compose_healthy(status_text):
    rec("compose_healthy", status_text)
    return bool(COMPOSE_HEALTHY["healthy"]), list(COMPOSE_HEALTHY["bad"])


def fake_port_reachable(port, host="127.0.0.1", timeout=3.0):
    rec("port_reachable", port)
    return bool(PORTS.get(str(port), False))


def fake_systemd_running():
    rec("systemd_running")
    return bool(SYSTEMD_RUNNING["value"])


def fake_parse_pod_states(text):
    rec("parse_pod_states", text)
    return [dict(item) for item in PODS]


def fake_match_pods(pods, app):
    rec("match_pods", pods, app)
    return [dict(item) for item in MATCHED]


def fake_verify_helm(health_targets=None):
    rec("verify_helm", health_targets if health_targets is not None else [])
    return bool(HELM["ok"]), list(HELM["lines"])


# 画像假件：**不用真 `ProjectProfile`**（pydantic 会把假 Path 换成真 Path ⇒ 真写盘）。
def fake_profile(case: dict):
    spec = case.get("profile") or {}
    targets = [types.SimpleNamespace(
        compose_service=item.get("compose_service"),
        port=item.get("port"),
        http_path=item.get("http_path"),
        use_healthcheck=bool(item.get("use_healthcheck")),
        service_unit=item.get("service_unit"),
        k8s_app=item.get("k8s_app"),
        k8s_namespace=item.get("k8s_namespace"),
        origin=item.get("origin", ""),
    ) for item in spec.get("health_targets") or []]
    return types.SimpleNamespace(
        root=FakePath(spec.get("root", case.get("root", ""))),
        deploy_method=spec.get("deploy_method", "unknown"),
        local_steps=list(spec.get("local_steps") or []),
        health_targets=targets,
    )


# ── 注入 / 还原 ──────────────────────────────────────────────────────────────
def _snapshot() -> dict:
    """开跑前把**这一域要顶掉的每一个模块级名字**存下来（身份比对用）。

    `M` 那一半是 `checker` 自己的模块属性；`DD` / `VE` 那一半是**函数体内 import**
    的那几个（顶的是**对方模块的属性** —— 第 216 条：顶模块要连包属性一起顶）。
    """
    saved: dict = {}
    _put(saved, "M_subprocess", M.subprocess)
    _put(saved, "M_yaml", M.yaml)
    _put(saved, "M_http_ok", M._http_ok)
    _put(saved, "M_resolve_compose", M.resolve_compose)
    _put(saved, "M_with_file", M.with_file)
    _put(saved, "DD_find_compose", DD.find_compose)
    _put(saved, "VE_compose_healthy", VE._compose_healthy)
    _put(saved, "VE_port_reachable", VE._port_reachable)
    _put(saved, "VE_systemd_running", VE._systemd_running)
    _put(saved, "VE_parse_pod_states", VE._parse_pod_states)
    _put(saved, "VE_match_pods", VE._match_pods)
    _put(saved, "VE_verify_helm", VE.verify_helm)
    return saved


ORIGINALS = _snapshot()


@contextlib.contextmanager
def injected(case: dict):
    global FS_FILES, FS_DIRS, RUNS, HTTP, PORTS, PODS, MATCHED
    saved = _snapshot()
    fs = case.get("fs") or {}
    FS_FILES = {str(k): str(v) for k, v in (fs.get("files") or {}).items()}
    FS_DIRS = {str(item) for item in (fs.get("dirs") or [])}
    RUNS = [dict(item) for item in (case.get("runs") or [])]
    HTTP = {str(k): v for k, v in (case.get("http") or {}).items()}
    PORTS = {str(k): bool(v) for k, v in (case.get("ports") or {}).items()}
    PODS = list(case.get("pods") or [])
    MATCHED = list(case.get("matched") or [])
    SYSTEMD_RUNNING["value"] = bool(case.get("systemd_running"))
    COMPOSE_HEALTHY["healthy"] = bool((case.get("compose_healthy") or {}).get("healthy", True))
    COMPOSE_HEALTHY["bad"] = list((case.get("compose_healthy") or {}).get("bad") or [])
    HELM["ok"] = bool(case.get("helm_ok", True))
    HELM["lines"] = list(case.get("helm_lines") or [])
    YAML_DATA["value"] = case.get("yaml")
    YAML_ERROR["text"] = case.get("yaml_error") or ""
    COMPOSE_FILE["value"] = case.get("compose_file")
    RESOLVE_COMPOSE["value"] = list(case.get("resolve_compose") or ["docker", "compose"])
    M.subprocess = FakeSubprocess
    M.yaml = FakeYAML
    M._http_ok = fake_http_ok
    M.resolve_compose = fake_resolve_compose
    M.with_file = fake_with_file
    DD.find_compose = fake_find_compose
    VE._compose_healthy = fake_compose_healthy
    VE._port_reachable = fake_port_reachable
    VE._systemd_running = fake_systemd_running
    VE._parse_pod_states = fake_parse_pod_states
    VE._match_pods = fake_match_pods
    VE.verify_helm = fake_verify_helm
    try:
        yield
    finally:
        M.subprocess = saved["M_subprocess"]
        M.yaml = saved["M_yaml"]
        M._http_ok = saved["M_http_ok"]
        M.resolve_compose = saved["M_resolve_compose"]
        M.with_file = saved["M_with_file"]
        DD.find_compose = saved["DD_find_compose"]
        VE._compose_healthy = saved["VE_compose_healthy"]
        VE._port_reachable = saved["VE_port_reachable"]
        VE._systemd_running = saved["VE_systemd_running"]
        VE._parse_pod_states = saved["VE_parse_pod_states"]
        VE._match_pods = saved["VE_match_pods"]
        VE.verify_helm = saved["VE_verify_helm"]
        FS_FILES = {}
        FS_DIRS = set()
        RUNS = []
        HTTP = {}
        PORTS = {}
        PODS = []
        MATCHED = []
        CALLS.clear()


def _assert_restored() -> None:
    """收尾自检：注入面必须回到开跑前的**身份**，同域全局也必须清空。

    `subprocess` / `yaml` 这类模块级名字**pytest 自己也会用**，所以这一条是
    **同一次运行里唯一**能把矛头指向泄漏者的警报 —— **不许省，也不许为了让它变绿而放宽**。
    """
    now = _snapshot()
    if set(now) != set(ORIGINALS):
        raise AssertionError("_snapshot 的键集变了："
                             + "、".join(sorted(set(now) ^ set(ORIGINALS))))
    leaked = [name for name, value in ORIGINALS.items() if now[name] is not value]
    for name, value in (("FS_FILES", FS_FILES), ("FS_DIRS", FS_DIRS),
                        ("RUNS", RUNS), ("HTTP", HTTP), ("PORTS", PORTS),
                        ("PODS", PODS), ("MATCHED", MATCHED), ("CALLS", CALLS)):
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
    """常量表：把这一层所有会被用户看见的口径常量逐个列出来（缺一个就是一个漂移入口）。"""
    return {
        "check_file": M.CHECK_FILE,
        "ci_file": str(M.CI_FILE),
        "ci_template": M.CI_TEMPLATE,
        "compose_ps_format": "{{.Service}} {{.Status}}",
        "http_timeout_s": 6.0,
        "markers": {"ok": "✓", "bad": "✗", "hint": "[!]"},
        "run_timeouts": {"compose_ps": 60, "systemctl": 30, "kubectl": 60},
        # 两道闸门名（Go 侧新增的生产闸门；参考实现没有闸门概念 —— 这里冻的是
        # **Go 侧不许改名**：改一个字符就是改用户看到的"未执行（闸门未开：…）"提示）。
        "gates": {"network": "DEPLOYFIX_CHECKER_ALLOW_NETWORK",
                  "write": "DEPLOYFIX_CHECKER_ALLOW_WRITE"},
    }


@_register("init")
def _c_init(case):
    """清单生成：探针**类型与顺序** + `safe_dump` 的逐字节正文。"""
    return {"path": str(M.init_check(fake_profile(case)))}


@_register("ci")
def _c_ci(case):
    """CI 模板落盘：正文 + 落点 + `mkdir` 的两个 flag。"""
    return {"path": str(M.write_ci_workflow(FakePath(case["root"])))}


@_register("run")
def _c_run(case):
    """执行检查：逐条结论行 + 聚合结论（`ok_all` = 逻辑与）。"""
    ok, lines = M.run_check(FakePath(case["root"]))
    return {"ok": bool(ok), "lines": list(lines)}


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
        "note": "由 regen.py 跑参考实现（逐文件：`checker.py` 237 行 + `intake/deploy_detect.py` 的 "
                "`find_compose` + `verify/engine.py` 的六个 helper）生成；"
                "注入面：假 `subprocess`（argv/cwd/整数秒超时进 calls）、假 `_http_ok`、假 `yaml`"
                "（`safe_dump` 走真 PyYAML）、假 `resolve_compose`/`with_file`、假 `find_compose`、"
                "六个假 verify helper、假文件系统（exists/read_text/write_text/mkdir 进 calls）。"
                "**一次真子进程、一次真连接、一次真写盘都没有**。"
                "异常分支只冻类名（掩码成 `<EXC>`）。敏感值已掩码，**不要手改**",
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
