"""工具链环境对齐单测（v0.12.0）：四级解析 + 用户级安装 + 容器 shim。

不依赖外网：归档用本地真实 tar.gz/zip（走完整解包与校验路径），下载器可注入。
"""

from __future__ import annotations

import hashlib
import io
import tarfile
import zipfile
from dataclasses import replace
from pathlib import Path

import pytest

import deployfix.toolchain as tc
from deployfix.toolchain import (
    NEED_MAP,
    container_command,
    get_spec,
    host_tool,
    install,
    install_dir,
    installed_tool,
    list_installed,
    parse_version,
    remove,
    resolve,
    shim_script,
    specs,
    toolchain_env,
    version_ok,
    write_shim,
)


def _cfg(tmp_path) -> dict:
    return {"toolchain": {"dir": str(tmp_path / "tools"), "auto_install": True}}


def _maven_tarball(tmp_path: Path, *, script: str = "#!/bin/sh\necho 'Apache Maven 3.9.9'\n") -> Path:
    """造一个真的 apache-maven-3.9.9-bin.tar.gz（顶层目录 + bin/mvn）。"""
    archive = tmp_path / "apache-maven-3.9.9-bin.tar.gz"
    with tarfile.open(archive, "w:gz") as tar:
        data = script.encode()
        info = tarfile.TarInfo("apache-maven-3.9.9/bin/mvn")
        info.size = len(data)
        info.mode = 0o755
        tar.addfile(info, io.BytesIO(data))
        readme = b"maven\n"
        info2 = tarfile.TarInfo("apache-maven-3.9.9/README.txt")
        info2.size = len(readme)
        tar.addfile(info2, io.BytesIO(readme))
    return archive


def _gradle_zip(tmp_path: Path) -> Path:
    archive = tmp_path / "gradle-8.10.2-bin.zip"
    with zipfile.ZipFile(archive, "w") as zf:
        zf.writestr("gradle-8.10.2/bin/gradle", "#!/bin/sh\necho 'Gradle 8.10.2'\n")
    return archive


def _sha512(path: Path) -> str:
    return hashlib.sha512(path.read_bytes()).hexdigest()


# ── 规格与版本 ─────────────────────────────────────────────────────────────

def test_specs_loaded():
    all_specs = specs()
    assert {"maven", "gradle"} <= set(all_specs)
    maven = get_spec("maven")
    assert maven.version and maven.min_version and maven.urls
    assert maven.container_image.startswith("maven:")
    assert get_spec("nope") is None


def test_version_helpers():
    assert parse_version("3.9.9") == (3, 9, 9)
    assert parse_version("Apache Maven 3.6.3") == (3, 6, 3)
    assert version_ok("3.9.9", "3.8") and not version_ok("3.6.3", "3.8")
    assert version_ok(None, "3.8")            # 解析不到版本 → 不误判
    assert version_ok("1.0", "")              # 无最低要求


# ── 四级解析 ───────────────────────────────────────────────────────────────

def test_resolve_prefers_project_wrapper(tmp_path):
    (tmp_path / "mvnw").write_text("#!/bin/sh\n", encoding="utf-8")
    plan = resolve("maven", tmp_path, _cfg(tmp_path))
    assert plan.kind == "wrapper" and plan.wrapper == "mvnw"
    assert "./mvnw" in plan.detail


def test_resolve_host_when_version_ok(tmp_path):
    plan = resolve("maven", None, _cfg(tmp_path), host=("/usr/bin/mvn", "3.9.9"))
    assert plan.kind == "host" and "3.9.9" in plan.detail


def test_resolve_host_too_old_falls_to_install(tmp_path):
    """本机 apt 的 maven 3.6.3 < 项目要求 3.8 → 走用户级安装（真实场景）。"""
    plan = resolve("maven", None, _cfg(tmp_path), host=("/usr/bin/mvn", "3.6.3"))
    assert plan.kind == "install" and plan.installable
    assert any("3.6.3" in note for note in plan.notes)


def test_resolve_host_too_old_but_auto_install_off_uses_container(tmp_path):
    cfg = {"toolchain": {"dir": str(tmp_path / "tools"), "auto_install": False}}
    plan = resolve("maven", None, cfg, host=("/usr/bin/mvn", "3.6.3"),
                   docker_available=True)
    assert plan.kind == "container" and plan.container_image


def test_resolve_user_level_install_wins_over_install(tmp_path):
    cfg = _cfg(tmp_path)
    base = install_dir(get_spec("maven"), cfg)
    (base / "bin").mkdir(parents=True)
    exe = base / "bin" / "mvn"
    exe.write_text("#!/bin/sh\necho 'Apache Maven 3.9.9'\n", encoding="utf-8")
    exe.chmod(0o755)
    assert installed_tool(get_spec("maven"), cfg) == base
    plan = resolve("maven", None, cfg, host=(None, None))
    assert plan.kind == "user" and plan.bin_dir == base / "bin"


def test_resolve_none_when_nothing_available(tmp_path):
    cfg = {"toolchain": {"dir": str(tmp_path / "tools"), "auto_install": False}}
    plan = resolve("maven", None, cfg, host=(None, None), docker_available=False)
    assert plan.kind == "none" and not plan.ok


def test_need_map_covers_local_kinds():
    assert NEED_MAP["maven"][1] == ("maven",)
    assert NEED_MAP["gradle"][1] == ("gradle",)


# ── 用户级安装（真实解包 + 校验） ──────────────────────────────────────────

def test_install_extracts_and_marks_executable(tmp_path):
    cfg = _cfg(tmp_path)
    archive = _maven_tarball(tmp_path)
    spec = get_spec("maven")
    spec = replace(spec, sha512=_sha512(archive), urls=(str(archive),))
    messages: list[str] = []
    dest = install(spec, cfg, progress=messages.append)
    exe = dest / "bin" / "mvn"
    assert exe.exists() and exe.stat().st_mode & 0o111
    assert "Apache Maven 3.9.9" in exe.read_text(encoding="utf-8")
    assert (dest / "README.txt").exists()          # strip_components=1 生效
    assert any("校验通过" in m for m in messages)


def test_install_checksum_mismatch_refuses(tmp_path):
    cfg = _cfg(tmp_path)
    archive = _maven_tarball(tmp_path)
    spec = get_spec("maven")
    spec = replace(spec, sha512="0" * 128, urls=(str(archive),))
    with pytest.raises(RuntimeError, match="校验失败"):
        install(spec, cfg)
    assert not (install_dir(spec, cfg) / "bin" / "mvn").exists()


def test_install_mirror_failover(tmp_path):
    """第一个源不可用 → 自动换下一个（v0.9.6 镜像 failover 的同款思路）。"""
    cfg = _cfg(tmp_path)
    archive = _maven_tarball(tmp_path)
    spec = get_spec("maven")
    spec = replace(spec, sha512=_sha512(archive),
                   urls=(str(tmp_path / "missing.tar.gz"), str(archive)))
    dest = install(spec, cfg)
    assert (dest / "bin" / "mvn").exists()


def test_install_idempotent(tmp_path):
    cfg = _cfg(tmp_path)
    archive = _maven_tarball(tmp_path)
    spec = get_spec("maven")
    spec = replace(spec, sha512=_sha512(archive), urls=(str(archive),))
    first = install(spec, cfg)
    calls: list[str] = []

    def boom(url, dest, timeout=180):
        calls.append(url)
        raise AssertionError("不应再次下载")

    second = install(spec, cfg, fetcher=boom)
    assert first == second and not calls


def test_install_offline_dir_prefers_local(tmp_path):
    cfg = _cfg(tmp_path)
    offline = tmp_path / "offline"
    offline.mkdir()
    archive = _maven_tarball(offline)
    cfg["toolchain"]["offline_dir"] = str(offline)
    spec = get_spec("maven")
    spec = replace(spec, sha512=_sha512(archive),
                   urls=("https://unreachable.invalid/maven.tar.gz",))
    dest = install(spec, cfg)
    assert (dest / "bin" / "mvn").exists()


def test_install_zip_archive(tmp_path):
    cfg = _cfg(tmp_path)
    archive = _gradle_zip(tmp_path)
    spec = get_spec("gradle")
    spec = replace(spec, sha512=_sha512(archive), urls=(str(archive),))
    dest = install(spec, cfg)
    exe = dest / "bin" / "gradle"
    assert exe.exists() and exe.stat().st_mode & 0o111


def test_install_rejects_zip_slip(tmp_path):
    cfg = _cfg(tmp_path)
    archive = tmp_path / "evil.tar.gz"
    with tarfile.open(archive, "w:gz") as tar:
        data = b"pwn\n"
        info = tarfile.TarInfo("../outside/bin/mvn")
        info.size = len(data)
        tar.addfile(info, io.BytesIO(data))
    spec = get_spec("maven")
    spec = replace(spec, sha512=_sha512(archive), urls=(str(archive),))
    with pytest.raises(RuntimeError):
        install(spec, cfg)
    assert not (tmp_path / "outside").exists()


# ── shim / PATH 注入 ───────────────────────────────────────────────────────

def test_shim_prefers_wrapper_then_fallback(tmp_path):
    spec = get_spec("maven")
    text = shim_script(spec, "/opt/maven/bin/mvn")
    assert 'if [ -x "./mvnw" ]; then exec ./mvnw "$@"; fi' in text
    assert "exec /opt/maven/bin/mvn" in text


def test_container_command_mounts_pwd_and_keeps_owner():
    spec = get_spec("maven")
    cmd = container_command(spec, mount_m2=True)
    assert "docker run --rm" in cmd
    assert '-u "$(id -u):$(id -g)"' in cmd        # 产物属主仍是当前用户
    assert '-v "$PWD":/workspace' in cmd
    assert spec.container_image in cmd
    assert '-v "$HOME/.m2"' in cmd                # 复用宿主依赖缓存


def test_write_shim_and_env(tmp_path):
    cfg = _cfg(tmp_path)
    spec = get_spec("maven")
    shim = write_shim(spec, "/opt/maven/bin/mvn", cfg)
    assert shim.exists() and shim.stat().st_mode & 0o111
    env = toolchain_env(cfg)
    assert env["PATH"].split(":")[0] == str(shim.parent)
    assert toolchain_env({"toolchain": {"dir": str(tmp_path / "empty")}}) == {}


def test_toolchain_env_includes_installed_bin(tmp_path):
    cfg = _cfg(tmp_path)
    base = install_dir(get_spec("maven"), cfg)
    (base / "bin").mkdir(parents=True)
    (base / "bin" / "mvn").write_text("#!/bin/sh\n", encoding="utf-8")
    env = toolchain_env(cfg)
    assert str(base / "bin") in env["PATH"].split(":")


def test_list_and_remove(tmp_path, monkeypatch):
    cfg = _cfg(tmp_path)
    base = install_dir(get_spec("maven"), cfg)
    (base / "bin").mkdir(parents=True)
    (base / "bin" / "mvn").write_text("#!/bin/sh\n", encoding="utf-8")
    write_shim(get_spec("maven"), "/x/mvn", cfg)

    rows = list_installed(cfg)
    maven_row = next(r for r in rows if r["key"] == "maven")
    assert maven_row["installed"] == str(base)
    assert maven_row["shim"].endswith("/mvn")

    assert remove("maven", cfg) is True
    assert not base.exists()
    assert not (tmp_path / "tools" / "bin" / "mvn").exists()
    assert remove("maven", cfg) is False


# ── 自检接线 ───────────────────────────────────────────────────────────────

def test_selfcheck_toolchain_auto_installs(tmp_path, monkeypatch):
    """缺 mvn 的项目：自检自动装到用户级目录并标 fixed。"""
    import deployfix.preflight.selfcheck as sc
    from deployfix.toolchain import get_spec

    project = tmp_path / "proj"
    project.mkdir()
    (project / "pom.xml").write_text("<project/>", encoding="utf-8")
    cfg = _cfg(tmp_path)
    calls: list[str] = []

    def fake_installer(spec, config, say):
        calls.append(spec.key)
        say("正在自动安装…")
        return str(tmp_path / "tools" / "maven-3.9.9")

    monkeypatch.setattr(tc, "resolve",
                        lambda key, root, config, **kw: get_spec(key) and _install_plan(key))
    checks = sc._check_toolchain(project, cfg, auto_fix=True, say=lambda m: None,
                                 installer=fake_installer)
    assert calls == ["maven"]
    assert checks and checks[0].fixed and checks[0].status == sc.OK


def _install_plan(key: str):
    from deployfix.toolchain import Plan

    return Plan(key=key, title="Apache Maven", kind="install",
                detail="将自动安装", installable=True, container_image="maven:3.9-eclipse-temurin-21")


def test_selfcheck_toolchain_container_fallback(tmp_path, monkeypatch):
    """自动安装失败 → 退容器兜底（写 shim），不再让用户 sudo 装。"""
    import deployfix.preflight.selfcheck as sc

    project = tmp_path / "proj"
    project.mkdir()
    (project / "pom.xml").write_text("<project/>", encoding="utf-8")
    cfg = _cfg(tmp_path)
    monkeypatch.setattr(tc, "resolve",
                        lambda key, root, config, **kw: _install_plan(key))
    monkeypatch.setattr(sc.shutil, "which", lambda name: "/usr/bin/docker")

    def failing_installer(spec, config, say):
        raise RuntimeError("网络不可达")

    checks = sc._check_toolchain(project, cfg, auto_fix=True, say=lambda m: None,
                                 installer=failing_installer)
    assert checks[0].status == sc.WARN and checks[0].fixed
    assert "容器构建" in checks[0].detail
    assert (tmp_path / "tools" / "bin" / "mvn").exists()


def test_selfcheck_toolchain_blocks_when_nothing_works(tmp_path, monkeypatch):
    import deployfix.preflight.selfcheck as sc
    from deployfix.toolchain import Plan

    project = tmp_path / "proj"
    project.mkdir()
    (project / "pom.xml").write_text("<project/>", encoding="utf-8")
    cfg = {"toolchain": {"dir": str(tmp_path / "tools"), "auto_install": False}}
    monkeypatch.setattr(tc, "resolve",
                        lambda key, root, config, **kw: Plan(key=key, title="Apache Maven",
                                                             kind="none", detail="本机无 mvn"))
    checks = sc._check_toolchain(project, cfg, auto_fix=True, say=lambda m: None)
    assert checks[0].status == sc.BLOCK and checks[0].manual


@pytest.mark.slow
def test_host_tool_reads_real_maven_version():
    """真实环境探测（本机装了 maven 才有值）：版本字符串不能带 ANSI 颜色码。"""
    spec = get_spec("maven")
    exe, version = host_tool(spec)
    if exe:
        assert version and "\x1b" not in version


# ── 端到端接线：exec_command 的 PATH 注入 / 步骤生成 ────────────────────────

@pytest.mark.slow
def test_exec_command_finds_user_level_tool_via_path(tmp_path):
    """用户级安装后，Agent 执行的 `mvn -v` 必须能命中（否则"装好了却用不上"）。"""
    from deployfix.models import EnvFingerprint, ProjectProfile
    from deployfix.tools import ToolContext, build_default_registry

    tools = tmp_path / "tools"
    (tools / "bin").mkdir(parents=True)
    shim = tools / "bin" / "mvn"
    shim.write_text("#!/bin/sh\necho 'Apache Maven 3.9.9 (deployfix shim)'\n", encoding="utf-8")
    shim.chmod(0o755)
    project = tmp_path / "project"
    project.mkdir()
    ctx = ToolContext(
        project=ProjectProfile(root=project),
        env=EnvFingerprint(),
        session_dir=tmp_path / "s",
        config={"toolchain": {"dir": str(tools)},
                "approval": {"tier0": "auto", "tier1": "auto",
                             "tier2": "confirm-always", "tier3": "danger"}},
    )
    result = build_default_registry().execute(
        "exec_command", {"argv": ["mvn", "-v"]}, ctx)
    assert result.ok, result.output
    assert "deployfix shim" in result.output


def test_derive_local_steps_prefers_mvnw(tmp_path):
    from deployfix.intake.deploy_detect import derive_local_steps

    (tmp_path / "pom.xml").write_text("<project/>", encoding="utf-8")
    steps, _ = derive_local_steps("maven", tmp_path)
    assert steps[0].startswith("mvn ")            # 无 wrapper → 走 PATH 解析
    (tmp_path / "mvnw").write_text("#!/bin/sh\n", encoding="utf-8")
    steps, _ = derive_local_steps("maven", tmp_path)
    assert steps[0].startswith("./mvnw ")         # 有 wrapper → 优先项目自带


def test_derive_local_steps_prefers_gradlew(tmp_path):
    from deployfix.intake.deploy_detect import derive_local_steps

    (tmp_path / "build.gradle").write_text("plugins {}", encoding="utf-8")
    steps, _ = derive_local_steps("gradle", tmp_path)
    assert steps[0].startswith("gradle ")
    (tmp_path / "gradlew").write_text("#!/bin/sh\n", encoding="utf-8")
    steps, _ = derive_local_steps("gradle", tmp_path)
    assert steps[0].startswith("./gradlew ")


def test_env_plan_reports_toolchain_plan(tmp_path, monkeypatch):
    """env_plan（只读）必须显示"缺 mvn 会怎么解决"，而不是干巴巴一句"未安装"。"""
    from deployfix.models import EnvFingerprint, ProjectProfile
    from deployfix.tools import ToolContext, build_default_registry

    project = tmp_path / "proj"
    project.mkdir()
    (project / "pom.xml").write_text("<project/>", encoding="utf-8")
    ctx = ToolContext(
        project=ProjectProfile(root=project, deploy_method="local", local_hint="maven"),
        env=EnvFingerprint(),
        session_dir=tmp_path / "s",
        config=_cfg(tmp_path),
    )
    out = build_default_registry().execute("env_plan", {}, ctx).output
    assert "工具链" in out
    assert ("自动安装" in out) or ("容器" in out) or ("本机" in out)
