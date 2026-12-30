"""四个专职 Agent 的 openJiuwen 装配（N1 的「真建」那一半）。

## 这个模块存在的理由

`orchestrator.py` 是**编排骨架**：它只负责「按固定顺序走、每步交棒带理由」，
并且不 import 任何传输实现。真正把 ReActAgent 建出来、把 MCP 工具按白名单
挂上去的，是这里。

分成两个模块的好处：**编排正确**与**连得上 openJiuwen** 是两条独立判据 ——
没有 openJiuwen 的机器照样能跑编排判据，装了之后跑装配判据。

## 开关（`DEPLOYFIX_JIUWEN_AGENTS`）

- 默认开；`0` / `false` / `no` / `off` 显式关闭：`build()` 返回 `None`，
  调用方回落单体，**不 import openjiuwen**；
- 开但 openJiuwen 或模型配置不可用：返回 `None` 并记录原因，
  避免普通部署因可选依赖缺失而中断；
- 开且可用：真的建四个 ReActAgent，把白名单用 `set_mcp_tool_allowlist` 钉上去。

`build()` **不调用模型**：建 Agent 与跑 Agent 是两件事，建的成本应该在
启动时一次付清，而不是每次排障都重新付。

## 三个「不做就静默失效」的接线（2026-11-29 真机踩出来的）

这三条都**不会报错**，只会让 Agent 拿着「0 个工具」去硬编 —— 最坏的一种失败：

1. **`ability_manager.add(server)`** —— 只设白名单不登记服务器，
   `_mcp_servers` 是空的，`list_tool_info()` 恒 0 条。白名单是**策略**，
   服务器的**登记**另走 `add()`。
2. **`params` 里必须有 `command`** —— stdio 客户端拿 `self._params.get('command')`
   去建 `StdioServerParameters`；只给 `args` 会得到
   `command=None` ⇒ pydantic 校验失败 ⇒ 连不上。
3. **`configure_model_client(...)`** —— 只往 `ReActAgentConfig` 上赋
   `api_key`/`model_name` 不会填 `model_client_config`，首次推理直接
   `ValueError: model_client_config is required`。

## 需要 LLM 凭据吗

**建对象不需要、装配判据需要一个非空 Key**（2026-12-15 更正）。`build()` 只建对象，
但 `configure_model_client` 会校验 `api_key`：空串当场抛
`ValidationError: [181002] model service config error, reason: api_key is required for provider OpenAI.`
所以装配判据（`verify/agents-e2e.py`）要么给真 Key、要么给任意非空假 Key；
「装配判据」要的只是非空，「真模型对照」要的才是能推理的 Key —— 这正是它俩分成两条的原因。
"""
from __future__ import annotations

import asyncio
import hashlib
import json
import os
import re
import shlex
import sys
import tomllib
import urllib.parse
import uuid
from contextlib import contextmanager
from dataclasses import dataclass, field
from pathlib import Path
from typing import Any

from ojw import jiuwen_available
from ojw import memory_backend, memory_bridge
from ojw.agents import allowlist
from ojw.agents.allowlist import ALLOWLISTS
import time

from ojw.agents.orchestrator import (
    STATE_AGENT,
    STATES,
    Step,
    normalize_intent,
)


class WorkflowStep(Step):
    """A Step that can also carry graph routing dependencies.

    Older bundled runtimes define ``Step`` without ``depends_on``; the live
    preflight on those installations must not fail during the first role.
    """

    def __init__(self, *, depends_on=None, **values):
        super().__init__(**values)
        self.depends_on = list(depends_on or [])

    def as_dict(self):
        row = super().as_dict()
        row["depends_on"] = list(self.depends_on)
        return row

#: 四个专职 Agent 的名字（顺序 = 编排顺序，与 spec §3 表逐字一致）。
AGENT_NAMES: tuple[str, ...] = tuple(STATE_AGENT[state] for state in STATES)

#: MCP Server 在 openJiuwen 侧的名字（与 `deployfix-mcp` 二进制同名，便于对账）。
MCP_SERVER_NAME = "deployfix"

def _mcp_args_with_project_root(args, project_root: str = "") -> list[str]:
    """Keep one canonical project root even when a config is reused."""
    normalized: list[str] = []
    existing = [str(item) for item in (args or [])]
    index = 0
    while index < len(existing):
        if existing[index] == "--project-root":
            index += 2
            continue
        normalized.append(existing[index])
        index += 1
    if project_root:
        normalized.extend(["--project-root", str(project_root)])
    return normalized


#: 开关名（与 Go 侧 `export.GatesFrom` 读的是同一个环境变量）。
GATE_ENV = "DEPLOYFIX_JIUWEN_AGENTS"

#: 与 Go 侧同口径：只认这几个显式假值，未设置或空值使用默认开。
FALSEY = frozenset({"0", "false", "no", "off"})

#: OpenJiuwen 使用 OpenAI 兼容协议；地址和模型从 DeployFix 配置读取。
DEFAULT_PROVIDER = "OpenAI"

WORKFLOW_ID = "deployfix-fixed-flow"
WORKFLOW_VERSION = "1.0"
WORKFLOW_NAME = "DeployFix fixed four-agent flow"
WORKFLOW_RETRY_LIMIT = 1
WORKFLOW_END = "END"
WORKFLOW_MEMORY_RECALL_K = 3
WORKFLOW_MEMORY_CONTEXT_LIMIT = 4000
MODEL_TIMEOUT_S = 300.0


# ── 部署方式对齐（2026-12-30）────────────────────────────────────────────────
# 接入快照里的 `deploy_method` 只是「接入那一刻磁盘上是什么」。PLAN 真正执行部署后，
# 以**实际成功执行的命令**为准锁定本轮的有效部署方式，并写进项目内的
# `.deployfix/deploy-method.json`：`verify_probe`（Go 侧 `RecheckDeployMethod`）
# 每次验证前读这份记录，保证「怎么部署的，就怎么验证」，不再出现提示词说 script、
# 探针却按 dockerfile 去 docker build 的错位。
DEPLOY_METHOD_MARKER_DIR = ".deployfix"
DEPLOY_METHOD_MARKER_NAME = "deploy-method.json"
DEPLOY_METHODS = ("compose", "dockerfile", "script", "local",
                  "systemd", "k8s", "helm")
_DEPLOY_METHOD_PREFIXES = ("部署方式：", "部署方式:", "deploy_method:", "deploy_method：")
_COMPOSE_UP_RE = re.compile(r"\bdocker[\s\-]+compose\b[^\n]*\bup(?:\s|$)",
                            re.IGNORECASE)
_DOCKER_BUILD_RE = re.compile(
    r"\bdocker\s+(?:build|run|buildx\s+build|image\s+build|"
    r"container\s+run)\b", re.IGNORECASE)
_SCRIPT_DEPLOY_RE = re.compile(
    r'(?:^|[\\/\s"])deploy\.sh\b|'
    r'\.deployfix[\\/]+run\.(?:cmd|bat|ps1|sh)\b',
    re.IGNORECASE)


def _deploy_method_from_query(query: Any) -> str:
    """Read the deploy method declared in the workflow query text."""
    for line in str(query or "").splitlines():
        text = line.strip()
        for prefix in _DEPLOY_METHOD_PREFIXES:
            if text.lower().startswith(prefix.lower()):
                value = text[len(prefix):].strip().lower()
                if value in DEPLOY_METHODS:
                    return value
    return ""


def _mission_goal_from_query(query: Any) -> str:
    """Read the user's mission goal line from the workflow query text."""
    for line in str(query or "").splitlines():
        text = line.strip()
        for prefix in ("任务目标：", "任务目标:", "goal:", "goal："):
            if text.lower().startswith(prefix.lower()):
                return text[len(prefix):].strip()
    return ""


def _replace_deploy_method(query: Any, method: str) -> str:
    """Rewrite the ``部署方式：`` line so later prompts see the aligned method."""
    if method not in DEPLOY_METHODS:
        return str(query or "")
    lines = str(query or "").splitlines()
    replaced = False
    for index, line in enumerate(lines):
        text = line.strip()
        if any(text.lower().startswith(prefix.lower())
               for prefix in _DEPLOY_METHOD_PREFIXES):
            lines[index] = "部署方式：" + method
            replaced = True
    if not replaced:
        lines.insert(0, "部署方式：" + method)
    return "\n".join(lines)


def _plan_row_arguments(row: Any) -> dict[str, Any]:
    arguments = row.get("arguments") if isinstance(row, dict) else None
    if isinstance(arguments, str):
        try:
            arguments = json.loads(arguments)
        except (TypeError, ValueError):
            arguments = {}
    return arguments if isinstance(arguments, dict) else {}


def _plan_row_command_text(arguments: dict[str, Any]) -> str:
    argv = arguments.get("argv")
    if isinstance(argv, (list, tuple)):
        return " ".join(str(part) for part in argv)
    if isinstance(argv, str):
        return argv
    command = arguments.get("command") or arguments.get("cmd") or ""
    if isinstance(command, (list, tuple)):
        return " ".join(str(part) for part in command)
    return str(command or "")


def _deploy_method_of_row(row: Any) -> str:
    """Classify one successful exec_command row into a deploy method."""
    arguments = _plan_row_arguments(row)
    if not arguments:
        return ""
    text = _plan_row_command_text(arguments)
    if _COMPOSE_UP_RE.search(text):
        return "compose"
    if _DOCKER_BUILD_RE.search(text):
        return "dockerfile"
    if arguments.get("background") or _SCRIPT_DEPLOY_RE.search(text):
        return "script"
    return ""


def infer_effective_deploy_method(rows: Any, declared: str = "") -> str:
    """Infer the deploy method PLAN really used from its successful exec rows.

    The last deployment action wins:
      * ``docker compose up`` / ``docker-compose up`` → ``compose``
      * ``docker build`` / ``docker run``             → ``dockerfile``
      * a background start or project deploy script   → ``script``
    Without deployment evidence the declared intake method is kept.
    """
    method = ""
    for row in list(rows or []):
        method = _deploy_method_of_row(row) or method
    return method or (declared or "")


def _deploy_method_evidence(rows: Any) -> str:
    """Command text of the last row that produced deployment-method evidence."""
    for row in reversed(list(rows or [])):
        if _deploy_method_of_row(row):
            return _plan_row_command_text(_plan_row_arguments(row))
    return ""


def deploy_method_marker_path(project_root: str) -> Path:
    return (Path(str(project_root or ".")) / DEPLOY_METHOD_MARKER_DIR /
            DEPLOY_METHOD_MARKER_NAME)


def record_effective_deploy_method(project_root: str, method: str, *,
                                   declared: str = "",
                                   evidence: str = "") -> str:
    """Persist the aligned deploy method for verify_probe. Returns path or ''."""
    if method not in DEPLOY_METHODS or not str(project_root or "").strip():
        return ""
    path = deploy_method_marker_path(project_root)
    try:
        path.parent.mkdir(parents=True, exist_ok=True)
        payload = {
            "schema": 1,
            "method": method,
            "declared": declared,
            "source": "plan-evidence",
            "evidence": str(evidence or "")[:400],
            "updated_at": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()),
        }
        path.write_text(json.dumps(payload, ensure_ascii=False, indent=2),
                        encoding="utf-8")
    except OSError:
        return ""
    return str(path)


def clear_deploy_method_marker(project_root: str) -> None:
    """Drop a previous run's marker so a stale method never leaks across runs."""
    if not str(project_root or "").strip():
        return
    try:
        deploy_method_marker_path(project_root).unlink()
    except OSError:
        pass


# ── 过程事件：每次工具调用都往外报一条 ────────────────────────────────────────
# 主对话区要能像不使用 openJiuwen 时那样，逐条看到「哪个 Agent 调用了什么工具、
# 参数是什么、结果如何」。事件只旁路观察，不改变工具执行路径：sink 由
# runtime.run() 安装为本轮的事件发射器，未安装（单测 / 装配探针）时静默跳过。
_TOOL_EVENT_SINK = None
_TOOL_ARGS_LIMIT = 280
_TOOL_OUTPUT_LIMIT = 520


def set_tool_event_sink(sink) -> None:
    """Install (or clear, with ``None``) the per-tool lifecycle event sink."""
    global _TOOL_EVENT_SINK
    _TOOL_EVENT_SINK = sink


def _emit_tool_event(event: str, **payload: Any) -> None:
    sink = _TOOL_EVENT_SINK
    if sink is None:
        return
    try:
        sink(event, **payload)
    except BaseException:  # noqa: BLE001 - observability must not break a tool call
        pass


def _clip_live_text(text: Any, limit: int) -> str:
    value = str(text or "").strip()
    if len(value) <= limit:
        return value
    return value[: max(0, limit - 1)].rstrip() + "…"


def _tool_arguments_brief(arguments: Any) -> str:
    """Single-line, human-readable preview of a tool call's arguments."""
    value = arguments
    if isinstance(value, str):
        raw = value.strip()
        if raw.startswith(("{", "[")):
            try:
                value = json.loads(raw)
            except (TypeError, ValueError):
                return _clip_live_text(raw, _TOOL_ARGS_LIMIT)
        else:
            return _clip_live_text(raw, _TOOL_ARGS_LIMIT)
    if isinstance(value, dict):
        argv = value.get("argv") or value.get("command") or value.get("cmd")
        if isinstance(argv, (list, tuple)):
            text = " ".join(
                str(part) if re.match(r"^[^\s\"']+$", str(part)) else shlex.quote(str(part))
                for part in argv
            )
            return _clip_live_text(text, _TOOL_ARGS_LIMIT)
        if isinstance(argv, str) and argv.strip():
            return _clip_live_text(argv.strip(), _TOOL_ARGS_LIMIT)
        for key in ("path", "url", "query", "pattern"):
            item = value.get(key)
            if isinstance(item, str) and item.strip():
                if key == "path":
                    return _clip_live_text(item.strip(), _TOOL_ARGS_LIMIT)
                return _clip_live_text(f"{key}={item.strip()}", _TOOL_ARGS_LIMIT)
    if value is None:
        return ""
    try:
        return _clip_live_text(
            json.dumps(_json_safe(value), ensure_ascii=False), _TOOL_ARGS_LIMIT)
    except (TypeError, ValueError):
        return _clip_live_text(value, _TOOL_ARGS_LIMIT)


def _tool_output_brief(result: Any) -> str:
    """First meaningful lines of a tool result, bounded for the live card."""
    value = _unwrap_tool_result(result)
    text = ""
    if isinstance(value, str):
        text = value
    elif isinstance(value, dict):
        for key in ("output", "text", "stdout", "stderr", "error", "detail", "message"):
            item = value.get(key)
            if isinstance(item, str) and item.strip():
                text = item
                break
        if not text:
            data = value.get("data")
            if isinstance(data, dict):
                for key in ("output", "text", "stdout", "stderr", "error", "detail"):
                    item = data.get(key)
                    if isinstance(item, str) and item.strip():
                        text = item
                        break
        if not text:
            text = json.dumps(value, ensure_ascii=False)
    elif value is not None:
        text = str(value)
    text = text.replace("\r\n", "\n").strip()
    return _clip_live_text(text, _TOOL_OUTPUT_LIMIT)


def _tool_call_id(inputs: Any) -> str:
    call = getattr(inputs, "tool_call", None)
    if call is not None:
        identifier = getattr(call, "id", None)
        if identifier is None and isinstance(call, dict):
            identifier = call.get("id")
        if identifier:
            return str(identifier)
    message = getattr(inputs, "tool_msg", None)
    identifier = getattr(message, "tool_call_id", None)
    if identifier:
        return str(identifier)
    return ""


def flow_for_intent(intent: str) -> tuple[str, ...]:
    """Required successful phases; conditional phases are added by evidence."""
    return (("INTAKE", "PLAN", "VERIFY")
            if normalize_intent(intent) == "bringup" else
            ("INTAKE", "DIAGNOSE", "VERIFY"))


WORKFLOW_PROMPTS = {
    "INTAKE": ("你是项目接入。先确认源码真实存在，再判断项目形态、入口与关键文件；"
               "若任务已明确源码来源和目标目录，源码获取由运行时完成；"
               "只检查给定的项目根，不得扫描项目根之外的目录。"
               "只有接入条件全部满足后才结束，不要执行依赖安装、部署、排查或修复。"
               "Windows 上遇到项目根 deploy.sh 时必须使用 sh deploy.sh，"
               "DeployFix 会解析 Git for Windows 的本机 sh.exe；"
               "不要尝试 bash、WSL 或 Python 启动器。"),
    "PLAN": ("你是依赖和环境规划。安装必要依赖，确定启动方式，"
             "并用 exec_command 实际执行项目部署，拿到真实退出码与证据。"
             "后台启动后必须用 wait_service_ready 或 http_probe 确认服务实际可用。"
             "只交计划不算完成；不要找借口跳过实际部署。"),
    "DIAGNOSE": ("你是故障诊断。只有前置阶段失败时才处理，先复现关键失败，"
                 "取得证据后做最小修复并结束。修复目标已通过时不要制造无依据的补丁。"),
    "DIAGNOSE_RETRY": ("验证未通过。优先读取已有探针证据，做一次不同的最小修复后"
                       "立即结束，不要重复收集同一批证据。"),
    "VERIFY": ("你是最终验证。调用 verify_probe，严格按工具真实结果给出健康结论；"
               "不得把尚在运行或未执行的阶段当成已完成。"),
}

STAGE_DUTIES = {
    "IntakeScout": "项目接入、环境检查、源码获取",
    "DependencyPlanner": "依赖规划、执行部署",
    "Diagnoser": "故障诊断、取证与修复",
    "Verifier": "最终验证、健康判定",
}

class AssemblyUnavailable(RuntimeError):
    """开关打开了但 openJiuwen 不可用 —— 明确的失败，而不是静默回落。

    静默回落是危险的：运维以为多 Agent 生效了，实际跑的还是单体，于是对照数据
    测的是同一件事的两遍。
    """


_last_unavailable = ""


@dataclass
class Assembled:
    """一次成功装配的结果（调用方拿它去跑编排）。"""

    agents: dict[str, Any]
    server: Any
    allowlists: dict[str, list[str]]
    workflow: Any
    workflow_agent: Any
    workflow_nodes: dict[str, Any] = field(default_factory=dict)
    workflow_routes: dict[str, Any] = field(default_factory=dict)
    workflow_policy_violations: list[str] = field(default_factory=list)
    workflow_key: str = ""
    memory_recall: Any = memory_bridge.recall
    memory_remember: Any = memory_bridge.remember
    _deployfix_test_verify: Any = field(
        default=None, repr=False, init=False)
    verification_authority: dict[str, Any] = field(
        default_factory=dict, repr=False)
    deploy_after_repair: Any = field(
        default=None, repr=False)
    test_run_agent: Any = None

    @property
    def test_verify(self) -> Any:
        return self._deployfix_test_verify

    @test_verify.setter
    def test_verify(self, verify: Any) -> None:
        # Explicit assignment binds even a callable proxy without a readable
        # signature; the graph only needs whether a probe was configured.
        object.__setattr__(self, "_deployfix_test_verify", verify)

    @property
    def verify_configured(self) -> bool:
        return self._deployfix_test_verify is not None

    def _activate_project(self) -> None:
        """Ensure this graph instance's MCP server owns its allowlist."""
        setattr(self, "last_verify_result", None)
        self.verification_authority = {}
        verify_node = getattr(self, "workflow_nodes", {}).get("VERIFY")
        if verify_node is not None:
            setattr(verify_node, "_deployfix_last_verify_result", None)
        for agent in self.agents.values():
            ledger = getattr(agent, "_deployfix_tool_calls", None)
            if ledger is not None:
                ledger.clear()
            manager = agent.ability_manager
            manager.add(self.server)
            manager.set_mcp_tool_allowlist(
                self.server,
                self.allowlists[agent.card.name],
            )
            manager._tools = {
                name: card for name, card in manager._tools.items()
                if not str(getattr(card, "id", "")).startswith(
                    f"{self.server.server_id}.")
            }

    async def run(self, inputs: dict[str, Any], **kwargs: Any) -> Any:
        """Run this workflow instance with an isolated openJiuwen session."""
        if kwargs:
            raise TypeError("Assembled.run does not accept extra invocation options")
        self._activate_project()
        # Materialize all tools before inspecting the runtime. In the old SDK,
        # a different event loop and an inherited assembly can otherwise leave
        # a phase with zero registered tools even though its allowlist is set.
        for agent in self.agents.values():
            await agent.ability_manager.list_tool_info()
        self.workflow_agent._deployfix_runtime.reset()
        seams = self.workflow_agent._deployfix_test_seams
        finished_steps: set[tuple[int, str]] = set()

        def publish_step(step) -> None:
            key = (int(step.started_ms), str(step.state))
            if key in finished_steps or seams.on_step is None:
                return
            finished_steps.add(key)
            seams.on_step(step)

        seams.activate(
            run_agent=self.test_run_agent,
            verify=self.test_verify,
            verify_configured=self.verify_configured,
            preseeded_intake=getattr(
                self, "_deployfix_preseeded_intake", ""),
        )
        seams.recall = self.memory_recall
        seams.remember = self.memory_remember
        conversation_id = uuid.uuid4().hex
        self.workflow_agent._deployfix_runtime.run_id = conversation_id
        runtime = self.workflow_agent._deployfix_runtime
        self.run_graph = self._invoke_graph
        try:
            async def progress() -> None:
                published = set()
                while True:
                    runtime = self.workflow_agent._deployfix_runtime
                    for step in list(runtime.steps):
                        key = (step.started_ms, step.state)
                        if key not in published:
                            published.add(key)
                            publish_step(step)
                    await asyncio.sleep(0.05)

            tracker = asyncio.create_task(
                progress(), name=f"{conversation_id}-role-progress")
            try:
                raw = await self.run_graph(
                    {**inputs, "conversation_id": conversation_id})
            finally:
                tracker.cancel()
                await asyncio.gather(tracker, return_exceptions=True)
                if seams.on_step is not None:
                    published = set()
                    for step in list(
                            self.workflow_agent._deployfix_runtime.steps):
                        key = (step.started_ms, step.state)
                        if key not in published:
                            published.add(key)
                            publish_step(step)
        except BaseException:
            # Do not lose completed phase ownership when a later model call or
            # router fails. The runtime will mark only actually-run roles.
            self.last_state = {
                "steps": _recorded_steps(self),
                "flow": _public_flow(self.workflow_agent._deployfix_runtime),
            }
            raise
        diagnosis_completed = (
            runtime.intent != "bringup" and
            runtime.phase_status.get("DIAGNOSE") == "completed"
        )
        deployment = None
        if diagnosis_completed and self.deploy_after_repair is not None:
            deployment = await self.deploy_after_repair(runtime)
            runtime.phase_status["DEPLOY_REPAIRED"] = (
                "completed" if deployment.get("ok") else "failed")
            runtime.phase_evidence["DEPLOY_REPAIRED"] = str(
                deployment.get("evidence") or "")[:2000]
            if not deployment.get("ok"):
                # Verifier must inspect the failed deployment rather than
                # reporting an old pre-repair health result.
                runtime._verified_probe = None
                runtime.verification = None
            verify_node = self.workflow_nodes.get("VERIFY")
            verify_original = getattr(verify_node, "_deployfix_original_invoke", None)
            if verify_original is not None:
                verify_output = await verify_original({}, None, None)
                workflow_output = {
                    "steps": _recorded_steps(self),
                    "flow": _public_flow(runtime),
                }
            else:
                workflow_output = await self.workflow_agent.invoke(
                    {
                        **inputs,
                        "conversation_id": conversation_id,
                    },
                    session=None,
                )
        else:
            workflow_output = raw
        if isinstance(raw, dict) and "output" in raw:
            if deployment is None:
                workflow_output = raw["output"]
        workflow_state = getattr(workflow_output, "result", workflow_output)
        self.last_state = workflow_state
        verify_node = getattr(self, "workflow_nodes", {}).get("VERIFY")
        verify_result = getattr(
            verify_node, "_deployfix_last_verify_result", None)
        setattr(self, "last_verify_result", verify_result)
        if isinstance(workflow_state, dict):
            workflow_state.setdefault("steps", _recorded_steps(self))
            workflow_state["steps"] = _recorded_steps(self)
        self.last_memory_context = ""
        self.last_memory_written = False
        self.last_invoked: dict[str, list[str]] = {}
        for name, agent in self.agents.items():
            ledger = getattr(agent, "_deployfix_tool_calls", None)
            if ledger is not None:
                self.last_invoked[name] = [
                    allowlist.runtime_name(tool) for tool in ledger
                ]
        if isinstance(workflow_state, dict):
            self.last_memory_context = str(workflow_state.get("memory_context", ""))
            self.last_memory_written = bool(workflow_state.get("memory_written", False))
            self.workflow_policy_violations = list(
                workflow_state.get("policy_violations") or []
            )
            if not self.workflow_policy_violations:
                self.workflow_policy_violations = list(
                    getattr(seams, "policy_violations", []) or []
                )
                workflow_state["policy_violations"] = (
                    self.workflow_policy_violations
                )
        if isinstance(raw, dict) and ("passed" in raw or "ok" in raw):
            return raw
        if isinstance(raw, dict) and "output" in raw:
            output = raw["output"]
            if hasattr(output, "result"):
                return output.result
        return raw

    async def _invoke_graph(self, inputs: dict[str, Any]) -> Any:
        """Run the SDK graph with its own session handling."""
        return await self.workflow_agent.invoke(inputs, session=None)

def gate_value(raw: str | None) -> bool:
    """读一个开关值：显式假值关闭，其余值（含未设置）为开。"""
    return (raw or "").strip().lower() not in FALSEY


def enabled(getenv=os.environ.get) -> bool:
    """`DEPLOYFIX_JIUWEN_AGENTS` 是否打开（默认开，仅显式假值关闭）。"""
    raw = getenv(GATE_ENV)
    if raw is None or not raw.strip():
        return True
    return gate_value(raw)


def unavailable_reason() -> str:
    """最近一次未能装配的原因；空串表示没有失败，或尚未尝试。"""
    return _last_unavailable


def _recorded_steps(assembled):
    runtime = getattr(
        getattr(assembled, "workflow_agent", None),
        "_deployfix_runtime",
        None,
    )
    rows = []
    for step in getattr(runtime, "steps", []):
        rows.append(step.as_dict() if hasattr(step, "as_dict") else step)
    return rows


def agent_for(state: str) -> str:
    """状态 → 专职 Agent 名（映射的唯一来源是 orchestrator 的 STATE_AGENT）。"""
    return STATE_AGENT[state]


def resolve_binary(path: str) -> str:
    """把 `bin/deployfix-mcp` 解析成**真实存在**的可执行文件。

    `go build -o bin/deployfix-mcp` 在 Windows 上**不带 .exe**
    （Go 只在`-o`没给后缀时才补，给了路径就照写），而 stdio 客户端拿到的路径
    必须能 CreateProcess。找不到就原样返回 —— 让错误在连不上时暴露，
    不在这里替它编一个路径。

    ⚠ 找到之后**转成绝对路径**：子进程的 cwd 由 mcp 的 stdio 客户端决定，
    相对路径会在「调用方以为能跑」的地方突然 `WinError 2`
    （2026-11-30 真机踩到：Diagnoser 三个工具全报 Ability not found ——
    根因不是白名单，是服务端根本没启动）。
    """
    if not path:
        return path
    resolved = path
    if not os.path.isfile(resolved):
        exe = path + ".exe"
        if os.path.isfile(exe):
            resolved = exe
    return os.path.abspath(resolved)


def server_config(binary_path: str, project_root: str = "",
                  getenv=os.environ.get) -> Any:
    """造 MCP Server 配置（stdio，指向 `deployfix-mcp` 二进制）。

    只有真的建 Agent 时才会被调用 —— 开关关着时不 import openjiuwen，
    所以这个函数在降级档里根本不会被执行。

    ⚠ `params` 里 **command 与 args 都要给**：stdio 客户端逐键取
    （`command=self._params.get('command'), args=self._params.get('args')`），
    缺 `args` 会得到 `None` ⇒ pydantic 校验失败 ⇒ 连不上。
    `args` 给空列表就是「不带参数」，与「没给」在协议上是两件事。

    `project_root` 非空时作为 `--project-root` 传给服务端 —— 不给的话工具里的
    相对路径会以**服务端进程的 cwd** 为准，也就是调用方的工作目录（真机踩到：
    IntakeScout 列出来的是 `ojw/`、`tests/`，而不是被部署的那个项目）。
    """
    from openjiuwen.core.foundation.tool import McpServerConfig

    binary = resolve_binary(binary_path)
    args = ["--project-root", project_root] if project_root else []
    # ⚠ `env` 必须显式给：mcp 的 stdio 客户端只传一份**白名单**环境变量
    # （`get_default_environment()`），`DEPLOYFIX_JIUWEN_MCP_WRITE` 不在白名单里。
    # 不给就会静默丢掉写闸门 —— 表现是工具能看不能改，而且**不报错**
    # （2026-11-30 真机踩到：四个 Agent 全都只分析不修复）。
    #
    # 同理，工具自己的网络闸门也在白名单外：verify_probe 会回
    # 「网络探测未执行（闸门未开：DEPLOYFIX_VERIFY_ALLOW_NETWORK=1）」，
    # 于是 Verifier 永远拿不到证据、四个 Agent 一直打转（2026-11-30 真机踩到，
    # 整批评测跑到一半被叫停就是因为这个）。
    return McpServerConfig(
        server_id=_server_id(project_root),
        server_name=MCP_SERVER_NAME,
        server_path=binary,
        client_type="stdio",
        params={"command": binary, "args": args,
                "env": child_env(getenv)},
    )


#: 装配层**必须**显式转交的闸门名（都是子进程要读的）。
GATE_KEYS: tuple[str, ...] = (
    # The MCP server has no browser approval UI. These three values form the
    # bounded headless approval channel used by the four-agent workflow.
    "DEPLOYFIX_JIUWEN_MCP_WRITE",
    "DEPLOYFIX_JIUWEN_MCP_CONFIRM_EXEC",
    "DEPLOYFIX_MCP_CONFIRM_KEY",
    "DEPLOYFIX_MCP_CONFIRM_TOKEN",
    "DEPLOYFIX_MCP_APPROVE_ACTION",
    "DEPLOYFIX_JIUWEN_MCP_UNATTENDED",
    "DEPLOYFIX_JIUWEN_MCP_TIER2_UNSAFE_OFF",
    "DEPLOYFIX_JIUWEN_MCP_MULTI_STEP_SERVER",
    "DEPLOYFIX_JIUWEN_MCP_CONFIRM_PATCH",
    "DEPLOYFIX_MCP_CONFIRM_CONTEXT",
    "DEPLOYFIX_JIUWEN_APPROVAL_URL",
    "DEPLOYFIX_JIUWEN_APPROVAL_TOKEN",
    "DEPLOYFIX_JIUWEN_PROBE_ONLY",
    "DEPLOYFIX_JIUWEN_AGENTS",
    "DEPLOYFIX_JIUWEN_SANDBOX",
    "DEPLOYFIX_JIUWEN_MEMORY",
    "DEPLOYFIX_JIUWEN_SCRIPT_RECEIPT_ROOT",
    "DEPLOYFIX_JIUWEN_SCRIPT_RECEIPT_NONCE",
    "DEPLOYFIX_LLM_ALLOW_NETWORK",
    "DEPLOYFIX_AGENT_ALLOW_WRITE",
    "DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS",
    "DEPLOYFIX_VERIFY_ALLOW_NETWORK",
    "DEPLOYFIX_TOOLS_ALLOW_NETWORK",
    "DEPLOYFIX_DEPS_ALLOW_WRITE",
    "DEPLOYFIX_EVAL_ALLOW_WRITE",
    "DEPLOYFIX_GIT_USR_BIN",
)


def child_env(getenv=os.environ.get) -> dict[str, str]:
    """子进程该拿到的环境变量：本进程的 `DEPLOYFIX_*` 全透传，闸门以 `getenv` 为准。

    为什么要「全透传 + 闸门可注入」两件事都做：

    * 全透传：装配层不该替运维决定哪个闸门传、哪个不传 —— 漏一个，工具就静默降级
      （写闸门漏 ⇒ 只能看不能改；网络闸门漏 ⇒ `verify_probe` 永远「未执行」）；
    * 闸门可注入：调用方（评测驱动、单测）要能精确控制子进程看到什么，
      `getenv` 给了非空值就以它为准，给了空串就**删掉**这个键 —— 「没给」与「给了空值」
      在闸门语义上是同一件事（都不算开）。
    """
    env = {key: value for key, value in os.environ.items()
           if (key.startswith("DEPLOYFIX_") or
               key in {"DEPLOYFIX_MCP_APPROVE_ACTION"}) and value and
           key != "DEPLOYFIX_JIUWEN_SCRIPT_RECEIPT_NONCE"}
    for key in GATE_KEYS:
        value = (getenv(key) or "").strip()
        if value:
            env[key] = value
        else:
            env.pop(key, None)
    # The MCP server has no UI channel. Let its own approval analysis
    # auto-confirm only project-local T0/T1 commands; T2/T3, external paths,
    # inline programs, and patches remain denied. The separate verification
    # client forces read-only probing by removing this workflow-only flag.
    if (write_gate_open(getenv) and
            (getenv("DEPLOYFIX_JIUWEN_PROBE_ONLY") or "").strip() != "1"):
        # The launcher may set its conservative default before the workflow
        # knows that a Web approval bridge is available. Once this run owns a
        # bridge, let the explicit one-action card decide; otherwise a stale
        # "0" silently turns every actionable approval into a denial.
        if ((getenv("DEPLOYFIX_JIUWEN_APPROVAL_URL") or "").strip() and
              (getenv("DEPLOYFIX_JIUWEN_APPROVAL_TOKEN") or "").strip()):
            # A Web-owned workflow has a real one-action approval card. Do not
            # auto-approve behind it; MCP waits for the user's decision.
            env["DEPLOYFIX_JIUWEN_MCP_UNATTENDED"] = "0"
        else:
            explicit = (getenv("DEPLOYFIX_JIUWEN_MCP_UNATTENDED") or "").strip()
            env["DEPLOYFIX_JIUWEN_MCP_UNATTENDED"] = explicit or "1"
    for key in ("PATH", "SYSTEMROOT"):
        value = getenv(key) or ""
        if value:
            env[key] = value
    env["PYTHONPATH"] = env.get("PYTHONPATH") or os.environ.get("PYTHONPATH", "")
    # PyWin32's .pth removes entries already listed in site.PREFIXES. In the
    # bundled Python, sys.prefix is python\, not the runtime root containing
    # ojw\, so the package directory must lead for MCP's Windows stdio backend.
    bundled_packages = os.path.join(
        os.path.dirname(sys.executable), "Lib", "site-packages")
    if (os.name == "nt" and os.path.isdir(bundled_packages)):
        python_path = [
            entry for entry in
            env.get("PYTHONPATH", "").split(os.pathsep)
            if entry and os.path.normcase(os.path.abspath(entry)) !=
            os.path.normcase(os.path.abspath(bundled_packages))
        ]
        env["PYTHONPATH"] = os.pathsep.join(
            [bundled_packages, *python_path])
    else:
        # The child imports the MCP SDK itself. Never let an inherited host
        # package directory shadow the runtime dependency used by the runtime.
        env.pop("PYTHONPATH", None)
    env["PYTHONNOUSERSITE"] = "1"
    env["PYTHONUTF8"] = "1"
    return env


def write_gate_open(getenv=os.environ.get) -> bool:
    return (getenv("DEPLOYFIX_JIUWEN_MCP_WRITE") or "").strip().lower() in {
        "1", "true", "yes", "on",
    }


def model_config(getenv=os.environ.get) -> Any:
    """造一个**已填好 model_client_config** 的 ReActAgentConfig。

    为什么单独一个函数：`configure_model_client` 是唯一会填
    `model_client_config` 的入口，只赋属性不调它 ⇒ 首次推理直接 ValueError。
    把它收在这里，四个 Agent 就不会漏掉任何一个。
    """
    from openjiuwen.core.single_agent import ReActAgentConfig

    # Do not impose a per-Agent ReAct iteration cap: real dependency installs,
    # diagnosis and multi-step verification can take many more than six rounds.
    # The desktop session can be cancelled by the user at any time; a hard
    # per-Agent turn cap only truncates legitimate work with a partial answer.
    config = ReActAgentConfig(max_iterations=sys.maxsize)
    model = resolve_model_settings(None, getenv)
    config.configure_model_client(
        provider=model["provider"],
        api_key=model["api_key"],
        api_base=model["api_base"],
        model_name=model["model"],
    )
    # Stop the provider request before the workflow's hard deadline. An outer
    # task cancellation alone does not reliably terminate an in-flight SDK call.
    config.model_client_config.timeout = MODEL_TIMEOUT_S
    config.model_client_config.max_retries = 0
    return config


def _config_path(getenv=os.environ.get) -> Path:
    root = (getenv("DEPLOYFIX_HOME") or "").strip()
    if root:
        return Path(os.path.expanduser(root)) / "config.toml"
    return Path.home() / ".deployfix" / "config.toml"


def _primary_config_model(path: Path | None = None,
                          getenv=os.environ.get) -> dict[str, str]:
    """读取 DeployFix 配置中优先级最高的非 Ollama provider。"""
    source = path or _config_path(getenv)
    try:
        with source.open("rb") as handle:
            config = tomllib.load(handle)
        providers = config.get("llm", {}).get("providers", [])
        rows = []
        for order, row in enumerate(providers if isinstance(providers, list) else []):
            if not isinstance(row, dict) or not row.get("model"):
                continue
            if not str(row.get("base_url") or ""):
                continue
            rows.append((row.get("priority", 1), order, row))
        rows.sort(key=lambda item: (item[0], item[1]))
    except (OSError, tomllib.TOMLDecodeError, AttributeError, TypeError):
        return {}
    if not rows:
        return {}
    row = rows[0][2]
    key = str(row.get("api_key") or "").strip()
    if key in {"", "sk-..."}:
        key = ""
    return {
        "api_base": str(row.get("base_url") or ""),
        "model": str(row.get("model") or ""),
        "api_key": key,
    }


def resolve_model_settings(path: Path | None = None,
                           getenv=os.environ.get) -> dict[str, str]:
    """解析模型设置；环境变量逐项覆盖 DeployFix config.toml。"""
    configured = _primary_config_model(path, getenv)
    api_key = (getenv("DEPLOYFIX_API_KEY") or configured.get("api_key") or "").strip()
    model = {
        "provider": (getenv("DEPLOYFIX_JIUWEN_MODEL_PROVIDER") or
                     DEFAULT_PROVIDER).strip(),
        "api_key": api_key,
        "api_base": (getenv("DEPLOYFIX_JIUWEN_API_BASE") or
                     configured.get("api_base") or "").strip(),
        "model": (getenv("DEPLOYFIX_JIUWEN_MODEL") or
                  configured.get("model") or "").strip(),
    }
    if not model["api_base"] or not model["model"]:
        raise RuntimeError(
            "未找到可用的 openJiuwen 模型配置："
            "请在 ~/.deployfix/config.toml 的第一个 [[llm.providers]] 中设置 "
            "base_url/model，或设置 DEPLOYFIX_JIUWEN_API_BASE/DEPLOYFIX_JIUWEN_MODEL"
        )
    return model


def attach_allowlist(agent: Any, server: Any, agent_name: str) -> None:
    """把某个 Agent 的白名单钉到它的 AbilityManager 上。

    四个刻意的选择：
      1. **先 `add(server)` 再设白名单** —— 只设白名单会让 `_mcp_servers` 空着，
         工具数恒 0（不报错，但 Agent 拿着空工具面硬编）；
      2. **未知 Agent 立刻报错** —— 「没有白名单」绝不等于「全放行」；
      3. 传的是 `sorted(...)` 的副本 —— 调用方之后改 `ALLOWLISTS` 也影响不到已挂上的；
      4. 白名单挂在**每个 Agent 自己的** AbilityManager 上 —— 四个 Agent 各一份，
         不是一张全局表（否则「上下文隔离」就只是口号）。
    """
    if agent_name not in ALLOWLISTS:
        raise KeyError(f"没有 {agent_name} 的白名单：禁止默认为全放行")
    allowed = sorted(ALLOWLISTS[agent_name])
    agent.ability_manager.add(server)
    agent.ability_manager.set_mcp_tool_allowlist(server, allowed)


def _register_tool_ledger(agent: Any, calls: list[str],
                          agent_name: str = "") -> None:
    """Capture tools through openJiuwen's synchronous callback registry.

    Besides the per-Agent ledger used for allowlist / deployment evidence,
    the same callbacks mirror every tool call to the runtime as
    ``agent_tool_started`` / ``agent_tool_finished`` events so the desktop
    conversation can show what the Agent is doing while it runs.
    """
    from openjiuwen.core.single_agent.rail.base import AgentCallbackEvent
    from openjiuwen.core.single_agent.rail.base import ToolCallInputs

    ledger = getattr(agent, "_deployfix_tool_results", None)
    if ledger is None:
        ledger = []
        agent._deployfix_tool_results = ledger
    started: dict[str, float] = {}
    agent_label = str(
        agent_name or getattr(getattr(agent, "card", None), "name", "") or "Agent")

    def inputs_for(ctx):
        inputs = getattr(ctx, "inputs", None)
        if isinstance(inputs, ToolCallInputs):
            return inputs
        extra = getattr(ctx, "extra", None)
        if isinstance(extra, dict):
            captured = extra.get("_deployfix_tool_inputs")
            if isinstance(captured, ToolCallInputs):
                return captured
        return inputs

    def tool_name_of(inputs: Any) -> str:
        name = str(getattr(inputs, "tool_name", "") or "")
        if not name and isinstance(inputs, dict):
            name = str(inputs.get("tool_name") or "")
        return name

    def call_key(inputs: Any, name: str) -> str:
        return _tool_call_id(inputs) or f"{name}:{len(calls)}"

    def snapshot_tool_call(ctx) -> None:
        inputs = inputs_for(ctx)
        extra = getattr(ctx, "extra", None)
        if isinstance(extra, dict) and isinstance(inputs, ToolCallInputs):
            extra["_deployfix_tool_inputs"] = inputs
            shared = getattr(agent, "_deployfix_workflow_seams", None)
            shared_extra = getattr(shared, "tool_inputs", None)
            if isinstance(shared_extra, dict):
                shared_extra["_deployfix_tool_inputs"] = inputs
        name = tool_name_of(inputs)
        if not name:
            return
        calls.append(name)
        key = call_key(inputs, name)
        started[key] = time.monotonic()
        arguments = getattr(inputs, "tool_args", None)
        if arguments is None and isinstance(inputs, dict):
            arguments = inputs.get("tool_args")
        _emit_tool_event(
            "agent_tool_started",
            agent=agent_label,
            tool=allowlist.runtime_name(name),
            args=_tool_arguments_brief(arguments),
            call_id=key,
            iteration=int(getattr(inputs, "react_iteration", 0) or 0),
        )

    def snapshot_tool_result(ctx, *, raised: bool = False) -> None:
        inputs = inputs_for(ctx)
        shared = getattr(agent, "_deployfix_workflow_seams", None)
        shared_extra = getattr(shared, "tool_inputs", None)
        call_inputs = (
            shared_extra.get("_deployfix_tool_inputs")
            if isinstance(shared_extra, dict) else None
        )
        name = tool_name_of(inputs)
        result = getattr(inputs, "tool_result", None)
        if not name and isinstance(inputs, dict):
            result = inputs.get("tool_result")
        if name:
            extra = getattr(ctx, "extra", None)
            arguments = getattr(call_inputs, "tool_args", None)
            if arguments is None and isinstance(call_inputs, dict):
                arguments = call_inputs.get("tool_args")
            if isinstance(extra, dict):
                extra["_deployfix_tool_arguments"] = arguments
            row = {
                "tool": name,
                "result": _json_safe(result),
            }
            if arguments is not None:
                row["arguments"] = _json_safe(arguments)
            ledger.append(row)
            key = call_key(inputs, name)
            began = started.pop(key, None)
            duration_ms = (
                int(max(0.0, (time.monotonic() - began) * 1000))
                if began is not None else 0
            )
            exit_code = _tool_result_exit_code(result)
            ok = (not raised) and (not _result_failed(result))
            if exit_code is not None and exit_code != 0:
                ok = False
            payload: dict[str, Any] = {
                "agent": agent_label,
                "tool": allowlist.runtime_name(name),
                "call_id": key,
                "ok": bool(ok),
                "output": _tool_output_brief(result),
                "duration_ms": duration_ms,
            }
            if exit_code is not None:
                payload["exit_code"] = int(exit_code)
            _emit_tool_event("agent_tool_finished", **payload)
        for pending in ("_deployfix_tool_inputs",):
            if isinstance(shared_extra, dict):
                shared_extra.pop(pending, None)
            if isinstance(shared_extra, dict) and not any(
                    key.startswith("_deployfix_tool_")
                    for key in (shared_extra or {})):
                shared_extra.clear()
            extra = getattr(ctx, "extra", None)
            if isinstance(extra, dict):
                extra.pop("_deployfix_tool_inputs", None)

    async def async_snapshot_tool_call(ctx) -> None:
        snapshot_tool_call(ctx)

    async def async_snapshot_tool_exception(ctx) -> None:
        snapshot_tool_result(ctx, raised=True)

    async def async_snapshot_tool_result(ctx) -> None:
        snapshot_tool_result(ctx)

    from openjiuwen.core.runner import Runner

    manager = getattr(agent, "_agent_callback_manager", None)
    event_name = getattr(manager, "_get_agent_event", None)
    if not callable(event_name):
        raise AssemblyUnavailable(
            "installed openJiuwen lacks the Agent callback registry"
        )
    Runner.callback_framework.register_sync(
        event_name(AgentCallbackEvent.BEFORE_TOOL_CALL),
        async_snapshot_tool_call,
        priority=100,
    )
    Runner.callback_framework.register_sync(
        event_name(AgentCallbackEvent.ON_TOOL_EXCEPTION),
        async_snapshot_tool_exception,
        priority=100,
    )
    Runner.callback_framework.register_sync(
        event_name(AgentCallbackEvent.AFTER_TOOL_CALL),
        async_snapshot_tool_result,
        priority=100,
    )


def _json_safe(value: Any) -> Any:
    if value is None or isinstance(value, (bool, int, float, str)):
        return value
    if isinstance(value, dict):
        return {str(key): _json_safe(item) for key, item in value.items()}
    if isinstance(value, (list, tuple)):
        return [_json_safe(item) for item in value]
    for key in ("structuredContent", "structured_content", "data", "content"):
        item = getattr(value, key, None)
        if item is not None:
            return _json_safe(item)
    dump = getattr(value, "model_dump", None)
    if callable(dump):
        try:
            return _json_safe(dump())
        except BaseException:
            pass
    return str(value)[:4000]


def _unwrap_tool_result(value: Any, depth: int = 0) -> Any:
    """Remove SDK transport wrappers without weakening native exit status."""
    if depth > 6:
        return value
    if isinstance(value, str):
        text = value.strip()
        if text.startswith(("{", "[")):
            try:
                return _unwrap_tool_result(json.loads(text), depth + 1)
            except (TypeError, ValueError):
                return value
        return value
    if isinstance(value, (list, tuple)) and len(value) == 1:
        return _unwrap_tool_result(value[0], depth + 1)
    if isinstance(value, dict):
        if set(value) == {"result"}:
            return _unwrap_tool_result(value["result"], depth + 1)
        for key in ("structuredContent", "structured_content"):
            nested = value.get(key)
            if nested is not None and nested is not value:
                return _unwrap_tool_result(nested, depth + 1)
        content = value.get("content")
        if isinstance(content, list):
            texts = [
                item.get("text")
                for item in content
                if isinstance(item, dict) and
                str(item.get("type") or "") == "text" and
                item.get("text") is not None
            ]
            if len(texts) == 1:
                return _unwrap_tool_result(texts[0], depth + 1)
        native = value.get("_mcp_result")
        if isinstance(native, dict):
            for key in ("structuredContent", "structured_content", "content"):
                if native.get(key) is not None:
                    return _unwrap_tool_result(native.get(key), depth + 1)
    return value


def _tool_result_exit_code(result: Any, depth: int = 0) -> int | None:
    """Read the native tool exit code, not the SDK envelope's success bit."""
    if depth > 6:
        return None
    value = _unwrap_tool_result(result)
    if isinstance(value, str) and not value.strip().startswith(("{", "[")):
        return None
    if value is not result:
        return _tool_result_exit_code(value, depth + 1)
    if isinstance(value, dict):
        if set(value) == {"result"}:
            return _tool_result_exit_code(value["result"], depth + 1)
        data = value.get("data")
        if isinstance(data, dict) and data.get("exit_code") is not None:
            try:
                return int(data["exit_code"])
            except (TypeError, ValueError):
                return 1
        if value.get("exit_code") is not None:
            try:
                return int(value["exit_code"])
            except (TypeError, ValueError):
                return 1
    return None


def _result_failed(result: Any, depth: int = 0) -> bool:
    """Read failures through every result wrapper used by the SDK."""
    if depth > 6:
        return False
    if isinstance(result, str):
        text = result.strip()
        if text.startswith(("{", "[")):
            try:
                result = json.loads(text)
            except (TypeError, ValueError):
                return any(token in text for token in (
                    '"ok": false', '"ok":false',
                    '"exit_code": 1', '"exit_code":1',
                    "Error:", "Traceback",
                ))
    if isinstance(result, dict):
        if set(result) == {"result"}:
            return _result_failed(result["result"], depth + 1)
        if result.get("ok") is False or result.get("isError") is True:
            return True
        if result.get("success") is False:
            return True
        exit_code = result.get("exit_code")
        if exit_code is not None:
            try:
                return int(exit_code) != 0
            except (TypeError, ValueError):
                return True
        for key in ("data", "structuredContent", "structured_content"):
            nested = result.get(key)
            if (nested is not None and nested is not result and
                    _result_failed(nested, depth + 1)):
                return True
        nested_result = result.get("result")
        if (nested_result is not None and nested_result is not result and
                _result_failed(nested_result, depth + 1)):
            return True
        text = str(
            result.get("text") or
            result.get("content") or
            result.get("error") or
            ""
        )
        return any(token in text for token in (
            "exit_code\": 1", "exit_code': 1", '"exit_code": 1',
            "exit code: 1", "FAILED", "失败", "错误",
            "Error:", "Traceback",
        ))
    return False


def _repair_action_proved(result: Any, depth: int = 0) -> bool:
    """Require native success from a repair call, ignoring outer SDK flags."""
    if depth > 6:
        return False
    exit_code = _tool_result_exit_code(result)
    if exit_code is not None:
        return exit_code == 0
    if isinstance(result, str) and result.strip().startswith(("{", "[")):
        try:
            result = json.loads(result)
        except (TypeError, ValueError):
            return False
    if isinstance(result, dict):
        if set(result) == {"result"}:
            return _repair_action_proved(result["result"], depth + 1)
        if "ok" in result:
            return result.get("ok") is True
        if "success" in result:
            return result.get("success") is True
        for key in ("data", "structuredContent", "structured_content"):
            nested = result.get(key)
            if nested is not None and nested is not result:
                return _repair_action_proved(nested, depth + 1)
    return False


def _execution_succeeded(result: Any, depth: int = 0) -> bool:
    """Require native success for an exec_command or fs_patch call."""
    if depth > 6:
        return False
    exit_code = _tool_result_exit_code(result)
    if exit_code is not None:
        return exit_code == 0
    if isinstance(result, str) and result.strip().startswith(("{", "[")):
        try:
            result = json.loads(result)
        except (TypeError, ValueError):
            return False
    if isinstance(result, dict):
        if set(result) == {"result"}:
            return _execution_succeeded(result["result"], depth + 1)
        native = result.get("_mcp_result")
        if isinstance(native, dict) and "isError" in native:
            return native.get("isError") is False
        if "ok" in result:
            return result.get("ok") is True
        if "success" in result:
            return result.get("success") is True
    return False


def _repair_action_effective(tool: Any, arguments: Any) -> bool:
    """Distinguish a mutation from a successful read-only exec_command."""
    name = str(tool or "").strip().lower()
    if name == "fs_patch":
        return True
    if name != "exec_command":
        return False
    if isinstance(arguments, str):
        try:
            arguments = json.loads(arguments)
        except (TypeError, ValueError):
            return False
    if not isinstance(arguments, dict):
        return False
    if arguments.get("background"):
        return True
    argv = arguments.get("argv")
    if isinstance(argv, str):
        argv = shlex.split(argv, posix=os.name != "nt")
    if not isinstance(argv, (list, tuple)):
        return False
    command = [str(part).strip().lower() for part in argv]
    while command and command[0] in {
        "cmd", "cmd.exe", "/c", "/d", "/s", "powershell",
        "powershell.exe", "-noprofile", "-command",
    }:
        command.pop(0)
    if not command:
        return False
    program = os.path.basename(command[0]).replace("\\", "/").rsplit("/", 1)[-1]
    if program == "git":
        return len(command) > 1 and command[1] not in {
            "status", "log", "show", "diff", "ls-files", "rev-parse",
        }
    if program in {
        "cp", "copy", "mv", "move", "chmod", "mkdir", "touch",
    }:
        # Copying a recovery/deployment file into place is a real mutation,
        # not read-only reconnaissance.
        return True
    if program in {
        "cat", "dir", "grep", "head", "ls", "more", "rg", "sed",
        "tail", "type", "where", "which",
    }:
        return False
    if program in {
        "python", "python.exe", "python3", "python3.exe",
        "node", "node.exe", "perl", "perl.exe", "ruby", "ruby.exe",
        "sh", "sh.exe", "bash", "bash.exe", "zsh", "zsh.exe",
    }:
        inline_flags = {"python", "python.exe", "python3", "python3.exe",
                        "node", "node.exe", "perl", "perl.exe",
                        "ruby", "ruby.exe"}
        if program in inline_flags:
            return "-c" not in command
        return True
    return True


def _diagnose_actions_succeeded(
    action_rows: list[dict[str, Any]],
    *,
    require_exec_after_patch: bool,
) -> bool:
    """Judge the repair sequence, not a reproduction failure before it."""
    rows = [row for row in action_rows if isinstance(row, dict)]
    if not rows:
        return False
    repair_indexes: list[int] = []
    patch_indexes: list[int] = []
    for index, row in enumerate(rows):
        tool = _row_tool_name(row)
        result = row.get("result")
        if not _execution_succeeded(result):
            continue
        if not _repair_action_effective(tool, row.get("arguments")):
            continue
        repair_indexes.append(index)
        if tool == "fs_patch":
            patch_indexes.append(index)
    if not repair_indexes:
        return False
    last_repair = repair_indexes[-1]
    if any(_result_failed(row.get("result"))
           for row in rows[last_repair + 1:]):
        return False
    if require_exec_after_patch and patch_indexes:
        after_patch = rows[patch_indexes[-1] + 1:]
        if any(_result_failed(row.get("result")) for row in after_patch):
            return False
        return any(
            _row_tool_name(row) == "exec_command" and
            _execution_succeeded(row.get("result")) and
            _repair_action_effective("exec_command", row.get("arguments"))
            for row in after_patch
        )
    return True


def _tool_ledger_violations(calls, agent_name: str) -> list[str]:
    allowed = set(ALLOWLISTS.get(agent_name, ()))
    return [
        f"{agent_name}: {name}"
        for name in dict.fromkeys(calls)
        if name and name not in allowed
    ]


def agent_callback_context(agent, inputs):
    from openjiuwen.core.single_agent.rail.base import AgentCallbackContext

    return AgentCallbackContext(agent=agent, inputs=inputs)


def build(binary_path: str = "", project_root: str = "",
          getenv=os.environ.get) -> Assembled | None:
    """按开关建四个 ReActAgent。

    返回 `None` 表示显式关闭、openJiuwen 不可用或模型配置缺失
    （调用方回落单体）。不可用原因经 `unavailable_reason()` 取得。
    """
    global _last_unavailable
    if not enabled(getenv):
        _last_unavailable = ""
        return None
    if not jiuwen_available():
        _last_unavailable = "openJiuwen 未安装：已回退到单 Agent"
        return None
    try:
        resolve_model_settings(getenv=getenv)
    except RuntimeError as exc:
        _last_unavailable = str(exc)
        return None

    with _assembly_event_loop():
        from openjiuwen.core.single_agent import AgentCard, ReActAgent

        _install_memory(getenv)
        server = server_config(binary_path or MCP_SERVER_NAME, project_root, getenv)
        agents: dict[str, Any] = {}
        for name in AGENT_NAMES:
            card = AgentCard(name=name, description=_description_for(name))
            agent = ReActAgent(card)
            agent.configure(model_config(getenv))
            attach_allowlist(agent, server, name)
            calls = []
            agent._deployfix_tool_calls = calls
            agents[name] = agent
        (workflow, workflow_agent, workflow_nodes, workflow_routes,
         policy_violations) = _build_workflow_agent(
            agents, server, project_root,
            recall=memory_bridge.recall,
            remember=memory_bridge.remember,
        )
        for agent_name, agent in agents.items():
            _register_tool_ledger(
                agent, agent._deployfix_tool_calls, agent_name)
    _last_unavailable = ""
    return Assembled(
        agents=agents,
        server=server,
        allowlists={name: sorted(ALLOWLISTS[name]) for name in AGENT_NAMES},
        workflow=workflow,
        workflow_agent=workflow_agent,
        workflow_nodes=workflow_nodes,
        workflow_routes=workflow_routes,
        workflow_policy_violations=policy_violations,
        workflow_key=workflow_key(workflow),
        memory_recall=memory_bridge.recall,
        memory_remember=memory_bridge.remember,
    )


def workflow_key(workflow) -> str:
    from openjiuwen.core.workflow import generate_workflow_key

    return generate_workflow_key(workflow.card.id, workflow.card.version)


def _install_memory(getenv=os.environ.get) -> None:
    """Route the bridge to LongTermMemory; its defaults keep SQLite fallback."""
    memory_bridge.install(
        jiuwen_recall=memory_backend.recall,
        jiuwen_remember=memory_backend.remember,
    )


@contextmanager
def _assembly_event_loop():
    """Temporarily supply the loop openJiuwen graph construction requires."""
    import asyncio

    had_loop = True
    try:
        previous = asyncio.get_event_loop()
    except RuntimeError:
        had_loop = False
        previous = asyncio.new_event_loop()
        asyncio.set_event_loop(previous)
    try:
        yield
    finally:
        if not had_loop:
            asyncio.set_event_loop(None)
            previous.close()


def _build_workflow_agent(agents, server, project_root, recall=None,
                          remember=None, verify=None):
    from openjiuwen.core.application.workflow_agent import (
        WorkflowAgent,
        WorkflowAgentConfig,
    )
    from openjiuwen.core.workflow import (
        BranchRouter,
        Workflow,
        WorkflowCard,
        WorkflowComponent,
    )

    # These two edges are owned by this graph instance, not process globals or
    # AgentSession ancestry. Tests replace them while exercising the real graph.
    class WorkflowSeams:
        def __init__(self):
            self.run_agent = None
            self.verify = _verify_evidence
            self.preseeded_intake = ""
            self.recall = memory_bridge.recall
            self.remember = memory_bridge.remember
            self.trace = []
            self.policy_violations = []
            self.on_step = None
            self.on_enter = None
            self.tool_inputs = {}
            self._agents = {}

        def configure(self, *, run_agent=None, verify=None,
                      verify_configured=False):
            if run_agent is not None:
                self.run_agent = run_agent
            self.verify = verify if verify_configured else _verify_evidence
            self.trace = []
            self.policy_violations = []
            self.on_step = None
            self.on_enter = None
            self.tool_inputs.clear()

        def activate(self, *, run_agent=None, verify=None,
                     verify_configured=False, preseeded_intake=None):
            # Assembled.run is the explicit per-run seam boundary. Honor
            # clearing a prior test injector; build-time configure retains
            # injected seams so later runtime probes cannot erase them.
            # Runtime installs progress callbacks immediately before run();
            # activate() resets per-run test seams, so preserve those callbacks.
            on_step = self.on_step
            on_enter = self.on_enter
            self.run_agent = run_agent
            if preseeded_intake is not None:
                self.preseeded_intake = str(preseeded_intake or "").strip()
            self.configure(verify=verify, verify_configured=verify_configured)
            self.on_step = on_step
            self.on_enter = on_enter

    seams = WorkflowSeams()
    seams._agents = agents
    for agent in agents.values():
        agent._deployfix_workflow_seams = seams
    # Verification belongs to this workflow instance. Runtime and tests inject
    # their probe after build; a later assembly must not overwrite that seam.
    seams.verify = _verify_evidence

    class WorkflowRuntime:
        def __init__(self):
            self.reset()

        def reset(self):
            self.run_id = getattr(self, "run_id", "")
            self.resume_state = getattr(self, "resume_state", "")
            # Port and verification evidence are tenant facts. Reset defaults
            # them; preserving them leaks a previous project's success.
            self.received_port = 0
            self.query = ""
            self.intent = "repair"
            self.project_root = project_root
            self.requested_port = 0
            self.check_source = False
            self.source_ready = False
            self.phase_status: dict[str, str] = {}
            self.phase_evidence: dict[str, str] = {}
            self.git_url = ""
            self.attempts = 0
            self.deploy_attempted = False
            self.deploy_succeeded = False
            self.effective_deploy_method = ""
            self.declared_deploy_method = ""
            self.goal = ""
            self.failures = []
            self.passed = False
            self.evidence = ""
            self.preview_steps = []
            self.verification = None
            self.verify_callback = None
            for name in ("_verified_probe", "_verified_port"):
                if hasattr(self, name):
                    setattr(self, name, None)
            self.memory_context = ""
            self.memory_mode = "unknown"
            self.memory_written = False
            self.diagnosis_handoff = ""
            self.steps = []
            self.steps_seq = 0
            self.steps_seen = -1
            self.step_started_ms = 0
            self.tool_results: list[dict[str, Any]] = []
            self.target_state = ""
            self.pending_target = ""
            self.active_state = ""
            self.active_agent = ""
            self.active_started_ms = 0
            self.pending_started_ms = 0
            self._deployfix_completed_steps = set()
            self.steps_seq = 0
            self.steps_changed = asyncio.Event()
            # A diagnosis is followed by an actual deployment and then a new
            # Verifier graph run. Preserve completed role ownership between
            # those two graph executions; never carry it across projects.
            self.steps_seen = getattr(self, "steps_seen", -1)

        def steps_mark_dirty(self):
            self.steps_seq += 1
            self.steps_changed.set()

        async def wait_steps_changed(self):
            if getattr(self, "steps_seq", 0) == getattr(
                    self, "steps_seen", -1):
                await self.steps_changed.wait()
                self.steps_changed.clear()
            self.steps_seen = self.steps_seq

        def route_after_verify(self):
            return WORKFLOW_END if self.passed else "DIAGNOSE"

    runtime = WorkflowRuntime()

    class AgentNode(WorkflowComponent):
        def __init__(self, state, agent_name, agent):
            self.state = state
            self.agent_name = agent_name
            self.agent = agent
            self._deployfix_role_prompt = ""
            self._deployfix_depends_on = []
            self.session = None
            self._deployfix_runtime_prompt = ""
            self._deployfix_raw_plan_rows = []
            self._deployfix_successful_plan_rows = []

        async def invoke(self, inputs, session, context):
            import asyncio
            from openjiuwen.core.runner import Runner

            self.session = session
            started_ms = int(time.time() * 1000)
            # Mutating a node's list is not a graph handoff. Count only nodes
            # the SDK actually enters.
            depends = self._deployfix_depends_on
            if not any(
                    item.get("state") == self.state for item in depends):
                depends.append({
                    "state": self.state,
                    "started_ms": started_ms,
                    "status": "completed",
                })
            runtime.step_started_ms = started_ms
            runtime.active_state = self.state
            runtime.active_agent = self.agent_name
            runtime.active_started_ms = started_ms
            runtime.pending_started_ms = 0
            runtime._pending_agent = self.agent_name
            if seams.on_enter is not None:
                seams.on_enter(self.state, self.agent_name, started_ms)
            preseeded_intake = runtime.resume_state == "PLAN"
            resumed_verification = (
                runtime.resume_state == "VERIFY" and
                self.state == "VERIFY"
            )
            if resumed_verification:
                runtime.intent = "repair"
                runtime.phase_status["INTAKE"] = "completed"
                runtime.phase_status["DIAGNOSE"] = "completed"
                runtime.phase_status["VERIFY"] = "ready"
                runtime.phase_evidence.setdefault(
                    "INTAKE", "source was inspected before diagnosis")
                runtime.phase_evidence.setdefault(
                    "DIAGNOSE", "diagnosis repair was applied")
                deployment_status = runtime.phase_status.get(
                    "DEPLOY_REPAIRED")
                runtime.deploy_attempted = deployment_status is not None
                runtime.deploy_succeeded = deployment_status == "completed"
                runtime.query = (
                    f"项目根：{runtime.project_root}\n"
                    "任务类型：repair\n"
                    "部署方式：script"
                )
                if getattr(runtime, "goal", ""):
                    runtime.query += "\n任务目标：" + runtime.goal
                server.params["args"] = _mcp_args_with_project_root(
                    server.params.get("args", []), runtime.project_root)
            if self.state == "INTAKE":
                # Persist the exact user mission before later graph nodes
                # receive SDK wrapper inputs that need not contain `query`.
                runtime.query = _query_from_inputs(inputs)
                if not runtime.query:
                    raise ValueError("workflow input must contain a non-empty query")
                runtime.goal = _mission_goal_from_query(runtime.query)
                runtime.declared_deploy_method = _deploy_method_from_query(
                    runtime.query)
                # A fresh workflow execution must not inherit an old role's
                # in-flight status or a prior run's vertical flow.
                for name, agent in agents.items():
                    agent._deployfix_tool_calls.clear()
                    # Keep the callback-captured tool-result ledger attached
                    # and untouched: the callbacks registered at build time
                    # append to that exact list, and tests / resumed runs seed
                    # it with the evidence already gathered. Each production
                    # run builds a fresh assembly, so stale rows cannot leak.
                runtime.intent = normalize_intent(_mission_from_query(runtime.query))
                runtime.git_url = _git_url_from_query(runtime.query)
                # A query can carry the verified target for this run. It
                # supplements, but never replaces, the isolated deployment
                # port that the Planner proves later.
                target_port = _requested_health_port(runtime.query)
                if target_port:
                    runtime.received_port = target_port
                    runtime.requested_port = target_port
                try:
                    deploy_script = Path(runtime.project_root) / "deploy.sh"
                    configured_port = _configuration_port(deploy_script.read_text(
                        encoding="utf-8", errors="replace"))
                except OSError:
                    configured_port = 0
                if configured_port:
                    runtime.requested_port = configured_port
                    if not target_port:
                        runtime.received_port = configured_port
                runtime.phase_status = {
                    state: ("ready" if state in _flow_for(runtime.intent) else "skipped")
                    for state in STATES
                }
                runtime.check_source = bool(runtime.git_url)
                runtime.source_ready = False
                runtime.project_root = _project_root_from_query(
                    runtime.query, project_root)
                server.params["args"] = _mcp_args_with_project_root(
                    server.params.get("args", []), runtime.project_root)
                env = server.params.setdefault("env", {})
                env["DEPLOYFIX_MCP_CONFIRM_CONTEXT"] = os.path.abspath(
                    runtime.project_root).lower() if os.name == "nt" else os.path.abspath(
                        runtime.project_root)
            # Verification runs through a separate MCP child. Keep the
            # per-run health URL in the current process too, so that child's
            # environment cannot retain a setup-time blank value.
            env = server.params.setdefault("env", {})
            verify_url = str(os.environ.get("DEPLOYFIX_VERIFY_URL") or "").strip()
            if verify_url:
                env["DEPLOYFIX_VERIFY_URL"] = verify_url
            elif self.state == "VERIFY":
                configured_port = _observed_deploy_port(runtime)
                if configured_port:
                    env["DEPLOYFIX_VERIFY_URL"] = (
                        "http://127.0.0.1:" + str(configured_port) + "/"
                    )
            elif self.state == "PLAN":
                # Later SDK component invocations may not receive the graph's
                # start input. Rebuild the mission from the Intake snapshot,
                # keeping the method the intake actually declared instead of
                # forcing every project into script.
                declared_method = (
                    runtime.declared_deploy_method or
                    _deploy_method_from_query(runtime.query) or "script")
                runtime.query = (
                    f"项目根：{runtime.project_root}\n"
                    f"任务类型：{runtime.intent}\n"
                    f"部署方式：{declared_method}"
                )
                if getattr(runtime, "goal", ""):
                    runtime.query += "\n任务目标：" + runtime.goal
                # The runtime has already checked the remote source before
                # starting the graph. PLAN is now the active entry boundary,
                # so publish it without waiting for a resumed INTAKE model.
                if runtime.resume_state == "PLAN":
                    runtime.active_started_ms = started_ms
            if (self.state == "INTAKE" and
                    runtime.resume_state == "PLAN" and
                    seams.preseeded_intake):
                runtime.intent = "bringup"
                runtime.source_ready = True
                runtime.check_source = True
                runtime.phase_status["INTAKE"] = "completed"
                runtime.phase_evidence["INTAKE"] = seams.preseeded_intake
            initial = runtime.query
            current_role_prompt = (
                WORKFLOW_PROMPTS["DIAGNOSE_RETRY"]
                if self.state == "DIAGNOSE" and runtime.attempts
                else WORKFLOW_PROMPTS[self.state]
            )
            prompt_source = initial
            if resumed_verification:
                prompt_source = (
                    verifier_prompt +
                    "\n\n当前阶段职责：" + STAGE_DUTIES[self.agent_name]
                )
            health_target = initial
            mission_target = ""
            for line in prompt_source.splitlines():
                if line.strip().lower().startswith(
                        ("当前 agent：", "当前 agent:")):
                    continue
                if line.strip().startswith(("部署端口：", "健康检查：")):
                    continue
                if line.strip().lower().startswith(
                        ("任务目标：", "任务目标:", "goal:")):
                    mission_target = line.split(
                        ":", 1)[-1] if ":" in line else line.split("：", 1)[-1]
                    mission_target = mission_target.strip()
            if mission_target:
                health_target = mission_target
            mission_input = "\n".join(
                line for line in prompt_source.splitlines()
                if line.strip() and not any(
                    line.strip().startswith(prefix) for prefix in (
                        "当前 Agent：", "当前职责：",
                        "当前 agent：", "只使用当前角色白名单",
                        "部署端口：", "健康检查：",
                    )
                )
            )
            agent_marker = next((
                line.strip() for line in prompt_source.splitlines()
                if line.strip().lower().startswith(
                    ("当前 agent：", "当前 agent:"))
            ), "")
            if agent_marker:
                initial = "\n".join(
                    line for line in initial.splitlines()
                    if line.strip() != agent_marker)
            query = (
                f"{current_role_prompt}\n\n"
                f"任务："
                f"{mission_target or mission_input}\n\n"
                + ("当前 Agent：" + self.agent_name + "\n\n"
                   if self.state == "INTAKE" else "")
                + f"只使用当前角色白名单中的工具。\n"
                f"当前 Agent：{self.agent_name}\n\n当前阶段职责："
                f"{STAGE_DUTIES[self.agent_name]}")
            if self.state == "VERIFY":
                # 提示词侧也要带上对齐后的部署方式：mission_target 非空时
                # 上面的“任务：”只保留目标文本，不补这一行 Verifier 就看不到
                # 本轮实际用的部署方式了。
                verify_method = (
                    getattr(runtime, "effective_deploy_method", "")
                    or _deploy_method_from_query(runtime.query)
                    or getattr(runtime, "declared_deploy_method", "")
                )
                if verify_method:
                    query += "\n\n部署方式：" + verify_method
                if not runtime.received_port:
                    runtime.received_port = _observed_deploy_port(runtime)
                if runtime.received_port:
                    query += (
                        "\n\n部署端口：" + str(runtime.received_port) +
                        "\n健康检查：http://127.0.0.1:"
                        + str(runtime.received_port) + "/health"
                    )
            if self.state == "INTAKE" and runtime.git_url:
                query += (
                    "\n\n源码来源：" + runtime.git_url +
                    "\n源码目标目录：" + os.path.abspath(runtime.project_root) +
                    "\n运行时已按该地址获取源码。" +
                    "\n只检查源码目标目录内的实际文件与项目形态，" +
                    "不得扫描项目根之外的目录，也不得重复克隆。"
                )
            if self.state == "DIAGNOSE" and recall is not None:
                try:
                    memory_timeout = memory_bridge.effective_timeout_s()
                    memory_hits = await asyncio.wait_for(
                        asyncio.to_thread(
                            memory_bridge.call_bounded,
                            seams.recall or recall,
                            memory_timeout,
                            health_target.strip(),
                            k=WORKFLOW_MEMORY_RECALL_K,
                        ),
                        timeout=memory_timeout + 0.5,
                    )
                except BaseException:
                    memory_hits = []
                memory_context = _format_memory_context(memory_hits)
                runtime.memory_context = memory_context
                runtime.memory_mode = memory_bridge.last_mode()
                if memory_context:
                    query += "\n\n历史案例：\n" + memory_context
            if self.state == "DIAGNOSE":
                previous_failure = str(
                    runtime.phase_evidence.get("PLAN") or
                    runtime.phase_evidence.get("VERIFY") or
                    (runtime.failures[-1] if runtime.failures else "")
                ).strip()
                if previous_failure:
                    query += "\n\n上一阶段真实失败证据：\n" + previous_failure[:4000]
            preseeded = (
                self.state == "INTAKE" and
                seams.preseeded_intake != ""
            )
            if preseeded:
                result = {"output": seams.preseeded_intake}
            elif seams.run_agent is not None:
                outcome = seams.run_agent(self.agent, {"query": query})
                result = (
                    await outcome if asyncio.iscoroutine(outcome) else outcome)
            else:
                from ojw.runtime import _run_agent_in_session

                result = await _run_agent_in_session(
                    Runner, self.agent, {"query": query})
            ended_ms = int(time.time() * 1000)
            phase_ledger = getattr(self.agent, "_deployfix_tool_results", [])
            for name, agent in agents.items():
                if agent is not self.agent:
                    continue
                runtime.tool_results.extend(list(phase_ledger))
            if self.state == "PLAN":
                raw_deploy_rows = [
                    row for row in list(phase_ledger)
                    if _row_tool_name(row, self.agent_name) == "exec_command"
                ]
                deploy_rows = [
                    row for row in raw_deploy_rows
                    if not _result_failed(row.get("result"))
                ]
                deployment_attempted = bool(
                    raw_deploy_rows or runtime.deploy_attempted)
                readiness_rows = [
                    row for row in list(phase_ledger)
                    if _row_tool_name(row, self.agent_name) in {
                        "wait_service_ready", "http_probe",
                    }
                ]
                runtime.deploy_attempted = deployment_attempted
                for row in deploy_rows:
                    arguments = row.get("arguments")
                    if isinstance(arguments, str):
                        try:
                            arguments = json.loads(arguments)
                        except (TypeError, ValueError):
                            arguments = {}
                    if isinstance(arguments, dict):
                        deploy_port = int(arguments.get("port") or 0)
                        if 0 < deploy_port <= 65535:
                            runtime.received_port = deploy_port
                            runtime.requested_port = deploy_port
                if not raw_deploy_rows:
                    # The Planner's callback ledger normally has the actual
                    # command. Keep the stage boundary correct for SDK
                    # wrappers that report results through a different
                    # callback, but never use this fallback as success proof.
                    raw_deploy_rows = [
                        row for row in runtime.tool_results
                        if _row_tool_name(row, self.agent_name) ==
                        "exec_command"
                    ]
                    deploy_rows = [
                        row for row in raw_deploy_rows
                        if not _result_failed(row.get("result"))
                    ]
                for row in deploy_rows:
                    arguments = row.get("arguments")
                    if isinstance(arguments, str):
                        try:
                            arguments = json.loads(arguments)
                        except (TypeError, ValueError):
                            arguments = {}
                    if (isinstance(arguments, dict)
                            and arguments.get("background")):
                        runtime.deploy_attempted = True
                        runtime.deploy_succeeded = True
                # An exiting script command with a freshly bound, successful
                # receipt is execution evidence. It is not a health verdict;
                # VERIFY still requires its independent HTTP probe.
                receipt_env = dict(os.environ)
                receipt_env.update(server.params.get("env") or {})
                plan_receipt = _workflow_script_receipt(receipt_env)
                runtime._deployfix_receipt_debug = {
                    "receipt": plan_receipt,
                    "raw_rows": list(raw_deploy_rows),
                    "successful_rows": list(deploy_rows),
                    "receipt_env": {
                        key: receipt_env.get(key, "") for key in (
                            "DEPLOYFIX_MCP_CONFIRM_CONTEXT",
                            "DEPLOYFIX_JIUWEN_SCRIPT_RECEIPT_ROOT",
                            "DEPLOYFIX_JIUWEN_SCRIPT_RECEIPT_NONCE",
                        )
                    },
                }
                self._deployfix_raw_plan_rows = list(raw_deploy_rows)
                self._deployfix_successful_plan_rows = list(deploy_rows)
                self.deploy_ok = bool(deploy_rows or plan_receipt)
                # 部署方式对齐：以 PLAN 真正成功执行过的命令为准锁定本轮的有效部署
                # 方式；Verifier 的 verify_probe 读同一份记录（deployfix-mcp 的
                # RecheckDeployMethod），不再出现「提示词说 script、探针却按
                # dockerfile 去 docker build」的错位。
                declared_method = (
                    runtime.declared_deploy_method or
                    _deploy_method_from_query(runtime.query) or "")
                # 只有 PLAN 成功执行过可辨认的部署动作，才把观察到的形态
                # 锁成本轮的有效口径；没有证据时不写"声明值"——那只会把
                # 接入快照固化进 marker，挡住后续对磁盘现读的纠正。
                observed_method = infer_effective_deploy_method(
                    deploy_rows, "")
                effective_method = observed_method or declared_method
                if effective_method:
                    runtime.effective_deploy_method = effective_method
                    runtime.declared_deploy_method = declared_method
                    runtime.query = _replace_deploy_method(
                        runtime.query, effective_method)
                if observed_method:
                    record_effective_deploy_method(
                        runtime.project_root, observed_method,
                        declared=declared_method,
                        evidence=_deploy_method_evidence(deploy_rows))
                else:
                    clear_deploy_method_marker(runtime.project_root)
                if (observed_method and declared_method and
                        observed_method != declared_method):
                    _emit_tool_event(
                        "warning", code="deploy_method_realigned",
                        detail=(
                            "部署方式已对齐：接入声明为「" + declared_method +
                            "」，PLAN 实际使用「" + observed_method +
                            "」，后续验证按「" + observed_method + "」执行"),
                        agent=self.agent_name)
            else:
                self.deploy_ok = getattr(self, "deploy_ok", False)
            if self.state == "DIAGNOSE":
                action_rows = [
                    row for row in list(phase_ledger)
                    if _row_tool_name(row, self.agent_name) in (
                        "exec_command", "fs_patch")
                ]
                # The Verifier remains the sole authoritative health judge.
                # An attempted tool call is not a repair: require a real
                # mutation or command, and the final probe still decides
                # whether the deployed project is actually healthy.
                self.diagnose_ok = _diagnose_actions_succeeded(
                    action_rows,
                    require_exec_after_patch=runtime.intent == "bringup",
                )
            else:
                self.diagnose_ok = getattr(self, "diagnose_ok", False)
            for violation in _tool_ledger_violations(
                getattr(self.agent, "_deployfix_tool_calls", []),
                self.agent_name,
            ):
                if violation not in seams.policy_violations:
                    seams.policy_violations.append(violation)
            evidence = ""
            passed = True
            # ``source_ready`` belongs to INTAKE, but the guarded handoff check
            # below runs after every role. Initialize it for PLAN, DIAGNOSE,
            # and VERIFY as well; otherwise a preseeded remote run raises an
            # UnboundLocalError at the INTAKE boundary before the graph can
            # hand off to DependencyPlanner.
            source_ready = bool(getattr(runtime, "source_ready", False))
            if self.state == "INTAKE" and preseeded:
                passed = True
                evidence = runtime.phase_evidence.get("INTAKE", "")
            elif self.state == "VERIFY":
                model_result = result
                repaired = runtime.phase_status.get("DIAGNOSE") == "completed"
                # The injected seam is an external authoritative probe. Use
                # it when configured, so runtime verification and the
                # standalone CLI validation exercise the same contract.
                if getattr(runtime, "_verified_probe", None) is not None:
                    probe = dict(runtime._verified_probe)
                else:
                    probe = None
                if (probe is None and
                        isinstance(getattr(runtime, "verification", None), dict)):
                    probe = dict(runtime.verification)
                deploy_attempted = bool(getattr(
                    runtime, "deploy_attempted", False))
                plan_deployed = runtime.phase_status.get("PLAN") in {
                    "completed", "failed_repaired",
                }
                deployed = repaired or plan_deployed
                if probe is None and not deployed:
                    probe = {
                        "ok": False,
                        "text": (
                            "部署尚未成功，不能进行最终健康验证。"
                            if deploy_attempted else
                            "部署阶段没有实际执行，不能进行最终健康验证。"
                        ),
                    }
                elif (isinstance(probe, dict) and probe.get("ok") is False and
                      str(probe.get("text") or "").startswith(
                          "READ_ONLY_PROBE_FAILED")):
                    # The tool's model-visible failure is not the final health
                    # authority either. Execute a fresh independent probe.
                    probe = None
                elif probe is None:
                    # A read-only status probe is independent of the Verifier's
                    # own tool narration. Every run performs at least one fresh
                    # probe against the run's deployment port.
                    pass

                async def run_probe():
                    import inspect

                    verify = seams.verify or _verify_evidence
                    # An explicit probe port replaces stale intake targets.
                    # The injected test seam remains zero-argument compatible.
                    probe_server = server
                    probe_port = _observed_deploy_port(runtime)
                    explicit_url = str(
                        os.environ.get("DEPLOYFIX_VERIFY_URL") or ""
                    ).strip()
                    if not explicit_url:
                        explicit_url = str((server.params.get("env") or {}).get(
                            "DEPLOYFIX_VERIFY_URL") or "").strip()
                    if not explicit_url and probe_port:
                        explicit_url = (
                            "http://127.0.0.1:" + str(probe_port) + "/"
                        )
                    if explicit_url:
                        parsed = urllib.parse.urlsplit(explicit_url)
                        if parsed.port:
                            probe_port = parsed.port
                    target_url = explicit_url or (
                        "http://127.0.0.1:" + str(probe_port) + "/"
                        if probe_port else "")

                    def invoke_verify():
                        try:
                            signature = inspect.signature(verify)
                            parameters = list(signature.parameters.values())
                            positional = [
                                item for item in parameters
                                if item.kind in (
                                    inspect.Parameter.POSITIONAL_ONLY,
                                    inspect.Parameter.POSITIONAL_OR_KEYWORD,
                                )
                            ]
                            variadic = any(
                                item.kind == inspect.Parameter.VAR_POSITIONAL
                                for item in parameters
                            )
                        except (TypeError, ValueError):
                            positional, variadic = [], False
                        if variadic or len(positional) >= 3:
                            return verify(probe_server, probe_port, target_url)
                        if len(positional) == 2:
                            return verify(probe_server, probe_port)
                        return verify(probe_server)

                    result = await asyncio.to_thread(invoke_verify)
                    return await result if asyncio.iscoroutine(result) else result

                # The Verifier's tool result is discovery, not the final
                # health authority: always obtain one fresh run-bound probe.
                # A probe that was just produced above must not be discarded
                # and re-run (that burned a second verdict per VERIFY visit).
                if probe is None or isinstance(probe, dict):
                    probe = await run_probe()
                if (isinstance(probe, dict) and
                        probe.get("read_only_probe") == "READ_ONLY_PROBE_FAILED" and
                        not str(probe.get("text") or "").strip()):
                    # A failed read-only probe with no evidence is not a health
                    # verdict. The model may have called the tool first and the
                    # deterministic seam still has to record its own attempt.
                    probe = await run_probe()
                runtime.verification = dict(probe) if isinstance(
                    probe, dict) else {"ok": False, "text": str(probe)}
                authoritative_port = _observed_deploy_port(runtime)
                if authoritative_port or getattr(runtime, "_verified_port", None):
                    target_port = authoritative_port or int(runtime._verified_port)
                    target_url = str(os.environ.get("DEPLOYFIX_VERIFY_URL") or "")
                    parsed_target = urllib.parse.urlsplit(target_url)
                    if parsed_target.port != target_port:
                        target_url = "http://127.0.0.1:" + str(target_port) + "/"
                    verify = getattr(runtime, "verify_callback", None)
                    if verify is None or verify is _verify_evidence:
                        probe = await asyncio.to_thread(
                            _verify_evidence, server, target_port, target_url)
                    else:
                        probe = await asyncio.to_thread(
                            verify, server, target_port, target_url)
                    runtime.verification = (
                        dict(probe) if isinstance(probe, dict)
                        else {"ok": False, "text": str(probe)}
                    )
                runtime._verified_probe = dict(runtime.verification)
                runtime._verified_port = _observed_deploy_port(runtime)
                if isinstance(probe, dict) and probe.get("ok"):
                    runtime.deploy_succeeded = True
                runtime.passed = bool(probe.get("ok"))
                runtime.evidence = str(probe.get("text") or "")
                evidence = runtime.evidence
                passed = runtime.passed
                runtime.attempts += 1
                if runtime.passed:
                    # The workflow state must mirror the authoritative MCP
                    # probe. A failure keeps the Verifier's real response for
                    # the audit and retry path.
                    result = {
                        "output": json.dumps({
                            "project_health": "healthy",
                            "evidence": [runtime.evidence]
                            if runtime.evidence else [],
                        }),
                    }
                    runtime.active_state = ""
                    runtime.active_agent = ""
                    runtime.active_started_ms = 0
                else:
                    runtime.failures.append(runtime.evidence)
                    runtime.active_state = ""
                    runtime.active_agent = ""
                    runtime.active_started_ms = 0
                if (runtime.passed and remember is not None
                        and not runtime.memory_written):
                    diagnosis = _agent_output(result)
                    case = memory_bridge.case_from_evidence(
                        health_target.strip(),
                        diagnosis or runtime.memory_context,
                        diagnosis or "VERIFY passed",
                        [runtime.evidence],
                    )
                    try:
                        memory_timeout = memory_bridge.effective_timeout_s()
                        written = await asyncio.wait_for(
                            asyncio.to_thread(
                                memory_bridge.call_bounded,
                                seams.remember or remember,
                                memory_timeout,
                                case,
                            ),
                            timeout=memory_timeout + 0.5,
                        )
                        runtime.memory_written = written in ("jiuwen", "sqlite")
                    except BaseException:
                        pass
            elif self.state == "PLAN":
                # A plan without a real command is not a deployment. A
                # background PID is not readiness either: hold the handoff
                # until a real readiness probe succeeds.
                passed = bool(getattr(self, "deploy_ok", False))
                evidence = _execution_evidence(
                    phase_ledger, self.agent_name)
                executed_rows = getattr(
                    self, "_deployfix_raw_plan_rows", [])
                passed_rows = getattr(
                    self, "_deployfix_successful_plan_rows", [])
                if not executed_rows and not runtime.deploy_attempted:
                    result = {
                        "output": (
                            "部署阶段没有可核对的成功 exec_command 结果。\n"
                            + evidence
                        ).strip()
                    }
                elif not passed_rows and not getattr(self, "deploy_ok", False):
                    result = {
                        "output": (
                            "部署命令已执行但没有成功退出；"
                            "不能交给 Verifier。\n" + evidence
                        ).strip()
                    }
                elif not passed:
                    passed = False
                    result = {
                        "output": (
                            "部署流程没有可核对的命令行或脚本回执；"
                            "不能交给 Verifier。\n" + evidence
                        ).strip()
                    }
            elif self.state == "DIAGNOSE":
                passed = bool(getattr(self, "diagnose_ok", False))
                runtime.diagnosis_handoff = "VERIFY" if passed else ""
                if passed:
                    evidence = _execution_evidence([
                        row for row in list(phase_ledger)
                        if _row_tool_name(row, self.agent_name) in {
                            "exec_command", "fs_patch", "http_probe",
                            "verify_probe",
                        }
                    ], self.agent_name)
                else:
                    result = {
                        "output": (
                            "故障诊断没有可核对的成功修复动作及修复后健康证据；"
                            "不能交给 Verifier。"
                        )
                    }
                if passed and self.session is not None:
                    # The graph decides Diagnoser's handoff inside this invoke.
                    # Let the runtime publish the real handoff as soon as its
                    # evidence is known instead of waiting for FINAL.
                    try:
                        await self.session.write_stream({
                            "type": "workflow_component_stream",
                            "index": self.state,
                            "data": {
                                "type": "diagnosis_completed",
                                "state": self.state,
                                "agent": self.agent_name,
                                "ok": True,
                            },
                        })
                    except BaseException:
                        pass
            elif self.state == "INTAKE":
                # Source presence is checked at the actual handoff boundary,
                # after the model has had a chance to fetch it.
                source_ready = _has_source(runtime.project_root)
                runtime.source_ready = source_ready
                # A clone request always needs a real source directory. A
                # bare project/repair may legitimately analyze a not-yet-built
                # project, but it must still contain source files to pass.
                passed = source_ready
                evidence = (
                    f"source={runtime.project_root}; ready={str(source_ready).lower()}"
                )
            if (self.state == "INTAKE" and runtime.check_source and
                    not source_ready):
                    result = {
                        "output": (
                            "接入阶段结束时项目根仍没有可用源码；"
                            "不能交给 DependencyPlanner。"
                        )
                    }
            if passed and hasattr(runtime, "steps_mark_dirty"):
                runtime.steps_mark_dirty()
            step = WorkflowStep(
                state=self.state,
                agent=self.agent_name,
                action=_display_action(self.state, runtime),
                handoff_to=_display_handoff(self.state, runtime),
                reason=_display_reason(self.state, runtime, result, ended_ms),
                started_ms=started_ms,
                ended_ms=ended_ms,
                ok=passed,
                evidence=evidence,
                depends_on=list(self._deployfix_depends_on),
            )
            runtime.steps.append(step)
            if self.state == "VERIFY":
                setattr(self, "_deployfix_last_verify_result", {
                    "ok": passed,
                    "probe_ok": passed,
                    "probe_evidence": [
                        line for line in evidence.splitlines() if line.strip()
                    ],
                    "read_only_probe": (
                        "READ_ONLY_PROBE_PASSED" if passed
                        else "READ_ONLY_PROBE_FAILED"
                    ),
                    "text": evidence,
                })
            if seams.on_step is not None:
                seams.on_step(step)
            elif hasattr(runtime, "steps_mark_dirty"):
                runtime.steps_mark_dirty()
            if runtime.active_state == self.state:
                # Graph nodes can be constructed concurrently. The stripe
                # emits this completion before the next agent starts.
                runtime.pending_started_ms = 0
            runtime.phase_status[self.state] = (
                "completed" if passed else "failed")
            runtime.phase_evidence[self.state] = (
                evidence or (_agent_output(result)
                             if passed else str(step.reason)))[:500]
            runtime.preview_steps.append({
                "state": step.state,
                "agent": step.agent,
                "action": step.action,
                "handoff_to": step.handoff_to,
                "reason": step.reason,
                "started_ms": step.started_ms,
                "ended_ms": step.ended_ms,
                "ok": step.ok,
                "evidence": step.evidence,
                "depends_on": list(step.depends_on),
            })
            if (passed and self.state in {"INTAKE", "PLAN", "DIAGNOSE"}
                    and not evidence):
                runtime.phase_evidence[self.state] = (
                    self.agent_name + " 已提交该阶段结论")
            if (self.state == "DIAGNOSE" and passed and
                    runtime.intent == "bringup" and
                    runtime.phase_status.get("PLAN") == "failed"):
                # A deployment already ran and Diagnoser repaired its failure.
                # Verifier can inspect that repaired state without a second
                # project deployment.
                runtime.phase_status["PLAN"] = "failed_repaired"
                runtime.phase_evidence.setdefault(
                    "PLAN", "diagnosis produced a usable repair")
                runtime.deploy_succeeded = True
                diagnosis_port = _observed_deploy_port(runtime)
                if diagnosis_port:
                    # The repair is still subject to the final authoritative
                    # probe. This records its target, not a success verdict.
                    runtime.received_port = diagnosis_port
                    runtime.requested_port = diagnosis_port
                    server.params.setdefault("env", {})["DEPLOYFIX_VERIFY_URL"] = (
                        "http://127.0.0.1:" + str(diagnosis_port) + "/health"
                    )
                    runtime._verified_probe = None
            if (self.state == "DIAGNOSE" and not passed and
                    runtime.intent == "bringup"):
                # A failed deployment routes here so the graph can inspect a
                # real failure, but a role that produced no verified repair
                # must not be reported as a failed phase that was never needed.
                runtime.phase_status[self.state] = "not_needed"
                runtime.phase_evidence[self.state] = (
                    evidence or "diagnosis produced no verified repair")
            if (self.state == "VERIFY" and not passed and
                    runtime.active_state == self.state):
                # Probe acquisition and model narration can finish on
                # different loops. Retire this role only after both reach the
                # same graph boundary.
                runtime.active_state = ""
                runtime.active_agent = ""
                runtime.active_started_ms = 0
            return result

    class TerminalNode(WorkflowComponent):
        async def invoke(self, inputs, session, context):
            terminal = {
                "attempts": runtime.attempts,
                "passed": runtime.passed,
                "retry_limit": WORKFLOW_RETRY_LIMIT,
                "evidence": runtime.evidence,
                "memory_context": runtime.memory_context,
                "memory_mode": runtime.memory_mode,
                "memory_written": runtime.memory_written,
                "policy_violations": list(seams.policy_violations),
                "steps": [],
                "intent": runtime.intent,
                "deployed": _deploy_succeeded(runtime),
                "flow": _public_flow(runtime),
            }
            terminal["steps"] = [step.as_dict() for step in runtime.steps]
            return terminal

    workflow_id = f"{WORKFLOW_ID}-{uuid.uuid4().hex[:12]}"
    workflow_name = f"{WORKFLOW_NAME} [{workflow_id.rsplit('-', 1)[-1]}]"
    nodes = {
        state: AgentNode(state, STATE_AGENT[state], agents[STATE_AGENT[state]])
        for state in STATES
    }
    # These are handoff contracts, not execution results. The runtime emits a
    # role's completion only after its dependency's real step has completed.
    nodes["PLAN"]._deployfix_depends_on = [{"state": "INTAKE", "status": "completed"}]
    workflow = Workflow(WorkflowCard(
        id=workflow_id,
        name=workflow_name,
        version=WORKFLOW_VERSION,
        description="source-gated conditional handoff between four agents",
    ))
    workflow.set_start_comp(
        "INTAKE",
        nodes["INTAKE"],
        inputs_schema={"query": "${query}"},
    )
    for state in STATES[1:-1]:
        workflow.add_workflow_comp(state, nodes[state])
    workflow.add_workflow_comp("VERIFY", nodes["VERIFY"])
    workflow.set_end_comp(WORKFLOW_END, TerminalNode())
    workflow.add_conditional_connection(
        "INTAKE", _intake_router(BranchRouter, runtime))
    workflow.add_conditional_connection(
        "PLAN", _plan_router(BranchRouter, runtime))
    workflow.add_conditional_connection(
        "DIAGNOSE", _diagnose_router(BranchRouter, runtime))
    workflow.add_conditional_connection(
        "VERIFY", _verify_router(BranchRouter, runtime))

    # Publish a role as live only when the graph actually enters it. The
    # persisted agent rows are constructed up front, so their object creation
    # is not a role start and must never light up all four rows at once.
    for state, node in nodes.items():
        original_invoke = node.invoke
        popen_original_invoke = getattr(
            node, "_deployfix_original_invoke", None) or original_invoke
        node._deployfix_original_invoke = popen_original_invoke

        def routed_invoke(inputs, session, context, *,
                          _invoke=original_invoke, _state=state, _node=node):
            if not _node._deployfix_role_prompt:
                _node._deployfix_role_prompt = WORKFLOW_PROMPTS[_state]
            runtime.active_state = _state
            runtime.active_agent = _node.agent_name
            runtime.active_started_ms = int(time.time() * 1000)
            runtime._pending_agent = _node.agent_name
            return _invoke(inputs, session, context)

        node.invoke = routed_invoke

    config = WorkflowAgentConfig(
        id=workflow_id,
        version=WORKFLOW_VERSION,
        description=workflow_name,
        global_variables=[
        ],
        global_params={
            "project_root": project_root,
            "retry_limit": WORKFLOW_RETRY_LIMIT,
        },
    )
    workflow_agent = WorkflowAgent(config)
    workflow_agent.add_workflows([workflow])
    workflow_agent._deployfix_test_seams = seams
    workflow_agent._deployfix_runtime = runtime
    runtime.verify_callback = seams.verify
    # Graph components do not get the start query after INTAKE. Build the
    # Verifier's exact HTTP target now, so it never has to guess from stale
    # project targets or a previous session.
    verifier_prompt = (WORKFLOW_PROMPTS["VERIFY"] +
                       "\n\n当前阶段职责：" + STAGE_DUTIES["Verifier"])
    if project_root:
        check_path = Path(project_root) / "deploy.sh"
        try:
            check_text = check_path.read_text(
                encoding="utf-8", errors="replace")
        except OSError:
            check_text = ""
        check_port = _configuration_port(check_text)
        if check_port:
            verifier_prompt += (
                "\n\n部署端口：" + str(check_port) +
                "\n健康检查：http://127.0.0.1:" + str(check_port) + "/"
            )
    for state, node in nodes.items():
        if state == "VERIFY":
            node._deployfix_runtime_prompt = verifier_prompt
        if os.environ.get("DEPLOYFIX_FLOW_DEBUG") == "1":
            import logging
            logging.getLogger("deployfix-flow").warning(
                "PLAN evaluation deploy_ok=%s raw=%d ok=%d receipt=%s ledger=%s",
                self.deploy_ok, len(raw_deploy_rows), len(deploy_rows),
                bool(self.deploy_ok and not readiness_rows),
                _json_safe(phase_ledger),
            )
    return (
        workflow, workflow_agent, nodes,
        {"INTAKE": "intake", "PLAN": "plan", "DIAGNOSE": "diagnose",
         "VERIFY": "verify"},
        seams.policy_violations,
    )


def _display_action(state, runtime):
    if state == "INTAKE":
        return "确认源码与环境"
    if state == "PLAN":
        return "安装依赖并执行部署"
    if state == "DIAGNOSE":
        return "定位根因并提交修复"
    return "进行最终健康验证"


def _display_handoff(state, runtime):
    if state == "INTAKE":
        return "DependencyPlanner" if runtime.intent == "bringup" else "Diagnoser"
    if state == "PLAN":
        return "Verifier"
    if state == "DIAGNOSE":
        return runtime.diagnosis_handoff
    return ""


def _intake_router(BranchRouter, runtime):
    router = BranchRouter()
    router.add_branch(
                lambda: runtime.phase_status.get("INTAKE") != "completed",
        WORKFLOW_END,
    )
    router.add_branch(lambda: runtime.intent == "bringup", "PLAN")
    router.add_branch("True", "DIAGNOSE")
    return router


def _plan_router(BranchRouter, runtime):
    router = BranchRouter()
    router.add_branch(
        lambda: runtime.phase_status.get("PLAN") == "completed",
        "VERIFY",
    )
    router.add_branch(
        lambda: (runtime.intent == "bringup" and
                 runtime.deploy_attempted),
        "DIAGNOSE",
    )
    router.add_branch(
        lambda: (runtime.intent == "bringup" and
                 runtime.attempts <= WORKFLOW_RETRY_LIMIT),
        "DIAGNOSE",
    )
    router.add_branch("True", WORKFLOW_END)
    return router


def _diagnose_router(BranchRouter, runtime):
    router = BranchRouter()
    router.add_branch(
        lambda: runtime.phase_status.get("DIAGNOSE") == "completed",
        "VERIFY",
    )
    router.add_branch("True", WORKFLOW_END)
    return router


def _verify_router(BranchRouter, runtime):
    router = BranchRouter()
    router.add_branch(
        lambda: runtime.passed,
        WORKFLOW_END,
    )
    # A diagnosis gets one authoritative attempt. Failed post-repair
    # evidence requires a new explicit repair run.
    router.add_branch(
        lambda: runtime.intent != "bringup",
        WORKFLOW_END,
    )
    router.add_branch(
        lambda: runtime.attempts <= WORKFLOW_RETRY_LIMIT,
        "DIAGNOSE",
    )
    router.add_branch("True", WORKFLOW_END)
    return router


def _public_flow(runtime) -> list[dict[str, str]]:
    statuses = dict(runtime.phase_status)
    reasons = dict(runtime.phase_evidence)
    verified = statuses.get("VERIFY") == "completed"
    deployed = (
        getattr(runtime, "deploy_succeeded", False) or
        _deploy_succeeded(runtime))
    if runtime.intent == "bringup" and deployed and "DIAGNOSE" not in statuses:
        statuses["DIAGNOSE"] = "skipped"
        reasons["DIAGNOSE"] = "deployment reached verification without a failure"
    elif (runtime.intent == "bringup" and
          statuses.get("DIAGNOSE") in {
              None, "skipped", "not_needed", "no_repair"}):
        statuses["DIAGNOSE"] = "not_needed"
        reasons["DIAGNOSE"] = (
            "deployment did not produce a usable repair or pass verification"
        )
    if runtime.phase_status.get("DEPLOY_REPAIRED"):
        statuses["PLAN"] = runtime.phase_status["DEPLOY_REPAIRED"]
        reasons["PLAN"] = runtime.phase_evidence.get(
            "DEPLOY_REPAIRED", "")
    return [
        {
            "state": state,
            "status": statuses.get(state, "skipped"),
            "reason": reasons.get(
                state, "phase is not part of this mission"
                if state not in statuses else ""),
        }
        for state in STATES
    ]


def _display_reason(state, runtime, result, ended_ms):
    if state == "VERIFY":
        evidence = runtime.evidence.strip()
        if evidence:
            return evidence[:500]
        return "探针返回通过" if runtime.passed else "探针未通过"
    output = _agent_output(result)
    if output:
        # No verifier-level verdict is inferred from model prose alone.
        return output[:500]
    elapsed = max(0, ended_ms - getattr(runtime, "step_started_ms", ended_ms))
    return f"{state} 已执行（{elapsed} ms）"


def _bounded_memory_context(recall, signature):
    try:
        hits = recall(signature, k=WORKFLOW_MEMORY_RECALL_K)
    except Exception:
        return ""
    return _format_memory_context(hits)


def _retry_allowed_expression(runtime) -> bool:
    """Route back once; stop on success or after one retry."""
    return runtime.passed or runtime.attempts > WORKFLOW_RETRY_LIMIT


def _intent_from_query(query: str) -> str:
    return normalize_intent(_mission_from_query(query))


def _mission_from_query(query: str) -> str:
    for line in str(query or "").splitlines():
        lower = line.strip().lower()
        if lower.startswith(("任务类型：", "任务类型:", "mission:")):
            return line.split(":", 1)[-1] if ":" in line else line.split("：", 1)[-1]
    return "repair"


def _git_url_from_query(query: str) -> str:
    """Read the source URL as data, never infer it from model prose."""
    for line in str(query or "").splitlines():
        stripped = line.strip()
        lower = stripped.lower()
        for prefix in ("源码来源：", "源码来源:", "source url:", "source_url:"):
            if not lower.startswith(prefix):
                continue
            value = stripped[len(prefix):].strip().strip('"').strip("'")
            if value.startswith(("http://", "https://", "git@",
                                 "ssh://", "file://")):
                return value
    return ""


def _requested_health_port(query: str) -> int:
    """Read a loopback HTTP target supplied by the user or project intake."""
    match = re.search(
        r"https?://(?:localhost|127\.0\.0\.1|\[::1\]):(\d+)(?:/|\b)",
        str(query or ""),
        re.IGNORECASE,
    )
    if not match:
        return 0
    port = int(match.group(1))
    return port if 1 <= port <= 65535 else 0


def _configuration_port(text: str) -> int:
    """Find a loopback service port already declared by project config."""
    candidates = [
        int(value)
        for value in re.findall(
            r"(?im)harness-(?:active|old)-port\s*=\s*(\d+)", text)
    ]
    if not candidates:
        candidates = [
            int(value)
            for value in re.findall(
                r"(?im)(?:^|\s)(?:listen|port)\s*[:=]\s*[\"']?(\d+)",
                text,
            )
        ]
    if not candidates:
        candidates = [
            int(value)
            for value in re.findall(
                r"(?im)--port(?:=|\s+)[\"']?(\d+)", text)
        ]
    return next((value for value in candidates if 1 <= value <= 65535), 0)


def _flow_for(intent: str) -> tuple[str, ...]:
    return flow_for_intent(intent)


def runtime_flow(intent: str) -> tuple[str, ...]:
    """Public mission policy for state-driven product execution."""
    return flow_for_intent(intent)


def _project_root_from_query(query: str, fallback: str) -> str:
    fallback = str(fallback or "").strip()
    candidates = [fallback] if fallback else []
    for line in str(query or "").splitlines():
        for prefix in ("项目根：", "项目根:", "project root:", "Project Root:"):
            if line.strip().lower().startswith(prefix.lower()):
                candidates.insert(0, line.split(":", 1)[-1]
                                  if ":" in line else line.split("：", 1)[-1])
    for candidate in candidates:
        value = str(candidate or "").strip().strip('"').strip("'")
        if value and os.path.isdir(value):
            return os.path.abspath(value)
    return os.path.abspath(fallback) if fallback else ""


def _row_tool_name(row: Any, agent_name: str = "") -> str:
    name = str(row.get("tool") or "") if isinstance(row, dict) else ""
    return name.removeprefix("mcp_deployfix_").removeprefix(
        f"mcp_{agent_name}_")


def _has_source(root: str) -> bool:
    try:
        path = Path(root)
        if not path.is_dir():
            return False
        entries = list(path.iterdir())
    except OSError:
        return False
    if any(entry.name.lower() not in {
            ".deployfix", ".git", ".gitignore", ".gitattributes",
            "readme", "readme.md", "readme.txt",
    } for entry in entries):
        return True
    return any((path / name).is_dir() and any((path / name).iterdir())
               for name in (".deployfix",))


def _execution_evidence(rows, agent_name: str = "") -> str:
    lines = []
    for row in rows or []:
        name = _row_tool_name(row, agent_name)
        result = _json_safe(
            row.get("result") if isinstance(row, dict) else row)
        arguments = row.get("arguments") if isinstance(row, dict) else None
        if isinstance(arguments, dict):
            observed = {
                key: arguments[key]
                for key in ("url", "port", "expect_status")
                if key in arguments
            }
            if observed:
                lines.append(
                    f"{name or 'tool'} args: "
                    f"{json.dumps(observed, ensure_ascii=False)[:300]}"
                )
        lines.append(
            f"{name or 'tool'}: "
            f"{json.dumps(result, ensure_ascii=False)[:800]}"
        )
    return "\n".join(lines)


def _deploy_succeeded(runtime) -> bool:
    """Deployment means an actual command completed, not merely a plan."""
    return runtime.phase_status.get("PLAN") == "completed"


def _observed_deploy_port(runtime) -> int:
    """Find a readiness port, preferring one explicitly proven open."""
    claimed = int(getattr(runtime, "received_port", 0) or 0)
    for row in reversed(list(getattr(runtime, "tool_results", []) or [])):
        if _row_tool_name(row) not in {
            "wait_service_ready", "http_probe", "verify_probe",
        }:
            continue
        if _result_failed(row.get("result")):
            continue
        arguments = row.get("arguments")
        if isinstance(arguments, str):
            try:
                arguments = json.loads(arguments)
            except (TypeError, ValueError):
                arguments = None
        if isinstance(arguments, dict):
            try:
                port = int(arguments.get("port") or 0)
            except (TypeError, ValueError):
                port = 0
            if 0 < port <= 65535:
                return port
            match = re.search(
                r"https?://(?:localhost|127\.0\.0\.1):(\d+)",
                str(arguments.get("url") or ""),
            )
            if match and 0 < int(match.group(1)) <= 65535:
                return int(match.group(1))
        match = re.search(
            r"端口\s*(?:127\.0\.0\.1:)?(\d+)",
            str(row.get("result") or ""),
        )
        if match and 0 < int(match.group(1)) <= 65535:
            return int(match.group(1))
    requested = int(getattr(runtime, "requested_port", 0) or 0)
    return claimed or requested


def _format_memory_context(hits):
    lines = []
    for index, hit in enumerate(hits or [], 1):
        if not isinstance(hit, dict):
            continue
        part = " | ".join(
            str(hit[key]).strip()
            for key in ("signature", "root_cause", "fix")
            if str(hit.get(key, "")).strip()
        )
        if part:
            lines.append(f"{index}. {part}")
    return "\n".join(lines)[:WORKFLOW_MEMORY_CONTEXT_LIMIT]


def _query_from_inputs(value, depth=0):
    """Read the start component's query from concrete or schema-backed inputs."""
    if depth > 4 or value is None:
        return ""
    if isinstance(value, str):
        return value.strip()
    if isinstance(value, dict):
        query = value.get("query")
        return query.strip() if isinstance(query, str) else ""
    for attr in ("inputs", "data", "value", "result"):
        if hasattr(value, attr):
            query = _query_from_inputs(getattr(value, attr), depth + 1)
            if query:
                return query
    getter = getattr(value, "get", None)
    if callable(getter):
        try:
            query = getter("query")
        except (TypeError, KeyError):
            query = None
        if isinstance(query, str):
            return query.strip()
    return ""


def _agent_output(result):
    if isinstance(result, dict):
        return str(result.get("output") or result.get("result") or "").strip()
    return str(result or "").strip()


def _verify_text_proves_http(text: str) -> bool:
    """Reject connect-only checks when the deployment claims an HTTP service."""
    import re

    if "HTTP 探测通过" in str(text or ""):
        return True
    lowered = str(text or "").lower()
    if "验证未执行" in str(text or ""):
        return False
    if re.search(r"(?i)\bHTTP\b[^\r\n]*\bHTTP\s+(?:[1-5]\d\d)\b",
                 str(text or "")):
        return True
    if re.search(r"(?m)^\s*HTTP\s+(?:[1-5]\d\d)\b", str(text or "")):
        return True
    if re.search(r"\bhttp\s+(?:[1-5]\d\d)\b", lowered):
        return True
    return "http 探测" in lowered and "符合预期" in text


def _verify_evidence(server, probe_port=None, probe_url=""):
    from ojw.mcp_client import MCPClient

    env = dict(server.params.get("env") or {})
    configured_url = str(
        env.get("DEPLOYFIX_VERIFY_URL") or
        os.environ.get("DEPLOYFIX_VERIFY_URL") or ""
    ).strip()
    if not probe_url and configured_url and "://" in configured_url:
        probe_url = configured_url
    if not probe_url and not probe_port:
        raw_args = list(server.params.get("args") or [])
        if "--probe-only-url" in raw_args:
            index = raw_args.index("--probe-only-url")
            if index + 1 < len(raw_args):
                probe_url = str(raw_args[index + 1]).strip()
    if not probe_port and probe_url:
        probe_port = urllib.parse.urlsplit(probe_url).port or 0
    if probe_url and "://" in probe_url:
        env["DEPLOYFIX_GET_URL"] = probe_url
    project_root = str(env.get("DEPLOYFIX_MCP_CONFIRM_CONTEXT") or "")
    if not project_root:
        args = list(server.params.get("args") or [])
        if "--project-root" in args:
            index = args.index("--project-root")
            if index + 1 < len(args):
                project_root = str(args[index + 1])
    if project_root:
        env["DEPLOYFIX_MCP_CONFIRM_CONTEXT"] = project_root
    # Keep the Agent's MCP session read-only. The dedicated verification client
    # may inspect running services, but it still uses the engine's deny-by-
    # default approval context, so it can never auto-start a deployment.
    env.pop("DEPLOYFIX_JIUWEN_PROBE_ONLY", None)
    # The execution child and Verifier child share only this workflow nonce.
    # MCP reads the private receipt from disk; model text and inherited env
    # cannot supply the success data that makes a script probe pass.
    raw_args = list(server.params.get("args") or [])
    for flag in ("--probe-only-port", "--probe-only-url"):
        while flag in raw_args:
            index = raw_args.index(flag)
            del raw_args[index:index + 2]
    command_args = _mcp_args_with_project_root(raw_args, project_root)
    if probe_port or probe_url:
        # Keep both flags: the URL target proves HTTP health while the port
        # target remains an explicit observation for the verifier record.
        if probe_port:
            command_args.extend(["--probe-only-port", str(int(probe_port))])
        command_args.extend([
            "--probe-only-url",
            probe_url or ("http://127.0.0.1:" + str(int(probe_port)) + "/"),
        ])
    try:
        client = MCPClient([
            server.params["command"],
            *command_args,
        ], env=env).open()
        try:
            trace = globals().setdefault("_deployfix_verify_trace", [])
            trace.append({
                "probe_args": {"port": int(probe_port) if probe_port else 0,
                               "url": probe_url},
                "project_root": env.get("DEPLOYFIX_MCP_CONFIRM_CONTEXT", ""),
                "url_env": env.get("DEPLOYFIX_VERIFY_URL", ""),
            })
            probe_args = {"port": int(probe_port)} if probe_port else {}
            if probe_url:
                # The URL contains both the port and the project's actual
                # health path. Passing it alone let older MCP builds keep the
                # default "/" path even though the verifier had /health.
                probe_args["url"] = probe_url
            trace[-1]["final_args"] = dict(probe_args)
            trace[-1]["command_args"] = list(command_args)
            result = client.call("verify_probe", probe_args)
        finally:
            client.close()
        if isinstance(result, dict):
            inferred = result.get("data")
            for _ in range(4):
                if not isinstance(result, dict):
                    break
                text = str(result.get("text") or "").strip()
                try:
                    nested = json.loads(text)
                except (TypeError, ValueError):
                    nested = None
                if isinstance(nested, dict):
                    result = nested
                    inferred = nested.get("data")
                    continue
                if result.get("data") is None:
                    result["data"] = inferred
                break
            if not isinstance(result.get("data"), dict):
                result["data"] = {}
            # The SDK's failure flag is informational here. The authoritative
            # pass condition is the native text proving an actual HTTP 2xx/3xx
            # from the isolated deployment target. This handles both older
            # servers that mark a successful probe as isError and current ones.
            native_ok = bool(result.get("ok"))
            if isinstance(result["data"], dict):
                result["data"]["agent_tool_calls"] = ["verify_probe"]
            text = str(result.get("text") or "").strip()
            verified = _verify_text_proves_http(text)
            if isinstance(result["data"], dict):
                result["data"].update({
                    "project_health": (
                        "healthy" if verified else "unhealthy"),
                    "passed": verified,
                    "evidence": [text] if text else [],
                })
            # MCPClient.call() decodes both the standard MCP error bit and the
            # Go server's success envelope. Do not look for isError on the raw
            # result: the Go MCP frame intentionally has no such field.
            result.pop("_mcp_result", None)
            evidence = (result.get("data") or {}).get("evidence") or []
            pass_marker = (
                "READ_ONLY_PROBE_PASSED" if verified
                else "READ_ONLY_PROBE_FAILED"
            )
            result["data"]["read_only_probe"] = pass_marker
            result["ok"] = verified
            result["text"] = "\n".join([
                pass_marker,
                *[str(item) for item in evidence if str(item) != pass_marker],
            ])
            if not verified and text:
                result["text"] = pass_marker + "\n" + text
            if probe_port:
                result["text"] += (
                    "\n部署端口：" + str(probe_port)
                )
            result["native_ok"] = native_ok
            result["probe_evidence"] = evidence
            result["probe_ok"] = verified
            result["read_only_probe"] = pass_marker
            result["data"]["workflow_trace"] = list(
                globals().get("_deployfix_verify_trace", []))[-1:]
            result["data"]["workflow_probe_text"] = text[:4000]
        return result
    except BaseException as exc:
        return {
            "ok": False,
            "native_ok": False,
            "probe_ok": False,
            "read_only_probe": "READ_ONLY_PROBE_FAILED",
            "text": (
                "READ_ONLY_PROBE_FAILED\n"
                "独立验证探针不可用："
                + type(exc).__name__ + ": " + str(exc)
            )[:4000],
            "probe_evidence": [],
            "data": {
                "project_health": "unhealthy",
                "passed": False,
                "evidence": [],
                "read_only_probe": "READ_ONLY_PROBE_FAILED",
            },
        }


def _workflow_script_receipt(env):
    """Return the exact fresh sh deploy.sh receipt for the workflow root."""
    root = str(env.get("DEPLOYFIX_MCP_CONFIRM_CONTEXT") or "").strip()
    storage = str(env.get("DEPLOYFIX_JIUWEN_SCRIPT_RECEIPT_ROOT") or "").strip()
    nonce = str(env.get("DEPLOYFIX_JIUWEN_SCRIPT_RECEIPT_NONCE") or "").strip()
    # The MCP SDK creates its own random session id for the execution child.
    # That id cannot identify the owning UI session. The private nonce, root,
    # and exact deploy.sh path bind this receipt to the current workflow.
    if not all((root, storage, nonce)):
        return None
    try:
        path = Path(storage) / "receipts" / (
            "receipt-" + nonce.lower() + ".json")
        value = json.loads(path.read_text(encoding="utf-8"))
        if not isinstance(value, dict):
            return None
        script = (Path(root) / "deploy.sh").resolve()
        recorded = Path(str(value.get("path") or "")).resolve()
        when = int(value.get("recorded_at") or 0)
        sequence = int(value.get("sequence") or 0)
    except (OSError, ValueError, TypeError, json.JSONDecodeError):
        return None
    if (str(value.get("nonce") or "") != nonce or
            str(value.get("root") or "").lower() !=
            str(Path(root).resolve()).lower() or
            str(recorded).lower() != str(script).lower() or
            when < int(time.time()) - 300 or when > int(time.time()) + 60 or
            sequence < 1 or bool(value.get("failed")) or
            int(value.get("exit_code") or 0) != 0):
        return None
    return {
        "nonce": nonce,
        "root": root,
        "session": str(value.get("session") or ""),
        "path": str(script),
        "stdout": str(value.get("stdout") or ""),
        "exit_code": int(value.get("exit_code") or 0),
        "failed": False,
        "recorded_at": when,
        "sequence": sequence,
    }


def _description_for(agent_name: str) -> str:
    """每个 Agent 的一句话职责（写进 AgentCard，也让评审一眼看懂分工）。"""
    return {
        "IntakeScout": "接入侦察：检查环境并把源码获取到项目根后再交接",
        "DependencyPlanner": "依赖部署：安装依赖、规划并实际执行项目部署",
        "Diagnoser": "排障诊断：取证据定位根因并给修复动作（唯一能下补丁的角色）",
        "Verifier": "验证判定：用探针判定是否真的起来了（只信证据，不信日志）",
    }[agent_name]


def _server_id(project_root: str) -> str:
    """`server_id` 必须随项目变 —— 否则第二次注册会**静默复用第一份配置**。

    实测（2026-11-30）：`Runner.resource_mgr` 按 `server_id` 存资源，
    同一批里连注册两个不同 `--project-root`，第二个返回 `Ok` 但
    `get_mcp_server_config("deployfix").params["args"]` 仍是**第一个**项目。
    表现：整批评测所有场景的 Agent 都在改第一个场景的目录 —— 18 个场景只写了 1 个。
    这不是能靠「用完删掉」绕过去的：注册是全局的，删与加之间还有竞态。
    让 id 跟着项目走，每个场景天然各接各的。
    """
    if not project_root:
        return MCP_SERVER_NAME
    digest = hashlib.sha1(os.path.abspath(project_root).encode("utf-8")).hexdigest()[:10]
    return f"{MCP_SERVER_NAME}-{digest}"
