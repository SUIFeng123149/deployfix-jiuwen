"""技术栈识别单测。"""

from __future__ import annotations

from deployfix.intake.stack_detect import detect_stacks, primary_stack


def test_compose_basic_is_node(fixture_projects):
    assert detect_stacks(fixture_projects / "compose-basic") == ["node"]


def test_dockerfile_only_is_python(fixture_projects):
    assert detect_stacks(fixture_projects / "dockerfile-only") == ["python"]


def test_multi_detects_both_and_primary_node(fixture_projects):
    stacks = detect_stacks(fixture_projects / "multi")
    assert set(stacks) == {"node", "python"}
    assert primary_stack(stacks) == "node"


def test_unknown_project_has_no_stack(fixture_projects):
    assert detect_stacks(fixture_projects / "unknown") == []
    assert primary_stack([]) == "unknown"
