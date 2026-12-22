"""快照回滚单测（M4）：文件备份 → 修改 → 恢复原样。"""

from __future__ import annotations

from deployfix.sandbox.snapshot import SnapshotManager


def test_backup_modify_restore_roundtrip(tmp_path):
    project = tmp_path / "project"
    project.mkdir()
    target = project / "app.conf"
    target.write_text("original content", encoding="utf-8")

    session_dir = tmp_path / "session"
    snap = SnapshotManager(session_dir, project)

    # patch 前备份
    snap.backup_file(target)
    target.write_text("modified by agent", encoding="utf-8")

    # 回滚
    restored = snap.rollback_files()
    assert restored == [str(target)]
    assert target.read_text(encoding="utf-8") == "original content"


def test_restore_removes_new_file(tmp_path):
    project = tmp_path / "project"
    project.mkdir()
    session_dir = tmp_path / "session"
    snap = SnapshotManager(session_dir, project)

    new_file = project / "created.txt"
    snap.backup_file(new_file)          # 备份时文件不存在（新建场景）
    new_file.write_text("new", encoding="utf-8")

    snap.rollback_files()
    assert not new_file.exists()


def test_entries_recorded(tmp_path):
    project = tmp_path / "project"
    project.mkdir()
    snap = SnapshotManager(tmp_path / "session", project)
    snap.backup_file(project / "f.txt")
    snap.record_exec_pre(["docker", "compose", "build"])
    entries = snap.entries()
    assert len(entries) == 2
    assert entries[1].kind == "exec_pre"


# ── v0.8.16 perform_rollback 分支 ────────────────────────────────────────
def _fake_snapshot(restored: list[str]):
    class _Snap:
        def rollback_files(self):
            return list(restored)

    return _Snap()


def test_rollback_compose_uses_find_compose_f(monkeypatch, tmp_path):
    """compose 回滚必须带 -f：项目 compose 在子目录时原裸 down 会作用于错误栈。"""
    import subprocess

    from deployfix.core.rollback import perform_rollback

    calls: list[list[str]] = []

    def fake_run(cmd, **kw):
        calls.append(list(cmd))
        return type("R", (), {"returncode": 0, "stdout": "", "stderr": ""})()

    monkeypatch.setattr(subprocess, "run", fake_run)
    monkeypatch.setattr("deployfix.intake.deploy_detect.find_compose",
                        lambda root: tmp_path / "deploy" / "compose.yml")
    lines = perform_rollback(tmp_path / "s", tmp_path, "compose", _fake_snapshot(["a.txt"]))
    # v0.25.0：resolve_compose() 会先探一次 compose 命令（`… version --short`），
    # 所以断言要认**回滚那条命令**（含 down），而不是"第一条调用"。
    down_calls = [c for c in calls if "down" in c]
    assert down_calls, f"没有发出 compose down：{calls}"
    assert down_calls[0][:2] == ["docker", "compose"], "回滚命令前缀必须是解析出的 compose 命令"
    assert down_calls[0][2:4] == ["-f", str(tmp_path / "deploy" / "compose.yml")], down_calls[0]
    assert any("已下线" in l for l in lines)
    assert any("git" in l for l in lines)


def test_rollback_local_hints_bg_pids(tmp_path):
    from deployfix.core.rollback import perform_rollback

    (tmp_path / "s").mkdir()
    (tmp_path / "s" / "bg_pids.json").write_text('{"pids": [123, 456]}', encoding="utf-8")
    lines = perform_rollback(tmp_path / "s", tmp_path, "local", _fake_snapshot([]))
    assert any("后台进程残留" in l and "123" in l for l in lines)
    assert any("gc --kill-stale" in l for l in lines)


def test_rollback_systemd_and_k8s_give_explicit_guidance(tmp_path):
    from deployfix.core.rollback import perform_rollback

    lines = perform_rollback(tmp_path / "s", tmp_path, "systemd", _fake_snapshot([]))
    assert any("systemctl stop" in l for l in lines)
    lines = perform_rollback(tmp_path / "s", tmp_path, "k8s", _fake_snapshot([]))
    assert any("kubectl delete" in l for l in lines)
    lines = perform_rollback(tmp_path / "s", tmp_path, "unknown-method", _fake_snapshot([]))
    assert any("文件已恢复" in l for l in lines)
