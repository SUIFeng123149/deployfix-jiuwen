"""四专职 Agent 的编排（N1）。

## 编排为什么是**固定流程**而不是自由聊天

单体 Agent 的问题之一是「一个模型扮演四个角色」，拆开之后新的风险是「四个模型互相
扯皮」。所以这里的编排是 WorkflowAgent 式的**固定顺序**：

    INTAKE → PLAN → DIAGNOSE → VERIFY

每一步只由它的专职 Agent 做，工具白名单由 allowlist 钉死。失败时的回环（VERIFY 不过 →
回 DIAGNOSE）由编排层决定，**不让 Agent 自己决定要不要甩锅**。

## 与 openJiuwen 的关系

- 装了 openJiuwen（能 import）且开关打开 ⇒ 真的建 ReActAgent + WorkflowAgent；
- 没装 / 开关关着 ⇒ 走同一个编排骨架，但每个专职 Agent 用**确定性桩**实现
  （只为「没有 openJiuwen 的机器也能跑判据与回归」，不是假绿：桩只做真实工具调用，
  不做任何「假装成功」的判定）。
"""
from __future__ import annotations

import time
from dataclasses import dataclass, field
from typing import Any, Callable

from ojw.agents.allowlist import ALLOWLISTS

#: 状态顺序（与既有引擎的 11 态同名，便于对照）。
STATES: tuple[str, ...] = ("INTAKE", "PLAN", "DIAGNOSE", "VERIFY")

#: 状态 → 负责它的专职 Agent。
STATE_AGENT: dict[str, str] = {
    "INTAKE": "IntakeScout",
    "PLAN": "DependencyPlanner",
    "DIAGNOSE": "Diagnoser",
    "VERIFY": "Verifier",
}


@dataclass
class Step:
    """一次交棒的记录（N6 的可视化就是它的时间线）。"""

    state: str
    agent: str
    action: str
    handoff_to: str | None
    reason: str
    started_ms: int
    ended_ms: int = 0
    ok: bool = True

    def as_dict(self) -> dict[str, Any]:
        return {
            "state": self.state,
            "agent": self.agent,
            "action": self.action,
            "handoff_to": self.handoff_to,
            "reason": self.reason,
            "started_ms": self.started_ms,
            "ended_ms": self.ended_ms,
            "ok": self.ok,
        }


@dataclass
class RunResult:
    states: list[str] = field(default_factory=list)
    steps: list[Step] = field(default_factory=list)
    usage: dict[str, Any] = field(default_factory=dict)

    @property
    def ok(self) -> bool:
        return bool(self.steps) and self.steps[-1].state == "VERIFY" and self.steps[-1].ok


def _now_ms() -> int:
    return int(time.time() * 1000)


def run(
    location: str,
    *,
    call_tool: Callable[[str, dict[str, Any]], dict[str, Any]],
    max_loops: int = 2,
    on_step: Callable[[Step], None] | None = None,
) -> RunResult:
    """按固定顺序跑一遍；VERIFY 不过最多回 DIAGNOSE 一次（max_loops）。

    call_tool 是**注入的工具调用器**（生产 = MCP 客户端；单测 = 假件）：
    编排层不直接 import 传输实现，这样「编排正确」与「连得上 MCP」是两条独立判据。
    """
    result = RunResult()
    verify_attempts = 0
    index = 0
    while index < len(STATES):
        state = STATES[index]
        agent = STATE_AGENT[state]
        step = Step(state=state, agent=agent, action=_action_for(state, location),
                    handoff_to=_next_state(state), reason="", started_ms=_now_ms())
        if state == "DIAGNOSE" and verify_attempts:
            step.reason = f"验证未通过，回环第 {verify_attempts} 次"
        payload = {"agent": agent, "location": location, "state": state}
        tool = _primary_tool(state)
        outcome = call_tool(tool, payload)
        step.ended_ms = _now_ms()
        step.ok = bool(outcome.get("ok", False))
        if not step.reason:
            step.reason = _reason_for(state, step.ok)
        result.steps.append(step)
        result.states.append(state)
        if on_step is not None:
            on_step(step)
        if state == "VERIFY":
            verify_attempts += 1
            if not step.ok and verify_attempts <= max_loops:
                index = STATES.index("DIAGNOSE")  # 回环：不通过就回去诊断
                continue
        index += 1
    result.usage = {"loops": verify_attempts, "steps": len(result.steps)}
    return result


def recorded_steps(result: RunResult, scenario: str) -> list[dict[str, Any]]:
    """Serialize only actual Step timestamps and handoff reasons for the N6 source."""
    out = []
    for seq, step in enumerate(result.steps, 1):
        out.append({
            "seq": seq,
            "ts": step.started_ms,
            "agent": step.agent,
            "action": step.action,
            "handoff_to": step.handoff_to or "",
            "reason": step.reason,
            "scenario": scenario,
            "ended_ms": step.ended_ms,
            "ok": step.ok,
        })
    return out


def _primary_tool(state: str) -> str:
    """每一步的**主工具**（白名单里的第一个，必然是只读或探针类）。"""
    return sorted(ALLOWLISTS[STATE_AGENT[state]])[0]


def _action_for(state: str, location: str) -> str:
    return {
        "INTAKE": f"侦察 {location}",
        "PLAN": "编排依赖与启动顺序",
        "DIAGNOSE": "定位根因并给修复动作",
        "VERIFY": "跑探针判定是否真的起来了",
    }[state]


def _next_state(state: str) -> str | None:
    index = STATES.index(state)
    return STATES[index + 1] if index + 1 < len(STATES) else None


def _reason_for(state: str, ok: bool) -> str:
    if ok:
        return f"{STATE_AGENT[state]} 完成 {state}"
    return f"{STATE_AGENT[state]} 在 {state} 未给出可用结论"
