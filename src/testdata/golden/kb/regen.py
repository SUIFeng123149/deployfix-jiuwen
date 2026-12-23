r"""`kb/*` + `rag/*` 的**本地面**金标的参考侧生成器（P2 第二十四块）。

用法（ext4 沙盒里跑，输出写回 D:）：

    python3 testdata/golden/kb/regen.py --out-dir /mnt/d/.new_project/deployfix/testdata/golden/kb

Go 侧对位的包是 `internal/kb`（本地面）+ `internal/tools` 的 `kb_search` 处理器。

**这一层冻的是什么** —— KB 检索面的四类判据：

| 判据 | 参考实现 | 冻住的是 |
|---|---|---|
| **签名 fast-path** | `kb/search.py` 的 `sig = extract_signature(...)` + `self.store.get_case_by_signature(sig.sig_hash)` | 报错文本 → 签名 → **先查自建案例**（命中就带上 `case`） |
| **BM25 打分/排序口径** | `rag/bm25.py` 的 `_escape` + `search`（SQLite **FTS5 trigram** 的 `bm25()`） | 查询串怎么拼（≥3 字、上限 12、`AND`、空串 `zznope`）、**读的那条 SQL 与参数**、`score` 的 4 位舍入、`text[:400]` |
| **只读 SQLite 的查询面** | `kb/db.py` 的 `get_case_by_signature` / `get_case` / `list_cases` / `signature_hits` / `_row_to_case` | 每条查询的 **SQL + 参数**、行 → `FixCase` 的字段还原（`steps` / `env_snapshot` 的 JSON 解析） |
| **降级与融合** | `rag/hybrid.py` 的 RRF + `rag/chunker.py` + `rag/store.py` 的 `VectorDepsMissing` 分支 | RRF 权重/名次/稳定性、500/50 分块、**缺向量依赖 → 降级 BM25 并记 `vector_error`（不许崩）** |
| **出网那半** | `kb/search.py` 的 `search_project_issues`（GitHub Search API） | 拼出来的 **URL（含 `per_page`）+ 请求头 + 12s 超时**、结果裁剪（title 120 / body 400）、失败**静默降级成 `[]`** |

**注入面**（每一条都是"读机器 / 写机器 / 出网 / 读时钟"）：

| 参考实现里的名字 | 换成 |
|---|---|
| `kb.db.sqlite3` / `rag.bm25.sqlite3` | **假 sqlite3**（`connect` 的 DSN 进 `opens`；`execute` 的 **SQL + 参数**、`fetchone`/`fetchall` 逐字进 `calls`） |
| `pathlib.Path.mkdir` | 假文件系统（**只做"不真写盘"这一件事**；`kb.db` 的 `parent.mkdir` 在参考实现里会真建目录） |
| `deployfix.kb.search.os` | 假 `os`（`os.environ` 的 `GITHUB_TOKEN` + `os.path.expanduser`） |
| `deployfix.rag.store.VectorStore` | **假向量后端**（只回答"装没装"：`missing` 抛 `VectorDepsMissing`、`installed` 给一个假集合、`mismatch` 抛 `RuntimeError`；**绝不 import chromadb/fastembed**） |
| `urllib.request.urlopen` / `urllib.request.Request` | 假网络（URL + 请求头 + 超时逐字进 `calls`；**一次真连接都不发生**） |
| `deployfix.errors.signature.extract_signature` | **真实现**（纯函数，已在 `internal/errs` 冻过；本域只借它算签名） |
| `deployfix.kb.models.FixCase` | **真实现**（pydantic 数据模型；`_row_to_case` 的字段还原正是本域要冻的东西） |

**一次真子进程、一次真连接、一次真写盘都没有。**

两处**假件的口径**（都是"Go 侧不存在的那一半"，写在这里而不是藏起来）：

1. **构造期的写面不进契约**：参考实现的 `KBStore.__init__` / `BM25Index.__init__` 会
   `CREATE TABLE` + `_migrate_legacy_fts` + `commit()`，`db_path.parent.mkdir()` 还会**真建目录**
   （**写面**）——Go 侧是**只读**的，一条 DDL 都不执行、一个目录都不建（写面在 `internal/kb`
   里响亮登记为"未迁移"）。所以假件**不记**这几条（`_Conn.execute` 里的 DDL 分支、
   `executescript` / `commit` / `sqlite_master` 探测、`Path.mkdir`）。
   被冻的是**查询操作本身**；连接的 DSN 另记在 `opens` 里（仍进契约）。
2. **`close` 不进契约**：参考实现**从不** `close`（`get_kb` 把连接缓存到进程结束，靠 GC），
   Go 侧必须 `close`（否则每次工具调用泄漏一个只读句柄）。**关闭时机不是判据**，
   所以假件的 `close()` 不记 `calls`；"该关的都关了"由 `internal/kb` 的单测单独钉。

**生产闸门不进本域契约**：`internal/kb` 的出网原语（GitHub Search API）挂
`DEPLOYFIX_KB_ALLOW_NETWORK`（默认关着），金标重放走的永远是**注入的假 opener**；
"闸门关着时一次都不出网 + 措辞是'没做'而不是'试过了没结果'"由 `internal/kb` 的哨兵单测
与真机验收单独钉。

**异常分支只冻类名**（掩码成 `<EXC>`，不带正文）：本域的错误分支是参考实现里**未捕获**的
异常（连接失败 / 行数对不上 / 向量库换模型），Go 侧的 `error` 文本（没有
`[Errno 13] Permission denied` 那种 Python 形状）本来就不该逐字对齐；金标冻的是
"**这一条会响亮报错，而不是静默返回成功值**"。
"""
from __future__ import annotations

import argparse
import contextlib
import json
import pathlib
import sys
import types
import urllib.error
import urllib.parse
import urllib.request

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]
sys.path.insert(0, str(ROOT.parent / "python-reference"))   # `_ref`（参考实现已归档）
from _ref import ensure_on_path  # noqa: E402  （找不到会响亮回错，绝不静默）

ensure_on_path()

from deployfix.kb import db as KDB  # noqa: E402
from deployfix.kb import models as KM  # noqa: E402
from deployfix.kb import search as KS  # noqa: E402
from deployfix.rag import bm25 as B  # noqa: E402
from deployfix.rag import chunker as C  # noqa: E402
from deployfix.rag import hybrid as H  # noqa: E402
from deployfix.rag import store as ST  # noqa: E402

CALLS: list = []
OPENS: list = []
CURRENT: dict = {}
PYHOME = str(pathlib.Path.home())


# ── 通用小工具 ──────────────────────────────────────────────────────────────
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
    """`<LIVE_HOME>` → 固定的 `/home/tester`；`<REAL_HOME>` → **跑 regen 这台机器**的真 home。"""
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


# ── 假 sqlite3 ──────────────────────────────────────────────────────────────
class _SqliteError(Exception):
    """假 sqlite3 的 `OperationalError`（`bm25.search` 的 `except` 认的就是它）。"""


_DDL_PREFIXES = ("create", "drop", "insert", "update", "delete", "pragma", "begin", "commit")


class _Cursor:
    def __init__(self, owner: _FakeSQLite, sql: str, rows: list, record: bool = True) -> None:
        self._owner = owner
        self._sql = sql
        self._rows = rows
        self._record = record

    def fetchone(self):
        if self._record:
            CALLS.append({"sqlite": "fetchone"})
        return tuple(self._rows[0]) if self._rows else None

    def fetchall(self):
        if self._record:
            CALLS.append({"sqlite": "fetchall"})
        return [tuple(row) for row in self._rows]


class _Conn:
    def __init__(self, owner: _FakeSQLite) -> None:
        self._owner = owner

    def execute(self, sql, params=()):
        owner = self._owner
        text = str(sql)
        lowered = text.lstrip().lower()
        is_ddl = lowered.startswith(_DDL_PREFIXES)
        if "sqlite_master" in lowered:              # `_migrate_legacy_fts` 的探测：无老表
            return _Cursor(owner, text, [], record=False)
        if is_ddl:                                  # 写面（Go 侧只读，不执行）→ 不进契约
            return _Cursor(owner, text, [], record=False)
        CALLS.append({"sqlite": "execute", "sql": text, "params": list(params or ())})
        if owner.raise_name:                        # 查询失败
            raise _SqliteError(owner.raise_name)
        if "kb_fts" in lowered:                     # FTS5 那一张表
            return _Cursor(owner, text, owner.fts_rows)
        return _Cursor(owner, text, owner.case_rows)

    def executescript(self, script):
        pass                                        # 建表（写面）→ 不进契约

    def commit(self):
        pass                                        # 写面 → 不进契约

    def close(self):
        # **刻意不记 calls**：参考实现从不 close（连接缓存到进程结束），
        # Go 侧必须 close —— 关闭时机不是判据（见文件头）。
        pass


class _FakeSQLite:
    """假 `sqlite3` 模块：只实现本域用到的那几个名字。"""

    Error = _SqliteError
    OperationalError = _SqliteError
    DatabaseError = _SqliteError

    def __init__(self, rows: list, raise_name: str = "", connect_raise: str = "",
                 fts_rows: list | None = None) -> None:
        self.case_rows = [list(row) for row in (rows or [])]
        self.fts_rows = [list(row) for row in ((rows or []) if fts_rows is None else fts_rows)]
        self.raise_name = str(raise_name or "")
        self.connect_raise = str(connect_raise or "")

    def connect(self, dsn, *args, **kwargs):
        OPENS.append({"sqlite": "connect", "dsn": str(dsn)})
        if self.connect_raise:
            raise _SqliteError(self.connect_raise)
        return _Conn(self)


# ── 假文件系统（只做"不真写盘"）─────────────────────────────────────────────
def fake_mkdir(self, mode=0o777, parents=False, exist_ok=False):
    """`Path.mkdir` 是**写面**（参考实现在这里真建目录）——Go 侧只读，一个目录都不建，
    所以这条**不进 `calls`**（不是判据），假件只负责"别真写盘"。"""
    return None


# ── 假向量后端（只回答"装没装"，绝不 import）─────────────────────────────────
class _FakeVectorStore:
    def __init__(self, path, embedder) -> None:
        CALLS.append({"vector_store": [str(path), embedder.model_name]})
        mode = str(CURRENT.get("vector_backend") or "installed")
        if mode == "missing":
            raise ST.VectorDepsMissing("chromadb")
        if mode == "mismatch":
            raise RuntimeError(
                "向量库由 embedding 模型 old-model 构建，当前配置为 " + embedder.model_name
                + "——请运行 deployfix kb reindex 重建索引后再检索")
        self.path = path
        self.embedder = embedder

    def search(self, query, top_k=10):
        CALLS.append({"vector_search": [str(query), int(top_k)]})
        return [dict(row) for row in (CURRENT.get("dense_rows") or [])]


# ── 假网络（GitHub Search API；一次真连接都不发生）──────────────────────────
class _FakeRequest:
    def __init__(self, url, headers=None, **kwargs) -> None:
        self.url = str(url)
        self.headers = dict(headers or {})


class _FakeResponse:
    def __init__(self, text: str) -> None:
        self._text = text

    def read(self):
        return self._text.encode("utf-8")

    def __enter__(self):
        return self

    def __exit__(self, *exc):
        return False


def fake_urlopen(request, timeout=None, **kwargs):
    headers = [[str(k), str(v)] for k, v in (request.headers or {}).items()]
    CALLS.append({"urlopen": [str(request.url), headers, timeout]})
    if CURRENT.get("urlopen_raise"):
        raise OSError("urlopen boom")
    body = CURRENT.get("body_text")
    if body is None:
        body = json.dumps(CURRENT.get("issues") or {})
    return _FakeResponse(str(body))


# ── 注入 / 还原 ─────────────────────────────────────────────────────────────
def _snapshot() -> dict:
    saved: dict = {}
    _put(saved, "kb_db_sqlite3", KDB.sqlite3)
    _put(saved, "rag_bm25_sqlite3", B.sqlite3)
    _put(saved, "search_os", KS.os)
    _put(saved, "store_vectorstore", ST.VectorStore)
    _put(saved, "path_mkdir", pathlib.Path.mkdir)
    _put(saved, "urlopen", urllib.request.urlopen)
    _put(saved, "request", urllib.request.Request)
    return saved


ORIGINALS = _snapshot()


@contextlib.contextmanager
def injected(case: dict):
    global CALLS, OPENS, CURRENT
    saved = _snapshot()
    CALLS = []
    OPENS = []
    CURRENT = dict(case)
    fake_sqlite = _FakeSQLite(case.get("rows"), str(case.get("sqlite_raise") or ""),
                              str(case.get("connect_raise") or ""),
                              case.get("bm25_rows") if "bm25_rows" in case else None)
    KDB.sqlite3 = fake_sqlite
    B.sqlite3 = fake_sqlite
    KS.os = types.SimpleNamespace(
        environ=dict(case.get("environ") or {}),
        path=types.SimpleNamespace(
            expanduser=lambda path: str(path).replace("~", str(case.get("home") or "/home/tester"), 1)))
    ST.VectorStore = _FakeVectorStore
    pathlib.Path.mkdir = fake_mkdir
    urllib.request.urlopen = fake_urlopen
    urllib.request.Request = _FakeRequest
    try:
        yield
    finally:
        KDB.sqlite3 = saved["kb_db_sqlite3"]
        B.sqlite3 = saved["rag_bm25_sqlite3"]
        KS.os = saved["search_os"]
        ST.VectorStore = saved["store_vectorstore"]
        pathlib.Path.mkdir = saved["path_mkdir"]
        urllib.request.urlopen = saved["urlopen"]
        urllib.request.Request = saved["request"]
        CALLS = []
        OPENS = []
        CURRENT = {}


def _assert_restored() -> None:
    """收尾自检：**七个**模块级名字必须回到开跑前的身份（同域内的全局也要清空）。

    `pathlib.Path.mkdir` 被 pytest 自己用（漏还原会让后面的域迟到地红甚至 INTERNALERROR），
    所以这一条是**同一次运行里唯一**能把矛头指向泄漏者的警报。
    """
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


# ── 逐条用例 ────────────────────────────────────────────────────────────────
DISPATCH: dict = {}


def _register(name):
    def wrapper(fn):
        DISPATCH[name] = fn
        return fn
    return wrapper


def _db_path(case) -> pathlib.Path:
    return pathlib.Path(str(case.get("db") or "/kb/kb.db"))


def case_obj(case: KM.FixCase | None):
    return jsonable(case) if case is not None else None


def _index_of(case) -> B.BM25Index:
    """造一个 BM25Index（构造期的 DDL 是**写面**：假件根本不记，见 `_Conn.execute`）。"""
    return B.BM25Index(_db_path(case))


def _store_of(case) -> KDB.KBStore:
    return KDB.KBStore(_db_path(case))


@_register("chunk_text")
def _c_chunk_text(case):
    size = int(case.get("size") or C.DEFAULT_CHUNK_SIZE)
    overlap = int(case.get("overlap") or C.DEFAULT_OVERLAP)
    return {"chunks": [str(chunk) for chunk in
                       C.chunk_text(str(case.get("text") or ""), size=size, overlap=overlap)]}


@_register("merge_scores")
def _c_merge_scores(case):
    hits = H.merge_scores([dict(item) for item in (case.get("dense") or [])],
                          [dict(item) for item in (case.get("bm25") or [])],
                          weight_dense=float(case.get("weight_dense", 0.6)),
                          weight_bm25=float(case.get("weight_bm25", 0.4)),
                          top_k=int(case.get("top_k") or 5))
    return {"hits": jsonable(hits)}


@_register("doc_id_for")
def _c_doc_id_for(case):
    return {"doc_id": str(B.doc_id_for(str(case.get("source") or ""), str(case.get("url") or ""),
                                       int(case.get("chunk_index") or 0)))}


@_register("bm25_escape")
def _c_bm25_escape(case):
    return {"escaped": str(B.BM25Index._escape(str(case.get("query") or "")))}


@_register("bm25_search")
def _c_bm25_search(case):
    index = _index_of(case)
    hits = index.search(str(case.get("query") or ""), top_k=int(case.get("top_k") or 10))
    return {"hits": jsonable(hits)}


@_register("store_case_by_signature")
def _c_store_case_by_signature(case):
    store = _store_of(case)
    return {"case": case_obj(store.get_case_by_signature(str(case.get("sig_hash") or "")))}


@_register("store_get_case")
def _c_store_get_case(case):
    store = _store_of(case)
    return {"case": case_obj(store.get_case(str(case.get("case_id") or "")))}


@_register("store_list_cases")
def _c_store_list_cases(case):
    store = _store_of(case)
    status = case.get("status")
    rows = store.list_cases(limit=int(case.get("limit") or 20),
                            status=None if status is None else str(status))
    return {"cases": [jsonable(row) for row in rows]}


@_register("store_signature_hits")
def _c_store_signature_hits(case):
    store = _store_of(case)
    return {"hits": int(store.signature_hits(str(case.get("sig_hash") or "")))}


@_register("parse_github_repo")
def _c_parse_github_repo(case):
    return {"repo": KS.parse_github_repo(str(case.get("git_url") or ""))}


@_register("issue_search")
def _c_issue_search(case):
    issues = KS.search_project_issues(str(case.get("repo") or ""),
                                      str(case.get("raw_error") or ""),
                                      top_k=int(case.get("top_k") or 3),
                                      token=(str(case["token"]) if case.get("token") else None))
    return {"issues": jsonable(issues)}


def _knowledge_base(case) -> KS.KnowledgeBase:
    config = dict(case.get("config") or {})
    return KS.KnowledgeBase(config)


@_register("vector_init")
def _c_vector_init(case):
    kb = _knowledge_base(case)
    return {"mode": str(kb.mode), "vector_error": str(kb.vector_error),
            "vector_enabled": bool(kb.vector_enabled),
            "embedder_model": (kb.embedder.model_name if kb.embedder is not None else None),
            "root": str(kb.root)}


@_register("kb_search")
def _c_kb_search(case):
    kb = _knowledge_base(case)
    result = kb.search(str(case.get("raw_error") or ""), top_k=int(case.get("top_k") or 5))
    return {"signature": jsonable(result["signature"]), "case": case_obj(result["case"]),
            "hits": jsonable(result["hits"]), "mode": str(result["mode"]),
            "vector_error": str(kb.vector_error)}


@_register("constants")
def _c_constants(case):
    return {
        "DEFAULT_CHUNK_SIZE": int(C.DEFAULT_CHUNK_SIZE),
        "DEFAULT_OVERLAP": int(C.DEFAULT_OVERLAP),
        "RRF_K": float(H.RRF_K),
        "weight_dense": 0.6,
        "weight_bm25": 0.4,
        "kb_path_default": "~/deployfix-data/kb",
        "db_file_name": "kb.db",
        "chroma_dir_name": "chroma",
        "collection_name": "kb_docs",
        "hnsw_space": "cosine",
        "default_embedding_model": "sentence-transformers/paraphrase-multilingual-MiniLM-L12-v2",
        "bm25_min_word_len": 3,
        "bm25_max_words": 12,
        "bm25_no_match_query": "zznope",
        "bm25_text_chars": 400,
        "bm25_score_digits": 4,
        "hybrid_score_digits": 6,
        "search_top_k_default": 5,
        "search_top_k_multiplier": 2,
        "search_words_limit": 30,
        "signature_normalized_chars": 200,
        "raw_error_fallback_chars": 300,
        "issue_words_limit": 4,
        "issue_word_min": 3,
        "issue_word_max": 24,
        "issue_url_prefix": "https://api.github.com/search/issues?q=",
        "issue_per_page_multiplier": 2,
        "issue_sort": "updated",
        "issue_timeout_s": 12,
        "issue_title_chars": 120,
        "issue_body_chars": 400,
        "issue_accept": "application/vnd.github+json",
        "issue_user_agent": "deployfix",
        "issue_auth_scheme": "Bearer ",
        "token_env": "GITHUB_TOKEN",
        "case_columns": ["id", "sig_hash", "kind", "stack", "deploy_method", "symptom",
                         "root_cause", "steps", "verification", "session_id", "env_snapshot",
                         "status", "votes", "created_at"],
        "count_sql": "SELECT count(*) FROM cases",
    }


def run_case(case: dict, home: str) -> dict:
    case = live_expand(case, home or "/home/tester")
    with injected(case):
        fn = case["fn"]
        if fn not in DISPATCH:
            raise AssertionError(f"未知 fn：{fn}")
        if (case.get("vector_backend") == "installed"
                and ((case.get("config") or {}).get("rerank") or {}).get("enabled")):
            raise AssertionError("这一条会真的 import fastembed（重排路径）—— 本域禁止")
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
        "note": "由 regen.py 跑参考实现（`kb/search.py` + `kb/db.py` + `kb/models.py` + "
                "`rag/{bm25,chunker,hybrid,store}.py` 的**本地面**）生成；"
                "假 sqlite3（DSN 进 opens、SQL+参数+fetchone/fetchall 逐字进 calls）/ "
                "假文件系统（只做'不真写盘'）/ **假向量后端**（只回答装没装，绝不 import "
                "chromadb/fastembed）/ 假网络（GitHub Search API 的 URL+请求头+超时逐字进 calls）。"
                "**一次真连接、一次真写盘、一次真子进程都没有**。"
                "构造期的 DDL 是写面（Go 侧只读，不执行）→ 构造后清一次 calls；"
                "`close` 不进 calls（参考实现从不 close）。异常分支只冻类名（`<EXC>`）。"
                "敏感值已掩码，**不要手改**",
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
