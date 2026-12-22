"""pytest 共享夹具与路径常量。"""

from __future__ import annotations

from pathlib import Path

import pytest

FIXTURE_PROJECTS = Path(__file__).parent / "fixtures" / "projects"
_REPO_KB = Path(__file__).resolve().parent.parent / "kb"


@pytest.fixture
def fixture_projects() -> Path:
    return FIXTURE_PROJECTS


def _kb_snapshot() -> dict[str, tuple[int, int]]:
    """仓库内 kb/ 的文件快照（大小 + mtime_ns）。"""
    if not _REPO_KB.exists():
        return {}
    return {
        str(p.relative_to(_REPO_KB)): (p.stat().st_size, p.stat().st_mtime_ns)
        for p in sorted(_REPO_KB.rglob("*")) if p.is_file()
    }


@pytest.fixture(autouse=True)
def _guard_repo_kb_untouched():
    """守卫：测试不得写脏仓库内 kb/（tracked 二进制，属数据不属代码）。

    历史事故：`tests/test_kb_search_tool.py` 的 CONFIG 用了相对路径 `"kb"`，
    `KnowledgeBase` 按 cwd（仓库根）解析 → 每次全量测试都改动 `kb/kb.db` 与
    `kb/chroma/chroma.sqlite3`，git 工作树常脏、产生无意义二进制 diff。
    凡涉及 KB 的测试，`kb.path` 必须指向 `tmp_path`。
    """
    before = _kb_snapshot()
    yield
    after = _kb_snapshot()
    if before == after:
        return
    changed = sorted(set(after) - set(before)) or sorted(
        key for key, val in after.items() if before.get(key) != val)
    pytest.fail(
        f"测试写脏了仓库内 kb/：{changed} —— KB 路径请用 tmp_path（见 tests/conftest.py 守卫说明）")


@pytest.fixture(autouse=True)
def _clear_capabilities_cache():
    """每个测试前清空能力表 TTL 缓存（v0.14.1）。

    为什么必须：`build_capabilities` 出于性能加了 30s TTL 缓存（真实环境路径），
    而测试常通过 monkeypatch `_kb_path` / `_vector_deps_available` 等**内部探测函数**改变结论 ——
    此时缓存键（配置摘要）没变，会读到上一个测试的缓存 → 结论错得莫名其妙。
    缓存本身有专门的测试（`test_capabilities.py::test_caps_cache_*`）在同一测试内验证。
    """
    import deployfix.capabilities as caps_mod

    caps_mod.invalidate_cache()
    yield
    caps_mod.invalidate_cache()
