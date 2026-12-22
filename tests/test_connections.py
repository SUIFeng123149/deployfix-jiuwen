"""连接管理单测（v0.19.0 / P2 第一片）：注册表 / 凭据引用 / 健康检查 / 重连补发 / 能力合并。

**不碰网络、不碰真 ssh**：`probe` 的 runner 与通道 opener 全部注入；注册表落 tmp_path。
"""

from __future__ import annotations

import json
import stat
from pathlib import Path

import pytest

from deployfix import connections as cx
from deployfix.remote import RemoteError, RemoteProbe, RemoteTarget


@pytest.fixture
def home(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> Path:
    from deployfix import config as cfg

    monkeypatch.setattr(cfg, "APP_DIR", tmp_path)
    monkeypatch.setenv("DEPLOYFIX_HOME", str(tmp_path))
    return tmp_path


def _fake_probe_runner(output: str = "OS=Linux\nARCH=x86_64\nPYVER=3.11.2\nPYTHON=/usr/bin/python3\n",
                       code: int = 0, error: str = ""):
    """假 ssh runner：`remote.probe` 期望 `runner(argv, timeout=...) -> (code, output)`。"""
    def runner(_argv, **_kwargs):
        return code, (output if code == 0 else error)

    return runner


# ── 名字归一化 / 默认名 ───────────────────────────────────────────────────

def test_normalize_name():
    assert cx.normalize_name("prod web") == "prod-web"
    assert cx.normalize_name("PROD_1.example.com") == "PROD_1.example.com"
    assert cx.normalize_name("--weird--") == "weird"
    with pytest.raises(cx.RegistryError):
        cx.normalize_name("   ")
    with pytest.raises(cx.RegistryError):
        cx.normalize_name("///")


def test_suggest_name_from_spec():
    assert cx.suggest_name("root@prod-web.example.com:2222") == "prod-web.example.com"
    assert cx.suggest_name("10.0.0.5") == "10.0.0.5"
    assert cx.suggest_name("不是主机") == "不是主机"


# ── 注册表：增删查 + 权限 + 凭据只存引用 ──────────────────────────────────

def test_add_remote_persists_and_lists(home: Path):
    entry = cx.add_remote("deploy@prod-web:2222", name="prod-web", root="/opt/deployfix",
                          tags=["电商", "生产"])
    assert entry.name == "prod-web" and entry.port == 2222 and entry.user == "deploy"
    rows = cx.list_remotes()
    assert [row["name"] for row in rows] == ["prod-web"]
    assert rows[0]["port"] == 2222 and rows[0]["tags"] == ["电商", "生产"]
    assert rows[0]["credential_kind"] == "agent"


def test_registry_file_is_0600(home: Path):
    """注册表含主机名/用户名/私钥路径 —— 属于环境情报，必须 0600。"""
    cx.add_remote("deploy@prod-web", name="prod-web")
    path = cx.registry_path()
    assert path.is_file()
    assert stat.S_IMODE(path.stat().st_mode) == 0o600


def test_registry_shape_is_stable(home: Path):
    cx.add_remote("deploy@prod-web", name="prod-web", password="s3cret")
    payload = json.loads(cx.registry_path().read_text(encoding="utf-8"))
    assert payload["schema"] == cx.REGISTRY_SCHEMA
    assert payload["remotes"][0]["name"] == "prod-web"
    credential = payload["remotes"][0]["credential"]
    assert credential["kind"] == "password-ref"
    assert credential["password_ref"].startswith("keychain:")
    assert "s3cret" not in json.dumps(payload, ensure_ascii=False), "凭据值不该在注册表里"


def test_add_remote_rejects_duplicate_name(home: Path):
    cx.add_remote("deploy@a", name="prod")
    with pytest.raises(cx.RegistryError, match="已存在"):
        cx.add_remote("deploy@b", name="prod")


def test_add_remote_rejects_empty_spec(home: Path):
    with pytest.raises(RemoteError, match="目标为空"):
        cx.add_remote("", name="x")


def test_identity_becomes_key_credential(home: Path):
    entry = cx.add_remote("deploy@prod", name="prod", identity="~/.ssh/id_ed25519")
    assert entry.credential.kind == "key"
    assert entry.credential.identity == "~/.ssh/id_ed25519"
    assert entry.credential.use_agent is False
    argv = entry.target().ssh_argv("true")
    assert "-i" in argv and "~/.ssh/id_ed25519" in argv
    assert argv[-1] == "true"


def test_password_only_becomes_keychain_reference(home: Path):
    """**明文密码绝不落盘**：只记 `keychain:deployfix/<name>` 引用。"""
    entry = cx.add_remote("deploy@prod", name="prod", password="hunter2")
    assert entry.credential.kind == "password-ref"
    assert entry.credential.password_ref == "keychain:deployfix/prod"
    raw = cx.registry_path().read_text(encoding="utf-8")
    assert "hunter2" not in raw, "明文密码泄漏到注册表了"


def test_proxy_jump_recorded(home: Path):
    entry = cx.add_remote("deploy@inner", name="inner", proxy_jump="bastion@jump:22")
    assert "-J" in entry.target().ssh_argv("true")
    assert "bastion@jump:22" in entry.target().ssh_argv("true")


def test_remove_remote(home: Path):
    cx.add_remote("deploy@prod", name="prod")
    assert cx.remove_remote("prod") is True
    assert cx.load_registry() == {}
    assert cx.remove_remote("prod") is False


def test_get_remote_missing_lists_known(home: Path):
    cx.add_remote("deploy@prod", name="prod")
    with pytest.raises(cx.RegistryError) as exc:
        cx.get_remote("staging")
    assert "prod" in str(exc.value)


def test_load_registry_missing_file_is_empty(home: Path):
    assert cx.load_registry() == {}


def test_load_registry_corrupt_raises_readable(home: Path):
    cx.registry_path().write_text("{ 不是 json", encoding="utf-8")
    with pytest.raises(cx.RegistryError, match="注册表读取失败"):
        cx.load_registry()


def test_disabled_remote_is_kept(home: Path):
    entry = cx.add_remote("deploy@prod", name="prod")
    entries = cx.load_registry()
    entries["prod"].enabled = False
    cx.save_registry(entries)
    assert cx.get_remote("prod").enabled is False
    assert cx.list_remotes()[0]["enabled"] is False
    assert entry.name == "prod"


# ── 健康检查：把人话讲清楚 ────────────────────────────────────────────────

def test_check_health_ok(home: Path):
    entry = cx.add_remote("deploy@prod", name="prod")
    result = cx.check_health(entry, runner=_fake_probe_runner())
    assert result.ok is True
    assert "linux" in result.detail and "3.11.2" in result.detail
    assert result.advice == "" and result.elapsed_ms >= 0
    assert result.probe["reachable"] is True


def test_check_health_unreachable_gives_advice(home: Path):
    entry = cx.add_remote("deploy@prod", name="prod", identity="~/.ssh/id_ed25519")
    result = cx.check_health(entry, runner=_fake_probe_runner(
        code=255, error="Permission denied (publickey)."))
    assert result.ok is False
    assert "认证失败" in result.detail, "probe 已经翻好的中文文案不该被丢掉"
    assert result.advice == "", "已经可执行就不重复给建议"
    assert result.summary().startswith("✗")


def test_check_health_unreachable_advises_when_error_is_raw(home: Path):
    """probe 只回一句原始错误时（例如 runner 抛异常），连接层要补"下一步怎么办"。"""
    entry = cx.add_remote("deploy@prod", name="prod")

    def boom(*_a, **_k):
        raise OSError("No route to host")

    result = cx.check_health(entry, runner=boom)
    assert result.ok is False and "网络不可达" in result.advice


def test_check_health_survives_runner_exception(home: Path):
    def boom(*_a, **_k):
        raise OSError("ssh 不存在")

    entry = cx.add_remote("deploy@prod", name="prod")
    result = cx.check_health(entry, runner=boom)
    assert result.ok is False and "OSError" in result.detail


@pytest.mark.parametrize(("error", "needle"), [
    ("Host key verification failed.", "主机密钥"),
    ("Permission denied (publickey).", "认证失败"),
    ("Could not resolve hostname prod: Name or service not known", "域名解析"),
    ("ssh: connect to host prod port 22: Connection refused", "连接被拒"),
    ("ssh: connect to host prod port 22: Connection timed out", "超时"),
    ("No route to host", "网络不可达"),
    ("", "原因未知"),
])
def test_explain_failure_covers_common_cases(home: Path, error: str, needle: str):
    entry = cx.add_remote("deploy@prod", name="prod")
    assert needle in cx.explain_failure(error, entry)


def test_explain_failure_suggests_ssh_copy_id_without_identity(home: Path):
    entry = cx.add_remote("deploy@prod", name="prod")
    advice = cx.explain_failure("Permission denied (publickey).", entry)
    assert "ssh-copy-id" in advice and "deploy@prod" in advice


def test_check_all_skips_disabled_and_writes_back(home: Path):
    cx.add_remote("deploy@a", name="a")
    cx.add_remote("deploy@b", name="b")
    entries = cx.load_registry()
    entries["b"].enabled = False
    cx.save_registry(entries)

    results = cx.check_all(runner=_fake_probe_runner(), write_back=True)
    assert [r.name for r in results] == ["a"]
    assert cx.get_remote("a").last_seen_at, "探通了要记下 last_seen_at"
    assert cx.get_remote("b").last_seen_at == ""


def test_check_all_can_include_disabled(home: Path):
    cx.add_remote("deploy@a", name="a")
    entries = cx.load_registry()
    entries["a"].enabled = False
    cx.save_registry(entries)
    assert [r.name for r in cx.check_all(runner=_fake_probe_runner(), only_enabled=False)] == ["a"]


def test_update_probe_unknown_name(home: Path):
    with pytest.raises(cx.RegistryError):
        cx.update_probe("nope", RemoteProbe(reachable=True))


# ── 重连与事件补发 ────────────────────────────────────────────────────────

class _FakeChannel:
    """假通道：`session.replay` 按 `since_seq` 返回，可注入失败与 note。"""

    def __init__(self, events: list[dict] | None = None, *, note: str = "",
                 fail_times: int = 0) -> None:
        self.events = events or []
        self.note = note
        self.fail_times = fail_times
        self.calls: list[tuple[str, dict]] = []
        self.capabilities = {"host": {"os": "linux"}}
        self.closed = False
        self.on_approval = None

    def call(self, method: str, params: dict | None = None) -> dict:
        params = params or {}
        self.calls.append((method, params))
        if self.fail_times > 0:
            self.fail_times -= 1
            raise RemoteError("通道断了")
        since = int(params.get("since_seq") or 0)
        payload: dict = {"events": [e for e in self.events if int(e.get("seq") or 0) > since],
                         "since_seq": since}
        if self.note:
            payload["note"] = self.note
        return payload

    def close(self) -> int:
        self.closed = True
        return 0


def test_dedupe_events_removes_overlap_and_sorts():
    events = [{"seq": 3}, {"seq": 1}, {"seq": 2}, {"seq": 3}, {"no_seq": True}]
    out = cx.dedupe_events(events, since_seq=1)
    assert [e.get("seq") for e in out if "seq" in e] == [2, 3]
    assert {"no_seq": True} in out, "没有 seq 的事件不能丢"


def test_resume_session_returns_only_new_events():
    channel = _FakeChannel([{"seq": 1}, {"seq": 2}, {"seq": 3}])
    result = cx.resume_session(channel, "s1", since_seq=1)
    assert [e["seq"] for e in result.events] == [2, 3]
    assert result.last_seq == 3 and result.replayable is True
    assert channel.calls == [("session.replay", {"session_id": "s1", "since_seq": 1})]


def test_resume_session_marks_not_replayable_when_agent_restarted():
    """远端说"本进程没有缓冲"→ **不许假装补齐**（调用方要退回 transcript 回放）。"""
    channel = _FakeChannel([], note="本进程无该会话的事件缓冲（agent 重启…）")
    result = cx.resume_session(channel, "s1", since_seq=5)
    assert result.replayable is False and result.events == []
    assert "缓冲" in result.note and result.last_seq == 5


def test_resume_session_retries_with_backoff():
    channel = _FakeChannel([{"seq": 7}], fail_times=2)
    slept: list[float] = []
    result = cx.resume_session(channel, "s1", attempts=3, backoff_s=0.1, sleep=slept.append)
    assert result.replayable is True and [e["seq"] for e in result.events] == [7]
    assert slept == [0.1, 0.2], "退避应当递增"
    assert result.attempts == 3


def test_resume_session_gives_up_after_attempts():
    channel = _FakeChannel(fail_times=99)
    result = cx.resume_session(channel, "s1", attempts=2, sleep=lambda _s: None)
    assert result.replayable is False and "重连补发失败" in result.note
    assert result.attempts == 2


def test_reconnect_reopens_and_resumes(home: Path):
    entry = cx.add_remote("deploy@prod", name="prod")
    channel = _FakeChannel([{"seq": 2}, {"seq": 4}])
    opened: list[RemoteTarget] = []

    def opener(target: RemoteTarget) -> _FakeChannel:
        opened.append(target)
        return channel

    got, result = cx.reconnect(entry, "s1", since_seq=1, open_channel=opener)
    assert got is channel and [e["seq"] for e in result.events] == [2, 4]
    assert opened[0].host == "prod"


def test_reconnect_honors_local_approval_policy(home: Path):
    """跨连接审批桥：重连后**本地策略**说了算（默认策略必须装上）。"""
    entry = cx.add_remote("deploy@prod", name="prod")
    channel = _FakeChannel([{"seq": 1}])
    policy = cx.make_approval_policy(auto_allow_tier0=True)
    cx.reconnect(entry, "s1", open_channel=lambda _t: channel, on_approval=policy)
    assert channel.on_approval is policy


def test_reconnect_retries_then_raises_readable_error(home: Path):
    entry = cx.add_remote("deploy@prod", name="prod")

    def opener(_target):
        raise OSError("ssh: connect to host prod port 22: Connection refused")

    with pytest.raises(RemoteError, match="重连失败"):
        cx.reconnect(entry, "s1", open_channel=opener, attempts=2, sleep=lambda _s: None)


def test_reconnect_accepts_raw_target(home: Path):
    target = RemoteTarget.parse("deploy@prod")
    channel = _FakeChannel([{"seq": 1}])
    _got, result = cx.reconnect(target, "s1", open_channel=lambda _t: channel)
    assert result.replayable is True


# ── 审批策略（T3 永不自动放行） ───────────────────────────────────────────

def test_approval_policy_delegates_to_decider():
    seen: list[dict] = []
    policy = cx.make_approval_policy(lambda params: seen.append(params) or True)
    assert policy({"tier": 3, "command": "rm -rf /"}) is True   # 用户明确同意 → 放行
    assert seen and seen[0]["tier"] == 3


def test_approval_policy_auto_allows_only_readonly():
    policy = cx.make_approval_policy(auto_allow_tier0=True)
    assert policy({"tier": 0, "command": "ls -la"}) is True
    assert policy({"tier": 1, "command": "docker compose up -d"}) is False
    assert policy({"tier": 3, "command": "rm -rf /data"}) is False


def test_approval_policy_never_auto_allows_danger_or_sudo():
    policy = cx.make_approval_policy(auto_allow_tier0=True)
    assert policy({"tier": 0, "command": "cat /etc/shadow", "danger": True}) is False
    assert policy({"tier": 0, "command": "sudo ls"}) is False, "T0 但含 sudo → 不自动放行"


def test_approval_policy_default_deny_without_decider():
    policy = cx.make_approval_policy(auto_allow_tier0=False)
    assert policy({"tier": 0, "command": "ls"}) is False


def test_approval_policy_functional_form():
    assert cx.approval_policy({"tier": 0, "command": "ls"}) is True
    assert cx.approval_policy({"tier": 2, "command": "docker rm"}) is False


# ── 能力合并视图 ──────────────────────────────────────────────────────────

def _caps(**kwargs) -> dict:
    base = {"host": {"os": "linux", "python": "3.11.2"},
            "container": {"daemon": True, "compose": True},
            "forms": {"compose": True, "local": True, "systemd": False},
            # 真实形状（实测 `build_capabilities()`）：{kind, detail, installable}，**没有 path**
            "toolchains": {"maven": {"kind": "local", "detail": "/usr/bin/mvn"},
                           "gradle": {"kind": "install", "installable": True}},
            "kb": {"mode": "bm25"}}
    for key, value in kwargs.items():
        if isinstance(value, dict) and isinstance(base.get(key), dict):
            base[key] = {**base[key], **value}
        else:
            base[key] = value
    return base


def test_capability_dimensions_extracts_yes_no():
    dims = cx.capability_dimensions(_caps())
    assert dims["os"] == "linux" and dims["container"] == "yes" and dims["compose"] == "yes"
    assert dims["systemd"] == "no" and dims["kb"] == "bm25"
    assert dims["toolchain"] == "maven:ready、gradle:install"


def test_toolchain_cell_matches_real_capability_shape():
    """真实能力表里 `toolchains.<tool>.kind` 才有信息（`path`/`available` 都不存在）——
    实测过：按 `path` 取会让工具链维度恒为 unknown。"""
    dims = cx.capability_dimensions({
        "toolchains": {"maven": {"kind": "install", "installable": True,
                                 "detail": "将自动安装 maven 3.9.9"}}})
    assert dims["toolchain"] == "maven:install"


def test_toolchain_cell_unknown_when_absent():
    assert cx.capability_dimensions({})["toolchain"] == "unknown"
    assert cx.capability_dimensions({"toolchains": {}})["toolchain"] == "unknown"


def test_capability_dimensions_unknown_when_absent():
    dims = cx.capability_dimensions({})
    assert dims["os"] == "unknown" and dims["container"] == "unknown"
    assert dims["systemd"] == "unknown", "没探到就是 unknown，不许猜 no"


def test_merge_capabilities_matrix():
    merged = cx.merge_capabilities({
        "local": _caps(),
        "prod-web": _caps(host={"os": "linux", "python": "3.9.6"},
                          container={"daemon": False, "compose": False},
                          forms={"compose": False, "systemd": True}),
    })
    assert merged.names() == ["local", "prod-web"]
    assert merged.row("compose") == {"local": "yes", "prod-web": "no"}
    assert merged.row("systemd") == {"local": "no", "prod-web": "yes"}
    assert merged.to_dict()["dimensions"]["prod-web"]["os"] == "linux"


def test_merge_capabilities_records_failures_as_unknown():
    merged = cx.merge_capabilities({"local": _caps(), "win-box": None})
    assert merged.errors["win-box"]
    assert merged.row("container")["win-box"] == "unknown"
    assert merged.by_remote["win-box"] == {}, "连不上的目标也要占一列（否则 UI 会画成没有这台）"
    assert merged.names() == ["local", "win-box"]


def test_collect_capabilities_with_injected_sources(home: Path):
    cx.add_remote("deploy@prod", name="prod")
    channel = _FakeChannel()
    channel.capabilities = _caps(host={"os": "linux", "python": "3.8.10"})
    merged = cx.collect_capabilities(open_channel=lambda _t: channel)
    assert "local" in merged.names() and "prod" in merged.names()
    assert merged.dimensions["prod"]["python"] == "3.8.10"
    assert channel.closed is True, "取完能力表必须关通道"


def test_collect_capabilities_marks_dead_remote_unknown(home: Path):
    cx.add_remote("deploy@dead", name="dead")

    def opener(_target):
        raise OSError("ssh: connect to host dead port 22: Connection timed out")

    merged = cx.collect_capabilities(open_channel=opener)
    assert merged.errors["dead"] and merged.row("container")["dead"] == "unknown"


def test_collect_capabilities_can_skip_local(home: Path):
    merged = cx.collect_capabilities(include_local=False)
    assert merged.names() == []


def test_local_capabilities_uses_injected_builder():
    assert cx.local_capabilities(caps_builder=lambda _cfg: {"host": {"os": "x"}}) == \
        {"host": {"os": "x"}}


# ── 凭据真值（v0.27.0）：引用 → 真值，且**绝不明文落盘** ─────────────────────

def test_target_with_secret_pulls_from_keychain(home: Path, monkeypatch: pytest.MonkeyPatch):
    from deployfix import keychain

    entry = cx.add_remote("deploy@prod", name="prod", password="<keychain>")
    monkeypatch.setattr(keychain, "get_ref", lambda *_a, **_k: "S3cret!")
    target = entry.target(with_secret=True)
    assert target.uses_password is True
    assert "S3cret" not in repr(target), "秘密不许出现在 repr（日志/异常回溯都会打到）"
    assert "S3cret" not in json.dumps(target.to_dict(), ensure_ascii=False)


def test_target_without_secret_keeps_key_or_agent_path(home: Path, monkeypatch: pytest.MonkeyPatch):
    """取不到密码时要**优雅退化**（按密钥/agent 试），不是直接炸掉。"""
    from deployfix import keychain

    entry = cx.add_remote("deploy@prod", name="prod", password="<keychain>")
    monkeypatch.setattr(keychain, "get_ref", lambda *_a, **_k: None)
    target = entry.target(with_secret=True)
    assert target.uses_password is False
    assert "BatchMode=yes" in target.ssh_argv(), "没有密码时保持「绝不交互」的老行为"
    assert entry.target().uses_password is False, "默认（with_secret=False）不碰凭据库"


def test_secret_status_explains_each_case(home: Path, monkeypatch: pytest.MonkeyPatch):
    """四种情况都要说清：密钥/agent、后端不可用、库里没有、库里有。"""
    from deployfix import keychain

    key_entry = cx.add_remote("deploy@a", name="a", identity="/k/id_rsa")
    status = key_entry.secret_status()
    assert status["kind"] == "key" and status["stored"] is False and "ssh-agent" in status["note"]

    pw_entry = cx.add_remote("deploy@b", name="b", password="<keychain>")
    monkeypatch.setattr(keychain, "backend",
                        lambda **_kw: keychain.Backend("libsecret", False, "没有 secret-tool"))
    unavailable = pw_entry.secret_status()
    assert unavailable["stored"] is False and "凭据库" in unavailable["note"]
    assert "secret set" in unavailable["note"]

    monkeypatch.setattr(keychain, "backend",
                        lambda **_kw: keychain.Backend("libsecret", True, "可用"))
    monkeypatch.setattr(keychain, "get_ref", lambda *_a, **_k: None)
    missing = pw_entry.secret_status()
    assert missing["stored"] is False and "secret set" in missing["note"]

    monkeypatch.setattr(keychain, "get_ref", lambda *_a, **_k: "S3cret!")
    stored = pw_entry.secret_status()
    assert stored["stored"] is True and stored["note"] == ""
    assert "S3cret" not in json.dumps(stored, ensure_ascii=False), "状态里不许带秘密"


def test_check_health_appends_credential_note_on_auth_failure(home: Path,
                                                              monkeypatch: pytest.MonkeyPatch):
    """密码登录失败时，错误信息要带上"凭据到底怎么了"（否则用户只看到 Permission denied）。"""
    from deployfix import keychain
    from deployfix.remote import RemoteProbe

    entry = cx.add_remote("deploy@prod", name="prod", password="<keychain>")
    monkeypatch.setattr(keychain, "backend",
                        lambda **_kw: keychain.Backend("libsecret", False, "没有 secret-tool"))
    monkeypatch.setattr("deployfix.remote.probe",
                        lambda *_a, **_k: RemoteProbe(reachable=False,
                                                      error="Permission denied (publickey)."))
    result = cx.check_health(entry)
    assert result.ok is False
    assert "凭据" in result.detail and "secret set" in result.detail


def test_health_result_untouched_when_secret_is_fine(home: Path, monkeypatch: pytest.MonkeyPatch):
    """密码在库里且连得上 → 不额外加噪音。"""
    from deployfix import keychain
    from deployfix.remote import RemoteProbe

    entry = cx.add_remote("deploy@prod", name="prod", password="<keychain>")
    monkeypatch.setattr(keychain, "backend",
                        lambda **_kw: keychain.Backend("libsecret", True, "可用"))
    monkeypatch.setattr(keychain, "get_ref", lambda *_a, **_k: "pw")
    monkeypatch.setattr("deployfix.remote.probe",
                        lambda *_a, **_k: RemoteProbe(reachable=True, os_name="linux",
                                                      arch="x86_64", python="/usr/bin/python3"))
    result = cx.check_health(entry)
    assert result.ok is True and "凭据" not in result.detail


def test_enable_password_credential_adds_reference_only(home: Path):
    """给已有目标补引用：**不动** host/port/tags（v0.27.0 实测：复用 add_remote 会报"名字已存在"）。"""
    cx.add_remote("deploy@prod:2222", name="prod", tags=["生产"])
    updated = cx.enable_password_credential("prod")
    assert updated.credential.kind == "password-ref"
    assert (updated.host, updated.port, updated.user, updated.tags) == ("prod", 2222, "deploy",
                                                                       ["生产"])
    again = cx.enable_password_credential("prod")           # 幂等
    assert again.credential.password_ref == "keychain:deployfix/prod"
    with pytest.raises(cx.RegistryError, match="没有这个目标"):
        cx.enable_password_credential("nope")
