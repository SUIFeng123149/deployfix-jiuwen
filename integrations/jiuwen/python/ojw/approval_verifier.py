"""Receive the launcher's public, independently checked deployment evidence."""
from __future__ import annotations

import hashlib
import importlib.util
import json
import os
import pathlib
from collections.abc import Mapping


KEY_ENV = "DEPLOYFIX_N5_KEYFILE"
PROOF_ENV = "DEPLOYFIX_N5_PROOF_SESSION"
STAGED_RECEIPT_ENV = "DEPLOYFIX_JIUWEN_STAGED_APPROVAL"
STAGED_VERSION_ENV = "DEPLOYFIX_JIUWEN_STAGED_KEY_VERSION"
STAGED_PROOF_ENV = "DEPLOYFIX_JIUWEN_STAGED_RECEIPT_PROOF"
LAUNCHER_ENV = "DEPLOYFIX_N5_SIGNED_LAUNCH"
ARGV_ENV = "DEPLOYFIX_N5_LAUNCHER_ARGS"
CHILD_PROOF_ARM = "DEPLOYFIX_N5_PROOF_SESSION_ARM"
SCRUBBED_ENV = (
    KEY_ENV,
    PROOF_ENV,
    "DEPLOYFIX_N5_DEPLOY_RECEIPT",
    "DEPLOYFIX_N5_DEPLOY_RECEIPT_PATH",
    "DEPLOYFIX_N5_LAUNCHER_ARGS",
    "DEPLOYFIX_N5_TEST_TOKEN_FILE",
    STAGED_RECEIPT_ENV,
    STAGED_VERSION_ENV,
    STAGED_PROOF_ENV,
)


def _same_path(left: object, right: object) -> bool:
    if not isinstance(left, str) or not isinstance(right, str):
        return False
    return os.path.normcase(os.path.abspath(left)) == os.path.normcase(
        os.path.abspath(right))


def _expected_command(binary: str, project: pathlib.Path, argv: list[str]) -> list[str]:
    if (len(argv) < 6 or argv[:3] != ["docker", "compose", "-f"] or
            argv[-3:] != ["up", "-d", "--build"]):
        raise ValueError("deployment argv is not the fixed compose command")
    middle = argv[2:-3]
    if len(middle) % 2:
        raise ValueError("deployment argv has a malformed compose file set")
    files = [pathlib.Path(item) for index, item in enumerate(middle)
             if index % 2 == 1]
    if not files or any(item != "-f" for item in middle[::2]):
        raise ValueError("deployment argv has a malformed compose file set")
    primary = project / "docker-compose.yml"
    if not primary.is_file():
        primary = project / "compose.yaml"
    if not primary.is_file():
        raise ValueError("deployment project has no primary Compose file")
    expected_files = [primary]
    expected_files.extend(
        project / name for name in (
            "docker-compose.override.yml", "docker-compose.override.yaml",
            "compose.override.yml", "compose.override.yaml")
        if (project / name).is_file())
    if len(files) != len(expected_files) or not all(
            _same_path(str(left), str(right))
            for left, right in zip(files, expected_files)):
        raise ValueError("deployment Compose file set changed")
    expected = ["docker", "compose"]
    for file in expected_files:
        expected.extend(["-f", str(file)])
    return [binary, "--project-root", str(project), *expected, "up", "-d", "--build"]


def _load_launcher() -> object:
    path = pathlib.Path(__file__).with_name("approval_launcher.py")
    spec = importlib.util.spec_from_file_location("_deployfix_n5_launcher", path)
    if spec is None or spec.loader is None:
        raise ValueError("launcher verifier is unavailable")
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def verify_deployment_launch(command: list[str], child_env: Mapping[str, str],
                             source_env: Mapping[str, str],
                             runtime_argv: list[str], project: pathlib.Path) -> bool:
    """Verify the complete one-use capability after temp evidence is removed.

    `source_env` is the process environment rather than `child_env` for all key
    material: the child must never receive either key or proof paths.
    """
    launcher = _load_launcher()
    raw_launcher = source_env.get(launcher.LAUNCHER_RECEIPT_ENV, "").strip()
    raw_deploy = source_env.get(launcher.DEPLOY_RECEIPT_ENV, "").strip()
    key_path = source_env.get(launcher.KEY_ENV, "").strip()
    proof_path = source_env.get(launcher.PROOF_ENV, "").strip()
    if not all((raw_launcher, raw_deploy, key_path, proof_path)):
        raise ValueError("signed deployment evidence is missing")
    key = launcher._read_key(pathlib.Path(key_path).resolve(strict=True))
    deploy = launcher._decode(raw_deploy, key, launcher.DEPLOY_ACTION)
    config = launcher._decode(raw_launcher.splitlines()[0], key,
                              launcher.DEPLOY_ACTION)
    proof, proof_argv = launcher._decode_proof(
        pathlib.Path(proof_path).resolve(strict=True), key)
    if not _same_path(config.get("target"), project):
        raise ValueError("launcher target does not match the deployment")
    if config.get("argv") != runtime_argv:
        raise ValueError("launcher command does not match runtime argv")
    launcher._validate_target(project, deploy.get("target"), deploy.get("argv", []))
    if not _same_path(proof.get("target"), deploy.get("target")):
        raise ValueError("proof target does not match deployment")
    if proof_argv != deploy.get("argv"):
        raise ValueError("proof argv does not match deployment")
    if proof.get("proof") != launcher._trust_marker(deploy, key):
        raise ValueError("proof marker does not match deployment")
    binary = command[0]
    if command != _expected_command(binary, project, deploy["argv"]):
        raise ValueError("deployment command is not the fixed sandboxed process")
    expected_launcher = json.dumps(
        config, ensure_ascii=False, separators=(",", ":"))
    if child_env.get(LAUNCHER_ENV) != expected_launcher:
        raise ValueError("launcher receipt was not staged precisely")
    if child_env.get(ARGV_ENV) != "\n".join(runtime_argv):
        raise ValueError("runtime launcher argv was not staged precisely")
    if child_env.get(STAGED_RECEIPT_ENV) != json.dumps(
            deploy, ensure_ascii=False, separators=(",", ":")):
        raise ValueError("deployment receipt was not staged precisely")
    if child_env.get(STAGED_VERSION_ENV) != launcher.KEY_VERSION:
        raise ValueError("key version was not staged precisely")
    if child_env.get(STAGED_PROOF_ENV) != deploy.get("proof"):
        raise ValueError("deployment proof was not staged precisely")
    if child_env.get(CHILD_PROOF_ARM) != "1":
        raise ValueError("child proof session is not armed")
    if any(child_env.get(key) for key in SCRUBBED_ENV):
        raise ValueError("child received key or proof paths")
    for path in (
            pathlib.Path(proof_path),
            pathlib.Path(launcher.StagedReceiptPath(key_path)),
            pathlib.Path(launcher.StagedReceiptPath(key_path) + ".acl")):
        if path.exists():
            raise ValueError("temporary deployment evidence was not removed")
    return True
