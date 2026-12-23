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
import os
import tomllib
import uuid
from contextlib import contextmanager
from dataclasses import dataclass, field
from pathlib import Path
from typing import Any

from ojw import jiuwen_available
from ojw import memory_backend, memory_bridge
from ojw.agents.allowlist import ALLOWLISTS
import time

from ojw.agents.orchestrator import STATE_AGENT, STATES, Step

#: 四个专职 Agent 的名字（顺序 = 编排顺序，与 spec §3 表逐字一致）。
AGENT_NAMES: tuple[str, ...] = tuple(STATE_AGENT[state] for state in STATES)

#: MCP Server 在 openJiuwen 侧的名字（与 `deployfix-mcp` 二进制同名，便于对账）。
MCP_SERVER_NAME = "deployfix"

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
WORKFLOW_PROMPTS = {
    "INTAKE": "你是接入侦察。用 list_dir 看一眼当前项目根，判断项目形态与关键文件。只读。",
    "PLAN": "你是依赖编排。给出启动顺序与需要先满足的前置条件。只读。",
    "DIAGNOSE": "你是排障诊断，唯一能改文件的角色。取证后做最小修复，并用一句话说明。",
    "DIAGNOSE_RETRY": "验证未通过。重新取证，找出真正原因并做最小修复，不要重复上次改法。",
    "VERIFY": "你是验证判定。调用 verify_probe，返回 passed 真值与你依据的证据。",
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
    test_verify: Any = None
    test_run_agent: Any = None

    def _activate_project(self) -> None:
        """Ensure this graph instance's MCP server owns its allowlist."""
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

    async def run(self, inputs: dict[str, Any], **kwargs: Any) -> Any:
        """Run this workflow instance with an isolated openJiuwen session."""
        if kwargs:
            raise TypeError("Assembled.run does not accept extra invocation options")
        self._activate_project()
        self.workflow_agent._deployfix_runtime.reset()
        seams = self.workflow_agent._deployfix_test_seams
        seams.configure(
            run_agent=self.test_run_agent,
            verify=self.test_verify,
        )
        seams.recall = self.memory_recall
        seams.remember = self.memory_remember
        conversation_id = uuid.uuid4().hex
        self.workflow_agent._deployfix_runtime.run_id = conversation_id
        raw = await self.workflow_agent.invoke(
            {**inputs, "conversation_id": conversation_id},
            session=None,
        )
        workflow_output = raw
        if isinstance(raw, dict) and "output" in raw:
            workflow_output = raw["output"]
        workflow_state = getattr(workflow_output, "result", workflow_output)
        self.last_state = workflow_state
        if isinstance(workflow_state, dict):
            workflow_state.setdefault("steps", _recorded_steps(self))
        self.last_memory_context = ""
        self.last_memory_written = False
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
    "DEPLOYFIX_JIUWEN_MCP_WRITE",
    "DEPLOYFIX_JIUWEN_AGENTS",
    "DEPLOYFIX_JIUWEN_SANDBOX",
    "DEPLOYFIX_JIUWEN_MEMORY",
    "DEPLOYFIX_LLM_ALLOW_NETWORK",
    "DEPLOYFIX_AGENT_ALLOW_WRITE",
    "DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS",
    "DEPLOYFIX_VERIFY_ALLOW_NETWORK",
    "DEPLOYFIX_TOOLS_ALLOW_NETWORK",
    "DEPLOYFIX_DEPS_ALLOW_WRITE",
    "DEPLOYFIX_EVAL_ALLOW_WRITE",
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
           if key.startswith("DEPLOYFIX_") and value}
    for key in GATE_KEYS:
        value = (getenv(key) or "").strip()
        if value:
            env[key] = value
        else:
            env.pop(key, None)
    for key in ("PATH", "SYSTEMROOT"):
        value = getenv(key) or ""
        if value:
            env[key] = value
    return env


def model_config(getenv=os.environ.get) -> Any:
    """造一个**已填好 model_client_config** 的 ReActAgentConfig。

    为什么单独一个函数：`configure_model_client` 是唯一会填
    `model_client_config` 的入口，只赋属性不调它 ⇒ 首次推理直接 ValueError。
    把它收在这里，四个 Agent 就不会漏掉任何一个。
    """
    from openjiuwen.core.single_agent import ReActAgentConfig

    config = ReActAgentConfig(max_iterations=6, on_max_iterations="final_answer")
    model = resolve_model_settings(None, getenv)
    config.configure_model_client(
        provider=model["provider"],
        api_key=model["api_key"],
        api_base=model["api_base"],
        model_name=model["model"],
    )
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
            base_url = str(row.get("base_url") or "")
            if ("ollama" in base_url.lower() or "11434" in base_url or
                    "localhost" in base_url.lower() or "127.0.0.1" in base_url):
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


def _register_tool_ledger(agent: Any, calls: list[str]) -> None:
    """Capture tools through openJiuwen's synchronous callback registry."""
    from openjiuwen.core.single_agent.rail.base import AgentCallbackEvent

    def snapshot_tool_call(ctx) -> None:
        inputs = getattr(ctx, "inputs", None)
        name = str(getattr(inputs, "tool_name", "") or "")
        if not name and isinstance(inputs, dict):
            name = str(inputs.get("tool_name") or "")
        if name:
            calls.append(name)

    events = (
        AgentCallbackEvent.BEFORE_TOOL_CALL,
        AgentCallbackEvent.AFTER_TOOL_CALL,
    )
    async def async_snapshot_tool_call(ctx) -> None:
        snapshot_tool_call(ctx)

    from openjiuwen.core.runner import Runner

    manager = getattr(agent, "_agent_callback_manager", None)
    event_name = getattr(manager, "_get_agent_event", None)
    if not callable(event_name):
        raise AssemblyUnavailable(
            "installed openJiuwen lacks the Agent callback registry"
        )
    for event in events:
        Runner.callback_framework.register_sync(
            event_name(event),
            async_snapshot_tool_call,
            priority=100,
        )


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
        for agent in agents.values():
            _register_tool_ledger(agent, agent._deployfix_tool_calls)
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


def _build_workflow_agent(agents, server, project_root, recall=None, remember=None):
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
            self.recall = memory_bridge.recall
            self.remember = memory_bridge.remember
            self.trace = []
            self.policy_violations = []
            self.on_step = None

        def configure(self, *, run_agent=None, verify=None):
            self.run_agent = run_agent
            self.verify = verify or _verify_evidence
            self.trace = []
            self.policy_violations = []
            self.on_step = None

    seams = WorkflowSeams()

    class WorkflowRuntime:
        def __init__(self):
            self.reset()

        def reset(self):
            self.run_id = getattr(self, "run_id", "")
            self.query = ""
            self.attempts = 0
            self.failures = []
            self.passed = False
            self.evidence = ""
            self.memory_context = ""
            self.memory_mode = "unknown"
            self.memory_written = False
            self.steps = []
            self.step_started_ms = 0

        def route_after_verify(self):
            return WORKFLOW_END if self.passed else "DIAGNOSE"

    runtime = WorkflowRuntime()

    class AgentNode(WorkflowComponent):
        def __init__(self, state, agent_name, agent):
            self.state = state
            self.agent_name = agent_name
            self.agent = agent

        async def invoke(self, inputs, session, context):
            import asyncio
            from openjiuwen.core.runner import Runner

            started_ms = int(time.time() * 1000)
            runtime.step_started_ms = started_ms
            call_agent = seams.run_agent or Runner.run_agent
            if self.state == "INTAKE":
                runtime.query = _query_from_inputs(inputs)
                if not runtime.query:
                    raise ValueError("workflow input must contain a non-empty query")
            initial = runtime.query
            prompt_key = self.state
            if self.state == "DIAGNOSE" and runtime.attempts:
                prompt_key = "DIAGNOSE_RETRY"
            query = f"{WORKFLOW_PROMPTS[prompt_key]}\n\n任务：{initial}"
            if self.state == "DIAGNOSE" and recall is not None:
                try:
                    memory_hits = await asyncio.wait_for(
                        asyncio.to_thread(
                            memory_bridge.call_bounded,
                            seams.recall or recall,
                            memory_bridge.DEFAULT_TIMEOUT_S,
                            initial,
                            k=WORKFLOW_MEMORY_RECALL_K,
                        ),
                        timeout=memory_bridge.DEFAULT_TIMEOUT_S + 0.5,
                    )
                except BaseException:
                    memory_hits = []
                memory_context = _format_memory_context(memory_hits)
                runtime.memory_context = memory_context
                runtime.memory_mode = memory_bridge.last_mode()
                if memory_context:
                    query += "\n\n历史案例：\n" + memory_context
            outcome = call_agent(self.agent, {"query": query})
            result = await outcome if asyncio.iscoroutine(outcome) else outcome
            ended_ms = int(time.time() * 1000)
            for violation in _tool_ledger_violations(
                getattr(self.agent, "_deployfix_tool_calls", []),
                self.agent_name,
            ):
                if violation not in seams.policy_violations:
                    seams.policy_violations.append(violation)
            if self.state == "VERIFY":
                async def run_probe():
                    result = await asyncio.to_thread(seams.verify, server)
                    return await result if asyncio.iscoroutine(result) else result

                probe = await run_probe()
                runtime.passed = bool(probe.get("ok"))
                runtime.evidence = str(probe.get("text") or "")
                runtime.attempts += 1
                if not runtime.passed:
                    runtime.failures.append(runtime.evidence)
                if (runtime.passed and remember is not None
                        and not runtime.memory_written):
                    diagnosis = _agent_output(result)
                    case = memory_bridge.case_from_evidence(
                        initial,
                        diagnosis or runtime.memory_context,
                        diagnosis or "VERIFY passed",
                        [runtime.evidence],
                    )
                    try:
                        written = await asyncio.wait_for(
                            asyncio.to_thread(
                                memory_bridge.call_bounded,
                                seams.remember or remember,
                                memory_bridge.DEFAULT_TIMEOUT_S,
                                case,
                            ),
                            timeout=memory_bridge.DEFAULT_TIMEOUT_S + 0.5,
                        )
                        runtime.memory_written = written in ("jiuwen", "sqlite")
                    except BaseException:
                        pass
            if seams.on_step is not None:
                step = Step(
                    state=self.state,
                    agent=self.agent_name,
                    action=_display_action(self.state, runtime),
                    handoff_to=_display_handoff(self.state, runtime),
                    reason=_display_reason(self.state, runtime, result, ended_ms),
                    started_ms=started_ms,
                    ended_ms=ended_ms,
                    ok=runtime.passed if self.state == "VERIFY" else True,
                )
                runtime.steps.append(step)
                seams.on_step(step)
            return result

    class TerminalNode(WorkflowComponent):
        async def invoke(self, inputs, session, context):
            return {
                "attempts": runtime.attempts,
                "passed": runtime.passed,
                "retry_limit": WORKFLOW_RETRY_LIMIT,
                "evidence": runtime.evidence,
                "memory_context": runtime.memory_context,
                "memory_mode": runtime.memory_mode,
                "memory_written": runtime.memory_written,
                "policy_violations": list(seams.policy_violations),
                "steps": [step.as_dict() for step in runtime.steps],
            }

    workflow_id = f"{WORKFLOW_ID}-{uuid.uuid4().hex[:12]}"
    workflow_name = f"{WORKFLOW_NAME} [{workflow_id.rsplit('-', 1)[-1]}]"
    nodes = {
        state: AgentNode(state, STATE_AGENT[state], agents[STATE_AGENT[state]])
        for state in STATES
    }
    workflow = Workflow(WorkflowCard(
        id=workflow_id,
        name=workflow_name,
        version=WORKFLOW_VERSION,
        description="INTAKE -> PLAN -> DIAGNOSE -> VERIFY",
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
    workflow.add_connection("INTAKE", "PLAN")
    workflow.add_connection("PLAN", "DIAGNOSE")
    workflow.add_connection("DIAGNOSE", "VERIFY")

    router = BranchRouter()
    router.add_branch(
        lambda: _retry_allowed_expression(runtime),
        WORKFLOW_END,
    )
    router.add_branch("True", "DIAGNOSE")
    workflow.add_conditional_connection("VERIFY", router)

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
    return (
        workflow, workflow_agent, nodes, {"VERIFY": "BranchRouter"},
        seams.policy_violations,
    )


def _display_action(state, runtime):
    if state == "INTAKE":
        return "侦察项目形态"
    if state == "PLAN":
        return "编排依赖与启动顺序"
    if state == "DIAGNOSE":
        return "定位根因并给出修复"
    return "用探针验证修复结果"


def _display_handoff(state, runtime):
    if state == "INTAKE":
        return "DependencyPlanner"
    if state == "PLAN":
        return "Diagnoser"
    if state == "DIAGNOSE":
        return "Verifier"
    return ""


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


def _verify_evidence(server):
    from ojw.mcp_client import MCPClient

    client = MCPClient([
        server.params["command"],
        *server.params.get("args", []),
    ], env=server.params.get("env")).open()
    try:
        return client.call("verify_probe", {})
    finally:
        client.close()


def _description_for(agent_name: str) -> str:
    """每个 Agent 的一句话职责（写进 AgentCard，也让评审一眼看懂分工）。"""
    return {
        "IntakeScout": "接入侦察：判断项目形态与组件，产出环境需求（只读，不执行命令）",
        "DependencyPlanner": "依赖编排：给出启动顺序与服务清单（不自己执行）",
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
