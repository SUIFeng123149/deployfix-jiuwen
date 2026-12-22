"""N5 test-only launcher for one exact, user-approved Compose deployment.

The Skill can construct this process and its arguments, but cannot obtain a
launcher capability that binds those exact arguments. This launcher verifies
that capability, checks the independently signed deployment receipt and proof
session, then replaces itself with the fixed deployfix-mcp command.
"""
from __future__ import annotations

import hashlib
import json
import os
import pathlib
import re
import sys
import traceback
from datetime import datetime, timedelta, timezone
from typing import Mapping

from . import approval_verifier


DEPLOY_ACTION = "deployfix-check deploy"
SCHEMA = "deployfix-approval-v2"
PROOF_SCHEMA = "deployfix-proof-session-v1"
KEY_VERSION = "local-v1"
KEY_ENV = "DEPLOYFIX_N5_KEYFILE"
LAUNCHER_RECEIPT_ENV = "DEPLOYFIX_N5_SIGNED_LAUNCH"
DEPLOY_RECEIPT_ENV = "DEPLOYFIX_N5_DEPLOY_RECEIPT"
PROOF_ENV = "DEPLOYFIX_N5_PROOF_SESSION"
STAGED_RECEIPT_ENV = "DEPLOYFIX_JIUWEN_STAGED_APPROVAL"
STAGED_VERSION_ENV = "DEPLOYFIX_JIUWEN_STAGED_KEY_VERSION"
STAGED_PROOF_ENV = "DEPLOYFIX_JIUWEN_STAGED_RECEIPT_PROOF"
CHILD_PROOF_ARM = "DEPLOYFIX_N5_PROOF_SESSION_ARM"
CHILD_SANDBOX = "DEPLOYFIX_JIUWEN_SANDBOX"
HARNESS_ENV = "DEPLOYFIX_N5_TEST_HARNESS"
SCRUBBED_ENV = (
    KEY_ENV,
    LAUNCHER_RECEIPT_ENV,
    "DEPLOYFIX_JIUWEN_MCP_APPROVAL",
    "DEPLOYFIX_N5_DEPLOY_ROOT",
    "DEPLOYFIX_JIUWEN_MCP_APPROVAL_HMAC_KEY",
    "DEPLOYFIX_N5_LAUNCHER_ARGS",
    "DEPLOYFIX_N5_LAUNCHER_ARGS_FILE",
    "DEPLOYFIX_N5_DEPLOY_RECEIPT_PATH",
    PROOF_ENV,
    STAGED_RECEIPT_ENV,
    STAGED_VERSION_ENV,
    STAGED_PROOF_ENV,
    CHILD_PROOF_ARM,
)


class LaunchError(RuntimeError):
    pass


def prepare_stage(deploy_path: pathlib.Path, source_env: Mapping[str, str],
                  project: pathlib.Path, expected_argv: list[str]
                  ) -> dict[str, str]:
    """Consume source evidence and return only the public child capability."""
    key_path_value = source_env.get(KEY_ENV, "").strip()
    raw_launcher = source_env.get(LAUNCHER_RECEIPT_ENV, "").strip()
    raw_deploy = source_env.get(DEPLOY_RECEIPT_ENV, "").strip()
    proof_path_value = source_env.get(PROOF_ENV, "").strip()
    if not key_path_value or not raw_launcher or not raw_deploy or not proof_path_value:
        raise LaunchError("approval evidence is incomplete")
    key_path = pathlib.Path(key_path_value).expanduser().resolve(strict=True)
    proof_path = pathlib.Path(proof_path_value).expanduser().resolve(strict=True)
    if proof_path.parent != key_path.parent:
        raise LaunchError("approval evidence is in the wrong cache")
    deploy_resolved = deploy_path.expanduser().resolve(strict=True)
    if deploy_resolved.parent != key_path.parent:
        raise LaunchError("deployment receipt is in the wrong cache")
    if key_path == deploy_resolved or proof_path == deploy_resolved:
        raise LaunchError("deployment receipt path aliases live evidence")
    key = _read_key(key_path)
    launcher = _decode(raw_launcher.splitlines()[0], key, DEPLOY_ACTION)
    deploy = _decode(raw_deploy, key, DEPLOY_ACTION)
    proof, proof_argv = _decode_proof(proof_path, key)

    if (launcher["target"] != deploy["target"] or
            _canonical_path(str(launcher["target"])) != _canonical_path(str(project)) or
            launcher["argv"] != expected_argv):
        raise LaunchError("launcher capability does not match this invocation")
    _validate_target(project, deploy["target"], [str(item) for item in deploy["argv"]])
    if (proof["target"] != deploy["target"] or proof_argv != deploy["argv"] or
            proof["proof"] != _trust_marker(deploy, key)):
        raise LaunchError("proof session does not match the deployment receipt")

    child_env = {key_name: value for key_name, value in source_env.items()
                 if key_name not in SCRUBBED_ENV and not key_name.startswith(
                     "DEPLOYFIX_N5_")}
    child_env["PYTHONUNBUFFERED"] = "1"
    child_env[LAUNCHER_RECEIPT_ENV] = json.dumps(
        launcher, ensure_ascii=False, separators=(",", ":"))
    child_env["DEPLOYFIX_N5_LAUNCHER_ARGS"] = "\n".join(expected_argv)
    runtime_env = {key_name: value for key_name, value in source_env.items()
                   if not key_name.startswith("DEPLOYFIX_N5_")}
    if str(runtime_env.get(CHILD_SANDBOX, "")).lower() not in ("1", "true", "yes"):
        child_env.pop(CHILD_SANDBOX, None)
    child_env.update({
        CHILD_PROOF_ARM: "1",
        "DEPLOYFIX_N5_TEST_HARNESS": "1",
    })

    for path in (proof_path, deploy_resolved,
                 pathlib.Path(str(deploy_resolved) + ".acl")):
        try:
            path.unlink()
        except FileNotFoundError:
            pass
    approval_verifier.verify_deployment_launch(
        [str(item) for item in expected_argv],
        child_env,
        source_env,
        [str(item) for item in deploy["argv"]],
        project,
    )
    return child_env


def _canonical_path(value: str) -> str:
    if os.name == "nt":
        drive_relative = re.match(r"^([A-Za-z]):(?![\\/])", value)
        if drive_relative:
            value = f"{drive_relative.group(1)}:/{value[2:]}"
    return os.path.normcase(os.path.abspath(os.path.expanduser(value)))


def _sha256(value: str) -> str:
    return hashlib.sha256(value.encode("utf-8")).hexdigest()


def _preimage(receipt: Mapping[str, object]) -> str:
    parts = [
        str(receipt["schema"]),
        str(receipt["version"]),
        str(receipt["id"]),
        str(receipt["action"]),
        str(receipt["target"]),
        str(receipt["method"]),
        *[str(item) for item in receipt["argv"]],
        str(receipt["command_sha256"]),
        str(receipt["nonce"]),
        str(receipt["issued_at"]),
        str(receipt["expires_at"]),
        str(receipt["token_sha256"]),
    ]
    return "\n".join(json.dumps(part, ensure_ascii=False) for part in parts)


def _proof(receipt: Mapping[str, object], key: str) -> str:
    canonical = json.dumps({"Canonical": _preimage(receipt), "Key": key},
                           ensure_ascii=False, separators=(",", ":"))
    return _sha256(canonical)


def _trust_marker(receipt: Mapping[str, object], key: str) -> str:
    return "deployfix-approval-trust-v1:" + _sha256(
        f"{receipt['key_version']}\x00{receipt['target']}\x00{key}")


def _read_key(path: pathlib.Path) -> str:
    try:
        payload = json.loads(path.read_text(encoding="utf-8"))
        key = payload["key"]
        version = payload["version"]
    except (OSError, KeyError, TypeError, ValueError) as exc:
        raise LaunchError("approval key is unavailable") from exc
    if (not isinstance(key, str) or len(key) < 32 or
            version != KEY_VERSION):
        raise LaunchError("approval key is invalid")
    return key


def _decode(raw: str, key: str, action: str) -> dict[str, object]:
    try:
        receipt = json.loads(raw)
    except (TypeError, ValueError) as exc:
        raise LaunchError("approval receipt is malformed") from exc
    if not isinstance(receipt, dict):
        raise LaunchError("approval receipt is malformed")
    argv = receipt.get("argv")
    required = ("id", "action", "target", "method", "command_sha256",
                "nonce", "issued_at", "expires_at", "token_sha256", "proof")
    if (receipt.get("schema") != SCHEMA or receipt.get("version") != 1 or
            receipt.get("key_version") != KEY_VERSION or
            receipt.get("action") != action or
            not isinstance(argv, list) or not argv or
            not all(isinstance(item, str) and item for item in argv) or
            not all(isinstance(receipt.get(name), str) and receipt.get(name)
                    for name in required)):
        raise LaunchError("approval receipt is incomplete")
    command = {"Target": str(receipt["target"]),
               "Method": str(receipt["method"]),
               "Argv": argv}
    command_hash = "sha256:" + _sha256(
        json.dumps(command, ensure_ascii=False, separators=(",", ":")))
    try:
        issued = datetime.fromisoformat(str(receipt["issued_at"]).replace("Z", "+00:00"))
        expires = datetime.fromisoformat(
            str(receipt["expires_at"]).replace("Z", "+00:00"))
        now = datetime.now(timezone.utc)
    except ValueError as exc:
        raise LaunchError("approval receipt has an invalid time") from exc
    if (command_hash != receipt["command_sha256"] or issued > now or
            now >= expires or expires - issued > timedelta(minutes=10)):
        raise LaunchError("approval receipt has an invalid command or lifetime")
    if receipt["token_sha256"] != _sha256(str(receipt["nonce"])):
        raise LaunchError("approval receipt does not match its token")
    if receipt["proof"] != _proof(receipt, key):
        raise LaunchError("approval receipt proof mismatch")
    return receipt


def _decode_proof(path: pathlib.Path, key: str
                  ) -> tuple[dict[str, object], list[str]]:
    try:
        session = json.loads(path.read_text(encoding="utf-8"))
    except (OSError, TypeError, ValueError) as exc:
        raise LaunchError("proof session is unavailable") from exc
    if not isinstance(session, dict):
        raise LaunchError("proof session is malformed")
    argv = session.get("argv")
    target = session.get("target")
    try:
        issued = datetime.fromisoformat(
            str(session["issued_at"]).replace("Z", "+00:00"))
        expires = datetime.fromisoformat(
            str(session["expires_at"]).replace("Z", "+00:00"))
        now = datetime.now(timezone.utc)
    except (KeyError, ValueError) as exc:
        raise LaunchError("proof session has an invalid time") from exc
    if (session.get("schema") != PROOF_SCHEMA or session.get("version") != KEY_VERSION or
            not isinstance(target, str) or not isinstance(argv, list) or
            not argv or not all(isinstance(item, str) and item for item in argv) or
            issued > now or now >= expires or
            expires - issued > timedelta(minutes=5)):
        raise LaunchError("proof session is invalid or expired")
    return session, argv


def _require_harness(env: Mapping[str, str]) -> None:
    if env.get(HARNESS_ENV) != "1":
        raise LaunchError("N5 launcher is test-only")


def _clean_project(path: pathlib.Path) -> pathlib.Path:
    try:
        project = path.resolve(strict=True)
    except OSError as exc:
        raise LaunchError("approval target is unavailable") from exc
    if not project.is_dir():
        raise LaunchError("approval target is not a directory")
    return project


def _validate_target(project: pathlib.Path, target: object,
                     argv: list[str]) -> None:
    if not isinstance(target, str) or _canonical_path(target) != _canonical_path(
            str(project)):
        raise LaunchError("approval target mismatch")
    names = ("docker-compose.yml", "compose.yaml")
    primary = next((project / name for name in names if (project / name).is_file()), None)
    if primary is None:
        raise LaunchError("approval project has no supported Compose file")
    files = [primary]
    files.extend(project / name for name in (
        "docker-compose.override.yml", "docker-compose.override.yaml",
        "compose.override.yml", "compose.override.yaml")
                 if (project / name).is_file())
    expected = ["docker", "compose"]
    for file in files:
        expected.extend(["-f", str(file.resolve())])
    expected.extend(["up", "-d", "--build"])
    if len(argv) != len(expected) or not all(
            os.path.normcase(left) == os.path.normcase(right)
            for left, right in zip(argv, expected, strict=True)):
        raise LaunchError("approval Compose set changed")


def launch(argv: list[str] | None = None,
           env: Mapping[str, str] | None = None) -> int:
    actual_argv = list(sys.argv if argv is None else argv)
    source_env = os.environ if env is None else env
    _require_harness(source_env)
    if (len(actual_argv) < 11 or
            pathlib.Path(actual_argv[1]).name != "approval_launcher.py" or
            actual_argv[3] != "--project-root"):
        raise LaunchError("launcher arguments are incomplete")
    project = _clean_project(pathlib.Path(actual_argv[4]))
    compose_argv = actual_argv[5:]
    if (len(compose_argv) < 6 or
            [os.path.normcase(item) for item in compose_argv[:3]] != [
                os.path.normcase(item) for item in ("docker", "compose", "-f")]):
        raise LaunchError("deployment command is invalid")

    deploy_path_value = source_env.get("DEPLOYFIX_N5_DEPLOY_RECEIPT_PATH", "").strip()
    if not deploy_path_value:
        raise LaunchError("deployment receipt path is unavailable")
    deploy_path = pathlib.Path(deploy_path_value).expanduser().resolve(strict=True)
    try:
        child_env = prepare_stage(deploy_path, source_env, project,
                                  actual_argv[1:])
    except (OSError, ImportError, LaunchError, TypeError, ValueError) as exc:
        raise LaunchError("N5 deployment verifier rejected the child") from exc
    command = [actual_argv[2], "--project-root", str(project), *compose_argv]
    try:
        os.execvpe(command[0], command, child_env)
    except OSError as exc:
        raise LaunchError("MCP binary could not be started") from exc
    return 127


def main() -> int:
    try:
        return launch()
    except LaunchError as exc:
        print(f"approval_launcher: {exc}", file=sys.stderr)
        return 2
    except BaseException as exc:
        print("approval_launcher internal error:", type(exc).__name__,
              str(exc), file=sys.stderr)
        traceback.print_exc(file=sys.stderr)
        return 3


if __name__ == "__main__":
    raise SystemExit(main())
