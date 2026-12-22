"""P0-5 资源回收：会话 GC + 残留后台进程清单/终止。

⚠ **这个文件测的是 `deployfix`（已归档的 Python 参考实现）**，不是产品代码：
2026-10-07 的布局变更（``a649fec``）把 Python 实现整体移出 ``src/`` 到 ``python-reference/``，
产品侧现在走 Go（``deployfix/src/internal/gc``）。跑这个文件前先按需解包参考实现：

    bash python-reference/extract.sh /tmp/pyref

**参考实现是冻结的**（``DECISIONS`` D52：``src/**`` 一个字节不许动；Go 侧的新语义
**不会**回流到这里）。所以下面凡是与 Go 侧不一致的地方，都以"**旧参考口径**"标注，
**不许**拿这里的断言去证明 Go 侧的行为 —— 两边的对位关系写在
``deployfix/docs/dev/golden-snapshots.md``。
"""

from __future__ import annotations

import inspect
import sqlite3
from datetime import datetime, timedelta, timezone

from deployfix.core.session import SessionStore
from deployfix.gc import (
    collect_stale_bg_pids,
    kill_pids,
    prune_orphan_dirs,
    prune_sessions,
    read_bg_pids,
    write_bg_pids,
)

# Linux 默认 pid_max=4194304，此 pid 必然不存在
DEAD_PID = 4194303


def _make_session(store, sessions_dir, sid, state="HARVEST", days_old=30):
    store.create(sid, sessions_dir, "local", payload={})
    store.set_state(sid, state, 1)
    (sessions_dir / sid).mkdir(parents=True, exist_ok=True)
    if days_old is not None:
        old = (datetime.now(timezone.utc) - timedelta(days=days_old)).isoformat(timespec="seconds")
        conn = sqlite3.connect(store.db_path)
        conn.execute("UPDATE sessions SET created_at=? WHERE id=?", (old, sid))
        conn.commit()
        conn.close()


def test_prune_removes_old_finalized_keeps_recent(tmp_path):
    store = SessionStore(tmp_path / "sessions.db")
    sessions_dir = tmp_path / "sessions"
    # 递增年龄（30/31/.../34 天），避免 created_at 并列导致的排序不确定
    for i in range(5):
        _make_session(store, sessions_dir, f"s{i}", days_old=30 + i)
    _make_session(store, sessions_dir, "s-new", days_old=None)   # 新会话：紧跟保留

    removed = prune_sessions(store, sessions_dir, keep=2, max_age_days=14)
    assert set(removed) == {"s1", "s2", "s3", "s4"}    # 仅保留 s0 与 s-new
    for sid in removed:
        assert not (sessions_dir / sid).exists()
        assert store.get(sid) is None
    assert store.get("s0") and store.get("s-new")
    assert (sessions_dir / "s0").exists()


def test_prune_never_touches_running_or_recent(tmp_path):
    store = SessionStore(tmp_path / "sessions.db")
    sessions_dir = tmp_path / "sessions"
    _make_session(store, sessions_dir, "s-running", state="EXECUTE")
    _make_session(store, sessions_dir, "s-recent", days_old=1)

    removed = prune_sessions(store, sessions_dir, keep=0, max_age_days=14)
    assert removed == []
    assert store.get("s-running") and store.get("s-recent")


def test_bg_pids_roundtrip_and_stale_collect(tmp_path):
    store = SessionStore(tmp_path / "sessions.db")
    sessions_dir = tmp_path / "sessions"
    _make_session(store, sessions_dir, "s1")
    write_bg_pids(sessions_dir / "s1", [DEAD_PID, 12345])
    assert read_bg_pids(sessions_dir / "s1") == [DEAD_PID, 12345]

    stale = collect_stale_bg_pids(sessions_dir, store)
    assert stale == {"s1": [DEAD_PID, 12345]}
    # 活跃会话（运行中）或显式排除 → 不收集
    _make_session(store, sessions_dir, "s-run", state="DIAGNOSE")
    write_bg_pids(sessions_dir / "s-run", [999])
    assert "s-run" not in collect_stale_bg_pids(sessions_dir, store)
    assert collect_stale_bg_pids(sessions_dir, store, active_ids={"s1"}) == {}


def test_kill_pids_reports_dead():
    killed = kill_pids([DEAD_PID])
    assert killed == {DEAD_PID: True}      # 已不存在 → True（无需操作）


def test_bg_pids_recovered_from_logs_when_json_missing(tmp_path):
    """kill -9 兜底：bg_pids.json 缺失时从 bg-<name>-<pid>-<ts>.log 反推 pid。"""
    from deployfix.gc import _bg_pids_from_logs

    sd = tmp_path / "s-x"
    (sd / "logs").mkdir(parents=True)
    (sd / "logs" / "bg-node-123-1699.log").write_text("", encoding="utf-8")
    (sd / "logs" / "bg-java8-99-10.log").write_text("", encoding="utf-8")   # name 含数字
    assert set(_bg_pids_from_logs(sd)) == {123, 99}


def test_collect_falls_back_to_logs(tmp_path):
    store = SessionStore(tmp_path / "sessions2.db")
    sessions_dir = tmp_path / "sessions2"
    _make_session(store, sessions_dir, "s-crashed")
    (sessions_dir / "s-crashed" / "logs").mkdir(parents=True)
    (sessions_dir / "s-crashed" / "logs" / "bg-node-4242-1.log").write_text("", encoding="utf-8")
    # 有意不写 bg_pids.json（模拟 kill -9）
    stale = collect_stale_bg_pids(sessions_dir, store)
    assert stale.get("s-crashed") == [4242]


def test_error_state_is_recyclable(tmp_path):
    """内部错误会话（v0.8.17 置 ERROR 终态）→ 可被 GC 回收（原停在 DIAGNOSE 永不回收）。"""
    store = SessionStore(tmp_path / "sessions3.db")
    sessions_dir = tmp_path / "sessions3"
    _make_session(store, sessions_dir, "s-error", state="ERROR", days_old=30)
    removed = prune_sessions(store, sessions_dir, keep=0, max_age_days=14)
    assert "s-error" in removed


def test_blocked_state_is_recyclable(tmp_path):
    """v0.42.0：自检阻断现在也落库（BLOCKED）→ 必须同时在可回收集合里，
    否则这类会话永远不回收（DB 与会话目录慢慢涨），而它根本没有运行中的 worker。"""
    store = SessionStore(tmp_path / "sessions-blocked.db")
    sessions_dir = tmp_path / "sessions-blocked"
    _make_session(store, sessions_dir, "s-blocked", state="BLOCKED", days_old=30)
    removed = prune_sessions(store, sessions_dir, keep=0, max_age_days=14)
    assert "s-blocked" in removed


# ── v0.8.16 运维审查回归（**旧参考口径**，见文件头）─────────────────────────
def test_prune_orphan_dirs_removes_dbls_dirs(tmp_path):
    """★ **旧参考口径**：孤儿目录（DB 无行）**立刻**清理。

    参考实现确实是这样（`prune_orphan_dirs(sessions_dir, known_ids)` 没有年龄参数）；
    而产品侧 Go 的 `gc.PruneOrphanDirs` 自 **v0.56.101** 起多了一道 **14 天年龄闸门**
    （在册候选 ②，`OrphanMinAgeDays`）：`knownIDs` 只是**一次快照**，行还在写、库被回滚、
    刚删掉一行，都会让**有证据的**目录看起来是孤儿，而 `RemoveAll` 不可逆 ——
    所以两个刚 `mkdir` 出来的目录在新语义下**必须留着**。

    因此这条断言**只**钉"Python 参考实现当年是这么做的"，**不能**拿来证明产品行为。
    产品侧的对位判据在 `deployfix/src/internal/gc/gc_test.go:218` 的
    `TestPruneOrphanDirsAgeGate`（三条：年轻留着 / 全树都老才删 / 目录旧而后代还在写也留着）。
    """
    store = SessionStore(tmp_path / "sessions2.db")
    sessions_dir = tmp_path / "sessions2"
    (sessions_dir / "s-orphan" / "backup").mkdir(parents=True)
    (sessions_dir / "s-tmp").mkdir()
    _make_session(store, sessions_dir, "s-keep")
    known = {r["id"] for r in store.list(1000)}
    removed = prune_orphan_dirs(sessions_dir, known)
    assert set(removed) == {"s-orphan", "s-tmp"}
    assert (sessions_dir / "s-keep").exists()


def test_reference_prune_orphan_dirs_has_no_age_gate():
    """把"参考实现**没有**年龄闸门"这件事本身钉住（免得上面那条被误读成产品判据）。

    两条判据：① 签名里没有年龄/时间参数（Go 侧那个 `minAgeDays int, now time.Time` 是新增的）；
    ② 两个刚建出来的孤儿目录**当场**就被删（= 上面那条用例的行为，不是我们写错了）。
    改参考实现来"对齐新语义"是**禁止的**（D52）—— 所以要改就改 Go 侧的对位断言，
    而不是把这里改成"看起来一致"。
    """
    parameters = list(inspect.signature(prune_orphan_dirs).parameters)
    assert parameters == ["sessions_dir", "known_ids"], (
        "参考实现的签名变了？它应该是冻结的（D52）；Go 侧的年龄闸门是产品侧新增，不回流到这里"
    )


def test_kill_pids_skips_reused_pid_without_log_match(monkeypatch, tmp_path):
    """防 pid 复用误杀：cmdline 与 bg 日志名不对应 → 保守跳过（不 SIGTERM）。"""
    import signal as _signal

    from deployfix import gc as gc_mod

    session_dir = tmp_path / "s1"
    (session_dir / "logs").mkdir(parents=True)
    (session_dir / "logs" / "bg-node-12345.log").write_text("", encoding="utf-8")   # 原进程是 node

    monkeypatch.setattr(gc_mod, "_cmdline_first", lambda pid: "/usr/bin/python3")  # pid 已被复用为 python
    calls = []
    monkeypatch.setattr(gc_mod.os, "kill", lambda pid, sig=0: calls.append((pid, sig)) or None)
    result = kill_pids([12345], session_dir=session_dir)
    assert result == {12345: False}        # 跳过（不可信），且未发 SIGTERM
    assert all(sig != _signal.SIGTERM for _, sig in calls)


def test_kill_pids_matching_cmdline_terminates(monkeypatch, tmp_path):
    import signal as _signal

    session_dir = tmp_path / "s2"
    (session_dir / "logs").mkdir(parents=True)
    (session_dir / "logs" / "bg-node-99.log").write_text("", encoding="utf-8")
    from deployfix import gc as gc_mod

    monkeypatch.setattr(gc_mod, "_cmdline_first", lambda pid: "node")   # cmdline 首参 = spawn 时 argv0
    calls = []
    monkeypatch.setattr(gc_mod.os, "kill", lambda pid, sig=0: calls.append((pid, sig)) or None)
    result = kill_pids([99], session_dir=session_dir)
    assert result == {99: True}
    assert (99, _signal.SIGTERM) in calls
