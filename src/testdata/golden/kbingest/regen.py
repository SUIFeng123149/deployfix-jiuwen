from __future__ import annotations

import argparse
import contextlib
import json
import pathlib
import re
import sys
import time as REAL_TIME

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]
sys.path.insert(0, str(ROOT.parent / "python-reference"))
from _ref import ensure_on_path  # noqa: E402  （找不到会响亮回错，绝不静默）

ensure_on_path()

import httpx as REAL_HTTPX

from deployfix.kb import db as KDB  # noqa: E402
from deployfix.kb import ingest as ING  # noqa: E402
from deployfix.kb import models as KM  # noqa: E402
from deployfix.kb import search as KS  # noqa: E402
from deployfix.rag import store as ST  # noqa: E402

# ── 记账（`calls` / `opens`）──────────────────────────────────────────────────
CALLS: list = []
OPENS: list = []
CURRENT: dict = {}
PYHOME = str(pathlib.Path.home())

def jsonable(value):
    if isinstance(value, KM.FixCase):
        return jsonable(value.model_dump())
    if isinstance(value, KM.KBDoc):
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


def rec(name: str, *payload) -> None:
    """`calls` 记账宏（一条调用 = `{名字: 载荷}`）。"""
    if len(payload) == 0:
        CALLS.append({name: True})
    elif len(payload) == 1:
        CALLS.append({name: jsonable(payload[0])})
    else:
        CALLS.append({name: [jsonable(item) for item in payload]})


_DDL_PREFIXES = ("create", "drop", "pragma", "begin", "commit")

_LIKE_SPECIAL = (".", "+", "*", "?", "(", ")", "[", "]", "{", "}", "^", "$", "|", "\\")


class _Model:

    def __init__(self, spec) -> None:
        spec = spec or {}
        self.cases: dict = {}
        for row in spec.get("cases") or []:
            self.cases[str(row["id"])] = {"votes": int(row.get("votes") or 0)}
        self.fts: list = [{"doc_id": str(item["doc_id"]), "url": str(item["url"])}
                          for item in (spec.get("fts") or [])]
        self.seen: list = [str(item) for item in (spec.get("seen") or [])]
        self.changes = 0


class _Cursor:
    def __init__(self, rows=None, rowcount=0) -> None:
        self._rows = list(rows or [])
        self.rowcount = int(rowcount)

    def fetchone(self):
        return self._rows[0] if self._rows else None

    def fetchall(self):
        return list(self._rows)


class _WriteConn:
    """`sqlite3.Connection` 的写面那几件事（`execute` / `executemany` / `commit` / `close`）。"""

    def __init__(self, model: _Model) -> None:
        self.model = model

    def execute(self, sql, params=()):
        text = str(sql)
        lowered = text.lstrip().lower()
        if lowered.startswith("select changes()"):
            return _Cursor(rowcount=0, rows=[(self.model.changes,)])   # 驱动形态（见文件头第 2 条）
        if "sqlite_master" in lowered or lowered.startswith(_DDL_PREFIXES):
            return _Cursor()                                          # 建表 / 老索引探测：不进契约
        CALLS.append({"sqlite": "execute", "sql": text, "params": list(params or ())})
        rows = self._rows(text, list(params or ()))
        return _Cursor(rowcount=self.model.changes, rows=rows)

    def executemany(self, sql, seq):
        for params in seq:
            self.execute(sql, params)
        return _Cursor()

    def commit(self):
        pass                                                          # Go 侧 autocommit；不是判据

    def close(self):
        pass
    def _rows(self, text, params):
        """迷你模型：只认这几条语句（多了就是"假件比被测对象聪明"）。"""
        model = self.model
        low = text.lower()
        if low.startswith("update cases set status=?"):
            _, case_id = params
            hit = case_id in model.cases
            model.changes = 1 if hit else 0
            return []
        if low.startswith("update cases set votes=votes+"):
            delta, case_id = params
            hit = case_id in model.cases
            model.changes = 1 if hit else 0
            if hit:
                model.cases[case_id]["votes"] += int(delta)
            return []
        if low.startswith("select votes from cases"):
            (case_id,) = params
            if case_id not in model.cases:
                return []
            return [(model.cases[case_id]["votes"],)]
        if low.startswith("insert or replace into cases"):
            model.cases[str(params[0])] = {"votes": int(params[12])}
            model.changes = 1
            return []
        if low.startswith("select doc_id from kb_fts where url like"):
            (pattern,) = params
            rx = _like_regex(pattern)
            return [(item["doc_id"],) for item in model.fts if rx.match(item["url"])]
        if low.startswith("delete from kb_fts where doc_id in"):
            keep, hit = [], 0
            wanted = {str(item) for item in params}
            for item in model.fts:
                if item["doc_id"] in wanted:
                    hit += 1
                    continue
                keep.append(item)
            model.fts = keep
            model.changes = hit
            return []
        if low.startswith("delete from kb_chunks"):
            model.changes = len(params)
            return []
        if low.startswith("delete from kb_fts where doc_id=?"):
            model.changes = 1
            return []
        if low.startswith("insert or replace into kb_chunks"):
            model.changes = 1
            return []
        if low.startswith("insert into kb_fts"):
            model.changes = 1
            return []
        if low.startswith("select url from kb_seen"):
            return [(url,) for url in model.seen]
        if low.startswith("insert or ignore into kb_seen"):
            url = str(params[0])
            if url not in model.seen:
                model.seen.append(url)
            model.changes = 1
            return []
        raise AssertionError("假连接不认识这条语句（补 _WriteConn._rows）：" + text)


def _like_regex(pattern: str) -> re.Pattern:
    out = []
    for char in str(pattern):
        if char == "%":
            out.append(".*")
        elif char == "_":
            out.append(".")
        elif char in _LIKE_SPECIAL:
            out.append("\\" + char)
        else:
            out.append(char)
    return re.compile("".join(out) + r"\Z", re.DOTALL)


# ── 假 httpx / 假 sleep ──────────────────────────────────────────────────────
class _FakeHTTPError(Exception):
    """`httpx.HTTPError` 的替身（`except httpx.HTTPError` 认它）。"""


class ConnectError(_FakeHTTPError):
    """传输层失败的代表（`type(exc).__name__ == "ConnectError"`）。"""


class _FakeResponse:
    def __init__(self, spec: dict) -> None:
        self.status_code = int(spec.get("status") or 200)
        self._body = spec.get("json", {"items": []})
        self._raw = spec.get("raw")

    def json(self):
        if self._raw is not None:
            raise json.JSONDecodeError("Expecting value", str(self._raw), 0)
        return self._body


class _FakeClient:

    def __init__(self, headers=None, timeout=None) -> None:
        self.headers = dict(headers or {})
        self.timeout = timeout

    def __enter__(self):
        return self

    def __exit__(self, *exc):
        return False

    def get(self, url, params=None):
        effective = str(REAL_HTTPX.URL(url, params=params))
        rec("get", effective, [[str(k), str(v)] for k, v in self.headers.items()], self.timeout)
        queue = CURRENT.get("http") or []
        index = CURRENT.setdefault("_http_index", 0)
        CURRENT["_http_index"] = index + 1
        spec = queue[index] if index < len(queue) else {}
        if spec.get("raise"):
            raise ConnectError(str(spec["raise"]))
        return _FakeResponse(spec)


class _FakeHttpx:
    """`kb/ingest.py` 里那个模块级名字 `httpx` 的替身。"""

    Client = _FakeClient
    HTTPError = _FakeHTTPError


class _FakeSqlite3:

    @staticmethod
    def connect(path):
        OPENS.append({"sqlite": "connect", "dsn": str(path)})
        return _WriteConn(_Model(CURRENT.get("db")))


class _FakePath:

    def __init__(self, value) -> None:
        self._value = str(value)

    def __str__(self) -> str:
        return self._value

    def __fspath__(self) -> str:
        return self._value

    def __truediv__(self, other):
        return _FakePath(self._value.rstrip("/") + "/" + str(other))

    @property
    def parent(self):
        return _FakePath(self._value.rsplit("/", 1)[0])

    def mkdir(self, parents=False, exist_ok=False):
        return None


def _fake_sleep(seconds):
    rec("sleep", float(seconds))


# ── 注入 / 还原 ──────────────────────────────────────────────────────────────
def _snapshot() -> dict:
    saved: dict = {}
    _put(saved, "ingest_httpx", ING.httpx)
    _put(saved, "ingest_sqlite3", ING.sqlite3)
    _put(saved, "time_sleep", REAL_TIME.sleep)
    return saved


ORIGINALS = _snapshot()


@contextlib.contextmanager
def injected(case: dict):
    global CALLS, OPENS, CURRENT
    saved = _snapshot()
    CALLS = []
    OPENS = []
    CURRENT = dict(case)
    CURRENT["_http_index"] = 0
    ING.httpx = _FakeHttpx
    ING.sqlite3 = _FakeSqlite3
    REAL_TIME.sleep = _fake_sleep
    try:
        yield
    finally:
        CALLS = []
        OPENS = []
        CURRENT = {}
        ING.httpx = saved["ingest_httpx"]
        ING.sqlite3 = saved["ingest_sqlite3"]
        REAL_TIME.sleep = saved["time_sleep"]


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


def _case_home(case) -> str:
    return str(CURRENT.get("home") or "/home/tester")


def _expand(path) -> str:
    return str(path).replace("~", _case_home(CURRENT), 1)


def _db_path_of(config) -> pathlib.Path:
    """`Path(os.path.expanduser(kb_cfg.get("path", "~/deployfix-data/kb"))) / "kb.db"`。"""
    kb_cfg = (config or {}).get("kb") or {}
    return pathlib.Path(_expand(kb_cfg.get("path", "~/deployfix-data/kb"))) / "kb.db"


def _config_of(case) -> dict:
    return dict(case.get("config") or {})


def _store_of(case):
    """按调用方的形状建 store（记一次 connect），但跳过 `__init__` 的 mkdir + executescript。"""
    OPENS.append({"sqlite": "connect", "dsn": str(_db_path_of(_config_of(case)))})
    store = KDB.KBStore.__new__(KDB.KBStore)
    store.conn = _WriteConn(_Model(case.get("db")))
    return store


def _engine_of(case):
    """`KnowledgeBase` 的替身：跳过 `__init__`（建表 + 连库），只留 `drop_docs`/`index_docs`
    真正用到的那几格（`bm25` / `vector=None`）。"""
    OPENS.append({"sqlite": "connect", "dsn": str(_db_path_of(_config_of(case)))})
    engine = KS.KnowledgeBase.__new__(KS.KnowledgeBase)
    index = KS.BM25Index.__new__(KS.BM25Index)   # `add` 是真的，只有连接是记账假件
    index.conn = _WriteConn(_Model(case.get("db")))
    engine.store = None
    engine.bm25 = index
    engine.vector = None
    engine.vector_error = ""
    engine.embedder = None
    engine.rerank_cfg = {}
    engine.vector_enabled = False
    return engine


# ── 写面（G1）────────────────────────────────────────────────────────────────

@_register("set_case_status")
def _c_set_case_status(case):
    store = _store_of(case)
    ok = store.set_case_status(str(case.get("case_id") or ""), str(case.get("status") or ""))
    return {"ok": bool(ok)}


@_register("add_vote")
def _c_add_vote(case):
    store = _store_of(case)
    votes = store.add_vote(str(case.get("case_id") or ""), int(case.get("delta") or 1))
    return {"found": votes is not None, "votes": (int(votes) if votes is not None else None)}


@_register("upsert_case")
def _c_upsert_case(case):
    store = _store_of(case)
    fix_case = KM.FixCase(**(case.get("case") or {}))
    store.upsert_case(fix_case)
    return jsonable(fix_case)


@_register("drop_docs")
def _c_drop_docs(case):
    engine = _engine_of(case)
    return {"removed": int(engine.drop_docs(str(case.get("url_pattern") or "")))}


@_register("index_docs")
def _c_index_docs(case):
    engine = _engine_of(case)
    docs = [KM.KBDoc(**item) for item in (case.get("docs") or [])]
    return {"count": int(engine.index_docs(docs))}


# ── 摄取面（G2）──────────────────────────────────────────────────────────────

@_register("build_search_queries")
def _c_build_search_queries(case):
    return {"queries": list(ING.build_search_queries(str(case.get("repo") or "")))}


@_register("fetch")
def _c_fetch(case):
    items, failed = ING.github_fetch_sync(
        list(case.get("whitelist") or []),
        token=str(case.get("token") or ""),
        max_issues=int(case.get("max_issues") or 30),
        delay_s=float(case.get("delay_s") or 6.0),
    )
    return {"items": jsonable(items), "failed": list(failed)}


@_register("quality_gate")
def _c_quality_gate(case):
    item = {"title": str(case.get("title") or ""), "body": str(case.get("body") or "")}
    return {"pass": bool(ING._quality_gate(item))}


@_register("ingest")
def _c_ingest(case):
    spec = case.get("fetch") or {}

    def fake_fetch(whitelist, token="", max_issues=30):
        # 记一条：`ingest_github` 交给 fetcher 的三个参数（顺序上它排在 `SELECT url FROM kb_seen` 之前）。
        rec("fetch", {"whitelist": [str(item) for item in whitelist],
                      "token": str(token), "max_issues": int(max_issues)})
        return list(spec.get("items") or []), list(spec.get("failed") or [])

    state_path = _FakePath(_expand(case.get("state_path") or "~/deployfix-data/kb/fetch_state.db"))
    docs, failed = ING.ingest_github(
        list(case.get("whitelist") or []),
        raw_dir=_FakePath(_expand(case.get("raw_dir") or "~/deployfix-data/kb")),
        state_path=state_path,
        token=str(case.get("token") or ""),
        max_issues=int(case.get("max_issues") or 30),
        fetch=fake_fetch,
        now=str(case.get("now") or ""),
    )
    return {"docs": jsonable(docs), "failed": list(failed)}


@_register("reindex")
def _c_reindex(case):
    engine = KS.KnowledgeBase.__new__(KS.KnowledgeBase)
    engine.store = None
    engine.bm25 = None
    engine.vector = None
    engine.vector_enabled = True
    engine.rerank_cfg = {}
    engine.embedder = None
    missing = str(case.get("vector_missing") or "chromadb")
    engine.vector_error = str(ST.VectorDepsMissing(missing))
    return {"count": int(engine.reindex()), "mode": str(engine.mode),
            "vector_error": engine.vector_error}


@_register("constants")
def _c_constants(case):
    return {
        "search_api_url": "https://api.github.com/search/issues",
        "search_queries": [str(item) for item in ING.SEARCH_QUERIES],
        "error_keyword_pattern": ING.ERROR_KEYWORD.pattern,
        "accept_header": "application/vnd.github+json",
        "timeout_seconds": 30,
        "delay_seconds": 6.0,
        "max_issues_default": 30,
        "sort": "updated",
        "order": "desc",
        "quality_min_body": 60,
        "doc_title_chars": 180,
        "doc_id_separator": "#c",
        "vector_deps_missing_message": str(ST.VectorDepsMissing("chromadb")),
    }


def run_case(case: dict, home: str) -> dict:
    case = live_expand(case, home or "/home/tester")
    with injected(case):
        fn = case["fn"]
        if fn not in DISPATCH:
            raise AssertionError(f"未知 fn：{fn}")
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
        "note": "由 regen.py 跑参考实现（`kb/db.py` 116 行里的写面四条 + `kb/search.py` 的 "
                "`drop_docs`/`index_docs`/`reindex` + `kb/ingest.py` 143 行的整条摄取链 + "
                "`rag/store.py::VectorDepsMissing` 的**真实现**）生成；"
                "注入面：假**可写**连接（connect 的 DSN 进 opens、DML 的 SQL+参数进 calls，"
                "带一个只认那几条语句的迷你内存模型）/ 假 httpx client（URL 用真 "
                "`httpx.URL(url, params=…)` 算）/ 假 `time.sleep`。"
                "**一次真连接、一次真写盘、一次真出网、一次真 sleep 都没有**。"
                "建表 / `commit()` / `SELECT changes()` / `executemany` 是驱动形态 → 不进 calls；"
                "`deployfix.secrets_store.mask_patterns` 是**真实现**（落库那一份必须打码）。"
                "传输层失败的类名（httpx 的 `ConnectError`）与 Go 的 `NetworkError` "
                "逐用例登记在 allowed_differences.json。异常分支只冻类名（`<EXC>`）。"
                "敏感值已掩码（含机器 home/用户名/主机名），**不要手改**",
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
