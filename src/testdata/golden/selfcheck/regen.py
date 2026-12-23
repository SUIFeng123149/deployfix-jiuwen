r"""`preflight/selfcheck.py`（923 行）金标的参考侧生成器。

用法（ext4 沙盒里跑，输出写回 D:）：

    python3 testdata/golden/selfcheck/regen.py --out-dir /mnt/d/.new_project/deployfix/testdata/golden/selfcheck

Go 侧对位的包是 `internal/selfcheck`。

**这一层冻的是什么** —— 部署前自检的**三态结论**与**自动修复的每一条动作**：

| 结论 | 判据（逐字照抄参考实现） |
|---|---|
| `block` | Windows 原生 + 需要 Linux 容器但本机 Docker 是 Windows 容器模式 / Docker Desktop 或 WSL 缺失 / 找不到 docker 命令 / 守护进程不可达且没修好 / compose 必需却不可用 / 端口被占且改写失败 / 内存或磁盘不足 / 镜像拉取（部分或全部）失败 / 工具链（含 JDK）装不上 / LLM 无可用密钥且本地兜底不就绪 |
| `warn` | 「自动」模式下降级本地直跑 / 容器类型未探到 / compose 非必需却不可用 / 端口被占（未自动改）/ 镜像未拉（自动拉取关着）/ 工具链缺但没到阻断 / 代理会干扰 / 工程在 `/mnt/` 挂载上 |
| `ok` | 通过，或**已被自动修复**（`Check.fixed=True` 的那些） |

自动修复的四个动作（**本机事故的原型，生产侧各自挂闸门**）：
**起 Docker Desktop**（含等待窗口的轮询次数）/ **拉镜像**（候选源逐个独立超时 + NO_PROXY 重试）/
**改 compose 宿主端口**（先备份 `.bak` + 同步 `.deployfix-scaffold.json`）/ **CRLF → LF**。

**注入面**（每一条都是"读机器 / 写机器 / 起子进程 / 出网 / 读时钟"）：

| 参考实现里的名字 | 换成 |
|---|---|
| `selfcheck.subprocess.run` | 假子进程（argv + 超时 + env + stream **逐字进 `calls`**；可声明超时/ENOENT） |
| `selfcheck.os.environ` | 假环境（**含一条把真 home 喂进去的用例**） |
| `selfcheck.shutil.which` | 假 which |
| `selfcheck.time.time` / `time.sleep` | **假时钟**（等待窗口的轮询次数由此进契约） |
| `selfcheck.sys.platform` | 假平台 |
| `selfcheck.Path` | 假文件系统（读**写**两面 + `rglob` + `exists`；枚举顺序由参考实现自己的 `sorted()` 收口） |
| `httpx.get`（`_probe_ollama` 里 `import httpx`） | 假 HTTP（完整 URL + 超时 + `trust_env` 进 `calls`） |
| `container_env.probe` / `launch_desktop` | 假件（**一次真子进程都不起**） |
| `services.compose.probe_compose` / `compose_reason` | 假件 |
| `intake.deploy_detect.detect_local_kind` | 假件 |
| `toolchain.get_spec` / `resolve` / `java_plan` / `install` / `prepare_container_shim` | 假件（**真出网下载 / 真解包 / 真写盘都不发生**） |

**一次真子进程、一次真连接、一次真写盘、一次真下载都没有。**
纯函数（`re` / `decode_output` / `yaml.safe_load` / `toolchain.NEED_MAP` / `auto_install_enabled` /
`_PLACEHOLDER_KEYS` / `META_NAME`）**用真实现** —— 它们不读机器，而且"复用已迁的那一份"正是判据。

**生产闸门不进本域契约**：生产原语（子进程 / 出网 / 写盘 / 工具链安装）各自挂闸门（默认关着），
金标重放走的永远是**注入的假件**；"闸门关着时一次都不碰机器 + 措辞是'没做'而不是'修不好'"
由 `internal/selfcheck` 的哨兵单测与真机验收单独钉。
"""
from __future__ import annotations

import argparse
import contextlib
import json
import pathlib
import subprocess as _subprocess_mod
import sys
import types

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]
sys.path.insert(0, str(ROOT.parent / "python-reference"))   # `_ref`（参考实现已归档）
from _ref import ensure_on_path  # noqa: E402  （找不到会响亮回错，绝不静默）

ensure_on_path()

from deployfix import container_env as CE  # noqa: E402
from deployfix import toolchain as TC  # noqa: E402
from deployfix.intake import deploy_detect as DD  # noqa: E402
from deployfix.preflight import selfcheck as SC  # noqa: E402
from deployfix.services import compose as CP  # noqa: E402

CALLS: list = []
WHICH: dict = {}
ENVIRON: dict = {}
PLATFORM = "linux"
FS_FILES: dict = {}
FS_DIRS: set = set()
FS_GLOB: dict = {}
FS_UNREADABLE: set = set()
FS_UNWRITABLE: set = set()
RUNS: dict = {}
RUN_RAISE: dict = {}
RUN_SEQ: dict = {}
RUN_SEEN: dict = {}
HTTPX: dict = {}
HTTPX_RAISE = ""
CENV: dict = {}
LAUNCH: dict = {}
COMPOSE_PROBE: dict = {}
COMPOSE_REASON = ""
KIND = "unknown"
SPECS: dict = {}
RESOLVES: dict = {}
JAVA_PLAN: dict = {}
JAVA_PLAN_RAISE = ""
SUPPORTED: dict = {}
INSTALL: dict = {}
SHIM: dict = {}
CLOCK = {"now": 0.0}
PROGRESS: list = []


# ── 通用小工具 ──────────────────────────────────────────────────────────────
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


def parts(value) -> str:
    """用例里的长文本用 `[[字符, 次数], ...]` 表达。"""
    if isinstance(value, list):
        return "".join(str(item[0]) * int(item[1]) for item in value)
    return str(value)


def _mask(text, home: str) -> str:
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
    if isinstance(value, str):
        return value.replace("<LIVE_HOME>", home)
    if isinstance(value, dict):
        return {live_expand(key, home): live_expand(item, home) for key, item in value.items()}
    if isinstance(value, list):
        return [live_expand(item, home) for item in value]
    return value


def _live_sensitive() -> list:
    out = [str(pathlib.Path.home())]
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
    """**显式 put**：键名撞车当场抛（§10.4 第 131 条 —— 字典静默去重会让自检器失明）。"""
    if key in table:
        raise AssertionError(f"_snapshot 键名撞车：{key}")
    table[key] = value


# ── 假文件系统 ──────────────────────────────────────────────────────────────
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

    def with_name(self, name):
        head = self._value.rsplit("/", 1)[0] if "/" in self._value else ""
        return FakePath(head + "/" + str(name) if head else str(name))

    def is_file(self):
        CALLS.append({"is_file": self._value})
        return self._value in FS_FILES

    def exists(self):
        CALLS.append({"exists": self._value})
        return self._value in FS_FILES or self._value in FS_DIRS

    def read_text(self, encoding="utf-8", errors=None):
        # 只记路径：编码/errors 是 Python 侧的调用细节（`errors="ignore"` 的口径已在
        # 包文件头登记为有意差异），Go 侧的 `FS.ReadText` 没有这两个参数。
        CALLS.append({"read_text": self._value})
        return self._read()

    def read_bytes(self):
        CALLS.append({"read_bytes": self._value})
        return self._read().encode("utf-8")

    def _read(self):
        if self._value in FS_UNREADABLE or self._value not in FS_FILES:
            raise OSError(2, "No such file or directory")
        return FS_FILES[self._value]

    def write_text(self, text, encoding="utf-8", newline=None):
        CALLS.append({"write_text": [self._value, str(text)]})
        self._write(str(text))

    def write_bytes(self, data):
        text = data.decode("utf-8", "replace") if isinstance(data, bytes) else str(data)
        CALLS.append({"write_bytes": [self._value, text]})
        self._write(text)

    def _write(self, text):
        if self._value in FS_UNWRITABLE:
            raise OSError(13, "Permission denied")
        FS_FILES[self._value] = text

    def rglob(self, pattern):
        CALLS.append({"rglob": [self._value, str(pattern)]})
        return [FakePath(item) for item in FS_GLOB.get(self._value, [])]


# ── 假子进程（`subprocess.run`）────────────────────────────────────────────
class _Completed:
    def __init__(self, rc, out, err):
        self.returncode = rc
        self.stdout = out
        self.stderr = err


def _key(argv) -> str:
    return " ".join(str(item) for item in argv)


def fake_subprocess_run(args, **kwargs):
    argv = [str(item) for item in args]
    stream = not bool(kwargs.get("capture_output"))
    env = kwargs.get("env")
    CALLS.append({"run": argv, "timeout": kwargs.get("timeout"),
                  "env": None if env is None else {str(k): str(v) for k, v in env.items()},
                  "stream": stream})
    kind = RUN_RAISE.get(_key(argv))
    if kind == "timeout":
        raise _subprocess_mod.TimeoutExpired(cmd=argv, timeout=kwargs.get("timeout"))
    if kind == "notfound":
        raise FileNotFoundError(2, "No such file or directory")
    if kind == "oserror":
        raise OSError(13, "Permission denied")
    seq = RUN_SEQ.get(_key(argv))
    if seq:
        index = RUN_SEEN.get(_key(argv), 0)
        RUN_SEEN[_key(argv)] = index + 1
        if index >= len(seq):
            index = len(seq) - 1
        spec = seq[index]
    else:
        spec = RUNS.get(_key(argv)) or {"rc": 0, "stdout": "", "stderr": ""}
    return _Completed(int(spec.get("rc") or 0), str(spec.get("stdout") or "").encode("utf-8"),
                      str(spec.get("stderr") or "").encode("utf-8"))


# ── 假 HTTP（httpx）────────────────────────────────────────────────────────
class _FakeResponse:
    def __init__(self, status, text):
        self.status_code = status
        self.text = text


def fake_httpx_get(url, timeout=None, trust_env=None, **kwargs):
    CALLS.append({"httpx_get": [str(url), None if timeout is None else float(timeout),
                                trust_env]})
    if HTTPX_RAISE:
        raise OSError("探测失败")
    return _FakeResponse(int(HTTPX.get("status") or 200), str(HTTPX.get("text") or ""))


# ── 假容器环境 / compose / 工具链 ───────────────────────────────────────────
class FakeContainerEnv:
    _FIELDS = ("platform", "in_wsl", "state", "headline", "detail", "steps", "actions",
               "docker_cli", "docker_path", "daemon_ok", "ostype", "server_version",
               "desktop_installed", "desktop_path", "wsl_available", "wsl_detail")

    def __init__(self, **kwargs):
        for name in self._FIELDS:
            setattr(self, name, kwargs.get(name, "" if name != "in_wsl" else False))
        self.steps = list(kwargs.get("steps") or [])
        self.actions = list(kwargs.get("actions") or [])
        self.docker_cli = bool(kwargs.get("docker_cli"))
        self.daemon_ok = bool(kwargs.get("daemon_ok"))
        self.desktop_installed = bool(kwargs.get("desktop_installed"))
        self.wsl_available = bool(kwargs.get("wsl_available"))

    @property
    def ready(self):
        return self.state == CE.READY


def fake_probe(runner=None, force=False, use_cache=True):
    CALLS.append({"container_probe": True})
    return FakeContainerEnv(**CENV)


def fake_launch_desktop(env=None, run=None, probe_env=None):
    CALLS.append({"launch_desktop": True,
                  "desktop_path": str(getattr(env, "desktop_path", "") or "")})
    if LAUNCH.get("raise"):
        raise OSError("启动失败")
    return bool(LAUNCH.get("started")), str(LAUNCH.get("why") or "")


class FakeComposeProbe:
    def __init__(self, cmd, label, version, detected):
        self.cmd = list(cmd)
        self.label = str(label)
        self.version = str(version)
        self.detected = bool(detected)


def fake_probe_compose(runner=None, timeout=None, use_cache=False):
    CALLS.append({"probe_compose": True})
    return FakeComposeProbe(COMPOSE_PROBE.get("cmd") or ["docker", "compose"],
                            COMPOSE_PROBE.get("label") or "",
                            COMPOSE_PROBE.get("version") or "",
                            COMPOSE_PROBE.get("detected"))


def fake_compose_reason():
    CALLS.append({"compose_reason": True})
    return COMPOSE_REASON


def fake_detect_local_kind(root):
    CALLS.append({"detect_local_kind": str(root)})
    return KIND


class FakeSpec:
    def __init__(self, row):
        self.key = str(row.get("key") or "")
        self.title = str(row.get("title") or "")
        self.version = str(row.get("version") or "")
        self.executable = str(row.get("executable") or "")
        self.container_image = str(row.get("container_image") or "")
        self.version_urls = [list(item) for item in row.get("version_urls") or []]


def fake_get_spec(key):
    CALLS.append({"get_spec": str(key)})
    row = SPECS.get(str(key))
    return FakeSpec(row) if row is not None else None


class FakePlan:
    def __init__(self, row):
        self.key = str(row.get("key") or "")
        self.title = str(row.get("title") or "")
        self.kind = str(row.get("kind") or "none")
        self.detail = str(row.get("detail") or "")


def fake_resolve(key, root, config, **kwargs):
    CALLS.append({"resolve": str(key)})
    row = RESOLVES.get(str(key))
    if row == "missing":
        return None
    return FakePlan(row or {})


def fake_java_plan(root, config, **kwargs):
    CALLS.append({"java_plan": True})
    if JAVA_PLAN_RAISE:
        raise RuntimeError(JAVA_PLAN_RAISE)
    return dict(JAVA_PLAN)


def fake_supported_versions(spec):
    CALLS.append({"supported_versions": True})
    return list(SUPPORTED.get("versions") or [])


def fake_prepare_container_shim(spec, config, **kwargs):
    CALLS.append({"prepare_container_shim": str(getattr(spec, "key", ""))})
    if SHIM.get("raise"):
        raise OSError("shim 写不进去")
    return str(SHIM.get("path") or "")


def fake_install(spec, config, progress=None, version=None, **kwargs):
    CALLS.append({"install": {"key": str(getattr(spec, "key", "")),
                              "version": "" if version is None else str(version)}})
    if INSTALL.get("ok"):
        return str(INSTALL.get("dest") or "")
    raise RuntimeError(str(INSTALL.get("error") or "安装失败"))


def fake_which(name):
    CALLS.append({"which": str(name)})
    return WHICH.get(str(name)) or None


def fake_time():
    CALLS.append({"time": CLOCK["now"]})
    return CLOCK["now"]


def fake_sleep(seconds):
    CALLS.append({"sleep": float(seconds)})
    CLOCK["now"] += float(seconds)


def say(message):
    PROGRESS.append(str(message))


# ── 注入 / 还原 ─────────────────────────────────────────────────────────────
_HTTPX_PRESENT = "httpx" in sys.modules
_HTTPX_ORIGINAL = sys.modules.get("httpx")


def _snapshot() -> dict:
    saved: dict = {}
    _put(saved, "selfcheck_subprocess", SC.subprocess)
    _put(saved, "selfcheck_os", SC.os)
    _put(saved, "selfcheck_shutil", SC.shutil)
    _put(saved, "selfcheck_time", SC.time)
    _put(saved, "selfcheck_sys", SC.sys)
    _put(saved, "selfcheck_Path", SC.Path)
    _put(saved, "container_env_probe", CE.probe)
    _put(saved, "container_env_launch_desktop", CE.launch_desktop)
    _put(saved, "compose_probe_compose", CP.probe_compose)
    _put(saved, "compose_compose_reason", CP.compose_reason)
    _put(saved, "deploy_detect_detect_local_kind", DD.detect_local_kind)
    _put(saved, "toolchain_get_spec", TC.get_spec)
    _put(saved, "toolchain_resolve", TC.resolve)
    _put(saved, "toolchain_java_plan", TC.java_plan)
    _put(saved, "toolchain_supported_versions", TC.supported_versions)
    _put(saved, "toolchain_prepare_container_shim", TC.prepare_container_shim)
    _put(saved, "toolchain_install", TC.install)
    _put(saved, "sys_modules_httpx", _HTTPX_ORIGINAL)
    _put(saved, "sys_modules_httpx_present", _HTTPX_PRESENT)
    return saved


ORIGINALS = _snapshot()


@contextlib.contextmanager
def injected(case: dict):
    global WHICH, ENVIRON, PLATFORM, FS_FILES, FS_DIRS, FS_GLOB
    global FS_UNREADABLE, FS_UNWRITABLE, RUNS, RUN_RAISE, RUN_SEQ, RUN_SEEN, HTTPX, HTTPX_RAISE
    global CENV, LAUNCH, COMPOSE_PROBE, COMPOSE_REASON, KIND, SPECS, RESOLVES
    global JAVA_PLAN, JAVA_PLAN_RAISE, SUPPORTED, INSTALL, SHIM, CLOCK, PROGRESS
    saved = _snapshot()
    fs = case.get("fs") or {}
    WHICH = {str(k): str(v) for k, v in (case.get("which") or {}).items()}
    ENVIRON = {str(k): str(v) for k, v in (case.get("environ") or {}).items()}
    PLATFORM = str(case.get("platform") or "linux")
    FS_FILES = {str(k): str(v) for k, v in (fs.get("files") or {}).items()}
    FS_DIRS = {str(item) for item in (fs.get("dirs") or [])}
    FS_GLOB = {str(k): [str(item) for item in (v or [])] for k, v in (fs.get("glob") or {}).items()}
    FS_UNREADABLE = {str(item) for item in (fs.get("unreadable") or [])}
    FS_UNWRITABLE = {str(item) for item in (fs.get("unwritable") or [])}
    RUNS = {str(k): dict(v) for k, v in (case.get("runs") or {}).items()}
    RUN_RAISE = {str(k): str(v) for k, v in (case.get("run_raise") or {}).items()}
    RUN_SEQ = {str(k): [dict(item) for item in v] for k, v in (case.get("run_seq") or {}).items()}
    RUN_SEEN = {}
    HTTPX = dict(case.get("httpx") or {})
    HTTPX_RAISE = str(case.get("httpx_raise") or "")
    CENV = dict(case.get("cenv") or {})
    LAUNCH = dict(case.get("launch_desktop") or {})
    COMPOSE_PROBE = dict(case.get("probe_compose") or {})
    COMPOSE_REASON = str(case.get("compose_reason") or "")
    KIND = str(case.get("detect_kind") or "unknown")
    SPECS = {str(k): dict(v) for k, v in (case.get("specs") or {}).items()}
    RESOLVES = {str(k): (v if v == "missing" else dict(v))
                for k, v in (case.get("resolves") or {}).items()}
    JAVA_PLAN = dict(case.get("java_plan") or {})
    JAVA_PLAN_RAISE = str(case.get("java_plan_raise") or "")
    SUPPORTED = dict(case.get("supported_versions") or {})
    INSTALL = dict(case.get("install") or {})
    SHIM = dict(case.get("shim") or {})
    CLOCK = {"now": float(case.get("now") or 0.0)}
    PROGRESS = []

    SC.subprocess = types.SimpleNamespace(run=fake_subprocess_run,
                                          TimeoutExpired=_subprocess_mod.TimeoutExpired)
    SC.os = types.SimpleNamespace(environ=ENVIRON)
    SC.shutil = types.SimpleNamespace(which=fake_which)
    SC.time = types.SimpleNamespace(time=fake_time, sleep=fake_sleep)
    SC.sys = types.SimpleNamespace(platform=PLATFORM)
    SC.Path = FakePath
    CE.probe = fake_probe
    CE.launch_desktop = fake_launch_desktop
    CP.probe_compose = fake_probe_compose
    CP.compose_reason = fake_compose_reason
    DD.detect_local_kind = fake_detect_local_kind
    TC.get_spec = fake_get_spec
    TC.resolve = fake_resolve
    TC.java_plan = fake_java_plan
    TC.supported_versions = fake_supported_versions
    TC.prepare_container_shim = fake_prepare_container_shim
    TC.install = fake_install
    sys.modules["httpx"] = types.SimpleNamespace(get=fake_httpx_get)
    try:
        yield
    finally:
        SC.subprocess = saved["selfcheck_subprocess"]
        SC.os = saved["selfcheck_os"]
        SC.shutil = saved["selfcheck_shutil"]
        SC.time = saved["selfcheck_time"]
        SC.sys = saved["selfcheck_sys"]
        SC.Path = saved["selfcheck_Path"]
        CE.probe = saved["container_env_probe"]
        CE.launch_desktop = saved["container_env_launch_desktop"]
        CP.probe_compose = saved["compose_probe_compose"]
        CP.compose_reason = saved["compose_compose_reason"]
        DD.detect_local_kind = saved["deploy_detect_detect_local_kind"]
        TC.get_spec = saved["toolchain_get_spec"]
        TC.resolve = saved["toolchain_resolve"]
        TC.java_plan = saved["toolchain_java_plan"]
        TC.supported_versions = saved["toolchain_supported_versions"]
        TC.prepare_container_shim = saved["toolchain_prepare_container_shim"]
        TC.install = saved["toolchain_install"]
        if saved["sys_modules_httpx_present"]:
            sys.modules["httpx"] = saved["sys_modules_httpx"]
        else:
            sys.modules.pop("httpx", None)
        WHICH = {}
        ENVIRON = {}
        FS_FILES = {}
        FS_DIRS = set()
        FS_GLOB = {}
        FS_UNREADABLE = set()
        FS_UNWRITABLE = set()
        RUNS = {}
        RUN_RAISE = {}
        RUN_SEQ = {}
        RUN_SEEN = {}
        HTTPX = {}
        CENV = {}
        LAUNCH = {}
        COMPOSE_PROBE = {}
        SPECS = {}
        RESOLVES = {}
        JAVA_PLAN = {}
        SUPPORTED = {}
        INSTALL = {}
        SHIM = {}
        CLOCK = {"now": 0.0}
        PROGRESS = []
        CALLS.clear()


def _assert_restored() -> None:
    """收尾自检：这十八个模块级名字必须回到开跑前的身份（同域内的全局也要清空）。

    `subprocess` / `os` / `sys` / `time` 都是 **pytest 自己也会用**的模块级名字
    （`INTERNALERROR` 的先例见 §10.4 第 115 条），所以这一条是**同一次运行里唯一**
    能把矛头指向泄漏者的警报。**键集必须一致**（第 131 条：字典静默压缩会让自检器失明）。
    """
    now = _snapshot()
    if set(now) != set(ORIGINALS):
        raise AssertionError("_snapshot 的键集变了："
                             + "、".join(sorted(set(now) ^ set(ORIGINALS))))
    leaked = [name for name, value in ORIGINALS.items() if now[name] is not value]
    for name, value in (("WHICH", WHICH), ("ENVIRON", ENVIRON), ("RUNS", RUNS),
                        ("RUN_RAISE", RUN_RAISE), ("HTTPX", HTTPX), ("CENV", CENV),
                        ("LAUNCH", LAUNCH), ("SPECS", SPECS), ("RESOLVES", RESOLVES),
                        ("JAVA_PLAN", JAVA_PLAN), ("SUPPORTED", SUPPORTED),
                        ("INSTALL", INSTALL), ("SHIM", SHIM), ("FS_FILES", FS_FILES)):
        if value:
            leaked.append(name)
    if leaked:
        raise AssertionError("regen 没有还原这些模块级名字：" + "、".join(leaked))


# ── 逐条用例 ────────────────────────────────────────────────────────────────
DISPATCH: dict = {}


def _register(name):
    def wrapper(fn):
        DISPATCH[name] = fn
        return fn
    return wrapper


def check_obj(check) -> dict:
    return {"key": check.key, "title": check.title, "status": check.status,
            "detail": check.detail, "fix": check.fix, "fixed": bool(check.fixed),
            "manual": bool(check.manual)}


def checks_obj(checks) -> list:
    return [check_obj(item) for item in checks]


def report_obj(report) -> dict:
    return {"checks": checks_obj(report.checks), "blocked": bool(report.blocked),
            "counts": dict(report.counts()), "summary": report.summary(),
            "fixed": [item.title for item in report.fixed],
            "manual": [item.title for item in report.manual]}


def _progress() -> list:
    return list(PROGRESS)


@_register("run")
def _c_run(case):
    rc, out = SC._run([str(item) for item in case["argv"]],
                      timeout=int(case.get("timeout") or 15),
                      env=case.get("env"), stream=bool(case.get("stream")))
    return {"rc": int(rc), "out": out}


@_register("probe_ollama")
def _c_probe_ollama(case):
    status, text = SC._probe_ollama(str(case.get("base_url") or ""),
                                    float(case.get("timeout") or 2.0))
    return {"status": int(status), "body": text}


@_register("compose_facts")
def _c_compose_facts(case):
    ports, images = SC.compose_facts(case.get("compose_path"))
    return {"ports": list(ports), "images": list(images)}


@_register("mirror_ref")
def _c_mirror_ref(case):
    return {"ref": SC._mirror_ref(str(case.get("image") or ""), str(case.get("mirror") or ""))}


@_register("registry_candidates")
def _c_registry_candidates(case):
    refs = SC.registry_candidates(str(case.get("image") or ""),
                                  [str(item) for item in (case.get("mirrors") or [])])
    return {"refs": list(refs)}


@_register("next_free_port")
def _c_next_free_port(case):
    used = {int(item) for item in (case.get("used") or [])}
    return {"port": int(SC._next_free_port(int(case.get("start") or 0), used))}


@_register("remap_port")
def _c_remap_port(case):
    ok = SC._remap_compose_port(FakePath(str(case["compose_path"])), int(case["old"]),
                                int(case["new"]))
    return {"ok": bool(ok)}


@_register("sync_meta")
def _c_sync_meta(case):
    mapping = {int(item[0]): int(item[1]) for item in (case.get("mapping") or [])}
    SC._sync_meta_ports(FakePath(str(case["root"])), mapping)
    path = str(case["root"]).rstrip("/") + "/.deployfix-scaffold.json"
    return {"meta": FS_FILES.get(path)}


@_register("start_docker")
def _c_start_docker(case):
    started, why = SC._start_docker(lambda argv, timeout=20: SC._run(argv, timeout=timeout),
                                    int(case.get("wait_s") or 0), fake_sleep, say)
    return {"started": bool(started), "why": why, "progress": _progress()}


@_register("pull_image")
def _c_pull_image(case):
    ok, why = SC._pull_image(lambda argv, timeout=15, env=None, stream=False:
                             SC._run(argv, timeout=timeout, env=env, stream=stream),
                             str(case["image"]), int(case.get("timeout") or 600),
                             str(case.get("proxy") or ""),
                             [str(item) for item in (case.get("mirrors") or [])], say)
    return {"ok": bool(ok), "why": why, "progress": _progress()}


@_register("check_files")
def _c_check_files(case):
    root = FakePath(str(case["root"])) if case.get("root") else None
    return {"checks": checks_obj(SC._check_files(root, bool(case.get("auto_fix", True))))}


@_register("model_available")
def _c_model_available(case):
    ok, hit = SC._model_available(str(case.get("wanted") or ""),
                                  [str(item) for item in (case.get("ids") or [])])
    return {"ok": bool(ok), "hit": hit}


@_register("effective_key")
def _c_effective_key(case):
    return {"key": SC._effective_api_key(dict(case.get("provider") or {}),
                                         str(case.get("env_key") or ""))}


@_register("check_llm")
def _c_check_llm(case):
    check = SC._check_llm(dict(case.get("config") or {}), fake_prober,
                          str(case.get("env_key") or ""))
    return {"check": check_obj(check)}


def fake_prober(base_url):
    CALLS.append({"prober": str(base_url)})
    if HTTPX_RAISE:
        return 0, ""
    return int(HTTPX.get("status") or 200), str(HTTPX.get("text") or "")


@_register("check_toolchain")
def _c_check_toolchain(case):
    checks = SC._check_toolchain(FakePath(str(case["root"])),
                                 dict(case.get("config") or {}),
                                 auto_fix=bool(case.get("auto_fix", True)), say=say)
    return {"checks": checks_obj(checks), "progress": _progress()}


@_register("check_java")
def _c_check_java(case):
    checks = SC._check_java(FakePath(str(case["root"])), dict(case.get("config") or {}),
                            auto_fix=bool(case.get("auto_fix", True)), say=say)
    return {"checks": checks_obj(checks), "progress": _progress()}


@_register("needs_containers")
def _c_needs_containers(case):
    needed = SC._needs_linux_containers(
        str(case.get("deploy_method") or ""),
        compose_required=bool(case.get("compose_required")),
        compose_path=case.get("compose_path"),
        images=tuple(case.get("images") or ()))
    return {"needed": bool(needed)}


@_register("selfcheck")
def _c_selfcheck(case):
    env = types.SimpleNamespace(**{str(k): v for k, v in (case.get("env") or {}).items()})
    report = SC.run_selfcheck(
        project_root=case.get("project_root"),
        env=env,
        config=dict(case.get("config") or {}),
        compose_path=case.get("compose_path"),
        images=tuple(case.get("images") or ()),
        ports=tuple(int(item) for item in (case.get("ports") or [])),
        mem_mb=int(case.get("mem_mb") or 0),
        disk_gb=float(case.get("disk_gb") or 0.0),
        compose_required=bool(case.get("compose_required")),
        auto_fix=bool(case.get("auto_fix", True)),
        auto_pull=bool(case.get("auto_pull", True)),
        auto_remap_ports=bool(case.get("auto_remap_ports", True)),
        auto_start_docker=bool(case.get("auto_start_docker", True)),
        auto_install_tools=bool(case.get("auto_install_tools", True)),
        pull_timeout_s=int(case.get("pull_timeout_s") or 600),
        daemon_wait_s=int(case.get("daemon_wait_s") or 120),
        mirrors=tuple(case.get("mirrors") or ()),
        platform=case.get("platform"),
        deploy_method=str(case.get("deploy_method") or ""),
        deploy_mode=str(case.get("deploy_mode") or "auto"),
        local_viable=bool(case.get("local_viable")),
        progress=say)
    return {"report": report_obj(report), "progress": _progress()}


@_register("constants")
def _c_constants(case):
    return {"ok": SC.OK, "warn": SC.WARN, "block": SC.BLOCK,
            "icon": {str(k): str(v) for k, v in SC._ICON.items()},
            "container_forms": sorted(str(item) for item in SC.CONTAINER_FORMS)}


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
        "note": "由 regen.py 跑参考实现（`preflight/selfcheck.py`，923 行）生成；"
                "假 subprocess.run（argv+超时+env+stream 逐字进 calls）/ 假 environ / 假 which / "
                "**假时钟**（等待窗口的轮询次数进契约）/ 假平台 / 假文件系统（读写两面 + rglob + "
                "exists）/ 假 httpx（完整 URL + 超时 + trust_env）/ 假 container_env / 假 compose / "
                "假 detect_local_kind / 假 toolchain（get_spec / resolve / java_plan / install / "
                "prepare_container_shim）。**一次真子进程、一次真连接、一次真写盘、一次真下载都没有**。"
                "敏感值已掩码，**不要手改**",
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
