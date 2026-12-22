"""跨会话复用 / 增量部署 + 环境经验沉淀（v0.56.49）。

用户现场（v0.56.47 的会话分析）：同一个项目被重复部署 2~3 次，每次都重新
`git clone` / `mvn package` / `npm install`（2320 包），JDK21 的 `JAVA_HOME` 与 Node22 的
`NODE_OPTIONS=--openssl-legacy-provider` 每条会话都要重新发现 —— 40~50 条命令、
7~11 次失败、78~87 轮迭代。这一版把"上次的成果还在不在 + 上次环境怎么配的"变成
**事实**（`intake/reuse.py`）+ 会话开头注入 + 登记表沉淀。

这些测试都跑**真实子进程 git 与真实文件**（不搭桩）：时间戳比较、git 状态、脚本解析
这类东西只有真实文件系统才说得清（`AGENTS.md` 铁律 2）。
"""

from __future__ import annotations

import os
import subprocess
import time
from pathlib import Path
from typing import ClassVar

import pytest
from fastapi.testclient import TestClient

import deployfix.web.app as web_app
from deployfix import deployed as dp
from deployfix.intake import reuse as ru


# ── 辅助 ───────────────────────────────────────────────────────────────
def _git(*args: str, cwd: Path) -> subprocess.CompletedProcess:
    """真实 git（本机没有 git → 跳过，不假装通过）。"""
    try:
        proc = subprocess.run(["git", *args], cwd=str(cwd), capture_output=True,
                              text=True, timeout=60, errors="replace", check=False)
    except (OSError, subprocess.SubprocessError) as exc:      # pragma: no cover - 环境缺失
        pytest.skip(f"本机没有可用的 git：{exc}")
    if proc.returncode != 0:                                  # pragma: no cover
        pytest.skip(f"git {args[0]} 失败：{(proc.stderr or '')[:200]}")
    return proc


def _make_repo(path: Path, *, remote: str) -> None:
    path.mkdir(parents=True, exist_ok=True)
    _git("init", "-q", cwd=path)
    _git("remote", "add", "origin", remote, cwd=path)


def _commit_all(path: Path) -> None:
    _git("-c", "user.email=t@example.com", "-c", "user.name=t", "add", "-A", cwd=path)
    _git("-c", "user.email=t@example.com", "-c", "user.name=t",
         "commit", "-qm", "init", cwd=path)


def _set_mtime(path: Path, seconds_ago: float) -> None:
    stamp = time.time() - seconds_ago
    os.utime(path, (stamp, stamp))


def _project(tmp_path: Path) -> Path:
    """一个"上次已经部署过"的项目：jar 比源码新、node_modules 在、脚本里有环境补丁。"""
    root = tmp_path / "proj"
    (root / "backend" / "target").mkdir(parents=True)
    (root / "backend" / "src").mkdir(parents=True)
    (root / "frontend" / "node_modules" / "vue").mkdir(parents=True)
    (root / "frontend" / "src").mkdir(parents=True)
    (root / ".deploy").mkdir(parents=True)
    (root / "pom.xml").write_text("<project/>", encoding="utf-8")
    (root / "backend" / "src" / "Main.java").write_text("class Main {}", encoding="utf-8")
    (root / "frontend" / "package.json").write_text("{}", encoding="utf-8")
    (root / "frontend" / "package-lock.json").write_text("{}", encoding="utf-8")
    (root / "frontend" / "src" / "main.js").write_text("export default 1", encoding="utf-8")
    (root / ".deploy" / "run_backend.cmd").write_text(
        'set "JAVA_HOME=C:\\Program Files\\Java\\jdk-21"\r\njava -jar app.jar\r\n',
        encoding="utf-8")
    (root / ".deploy" / "run_frontend.cmd").write_text(
        "set NODE_OPTIONS=--openssl-legacy-provider\r\nnpm run dev\r\n", encoding="utf-8")
    jar = root / "backend" / "target" / "app.jar"
    jar.write_bytes(b"PK\x03\x04")
    _make_repo(root, remote="https://gitee.com/team/proj.git")
    _commit_all(root)
    # 时间顺序：先写源码、再构建（产物新）—— 与真机一致
    for path in (root / "pom.xml", root / "backend" / "src" / "Main.java",
                 root / "frontend" / "src" / "main.js",
                 root / "frontend" / "package-lock.json"):
        _set_mtime(path, 3600)
    for path in (jar, root / "frontend" / "node_modules", root / ".deploy"):
        _set_mtime(path, 0)
    return root


# ── 环境补丁抽取 ───────────────────────────────────────────────────────
def test_env_key_whitelist_keeps_toolchain_and_drops_secrets():
    for key in ("JAVA_HOME", "NODE_OPTIONS", "MAVEN_OPTS", "GOPROXY",
                "NPM_CONFIG_REGISTRY", "DOTNET_ROOT"):
        assert ru.is_env_key(key), key
    for key in ("SECRET_TOKEN", "DB_PASSWORD", "PATH", "USERPROFILE", "API_KEY", ""):
        assert not ru.is_env_key(key), key


def test_env_patches_from_scripts_reads_cmd_ps1_sh(tmp_path):
    root = tmp_path / "p"
    (root / ".deploy").mkdir(parents=True)
    (root / ".deploy" / "a.cmd").write_text(
        'set "JAVA_HOME=C:\\jdk-21"\r\nset PATH=%JAVA_HOME%\\bin;%PATH%\r\n'
        "set NODE_OPTIONS=--openssl-legacy-provider\r\n", encoding="utf-8")
    (root / ".deploy" / "b.ps1").write_text(
        '$env:MAVEN_OPTS = "-Xmx1g"\n$env:DB_PASSWORD = "nope"\n', encoding="utf-8")
    (root / "run.sh").write_text(
        "export GOROOT=/usr/local/go\nexport SECRET_KEY=zzz\n", encoding="utf-8")
    patches = {p["key"]: p for p in ru.env_patches_from_scripts(root)}
    assert patches["JAVA_HOME"]["value"] == r"C:\jdk-21"
    assert patches["NODE_OPTIONS"]["value"] == "--openssl-legacy-provider"
    assert patches["MAVEN_OPTS"]["value"] == "-Xmx1g"
    assert patches["GOROOT"]["value"] == "/usr/local/go"
    assert "PATH" not in patches, "PATH 是机器特定的，不该被当成补丁记下来"
    assert "DB_PASSWORD" not in patches and "SECRET_KEY" not in patches, "密钥永不落盘"
    assert patches["JAVA_HOME"]["source"].endswith("a.cmd"), "要能追溯来源"


def test_env_patches_from_commands_handles_interpreter_prefix_and_chains():
    """真机形态：`cmd /c set JAVA_HOME=… && mvn package`（前面还有解释器参数）。"""
    patches = {p["key"]: p["value"] for p in ru.env_patches_from_commands([
        {"argv": ["cmd", "/c", r"set JAVA_HOME=C:\jdk21 && mvn -B package"]},
        {"argv": ["bash", "-lc", "export NODE_OPTIONS=--openssl-legacy-provider"]},
        {"argv": ["powershell", "-c", '$env:GRADLE_OPTS="-Xmx512m"']},
        {"argv": ["cmd", "/c", "set DB_PASSWORD=hunter2"]},
    ])}
    assert patches["JAVA_HOME"] == r"C:\jdk21"
    assert patches["NODE_OPTIONS"] == "--openssl-legacy-provider"
    assert patches["GRADLE_OPTS"] == "-Xmx512m"
    assert "DB_PASSWORD" not in patches


def test_merge_env_patches_prefers_first_group():
    merged = ru.merge_env_patches(
        [{"key": "JAVA_HOME", "value": "new", "source": "a"}],
        [{"key": "JAVA_HOME", "value": "old", "source": "b"},
         {"key": "NODE_OPTIONS", "value": "x", "source": "b"}])
    assert [p["key"] for p in merged] == ["JAVA_HOME", "NODE_OPTIONS"]
    assert merged[0]["value"] == "new", "先给的（更新的事实）优先"
    assert ru.merge_env_patches([{"key": "DB_PASSWORD", "value": "x"}]) == [], "非白名单键丢弃"


# ── git / 构建 / 依赖事实 ───────────────────────────────────────────────
def test_git_facts_and_same_origin(tmp_path):
    root = _project(tmp_path)
    git = ru.git_facts(root)
    assert git["present"] and git["clean"] and git["head"]
    assert git["remote"] == "https://gitee.com/team/proj.git"
    assert ru.same_origin(root, "https://gitee.com/team/proj") is True, ".git 后缀不算区别"
    assert ru.same_origin(root, "https://GITEE.com/team/proj.git/") is True, "大小写/尾斜杠不算区别"
    assert ru.same_origin(root, "https://github.com/other/proj.git") is False
    assert ru.git_facts(tmp_path / "nope")["present"] is False


def test_git_facts_reports_dirty_worktree(tmp_path):
    root = _project(tmp_path)
    # **已跟踪文件**被改动才算脏（真机教训：`.deploy/` 这类未跟踪产物不算）
    (root / "pom.xml").write_text("<project><x/></project>", encoding="utf-8")
    git = ru.git_facts(root)
    assert git["clean"] is False and git["dirty"]
    report = ru.inspect(root, source="https://gitee.com/team/proj.git")
    assert any("未提交改动" in a for a in report["advice"]), report["advice"]


def test_git_facts_ignores_untracked_generated_files(tmp_path):
    """v0.56.49 真机验收抓到的：`D:\\test` 里有 DeployFix 自己生成的 `.deploy/`（未跟踪），
    若把它当"用户改了代码"，每次重复部署都会判定不干净 → **永远不肯跳过 git clone**。"""
    root = _project(tmp_path)
    # 部署后才长出来的产物/日志（**未跟踪**）：真机里就是 `.deploy/`、`*.log`、`target/extra…`
    (root / "logs").mkdir(exist_ok=True)
    (root / "logs" / "backend.log").write_text("started\r\n", encoding="utf-8")
    (root / "backend" / "target" / "extra.log").write_text("x", encoding="utf-8")
    git = ru.git_facts(root)
    assert git["clean"] is True, git
    assert git["dirty"] == []
    assert any("logs/" in item for item in git["untracked"]), git["untracked"]
    report = ru.inspect(root, source="https://gitee.com/team/proj.git")
    assert "git clone" in report["skip"], "未跟踪产物不该拦掉复用"
    assert not any("未提交改动" in a for a in report["advice"]), report["advice"]
    assert "未跟踪文件" in ru.render(report)


def test_build_facts_fresh_and_stale(tmp_path):
    root = _project(tmp_path)
    fresh = ru.build_facts(root)
    assert fresh["kind"] == "maven"
    assert fresh["artifact"] == "backend/target/app.jar"
    assert fresh["fresh"] is True, "jar 比源码新 = 可以跳过构建"
    # 源码在产物之后又改了一版 → 必须重建
    _set_mtime(root / "backend" / "src" / "Main.java", 0)
    _set_mtime(root / "backend" / "target" / "app.jar", 1800)
    stale = ru.build_facts(root)
    assert stale["fresh"] is False
    report = ru.inspect(root)
    assert not any("mvn" in s for s in report["skip"])
    assert any("必须重新构建" in a for a in report["advice"]), report["advice"]


def test_build_facts_ignores_sources_and_javadoc_jars(tmp_path):
    root = tmp_path / "j"
    (root / "target").mkdir(parents=True)
    (root / "src").mkdir(parents=True)
    (root / "src" / "A.java").write_text("class A{}", encoding="utf-8")
    _set_mtime(root / "src" / "A.java", 3600)
    for name in ("app-1.0-sources.jar", "app-1.0-javadoc.jar", "original-app.jar"):
        (root / "target" / name).write_bytes(b"PK")
    assert ru.build_facts(root)["kind"] == "", "只有 sources/javadoc 包 = 没有可用的产物"


def test_build_facts_does_not_treat_public_index_as_build_output(tmp_path):
    """真机教训：`public/index.html` 是 vue-cli 的**源码模板**，不是构建产物。"""
    root = tmp_path / "w"
    (root / "public").mkdir(parents=True)
    (root / "src").mkdir(parents=True)
    (root / "public" / "index.html").write_text("<html/>", encoding="utf-8")
    (root / "src" / "main.js").write_text("1", encoding="utf-8")
    _set_mtime(root / "public" / "index.html", 0)
    _set_mtime(root / "src" / "main.js", 3600)
    report = ru.inspect(root)
    assert report["web"]["artifact"] == ""
    assert not any("前端" in s for s in report["skip"])


def test_dep_facts_node_modules_and_stale_lock(tmp_path):
    root = _project(tmp_path)
    deps = ru.dep_facts(root)
    assert deps["installed"] and deps["kind"] == "node"
    assert deps["where"] == "frontend/node_modules"
    assert deps["packages"] >= 1
    assert deps["fresh"] is True
    _set_mtime(root / "frontend" / "package-lock.json", 0)
    _set_mtime(root / "frontend" / "node_modules", 1800)
    assert ru.dep_facts(root)["fresh"] is False, "锁文件比依赖目录新 = 要重新安装"
    report = ru.inspect(root)
    assert not any("装依赖" in s for s in report["skip"])
    assert any("依赖可能已变更" in a for a in report["advice"]), report["advice"]


# ── inspect / render ───────────────────────────────────────────────────
def test_inspect_collects_reuse_facts_and_renders_block(tmp_path):
    root = _project(tmp_path)
    report = ru.inspect(root, source="https://gitee.com/team/proj.git")
    assert report["reuse"] is True
    assert set(report["skip"]) == {"git clone", "重新构建（mvn package）", "装依赖（npm install）"}
    assert {p["key"] for p in report["env_patches"]} == {"JAVA_HOME", "NODE_OPTIONS"}
    assert ru.worth_reporting(report) is True

    block = ru.render(report)
    assert "别重复劳动" in block
    assert "不要再 clone" in block
    assert "不要再构建" in block
    assert "不要再 `npm install`" in block
    assert "--openssl-legacy-provider" in block
    assert block.count("JAVA_HOME=") == 1, "补丁清单只出现一次（不要同一句话重复两遍）"
    assert "该重建就重建" in block, "跳过的前提必须写清楚"


def test_inspect_reports_source_mismatch(tmp_path):
    root = _project(tmp_path)
    report = ru.inspect(root, source="https://github.com/other/proj.git")
    assert "git clone" not in report["skip"], "不是同一个仓库 → 不许当成增量部署"
    assert any("不是同一个" in a for a in report["advice"]), report["advice"]


def test_local_path_source_still_skips_clone(tmp_path):
    """v0.56.50 真机验收抓到：直接部署**本机目录**（`location = D:\\test`）时，
    那个目录就是项目本身、根本不会 clone —— 拿它跟 `origin` 比字符串必然不等，
    于是"不要再 clone"永远进不了 skip（界面说增量部署、却还是列不上 clone）。"""
    root = _project(tmp_path)
    report = ru.inspect(root, source=str(root))
    assert "git clone" in report["skip"], report["skip"]
    assert not any("不是同一个" in a for a in report["advice"]), report["advice"]
    # 没给来源（CLI 兜底场景）同理
    assert "git clone" in ru.inspect(root)["skip"]
    # 但**仓库地址**来源仍然要比 origin（异源要拦）
    assert "git clone" not in ru.inspect(
        root, source="https://github.com/other/proj.git")["skip"]
    assert ru.is_repo_url("https://gitee.com/a/b.git") and not ru.is_repo_url(r"D:\test")


def test_inspect_reads_registered_row(tmp_path):
    from types import SimpleNamespace

    root = _project(tmp_path)
    row = SimpleNamespace(
        name="proj", session_id="s123", ports=[8080, 9527], port=8080,
        start_cmds=[["java", "-jar", "app.jar"], ["npm", "run", "dev"]],
        start_cmd=["java", "-jar", "app.jar"],
        env_patches=[{"key": "JAVA_HOME", "value": r"C:\jdk-23", "source": "登记表"}])
    report = ru.inspect(root, row=row, source="https://gitee.com/team/proj.git")
    assert report["known"]["registered"] is True
    assert report["known"]["ports"] == [8080, 9527]
    assert report["known"]["start_cmds"] == 2
    patches = {p["key"]: p["value"] for p in report["env_patches"]}
    assert patches["JAVA_HOME"] == r"C:\jdk-23", "登记表里的值优先（比现扫的更新）"
    block = ru.render(report)
    assert "上次登记" in block and "8080/9527" in block


def test_inspect_missing_and_empty_dir_do_not_invent_facts(tmp_path):
    missing = ru.inspect(tmp_path / "nope")
    assert missing["exists"] is False and missing["reuse"] is False
    assert ru.render(missing) == "" and ru.worth_reporting(missing) is False

    empty_dir = tmp_path / "empty"
    empty_dir.mkdir()
    empty = ru.inspect(empty_dir)
    assert empty["exists"] and empty["empty"] and empty["reuse"] is False
    assert "从零部署" in empty["summary"]
    assert ru.render(empty) == "", "没有可复用的事实就一个字都别说"


def test_render_skips_clean_first_deploy(tmp_path):
    """第一次部署（目录里只有源码）：不注入任何复用噪声。"""
    root = tmp_path / "fresh"
    (root / "src").mkdir(parents=True)
    (root / "src" / "a.py").write_text("x=1", encoding="utf-8")
    report = ru.inspect(root)
    assert report["reuse"] is False
    assert ru.worth_reporting(report) is False
    assert ru.render(report) == ""


def test_inspect_prefers_deploy_dir_over_url_location(tmp_path):
    root = _project(tmp_path)
    report = ru.inspect_for_location("https://gitee.com/team/proj.git", deploy_dir=str(root))
    assert report["exists"] and report["reuse"]


# ── 部署要求块（会话上下文）────────────────────────────────────────────
def test_requirements_block_carries_reuse_section(tmp_path):
    from deployfix.intake import deploy_options as dopt

    root = _project(tmp_path)
    report = ru.inspect(root, source="https://gitee.com/team/proj.git")
    block = dopt.requirements_block({"deploy_dir": str(root), "port": 8080, "reuse": report})
    assert "# 用户指定的部署要求" in block
    assert "不要再 clone" in block, "复用事实必须进会话上下文"
    assert "--openssl-legacy-provider" in block
    # 没有部署要求、只有复用事实 → 复用段仍要出现（两个来源独立）
    only_reuse = dopt.requirements_block({"reuse": report})
    assert only_reuse.startswith("# 这个项目上次部署过")
    assert "用户指定的部署要求" not in only_reuse
    # 什么都没有 → 空
    assert dopt.requirements_block({}) == ""
    assert dopt.requirements_block({"reuse": {"exists": False}}) == ""


def test_context_message_injects_reuse_block(tmp_path):
    """真正到达 Agent 的那条首消息（`build_context_message`）里必须有复用段。"""
    from deployfix.llm.prompts import build_context_message

    root = _project(tmp_path)
    report = ru.inspect(root, source="https://gitee.com/team/proj.git")
    content = build_context_message({
        "project_root": str(root), "deploy_method": "local",
        "user_requirements": _requirements_text(report),
    })["content"]
    assert "这个项目上次部署过" in content
    assert "不要再 `npm install`" in content
    assert "--openssl-legacy-provider" in content


def _requirements_text(report: dict) -> str:
    from deployfix.intake.deploy_options import requirements_block

    return requirements_block({"reuse": report})


def test_row_without_reusable_facts_is_not_a_previous_deployment(tmp_path):
    """确认过、但没跑起来/没回填的行（只有端口）不算"上次部署过"。

    v0.56.49 真机踩到：`/api/ask` 确认时会先登记一行（`session_id=""`、没有启动命令），
    如果把它当成"上次部署过"，用户会看到"复用这份启动方式（0 条）"这种废话。
    """
    from types import SimpleNamespace

    root = _project(tmp_path)
    row = SimpleNamespace(name="x", session_id="", ports=[8099], port=8099,
                          start_cmds=[], start_cmd=[], env_patches=[])
    report = ru.inspect(root, row=row)
    assert report["known"]["registered"] is False
    assert report["known"]["ports"] == [8099]
    assert not any("上次「我的项目」" in a for a in report["advice"])


def test_row_with_env_patches_counts_as_registered(tmp_path):
    """有环境补丁的行就算"上次部署过"（补丁本身就是可复用的东西）。"""
    from types import SimpleNamespace

    root = _project(tmp_path)
    row = SimpleNamespace(name="x", session_id="", ports=[], port=0, start_cmds=[],
                          start_cmd=[],
                          env_patches=[{"key": "JAVA_HOME", "value": r"C:\jdk-21"}])
    report = ru.inspect(root, row=row)
    assert report["known"]["registered"] is True
    assert ru.worth_reporting(report) is True


# ── prepare_project：同源克隆复用 ───────────────────────────────────────
def test_prepare_project_reuses_same_origin_clone(tmp_path):
    from deployfix.intake.discover import prepare_project

    url = "https://gitee.com/team/proj.git"
    dest = _project(tmp_path)                       # 已经克隆过的目录（origin == url）
    profile = prepare_project(url, dest_dir=str(dest))
    assert profile.root == dest.resolve()
    assert any("同一个仓库" in w for w in profile.warnings), profile.warnings


def test_prepare_project_rejects_other_repo(tmp_path):
    from deployfix.intake.discover import prepare_project

    dest = _project(tmp_path)                        # origin = gitee.com/team/proj
    with pytest.raises(FileExistsError) as exc:
        prepare_project("https://github.com/other/proj.git", dest_dir=str(dest))
    assert "另一个仓库" in str(exc.value), "别的仓库要如实说明，不能默默复用"


def test_prepare_project_rejects_non_repo_non_empty_dir(tmp_path):
    from deployfix.intake.discover import prepare_project

    dest = tmp_path / "junk"
    dest.mkdir()
    (dest / "notes.txt").write_text("hi", encoding="utf-8")
    with pytest.raises(FileExistsError):
        prepare_project("https://gitee.com/team/proj.git", dest_dir=str(dest))


# ── 登记表：环境经验沉淀 ───────────────────────────────────────────────
def test_register_merges_env_patches(monkeypatch, tmp_path):
    monkeypatch.setenv("DEPLOYFIX_HOME", str(tmp_path / "dfhome"))
    root = tmp_path / "app"
    root.mkdir()
    row = dp.register(root=root, form="local",
                      env_patches=[{"key": "JAVA_HOME", "value": r"C:\jdk-21", "source": "a"}])
    assert [p["key"] for p in row.env_patches] == ["JAVA_HOME"]
    # 第二次部署发现了新补丁：合并（旧的不能丢）、同 key 的新值覆盖
    row2 = dp.register(root=root, form="local",
                       env_patches=[{"key": "NODE_OPTIONS", "value": "--openssl-legacy-provider"},
                                    {"key": "JAVA_HOME", "value": r"C:\jdk-22"}])
    patches = {p["key"]: p["value"] for p in row2.env_patches}
    assert patches["NODE_OPTIONS"] == "--openssl-legacy-provider"
    assert patches["JAVA_HOME"] == r"C:\jdk-22"
    loaded = dp.load()[0]
    assert {p["key"] for p in loaded.env_patches} == {"JAVA_HOME", "NODE_OPTIONS"}, "要落盘"
    # 不给 patch 时不动（与其它字段同一套口径）
    row3 = dp.register(root=root, form="local")
    assert {p["key"] for p in row3.env_patches} == {"JAVA_HOME", "NODE_OPTIONS"}
    # 密钥类键进不来
    row4 = dp.register(root=root, form="local",
                       env_patches=[{"key": "DB_PASSWORD", "value": "x"}])
    assert all(p["key"] != "DB_PASSWORD" for p in row4.env_patches)


def test_deployed_endpoints_expose_env_patches(monkeypatch, tmp_path):
    import deployfix.engine as engine_mod

    monkeypatch.setenv("DEPLOYFIX_HOME", str(tmp_path / "dfhome"))
    root = tmp_path / "app"
    root.mkdir()
    row = dp.register(root=root, form="local", port=8080,
                      env_patches=[{"key": "JAVA_HOME", "value": r"C:\jdk-21", "source": "x"}])
    client = TestClient(web_app.create_app())
    auth = {"X-DeployFix-Token": engine_mod.write_token()}
    listed = client.get("/api/v1/deployed", headers=auth).json()["deployed"]
    assert listed and listed[0]["env_patches"][0]["key"] == "JAVA_HOME"
    detail = client.get(f"/api/v1/deployed/{row.id}", headers=auth).json()
    assert detail["item"]["env_patches"][0]["value"] == r"C:\jdk-21"


# ── /api/ask：确认卡带复用事实 + 同源目录不再 409 ───────────────────────
def _decision(intent: str, location=None, note=""):
    from deployfix.intake.intent import IntentDecision

    return IntentDecision(intent=intent, location=location, note=note, confidence="llm")


class _FakeWorker:
    captured: ClassVar[dict] = {}

    def __init__(self, location, app_cfg, session_id, resume_of=None, mission="",
                 deploy_options=None, deploy_mode=""):
        _FakeWorker.captured.update(location=location, mission=mission,
                                    deploy_options=deploy_options, session_id=session_id)

    def start(self):
        _FakeWorker.captured["started"] = True


def test_ask_confirm_card_reports_reuse(monkeypatch, tmp_path):
    root = _project(tmp_path)
    monkeypatch.setenv("DEPLOYFIX_HOME", str(tmp_path / "dfhome"))
    monkeypatch.setattr("deployfix.intake.intent.classify_intent",
                        lambda text, config=None: _decision("deploy", str(root)))
    monkeypatch.setattr(web_app, "_load_cfg", dict)
    client = TestClient(web_app.create_app())
    body = client.post("/api/ask", json={"text": "把这个项目部署起来"}).json()
    assert body["needs_input"] is True
    assert body["reuse"]["reuse"] is True
    assert "增量部署" in body["message"], body["message"]
    assert any("增量部署" in w for w in body["warnings"])


def test_ask_confirmed_session_carries_reuse_and_env_patches(monkeypatch, tmp_path):
    root = _project(tmp_path)
    monkeypatch.setenv("DEPLOYFIX_HOME", str(tmp_path / "dfhome"))
    monkeypatch.setattr("deployfix.intake.intent.classify_intent",
                        lambda text, config=None: _decision("deploy", str(root)))
    monkeypatch.setattr(web_app, "_load_cfg", dict)
    monkeypatch.setattr(web_app, "SessionWorker", _FakeWorker)
    client = TestClient(web_app.create_app())
    body = client.post("/api/ask", json={"text": "部署这个项目", "confirm": True,
                                         "deploy_dir": str(root)}).json()
    assert body["session_id"], body
    scan = body["deploy_options"]["reuse"]
    assert {p["key"] for p in scan["env_patches"]} == {"JAVA_HOME", "NODE_OPTIONS"}
    assert "git clone" in scan["skip"], "本机目录形态也要能跳过 clone（真机验收的回归钉子）"
    assert _FakeWorker.captured["deploy_options"]["reuse"]["reuse"] is True


def test_ask_allows_same_origin_clone_but_blocks_other_repo(monkeypatch, tmp_path):
    """v0.56.49：同一个仓库的已有克隆 = 增量部署（不再 409）；别的仓库仍然拦下。"""
    url = "https://gitee.com/team/proj.git"
    dest = _project(tmp_path)
    monkeypatch.setenv("DEPLOYFIX_HOME", str(tmp_path / "dfhome"))
    monkeypatch.setattr("deployfix.intake.intent.classify_intent",
                        lambda text, config=None: _decision("deploy", url))
    monkeypatch.setattr(web_app, "_load_cfg", dict)
    monkeypatch.setattr(web_app, "SessionWorker", _FakeWorker)
    client = TestClient(web_app.create_app())
    ok = client.post("/api/ask", json={"text": "部署这个仓库", "confirm": True,
                                       "deploy_dir": str(dest)})
    assert ok.status_code == 200, ok.text
    assert ok.json()["session_id"]

    other = tmp_path / "other"
    _make_repo(other, remote="https://github.com/someone/else.git")
    (other / "readme.md").write_text("x", encoding="utf-8")
    _commit_all(other)
    bad = client.post("/api/ask", json={"text": "部署这个仓库", "confirm": True,
                                        "deploy_dir": str(other)})
    assert bad.status_code == 409
    assert "另一个仓库" in bad.json()["detail"]


# ── 回填：会话收尾把环境补丁写进登记表 ─────────────────────────────────
def test_backfill_records_env_patches_from_scripts(monkeypatch, tmp_path):
    """`_backfill_deployed` 要把项目脚本里的环境补丁落进登记表（下次会话直接可用）。"""
    from deployfix.models import ProjectProfile

    monkeypatch.setenv("DEPLOYFIX_HOME", str(tmp_path / "dfhome"))
    root = _project(tmp_path)
    profile = ProjectProfile(root=root, stack="java", stacks=["java", "node"],
                             deploy_method="local", local_hint="maven")

    class _Ctx:
        project = profile
        store = None

    class _Report:
        summary = "ok"

    worker = web_app.SessionWorker.__new__(web_app.SessionWorker)
    worker.session_id = "s-test"
    worker.location = str(root)
    worker.deploy_options = {}
    worker.mission = "bringup"
    worker._backfill_deployed(_Ctx(), profile, "HARVEST", _Report())
    rows = dp.load()
    assert rows, "要留下登记"
    patches = {p["key"]: p["value"] for p in rows[0].env_patches}
    assert patches["JAVA_HOME"] == r"C:\Program Files\Java\jdk-21"
    assert patches["NODE_OPTIONS"] == "--openssl-legacy-provider"
    # 下次部署时这些补丁会被注入会话上下文
    scan = ru.inspect(root, row=rows[0])
    assert "JAVA_HOME" in {p["key"] for p in scan["env_patches"]}
    assert ru.worth_reporting(scan) is True
