"""store 金标的公共操作层：把 cases.json 里的 ops 施加到真实 SessionStore，并给出**可跨语言比对**的读回包。

三处共用它：
- `regen.py`（生成 expected.json）；
- `make_py_db.py`（让 Python 写一个库，供 Go 读 —— "Python 写 → Go 读"方向）；
- `readback.py`（让 Python 读一个库并打印同样的包 —— "Go 写 → Python 读"方向）。

`mask_timestamps` 会把时间戳值换成 `<TS>`：写入时的 now 两侧必然不同，但**格式**由 ts_regex 钉住。
"""
from __future__ import annotations

import pathlib
import re
import sys

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]
# `_canon` 在 golden 根（`<repo>/src/testdata/golden/`）⇒ 就是 `HERE.parent`（`store/` 的上一层）。
# ⚠ 这里**不要**写成 `ROOT / "src" / "testdata" / "golden"`：D72 把 Go 模块根搬到 `src/` 之后，
# 本文件多了一层，`ROOT` 实际是 `<repo>/src`（不是仓库根），那样拼出来是
# `<repo>/src/src/testdata/golden`（不存在）⇒ `ModuleNotFoundError: No module named '_canon'`。
# 实测踩到：`internal/store` 的 `TestGoldenStore/python_writes_go_reads` 五个子用例全红。
# 与同域的 `readback.py` / `make_py_db.py` / `regen.py` 用同一套算法。
sys.path.insert(0, str(HERE))
sys.path.insert(0, str(HERE.parent))                        # golden 根（`_canon` 在那儿）
sys.path.insert(0, str(ROOT.parent / "python-reference"))   # `_ref`（参考实现已归档）
from _ref import ensure_on_path  # noqa: E402  （找不到会响亮回错，绝不静默）

ensure_on_path()

from _canon import canon  # noqa: E402

TS_RE = re.compile(r"^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\+00:00|Z)$")


def mask(value):
    """把时间戳字符串换成 <TS>（递归）。"""
    if isinstance(value, str):
        return "<TS>" if TS_RE.match(value) else value
    if isinstance(value, list):
        return [mask(v) for v in value]
    if isinstance(value, dict):
        return {k: mask(v) for k, v in value.items()}
    return value


def apply_ops(store, ops: list[dict]) -> None:
    """按 ops 顺序施加到 SessionStore（字段名即 API 名）。"""
    for op in ops:
        name = op["op"]
        if name == "create":
            store.create(op["session_id"], pathlib.Path(op["project_root"]),
                         op["deploy_method"], op["payload"])
        elif name == "set_state":
            store.set_state(op["session_id"], op["state"], op.get("iteration"))
        elif name == "set_summary":
            if "summary" in op:
                store.set_summary(op["session_id"], op["summary"])
            else:
                store.set_summary(op["session_id"], op["summary_text"] * op["summary_repeat"])
        elif name == "set_tokens":
            store.set_tokens(op["session_id"], op["usage"])
        elif name == "set_project_facts":
            store.set_project_facts(op["session_id"], op["facts"])
        elif name == "add_command":
            store.add_command(op["session_id"], op["argv"], op["tier"],
                              op["approval"], op["exit_code"])
        elif name == "add_patch":
            store.add_patch(op["session_id"], op["path"], op["approved"], op.get("diff", ""))
        elif name == "delete":
            store.delete(op["session_id"])
        elif name == "raw_sql":
            store._conn.execute(op["sql"])      # 只在金标里用：模拟"用户手改过库"
            store._conn.commit()
        elif name == "get":
            pass                                 # 读操作不写；读回包里会体现
        else:
            raise ValueError(f"未知 op：{name}")


def read_bundle(store, ops: list[dict]) -> dict:
    """读回包：get（含显式 get 的 target）、list、commands、patches、facts。"""
    targets = [op["session_id"] for op in ops if op["op"] in ("create", "get")]
    gets = {sid: store.get(sid) for sid in targets}
    return {
        "get": gets,
        "list": store.list(20),
        "commands": store.commands("s1"),
        "patches": store.patches("s1"),
        "facts": store.project_facts("s1"),
    }


def canon_bundle(store, ops: list[dict]) -> str:
    """读回包的规范化文本（时间戳掩码后）—— 两侧比这个字符串。"""
    return canon(mask(read_bundle(store, ops)))


def schema_digest(conn) -> dict:
    """三表 + 索引的结构摘要（跨语言比对用）：表名 → 列元组 + 规范化后的 DDL。"""
    out: dict = {}
    for (name,) in conn.execute(
            "SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%' "
            "ORDER BY name"):
        cols = [tuple(row) for row in conn.execute(f"PRAGMA table_info({name!r})")]
        ddl = conn.execute("SELECT sql FROM sqlite_master WHERE type='table' AND name=?",
                           (name,)).fetchone()
        out[name] = {
            "columns": cols,                       # (cid, name, type, notnull, dflt, pk)
            "ddl": " ".join((ddl[0] or "").split()),
        }
    return out
