r"""`kbharvest/*` 金标的参考侧生成器（P3 第十四块：Agent 成功路径的两个写面接线）。

用法（**在 ext4 沙盒里跑**，输出写回 D: 权威副本）：

    # 一致性检查（内循环最常用 —— 走 inner.sh；别手敲 uv run：那会去校验/同步依赖）
    bash /mnt/d/.new_project/_scratch/inner.sh regen kbharvest

    # 重新生成（改完 cases.json 或参考实现之后）
    bash /mnt/d/.new_project/_scratch/inner.sh regen kbharvest \
        --out-dir /mnt/d/.new_project/deployfix/testdata/golden/kbharvest

Go 侧对位的包是 `internal/kb`：重放在 `harvest_golden_test.go`，装配/闸门守卫在
`assembly_test.go`，真 sqlite 行为在 `harvest_test.go`。

**这一层冻的是什么**（判据 | 参考实现 | 冻住的是）：

| 判据 | 参考实现 | 冻住的是 |
|---|---|---|
| **案例落库那一次写** | `kb/harvest.py::harvest_session` → `kb/db.py::upsert_case` | 落进去的 14 列值（**打码之后**的）、`INSERT OR REPLACE` 那条 SQL 与参数、命令/补丁记录的**筛选与截断**（噪声命令、`exit_code == 0`、`int(tier) >= 1`、`[:200]`、`[:120]`、最多 4 行） |
| **返回的案例（没过打码的那一份）** | `harvest_session` 的返回值 | `id`（`c` + uuid 前 10）、`sig_hash`/`kind`（`extract_signature`）、`symptom`/`root_cause` 的 `or` 回落与 400/300 截断、`verification`/`status`/`votes` |
| **write-through 索引那三条写** | `kb/search.py::harvest_index_case` → `KnowledgeBase.index_case`/`index_docs` → `rag/bm25.py::add` | `[kb].index_on_harvest` 的**假值回落**（缺省 True）、正文拼法与 500/50 分块、每个分块 `DELETE` → `kb_chunks` → `kb_fts` 的 **SQL + 参数 + 次序** |
| **注入面自己的形状** | —— | 连的是**哪个 DSN**（`opens`）、假件有没有漏记（`calls`） |

**注入面**（每一条都是"读机器 / 写机器 / 出网 / 读时钟"）：

| 参考实现里的名字 | 换成 |
|---|---|
| 写连接（`KBStore.__init__` 里那次 `sqlite3.connect`） | **假可写连接**（`connect` 的 DSN 进 `opens`；`execute` 的 **SQL + 参数**逐字进 `calls`） |
| `kb/harvest.py` 的 `uuid` | 假 uuid（`uuid4().hex` 用用例里的固定值） |
| `kb/harvest.py` 的 `datetime` | 假时钟（`datetime.now(tz).isoformat(timespec="seconds")` 用用例里的固定值） |
| `kb/search.py` 的 `get_kb` | 假 `get_kb`（**只借** `KnowledgeBase.index_case` 的真实现 + 记账假 bm25 连接；见下面第 2 条口径） |
| `deployfix.secrets_store.mask_patterns` | **真实现**（打码是契约的一半：落库那一份必须被打码，`secrets` 域已经逐字冻过它） |
| `deployfix.errors.signature.extract_signature` | **真实现**（纯函数，`internal/errs` 已冻） |
| `deployfix.kb.models.FixCase` | **真实现**（pydantic 数据模型；返回值就是它的 `model_dump()`） |

**一次真子进程、一次真连接、一次真写盘都没有。**

三处**假件口径**（都是"Go 侧形态不同"的那一半，写在这里而不是藏起来）：

1. **建表/DDL/`commit()` 不进契约**：参考实现的 `KBStore.__init__` 会
   `parent.mkdir` + `executescript`（**真写盘**），`BM25Index.__init__` 会建 FTS5 虚表 +
   `_migrate_legacy_fts`。Go 侧只有 `SQLiteConn.Execute` 一个原语（参考实现是
   `executescript` / `executemany`，形态不同），所以假件**不记**这几条
   （`_WriteConn.execute` 的 DDL/`sqlite_master` 分支、`executescript` / `commit` / `mkdir`）。
   **建表是不是真的能建出来**，由真 sqlite 单测（`harvest_test.go`，含老索引搬迁）
   与真机验收 `acceptance/48` 钉；被冻的是**写操作本身**。
2. **`get_kb(config)` 不进契约**：它是"进程内缓存 + 顺带构造两条连接"的性能面
   （`internal/kb/search.go` 文件头写明"没有迁、对返回体没有影响"），而 `index_case`
   只用到 `bm25`。假 `get_kb` 因此只在 `opens` 里记**一条** bm25 连接（Go 侧也只开这一条）。
3. **`close` 不进契约**：参考实现从不 `close`（靠 GC），Go 侧必须 `close`
   （否则每次调用泄漏一个句柄）—— 关闭时机不是判据，假件的 `close()` 不记 `calls`。

**生产闸门不进本域契约**：`internal/kb` 的写闸门（`DEPLOYFIX_KB_ALLOW_WRITE`，默认关）
不进金标 —— 重放走的永远是**注入的假连接**；"闸门关着时一个目录都不建、一个文件都不开 +
零落痕"由 `internal/kb/assembly_test.go` 的哨兵单测与真机验收 `acceptance/48` 单独钉。

**异常分支只冻类名**（掩码成 `<EXC>`，不带正文）：`argv` 是数字、`argv` 列表里有非字符串、
`tier` 是非法字符串这几档，参考实现会抛 `TypeError`/`ValueError` 一路冒到调用方
（`_harvest_case` 才捕）——Go 侧照"响亮回错"，错误文本不对齐 Python 异常形状。

**敏感值一律掩码**：`_mask()` + `build()` 里的泄漏自查（掩码必须被真值喂过，
否则"掩码坏了"与"没有敏感值"长得一模一样）。
"""
from __future__ import annotations

import argparse
import contextlib
import json
import pathlib
import sys
import types

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]  # testdata/golden/<域>/regen.py → deployfix/
sys.path.insert(0, str(ROOT.parent / "python-reference"))   # `_ref`（参考实现已归档）
from _ref import ensure_on_path  # noqa: E402  （找不到会响亮回错，绝不静默）

ensure_on_path()

from deployfix.kb import db as KDB  # noqa: E402
from deployfix.kb import harvest as KH  # noqa: E402
from deployfix.kb import models as KM  # noqa: E402
from deployfix.kb import search as KS  # noqa: E402
from deployfix.rag import bm25 as B  # noqa: E402
from deployfix.rag import chunker as C  # noqa: E402

CALLS: list = []
OPENS: list = []
CURRENT: dict = {}
PYHOME = str(pathlib.Path.home())

# ── 通用小工具（照抄已有域，别改口径）────────────────────────────────────────
def jsonable(value):
    if isinstance(value, KM.FixCase):
        return jsonable(value.model_dump())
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
    """把用例里的两个占位符换成真值。

    - `<LIVE_HOME>` → 固定的 `home`（默认 `/home/tester`，与其余域口径一致，金标与机器无关）；
    - `<REAL_HOME>` → **跑 regen 这台机器**的真 home（掩码必须被真值喂过：
      掩码坏了 → `expected.json` 里出现真 home → `build()` 的敏感值自查当场抛）。
    """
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
    """**显式 put**：键名撞车当场抛（字典静默去重会让自检器失明）。"""
    if key in table:
        raise AssertionError(f"_snapshot 键名撞车：{key}")
    table[key] = value


# ── 假可写连接（DML 进 calls，DDL/探测不进）───────────────────────────────────
_WRITE_DDL_PREFIXES = ("create", "drop", "pragma", "begin", "commit")


class _Cursor:
    """假游标：本域不在写连接上做任何查询（`fetchone`/`fetchall` 都不会被调）。"""

    def fetchone(self):
        return None

    def fetchall(self):
        return []


class _WriteConn:
    """`sqlite3.Connection` 的写面那几件事（`execute` / `executescript` / `commit` / `close`）。"""

    def execute(self, sql, params=()):
        text = str(sql)
        lowered = text.lstrip().lower()
        if "sqlite_master" in lowered or lowered.startswith(_WRITE_DDL_PREFIXES):
            return _Cursor()          # 建表 / 老索引探测：不进契约（见文件头第 1 条）
        CALLS.append({"sqlite": "execute", "sql": text, "params": list(params or ())})
        return _Cursor()

    def executescript(self, script):
        pass                          # 建表（写面）→ 不进契约

    def commit(self):
        pass                          # Go 侧 autocommit 承担；不是判据

    def close(self):
        pass                          # 参考实现从不 close（见文件头第 3 条）


# ── 假 uuid / 假时钟（案例 id 与 created_at 的两个不确定源）────────────────────
class _FakeNow:
    def __init__(self, text: str) -> None:
        self._text = str(text)

    def isoformat(self, timespec="auto"):
        return self._text


class _FakeDatetime:
    @staticmethod
    def now(tz=None):
        return _FakeNow(str(CURRENT.get("now") or "2026-01-01T00:00:00+00:00"))


class _FakeUuid4:
    def __init__(self, hex_text: str) -> None:
        self.hex = str(hex_text)


def _fake_get_kb(config):
    """`get_kb(config)` 的假件：只开**一条**记账假 bm25 连接（见文件头第 2 条）。

    真实现的那两句 `KBStore(root/"kb.db")` / `BM25Index(root/"kb.db")` 里只有 bm25 参与
    `index_case`；这里用 `KnowledgeBase.__new__` 造一个**跳过 `__init__`** 的实例
    （不建表、不连库），于是 `index_case` / `index_docs` / `chunk_text` 全是**参考实现**给的，
    只有那条连接是记账假件。
    """
    OPENS.append({"sqlite": "connect", "dsn": str(_db_path_of(config))})
    index = B.BM25Index.__new__(B.BM25Index)   # 跳过 __init__（建表 + 老索引迁移 = 真写盘）
    index.conn = _WriteConn()
    engine = KS.KnowledgeBase.__new__(KS.KnowledgeBase)
    engine.store = None
    engine.bm25 = index
    engine.vector = None
    engine.vector_error = ""
    engine.embedder = None
    engine.rerank_cfg = {}
    engine.vector_enabled = False
    return engine


# ── 注入 / 还原 ──────────────────────────────────────────────────────────────
def _snapshot() -> dict:
    saved: dict = {}
    _put(saved, "harvest_uuid", KH.uuid)
    _put(saved, "harvest_datetime", KH.datetime)
    _put(saved, "search_get_kb", KS.get_kb)
    return saved


ORIGINALS = _snapshot()


@contextlib.contextmanager
def injected(case: dict):
    global CALLS, OPENS, CURRENT
    saved = _snapshot()
    CALLS = []
    OPENS = []
    CURRENT = dict(case)
    KH.uuid = types.SimpleNamespace(uuid4=lambda: _FakeUuid4(str(case.get("uuid") or "0" * 32)))
    KH.datetime = _FakeDatetime
    KS.get_kb = _fake_get_kb
    try:
        yield
    finally:
        CALLS = []
        OPENS = []
        CURRENT = {}
        KH.uuid = saved["harvest_uuid"]
        KH.datetime = saved["harvest_datetime"]
        KS.get_kb = saved["search_get_kb"]


def _assert_restored() -> None:
    """收尾自检：注入面必须回到开跑前的**身份**，同域全局也必须清空。"""
    now = _snapshot()
    if set(now) != set(ORIGINALS):
        raise AssertionError("_snapshot 的键集变了："
                             + "、".join(sorted(set(now) ^ set(ORIGINALS))))
    leaked = [name for name, value in ORIGINALS.items() if now[name] is not value]
    for name, value in (("CALLS", CALLS), ("OPENS", OPENS), ("CURRENT", CURRENT)):
        if value:
            leaked.append(name)
    if leaked:
        raise AssertionError("regen 没有还原这些模块级名字：" + "、".join(leaked))


# ── 逐条用例（`fn` 分派）─────────────────────────────────────────────────────
DISPATCH: dict = {}


def _register(name):
    def wrapper(fn):
        DISPATCH[name] = fn
        return fn
    return wrapper


def _expand(path) -> str:
    return str(path).replace("~", str(CURRENT.get("home") or "/home/tester"), 1)


def _db_path_of(config) -> pathlib.Path:
    """参考实现里**调用方**（`core/agent.py::_harvest_case`）那次路径推导：
    `Path(os.path.expanduser(kb_cfg.get("path", "~/deployfix-data/kb"))) / "kb.db"`。"""
    kb_cfg = (config or {}).get("kb") or {}
    return pathlib.Path(_expand(kb_cfg.get("path", "~/deployfix-data/kb"))) / "kb.db"


def _config_of(case) -> dict:
    return dict(case.get("config") or {})


def _harvest_store() -> KDB.KBStore:
    """按调用方的形状建 store（记一次 connect），但跳过 `__init__` 的 mkdir + executescript。"""
    store = KDB.KBStore.__new__(KDB.KBStore)
    store.conn = _WriteConn()
    return store


@_register("harvest_session")
def _c_harvest_session(case):
    config = _config_of(case)
    OPENS.append({"sqlite": "connect", "dsn": str(_db_path_of(config))})
    store = _harvest_store()
    result = KH.harvest_session(
        kb=store,
        session_id=str(case.get("session_id") or ""),
        project_root=pathlib.Path(str(case.get("project_root") or "/proj")),
        deploy_method=str(case.get("deploy_method") or ""),
        stack=str(case.get("stack") or ""),
        command_records=list(case.get("commands") or []),
        patch_records=list(case.get("patches") or []),
        session_dir=pathlib.Path(str(case.get("session_dir") or "/proj/sessions/s1")),
        summary=str(case.get("summary") or ""),
        failing_output=str(case.get("failing_output") or ""),
        env_snapshot=case.get("env_snapshot"),
    )
    return jsonable(result)


@_register("harvest_index_case")
def _c_harvest_index_case(case):
    config = _config_of(case)
    fix_case = KM.FixCase(**(case.get("case") or {}))
    return {"count": int(KS.harvest_index_case(config, fix_case))}


@_register("constants")
def _c_constants(case):
    """写面常量表：**值常量**逐个列出来（SQL 文本不在这里抄第二份 —— 它由各用例的
    动态 `calls` 冻着）。"""
    return {
        "harvest_id_prefix": "c",
        "harvest_id_chars": 10,
        "symptom_chars": 400,
        "root_cause_chars": 300,
        "step_chars": 200,
        "diff_lines": 4,
        "diff_line_chars": 120,
        "diff_join": " ... ",
        "verification": "会话验证通过（verify_probe OK）",
        "status": "candidate",
        "patch_prefix": "修改 ",
        "patch_unknown_path": "?",
        "noise_commands": ["ls", "cat", "head", "tail", "wc", "grep", "which", "pwd", "ps",
                           "ss", "free", "uptime", "env", "whoami", "curl", "wget", "echo"],
        "index_doc_id_prefix": "self:",
        "index_url_scheme": "session://",
        "index_title_prefix": "修复案例: ",
        "index_on_harvest_key": "index_on_harvest",
        "chunk_size_default": int(C.DEFAULT_CHUNK_SIZE),
        "chunk_overlap_default": int(C.DEFAULT_OVERLAP),
    }


def run_case(case: dict, home: str) -> dict:
    case = live_expand(case, home or "/home/tester")
    with injected(case):
        fn = case["fn"]
        if fn not in DISPATCH:
            raise AssertionError(f"未知 fn：{fn}")
        try:
            result = DISPATCH[fn](case)
        except Exception:  # noqa: BLE001 —— 异常分支**只冻类名**（见文件头）
            result = {"error": "<EXC>"}
        calls = jsonable([dict(item) for item in CALLS])
        opens = jsonable([dict(item) for item in OPENS])
    return {"result": _mask_obj(jsonable(result), home),
            "opens": _mask_obj(opens, home),
            "calls": _mask_obj(calls, home)}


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
        "note": "由 regen.py 跑参考实现（`kb/harvest.py::harvest_session` 78 行 + "
                "`kb/search.py::harvest_index_case` 10 行 + `kb/db.py::upsert_case` + "
                "`rag/bm25.py::add` + `rag/chunker.py::chunk_text` 的**真实现**）生成；"
                "注入面：假**可写**连接（connect 的 DSN 进 opens、DML 的 SQL+参数进 calls）/ "
                "假 uuid / 假时钟 / 假 get_kb（只借 `index_case` 真实现）。"
                "**一次真连接、一次真写盘、一次真子进程都没有**。"
                "建表与 `commit()` 是写面形态（Go 侧同一个 Execute 原语）→ 不进 calls；"
                "`deployfix.secrets_store.mask_patterns` 是**真实现**（落库那一份必须打码）。"
                "异常分支只冻类名（`<EXC>`）。敏感值已掩码，**不要手改**",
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
    ap.add_argument("--res-dir", default="", help="（本域没有资源表，参数保留只为与别的域同形）")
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
