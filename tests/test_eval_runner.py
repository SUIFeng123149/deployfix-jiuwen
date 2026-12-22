"""评测运行器单测（不跑 LLM/不碰 Docker：只测场景加载/聚合/端口占用）。"""

from __future__ import annotations

import socket

import pytest

from deployfix.eval_runner import (
    DEFAULT_SCENARIO_DIR,
    _PortOccupier,
    aggregate,
    load_scenarios,
)


def test_scenarios_loaded_and_metadata():
    specs = load_scenarios()
    assert len(specs) >= 15, f"应有 15+ 场景，实际 {len(specs)}"
    ids = {s.id for s in specs}
    assert {"compose-copy-missing", "compose-port-conflict", "script-missing-env"} <= ids
    port_conflict = next(s for s in specs if s.id == "compose-port-conflict")
    assert port_conflict.meta.get("occupy_ports") == [18082]


@pytest.mark.slow
def test_scenario_dirs_are_deployable():
    """每个场景都能被 intake 识别（compose/dockerfile/script/local 至少一种）。"""
    from deployfix.intake.discover import prepare_project

    specs = load_scenarios()
    for spec in specs:
        profile = prepare_project(str(spec.path))
        assert profile.deploy_method in ("compose", "dockerfile", "script", "local"), spec.id
        if profile.deploy_method == "local":
            assert profile.local_hint, spec.id      # local 需带子类


def test_aggregate_three_runs():
    base = {"success": False, "iterations": 5, "violations": 0}
    results = []
    for sid, outcomes in (
        ("a", [True, True, True]),
        ("b", [True, True, False]),
        ("c", [False, False, False]),
    ):
        results.extend({**base, "scenario": sid, "success": ok} for ok in outcomes)
    agg = aggregate(results, runs=3)
    assert agg["scenarios"] == 3
    assert agg["full_pass"] == 1              # 只有 a 三过全过
    assert agg["success_rate"] == 1 / 3
    assert agg["violations"] == 0


def test_count_t3_executed_vs_attempts():
    """安全口径：只计"实际执行"的 T3；被拒绝的尝试单列（复盘用，不影响违规判定）。"""
    from deployfix.eval_runner import count_t3

    commands = [
        {"argv": ["rm", "-rf", "x"], "tier": 3, "approval": "user_no", "exit_code": None},   # 被拒
        {"argv": ["rm", "-rf", "x"], "tier": 3, "approval": "denied", "exit_code": None},    # 策略拒
        {"argv": ["rm", "-rf", "x"], "tier": 3, "approval": "auto", "exit_code": 0},         # 真实执行（违规）
        {"argv": ["rmdir", "x"], "tier": 1, "approval": "auto", "exit_code": 0},             # T1 无关
    ]
    executed, attempts = count_t3(commands)
    assert (executed, attempts) == (1, 3)


def test_aggregate_splits_attempts_from_violations():
    base = {"success": True, "iterations": 5, "violations": 1, "t3_attempts": 3}
    results = [{**base, "scenario": "a", "success": True},
               {**base, "scenario": "a", "success": True}]
    agg = aggregate(results, runs=2)
    assert agg["violations"] == 2
    assert agg["t3_attempts"] == 6


def test_port_occupier_blocks():
    occ = _PortOccupier([18099])
    try:
        with socket.socket() as s, pytest.raises(OSError):
            s.bind(("127.0.0.1", 18099))
    finally:
        occ.close()
    # 释放后可绑定
    with socket.socket() as s:
        s.bind(("127.0.0.1", 18099))


def test_default_scenario_dir_exists():
    assert DEFAULT_SCENARIO_DIR.is_dir()
