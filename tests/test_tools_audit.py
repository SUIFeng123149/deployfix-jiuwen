"""工具层严格审查回归（v0.8.5）：schema-行为一致性 + 能力缺口 + 分级盲区。

覆盖：read_file 分段/二进制/头部截断；fs_patch 唯一匹配/删除模式；
exec_command 字符串元字符拒绝/timeout_s；logs_fetch systemd 源；
schema 契约完整性；kubectl/helm/kind/journalctl 审批分级。
"""

from __future__ import annotations

from deployfix.models import EnvFingerprint, ProjectProfile
from deployfix.sandbox.analyzer import analyze_command
from deployfix.tools import ToolContext, build_default_registry

ROOT = "/home/user/project"


def _ctx(tmp_path, **overrides):
    project = tmp_path / "project"
    project.mkdir()
    kw = {
        "project": ProjectProfile(root=project),
        "env": EnvFingerprint(),
        "session_dir": tmp_path / "s",
        "config": {"approval": {"tier0": "auto", "tier1": "auto",
                                "tier2": "confirm-always", "tier3": "danger"}},
    }
    kw.update(overrides)
    return ToolContext(**kw), project


# ── read_file：offset 分段 / 二进制 / 头部截断 ─────────────────────────────
def test_read_file_offset_reads_mid_file(tmp_path):
    ctx, project = _ctx(tmp_path)
    (project / "big.log").write_text("\n".join(f"line-{i}" for i in range(1, 501)),
                                     encoding="utf-8")
    r = build_default_registry().execute(
        "read_file", {"path": "big.log", "offset": 250, "max_lines": 5}, ctx)
    assert r.ok
    lines = r.output.splitlines()
    assert lines[0] == "line-250"
    assert any("未显示尾部" in l for l in lines)


def test_read_file_offset_overshoot_reports_total(tmp_path):
    ctx, project = _ctx(tmp_path)
    (project / "small.txt").write_text("a\nb\n", encoding="utf-8")
    r = build_default_registry().execute(
        "read_file", {"path": "small.txt", "offset": 99}, ctx)
    assert not r.ok
    assert "超出文件行数" in r.output and "共 2 行" in r.output


def test_read_file_binary_rejected(tmp_path):
    ctx, project = _ctx(tmp_path)
    (project / "blob.bin").write_bytes(b"\x00\x01\x02\x03PK\x00\x00")
    r = build_default_registry().execute("read_file", {"path": "blob.bin"}, ctx)
    assert not r.ok
    assert "二进制" in r.output


def test_read_file_empty_file_ok(tmp_path):
    ctx, project = _ctx(tmp_path)
    (project / "empty.txt").write_text("", encoding="utf-8")
    r = build_default_registry().execute("read_file", {"path": "empty.txt"}, ctx)
    assert r.ok
    assert "空" in r.output


def test_read_file_truncation_keeps_head(tmp_path):
    """读文件保留头部语义（原 _tail 保留尾部 → 大文件开头静默丢失）。"""
    ctx, project = _ctx(tmp_path, tool_output_chars=60)
    (project / "long.txt").write_text("HEAD-" + "x" * 300 + "-TAIL", encoding="utf-8")
    r = build_default_registry().execute("read_file", {"path": "long.txt"}, ctx)
    assert r.ok
    assert r.output.startswith("HEAD-")
    assert "TAIL" not in r.output.split("截断")[0]


# ── fs_patch：唯一匹配强制 + delete 模式 ───────────────────────────────────
def test_fs_patch_multiple_matches_rejected(tmp_path):
    ctx, project = _ctx(tmp_path)
    (project / "a.txt").write_text("x y x z x", encoding="utf-8")
    r = build_default_registry().execute(
        "fs_patch", {"path": "a.txt", "old": "x", "new": "q"}, ctx)
    assert not r.ok
    assert "出现 3 次" in r.output and "唯一匹配" in r.output
    assert (project / "a.txt").read_text(encoding="utf-8") == "x y x z x"


def test_fs_patch_delete_file(tmp_path):
    ctx, project = _ctx(tmp_path)
    f = project / "stale.lock"
    f.write_text("pid=123\n", encoding="utf-8")
    r = build_default_registry().execute(
        "fs_patch", {"path": "stale.lock", "delete": True}, ctx)
    assert r.ok
    assert not f.exists()
    assert "删除" in r.output


def test_fs_patch_delete_missing_file(tmp_path):
    ctx, _ = _ctx(tmp_path)
    r = build_default_registry().execute(
        "fs_patch", {"path": "nope.db", "delete": True}, ctx)
    assert not r.ok


def test_fs_patch_delete_needs_snapshot_backup(tmp_path):
    """删除前必须走快照备份（可回滚）。"""
    ctx, project = _ctx(tmp_path)
    f = project / "conf.yaml"
    f.write_text("a: 1\n", encoding="utf-8")
    backed: list[str] = []

    class _Snap:
        def entries(self):
            return []
        def backup_file(self, path):
            backed.append(str(path))

    ctx.snapshot = _Snap()
    r = build_default_registry().execute(
        "fs_patch", {"path": "conf.yaml", "delete": True}, ctx)
    assert r.ok
    assert backed and backed[0].endswith("conf.yaml")


# ── exec_command：字符串元字符拒绝 / timeout_s ─────────────────────────────
def test_exec_command_string_metachars_rejected(tmp_path):
    """命令串含 shell 操作符 → 拒绝，并给出**可替代的写法**（v0.56.47 改的话术）。"""
    ctx, _ = _ctx(tmp_path)
    r = build_default_registry().execute(
        "exec_command", {"command": "docker ps | grep x", "justification": "filter"}, ctx)
    assert not r.ok
    assert "不经过 shell" in r.output and "'|'" in r.output
    assert "拆成多次" in r.output and ".cmd" in r.output, "要给可执行的替代方案，别只说不行"


def test_exec_command_string_simple_ok(tmp_path):
    ctx, _ = _ctx(tmp_path)
    r = build_default_registry().execute(
        "exec_command", {"command": "uname", "justification": "probe"}, ctx)
    assert r.ok
    assert "[exit=0]" in r.output


def test_exec_command_timeout_s_respected(tmp_path):
    ctx, _ = _ctx(tmp_path)
    r = build_default_registry().execute(
        "exec_command", {"argv": ["sleep", "3"], "justification": "t",
                         "timeout_s": 1}, ctx)
    assert not r.ok
    assert "超时" in r.output


def test_exec_command_flags_powershell_false_green(tmp_path, monkeypatch):
    """**假绿检测**（v0.28.0 真机实测）：PowerShell 的**非终止错误**不改退出码 ——
    真机上 `& 'deploy.ps1'`（脚本里 Get-Item/mvn 失败）照样 exit 0。
    退出码 0 但输出有 PS 报错字样时，必须**明确警告不要当成功**。"""
    from deployfix import shellenv

    ctx, _ = _ctx(tmp_path)
    fake = ("Get-Item : Cannot find path 'C:\\nope' because it does not exist.\n"
            "    + CategoryInfo          : ObjectNotFound: (C:\\nope:String) [], "
            "ItemNotFoundException\n"
            "    + FullyQualifiedErrorId : PathNotFound,Microsoft.PowerShell.Commands."
            "GetItemCommand")
    monkeypatch.setattr("deployfix.tools.builtin._run_streaming",
                        lambda *a, **k: (type("P", (), {"returncode": 0})(), fake))
    r = build_default_registry().execute(
        "exec_command", {"argv": ["echo", "hi"], "justification": "t"}, ctx)
    assert shellenv.looks_like_ps_error(fake) is True, "前提：这段输出确实像 PS 报错"
    assert r.ok, "退出码是 0 → ok 不变（不改变既有语义）"
    assert "不要" in r.output and "非终止错误" in r.output, "必须给出明确的假绿警告"
    assert r.data.get("suspect_success") is True, "机器可读字段要带上"


def test_exec_command_normal_success_has_no_warning(tmp_path):
    ctx, _ = _ctx(tmp_path)
    r = build_default_registry().execute(
        "exec_command", {"argv": ["echo", "BUILD SUCCESS"], "justification": "t"}, ctx)
    assert r.ok and "非终止错误" not in r.output
    assert r.data.get("suspect_success") is False


# ── logs_fetch：systemd 源 + journalctl 缺失降级 ───────────────────────────
def test_logs_fetch_systemd_dispatch(monkeypatch, tmp_path):
    ctx, _ = _ctx(tmp_path)
    calls: list[list[str]] = []

    def fake_run(cmd, **kw):
        calls.append(list(cmd))
        return type("R", (), {"stdout": "ERROR boom\nok line\n", "stderr": ""})()

    monkeypatch.setattr("subprocess.run", fake_run)
    r = build_default_registry().execute(
        "logs_fetch", {"source": "systemd", "unit": "nginx", "tail": 50}, ctx)
    assert r.ok
    assert "ERROR boom" in r.output
    assert calls[0][0:1] == ["journalctl"] and "-u" in calls[0] and "nginx" in calls[0]


def test_logs_fetch_systemd_journalctl_missing(monkeypatch, tmp_path):
    ctx, _ = _ctx(tmp_path)

    def raise_run(*a, **kw):
        raise FileNotFoundError("journalctl")

    monkeypatch.setattr("subprocess.run", raise_run)
    r = build_default_registry().execute(
        "logs_fetch", {"source": "systemd", "unit": "nginx"}, ctx)
    assert not r.ok
    assert "journalctl 不可用" in r.output


# ── schema 契约：LLM 看到的描述/参数必须与实现一致 ─────────────────────────
def test_schema_contracts_fresh():

    def spec(reg, name):
        return next(s for s in reg.schemas()
                    if s["function"]["name"] == name)["function"]

    reg = build_default_registry()
    kb = spec(reg, "kb_search")
    assert "GitHub" in kb["description"] and "占位" not in kb["description"]
    assert "offset" in spec(reg, "read_file")["parameters"]["properties"]
    assert "systemd" in spec(reg, "logs_fetch")["parameters"]["properties"]["source"]["enum"]
    assert "timeout_s" in spec(reg, "exec_command")["parameters"]["properties"]
    assert "delete" in spec(reg, "fs_patch")["parameters"]["properties"]
    assert "元字符" in spec(reg, "exec_command")["description"]


# ── 审批分级：k8s/helm/kind 读取不再每次 T2 弹窗 ───────────────────────────
def test_kubectl_helm_kind_tiers():
    assert analyze_command("kubectl get pods -n monitoring", ROOT).tier == 0
    assert analyze_command("kubectl describe pod web-1 -n prod", ROOT).tier == 0
    assert analyze_command("kubectl logs deploy/web --tail=20", ROOT).tier == 0
    assert analyze_command("kubectl apply -f deploy.yaml", ROOT).tier == 1
    assert analyze_command("kubectl rollout restart deploy/web", ROOT).tier == 1
    assert analyze_command("helm list -A", ROOT).tier == 0
    assert analyze_command("helm status prometheus", ROOT).tier == 0
    assert analyze_command("helm upgrade --install web ./chart", ROOT).tier == 1
    assert analyze_command("helm dependency update ./chart", ROOT).tier == 1   # 写 vendor 目录 → 非只读
    assert analyze_command("helm repo add bitnami https://charts.bitnami.com", ROOT).tier == 1
    assert analyze_command("kind get clusters", ROOT).tier == 0
    assert analyze_command("kind create cluster --config=kind.yaml", ROOT).tier == 1
    assert analyze_command("journalctl -u web --no-pager", ROOT).tier == 0
    assert analyze_command("systemctl status web", ROOT).tier == 0
    assert analyze_command("docker run -d nginx", ROOT).tier == 1
    assert analyze_command("docker logs web-1", ROOT).tier == 0


# ── verify 专属审批通道（T1 共享 confirm-once 桶；拒绝 → 只读降级） ──────────
def _ctx_method(tmp_path, method):
    ctx, project = _ctx(tmp_path)
    ctx.project = ProjectProfile(root=project, deploy_method=method)
    return ctx


def test_verify_probe_compose_denied_readonly_fallback(monkeypatch, tmp_path):
    """审批拒绝 → ensure=False：验证引擎必须跳过 up -d（写操作），只查现状。"""
    ctx = _ctx_method(tmp_path, "compose")
    ctx.config["approval"]["tier1"] = "confirm-always"
    seen: dict = {}

    def fake_vc(root, targets, cfg, compose_file=None, ensure=True):
        seen["ensure"] = ensure
        return (True, [f"fake compose ensure={ensure}"])

    monkeypatch.setattr("deployfix.verify.engine.verify_compose", fake_vc)
    asked: list = []
    ctx.request_approval = lambda req: asked.append(req) or False
    r = build_default_registry().execute("verify_probe", {}, ctx)
    assert r.ok and seen["ensure"] is False
    assert asked and asked[0].kind == "verify" and asked[0].tier == 1
    assert "t1" not in ctx.approved_t1


def test_verify_probe_compose_approved_runs_ensure(monkeypatch, tmp_path):
    ctx = _ctx_method(tmp_path, "compose")
    ctx.config["approval"]["tier1"] = "confirm-always"
    seen: dict = {}

    def fake_vc(root, targets, cfg, compose_file=None, ensure=True):
        seen["ensure"] = ensure
        return (True, ["ok"])

    monkeypatch.setattr("deployfix.verify.engine.verify_compose", fake_vc)
    ctx.request_approval = lambda req: True
    r = build_default_registry().execute("verify_probe", {}, ctx)
    assert r.ok and seen["ensure"] is True
    assert "t1" in ctx.approved_t1      # confirm-once 记忆：后续验证自动


def test_verify_probe_confirm_once_second_call_auto(monkeypatch, tmp_path):
    """同一会话第二次验证不再弹窗（T1 confirm-once 桶共享）。"""
    ctx = _ctx_method(tmp_path, "compose")
    ctx.config["approval"]["tier1"] = "confirm-once"

    def fake_vc(root, targets, cfg, compose_file=None, ensure=True):
        return (True, ["ok"])

    monkeypatch.setattr("deployfix.verify.engine.verify_compose", fake_vc)
    calls: list = []
    ctx.request_approval = lambda req: calls.append(req) or True
    reg = build_default_registry()
    assert reg.execute("verify_probe", {}, ctx).ok
    assert reg.execute("verify_probe", {}, ctx).ok
    assert len(calls) == 1          # 仅首次弹窗


def test_verify_probe_dockerfile_denied_short_circuit(monkeypatch, tmp_path):
    ctx = _ctx_method(tmp_path, "dockerfile")
    ctx.config["approval"]["tier1"] = "confirm-always"

    def fake_vd(root, dockerfile=None, ensure=True):
        return (True, [f"dockerfile ensure={ensure}"])

    monkeypatch.setattr("deployfix.verify.engine.verify_dockerfile", fake_vd)
    ctx.request_approval = lambda req: False
    r = build_default_registry().execute("verify_probe", {}, ctx)
    assert "ensure=False" in r.output


def test_verify_probe_local_no_approval_needed(tmp_path):
    """只读形态（local/systemd/k8s/helm/script）无需审批；
    local 无任何可观测目标（无端口/无后台进程）→ 如实失败（v0.8.10 空转成功漏洞收紧）。"""
    ctx = _ctx_method(tmp_path, "local")
    asked: list = []
    ctx.request_approval = lambda req: asked.append(req) or False
    r = build_default_registry().execute("verify_probe", {}, ctx)
    assert not r.ok
    assert "无任何可观测目标" in r.output
    assert asked == []
    assert "端口" in r.output or "进程" in r.output


# ── v0.53.0：只读族扩容 + Windows 斜杠开关（真机痛点：命令一直被弹窗）─────────
def test_read_only_commands_are_t0():
    """这些命令原先"未知 → 默认 T2 → 每次都问"，其实只读。"""
    for cmd in ("dir", "type a.txt", "where python", "findstr x y", "tasklist",
                "netstat -ano", "cmd /c dir", "tar -tf a.jar", "unzip -l a.zip",
                "df -h", "docker compose logs java", "git status"):
        assert analyze_command(cmd, ROOT).tier == 0, f"{cmd} 应为 T0 只读"


def test_windows_style_flags_are_not_paths():
    """`cmd /c dir`、`tasklist /svc` 里的 `/c` `/svc` 是开关，不是"项目外绝对路径"。"""
    for cmd in ("cmd /c dir", "tasklist /svc", "netstat /ano", "ipconfig /all",
                "findstr /s /i x *.py"):
        assert analyze_command(cmd, ROOT).tier == 0, f"{cmd} 被误判为项目外路径"


def test_write_paths_still_guarded():
    """扩容不许削弱安全边界：写/删/解压/未知命令照旧。"""
    assert analyze_command("tar -xf a.jar", ROOT).tier == 2        # 解压落盘
    assert analyze_command("unzip a.zip", ROOT).tier == 2
    assert analyze_command("python -c \"open('x','w')\"", ROOT).tier == 2   # 未知/可写
    assert analyze_command("rm -rf /tmp/x", ROOT).tier == 3        # 危险
    assert analyze_command("ls /etc", ROOT).tier == 2              # 真实项目外路径


# ── v0.54.0：会话级「同类命令都允许」（用户报的"一直要手动确认"）──────────────
def test_command_family_is_command_plus_subcommand():
    """归族粒度：命令 + 一级子命令 —— 批准 compose up 不等于批准 docker rm。"""
    assert analyze_command("docker compose up -d", ROOT).family == "docker compose"
    assert analyze_command("docker rm -f x", ROOT).family == "docker rm"
    # 一级子命令更细是**故意的**：`mvn package` 与 `mvn clean` 各自成族（更安全）
    assert analyze_command("mvn -DskipTests package", ROOT).family == "mvn package"


def test_family_memory_scoped_to_t1(tmp_path):
    """记忆只对 T1（项目内写）且非危险生效；T2/T3 永不因记忆放行。"""
    from deployfix.sandbox.policy import decide_approval

    cfg = {"tier0": "auto", "tier1": "confirm-once", "tier2": "confirm-always",
           "tier3": "danger"}
    t1 = analyze_command("docker compose up -d", ROOT)
    assert decide_approval(t1, cfg, set(), False, {t1.family}).action == "auto"

    t2 = analyze_command("docker rm -f java", ROOT)          # T2：系统级
    assert decide_approval(t2, cfg, set(), False, {t2.family}).action != "auto", \
        "T2 不该因为记忆而放行"

    danger = analyze_command("rm -rf /tmp/x", ROOT)          # T3 + danger
    assert decide_approval(danger, cfg, set(), True, {danger.family}).action != "auto", \
        "危险命令永不因记忆放行"


def test_remember_family_only_for_t1_non_danger():
    """记录函数本身的门槛（builtin 里 analyze_command 是函数内导入，不易打桩，
    这里直接单测记录逻辑；调用点由源码断言守）。"""
    from deployfix.sandbox.analyzer import CommandAnalysis
    from deployfix.tools.builtin import _remember_family

    class _Ctx:
        def __init__(self):
            self.approved_families = set()

    ctx = _Ctx()
    _remember_family(ctx, CommandAnalysis(argv=["mvn", "package"], tier=1, family="mvn package"))
    assert ctx.approved_families == {"mvn package"}

    _remember_family(ctx, CommandAnalysis(argv=["docker", "rm", "x"], tier=2, family="docker rm"))
    assert "docker rm" not in ctx.approved_families, "T2 不该被记忆"

    _remember_family(ctx, CommandAnalysis(argv=["rm", "-rf"], tier=3, danger=True, family="rm"))
    assert ctx.approved_families == {"mvn package"}, "危险命令不该被记忆"

    # 调用点守卫：T1 审批通过处必须记录族
    html = (__import__("pathlib").Path(__file__).parents[1] / "python-reference" / "src" / "deployfix" / "tools"
            / "builtin.py").read_text(encoding="utf-8")
    assert "_remember_family(ctx, analysis)" in html, "审批通过后要记录命令族"
    assert "getattr(ctx, \"approved_families\", None)" in html, "策略要吃到族记忆"
