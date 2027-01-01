from __future__ import annotations

import asyncio
import os
import shlex
import threading
import time
from dataclasses import dataclass
from typing import Any, Callable

DEFAULT_TIER = 2

#: 单次执行默认超时（秒）。与引擎侧命令超时同族：宁可报超时，不许无限挂着。
DEFAULT_TIMEOUT_S = 60.0

#: 允许下沉的最低 T 级。
SANDBOX_TIER_FLOOR = 2

REFUSAL_OUT_OF_SANDBOX = "OUT_OF_SANDBOX"
REFUSAL_TIER3 = "TIER3_NEVER_AUTO"
REFUSAL_UNAVAILABLE = "SANDBOX_UNAVAILABLE"
REFUSAL_BACKGROUND_EXITED = "SANDBOX_BACKGROUND_EXITED"

#: 总开关（与 Go 侧 `export.GatesFrom` 读的是同一个环境变量）。
GATE_ENV = "DEPLOYFIX_JIUWEN_SANDBOX"

#: Go 生产桥只接受这一条带前缀的机器可读结果行；上游日志行不得被当成结果。
RESULT_PREFIX = "DEPLOYFIX_SANDBOX_RESULT="

ENV_BASE_URL = "DEPLOYFIX_JIUWEN_SANDBOX_BASE_URL"
DEFAULT_BASE_URL = "http://127.0.0.1:8080"

#: provider 类型（上游 `SandboxRegistry` 里注册的三个之一）。
ENV_SANDBOX_TYPE = "DEPLOYFIX_JIUWEN_SANDBOX_TYPE"
DEFAULT_SANDBOX_TYPE = "aio"
DEFAULT_WORKDIR = "/home/gem/deployfix/project"
ENV_PROJECT = "DEPLOYFIX_JIUWEN_SANDBOX_PROJECT"
ENV_WORKDIR = "DEPLOYFIX_JIUWEN_SANDBOX_WORKDIR"
#: Host path of the project currently being deployed (set by the Go bridge).
_PROJECT_ROOT = ""
#: Optional test seam; production uses ``sync_project_to_sandbox`` when None.
_PROJECT_SYNC = None

#: 单次执行超时（秒，环境变量可覆盖）。
ENV_TIMEOUT = "DEPLOYFIX_JIUWEN_SANDBOX_TIMEOUT"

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

    exit_code: int
    stdout: str = ""
    stderr: str = ""
    sandboxed: bool = False
    pid: int = 0


Launcher = Callable[[list, float], LauncherResult]

BackgroundLauncher = Callable[[list, str], str]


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
    return shlex.join([str(item) for item in argv])


def _loop():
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


def _is_inside_project(host_root: str, cwd: str) -> bool:
    try:
        root = os.path.normcase(os.path.abspath(str(host_root)))
        target = os.path.normcase(os.path.abspath(str(cwd)))
        return os.path.commonpath([root, target]) == root
    except (OSError, ValueError):
        return False


def _is_host_workspace_path(value: str) -> bool:
    """Return True when a host cwd must be mapped into the Linux sandbox."""
    text = str(value or "").strip()
    if len(text) >= 2 and text[1] == ":" and text[0].isalpha():
        return True
    if _PROJECT_ROOT and os.path.isabs(text):
        try:
            root = os.path.abspath(_PROJECT_ROOT)
            target = os.path.abspath(text)
            return os.path.commonpath([root, target]) == root
        except (OSError, ValueError):
            return False
    return False


def _sandbox_project_target(cwd: str) -> tuple[str, str]:
    """Map a host work directory to the isolated AIO workspace."""
    root = _PROJECT_ROOT or os.environ.get(ENV_PROJECT) or os.path.abspath(cwd)
    target = (os.environ.get(ENV_WORKDIR) or DEFAULT_WORKDIR).rstrip("/")
    return os.path.abspath(str(root).replace("\\", "/")), target


def _sync_skip_dirs() -> set[str]:
    return {
        ".git", ".hg", ".svn", ".venv", ".venv-ojw", "node_modules",
        "__pycache__", ".deployfix", ".mypy_cache", ".pytest_cache",
        ".ruff_cache", ".tox", ".nox", ".idea", ".vscode", ".next",
        ".nuxt", ".parcel-cache", ".turbo", "dist", "build", "coverage",
        "docs", "doc", "docs_src", "site-packages",
    }


def _sync_skip_files() -> set[str]:
    return {
        "package-lock.json", "yarn.lock", "pnpm-lock.yaml", "poetry.lock",
        "uv.lock", "Pipfile.lock", "composer.lock", "Cargo.lock",
        "go.sum", "go.work.sum",
    }


def _sync_skip_suffixes() -> tuple[str, ...]:
    return (
        ".pyc", ".pyo", ".pyd", ".so", ".dll", ".dylib", ".exe",
        ".mp3", ".mp4", ".mov", ".avi", ".wav", ".webm",
        ".zip", ".tar", ".gz", ".bz2", ".xz", ".7z", ".rar",
        ".jar", ".class", ".o", ".a", ".lib", ".pdf", ".doc", ".docx",
        ".xls", ".xlsx", ".ppt", ".pptx", ".psd", ".sqlite", ".db",
    )


def _sync_priority(rel: str) -> tuple[int, str]:
    name = rel.rsplit("/", 1)[-1].lower()
    lower = rel.lower()
    if name in {
        "deploy.sh", "dockerfile", "docker-compose.yml", "docker-compose.yaml",
        "compose.yml", "compose.yaml", "makefile", "procfile",
        "pyproject.toml", "requirements.txt", "setup.py", "setup.cfg",
        "package.json", "pom.xml", "build.gradle", "go.mod", "cargo.toml",
        "uv.lock", "requirements-dev.txt", "environment.yml",
    }:
        return (0, rel)
    if name in {"pyproject.toml", "requirements.txt", "package.json", "pom.xml"}:
        return (0, rel)
    if lower.startswith(("src/", "app/", "lib/", "cmd/", "api/", "backend/", "frontend/", "server/")):
        return (1, rel)
    return (2, rel)


def _select_sync_files(root, max_files: int = 1200, max_bytes: int = 64 * 1024 * 1024):
    """Pick a deterministic, deploy-relevant subset without flooding the gateway.

    The previous uploader sent up to 1200 files one by one, with a separate
    HTTP round trip for every file. Big repositories (for example FastAPI with
    its translated documentation and test fixtures) would spend minutes there
    and fail with WinError 10060 halfway through. Here we instead prefer entry
    points, manifests and source code, cap the archive size, and send it in a
    handful of batch requests.
    """
    from pathlib import Path as _Path

    root = _Path(root)
    candidates = []
    total = 0
    skipped = {"dir": 0, "file": 0, "size": 0, "limit": 0}
    skip_dirs = _sync_skip_dirs()
    skip_files = _sync_skip_files()
    skip_suffixes = _sync_skip_suffixes()
    for base, dirs, names in os.walk(root):
        kept_dirs = []
        for name in dirs:
            if name in skip_dirs or name.startswith("."):
                skipped["dir"] += 1
            else:
                kept_dirs.append(name)
        dirs[:] = kept_dirs
        for name in names:
            source = _Path(base) / name
            rel = source.relative_to(root).as_posix()
            lower = rel.lower()
            if lower.startswith((".github/", ".gitlab/", ".circleci/", ".devcontainer/")):
                skipped["dir"] += 1
                continue
            try:
                if source.is_symlink() or not source.is_file():
                    skipped["file"] += 1
                    continue
                size = source.stat().st_size
            except OSError:
                skipped["file"] += 1
                continue
            if name.lower() in skip_files or name.lower().endswith(skip_suffixes):
                skipped["size"] += 1
                continue
            if size > 4 * 1024 * 1024 or total + size > max_bytes:
                skipped["limit"] += 1
                continue
            candidates.append((_sync_priority(rel), rel, source, size))
            total += size
    candidates.sort()
    chosen = candidates[:max_files]
    skipped["limit"] += max(0, len(candidates) - len(chosen))
    files = [row[2] for row in chosen]
    return files, skipped


def _make_sync_archive(files, root) -> bytes:
    """Build a deterministic tar.gz in memory from the selected files."""
    import gzip
    import io
    import tarfile

    buffer = io.BytesIO()
    with gzip.GzipFile(fileobj=buffer, mode="wb", mtime=0) as gz:
        with tarfile.open(fileobj=gz, mode="w") as archive:
            for source in files:
                rel = source.relative_to(root).as_posix()
                info = tarfile.TarInfo("project/" + rel)
                raw = source.read_bytes()
                info.size = len(raw)
                info.mode = 0o755 if rel.endswith(".sh") else 0o644
                info.mtime = 0
                archive.addfile(info, io.BytesIO(raw))
    return buffer.getvalue()


def _sync_with_archive(sysop, root, target: str, files, timeout: float) -> dict:
    """Upload the project as one archive and unpack it inside the sandbox.

    A single shell call avoids hundreds of JSON file writes through the AIO
    gateway (each write a separate HTTP request with a 30s timeout). The
    archive is chunked into base64 literals below the HTTP body size limit and
    reassembled by the Python one-liner before extraction.
    """
    import base64

    archive = _make_sync_archive(files, root)
    encoded = base64.b64encode(archive).decode("ascii")
    chunk_size = 512 * 1024
    chunks = [encoded[i:i + chunk_size] for i in range(0, len(encoded), chunk_size)]
    destination = target.rstrip("/")
    script = (
        "import base64, io, os, tarfile, sys\n"
        "target = " + repr(destination) + "\n"
        "os.makedirs(target, exist_ok=True)\n"
        "parts = []\n"
        "for value in " + repr(chunks) + ":\n"
        "    parts.append(base64.b64decode(value))\n"
        "payload = b''.join(parts)\n"
        "with tarfile.open(fileobj=io.BytesIO(payload), mode='r:gz') as archive:\n"
        "    for member in archive.getmembers():\n"
        "        name = member.name\n"
        "        if not name.startswith('project/'):\n"
        "            continue\n"
        "        name = name[len('project/'):]\n"
        "        if not name or name.startswith('/') or '..' in name.split('/'):\n"
        "            continue\n"
        "        member.name = name\n"
        "        archive.extract(member, target)\n"
        "print('DEPLOYFIX_SYNC_FILES=' + str(" + str(len(files)) + "))\n"
    )
    if len(script) > 3 * 1024 * 1024:
        # Keep individual shell requests bounded; large archives are rare and
        # the write_file path can still carry them safely.
        raise RuntimeError("同步归档过大（" + str(len(script)) + " 字节）")
    outcome = _execute_via(sysop, ["python3", "-c", script], timeout)
    if outcome.exit_code != 0:
        detail = (outcome.stderr or outcome.stdout or "").strip()
        raise RuntimeError("批量同步到沙箱失败（exit=" + str(outcome.exit_code) + "）：" + detail[-800:])
    if "DEPLOYFIX_SYNC_FILES=" not in (outcome.stdout or ""):
        raise RuntimeError("批量同步没有返回确认标记：" + (outcome.stdout or "")[-400:])
    return {"target": destination, "files": len(files), "bytes": len(archive)}

def _sync_by_write_file(sysop, root, target: str, files, timeout: float) -> dict:
    """Compatibility fallback when only the file API is available."""
    del timeout
    from pathlib import Path as _Path
    import base64 as _base64

    fs = sysop.fs()
    if fs is None:
        raise RuntimeError("SysOperation 没有 fs 操作，无法同步项目")
    errors = []
    binary_markers = 0
    total = 0
    for source in files:
        rel = source.relative_to(root).as_posix()
        dest = target + "/" + rel
        try:
            raw = source.read_bytes()
            total += len(raw)
            try:
                content = raw.decode("utf-8")
                if "\r\n" in content:
                    content = content.replace("\r\n", "\n")
                mode = "text"
            except UnicodeDecodeError:
                content = "__DEPLOYFIX_B64__" + _base64.b64encode(raw).decode("ascii")
                mode = "text"
                binary_markers += 1
            try:
                awaitable = fs.write_file(path=dest, content=content, mode=mode,
                                           prepend_newline=False, append_newline=False,
                                           append=False, create_if_not_exist=True)
                result = _run_async(awaitable)
                code = getattr(result, "code", 0)
                if code not in (0, None):
                    errors.append(rel + ": " + str(getattr(result, "message", "") or code))
                    if len(errors) >= 3:
                        break
            except BaseException as exc:  # noqa: BLE001
                errors.append(rel + ": " + str(exc))
                if len(errors) >= 3:
                    break
        except OSError as exc:
            errors.append(rel + ": " + str(exc))
            if len(errors) >= 3:
                break
    if errors:
        raise RuntimeError("项目同步到沙箱失败：" + "; ".join(errors))
    return {"target": target, "files": len(files), "bytes": total,
            "binary_markers": binary_markers}


def sync_project_to_sandbox(sysop, host_root: str, target: str = DEFAULT_WORKDIR,
                            timeout: float = 120.0) -> dict:
    from pathlib import Path as _Path

    root = _Path(os.path.abspath(host_root))
    if not root.is_dir():
        raise RuntimeError("项目目录不存在，无法同步到沙箱：" + str(root))
    files, skipped = _select_sync_files(root)
    if not files:
        raise RuntimeError("项目里没有可同步的文件：" + str(root))

    last_error: BaseException | None = None
    shell_error: BaseException | None = None
    if getattr(sysop, "shell", None) is not None:
        for attempt in range(2):
            try:
                data = _sync_with_archive(sysop, root, target, files, timeout)
                data.update({"binary_markers": 0, "skipped": skipped,
                             "mode": "archive"})
                _clear_marker_cache(target)
                return data
            except BaseException as exc:  # noqa: BLE001
                shell_error = exc
                if attempt == 0:
                    time.sleep(0.6)
    if getattr(sysop, "fs", None) is not None:
        try:
            data = _sync_by_write_file(sysop, root, target, files, timeout)
            data.update({"skipped": skipped, "mode": "write_file"})
            _clear_marker_cache(target)
            return data
        except BaseException as exc:  # noqa: BLE001
            last_error = exc
    detail = last_error or shell_error or RuntimeError("SysOperation 没有可用的同步接口")
    if shell_error is not None and last_error is not None:
        detail = RuntimeError(str(last_error) + " / " + str(shell_error))
    raise RuntimeError("项目同步到沙箱失败：" + str(detail)) from detail

_BINARY_MARKER_PREFIX = "__DEPLOYFIX_B64__"
_SYNCED_TARGETS: dict[str, int] = {}
_SYNC_LOCK = threading.Lock()


def _clear_marker_cache(target: str) -> None:
    """Forget a previous sync so the next command materializes its files."""
    with _SYNC_LOCK:
        _SYNCED_TARGETS.pop(str(target).rstrip("/"), None)


def _materialize_binary_markers(sysop, target: str, timeout: float = 60.0) -> int:
    key = str(target).rstrip("/")
    with _SYNC_LOCK:
        if _SYNCED_TARGETS.get(key):
            return 0
    script = r"""import base64, os, sys
root = sys.argv[1]
prefix = sys.argv[2]
count = 0
for base, dirs, names in os.walk(root):
    dirs[:] = [d for d in dirs if d not in ('.git', '.venv', 'node_modules', '__pycache__')]
    for name in names:
        path = os.path.join(base, name)
        try:
            with open(path, 'rb') as fh:
                raw = fh.read()
            if not raw.startswith(prefix.encode('ascii')):
                continue
            payload = raw[len(prefix):]
            data = base64.b64decode(payload, validate=True)
            with open(path, 'wb') as fh:
                fh.write(data)
            count += 1
        except Exception as exc:
            print('marker skip ' + path + ': ' + str(exc), file=sys.stderr)
print('DEPLOYFIX_BINARY_MARKERS=' + str(count))
"""
    try:
        outcome = _execute_via(sysop, ["python3", "-c", script, key,
                                       _BINARY_MARKER_PREFIX], timeout)
    except BaseException:
        # Text-only projects still need no materialization; if the helper is
        # unavailable the uploader already refused every real upload failure.
        return 0
    if outcome.exit_code != 0:
        return 0
    with _SYNC_LOCK:
        _SYNCED_TARGETS[key] = 1
    return 1


def probe(timeout: float = 20.0, *, getenv=os.environ.get, gate_open_override=False):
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
    if not gate_open(getenv):
        return None
    sysop, _error = _ensure_sysop(getenv)
    if sysop is None:
        return None

    def run(argv, timeout, cwd=None):
        return _execute_via(sysop, argv, timeout, cwd)

    run.background = lambda argv, cwd: _background_launch_command(argv, cwd)
    return run


def _background_launch_command(argv, cwd: str | None = None) -> str:
    import secrets
    cwd = str(cwd or ".")
    marker = "/tmp/.deployfix-bg-" + secrets.token_hex(6)
    log = marker + ".log"
    quoted = shlex.join([str(item) for item in argv])
    return (
        "cd " + shlex.quote(cwd) + " && "
        "nohup setsid sh -c " + shlex.quote("exec " + quoted) +
        " </dev/null >" + shlex.quote(log) + " 2>&1 & "
        "pid=$!; echo __DEPLOYFIX_BG_PID__=$pid; "
        "sleep 1; if kill -0 \"$pid\" 2>/dev/null; then "
        "echo __DEPLOYFIX_BG_ALIVE__=1; else "
        "echo __DEPLOYFIX_BG_ALIVE__=0; echo __DEPLOYFIX_BG_LOG__; "
        "cat " + shlex.quote(log) + "; fi"
    )


_launcher = None  # type: Launcher | None
#: 装配层是否显式说过「就是没有启动器」（单测用它模拟不可用）。
_explicitly_unavailable = False


def install(*, launcher=None) -> None:
    global _launcher, _explicitly_unavailable
    _launcher = launcher
    _explicitly_unavailable = launcher is None


def reset() -> None:
    global _launcher, _explicitly_unavailable, _sysop, _sysop_error, _last_mode, _PROJECT_ROOT
    with _lock:
        _launcher = None
        _explicitly_unavailable = False
        _sysop = None
        _sysop_error = ""
        _last_mode = "unknown"
        _PROJECT_ROOT = ""


def _resolve_launcher():
    if _explicitly_unavailable:
        return None
    if _launcher is not None:
        return _launcher
    return _default_launcher()


FOREGROUND_CAP_S = 45.0


def _bounded_foreground_timeout(timeout: float) -> float:
    try:
        value = float(timeout or DEFAULT_TIMEOUT_S)
    except (TypeError, ValueError):
        value = DEFAULT_TIMEOUT_S
    return max(5.0, min(value, FOREGROUND_CAP_S))


def execute(argv, *, sandboxed: bool = True, tier: int = DEFAULT_TIER,
            timeout: float = DEFAULT_TIMEOUT_S, cwd: str | None = None,
            background: bool = False) -> Result:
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

    effective_cwd = cwd
    sync_runner = globals().get("_PROJECT_SYNC")
    need_sync = bool(cwd and _is_host_workspace_path(cwd))
    if need_sync and sync_runner is None and _launcher is None and not _explicitly_unavailable:
        sync_runner = sync_project_to_sandbox
    if need_sync and not _is_inside_project(
            _PROJECT_ROOT or os.environ.get(ENV_PROJECT) or os.path.abspath(cwd), cwd):
        _set_mode("refused")
        raise SandboxRefused(
            REFUSAL_UNAVAILABLE,
            "命令工作目录不在已同步项目内，拒绝执行（不退回宿主）：" + str(cwd))
    if need_sync and sync_runner is not None:
        # An injected test sync may not need a real SysOperation. Production
        # always needs the real one; missing it is an explicit refusal.
        if _PROJECT_SYNC is None:
            sysop, error = _ensure_sysop()
        else:
            sysop, error = object(), ""
        if sysop is None:
            _set_mode("refused")
            raise SandboxRefused(REFUSAL_UNAVAILABLE,
                                 "宿主项目无法同步到沙箱，拒绝原地执行：" + (error or "沙箱不可用"))
        try:
            host_root, target = _sandbox_project_target(cwd)
            sync_timeout = min(120.0, max(5.0, float(timeout or 60.0)))
            synced = run_with_timeout(
                lambda: sync_runner(sysop, host_root, target, sync_timeout),
                sync_timeout + 2.0,
            )
            if not synced or not synced.get("target"):
                raise RuntimeError("项目同步未返回有效目标目录")
            host_cwd = os.path.abspath(cwd).replace("\\", "/")
            host_root_norm = host_root.replace("\\", "/").rstrip("/")
            if host_cwd == host_root_norm:
                effective_cwd = str(synced["target"])
            elif host_cwd.startswith(host_root_norm + "/"):
                effective_cwd = (str(synced["target"]) + "/" +
                                 host_cwd[len(host_root_norm) + 1:])
            else:
                raise RuntimeError("工作目录不在已同步项目内：" + cwd)
        except SandboxRefused:
            raise
        except BaseException as exc:  # noqa: BLE001
            _set_mode("refused")
            raise SandboxRefused(REFUSAL_UNAVAILABLE,
                                 "宿主项目无法同步到沙箱，拒绝执行：" + str(exc)) from exc
    if need_sync and _launcher is None and not _explicitly_unavailable:
        _materialize_binary_markers(sysop, target, min(60.0, max(5.0, float(timeout or 60.0))))
    background_hook = getattr(launcher, "background", None) if background else None
    try:
        if background_hook is not None:
            snippet = background_hook(list(argv), effective_cwd or ".")
            outcome = launcher(["/bin/sh", "-c", snippet], max(20.0, min(float(timeout or 60.0), 45.0)))
        else:
            bounded = _bounded_foreground_timeout(timeout)
            if effective_cwd is None:
                outcome = launcher(list(argv), bounded)
            else:
                outcome = launcher(list(argv), bounded, cwd=effective_cwd)
            if getattr(outcome, "exit_code", 0) == 124:
                outcome.stdout = ((outcome.stdout or "") +
                    "\n[deployfix] sandbox foreground command reached its " +
                    str(int(bounded)) + "s bound. If this command starts a " +
                    "long-running service, call exec_command again with " +
                    "background=true (and pass port=<service port>); do not " +
                    "wait on a foreground server. For long installs/builds, " +
                    "resume with a longer timeout or split the work.\n")
    except BaseException as exc:  # noqa: BLE001 - 启动器失败一律折成不可用
        _set_mode("refused")
        raise SandboxRefused(REFUSAL_UNAVAILABLE, "沙箱不可用：" + str(exc)) from exc
    _set_mode("jiuwen")
    pid = 0
    if background:
        import re
        found = re.search(r"__DEPLOYFIX_BG_PID__=(\d+)", outcome.stdout or "")
        alive = "__DEPLOYFIX_BG_ALIVE__=1" in (outcome.stdout or "")
        if not found or not alive:
            log = (outcome.stdout or "")[-1200:] + (outcome.stderr or "")[-800:]
            raise SandboxRefused(
                REFUSAL_BACKGROUND_EXITED,
                "后台服务在沙箱会话结束时退出，未形成可访问进程：" + log.strip())
        pid = int(found.group(1))
        if outcome.exit_code != 0:
            outcome.exit_code = 0
    return Result(exit_code=outcome.exit_code, stdout=outcome.stdout,
                  stderr=outcome.stderr, sandboxed=True, pid=pid)


def run_with_timeout(fn, timeout_s: float):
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
        background_flag = "--background" in args[1:]
        target = [item for item in args[1:] if item != "--background"]
        if not target:
            print("--exec 需要至少一个参数")
            return 2
        try:
            result = execute(target, sandboxed=True, tier=DEFAULT_TIER,
                             background=background_flag)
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
            global _PROJECT_ROOT
            _PROJECT_ROOT = str(request.get("project_root") or "").strip()
            if _PROJECT_ROOT:
                os.environ[ENV_PROJECT] = _PROJECT_ROOT
            result = run_with_timeout(
                lambda: execute(
                    request["argv"],
                    sandboxed=True,
                    tier=int(request["tier"]),
                    timeout=request_timeout,
                    cwd=str(request.get("dir") or "") or None,
                    **(dict(background=True) if request.get("background") else {}),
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
            if result.pid:
                reply["pid"] = result.pid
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
