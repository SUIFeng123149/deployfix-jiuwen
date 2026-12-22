"""自检里的 JDK 对齐（v0.56.36）：把"JDK 版本不对"从"用户自己发现"变成"自检明确说 + 一键装"。

`_check_java()` 复用 `toolchain.java_plan()` 的结论，四种处置各有话术：
host_ok / use_installed → OK；install → 允许自动安装就装匹配版本，否则给确切命令；
unsupported → BLOCK + manual（不许拿别的版本顶替）；missing → WARN + 下一步。
"""

from __future__ import annotations

from pathlib import Path

from deployfix import toolchain as tc
from deployfix.preflight.selfcheck import _check_java


def _plan(monkeypatch, **payload):
    monkeypatch.setattr(tc, "java_plan", lambda root, config=None, **kw: payload)


def test_host_ok_is_reported_as_ok(tmp_path: Path, monkeypatch):
    _plan(monkeypatch, action="host_ok", message="本机 JDK 17 满足项目要求 17", version="17")
    checks = _check_java(tmp_path, {}, auto_fix=False, say=lambda _m: None)
    assert len(checks) == 1 and checks[0].status == "ok"
    assert "17" in checks[0].detail


def test_install_without_auto_install_gives_exact_command(tmp_path: Path, monkeypatch):
    _plan(monkeypatch, action="install", message="需要 JDK 17（本机 8）", version="17", host="1.8")
    checks = _check_java(tmp_path, {}, auto_fix=False, say=lambda _m: None)
    assert checks[0].status == "warn"
    assert "java --version 17" in checks[0].fix, checks[0].fix


def test_install_runs_when_auto_install_enabled(tmp_path: Path, monkeypatch):
    _plan(monkeypatch, action="install", message="需要 JDK 17", version="17", host="1.8")
    monkeypatch.setattr(tc, "auto_install_enabled", lambda config=None: True)
    called: dict = {}

    def fake_install(spec, config, *, progress=None, version=""):
        called["version"] = version
        return "/tools/java-17"

    checks = _check_java(tmp_path, {}, auto_fix=True, say=lambda _m: None,
                         installer=fake_install)
    assert called.get("version") == "17", "要装**项目需要的那个版本**"
    assert checks[0].status == "ok" and checks[0].fixed is True
    assert "java-17" in checks[0].detail


def test_install_failure_is_honest(tmp_path: Path, monkeypatch):
    _plan(monkeypatch, action="install", message="需要 JDK 17", version="17", host="1.8")
    monkeypatch.setattr(tc, "auto_install_enabled", lambda config=None: True)

    def boom(spec, config, *, progress=None, version=""):
        raise RuntimeError("网络不通")

    checks = _check_java(tmp_path, {}, auto_fix=True, say=lambda _m: None, installer=boom)
    assert checks[0].status == "warn" and "网络不通" in checks[0].detail
    assert "offline_dir" in checks[0].fix, "要给出离线包这条路"


def test_unsupported_version_blocks_and_is_manual(tmp_path: Path, monkeypatch):
    _plan(monkeypatch, action="unsupported", message="项目要 JDK 25，内置只有 8、11、17、21",
          version="25")
    checks = _check_java(tmp_path, {}, auto_fix=True, say=lambda _m: None)
    assert checks[0].status == "block"
    assert checks[0].manual is True
    assert "8、11、17、21" in checks[0].fix, "要列出实际可装的版本"


def test_missing_jdk_tells_next_step(tmp_path: Path, monkeypatch):
    _plan(monkeypatch, action="missing", message="没有可用的 JDK")
    checks = _check_java(tmp_path, {}, auto_fix=False, say=lambda _m: None)
    assert checks[0].status == "warn"
    assert "JDK" in checks[0].fix or "容器化" in checks[0].fix


def test_java_plan_failure_never_throws(tmp_path: Path, monkeypatch):
    """自检不许因为 JDK 探测异常而整体失败。"""
    def boom(root, config=None, **kw):
        raise RuntimeError("探测炸了")

    monkeypatch.setattr(tc, "java_plan", boom)
    checks = _check_java(tmp_path, {}, auto_fix=False, say=lambda _m: None)
    assert checks[0].status == "warn" and "探测炸了" in checks[0].detail
