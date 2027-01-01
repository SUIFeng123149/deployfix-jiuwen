from __future__ import annotations

import argparse
import asyncio
import json
import os
import pathlib
import sys


ROOT = pathlib.Path(__file__).resolve().parents[3]


def _write_result(path: pathlib.Path | None, payload: dict) -> None:
    if path is None:
        return
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(json.dumps(payload, ensure_ascii=False, indent=2) + "\n",
                    encoding="utf-8")


async def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="N1-a 四个 Agent 真机判据")
    parser.add_argument("--project", default="")
    parser.add_argument("--json", type=pathlib.Path, dest="json_path")
    args = parser.parse_args(argv)

    sys.path.insert(0, str(ROOT / "integrations" / "jiuwen" / "python"))
    from ojw.agents import allowlist, assembly, cleanup

    model: dict[str, str] = {}
    try:
        model = assembly.resolve_model_settings()
    except (OSError, RuntimeError) as exc:
        print(f"agents_e2e=SKIP（没有可用模型：{exc}；未跑不算通过）")
        _write_result(args.json_path, {
            "agents_e2e": "SKIP",
            "detail": str(exc),
            "model": "",
            "api_base": "",
            "mcp_tools": 0,
            "workflow_run": "SKIP",
        })
        return 0
    if not model.get("api_key"):
        print("agents_e2e=SKIP（模型配置没有 API Key；未跑不算通过）")
        _write_result(args.json_path, {
            "agents_e2e": "SKIP",
            "detail": "model config has no API key",
            "model": model.get("model", ""),
            "api_base": model.get("api_base", ""),
            "mcp_tools": 0,
            "workflow_run": "SKIP",
        })
        return 0

    from openjiuwen.core.runner import Runner

    binary = assembly.resolve_binary(
        str(ROOT / "integrations" / "jiuwen" / "bin" / "deployfix-mcp"))
    project = os.path.abspath(args.project) if args.project else ""

    os.environ[assembly.GATE_ENV] = "1"
    os.environ["DEPLOYFIX_JIUWEN_MODEL_PROVIDER"] = model["provider"]
    os.environ["DEPLOYFIX_API_KEY"] = model["api_key"]
    os.environ["DEPLOYFIX_JIUWEN_API_BASE"] = model["api_base"]
    os.environ["DEPLOYFIX_JIUWEN_MODEL"] = model["model"]
    # The SDK defaults a workflow run to 60 seconds. Real 4-agent repair
    # workflows need the same unbounded budget as the product runtime.
    os.environ.setdefault("WORKFLOW_EXECUTE_TIMEOUT", "0")
    os.environ["PYTHONIOENCODING"] = "utf-8"
    for key in (
        "DEPLOYFIX_LLM_ALLOW_NETWORK",
        "DEPLOYFIX_AGENT_ALLOW_WRITE",
        "DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS",
        "DEPLOYFIX_VERIFY_ALLOW_NETWORK",
        "DEPLOYFIX_TOOLS_ALLOW_NETWORK",
        "DEPLOYFIX_DEPS_ALLOW_WRITE",
        "DEPLOYFIX_JIUWEN_MCP_WRITE",
        "DEPLOYFIX_JIUWEN_MCP_UNATTENDED",
        "DEPLOYFIX_JIUWEN_MCP_CONFIRM_PATCH",
    ):
        os.environ[key] = "1"
    if project:
        os.environ["DEPLOYFIX_MCP_CONFIRM_CONTEXT"] = project.lower() if os.name == "nt" else project
        os.environ.pop("DEPLOYFIX_MCP_CONFIRM_TOKEN", None)

    assembled = assembly.build(binary, project)
    if assembled is None:
        detail = assembly.unavailable_reason() or "装配返回 None"
        print(f"agents_e2e=FAIL（{detail}）")
        _write_result(args.json_path, {
            "agents_e2e": "FAIL",
            "detail": detail,
            "model": model.get("model", ""),
            "api_base": model.get("api_base", ""),
            "mcp_tools": 0,
            "workflow_run": "FAIL",
        })
        return 1

    registered = False
    failed = 0
    e2e_error: BaseException | None = None
    workflow_ok = False
    workflow_result = None
    mcp_tools = 0
    try:
        registered = True
        await cleanup.check_result(
            "mcp registration",
            await Runner.resource_mgr.add_mcp_server(assembled.server),
        )
        for name, agent in assembled.agents.items():
            infos = await agent.ability_manager.list_tool_info()
            visible = sorted(getattr(i, "name", str(i)) for i in infos)
            mcp_tools = max(mcp_tools, len(visible))
            prefix = f"mcp_{assembly.MCP_SERVER_NAME}_"
            stripped = sorted(n[len(prefix):] if n.startswith(prefix) else n
                              for n in visible)
            expected = sorted(allowlist.ALLOWLISTS[name])
            if stripped != expected:
                print(f"agent_tools=FAIL {name} "
                      f"多={sorted(set(stripped) - set(expected))} "
                      f"缺={sorted(set(expected) - set(stripped))}")
                failed += 1
            else:
                print(f"agent_tools=OK   {name} {len(stripped)}/{len(expected)}")
        workflow_result = await assembled.run({"query": _workflow_task()})
        why = _workflow_outcome_failure(workflow_result)
        if why:
            print(f"workflow_run=FAIL {why}")
            failed += 1
        else:
            workflow_ok = True
            print("workflow_run=OK   INTAKE->PLAN->DIAGNOSE->VERIFY")
    except BaseException as exc:
        print(f"workflow_run=FAIL {type(exc).__name__}: {str(exc)[:160]}")
        e2e_error = exc
        failed += 1
    finally:
        try:
            errors, clean = await cleanup.close_scenario(
                assembled,
                remove_mcp=Runner.resource_mgr.remove_mcp_server,
                remove_workflow=Runner.resource_mgr.remove_workflow,
                registered=registered,
            )
        except BaseException as exc:
            failed += 1
            print(f"teardown=FAIL {type(exc).__name__}: {str(exc)[:240]}")
        else:
            if not clean:
                failed += 1
                print(f"teardown=FAIL {'; '.join(errors)[:320]}")
        try:
            stop_ok = await Runner.stop()
        except BaseException as exc:
            stop_ok = False
            print(f"runner_stop=FAIL {type(exc).__name__}: {str(exc)[:160]}")
        else:
            if not stop_ok:
                print("runner_stop=FAIL falsy result")
        if not stop_ok:
            failed += 1

    status = "FAIL" if failed else "PASS"
    detail = "" if not failed else (
        str(e2e_error) if e2e_error is not None else
        _workflow_outcome_failure(workflow_result)
    )
    _write_result(args.json_path, {
        "agents_e2e": status,
        "detail": detail[:1000],
        "model": model.get("model", ""),
        "api_base": model.get("api_base", ""),
        "mcp_tools": mcp_tools,
        "workflow_run": "PASS" if workflow_ok else "FAIL",
    })
    print(f"agents_e2e={status}")
    return 1 if failed else 0


def _workflow_task() -> str:
    return ("按固定流程排查并修复当前项目：先侦察，再规划依赖，然后诊断修复，"
            "最后用 verify_probe 验证；验证未通过时只允许回诊断一次。")


def _workflow_outcome_failure(result) -> str:
    if not isinstance(result, dict):
        return f"结果结构缺失: {type(result).__name__}"
    violations = result.get("policy_violations")
    if violations:
        return f"角色越权调用工具: {violations}"
    if result.get("passed") is not True:
        return (
            f"passed={result.get('passed')!r} attempts={result.get('attempts')!r} "
            f"evidence={str(result.get('evidence') or '')[:100]}"
        )
    return ""


if __name__ == "__main__":
    raise SystemExit(asyncio.run(main()))
