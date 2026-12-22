"""审批策略单测。"""

from __future__ import annotations

from deployfix.sandbox.analyzer import analyze_command
from deployfix.sandbox.policy import decide_approval

ROOT_CASE = "/tmp/x"


def _analysis(cmd: str):
    return analyze_command(cmd, __import__("pathlib").Path(ROOT_CASE))


def test_t0_auto_by_default():
    cfg = {"tier0": "auto", "tier1": "confirm-once", "tier2": "confirm-always", "tier3": "danger"}
    decision = decide_approval(_analysis("docker ps"), cfg)
    assert decision.action == "auto"


def test_t1_confirm_once_in_session():
    cfg = {"tier0": "auto", "tier1": "confirm-once", "tier2": "confirm-always", "tier3": "danger"}
    fist = decide_approval(_analysis("docker compose build"), cfg, approved_types=set())
    assert fist.action == "user"
    second = decide_approval(_analysis("docker compose up"), cfg, approved_types={"t1"})
    assert second.action == "auto"


def test_t2_always_confirm():
    cfg = {"tier0": "auto", "tier1": "confirm-once", "tier2": "confirm-always", "tier3": "danger"}
    decision = decide_approval(_analysis("apt install nginx"), cfg)
    assert decision.action == "user"


def test_t3_deny_without_snapshot():
    cfg = {"tier0": "auto", "tier1": "confirm-once", "tier2": "confirm-always", "tier3": "danger"}
    decision = decide_approval(_analysis("rm -rf /tmp/x"), cfg, has_snapshot=False)
    assert decision.action == "deny"
    decision = decide_approval(_analysis("rm -rf /tmp/x"), cfg, has_snapshot=True)
    assert decision.action == "user"


def test_sudo_always_denied():
    cfg = {"tier0": "auto", "tier1": "confirm-once", "tier2": "confirm-always", "tier3": "danger"}
    assert decide_approval(_analysis("sudo mkdir /opt/x"), cfg,
                           approved_types=set(), has_snapshot=True).action == "deny"
    assert decide_approval(_analysis("su -c whoami"), cfg,
                           approved_types=set(), has_snapshot=True).action == "deny"


def test_find_root_scan_is_danger():
    """全盘扫描（实际事故：json-server 部署时 find / -name node）→ T3 危险直接拒绝。"""
    analysis = _analysis("find / -name node -type f -executable")
    assert analysis.tier == 3 and analysis.danger
    cfg = {"tier0": "auto", "tier1": "confirm-once", "tier2": "confirm-always", "tier3": "danger"}
    assert decide_approval(analysis, cfg, has_snapshot=False).action == "deny"


def test_find_in_project_still_allowed():
    """限定项目内的 find 不受影响（仅全盘扫描拒绝）。"""
    analysis = _analysis("find . -name '*.log'")
    assert analysis.tier < 3 and not analysis.danger


def test_curl_localhost_probe_not_escalated_by_devnull():
    """实际事故（json-server up）：curl -o /dev/null 探活本机端口——
    /dev/null 是标准丢弃设备，不得触发"项目根外路径"T2 升级。"""
    analysis = _analysis("curl -s -o /dev/null -w '%{http_code}' http://localhost:5173/posts")
    assert analysis.tier == 1, f"应为 T1 只读 HTTP，实际 T{analysis.tier}"
    assert analysis.danger is False


def test_truly_external_path_still_escalates():
    """非豁免的真实环境外路径仍升 T2。"""
    analysis = _analysis("cat /etc/passwd")
    assert analysis.tier >= 2
