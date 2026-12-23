"""The N5 launcher is a capability boundary, not a path formatter."""
from __future__ import annotations

import importlib.util
import json
import pathlib
import sys
from datetime import datetime, timedelta, timezone

import pytest

ROOT = pathlib.Path(__file__).resolve().parents[1]
LAUNCHER_PATH = ROOT / "ojw" / "approval_launcher.py"


def _load_module():
    spec = importlib.util.spec_from_file_location(
        "approval_launcher_test", LAUNCHER_PATH,
        submodule_search_locations=[str(LAUNCHER_PATH.parent)])
    assert spec is not None and spec.loader is not None
    module = importlib.util.module_from_spec(spec)
    sys.modules[spec.name] = module
    spec.loader.exec_module(module)
    return module


def _fixture(tmp_path):
    module = _load_module()
    cache = tmp_path / "cache"
    cache.mkdir()
    project = tmp_path / "project"
    project.mkdir()
    (project / "docker-compose.yml").write_text(
        "services:\n  app:\n    image: busybox:1.36\n", encoding="utf-8")
    key = "test-key-" + "a1" * 32
    key_path = cache / "test-deploy-key"
    key_path.write_text(json.dumps({"version": "local-v1", "key": key}),
                        encoding="utf-8")
    compose = ["docker", "compose", "-f",
               str(project / "docker-compose.yml"), "up", "-d", "--build"]
    deploy = _bound(module, str(project), compose, key)
    deploy_raw = deploy.json()
    launcher_raw = deploy.launcher.json()
    launcher_argv = list(deploy.launcher_argv)
    proof_path = cache / "proof.json"
    now = datetime.now(timezone.utc)
    proof_path.write_text(json.dumps({
        "schema": module.PROOF_SCHEMA, "version": module.KEY_VERSION,
        "target": deploy.Target, "argv": deploy.Argv,
        "issued_at": now.isoformat(),
        "expires_at": (now + timedelta(minutes=4)).isoformat(),
        "proof": module._trust_marker(deploy, key),
    }), encoding="utf-8")
    deploy_path = str(key_path) + ".approval-spec.json"
    pathlib.Path(deploy_path).write_text(deploy_raw, encoding="utf-8")
    acl_path = pathlib.Path(str(deploy_path) + ".acl")
    acl_path.write_text("current-user-only\n", encoding="utf-8")
    env = {
        module.KEY_ENV: str(key_path),
        module.LAUNCHER_RECEIPT_ENV: launcher_raw,
        module.DEPLOY_RECEIPT_ENV: deploy_raw,
        module.PROOF_ENV: str(proof_path),
        module.HARNESS_ENV: "1",
        module.CHILD_SANDBOX: "1",
    }
    return (module, project, cache, proof_path, deploy,
            pathlib.Path(deploy_path), acl_path, env, launcher_argv)


def _bound(module, target, argv, key):
    """Build a receipt with the test-only HMAC compatibility helper."""
    from tests.test_approval_launcher_helpers import make_receipt
    return make_receipt(module, target, argv, key)


def _rejected(module, call):
    with pytest.raises((module.LaunchError, OSError)):
        call()


def test_stage_consumes_temp_evidence_and_scrubs_child_secrets(tmp_path):
    module, project, _cache, proof, identity, deploy, acl, env, argv = _fixture(tmp_path)
    expected_argv = list(identity.Argv)
    seen = {}

    def verify(command, child, source, runtime_argv, target):
        seen.update(command=command, child=child, source=source,
                    runtime_argv=runtime_argv, target=target)

    module.approval_verifier.verify_deployment_launch = verify
    child = module.prepare_stage(deploy, env, project, argv)
    assert seen["target"] == project
    assert seen["command"][0].endswith("deployfix-mcp.exe")
    assert seen["runtime_argv"] == expected_argv
    assert module.KEY_ENV not in child
    assert module.PROOF_ENV not in child
    assert module.DEPLOY_RECEIPT_ENV not in child
    assert "DEPLOYFIX_N5_TEST_TOKEN_FILE" not in child
    assert child[module.CHILD_PROOF_ARM] == "1"
    assert child["DEPLOYFIX_N5_SIGNED_LAUNCH"]
    assert not proof.exists()
    assert not deploy.exists()
    assert not acl.exists()


def test_launcher_rejects_missing_key_and_proof(tmp_path):
    module, project, _cache, _proof, _identity, deploy, _acl, env, argv = _fixture(tmp_path)
    for name in (module.KEY_ENV, module.PROOF_ENV):
        variant = dict(env)
        variant.pop(name)
        _rejected(module, lambda: module.prepare_stage(
        deploy, variant, project, argv))


def test_launcher_rejects_exact_launcher_replay(tmp_path):
    module, project, _cache, _proof, _identity, deploy, _acl, env, argv = _fixture(tmp_path)
    module.approval_verifier.verify_deployment_launch = lambda *args: True
    module.prepare_stage(deploy, env, project, argv)
    _rejected(module, lambda: module.prepare_stage(
        deploy, env, project, argv))


def test_launcher_rejects_changed_project_compose_set(tmp_path):
    module, project, _cache, _proof, _identity, deploy, _acl, env, argv = _fixture(tmp_path)
    module.approval_verifier.verify_deployment_launch = lambda *args: True
    (project / "docker-compose.override.yml").write_text(
        "services: {}\n", encoding="utf-8")
    _rejected(module, lambda: module.prepare_stage(
        deploy, env, project, argv))


def test_launcher_rejects_unrelated_command_or_launcher(tmp_path):
    module, project, _cache, _proof, _identity, deploy, _acl, env, argv = _fixture(tmp_path)
    module.approval_verifier.verify_deployment_launch = lambda *args: True
    argv = argv[1:]
    changed = list(argv)
    changed[5] = "rm"
    _rejected(module, lambda: module.prepare_stage(deploy, env, project, changed))


def test_deploy_path_cannot_alias_key_or_proof(tmp_path):
    module, project, _cache, proof, _identity, _deploy, _acl, env, argv = _fixture(tmp_path)
    module.approval_verifier.verify_deployment_launch = lambda *args: True
    _rejected(module, lambda: module.prepare_stage(proof, env, project, argv))
