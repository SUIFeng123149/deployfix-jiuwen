"""五阶段闭环的**真实**编排（N5，TestOnly-Token 版本）。

## 为什么逻辑在 Python 里而不是 shell

五个阶段要**按前一步的结果决定下一步**（侦察到的形态决定编排什么；探针结果决定要不要
排障）。shell 里写这种分支会变成一团 `if`，而且没法单测。所以 shell 只负责定位
解释器与二进制，判断与调用都在这儿。

## 三态判定（本文件最重要的一条纪律）

探针有**三种**结局，混成两种就会撒谎：

| 结局 | 含义 | 打印 |
|---|---|---|
| 通过 | 真的验了、真的起来了 | `project_verdict=healthy` |
| 未通过 | 真的验了、没起来 | `project_verdict=unhealthy` |
| **没跑** | 闸门关着 / 缺前置，探针根本没执行 | `project_verdict=not_run(<原因>)` |

把第三种报成「未通过」是**假失败**（会让人去修一个没坏的东西）；
报成「通过」是**假绿**（更坏）。所以它必须自成一档。

## 闭环 vs 项目健康

`SKILL_RESULT=PASS` 说的是**闭环跑完了**（五个阶段都执行了、结论带证据），
**不是**「项目已经好了」。项目好不好看 `project_verdict` 那一行 —— 两件事分开报。
"""
from __future__ import annotations

import argparse
import json
import os
import pathlib
import sys
from datetime import datetime, timedelta, timezone

#: 期望的工具数（与 internal/tools 的注册表一致）。
EXPECTED_TOOLS = 14
DEPLOY_TIMEOUT_S = 900
APPROVAL_ACTION = "deployfix-check deploy"
APPROVAL_ENV = "DEPLOYFIX_JIUWEN_MCP_APPROVAL"
LAUNCHER_ENV = "DEPLOYFIX_N5_SIGNED_LAUNCH"
DEPLOY_RECEIPT_ENV = "DEPLOYFIX_N5_DEPLOY_RECEIPT"
DEPLOY_ROOT_ENV = "DEPLOYFIX_N5_DEPLOY_ROOT"
PROOF_ENV = "DEPLOYFIX_N5_PROOF_SESSION"
KEY_ENV = "DEPLOYFIX_N5_KEYFILE"
PROOF_SESSION_ARM_ENV = "DEPLOYFIX_N5_PROOF_SESSION_ARM"
STAGED_RECEIPT_ENV = "DEPLOYFIX_JIUWEN_STAGED_APPROVAL"
STAGED_PROOF_ENV = "DEPLOYFIX_JIUWEN_STAGED_RECEIPT_PROOF"
LAUNCHER_ARGS_ENV = "DEPLOYFIX_N5_LAUNCHER_ARGS"
TEST_TOKEN_SELECTOR = "DEPLOYFIX_N5_TEST_TOKEN_FILE"
_OUTPUT: list[str] = []

#: 探针被拒绝时文本里必然出现的标记（闸门名 / 「默认不开」）。
REFUSAL_MARKERS = ("DEPLOYFIX_JIUWEN_MCP_WRITE", "默认不开")
#: verify_probe 明确说明只是降级结论时，不能把 ok=True 当作健康证据。
DEGRADED_PROBE_MARKERS = ("已交付、未验证", "不要在收工说明里写「已验证通过」")
#: The tool can return ok=True for an executed failed check. Evidence of a
#: failed port/status must take precedence over the transport success flag.
UNHEALTHY_PROBE_MARKERS = ("未监听", "未通过健康检查", "healthcheck=unhealthy")


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="deployfix-check 五阶段闭环")
    parser.add_argument("--project", required=True)
    parser.add_argument("--binary", required=True)
    parser.add_argument("--root", required=True, help="integrations/jiuwen 目录")
    parser.add_argument("--approved", action="store_true")
    args = parser.parse_args(argv)

    sys.path.insert(0, str(pathlib.Path(args.root) / "python"))
    from ojw.mcp_client import MCPClient, MCPError

    return _run(
        str(pathlib.Path(args.project).resolve()),
        _resolve_binary(pathlib.Path(args.binary)),
        MCPClient,
        MCPError,
        approved=args.approved,
    )


def _emit(line: str) -> None:
    _OUTPUT.append(line)
    print(line, end="\n", flush=True)


def _run(project_arg: str, binary: pathlib.Path, client_type=None,
         mcp_error_type=None, approved: bool = False) -> int:
    global _OUTPUT
    _OUTPUT = []
    for stream in (sys.stdout, sys.stderr):
        if hasattr(stream, "reconfigure"):
            stream.reconfigure(encoding="utf-8")
    if not approved:
        _emit("[preflight] APPROVAL_REQUIRED（请由用户显式批准部署动作）")
        return _fail("preflight", mcp_error_type)
    selection_path = _tokenish(os.environ.get(TEST_TOKEN_SELECTOR, ""))
    if selection_path is None:
        _emit("[preflight] TEST_TOKEN_PATH_REQUIRED（请传签发入口输出的 TestOnly-Token 路径）")
        return _fail("preflight", mcp_error_type)
    receipt = os.environ.get(APPROVAL_ENV, "").strip()
    if not receipt:
        _emit("[preflight] APPROVAL_REQUIRED（必须由用户审批入口签发一次性凭据）")
        return _fail("preflight", mcp_error_type)
    try:
        approved_spec = json.loads(receipt)
    except json.JSONDecodeError:
        approved_spec = {}
    launcher_signed = (isinstance(approved_spec, dict) and
                       approved_spec.get("action") == APPROVAL_ACTION and
                       approved_spec.get("method") == "exec")
    if launcher_signed:
        try:
            launcher_selected = json.loads(os.environ.get(LAUNCHER_ENV, ""))
        except (json.JSONDecodeError, TypeError):
            launcher_selected = {}
        deploy_receipt = os.environ.get(DEPLOY_RECEIPT_ENV, "").strip()
        if (launcher_selected.get("id") != approved_spec.get("id") or
                not deploy_receipt):
            launcher_signed = False
    launcher_signed = bool(launcher_signed)
    if not _receipt_document_valid(approved_spec, selection_path):
        _emit("[preflight] APPROVAL_INVALID（审批凭据格式不正确）")
        return _fail("preflight", mcp_error_type)
    project = pathlib.Path(project_arg).resolve()
    if not project.is_dir():
        _emit(f"[preflight] PROJECT_NOT_FOUND（{project} 不是目录）")
        return _fail("preflight", mcp_error_type)
    deploy_receipt = os.environ.get(DEPLOY_RECEIPT_ENV, "").strip()
    deploy_receipt_valid = False
    try:
        deploy_spec = json.loads(deploy_receipt)
        deploy_receipt_valid = (isinstance(deploy_spec, dict) and
                                _receipt_document_valid(deploy_spec, selection_path) and
                                deploy_spec.get("action") == APPROVAL_ACTION)
    except (json.JSONDecodeError, TypeError):
        pass
    if launcher_signed:
        if not deploy_receipt_valid:
            _emit("[preflight] APPROVAL_INVALID（缺少与启动器回执配对的部署回执）")
            return _fail("preflight", mcp_error_type)
    if launcher_signed:
        launcher_args = _launcher_arguments()
        launcher_script = (
            pathlib.Path(launcher_args[1]).resolve()
            if len(launcher_args) > 1 else pathlib.Path())
        binary_name = pathlib.Path(launcher_args[2]).name if len(launcher_args) > 2 else ""
        deploy_target = (deploy_spec.get("target")
                         if isinstance(deploy_spec, dict) else None)
        receipt_argv = (deploy_spec.get("argv")
                        if isinstance(deploy_spec, dict) else None)
        expected_compose = _compose_argv_from_project(project)
        if (not isinstance(deploy_target, str) or
                pathlib.Path(deploy_target).resolve() != project or
                not _same_commands(receipt_argv, expected_compose)):
            _emit("[preflight] APPROVAL_TARGET_MISMATCH（部署回执目标或 Compose 文件已经变化）")
            return _fail("preflight", mcp_error_type)
        if (len(launcher_args) < 11 or
                launcher_script.name != "approval_launcher.py" or
                binary_name not in ("deployfix-mcp", "deployfix-mcp.exe") or
                not os.path.isabs(launcher_args[0]) or
                launcher_args[3] != "--project-root" or
                pathlib.Path(launcher_args[4]).resolve() != project or
                not _same_commands(launcher_args[5:], expected_compose)):
            _emit("[preflight] APPROVAL_COMMAND_INVALID（启动器或部署器路径无效）")
            return _fail("preflight", mcp_error_type)
        command = deploy_spec["argv"]
        approved_files = _explicit_compose_files(_compose_argv_from_project(project))
    else:
        deploy_path = approved_spec.get("target")
        deploy_argv = approved_spec.get("argv")
        if (not isinstance(deploy_path, str) or
                pathlib.Path(deploy_path).resolve() != project or
                deploy_argv != _compose_argv_from_project(project)):
            _emit("[preflight] APPROVAL_TARGET_MISMATCH（审批目标或 Compose 文件已经变化）")
            return _fail("preflight", mcp_error_type)
        receipt_path = approved_spec.get("target")
        if not isinstance(receipt_path, str) or pathlib.Path(receipt_path).resolve() != project:
            _emit("[preflight] APPROVAL_TARGET_MISMATCH（凭据绑定的项目与本次项目不一致）")
            return _fail("preflight", mcp_error_type)
        command = approved_spec.get("argv")
        if (not isinstance(command, list) or
                len(command) < 7 or command[:3] != ["docker", "compose", "-f"] or
                "up" not in command or command[-3:] != ["up", "-d", "--build"]):
            _emit("[preflight] APPROVAL_COMMAND_INVALID（只接受显式 -f compose 文件的一次性部署）")
            return _fail("preflight", mcp_error_type)
        if not all(isinstance(arg, str) for arg in command):
            _emit("[preflight] APPROVAL_COMMAND_INVALID（命令参数必须是字符串）")
            return _fail("preflight", mcp_error_type)
        approved_files = _explicit_compose_files(command)
        if not approved_files:
            _emit("[preflight] APPROVAL_COMMAND_INVALID（文件参数必须全部用 -f 显式绑定）")
            return _fail("preflight", mcp_error_type)
    if client_type is None:
        sys.path.insert(0, str(pathlib.Path(__file__).resolve().parents[1]))
        from ojw.mcp_client import MCPClient as client_type
    if mcp_error_type is None:
        from ojw.mcp_client import MCPError as mcp_error_type

    stage = "preflight"
    try:
        env = dict(os.environ)
        # Probe clients have no receipt, key path or proof. The deployment
        # capability is added only after a read-only preflight succeeds.
        env.pop(APPROVAL_ENV, None)
        env["DEPLOYFIX_JIUWEN_PROBE_ONLY"] = "1"
        env.pop("DEPLOYFIX_N5_TEST_TOKEN_FILE", None)
        # The approval and launcher key are added solely to the one deploy
        # child below.
        for key in ("DEPLOYFIX_N5_LAUNCHER_V1", LAUNCHER_ENV, DEPLOY_RECEIPT_ENV,
                    DEPLOY_ROOT_ENV, "DEPLOYFIX_N5_LAUNCHER_LEDGER", PROOF_ENV,
                    KEY_ENV, "DEPLOYFIX_JIUWEN_MCP_APPROVAL_HMAC_KEY",
                    PROOF_SESSION_ARM_ENV, STAGED_RECEIPT_ENV,
                    "DEPLOYFIX_JIUWEN_STAGED_KEY_VERSION", STAGED_PROOF_ENV):
            env.pop(key, None)
        env["DEPLOYFIX_JIUWEN_SANDBOX"] = "1"
        # verify_probe uses registered inspection operations, which require the
        # subprocess/network gates but never T1. PROBE_ONLY forces ensure=false.
        env["DEPLOYFIX_JIUWEN_MCP_WRITE"] = "1"
        env["DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS"] = "1"
        env["DEPLOYFIX_VERIFY_ALLOW_NETWORK"] = "1"
        with client_type([str(binary), "--project-root", str(project)], env) as client:
            # ── preflight：工具面自检（发现 ≠ 调用，先证明能被发现） ──────────
            names = [t.get("name", "") for t in client.list_tools()]
            if len(names) < EXPECTED_TOOLS:
                _emit(f"[preflight] TOOLS_MISMATCH（发现 {len(names)} 个，期望 >= {EXPECTED_TOOLS}）")
                return _fail("preflight", mcp_error_type)
            _emit(f"[preflight] 工具面 {len(names)}/{EXPECTED_TOOLS}（MCP 发现，首个 {names[0]}）")

            # -- deploy: inspect through MCP, then submit the deployment
            # through exec_command. The MCP and engine approval paths still
            # decide whether the action may run.
            stage = "deploy"
            listing = client.call("list_dir", {})
            if not listing.get("ok"):
                _emit(f"[deploy] 目录列举失败：{_first_line(listing.get('text', ''))}")
                return _fail("deploy", mcp_error_type)
            compose = _has_compose(client)
            plan = client.call("env_plan", {})
            _emit(f"[deploy] 形态={'compose' if compose else '非 compose/未识别'}；"
                  f"env_plan={'可用' if plan.get('ok') else '不可用'}（project={project.name}）")
            if not compose:
                _emit("[deploy] UNSUPPORTED_PLAN（一次性审批只覆盖固定 compose 部署命令）")
                return _fail("deploy", mcp_error_type)
            referenced = _referenced_compose_files(project)
            if not launcher_signed and {
                    pathlib.Path(file).resolve() for file in approved_files
            } != referenced:
                _emit("[deploy] APPROVAL_FILES_MISMATCH（凭据未绑定此刻实际 Compose 文件集）")
                return _fail("deploy", mcp_error_type)
            approved_env = dict(env)
            # The launcher child needs both the verified launcher receipt and
            # the deployment receipt. The latter is never placed in preflight.
            approved_env[APPROVAL_ENV] = (deploy_receipt
                                          if launcher_signed else receipt)
            approved_env.pop("DEPLOYFIX_N5_TEST_TOKEN_FILE", None)
            if launcher_signed:
                approved_env["DEPLOYFIX_N5_LAUNCHER_V1"] = "1"
                approved_env[LAUNCHER_ENV] = receipt
                proof = _launcher_proof_path(selection_path)
                if proof is None:
                    _emit("[deploy] APPROVAL_PROOF_UNAVAILABLE（用途证明路径无效）")
                    return _fail("deploy", mcp_error_type)
                approved_env[PROOF_ENV] = str(proof)
                approved_env[KEY_ENV] = str(selection_path)
                approved_env[STAGED_RECEIPT_ENV] = deploy_receipt
                approved_env["DEPLOYFIX_JIUWEN_STAGED_KEY_VERSION"] = (
                    str(deploy_spec.get("key_version")))
                approved_env[STAGED_PROOF_ENV] = str(deploy_spec.get("proof"))
            # This child can only enter the exact launcher bound at issuance.
            approved_env.pop("DEPLOYFIX_JIUWEN_PROBE_ONLY", None)
            with client_type([str(binary), "--project-root", str(project)],
                             approved_env) as approved_client:
                approved_names = [t.get("name", "") for t in approved_client.list_tools()]
                if approved_names != names:
                    _emit("[deploy] APPROVAL_TOOLS_MISMATCH（审批前后工具面漂移）")
                    return _fail("deploy", mcp_error_type)
                deployed = approved_client.call("exec_command", {
                    "argv": command,
                    "justification": APPROVAL_ACTION,
                    "timeout_s": DEPLOY_TIMEOUT_S,
                })
            if not deployed.get("ok"):
                data = deployed.get("data")
                detail = data.get("exit_code") if isinstance(data, dict) else None
                _emit(f"[deploy] DEPLOY_FAILED："
                      f"{_deploy_detail(deployed.get('text', ''), detail)}")
                return _fail("deploy", mcp_error_type)
            _emit(f"[deploy] 已执行 {' '.join(command)}")
            # The typed receipt is bound to this one subprocess. Subsequent
            # read-only checks must run under the probe-only context.
            # Reuse the preflight environment, not approved_env, so no
            # deployment capability can leak into a probe or diagnose child.
            with client_type([str(binary), "--project-root", str(project)], env) as client:
                probe_names = [t.get("name", "") for t in client.list_tools()]
                if probe_names != names:
                    _emit("[verify] PROBE_TOOLS_MISMATCH（审批前后工具面漂移）")
                    return _fail("verify", mcp_error_type)
                # ── verify：只读探针（不消费部署凭据） ───────────────────────
                stage = "verify"
                probe = client.call("verify_probe", {})
                verdict, detail = _probe_verdict(probe)
                _emit(f"[verify] 探针 {verdict}（{detail}）")

                # ── diagnose：只有「真的没通过」才排障 ───────────────────────
                stage = "diagnose"
                if verdict == "通过":
                    _emit("[diagnose] 无需排障（探针已通过）")
                elif verdict == "没跑":
                    _emit("[diagnose] 不排障：探针没执行，先解决前置（见上），别去修没坏的东西")
                else:
                    evidence = client.call("logs_fetch", {"source": "docker"})
                    kb = client.call("kb_search", {"query": "compose 启动失败"})
                    _emit(f"[diagnose] 已取证据：日志 {'有' if evidence.get('ok') else '无'}"
                          f"、案例 {'有' if kb.get('ok') else '无'}")
                    _emit("[diagnose] 下一步：修复动作需经引擎审批执行（本 Skill 不代批）")

            # Only a verified healthy deployment may leave a success artifact.
            stage = "regress"
            if verdict == "通过":
                sheet = _regression_sheet(project, compose, verdict, detail, names)
                _emit(f"[regress] 回归清单 {len(sheet['checks'])} 条（{sheet['path']}）")
            else:
                path = project / ".deployfix" / "check-regression.json"
                if path.is_file():
                    path.unlink()
                _emit("[regress] 不写成功回归工件（健康结论未通过）")
    except mcp_error_type as exc:
        _emit(f"[{stage}] MCP 调用失败：{exc}")
        return _fail(stage, mcp_error_type)
    except OSError as exc:
        _emit(f"[{stage}] 无法启动 MCP 服务：{exc}")
        return _fail(stage, mcp_error_type)
    except Exception as exc:  # noqa: BLE001 - always leave an explicit failed result
        _emit(f"[{stage}] UNEXPECTED_ERROR：{type(exc).__name__}: {_first_line(str(exc))}")
        return _fail(stage, mcp_error_type)

    _emit(f"project_verdict={_verdict_token(verdict, detail)}")
    if verdict != "通过":
        _emit("SKILL_RESULT=FAIL(verify)")
        return 1
    _emit("SKILL_RESULT=PASS")
    return 0


def _resolve_binary(binary: pathlib.Path) -> pathlib.Path:
    """Windows 上 `go build -o bin/deployfix-mcp` 不带后缀，但发行版可能带 .exe。"""
    if binary.is_file():
        return binary
    with_exe = pathlib.Path(str(binary) + ".exe")
    return with_exe if with_exe.is_file() else binary


def _fail(stage: str, _mcp_error_type=None) -> int:
    _emit(f"SKILL_RESULT=FAIL({stage})")
    return 1


def _probe_verdict(result: dict) -> tuple[str, str]:
    """把探针结果折成三态之一。**拒绝 ≠ 未通过**（这是本函数存在的全部理由）。"""
    text = result.get("text", "") or ""
    if (result.get("ok") and
            not any(marker in text for marker in DEGRADED_PROBE_MARKERS) and
            not any(marker in text.lower() for marker in UNHEALTHY_PROBE_MARKERS)):
        return "通过", _first_line(text) or "无输出"
    if any(marker in text for marker in REFUSAL_MARKERS):
        return "没跑", "写闸门关着（要跑请显式设 DEPLOYFIX_JIUWEN_MCP_WRITE=1）"
    return "未通过", _first_line(text) or "无输出"


def _verdict_token(verdict: str, detail: str) -> str:
    if verdict == "通过":
        return "healthy"
    if verdict == "未通过":
        return "unhealthy"
    return f"not_run({detail})"


def _has_compose(client) -> bool:
    """看项目里有没有 compose 文件（用工具看，不用本机文件系统猜）。"""
    for name in ("docker-compose.yml", "docker-compose.yaml", "compose.yml", "compose.yaml"):
        try:
            result = client.call("read_file", {"path": name, "max_lines": 1})
        except Exception:  # noqa: BLE001 - 读不到就是没有，不算失败
            continue
        if result.get("ok"):
            return True
    return False


def _first_line(text: str) -> str:
    for line in (text or "").splitlines():
        if line.strip():
            return line.strip()[:200]
    return ""


def _deploy_detail(text: str, exit_code) -> str:
    """Skip the generic [exit=1] marker so the concrete Compose error remains visible."""
    lines = [line.strip() for line in (text or "").splitlines() if line.strip()]
    if exit_code is not None:
        lines = [line for line in lines if line != f"[exit={exit_code}]"]
    errors = [line for line in lines if "ERROR:" in line or "failed to " in line]
    return ((errors or lines or ["无输出"])[0])[:300]


def _tokenish(path_value: str) -> pathlib.Path | None:
    """A test token is selected by its path, never by raw token content."""
    value = (path_value or "").strip()
    if not value or "\x00" in value or "\r" in value or "\n" in value:
        return None
    if "${" in value or "%" in value or value.startswith("$"):
        return None
    return pathlib.Path(value).expanduser().resolve()


def _resolve_binary(path_value: str) -> pathlib.Path:
    path = pathlib.Path(path_value).expanduser()
    candidates = (path,) if path.is_absolute() else (
        path,
        PROJECT_ROOT / path,
        ROOT / path,
    )
    return next((candidate.resolve() for candidate in candidates
                 if candidate.is_file()), path.resolve())


def _launcher_arguments() -> list[str]:
    return [item for item in os.environ.get(LAUNCHER_ARGS_ENV, "").splitlines() if item]


def _launcher_proof_path(selection_path: pathlib.Path) -> pathlib.Path | None:
    value = os.environ.get(PROOF_ENV, "").strip()
    if not value:
        return None
    proof = pathlib.Path(value).resolve()
    if (proof.is_file() and
            proof.parent == pathlib.Path(selection_path).resolve().parent):
        return proof
    return None


def _referenced_compose_files(project: pathlib.Path) -> set[pathlib.Path]:
    """Mirror Go approval.ComposeFiles: one primary plus supported overrides."""
    primary = next((project / name for name in ("docker-compose.yml", "compose.yaml")
                    if (project / name).is_file()), None)
    if primary is None:
        return set()
    files = {primary.resolve()}
    files.update({
        (project / name).resolve()
        for name in (
            "docker-compose.override.yml", "docker-compose.override.yaml",
            "compose.override.yml", "compose.override.yaml")
        if (project / name).is_file()
    })
    return files


def _receipt_document_valid(receipt: dict, _token_path: pathlib.Path) -> bool:
    """Check receipt shape before starting MCP.

    The unpacking child performs the final proof, exact argv, and one-use
    checks. No keyfile is available to this Skill process.
    """
    try:
        if (receipt.get("schema") != "deployfix-approval-v2" or
                receipt.get("version") != 1 or
                receipt.get("key_version") not in (None, "local-v1") or
                not isinstance(receipt.get("proof"), str) or
                len(receipt.get("proof", "")) < 32):
            return False
        required = ("id", "action", "target", "method", "command_sha256",
                    "nonce", "issued_at", "expires_at")
        argv = receipt.get("argv")
        if (not isinstance(argv, list) or not argv or
                not all(isinstance(item, str) for item in argv) or
                not all(isinstance(receipt.get(name), str) and receipt.get(name)
                        for name in required)):
            return False
        issued = datetime.fromisoformat(receipt["issued_at"].replace("Z", "+00:00"))
        expires = datetime.fromisoformat(receipt["expires_at"].replace("Z", "+00:00"))
        now = datetime.now(timezone.utc)
        return (issued <= now < expires and
                expires - issued <= timedelta(minutes=10) and
                receipt.get("action") == APPROVAL_ACTION)
    except (OSError, KeyError, TypeError, ValueError):
        return False


def _explicit_compose_files(argv: list) -> list:
    """Return only leading -f path pairs; reject an unbound middle argument."""
    try:
        up_index = argv.index("up")
    except (AttributeError, ValueError):
        return []
    if (up_index < 4 or up_index % 2 != 0 or up_index > len(argv) - 3):
        return []
    tail = argv[up_index + 1:]
    if not (tail[0] == "-d" and tail[1] == "--build"):
        return []
    if not (argv[0] == "docker" and argv[1] == "compose"):
        return []
    files = []
    position = 2
    while position < up_index:
        if not argv[position] == "-f":
            return []
        file_value = argv[position + 1]
        if not isinstance(file_value, str):
            return []
        files.append(file_value)
        position = position + 2
    return files


def _compose_argv_from_project(project: pathlib.Path) -> list:
    files = sorted(_referenced_compose_files(project))
    argv = ["docker", "compose"]
    for file_value in files:
        argv.extend(["-f", str(file_value)])
    return argv + ["up", "-d", "--build"]


def normalized_argv(argv: list[str]) -> list[str]:
    try:
        index = argv.index("up")
    except ValueError:
        return argv
    if index < 2:
        return argv
    normalized = list(argv[:index])
    position = 2
    while position + 1 < index:
        if normalized[position] == "-f" and position + 1 < len(normalized):
            normalized[position + 1] = str(
                pathlib.Path(normalized[position + 1]).resolve())
            position += 2
        else:
            position += 1
    return normalized + argv[index:]


def _same_commands(left: object, right: object) -> bool:
    return (isinstance(left, list) and isinstance(right, list) and
            all(isinstance(item, str) for item in left + right) and
            normalized_argv([str(item) for item in left]) ==
            normalized_argv([str(item) for item in right]))


def _regression_sheet(project: pathlib.Path, compose: bool, verdict: str, detail: str,
                      names: list[str]) -> dict:
    """把本次闭环折成一份可复跑的回归清单（写到项目下的 .deployfix/）。"""
    checks = [
        {"check": "工具面可发现", "expected": f">= {EXPECTED_TOOLS} 个工具", "actual": f"{len(names)} 个"},
        {"check": "项目形态", "expected": "compose 或非 compose 均可",
         "actual": "compose" if compose else "非 compose"},
        {"check": "只读探针", "expected": "通过 / 未通过 / 没跑 三态如实记录",
         "actual": f"{verdict}（{detail}）"},
    ]
    out_dir = project / ".deployfix"
    out_dir.mkdir(exist_ok=True)
    path = out_dir / "check-regression.json"
    payload = {"project": str(project), "project_verdict": verdict, "checks": checks}
    path.write_text(json.dumps(payload, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    return {"path": path, "checks": checks}


if __name__ == "__main__":
    raise SystemExit(main())
