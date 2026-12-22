"""k8s 通用环境原语：kind 镜像加速配置 + 集群引导规划 + 等待/事件原语。"""

from __future__ import annotations

import subprocess

from deployfix.k8s_env import cluster_plan, kind_config_yaml, node_tag_for
from deployfix.verify.engine import (
    events_semantic,
    k8s_events,
    wait_k8s_pods,
    wait_port_ready,
)


def test_node_tag_mapping():
    assert node_tag_for("v0.24.0") == "v1.31.0"
    assert node_tag_for("v0.26.0") == "v1.33.0"
    assert node_tag_for("") == "v1.31.0"          # 未知回退最近映射


def test_kind_config_injects_registry_mirrors():
    cfg = kind_config_yaml(["docker.m.daocloud.io"])
    assert "kind: Cluster" in cfg
    assert "containerdConfigPatches" in cfg
    assert "docker.m.daocloud.io" in cfg
    assert "registry.mirrors" in cfg


def test_kind_config_node_image_and_empty_mirrors():
    cfg = kind_config_yaml([], node_image="mirror/kindest/node:v1.31.0")
    assert "mirror/kindest/node:v1.31.0" in cfg
    assert "containerdConfigPatches" not in cfg


def test_cluster_plan_missing_kind_full_sequence(monkeypatch):
    """缺 kind → 完整命令序列：下载→安装→校验→写配置→建群→等节点 Ready。"""
    monkeypatch.setattr(
        "shutil.which", lambda name: "/usr/bin/kubectl" if name == "kubectl" else None)
    plan = cluster_plan({"mirror": {"container_registries": ["m.example.com"]}})
    assert plan["kubectl"] and not plan["kind"]
    cmds = plan["commands"]
    assert any("curl" in c and "m.example" not in c and "kind" in c for c in cmds)
    assert any("chmod +x" in c for c in cmds)
    assert any("kind version" in c for c in cmds)                 # 安装校验
    assert any(c.startswith("cat >") for c in cmds)              # 写 kind 配置
    assert any("kind create cluster" in c for c in cmds)
    assert any("kubectl wait" in c and "Ready" in c for c in cmds)
    assert "m.example.com/kindest/node" in plan["node_image"]     # 节点镜像走加速
    assert "m.example.com" in plan["kind_config"]


def test_cluster_plan_cluster_exists_selfcheck_command(monkeypatch):
    """集群存在 ≠ 可用（kubeconfig 失效实测量次踩坑）——应给出连通性自检建议。"""
    monkeypatch.setattr("shutil.which", lambda name: f"/usr/bin/{name}")
    monkeypatch.setattr("subprocess.run",
                        lambda *a, **kw: type("R", (), {"returncode": 0, "stdout": "kube-prometheus\n",
                                                       "stderr": ""})())
    plan = cluster_plan({})
    assert plan["clusters"] == ["kube-prometheus"]
    assert any("cluster-info" in c for c in plan["commands"])   # 自检而非"直接 apply"


def test_events_semantic_classifies():
    text = (
        "LAST SEEN TYPE REASON OBJECT MESSAGE\n"
        "0s Warning FailedScheduling pod/web-1 0/1 nodes are available: 1 Insufficient cpu.\n"
        "5s Warning ImagePullBackOff pod/web-2 Back-off pulling image quay.io/x\\:1.0\n"
        "30s Warning OOMKilled container/web-3 Memory limit exceeded\n"
        "1m Normal Scheduled pod/web-4 Successfully assigned\n"
    )
    out = events_semantic(text)
    assert any("FailedScheduling" in l and "调度" in l for l in out)
    assert any("ImagePullBackOff" in l and "镜像" in l for l in out)
    assert any("OOMKilled" in l and "内存" in l for l in out)
    # Normal 类事件不被列为可行动建议（无匹配 → 不输出该行）
    assert not any("Successfully" in l for l in out)


def test_k8s_events_degrades_without_kubectl(monkeypatch):
    monkeypatch.setattr("shutil.which", lambda name: None)
    ok, lines = k8s_events("default")
    assert ok and any("未安装 kubectl" in l for l in lines)


def test_k8s_events_query_and_classify(monkeypatch):
    monkeypatch.setattr("shutil.which", lambda name: "/usr/bin/kubectl" if name == "kubectl" else None)
    monkeypatch.setattr(subprocess, "run",
                        lambda *a, **kw: type("R", (), {
                            "returncode": 0,
                            "stdout": "0s Warning CrashLoopBackOff pod/web-1 back-off restarting failed container\n",
                            "stderr": ""})())
    ok, lines = k8s_events("monitoring")
    assert ok and any("CrashLoopBackOff" in l and "崩溃" in l for l in lines)


def test_wait_k8s_pods_ready_transition(monkeypatch):
    """等 Ready 原语：从未就绪 → 就绪（轮询收敛）。"""
    not_ready = (
        '{"items": [{"metadata": {"name": "web-1"}, "status": {"phase": "Pending",'
        ' "containerStatuses": [{"ready": false, "restartCount": 0}]}}]}')
    ready = (
        '{"items": [{"metadata": {"name": "web-1"}, "status": {"phase": "Running",'
        ' "containerStatuses": [{"ready": true, "restartCount": 0}]}}]}')
    calls = {"n": 0}

    def fake_run(argv, *a, **kw):
        calls["n"] += 1
        class R:
            pass
        r = R()
        r.returncode = 0
        r.stdout = ready if calls["n"] >= 2 else not_ready
        r.stderr = ""
        return r

    monkeypatch.setattr(subprocess, "run", fake_run)
    ok, lines = wait_k8s_pods("web", "prod", timeout_s=5, poll_s=0.01)
    assert ok and any("全部 1 Pod Ready" in l for l in lines)


def test_wait_k8s_pods_timeout_summary(monkeypatch):
    not_ready = (
        '{"items": [{"metadata": {"name": "web-1"}, "status": {"phase": "Pending",'
        ' "containerStatuses": [{"ready": false, "restartCount": 2, '
        ' "state": {"waiting": {"reason": "ImagePullBackOff"}}}]}}]}')
    monkeypatch.setattr(subprocess, "run",
                        lambda *a, **kw: type("R", (), {"returncode": 0, "stdout": not_ready,
                                                        "stderr": ""})())
    ok, lines = wait_k8s_pods("web", "prod", timeout_s=0.05, poll_s=0.01)
    assert not ok
    assert any("ImagePullBackOff" in l for l in lines)
    assert any("超时未就绪" in l for l in lines)


def test_env_plan_notes_windows_node_interop(monkeypatch, tmp_path):
    """Windows 版 node（execPath 判定，比 which 可靠）→ env_plan 提示 cmd.exe 语义。"""
    from deployfix.tools.builtin import _env_plan
    from deployfix.tools.ctx import ToolContext

    ctx = ToolContext(project=type("P", (), {"deploy_method": "local"})(),
                      env=type("E", (), {
                          "runtimes": {"node": "v22.19.0"},
                          "runtime_exec": {"node": "/mnt/e/nodejs/node.exe"},
                          "docker_version": "29.7", "compose_version": "5.4",
                          "kubectl_version": None, "helm_version": None})(),
                      session_dir=tmp_path)
    out = _env_plan({}, ctx)
    assert out.ok and "Windows 版" in out.output and "cmd.exe" in out.output
    # which 不可靠（返回 /usr/bin/node）时 execPath 仍能判定
    monkeypatch.setattr("shutil.which", lambda n: "/usr/bin/node")
    out2 = _env_plan({}, ctx)
    assert "Windows 版" in out2.output


def test_env_plan_notes_shell_proxy(monkeypatch, tmp_path):
    """shell 代理环境变量 → env_plan 提示（手动 curl 本机服务需 --noproxy '*'）。"""

    from deployfix.tools.builtin import _env_plan
    from deployfix.tools.ctx import ToolContext

    monkeypatch.setenv("http_proxy", "http://127.0.0.1:7897")
    ctx = ToolContext(project=type("P", (), {"deploy_method": "local"})(),
                      env=type("E", (), {"runtimes": {}, "docker_version": "29.7",
                                         "compose_version": "5.4", "kubectl_version": None,
                                         "helm_version": None})(),
                      session_dir=tmp_path)
    out = _env_plan({}, ctx)
    assert out.ok and "shell 代理" in out.output and "noproxy" in out.output.replace("-", "")
    assert "7897" in out.output


def _fake_env(**over):
    base = {"runtimes": {}, "tools": {}, "runtime_exec": {},
            "docker_version": "29.7", "compose_version": "5.4",
            "kubectl_version": None, "helm_version": None,
            "ports_in_use": [], "free_mem_mb": 8000, "disk_free_gb": 30,
            "env_kind": "wsl", "proxy_env": ""}
    base.update(over)
    return type("E", (), base)()


def _fake_project(method, **over):
    base = {"deploy_method": method, "local_hint": "", "health_targets": []}
    base.update(over)
    return type("P", (), base)()


def test_env_plan_windows_node_and_python_decoupled(tmp_path):
    """v0.8.3：node/python 的 Windows 判定互不交叉（python 走 /mnt 不再误标 node）。"""
    from deployfix.tools.builtin import _env_plan
    from deployfix.tools.ctx import ToolContext

    ctx = ToolContext(project=_fake_project("local", local_hint="node"),
                      env=_fake_env(runtimes={"node": "v22", "python": "3.11"},
                                    runtime_exec={"node": "/usr/bin/node",
                                                  "python": "/mnt/e/python.exe"}),
                      session_dir=tmp_path)
    out = _env_plan({}, ctx)
    assert "node: Windows" not in out.output
    assert "python: Windows" in out.output


def test_env_plan_toolchain_gap_for_gradle(tmp_path):
    """v0.12.0：工具链缺口不再只提示"未安装"，而是给出对齐方案（自动安装/容器兜底）。"""
    from deployfix.tools.builtin import _env_plan
    from deployfix.tools.ctx import ToolContext

    ctx = ToolContext(project=_fake_project("local", local_hint="gradle"),
                      env=_fake_env(runtimes={"java": "21"},
                                    tools={"gradle": None}),   # gradle 缺失
                      session_dir=tmp_path)
    out = _env_plan({}, ctx)
    assert "工具链 Gradle" in out.output
    assert ("自动安装" in out.output) or ("容器" in out.output)
    assert "deployfix tools install gradle" in out.output


def test_env_plan_port_conflict_warning(tmp_path):
    from deployfix.models import HealthTarget
    from deployfix.tools.builtin import _env_plan
    from deployfix.tools.ctx import ToolContext

    ctx = ToolContext(project=_fake_project("local", local_hint="node",
                                            health_targets=[HealthTarget(port=5173)]),
                      env=_fake_env(ports_in_use=[5173, 8080]),
                      session_dir=tmp_path)
    out = _env_plan({}, ctx)
    assert "端口占用冲突: [5173]" in out.output and "残留" in out.output


def test_env_plan_resource_warning_for_k8s_low(tmp_path):
    from deployfix.tools.builtin import _env_plan
    from deployfix.tools.ctx import ToolContext

    ctx = ToolContext(project=_fake_project("k8s"),
                      env=_fake_env(free_mem_mb=1200, disk_free_gb=3),
                      session_dir=tmp_path)
    out = _env_plan({}, ctx)
    assert "资源紧张" in out.output


def test_env_plan_unknown_method_hint(tmp_path):
    from deployfix.tools.builtin import _env_plan
    from deployfix.tools.ctx import ToolContext

    ctx = ToolContext(project=_fake_project("unknown"),
                      env=_fake_env(), session_dir=tmp_path)
    out = _env_plan({}, ctx)
    assert "未识别部署方式" in out.output


def test_registry_has_generic_tools():
    """通用原语挂进默认注册中心（evaluate include_kb=False 也能拿到）。"""
    from deployfix.tools import build_default_registry

    reg = build_default_registry(include_kb=False)
    names = {s["function"]["name"] for s in reg.schemas()}
    assert {"env_plan", "wait_service_ready", "service_events"} <= names


def test_wait_service_ready_port_dispatch(monkeypatch, tmp_path):
    """通用等就绪：compose 形态传 port → 端口轮询（k8s 形态走 Pod 等待）。"""
    from deployfix.tools.builtin import _wait_service_ready
    from deployfix.tools.ctx import ToolContext

    monkeypatch.setattr("deployfix.verify.engine._port_reachable", lambda *a, **kw: True)
    ctx = ToolContext(project=type("P", (), {"deploy_method": "compose"})(),
                      env=type("E", (), {"runtimes": {}})(),
                      session_dir=tmp_path)
    out = _wait_service_ready({"port": 8080}, ctx)
    assert out.ok and "OPEN" in out.output


def test_wait_service_ready_k8s_dispatch(monkeypatch, tmp_path):
    from deployfix.tools.builtin import _wait_service_ready
    from deployfix.tools.ctx import ToolContext

    payload = (
        '{"items": [{"metadata": {"name": "web-1"}, "status": {"phase": "Running",'
        ' "containerStatuses": [{"ready": true, "restartCount": 0}]}}]}')
    monkeypatch.setattr("shutil.which", lambda name: "/usr/bin/kubectl" if name == "kubectl" else None)
    monkeypatch.setattr(subprocess, "run",
                        lambda *a, **kw: type("R", (), {"returncode": 0, "stdout": payload,
                                                        "stderr": ""})())
    ctx = ToolContext(project=type("P", (), {"deploy_method": "k8s"})(),
                      env=type("E", (), {"runtimes": {}})(),
                      session_dir=tmp_path)
    out = _wait_service_ready({"app": "web", "namespace": "prod", "timeout_s": 10}, ctx)
    assert out.ok and "Ready" in out.output


def test_wait_port_ready_timeout(monkeypatch):
    monkeypatch.setattr("deployfix.verify.engine._port_reachable", lambda *a, **kw: False)
    ok, lines = wait_port_ready(8080, timeout_s=0.1, poll_s=0.01)
    assert not ok
    assert any("超时未监听" in l for l in lines)
