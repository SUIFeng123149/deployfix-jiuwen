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
sys.path.insert(0, str(ROOT.parent / "python-reference"))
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
        if is_ddl:
            return _Cursor(owner, text, [], record=False)
        CALLS.append({"sqlite": "execute", "sql": text, "params": list(params or ())})
        if owner.raise_name:                        # 查询失败
            raise _SqliteError(owner.raise_name)
        if "kb_fts" in lowered:                     # FTS5 那一张表
            return _Cursor(owner, text, owner.fts_rows)
        return _Cursor(owner, text, owner.case_rows)

    def executescript(self, script):
        pass

    def commit(self):
        pass

    def close(self):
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
        except Exception:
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
