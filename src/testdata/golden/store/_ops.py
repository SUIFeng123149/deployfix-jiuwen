from __future__ import annotations

import pathlib
import re
import sys

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]
sys.path.insert(0, str(HERE))
sys.path.insert(0, str(HERE.parent))                        # golden 根（`_canon` 在那儿）
sys.path.insert(0, str(ROOT.parent / "python-reference"))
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
            store._conn.execute(op["sql"])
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
    return canon(mask(read_bundle(store, ops)))


def schema_digest(conn) -> dict:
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
