from __future__ import annotations

import argparse
import contextlib
import hashlib
import json
import os
import pathlib
import sys
import tempfile

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]
sys.path.insert(0, str(ROOT.parent / "python-reference"))
from _ref import ensure_on_path  # noqa: E402  （找不到会响亮回错，绝不静默）

ensure_on_path()

from deployfix import config as cfg  # noqa: E402
from deployfix import engine as engine_mod  # noqa: E402
from deployfix.web.app import STATIC_DIR, create_app  # noqa: E402

INDEX_FILE_NAME = "index.html"
INDEX_CONTENT_TYPE = "text/html; charset=utf-8"
INDEX_CACHE_CONTROL = "no-store"
INDEX_ROUTE_PATH = "/"
INDEX_ROUTE_METHODS = ["GET"]
SOURCE_RELATIVE_PATH = "internal/webstatic/static/index.html"
EMBED_RELATIVE_DIR = "internal/webstatic/static"

RESOURCES: tuple[str, ...] = (INDEX_FILE_NAME,)

TEXT_LIMIT = 400

GROUPS = (("cases", "cases"),)

INJECTED_NAMES = (
    "cfg_APP_DIR",
    "cfg_CONFIG_FILE",
    "engine_read_token",
    "home_env",
)

#: 同域全局（`injected()` 装、`finally` 清；空着就是判据）。
CURRENT: dict = {"home": None, "token": None}


def _snapshot() -> dict:
    return {
        "cfg_APP_DIR": cfg.APP_DIR,
        "cfg_CONFIG_FILE": cfg.CONFIG_FILE,
        "engine_read_token": engine_mod.read_token,
        "home_env": os.environ.get("DEPLOYFIX_HOME"),
    }


ORIGINALS = _snapshot()


def _differs(name: str, left, right) -> bool:
    if name == "home_env":
        return left != right
    return left is not right


@contextlib.contextmanager
def injected(home: pathlib.Path, token: str):
    saved = _snapshot()
    cfg.APP_DIR = home
    cfg.CONFIG_FILE = home / "config.toml"
    cfg.write_default_config(path=home / "config.toml", force=True)
    os.environ["DEPLOYFIX_HOME"] = str(home)
    engine_mod.read_token = lambda: token
    CURRENT["home"] = str(home)
    CURRENT["token"] = token
    try:
        yield
    finally:
        cfg.APP_DIR = saved["cfg_APP_DIR"]
        cfg.CONFIG_FILE = saved["cfg_CONFIG_FILE"]
        engine_mod.read_token = saved["engine_read_token"]
        if saved["home_env"] is None:
            os.environ.pop("DEPLOYFIX_HOME", None)
        else:
            os.environ["DEPLOYFIX_HOME"] = saved["home_env"]
        CURRENT["home"] = None
        CURRENT["token"] = None


def _assert_restored() -> None:
    now = _snapshot()
    if set(now) != set(ORIGINALS):
        raise AssertionError("_snapshot 的键集变了："
                             + "、".join(sorted(set(now) ^ set(ORIGINALS))))
    if set(now) != set(INJECTED_NAMES):
        raise AssertionError("INJECTED_NAMES 与 _snapshot 的键集不一致："
                             + "、".join(sorted(set(now) ^ set(INJECTED_NAMES))))
    leaked = [name for name, value in ORIGINALS.items() if _differs(name, now[name], value)]
    leaked.extend(name for name, value in CURRENT.items() if value is not None)
    if leaked:
        raise AssertionError("regen 没有还原这些模块级名字：" + "、".join(leaked))


# ── 判据 ─────────────────────────────────────────────────────────────────────
def sha256(data: bytes) -> str:
    return hashlib.sha256(data).hexdigest()


def static_route_methods(app) -> list:
    for route in app.routes:
        if getattr(route, "path", None) == INDEX_ROUTE_PATH:
            return sorted(getattr(route, "methods", None) or [])
    return []


def mounts_of(app) -> list:
    return sorted(getattr(route, "path", "") for route in app.routes
                  if route.__class__.__name__ == "Mount")


def record_of(response) -> dict:
    body = response.content
    record = {
        "status": response.status_code,
        "content_type": response.headers.get("content-type", ""),
        "cache_control": response.headers.get("cache-control", ""),
        "allow": response.headers.get("allow", ""),
    }
    if not str(record["content_type"]).startswith("text/html"):
        record["content_length"] = response.headers.get("content-length", "")
        record["bytes"] = len(body)
        record["sha256"] = sha256(body)
    if 0 < len(body) <= TEXT_LIMIT:
        record["text"] = body.decode("utf-8", "replace")
    return record


def ui_source_bytes() -> bytes:
    return (ROOT / SOURCE_RELATIVE_PATH).read_bytes()


def constants_of(app) -> dict:
    raw = ui_source_bytes()
    seen = static_route_methods(app)
    if seen != INDEX_ROUTE_METHODS:
        raise AssertionError(f"参考实现的 `/` 路由方法变了：{seen}（金标字面量是 "
                             f"{INDEX_ROUTE_METHODS}）")
    return {
        "STATIC_DIR_NAME": STATIC_DIR.name,
        "INDEX_FILE_NAME": INDEX_FILE_NAME,
        "INDEX_CONTENT_TYPE": INDEX_CONTENT_TYPE,
        "INDEX_CACHE_CONTROL": INDEX_CACHE_CONTROL,
        "INDEX_BYTES": len(raw),
        "INDEX_SHA256": sha256(raw),
        "RESOURCES": list(RESOURCES),
        "SOURCE_RELATIVE_PATH": SOURCE_RELATIVE_PATH,
        "EMBED_RELATIVE_DIR": EMBED_RELATIVE_DIR,
        "INDEX_ROUTE_PATH": INDEX_ROUTE_PATH,
        "INDEX_ROUTE_METHODS": INDEX_ROUTE_METHODS,
        "MOUNTS": mounts_of(app),
        "TEXT_LIMIT": TEXT_LIMIT,
    }


DISPATCH: dict = {}


def _register(name):
    def wrapper(fn):
        DISPATCH[name] = fn
        return fn
    return wrapper


@_register("request")
def _c_request(case, _app, client) -> dict:
    return record_of(client.request(case["method"], case["path"]))


@_register("constants")
def _c_constants(_case, app, _client) -> dict:
    return constants_of(app)


def build(cases: dict) -> dict:
    token = str(cases.get("token") or "tok-golden")
    rows: dict = {}
    with tempfile.TemporaryDirectory(prefix="df-webstatic-") as tmp:
        home = pathlib.Path(tmp)
        with injected(home, token):
            from fastapi.testclient import TestClient

            app = create_app()
            with TestClient(app) as client:
                for case in cases["cases"]:
                    if case["fn"] not in DISPATCH:
                        raise AssertionError(f"未知 fn：{case['fn']}")
                    rows[case["id"]] = {
                        "result": DISPATCH[case["fn"]](case, app, client),
                        "calls": [],
                    }
    _assert_restored()
    return {
        "note": "由 regen.py 跑**参考实现**（真 FastAPI app + TestClient + 临时数据目录）生成："
                "`web/app.py` 的 `STATIC_DIR` / `@app.get(\"/\")` → `FileResponse(...)` + "
                "Starlette 的路由方法判定。**不起网络端口、不出网、不起子进程**；"
                "`calls` 恒为 `[]`（这一层没有可注入的机器原语）。"
                "`last-modified` / `etag` **刻意不记**（参考实现从盘上文件的 stat 派生，"
                "Go 侧读 `go:embed`，没有 mtime —— 见 docs_section ④）。**不要手改**",
        "cases": rows,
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
        print(f"金标与参考实现一致（{len(files)} 个文件：expected.json）")
        return 0
    for path, content in files.items():
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_bytes(content.encode("utf-8"))
    expected = json.loads(files[pathlib.Path(opts.out_dir) / "expected.json"])
    print(f"已写 expected.json：{len(expected['cases'])} 条用例"
          f"（界面源 {SOURCE_RELATIVE_PATH}："
          f"{expected['cases']['constants']['result']['INDEX_BYTES']} 字节 / "
          f"sha256 {expected['cases']['constants']['result']['INDEX_SHA256'][:16]}…）")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
