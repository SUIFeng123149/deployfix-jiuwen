"""Small cross-language receipt builder used only by launcher tests."""
from __future__ import annotations

import hashlib
import json
import sys
from datetime import datetime, timedelta, timezone


def make_receipt(module, target, argv, key):
    import pathlib

    class Receipt:
        def __init__(self, value):
            self._value = value

        def json(self):
            return json.dumps(self._value, separators=(",", ":"))

        def __getattr__(self, name):
            if name == "launcher":
                return object.__getattribute__(self, "_launcher")
            if name == "launcher_argv":
                return object.__getattribute__(self, "_launcher_argv")
            return self._value[{
                "Schema": "schema", "Version": "version", "ID": "id",
                "Action": "action", "Target": "target", "Method": "method",
                "Argv": "argv", "CommandSHA256": "command_sha256",
                "Nonce": "nonce", "IssuedAt": "issued_at",
                "ExpiresAt": "expires_at", "TokenSHA256": "token_sha256",
                "KeyVersion": "key_version", "Proof": "proof",
            }[name]]

        def __setattr__(self, name, value):
            if name == "_value":
                object.__setattr__(self, name, value)
                return
            if name == "launcher":
                object.__setattr__(self, "_launcher", value)
                return
            if name == "launcher_argv":
                object.__setattr__(self, "_launcher_argv", value)
                return
            self._value[{
                "Schema": "schema", "Version": "version", "ID": "id",
                "Action": "action", "Target": "target", "Method": "method",
                "Argv": "argv", "CommandSHA256": "command_sha256",
                "Nonce": "nonce", "IssuedAt": "issued_at",
                "ExpiresAt": "expires_at", "TokenSHA256": "token_sha256",
                "KeyVersion": "key_version", "Proof": "proof",
            }[name]] = value

        def __getitem__(self, name):
            return self._value[name]

    def key_name(name):
        return {"ID": "id"}.get(name, name[0].lower() + name[1:])

    value = {
        "schema": module.SCHEMA, "version": 1,
        "id": "sha256:" + hashlib.sha256(json.dumps(list(argv)).encode()).hexdigest(),
        "action": module.DEPLOY_ACTION, "target": str(pathlib.Path(target).resolve()),
        "method": "compose", "argv": list(argv),
        "nonce": hashlib.sha256(json.dumps(list(argv)).encode()).hexdigest()[:32],
        "issued_at": datetime.now(timezone.utc).isoformat(),
        "expires_at": (datetime.now(timezone.utc) + timedelta(minutes=5)).isoformat(),
        "key_version": module.KEY_VERSION, "proof": "",
    }
    value["token_sha256"] = hashlib.sha256(value["nonce"].encode()).hexdigest()
    value["command_sha256"] = "sha256:" + hashlib.sha256(json.dumps({
        "Target": value["target"], "Method": "compose", "Argv": value["argv"],
    }, separators=(",", ":")).encode()).hexdigest()
    value["proof"] = module._proof(value, key)
    launcher_argv = [
        str(pathlib.Path(module.__file__).resolve()),
        str(pathlib.Path(target).parent / "deployfix-mcp.exe"),
        "--project-root", value["target"], *value["argv"],
    ]
    launcher_argv = launcher_argv[1:]
    launcher_value = dict(value)
    launcher_value.update({
        "id": "sha256:" + hashlib.sha256(json.dumps(launcher_argv).encode()).hexdigest(),
        "nonce": hashlib.sha256(("launcher-" + json.dumps(launcher_argv)).encode()).hexdigest()[:32],
        "issued_at": datetime.now(timezone.utc).isoformat(),
        "expires_at": (datetime.now(timezone.utc) + timedelta(minutes=5)).isoformat(),
    })
    launcher_value["token_sha256"] = hashlib.sha256(
        launcher_value["nonce"].encode()).hexdigest()
    launcher_value.update({
        "method": "exec", "argv": launcher_argv,
        "proof": "",
    })
    launcher_value["command_sha256"] = "sha256:" + hashlib.sha256(json.dumps({
        "Target": launcher_value["target"], "Method": "exec",
        "Argv": launcher_value["argv"],
    }, separators=(",", ":")).encode()).hexdigest()
    launcher_value["proof"] = module._proof(launcher_value, key)
    result = Receipt(value)
    result.launcher = Receipt(launcher_value)
    result.launcher_argv = launcher_argv
    return result
