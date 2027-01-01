from __future__ import annotations

import argparse
import contextlib
import hashlib
import json
import os
import pathlib
import re
import shutil
import sys
import tempfile
import types

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]
sys.path.insert(0, str(ROOT.parent / "python-reference"))
from _ref import ensure_on_path  # noqa: E402  （找不到会响亮回错，绝不静默）

ensure_on_path()

from deployfix import capabilities as caps_mod  # noqa: E402
from deployfix import config as cfg  # noqa: E402
from deployfix import container_env as ce_mod  # noqa: E402
from deployfix import diagnostics as diag_mod  # noqa: E402
from deployfix import engine as engine_mod  # noqa: E402
from deployfix import storage as storage_mod  # noqa: E402
from deployfix import toolchain as toolchain_mod  # noqa: E402
from deployfix.env import fingerprint as fp_mod  # noqa: E402
from deployfix.web.app import create_app  # noqa: E402

SECRET_KEYS = ("api_key", "apikey", "token", "secret", "password", "authorization")
SECRET_VALUE_RE = re.compile(r"\bsk-[A-Za-z0-9_-]{8,}\b")
ISO_RE = re.compile(r"\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:[+-]\d{2}:\d{2}|Z)?")

FROZEN_KERNEL = "6.8.0-45-generic"
FROZEN_PLATFORM = "Linux-6.8.0-45-generic-x86_64-with-glibc2.35"


@contextlib.contextmanager
def frozen_probes():

    def fake_run(args, timeout=0):
        joined = " ".join(str(a) for a in args)
        if args and str(args[0]).endswith("docker") and "version" in joined:
            return 0, "Docker version 27.3.1, build ce12230"
        return 1, ""

    fixed_container_env = {
        "platform": "linux", "in_wsl": True, "state": "daemon_down",
        "headline": "Docker 已安装但守护进程没在跑",
        "detail": "docker info 退出码 1（金标里冻结的探测）",
        "steps": ["启动 Docker Desktop，等托盘图标变绿；", "等它变成运行中后重试。"],
        "actions": ["auto_start_docker"], "docker_cli": True,
        "docker_path": "/usr/bin/docker", "daemon_ok": False, "ostype": "",
        "server_version": "", "desktop_installed": False, "desktop_path": "",
        "wsl_available": False, "wsl_detail": "", "ready": False,
    }
    fixed_toolchain = {"kind": "install",
                       "detail": "将自动安装（金标里冻结的工具链行）", "installable": True}
    junk_root = pathlib.Path(tempfile.mkdtemp(prefix="df-golden-junk-"))
    fixtures = []
    for name, size in (("deployfix-deb-golden", 2048), ("_MEI424242", 1024)):
        path = junk_root / name
        path.mkdir(parents=True, exist_ok=True)
        (path / "payload.bin").write_bytes(b"x" * size)
        fixtures.append(path)
    saved_junk = storage_mod._junk_dirs
    storage_mod._junk_dirs = lambda: list(fixtures)
    saved = (caps_mod._run, caps_mod._container_env_dict, caps_mod._probe_ollama,
             caps_mod._resolve_row)
    saved_probe = ce_mod.probe
    saved_host_tool = toolchain_mod.host_tool
    toolchain_mod.host_tool = lambda spec: (None, None)
    caps_mod._run = fake_run
    caps_mod._container_env_dict = lambda: dict(fixed_container_env)
    caps_mod._probe_ollama = lambda *args, **kwargs: False
    caps_mod._resolve_row = lambda key, config: dict(fixed_toolchain)
    ce_mod.probe = lambda *args, **kwargs: _FrozenEnv(fixed_container_env)
    saved_shutil = caps_mod.shutil
    caps_mod.shutil = types.SimpleNamespace(
        which=lambda name: None if name in ("kubectl", "helm", "systemctl")
        else saved_shutil.which(name))
    saved_kubectl_version = fp_mod._kubectl_version
    saved_helm_version = fp_mod._helm_version
    fp_mod._kubectl_version = lambda: None
    fp_mod._helm_version = lambda: None

    frozen_kb_dir = pathlib.Path(tempfile.mkdtemp(prefix="df-golden-kb-"))
    saved_collect_env = caps_mod.collect_env
    saved_kb_path = caps_mod._kb_path
    saved_diag_platform = diag_mod.platform

    def frozen_collect_env(*args, **kwargs):
        return saved_collect_env(*args, **kwargs).model_copy(update={"kernel": FROZEN_KERNEL})

    caps_mod.collect_env = frozen_collect_env
    caps_mod._kb_path = lambda config: frozen_kb_dir
    diag_mod.platform = types.SimpleNamespace(
        platform=lambda: FROZEN_PLATFORM,
        system=saved_diag_platform.system,
        release=saved_diag_platform.release,
        python_version=saved_diag_platform.python_version,
    )
    caps_mod.invalidate_cache()
    try:
        yield
    finally:
        (caps_mod._run, caps_mod._container_env_dict, caps_mod._probe_ollama,
         caps_mod._resolve_row) = saved
        ce_mod.probe = saved_probe
        caps_mod.shutil = saved_shutil
        fp_mod._kubectl_version = saved_kubectl_version
        fp_mod._helm_version = saved_helm_version
        storage_mod._junk_dirs = saved_junk
        toolchain_mod.host_tool = saved_host_tool
        caps_mod.collect_env = saved_collect_env
        caps_mod._kb_path = saved_kb_path
        diag_mod.platform = saved_diag_platform
        shutil.rmtree(junk_root, ignore_errors=True)
        shutil.rmtree(frozen_kb_dir, ignore_errors=True)
        caps_mod.invalidate_cache()


class _FrozenEnv:
    """假 `ContainerEnv`：既能当属性包（`summary_for_ui` 用），也有 `to_dict()`（能力表用）。"""

    def __init__(self, payload: dict) -> None:
        self._payload = dict(payload)

    def __getattr__(self, name: str):
        payload = object.__getattribute__(self, "_payload")
        if name in payload:
            return payload[name]
        raise AttributeError(name)

    def to_dict(self) -> dict:
        return dict(self._payload)


@contextlib.contextmanager
def seeded_streams():
    from deployfix.web import app as webapp

    saved = (dict(webapp._WORKERS), dict(webapp._JOBS), dict(webapp._REMOTE_BRIDGES))
    try:
        # ① 会话流：两条事件 + 结束；另有一条"空且已结束"（零帧）。
        worker = webapp.SessionWorker("", {}, "sse0001")
        worker._push({"type": "state", "payload": {"state": "DIAGNOSE"}})
        worker._push({"type": "tool_call", "payload": {"name": "exec_command"}})
        worker.done = True
        webapp._WORKERS["sse0001"] = worker
        empty_worker = webapp.SessionWorker("", {}, "sse0002")
        empty_worker.done = True
        webapp._WORKERS["sse0002"] = empty_worker

        # ② 自检进度流（`ProgressJob`）：两条 progress + 一条 job_done。
        job = webapp.ProgressJob()
        job.push("progress", {"message": "正在检查 Docker…"})
        job.push("progress", {"message": "正在检查端口占用…"})
        job.push("job_done", {"result": {"blocked": False, "summary": "环境自检通过"},
                              "transient": True})
        job.done = True
        webapp._JOBS["ssejob0001"] = job

        bridge = webapp._RemoteBridge({})
        bridge._on_event({"type": "step", "seq": 1, "payload": {"text": "正在推送引擎分发包…"}})
        bridge._on_event({"type": "step", "seq": 2, "payload": {"text": "远端解压完成"}})
        bridge._on_event({"type": "step", "seq": 0,
                          "payload": {"text": "seq=0 的事件不参与补发过滤"}})
        bridge.done = True
        webapp._REMOTE_BRIDGES["sserem0001"] = bridge
        yield
    finally:
        webapp._WORKERS.clear()
        webapp._WORKERS.update(saved[0])
        webapp._JOBS.clear()
        webapp._JOBS.update(saved[1])
        webapp._REMOTE_BRIDGES.clear()
        webapp._REMOTE_BRIDGES.update(saved[2])
        for name, want in (("_WORKERS", saved[0]), ("_JOBS", saved[1]),
                           ("_REMOTE_BRIDGES", saved[2])):
            got = dict(getattr(webapp, name))
            if got != want:
                raise AssertionError(
                    f"seeded_streams 没把 {name} 还原（漏还原会污染同一 pytest 进程里后面的用例）")


def interpreter_candidates() -> set[str]:
    interpreter = pathlib.Path(sys.executable)
    out = {str(interpreter), str(interpreter.resolve())}
    for stem in ("python", "python3",
                 f"python{sys.version_info.major}.{sys.version_info.minor}"):
        out.add(str(interpreter.parent / stem))
    return sorted((item for item in out if item and item != "/"), key=len, reverse=True)


def _ref_roots() -> list[str]:
    roots: list[str] = []
    try:
        import _ref

        pkg = _ref.ref_package_dir()
        roots += [str(pkg), str(pkg.parent), str(pkg.parent.parent)]
    except ImportError:
        pass
    mod = sys.modules.get("deployfix")
    if mod is not None and getattr(mod, "__file__", None):
        pkg = pathlib.Path(mod.__file__).resolve().parent
        roots += [str(pkg), str(pkg.parent), str(pkg.parent.parent)]
    # 长的先替换（否则短的会把长的切坏）
    return sorted({r for r in roots if r and r != "/"}, key=len, reverse=True)


def mask_value(text: str, home: str, mask_keys: set[str] | None = None) -> str:
    out = ISO_RE.sub("<TS>", text)
    for candidate in interpreter_candidates():
        out = out.replace(candidate, "<PYTHON>")
    real_home = os.path.expanduser("~")
    for candidate in {real_home, str(pathlib.Path(real_home).resolve())}:
        if candidate and candidate != "/":
            out = out.replace(candidate, "<HOME>")
    for candidate in {home, str(pathlib.Path(home).resolve())}:
        if candidate:
            out = out.replace(candidate, "<TMP>")
            out = out.replace(candidate.replace(os.sep, "/"), "<TMP>")

    for candidate in _ref_roots():
        if candidate and candidate != "/":
            out = out.replace(candidate, "<REFROOT>")
            out = out.replace(candidate.replace(os.sep, "/"), "<REFROOT>")
    out = SECRET_VALUE_RE.sub("<SECRET>", out)
    for key in sorted(mask_keys or ()):
        pattern = re.compile(
            r'("' + re.escape(key) + r'"\s*:\s*)(?:"[^"]*"|[-+0-9.eE]+|true|false|null)'
        )
        out = pattern.sub(r'\1"<MASKED>"', out)
    return out


def mask(obj, home: str, mask_keys: set[str]):
    """递归掩码：键掩码优先，再做值掩码。"""
    if isinstance(obj, dict):
        out = {}
        for key, value in obj.items():
            low = key.lower()
            if low in SECRET_KEYS or any(low.endswith("_" + secret) for secret in SECRET_KEYS):
                out[key] = "<REDACTED>"
            elif low in mask_keys:
                out[key] = "<MASKED>"
            else:
                out[key] = mask(value, home, mask_keys)
        return out
    if isinstance(obj, list):
        return [mask(item, home, mask_keys) for item in obj]
    if isinstance(obj, str):
        return mask_value(obj, home, mask_keys)
    return obj


def route_inventory(app) -> list[str]:
    framework = {row.split(" ", 1)[1] for row in FRAMEWORK_ROUTES}
    rows = [
        f"{method} {getattr(route, 'path', '')}"
        for route in app.routes
        if getattr(route, "path", "") not in framework
        for method in sorted(getattr(route, "methods", None) or [])
        if method not in ("HEAD", "OPTIONS")
    ]
    return sorted(rows)


FRAMEWORK_ROUTES = ["GET /docs", "GET /docs/oauth2-redirect", "GET /openapi.json", "GET /redoc"]


def route_template_of(method: str, path: str) -> str:
    path = path.split("?", 1)[0]
    parts = path.split("/")
    for template in ROUTE_TEMPLATES:
        verb, pattern = template.split(" ", 1)
        if verb != method:
            continue
        candidate = pattern.split("/")
        if len(candidate) != len(parts):
            continue
        if all(want.startswith("{") and want.endswith("}") or want == got
               for want, got in zip(candidate, parts, strict=True)):
            return template
    return ""


ROUTE_TEMPLATES: list[str] = []


def check_coverage(app, cases: dict) -> dict:
    global ROUTE_TEMPLATES
    inventory = route_inventory(app)
    ROUTE_TEMPLATES = inventory
    known = dict(cases.get("known_uncovered", {}))
    covered: set[str] = set()
    unmatched: list[str] = []
    for case in cases["requests"]:
        template = route_template_of(case["method"], case["path"])
        if template:
            covered.add(template)
        else:
            unmatched.append(f"{case['method']} {case['path']}")
    unknown_keys = sorted(set(known) - set(inventory))
    if unknown_keys:
        raise SystemExit(f"known_uncovered 里有不存在的路由：{unknown_keys}")
    missing = [row for row in inventory if row not in covered and row not in known]
    if missing:
        raise SystemExit(
            "以下路由既没有用例也没有在 cases.json 的 known_uncovered 里写原因：\n  "
            + "\n  ".join(missing)
            + "\n（补一个请求用例，或补一条 known_uncovered 原因）")
    partial = sorted(set(covered) & set(known))
    return {
        "total": len(inventory),
        "inventory": inventory,
        "covered": sorted(covered),
        "partially_covered": partial,
        "uncovered": {row: known[row] for row in sorted(known)},
        "unmatched_requests": sorted(unmatched),
        "summary": (f"{len(inventory)} 条路由：{len(covered) - len(partial)} 条已覆盖 / "
                    f"{len(partial)} 条只覆盖了未命中形状 / "
                    f"{len(known) - len(partial)} 条有意不覆盖（逐条写了原因）"),
    }


def body_of(case: dict, home: str):
    """请求体里的 `<TMP>` 占位符换成真实临时目录（用例不能写死本机的临时路径）。"""
    payload = case.get("json")
    if payload is None:
        return None
    return json.loads(json.dumps(payload).replace("<TMP>", home))


def run_requests(client, cases: dict, token: str, home: str) -> dict:
    mask_keys = {key.lower() for key in cases.get("mask_keys", [])}
    out = {}
    for case in cases["requests"]:
        headers = {}
        if case.get("auth", True):
            headers["X-DeployFix-Token"] = case.get("token", token)
        headers.update(case.get("headers") or {})
        response = client.request(case["method"], case["path"],
                                  headers=headers, json=body_of(case, home))
        content_type = response.headers.get("content-type", "")
        record: dict = {
            "method": case["method"],
            "path": case["path"],
            "auth": bool(case.get("auth", True)),
            "status": response.status_code,
            "content_type": content_type,
        }
        if content_type.startswith("text/event-stream"):
            record["body_kind"] = "sse"
            record["frames"] = [mask_value(frame, home, mask_keys)
                                for frame in response.text.split("\n\n") if frame]
        elif "json" in content_type:
            try:
                body = response.json()
            except ValueError:
                record["body_kind"] = "invalid-json"
                record["text"] = mask_value(response.text, home, mask_keys)
            else:
                record["body"] = mask(body, home, mask_keys)
        else:
            raw = response.content
            record["body_kind"] = "binary"
            if not content_type.startswith("text/html"):
                record["bytes"] = len(raw)
                record["sha256"] = hashlib.sha256(raw).hexdigest()
        out[case["id"]] = record
    return out


def build(cases: dict) -> dict:
    saved = {
        "APP_DIR": cfg.APP_DIR,
        "CONFIG_FILE": cfg.CONFIG_FILE,
        "home_env": os.environ.get("DEPLOYFIX_HOME"),
        "read_token": engine_mod.read_token,
        "caps_APP_DIR": caps_mod.APP_DIR,
    }
    with tempfile.TemporaryDirectory(prefix="df-http-") as tmp:
        home = pathlib.Path(tmp)
        try:
            # 与 tests/test_web*.py 同一套隔离手法：临时 HOME + 默认配置 + 固定 token
            cfg.APP_DIR = home
            cfg.CONFIG_FILE = home / "config.toml"
            caps_mod.APP_DIR = home
            os.environ["DEPLOYFIX_HOME"] = str(home)
            cfg.write_default_config(path=home / "config.toml", force=True)
            token = cases["token"]
            engine_mod.read_token = lambda: token

            from fastapi.testclient import TestClient

            app = create_app()
            coverage = check_coverage(app, cases)
            with frozen_probes(), seeded_streams(), TestClient(app) as client:
                responses = run_requests(client, cases, token, str(home))
        finally:
            cfg.APP_DIR = saved["APP_DIR"]
            cfg.CONFIG_FILE = saved["CONFIG_FILE"]
            caps_mod.APP_DIR = saved["caps_APP_DIR"]
            engine_mod.read_token = saved["read_token"]
            if saved["home_env"] is None:
                os.environ.pop("DEPLOYFIX_HOME", None)
            else:
                os.environ["DEPLOYFIX_HOME"] = saved["home_env"]

        return {
            "note": "由 regen.py 用**参考实现**（真 FastAPI app + TestClient + 临时 HOME）生成，**不要手改**",
            "masks": {
                "value": ["ISO 时间戳 → <TS>", "临时 home 路径 → <TMP>", "真实用户 home → <HOME>",
                          "sk-… 形态的密钥 → <SECRET>（保险丝）"],
                "keys": sorted(key.lower() for key in cases.get("mask_keys", [])),
                "secrets": ["api_key/apikey/token/secret/password/authorization → <REDACTED>"],
            },
            "token": "<TOKEN>",
            "routes": coverage,
            "responses": responses,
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
    print(f"已写 expected.json：{len(expected['responses'])} 个请求用例；{expected['routes']['summary']}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
