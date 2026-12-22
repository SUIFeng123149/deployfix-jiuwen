"""V2.1 云原生：helm/k8s 检测、清单解析、验证探针与 check 探针单测。"""

from __future__ import annotations

import subprocess

from deployfix.intake.deploy_detect import (
    detect_deploy_method,
    find_helm_chart,
    find_k8s_manifests,
)
from deployfix.intake.discover import prepare_project
from deployfix.intake.k8s_parse import parse_workloads
from deployfix.verify.engine import _parse_pod_states, verify_helm, verify_k8s

DEPLOY_YAML = """\
apiVersion: apps/v1
kind: Deployment
metadata:
  name: web
  namespace: prod
spec:
  selector:
    matchLabels: {app: web}
  template:
    metadata:
      labels: {app: web}
    spec:
      containers:
        - name: web
          image: nginx:1.25
"""


def test_helm_chart_detected(tmp_path):
    (tmp_path / "Chart.yaml").write_text("name: myapp\n", encoding="utf-8")
    (tmp_path / "values.yaml").write_text("replicaCount: 1\n", encoding="utf-8")
    assert find_helm_chart(tmp_path) is not None
    assert detect_deploy_method(tmp_path)[0] == "helm"


def test_helm_chart_in_subdir(tmp_path):
    chart = tmp_path / "deploy" / "helm" / "myapp"
    chart.mkdir(parents=True)
    (chart / "Chart.yaml").write_text("name: myapp\n", encoding="utf-8")
    (chart / "templates").mkdir()
    (chart / "templates" / "deploy.yaml").write_text(DEPLOY_YAML, encoding="utf-8")
    assert find_helm_chart(tmp_path) is not None
    assert detect_deploy_method(tmp_path)[0] == "helm"


def test_helm_chart_in_charts_dir(tmp_path):
    """monorepo 常见布局：charts/<app>/Chart.yaml（如 faas-netes / bitnami）。"""
    chart = tmp_path / "charts" / "myapp"
    chart.mkdir(parents=True)
    (chart / "Chart.yaml").write_text("name: myapp\n", encoding="utf-8")
    (chart / "values.yaml").write_text("replicaCount: 1\n", encoding="utf-8")
    assert detect_deploy_method(tmp_path)[0] == "helm"


def test_k8s_manifests_content_check(tmp_path):
    k8s = tmp_path / "k8s"
    k8s.mkdir()
    (k8s / "deployment.yaml").write_text(DEPLOY_YAML, encoding="utf-8")
    (k8s / "README.md").write_text("kind: Deployment（仅为注释）\n", encoding="utf-8")
    (tmp_path / "notes.yaml").write_text("kind: ConfigMap\n", encoding="utf-8")
    hits = find_k8s_manifests(tmp_path)
    assert len(hits) == 1 and hits[0].name == "deployment.yaml"
    assert detect_deploy_method(tmp_path)[0] == "k8s"


def test_k8s_priority_over_local(tmp_path):
    (tmp_path / "package.json").write_text("{}", encoding="utf-8")
    k8s = tmp_path / "manifests"
    k8s.mkdir()
    (k8s / "app.yaml").write_text(DEPLOY_YAML, encoding="utf-8")
    assert detect_deploy_method(tmp_path)[0] == "k8s"


def test_parse_workloads_multidoc_dedupe(tmp_path):
    f = tmp_path / "all.yaml"
    f.write_text(DEPLOY_YAML + "\n---\n" + DEPLOY_YAML.replace("web", "web"), encoding="utf-8")
    sts = DEPLOY_YAML.replace("kind: Deployment", "kind: StatefulSet").replace("web", "db")
    f.write_text(f.read_text(encoding="utf-8") + "\n---\n" + sts, encoding="utf-8")
    ws = parse_workloads([f])
    assert {(w["name"], w["kind"], w["namespace"]) for w in ws} == {
        ("web", "Deployment", "prod"), ("db", "StatefulSet", "prod")}


def test_parse_workloads_skips_helm_templates(tmp_path):
    tmpl = tmp_path / "templates"
    tmpl.mkdir()
    f = tmpl / "deploy.yaml"
    f.write_text(DEPLOY_YAML.replace("name: web", "name: {{ .Release.Name }}"), encoding="utf-8")
    assert parse_workloads([f]) == []


def test_profile_health_targets_k8s(tmp_path):
    k8s = tmp_path / "k8s"
    k8s.mkdir()
    (k8s / "app.yaml").write_text(DEPLOY_YAML, encoding="utf-8")
    profile = prepare_project(str(tmp_path))
    assert profile.deploy_method == "k8s"
    t = next(x for x in profile.health_targets if x.k8s_app)
    assert t.k8s_app == "web" and t.k8s_namespace == "prod"
    assert any("V2.1" in w for w in profile.warnings)


# ── 验证探针 ───────────────────────────────────────────────────────────────

def test_parse_pod_states():
    text = ('{"items": [{"metadata": {"name": "web-1"}, "status": {"phase": "Running",'
            ' "containerStatuses": [{"ready": true, "restartCount": 0}]}},'
            '{"metadata": {"name": "web-2"}, "status": {"phase": "Running",'
            ' "containerStatuses": [{"ready": false, "restartCount": 3,'
            ' "state": {"waiting": {"reason": "CrashLoopBackOff"}}}]}}]}')
    pods = _parse_pod_states(text)
    assert pods[0]["ready"] is True
    assert pods[1]["ready"] is False
    assert pods[1]["waiting_reason"] == "CrashLoopBackOff"
    assert _parse_pod_states("not json") == []


def _fake_run_factory(stdout, returncode=0, stderr=""):
    def fake_run(argv, *a, **kw):
        class R:
            pass
        r = R()
        r.returncode = returncode
        r.stdout = stdout
        r.stderr = stderr
        return r
    return fake_run


def test_verify_k8s_ready_and_crashloop(monkeypatch):
    monkeypatch.setattr("shutil.which", lambda name: "/usr/bin/kubectl" if name == "kubectl" else None)
    ready = _fake_run_factory(
        '{"items": [{"metadata": {"name": "web-1"}, "status": {"phase": "Running",'
        ' "containerStatuses": [{"ready": true, "restartCount": 0}]}}]}')
    monkeypatch.setattr(subprocess, "run", ready)
    t = type("T", (), {"k8s_app": "web", "k8s_namespace": "prod", "port": None})
    ok, lines = verify_k8s([t()])
    assert ok and any("Ready" in l for l in lines)

    crash = _fake_run_factory(
        '{"items": [{"metadata": {"name": "web-1"}, "status": {"phase": "Running",'
        ' "containerStatuses": [{"ready": false, "restartCount": 4,'
        ' "state": {"waiting": {"reason": "CrashLoopBackOff"}}}]}}]}')
    monkeypatch.setattr(subprocess, "run", crash)
    ok, lines = verify_k8s([t()])
    assert not ok and any("CrashLoopBackOff" in l for l in lines)


def test_verify_k8s_matches_app_kubernetes_name_label(monkeypatch):
    """kube-prometheus 等用 app.kubernetes.io/name 标签：按名称为 web 的 pod 也要匹配上。"""
    monkeypatch.setattr("shutil.which", lambda name: "/usr/bin/kubectl" if name == "kubectl" else None)
    monkeypatch.setattr(subprocess, "run", _fake_run_factory(
        '{"items": ['
        '{"metadata": {"name": "grafana-abc", "labels": {"app.kubernetes.io/name": "grafana"}},'
        ' "status": {"phase": "Running", "containerStatuses": [{"ready": true, "restartCount": 0}]}},'
        '{"metadata": {"name": "other-xyz", "labels": {"app": "other"}},'
        ' "status": {"phase": "Running", "containerStatuses": [{"ready": true, "restartCount": 0}]}}'
        ']}'))
    t = type("T", (), {"k8s_app": "grafana", "k8s_namespace": "monitoring", "port": None})
    ok, lines = verify_k8s([t()])
    assert ok
    assert any("grafana-abc" in l for l in lines)
    assert not any("other-xyz" in l for l in lines)


def test_verify_k8s_degrades_without_kubectl(monkeypatch):
    monkeypatch.setattr("shutil.which", lambda name: None)
    ok, lines = verify_k8s([type("T", (), {"k8s_app": "web", "k8s_namespace": "default",
                                           "port": None})()])
    assert ok                      # 环境限制不算部署失败
    assert any("未安装 kubectl" in l for l in lines)


def test_verify_k8s_connect_error_degrades(monkeypatch):
    monkeypatch.setattr("shutil.which", lambda name: "/usr/bin/kubectl" if name == "kubectl" else None)
    monkeypatch.setattr(subprocess, "run",
                        _fake_run_factory("", returncode=1,
                                          stderr="The connection to the server localhost:8080 was refused"))
    ok, lines = verify_k8s([type("T", (), {"k8s_app": "web", "k8s_namespace": "default",
                                           "port": None})()])
    assert ok and any("集群不可达" in l for l in lines)


def test_verify_helm_states(monkeypatch):
    monkeypatch.setattr("shutil.which", lambda name: "/usr/bin/helm" if name == "helm" else None)
    monkeypatch.setattr(subprocess, "run", _fake_run_factory(
        '[{"name": "app", "namespace": "prod", "status": "deployed"},'
        '{"name": "migrator", "namespace": "prod", "status": "failed"}]'))
    ok, lines = verify_helm()
    assert not ok and any("deployed ✓" in l for l in lines) and any("failed ✗" in l for l in lines)
    assert any("migrator" in l for l in lines)


def test_verify_helm_degrades_without_helm(monkeypatch):
    monkeypatch.setattr("shutil.which", lambda name: None)
    ok, lines = verify_helm()
    assert ok and any("未安装 helm" in l for l in lines)


# ── check 探针 ─────────────────────────────────────────────────────────────

def test_check_init_k8s_probes(tmp_path):
    from deployfix.checker import init_check
    from deployfix.models import HealthTarget, ProjectProfile

    profile = ProjectProfile(root=tmp_path, deploy_method="k8s",
                             health_targets=[HealthTarget(k8s_app="web",
                                                          k8s_namespace="prod")])
    init_check(profile)
    text = (tmp_path / "deployfix-check.yml").read_text(encoding="utf-8")
    assert "type: k8s_pods" in text and "app: web" in text and "namespace: prod" in text

    helm_profile = ProjectProfile(root=tmp_path, deploy_method="helm")
    init_check(helm_profile)
    assert "type: helm_releases" in (tmp_path / "deployfix-check.yml").read_text(encoding="utf-8")


def test_check_run_k8s_probe(monkeypatch, tmp_path):
    from deployfix.checker import init_check, run_check
    from deployfix.models import HealthTarget, ProjectProfile

    profile = ProjectProfile(root=tmp_path, deploy_method="k8s",
                             health_targets=[HealthTarget(k8s_app="web", k8s_namespace="prod")])
    init_check(profile)
    monkeypatch.setattr(subprocess, "run", _fake_run_factory(
        '{"items": [{"metadata": {"name": "web-1"}, "status": {"phase": "Running",'
        ' "containerStatuses": [{"ready": true, "restartCount": 0}]}}]}'))
    ok, lines = run_check(tmp_path)
    assert ok and any("Ready" in l for l in lines)
