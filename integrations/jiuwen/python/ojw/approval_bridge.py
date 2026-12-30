"""Route MCP gated action requests to the host's browser approval bridge."""
from __future__ import annotations

import json
import os
import uuid
from collections.abc import Callable
from typing import Any

import httpx


def run(
    argv: list[str],
    getenv: Callable[[str], str | None] = os.getenv,
) -> int:
    """Forward one analyzed T2/T3 action to the owning Web session.

    deployfix-mcp invokes this child synchronously for a single action. Any
    transport or protocol failure returns non-zero and is therefore denied.
    """
    if len(argv) != 2 or argv[0] != "--request" or not argv[1]:
        return 2
    url = (getenv("DEPLOYFIX_JIUWEN_APPROVAL_URL") or "").strip()
    token = (getenv("DEPLOYFIX_JIUWEN_APPROVAL_TOKEN") or "").strip()
    if not url or not token:
        return 2
    try:
        body = json.loads(argv[1])
    except (TypeError, ValueError):
        return 2
    if not isinstance(body, dict):
        return 2
    body.setdefault("id", uuid.uuid4().hex)
    try:
        response = httpx.post(
            url,
            json=body,
            headers={"Authorization": "Bearer " + token},
            timeout=315.0,
            trust_env=False,
        )
        response.raise_for_status()
        answer: Any = response.json()
        if not isinstance(answer, dict) or not isinstance(answer.get("approved"), bool):
            return 1
        print(json.dumps(
            {"approved": answer["approved"]}, separators=(",", ":")
        ))
        return 0
    except (httpx.HTTPError, ValueError):
        log = (getenv("DEPLOYFIX_JIUWEN_APPROVAL_LOG") or "").strip()
        if log:
            import traceback
            try:
                with open(log, "a", encoding="utf-8") as handle:
                    handle.write(traceback.format_exc() + "\n")
            except OSError:
                pass
        return 1


def main(argv: list[str] | None = None) -> int:
    import sys

    return run(list(sys.argv[1:] if argv is None else argv))


if __name__ == "__main__":
    raise SystemExit(main())
