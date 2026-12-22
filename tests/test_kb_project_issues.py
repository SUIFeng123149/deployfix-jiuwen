"""P1 KB：项目自身 GitHub Issues 检索源 + 进程内 KB 实例缓存。"""

from __future__ import annotations

import json

from deployfix.kb.search import (
    get_kb,
    parse_github_repo,
    search_project_issues,
)


def test_parse_github_repo_variants():
    cases = {
        "https://github.com/owner/repo": "owner/repo",
        "https://github.com/owner/repo.git": "owner/repo",
        "https://github.com/owner/my-repo.git": "owner/my-repo",
        "git@github.com:owner/repo.git": "owner/repo",
        "ssh://git@github.com/owner/repo.git": "owner/repo",
    }
    for url, expect in cases.items():
        assert parse_github_repo(url) == expect, url
    assert parse_github_repo("https://gitlab.com/a/b") is None
    assert parse_github_repo(None) is None
    assert parse_github_repo("") is None


def test_search_project_issues_hits(monkeypatch):
    """GitHub Search API 返回结构 → 归一化标题/URL/正文。"""
    canned = {"items": [
        {"number": 42, "title": "port 8080 already in use",
         "html_url": "https://github.com/a/b/issues/42",
         "state": "open", "comments": 3, "body": "我遇到端口冲突..."},
        {"number": 7, "title": "database connection refused",
         "html_url": "https://github.com/a/b/issues/7",
         "state": "closed", "comments": 9, "body": "配置好数据库即可"},
    ]}

    class FakeResp:
        def __init__(self, data):
            self._data = json.dumps(data).encode("utf-8")

        def read(self):
            return self._data

        def __enter__(self):
            return self

        def __exit__(self, *a):
            return False

    captured: dict = {}

    def fake_urlopen(req, timeout=10):
        captured["url"] = req.full_url
        captured["headers"] = req.headers
        captured["timeout"] = timeout
        return FakeResp(canned)

    monkeypatch.setattr("urllib.request.urlopen", fake_urlopen)
    out = search_project_issues("a/b", "Error: EADDRINUSE port 8080 already in use")
    assert len(out) == 2
    assert out[0]["number"] == 42
    assert "github.com/a/b/issues/42" in out[0]["url"]
    from urllib.parse import unquote

    assert "repo:a/b" in unquote(captured["url"])
    assert captured["timeout"] == 12


def test_search_project_issues_network_failure_silent(monkeypatch):
    def boom(*a, **kw):
        raise OSError("网络不可用")

    monkeypatch.setattr("urllib.request.urlopen", boom)
    assert search_project_issues("a/b", "EADDRINUSE 8080") == []


def test_get_kb_caches_instance(monkeypatch, tmp_path):
    """kb.db 未变 → 复用实例（Chroma 只打开一次）；mtime 变化 → 重建。"""
    from deployfix.kb.db import KBStore

    kb_dir = tmp_path / "kb"
    kb_dir.mkdir()
    KBStore(kb_dir / "kb.db")
    cfg = {"kb": {"path": str(kb_dir)}}
    kb1 = get_kb(cfg)
    kb2 = get_kb(cfg)
    assert kb1 is kb2

    import os
    import time

    time.sleep(0.02)
    os.utime(kb_dir / "kb.db")            # 刷新 mtime（内容未变）
    kb3 = get_kb(cfg)
    assert kb3 is not kb1
