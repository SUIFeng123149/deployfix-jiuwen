"""Shared, independently protected teardown for verification scripts."""
from __future__ import annotations

import inspect


def _workflow_key(assembled) -> str:
    """Use the workflow key assigned by assembly without re-importing openJiuwen."""
    key = getattr(assembled, "workflow_key", None)
    if key:
        return key
    # Older callers built Assembled before the key was persisted explicitly.
    from openjiuwen.core.workflow import generate_workflow_key

    card = assembled.workflow.card
    return generate_workflow_key(card.id, card.version)


async def resolve(value):
    """Resolve a sync value or awaitable without evaluating it twice."""
    if inspect.isawaitable(value):
        return await value
    return value


async def check_result(kind: str, result, operation: str = "") -> None:
    """Reject openJiuwen Error Results and empty result lists."""
    action = f"{kind} {operation}".rstrip()
    if result is None:
        return
    if isinstance(result, list):
        if not result:
            raise RuntimeError(f"{action} returned no Result")
        for item in result:
            await check_result(kind, item, operation)
        return
    is_ok = getattr(result, "is_ok", None)
    if callable(is_ok) and not is_ok():
        detail = getattr(result, "msg", None)
        message = detail() if callable(detail) else result
        raise RuntimeError(f"{action} failed: {message}")


def error_step(step: str, exc: BaseException) -> str:
    return f"cleanup {step}: {type(exc).__name__}: {exc}"


async def close_scenario(
    assembled,
    *,
    remove_mcp,
    remove_workflow,
    registered: bool,
    release=None,
) -> tuple[list[str], bool]:
    """Every cleanup step runs even if a previous step fails."""
    errors = []
    ok = True

    if assembled is not None:
        try:
            stop = getattr(assembled.workflow_agent.controller, "stop", None)
            if callable(stop):
                await resolve(stop())
        except BaseException as exc:
            errors.append(error_step("controller", exc))
            ok = False
        if registered:
            try:
                await check_result(
                    "mcp",
                    await resolve(remove_mcp(assembled.server.server_id)),
                    "removal",
                )
            except BaseException as exc:
                errors.append(error_step("mcp", exc))
                ok = False
        try:
            await check_result(
                "workflow",
                await resolve(remove_workflow(_workflow_key(assembled))),
                "removal",
            )
        except BaseException as exc:
            errors.append(error_step("workflow", exc))
            ok = False

    if release is not None:
        try:
            await resolve(release())
        except BaseException as exc:
            errors.append(error_step("ports", exc))
            ok = False

    return errors, ok
