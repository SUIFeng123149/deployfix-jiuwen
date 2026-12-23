#!/usr/bin/env python3
"""Python 侧**消费者** —— `acceptance/65` 的 ③ 半（Go 写 → Python 读）。

用法：`python consume.py <数据目录> [env-slug] [会话 id]`

它把"Go 侧写出来的东西"用**参考实现自己的读取路径**读回来，并把结果打成一份 JSON：
调用方（`acceptance/65`，Go）拿它逐字段对照"我刚写进去的是什么"。

**为什么这半必须真的跑 Python**：只有用参考实现自己的读法读，才能发现"Go 写出来的字节
Python 读不懂 / 读出来类型变了"这类缺陷 —— 拿 Go 自己读自己的结果当判据是**自证**（空转）。
最典型的一条就是**类型**：Go 的 `map[string]any` 里整数常常是 `float64`，写进 JSON 就是
`6380.0`，Python 读出来是 `float`（`isinstance(6380.0, int)` 为假）—— 这里专门把它标出来。
"""

from __future__ import annotations

import json
import os
import sys
from pathlib import Path


def main() -> int:
    if len(sys.argv) < 2:
        print("用法: consume.py <数据目录> [env-slug] [会话 id]", file=sys.stderr)
        return 2
    home = Path(sys.argv[1]).expanduser().resolve()
    slug = sys.argv[2] if len(sys.argv) > 2 else ""
    session_id = sys.argv[3] if len(sys.argv) > 3 else ""
    os.environ["DEPLOYFIX_HOME"] = str(home)

    from deployfix import config as cfg
    from deployfix import deployed as deployed_mod
    from deployfix import secrets_store
    from deployfix.core.session import SessionStore

    out: dict = {"home": str(home), "python": sys.version.split()[0]}

    # ── config.toml ──────────────────────────────────────────────────────
    config_path = cfg.config_path()
    raw = config_path.read_text(encoding="utf-8")
    merged = cfg.load_config(config_path)
    out["config"] = {
        "path": str(config_path),
        "raw_sha256_lines": len(raw.splitlines()),
        "chinese_comment_present": "# 互读探针中文注释：Go 侧行级改写不许删我" in raw,
        "agent_max_iterations": (merged.get("agent") or {}).get("max_iterations"),
        "agent_max_iterations_is_int": isinstance(
            (merged.get("agent") or {}).get("max_iterations"), int),
        "scaffold_workspace": (merged.get("scaffold") or {}).get("workspace"),
        "llm_timeout_s": (merged.get("llm") or {}).get("timeout_s"),
        # Go 侧写进去的"转义炸弹"值：含 `"` 与 `\`，TOML 基本串必须转义后才能逐字往返
        "llm_model": (merged.get("llm") or {}).get("model"),
        # 默认值还在不在（Go 的行级改写不许把别的段搞丢）
        "embedding_mode": (merged.get("embedding") or {}).get("mode"),
        "kb_vector": (merged.get("kb") or {}).get("vector"),
    }

    # ── deployed.json ────────────────────────────────────────────────────
    rows = deployed_mod.load()
    out["deployed"] = {
        "count": len(rows),
        "rows": [row.to_dict() for row in rows],
        "types": [{"id": row.id,
                   "port_is_int": isinstance(row.port, int),
                   "port": row.port,
                   "ports_are_ints": all(isinstance(p, int) for p in row.ports),
                   "start_cmds_is_list_of_lists": all(
                       isinstance(c, list) for c in row.start_cmds),
                   "env_patches_keys": sorted(
                       {str(p.get("key")) for p in row.env_patches}),
                   } for row in rows],
        "raw_top_keys": list(json.loads((home / "deployed.json").read_text(
            encoding="utf-8")).keys()),
    }

    # ── secrets/<slug>.env ───────────────────────────────────────────────
    if slug:
        env_path = secrets_store.secrets_dir() / slug
        values = secrets_store.load(slug)
        body = [ln for ln in env_path.read_text(encoding="utf-8").splitlines()
                if ln.strip() and not ln.startswith("#")]
        out["secrets"] = {
            "slug": slug,
            "path": str(env_path),
            "values": values,
            "keys_in_file_order": [ln.split("=", 1)[0] for ln in body],
            "values_sorted_ascending": [ln.split("=", 1)[0] for ln in body]
            == sorted(ln.split("=", 1)[0] for ln in body),
            "header_ok": env_path.read_text(encoding="utf-8").startswith(
                "# DeployFix 敏感数据"),
        }

    # ── sessions.db ──────────────────────────────────────────────────────
    store = SessionStore(home / "sessions.db")
    sessions = store.list(limit=50)
    out["sessions"] = {"count": len(sessions),
                       "ids": [str(row.get("id")) for row in sessions]}
    # **按 id 取**（不能取 `list()[0]`）：两条会话的 `created_at` 只到秒，
    # `ORDER BY created_at DESC` 在并列时顺序不定 —— 靠下标会偶发假红（真机上就是这么翻的）。
    target = session_id or str(sessions[0].get("id")) if sessions else ""
    if target:
        record = store.get(target) or {}
        out["sessions"]["first"] = {
            "id": record.get("id"),
            "state": record.get("state"),
            "iteration": record.get("iteration"),
            "iteration_is_int": isinstance(record.get("iteration"), int),
            "project_root": record.get("project_root"),
            "summary": record.get("summary"),
            "tokens": record.get("tokens"),
            "commands": store.commands(target),
            "patches": store.patches(target),
            "facts": record.get("facts"),
        }
    out["sessions"]["tables"] = sorted(
        r[0] for r in store._conn.execute(  # 只读诊断，故意用私有连接（SLF001 本项目未启用 ⇒ 不写 noqa）
            "SELECT name FROM sqlite_master WHERE type='table'").fetchall())
    out["sessions"]["session_columns"] = [
        r[1] for r in store._conn.execute("PRAGMA table_info(sessions)").fetchall()]
    out["sessions"]["patches_columns"] = [
        r[1] for r in store._conn.execute("PRAGMA table_info(patches)").fetchall()]

    print(json.dumps(out, ensure_ascii=False, sort_keys=True, default=str))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
