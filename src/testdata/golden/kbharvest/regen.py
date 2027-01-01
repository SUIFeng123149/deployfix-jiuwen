from __future__ import annotations

import argparse
import contextlib
import json
import pathlib
import sys
import types

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]
sys.path.insert(0, str(ROOT.parent / "python-reference"))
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
        pass

    def commit(self):
        pass                          # Go 侧 autocommit 承担；不是判据

    def close(self):
        pass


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


def _expand(path) -> str:
    return str(path).replace("~", str(CURRENT.get("home") or "/home/tester"), 1)


def _db_path_of(config) -> pathlib.Path:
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
