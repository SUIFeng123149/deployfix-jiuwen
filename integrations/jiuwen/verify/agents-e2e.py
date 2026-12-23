"""N1-a 真机判据：四个专职 Agent 真的能建起来、各自只看见自己的白名单、且真调到工具。

## 它证明什么 / 不证明什么

**证明**：
  · 装配层建出的四个 ReActAgent 都能跑通一次 `invoke`；
  · 每个 Agent 的工具面**恰好**等于它自己的白名单（多一个就是越权，少一个就是漏挂）；
  · 模型真的调到 MCP 工具（不是硬编）。

**不证明**：成功率与 token 的对照 —— 那是 N1 的主判据，要跑 18 个场景两遍
（单体档 / 多 Agent 档），见 `verify/report.py`。

## 为什么需要 LLM 凭据

`assembly.build()` 不需要（只建对象），但 `invoke` 要。所以：
  · 没有 `DEPLOYFIX_API_KEY` ⇒ 打印 SKIP，**不算通过**（未跑就是未跑）；
  · 有 ⇒ 真跑，任一 Agent 调不到工具就 FAIL。

用法：`python verify/agents-e2e.py --project ../../examples/failing-compose`
"""
from __future__ import annotations

import argparse
import asyncio
import os
import pathlib
import sys


def _repo_root() -> pathlib.Path:
    return pathlib.Path(__file__).resolve().parents[3]


async def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="N1-a 四个 Agent 真机判据")
    parser.add_argument("--project", default="")
    args = parser.parse_args(argv)

    root = _repo_root()
    sys.path.insert(0, str(root / "integrations" / "jiuwen" / "python"))
    from ojw.agents import allowlist, assembly
    from ojw.agents import cleanup

    if not os.environ.get("DEPLOYFIX_API_KEY"):
        print("agents_e2e=SKIP（没有 DEPLOYFIX_API_KEY：真模型判据要凭据，未跑不算通过）")
        return 0

    from openjiuwen.core.runner import Runner

    binary = assembly.resolve_binary(
        str(root / "integrations" / "jiuwen" / "bin" / "deployfix-mcp"))
    project = os.path.abspath(args.project) if args.project else ""

    os.environ[assembly.GATE_ENV] = "1"
    assembled = assembly.build(binary, project)
    if assembled is None:
        print("agents_e2e=FAIL（装配返回 None：开关没打开？）")
        return 1
    registered = False
    runner_stopped = False

    failed = 0
    e2e_error = None
    try:
        registered = True
        await cleanup.check_result(
            "mcp registration",
            await Runner.resource_mgr.add_mcp_server(assembled.server),
        )
        for name, agent in assembled.agents.items():
            infos = await agent.ability_manager.list_tool_info()
            visible = sorted(getattr(i, "name", str(i)) for i in infos)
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
            print("workflow_run=OK   INTAKE->PLAN->DIAGNOSE->VERIFY")
    except BaseException as exc:  # noqa: BLE001 - 真机失败要保留可核对的证据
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
            runner_stopped = bool(stop_ok)
        except BaseException as exc:
            runner_stopped = False
            print(f"runner_stop=FAIL {type(exc).__name__}: {str(exc)[:160]}")
        else:
            if not runner_stopped:
                print("runner_stop=FAIL falsy result")
        if not runner_stopped:
            failed += 1

    if failed and e2e_error is not None:
        raise RuntimeError(f"agents_e2e=FAIL: {e2e_error}") from e2e_error
    print(f"agents_e2e={'FAIL' if failed else 'PASS'}")
    return 1 if failed else 0


def _workflow_task() -> str:
    """固定四阶段的单一任务，重试由装配好的 workflow 自己决定。"""
    return ("按固定流程排查并修复当前项目：先侦察，再规划依赖，然后诊断修复，"
            "最后用 verify_probe 验证；验证未通过时只允许回诊断一次。")


def _workflow_outcome_failure(result) -> str:
    """Return why a completed workflow did not actually pass."""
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
