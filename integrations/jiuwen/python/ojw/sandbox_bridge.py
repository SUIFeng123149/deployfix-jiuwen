"""沙箱桥（N3）：把 T2+ 命令下沉到 openJiuwen 沙箱执行。

## 四条硬边界（判据钉着，任何一条被放宽都算降低安全等级）

1. **T3 永不自动执行** —— 哪怕沙箱可用、哪怕调用方点名要跑；
2. **沙箱不可用 ⇒ 拒绝**，绝不退回进程内（静默降级 = 用户以为被隔离了，实际没有）；
3. **本层不判审批** —— 能走到这里说明引擎那侧已经批准过；本层只决定「在哪执行」；
4. **argv 语义直传**（见下方「第 4 条的准确措辞」）。

## 与 openJiuwen 的关系（2026-12-14 重写，按上游源码核对）

旧版本的 `_default_launcher()` 找的是 `core.sys_operation.sandbox.create_launcher` ——
**那个模块级函数在任何分支上都不存在**（`sandbox/__init__.py` 在 v0.1.21 与 main 上
都是 0 字节）。所以旧代码永远返回 None，「装没装 openJiuwen」根本不影响结论：它探测的
是一个不存在的符号。这一版按上游真实 API 重写。

上游 `launchers/` 只有 `PreDeploymentLauncher` 一个实现，它的 `launch()` 只做一件事：

    return LaunchedSandbox(base_url=config.base_url)

即**不启动任何进程**，连的是**已经在跑**的沙箱服务（AIO / JiuwenBox / Yuanrong）。
沙箱本体是仓库之外的东西（AIO 镜像 / JiuwenBox 服务），不是可以「补」的源代码。
所以本层的职责不是「造启动器」，而是：

1. 用 `PreDeployLauncherConfig(base_url=…, sandbox_type=…)` 把 `SysOperation` 指到服务；
2. 通过 `sys_op.shell().execute_cmd()` 执行；
3. **拿不到结果就拒绝**，绝不退回进程内。

## 第 4 条的准确措辞（argv 与 shell 的关系）

上游 `aio` provider 内部固定用 `/bin/bash -lc` 包一层（`_build_wrapped_command`），
再套 `{ …; } 2> >(sed …)` 把 stderr 打标。这一层**不在我们手里**，所以旧措辞
「不经过 shell」已经不准确了。本层的承诺改成可验证的**语义等价**：

- 我们自己用 `shlex.join(argv)` 做 POSIX 引号化，再自检 `shlex.split(join(argv)) == argv`；
- 传输层那层 bash 只承担「把引号过的串原样交给内核」，不承担解释；
- 判据是往返可逆（测试钉住），而不是「字面上没有 shell 进程」。

## 环境变量

| 名字 | 默认 | 含义 |
|---|---|---|
| `DEPLOYFIX_JIUWEN_SANDBOX` | 关 | 总开关；关着时本层不探测、直接拒绝 |
| `DEPLOYFIX_JIUWEN_SANDBOX_BASE_URL` | `http://127.0.0.1:8080` | 沙箱服务地址（AIO 默认端口） |
| `DEPLOYFIX_JIUWEN_SANDBOX_TYPE` | `aio` | `aio` / `jiuwenbox` / `yuanrong` |
| `DEPLOYFIX_JIUWEN_SANDBOX_TIMEOUT` | `60` | 单次执行超时（秒） |

## 纪律：不许打开的开关

`jiuwenbox` provider 有一个 `fallback_on_failure`，打开后「远端整条链路失败就跑在 SDK 宿主上」
—— 那正是第 2 条边界明令禁止的静默降级。本层**从不**把它放进 `extra_params`，
并由测试 `test_extra_params_never_enable_host_fallback` 钉住。
"""
from __future__ import annotations

import asyncio
import os
import shlex
import threading
from dataclasses import dataclass
from typing import Any, Callable

#: 不传 tier 时按 T2（下沉档）处理 —— 默认放过等于把边界抹掉。
DEFAULT_TIER = 2

#: 单次执行默认超时（秒）。与引擎侧命令超时同族：宁可报超时，不许无限挂着。
DEFAULT_TIMEOUT_S = 60.0

#: 允许下沉的最低 T 级。
SANDBOX_TIER_FLOOR = 2

#: 拒绝原因码（判据逐条核对，不给自由文本留口子）。
REFUSAL_OUT_OF_SANDBOX = "OUT_OF_SANDBOX"
REFUSAL_TIER3 = "TIER3_NEVER_AUTO"
REFUSAL_UNAVAILABLE = "SANDBOX_UNAVAILABLE"

#: 总开关（与 Go 侧 `export.GatesFrom` 读的是同一个环境变量）。
GATE_ENV = "DEPLOYFIX_JIUWEN_SANDBOX"

#: Go 生产桥只接受这一条带前缀的机器可读结果行；上游日志行不得被当成结果。
RESULT_PREFIX = "DEPLOYFIX_SANDBOX_RESULT="

#: 沙箱服务地址。AIO 的官方镜像默认监听 8080（上游 Sandbox.md §4.2）。
ENV_BASE_URL = "DEPLOYFIX_JIUWEN_SANDBOX_BASE_URL"
DEFAULT_BASE_URL = "http://127.0.0.1:8080"

#: provider 类型（上游 `SandboxRegistry` 里注册的三个之一）。
ENV_SANDBOX_TYPE = "DEPLOYFIX_JIUWEN_SANDBOX_TYPE"
DEFAULT_SANDBOX_TYPE = "aio"

#: 单次执行超时（秒，环境变量可覆盖）。
ENV_TIMEOUT = "DEPLOYFIX_JIUWEN_SANDBOX_TIMEOUT"

#: 与 Go / 装配层同口径：只认这三个词。
TRUTHY = frozenset({"1", "true", "yes"})

#: 上游 launcher_type（`launchers/` 里唯一注册的那个）。
LAUNCHER_TYPE = "pre_deploy"

#: 容器隔离粒度：SYSTEM = 全进程共用一个沙箱（DEMO 只需要一个）。
CONTAINER_SCOPE = "system"

#: 空闲回收（秒）：交给上游 gateway 的 idle TTL。
IDLE_TTL_SECONDS = 600

#: 上游 gateway 的统一超时（建连 + 就绪）。
GATEWAY_TIMEOUT_S = 30

#: 异步调用在常驻 loop 上的等待上限（秒）。
_ASYNC_TIMEOUT_S = 300.0

_last_mode = "unknown"
_lock = threading.Lock()
_loop_obj = None  # type: Any | None
_loop_lock = threading.Lock()
_sysop = None  # type: Any | None
_sysop_error = ""


class SandboxRefused(RuntimeError):
    """一次被拒绝的下沉执行（带机器可判的 reason_code）。"""

    def __init__(self, reason_code: str, message: str = "") -> None:
        self.reason_code = reason_code
        super().__init__(message or reason_code)


@dataclass
class LauncherResult:
    """启动器的一次执行结局（只保留判据要用的字段）。"""

    exit_code: int
    stdout: str = ""
    stderr: str = ""


@dataclass
class Result:
    """本层对外的一次执行结局。sandboxed=True **只在真的拿到启动器结果之后**。"""

    exit_code: int
    stdout: str = ""
    stderr: str = ""
    sandboxed: bool = False


#: 启动器签名：argv 列表 + 超时秒 ⇒ LauncherResult。
Launcher = Callable[[list, float], LauncherResult]


def last_mode() -> str:
    """上一次执行实际走的路径：`jiuwen` / `refused`。"""
    return _last_mode


def _set_mode(mode: str) -> None:
    global _last_mode
    _last_mode = mode


def _env_truthy(raw) -> bool:
    return (raw or "").strip().lower() in TRUTHY


def gate_open(getenv=os.environ.get) -> bool:
    """`DEPLOYFIX_JIUWEN_SANDBOX` 是否打开（默认关）。"""
    return _env_truthy(getenv(GATE_ENV))


def build_config(getenv=os.environ.get) -> dict:
    """把环境变量折成一份**纯基本类型**的配置（不 import openjiuwen）。

    单独抽出来有两个理由：

    1. 配置口径能在**没装 openjiuwen 的机器上**被测试（判据不该依赖装没装）；
    2. `extra_params` 在这里被钉成空字典 —— **不许**出现 fallback_on_failure，
       那一条打开就等于允许「远端失败后在宿主上跑」，与第 2 条边界直接冲突。
    """
    base = (getenv(ENV_BASE_URL) or DEFAULT_BASE_URL).strip() or DEFAULT_BASE_URL
    kind = (getenv(ENV_SANDBOX_TYPE) or DEFAULT_SANDBOX_TYPE).strip() or DEFAULT_SANDBOX_TYPE
    raw_timeout = (getenv(ENV_TIMEOUT) or "").strip()
    try:
        timeout = float(raw_timeout) if raw_timeout else DEFAULT_TIMEOUT_S
    except ValueError:
        timeout = DEFAULT_TIMEOUT_S
    return {
        "launcher_type": LAUNCHER_TYPE,
        "base_url": base.rstrip("/"),
        "sandbox_type": kind,
        "container_scope": CONTAINER_SCOPE,
        "idle_ttl_seconds": IDLE_TTL_SECONDS,
        "gateway_timeout_seconds": GATEWAY_TIMEOUT_S,
        "command_timeout_seconds": timeout,
        "extra_params": {},
    }


def shell_command(argv) -> str:
    """把 argv 折成一条**往返可逆**的 POSIX 命令串。

    为什么不是「直接 join」：上游 `aio` provider 内部用 `/bin/bash -lc` 执行，
    裸 join 会让参数里的空格、分号、反引号被 bash 解释掉。逐项 `shlex.quote` 之后，
    `shlex.split` 能还原出**逐字节相同**的 argv —— 这就是第 4 条的判据。
    """
    return shlex.join([str(item) for item in argv])


def _loop():
    """进程级**常驻**事件循环（后台线程里跑）。

    与 `memory_backend._loop()` 同因：openJiuwen 的 HTTP 客户端绑在创建它的 loop 上，
    每次 `asyncio.run` 都会把连接池连同 loop 一起关掉。
    """
    global _loop_obj
    with _loop_lock:
        if _loop_obj is None or _loop_obj.is_closed():
            loop = asyncio.new_event_loop()
            thread = threading.Thread(target=loop.run_forever, daemon=True,
                                      name="ojw-sandbox-loop")
            thread.start()
            _loop_obj = loop
        return _loop_obj


def _run_async(value):
    """把 coroutine 在常驻 loop 里跑完；不是 coroutine 就原样返回。"""
    if not asyncio.iscoroutine(value):
        return value
    future = asyncio.run_coroutine_threadsafe(value, _loop())
    return future.result(_ASYNC_TIMEOUT_S)


def _register_providers() -> None:
    """把 openJiuwen 的沙箱 provider 真正注册进 `SandboxRegistry`。

    **这一步不能省，而且不报错**（2026-12-14 实测）：只 `import openjiuwen` 的话
    `SandboxRegistry._operations` 是空的 —— 因为 provider 只写在
    `openjiuwen/extensions/...` 里，而那条路径**没有任何自动导入**
    （`sandbox/__init__.py` 是 0 字节）。不导入就直接 `execute_cmd()`，拿到的是：

        Sandbox type aio does not support operation shell

    看着像「aio 不支持 shell」，其实是「provider 根本没注册」。属于 README 里
    记的那一类**静默失效**（不抛栈，只是什么都不做）。
    """
    try:
        import openjiuwen.extensions.sys_operation.sandbox  # noqa: F401
    except BaseException:  # noqa: BLE001 - 老版本没有这个模块，按「没注册」处理
        return


def _build_sysop(config: dict):
    """按上游文档的标准姿势建一个 SANDBOX 模式的 SysOperation（会抛）。"""
    from openjiuwen.core.runner import Runner  # type: ignore
    from openjiuwen.core.sys_operation import (
        OperationMode,
        SandboxGatewayConfig,
        SysOperationCard,
    )
    from openjiuwen.core.sys_operation.config import (
        ContainerScope,
        PreDeployLauncherConfig,
        SandboxIsolationConfig,
    )

    _register_providers()
    _run_async(Runner.start())

    card = SysOperationCard(
        id="deployfix_sandbox",
        mode=OperationMode.SANDBOX,
        gateway_config=SandboxGatewayConfig(
            isolation=SandboxIsolationConfig(
                container_scope=ContainerScope(config["container_scope"]),
            ),
            launcher_config=PreDeployLauncherConfig(
                base_url=config["base_url"],
                sandbox_type=config["sandbox_type"],
                idle_ttl_seconds=config["idle_ttl_seconds"],
                extra_params=dict(config["extra_params"]),
            ),
            timeout_seconds=config["gateway_timeout_seconds"],
        ),
    )
    result = Runner.resource_mgr.add_sys_operation(card)
    is_ok = getattr(result, "is_ok", None)
    if callable(is_ok) and not is_ok():
        raise RuntimeError("add_sys_operation 失败：" + str(result))
    return Runner.resource_mgr.get_sys_operation(card.id)


def _ensure_sysop(getenv=os.environ.get):
    """拿（并缓存）一个 SysOperation。任何一步失败都返回 (None, 原因)，**不抛**。"""
    global _sysop, _sysop_error
    with _lock:
        if _sysop is not None:
            return _sysop, ""
        if _sysop_error:
            return None, _sysop_error
        if not gate_open(getenv):
            _sysop_error = GATE_ENV + " 未打开"
            return None, _sysop_error
        config = build_config(getenv)
        where = config["base_url"]
        try:
            sysop = _build_sysop(config)
        except BaseException as exc:  # noqa: BLE001 - 探测不许抛
            _sysop_error = "沙箱不可用（" + where + "）：" + str(exc)
            return None, _sysop_error
        _sysop = sysop
        _sysop_error = ""
        return _sysop, ""


def describe(getenv=os.environ.get) -> dict:
    """当前沙箱配置与可用性的**如实**快照（判据与排障都读它）。"""
    config = build_config(getenv)
    sysop, error = _ensure_sysop(getenv)
    return {
        "gate_open": gate_open(getenv),
        "base_url": config["base_url"],
        "sandbox_type": config["sandbox_type"],
        "launcher_type": config["launcher_type"],
        "available": sysop is not None,
        "error": error,
        "last_mode": _last_mode,
    }


def _execute_via(sysop, argv, timeout: float, cwd: str | None = None) -> LauncherResult:
    """通过上游 `shell().execute_cmd()` 执行一次（会抛）。"""
    shell = sysop.shell()
    if shell is None:
        raise RuntimeError("SysOperation 没有 shell 操作（provider 未注册？）")
    result = _run_async(shell.execute_cmd(
        command=shell_command(argv),
        cwd=cwd or ".",
        timeout=max(1, int(timeout)),
    ))
    data = getattr(result, "data", None)
    if data is None:
        message = getattr(result, "message", "") or "无 data"
        raise RuntimeError("沙箱返回空结果：" + str(message))
    raw_exit = getattr(data, "exit_code", None)
    return LauncherResult(
        exit_code=int(raw_exit) if raw_exit is not None else -1,
        stdout=str(getattr(data, "stdout", "") or ""),
        stderr=str(getattr(data, "stderr", "") or ""),
    )


def probe(timeout: float = 20.0, *, getenv=os.environ.get, gate_open_override=False):
    """真的跑一条 echo 来判断沙箱可用（判据用）。

    只「能构造出对象」不算可用 —— 那个对象在服务没起的时候照样建得出来，
    第一次执行才失败。所以判据必须是一次**真往返**。
    """
    def probe_gate(key):
        if key == GATE_ENV and gate_open_override:
            return "1"
        return getenv(key)

    sysop, error = _ensure_sysop(probe_gate)
    if sysop is None:
        return False, error or "沙箱不可用"
    try:
        outcome = _execute_via(sysop, ["echo", "deployfix-sandbox-probe"], timeout)
    except BaseException as exc:  # noqa: BLE001 - 探测不许抛
        return False, "探针执行失败：" + str(exc)
    marker = "deployfix-sandbox-probe"
    if outcome.exit_code != 0:
        return False, "探针退出码 " + str(outcome.exit_code) + "：" + (outcome.stderr or outcome.stdout)
    if marker not in outcome.stdout:
        return False, "探针输出不含标记：" + repr(outcome.stdout)
    return True, "ok"


def _default_launcher(getenv=os.environ.get):
    """按上游真实 API 造一个启动器；任一步不满足就返回 None（**不抛**）。"""
    if not gate_open(getenv):
        return None
    sysop, _error = _ensure_sysop(getenv)
    if sysop is None:
        return None

    def run(argv, timeout, cwd=None):
        return _execute_via(sysop, argv, timeout, cwd)

    return run


#: 装配层注入的实现；None ⇒ 每次执行时再尝试默认启动器。
_launcher = None  # type: Launcher | None
#: 装配层是否显式说过「就是没有启动器」（单测用它模拟不可用）。
_explicitly_unavailable = False


def install(*, launcher=None) -> None:
    """装配层用它接真实启动器（单测用它换成假件）。

    传 `launcher=None` 表示**显式声明不可用** —— 之后每次执行都会拒绝，
    不会再去尝试默认启动器。这一条是判据 N3-b 的入口。
    """
    global _launcher, _explicitly_unavailable
    _launcher = launcher
    _explicitly_unavailable = launcher is None


def reset() -> None:
    """丢掉全部缓存（注入的假件 + 构造失败的记忆 + 上一次的 mode）。

    连 `_last_mode` 一起清，是因为它读的是「上一次执行」——单测之间留着上一次的
    `refused`，会让「这次根本没跑」与「这次被拒绝」混成一团。
    """
    global _launcher, _explicitly_unavailable, _sysop, _sysop_error, _last_mode
    with _lock:
        _launcher = None
        _explicitly_unavailable = False
        _sysop = None
        _sysop_error = ""
        _last_mode = "unknown"


def _resolve_launcher():
    if _explicitly_unavailable:
        return None
    if _launcher is not None:
        return _launcher
    return _default_launcher()


def execute(argv, *, sandboxed: bool = True, tier: int = DEFAULT_TIER,
            timeout: float = DEFAULT_TIMEOUT_S, cwd: str | None = None) -> Result:
    """下沉执行一次命令。

    拒绝顺序是判据：**先判 T3、再判沙箱、最后才执行** ——
    先查沙箱会让「T3 + 沙箱可用」跑起来，那正是最不该发生的一种。
    """
    if tier >= 3:
        _set_mode("refused")
        raise SandboxRefused(REFUSAL_TIER3, "T3 危险命令永不自动执行（沙箱里也不执行）")
    if not sandboxed or tier < SANDBOX_TIER_FLOOR:
        _set_mode("refused")
        raise SandboxRefused(REFUSAL_OUT_OF_SANDBOX,
                             "拒绝：T" + str(tier) + " 命令不在下沉范围（只有 T2+ 才进沙箱）")
    launcher = _resolve_launcher()
    if launcher is None:
        _set_mode("refused")
        _sysop, error = _ensure_sysop()
        detail = "（" + error + "）" if error else ""
        raise SandboxRefused(REFUSAL_UNAVAILABLE,
                             "沙箱不可用：拒绝执行（不退回进程内）" + detail)
    try:
        if cwd is None:
            outcome = launcher(list(argv), timeout)
        else:
            outcome = launcher(list(argv), timeout, cwd=cwd)
    except BaseException as exc:  # noqa: BLE001 - 启动器失败一律折成不可用
        _set_mode("refused")
        raise SandboxRefused(REFUSAL_UNAVAILABLE, "沙箱不可用：" + str(exc)) from exc
    _set_mode("jiuwen")
    return Result(exit_code=outcome.exit_code, stdout=outcome.stdout,
                  stderr=outcome.stderr, sandboxed=True)


def run_with_timeout(fn, timeout_s: float):
    """在守护线程里跑 fn，超时即放弃（与记忆桥同口径，不拖住进程退出）。"""
    box = {}

    def target():
        try:
            box["value"] = fn()
        except BaseException as exc:  # noqa: BLE001
            box["error"] = exc

    worker = threading.Thread(target=target, daemon=True)
    worker.start()
    worker.join(timeout_s)
    if worker.is_alive():
        raise TimeoutError("沙箱执行超过 " + str(timeout_s) + "s")
    if "error" in box:
        raise box["error"]
    return box.get("value")


def main(argv=None) -> int:
    """判据脚本入口：`--probe`、`--exec <argv...>` 或 JSON stdin 驱动的 `--call`。

    `--call` 无论成功或拒绝都只输出一条带前缀的结果帧并返回 0，这样 Go 侧能
    忽略之前的 openJiuwen stdout 日志并从帧里得到明确拒绝原因。
    """
    import json
    import sys

    args = list(sys.argv[1:] if argv is None else argv)
    gate_open_override = "--gate-open" in args
    args = [arg for arg in args if arg != "--gate-open"]
    if args and args[0] == "--call":
        # Keep only the machine-readable frame on stdout. Upstream startup logs
        # can otherwise precede it and make the Go whole-stdout parser fail.
        protocol_stdout = sys.stdout
        sys.stdout = sys.stderr
    else:
        protocol_stdout = sys.stdout
    if not args or args[0] in {"-h", "--help"}:
        print("用法：python -m ojw.sandbox_bridge "
              "[--describe | --probe | --exec <argv...> | --call]")
        return 2 if not args else 0
    command = args[0]
    if command == "--describe":
        def describe_gate(key):
            if key == GATE_ENV and gate_open_override:
                return "1"
            return os.environ.get(key)

        print(json.dumps(describe(describe_gate), ensure_ascii=False, indent=2))
        return 0
    if command == "--probe":
        ok, detail = probe(gate_open_override=gate_open_override)
        status = "PASS" if ok else "FAIL"
        print("sandbox_probe=" + status + " detail=" + detail)
        return 0 if ok else 1
    if command == "--exec":
        target = args[1:]
        if not target:
            print("--exec 需要至少一个参数")
            return 2
        try:
            result = execute(target, sandboxed=True, tier=DEFAULT_TIER)
        except SandboxRefused as exc:
            print("sandbox_exec=REFUSED reason=" + exc.reason_code + " detail=" + str(exc))
            return 1
        print("sandbox_exec=OK exit=" + str(result.exit_code) +
              " sandboxed=" + str(result.sandboxed))
        sys.stdout.write(result.stdout)
        if result.stderr:
            sys.stderr.write(result.stderr)
        return 0 if result.exit_code == 0 else 1
    if command == "--call":
        try:
            request = json.load(sys.stdin)
            request_timeout = float(request["timeout"])
            result = run_with_timeout(
                lambda: execute(
                    request["argv"],
                    sandboxed=True,
                    tier=int(request["tier"]),
                    timeout=request_timeout,
                    cwd=str(request.get("dir") or "") or None,
                ),
                request_timeout,
            )
            reply = {
                "ok": True,
                "exit_code": result.exit_code,
                "stdout": result.stdout,
                "stderr": result.stderr,
                "sandboxed": result.sandboxed,
            }
        except SandboxRefused as exc:
            reply = {
                "ok": False,
                "reason": exc.reason_code,
                "detail": str(exc),
                "sandboxed": False,
            }
        except TimeoutError as exc:
            reply = {
                "ok": False,
                "reason": REFUSAL_UNAVAILABLE,
                "detail": str(exc),
                "sandboxed": False,
            }
        except BaseException as exc:
            reply = {
                "ok": False,
                "reason": REFUSAL_UNAVAILABLE,
                "detail": str(exc),
                "sandboxed": False,
            }
        sys.stdout = protocol_stdout
        print(RESULT_PREFIX + json.dumps(reply, ensure_ascii=False))
        return 0
    print("未知子命令：" + command)
    return 2


if __name__ == "__main__":  # pragma: no cover
    raise SystemExit(main())
