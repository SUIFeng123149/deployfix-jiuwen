r"""`webstatic` 金标的参考侧生成器（P3 第八块）。

用法（**在 ext4 沙盒里跑**，输出写回 D: 权威副本）：

    # 一致性检查（内循环最常用 —— 走 inner.sh；别手敲 uv run：那会去校验/同步依赖）
    bash /mnt/d/.new_project/_scratch/inner.sh regen webstatic

    # 重新生成（改完 cases.json 或参考实现之后）
    bash /mnt/d/.new_project/_scratch/inner.sh regen webstatic \
        --out-dir /mnt/d/.new_project/deployfix/testdata/golden/webstatic

Go 侧对位的包是 `internal/webstatic`：装配守卫在 `assembly_test.go`，重放在 `golden_test.go`。

**这一层冻的是什么**（判据 | 参考实现 | 冻住的是）：

| 判据 | 参考实现 | 冻住的是 |
|---|---|---|
| `constants` | `web/app.py` 的 `STATIC_DIR` + `@app.get("/")` 的字面量 + `app.routes`；**两个页面数从 Go 侧界面源算** | 目录名 / 文件名 / Content-Type / Cache-Control / **字节数 + sha256** / **静态路由只有 `/` 一条且只有 GET** / **没有任何 `Mount`（`/static/index.html` 因此是 404）** |
| `index_get` / `index_query` | 真 FastAPI app + `FileResponse` | 首页的**状态码 / Content-Type / Cache-Control**（**页面身份自 v0.56.56 起不记**，见下） |
| `index_head` / `index_post` / `index_put` / `index_delete` | Starlette 的路由方法判定 | **`/` 只认 GET**：其余方法一律 `405` + `Allow: GET` + `{"detail":"Method Not Allowed"}`（**HEAD 也是 405** —— Starlette 这一版不给 GET 路由自动加 HEAD） |
| `unknown_path` / `unknown_post` / `unknown_asset` / `static_asset` / `index_named` / `static_dir` | FastAPI 的 404 | **只有 `/` 一条静态路由**：`/static/index.html`（哪怕它**真的存在**）与 `/index.html` 都是 `404 {"detail":"Not Found"}` |

**界面源的锚点（v0.56.56 换锚，`DECISIONS` **D66**）**：Go 版彻底独立之后，界面的单一事实来源是
`internal/webstatic/static/index.html`（本仓库里**真正被 `go:embed` 进引擎**的那一份）；
Python 备份里的 `src/deployfix/web/static/index.html` **冻在 v0.56.55**、只作历史留档。
连带三处：① 本文件**不再把它拷进 Go 包**、也不再放进 `artifacts()`（副本与源已经**是同一份**）；
② `constants` 用例的 `INDEX_BYTES` / `INDEX_SHA256` 由 `ui_source_bytes()` **从那份界面源算**
（于是 `--check` 自洽，而"改了界面"仍然被钉住 —— 只是钉在 Go 侧单点上）；
③ `record_of` 对 `text/html` **不记** `bytes` / `sha256` / `content_length`（页面随时会改，
不该等于改金标）。这条判据现在住在三处独立的面上：`constants` 用例、
Go 的 `TestEmbeddedIndexMatchesConstants` / `handler_test.go` / `internal/web/static_test.go`、
真机 `acceptance/38` ④.7/④.8。

**这一域没有 `calls`**（每条用例恒为 `[]`）：参考实现的静态面**没有可注入的机器原语** ——
只有"一条路由 + 从盘上读那份 HTML"。Go 侧读的是 `go:embed` 的**同一个二进制里的字节**
（不读盘、不起子进程、不出网、不写盘、不读时钟）⇒ 所以 Go 侧**一道闸门都不新增**，
`calls` 恒空本身就是判据（`internal/webstatic` 的源码守卫把这件事钉在结构上：那个包连
`os` 都不 import）。

**`../` 路径遍历刻意不进这一域**：`httpx`（`TestClient` 的传输层）会按 RFC 3986
**在客户端**做 remove_dot_segments —— 量到的是"测试客户端的规范化"，不是服务端的契约
（实测 `/../config.toml`、`/..%2f..%2findex.html`、`/%2e%2e/index.html` 全被客户端改成别的路径）。
遍历这条判据由 ① `internal/webstatic` 的专用单测（本层**从不把请求路径拼进文件系统**）
与 ② 真机验收 `acceptance/38` 的**裸 TCP 请求行**（绕开客户端规范化）单独钉。

**异常分支只冻类名**（掩码成 `<EXC>`，本域实际没有异常分支）。
"""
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
ROOT = HERE.parents[2]  # testdata/golden/webstatic/regen.py → deployfix/
sys.path.insert(0, str(ROOT.parent / "python-reference"))   # `_ref`（参考实现已归档）
from _ref import ensure_on_path  # noqa: E402  （找不到会响亮回错，绝不静默）

ensure_on_path()

# ── 参考实现（**逐文件 import**，不许 `import deployfix`）──────────────────────
from deployfix import config as cfg  # noqa: E402
from deployfix import engine as engine_mod  # noqa: E402
from deployfix.web.app import STATIC_DIR, create_app  # noqa: E402

# ── 参考实现里的**字面量**（没有可调用的求值点，逐字抄下来）───────────────────
# `web/app.py` 的 `@app.get("/")` → `FileResponse(STATIC_DIR / "index.html",
# headers={"Cache-Control": "no-store"})`：文件名与那一句 headers 都是源码里的字面量。
# Content-Type 是 `FileResponse` 用 `mimetypes` 猜出来的（`.html` → 带 charset）——
# 这一条**由 `index_get` 的实测响应交叉验证**：这里抄错了，`constants` 与 `index_get`
# 就会互相矛盾（那正是"参考实现改了口径而没人重新生成金标"该有的形状）。
INDEX_FILE_NAME = "index.html"
INDEX_CONTENT_TYPE = "text/html; charset=utf-8"
INDEX_CACHE_CONTROL = "no-store"
INDEX_ROUTE_PATH = "/"
INDEX_ROUTE_METHODS = ["GET"]  # 实测：HEAD 不在里面（Starlette 这一版不给 GET 加 HEAD）
# v0.56.56 换锚（D66）：界面源 = Go 侧那份（本仓库里真正被 `go:embed` 的那一份）。
# 与 `internal/webstatic/constants.go` 的 `SourceRelativePath` **必须逐字一致**；
# `TestEmbeddedIndexMatchesConstants` 另外钉住"它 == EMBED_RELATIVE_DIR + '/' + INDEX_FILE_NAME"。
SOURCE_RELATIVE_PATH = "internal/webstatic/static/index.html"
EMBED_RELATIVE_DIR = "internal/webstatic/static"

# 资源表：这一层只有一个静态资源（首页那份 HTML）。**它现在就是界面源本身** ——
# v0.56.56 起不再有"拷贝"这个动作，这份表只作为 `constants` 用例的一格留着（键序是契约）。
RESOURCES: tuple[str, ...] = (INDEX_FILE_NAME,)

# 短响应体（405 / 404 的 JSON）进契约原文；
# ⚠ 首页那种长响应体自 v0.56.56 起**只进 `constants` 的两个数**（见 `record_of` 的掩码）。
TEXT_LIMIT = 400

#: cases.json 的分组（金标里同名分组；`tests/test_go_golden.py` 的 `DOMAINS` 用它对账）。
GROUPS = (("cases", "cases"),)

# ── 注入 / 还原（这一域顶掉的**只有四个模块级名字**）──────────────────────────
# 为什么需要它们：`create_app()` 必须跑在**临时数据目录**里（否则会去读/写这台机器的
# `~/.deployfix`），而且 token 得是固定的（否则 `/api/v1/*` 的鉴权判据随机器变）。
# `_assert_restored()` 是唯一能看见"泄漏给下一条用例"的警报 —— 不许省、不许放宽。
INJECTED_NAMES = (
    "cfg_APP_DIR",
    "cfg_CONFIG_FILE",
    "engine_read_token",
    "home_env",
)

#: 同域全局（`injected()` 装、`finally` 清；空着就是判据）。
CURRENT: dict = {"home": None, "token": None}


def _snapshot() -> dict:
    """把这一域要顶掉的每一个模块级名字存下来（**身份**比对用）。"""
    return {
        "cfg_APP_DIR": cfg.APP_DIR,
        "cfg_CONFIG_FILE": cfg.CONFIG_FILE,
        "engine_read_token": engine_mod.read_token,
        "home_env": os.environ.get("DEPLOYFIX_HOME"),
    }


ORIGINALS = _snapshot()


def _differs(name: str, left, right) -> bool:
    """环境变量是**值**语义（`os.environ.get` 每次都新建对象），其余比**身份**。"""
    if name == "home_env":
        return left != right
    return left is not right


@contextlib.contextmanager
def injected(home: pathlib.Path, token: str):
    """把数据目录 / 配置文件 / token 指到临时目录（`finally` 里逐项还原）。"""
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
    """收尾自检：注入面必须回到开跑前的**身份**，同域全局也必须清空。

    键集必须一致（字典静默压缩会让自检器失明）：`_snapshot()` 少登记一项，
    这里就少看见一项。
    """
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
    """从**真 app 的路由表**里取 `/` 那条路由的方法（不是抄常量）。"""
    for route in app.routes:
        if getattr(route, "path", None) == INDEX_ROUTE_PATH:
            return sorted(getattr(route, "methods", None) or [])
    return []


def mounts_of(app) -> list:
    """静态目录**有没有被 mount 出去**（`StaticFiles`）——`[]` 就是 `/static/*` 404 的根因。"""
    return sorted(getattr(route, "path", "") for route in app.routes
                  if route.__class__.__name__ == "Mount")


def record_of(response) -> dict:
    """一条响应的判据：状态码 + 四个头 + 体（字节数 / sha256；短体连原文一起）。

    **刻意不记 `last-modified` / `etag`**：参考实现是 `FileResponse`，它从**盘上那份文件的
    stat** 派生出这两个头，而 Go 侧读的是 `go:embed`（编译进去的字节**没有 mtime**）——
    记它们等于强制登记一条本来就没有意义的差异。缓存语义由 `Cache-Control: no-store`
    承担（它本来就禁止缓存）。这条差异在 `docs_section.md` ④ 里有正式登记。
    """
    body = response.content
    record = {
        "status": response.status_code,
        "content_type": response.headers.get("content-type", ""),
        "cache_control": response.headers.get("cache-control", ""),
        "allow": response.headers.get("allow", ""),
    }
    # ⚠ **`text/html` 的响应不记"页面身份"**（v0.56.56，D66）：界面源换成了
    # `internal/webstatic/static/index.html`，改界面不该等于改金标。这条判据改由
    # `constants` 用例的 `INDEX_BYTES` / `INDEX_SHA256`（本文件从**那份界面源**算）
    # + Go 侧 `TestEmbeddedIndexMatchesConstants` + 真机 `acceptance/38` ④.7/④.8 承担。
    # 掩码口径与 `internal/webstatic/golden_test.go` 的 `recordResponse` **逐字对齐**。
    if not str(record["content_type"]).startswith("text/html"):
        record["content_length"] = response.headers.get("content-length", "")
        record["bytes"] = len(body)
        record["sha256"] = sha256(body)
    if 0 < len(body) <= TEXT_LIMIT:
        record["text"] = body.decode("utf-8", "replace")
    return record


def ui_source_bytes() -> bytes:
    """**界面源的字节** —— 读的是 Go 侧那一份（`internal/webstatic/static/index.html`）。

    v0.56.56（`DECISIONS` **D66**）换锚：Go 版彻底独立之后，界面的单一事实来源就是
    `internal/webstatic/static/index.html`（本仓库里**真正被 `go:embed` 进引擎**的那一份），
    Python 备份里的 `src/deployfix/web/static/index.html` 冻在 v0.56.55、只作历史留档。

    为什么 `constants_of` 从这里算而不是从 `STATIC_DIR` 算：`constants` 用例里那两个数
    （`INDEX_BYTES` / `INDEX_SHA256`）是**页面身份的唯一落点**，必须跟着真源走 ——
    否则"改了界面"就等于"改了金标"（而金标是**记录**，不是手改物）。
    这样 `--check` 仍然自洽：它重算的就是同一份字节。
    """
    return (ROOT / SOURCE_RELATIVE_PATH).read_bytes()


def constants_of(app) -> dict:
    raw = ui_source_bytes()
    seen = static_route_methods(app)
    # `/` 那条路由的方法**从真 app 的路由表里数出来**再与字面量对账：
    # 参考实现（或 Starlette）改了"GET 要不要顺带认 HEAD"，这里当场炸 ——
    # 而不是把一条抄来的常量静静地冻进金标（那正是本轮最容易漏的一处判据）。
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


# ── 逐条用例（`fn` 分派：cases.json 的 `fn` 与下面 _register 的名字一一对应）──
DISPATCH: dict = {}


def _register(name):
    def wrapper(fn):
        DISPATCH[name] = fn
        return fn
    return wrapper


@_register("request")
def _c_request(case, _app, client) -> dict:
    """真打一条请求（`TestClient` 走进程内 ASGI，**不监听端口、不出网**）。"""
    return record_of(client.request(case["method"], case["path"]))


@_register("constants")
def _c_constants(_case, app, _client) -> dict:
    """常量表：把这一层所有会被用户看见的口径逐个列出来（缺一个就是一个漂移入口）。"""
    return constants_of(app)


def build(cases: dict) -> dict:
    """跑一遍参考实现（真 FastAPI app + `TestClient` + 临时数据目录）。

    **必须还原环境**：这个函数也会被 `tests/test_go_golden.py` 在**同一个 pytest 进程**里调用
    （守卫要确认"金标 == 参考实现"），所以 `DEPLOYFIX_HOME` / `cfg.APP_DIR` / `engine.read_token`
    都要在 `finally` 里放回去 —— 否则会污染同一会话里后面的用例。
    """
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
                        # 这一层一个注入的机器原语都没有 ⇒ **空表本身就是判据**（见文件头）。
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
    """本域的产物：**只有 `expected.json`**。

    v0.56.56 起**不再**把首页 HTML 拷贝进 Go 包、也不再把它放进这里：
    那一份**就是**界面源本身（`internal/webstatic/static/index.html`），
    "副本与源不许漂移"这条判据换成了 Go 侧的 `TestEmbeddedIndexMatchesConstants`
    （嵌入字节 ↔ `constants.go` 里写死的两个数，见 D66）。
    """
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
    # 一律**按字节**写：`expected.json` 不许被行尾翻译改一个字节。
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
