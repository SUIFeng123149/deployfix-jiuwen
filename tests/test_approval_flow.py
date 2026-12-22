"""审批链路逻辑死锁/完整性回归（v0.8.7）。

覆盖：T3 首次命令自动建基线（原鸡生蛋死锁）；无快照仍拒绝的兜底语义；
--yes 不绕过 T3 danger 二道闸；interactive EOF 按拒绝处理；exec T1 confirm-once 跨调用记忆。
"""

from __future__ import annotations

from deployfix.models import EnvFingerprint, ProjectProfile
from deployfix.sandbox.snapshot import SnapshotManager
from deployfix.tools import ToolContext, build_default_registry
from deployfix.tools.ctx import ApprovalRequest
from deployfix.ui.approve import interactive_approver, yes_approver


def _ctx(tmp_path, with_snapshot=True):
    project = tmp_path / "project"
    (project / "junk").mkdir(parents=True)
    (project / "junk" / "x.txt").write_text("x", encoding="utf-8")
    kw = {
        "project": ProjectProfile(root=project),
        "env": EnvFingerprint(),
        "session_dir": tmp_path / "s",
        "config": {"approval": {"tier0": "auto", "tier1": "confirm-once",
                                "tier2": "confirm-always", "tier3": "danger"},
                   "agent": {"command_timeout_s": 30}},
    }
    if with_snapshot:
        kw["snapshot"] = SnapshotManager(tmp_path / "s", project)
    return ToolContext(**kw), project


def test_t3_first_command_auto_baseline_no_deadlock(tmp_path):
    """新会话首个命令即 T3（清理目录）：自动建立回滚基线 → 进入审批而非永久拒绝。"""
    ctx, project = _ctx(tmp_path)
    asked: list = []
    ctx.request_approval = lambda req: asked.append(req) or True
    r = build_default_registry().execute(
        "exec_command", {"argv": ["rm", "-rf", "junk"], "justification": "清理构建目录"}, ctx)
    assert r.ok
    assert not (project / "junk").exists()               # 批准后确实执行
    assert asked and asked[0].tier == 3 and asked[0].danger   # 走到了审批（不是 deny）
    entries = ctx.snapshot.entries()
    assert entries and entries[0].kind == "exec_pre"     # 基线已建立（git HEAD/状态摘要）


def test_t3_denied_without_snapshot_fallback(tmp_path):
    """无 SnapshotManager（防御路径）：T3 仍按原语义拒绝，不静默放行。"""
    ctx, _ = _ctx(tmp_path, with_snapshot=False)
    ctx.request_approval = lambda req: (_ for _ in ()).throw(AssertionError("不应进入审批"))
    r = build_default_registry().execute(
        "exec_command", {"argv": ["rm", "-rf", "junk"], "justification": "清理"}, ctx)
    assert not r.ok
    assert "尚未建立快照" in r.output


def test_yes_approver_keeps_danger_gate():
    """--yes 全自动：T3 危险操作仍拒绝（danger 魔法词是二道闸，不得静默绕过）。"""
    ap = yes_approver()
    assert ap(ApprovalRequest(kind="command", tier=3, danger=True,
                              command="rm -rf /")) is False
    assert ap(ApprovalRequest(kind="command", tier=1, danger=False,
                              command="npm install")) is True
    assert ap(ApprovalRequest(kind="plan", description="计划")) is True


def test_interactive_approver_eof_returns_false(monkeypatch):
    """头less/管道运行（stdin 关闭）：EOF 按拒绝处理——不挂死、不裸崩（registry 兜底异常）。"""

    def raise_eof(*a, **kw):
        raise EOFError

    monkeypatch.setattr("deployfix.ui.approve.Prompt.ask", raise_eof)
    ap = interactive_approver()
    assert ap(ApprovalRequest(kind="command", tier=1, danger=False)) is False


def test_exec_t1_confirm_once_across_calls(tmp_path):
    """exec T1 confirm-once：首次弹窗、再次调用自动放行（approved_t1 会话级记忆）。"""
    ctx, _ = _ctx(tmp_path)
    asked: list = []
    ctx.request_approval = lambda req: asked.append(req) or True
    reg = build_default_registry()
    # T1 只读 HTTP（-s）→ 147 端口拒绝连接：确定性失败，仅验证审批流
    args = {"argv": ["curl", "-s", "http://127.0.0.1:1/"], "justification": "探测"}
    r1 = reg.execute("exec_command", args, ctx)
    r2 = reg.execute("exec_command", args, ctx)
    assert r1.ok is False and r2.ok is False          # 命令本身失败不影响审批断言
    assert len(asked) == 1                            # 仅首次弹窗
    assert "t1" in ctx.approved_t1
