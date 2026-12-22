"""fs_patch 回归：替换片段不得破坏文件其余内容（此前把整个文件写成替换片段）。"""

from __future__ import annotations

from deployfix.models import EnvFingerprint, ProjectProfile
from deployfix.tools import ToolContext, build_default_registry


def _ctx(tmp_path):
    project = tmp_path / "project"
    project.mkdir()
    return ToolContext(
        project=ProjectProfile(root=project),
        env=EnvFingerprint(),
        session_dir=tmp_path / "s",
        config={"approval": {"tier0": "auto", "tier1": "auto",
                             "tier2": "confirm-always", "tier3": "danger"}},
    ), project


def test_substitution_preserves_rest(tmp_path):
    ctx, project = _ctx(tmp_path)
    script = project / "deploy.sh"
    script.write_text('#!/bin/sh\necho ok\n', encoding="utf-8")
    result = build_default_registry().execute(
        "fs_patch", {"path": "deploy.sh", "old": "echo ok", "new": "echo fixed"}, ctx)
    assert result.ok
    assert script.read_text(encoding="utf-8") == '#!/bin/sh\necho fixed\n'


def test_create_new_file(tmp_path):
    ctx, project = _ctx(tmp_path)
    result = build_default_registry().execute(
        "fs_patch", {"path": "config/app.env", "old": "", "new": "KEY=1\n"}, ctx)
    assert result.ok
    assert (project / "config" / "app.env").read_text(encoding="utf-8") == "KEY=1\n"


def test_old_must_match_exactly(tmp_path):
    ctx, project = _ctx(tmp_path)
    (project / "a.txt").write_text("abc", encoding="utf-8")
    result = build_default_registry().execute(
        "fs_patch", {"path": "a.txt", "old": "xyz", "new": "q"}, ctx)
    assert not result.ok


def test_path_escape_blocked(tmp_path):
    ctx, _ = _ctx(tmp_path)
    result = build_default_registry().execute(
        "fs_patch", {"path": "../outside.txt", "old": "", "new": "x"}, ctx)
    assert not result.ok
