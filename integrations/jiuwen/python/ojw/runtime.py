from __future__ import annotations

import argparse
import asyncio
import functools
import inspect
import json
import logging
import os
import pathlib
import re
import shutil
import subprocess
import sys
import threading
import time
import tomllib
import uuid
from importlib import import_module
from dataclasses import dataclass, field
from contextlib import redirect_stdout
from pathlib import Path
from typing import Any, Callable

_PROTOCOL_STDOUT = None
RUN_EXIT_GRACE_S = 8.0
_WINDOWS_BREAKAWAY_PATCHED = False


def _patch_windows_mcp_job_limits() -> None:
    global _WINDOWS_BREAKAWAY_PATCHED
    if _WINDOWS_BREAKAWAY_PATCHED or os.name != "nt":
        return
    try:
        from mcp.os.win32 import utilities as win32_utils
        original = getattr(win32_utils, "_create_job_object", None)
        if not callable(original) or getattr(original, "_deployfix_breakaway", False):
            return
        breakaway = 0x00000800  # JOB_OBJECT_LIMIT_BREAKAWAY_OK

        def _create_job_object_with_breakaway():
            import win32job
            try:
                job = win32job.CreateJobObject(None, "")
                info = win32job.QueryInformationJobObject(
                    job, win32job.JobObjectExtendedLimitInformation)
                info["BasicLimitInformation"]["LimitFlags"] |= (
                    win32job.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE | breakaway)
                win32job.SetInformationJobObject(
                    job, win32job.JobObjectExtendedLimitInformation, info)
                return job
            except Exception:
                return None

        _create_job_object_with_breakaway._deployfix_breakaway = True
        win32_utils._create_job_object = _create_job_object_with_breakaway
        _WINDOWS_BREAKAWAY_PATCHED = True
    except Exception:
        return


def _verify_evidence(server, probe_port=None, probe_url=""):
    """Resolve or await the run-bound MCP probe."""
    assembly = import_module("ojw.agents.assembly")
    result = assembly._verify_evidence(server, probe_port, probe_url)

    async def await_result():
        value = await result
        if inspect.isawaitable(value):
            value = await value
        return value

    return await_result() if inspect.isawaitable(result) else result

AGENT_TIMEOUT_S = 330.0
DEPLOY_TIMEOUT_S = 300.0
SCRIPT_ENTRY_HINT = (
    "\nWindows 项目脚本入口：使用 sh deploy.sh。"
    "DeployFix 会把 sh 解析为本机 Git for Windows 的 sh.exe；"
    "不要为了它尝试 bash、WSL 或 Python 启动器。"
)


def _keep_protocol_stdout() -> None:
    """Third-party output goes to stderr; runtime events use the original stdout."""
    global _PROTOCOL_STDOUT
    _PROTOCOL_STDOUT = sys.stdout
    sys.stdout = sys.stderr
    logging.basicConfig(stream=sys.stderr, force=True)


def _exit_after_flush() -> None:
    """Bound process teardown when a third-party SDK leaves a worker alive."""
    for handler in logging.getLogger().handlers:
        try:
            handler.flush()
        except BaseException:  # noqa: BLE001 - exit must not be blocked
            pass
    os._exit(0)


def _watchdog_after_verdict() -> None:
    """Give normal asyncio teardown precedence, then bound a stuck SDK."""
    current = threading.current_thread()
    for thread in threading.enumerate():
        if thread is current or thread.daemon:
            continue
        timer = threading.Timer(RUN_EXIT_GRACE_S, _exit_after_flush)
        timer.daemon = True
        timer.start()
        return


def _emit(event: str, **payload: Any) -> None:
    line = json.dumps({"event": event, **payload}, ensure_ascii=False)
    stream = _PROTOCOL_STDOUT or sys.stdout
    buffer = getattr(stream, "buffer", None)
    if buffer is None:
        stream.write(line + "\n")
        stream.flush()
        return
    buffer.write((line + "\n").encode("utf-8"))
    buffer.flush()


def _error_text(exc: BaseException) -> str:
    """Return a useful, bounded error without exposing process environment."""
    text = f"{type(exc).__name__}: {exc}".strip()
    return text[:1200]


def _hard_exit(detail: str) -> None:
    """Terminate the supervised runtime when neither SDK nor asyncio can stop."""
    try:
        _emit("workflow_completed", workflow_completed=False,
              project_verdict="not_verified", verification=None,
              agents=[{"state": "", "agent": "Workflow", "ok": False,
                       "invoked": [], "summary": detail}])
    finally:
        os._exit(1)


def _terminate_after_timeout(name: str, timeout_s: float) -> None:
    """A Windows-safe watchdog: SIGTERM can be ignored by asyncio.run."""
    detail = f"{name} exceeded {timeout_s:g}s"
    try:
        _emit("agent_completed", seq=0, state="", agent=name, ok=False,
              invoked=[], summary=detail)
    finally:
        _hard_exit(detail)


def _agent_deadline(name: str, timeout_s: float) -> threading.Timer:
    deadline = threading.Timer(
        timeout_s, _terminate_after_timeout, args=(name, timeout_s))
    deadline.daemon = True
    return deadline


def _model_status() -> dict[str, Any]:
    from ojw.agents import assembly

    try:
        model = assembly.resolve_model_settings()
    except (OSError, RuntimeError) as exc:
        return {"configured": False, "detail": str(exc), "model": "",
                "api_base": ""}
    return {
        "configured": bool(model.get("api_key")),
        "detail": "" if model.get("api_key") else "模型配置缺少 API Key",
        "model": model.get("model", ""),
        "api_base": model.get("api_base", ""),
    }


def probe(binary: str) -> dict[str, Any]:
    from ojw import jiuwen_available
    from ojw.agents import assembly

    installed = jiuwen_available()
    agents_enabled = assembly.enabled()
    model = _model_status()
    resolved = assembly.resolve_binary(binary) if binary else ""
    binary_ok = bool(resolved and os.path.isfile(resolved))
    runnable = bool(agents_enabled and installed and binary_ok and model["configured"])
    sandbox_enabled = _truthy(os.environ.get("DEPLOYFIX_JIUWEN_SANDBOX"))
    memory_enabled = _truthy(os.environ.get("DEPLOYFIX_JIUWEN_MEMORY"))
    if not agents_enabled:
        status = "unavailable"
        detail = "四 Agent 已在配置中关闭"
    elif not installed:
        status = "unavailable"
        detail = "openJiuwen 未安装或依赖不完整"
    elif not model["configured"]:
        status = "needs_configuration"
        detail = model["detail"]
    elif not binary_ok:
        status = "unavailable"
        detail = "找不到 deployfix-mcp"
    else:
        status = "ready"
        detail = ""
    sandbox = _sandbox_status(sandbox_enabled)
    memory = _memory_status(memory_enabled)
    return {
        "installed": installed,
        "model_configured": model["configured"],
        "model": model["model"],
        "api_base": model["api_base"],
        "model_verified": False,
        "mcp_available": binary_ok,
        "mcp_path": resolved,
        "agents": {
            "enabled": agents_enabled,
            "invoked": False,
            "mode": "live" if runnable else "degraded",
            "status": "ready" if runnable else "degraded",
        },
        "sandbox": sandbox,
        "memory": memory,
        "status": status,
        "detail": detail,
    }


def _sandbox_status(enabled: bool) -> dict[str, Any]:
    if not enabled:
        return {"enabled": False, "available": False,
                "detail": "未启用（DEPLOYFIX_JIUWEN_SANDBOX）"}
    from ojw import sandbox_bridge

    available, detail = sandbox_bridge.probe(timeout=10.0)
    if available:
        return {"enabled": True, "available": True, "detail": "沙箱服务可用"}
    return {"enabled": True, "available": False,
            "detail": str(detail or "沙箱服务不可用")[:1200]}


def _memory_status(enabled: bool) -> dict[str, Any]:
    if not enabled:
        return {"enabled": False, "available": False,
                "detail": "未启用（DEPLOYFIX_JIUWEN_MEMORY）"}
    try:
        from ojw import memory_backend
    except ImportError as exc:
        return {"enabled": enabled, "available": False,
                "detail": "记忆后端未安装：" + str(exc)}
    try:
        from ojw import memory_bridge
    except ImportError:
        memory_bridge = None

    available = memory_backend.available()
    if available:
        return {"enabled": enabled, "available": True,
                "detail": "记忆后端可用",
                "storage": "openJiuwen+SQLite",
                "case_db": memory_bridge._sqlite_path() if memory_bridge is not None else ""}
    detail = (memory_backend.last_error() if enabled else "")
    case_db = ""
    try:
        case_db = memory_bridge._sqlite_path() if memory_bridge is not None else ""
    except Exception:
        pass
    if detail and any(token in detail.lower() for token in
                      ("未填写", "未配置", "embedding", "credential")):
        return {"enabled": enabled, "available": True,
                "detail": "语义记忆未配置，已启用 SQLite 案例记忆：" + detail[:1100],
                "storage": "sqlite", "semantic_available": False,
                "case_db": case_db}
    result = {"enabled": enabled, "available": False,
              "detail": (detail or "记忆后端不可用")[:1200]}
    if case_db:
        result["case_db"] = case_db
    return result


def _truthy(value: str | None) -> bool:
    return (value or "").strip().lower() not in {"", "0", "false", "no", "off"}


@dataclass
class RuntimeOptions:
    binary: str
    project: str
    mission: str
    deploy_method: str
    expected_root: str = ""
    source_url: str = ""
    goal: str = ""


def _prompt(agent: str, options: RuntimeOptions) -> str:
    common = (
        f"项目根：{options.project}\n"
        f"任务类型：{options.mission or 'diagnose'}\n"
        f"部署方式：{options.deploy_method or 'auto'}\n"
        f"当前 Agent：{agent}\n"
        "只使用当前角色白名单中的工具。先取得真实证据，再给出结论；"
        "不得把未执行的检查写成通过。"
    )
    script_hint = ""
    target_root = str(options.expected_root or options.project or "").strip()
    if os.name == "nt" and target_root:
        try:
            entry = pathlib.Path(target_root) / "deploy.sh"
            if entry.is_file() and "entry=" not in options.mission:
                script_hint = SCRIPT_ENTRY_HINT
        except OSError:
            pass
    source_hint = ""
    git_url = str(options.source_url or "").strip()
    expected = str(options.expected_root or "").strip()
    if git_url:
        if not expected:
            expected = str(options.project or "").strip()
        source_hint = (
            "\n源码来源：" + git_url +
            "\n源码目标目录：" + expected +
            "\n运行时会在 IntakeScout 开始前获取该源码；" +
            "只检查源码目标目录内的文件，不得扫描项目根之外，也不得重复克隆。" +
            "\n只做源码接入检查；依赖安装、部署、问题诊断与最终验证" +
            "分别交给后续三个角色。"
        )
        if agent != "IntakeScout":
            source_hint += "\n源码已经获取，不需要再次克隆或寻找其他仓库。"
    goal_hint = ""
    goal = str(options.goal or "").strip()
    if goal:
        goal_hint = "\n任务目标：" + goal
    tasks = {
        "ProjectDeployer": (
            "源码接入与修复已完成时，由运行时执行项目部署脚本。"
            "最终健康结论仍由 Verifier 独立探针给出。"
        ),
        "IntakeScout": (
            "检查给定项目根内的源码是否完整，再检查项目形态、入口、服务和运行环境需求。"
            "远程源码由运行时取得；不得扫描项目根之外或重复克隆。"
            "只有源码真实存在且接入条件满足后才能结束；"
            "也不执行依赖安装、部署或修复。"
        ),
        "DependencyPlanner": (
            "先看仓库根和清单文件，一轮内确定依赖和启动命令；不要遍历文档或全部测试文件。"
            "安装缺失依赖，确定启动方式，并用 exec_command 实际执行部署。"
            "沙箱是 Linux：禁止 cmd /c、PowerShell 或 Windows 路径写法。"
            "计划之后必须真实执行，不能只交一份计划；失败时记录命令、退出码与失败证据后立即结束，"
            "不要反复做低价值探测。"
        ),
        "Diagnoser": (
            "上一阶段失败时才进入，结合已有结果定位根因。"
            "只有取得真实证据后才能修改；复现一次、取证后提交最小修复并结束。"
            "修复目标已达成时不要制造无依据的补丁。"
        ),
        "Verifier": (
            "运行真实探针，判断项目是否健康。最终只输出一个 JSON 对象："
            '{"project_health":"healthy|unhealthy|not_verified",'
            '"evidence":["实际执行的检查与结果"]}。'
            "没有真实探针证据时必须使用 not_verified。"
        ),
    }
    return f"{common}{script_hint}{source_hint}{goal_hint}\n当前职责：{tasks[agent]}"


def _project_ready(root: str) -> bool:
    """Return whether a directory contains real project source, not only config."""
    try:
        path = Path(root)
        if not path.is_dir():
            return False
        entries = list(path.iterdir())
    except OSError:
        return False
    metadata_only = {
        ".deployfix", ".git", ".gitignore", ".gitattributes",
        "readme", "readme.md", "readme.txt", "license", "license.md",
        "license.txt", "copying",
    }
    if not any(entry.name.lower() not in metadata_only for entry in entries):
        deployfix = path / ".deployfix"
        try:
            return deployfix.is_dir() and any(deployfix.iterdir())
        except OSError:
            return False
    return True


def _git_executable() -> str:
    configured = str(os.environ.get("DEPLOYFIX_GIT_EXE") or "").strip()
    if configured and pathlib.Path(configured).is_file():
        return configured
    shusr = str(os.environ.get("DEPLOYFIX_GIT_USR_BIN") or "").strip()
    if shusr:
        candidate = pathlib.Path(shusr).parent.parent / "cmd" / "git.exe"
        if candidate.is_file():
            return str(candidate)
    return shutil.which("git") or "git"


def _ensure_remote_source(options: RuntimeOptions) -> tuple[bool, str]:
    """Fetch an explicitly supplied source before IntakeScout inspects it."""
    url = str(options.source_url or "").strip()
    root = str(options.expected_root or "").strip()
    if not url or not root:
        return True, ""
    root_path = pathlib.Path(root)
    if _project_ready(root):
        return True, f"source already present: {root_path}"
    root_path.mkdir(parents=True, exist_ok=True)
    try:
        if any(root_path.iterdir()):
            return False, (
                "源码目标目录已有文件但不是可识别的项目源码，"
                "未自动覆盖：" + str(root_path))
    except OSError as exc:
        return False, f"无法读取源码目标目录：{exc}"
    git = _git_executable()
    # 网络瞬断（比如国内访问 Gitee 时的一次超时）不应该让整次任务直接失败；
    # 先清掉上一次失败留下的半成品目录再重试，不改用户目标下的其他东西。
    clone_error = ""
    output = ""
    for attempt in range(1, 4):
        try:
            completed = subprocess.run(
                [git, "clone", "--", url, str(root_path)],
                stdin=subprocess.DEVNULL,
                stdout=subprocess.PIPE,
                stderr=subprocess.STDOUT,
                text=True,
                encoding="utf-8",
                errors="replace",
                timeout=180,
                check=False,
            )
        except subprocess.TimeoutExpired as exc:
            clone_error = f"git clone 超时（180s）：{_error_text(exc)}"
        except OSError as exc:
            return False, f"git clone 未能执行：{_error_text(exc)}"
        else:
            output = str(completed.stdout or "").strip()[-2000:]
            clone_error = "" if completed.returncode == 0 else (
                f"git clone 失败（exit={completed.returncode}）：{output or '无输出'}")
            if completed.returncode == 0:
                break
        if attempt >= 3:
            break
        # Remove only the directory we just created (half-cloned leftovers),
        # never a pre-existing user project.
        try:
            shutil.rmtree(root_path, ignore_errors=True)
            root_path.mkdir(parents=True, exist_ok=True)
        except OSError:
            pass
        delay = _retry_backoff_s(attempt)
        if delay < 0:
            break
        _emit("warning", code="source_clone_retrying", attempt=attempt,
              delay_s=delay, detail=clone_error[:300])
        time.sleep(delay)
    if clone_error:
        _emit("warning", code="source_clone_failed", detail=clone_error[:400])
        return False, clone_error
    try:
        if not any(entry.name.lower() not in {
                ".git", ".gitignore", ".gitattributes",
        } for entry in root_path.iterdir()):
            return False, "git clone 退出成功但目标目录没有项目源码"
    except OSError as exc:
        return False, f"git clone 后无法确认源码：{exc}"
    return True, (output or f"source cloned: {root_path}")


def _tool_succeeded(result: Any) -> bool:
    if not isinstance(result, dict):
        return False
    if result.get("ok") is False:
        return False
    data = result.get("data")
    for _ in range(4):
        if not isinstance(data, dict):
            break
        exit_code = data.get("exit_code")
        if exit_code is not None:
            try:
                return int(exit_code) == 0
            except (TypeError, ValueError):
                pass
        ok = data.get("ok")
        if ok is not None:
            return bool(ok)
        result = data
        data = result.get("data")
    text = str(result.get("text") or result.get("output") or "")
    return bool(result.get("ok")) and "exit_code" not in text.lower()


def _phase_evidence(agent: str, result: Any, *, phase_ok: bool = True) -> bool:
    if not phase_ok:
        return False
    if agent == "IntakeScout":
        return True
    return _tool_succeeded(result)


def _probe_payload(result: Any) -> dict[str, Any]:
    """Normalize a probe result once for both the graph and the API verdict."""
    if not isinstance(result, dict):
        return {
            "passed": False,
            "evidence": [],
            "native_ok": False,
        }
    evidence = result.get("probe_evidence")
    evidence = evidence if isinstance(evidence, list) else []
    evidence = [str(item).strip() for item in evidence if str(item).strip()]
    data = result.get("data")
    data = data if isinstance(data, dict) else {}
    if not evidence:
        nested = data.get("evidence")
        nested = nested if isinstance(nested, list) else (
            [nested] if isinstance(nested, str) else [])
        evidence = [str(item).strip() for item in nested if str(item).strip()]
    passed = bool(
        evidence and
        (result.get("probe_ok") is True or result.get("ok") is True) and
        result.get("ok") is not False
    )
    return {
        "passed": passed,
        "evidence": evidence,
        "native_ok": bool(result.get("native_ok")),
    }


def _probe_authority(finalized_probe_state: Any, verify_result: Any,
                     assembled: Any, runtime_state: Any) -> dict[str, Any]:
    """Select a real structured probe authority for final aggregation."""
    authority = _probe_payload(
        finalized_probe_state if finalized_probe_state is not None
        else verify_result)
    if authority["passed"]:
        return authority
    runtime_authority = _probe_payload(
        getattr(assembled, "verification_authority", {}))
    if runtime_authority["passed"]:
        return runtime_authority
    for candidate in (
        getattr(runtime_state, "verification", None),
        getattr(runtime_state, "_verified_probe", None),
    ):
        candidate_authority = _probe_payload(candidate)
        if candidate_authority["passed"]:
            return candidate_authority
    return authority


def _runtime_states(mission: str) -> tuple[str, ...]:
    if str(mission or "").strip().lower() in {
            "bringup", "deploy", "deployment", "up"}:
        return ("INTAKE", "PLAN", "VERIFY")
    return ("INTAKE", "DIAGNOSE", "VERIFY")


def _workflow_requirement(
    mission: str,
    state_status: dict[str, dict[str, Any]],
) -> tuple[str, ...]:
    if str(mission or "").strip().lower() in {
            "bringup", "deploy", "deployment", "up"}:
        if state_status.get("DIAGNOSE", {}).get("status") == "completed":
            return ("INTAKE", "DIAGNOSE", "VERIFY")
        return ("INTAKE", "PLAN", "VERIFY")
    return ("INTAKE", "DIAGNOSE", "VERIFY")


def _project_deploy_argv(project: str) -> list[str]:
    sandbox_on = str(os.environ.get("DEPLOYFIX_JIUWEN_SANDBOX", "")).strip().lower() in {
        "1", "true", "yes", "on",
    }
    if sandbox_on:
        return ["sh", "deploy.sh"]
    shell = ""
    if os.name == "nt":
        usr_bin = str(os.environ.get("DEPLOYFIX_GIT_USR_BIN") or "").strip()
        candidate = Path(usr_bin) / "sh.exe" if usr_bin else None
        if candidate is not None and candidate.is_file():
            shell = str(candidate)
        else:
            shell = shutil.which("sh") or ""
    else:
        shell = shutil.which("sh") or ""
    return [shell, "deploy.sh"] if shell else ["sh", "deploy.sh"]


def _deploy_mcp_call(server: Any, project: str, *, timeout_s: float) -> dict[str, Any]:
    from ojw.mcp_client import MCPClient
    from ojw.agents import allowlist as ojw_allowlist

    params = getattr(server, "params", None)
    command = ""
    raw_args: list[str] = []
    env: dict[str, str] = {}
    if isinstance(params, dict):
        command = str(params.get("command") or "").strip()
        raw_args = [str(item) for item in (params.get("args") or [])]
        raw_env = params.get("env")
        if isinstance(raw_env, dict):
            env = {str(k): str(v) for k, v in raw_env.items() if v is not None}
    if not command:
        return {
            "ok": False, "argv": [], "evidence": "deployfix-mcp 配置缺少 command",
            "data": {"exit_code": None, "execution_plane": "refused"},
        }
    argv = _project_deploy_argv(project)
    if not argv:
        return {
            "ok": False, "argv": [], "evidence": "找不到可用的 sh 解释器",
            "data": {"exit_code": None, "execution_plane": "refused"},
        }
    call_args = [item for item in raw_args if item not in {"--probe-only-port", "--probe-only-url"}]
    # Drop values that belonged to removed probe flags.
    cleaned: list[str] = []
    skip_next = False
    for index, item in enumerate(raw_args):
        if skip_next:
            skip_next = False
            continue
        if item in {"--probe-only-port", "--probe-only-url"}:
            skip_next = index + 1 < len(raw_args)
            continue
        cleaned.append(item)
    call_args = cleaned
    if "--project-root" not in call_args and project:
        call_args.extend(["--project-root", project])
    for key in (
        "DEPLOYFIX_JIUWEN_MCP_SESSION",
        "DEPLOYFIX_JIUWEN_MCP_SESSION_DIR",
        "DEPLOYFIX_JIUWEN_SCRIPT_RECEIPT_ROOT",
        "DEPLOYFIX_JIUWEN_SCRIPT_RECEIPT_NONCE",
        "DEPLOYFIX_JIUWEN_MCP_WRITE",
        "DEPLOYFIX_JIUWEN_MCP_CONFIRM_EXEC",
        "DEPLOYFIX_JIUWEN_MCP_UNATTENDED",
        "DEPLOYFIX_JIUWEN_MCP_TIER2_UNSAFE_OFF",
        "DEPLOYFIX_JIUWEN_MCP_MULTI_STEP_SERVER",
        "DEPLOYFIX_MCP_CONFIRM_KEY",
        "DEPLOYFIX_MCP_CONFIRM_TOKEN",
        "DEPLOYFIX_MCP_APPROVE_ACTION",
        "DEPLOYFIX_MCP_CONFIRM_CONTEXT",
        "DEPLOYFIX_JIUWEN_MCP_CONFIRM_PATCH",
        "DEPLOYFIX_JIUWEN_APPROVAL_URL",
        "DEPLOYFIX_JIUWEN_APPROVAL_TOKEN",
        "DEPLOYFIX_GIT_USR_BIN",
        "DEPLOYFIX_JIUWEN_SANDBOX",
        "DEPLOYFIX_JIUWEN_SANDBOX_BASE_URL",
        "DEPLOYFIX_JIUWEN_SANDBOX_TYPE",
        "DEPLOYFIX_JIUWEN_SANDBOX_TIMEOUT",
    ):
        value = (os.environ.get(key) or env.get(key) or "").strip()
        if value:
            env[key] = value
    env["DEPLOYFIX_MCP_CONFIRM_CONTEXT"] = str(
        env.get("DEPLOYFIX_MCP_CONFIRM_CONTEXT") or project).strip()
    env["DEPLOYFIX_JIUWEN_MCP_SESSION"] = (
        os.environ.get("DEPLOYFIX_JIUWEN_MCP_SESSION") or "").strip()
    # The post-repair deploy must publish its fresh success/failure receipt
    # for the independent Verifier; an older failed receipt must not win.
    env["DEPLOYFIX_JIUWEN_REDACT_SCRIPT_EVIDENCE"] = "0"
    client = MCPClient([command, *call_args], env=env)
    try:
        client.open()
        result = client.call("exec_command", {
            "argv": argv,
            "justification": "修复完成后经审批执行项目部署脚本 deploy.sh",
            "timeout_s": max(1, int(timeout_s)),
        })
    except BaseException as exc:  # MCP failure is a failed deployment, never success text
        detail = str(exc) or exc.__class__.__name__
        return {
            "ok": False, "argv": argv, "evidence": "MCP 部署调用失败：" + detail,
            "data": {"exit_code": None, "execution_plane": "refused"},
        }
    finally:
        try:
            client.close()
        except Exception:
            pass
    data = result.get("data") if isinstance(result.get("data"), dict) else {}
    text = str(result.get("text") or "").strip()
    exit_code = data.get("exit_code")
    if exit_code is None:
        match = re.search(r"\[exit=(-?\d+)\]", text)
        if match:
            exit_code = _safe_int(match.group(1))
    plane = str(data.get("execution_plane") or "")
    sandboxed = bool(data.get("sandboxed"))
    ok = bool(result.get("ok")) and (exit_code in (None, 0))
    evidence = text[-4000:] if text else (
        str(data.get("output") or "")[-4000:] or "deployfix-mcp 未返回部署输出")
    return {
        "ok": ok,
        "argv": argv,
        "evidence": evidence,
        "data": {
            "exit_code": exit_code,
            "execution_plane": plane,
            "sandboxed": sandboxed,
            "tier": data.get("tier"),
            "log_index": data.get("log_index"),
        },
    }


async def _run_project_deploy(
    *,
    project: str,
    emit: Callable[..., None],
    timeout_s: float,
    server: Any = None,
) -> dict[str, Any]:
    """Run reviewed deploy.sh through the approval-gated MCP execution chain."""
    del emit
    deploy_script = Path(project) / "deploy.sh"
    if not deploy_script.is_file():
        evidence = "修复后仍没有项目部署入口 deploy.sh"
        return {
            "ok": False,
            "argv": [],
            "evidence": evidence,
            "data": {"exit_code": None},
        }
    if server is None:
        return {
            "ok": False, "argv": _project_deploy_argv(project),
            "evidence": "deployfix-mcp 配置不可用，修复后部署未执行",
            "data": {"exit_code": None, "execution_plane": "refused"},
        }
    return await asyncio.to_thread(
        _deploy_mcp_call, server, project, timeout_s=timeout_s)


async def _emit_live_progress(
    assembled: Any,
    emit: Callable[..., None],
    published: set[tuple[int, str]],
    published_steps: set[tuple[int, str]] | None = None,
) -> None:
    """Publish a node only after all of its routing dependencies end."""
    runtime = getattr(getattr(assembled, "workflow_agent", None),
                      "_deployfix_runtime", None)
    if runtime is None:
        return
    while True:
        await runtime.wait_steps_changed()
        finished = set()
        for step in list(runtime.steps):
            key = (int(step.started_ms), str(step.state))
            if step.ok:
                finished.add(str(step.state))
            agent = str(step.agent or assembly_role(step.state))
            if key not in published_steps:
                dependencies = [
                    str(dep.get("state") or "")
                    for dep in getattr(step, "depends_on", [])
                    if dep.get("status") == "completed"
                ]
                if all(dep in finished for dep in dependencies):
                    published_steps.add(key)
                    emit("agent_started", state=step.state, agent=agent, mode="live")
            if (key in published_steps and
                    key not in getattr(
                        runtime, "_deployfix_completed_steps", set())):
                runtime._deployfix_completed_steps.add(key)
                emit(
                    "agent_completed",
                    state=step.state,
                    agent=agent,
                    ok=bool(step.ok),
                    invoked=[],
                    summary=str(step.reason or step.evidence or "阶段已结束"),
                )


def assembly_role(state: str) -> str:
    return {
        "INTAKE": "IntakeScout",
        "PLAN": "DependencyPlanner",
        "DIAGNOSE": "Diagnoser",
        "VERIFY": "Verifier",
    }.get(state, state)


def workflow_role(state: str) -> str:
    return dict(zip(
        ("INTAKE", "PLAN", "DIAGNOSE", "VERIFY"),
        ("IntakeScout", "DependencyPlanner", "Diagnoser", "Verifier"),
    )).get(state, state)


async def run(options: RuntimeOptions,
              emit: Callable[..., None] = _emit) -> dict[str, Any]:
    if not str(os.environ.get("WORKFLOW_EXECUTE_TIMEOUT", "")).strip():
        os.environ["WORKFLOW_EXECUTE_TIMEOUT"] = "0"
    from openjiuwen.core.runner import Runner
    from ojw.agents import allowlist as ojw_allowlist
    from ojw.agents import assembly

    if os.name == "nt" and sys.version_info[:2] >= (3, 9):
        try:
            asyncio.set_event_loop_policy(asyncio.WindowsSelectorEventLoopPolicy())
        except AttributeError:
            pass

    prepared_source = ""
    project_root = str(options.expected_root or options.project)
    # A new run must never inherit the previous run's aligned deploy method.
    # The workflow writes the marker again right after PLAN finishes.
    clear_marker = getattr(assembly, "clear_deploy_method_marker", None)
    if callable(clear_marker):
        clear_marker(project_root)
    if str(options.source_url or "").strip():
        root = project_root
        emit("agent_started", seq=1, state="INTAKE",
             agent="IntakeScout", mode="live")
        try:
            source_ok, source_detail = await asyncio.to_thread(
                _ensure_remote_source, options)
        except BaseException as exc:  # noqa: BLE001 - report clone failure
            source_ok, source_detail = False, _error_text(exc)
        if not source_ok:
            emit("warning", code="source_clone_failed", detail=source_detail)
            emit("agent_completed", seq=1, state="INTAKE",
                 agent="IntakeScout", ok=False, invoked=[],
                 summary=source_detail)
            verdict = {
                "workflow_completed": False,
                "project_verdict": "not_verified",
                "verification": None,
                "agents": [{
                    "state": "INTAKE", "agent": "IntakeScout", "ok": False,
                    "invoked": [], "summary": source_detail,
                }],
                "flow": [{
                    "state": "INTAKE", "status": "failed",
                    "reason": source_detail[:500],
                }],
            }
            emit("workflow_completed", **verdict)
            return verdict
        prepared_source = (
            "源码已真实获取并核验：" + root +
            "\n" + source_detail
        )
        emit("agent_step", state="INTAKE", agent="IntakeScout",
             action="获取并核验真实源码",
             reason=source_detail, ok=True, evidence=prepared_source)

    deploy_script = pathlib.Path(project_root, "deploy.sh")
    if os.name == "nt" and deploy_script.is_file():
        # Remote sources are cloned above, so script detection and the receipt
        # boundary must happen only after the real deploy.sh is on disk.
        for prompt_name in ("INTAKE", "PLAN", "DIAGNOSE", "DIAGNOSE_RETRY"):
            prompt = assembly.WORKFLOW_PROMPTS[prompt_name]
            if SCRIPT_ENTRY_HINT.strip() not in prompt:
                assembly.WORKFLOW_PROMPTS[prompt_name] = (
                    prompt.rstrip() + "\n" + SCRIPT_ENTRY_HINT
                )

    receipt_root = ""
    receipt_nonce = ""
    mcp_session = (os.environ.get("DEPLOYFIX_JIUWEN_MCP_SESSION") or "").strip()
    if not mcp_session:
        mcp_session = uuid.uuid4().hex
        os.environ["DEPLOYFIX_JIUWEN_MCP_SESSION"] = mcp_session
    if os.name == "nt" and deploy_script.is_file():
        receipt_root = os.environ.get(
            "DEPLOYFIX_JIUWEN_SCRIPT_RECEIPT_ROOT",
            str(pathlib.Path(os.environ.get("DEPLOYFIX_HOME") or pathlib.Path.home())
                 / ".deployfix"),
        )
        existing_nonce = os.environ.get(
            "DEPLOYFIX_JIUWEN_SCRIPT_RECEIPT_NONCE", "").strip()
        receipt_nonce = existing_nonce or uuid.uuid4().hex
        os.environ["DEPLOYFIX_JIUWEN_SCRIPT_RECEIPT_ROOT"] = receipt_root
        os.environ["DEPLOYFIX_JIUWEN_SCRIPT_RECEIPT_NONCE"] = receipt_nonce
        os.environ["DEPLOYFIX_JIUWEN_MCP_SESSION"] = mcp_session

    _patch_windows_mcp_job_limits()
    assembled = assembly.build(options.binary, project_root)
    if assembled is None:
        raise RuntimeError(assembly.unavailable_reason() or "openJiuwen 装配失败")
    setattr(assembled, "agent_for", functools.partial(workflow_role))
    if prepared_source:
        setattr(assembled, "_deployfix_preseeded_intake", prepared_source)

    if receipt_root and receipt_nonce:
        receipt = (pathlib.Path(receipt_root) / "receipts" /
                   ("receipt-" + receipt_nonce.lower() + ".json"))
        try:
            receipt.unlink()
        except FileNotFoundError:
            pass
        except OSError as exc:
            raise RuntimeError(
                "无法清理上一次的部署脚本验证回执") from exc

    published_steps = set()
    entered_roles = set()
    ended_states = set()
    step_events = set()

    def publish_enter(state, agent, started_ms=0):
        state = str(state or "")
        if not state:
            return
        key = (int(started_ms or 0), state)
        if key in entered_roles:
            return
        entered_roles.add(key)
        emit(
            "agent_started",
            state=state,
            agent=str(agent or assembly.agent_for(state)),
            mode="live",
        )

    def publish_step(step):
        key = (int(getattr(step, "started_ms", 0)),
               str(getattr(step, "state", "")))
        state = str(getattr(step, "state", ""))
        live_steps.add(key)
        deploy_succeeded = bool(getattr(
            runtime_for_state, "deploy_succeeded", False))
        if state == "DIAGNOSE" and not bool(getattr(step, "ok", False)) \
                and deploy_succeeded:
            finished_without_repair.add(state)
            return
        if key not in entered_roles:
            publish_enter(state, getattr(step, "agent", ""), key[0])
        if key in published_steps:
            return
        published_steps.add(key)
        step_events.add(key)
        emit(
            "agent_step",
            state=str(getattr(step, "state", "")),
            agent=str(getattr(step, "agent", "")),
            action=str(getattr(step, "action", "")),
            handoff_to=str(getattr(step, "handoff_to", "") or ""),
            reason=str(getattr(step, "reason", "")),
            ok=bool(getattr(step, "ok", False)),
            evidence=str(getattr(step, "evidence", "")),
        )
        emit(
            "agent_completed",
            state=state,
            agent=str(getattr(step, "agent", "")),
            ok=bool(getattr(step, "ok", False)),
            invoked=[],
            summary=(
                str(getattr(step, "reason", "")) or
                str(getattr(step, "evidence", "")) or
                "阶段已结束"
            )[:4000],
        )
        ended_states.add(state)

    seams = getattr(
        getattr(assembled, "workflow_agent", None),
        "_deployfix_test_seams",
        None,
    )
    if seams is not None:
        seams.on_step = publish_step
        seams.on_enter = publish_enter

    server = await Runner.resource_mgr.add_mcp_server(assembled.server)
    if server is None:
        raise RuntimeError("deployfix-mcp 注册失败")
    if hasattr(server, "is_err") and server.is_err():
        detail = getattr(server, "exception", None) or getattr(server, "err", None)
        raise RuntimeError(
            "deployfix-mcp 注册失败：" + (_error_text(detail) if detail else str(server)))

    verify_result = None
    finalized_probe_state = None

    def verify_evidence(server_override=None, probe_port=None, probe_url=""):
        nonlocal verify_result, finalized_probe_state
        pending = _verify_evidence(
            server_override or server, probe_port, probe_url)

        async def finalize(result):
            nonlocal verify_result, finalized_probe_state
            if inspect.isawaitable(result):
                result = await result
            if inspect.isawaitable(result):
                result = await result
            if not isinstance(result, dict):
                raise RuntimeError("verify_probe returned no structured result")
            result = dict(result)
            probe = _probe_payload(result)
            assembled.verification_authority = dict(result)
            data = result.get("data")
            if not isinstance(data, dict):
                data = {}
            if probe["passed"]:
                data.update({
                    "project_health": "healthy",
                    "passed": True,
                    "evidence": probe["evidence"],
                    "project_verdict": "healthy",
                })
            elif probe["evidence"]:
                data.update({
                    "project_health": "unhealthy",
                    "passed": False,
                    "evidence": probe["evidence"],
                    "project_verdict": "unhealthy",
                })
            data["native_ok"] = bool(probe["native_ok"])
            data.setdefault("agent_tool_calls", ["verify_probe"])
            result["ok"] = bool(probe["passed"])
            result["data"] = data
            if not result.get("text") and probe["evidence"]:
                result["text"] = "\n".join(probe["evidence"])
            ledger = getattr(assembled.agents.get("Verifier"),
                             "_deployfix_tool_calls", None)
            if ledger is not None and "verify_probe" not in ledger:
                ledger.append("verify_probe")
            verify_result = result
            finalized_probe_state = dict(result)
            return result

        if inspect.isawaitable(pending):
            async def await_finalized():
                return await finalize(pending)
            return await_finalized()
        result = pending
        if not isinstance(result, dict):
            raise RuntimeError("verify_probe returned no structured result")
        result = dict(result)
        probe = _probe_payload(result)
        assembled.verification_authority = dict(result)
        data = result.get("data")
        if not isinstance(data, dict):
            data = {}
        if probe["passed"]:
            data.update({
                "project_health": "healthy",
                "passed": True,
                "evidence": probe["evidence"],
                "project_verdict": "healthy",
            })
        elif probe["evidence"]:
            data.update({
                "project_health": "unhealthy",
                "passed": False,
                "evidence": probe["evidence"],
                "project_verdict": "unhealthy",
            })
        data["native_ok"] = bool(probe["native_ok"])
        data.setdefault("agent_tool_calls", ["verify_probe"])
        result["ok"] = bool(probe["passed"])
        result["data"] = data
        if not result.get("text") and probe["evidence"]:
            result["text"] = "\n".join(probe["evidence"])
        ledger = getattr(assembled.agents.get("Verifier"),
                         "_deployfix_tool_calls", None)
        if ledger is not None and "verify_probe" not in ledger:
            ledger.append("verify_probe")
        verify_result = result
        finalized_probe_state = dict(result)
        return result


    # Always use the probe bound to this run's registered MCP server. A stale
    # process-level or assembly-level value must never decide a new project.
    bound_verify = verify_evidence
    try:
        # Assembly.run() uses the property setter to bind a configured probe.
        # Supply the one registered for this project before run begins.
        assembled.test_verify = bound_verify
    except Exception as exc:
        if str(exc) != "test-only probe seam":
            raise
        setattr(assembled, "test_verify", bound_verify)
    if getattr(assembled, "_deployfix_bound_verify", None) is not bound_verify:
        assembled.test_verify = bound_verify
    runtime_for_state = getattr(
        getattr(assembled, "workflow_agent", None),
        "_deployfix_runtime", None)
    if runtime_for_state is not None:
        runtime_for_state.verify_callback = bound_verify

    async def deploy_after_repair(runtime_state):
        nonlocal verify_result, finalized_probe_state, graph_output
        # Diagnosis is complete before this call. Deployment is a separate
        # step and must not turn an old probe into a health claim.
        verify_result = None
        finalized_probe_state = None
        assembled.verification_authority = {}
        assembled.last_verify_result = None
        runtime_state.resume_state = "VERIFY"
        runtime_state.active_state = "PLAN"
        runtime_state.active_agent = "ProjectDeployer"
        runtime_state.active_started_ms = int(time.time() * 1000)
        runtime_state._pending_agent = "ProjectDeployer"
        # Deploying after a repair is a new attempt. The old Verifier failure
        # must not count toward the retry limit that controls this attempt.
        runtime_state.attempts = 0
        emit("agent_started", state="PLAN", agent="ProjectDeployer",
             mode="live")
        deploy_root = str(
            getattr(runtime_state, "project_root", "")
            or options.expected_root
            or options.project
            or ""
        )
        deployment = await _run_project_deploy(
            project=deploy_root,
            emit=emit,
            timeout_s=DEPLOY_TIMEOUT_S,
            server=assembled.server,
        )
        evidence = str(deployment.get("evidence") or "")
        record_method = getattr(
            assembly, "record_effective_deploy_method", None)
        clear_method = getattr(
            assembly, "clear_deploy_method_marker", None)
        declared_method = str(
            getattr(runtime_state, "declared_deploy_method", "")
            or options.deploy_method
            or ""
        ).strip().lower()
        if declared_method not in getattr(assembly, "DEPLOY_METHODS", ()):
            declared_method = ""
        if deployment.get("ok") and callable(record_method):
            argv_text = " ".join(
                str(part) for part in (deployment.get("argv") or []))
            record_method(
                deploy_root, "script", declared=declared_method,
                evidence=argv_text or "deploy.sh")
            runtime_state.effective_deploy_method = "script"
            replace_method = getattr(
                assembly, "_replace_deploy_method", None)
            if callable(replace_method):
                runtime_state.query = replace_method(
                    getattr(runtime_state, "query", ""), "script")
            if declared_method and declared_method != "script":
                emit("warning", code="deploy_method_realigned",
                     detail=(
                         "部署方式已对齐：接入声明为「" + declared_method +
                         "」，修复后部署实际使用「script」，后续验证按「script」执行"))
        elif callable(clear_method):
            clear_method(deploy_root)
        runtime_state.steps.append(assembly.WorkflowStep(
            state="PLAN",
            agent="ProjectDeployer",
            action="执行修复后的项目部署",
            handoff_to="Verifier" if deployment.get("ok") else "",
            reason=evidence[:500],
            started_ms=runtime_state.active_started_ms,
            ended_ms=int(time.time() * 1000),
            ok=bool(deployment.get("ok")),
            evidence=evidence,
            depends_on=[{
                "state": "DIAGNOSE", "status": "completed",
            }],
        ))
        emit("agent_completed", state="PLAN", agent="ProjectDeployer",
             ok=bool(deployment.get("ok")), invoked=[],
             summary=evidence[:4000])
        emit("agent_completed", state="DIAGNOSE", agent="Diagnoser",
             ok=True, invoked=invoked_tools("Diagnoser"),
             summary=str(runtime_state.phase_evidence.get(
                 "DIAGNOSE", "diagnosis repair was applied"))[:4000])
        if not deployment.get("ok"):
            failed = {
                "workflow_completed": False,
                "project_verdict": "not_verified",
                "verification": None,
                "agents": [],
                "flow": [
                    {"state": "INTAKE", "status": "completed",
                     "reason": "source inspected"},
                    {"state": "DIAGNOSE", "status": "completed",
                     "reason": "repair mutation applied"},
                    {"state": "PLAN", "status": "failed",
                     "reason": evidence[:500]},
                    {"state": "VERIFY", "status": "pending",
                     "reason": "waiting for repaired deployment"},
                ],
            }
            graph_output = failed
            assembled.last_state = failed
        return deployment

    assembled.deploy_after_repair = deploy_after_repair

    calls = {
        name: getattr(agent, "_deployfix_tool_calls", [])
        for name, agent in assembled.agents.items()
    }
    def invoked_tools(name):
        ledger = calls.get(name)
        if not ledger:
            ledger = getattr(assembled, "last_invoked", {}).get(name, [])
        return [ojw_allowlist.runtime_name(str(tool)) for tool in ledger]

    def assert_allowlisted(name, invoked):
        normalized = [
            ojw_allowlist.runtime_name(str(tool)) for tool in invoked
        ]
        outside = sorted(set(normalized) - set(ojw_allowlist.ALLOWLISTS[name]))
        if outside:
            raise RuntimeError(
                f"{name} 调用了白名单外的工具：{', '.join(outside)}")

    results: list[dict[str, Any]] = []
    flow: list[dict[str, Any]] = []
    state_status: dict[str, dict[str, Any]] = {}
    partial_states: set[str] = set()
    source_prepare: tuple[bool, str] | None = (
        (True, prepared_source) if prepared_source else None)
    if prepared_source:
        runtime_state = getattr(
            getattr(assembled, "workflow_agent", None),
            "_deployfix_runtime", None)
        if runtime_state is not None:
            runtime_state.resume_state = "PLAN"
        state_status["INTAKE"] = {
            "state": "INTAKE",
            "status": "completed",
            "reason": prepared_source[:500],
        }

    expected_states = list(_runtime_states(options.mission))
    runtime_state_for_run = getattr(
        getattr(assembled, "workflow_agent", None),
        "_deployfix_runtime",
        None,
    )
    runner_started = False
    step_started: dict[str, int] = {}
    finished_without_repair: set[str] = set()
    set_tool_event_sink = getattr(assembly, "set_tool_event_sink", None)
    if callable(set_tool_event_sink):
        set_tool_event_sink(emit)
    try:
        await _runner_lifecycle(Runner, "start")
        runner_started = True
        live_steps: set[tuple[int, str]] = set()
        graph_inputs = {"query": _prompt("IntakeScout", options)}
        run_method = assembled.run
        accepts_options = False
        try:
            accepts_options = (
                "options" in inspect.signature(run_method).parameters)
        except (TypeError, ValueError):
            pass
        if accepts_options:
            graph_inputs["options"] = options
        graph_output = None
        if source_prepare is not None and not source_prepare[0]:
            graph_output = None
        else:
            if getattr(run_method, "__self__", None) is assembled:
                graph_output = await assembled.run(graph_inputs)
            else:
                graph_output = await run_method(graph_inputs)
        graph_state = getattr(assembled, "last_state", None)
        if not isinstance(graph_state, dict):
            graph_state = graph_output if isinstance(graph_output, dict) else {}
        graph_flow = graph_state.get("flow")
        graph_flow = graph_flow if isinstance(graph_flow, list) else []
        graph_flow_by_state = {
            str(row.get("state") or ""): row
            for row in graph_flow if isinstance(row, dict)
        }
        for state in finished_without_repair:
            graph_flow_by_state[state] = {
                "state": state,
                "status": "skipped",
                "reason": "deployment retry completed before a repair was needed",
            }
            state_status[state] = dict(graph_flow_by_state[state])
            if state not in ended_states:
                emit("agent_skipped", seq=len(state_status),
                     state=state, agent=assembly.agent_for(state),
                     reason=graph_flow_by_state[state]["reason"])
                ended_states.add(state)
        if finished_without_repair:
            runtime_state = getattr(
                getattr(assembled, "workflow_agent", None),
                "_deployfix_runtime",
                None,
            )
            phase_status = getattr(runtime_state, "phase_status", None)
            if isinstance(phase_status, dict):
                phase_status["DIAGNOSE"] = "skipped"
        runtime_state = getattr(
            getattr(assembled, "workflow_agent", None),
            "_deployfix_runtime", None)
        preview_steps = getattr(runtime_state, "preview_steps", [])
        if isinstance(preview_steps, list):
            for row in preview_steps:
                if not isinstance(row, dict):
                    continue
                state = str(row.get("state") or "")
                if not state or graph_flow_by_state.get(
                        state, {}).get("status") == "skipped":
                    continue
                key = (int(row.get("started_ms") or 0), state)
                if key in step_events:
                    continue
                step_events.add(key)
                if key not in live_steps:
                    live_steps.add(key)
                    emit(
                        "agent_started",
                        state=state,
                        agent=str(row.get("agent") or assembly.agent_for(state)),
                        mode="live",
                    )
                emit(
                    "agent_step",
                    state=state,
                    agent=str(row.get("agent") or assembly.agent_for(state)),
                    action=str(row.get("action") or ""),
                    handoff_to=str(row.get("handoff_to") or ""),
                    reason=str(row.get("reason") or ""),
                    ok=bool(row.get("ok", False)),
                    evidence=str(row.get("evidence") or ""),
                )
        deployment_after_repair = next((
            step for step in reversed(
                getattr(runtime_state_for_run, "steps", []))
            if getattr(step, "agent", "") == "ProjectDeployer"
        ), None)
        if deployment_after_repair is not None:
            graph_flow_by_state["PLAN"] = {
                "state": "PLAN",
                "status": (
                    "completed"
                    if bool(getattr(deployment_after_repair, "ok", False))
                    else "failed"
                ),
                "reason": str(
                    getattr(deployment_after_repair, "evidence", "") or ""),
            }
        by_state = {
            str(row.get("state") or ""): row
            for row in graph_flow if isinstance(row, dict)
        }
        final_steps = graph_state.get("steps")
        if isinstance(final_steps, list):
            for row in final_steps:
                if not isinstance(row, dict):
                    continue
                key = (
                    int(row.get("started_ms") or 0),
                    str(row.get("state") or ""),
                )
                state = key[1]
                if graph_flow_by_state.get(state, {}).get("status") == "skipped":
                    continue
                if key in step_events:
                    continue
                step_events.add(key)
                if key not in live_steps:
                    live_steps.add(key)
                    emit(
                        "agent_started",
                        state=state,
                        agent=str(row.get("agent") or assembly.agent_for(state)),
                        mode="live",
                    )
                emit(
                    "agent_step",
                    state=state,
                    agent=str(row.get("agent") or assembly.agent_for(state)),
                    action=str(row.get("action") or ""),
                    handoff_to=str(row.get("handoff_to") or ""),
                    reason=str(row.get("reason") or ""),
                    ok=bool(row.get("ok", False)),
                    evidence=str(row.get("evidence") or ""),
                )
        graph_steps = graph_state.get("steps")
        step_rows = graph_steps if isinstance(graph_steps, list) else []
        step_started = {
            str(row.get("state") or ""): int(row.get("started_ms") or 0)
            for row in step_rows if isinstance(row, dict)
        }
        runtime_states = list(_runtime_states(options.mission))
        for state in ("INTAKE", "PLAN", "DIAGNOSE", "VERIFY"):
            phase_status = str(by_state.get(state, {}).get("status") or "")
            if state not in runtime_states and phase_status not in {
                    "", "ready", "skipped", "not_needed", "no_repair"}:
                runtime_states.append(state)
        runtime_states = [
            state for state in ("INTAKE", "PLAN", "DIAGNOSE", "VERIFY")
            if state in runtime_states
        ]
        for index, state in enumerate(runtime_states, start=1):
            name = assembly.agent_for(state)
            phase = by_state.get(state, {})
            status = str(phase.get("status") or "")
            reason = str(phase.get("reason") or "")
            if (source_prepare is not None and not source_prepare[0] and
                    state not in state_status and
                    state_status.get("INTAKE", {}).get("status") == "failed"):
                state_status[state] = {
                    "state": state,
                    "status": "skipped",
                    "reason": "source acquisition failed before this phase",
                }
                emit("agent_skipped", seq=index, state=state, agent=name,
                     reason="source acquisition failed before this phase")
                ended_states.add(state)
                continue
            if (state == "INTAKE" and source_prepare is not None and
                    source_prepare[0]):
                status = "completed"
                reason = source_prepare[1]
            invoked = invoked_tools(name)
            assert_allowlisted(name, invoked)
            if (status in {"ready", "skipped"} or
                    (state == "DIAGNOSE" and
                     status in {"not_needed", "no_repair"})):
                state_status[state] = {
                    "state": state, "status": "skipped",
                    "reason": reason or "phase is not part of this mission",
                }
                if state not in ended_states:
                    emit("agent_skipped", seq=index, state=state, agent=name,
                         reason=reason)
                    ended_states.add(state)
                continue
            live_key = (int(step_started.get(state, 0)), state)
            if (state not in partial_states and
                    live_key not in live_steps):
                emit("agent_started", seq=index, state=state, agent=name,
                     mode="live")
            ok = status == "completed"
            if state == "VERIFY":
                verify_step = next((
                    step for step in reversed(step_rows)
                    if step.get("state") == "VERIFY"
                ), None)
                if verify_step is not None:
                    ok = bool(verify_step.get("ok"))
            summary = reason or (
                "阶段已完成" if ok else "工作流没有返回这一阶段的可用结论")
            row = {
                "state": state, "agent": name, "ok": ok,
                "invoked": invoked, "summary": summary[:4000],
            }
            results.append(row)
            if state not in ended_states:
                emit("agent_completed", seq=index, state=state, agent=name,
                     ok=ok, invoked=invoked, summary=row["summary"])
                ended_states.add(state)
            state_status[state] = {
                "state": state, "status": "completed" if ok else "failed",
                "reason": row["summary"][:500],
            }
            if not ok:
                partial_states.add(state)
    except asyncio.CancelledError:
        raise
    except BaseException as exc:
        detail = _error_text(exc)
        completed_states = {
            state for state, entry in state_status.items()
            if entry.get("status") in ("completed", "skipped")
        }
        for index, state in enumerate(
                _runtime_states(options.mission), start=1):
            if state in completed_states:
                continue
            name = assembly.agent_for(state)
            state_status[state] = {
                "state": state, "status": "failed", "reason": detail[:500],
            }
            results.append({
                "state": state, "agent": name, "ok": False,
                "invoked": invoked_tools(name), "summary": detail[:4000],
            })
            emit("agent_completed", seq=index, state=state, agent=name,
                 ok=False, invoked=invoked_tools(name), summary=detail[:4000])
            partial_states.add(state)
    finally:
        if callable(set_tool_event_sink):
            set_tool_event_sink(None)
        try:
            await Runner.resource_mgr.remove_mcp_server(
                server_id=assembled.server.server_id, ignore_exception=False)
        except BaseException as exc:  # noqa: BLE001 - cleanup is observable
            emit("warning", code="mcp_cleanup_failed", detail=_error_text(exc))
        if runner_started:
            try:
                await _runner_lifecycle(Runner, "stop")
            except BaseException as exc:  # noqa: BLE001 - cleanup is observable
                emit("warning", code="runner_cleanup_failed",
                     detail=_error_text(exc))

    # A resumed role can finish without reparsing the start query. Prefer the
    # runtime's exact intent over a default selected by an older wrapper.
    runtime_state = getattr(
        getattr(assembled, "workflow_agent", None),
        "_deployfix_runtime", None,
    )
    effective_mission = (
        str(getattr(runtime_state, "intent", "") or "").strip()
        or options.mission
    )
    required_states = list(_workflow_requirement(
        effective_mission, state_status))
    completed_deployment = (
        state_status.get("PLAN", {}).get("status") == "completed"
    )
    blocking_partial = partial_states.intersection(required_states)
    workflow_completed = all(
        state_status.get(state, {}).get("status") == "completed"
        for state in required_states
    ) and not blocking_partial
    verification = None
    last_state = getattr(assembled, "last_state", {}) or {}
    steps = list(last_state.get("steps", []))
    step_started = {
        str(row.get("state") or ""): int(row.get("started_ms") or 0)
        for row in steps if isinstance(row, dict)
    }
    result_by_state = {
        str(row.get("state") or ""): row for row in results
    }
    authority = _probe_authority(
        finalized_probe_state, verify_result, assembled,
        runtime_state_for_run)
    verify_step = None
    for step in steps:
        row = result_by_state.get(str(step.get("state") or ""))
        if row is None:
            continue
        if str(step.get("state") or "") == "VERIFY":
            row["ok"] = bool(step.get("ok", False)) and row.get("ok", False)
            verify_step = dict(step)
        evidence = str(step.get("evidence") or "").strip()
        if not evidence:
            continue
        row["summary"] = evidence[:4000]
    final = next((row for row in results if row["state"] == "VERIFY"), None)
    if final is not None and authority["passed"]:
        final["ok"] = True
        final["summary"] = "\n".join(authority["evidence"])[:4000]
    if final is None or not final.get("ok", False):
        workflow_completed = False
        if final and final.get("summary"):
            final["summary"] += "\n\nverify_probe 未通过，项目不判定为健康。"
    if workflow_completed:
        verification = _ensure_verification(results, authority)
        if isinstance(verification, dict):
            verification.setdefault("native_ok", authority["native_ok"])
            # Script projects have no listening port. Surface the executed
            # deploy.sh receipt as structured evidence so the Web layer can
            # distinguish a real script success from a model-only claim.
            evidence_text = "\n".join(
                str(item) for item in verification.get("evidence") or [])
            if ("无服务端口" in evidence_text or
                    "脚本部署已实际执行" in evidence_text):
                verification["executed_script"] = True
                verification["script_evidence"] = {
                    "path": "deploy.sh",
                    "evidence": evidence_text[:1000],
                }
        if verification is None:
            workflow_completed = False
            final = results[-1]
            final["ok"] = False
            final["summary"] += (
                "\n\nVerifier 没有返回可审计的结构化健康结论，"
                "项目不判定为健康。"
            )
    # The actual tool ledger lives on the workflow-assembly agents because the
    # runtime executes `assembled.run`, not four fresh direct-agent sessions.
    for row in results:
        row["invoked"] = invoked_tools(row["agent"])
        assert_allowlisted(row["agent"], row["invoked"])
    for state in ("INTAKE", "PLAN", "DIAGNOSE", "VERIFY"):
        if state in state_status:
            flow.append(dict(state_status[state]))
        elif state not in required_states:
            reason = (
                "deployment completed without a failure to diagnose"
                if state == "DIAGNOSE" else
                "phase is not part of this mission"
            )
            flow.append({
                "state": state, "status": "skipped",
                "reason": reason,
            })
            if state not in ended_states:
                emit("agent_skipped", seq=len(flow), state=state,
                     agent=assembly.agent_for(state), reason=reason)
                ended_states.add(state)
    verdict = {
        "workflow_completed": workflow_completed,
        "project_verdict": (
            verification["project_health"] if verification else "not_verified"
        ),
        "verification": verification,
        "agents": results,
        "flow": flow,
        "observations": _tool_observations(
            list(getattr(runtime_state_for_run, "tool_results", []) or [])),
    }
    try:
        from ojw import memory_bridge
        runtime_memory_mode = str(
            getattr(runtime_state_for_run, "memory_mode", "") or "").strip()
        verdict["memory"] = {
            "enabled": _truthy(os.environ.get("DEPLOYFIX_JIUWEN_MEMORY")),
            "last_mode": memory_bridge.last_mode(),
            "runtime_mode": runtime_memory_mode or memory_bridge.last_mode(),
            "written": bool(getattr(runtime_state_for_run, "memory_written", False)),
            "backend": str(getattr(
                runtime_state_for_run, "memory_backend_used", "") or ""),
            "case_preview": getattr(
                runtime_state_for_run, "memory_case_preview", None),
            "write_diagnostic": memory_bridge.last_write_diagnostic(),
        }
    except Exception:
        pass
    emit("workflow_completed", **verdict)
    return verdict


_STREAM_DRAIN_MAX_CHUNKS = 4096


async def _drain_agent_stream(stream) -> None:
    iterator = stream.__aiter__()
    try:
        for _ in range(_STREAM_DRAIN_MAX_CHUNKS):
            await iterator.__anext__()
    except StopAsyncIteration:
        return
    raise RuntimeError("Agent stream exceeded its bounded consumer budget")


async def _run_agent_in_session(Runner, agent, inputs: dict[str, Any]):
    """Run a ReActAgent with the SDK-supported session lifecycle."""
    from openjiuwen.core.single_agent import create_agent_session

    timeout_s = AGENT_TIMEOUT_S
    session_id = f"deployfix-{uuid.uuid4().hex}"
    card = getattr(agent, "card", None)
    if card is None:
        raise RuntimeError(
            f"{type(agent).__name__} 缺少 openJiuwen AgentCard")
    envs = getattr(getattr(agent, "config", None), "_env", None)
    try:
        agent_session = create_agent_session(
            session_id=session_id, envs=envs, card=card,
        )
    except TypeError:
        # The SDK used by older published runtimes predates the explicit
        # toggle. Their post_run closes the stream unconditionally.
        agent_session = create_agent_session(
            session_id=session_id, envs=envs, card=card)
    await agent_session.pre_run(inputs=inputs)
    stream_task = None
    invocation: asyncio.Task | None = None
    progress_sequence = 0

    async def report_waiting() -> None:
        nonlocal progress_sequence
        while invocation is not None and not invocation.done():
            try:
                await asyncio.wait_for(
                    asyncio.shield(invocation), timeout=5)
                return
            except asyncio.TimeoutError:
                progress_sequence += 1
                _emit(
                    "agent_waiting",
                    agent=str(getattr(card, "name", "")),
                    phase="model",
                    elapsed_s=progress_sequence * 5,
                )

    stream_iterator = getattr(agent_session, "stream_iterator", None)
    if callable(stream_iterator):
        stream_task = asyncio.create_task(
            _drain_agent_stream(stream_iterator()),
            name=f"{session_id}-stream",
        )
        await asyncio.sleep(0)
    try:
        invocation = asyncio.create_task(_invoke_with_retry(
            agent,
            {**inputs, "conversation_id": session_id},
            agent_session,
            agent_name=str(getattr(card, "name", "") or "Agent"),
        ))
        progress_task = asyncio.create_task(
            report_waiting(), name=f"{session_id}-progress")
        try:
            return await invocation
        finally:
            progress_task.cancel()
            await asyncio.gather(progress_task, return_exceptions=True)
    finally:
        post_run = getattr(agent_session, "post_run", None)
        if callable(post_run):
            try:
                await asyncio.wait_for(post_run(), timeout=5)
            except BaseException as exc:
                _emit("warning", code="agent_session_cleanup_failed",
                      detail=_error_text(exc))
        if stream_task is not None:
            try:
                async with asyncio.timeout(5):
                    await asyncio.shield(stream_task)
            except BaseException as exc:
                stream_task.cancel()
                await asyncio.gather(stream_task, return_exceptions=True)
                _emit("warning", code="agent_stream_drain_failed",
                      detail=_error_text(exc))
        release = getattr(Runner, "release", None)
        if callable(release):
            try:
                await asyncio.wait_for(
                    release(session_id, force=True), timeout=min(timeout_s, 30)
                )
            except BaseException as exc:
                _emit("warning", code="agent_session_cleanup_failed",
                      detail=_error_text(exc))


# ── 中断重试：网络 / 限流 / 余额类错误的分类与退避 ────────────────────────────────
#: 这些标志出现在异常文本里时，重试没有意义（帐户余额不足 / key 无效）。
_TERMINAL_BILLING = (
    "insufficient_quota", "insufficient quota", "exceeded your current quota",
    "billing", "arrears", "balance", "402", "payment required",
    "欠费", "余额不足", "余额不够", "账户余额",
)
#: 可重试的瞬态类型（网络断开、超时、限流、上游 5xx）。
_RETRYABLE_MARKERS = (
    "timeout", "timed out", "connection", "connectionerror", "remotedisconnected",
    "apiconnectionerror", "apiconnectionerror", "broken pipe", "reset by peer",
    "econnrefused", "econnreset", "eai_again", "temporarily unavailable",
    "rate limit", "rate_limit", "too many requests", "429", "502", "503", "504",
    "overloaded", "service unavailable", "bad gateway", "gateway timeout",
)
#: 退避策略：第 1/2/3 次失败后分别等待 n 秒。环境变量可单独调整上限。
_RETRY_BACKOFF_S = (2.0, 5.0, 10.0)


def _classify_retryable(exc: BaseException) -> tuple[bool, str]:
    text = ""
    try:
        text = (" ".join(str(x) for x in exc.args) or str(exc)).lower()
    except BaseException:
        text = ""
    name = type(exc).__name__.lower()
    haystack = (text + " " + name).strip()
    for marker in _TERMINAL_BILLING:
        if marker in haystack:
            return False, "账户/计费类错误（不重试）：" + str(exc)[:200]
    for marker in _RETRYABLE_MARKERS:
        if marker in haystack:
            return True, str(exc)[:200]
    if name in {"timeouterror", "connectionerror", "remotedisconnected", "omerror"}:
        return True, str(exc)[:200]
    return False, str(exc)[:200]


def _retry_backoff_s(attempt: int) -> float:
    """第 *attempt* 次重试前的等待时间（秒）；超出表长就不再重试。"""
    index = max(0, int(attempt) - 1)
    if index >= len(_RETRY_BACKOFF_S):
        return -1.0
    raw = str(os.environ.get("DEPLOYFIX_JIUWEN_RETRY_MAX_S", "") or "").strip()
    cap = 60.0
    try:
        if raw:
            cap = max(1.0, float(raw))
    except ValueError:
        cap = 60.0
    return min(_RETRY_BACKOFF_S[index], cap)


def _emit_retry(agent: str, attempt: int, delay: float, detail: str) -> None:
    _emit("warning", code="agent_retrying", agent=agent,
          attempt=attempt, delay_s=delay,
          detail=("模型调用中断，%.0fs 后重试（第 %d 次）：" % (delay, attempt)) + detail[:300])


def _exception_chain_text(exc: BaseException) -> str:
    """Flatten the exception + __cause__/__context__/SDK wrapper chain into text."""
    parts: list[str] = []
    seen: set[int] = set()
    current: Any = exc
    for _ in range(12):
        if current is None or id(current) in seen:
            break
        seen.add(id(current))
        parts.append(type(current).__name__)
        try:
            text = str(current)
        except BaseException:
            text = ""
        if text:
            parts.append(text)
        current = getattr(current, "__cause__", None) or getattr(current, "__context__", None)
    return " | ".join(parts)


def _agent_failure_text(agent: Any) -> str:
    """Look for the provider error the SDK swallowed behind a generic failure."""
    for name in ("error", "last_error", "exception", "exception_info"):
        value = getattr(agent, name, None)
        if isinstance(value, BaseException):
            return _exception_chain_text(value)
        if value:
            return str(value)
    return ""


async def _retry_sleep(delay: float) -> None:
    """Backoff sleep (patchable in tests)."""
    await asyncio.sleep(delay)


async def _invoke_with_retry(agent, inputs: dict[str, Any], agent_session: Any,
                             *, agent_name: str) -> Any:
    attempt = 0
    while True:
        try:
            return await agent.invoke(
                {**inputs, "conversation_id": agent_session}, agent_session
            )
        except asyncio.CancelledError:
            raise
        except BaseException as exc:
            candidates = _exception_chain_text(exc)
            context = _agent_failure_text(agent)
            if context and context not in candidates:
                candidates = candidates + " | " + context
            decision = None
            for source in (exc, RuntimeError(candidates)):
                decision = _classify_retryable(source)
                if decision[1]:
                    break
            # A terminal billing/auth error found anywhere in the chain wins.
            for marker in _TERMINAL_BILLING:
                if marker in candidates.lower():
                    decision = (False, "账户/计费类错误（不重试）：" + candidates[:300])
                    break
            retryable, detail = decision if decision else (False, candidates[:300])
            if not retryable:
                _emit("warning", code="agent_failed_terminal",
                      agent=agent_name, detail=detail[:400])
                raise
            attempt += 1
            delay = _retry_backoff_s(attempt)
            if delay < 0:
                _emit("warning", code="agent_retry_exhausted",
                      agent=agent_name, attempts=attempt - 1, detail=detail[:400])
                raise
            _emit_retry(agent_name, attempt, delay, detail)
            await _retry_sleep(delay)


async def _runner_lifecycle(Runner, operation: str, **kwargs: Any):
    """Isolate SDK lifecycle calls so tests do not open the global event loop."""
    method = getattr(Runner, operation)
    if not inspect.iscoroutinefunction(method):
        raise RuntimeError(
            f"openJiuwen Runner.{operation} 不是异步生命周期接口")
    return await method(**kwargs)


def _safe_int(value: Any) -> int:
    try:
        return int(value or 0)
    except (TypeError, ValueError):
        return 0


def _observation_data(result: Any) -> tuple[dict[str, Any], dict[str, Any]]:
    if not isinstance(result, dict):
        return {}, {}
    outer = result
    data = result.get("data") if isinstance(result.get("data"), dict) else {}
    for _ in range(6):
        if not isinstance(outer, dict):
            break
        # 1. peel transport wrappers: {"result": ...}, {"data": ...}, {"text": ...}
        wrapped = None
        if "result" in outer and set(outer) <= {"result", "_mcp_result", "ok", "isError"}:
            wrapped = outer.get("result")
        elif not outer.get("data") and not outer.get("ok"):
            for key in ("structuredContent", "structured_content", "data", "text"):
                value = outer.get(key)
                if isinstance(value, (dict, str)):
                    wrapped = value
                    break
        if wrapped is not None and wrapped is not outer:
            if isinstance(wrapped, str):
                text = wrapped.strip()
                if not text.startswith(("{", "[")):
                    break
                try:
                    parsed = json.loads(text)
                except (TypeError, ValueError):
                    break
                if not isinstance(parsed, dict):
                    break
                outer = parsed
            elif isinstance(wrapped, dict):
                outer = wrapped
            else:
                break
            if isinstance(outer.get("data"), dict):
                data = outer["data"]
            continue
        # 2. a text field carrying the legacy JSON envelope
        text = str(outer.get("text") or outer.get("output") or "").strip()
        if not text.startswith("{"):
            break
        try:
            parsed = json.loads(text)
        except (TypeError, ValueError):
            break
        if not isinstance(parsed, dict):
            break
        if isinstance(parsed.get("data"), dict):
            data = parsed["data"]
        if "ok" in parsed:
            outer = parsed
            continue
        break
    return outer, data


def _tool_observations(results: list[dict[str, Any]]) -> list[dict[str, Any]]:
    """Project executed tools into bounded, auditable execution evidence."""
    out: list[dict[str, Any]] = []
    for row in results:
        if not isinstance(row, dict):
            continue
        raw_tool = str(row.get("tool") or "").strip()
        try:
            from ojw.agents.allowlist import runtime_name as _runtime_name
            tool = _runtime_name(raw_tool)
        except Exception:
            tool = raw_tool.removeprefix("mcp_deployfix_")
            if tool.startswith("mcp_"):
                tool = tool.split("mcp_")[-1]
        if tool not in {"exec_command", "wait_service_ready", "http_probe", "verify_probe"}:
            continue
        result = row.get("result")
        outer, data = _observation_data(result)
        ok = outer.get("ok") is not False and result.get("ok") is not False if isinstance(result, dict) else False
        # SDK wrappers may keep the native flag only in text/data.
        if isinstance(data.get("ok"), bool):
            ok = data["ok"] and ok
        args = row.get("arguments")
        if isinstance(args, str):
            try: args = json.loads(args)
            except (TypeError, ValueError): args = {}
        if not isinstance(args, dict): args = {}
        port = _safe_int(data.get("port") or args.get("port"))
        if not port:
            url = str(data.get("url") or args.get("url") or outer.get("url") or "")
            match = re.search(r"https?://(\d+)-app\.localhost(?::\d+)?", url)
            if match:
                port = _safe_int(match.group(1))
            if not port:
                match = re.search(r"(?:localhost|127\.0\.0\.1|\[::1\]):(\d+)", url)
                if match: port = _safe_int(match.group(1))
        url = str(data.get("url") or args.get("url") or outer.get("url") or "")
        preview_url = str(data.get("preview_url") or outer.get("preview_url") or "")
        status = _safe_int(data.get("status") or data.get("http_status"))
        pid = _safe_int(data.get("pid"))
        sandboxed = bool(data.get("sandboxed") or outer.get("sandboxed"))
        plane = str(data.get("execution_plane") or outer.get("execution_plane") or "")
        exit_code = data.get("exit_code")
        exit_value = _safe_int(exit_code) if exit_code is not None else None
        if exit_value is not None and exit_value != 0:
            ok = False
        observation = {
            "agent": str(row.get("agent") or ""),
            "tool": tool,
            "ok": bool(ok),
        }
        if port > 0 and port <= 65535: observation["port"] = port
        if pid > 0: observation["pid"] = pid
        if url: observation["url"] = url[:500]
        if preview_url: observation["preview_url"] = preview_url[:500]
        if status: observation["http_status"] = status
        if sandboxed: observation["sandboxed"] = True
        if plane: observation["execution_plane"] = plane[:80]
        if tool == "verify_probe": observation["verified"] = bool(ok)
        if exit_value is not None: observation["exit_code"] = exit_value
        out.append(observation)
    return out[-100:]


def _project_verification(results: list[dict[str, Any]]) -> dict[str, Any] | None:
    """Accept a project-health claim only from Verifier's structured output."""
    if not results or results[-1].get("state") != "VERIFY":
        return None
    verifier = next((row for row in reversed(results)
                     if row.get("state") == "VERIFY"), None)
    if verifier is None:
        return None
    summary = str(verifier.get("summary") or "").strip()
    if not summary:
        return None
    candidates = [summary]
    start, end = summary.find("{"), summary.rfind("}")
    if start >= 0 and end > start:
        candidates.append(summary[start:end + 1])
    for candidate in candidates:
        try:
            payload = json.loads(candidate)
        except (TypeError, ValueError):
            continue
        if not isinstance(payload, dict):
            continue
        health = str(payload.get("project_health") or "").strip().lower()
        evidence = payload.get("evidence")
        if health not in {"healthy", "unhealthy", "not_verified"}:
            continue
        if isinstance(evidence, str):
            evidence = [evidence] if evidence.strip() else []
        if not isinstance(evidence, list):
            continue
        rows = [str(item).strip() for item in evidence if str(item).strip()]
        if not rows:
            continue
        # Verifier's step is produced only after the deterministic probe. Its
        # structured evidence is the source of truth; model JSON alone is not.
        if health == "healthy" and summary.strip() == "":
            health = "not_verified"
        return {"project_health": health, "evidence": rows}
    return None


def _ensure_verification(
    results: list[dict[str, Any]],
    authority: dict[str, Any],
) -> dict[str, Any] | None:
    """Attach the real probe authority to a partially structured Verifier row."""
    verification = _project_verification(results)
    if verification is not None or not authority.get("passed"):
        return verification
    evidence = [str(item) for item in authority.get("evidence") or []
                if str(item).strip()]
    if not evidence:
        return None
    verifier = next((row for row in reversed(results)
                     if row.get("state") == "VERIFY"), None)
    if verifier is not None:
        verifier["ok"] = True
        verifier["summary"] = "\n".join(evidence)[:4000]
    return {
        "project_health": "healthy",
        "evidence": evidence,
        "native_ok": bool(authority.get("native_ok")),
        "agent_tool_calls": ["verify_probe"],
    }


def _agent_text(output: Any) -> str:
    if isinstance(output, dict):
        for key in ("output", "result", "text", "content"):
            if output.get(key) not in (None, ""):
                return str(output[key])[:4000]
    return str(output)[:4000]


def main(argv: list[str] | None = None) -> int:
    args_list = list(sys.argv[1:] if argv is None else argv)
    runtime_root = str(os.environ.get("DEPLOYFIX_JIUWEN_RUNTIME_ROOT") or "").strip()
    explicit_module_root = any(
        item == "--module-path" or item.startswith("--module-path=")
        for item in args_list
    )
    if runtime_root and not explicit_module_root:
        package_root = str(pathlib.Path(runtime_root).resolve())
        script = str((pathlib.Path(package_root) / "ojw" / "runtime.py").resolve())
        if not pathlib.Path(script).is_file():
            raise RuntimeError("选定的运行时缺少 ojw/runtime.py：" + package_root)
        os.environ["PYTHONPATH"] = package_root
        current = os.path.normcase(str(pathlib.Path(__file__).resolve()))
        selected = os.path.normcase(script)
        if current != selected:
            reexec = [script, "--module-path", package_root, *args_list]
            if os.name == "nt":
                reexec = [subprocess.list2cmdline([item]) for item in reexec]
            os.execv(sys.executable, [sys.executable, *reexec])
            raise RuntimeError("运行时根切换失败：仍加载了旧的 ojw.runtime")
        if package_root not in sys.path:
            sys.path.insert(0, package_root)
        args_list = ["--module-path", package_root, *args_list]
    parser = argparse.ArgumentParser(prog="python -m ojw.runtime")
    parser.add_argument("--module-path", default="")
    sub = parser.add_subparsers(dest="command", required=True)
    probe_parser = sub.add_parser("probe")
    probe_parser.add_argument("--binary", required=True)
    run_parser = sub.add_parser("run")
    run_parser.add_argument("--binary", required=True)
    run_parser.add_argument("--project", required=True)
    run_parser.add_argument("--mission", default="")
    run_parser.add_argument("--deploy-method", default="auto")
    run_parser.add_argument("--expected-root", default="")
    run_parser.add_argument("--source-url", default="")
    run_parser.add_argument("--goal", default="")
    args = parser.parse_args(args_list)
    _keep_protocol_stdout()

    if args.command == "probe":
        # SDK imports and third-party loggers may print to stdout. JSON status
        # is the process protocol, so keep it exclusive to _emit.
        with redirect_stdout(sys.stderr):
            status = probe(args.binary)
        _emit("status", **status)
        return 0

    project = str(pathlib.Path(args.project).resolve())
    try:
        asyncio.run(run(RuntimeOptions(
            binary=args.binary,
            project=project,
            mission=args.mission,
            deploy_method=args.deploy_method,
            expected_root=args.expected_root,
            source_url=args.source_url,
            goal=args.goal,
        )))
    except KeyboardInterrupt:
        return 130
    except BaseException as exc:  # noqa: BLE001 - JSON protocol stays valid
        _emit("runtime_failed", detail=_error_text(exc))
        return 1
    _watchdog_after_verdict()
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
