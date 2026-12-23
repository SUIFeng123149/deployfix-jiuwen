r"""`kbingest/*` 金标的参考侧生成器（P2 第二十五块：**KB 写面 + 真出网摄取**）。

用法（**在 ext4 沙盒里跑**，输出写回 D: 权威副本）：

    # 一致性检查（内循环最常用 —— 走 inner.sh；别手敲 uv run：那会去校验/同步依赖）
    bash /mnt/d/.new_project/_scratch/inner.sh regen kbingest

    # 重新生成（改完 cases.json 或参考实现之后）
    bash /mnt/d/.new_project/_scratch/inner.sh regen kbingest \
        --out-dir /mnt/d/.new_project/deployfix/testdata/golden/kbingest

Go 侧对位的包是 `internal/kb`：重放在 `ingest_golden_test.go`，装配守卫在
`ingest_assembly_test.go`，真 sqlite 行为在 `write_test.go` / `ingest_assembly_test.go`。

**这一层冻的是什么**（判据 | 参考实现 | 冻住的是）：

| 判据 | 参考实现 | 冻住的是 |
|---|---|---|
| **写面四条语句** | `kb/db.py::KBStore.upsert_case` / `set_case_status` / `add_vote` + `kb/search.py::KnowledgeBase.drop_docs` / `index_docs` | 每条语句的 **SQL 文本 + 参数 + 次序**；`INSERT OR REPLACE` 的 14 列（**打码之后**的）与**返回那一份（没打码）**；`rowcount > 0` 那一档的真假；`drop_docs` 的**动态 `IN (?,?)` 占位符**（条数随命中变） |
| **GitHub 搜索的请求形状** | `kb/ingest.py::github_fetch_sync` | 请求 **URL 逐字**（`q=` 的 `quote_plus` 口径 + `per_page` + `sort=updated&order=desc`）、两个请求头与次序、每个仓库**两条子句**、**每条子句之后 sleep(delay_s) 一次**（含失败那一档）、非 200 → `f"{repo} (HTTP {status})"` 且继续、仓库内按 `html_url` 去重、输出 5 个键 |
| **质量闸门** | `kb/ingest.py::_quality_gate` | 错误特征词（含中文三词）命中**且**正文长度 > 60（**码点**，不是字节） |
| **摄取入库链** | `kb/ingest.py::ingest_github` | 状态库 **`SELECT url FROM kb_seen` → 逐条 `INSERT OR IGNORE INTO kb_seen (url, ts)`**；`chunk_text` 的 500/50 分块；`KBDoc` 的 8 个字段与 `doc_id` 里的 `"/" → "_"`；`title[:180]`、`stack = repo.split("/")[-1]` |
| **向量降级那一支** | `kb/search.py::KnowledgeBase.reindex` | `vector is None` → **0**（不报错）+ `mode == "bm25"` + `vector_error` 的**逐字文案**（`rag/store.py::VectorDepsMissing`，客户端原样展示） |
| **注入面自己的形状** | —— | 连的是**哪个 DSN**（`opens`）、假件有没有漏记（`calls`） |

**注入面**（每一条都是"写机器 / 出网 / 读时钟"）：

| 参考实现里的名字 | 换成 |
|---|---|
| `sqlite3.connect(db_path)`（`KBStore.__init__` 那一次 / `ingest_github` 打开状态库那一次） | **假可写连接**（`connect` 的 DSN 进 `opens`；`execute` 的 **SQL + 参数**逐字进 `calls`） |
| `kb/ingest.py` 的模块级 `sqlite3` | 假 `sqlite3.connect`（**不顶掉它就会真的建出一个 `fetch_state.db`**） |
| `state_path.parent.mkdir(...)` 那一句里的 `Path` | 假 path（`parent` / `mkdir` 两格；建目录与建表同属写面形态，**不进契约**） |
| `httpx.Client`（`kb/ingest.py` 的模块级名字） | 假 client：**请求 URL 用真 `httpx.URL(url, params=…)` 算**（那正是参考实现真正发出去的地址），URL / 请求头 / 超时进 `calls`；响应按用例给定的序列逐条消费 |
| `time.sleep`（`github_fetch_sync` 函数体内的 `import time`） | 假 sleep：`delay_s` 逐次进 `calls`（**真 sleep 会让金标跑成分钟级**；判据是"等了几次、每次多久"） |
| `deployfix.secrets_store.mask_patterns` | **真实现**（打码是契约的一半：落库那一份必须被打码，`secrets` 域已逐字冻过） |
| `deployfix.rag.bm25.BM25Index.add` / `deployfix.rag.chunker.chunk_text` | **真实现**（写语句与分块口径就是契约本体） |
| `deployfix.rag.store.VectorDepsMissing` | **真实现**（降级文案逐字来自它） |

**一次真子进程、一次真连接、一次真写盘、一次真出网都没有。**

四处**假件口径**（都是"Go 侧形态不同 / 不该真做"的那一半，写在这里而不是藏起来）：

1. **建表 / DDL / `commit()` 不进契约**：参考实现的 `KBStore.__init__` 会
   `parent.mkdir` + `executescript`（**真写盘**），`BM25Index.__init__` 会建 FTS5 虚表 +
   `_migrate_legacy_fts`，`ingest_github` 开头还有两条 `CREATE TABLE`。Go 侧只有
   `SQLiteConn.Execute` 一个原语（参考实现是 `executescript` / `executemany`，形态不同），
   所以假件**不记**这几条（`_WriteConn.execute` 的 DDL / `sqlite_master` 分支、
   `executescript` / `commit` / `mkdir`）。**建表是不是真的能建出来**，由真 sqlite 单测
   （`write_test.go`）与真机验收 `acceptance/59` 钉；被冻的是**写操作本身**。
2. **`SELECT changes()` 不进契约**：Go 的 `SQLiteCursor`（P0 冻住的接口）只有
   `fetchone`/`fetchall`，没有 `rowcount` ⇒ Go 侧用 `SELECT changes()` 取同一个值
   （CPython 的 `sqlite3` 就是拿 `sqlite3_changes()` 填 `rowcount` 的）。它是**驱动形态**：
   假件认它、**不记进 `calls`**，只把上一次 DML 的影响行数交给它。
3. **`executemany` 折成逐条 `execute`**：`INSERT OR IGNORE INTO kb_seen (url, ts)` 参考实现走
   `executemany`，Go 侧只有"一条 SQL 一次调用"⇒ `calls` 里记成**逐条**。
   语句、参数、次序两侧同形，差别只在驱动形态。
4. **`drop_docs` / `index_docs` 的 `opens` 只记一条**：参考实现那两条是 `KnowledgeBase` 的方法，
   而 `KnowledgeBase.__init__` 会同时建 `KBStore` 与 `BM25Index`（**两条**连接，同一个文件）。
   Go 侧开**一条**写连接（`WriteStore`）—— 与 kbharvest 域的 `_fake_get_kb` 同一条口径
   （"连几条连接"是性能面，不是判据；连的是**哪个文件**才是）。

**传输层失败只冻类名的那一半**：参考实现记 `f"{repo} ({type(exc).__name__})"`
（httpx 的 `ConnectError` / `ReadTimeout` / …）。Go 没有 httpx 的异常类名 ⇒ 统一记
`NetworkError`。这一条**逐用例登记**在 `allowed_differences.json` 里（**必须写理由**），
不是悄悄放过。

**生产闸门不进本域契约**：两道闸门（`DEPLOYFIX_KB_ALLOW_NETWORK` / `…_ALLOW_WRITE`，默认都关）
不进金标 —— 重放走的永远是**注入的假件**；"闸门关着时一次都不碰机器 + 措辞是'这一步没做'
而不是'试过了但失败'"由 `ingest_assembly_test.go` 的哨兵单测与真机验收 `acceptance/59` 单独钉。

**异常分支只冻类名**（掩码成 `<EXC>`，不带正文）：`resp.json()` 坏掉、
`items` 里的元素不是对象、`KBDoc(url=None)` 这几档，参考实现会抛
`JSONDecodeError`/`AttributeError`/`ValidationError` 一路冒到调用方 —— Go 侧照
"响亮回错"，错误文本不对齐 Python 异常形状。

**敏感值一律掩码**：`_mask()` + `build()` 里的泄漏自查（掩码必须被真值喂过，
否则"掩码坏了"与"没有敏感值"长得一模一样）。用例里的假 token（`sk-live-…`）是**编造的**，
它出现在 `result` 里是**契约**（参考实现返回的是没打码那一份）—— 铁律 6 说的是真密钥。
"""
from __future__ import annotations

import argparse
import contextlib
import json
import pathlib
import re
import sys
import time as REAL_TIME

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]  # testdata/golden/<域>/regen.py → deployfix/
sys.path.insert(0, str(ROOT.parent / "python-reference"))   # `_ref`（参考实现已归档）
from _ref import ensure_on_path  # noqa: E402  （找不到会响亮回错，绝不静默）

ensure_on_path()

import httpx as REAL_HTTPX  # noqa: E402  ← **真的** httpx：只用来算请求 URL（不发请求）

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

# ── 通用小工具（照抄已有域，别改口径）────────────────────────────────────────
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


def rec(name: str, *payload) -> None:
    """`calls` 记账宏（一条调用 = `{名字: 载荷}`）。"""
    if len(payload) == 0:
        CALLS.append({name: True})
    elif len(payload) == 1:
        CALLS.append({name: jsonable(payload[0])})
    else:
        CALLS.append({name: [jsonable(item) for item in payload]})


# ── 假可写连接（带一个**迷你内存模型**：rowcount / LIKE / seen 要有真值可算）──────
_DDL_PREFIXES = ("create", "drop", "pragma", "begin", "commit")

# LIKE 只在 `drop_docs` 用到（`url LIKE ?`）：`%` → `.*`、`_` → `.`，其余转义。
_LIKE_SPECIAL = (".", "+", "*", "?", "(", ")", "[", "]", "{", "}", "^", "$", "|", "\\")


class _Model:
    """用例给定的**库状态**（`cases[].db`）：案例表 / FTS 表 / `kb_seen`。"""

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
        # **先**跑语句模型，**再**读 `changes` —— 顺序反了 `rowcount` 就永远是上一条语句的值。
        rows = self._rows(text, list(params or ()))
        return _Cursor(rowcount=self.model.changes, rows=rows)

    def executemany(self, sql, seq):
        for params in seq:
            self.execute(sql, params)                                  # 折成逐条（见文件头第 3 条）
        return _Cursor()

    def commit(self):
        pass                                                          # Go 侧 autocommit；不是判据

    def close(self):
        pass                                                          # 参考实现从不 close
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
    """`httpx.Client(headers=…, timeout=…)` 的替身（同步、按顺序消费用例给的响应序列）。

    **不记** client 的构造：参考实现整个 `github_fetch_sync` 建**一个** client，
    而 Go 的生产出网原语是**每次请求**建一个（`internal/tools` 早就统一到那条口径）。
    "一次还是多次建 client"是连接复用策略、不是判据 —— 判据是
    **每次请求的 URL / 请求头 / 超时**（都记在 `get` 那一条里）。
    """

    def __init__(self, headers=None, timeout=None) -> None:
        self.headers = dict(headers or {})
        self.timeout = timeout

    def __enter__(self):
        return self

    def __exit__(self, *exc):
        return False

    def get(self, url, params=None):
        # **请求 URL 用真 httpx 算**（参考实现真正发出去的地址就是它）。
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
    """`kb/ingest.py` 里那个模块级名字 `sqlite3` 的替身（`ingest_github` 那次 connect）。

    不顶掉它就会**真的**建出一个 `fetch_state.db`（那是真写盘，本域一次都不许有）。
    """

    @staticmethod
    def connect(path):
        OPENS.append({"sqlite": "connect", "dsn": str(path)})
        return _WriteConn(_Model(CURRENT.get("db")))


class _FakePath:
    """只实现 `ingest_github` 真正用到的两格：`parent` 与 `parent.mkdir`。

    参考实现第一句就是 `state_path.parent.mkdir(parents=True, exist_ok=True)`（**真写盘**）；
    Go 侧建目录在写原语里（`systemSQLiteWrite.Open`），所以这一格**不进契约**
    （与"建表不进契约"同一条，见文件头第 1 条）。
    """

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
    """收尾自检：注入面必须回到开跑前的**身份**，同域全局也必须清空。

    这是**同一次运行里唯一**能把矛头指向泄漏者的警报（`time.sleep` 被顶掉没还原，
    会让后面所有的用例都跑在"假时间"上，而它们照样"绿"）—— 不许省、不许放宽。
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


# ── 逐条用例（`fn` 分派）─────────────────────────────────────────────────────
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
    return jsonable(fix_case)          # ← **返回那一份**（参考实现改的是局部变量）


@_register("drop_docs")
def _c_drop_docs(case):
    engine = _engine_of(case)
    return {"removed": int(engine.drop_docs(str(case.get("url_pattern") or "")))}


@_register("index_docs")
def _c_index_docs(case):
    engine = _engine_of(case)
    docs = [KM.KBDoc(**item) for item in (case.get("docs") or [])]
    return {"count": int(engine.index_docs(docs))}


# 计数读面（`SELECT count(*) FROM cases`）**不在本域冻第二份**：语句已经在 `kb` 域的
# `constants.count_sql` 里，`internal/kb` 侧直接复用 `capabilities.KBCountSQL`
# （单一事实来源）；"这一层真能不能数出来"由 `write_test.go` 的真 sqlite 单测钉。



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
    """`reindex()` 的**降级那一支**：`vector is None` → 0 + `mode` + `vector_error` 逐字文案。"""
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
    """常量表：把这一层所有会被用户看见的**值**常量逐个列出来（缺一个就是一个漂移入口）。

    **SQL 文本不在这里抄第二份** —— 它们由各用例的动态 `calls` 逐字冻着
    （`ingest` 的两条 / `set_case_status` / `add_vote` / `drop_docs` / `index_docs` /
    `upsert_case` 各一条）。这条口径与 `kbharvest` 域一致。
    """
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
