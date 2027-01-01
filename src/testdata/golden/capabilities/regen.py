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
sys.path.insert(0, str(ROOT.parent / "python-reference"))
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
    name, _, message = str(text).partition(": ")
    return _EXC_TYPES.get(name, RuntimeError)(message)


def make_runner(case: dict):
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
    saved = C.shutil.which
    C.shutil.which = _forbidden_which
    try:
        yield
    finally:
        C.shutil.which = saved
        CALLS.clear()


def container_case(case: dict) -> dict:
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


FAKE_PID = 4242
FAKE_VERSION = "9.9.9"
FAKE_HOME = "/opt/deployfix"
DEFAULT_NOW = "2026-01-02T03:04:05Z"
DEFAULT_MONOTONIC = 100.0


@contextlib.contextmanager
def build_injected(case: dict):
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
        CALLS.append({"load_config": True})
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
    CALLS.clear()
    with host_injected(case):
        result = C._forms(_make_env(case), str(case["os_name"]), bool(case.get("is_wsl", False)),
                          case.get("container") or {}, bool(case.get("compose_ok", False)),
                          case.get("services") or {}, case.get("toolchains") or {})
        calls = jsonable([dict(item) for item in CALLS])
    CALLS.clear()
    return {"result": jsonable(result), "calls": calls}


def build_case(case: dict) -> dict:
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
