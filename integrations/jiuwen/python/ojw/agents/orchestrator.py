from __future__ import annotations

import time
from dataclasses import dataclass, field
from typing import Any, Callable

from ojw.agents.allowlist import ALLOWLISTS, HANDOFF_TOOLS

#: 状态顺序（与既有引擎的 11 态同名，便于对照）。
STATES: tuple[str, ...] = ("INTAKE", "PLAN", "DIAGNOSE", "VERIFY")

#: 部署与排障共用状态名，但阶段顺序与交接条件不同。
FLOW_INTENTS: tuple[str, ...] = ("bringup", "repair")
FLOWS: dict[str, tuple[str, ...]] = {
    "bringup": ("INTAKE", "PLAN", "VERIFY"),
    "repair": ("INTAKE", "DIAGNOSE", "VERIFY"),
}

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
    evidence: str = ""
    depends_on: list[dict[str, Any]] = field(default_factory=list)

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
            "evidence": self.evidence,
            "depends_on": list(self.depends_on),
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


def normalize_intent(mission: str) -> str:
    """Map the product mission to one explicit orchestration policy."""
    value = str(mission or "").strip().lower()
    if value in {"bringup", "deploy", "deployment", "up"}:
        return "bringup"
    return "repair"


def states_for(mission: str) -> tuple[str, ...]:
    """Return the states that may actually execute for this mission."""
    return FLOWS[normalize_intent(mission)]


def effective_states(mission: str, *, deployed: bool = False,
                     repaired: bool = False) -> tuple[str, ...]:
    intent = normalize_intent(mission)
    if intent == "bringup":
        states = ["INTAKE", "PLAN"]
        if repaired:
            states.append("DIAGNOSE")
    else:
        states = ["INTAKE", "DIAGNOSE"]
        if not repaired:
            states.append("PLAN")
    states.append("VERIFY")
    return tuple(states)


def run(
    location: str,
    *,
    call_tool: Callable[[str, dict[str, Any]], dict[str, Any]],
    mission: str = "bringup",
    max_loops: int = 2,
    on_step: Callable[[Step], None] | None = None,
) -> RunResult:
    result = RunResult()
    verify_attempts = 0
    flow = list(states_for(mission))
    index = 0
    deployed = False
    while index < len(flow):
        state = flow[index]
        agent = STATE_AGENT[state]
        step = Step(state=state, agent=agent, action=_action_for(state, location),
                    handoff_to=_next_state(state, flow), reason="",
                    started_ms=_now_ms())
        if state == "DIAGNOSE" and verify_attempts:
            step.reason = f"验证未通过，回环第 {verify_attempts} 次"
        payload = {"agent": agent, "location": location, "state": state}
        tool = HANDOFF_TOOLS[state]
        outcome = call_tool(tool, payload)
        step.ended_ms = _now_ms()
        step.ok = bool(outcome.get("ok", False))
        if not step.reason:
            step.reason = _reason_for(state, step.ok)
        result.steps.append(step)
        result.states.append(state)
        if state == "PLAN" and step.ok:
            deployed = True
        if on_step is not None:
            on_step(step)
        if state == "VERIFY":
            verify_attempts += 1
            if not step.ok and verify_attempts <= max_loops:
                if not deployed and "PLAN" in flow:
                    following = flow.index("PLAN")
                    if flow[following] == "INTAKE":
                        deployed = True
                    index = following
                else:
                    if "DIAGNOSE" not in flow:
                        flow.insert(index, "DIAGNOSE")
                    index = flow.index("DIAGNOSE")
                continue
        index += 1
    result.usage = {"loops": verify_attempts, "steps": len(result.steps)}
    return result


def recorded_steps(result: RunResult, scenario: str) -> list[dict[str, Any]]:
    """Serialize executed steps for the reviewed panel event source."""
    return [
        {
            "seq": seq,
            "ts": step.started_ms,
            "agent": step.agent,
            "action": step.action,
            "handoff_to": step.handoff_to or "",
            "reason": step.reason,
            "scenario": scenario,
            "ended_ms": step.ended_ms,
            "ok": step.ok,
        }
        for seq, step in enumerate(result.steps, 1)
    ]


def _primary_tool(state: str) -> str:
    """Backward compatibility for callers that inspect a phase's handoff."""
    return HANDOFF_TOOLS[state]


def _action_for(state: str, location: str) -> str:
    return {
        "INTAKE": f"接入并检查 {location}",
        "PLAN": "安装依赖、规划并执行部署",
        "DIAGNOSE": "复现故障并提交最小修复",
        "VERIFY": "跑探针判定是否真的起来了",
    }[state]


def _next_state(state: str, flow: tuple[str, ...] | list[str]) -> str | None:
    index = flow.index(state)
    return flow[index + 1] if index + 1 < len(flow) else None


def _reason_for(state: str, ok: bool) -> str:
    if ok:
        return f"{STATE_AGENT[state]} 完成 {state}"
    return f"{STATE_AGENT[state]} 在 {state} 未给出可用结论"
