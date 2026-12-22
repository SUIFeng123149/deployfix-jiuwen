"""界面源码的**单一事实来源**守卫（v0.56.56，`DECISIONS` D66）。

# 为什么要有这一份

Go 版彻底独立之后（用户 2026-09-24 原话「不需要再看 python 版的了，现在 go 版已经彻底独立出来了」），
**产品界面**就是引擎 `go:embed` 的那一份：

    internal/webstatic/static/index.html

而 Python 备份里的 `src/deployfix/web/static/index.html` **冻在 v0.56.55**，只作历史留档。

换锚之前，界面守卫（`test_ui_views.py` / `test_settings_form.py` / `test_template_options.py` /
`test_web_theme.py` / `test_web_llm_api.py` / `test_web.py` 的两条）读的**全是 Python 那份** ——
于是"改了产品界面、守卫一个都不响"：**守检测的是一份再也不会变的老文件**。
这一族的教训在仓库里已经写死过（"判据住在没人跑的执行面上"），所以换锚之后必须有守卫**钉住锚点本身**，
否则下一个人会把某条判据又写回 Python 那份，而**没有任何东西会红**。

# 这一份钉三件事

1. **界面守卫读的是 Go 那份**（逐个点名文件 + 断言它读的路径就是 Go 那份，不靠人的记性）；
2. **界面源 = `go:embed` 的那一份**：`webstatic.SourceRelativePath` 必须等于
   "嵌入目录 + 首页文件名"（Go 侧的 `TestEmbeddedIndexMatchesConstants` 也钉了同一条，
   这里从 Python 测试侧再钉一次 —— 两侧都红才叫"真的钉住了"）；
3. **产品界面的版本口径**：Go 页面里的 `UI_VERSION` == `pyproject.toml` 的 version
   （Go 产物经 ldflags 从 `pyproject.toml` 取版本 ⇒ 页面里那条"服务端/页面版本不一致"守卫才成立）。

# 允许存在的例外（**逐条点名、带理由**，不是"整类放行"）

* `tests/test_client_packaging.py` / `tests/test_client_installer.py`：它们测的是
  **Python 客户端的打包行为**（"界面页面必须进包，否则打开是白屏"）—— 那是 Python 备份自己的
  自洽判据，与 Go 版无关（Go 客户端不发页面：页面在引擎里）。留它们在 `src/**` 上是对的。
* `testdata/golden/webstatic/regen.py` 里那句 `import ... STATIC_DIR`：`constants` 用例仍然要读
  参考实现的**路由表**（`INDEX_ROUTE_METHODS` 是从真 app 数出来的），只有**页面字节**换了源。
"""

from __future__ import annotations

import re
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
# ⚠ 布局（2026-10-07 起）：**Go 源码在 `src/`**（`src/go.mod`，模块名 `deployfix/src`），
#   而 Python 参考实现已**归档出 `src/`**（`python-reference/`）。
GO_UI = ROOT / "src" / "internal" / "webstatic" / "static" / "index.html"
# Python 那份界面的落点：优先解包出来的参考实现，不在就退回（老路径，已不存在）。
PY_UI_ARCHIVED = ROOT / "python-reference" / "src" / "deployfix" / "web" / "static" / "index.html"

# 以"产品界面"为判据对象的测试：**必须**读 Go 那份（换锚前它们读的是 Python 那份）。
GO_UI_GUARDS = [
    "tests/test_ui_views.py",
    "tests/test_settings_form.py",
    "tests/test_template_options.py",
    "tests/test_web_theme.py",
    "tests/test_web_llm_api.py",
    "tests/test_web.py",
    "tests/test_budget_guard.py",
    "tests/test_web_settings_api.py",
]

# 允许继续引用 Python 那份的地方（**逐条写理由 + 给一个必须存在的标记**；不在表里的引用会让本文件红）。
# 每条 = (文件, 必须能在里面找到的标记, 理由)。
PY_UI_ALLOWED = [
    ("tests/test_client_packaging.py", "web/static/index.html",
     "Python 客户端打包自洽（页面必须进 Python 客户端的包）"),
    ("tests/test_client_installer.py", '"web" / "static" / "index.html"',
     "验 Python 安装器造出来的客户端树里有页面（同上，与 Go 版无关）"),
    ("src/testdata/golden/webstatic/regen.py", "STATIC_DIR",
     "只 import STATIC_DIR 数路由表；页面字节已改成从 Go 那份算（见文件头的换锚说明）"),
    ("tests/test_web.py", 'python-reference" / "src" / "deployfix" / "web" / "static"',
     ("Python 备份自洽那一条（它自己那份页面的 UI_VERSION == 自己的包版本）；"
      "产品界面那条读 Go 那份（`UI_GO`）。⚠ 该文件已归档，跑这条前要先 extract.sh 解包")),
]
PY_UI_ALLOWED_RELS = {rel for rel, _marker, _reason in PY_UI_ALLOWED}
_PY_UI_ALLOWED = {rel: reason for rel, _marker, reason in PY_UI_ALLOWED}


def _go_page() -> str:
    return GO_UI.read_text(encoding="utf-8")


def _squash(text: str) -> str:
    """去掉全部空白 —— 让"分行写的路径拼接"与"一行写全"在检测里等价。"""
    return re.sub(r"\s+", "", text)


def test_product_ui_guards_read_the_go_page():
    """① 界面守卫必须读 Go 那份（逐文件核，避免"只改了一半"）。"""
    bad = []
    for rel in GO_UI_GUARDS:
        squashed = _squash((ROOT / rel).read_text(encoding="utf-8"))
        if 'internal"/"webstatic"/"static"/"index.html"' in squashed or \
           "internal/webstatic/static/index.html" in squashed:
            continue
        if 'src"/"deployfix"/"web"/"static"/"index.html"' in squashed or \
           "src/deployfix/web/static/index.html" in squashed:
            bad.append(f"{rel}：仍在读 Python 那份界面")
        else:
            bad.append(f"{rel}：既没读到 Go 那份也没读到 Python 那份（判据失效？）")
    assert not bad, "界面守卫的锚点不对：\n  " + "\n  ".join(bad)


def test_go_page_exists_and_is_the_embedded_one():
    """② 产品界面源存在，且就是 `internal/webstatic` 嵌进去的那一份。"""
    assert GO_UI.is_file(), f"产品界面源不存在：{GO_UI}"
    constants = (ROOT / "src" / "internal" / "webstatic" / "constants.go").read_text(encoding="utf-8")
    assert 'SourceRelativePath = "internal/webstatic/static/index.html"' in constants, (
        "constants.go 的 SourceRelativePath 没指向 Go 侧界面源")
    # constants.go 里的两个"防漂移"数必须与真文件对得上（改了界面忘了跑 ui_pin.py ⇒ 这里红）。
    import hashlib

    raw = GO_UI.read_bytes()
    got_bytes = re.search(r"(?m)^\tIndexBytes = (\d+)$", constants)
    got_sha = re.search(r'(?m)^\tIndexSHA256 = "([0-9a-f]{64})"$', constants)
    assert got_bytes, "constants.go 里没有 IndexBytes"
    assert got_sha, "constants.go 里没有 IndexSHA256"
    assert int(got_bytes.group(1)) == len(raw), (
        f"constants.go 的 IndexBytes={got_bytes.group(1)} 与界面源 {len(raw)} 字节不一致"
        "（改了界面要跑 `python _scratch/ui_pin.py <新版本>`）")
    assert got_sha.group(1) == hashlib.sha256(raw).hexdigest(), (
        "constants.go 的 IndexSHA256 与界面源不一致（同上，跑 ui_pin.py）")


def test_no_other_python_side_ui_references():
    """③ 除登记在案的例外，仓库里不许再有指向 Python 那份界面的**活引用**。"""
    offenders: list[str] = []
    targets = []
    targets += sorted((ROOT / "tests").glob("*.py"))
    targets += sorted((ROOT / "src" / "internal").rglob("*.go"))
    targets += sorted((ROOT / "src" / "testdata" / "golden").rglob("*.py"))
    pattern = re.compile(r"src/deployfix/web/static/index\.html|"
                         r"src\"\s*/\s*\"deployfix\"\s*/\s*\"web\"\s*/\s*\"static\"")
    for path in targets:
        rel = path.relative_to(ROOT).as_posix()
        if rel in PY_UI_ALLOWED_RELS or rel == "tests/test_ui_source_of_truth.py":
            continue
        for lineno, line in enumerate(path.read_text(encoding="utf-8").splitlines(), start=1):
            # 注释与文档行不是"活引用"（Go 的 `//`、Python 的 `#`、块注释的 `*`）。
            stripped = line.lstrip()
            if stripped.startswith(("#", "//", "*", "/*")):
                continue
            if pattern.search(line):
                offenders.append(f"{rel}:{lineno}")
    assert not offenders, (
        "这些地方还在引用 Python 备份的界面（若是有意保留，请把它连同**理由**加进 PY_UI_ALLOWED）：\n  "
        + "\n  ".join(offenders))


def test_allowed_exceptions_still_hold():
    """④ 例外表不许变成"过期账"：每条都得真的还引用着（否则摘掉它）。"""
    stale: list[str] = []
    for rel, marker, reason in PY_UI_ALLOWED:
        path = ROOT / rel
        if not path.is_file():
            stale.append(f"{rel}：文件不存在了（{reason}）")
            continue
        if marker not in path.read_text(encoding="utf-8"):
            stale.append(f"{rel}：已经找不到标记 {marker!r} ⇒ 请摘掉这条例外（{reason}）")
    assert not stale, "例外表过期：\n  " + "\n  ".join(stale)


def test_ui_version_matches_product_version():
    """⑤ 产品页面的 `UI_VERSION` == `pyproject.toml` 的版本（Go 产物由它经 ldflags 取版本）。"""
    text = (ROOT / "pyproject.toml").read_text(encoding="utf-8")
    match = re.search(r'(?m)^version = "([^"]+)"', text)
    assert match, "pyproject.toml 里没有 version ="
    product = match.group(1)
    page = re.search(r'const UI_VERSION = "([^"]+)"', _go_page())
    assert page, "产品界面里没有 UI_VERSION"
    assert page.group(1) == product, (
        f"界面 UI_VERSION={page.group(1)} 与产品版本 {product} 不一致"
        "（收尾 bump 的五处里包含界面这一处）")
