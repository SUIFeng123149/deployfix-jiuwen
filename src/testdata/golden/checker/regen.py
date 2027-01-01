from __future__ import annotations

import argparse
import contextlib
import json
import pathlib
import sys
import types

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]
sys.path.insert(0, str(ROOT.parent / "python-reference"))
from _ref import ensure_on_path  # noqa: E402  （找不到会响亮回错，绝不静默）

ensure_on_path()

import yaml as real_yaml  # noqa: E402

from deployfix import checker as M  # noqa: E402
from deployfix.intake import deploy_detect as DD  # noqa: E402
from deployfix.verify import engine as VE  # noqa: E402

RESOURCES: tuple = ()

# ── 记账（`calls`）────────────────────────────────────────────────────────────
CALLS: list = []
FS_FILES: dict = {}
FS_DIRS: set = set()
CLOCK = {"now": 0.0}
PYHOME = str(pathlib.Path.home())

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
    if len(payload) == 0:
        CALLS.append({op: True})
    elif len(payload) == 1:
        CALLS.append({op: jsonable(payload[0])})
    else:
        CALLS.append({op: [jsonable(item) for item in payload]})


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
    pass


class FakeSubprocess:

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


DISPATCH: dict = {}


def _register(name):
    def wrapper(fn):
        DISPATCH[name] = fn
        return fn
    return wrapper


@_register("constants")
def _c_constants(case):
    return {
        "check_file": M.CHECK_FILE,
        "ci_file": str(M.CI_FILE),
        "ci_template": M.CI_TEMPLATE,
        "compose_ps_format": "{{.Service}} {{.Status}}",
        "http_timeout_s": 6.0,
        "markers": {"ok": "✓", "bad": "✗", "hint": "[!]"},
        "run_timeouts": {"compose_ps": 60, "systemctl": 30, "kubectl": 60},
        "gates": {"network": "DEPLOYFIX_CHECKER_ALLOW_NETWORK",
                  "write": "DEPLOYFIX_CHECKER_ALLOW_WRITE"},
    }


@_register("init")
def _c_init(case):
    return {"path": str(M.init_check(fake_profile(case)))}


@_register("ci")
def _c_ci(case):
    """CI 模板落盘：正文 + 落点 + `mkdir` 的两个 flag。"""
    return {"path": str(M.write_ci_workflow(FakePath(case["root"])))}


@_register("run")
def _c_run(case):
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
        except Exception:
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
