"""记忆桥（N4）：长期记忆接入 + 本机 SQLite 兜底。

## 三条纪律

1. **召回不许阻塞主流程**：openJiuwen 侧一轮召回有硬超时（默认 1.5s），超时就降级；
2. **降级要如实报**：`last_mode()` 说清这一次走的是 `jiuwen` 还是 `sqlite`，
   不许把「降级了」报成「用了长期记忆」；
3. **召回为空不是失败**：空结果走 `jiuwen`（真的问了、真的没有），只有**出错 / 超时**
   才算 `sqlite` —— 两种状态混在一起，命中率就无从统计。

## 与既有案例库的关系

既有 `internal/kb` 的 SQLite 案例库**不动**，这里只是给它加一个长期记忆的读取层：
写入是「尽力而为」（失败不影响会话收尾），读取是「先试长期记忆、失败回落」。
"""
from __future__ import annotations

import asyncio
import concurrent.futures
import inspect
import json
import os
import threading
from typing import Any, Callable

#: 默认召回超时（秒）。取 1.5s 的理由：DIAGNOSE 阶段的召回是**增强**，不是前置；
#: 超过一秒半还没回来，对排障的边际价值已经低于它拖慢主流程的代价。
DEFAULT_TIMEOUT_S = 1.5
TIMEOUT_ENV = "DEPLOYFIX_JIUWEN_MEMORY_TIMEOUT"

_last_mode = "unknown"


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


def _jiuwen_recall(signature: str, k: int) -> list[dict[str, Any]]:
    """长期记忆召回（生产实现接 `openjiuwen.core.memory.LongTermMemory`）。

    默认实现**不假装接了**：它直接报「未接线」，于是上层回落 SQLite —— 这比返回
    空列表诚实（空列表会被记成「问了但没有」，那是假数据）。
    """
    raise RuntimeError("agent-memory 未接线（安装 openJiuwen 后由装配层替换）")


def _sqlite_recall(signature: str, k: int) -> list[dict[str, Any]]:
    """本机 SQLite 案例库召回（兜底档）。装配层注入真实实现；默认空。"""
    return []


def _jiuwen_remember(case: dict[str, Any]) -> None:
    raise RuntimeError("agent-memory 未接线")


def _sqlite_remember(case: dict[str, Any]) -> None:
    return None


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


def recall(signature: str, k: int = 5,
           timeout_s: float | None = None) -> list[dict[str, Any]]:
    """召回相似案例。**永远返回 list**（出错就降级，不抛）。"""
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
    try:
        hits = _sqlite_recall(signature, k)
    except BaseException:  # noqa: BLE001 - 兜底也失败时如实报空
        hits = []
    _set_mode("sqlite")
    return list(hits or [])


def remember(case: dict[str, Any], timeout_s: float | None = None) -> str:
    """Persist one case and return the backend that confirmed the write."""
    timeout_s = effective_timeout_s(timeout_s)
    _set_mode("unknown")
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
        return "jiuwen"
    except BaseException:  # noqa: BLE001
        pass
    try:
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
    except BaseException:  # noqa: BLE001
        return "none"
    _set_mode("sqlite")
    return "sqlite"


def install(*, jiuwen_recall=None, sqlite_recall=None,
            jiuwen_remember=None, sqlite_remember=None) -> None:
    """装配层用它把真实实现接上（单测用它换成假件）。"""
    global _jiuwen_recall, _sqlite_recall, _jiuwen_remember, _sqlite_remember
    if jiuwen_recall is not None:
        _jiuwen_recall = jiuwen_recall
    if sqlite_recall is not None:
        _sqlite_recall = sqlite_recall
    if jiuwen_remember is not None:
        _jiuwen_remember = jiuwen_remember
    if sqlite_remember is not None:
        _sqlite_remember = sqlite_remember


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
