from __future__ import annotations

import argparse
import contextlib
import json
import pathlib
import re
import sys
import types

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]
sys.path.insert(0, str(ROOT.parent / "python-reference"))
from _ref import ensure_on_path  # noqa: E402  （找不到会响亮回错，绝不静默）

ensure_on_path()

from deployfix import container_env as CE  # noqa: E402
from deployfix import deployed as DP  # noqa: E402
from deployfix.intake import deploy_detect as DD  # noqa: E402
from deployfix.intake import deploy_options as DO  # noqa: E402
from deployfix.intake import discover as DISC  # noqa: E402
from deployfix.intake import intent as INTENT  # noqa: E402
from deployfix.intake import reuse as RU  # noqa: E402
from deployfix.intake import scaffold as SCAFFOLD  # noqa: E402
from deployfix.web import app as A  # noqa: E402

RESOURCES: tuple = ()

DEFAULT_HOME = "/home/tester"
DEFAULT_CWD = "/work"

# ── 记账（`calls`）────────────────────────────────────────────────────────────
CALLS: list = []
CASE: dict = {}
TREE = None  # type: ignore[assignment]
HOME_DIR = DEFAULT_HOME
CWD = DEFAULT_CWD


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
        return value.replace("<LIVE_HOME>", home).replace("<REAL_HOME>", str(pathlib.Path.home()))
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
    if key in table:
        raise AssertionError(f"_snapshot 键名撞车：{key}")
    table[key] = value


# ── 假文件系统 ───────────────────────────────────────────────────────────────
class Tree:
    """一棵只读的假目录树（`fs.dirs` / `fs.files`）。"""

    def __init__(self, case: dict) -> None:
        spec = case.get("fs") or {}
        self.kind: dict[str, str] = {}
        self.order: list[str] = []
        for path in spec.get("dirs") or []:
            self._put(str(path), "dir")
        for path in (spec.get("files") or {}):
            self._put(str(path), "file")

    def _put(self, path: str, kind: str) -> None:
        path = path.rstrip("/") or "/"
        if path not in self.kind:
            self.order.append(path)
        self.kind[path] = kind

    def children(self, path: str) -> list[str]:
        prefix = (path.rstrip("/") or "") + "/"
        return [item for item in self.order
                if item.startswith(prefix) and "/" not in item[len(prefix):]]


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

    def is_absolute(self):
        return self._value.startswith("/")

    def expanduser(self):
        rec("expanduser", self._value)
        text = self._value
        if text == "~":
            return FakePath(HOME_DIR)
        if text.startswith("~/"):
            return FakePath(HOME_DIR + text[1:])
        return FakePath(text)

    def exists(self):
        rec("exists", self._value)
        return self._value in TREE.kind

    def is_dir(self):
        rec("is_dir", self._value)
        return TREE.kind.get(self._value) == "dir"

    def is_file(self):
        rec("is_file", self._value)
        return TREE.kind.get(self._value) == "file"

    def iterdir(self):
        rec("iterdir", self._value)
        return [FakePath(item) for item in TREE.children(self._value)]

    def mkdir(self, parents=True, exist_ok=True):
        rec("mkdir", self._value)
        if CASE.get("mkdir_fail"):
            raise PermissionError(13, "Permission denied", self._value)
        TREE._put(self._value, "dir")


# ── 假 `os`（只顶掉 `getcwd`；`os.path` 仍是真模块）───────────────────────────
class FakeOS:
    def __init__(self):
        import os as _os

        self.path = _os.path
        self.sep = _os.sep
        self.name = _os.name
        self.environ = _os.environ

    def getcwd(self):
        rec("getcwd")
        return CWD


class FakeGateway:
    def __init__(self, content):
        self._content = content

    def chat(self, messages, temperature=0):
        recorded = [{"role": item.get("role"), "content": item.get("content")}
                    for item in messages]
        rec("chat", {"messages": recorded, "temperature": temperature})
        if CASE.get("llm_raise"):
            raise RuntimeError(CASE["llm_raise"])
        return types.SimpleNamespace(content=self._content)


# ── 其余假件 ─────────────────────────────────────────────────────────────────
def fake_load_config():
    rec("load_config")
    return json.loads(json.dumps(CASE.get("config") or {}))


def fake_prepare_project(location):
    rec("prepare_project", str(location))
    if CASE.get("prepare_raise"):
        raise RuntimeError(CASE["prepare_raise"])
    profile = CASE.get("profile") or {}
    return types.SimpleNamespace(root=profile.get("root"), stack=profile.get("stack", ""),
                                 deploy_method=profile.get("deploy_method", ""))


def fake_collect_env():
    rec("collect_env", CASE.get("env"))
    return dict(CASE.get("env") or {})


def fake_selfcheck_payload(env, app_cfg, profile=None, auto_fix=True, progress=None,
                           deploy_mode=""):
    rec("selfcheck_payload", {
        "profile_root": str(profile.root) if profile is not None and profile.root else None,
        "deploy_mode": deploy_mode})
    return json.loads(json.dumps(CASE.get("selfcheck") or {}))


def fake_spawn_session(location, mission, app_cfg, resume_of=None, deploy_options=None,
                       deploy_mode=""):
    rec("spawn_session", {
        "location": None if location is None else str(location),
        "mission": mission,
        "deploy_options": jsonable(deploy_options),
        "deploy_mode": deploy_mode})
    return str(CASE.get("session_id") or "s0000000000")


def fake_gateway_for_config(config, retries_per_provider=1):
    rec("build", {"config": config, "retries_per_provider": retries_per_provider})
    if CASE.get("build_raise"):
        raise RuntimeError(CASE["build_raise"])
    return FakeGateway(CASE.get("llm_content") or "")


def fake_probe_port_in_use(port):
    rec("probe_port_in_use", port)
    return port in {int(item) for item in (CASE.get("ports_in_use") or [])}


def fake_detect_port(root):
    rec("detect_port", None if root is None else str(root))
    return CASE.get("detected_port")


def fake_default_workspace(config=None):
    raw = ((config or {}).get("scaffold") or {}).get("workspace") or "~/deployfix-workspace"
    rec("default_workspace", str(raw))
    text = str(raw)
    if text == "~":
        return FakePath(HOME_DIR)
    if text.startswith("~/"):
        return FakePath(HOME_DIR + text[1:])
    return FakePath(text)


def fake_generate_project(tpl, params=None, out_dir=None, *, force=False, config=None):
    rec("generate_project", {
        "template": tpl.key,
        "params": jsonable(params),
        "out_dir": None if out_dir is None else str(out_dir),
        "force": bool(force)})
    if CASE.get("generate_raise"):
        raise FileExistsError(CASE["generate_raise"])
    spec = CASE.get("generate") or {}
    project = types.SimpleNamespace(images=tuple(spec.get("images") or ()),
                                    health_url=str(spec.get("health_url") or ""),
                                    port=spec.get("port"))
    return types.SimpleNamespace(
        root=out_dir, project=project, files=list(spec.get("files") or []),
        secrets_path=spec.get("secrets_path"),
        secret_vars=tuple(spec.get("secret_vars") or ()),
        start_hint=str(spec.get("start_hint") or ""),
        save_hint=str(spec.get("save_hint") or ""))


def fake_read_meta(root):
    rec("read_meta", str(root))
    return json.loads(json.dumps(CASE.get("meta") or {}))


def fake_detect_deploy_method(root, *args, **kwargs):
    rec("detect_deploy_method", str(root))
    spec = CASE.get("detect") or {}
    return (str(spec.get("method") or ""), spec.get("compose"), None)


def fake_container_env_probe(*args, **kwargs):
    rec("container_env_probe")
    spec = CASE.get("container_env")
    if spec is None:
        spec = {"ready": True, "state": "ready",
                "headline": "容器环境就绪：本机 Docker 跑的是 Linux 容器",
                "steps": [], "actions": [], "wsl_available": True, "desktop_installed": True}
    return types.SimpleNamespace(**spec)


def fake_deployed_load():
    rec("deployed_load")
    return [types.SimpleNamespace(root=item.get("root"), name=item.get("name"))
            for item in (CASE.get("deployed_rows") or [])]


REGISTER_KEYS = ("root", "form", "entry", "port", "images", "source", "session_id",
                 "last_result", "last_message")


def fake_deployed_register(**kwargs):
    rec("register", {key: jsonable(kwargs.get(key)) for key in REGISTER_KEYS})
    if CASE.get("register_raise"):
        raise RuntimeError(CASE["register_raise"])
    return None


def fake_port_conflict_report(port, **kwargs):
    rec("port_conflict_report", int(port))
    return json.loads(json.dumps(CASE.get("port_owner") or {}))


def fake_reuse_inspect(root, *, row=None, source="", git=None):
    rec("inspect", {"root": str(root),
                    "row_name": None if row is None else row.name,
                    "source": source})
    return json.loads(json.dumps(CASE.get("reuse") or {}))


def fake_same_origin(root, url):
    rec("same_origin", [str(root), url])
    return bool(CASE.get("same_origin"))


def fake_remote_of(root):
    rec("remote_of", str(root))
    return str(CASE.get("remote_of") or "")


# ── 注入 / 还原 ──────────────────────────────────────────────────────────────
_INJECTED_NAMES = ("_load_cfg", "os", "Path", "prepare_project", "collect_env",
                   "_selfcheck_payload", "_spawn_session")


def _snapshot() -> dict:
    saved: dict = {}
    for name in _INJECTED_NAMES:
        _put(saved, "app_" + name, getattr(A, name, None))
    _put(saved, "do_path", DO.Path)
    _put(saved, "scaffold_path", SCAFFOLD.Path)
    _put(saved, "do_probe", DO.probe_port_in_use)
    _put(saved, "do_detect_port", DO.detect_port)
    _put(saved, "scaffold_generate", SCAFFOLD.generate_project)
    _put(saved, "scaffold_read_meta", SCAFFOLD.read_meta)
    _put(saved, "scaffold_default_workspace", SCAFFOLD.default_workspace)
    _put(saved, "discover_detect", DISC.detect_deploy_method)
    _put(saved, "deploy_detect", DD.detect_deploy_method)
    _put(saved, "intent_gateway_for_config", INTENT.gateway_for_config)
    _put(saved, "container_env_probe", CE.probe)
    _put(saved, "reuse_inspect", RU.inspect)
    _put(saved, "reuse_same_origin", RU.same_origin)
    _put(saved, "reuse_remote_of", RU.remote_of)
    _put(saved, "deployed_load", DP.load)
    _put(saved, "deployed_register", DP.register)
    _put(saved, "deployed_port_conflict_report", DP.port_conflict_report)
    return saved


ORIGINALS = _snapshot()


@contextlib.contextmanager
def injected(case: dict):
    global TREE, HOME_DIR, CWD, CASE
    saved = _snapshot()
    TREE = Tree(case)
    HOME_DIR = str(case.get("home") or DEFAULT_HOME)
    CWD = str(case.get("cwd") or DEFAULT_CWD)
    CASE = dict(case)
    A._load_cfg = fake_load_config
    A.os = FakeOS()
    A.Path = FakePath
    A.prepare_project = fake_prepare_project
    A.collect_env = fake_collect_env
    A._selfcheck_payload = fake_selfcheck_payload
    A._spawn_session = fake_spawn_session
    DO.Path = FakePath
    SCAFFOLD.Path = FakePath
    DO.probe_port_in_use = fake_probe_port_in_use
    DO.detect_port = fake_detect_port
    SCAFFOLD.generate_project = fake_generate_project
    SCAFFOLD.read_meta = fake_read_meta
    SCAFFOLD.default_workspace = fake_default_workspace
    DISC.detect_deploy_method = fake_detect_deploy_method
    DD.detect_deploy_method = fake_detect_deploy_method
    INTENT.gateway_for_config = fake_gateway_for_config
    CE.probe = fake_container_env_probe
    RU.inspect = fake_reuse_inspect
    RU.same_origin = fake_same_origin
    RU.remote_of = fake_remote_of
    DP.load = fake_deployed_load
    DP.register = fake_deployed_register
    DP.port_conflict_report = fake_port_conflict_report
    try:
        yield
    finally:
        A._load_cfg = saved["app__load_cfg"]
        A.os = saved["app_os"]
        A.Path = saved["app_Path"]
        A.prepare_project = saved["app_prepare_project"]
        A.collect_env = saved["app_collect_env"]
        A._selfcheck_payload = saved["app__selfcheck_payload"]
        A._spawn_session = saved["app__spawn_session"]
        DO.Path = saved["do_path"]
        SCAFFOLD.Path = saved["scaffold_path"]
        DO.probe_port_in_use = saved["do_probe"]
        DO.detect_port = saved["do_detect_port"]
        SCAFFOLD.generate_project = saved["scaffold_generate"]
        SCAFFOLD.read_meta = saved["scaffold_read_meta"]
        SCAFFOLD.default_workspace = saved["scaffold_default_workspace"]
        DISC.detect_deploy_method = saved["discover_detect"]
        DD.detect_deploy_method = saved["deploy_detect"]
        INTENT.gateway_for_config = saved["intent_gateway_for_config"]
        CE.probe = saved["container_env_probe"]
        RU.inspect = saved["reuse_inspect"]
        RU.same_origin = saved["reuse_same_origin"]
        RU.remote_of = saved["reuse_remote_of"]
        DP.load = saved["deployed_load"]
        DP.register = saved["deployed_register"]
        DP.port_conflict_report = saved["deployed_port_conflict_report"]
        TREE = None
        HOME_DIR = DEFAULT_HOME
        CWD = DEFAULT_CWD
        CASE = {}
        CALLS.clear()


def _assert_restored() -> None:
    now = _snapshot()
    if set(now) != set(ORIGINALS):
        raise AssertionError("_snapshot 的键集变了："
                            + "、".join(sorted(set(now) ^ set(ORIGINALS))))
    leaked = [name for name, value in ORIGINALS.items() if now[name] is not value]
    for name, value in (("TREE", TREE), ("CASE", CASE)):
        if value:
            leaked.append(name)
    if HOME_DIR != DEFAULT_HOME:
        leaked.append("HOME_DIR")
    if CWD != DEFAULT_CWD:
        leaked.append("CWD")
    if CALLS:
        leaked.append("CALLS")
    if leaked:
        raise AssertionError("regen 没有还原这些模块级名字：" + "、".join(leaked))


# ── 真的 `POST /api/ask` 端点 ────────────────────────────────────────────────
def ask_endpoint():
    app = A.create_app()
    for route in app.routes:
        if getattr(route, "path", "") != "/api/ask":
            continue
        if "POST" in (getattr(route, "methods", None) or ()):
            return route.endpoint
    raise AssertionError("`create_app()` 里没有 POST /api/ask（参考实现被改坏了？）")


_MASK_REGISTER = re.compile(r"^(「我的项目」登记失败（不影响部署）：).*$")


def _mask_register_warning(text: str) -> str:
    match = _MASK_REGISTER.match(str(text))
    if not match:
        return str(text)
    return match.group(1) + "<EXC>"


def _mask_warnings(value):
    if isinstance(value, list):
        return [_mask_warnings(item) for item in value]
    if isinstance(value, dict):
        return {key: _mask_warnings(item) for key, item in value.items()}
    if isinstance(value, str):
        return _mask_register_warning(value)
    return value


def run_case(case: dict, home: str, endpoint) -> dict:
    case = live_expand(case, home)
    CALLS.clear()
    with injected(case):
        spec = dict(case.get("body") or {})
        try:
            payload = endpoint(A.AskBody(**spec))
            status = 200
        except A.HTTPException as exc:
            status = int(exc.status_code)
            payload = {"detail": exc.detail}
        calls = jsonable([dict(item) for item in CALLS])
    CALLS.clear()
    body = _mask_obj(_mask_warnings(jsonable(payload)), home)
    return {
        "status": status,
        "body": body,
        "body_text": json.dumps(body, ensure_ascii=False, separators=(",", ":")),
        "calls": _mask_obj(calls, home),
    }


def probe_no_machine() -> dict:
    import socket
    import subprocess

    def boom(*args, **kwargs):
        raise AssertionError("ask 域的金标不许碰机器（真 socket / 真子进程）！")

    return {"socket": socket.socket, "popen": subprocess.Popen, "boom": boom}


class _NoMachine:
    def __enter__(self):
        import socket
        import subprocess

        self._saved = probe_no_machine()
        socket.socket = self._saved["boom"]
        subprocess.Popen = self._saved["boom"]
        return self

    def __exit__(self, *exc_info):
        import socket
        import subprocess

        socket.socket = self._saved["socket"]
        subprocess.Popen = self._saved["popen"]
        return False


def build(cases: dict) -> dict:
    home = str(cases.get("home") or DEFAULT_HOME)
    endpoint = ask_endpoint()
    out = {}
    for case in cases.get("cases", []):
        out[case["id"]] = run_case(case, home, endpoint)
    constants = {"PROJECT_MARKERS": list(A._PROJECT_MARKERS)}
    _assert_restored()
    forbidden = [item for item in _live_sensitive() if item != home]
    blob = json.dumps({"cases": out, "constants": constants}, ensure_ascii=False)
    leaked = [f"<敏感值 {len(needle)} 字符>" for needle in forbidden if needle in blob]
    if leaked:
        raise AssertionError("敏感值泄漏进金标：" + "、".join(leaked))
    return {
        "note": "由 regen.py 跑**参考实现**（真 FastAPI app 的 `POST /api/ask` 端点 + "
                "假 `Path`（假目录树）/ 假 LLM 网关（逐字记 messages+temperature）/ 假 "
                "`generate_project`（假落盘）/ 假环境探测 / 假 git（same_origin/remote_of）/"
                "假 `deployed.*`）生成。**一次真连接 / 真子进程 / 真写盘都没有**"
                "（`socket.socket` 与 `subprocess.Popen` 被换成调用即抛的桩）。"
                "两处有意差异（异常详情掩码成 `<EXC>`）：`_location_warnings` 的"
                "「目录无法读取（…）」正文、`「我的项目」登记失败（不影响部署）：…` 的详情。"
                "`body_text` 是 Python `json.dumps(separators=(\",\", \":\"))` 的逐字节文本 —— "
                "**成功响应的键序就是契约**。**不要手改**",
        "home": home,
        "cases": out,
        "constants": constants,
    }


def render(expected: dict) -> str:
    return json.dumps(expected, ensure_ascii=False, indent=2, sort_keys=True) + "\n"


def artifacts(cases: dict, *, out_dir: pathlib.Path | None = None) -> dict:
    target = pathlib.Path(out_dir) if out_dir else HERE
    return {target / "expected.json": render(build(cases))}


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--out-dir", default=str(HERE))
    ap.add_argument("--res-dir", default="", help="资源表输出目录（本域没有资源表）")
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
