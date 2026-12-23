"""能力表（`capabilities.py`）金标的参考侧生成器。

用法（ext4 沙盒里跑，输出写回 D:）：
  python3 testdata/golden/capabilities/regen.py --out-dir /mnt/d/.new_project/deployfix/testdata/golden/capabilities

**已冻结的三批**：

1. **纯派生**（第一批）：`missing_capabilities`（§2.4 的 `capabilities_missing`：**只放"可行动的
   缺口"** —— `block` / `warn` / k8s 未安装这类 info，按 block → warn → info 排序）与
   `advisory_notes`（非阻断提示）。这两个是**纯函数**：只读 `caps` 字典、不做任何探测，所以
   金标完全由 cases 里的 `caps` 驱动，**不需要注入**。
2. **探测面·容器后端**（第二批，本文件的 `container` 组）：`load_backends` / `_version_of` /
   `_backend_state` / `_compose_state` / `_remote_hint` / `_candidate_note` / `_container_caps`。
3. **探测面·宿主 / Shell / 服务 / 工具链**（第三批，`host` 与 `toolchain` 两组）：`_os_name` /
   `_is_wsl` / `_short_distro` / `_distro` / `_shell` / `_elevation` / `_host` / `_pid1_is_systemd` /
   `_systemd_available` / `_services` / `_cli_present` / `_toolchain_row` / `_toolchain_rows` /
   `_resolve_row`。这一批读的是"这台机器"的**另一个面**：`platform.*`、`shutil.which`、
   `/proc/version`、`/etc/os-release`、`/proc/1/comm`、`/run/systemd/system`、`os.geteuid`、
   `toolchain.resolve` —— 全部注入，并把**每一次读取**（`which` / `read` / `dir` / `platform` /
   `euid` / `resolve`）按发生顺序记进 `calls`。
4. **探测面·LLM / 知识库**（第四批，`llm` 与 `kb` 两组）：`_provider_configured` / `_ollama_url` /
   `_llm` / `_kb_path` / `_kb_cases` / `_vector_deps_available` / `_kb`。这一批的"读机器"是：
   假 `environ`、`os.path.expanduser`（**HOME 是跑测试这台机器的状态**）、`pathlib.Path.is_file` /
   `is_dir`（假文件系统）、**假 `sqlite3`**（`kb.db` 的只读计数：`file:<db>?mode=ro`）、
   `importlib.util.find_spec`（可选向量依赖，**只回答装没装、绝不导入 ONNX**），以及
   **`_probe_ollama`** —— 它是**真网络调用**（httpx 探 `localhost:11434`），金标里必须换掉：
   **绝不允许真连网**（连本机 Ollama 也不行）。每一次读取都进 `calls`
   （`expanduser` / `file` / `dir` / `sqlite` / `find_spec` / `probe_ollama`）。
5. **形态 / 整张能力表 / TTL 缓存**（第五批，`forms` / `capabilities` / `cache` 三组）：
   `_forms`、`build_capabilities`、`_cache_key` / `_CAPS_CACHE` / `invalidate_cache`。
   这一批吃的是前四批的**全部结论**，所以注入面 = 前四批的并集，外加五个"整张表"的注入点：

   - `_container_env_dict()` —— 容器环境就绪度（真实现 `containerenv.probe()` 会**真跑容器探测**）
     → 金标一律注入，**绝不真起容器**；
   - `collect_env()` —— `env=None` 时的环境指纹（真读会把跑金标那台机器冻进契约）；
   - `_run` —— `runner=None` 时的默认 runner（缓存那一路**必须**走它：只有"三个入参都没注入"
     才会读写缓存，见下）；
   - `load_config()` —— `config=None` 时的用户配置（**真读会把本机 `~/.deployfix/config.toml`
     冻进契约**，§10.4 第 48 条那个坑的翻版）→ 没声明 `config_source` 的用例一碰就炸（哨兵）；
   - 自身状态四件套 `_now_iso` / `os.getpid` / `__version__` / `APP_DIR`（它们都会进能力表，
     钉真值会让金标跟着每次 bump 一起红，§10.4 第 46 条）；
   - 外加 `time.monotonic` —— TTL 缓存的**假时钟**（命中 / 过期 / 边界的判据全靠它）。

   **为什么缓存那一路要把三个入参全留空**：参考实现写得很直白 ——
   `injectable = env is not None or runner is not None or toolchains is not None`，为真时
   **一律现算、绝不碰缓存**（原始理由：单测里换了假 Runner 却读到真环境的缓存会错得莫名其妙）。
   所以"能观察到 TTL 行为"的唯一办法是 `env=runner=toolchains=None`，改成替换**模块级**那些
   "读机器"的名字（`C._run` / `C.collect_env` / `C.shutil.which` / `C.sqlite3` / …），
   这就是本文件 `build_injected()` 干的事 —— 一次真探测、一次真连网、一次真读配置都不会发生。

**为什么探测面要"注入 + 记录调用"**：这一层的输出完全由"这台机器此刻什么命令在、返回什么"决定
—— 直接跑会把跑金标那台机器的状态冻进契约（docs §11.2 的教训）。所以：

- 探测执行一律走**假 runner**（按 argv 命中罐头输出；`raise` 条目让参考实现走"探测炸掉"分支），
  真 `subprocess` 一次都不起；
- 环境变量走**假 environ**（`environ.get` 的语义）；
- `shutil.which` 换成**被调用就报错**的哨兵 —— 容器探测这条路径上不该读真机 PATH，
  万一将来有人加了这样的调用，金标会立刻红而不是"悄悄读本机"；
- 每个用例的期望值 = `{"result": 返回值, "calls": 假 runner 记录到的 argv+timeout}`：
  **探测了哪几条命令、按什么顺序**本身也是契约（`_compose_state` 走 `probe_compose` 的候选
  顺序、`_backend_state` 的 version_probe 兜底都在这里被钉住）。

**老规矩（docs §11.1 / §10.4 第 47 条）**：注入必须成对出现 `finally` 还原 —— 同一个 pytest
进程里还会跑别的域的 regen，不还原就把它们一起带偏。

**两条记录在案的"参考实现怪癖"（照抄，不进金标）**：

- `_version_of` 的正则若**有捕获组但该组没参与匹配**（如 `(a)|b` 匹配到 `b`），
  `match.group(1)` 是 `None` → `None.strip()` **抛 AttributeError**。容器后端表里的两条
  `version_re`（`(\\S+)` / `version\\s+(\\S+)`）都不会命中这种形态，所以没进金标
  （Go 侧写成"取不到组 → 空串"并登记为有意差异）。
- `_compose_state` 里"解析器没探到 → 再兜一次 backends 表声明的探针"那一段，用**真表**时
  **永远兜不出成功**（表里每个 spec 的 `compose_probe` 都在 `probe_compose` 的候选清单内，
  同一个 argv 刚失败过 → 再探一次还是失败；金标 `compose_state_nothing_detected` 把这第 8 条
  重复探测也原样记下来了）—— 所以另用一条**合成 spec**（`acro-compose`）把这段"成功分支"的
  解析口径冻住。

**第四批（LLM / 知识库）登记在案的两条"有意差异"**（Go 侧写法不同，但**都不在**金标覆盖的
形态里，改法写在 `internal/capabilities/{llm,kb}.go` 的注释里）：

- `providers` / `api_key` / `kb.path` 这类位置上的 Python `str(x or "")` 走的是**完整 `str()`**
  （非空 list / dict 会给出 `"[1]"` / `"{'a': 1}"`）；Go 侧沿用本包既有的 `pyStr` 标量子集
  （容器类型给空串）。真配置里这些位置永远是字符串（`settings.NormalizeProviders` 保证），
  且 `providers` 非列表时两侧都给空表（逐字符迭代里没有 dict）。
- `_probe_ollama` 的依赖缺失分支（`import httpx` 抛 ImportError → False）与
  `_vector_deps_available` 的"已装/未装"判定都是**注入的**；Go 侧的 `ProbeOllama` 注入点
  直接给布尔，导入探测由 `SpecFinder` 注入 —— 真实网络与真实导入在金标里一次都不发生。
"""
from __future__ import annotations

import argparse
import contextlib
import importlib.util
import json
import pathlib
import sys
import types

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]
sys.path.insert(0, str(ROOT.parent / "python-reference"))   # `_ref`（参考实现已归档）
from _ref import ensure_on_path  # noqa: E402  （找不到会响亮回错，绝不静默）

ensure_on_path()

from deployfix import capabilities as C  # noqa: E402

PROBE_TIMEOUT_S = 8                       # 与 `capabilities.PROBE_TIMEOUT_S` 对齐（记录进 calls）
DEFAULT_PROBE = {"rc": 127, "out": "command not found"}

# 假 runner 能"抛"的异常类型（`_probe` 的 except 列表里的那几种；文案会被原样嵌进结果）。
_EXC_TYPES = {
    "OSError": OSError,
    "RuntimeError": RuntimeError,
    "KeyError": KeyError,
    "ValueError": ValueError,
    "TypeError": TypeError,
}

CALLS: list = []


def jsonable(value):
    if isinstance(value, tuple):
        return [jsonable(item) for item in value]
    if isinstance(value, dict):
        return {str(key): jsonable(item) for key, item in value.items()}
    if isinstance(value, list):
        return [jsonable(item) for item in value]
    return value


# ── 注入面（假 runner / 假 environ / 假 which）───────────────────────────────
def _raise_from(text: str) -> BaseException:
    """`"OSError: boom"` → `OSError("boom")`（`str(exc)` 就是 `boom`，与金标里的文案一致）。"""
    name, _, message = str(text).partition(": ")
    return _EXC_TYPES.get(name, RuntimeError)(message)


def make_runner(case: dict):
    """假 runner：按 argv 命中罐头输出，并**记录每次调用（argv + timeout）**。"""
    table = {tuple(str(a) for a in item["argv"]): item for item in (case.get("probes") or [])}
    default = case.get("probe_default") or DEFAULT_PROBE

    def runner(argv, timeout=PROBE_TIMEOUT_S):
        argv = [str(a) for a in argv]
        CALLS.append({"argv": argv, "timeout": int(timeout)})
        item = table.get(tuple(argv), default)
        if "raise" in item:
            raise _raise_from(item["raise"])
        return int(item.get("rc", 0)), str(item.get("out", ""))

    return runner


def _forbidden_which(name):
    raise AssertionError(f"金标不该读真机 PATH（which({name!r})）—— 探测执行必须全部注入")


@contextlib.contextmanager
def injected():
    """把"读这台机器"的输入换掉，**并在 finally 里还原**（docs §11.1 的规矩）。

    注意 `C.shutil` 就是 `shutil` 模块本身 → 这条哨兵对 `services/compose.py::_run` 同样生效
    （注入 runner 时它本来就不会被走到）。
    """
    saved = C.shutil.which
    C.shutil.which = _forbidden_which
    try:
        yield
    finally:
        C.shutil.which = saved
        CALLS.clear()


def container_case(case: dict) -> dict:
    """跑一条容器探测面用例 → `{"result": ..., "calls": [...]}`。"""
    fn = case["fn"]
    spec = case.get("spec") or {}
    environ = dict(case.get("environ") or {})
    CALLS.clear()
    if fn == "version_of":
        result = C._version_of(spec, case.get("out", ""))
    elif fn == "backend_state":
        result = C._backend_state(spec, make_runner(case))
    elif fn == "compose_state":
        result = C._compose_state(spec, make_runner(case))
    elif fn == "remote_hint":
        result = C._remote_hint(spec, make_runner(case), environ)
    elif fn == "candidate_note":
        result = C._candidate_note(case["key"], spec, case["state"], bool(case["remote_hint"]))
    elif fn == "container_caps":
        container, compose_ok = C._container_caps(make_runner(case), environ)
        result = {"container": container, "compose_ok": compose_ok}
    elif fn == "load_backends":
        result = C.load_backends()
    else:                                     # pragma: no cover - 用例写错就当场炸，别静默
        raise SystemExit(f"未知 fn：{fn}")
    calls = [dict(item) for item in CALLS]
    CALLS.clear()
    return {"result": jsonable(result), "calls": calls}


# ── 注入面（宿主 / Shell / 服务 / 工具链）───────────────────────────────────
#
# 第三批的函数读的是"这台机器"的另一个面：`platform.*`、`shutil.which`、`/proc/version`、
# `/etc/os-release`、`/proc/1/comm`、`/run/systemd/system`、`os.geteuid`、`toolchain.resolve`。
# 全部换成"按用例给答案"的假件，并把**每一次读取**记进 `calls` —— 于是"读了什么、按什么顺序、
# 该短路的地方短路了没有"全进契约：`env_kind` 命中就不该读 `/proc/version`、
# `which("systemctl")` 找不到就不该看 `/run/systemd/system`、`platform.machine()` 只在指纹缺字段时问、
# `allow_elevation = true` 时不该问 `geteuid`。

DEFAULT_PLATFORM = {
    "system": "Linux",
    "machine": "x86_64",
    "release": "6.8.0-45-generic",
    "python_version": "3.11.9",
    "mac_ver": ["10.15.7", ["", "", ""], "x86_64"],
    "win32_ver": ["10", "10.0.19045", "SP0", "Multiprocessor Free"],
}
_PLATFORM_NAMES = ("system", "machine", "release", "python_version", "mac_ver", "win32_ver")
_OMIT = object()
_MISSING = object()


class _FakeFS:
    """假文件系统：只认用例声明的文件与目录，其余读取一律 FileNotFoundError（= 真机没这个文件）。"""

    def __init__(self, case: dict) -> None:
        spec = case.get("fs") or {}
        self.read = {str(k): str(v) for k, v in (spec.get("read") or {}).items()}
        self.dirs = {str(d) for d in (spec.get("dirs") or [])}
        self.files = {str(f) for f in (spec.get("files") or [])}

    def read_text(self, path, encoding=None, errors=None) -> str:
        key = str(path)
        CALLS.append({"read": key})
        if key in self.read:
            return self.read[key]
        raise FileNotFoundError(2, "No such file or directory", key)

    def is_dir(self, path) -> bool:
        key = str(path)
        CALLS.append({"dir": key})
        return key in self.dirs

    def is_file(self, path) -> bool:
        key = str(path)
        CALLS.append({"file": key})
        return key in self.files


def _make_env(case: dict):
    """`env`：缺省 / null = 参考实现的 `env=None`；`env_as` 选 dict 还是对象（两种形态都要覆盖）。

    dict 与 `SimpleNamespace` 在参考实现里的取值路径不同（`_attr` 的 `.get` vs `getattr`、
    `_probed_flag` 的 `in` vs `hasattr`），但语义等价 —— 两条路都冻。
    """
    if "env" not in case or case["env"] is None:
        return None
    raw = case["env"]
    if case.get("env_as") == "dict":
        return {str(k): v for k, v in raw.items()}
    return types.SimpleNamespace(**raw)


def _make_object(attrs: dict):
    return types.SimpleNamespace(**attrs)


def _plan_value(case: dict, value):
    return _make_object(value) if case.get("plan_as") == "obj" else value


def make_resolver(case: dict):
    """假 `toolchain.resolve`：按 key 给 Plan / None / 抛异常，并记录 `(key, root, config)`。"""
    plans = case.get("plans") or {}
    default = case.get("plan", _OMIT)
    raises = case.get("raises") or {}

    def resolver(key, root, config):
        CALLS.append({"resolve": [str(key), None, jsonable(config)]})
        if str(key) in raises:
            raise _raise_from(raises[str(key)])
        if str(key) in plans:
            return _plan_value(case, plans[str(key)])
        if default is not _OMIT:
            return _plan_value(case, default)
        return None

    return resolver


@contextlib.contextmanager
def host_injected(case: dict):
    """把第三批"读机器"的输入全换掉，**finally 里逐项还原**（docs §11.1 / §10.4 第 47 条）。"""
    fs = _FakeFS(case)
    plat = dict(DEFAULT_PLATFORM)
    plat.update(case.get("platform") or {})
    which_table = {str(k): str(v) for k, v in (case.get("which") or {}).items()}
    euid = case.get("euid", 1000)
    resolver = make_resolver(case)
    saved = {
        "which": C.shutil.which,
        "resolve": C.resolve,
        "read_text": pathlib.Path.read_text,
        "is_dir": pathlib.Path.is_dir,
        "platform": {name: getattr(C.platform, name) for name in _PLATFORM_NAMES},
        "euid": getattr(C.os, "geteuid", _MISSING),
    }

    def fake_which(name):
        CALLS.append({"which": str(name)})
        return which_table.get(str(name))

    def fake_read_text(self, encoding=None, errors=None):
        # 例外：容器后端表（`BACKENDS_FILE`）**不是"这台机器"的状态**，而是仓库里的一份数据文件
        # —— Go 侧读的是它的 embed 副本，所以这里真读、且**不进 calls**（否则会把沙盒的绝对路径
        # 冻进契约，而且假文件系统会让 `load_backends()` 返回空表、容器探测整段消失）。
        if pathlib.Path(self) == C.BACKENDS_FILE:
            return saved["read_text"](self, encoding=encoding, errors=errors)
        return fs.read_text(str(self))

    def fake_is_dir(self):
        return fs.is_dir(str(self))

    def platform_fn(name):
        def call():
            CALLS.append({"platform": name})
            return plat[name]
        return call

    def fake_euid():
        CALLS.append({"euid": True})
        return int(euid)

    C.shutil.which = fake_which
    C.resolve = resolver
    pathlib.Path.read_text = fake_read_text
    pathlib.Path.is_dir = fake_is_dir
    for name in _PLATFORM_NAMES:
        setattr(C.platform, name, platform_fn(name))
    if euid == "absent":
        if saved["euid"] is not _MISSING:            # 模拟 Windows：本机没有 geteuid
            del C.os.geteuid
    else:
        C.os.geteuid = fake_euid
    try:
        yield
    finally:
        C.shutil.which = saved["which"]
        C.resolve = saved["resolve"]
        pathlib.Path.read_text = saved["read_text"]
        pathlib.Path.is_dir = saved["is_dir"]
        for name, func in saved["platform"].items():
            setattr(C.platform, name, func)
        if saved["euid"] is _MISSING:
            with contextlib.suppress(AttributeError):
                del C.os.geteuid
        else:
            C.os.geteuid = saved["euid"]
        CALLS.clear()


def host_case(case: dict) -> dict:
    """跑一条宿主 / Shell / 服务用例 → `{"result": ..., "calls": [...]}`。"""
    fn = case["fn"]
    environ = {str(k): str(v) for k, v in (case.get("environ") or {}).items()}
    config = case.get("config")
    env = _make_env(case)
    CALLS.clear()
    with host_injected(case):
        if fn == "os_name":
            result = C._os_name(env)
        elif fn == "is_wsl":
            result = C._is_wsl(env, environ)
        elif fn == "short_distro":
            result = C._short_distro(case.get("out", ""))
        elif fn == "distro":
            result = C._distro(env, case["os_name"])
        elif fn == "shell":
            result = C._shell(environ, case["os_name"])
        elif fn == "elevation":
            result = C._elevation(config, environ)
        elif fn == "host":
            result = C._host(env, environ, config)
        elif fn == "pid1_is_systemd":
            result = C._pid1_is_systemd()
        elif fn == "systemd_available":
            result = C._systemd_available()
        elif fn == "services":
            result = C._services(env, case["os_name"])
        elif fn == "cli_present":
            result = C._cli_present(env, case["name"])
        else:                                     # pragma: no cover - 用例写错就当场炸，别静默
            raise SystemExit(f"未知 fn：{fn}")
        calls = jsonable([dict(item) for item in CALLS])
    CALLS.clear()
    return {"result": jsonable(result), "calls": calls}


def toolchain_case(case: dict) -> dict:
    """跑一条工具链用例 → `{"result": ..., "calls": [...]}`。

    `config` 统一按 `or {}` 归一：参考实现只会把**真配置 dict**交给 `resolve`，
    而 `null` 与 `{}` 在 `_resolve_row` 里走的是同一条路（都原样转发）。
    """
    fn = case["fn"]
    config = case.get("config") or {}
    CALLS.clear()
    with host_injected(case):
        if fn == "toolchain_row":
            if "raw" in case:
                value = case["raw"]
            elif "attrs" in case:
                value = _make_object(case["attrs"])
            else:
                value = case.get("value")
            result = C._toolchain_row(str(case.get("key", "maven")), value)
        elif fn == "resolve_row":
            result = C._resolve_row(case["key"], config)
        elif fn == "toolchain_rows":
            result = C._toolchain_rows(config, case.get("toolchains"))
        else:                                     # pragma: no cover - 用例写错就当场炸，别静默
            raise SystemExit(f"未知 fn：{fn}")
        calls = jsonable([dict(item) for item in CALLS])
    CALLS.clear()
    return {"result": jsonable(result), "calls": calls}


# ── 注入面（LLM / 知识库）────────────────────────────────────────────────────
#
# 第四批"读机器"的面：假 `environ`、`os.path.expanduser`（HOME 属于跑测试这台机器）、
# `pathlib.Path.is_file` / `is_dir`（假文件系统）、假 `sqlite3`（kb.db 的**只读**计数连接）、
# `importlib.util.find_spec`（可选向量依赖：只回答"装没装"）、以及 **`_probe_ollama`**。
#
# **`_probe_ollama` 必须换掉**：参考实现里它是 `httpx.get("http://localhost:11434/v1/models")`
# —— 是**真网络调用**。金标里绝不许出现真连接（连本机 Ollama 也不行：跑金标那台机器上
# 有没有 Ollama 会直接改变契约）。所以这里换成"按用例给答案"的假函数，并把入参记进 calls。

HOME_DIR = "/home/tester"          # 假 expanduser 的家目录（机器无关的具体值）


def fake_expanduser(raw) -> str:
    """`os.path.expanduser` 的替身：只处理 `~` / `~/…`（其余原样透传），入参记进 calls。"""
    CALLS.append({"expanduser": str(raw)})
    text = str(raw)
    if text == "~":
        return HOME_DIR
    if text.startswith("~/"):
        return HOME_DIR + text[1:]
    return text


class _KBSqliteError(Exception):
    """假 sqlite3 的 `Error`（`_kb_cases` 的两条 `except sqlite3.Error` 认的就是它）。"""


class _FakeCursor:
    def __init__(self, owner: _FakeSQLite) -> None:
        self._owner = owner

    def fetchone(self):
        return self._owner.row


class _FakeConn:
    def __init__(self, owner: _FakeSQLite) -> None:
        self._owner = owner

    def execute(self, sql, *args, **kwargs):
        CALLS.append({"sqlite": "execute", "sql": str(sql)})
        if self._owner.execute_raise:
            raise _KBSqliteError("execute boom")
        return _FakeCursor(self._owner)

    def close(self) -> None:
        CALLS.append({"sqlite": "close"})


class _FakeSQLite:
    """假 `sqlite3` 模块：只实现 `_kb_cases` 用到的 `connect` 与 `Error`。

    三条路径因此都能冻住：连接失败（连 close 都不该有）、执行失败（**finally 里仍要 close**）、
    以及正常拿到一行 / 拿到 `None`（`fetchone()` 返回 None → 0，**不是** `int(None)`）。
    """

    Error = _KBSqliteError

    def __init__(self, case: dict) -> None:
        spec = case.get("sqlite") or {}
        self.connect_raise = bool(spec.get("connect_raise"))
        self.execute_raise = bool(spec.get("execute_raise"))
        self.row = spec.get("row")             # None = fetchone() 返回 None

    def connect(self, dsn, uri=False, **kwargs):
        CALLS.append({"sqlite": "connect", "dsn": str(dsn), "uri": bool(uri)})
        if self.connect_raise:
            raise _KBSqliteError("connect boom")
        return _FakeConn(self)


@contextlib.contextmanager
def llm_injected(case: dict):
    """把 `_probe_ollama` 换成假件（**真网络调用绝不出现在金标里**），finally 还原。"""
    saved = C._probe_ollama
    answer = bool(case.get("local_ollama", False))

    def fake_probe_ollama(base_url, timeout=C.OLLAMA_TIMEOUT_S):
        CALLS.append({"probe_ollama": [str(base_url), float(timeout)]})
        return answer

    C._probe_ollama = fake_probe_ollama
    try:
        yield
    finally:
        C._probe_ollama = saved
        CALLS.clear()


@contextlib.contextmanager
def kb_injected(case: dict):
    """把知识库探测这一面全换掉，**finally 里逐项还原**（§11.1 / §10.4 第 47 条）。"""
    fs = _FakeFS(case)
    available = case.get("find_spec") or {}
    saved = {
        "is_file": pathlib.Path.is_file,
        "is_dir": pathlib.Path.is_dir,
        "expanduser": C.os.path.expanduser,
        "sqlite3": C.sqlite3,
        "find_spec": importlib.util.find_spec,
    }

    def fake_is_file(self):
        return fs.is_file(str(self))

    def fake_is_dir(self):
        return fs.is_dir(str(self))

    def fake_find_spec(name, package=None):
        CALLS.append({"find_spec": str(name)})
        return object() if available.get(str(name), False) else None

    pathlib.Path.is_file = fake_is_file
    pathlib.Path.is_dir = fake_is_dir
    C.os.path.expanduser = fake_expanduser
    C.sqlite3 = _FakeSQLite(case)
    importlib.util.find_spec = fake_find_spec
    try:
        yield
    finally:
        pathlib.Path.is_file = saved["is_file"]
        pathlib.Path.is_dir = saved["is_dir"]
        C.os.path.expanduser = saved["expanduser"]
        C.sqlite3 = saved["sqlite3"]
        importlib.util.find_spec = saved["find_spec"]
        CALLS.clear()


def llm_case(case: dict) -> dict:
    """跑一条 LLM 用例 → `{"result": ..., "calls": [...]}`。"""
    fn = case["fn"]
    environ = {str(k): str(v) for k, v in (case.get("environ") or {}).items()}
    config = case.get("config") or {}
    CALLS.clear()
    with llm_injected(case):
        if fn == "provider_configured":
            result = C._provider_configured(case["provider"], environ, case["name"])
        elif fn == "ollama_url":
            result = C._ollama_url(case.get("providers") or [])
        elif fn == "llm":
            result = C._llm(config, environ)
        else:                                     # pragma: no cover - 用例写错就当场炸，别静默
            raise SystemExit(f"未知 fn：{fn}")
        calls = jsonable([dict(item) for item in CALLS])
    CALLS.clear()
    return {"result": jsonable(result), "calls": calls}


def kb_case(case: dict) -> dict:
    """跑一条知识库用例 → `{"result": ..., "calls": [...]}`。

    `kb_path` 的返回值是 `Path`，序列化成 `str(path)`（= 参考实现真正拿去拼 `chroma` / `kb.db`
    的那串文本）；`kb_cases` 的入参路径按用例写死（`Path(...)` 的词法归一是它自己的事）。
    """
    fn = case["fn"]
    config = case.get("config") or {}
    CALLS.clear()
    with kb_injected(case):
        if fn == "kb_path":
            result = str(C._kb_path(config))
        elif fn == "kb_cases":
            result = C._kb_cases(pathlib.Path(case["path"]))
        elif fn == "vector_deps":
            result = C._vector_deps_available()
        elif fn == "kb":
            result = C._kb(config)
        else:                                     # pragma: no cover - 用例写错就当场炸，别静默
            raise SystemExit(f"未知 fn：{fn}")
        calls = jsonable([dict(item) for item in CALLS])
    CALLS.clear()
    return {"result": jsonable(result), "calls": calls}


# ── 注入面（形态 / 整张能力表 / TTL 缓存）────────────────────────────────────
#
# 第五批：`_forms` / `build_capabilities` / `_cache_key`。前四批的注入面在这里**并集**使用
# （host + llm + kb 三层上下文一起进），另外补上"整张表"才需要的四个注入点：
#
#   * `C._container_env_dict` —— 容器环境就绪度（真实现会真跑容器探测）；
#   * `C.collect_env` —— `env=None` 时的环境指纹；
#   * `C._run` —— `runner=None` 时的默认 runner；
#   * `C.load_config` —— `config=None` 时的用户配置（哨兵：没声明 `config_source` 就炸）；
#   * **`C.os.environ`** —— `build_capabilities` 里 `environ = os.environ` 是**真读本机环境**的
#     （`shell` / `key_env` / `DOCKER_HOST` / `WSL_DISTRO_NAME` 都会跟着变），所以整份换掉；
#   * `C._now_iso` / `C.os.getpid` / `C.__version__` / `C.APP_DIR` —— 进能力表的"自身状态"；
#   * `C.time.monotonic` —— TTL 缓存的假时钟（reads 也进 calls）。

FAKE_PID = 4242
FAKE_VERSION = "9.9.9"                    # 钉真版本号会让金标跟着每次 bump 一起红
FAKE_HOME = "/opt/deployfix"
DEFAULT_NOW = "2026-01-02T03:04:05Z"
DEFAULT_MONOTONIC = 100.0


@contextlib.contextmanager
def build_injected(case: dict):
    """整张能力表 / 缓存这一批的全部注入，**finally 里逐项还原**（§11.1 / §10.4 第 47 条）。"""
    now_seq = [str(item) for item in (case.get("now") or [DEFAULT_NOW])]
    mono_seq = [float(item) for item in (case.get("monotonic") or [DEFAULT_MONOTONIC])]
    cursor = {"now": 0, "mono": 0}
    environ = {str(key): str(value) for key, value in (case.get("environ") or {}).items()}
    saved = {
        "now_iso": C._now_iso,
        "monotonic": C.time.monotonic,
        "getpid": C.os.getpid,
        "version": C.__version__,
        "app_dir": C.APP_DIR,
        "collect_env": C.collect_env,
        "container_env": C._container_env_dict,
        "run": C._run,
        "load_config": C.load_config,
        "started_at": C._STARTED_AT,
        "environ": C.os.environ,
    }

    def fake_now() -> str:
        value = now_seq[min(cursor["now"], len(now_seq) - 1)]
        cursor["now"] += 1
        CALLS.append({"now_iso": value})          # "读了几次时钟"也是契约
        return value

    def fake_monotonic() -> float:
        value = mono_seq[min(cursor["mono"], len(mono_seq) - 1)]
        cursor["mono"] += 1
        CALLS.append({"monotonic": value})
        return value

    def fake_getpid() -> int:
        return int(case.get("pid", FAKE_PID))

    def fake_collect_env():
        """`collect_env()` 的替身：用例给了 `collect_env` 就用它，否则等同 `env` 参数那套。"""
        source = case.get("collect_env", _MISSING)
        if source is _MISSING:
            return _make_env(case)
        if source is None:
            return None
        if case.get("env_as") == "dict":
            return {str(key): value for key, value in source.items()}
        return types.SimpleNamespace(**source)

    def fake_container_env():
        return case.get("container_env") or {}

    def fake_load_config():
        CALLS.append({"load_config": True})       # 每次 build 都读一次配置（**缓存命中也要读**）
        if "config_source" not in case:
            raise AssertionError("金标不该读真用户配置（config=None 时必须注入 config_source）")
        if case["config_source"] == "raise":
            raise C.ConfigError("配置坏了")
        return case["config_source"]

    C._now_iso = fake_now
    C.time.monotonic = fake_monotonic
    C.os.getpid = fake_getpid
    C.__version__ = str(case.get("version", FAKE_VERSION))
    C.APP_DIR = pathlib.Path(str(case.get("home", FAKE_HOME)))
    C.collect_env = fake_collect_env
    C._container_env_dict = fake_container_env
    C._run = make_runner(case)
    C.load_config = fake_load_config
    C._STARTED_AT = case.get("started_at_global")   # 缺省 None = "进程内首次调用"
    C.os.environ = environ                          # `environ = os.environ` 也必须是注入的
    C._CAPS_CACHE.clear()
    try:
        with host_injected(case), llm_injected(case), kb_injected(case):
            yield
    finally:
        C._now_iso = saved["now_iso"]
        C.time.monotonic = saved["monotonic"]
        C.os.getpid = saved["getpid"]
        C.__version__ = saved["version"]
        C.APP_DIR = saved["app_dir"]
        C.collect_env = saved["collect_env"]
        C._container_env_dict = saved["container_env"]
        C._run = saved["run"]
        C.load_config = saved["load_config"]
        C._STARTED_AT = saved["started_at"]
        C.os.environ = saved["environ"]
        C._CAPS_CACHE.clear()


def forms_case(case: dict) -> dict:
    """跑一条形态用例 → `{"result": ..., "calls": [...]}`。

    `_forms` 本身是纯函数，但它内部的 `_cli_present(env, "helm"/"kubectl")` 会读指纹与 PATH
    —— 所以照样要 host 那套注入，并且"该短路的地方短路了没有"（指纹里探过就不查 PATH）
    由 `calls` 钉住。
    """
    CALLS.clear()
    with host_injected(case):
        result = C._forms(_make_env(case), str(case["os_name"]), bool(case.get("is_wsl", False)),
                          case.get("container") or {}, bool(case.get("compose_ok", False)),
                          case.get("services") or {}, case.get("toolchains") or {})
        calls = jsonable([dict(item) for item in CALLS])
    CALLS.clear()
    return {"result": jsonable(result), "calls": calls}


def build_case(case: dict) -> dict:
    """跑一条整张能力表 / 缓存用例 → `{"result": ..., "calls": [...]}`。

    三种 `fn`：

    - `build`：`build_capabilities(config, env=…, runner=…, toolchains=…)` —— 三个入参都注入，
      于是**现算、不碰缓存**（`from_cache` 恒 false、时钟只读两次：started_at 与 generated_at）；
    - `script`：`env=runner=toolchains=None` + 模块级假件 → **缓存路径**，`steps` 里依次
      `build`（可逐步覆盖 `config` / `ttl_s` / `use_cache` / `started_at`）与 `invalidate`；
    - `cache_key`：`_cache_key(config)` 的逐字文本（**纯函数**，一次机器读取都没有）。
    """
    fn = case.get("fn", "build")
    CALLS.clear()
    with build_injected(case):
        if fn == "build":
            result = C.build_capabilities(
                case.get("config"),
                env=_make_env(case),
                runner=make_runner(case),
                toolchains=case.get("toolchains"),
                started_at=case.get("started_at"),
                use_cache=bool(case.get("use_cache", True)),
                ttl_s=case.get("ttl_s"),
            )
        elif fn == "script":
            result = []
            for step in case["steps"]:
                over = {**case, **step}
                if step.get("op", "build") == "invalidate":
                    C.invalidate_cache()
                    CALLS.append({"invalidate_cache": True})
                    result.append(None)
                    continue
                result.append(C.build_capabilities(
                    over.get("config"),
                    env=None, runner=None, toolchains=None,
                    started_at=over.get("started_at"),
                    use_cache=bool(over.get("use_cache", True)),
                    ttl_s=over.get("ttl_s"),
                ))
        elif fn == "cache_key":
            result = C._cache_key(case.get("config") or {})
        else:                                     # pragma: no cover - 用例写错就当场炸，别静默
            raise SystemExit(f"未知 fn：{fn}")
        calls = jsonable([dict(item) for item in CALLS])
    CALLS.clear()
    return {"result": jsonable(result), "calls": calls}


def build(cases: dict) -> dict:
    out: dict = {}
    out["constants"] = {"SEV_RANK": dict(C._SEV_RANK)}
    out["missing"] = {case["id"]: jsonable(C.missing_capabilities(case.get("caps") or {}))
                      for case in cases["missing_cases"]}
    out["advisories"] = {case["id"]: jsonable(C.advisory_notes(case.get("caps") or {}))
                         for case in cases["advisory_cases"]}
    with injected():
        out["container"] = {case["id"]: container_case(case)
                            for case in cases["container_cases"]}
    out["host"] = {case["id"]: host_case(case) for case in cases["host_cases"]}
    out["toolchain"] = {case["id"]: toolchain_case(case) for case in cases["toolchain_cases"]}
    out["llm"] = {case["id"]: llm_case(case) for case in cases["llm_cases"]}
    out["kb"] = {case["id"]: kb_case(case) for case in cases["kb_cases"]}
    out["forms"] = {case["id"]: forms_case(case) for case in cases["forms_cases"]}
    out["capabilities"] = {case["id"]: build_case(case) for case in cases["capabilities_cases"]}
    out["cache"] = {case["id"]: build_case(case) for case in cases["cache_cases"]}
    return {"note": "由 regen.py 跑参考实现生成（纯派生函数只读 caps；探测面的 runner / environ / "
                    "which / 文件系统 / platform / geteuid / resolve / expanduser / sqlite / "
                    "find_spec / probe_ollama 全是注入的，**不读本机状态、不连网**；"
                    "第五批（形态 / 整张表 / 缓存）另外注入 container_env / 时钟 / 自身版本 / "
                    "家目录 / 用户配置 —— **不起容器、不读真配置**），"
                    "**不要手改**", **out}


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
    print("已写 expected.json：" + "、".join(
        f"{key} {len(expected[key])}"
        for key in ("missing", "advisories", "container", "host", "toolchain", "llm", "kb",
                    "forms", "capabilities", "cache")))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
