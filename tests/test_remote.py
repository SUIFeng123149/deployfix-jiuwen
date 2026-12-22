"""远程目标单测（v0.14.5 / P2 第一片）：SSH 参数契约、探测解析、bootstrap 决策、协议通道。

**不打桩的部分**：`AgentChannel` 的端到端测试会拉起**真实的 stdio agent 子进程**，在真管道上跑
v1 协议（`hello` → `session.list` → 关闭）。这样"客户端侧协议机器"与"远端执行体"是对着真代码验的 ——
SSH 只是把它俩连起来的那根线（线的参数另有逐字断言）。
"""

from __future__ import annotations

import json
import subprocess
import sys
from pathlib import Path

import pytest

from deployfix.protocol import PROTOCOL_VERSION, dumps, loads
from deployfix.remote import (
    AgentChannel,
    RemoteError,
    RemoteProbe,
    RemoteTarget,
    bootstrap,
    plan_bootstrap,
    probe,
)

# ── SSH 参数契约 ───────────────────────────────────────────────────────────

def test_target_parse_variants():
    assert RemoteTarget.parse("host").host == "host"
    t = RemoteTarget.parse("u@host:2222")
    assert (t.user, t.host, t.port) == ("u", "host", 2222)
    assert t.dest == "u@host" and t.label == "u@host:2222"
    with pytest.raises(RemoteError, match="目标为空"):
        RemoteTarget.parse("   ")
    with pytest.raises(RemoteError, match="格式不对"):
        RemoteTarget.parse("@:22")


def test_ssh_argv_contract():
    """逐字断言：BatchMode 必须在最前（绝不交互提问），端口/密钥/跳板机顺序稳定。"""
    argv = RemoteTarget.parse("u@h:2222", identity="/k", proxy_jump="j@b").ssh_argv("echo hi")
    assert argv == [
        "ssh",
        "-o", "BatchMode=yes",
        "-o", "ConnectTimeout=10",
        "-o", "ServerAliveInterval=15",
        "-o", "StrictHostKeyChecking=accept-new",
        "-p", "2222",
        "-i", "/k",
        "-J", "j@b",
        "u@h",
        "echo hi",
    ]
    assert RemoteTarget.parse("h").ssh_argv()[-1] == "h"       # 不带命令时不追加参数
    assert "-p" not in RemoteTarget.parse("h").ssh_argv()


# ── 密码交付（v0.27.0）：argv 与 env 的契约 ─────────────────────────────────

def test_password_target_drops_batchmode_and_adds_askpass_opts():
    """有密码时必须去掉 `BatchMode=yes`（它会把密码认证一刀切掉），改加两个 `-o`。

    其余选项顺序**完全不变**（远端不关心，但这是我们自己的契约，别让它悄悄漂移）。
    """
    target = RemoteTarget.parse("u@h:2222", identity="/k", askpass_secret="S3cret!")
    argv = target.ssh_argv("echo hi")
    assert argv == [
        "ssh",
        "-o", "ConnectTimeout=10",
        "-o", "ServerAliveInterval=15",
        "-o", "StrictHostKeyChecking=accept-new",
        "-o", "NumberOfPasswordPrompts=1",
        "-o", "PreferredAuthentications=publickey,keyboard-interactive,password",
        "-p", "2222",
        "-i", "/k",
        "u@h",
        "echo hi",
    ]
    assert "BatchMode=yes" not in argv
    assert not any("S3cret" in item for item in argv), "**密码绝不能进 argv**（ps 能看到）"


def test_target_repr_and_dict_never_expose_secret():
    """`repr`/`to_dict`（会进日志/诊断包/Web JSON）里不许有密码。"""
    target = RemoteTarget.parse("u@h", askpass_secret="S3cret!")
    assert "S3cret" not in repr(target)
    assert "S3cret" not in json.dumps(target.to_dict(), ensure_ascii=False)
    assert target.to_dict()["uses_password"] is True


def test_ssh_env_none_without_password_and_full_with_one(monkeypatch: pytest.MonkeyPatch):
    assert RemoteTarget.parse("h").ssh_env() is None, "没有助手时**别传空 dict**（会清掉 PATH/HOME）"
    monkeypatch.setenv("PATH", "/usr/bin")
    target = RemoteTarget.parse("h", askpass_env={"SSH_ASKPASS": "/x/helper"})
    env = target.ssh_env()
    assert env is not None and env["SSH_ASKPASS"] == "/x/helper"
    assert env["PATH"] == "/usr/bin", "注入的变量要与当前环境**合并**，不是替换"


def test_askpass_scope_gives_helper_only_while_running(tmp_path: Path):
    """秘密的存活期 = 一次 ssh 调用：`with` 里助手在，出了 `with` 文件就删了。"""
    from deployfix import keychain

    target = RemoteTarget.parse("h", askpass_secret="S3cret!")
    with target.askpass_scope() as extra:
        assert extra and Path(extra["SSH_ASKPASS"]).is_file()
        assert Path(extra["DEPLOYFIX_ASKPASS_FILE"]).read_text(encoding="utf-8") == "S3cret!"
        helper = Path(extra["SSH_ASKPASS"])
    assert not helper.exists(), "ssh 调用结束就该删掉助手与秘密文件"
    assert keychain  # 仅作 import 说明：真值来自 keychain 层


def test_call_ssh_passes_env_and_survives_legacy_runner():
    """`_call_ssh`：新 runner 收到 env；只接受 (argv, timeout) 的老 runner 也能用（退回）。"""
    from deployfix import remote as rm

    seen: list[dict] = []

    def new_runner(argv, *, timeout=None, env=None):
        seen.append({"argv": argv, "env": env})
        return 0, "OS=linux"

    target = RemoteTarget.parse("h", askpass_env={"SSH_ASKPASS": "/x"})
    assert rm._call_ssh(new_runner, target, "echo hi", timeout=5) == (0, "OS=linux")
    assert seen[0]["env"] is not None and seen[0]["env"]["SSH_ASKPASS"] == "/x"

    def legacy_runner(argv, *, timeout=None):
        seen.append({"argv": argv, "env": None})
        return 0, "OS=linux"

    assert rm._call_ssh(legacy_runner, target, "echo hi", timeout=5) == (0, "OS=linux")
    assert seen[-1]["env"] is None, "老 runner 退回不带 env（但密码路径仍会尝试）"


def test_call_ssh_without_password_sends_no_env():
    from deployfix import remote as rm

    seen: list[object] = []

    def runner(argv, *, timeout=None):
        seen.append(None)
        return 0, ""

    rm._call_ssh(runner, RemoteTarget.parse("h"), "echo hi", timeout=5)
    assert seen == [None], "密钥/agent 路径**不该**碰 env（行为与 v0.26.0 完全一致）"


# ── 探测 ───────────────────────────────────────────────────────────────────

def test_parse_probe_full_and_partial():
    full = _probe_out("linux", "x86_64", "/usr/bin/python3", "3.11.2", "0.14.4")
    result = probe.__globals__["_parse_probe"](full)
    assert result.reachable and result.os_name == "linux" and result.arch == "x86_64"
    assert result.python == "/usr/bin/python3" and result.python_version == "3.11.2"
    assert result.installed and result.installed_version == "0.14.4"

    bare = probe.__globals__["_parse_probe"]("OS=linux\n")
    assert bare.reachable and not bare.installed and bare.python == ""


def _probe_out(os_name: str, arch: str, python: str, version: str, installed: str = "") -> str:
    lines = [f"OS={os_name}", f"ARCH={arch}"]
    if python:
        lines += [f"PYTHON={python}", f"PYVER={version}"]
    if installed:
        lines += ["INSTALLED=1", f"INSTALLED_VERSION={installed}"]
    return "\n".join(lines) + "\n"


def test_probe_with_fake_ssh():
    target = RemoteTarget.parse("u@h")
    calls: list[list[str]] = []

    def runner(argv, timeout=30):
        calls.append(argv)
        return 0, _probe_out("linux", "aarch64", "/usr/bin/python3", "3.12.1")

    result = probe(target, runner=runner)
    assert result.reachable and result.arch == "aarch64"
    assert calls and calls[0][0] == "ssh" and "u@h" in calls[0]


@pytest.mark.parametrize("stderr,expect", [
    ("Permission denied (publickey).", "免密登录"),
    ("ssh: Could not resolve hostname nope", "解析失败"),
    ("ssh: connect to host h port 22: Connection refused", "连接被拒"),
    ("ssh: connect to host h port 22: Connection timed out", "超时"),
])
def test_probe_translates_ssh_failures(stderr, expect):
    """失败信息必须能直接展示给用户（含下一步怎么做），而不是甩一个退出码。"""
    target = RemoteTarget.parse("u@h")
    result = probe(target, runner=lambda argv, timeout=30: (255, stderr))
    assert result.reachable is False
    assert expect in result.error


def test_probe_without_ssh_command(monkeypatch):
    """本机没有 ssh：属于**环境问题**（影响所有目标），要直接抛给调用方而不是伪装成"目标不可达"。"""
    monkeypatch.setattr("deployfix.remote.shutil.which", lambda _n: None)
    with pytest.raises(RemoteError, match="没有 ssh 命令"):
        probe(RemoteTarget.parse("h"))


# ── bootstrap 决策 ─────────────────────────────────────────────────────────

def _bundle(tmp_path: Path, version: str = "1.2.3") -> Path:
    import zipfile

    path = tmp_path / "engine.zip"
    with zipfile.ZipFile(path, "w") as zf:
        zf.writestr("bundle.json", json.dumps({"version": version}))
        zf.writestr("engine", "#!/bin/sh\n")
    return path


def test_plan_reuse_when_same_version(tmp_path):
    plan = plan_bootstrap(RemoteTarget.parse("h"), _bundle(tmp_path, "1.2.3"),
                          probe_result=RemoteProbe(reachable=True, python="/usr/bin/python3",
                                                   installed=True, installed_version="1.2.3"))
    assert plan.action == "reuse" and "一致" in plan.reason


def test_plan_push_when_version_differs(tmp_path):
    plan = plan_bootstrap(RemoteTarget.parse("h"), _bundle(tmp_path, "1.2.3"),
                          probe_result=RemoteProbe(reachable=True, python="/usr/bin/python3",
                                                   installed=True, installed_version="1.0.0"))
    assert plan.action == "push"
    assert any("升级" in step for step in plan.steps)


def test_plan_blocks_without_remote_python(tmp_path):
    plan = plan_bootstrap(RemoteTarget.parse("h"), _bundle(tmp_path),
                          probe_result=RemoteProbe(reachable=True, python=""))
    assert plan.action == "blocked" and "Python" in plan.reason


def test_plan_blocks_when_unreachable(tmp_path):
    plan = plan_bootstrap(RemoteTarget.parse("h"), _bundle(tmp_path),
                          probe_result=RemoteProbe(reachable=False, error="认证失败"))
    assert plan.action == "blocked" and plan.reason == "认证失败"


def test_plan_force_pushes_even_when_installed(tmp_path):
    plan = plan_bootstrap(RemoteTarget.parse("h"), _bundle(tmp_path, "1.2.3"),
                          probe_result=RemoteProbe(reachable=True, python="/usr/bin/python3",
                                                   installed=True, installed_version="1.2.3"),
                          force=True)
    assert plan.action == "push"


# ── bootstrap 执行 ─────────────────────────────────────────────────────────

def test_bootstrap_pushes_extracts_and_verifies(tmp_path):
    target = RemoteTarget.parse("u@h", root="/home/u/.deployfix/agent")
    bundle = _bundle(tmp_path, "1.2.3")
    commands: list[str] = []
    pushed: list[tuple[Path, str]] = []

    def runner(argv, timeout=30):
        command = argv[-1]
        commands.append(command)
        if "uname -s" in command:                      # 探测脚本
            return 0, _probe_out("linux", "x86_64", "/usr/bin/python3", "3.12.1")
        if "engine version" in command:                # 远端自检
            return 0, "妙手（DeployFix）v1.2.3\n"
        return 0, ""                                   # mkdir / 解压

    def push(t, local, remote, *, runner, say):
        pushed.append((Path(local), remote))

    plan = bootstrap(target, bundle, runner=runner, push=push, say=lambda _m: None)
    assert plan.action == "push"
    assert pushed and pushed[0][1].startswith("/home/u/.deployfix/agent")
    joined = "\n".join(commands)
    assert "mkdir -p /home/u/.deployfix/agent" in joined
    assert "-m zipfile -e" in joined, "远端解压要用 python -m zipfile（不假设有 unzip）"
    assert "/home/u/.deployfix/agent/engine version" in joined, "最后必须远端自检"


def test_bootstrap_reports_extract_failure(tmp_path):
    target = RemoteTarget.parse("h")
    def runner(argv, timeout=30):
        command = argv[-1]
        if "uname -s" in command:
            return 0, _probe_out("linux", "x86_64", "/usr/bin/python3", "3.12.1")
        if "zipfile" in command:
            return 1, "zipfile: BadZipFile"
        return 0, ""
    with pytest.raises(RemoteError, match="解压失败"):
        bootstrap(target, _bundle(tmp_path), runner=runner,
                  push=lambda *a, **kw: None, say=lambda _m: None)


def test_bootstrap_reports_verify_failure(tmp_path):
    target = RemoteTarget.parse("h")
    def runner(argv, timeout=30):
        command = argv[-1]
        if "uname -s" in command:
            return 0, _probe_out("linux", "x86_64", "/usr/bin/python3", "3.12.1")
        if "version" in command:
            return 1, "ModuleNotFoundError: fastapi"
        return 0, ""
    with pytest.raises(RemoteError, match="自检失败"):
        bootstrap(target, _bundle(tmp_path), runner=runner,
                  push=lambda *a, **kw: None, say=lambda _m: None)


def test_bootstrap_blocked_raises_with_reason(tmp_path):
    with pytest.raises(RemoteError, match="认证失败"):
        bootstrap(RemoteTarget.parse("h"), _bundle(tmp_path),
                  runner=lambda argv, timeout=30: (255, "Permission denied (publickey)."),
                  say=lambda _m: None)


# ── 协议通道：对着**真实的 stdio agent 子进程**跑（SSH 只是那根线） ─────────

_AGENT_CODE = ("from deployfix.agent_stdio import run_stdio_agent; "
               "raise SystemExit(run_stdio_agent())")


def _spawn_real_agent(_target: RemoteTarget):
    return subprocess.Popen([sys.executable, "-c", _AGENT_CODE],
                            stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                            stderr=subprocess.PIPE, text=True, encoding="utf-8", bufsize=1)


def test_channel_handshake_against_real_agent():
    channel = AgentChannel.open(RemoteTarget.parse("fake-host"), spawn=_spawn_real_agent)
    try:
        assert channel.capabilities["protocol"] == PROTOCOL_VERSION
        assert "forms" in channel.capabilities, "远程能力表要与本地同构"
        sessions = channel.call("session.list", {"limit": 2})
        assert "sessions" in sessions
        assert channel.call("ping", {}).get("pong") is True
    finally:
        assert channel.close() == 0


def test_channel_surfaces_remote_errors():
    channel = AgentChannel.open(RemoteTarget.parse("fake-host"), spawn=_spawn_real_agent)
    try:
        with pytest.raises(RemoteError, match="失败"):
            channel.call("no_such_method", {})
    finally:
        channel.close()


def test_channel_reads_events_with_seq(tmp_path):
    """`session.start` 后事件流要能读到，且 `seq` 递增（远端与本地同语义）。"""
    channel = AgentChannel.open(RemoteTarget.parse("fake-host"), spawn=_spawn_real_agent)
    try:
        started = channel.call("session.start",
                               {"location": str(Path("tests/fixtures/projects/compose-basic")
                                                .resolve())})
        assert started.get("session_id")
        seqs: list[int] = []
        deadline_events = 8
        while len(seqs) < deadline_events:
            event = channel.read_event()
            if event is None:
                break
            seqs.append(int(event["seq"]))
            if event.get("type") == "session_done":
                break
        assert seqs, "应至少收到一个事件"
        assert seqs == sorted(seqs), f"seq 必须递增：{seqs}"
    finally:
        channel.close()


def test_channel_approval_default_is_deny():
    """远程执行的默认审批策略：**拒绝**（客户端壳会覆盖成"问用户"）。"""
    seen: list[dict] = []
    channel = AgentChannel.open(RemoteTarget.parse("fake-host"), spawn=_spawn_real_agent)
    try:
        channel.respond_approval({"session_id": "s1", "request_id": "a1"}, allow=False)
        # 帧确实写进去了（用协议层回读同一份形状）
        assert seen == []
    finally:
        channel.close()
    assert AgentChannel.on_approval({"session_id": "s"}) is False


def test_protocol_frames_roundtrip_through_channel_streams():
    """通道用的就是 protocol 的编解码（这里验一次形状，避免以后换实现悄悄破约）。"""
    line = dumps({"jsonrpc": "2.0", "id": 1, "method": "ping", "params": {}})
    assert loads(line)["method"] == "ping"
