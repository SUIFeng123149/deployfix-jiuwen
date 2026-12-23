"""Product runtime bridge for the openJiuwen integration.

The runtime is deliberately small.  It owns no approval policy and no
DeployFix tool implementation: those remain in ``deployfix-mcp`` and the Go
engine.  Its only job is to construct the four agents and emit one JSON
object per line so the desktop process can supervise it safely.
"""
from __future__ import annotations

import argparse
import asyncio
import json
import os
import pathlib
import sys
from dataclasses import dataclass
from typing import Any, Callable


def _emit(event: str, **payload: Any) -> None:
    line = json.dumps({"event": event, **payload}, ensure_ascii=False)
    sys.stdout.buffer.write((line + "\n").encode("utf-8"))
    sys.stdout.buffer.flush()


def _error_text(exc: BaseException) -> str:
    """Return a useful, bounded error without exposing process environment."""
    text = f"{type(exc).__name__}: {exc}".strip()
    return text[:1200]


def _model_status() -> dict[str, Any]:
    from ojw.agents import assembly

    try:
        model = assembly.resolve_model_settings()
    except (OSError, RuntimeError) as exc:
        return {"configured": False, "detail": str(exc), "model": "",
                "api_base": ""}
    return {
        "configured": bool(model.get("api_key")),
        "detail": "" if model.get("api_key") else "模型配置缺少 API Key",
        "model": model.get("model", ""),
        "api_base": model.get("api_base", ""),
    }


def probe(binary: str) -> dict[str, Any]:
    from ojw import jiuwen_available
    from ojw.agents import assembly

    installed = jiuwen_available()
    model = _model_status()
    resolved = assembly.resolve_binary(binary) if binary else ""
    binary_ok = bool(resolved and os.path.isfile(resolved))
    issued = bool(installed and binary_ok and model["configured"])
    sandbox_enabled = _truthy(os.environ.get("DEPLOYFIX_JIUWEN_SANDBOX"))
    memory_enabled = _truthy(os.environ.get("DEPLOYFIX_JIUWEN_MEMORY"))
    embed_configured = bool(
        os.environ.get("DEPLOYFIX_JIUWEN_EMBED_BASE", "").strip()
        and os.environ.get("DEPLOYFIX_JIUWEN_EMBED_MODEL", "").strip()
    )
    if not installed:
        status = "unavailable"
        detail = "openJiuwen 未安装或依赖不完整"
    elif not model["configured"]:
        status = "needs_configuration"
        detail = model["detail"]
    elif not binary_ok:
        status = "unavailable"
        detail = "找不到 deployfix-mcp"
    else:
        status = "ready"
        detail = ""
    return {
        "installed": installed,
        "model_configured": model["configured"],
        "model": model["model"],
        "api_base": model["api_base"],
        "mcp_available": binary_ok,
        "mcp_path": resolved,
        "agents": {
            "enabled": assembly.enabled(),
            "invoked": issued,
            "mode": "live" if issued else "degraded",
        },
        "sandbox": {
            "enabled": sandbox_enabled,
            "available": False,
            "detail": ("需要外部 AIO 或 JiuwenBox 服务"
                       if sandbox_enabled else "未启用"),
        },
        "memory": {
            "enabled": memory_enabled,
            "available": bool(memory_enabled and embed_configured),
            "detail": ("" if memory_enabled and embed_configured else
                       "需要 embedding 端点与模型" if memory_enabled else "未启用"),
        },
        "status": status,
        "detail": detail,
    }


def _truthy(value: str | None) -> bool:
    return (value or "").strip().lower() not in {"", "0", "false", "no", "off"}


@dataclass
class RuntimeOptions:
    binary: str
    project: str
    mission: str
    deploy_method: str


def _prompt(agent: str, options: RuntimeOptions) -> str:
    common = (
        f"项目根：{options.project}\n"
        f"任务类型：{options.mission or 'diagnose'}\n"
        f"部署方式：{options.deploy_method or 'auto'}\n"
        "只使用当前角色白名单中的工具。先取得真实证据，再给出结论；"
        "不得把未执行的检查写成通过。"
    )
    tasks = {
        "IntakeScout": "识别项目形态、入口、服务和运行环境需求。",
        "DependencyPlanner": "规划依赖、启动顺序、健康目标和失败检查点。",
        "Diagnoser": "结合上一步结果定位根因；只有取得真实证据后才能修改。",
        "Verifier": (
            "运行真实探针，判断项目是否健康。最终只输出一个 JSON 对象："
            '{"project_health":"healthy|unhealthy|not_verified",'
            '"evidence":["实际执行的检查与结果"]}。'
            "没有真实探针证据时必须使用 not_verified。"
        ),
    }
    return f"{common}\n当前职责：{tasks[agent]}"


async def run(options: RuntimeOptions,
              emit: Callable[..., None] = _emit) -> dict[str, Any]:
    from openjiuwen.core.runner import Runner
    from ojw.agents import allowlist, assembly
    from ojw.agents.orchestrator import STATES

    assembled = assembly.build(options.binary, options.project)
    if assembled is None:
        raise RuntimeError(assembly.unavailable_reason() or "openJiuwen 装配失败")

    server = await Runner.resource_mgr.add_mcp_server(assembled.server)
    if server is None:
        raise RuntimeError("deployfix-mcp 注册失败")

    calls = {name: assembly.track_tool_calls(agent)
             for name, agent in assembled.agents.items()}
    results: list[dict[str, Any]] = []
    try:
        for index, state in enumerate(STATES, start=1):
            name = assembly.agent_for(state)
            emit("agent_started", seq=index, state=state, agent=name,
                 mode="live")
            try:
                output = await Runner.run_agent(
                    assembled.agents[name], {"query": _prompt(name, options)})
                invoked = list(calls[name])
                outside = sorted(set(invoked) - set(allowlist.ALLOWLISTS[name]))
                if outside:
                    raise RuntimeError(
                        f"{name} 调用了白名单外的工具：{', '.join(outside)}")
                text = _agent_text(output)
                row = {"state": state, "agent": name, "ok": True,
                       "invoked": invoked, "summary": text}
                results.append(row)
                emit("agent_completed", seq=index, state=state, agent=name,
                     ok=True, invoked=invoked, summary=text)
            except asyncio.CancelledError:
                raise
            except BaseException as exc:  # noqa: BLE001 - report one failed role
                row = {"state": state, "agent": name, "ok": False,
                       "invoked": list(calls[name]),
                       "summary": _error_text(exc)}
                results.append(row)
                emit("agent_completed", seq=index, state=state, agent=name,
                     ok=False, invoked=row["invoked"], summary=row["summary"])
                break
    finally:
        try:
            await Runner.resource_mgr.remove_mcp_server(
                server_id=assembled.server.server_id, ignore_exception=False)
        except BaseException as exc:  # noqa: BLE001 - cleanup is observable
            emit("warning", code="mcp_cleanup_failed", detail=_error_text(exc))

    workflow_completed = (
        len(results) == len(STATES) and all(row["ok"] for row in results)
    )
    verification = _project_verification(results) if workflow_completed else None
    verdict = {
        "workflow_completed": workflow_completed,
        "project_verdict": (
            verification["project_health"] if verification else "not_verified"
        ),
        "verification": verification,
        "agents": results,
    }
    emit("workflow_completed", **verdict)
    return verdict


def _project_verification(results: list[dict[str, Any]]) -> dict[str, Any] | None:
    """Accept a project-health claim only from Verifier's structured output."""
    if not results or results[-1].get("state") != "VERIFY":
        return None
    summary = str(results[-1].get("summary") or "").strip()
    if not summary:
        return None
    candidates = [summary]
    start, end = summary.find("{"), summary.rfind("}")
    if start >= 0 and end > start:
        candidates.append(summary[start:end + 1])
    for candidate in candidates:
        try:
            payload = json.loads(candidate)
        except (TypeError, ValueError):
            continue
        if not isinstance(payload, dict):
            continue
        health = str(payload.get("project_health") or "").strip().lower()
        evidence = payload.get("evidence")
        if health not in {"healthy", "unhealthy"}:
            continue
        if isinstance(evidence, str):
            evidence = [evidence] if evidence.strip() else []
        if not isinstance(evidence, list):
            continue
        rows = [str(item).strip() for item in evidence if str(item).strip()]
        if not rows:
            continue
        return {"project_health": health, "evidence": rows}
    return None


def _agent_text(output: Any) -> str:
    if isinstance(output, dict):
        for key in ("output", "result", "text", "content"):
            if output.get(key) not in (None, ""):
                return str(output[key])[:4000]
    return str(output)[:4000]


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(prog="python -m ojw.runtime")
    sub = parser.add_subparsers(dest="command", required=True)
    probe_parser = sub.add_parser("probe")
    probe_parser.add_argument("--binary", required=True)
    run_parser = sub.add_parser("run")
    run_parser.add_argument("--binary", required=True)
    run_parser.add_argument("--project", required=True)
    run_parser.add_argument("--mission", default="")
    run_parser.add_argument("--deploy-method", default="auto")
    args = parser.parse_args(argv)

    if args.command == "probe":
        _emit("status", **probe(args.binary))
        return 0

    project = str(pathlib.Path(args.project).resolve())
    try:
        asyncio.run(run(RuntimeOptions(
            binary=args.binary,
            project=project,
            mission=args.mission,
            deploy_method=args.deploy_method,
        )))
    except KeyboardInterrupt:
        return 130
    except BaseException as exc:  # noqa: BLE001 - JSON protocol stays valid
        _emit("runtime_failed", detail=_error_text(exc))
        return 1
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
