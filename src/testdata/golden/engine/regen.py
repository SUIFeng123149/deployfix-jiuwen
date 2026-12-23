r"""`engine/*`（`src/deployfix/engine.py` 621 行）金标的参考侧生成器（P3 第三块）。

用法（**在 ext4 沙盒里跑**，输出写回 D: 权威副本）：

    # 一致性检查（内循环最常用 —— 走 inner.sh；别手敲 uv run：那会去校验/同步依赖）
    bash /mnt/d/.new_project/_scratch/inner.sh regen engine

    # 重新生成（改完 cases.json 或参考实现之后）
    bash /mnt/d/.new_project/_scratch/inner.sh regen engine \
        --out-dir /mnt/d/.new_project/deployfix/testdata/golden/engine

Go 侧对位的包是 `internal/engine`：守卫在 `assembly_test.go`，重放在 `golden_test.go`。

**这一层冻的是什么**（判据 | 参考实现 | 冻住的是）：

| 判据 | 参考实现 | 冻住的是 |
|---|---|---|
| 文件布局 | `_app_dir` / `engine_dir` / `token_path` / `log_path` / `pid_path` / `info_path` | 四个文件名的**路径形状**（`$DEPLOYFIX_HOME/engine/…`）与"每个路径助手都会建目录" |
| `engine.json` 字节形状 | `_write_info` | **键序**（host/port/pid/started_at/version/home）、`indent=2`、末尾换行、**原子写**（`.tmp` → `replace`）、**token 不在里面**、`engine.pid` 的 `"{pid}\n"` |
| token 文件 | `write_token` / `read_token` | `0600` + 32 hex + 覆盖旧值 + 显式 `chmod` 收紧；空文件/缺文件 → None |
| 读回（真实解码器） | `read_info` | 缺失 / 坏 JSON / 不是对象 / 字段不全 / `port` 非数字 → None；`int()` 的逐档口径（`json.Number` 那一族） |
| **端口顺延** | `_pick_port` / `_occupant_note` | 8988..8998 逐候选探测、**每换一个端口为什么**（本机实例 / 未知进程）、11 个全占的报错、显式端口被占**绝不静默换** |
| 可用性判定 | `is_alive` / `_ready_reason` / `status` | `pid 存活 + health 200 + 当前 token 被接受` 三者缺一即不可用；**僵死保留 engine.json**、死 pid 清文件 |
| **幂等 start** | `start` | 已有实例（四条件全真）→ 直接复用（**不换 token、不重启**）；陈旧 → 先 `stop(5.0)` 再重启；端口不满足就报错退出（**不留副作用**）；就绪失败 → 杀子进程 + 清理 + 带日志尾部的报错 |
| 停止语义 | `stop` / `_terminate` | `_CHILDREN` 优先（本进程亲手拉起的才能正确回收僵尸）、**防 pid 复用**（cmdline 无关 → 拒绝）、SIGTERM → 等待 → SIGKILL 的**次序**、清 engine.json/pid 而**保留** token/log |
| 前台入口 | `self_command` / `serve` | 开发态 `python -c …` vs 冻结态 `<产物> engine serve host port`；`serve` 的 token **幂等**（没有才生成） |

**注入面**（每一条都是"读机器 / 写机器 / 起子进程 / 出网 / 读时钟"）：

| 参考实现里的名字 | 换成 |
|---|---|
| `engine.Path` | **假文件系统**（读**写**两面 + `mkdir` + `replace` + `unlink`；写面会改虚拟文件表所以能**读回产物**） |
| `engine.os`（`open`/`write`/`close`/`chmod`/`environ`） | 假 `os`（`open`/`write`/`close`/`chmod` 逐条进 `calls`；`O_*` 常量仍是**真的**，但记进契约的是**符号名**（`O_WRONLY\|O_CREAT\|O_TRUNC`）—— 位值跨平台不同，记位值就是假红） |
| `engine.subprocess.Popen` | 假子进程（`argv` + **完整 env** + `start_new_session` + `close_fds` + stdout/stderr 目标 逐字进 `calls`；`poll`/`terminate`/`kill`/`wait` 也逐条记） |
| `engine.socket`（经 `_port_free`） | 假端口探测（`(host, port)` 逐字进 `calls`） |
| `engine.httpx.get` | 假 HTTP（**完整 URL + timeout + trust_env + 请求头** 逐字进 `calls`；一次真连接都没有） |
| `engine._pid_alive` / `engine._cmdline` / `engine._signal_pid` | 假原语（`pid` / `(pid, sig)` 进 `calls`） |
| `engine.time` | **假时钟**（`monotonic` + `sleep` → 等待窗口的**轮询次数**进契约） |
| `engine._now_iso` | 假时钟（固定 ISO —— 格式由真机验收按 `Clock.NowISO` 单独钉） |
| `engine.secrets.token_hex` | 假 token 源（**每次真生成一个随机 token**，然后被掩码成 `<SECRET>` —— 见下面"敏感值"） |
| `engine.sys`（`executable` / `frozen`） | 假 `sys`（argv 形状的输入） |
| `engine.cfg`（`APP_DIR`） | 假数据根（`<LIVE_HOME>/.deployfix` 或 **`<REAL_HOME>/.deployfix`**） |
| `engine.logger.warning` | 假 logger（**渲染后的整句**进 `calls` —— 端口顺延不静默） |
| `engine._CHILDREN` | 每个用例一张新表 |
| `deployfix.config.bootstrap_home` | 假（记一条 `bootstrap_home`） |
| `deployfix.winhost.ensure_hidden_console` | 假（记一条 `ensure_hidden_console`） |
| `deployfix.web.app.create_app` / `uvicorn.run` | 假（`serve` 的 token 幂等与 `uvicorn.run` 的实参进契约） |

**一次真子进程、一次真连接（TCP / DNS 都算）、一次真写盘都没有。**

**敏感值**：token 是**真生成**的（`secrets.token_hex` 走真实现，只是把结果记进 `SECRETS`），
掩码把它换成 `<SECRET>`；`build()` 的泄漏自查把**这次真的生成过的每一个 token** 也算进禁用词
—— 所以"掩码坏了"会当场抛，而不是悄悄在 `expected.json` 里留下一个 32 hex。
`<REAL_HOME>` 用例同理（掩码必须被真值喂过）。

**生产闸门不进本域契约**：生产原语（子进程 / 端口 / HTTP / 写盘）各自挂闸门（默认关着），
金标重放走的永远是**注入的假件**；"闸门关着时一次都不碰机器 + 措辞是'没做'而不是'起不来'"
由 `internal/engine` 的哨兵单测与真机验收 `acceptance/33` 单独钉。
（三道闸门常量是 Go 侧新增的，参考实现里**没有**它们 —— 所以它们不进本域契约。）

**异常分支只冻类名**（掩码成 `<EXC>`，不带正文）：Go 的 `error` 文本本来就不该逐字对齐
Python 的异常形状；金标冻的是"这一条会**响亮报错**，而不是静默返回一个成功值"。
（异常里的用户可见文案由 `internal/engine` 的单测与真机验收单独钉。）
"""
from __future__ import annotations

import argparse
import contextlib
import json
import os as _real_os
import pathlib
import secrets as _real_secrets
import sys
import types

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]  # testdata/golden/<域>/regen.py → deployfix/
sys.path.insert(0, str(ROOT.parent / "python-reference"))   # `_ref`（参考实现已归档）
from _ref import ensure_on_path  # noqa: E402  （找不到会响亮回错，绝不静默）

ensure_on_path()

# ── 参考实现（**逐文件 import**，不许 `import deployfix`）──────────────────────
import uvicorn as U  # noqa: E402

from deployfix import config as C  # noqa: E402
from deployfix import engine as M  # noqa: E402
from deployfix import winhost as W  # noqa: E402
from deployfix.web import app as A  # noqa: E402

SECRET_BYTES = 16
DEFAULT_NOW = "2026-01-02T03:04:05Z"

# ── 记账（`calls`）────────────────────────────────────────────────────────────
CALLS: list = []
FS_FILES: dict = {}
FS_DIRS: set = set()
OPEN_FILES: dict = {}
NEXT_FD = {"value": 3}
CLOCK = {"now": 0.0}
SECRETS: list = []       # 本条用例里真生成过的 token（掩码用）
ALL_SECRETS: list = []   # 全部用例（泄漏自查用）
PYHOME = str(pathlib.Path.home())
CASE_HOME = "/home/tester"
CASE_TOKEN = ""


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
    pairs.extend((secret, "<SECRET>") for secret in SECRETS)
    with contextlib.suppress(Exception):
        import getpass

        pairs.append((str(getpass.getuser()), "<USER>"))
    with contextlib.suppress(Exception):
        import socket as _socket

        pairs.append((str(_socket.gethostname()), "<HOST>"))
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
    """把用例里的两个**机器相关**占位符换成真值。

    - `<LIVE_HOME>` → 固定的 `home`（默认 `/home/tester`，与其余域口径一致，金标与机器无关）；
    - `<REAL_HOME>` → **跑 regen 这台机器**的真 home（掩码必须被真值喂过：
      掩码坏了 → `expected.json` 里出现真 home → `build()` 的敏感值自查当场抛）。

    `<TOKEN>` 不在这里换：它是**每条用例现生成**的随机值（在 `injected()` 里换）。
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
    out.extend(ALL_SECRETS)
    with contextlib.suppress(Exception):
        import getpass

        out.append(str(getpass.getuser()))
    with contextlib.suppress(Exception):
        import socket as _socket

        out.append(str(_socket.gethostname()))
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

    def with_name(self, other):
        parent = self._value.rsplit("/", 1)[0]
        return FakePath(parent + "/" + str(other))

    def expanduser(self):
        return self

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

    def replace(self, target):
        rec("replace", self._value, str(target))
        if self._value not in FS_FILES:
            raise OSError(2, "No such file or directory")
        FS_FILES[str(target)] = FS_FILES.pop(self._value)

    def unlink(self, missing_ok=False):
        rec("unlink", self._value)
        if self._value not in FS_FILES:
            if missing_ok:
                return
            raise OSError(2, "No such file or directory")
        FS_FILES.pop(self._value)


# ── 假 os（`open`/`write`/`close`/`chmod`/`environ`）──────────────────────────
def _flag_names(flags: int) -> str:
    """把 `os.O_*` 位掩码折成**符号名**。

    为什么不记位值：`O_CREAT` 在 Linux 与 Windows 上不同 —— 记位值就是"金标在另一个平台上
    假红"（§10.4 第 123 / 143 条同族：路径/位掩码既是输入也是期望值时，跨平台比较必须先归一）。
    符号名两侧都在各自的生产代码里算。
    """
    names = []
    for name in ("O_WRONLY", "O_RDWR", "O_CREAT", "O_TRUNC", "O_APPEND", "O_EXCL"):
        value = getattr(_real_os, name, None)
        if value and value != 0 and (flags & value) == value:
            names.append(name)
    return "|".join(names)


def fake_os_open(path, flags, mode=0o777):
    name = str(path)
    kind = _flag_names(flags)
    rec("open", name, kind, int(mode))
    NEXT_FD["value"] += 1
    OPEN_FILES[NEXT_FD["value"] - 1] = {"path": name, "kind": kind, "buffer": ""}
    return NEXT_FD["value"] - 1


def fake_os_write(fd, data):
    entry = OPEN_FILES[fd]
    text = data.decode("utf-8") if isinstance(data, bytes) else str(data)
    rec("write", entry["path"], text)
    entry["buffer"] += text
    return len(text)


def fake_os_close(fd):
    entry = OPEN_FILES.pop(fd, None)
    if entry is None:
        return
    rec("close", entry["path"])
    if "O_APPEND" in entry["kind"]:
        FS_FILES[entry["path"]] = FS_FILES.get(entry["path"], "") + entry["buffer"]
    else:
        FS_FILES[entry["path"]] = entry["buffer"]


def fake_os_chmod(path, mode):
    rec("chmod", str(path), int(mode))


def fake_os_module():
    """每个用例一份假 `os`（`O_*` 常量仍是**真的**，只有五个动作被顶掉）。"""
    return types.SimpleNamespace(
        devnull="/dev/null",
        environ=dict(CASE_ENV),
        O_WRONLY=_real_os.O_WRONLY,
        O_CREAT=_real_os.O_CREAT,
        O_TRUNC=_real_os.O_TRUNC,
        O_APPEND=_real_os.O_APPEND,
        open=fake_os_open,
        write=fake_os_write,
        close=fake_os_close,
        chmod=fake_os_chmod,
    )


# ── 假子进程 ─────────────────────────────────────────────────────────────────
class FakeTimeoutExpired(Exception):
    pass


class FakeProcess:
    def __init__(self, pid: int, script: dict):
        self.pid = pid
        self.script = script or {}

    def poll(self):
        rec("poll", self.pid)
        exit_code = self.script.get("poll_exit")
        return None if exit_code is None else int(exit_code)

    def terminate(self):
        rec("terminate", self.pid)
        if self.script.get("terminate_raises"):
            raise ProcessLookupError()

    def kill(self):
        rec("kill", self.pid)
        if self.script.get("kill_raises"):
            raise ProcessLookupError()

    def wait(self, timeout=None):
        rec("wait", self.pid, timeout)
        if self.script.get("wait_timeout"):
            raise FakeTimeoutExpired()
        return int(self.script.get("poll_exit") or 0)


def _stream_name(handle) -> str:
    """`stdout=` / `stderr=` 的目标：`os.open` 给的是 **fd**，这里翻回**路径**。

    记路径而不是 fd 号：fd 号是实现细节（两个假件都不会给出同样的数字），
    而"子进程的输出落到哪个文件"才是契约。
    """
    if isinstance(handle, int):
        entry = OPEN_FILES.get(handle)
        return entry["path"] if entry else "<closed-fd>"
    return str(handle)


def fake_popen(cmd, **kwargs):
    script = dict(CASE_SPAWN)
    rec("popen", list(cmd), _env_pairs(kwargs.get("env")), bool(kwargs.get("start_new_session")),
        bool(kwargs.get("close_fds")), _stream_name(kwargs.get("stdout")),
        _stream_name(kwargs.get("stderr")))
    if script.get("fail"):
        raise OSError(13, "Permission denied")
    return FakeProcess(int(script.get("pid") or 4242), script)


def _env_pairs(env) -> list:
    """子进程环境的**全量**（排序后）——`dict(os.environ)` 再盖上 `DEPLOYFIX_HOME`。

    排序是刻意的：Python 的 dict 有插入序、Go 的 map 没有；"环境"这件事不该因为
    容器类型而看起来不同（两侧都按 `KEY=VALUE` 升序记）。
    """
    if not env:
        return []
    return sorted(f"{key}={value}" for key, value in env.items())


# ── 假 HTTP / 假 token / 假 logger ───────────────────────────────────────────
class FakeHTTPError(Exception):
    pass


class FakeInvalidURL(Exception):
    pass


class FakeResponse:
    def __init__(self, status_code):
        self.status_code = status_code


def fake_http_get(url, timeout=None, trust_env=None, headers=None):
    pairs = sorted(f"{key}: {value}" for key, value in (headers or {}).items())
    rec("get", str(url), timeout, trust_env, pairs)
    table = CASE_HTTP or {}
    if url not in table:
        raise FakeHTTPError("connection refused")
    return FakeResponse(int(table[url]))


def fake_token_hex(nbytes: int) -> str:
    token = _real_secrets.token_hex(int(nbytes))
    SECRETS.append(token)
    ALL_SECRETS.append(token)
    rec("token_hex", int(nbytes))
    return token


class FakeLogger:
    @staticmethod
    def warning(message, *args):
        rec("warning", (str(message) % args) if args else str(message))


# ── 假时钟 / 假 sys / 假引擎对象 ──────────────────────────────────────────────
class FakeTime:
    @staticmethod
    def monotonic():
        rec("monotonic", CLOCK["now"])
        return CLOCK["now"]

    @staticmethod
    def sleep(seconds):
        rec("sleep", seconds)
        CLOCK["now"] += float(seconds)


def fake_now_iso() -> str:
    rec("now", CASE_NOW)
    return CASE_NOW


def info_from(spec: dict):
    spec = spec or {}
    token = spec.get("token")
    if token == "<TOKEN>":
        token = CASE_TOKEN
    return M.EngineInfo(
        host=str(spec.get("host", "127.0.0.1")),
        port=int(spec.get("port", 8988)),
        pid=int(spec.get("pid", 4242)),
        token=str(token or ""),
        started_at=str(spec.get("started_at", "2026-01-02T03:04:05Z")),
        version=str(spec.get("version", "9.9.9")),
        home=str(spec.get("home", "/home/tester/.deployfix")),
    )


def info_dict(info):
    return None if info is None else info.as_dict()


# ── 每条用例的输入（`injected()` 装一遍）──────────────────────────────────────
CASE_ENV: dict = {}
CASE_HTTP: dict = {}
CASE_PIDS: dict = {}
CASE_PID_SEQ: list = []
CASE_CMDLINE: dict = {}
CASE_PORTS: dict = {}
CASE_SPAWN: dict = {}
CASE_CHILDREN: dict = {}
CASE_NOW: str = DEFAULT_NOW
CASE_SYS: dict = {}


def fake_port_free(host: str, port: int) -> bool:
    rec("port_free", host, int(port))
    return bool((CASE_PORTS or {}).get(port, True))


def fake_pid_alive(pid: int) -> bool:
    rec("pid_alive", int(pid))
    if CASE_PID_SEQ:
        return bool(CASE_PID_SEQ.pop(0))
    return bool((CASE_PIDS or {}).get(pid, False))


def fake_cmdline(pid: int) -> str:
    rec("cmdline", int(pid))
    return str((CASE_CMDLINE or {}).get(pid, ""))


def fake_signal_pid(pid: int, sig: int) -> None:
    rec("signal_pid", int(pid), int(sig))


def fake_bootstrap_home():
    rec("bootstrap_home")


def fake_ensure_hidden_console():
    rec("ensure_hidden_console")


class FakeApp:
    def __repr__(self):
        return "<app>"


def fake_create_app():
    rec("create_app")
    return FakeApp()


def fake_uvicorn_run(app, host=None, port=None, log_level=None):
    rec("uvicorn_run", repr(app), host, port, log_level)


# ── 注入 / 还原 ──────────────────────────────────────────────────────────────
def _snapshot() -> dict:
    """开跑前把**这一域要顶掉的每一个模块级名字**存下来（身份比对用）。

    少登记一项 = 那个泄漏没人看得见（`_assert_restored` 的键集比对会先拦住"键集变了"，
    但"本来就忘了登记"只有靠人读这张表）。
    """
    saved: dict = {}
    _put(saved, "engine_Path", M.Path)
    _put(saved, "engine_os", M.os)
    _put(saved, "engine_secrets", M.secrets)
    _put(saved, "engine_subprocess", M.subprocess)
    _put(saved, "engine_httpx", M.httpx)
    _put(saved, "engine_time", M.time)
    _put(saved, "engine_sys", M.sys)
    _put(saved, "engine_cfg", M.cfg)
    _put(saved, "engine_logger", M.logger)
    _put(saved, "engine_now_iso", M._now_iso)
    _put(saved, "engine_pid_alive", M._pid_alive)
    _put(saved, "engine_cmdline", M._cmdline)
    _put(saved, "engine_signal_pid", M._signal_pid)
    _put(saved, "engine_port_free", M._port_free)
    _put(saved, "engine_children", M._CHILDREN)
    _put(saved, "config_bootstrap_home", C.bootstrap_home)
    _put(saved, "winhost_ensure_hidden_console", W.ensure_hidden_console)
    _put(saved, "webapp_create_app", A.create_app)
    _put(saved, "uvicorn_run", U.run)
    return saved


ORIGINALS = _snapshot()


@contextlib.contextmanager
def injected(case: dict):
    global FS_FILES, FS_DIRS, OPEN_FILES, CLOCK, SECRETS, CASE_TOKEN
    global CASE_ENV, CASE_HTTP, CASE_PIDS, CASE_PID_SEQ, CASE_CMDLINE, CASE_PORTS, CASE_SPAWN
    global CASE_CHILDREN, CASE_NOW, CASE_SYS
    saved = _snapshot()
    secret = _real_secrets.token_hex(SECRET_BYTES)
    SECRETS = [secret]
    ALL_SECRETS.append(secret)
    CASE_TOKEN = secret

    fs = case.get("fs") or {}
    FS_FILES = {str(key): str(value).replace("<TOKEN>", CASE_TOKEN)
                for key, value in (fs.get("files") or {}).items()}
    FS_DIRS = {str(item) for item in (fs.get("dirs") or [])}
    OPEN_FILES = {}
    NEXT_FD["value"] = 3
    CLOCK = {"now": float(case.get("monotonic") or 0.0)}
    CASE_ENV = {"PATH": "/usr/bin"}
    if "env" in case:
        CASE_ENV = {str(key): str(value) for key, value in (case.get("env") or {}).items()}
    CASE_HTTP = {str(key): value for key, value in (case.get("http") or {}).items()}
    CASE_PIDS = {int(key): bool(value) for key, value in (case.get("pids") or {}).items()}
    CASE_PID_SEQ = [bool(item) for item in (case.get("pids_seq") or [])]
    CASE_CMDLINE = {int(key): str(value) for key, value in (case.get("cmdline") or {}).items()}
    CASE_PORTS = {int(key): bool(value) for key, value in (case.get("ports") or {}).items()}
    CASE_SPAWN = dict(case.get("spawn") or {})
    CASE_CHILDREN = {int(key): dict(value) for key, value in (case.get("children") or {}).items()}
    CASE_NOW = str(case.get("now") or DEFAULT_NOW)
    CASE_SYS = dict(case.get("sys") or {"executable": "/usr/bin/python3", "frozen": False})
    app_dir = str(case.get("app_dir") or (CASE_HOME + "/.deployfix"))

    M.Path = FakePath
    M.os = fake_os_module()
    M.secrets = types.SimpleNamespace(token_hex=fake_token_hex)
    M.subprocess = types.SimpleNamespace(Popen=fake_popen, TimeoutExpired=FakeTimeoutExpired)
    M.httpx = types.SimpleNamespace(get=fake_http_get, HTTPError=FakeHTTPError,
                                    InvalidURL=FakeInvalidURL)
    M.time = FakeTime
    M.sys = types.SimpleNamespace(executable=CASE_SYS.get("executable", "/usr/bin/python3"),
                                  frozen=bool(CASE_SYS.get("frozen", False)))
    M.cfg = types.SimpleNamespace(APP_DIR=app_dir)
    M.logger = FakeLogger
    M._now_iso = fake_now_iso
    M._pid_alive = fake_pid_alive
    M._cmdline = fake_cmdline
    M._signal_pid = fake_signal_pid
    M._port_free = fake_port_free
    M._CHILDREN = {}
    for pid, script in CASE_CHILDREN.items():
        M._CHILDREN[pid] = FakeProcess(pid, script)
    C.bootstrap_home = fake_bootstrap_home
    W.ensure_hidden_console = fake_ensure_hidden_console
    A.create_app = fake_create_app
    U.run = fake_uvicorn_run
    try:
        yield
    finally:
        M.Path = saved["engine_Path"]
        M.os = saved["engine_os"]
        M.secrets = saved["engine_secrets"]
        M.subprocess = saved["engine_subprocess"]
        M.httpx = saved["engine_httpx"]
        M.time = saved["engine_time"]
        M.sys = saved["engine_sys"]
        M.cfg = saved["engine_cfg"]
        M.logger = saved["engine_logger"]
        M._now_iso = saved["engine_now_iso"]
        M._pid_alive = saved["engine_pid_alive"]
        M._cmdline = saved["engine_cmdline"]
        M._signal_pid = saved["engine_signal_pid"]
        M._port_free = saved["engine_port_free"]
        M._CHILDREN = saved["engine_children"]
        C.bootstrap_home = saved["config_bootstrap_home"]
        W.ensure_hidden_console = saved["winhost_ensure_hidden_console"]
        A.create_app = saved["webapp_create_app"]
        U.run = saved["uvicorn_run"]
        FS_FILES = {}
        FS_DIRS = set()
        OPEN_FILES = {}
        CLOCK = {"now": 0.0}
        SECRETS = []
        CASE_TOKEN = ""
        CASE_PID_SEQ.clear()
        CALLS.clear()


def _assert_restored() -> None:
    """收尾自检：注入面必须回到开跑前的**身份**，同域全局也必须清空。

    `time` / `os` / `sys` 这类模块级名字**pytest 自己也会用**，所以这一条是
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
                        ("OPEN_FILES", OPEN_FILES), ("CALLS", CALLS), ("SECRETS", SECRETS)):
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


def _cfg(case):
    return case.get("config")


@_register("constants")
def _c_constants(case):
    """常量表：把这一层所有会被用户看见的口径常量逐个列出来（缺一个就是一个漂移入口）。"""
    return {
        "ENGINE_DIR_NAME": M.ENGINE_DIR_NAME,
        "DEFAULT_PORT": M.DEFAULT_PORT,
        "PORT_SCAN_LAST": M.PORT_SCAN_LAST,
        "HEALTH_PATH": M.HEALTH_PATH,
        "PROTOCOL_PATH": M.PROTOCOL_PATH,
        "TOKEN_HEADER": M.TOKEN_HEADER,
        "INFO_FILE": M._INFO_FILE,
        "TOKEN_FILE": M._TOKEN_FILE,
        "PID_FILE": M._PID_FILE,
        "LOG_FILE": M._LOG_FILE,
        "READY_INTERVAL_S": M._READY_INTERVAL_S,
        "READY_TIMEOUT_S": M._READY_TIMEOUT_S,
        "TOKEN_BYTES": SECRET_BYTES,
    }


@_register("paths")
def _c_paths(case):
    """文件布局：四个文件名 + `$DEPLOYFIX_HOME/engine`（**每个路径助手都会建目录**）。"""
    config = _cfg(case)
    return {
        "app_dir": str(M._app_dir(config)),
        "engine_dir": str(M.engine_dir(config)),
        "token": str(M.token_path(config)),
        "log": str(M.log_path(config)),
        "pid": str(M.pid_path(config)),
        "info": str(M.info_path(config)),
    }


@_register("base_url")
def _c_base_url(case):
    """`base_url`：IPv6 字面量自动加方括号（客户端壳直接拿它拼 URL）。"""
    return {"base_url": info_from(case.get("info")).base_url}


@_register("as_dict")
def _c_as_dict(case):
    """`as_dict()` 的**键序**（含 token）—— 客户端壳 / CLI 直接消费它。"""
    return info_from(case.get("info")).as_dict()


@_register("write_token")
def _c_write_token(case):
    """`write_token`：`0600` + 32 hex + 覆盖旧值 + 显式 `chmod` 收紧。"""
    return M.write_token(_cfg(case))


@_register("read_token")
def _c_read_token(case):
    """`read_token`：缺文件 / 空文件 → None；有值 → 去掉首尾空白。"""
    return M.read_token(_cfg(case))


@_register("read_info")
def _c_read_info(case):
    """`read_info`：缺失 / 坏 JSON / 不是对象 / 字段不全 / `port` 非数字 → None。"""
    return info_dict(M.read_info(_cfg(case)))


@_register("write_info")
def _c_write_info(case):
    """`_write_info`：`engine.json` 的字节形状（键序 / indent=2 / 末换行 / 无 token）+ 原子写。"""
    M._write_info(_cfg(case), info_from(case.get("info")))
    return None


@_register("cleanup")
def _c_cleanup(case):
    """`_cleanup_files`：删 engine.json / engine.pid，**保留** token 与 log。"""
    M._cleanup_files(_cfg(case))
    return None


@_register("log_tail")
def _c_log_tail(case):
    """`_log_tail`：末尾 limit **个码位**（不是字节）。"""
    return M._log_tail(_cfg(case), int(case.get("limit", 2000)))


@_register("occupant_note")
def _c_occupant_note(case):
    """`_occupant_note`：占用者归因三档（本机实例 / 没有 engine.json / 指向另一实例）。"""
    spec = case.get("info")
    return M._occupant_note(int(case["port"]), None if spec is None else info_from(spec))


@_register("pick_port")
def _c_pick_port(case):
    """`_pick_port`：8988..8998 逐候选、顺延记 WARNING、显式端口被占**绝不静默换**。"""
    return M._pick_port(str(case.get("host", "127.0.0.1")), int(case.get("port", 0)), _cfg(case))


@_register("ready_reason")
def _c_ready_reason(case):
    """`_ready_reason`：`""` = 就绪；否则给未就绪原因（**直接进错误信息**）。"""
    return M._ready_reason(info_from(case.get("info")))


@_register("is_alive")
def _c_is_alive(case):
    """`is_alive`：pid 存活 + health 200 + 当前 token 被接受（三者缺一即不可用）。"""
    return bool(M.is_alive(info_from(case.get("info"))))


@_register("status")
def _c_status(case):
    """`status`：可用 → 连接信息；pid 已死 → 清陈旧文件 + None；pid 活但不可用 → 保留 + None。"""
    return info_dict(M.status(_cfg(case)))


@_register("self_command")
def _c_self_command(case):
    """`self_command`：开发态 `python -c …` vs 冻结态 `<产物> engine serve host port`。"""
    return M.self_command(str(case.get("host", "127.0.0.1")), int(case.get("port", 8988)))


@_register("start")
def _c_start(case):
    """`start`：**幂等**（已有实例直接复用）、端口顺延、token 轮换、就绪失败清理 + 报错。"""
    args = case.get("args") or {}
    options = {}
    if "host" in args:
        options["host"] = str(args["host"])
    if "port" in args:
        options["port"] = int(args["port"])
    if "wait_s" in args:
        options["wait_s"] = float(args["wait_s"])
    if "log" in args:
        options["log"] = bool(args["log"])
    return info_dict(M.start(_cfg(case), **options))


@_register("stop")
def _c_stop(case):
    """`stop`：`_CHILDREN` 优先、防 pid 复用、SIGTERM → 等待 → SIGKILL、清文件保留 token/log。"""
    args = case.get("args") or {}
    options = {}
    if "timeout" in args:
        options["timeout"] = float(args["timeout"])
    return bool(M.stop(_cfg(case), **options))


@_register("serve")
def _c_serve(case):
    """`serve`：隐藏控制台 → 对齐数据目录 → token **幂等** → `create_app` → `uvicorn.run`。"""
    M.serve(str(case.get("host", "127.0.0.1")), int(case.get("port", 8988)))
    return None


def run_case(case: dict, home: str) -> dict:
    global CASE_HOME
    CASE_HOME = home or "/home/tester"
    case = live_expand(case, CASE_HOME)
    CALLS.clear()
    with injected(case):
        fn = case["fn"]
        if fn not in DISPATCH:
            raise AssertionError(f"未知 fn：{fn}")
        try:
            result = DISPATCH[fn](case)
        except Exception:  # noqa: BLE001 —— 异常分支**只冻类名**（见文件头）
            result = {"error": "<EXC>"}
        # 掩码必须在 `with` **里面**做：`SECRETS` 在退出时就被清空了。
        masked_result = _mask_obj(jsonable(result), CASE_HOME)
        masked_calls = _mask_obj(jsonable([dict(item) for item in CALLS]), CASE_HOME)
    CALLS.clear()
    return {"result": masked_result, "calls": masked_calls}


def build(cases: dict) -> dict:
    home = str(cases.get("home") or "/home/tester")
    ALL_SECRETS.clear()
    out = {}
    leaked = []
    for case in cases.get("cases", []):
        row = run_case(case, home)
        out[case["id"]] = row
        blob = json.dumps(row, ensure_ascii=False)
        forbidden = [item for item in _live_sensitive() if item != home]
        leaked.extend(f"{case['id']}:<敏感值 {len(needle)} 字符>"
                      for needle in forbidden if needle in blob)
    _assert_restored()
    if leaked:
        raise AssertionError("敏感值泄漏进金标：" + "、".join(leaked))
    return {
        "note": "由 regen.py 跑参考实现（`src/deployfix/engine.py` 621 行）生成；"
                "注入面：假文件系统（读写两面 + mkdir/replace/unlink）、假 os（open/write/close/chmod）"
                "、假子进程（argv + 完整 env + start_new_session + close_fds + stdout/stderr 目标 + "
                "poll/terminate/kill/wait）、假端口探测（host, port）、假 HTTP（URL + timeout + "
                "trust_env + 请求头）、假 pid/cmdline/signal、假时钟（monotonic + sleep → 轮询次数）、"
                "假 environ、假 sys、假 logger（渲染后的整句）、假 APP_DIR、假 _CHILDREN。"
                "**一次真子进程、一次真连接、一次真写盘都没有**。"
                "异常分支只冻类名（掩码成 `<EXC>`）。敏感值（token / 真 home）已掩码，**不要手改**",
        "cases": out,
    }


def render(expected: dict) -> str:
    return json.dumps(expected, ensure_ascii=False, indent=2, sort_keys=True) + "\n"


def artifacts(cases: dict, *, out_dir: pathlib.Path | None = None) -> dict:
    target = pathlib.Path(out_dir) if out_dir else HERE
    return {target / "expected.json": render(build(cases))}


def _require_reference() -> None:
    """**默认红的闸门**：参考实现还没 import 就退出。"""
    if not hasattr(M, "engine_dir"):
        raise SystemExit("参考实现尚未 import：见 regen.py 的 import 段")


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--out-dir", default=str(HERE))
    ap.add_argument("--check", action="store_true")
    opts = ap.parse_args()

    _require_reference()
    cases = json.loads((HERE / "cases.json").read_text(encoding="utf-8"))
    files = artifacts(cases, out_dir=pathlib.Path(opts.out_dir))
    if opts.check:
        bad = [str(path) for path, want in files.items()
               if not path.exists() or path.read_text(encoding="utf-8") != want]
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
