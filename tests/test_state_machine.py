"""状态机转移表单测（硬编码约束的守卫）。"""

from __future__ import annotations

import itertools

import pytest

from deployfix.core.state_machine import (
    State,
    TransitionError,
    assert_transition,
    can_transition,
)


def test_main_path_transitions_legal():
    path = [
        State.INTAKE,
        State.FINGERPRINT,
        State.DIAGNOSE,
        State.PLAN,
        State.APPROVE,
        State.EXECUTE,
        State.OBSERVE,
        State.VERIFY,
        State.SUCCESS,
        State.HARVEST,
    ]
    for src, dst in itertools.pairwise(path):
        assert can_transition(src, dst)
        assert_transition(src, dst)   # 不抛


def test_loop_back_edge_legal():
    assert can_transition(State.VERIFY, State.DIAGNOSE)
    assert can_transition(State.OBSERVE, State.DIAGNOSE)


def test_diagnose_phase_action_edges_legal():
    # M2 实际流程：诊断阶段可直接执行修复/验证（复现类写操作也发生在 DIAGNOSE）
    assert can_transition(State.DIAGNOSE, State.EXECUTE)
    assert can_transition(State.DIAGNOSE, State.VERIFY)
    assert can_transition(State.EXECUTE, State.VERIFY)
    # 已在执行态仍可补交计划（复现操作后模型才定出方案）
    assert can_transition(State.EXECUTE, State.PLAN)


def test_plan_rejection_loopback_legal():
    # v0.8.4：计划被用户拒绝/空计划被驳回 → 必须能回诊断（原缺边 → 每轮非法转移警示）
    assert can_transition(State.PLAN, State.DIAGNOSE)


def test_approve_revision_and_skip_execution_legal():
    # 获批后仍可修订计划（再提交 submit_plan），或跳过执行直接验证（修复已在诊断阶段完成）
    assert can_transition(State.APPROVE, State.PLAN)
    assert can_transition(State.APPROVE, State.VERIFY)


def test_illegal_transition_raises():
    with pytest.raises(TransitionError):
        assert_transition(State.INTAKE, State.SUCCESS)
    with pytest.raises(TransitionError):
        assert_transition(State.HARVEST, State.DIAGNOSE)


def test_escalate_allows_resume():
    assert can_transition(State.ESCALATE, State.DIAGNOSE)
