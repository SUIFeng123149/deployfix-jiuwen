from __future__ import annotations

import asyncio
import concurrent.futures
import inspect
import json
import multiprocessing
import os
import sqlite3
import tempfile
import threading
import time
from typing import Any, Callable

DEFAULT_TIMEOUT_S = 15.0
TIMEOUT_ENV = "DEPLOYFIX_JIUWEN_MEMORY_TIMEOUT"
DEFAULT_WRITE_TIMEOUT_S = 90.0
WRITE_TIMEOUT_ENV = "DEPLOYFIX_JIUWEN_MEMORY_WRITE_TIMEOUT"

_last_mode = "unknown"
_DEFAULT_SQLITE_RECALL = None
_DEFAULT_SQLITE_REMEMBER = None
_INJECTED_SQLITE_RECALL = False
_INJECTED_SQLITE_REMEMBER = False


def last_mode() -> str:
    """上一次操作实际走的路径：`jiuwen` / `sqlite`。"""
    return _last_mode


def reset_mode() -> None:
    """Clear stale per-operation status before a new recall/remember attempt."""
    _set_mode("unknown")


def _close_unstarted(value: Any) -> None:
    close = getattr(value, "close", None)
    if close is not None:
        close()


def _set_mode(mode: str) -> None:
    global _last_mode
    _last_mode = mode


def effective_timeout_s(
    timeout_s: float | None = None,
    getenv: Callable[[str], str | None] = os.environ.get,
) -> float:
    """Resolve the timeout from the caller, environment, or product default."""
    raw: Any = timeout_s
    if raw is None:
        raw = getenv(TIMEOUT_ENV) or DEFAULT_TIMEOUT_S
    try:
        resolved = float(raw)
    except (TypeError, ValueError):
        return DEFAULT_TIMEOUT_S
    return resolved if resolved > 0 else DEFAULT_TIMEOUT_S


def effective_write_timeout_s(
    timeout_s: float | None = None,
    getenv: Callable[[str], str | None] = os.environ.get,
) -> float:
    raw: Any = timeout_s
    if raw is None:
        raw = getenv(WRITE_TIMEOUT_ENV) or ""
    try:
        resolved = float(raw)
    except (TypeError, ValueError):
        resolved = 0.0
    if resolved <= 0:
        return DEFAULT_WRITE_TIMEOUT_S
    return max(resolved, 5.0)


def _jiuwen_recall(signature: str, k: int) -> list[dict[str, Any]]:
    raise RuntimeError("agent-memory 未接线（安装 openJiuwen 后由装配层替换）")


def _sqlite_path() -> str:
    """Durable local case database, independent from the heavy vector store."""
    root = os.environ.get("DEPLOYFIX_HOME") or os.path.join(
        os.path.expanduser("~"), ".deployfix")
    path = os.path.join(root, "jiuwen-memory")
    os.makedirs(path, exist_ok=True)
    return os.path.join(path, "cases.sqlite3")


def _sqlite_connect() -> sqlite3.Connection:
    conn = sqlite3.connect(_sqlite_path(), timeout=2.0)
    conn.execute("PRAGMA journal_mode=WAL")
    conn.execute(
        "CREATE TABLE IF NOT EXISTS cases ("
        "id INTEGER PRIMARY KEY AUTOINCREMENT, "
        "signature TEXT NOT NULL, root_cause TEXT NOT NULL, "
        "fix TEXT NOT NULL, evidence TEXT NOT NULL, "
        "created_at REAL NOT NULL)")
    conn.execute("CREATE INDEX IF NOT EXISTS idx_cases_signature ON cases(signature)")
    return conn


def _normalize_signature(signature: str) -> str:
    text = " ".join(str(signature or "").strip().lower().split())
    # Keep semantic error tokens, remove volatile PIDs/ports/absolute paths.
    import re
    text = re.sub(r"\b(?:pid|port)\s*[=:]\s*\d+", lambda m: m.group(0).split()[0] + "=?", text)
    text = re.sub(r"(?:[a-z]:\\|/)[^\s]+", "<path>", text)
    return text[:500]


def _sqlite_recall(signature: str, k: int) -> list[dict[str, Any]]:
    query = _normalize_signature(signature)
    if not query:
        return []
    limit = max(1, min(int(k or 5), 50))
    conn = _sqlite_connect()
    try:
        tokens = [token for token in query.split()
                  if len(token) >= 3 and token not in {"the", "and", "for", "with", "from", "failed", "error"}]
        if not tokens:
            rows = conn.execute(
                "SELECT signature, root_cause, fix, evidence, created_at FROM cases "
                "WHERE lower(signature) LIKE ? ORDER BY id DESC LIMIT ?",
                (f"%{query}%", limit)).fetchall()
        else:
            # Query all candidates matched by any token in any of the three
            # searchable fields, then score in Python for deterministic ranking.
            like_tokens = tokens[:8]
            clauses = " OR ".join(
                "(lower(signature) LIKE ? OR lower(root_cause) LIKE ? OR lower(fix) LIKE ?)"
                for _ in like_tokens)
            params: list[Any] = []
            for token in like_tokens:
                params.extend([f"%{token}%", f"%{token}%", f"%{token}%"])
            rows = conn.execute(
                "SELECT signature, root_cause, fix, evidence, created_at FROM cases "
                f"WHERE {clauses} ORDER BY id DESC LIMIT ?", params + [max(limit * 20, 100)]).fetchall()
    finally:
        conn.close()
    scored = []
    for sig, root, fix, evidence, created in rows:
        haystack = " ".join((str(sig), str(root), str(fix))).lower()
        matched = sum(1 for token in tokens if token in haystack)
        if matched == 0 or (len(tokens) >= 2 and matched < 2):
            continue
        scored.append((matched, float(created or 0), sig, root, fix, evidence))
    scored.sort(key=lambda row: (row[0], row[1]), reverse=True)
    out = []
    for _, created, sig, root, fix, evidence in scored[:limit]:
        out.append({"signature": sig, "root_cause": root, "fix": fix,
                    "evidence": evidence, "created_at": created,
                    "source": "sqlite"})
    return out


def _worker_main(path: str, op: str, payload: Any, conn: Any) -> None:
    """Isolated SQLite worker. A native crash cannot take down the runtime."""
    try:
        if op == "remember":
            case = payload if isinstance(payload, dict) else {}
            signature = _normalize_signature(str(case.get("signature") or ""))
            root_cause = str(case.get("root_cause") or "").strip()
            fix = str(case.get("fix") or "").strip()
            if not signature or not (root_cause or fix):
                conn.send(False)
                return
            evidence = case.get("evidence") or []
            if not isinstance(evidence, list):
                evidence = [str(evidence)]
            payload_json = json.dumps([str(item) for item in evidence], ensure_ascii=False)
            db = sqlite3.connect(path, timeout=3.0)
            try:
                db.execute("PRAGMA journal_mode=WAL")
                db.execute(
                    "CREATE TABLE IF NOT EXISTS cases ("
                    "id INTEGER PRIMARY KEY AUTOINCREMENT, "
                    "signature TEXT NOT NULL, root_cause TEXT NOT NULL, "
                    "fix TEXT NOT NULL, evidence TEXT NOT NULL, "
                    "created_at REAL NOT NULL)")
                db.execute("CREATE INDEX IF NOT EXISTS idx_cases_signature ON cases(signature)")
                existing = db.execute(
                    "SELECT id FROM cases WHERE signature=? AND root_cause=? AND fix=? LIMIT 1",
                    (signature, root_cause, fix)).fetchone()
                if existing is not None:
                    conn.send(True)
                    return
                cur = db.execute(
                    "INSERT INTO cases(signature, root_cause, fix, evidence, created_at) "
                    "VALUES (?, ?, ?, ?, ?)",
                    (signature, root_cause, fix, payload_json, time.time()))
                db.commit()
                conn.send(bool(cur.lastrowid is not None and cur.rowcount == 1))
            finally:
                db.close()
        else:
            os.environ["DEPLOYFIX_HOME"] = str(payload.get("home") or "")
            conn.send(_sqlite_recall(str(payload.get("signature") or ""), int(payload.get("k") or 5)))
    except BaseException as exc:  # noqa: BLE001
        try:
            conn.send({"__memory_error__": str(exc)})
        except Exception:
            pass
    finally:
        conn.close()


def _isolated_call(op: str, payload: Any, timeout_s: float) -> Any:
    import base64
    import subprocess
    import sys

    request = base64.b64encode(json.dumps(
        {"op": op, "payload": payload, "path": _sqlite_path()},
        ensure_ascii=False).encode("utf-8")).decode("ascii")
    launcher = (
        "import base64,json,sys;"
        "from ojw import memory_bridge as m;"
        "q=json.loads(base64.b64decode(sys.argv[1]).decode('utf-8'));"
        "m._write_worker_result(q)"
    )
    try:
        proc = subprocess.run(
            [sys.executable, "-c", launcher, request],
            capture_output=True, text=True, encoding="utf-8",
            timeout=max(0.05, min(float(timeout_s), 5.0)),
            env=dict(os.environ),
        )
    except subprocess.TimeoutExpired as exc:
        raise TimeoutError(f"memory worker exceeded {timeout_s}s") from exc
    if proc.returncode != 0:
        detail = (proc.stderr or proc.stdout or "").strip()
        raise RuntimeError(detail or f"memory worker exited {proc.returncode}")
    line = (proc.stdout or "").strip().splitlines()
    if not line:
        raise RuntimeError("memory worker returned no result")
    value = json.loads(line[-1])
    if isinstance(value, dict) and "__memory_error__" in value:
        raise RuntimeError(str(value["__memory_error__"]))
    return value


def _write_worker_result(request: dict[str, Any]) -> None:
    """Entry point executed in the isolated memory worker subprocess."""
    import sys

    op = str(request.get("op") or "")
    payload = request.get("payload")
    path = str(request.get("path") or _sqlite_path())
    if op == "remember":
        case = payload if isinstance(payload, dict) else {}
        signature = _normalize_signature(str(case.get("signature") or ""))
        root_cause = str(case.get("root_cause") or "").strip()
        fix = str(case.get("fix") or "").strip()
        if not signature or not (root_cause or fix):
            print(json.dumps(False))
            return
        evidence = case.get("evidence") or []
        if not isinstance(evidence, list):
            evidence = [str(evidence)]
        payload_json = json.dumps([str(item) for item in evidence], ensure_ascii=False)
        db = sqlite3.connect(path, timeout=3.0)
        try:
            db.execute("PRAGMA journal_mode=WAL")
            db.execute(
                "CREATE TABLE IF NOT EXISTS cases ("
                "id INTEGER PRIMARY KEY AUTOINCREMENT, "
                "signature TEXT NOT NULL, root_cause TEXT NOT NULL, "
                "fix TEXT NOT NULL, evidence TEXT NOT NULL, "
                "created_at REAL NOT NULL)")
            db.execute("CREATE INDEX IF NOT EXISTS idx_cases_signature ON cases(signature)")
            existing = db.execute(
                "SELECT id FROM cases WHERE signature=? AND root_cause=? AND fix=? LIMIT 1",
                (signature, root_cause, fix)).fetchone()
            if existing is not None:
                print(json.dumps(True))
                return
            cur = db.execute(
                "INSERT INTO cases(signature, root_cause, fix, evidence, created_at) "
                "VALUES (?, ?, ?, ?, ?)",
                (signature, root_cause, fix, payload_json, time.time()))
            db.commit()
            print(json.dumps(bool(cur.lastrowid is not None and cur.rowcount == 1)))
        finally:
            db.close()
        return
    os.environ["DEPLOYFIX_HOME"] = str((payload or {}).get("home") or "")
    print(json.dumps(_sqlite_recall(
        str((payload or {}).get("signature") or ""),
        int((payload or {}).get("k") or 5)), ensure_ascii=False))


def _sqlite_remember_isolated(case: dict[str, Any], timeout_s: float) -> bool:
    return bool(_isolated_call("remember", case, min(max(timeout_s, 0.05), 5.0)))


def _sqlite_recall_isolated(signature: str, k: int, timeout_s: float) -> list[dict[str, Any]]:
    value = _isolated_call("recall", {"signature": signature, "k": k,
                                      "home": os.environ.get("DEPLOYFIX_HOME") or ""},
                           min(max(timeout_s, 0.05), 5.0))
    return value if isinstance(value, list) else []


def _jiuwen_remember(case: dict[str, Any]) -> None:
    raise RuntimeError("agent-memory 未接线")


def _sqlite_remember(case: dict[str, Any]) -> bool:
    """Persist one case and confirm the write by checking the inserted row."""
    if not isinstance(case, dict):
        return False
    signature = _normalize_signature(str(case.get("signature") or ""))
    root_cause = str(case.get("root_cause") or "").strip()
    fix = str(case.get("fix") or "").strip()
    if not signature or not (root_cause or fix):
        return False
    evidence = case.get("evidence") or []
    if not isinstance(evidence, list):
        evidence = [str(evidence)]
    payload = json.dumps([str(item) for item in evidence], ensure_ascii=False)
    conn = _sqlite_connect()
    try:
        cur = conn.execute(
            "INSERT INTO cases(signature, root_cause, fix, evidence, created_at) "
            "VALUES (?, ?, ?, ?, ?)", (signature, root_cause, fix, payload, time.time()))
        conn.commit()
        return cur.lastrowid is not None and cur.rowcount == 1
    finally:
        conn.close()


def _call_with_timeout(fn: Callable[..., Any], timeout_s: float, *args: Any) -> Any:
    """在独立线程里跑 fn，超时就放弃（线程是 daemon，不会拖住进程退出）。"""
    worker, box, _ = _start_worker(fn, args)
    worker.join(timeout_s)
    return worker_result(worker, box, timeout_s)


def _start_worker(fn, args, report_start=False):
    box: dict[str, Any] = {}
    started = threading.Event()

    def target() -> None:
        if report_start:
            started.set()
        try:
            box["value"] = fn(*args)
        except BaseException as exc:  # noqa: BLE001 - 降级要接住一切
            box["error"] = exc

    worker = threading.Thread(target=target, daemon=True)
    worker.start()
    return worker, box, started


def call_bounded(fn: Callable[..., Any], timeout_s: float, *args: Any,
                 **kwargs: Any) -> Any:
    """Run a bridge-capable function while preserving its degradation path."""
    def target():
        return fn(*args, **kwargs)

    worker, box, _ = _start_worker(target, ())
    worker.join(timeout_s)
    if worker.is_alive():
        raise TimeoutError(f"记忆操作超过 {timeout_s}s")
    if "error" in box:
        raise box["error"]
    return box.get("value")


def worker_result(worker, box, timeout_s):
    if worker.is_alive():
        raise TimeoutError(f"召回超过 {timeout_s}s")
    if "error" in box:
        raise box["error"]
    return box.get("value")


async def _await_coroutine(coro):
    return await coro


def _run_coroutine_bounded_impl(coro: Any,
                                timeout_s: float = DEFAULT_TIMEOUT_S) -> Any:
    """Coroutine implementation; backend calls dispatch it off the caller loop."""
    loop = asyncio.new_event_loop()
    state: dict[str, Any] = {}
    timed_out = threading.Event()

    async def owned() -> Any:
        state["task"] = asyncio.current_task()
        return await coro

    def deadline() -> None:
        task = state.get("task")
        if task is not None:
            task.cancel()
        timed_out.set()

    def target() -> None:
        try:
            state["value"] = loop.run_until_complete(owned())
        except BaseException as exc:
            state["error"] = exc

    worker = threading.Thread(
        target=target, daemon=True, name="agent-memory-coroutine"
    )
    loop.call_later(timeout_s, deadline)
    worker.start()
    worker.join(timeout_s + 0.5)
    if worker.is_alive():
        loop.call_soon_threadsafe(deadline)
        worker.join(0.2)
    if worker.is_alive():
        raise TimeoutError(f"记忆后端超过 {timeout_s}s 未完成")
    loop.close()
    if timed_out.is_set():
        raise TimeoutError(f"记忆后端超过 {timeout_s}s 未完成")
    if "error" in state:
        raise state["error"]
    return state.get("value")


def run_coroutine_bounded(coro: Any,
                          timeout_s: float = DEFAULT_TIMEOUT_S) -> Any:
    """Run a backend coroutine in a private loop, even from an active loop."""
    try:
        asyncio.get_running_loop()
    except RuntimeError:
        return _run_coroutine_bounded_impl(coro, timeout_s)
    with concurrent.futures.ThreadPoolExecutor(max_workers=1) as executor:
        future = executor.submit(_run_coroutine_bounded_impl, coro, timeout_s)
        return future.result(timeout=timeout_s + 1.0)


_DEFAULT_SQLITE_RECALL = _sqlite_recall
_DEFAULT_SQLITE_REMEMBER = _sqlite_remember


def recall(signature: str, k: int = 5,
           timeout_s: float | None = None) -> list[dict[str, Any]]:
    if not _normalize_signature(signature):
        _set_mode("sqlite")
        return []
    timeout_s = effective_timeout_s(timeout_s)
    _set_mode("unknown")
    pending = None
    try:
        pending = _call_with_timeout(_jiuwen_recall, timeout_s, signature, k)
        if inspect.iscoroutine(pending):
            hits = run_coroutine_bounded(pending, timeout_s)
            pending = None
        else:
            hits = pending
        _set_mode("jiuwen")
        return list(hits or [])
    except BaseException:  # noqa: BLE001 - 降级档必须接住一切
        pass
    finally:
        _close_unstarted(pending)
    if not _INJECTED_SQLITE_RECALL and _sqlite_recall is _DEFAULT_SQLITE_RECALL:
        try:
            hits = _sqlite_recall_isolated(signature, k, timeout_s)
        except BaseException:  # noqa: BLE001 - 兜底也失败时如实报空
            hits = []
    else:
        try:
            hits = _sqlite_recall(signature, k)
        except BaseException:  # noqa: BLE001 - 兜底也失败时如实报空
            hits = []
    _set_mode("sqlite")
    return list(hits or [])


def remember(case: dict[str, Any], timeout_s: float | None = None) -> str:
    """Persist one case and return the backend that confirmed the write."""
    if not isinstance(case, dict) or not _normalize_signature(
            str(case.get("signature") or "")):
        return "none"
    global _LAST_WRITE_DIAGNOSTIC
    timeout_s = effective_write_timeout_s(timeout_s)
    _set_mode("unknown")
    backend_reason = ""
    try:
        written = _call_with_timeout(_jiuwen_remember, timeout_s, case)
        if inspect.iscoroutine(written):
            written = run_coroutine_bounded(written, timeout_s)
        if inspect.isawaitable(written):
            close = getattr(written, "close", None)
            if close is not None:
                close()
            raise RuntimeError("unawaited backend result")
        if written is False:
            raise RuntimeError("memory backend did not confirm the write")
        _set_mode("jiuwen")
        _LAST_WRITE_DIAGNOSTIC = "written to openJiuwen long-term memory"
        return "jiuwen"
    except BaseException as exc:  # noqa: BLE001
        backend_reason = str(exc) or type(exc).__name__
    try:
        if not _INJECTED_SQLITE_REMEMBER and _sqlite_remember is _DEFAULT_SQLITE_REMEMBER:
            written = _sqlite_remember_isolated(case, timeout_s)
        else:
            written = _sqlite_remember(case)
        if inspect.iscoroutine(written):
            run_coroutine_bounded(written, timeout_s)
        if inspect.isawaitable(written):
            close = getattr(written, "close", None)
            if close is not None:
                close()
            raise RuntimeError("unawaited SQLite result")
        if written is False:
            raise RuntimeError("SQLite memory did not confirm the write")
        _set_mode("sqlite")
        _LAST_WRITE_DIAGNOSTIC = ("openJiuwen unavailable (" + backend_reason +
                                  "); confirmed durable SQLite case")
        return "sqlite"
    except BaseException as exc:  # noqa: BLE001
        _LAST_WRITE_DIAGNOSTIC = ("memory write failed; backend=" + backend_reason +
                                  "; sqlite=" + (str(exc) or type(exc).__name__))
        return "none"


def install(*, jiuwen_recall=None, sqlite_recall=None,
            jiuwen_remember=None, sqlite_remember=None) -> None:
    """装配层用它把真实实现接上（单测用它换成假件）。"""
    global _jiuwen_recall, _sqlite_recall, _jiuwen_remember, _sqlite_remember
    global _INJECTED_SQLITE_RECALL, _INJECTED_SQLITE_REMEMBER
    if jiuwen_recall is not None:
        _jiuwen_recall = jiuwen_recall
    if sqlite_recall is not None:
        _sqlite_recall = sqlite_recall
        _INJECTED_SQLITE_RECALL = True
    if jiuwen_remember is not None:
        _jiuwen_remember = jiuwen_remember
    if sqlite_remember is not None:
        _sqlite_remember = sqlite_remember
        _INJECTED_SQLITE_REMEMBER = True


_LAST_WRITE_DIAGNOSTIC = ""


def last_write_diagnostic() -> str:
    """Why the most recent remember() landed on the SQLite fallback (or failed)."""
    return _LAST_WRITE_DIAGNOSTIC


def case_from_evidence(signature: str, root_cause: str, fix: str,
                       evidence: list[str] | None = None) -> dict[str, Any]:
    """把一次排障的结论折成一条可沉淀的案例（键序固定，便于比对）。"""
    return {
        "signature": signature,
        "root_cause": root_cause,
        "fix": fix,
        "evidence": list(evidence or []),
    }


def dumps(case: dict[str, Any]) -> str:
    return json.dumps(case, ensure_ascii=False, sort_keys=True)
