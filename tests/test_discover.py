"""项目接入（本地目录 / git clone）单测。"""

from __future__ import annotations

import shutil
import subprocess

import pytest

from deployfix import config
from deployfix.intake.discover import (
    _repo_name,
    facts_of,
    looks_like_git_url,
    normalize_location,
    prepare_project,
    refresh_facts,
)


def _git_available() -> bool:
    return shutil.which("git") is not None


def test_looks_like_git_url():
    assert looks_like_git_url("https://github.com/a/b.git")
    assert looks_like_git_url("git@github.com:a/b.git")
    assert looks_like_git_url("ssh://git@github.com/a/b.git")
    assert not looks_like_git_url("/home/user/project")
    assert not looks_like_git_url("./project")


def test_local_dir_profile(fixture_projects):
    profile = prepare_project(str(fixture_projects / "compose-basic"))
    assert profile.root.is_dir()
    assert profile.stack == "node"
    assert profile.deploy_method == "compose"
    assert profile.compose_file is not None
    assert any(h.compose_service == "web" for h in profile.health_targets)
    assert profile.git_url is None


def test_local_dir_missing_raises():
    with pytest.raises(FileNotFoundError):
        prepare_project("/nonexistent/path/xyz")


def test_unknown_project_warns(fixture_projects):
    profile = prepare_project(str(fixture_projects / "unknown"))
    assert profile.deploy_method == "unknown"
    assert any("未识别到" in w for w in profile.warnings)


def test_refresh_facts_picks_up_project_materialised_later(tmp_path):
    """v0.56.42：项目**就位之后**必须能重新识别（用户报的"部署方式和技术栈都识别不出来"）。

    真机证据：会话 s884136d6a2 记录 `stack=unknown/deploy_method=unknown`，而同一目录
    D:\\test2 现在探测是 `['node','java'] / local` —— 因为接入那一刻目录还空着，
    项目是之后 agent 自己 `git clone` 进来的。这条钉住"重新探测 + 清掉过期告警"。
    """
    root = tmp_path / "later"
    root.mkdir()
    profile = prepare_project(str(root))
    assert profile.stack == "unknown" and profile.deploy_method == "unknown"
    # v0.56.52（用户问的「未识别到 docker-compose.yml…这句是残留还是设计」）：
    # **空目录**说的是"代码还没到位"，而不是"形态不支持"——后者留给"非空但真认不出"的目录
    assert any("目录还是空的" in w for w in profile.warnings), profile.warnings
    assert not any("未识别到 docker-compose.yml" in w for w in profile.warnings), profile.warnings

    # 项目"随后"出现：backend/pom.xml + frontend/package.json（真机 D:\test2 的布局）
    (root / "backend").mkdir()
    (root / "backend" / "pom.xml").write_text("<project/>", encoding="utf-8")
    (root / "frontend").mkdir()
    (root / "frontend" / "package.json").write_text('{"name":"web"}', encoding="utf-8")

    fresh = refresh_facts(profile)
    assert set(fresh.stacks) == {"node", "java"}
    assert fresh.stack in ("node", "java")
    assert fresh.deploy_method == "local"
    assert not any("目录还是空的" in w for w in fresh.warnings), "项目就位后过期告警要清掉"
    assert not any("未识别到" in w for w in fresh.warnings)
    assert not any("目录为空" in w for w in fresh.warnings)


def test_refresh_facts_is_conservative(tmp_path):
    """拿不到更好的结论时**不许覆盖**已有事实（不猜）：目录不在了原样返回。"""
    root = tmp_path / "gone"
    root.mkdir()
    profile = prepare_project(str(root))
    shutil.rmtree(root)
    assert refresh_facts(profile) is profile

    # 目录在、但认不出任何形态 → 也不覆盖
    bare = tmp_path / "bare"
    bare.mkdir()
    base = prepare_project(str(bare))
    (bare / "README.md").write_text("hi", encoding="utf-8")
    again = refresh_facts(base)
    assert again.deploy_method == base.deploy_method


def test_facts_of_is_the_shared_snapshot(tmp_path):
    root = tmp_path / "app"
    root.mkdir()
    (root / "docker-compose.yml").write_text(
        "services:\n  web:\n    image: nginx\n    ports:\n      - '8123:80'\n", encoding="utf-8")
    facts = facts_of(prepare_project(str(root)))
    assert facts["root"] == str(root)
    assert facts["deploy_method"] == "compose"
    assert facts["port"] == 8123 and facts["health_targets"], "端口/健康目标要进快照"
    assert facts["stack"] in ("unknown", "") or isinstance(facts["stack"], str)


def test_stack_warning_only_for_local(tmp_path):
    compose_dir = tmp_path / "compose-only"
    compose_dir.mkdir()
    (compose_dir / "docker-compose.yml").write_text(
        "services:\n  web:\n    image: nginx:1.27-alpine\n    ports:\n      - '8080:80'\n",
        encoding="utf-8")
    profile = prepare_project(str(compose_dir))
    assert profile.deploy_method == "compose"
    assert not any("技术栈" in w for w in profile.warnings)

    script_dir = tmp_path / "script-only"
    script_dir.mkdir()
    (script_dir / "install.sh").write_text("#!/bin/sh\necho hi\n", encoding="utf-8")
    local = prepare_project(str(script_dir))
    if local.deploy_method == "local":
        assert any("技术栈" in w for w in local.warnings)


@pytest.mark.skipif(not _git_available(), reason="git 未安装")
def test_clone_from_local_git_repo(tmp_path, monkeypatch):
    # 1) 造一个最小 git 源仓库
    src = tmp_path / "src"
    src.mkdir()
    (src / "package.json").write_text('{"name": "x", "version": "1.0.0"}', encoding="utf-8")
    subprocess.run(["git", "init", "-b", "main", str(src)], check=True, capture_output=True)
    subprocess.run(["git", "config", "user.email", "t@t"], cwd=src, check=True, capture_output=True)
    subprocess.run(["git", "config", "user.name", "t"], cwd=src, check=True, capture_output=True)
    subprocess.run(["git", "add", "."], cwd=src, check=True, capture_output=True)
    subprocess.run(["git", "commit", "-m", "init"], cwd=src, check=True, capture_output=True)

    # 2) clone 目标重定向到临时 DEPLOYFIX_HOME
    home = tmp_path / "home"
    monkeypatch.setattr(config, "APP_DIR", home)

    url = f"file://{src}"
    profile = prepare_project(url)

    assert profile.git_url == url
    assert profile.head_commit is not None
    assert profile.stack == "node"
    assert (config.APP_DIR / "projects").exists()


# ── v0.11.8：自然语言里「URL + 说明文字」不再把 clone 打崩 ──────────────────

_DIRTY_URL = "https://github.com/YunaiV/ruoyi-vue-pro 帮我给这个项目部署下来"


def test_normalize_location_splits_url_and_prose():
    assert normalize_location(_DIRTY_URL) == "https://github.com/YunaiV/ruoyi-vue-pro"
    assert normalize_location("git@github.com:a/b.git 部署一下") == "git@github.com:a/b.git"
    assert normalize_location("https://github.com/a/b.git，谢谢") == "https://github.com/a/b.git"
    # 本地路径可含空格 → 原样保留
    assert normalize_location("/mnt/d/my app") == "/mnt/d/my app"
    assert normalize_location("  ") is None and normalize_location(None) is None


def test_repo_name_is_ascii_safe():
    """目录名不能混进中文/空格（用户实测踩到 ruoyi-vue-pro-帮我给这个项目部署下来-<hash>）。"""
    assert _repo_name(_DIRTY_URL) == "ruoyi-vue-pro"
    assert _repo_name("https://github.com/a/b.git") == "b"
    assert _repo_name("https://github.com/a/") == "a"


def test_prepare_project_clones_clean_url(tmp_path, monkeypatch):
    """脏 location 也能接入：传给 git clone 的必须是清洗后的 URL，目录名不含中文。"""
    captured: dict = {}

    def fake_clone(url, dest, *, notes=None, say=None):
        captured["url"] = url
        captured["dest"] = dest
        dest.mkdir(parents=True, exist_ok=True)
        (dest / "package.json").write_text('{"name": "x"}', encoding="utf-8")

    monkeypatch.setattr(config, "APP_DIR", tmp_path / "home")
    monkeypatch.setattr("deployfix.intake.discover._clone", fake_clone)

    profile = prepare_project(_DIRTY_URL)
    assert captured["url"] == "https://github.com/YunaiV/ruoyi-vue-pro"
    assert captured["dest"].name.startswith("ruoyi-vue-pro-")
    assert not any("\u4e00" <= ch <= "\u9fff" for ch in captured["dest"].name)
    assert profile.git_url == "https://github.com/YunaiV/ruoyi-vue-pro"


def test_prepare_project_rejects_empty_location():
    with pytest.raises(ValueError):
        prepare_project("   ")


# ── v0.41.0：用户确认的"部署到哪个路径下"= git 项目的克隆目标 ─────────────
def test_prepare_project_clones_into_user_dir(tmp_path, monkeypatch):
    captured: dict = {}

    def fake_clone(url, dest, *, notes=None, say=None):
        captured["dest"] = dest
        dest.mkdir(parents=True, exist_ok=True)
        (dest / "docker-compose.yml").write_text("services: {}\n", encoding="utf-8")

    monkeypatch.setattr(config, "APP_DIR", tmp_path / "home")
    monkeypatch.setattr("deployfix.intake.discover._clone", fake_clone)
    target = tmp_path / "apps" / "demo"
    profile = prepare_project("https://github.com/a/demo", dest_dir=str(target))
    assert captured["dest"] == target and profile.root == target.resolve()


def test_prepare_project_refuses_nonempty_user_dir(tmp_path, monkeypatch):
    """非空目录不能当克隆目标（否则 git clone 直接失败，说不清为什么）。"""
    monkeypatch.setattr(config, "APP_DIR", tmp_path / "home")
    target = tmp_path / "busy"
    target.mkdir()
    (target / "keep.txt").write_text("x", encoding="utf-8")
    with pytest.raises(FileExistsError) as exc:
        prepare_project("https://github.com/a/demo", dest_dir=str(target))
    assert "非空" in str(exc.value)


def test_prepare_project_ignores_dest_dir_for_local_project(tmp_path, monkeypatch):
    """本地项目就地部署：不会被"部署目录"搬到别处。"""
    monkeypatch.setattr(config, "APP_DIR", tmp_path / "home")
    project = tmp_path / "proj"
    project.mkdir()
    (project / "docker-compose.yml").write_text("services: {}\n", encoding="utf-8")
    profile = prepare_project(str(project), dest_dir=str(tmp_path / "elsewhere"))
    assert profile.root == project.resolve()
    assert not (tmp_path / "elsewhere").exists()

def test_clone_notes_proxy_when_fallback_used(tmp_path, monkeypatch):
    """走了代理时，`_clone` 要把这件事写进 `notes`（界面会显示"本次克隆自动走了代理"）。

    直接打桩 `netproxy.clone`：验的是 `_clone` 与 netproxy 之间的契约（结果如何被消费），
    不用真跑 git。
    """
    from deployfix import netproxy
    from deployfix.intake import discover

    def fake_clone(url, dest, *, say=None):
        dest.mkdir(parents=True, exist_ok=True)
        return {"ok": True, "proxy": "http://127.0.0.1:7897", "attempts": [], "error": ""}

    monkeypatch.setattr(netproxy, "clone", fake_clone)
    notes: list[str] = []
    discover._clone("https://github.com/a/b.git", tmp_path / "x", notes=notes)
    assert notes and "127.0.0.1:7897" in notes[0], "要留下「走了代理」的说明"


def test_clone_raises_with_attempts_when_everything_fails(tmp_path, monkeypatch):
    """全失败时错误信息里要有"已尝试：直连、代理…"，用户才知道我们试过什么。"""
    from deployfix import netproxy
    from deployfix.intake import discover

    def fake_clone(url, dest, *, say=None):
        return {"ok": False, "proxy": "", "error": "fatal: Failed to connect",
                "attempts": [{"proxy": ""}, {"proxy": "http://127.0.0.1:7897"}]}

    monkeypatch.setattr(netproxy, "clone", fake_clone)
    try:
        discover._clone("https://github.com/a/b.git", tmp_path / "y")
    except RuntimeError as exc:
        assert "已尝试" in str(exc) and "7897" in str(exc)
    else:                                                  # pragma: no cover
        raise AssertionError("失败时必须抛错（上层要靠它清理半成品目录）")
