"""案例审核/投票单测（M4）。"""

from __future__ import annotations

from pathlib import Path

from deployfix.kb.db import KBStore
from deployfix.kb.harvest import harvest_session


def _make_case(tmp_path: Path) -> str:
    kb = KBStore(tmp_path / "kb.db")
    case = harvest_session(
        kb=kb, session_id="s1", project_root=tmp_path, deploy_method="compose",
        stack="node",
        command_records=[{"argv": ["docker", "compose", "build"], "exit_code": 0}],
        patch_records=[{"path": "Dockerfile"}],
        session_dir=tmp_path,
        summary="COPY 缺失文件",
        failing_output='failed to solve: "/missing-file.txt": not found [exit=1]',
    )
    return case.id


def test_review_workflow(tmp_path):
    kb = KBStore(tmp_path / "kb.db")
    case_id = _make_case(tmp_path)
    assert kb.get_case(case_id).status == "candidate"

    assert kb.set_case_status(case_id, "confirmed") is True
    assert kb.get_case(case_id).status == "confirmed"
    assert kb.set_case_status("nonexistent", "confirmed") is False


def test_vote(tmp_path):
    kb = KBStore(tmp_path / "kb.db")
    case_id = _make_case(tmp_path)
    assert kb.add_vote(case_id) == 1
    assert kb.add_vote(case_id, 3) == 4
    assert kb.add_vote("nonexistent") is None
