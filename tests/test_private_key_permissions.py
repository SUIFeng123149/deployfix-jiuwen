"""v0.56.46（用户报的 #5）：「原来通过私钥方式能够成功连通的机器突然无法连通」。

**真机定位到的根因**（本机 Windows OpenSSH 9.5 + 真实私钥复现）：

```
Bad permissions. Try removing permissions for user: BUILTIN\\BUILTIN (S-1-5-32) on file
C:/Users/22768/.deployfix/keys/test.pem.
@@@@@ WARNING: UNPROTECTED PRIVATE KEY FILE! @@@@@
Load key "…test.pem": bad permissions
root@39.96.84.22: Permission denied (publickey).
```

也就是 **ssh 认为这把私钥"别人也能读"，于是拒用它**（不是对方机器的问题）。
这个 `BUILTIN\\BUILTIN:(F)` 是谁授的？`secrets_store._tighten()`（v0.56.43 的「导入私钥」
功能会调它）：

```python
user = os.environ.get("USERNAME") or ""          # ← 在 GUI/服务/沙箱里**可能是空的**
subprocess.run(["icacls", str(path), "/grant:r", f"{user}:F"])   # → icacls … ":F"
```

`icacls <文件> /grant:r ":F"` 会**静默成功**，并把完全控制授给 S-1-5-32（没有 RID 的
BUILTIN 伪主体）。于是"收紧权限"变成了"放宽权限"，私钥从此被 ssh 拒用 —— 这就是
"突然连不上"的那次修改。

修法：主体只走 **SID**（`whoami /user`），拿不到就**什么都不做**；收紧后按 OpenSSH 的
口径**复查 ACL**（只允许 本人 / SYSTEM / Administrators）；并提供 `ensure_private_key()`
作为修复入口（导入私钥时 + 每次「测试连接」前都会跑一遍，历史坏 ACL 自动修好）。
"""

from __future__ import annotations

from pathlib import Path
from types import SimpleNamespace

import deployfix.secrets_store as ss


def _fake_runner(calls: list[list[str]], *, acl: str):
    """假 `subprocess.run`：记录调用，`icacls <file>` 返回给定 ACL 文本。"""

    def run(args, **kwargs):
        argv = [str(a) for a in args]
        calls.append(argv)
        out = acl if (len(argv) == 2 and argv[0] == "icacls") else ""
        return SimpleNamespace(stdout=out, stderr="", returncode=0)

    return run


# ── ① 绝不用空主体授权（这就是那次"突然连不上"的修改）──────────────────────
def test_tighten_never_grants_to_empty_principal(monkeypatch, tmp_path: Path):
    path = tmp_path / "id_rsa.pem"
    path.write_text("PRIVATE KEY", encoding="utf-8")
    calls: list[list[str]] = []
    monkeypatch.setattr(ss, "_is_windows", lambda: True)
    monkeypatch.setattr(ss, "_windows_whoami", lambda: ("", ""))
    monkeypatch.setattr("subprocess.run", _fake_runner(calls, acl=""))

    mode = ss._tighten(path)
    assert calls == [], "拿不到主体时必须什么都不做（空主体 → icacls 授给 BUILTIN\\BUILTIN）"
    assert "拿不到当前用户" in mode


def test_tighten_never_uses_empty_username_env(monkeypatch, tmp_path: Path):
    """老代码的复现路径：`USERNAME` 为空 → `icacls … ':F'`。现在会退到"什么都不做"。"""
    import getpass

    path = tmp_path / "id_rsa.pem"
    path.write_text("PRIVATE KEY", encoding="utf-8")
    calls: list[list[str]] = []
    monkeypatch.delenv("USERNAME", raising=False)
    monkeypatch.delenv("USERDOMAIN", raising=False)
    monkeypatch.setattr(getpass, "getuser", lambda: "")
    monkeypatch.setattr(ss, "_is_windows", lambda: True)
    monkeypatch.setattr("subprocess.run", _fake_runner(calls, acl=""))

    assert ss._windows_whoami() == ("", ""), "环境里没有任何用户信息 → 不许编出一个主体"
    assert ss._windows_user_principal() == ""
    calls.clear()
    mode = ss._tighten(path)
    assert not [c for c in calls if c and c[0] == "icacls"], "绝不许用空主体去 icacls"
    assert "拿不到当前用户" in mode


def test_windows_whoami_prefers_sid(monkeypatch):
    """`whoami /user /fo csv /nh` → (名字, SID)；主体取 SID 形式。"""
    from types import SimpleNamespace as NS

    monkeypatch.setattr("subprocess.run",
                        lambda *a, **kw: NS(stdout='"hanxue\\22768","S-1-5-21-9-9-9-1001"\n',
                                            stderr="", returncode=0))
    assert ss._windows_whoami() == ("hanxue\\22768", "S-1-5-21-9-9-9-1001")
    assert ss._windows_user_principal() == "*S-1-5-21-9-9-9-1001"


# ── ② 收紧用 SID，并按 OpenSSH 的口径复查 ACL ─────────────────────────────
def test_tighten_uses_sid_and_verifies_acl(monkeypatch, tmp_path: Path):
    path = tmp_path / "id_rsa.pem"
    path.write_text("PRIVATE KEY", encoding="utf-8")
    calls: list[list[str]] = []
    acl = (f"{path} NT AUTHORITY\\SYSTEM:(F)\n"
           f"    BUILTIN\\Administrators:(F)\n"
           f"    HANXUE\\22768:(F)\n\n"
           f"Successfully processed 1 files; Failed processing 0 files\n")
    monkeypatch.setattr(ss, "_is_windows", lambda: True)
    monkeypatch.setattr(ss, "_windows_whoami",
                        lambda: ("HANXUE\\22768", "S-1-5-21-1-2-3-1001"))
    monkeypatch.setattr("subprocess.run", _fake_runner(calls, acl=acl))

    mode = ss._tighten(path)
    grants = [c for c in calls if "/grant:r" in c]
    assert grants, "要真的收紧"
    flat = " ".join(a for c in calls for a in c)
    assert "*S-1-5-21-1-2-3-1001:F" in flat, "主体必须用 SID（不受重名/域名影响）"
    assert '":F"' not in flat and " :F" not in flat, "绝不许出现空主体 :F"
    assert "/inheritance:r" in flat and "/inheritance:e" not in flat, "这次收紧成功，不该回退"
    assert "仍有其它主体" not in mode


def test_tighten_flags_acl_with_unknown_principal(monkeypatch, tmp_path: Path):
    """历史坏 ACL（`BUILTIN\\BUILTIN`）必须被复查判定为"还是松的"。"""
    path = tmp_path / "id_rsa.pem"
    path.write_text("PRIVATE KEY", encoding="utf-8")
    acl = (f"{path} BUILTIN\\BUILTIN:(F)\n    HANXUE\\22768:(F)\n")
    monkeypatch.setattr(ss, "_is_windows", lambda: True)
    monkeypatch.setattr(ss, "_windows_whoami",
                        lambda: ("HANXUE\\22768", "S-1-5-21-1-2-3-1001"))
    monkeypatch.setattr("subprocess.run", _fake_runner([], acl=acl))

    mode = ss._tighten(path)
    assert "仍有其它主体" in mode, "复查要能看出 BUILTIN\\BUILTIN 这种伪主体"


def test_acl_loose_accepts_owner_system_admins(monkeypatch, tmp_path: Path):
    path = tmp_path / "id_rsa.pem"
    path.write_text("k", encoding="utf-8")
    acl = (f"{path} NT AUTHORITY\\SYSTEM:(I)(F)\n"
           f"    BUILTIN\\Administrators:(I)(F)\n"
           f"    HANXUE\\22768:(F)\n")
    monkeypatch.setattr(ss, "_run_icacls_list", lambda p: acl)
    assert ss._windows_acl_loose(path, principal="*S-1-5-21-1-2-3-1001",
                                 name="HANXUE\\22768") is False
    bad = acl + "    Everyone:(F)\n"
    monkeypatch.setattr(ss, "_run_icacls_list", lambda p: bad)
    assert ss._windows_acl_loose(path, principal="*S-1-5-21-1-2-3-1001",
                                 name="HANXUE\\22768") is True


# ── ③ ensure_private_key：POSIX 上 chmod 600，且幂等 ──────────────────────
def test_ensure_private_key_posix(monkeypatch, tmp_path: Path):
    path = tmp_path / "id_rsa.pem"
    path.write_text("PRIVATE KEY", encoding="utf-8")
    path.chmod(0o644)
    monkeypatch.setattr(ss, "_is_windows", lambda: False)

    first = ss.ensure_private_key(path)
    assert first["ok"] is True and first["changed"] is True
    assert (path.stat().st_mode & 0o077) == 0, "私钥必须只有本人可读"
    again = ss.ensure_private_key(path)
    assert again["ok"] is True and again["changed"] is False, "已经合规就不再动手（幂等）"


def test_ensure_private_key_missing_file(monkeypatch, tmp_path: Path):
    out = ss.ensure_private_key(tmp_path / "nope.pem")
    assert out["ok"] is False and "不存在" in out["message"]


# ── ④ 报错要说清"私钥权限"，别把人引去查认证 ──────────────────────────────
def test_ssh_failure_explains_key_permissions():
    from deployfix.connections import RemoteEntry, explain_failure
    from deployfix.remote import RemoteTarget, _explain_ssh_failure

    raw = ("@@@@ WARNING: UNPROTECTED PRIVATE KEY FILE! @@@@\n"
           "Permissions for 'C:\\keys\\a.pem' are too open.\n"
           "Load key \"C:\\keys\\a.pem\": bad permissions\n"
           "Permission denied (publickey).")
    target = RemoteTarget(host="1.2.3.4", user="root", identity=r"C:\keys\a.pem")
    msg = _explain_ssh_failure(255, raw, target)
    assert "私钥被 ssh 拒绝使用" in msg and "icacls" in msg

    entry = RemoteEntry(name="Aliyun", host="1.2.3.4", user="root")
    entry.credential.identity = r"C:\keys\a.pem"
    advice = explain_failure(msg, entry)
    assert "私钥权限太松" in advice or "icacls" in advice
    assert "ssh-copy-id" not in advice, "不要把人引去查对方的 authorized_keys"
