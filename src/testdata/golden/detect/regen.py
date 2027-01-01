from __future__ import annotations

import argparse
import contextlib
import fnmatch
import json
import pathlib
import subprocess
import sys

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]
sys.path.insert(0, str(ROOT.parent / "python-reference"))
from _ref import ensure_on_path  # noqa: E402  （找不到会响亮回错，绝不静默）

ensure_on_path()

from deployfix import netproxy as NP  # noqa: E402
from deployfix import shellenv as SE  # noqa: E402
from deployfix.intake import deploy_detect as DD  # noqa: E402
from deployfix.intake import discover as DIS  # noqa: E402
from deployfix.intake import k8s_parse as KP  # noqa: E402
from deployfix.intake import locations as LOC  # noqa: E402
from deployfix.intake import stack_detect as SD  # noqa: E402
from deployfix.models import ProjectProfile as PP  # noqa: E402

DEFAULT_ROOT = "/proj"
DEFAULT_HOST_PLATFORM = "linux"

CALLS: list = []
TREE = None
HOST_PLATFORM = DEFAULT_HOST_PLATFORM
YAML_RESULT = None
YAML_RAISE = False
YAML_BY_TEXT: dict = {}
YAML_RAISE_TEXTS: set = set()
HOME_DIR = "/home/tester"
APP_DIR = "/home/tester/.deployfix"
RUNNER: dict = {}
RUNNER_RAISE = ""
RUNNER_BY_ARGV: dict = {}
CLONE_RESULT: dict = {}


def jsonable(value):
    if isinstance(value, tuple):
        return [jsonable(item) for item in value]
    if isinstance(value, pathlib.PurePath):
        return str(value)
    if isinstance(value, dict):
        return {str(key): jsonable(item) for key, item in value.items()}
    if isinstance(value, list):
        return [jsonable(item) for item in value]
    return value


# ── 假文件系统 ────────────────────────────────────────────────────────────────
class Tree:

    def __init__(self, case: dict) -> None:
        spec = case.get("fs") or {}
        self.kind: dict[str, str] = {}
        self.order: list[str] = []
        self.content: dict[str, str] = {}
        self.extra_exists: set[str] = set()
        for path in spec.get("dirs") or []:
            self._put(str(path), "dir")
        for path in spec.get("files") or []:
            self._put(str(path), "file")
        for path, text in (spec.get("read") or {}).items():
            self.content[str(path)] = str(text)
            self._put(str(path), "file")
        for path in spec.get("exists") or []:
            self.extra_exists.add(str(path).rstrip("/") or "/")

    def _put(self, path: str, kind: str) -> None:
        path = path.rstrip("/") or "/"
        if path not in self.kind:
            self.order.append(path)
        self.kind[path] = kind

    def _children(self, path: str) -> list:
        prefix = (path.rstrip("/") or "") + "/"
        return [item for item in self.order
                if item.startswith(prefix) and "/" not in item[len(prefix):]]

    def exists(self, path: str) -> bool:
        return path in self.kind or path in self.extra_exists

    def is_file(self, path: str) -> bool:
        return self.kind.get(path) == "file"

    def is_dir(self, path: str) -> bool:
        return self.kind.get(path) == "dir"

    def listdir(self, path: str) -> list:
        return self._children(path)

    def glob(self, base: str, pattern: str, recursive: bool = False) -> list:
        base = base.rstrip("/") or "/"
        if recursive:
            prefix = base + "/"
            items = [item for item in self.order if item.startswith(prefix)]
        else:
            items = self._children(base)
        return [item for item in items if fnmatch.fnmatch(item.rsplit("/", 1)[-1], pattern)]

    def text(self, path: str) -> str:
        if path in self.content:
            return self.content[path]
        raise FileNotFoundError(2, "No such file or directory", path)


class _FakeHandle:
    def __init__(self, data: bytes) -> None:
        self.data = data

    def read(self, _size: int = -1) -> object:
        if isinstance(self.data, bytes):
            data, self.data = self.data, b""
            return data
        data, self.data = self.data, ""
        return data

    def readline(self, size: int = -1) -> object:
        data = self.read()
        return data[:size] if size and size > 0 else data

    def close(self) -> None:
        return None

    def __enter__(self):
        return self

    def __exit__(self, *exc) -> bool:
        return False


# ── 假 Path 方法 ──────────────────────────────────────────────────────────────
def _fake_exists(self) -> bool:
    CALLS.append({"exists": str(self)})
    return TREE.exists(str(self))


def _fake_is_file(self) -> bool:
    CALLS.append({"file": str(self)})
    return TREE.is_file(str(self))


def _fake_is_dir(self) -> bool:
    CALLS.append({"is_dir": str(self)})
    return TREE.is_dir(str(self))


def _fake_iterdir(self):
    CALLS.append({"iterdir": str(self)})
    return [pathlib.Path(item) for item in TREE.listdir(str(self))]


def _fake_glob(self, pattern, **kwargs):
    CALLS.append({"glob": [str(self), str(pattern)]})
    return [pathlib.Path(item) for item in TREE.glob(str(self), str(pattern))]


def _fake_rglob(self, pattern):
    CALLS.append({"rglob": [str(self), str(pattern)]})
    return [pathlib.Path(item) for item in TREE.glob(str(self), str(pattern), recursive=True)]


def _fake_read_text(self, encoding=None, errors=None):
    CALLS.append({"read": str(self)})
    return TREE.text(str(self))


def _fake_read_bytes(self) -> bytes:
    return TREE.text(str(self)).encode("utf-8")


def _fake_open(self, mode="r", buffering=-1, encoding=None, errors=None, newline=None):
    CALLS.append({"open": [str(self), str(mode)]})
    data = TREE.text(str(self))
    return _FakeHandle(data.encode("utf-8") if "b" in str(mode) else data)


def _fake_resolve(self, strict=False):
    CALLS.append({"resolve": str(self)})
    return pathlib.Path(str(self))


def _fake_expanduser(self):
    CALLS.append({"expanduser": str(self)})
    text = str(self)
    if text == "~":
        return pathlib.Path(HOME_DIR)
    if text.startswith("~/"):
        return pathlib.Path(HOME_DIR + text[1:])
    return pathlib.Path(text)


def _fake_mkdir(self, mode=0o777, parents=False, exist_ok=False):
    CALLS.append({"mkdir": [str(self), bool(parents), bool(exist_ok)]})
    return None


def fake_rmtree(path, ignore_errors=False, **kwargs):
    """`shutil.rmtree(dest, ignore_errors=True)`（克隆失败后的半成品清理）。"""
    CALLS.append({"rmtree": [str(path), bool(ignore_errors)]})
    return None


def fake_subprocess_run(argv, **kwargs):
    key = " ".join(str(item) for item in argv)
    CALLS.append({"run": [str(item) for item in argv], "timeout": int(kwargs.get("timeout") or 0)})
    if RUNNER_RAISE == "timeout":
        raise subprocess.TimeoutExpired(cmd=argv, timeout=kwargs.get("timeout"))
    if RUNNER_RAISE == "oserror":
        raise OSError("runner 起不来（金标里冻结的异常分支）")
    return _FakeCompleted(RUNNER_BY_ARGV.get(key) or RUNNER)


class _FakeCompleted:
    """`subprocess.CompletedProcess` 的子集（`_head_commit` 只读 returncode / stdout）。"""

    def __init__(self, spec: dict) -> None:
        self.args = spec.get("args") or []
        self.returncode = int(spec.get("returncode") or 0)
        self.stdout = str(spec.get("stdout") or "")
        self.stderr = str(spec.get("stderr") or "")


def fake_netproxy_clone(url, dest, *, say=None, **kwargs):
    CALLS.append({"clone": {"url": str(url), "dest": str(dest),
                            "argv": [str(item) for item in NP._git_argv(str(url), str(dest), "")]}})
    return dict(CLONE_RESULT)


# ── 假 yaml / which / sys.platform ───────────────────────────────────────────
class _FakeYAML:

    def __init__(self, error_type) -> None:
        self.YAMLError = error_type

    def safe_load(self, stream):
        text = stream.read() if hasattr(stream, "read") else str(stream)
        CALLS.append({"yaml": str(text)})
        if text in YAML_RAISE_TEXTS:
            raise self.YAMLError("yaml 解析失败（金标里冻结的异常分支）")
        if text in YAML_BY_TEXT:
            return YAML_BY_TEXT[text]
        if YAML_RAISE:
            raise self.YAMLError("yaml 解析失败（金标里冻结的异常分支）")
        return YAML_RESULT


def fake_which(name):
    CALLS.append({"which": str(name)})
    return WHICH.get(str(name))


WHICH: dict = {}


# ── 注入 / 还原 ───────────────────────────────────────────────────────────────
def _snapshot() -> dict:
    return {
        "exists": pathlib.Path.exists,
        "is_file": pathlib.Path.is_file,
        "is_dir": pathlib.Path.is_dir,
        "iterdir": pathlib.Path.iterdir,
        "glob": pathlib.Path.glob,
        "rglob": pathlib.Path.rglob,
        "read_text": pathlib.Path.read_text,
        "read_bytes": pathlib.Path.read_bytes,
        "open": pathlib.Path.open,
        "resolve": pathlib.Path.resolve,
        "expanduser": pathlib.Path.expanduser,
        "mkdir": pathlib.Path.mkdir,
        "rmtree": NP.shutil.rmtree,
        "subprocess_run": subprocess.run,
        "netproxy_clone": NP.clone,
        "which": SE.shutil.which,
        "yaml": DD.yaml,
        "k8s_yaml": KP.yaml,
        "app_dir": DIS.config.APP_DIR,
        "sys_platform": sys.platform,
    }


ORIGINALS = _snapshot()
_REAL_YAML = DD.yaml


@contextlib.contextmanager
def injected(case: dict):
    global TREE, HOST_PLATFORM, YAML_RESULT, YAML_RAISE, WHICH
    global YAML_BY_TEXT, YAML_RAISE_TEXTS, HOME_DIR, APP_DIR, RUNNER, RUNNER_RAISE, CLONE_RESULT
    global RUNNER_BY_ARGV
    saved = _snapshot()
    TREE = Tree(case)
    HOST_PLATFORM = str(case.get("host_platform") or DEFAULT_HOST_PLATFORM)
    YAML_RESULT = jsonable(case.get("yaml"))
    YAML_RAISE = bool(case.get("yaml_raise"))
    YAML_BY_TEXT = {str(key): jsonable(value)
                    for key, value in (case.get("yaml_by_text") or {}).items()}
    YAML_RAISE_TEXTS = {str(item) for item in (case.get("yaml_raise_texts") or [])}
    HOME_DIR = str(case.get("home") or "/home/tester")
    APP_DIR = str(case.get("app_dir") or "/home/tester/.deployfix")
    RUNNER = dict(case.get("runner") or {})
    RUNNER_RAISE = str(case.get("runner_raise") or "")
    RUNNER_BY_ARGV = {str(key): dict(value)
                      for key, value in (case.get("runner_by_argv") or {}).items()}
    CLONE_RESULT = dict(case.get("clone_result") or {})
    WHICH = {str(k): str(v) for k, v in (case.get("which") or {}).items()}
    pathlib.Path.exists = _fake_exists
    pathlib.Path.is_file = _fake_is_file
    pathlib.Path.is_dir = _fake_is_dir
    pathlib.Path.iterdir = _fake_iterdir
    pathlib.Path.glob = _fake_glob
    pathlib.Path.rglob = _fake_rglob
    pathlib.Path.read_text = _fake_read_text
    pathlib.Path.read_bytes = _fake_read_bytes
    pathlib.Path.open = _fake_open
    pathlib.Path.resolve = _fake_resolve
    pathlib.Path.expanduser = _fake_expanduser
    pathlib.Path.mkdir = _fake_mkdir
    NP.shutil.rmtree = fake_rmtree
    subprocess.run = fake_subprocess_run
    NP.clone = fake_netproxy_clone
    SE.shutil.which = fake_which
    DD.yaml = _FakeYAML(_REAL_YAML.YAMLError)
    KP.yaml = _FakeYAML(_REAL_YAML.YAMLError)
    DIS.config.APP_DIR = pathlib.Path(APP_DIR)
    sys.platform = HOST_PLATFORM
    try:
        yield
    finally:
        pathlib.Path.exists = saved["exists"]
        pathlib.Path.is_file = saved["is_file"]
        pathlib.Path.is_dir = saved["is_dir"]
        pathlib.Path.iterdir = saved["iterdir"]
        pathlib.Path.glob = saved["glob"]
        pathlib.Path.rglob = saved["rglob"]
        pathlib.Path.read_text = saved["read_text"]
        pathlib.Path.read_bytes = saved["read_bytes"]
        pathlib.Path.open = saved["open"]
        pathlib.Path.resolve = saved["resolve"]
        pathlib.Path.expanduser = saved["expanduser"]
        pathlib.Path.mkdir = saved["mkdir"]
        NP.shutil.rmtree = saved["rmtree"]
        subprocess.run = saved["subprocess_run"]
        NP.clone = saved["netproxy_clone"]
        SE.shutil.which = saved["which"]
        DD.yaml = saved["yaml"]
        KP.yaml = saved["k8s_yaml"]
        DIS.config.APP_DIR = saved["app_dir"]
        sys.platform = saved["sys_platform"]
        TREE = None
        HOST_PLATFORM = DEFAULT_HOST_PLATFORM
        YAML_RESULT = None
        YAML_RAISE = False
        YAML_BY_TEXT = {}
        YAML_RAISE_TEXTS = set()
        HOME_DIR = "/home/tester"
        APP_DIR = "/home/tester/.deployfix"
        RUNNER = {}
        RUNNER_RAISE = ""
        RUNNER_BY_ARGV = {}
        CLONE_RESULT = {}
        WHICH = {}
        CALLS.clear()


def _assert_restored() -> None:
    now = _snapshot()
    leaked = [name for name, value in ORIGINALS.items() if now[name] is not value]
    if TREE is not None:
        leaked.append("TREE")
    if HOST_PLATFORM != DEFAULT_HOST_PLATFORM:
        leaked.append("HOST_PLATFORM")
    if WHICH:
        leaked.append("WHICH")
    if YAML_RESULT is not None or YAML_RAISE:
        leaked.append("YAML_RESULT")
    if YAML_BY_TEXT or YAML_RAISE_TEXTS:
        leaked.append("YAML_BY_TEXT")
    if HOME_DIR != "/home/tester":
        leaked.append("HOME_DIR")
    if APP_DIR != "/home/tester/.deployfix":
        leaked.append("APP_DIR")
    if RUNNER or RUNNER_RAISE or RUNNER_BY_ARGV:
        leaked.append("RUNNER")
    if CLONE_RESULT:
        leaked.append("CLONE_RESULT")
    if leaked:
        raise AssertionError("regen 没有还原这些模块级名字：" + "、".join(leaked))


def _root(case: dict) -> pathlib.Path:
    return pathlib.Path(str(case.get("root") or DEFAULT_ROOT))


def _rel(path) -> str | None:
    return str(path) if path is not None else None


def _error_shape(exc: BaseException) -> dict:
    return {"error": "<EXC>", "message": str(exc)}


def _profile(case: dict):
    return PP(**case["profile"])


def dispatch(case: dict):
    fn = case["fn"]
    if fn == "looks_like_git_url":
        return LOC.looks_like_git_url(str(case.get("location") or ""))
    if fn == "strip_url_tail":
        return LOC.strip_url_tail(str(case.get("text") or ""))
    if fn == "normalize_location":
        return LOC.normalize_location(case.get("location"))
    if fn == "extract_url":
        return LOC.extract_url(str(case.get("text") or ""))
    if fn == "detect_stacks":
        return SD.detect_stacks(_root(case))
    if fn == "primary_stack":
        return SD.primary_stack([str(item) for item in case.get("stacks") or []])
    if fn == "find_compose":
        return _rel(DD.find_compose(_root(case)))
    if fn == "find_dockerfile":
        return _rel(DD.find_dockerfile(_root(case)))
    if fn == "find_script":
        return _rel(DD.find_script(_root(case), platform_name=case.get("platform_name")))
    if fn == "find_systemd_units":
        return list(DD.find_systemd_units(_root(case)))
    if fn == "find_run_script":
        return _rel(DD.find_run_script(_root(case)))
    if fn == "find_helm_chart":
        return _rel(DD.find_helm_chart(_root(case)))
    if fn == "find_k8s_manifests":
        return [str(p) for p in DD.find_k8s_manifests(_root(case))]
    if fn == "detect_deploy_method":
        method, compose, dockerfile = DD.detect_deploy_method(_root(case))
        return [method, _rel(compose), _rel(dockerfile)]
    if fn == "detect_local_kind":
        return DD.detect_local_kind(_root(case))
    if fn == "detect_local_kinds":
        return [[label, kind] for label, kind in DD.detect_local_kinds(_root(case))]
    if fn == "derive_script_port":
        return DD.derive_script_port(pathlib.Path(str(case["script"])))
    if fn == "derive_script_steps":
        steps, port = DD.derive_script_steps(_root(case), platform_name=case.get("platform_name"))
        return [list(steps), port]
    if fn == "derive_local_steps":
        steps, port = DD.derive_local_steps(str(case["kind"]), _root(case))
        return [list(steps), port]
    if fn == "maven_port":
        return DD._maven_port(_root(case))
    if fn == "python_port":
        return DD._python_port(_root(case))
    if fn == "node_port":
        return DD._node_dev_port(_root(case))
    if fn == "parse_port":
        return DD._parse_port(case.get("spec"))
    if fn == "derive_health_targets":
        compose = case.get("compose")
        targets = DD.derive_health_targets(
            pathlib.Path(str(compose)) if compose is not None else None,
            str(case.get("stack") or "unknown"))
        return [target.model_dump() for target in targets]
    if fn == "looks_like_project":
        return DIS.looks_like_project(str(case.get("location") or ""))
    if fn == "repo_name":
        return DIS._repo_name(str(case.get("url") or ""))
    if fn == "head_commit":
        try:
            return DIS._head_commit(_root(case))
        except Exception as exc:
            return _error_shape(exc)
    if fn == "clone_repo":
        notes: list = []
        try:
            DIS._clone(str(case.get("url") or ""), pathlib.Path(str(case.get("dest") or "")),
                       notes=notes)
        except Exception as exc:
            return {**_error_shape(exc), "notes": notes}
        return {"notes": notes}
    if fn == "prepare_project":
        dest_dir = case.get("dest_dir")
        try:
            profile = DIS.prepare_project(str(case.get("location") or ""), dest_dir)
        except Exception as exc:
            return _error_shape(exc)
        return profile.model_dump()
    if fn == "parse_workloads":
        files = [pathlib.Path(str(item)) for item in case.get("files") or []]
        return KP.parse_workloads(files, default_ns=str(case.get("default_ns") or "default"))
    if fn == "read_ns_override":
        return KP.read_ns_override(_root(case))
    if fn == "split_docs":
        path = pathlib.Path(str(case.get("path") or ""))
        return list(KP._split_docs(path))
    if fn == "facts_of":
        return DIS.facts_of(_profile(case))
    if fn == "access_points":
        return DIS.access_points(_profile(case))
    if fn == "refresh_facts":
        return _refresh_facts(case)
    raise AssertionError(f"未知 fn：{fn}")


def _refresh_facts(case: dict):
    profile = _profile(case)
    before = profile.model_dump()
    after = DIS.refresh_facts(profile)
    return {"before": before, "after": after.model_dump()}


def run_case(case: dict) -> dict:
    CALLS.clear()
    with injected(case):
        result = dispatch(case)
        calls = jsonable([dict(item) for item in CALLS])
    CALLS.clear()
    return {"result": jsonable(result), "calls": calls}


def build(cases: dict) -> dict:
    out = {"cases": {case["id"]: run_case(case) for case in cases.get("cases", [])}}
    out["constants"] = {
        "GIT_URL_PREFIXES": list(LOC.GIT_URL_PREFIXES),
        "URL_STOP": LOC.URL_STOP,
        "URL_TRAILING": LOC._TRAILING,
        "STALE_WHEN_READY": list(DIS._STALE_WHEN_READY),
        "STACK_MARKERS": [[name, list(markers)] for name, markers in SD.STACK_MARKERS],
        "STACK_SUBDIRS": list(SD.STACK_SUBDIRS),
        "COMPOSE_NAMES": list(DD.COMPOSE_NAMES),
        "COMPOSE_DIRS": list(DD.COMPOSE_DIRS),
        "DOCKERFILE_DIRS": list(DD.DOCKERFILE_DIRS),
        "DOCKERFILE_NAMES": [DD.DOCKERFILE_NAME, DD.CONTAINERFILE_NAME,
                             *DD.DOCKERFILE_VARIANTS],
        "SCRIPT_DIRS": list(DD.SCRIPT_DIRS),
        "SYSTEMD_DIRS": list(DD.SYSTEMD_DIRS),
        "K8S_MANIFEST_DIRS": list(DD.K8S_MANIFEST_DIRS),
        "K8S_KIND_MARKERS": list(DD.K8S_KIND_MARKERS),
        "LOCAL_MARKERS": [[name, list(markers)] for name, markers in DD.LOCAL_MARKERS],
        "LOCAL_SUBDIRS": list(DD.LOCAL_SUBDIRS),
        "PYTHON_ENTRIES": list(DD.PYTHON_ENTRIES),
        "NODE_ENV_FILES": list(DD._NODE_ENV_FILES),
        "NODE_ENTRY_FILES": list(DD._NODE_ENTRY_FILES),
        "NODE_FRONTEND_DEFAULTS": [[name, port] for name, port in DD._NODE_FRONTEND_DEFAULTS],
        "NODE_FRONTEND_CONFIGS": [[name, port] for name, port in DD._NODE_FRONTEND_CONFIGS],
        "WORKLOAD_KINDS": list(KP.WORKLOAD_KINDS),
    }
    _assert_restored()
    return {"note": "由 regen.py 跑参考实现生成（文件系统（exists/is_file/is_dir/iterdir/glob/"
                    "rglob/read_text/open/read_bytes/resolve/expanduser/mkdir + shutil.rmtree）/ "
                    "shutil.which / sys.platform / deploy_detect.yaml / k8s_parse.yaml / "
                    "subprocess.run（git rev-parse）/ netproxy.clone / config.APP_DIR 全是注入的，"
                    "**不读本机状态、不起子进程、不出网**）。"
                    "枚举顺序不是契约：假件按用例声明序返回，参考实现自己排序的地方才排序。"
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
    print(f"已写 expected.json：cases {len(expected['cases'])} 条")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
