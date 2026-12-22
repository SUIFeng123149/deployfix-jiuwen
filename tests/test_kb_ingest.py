"""kb 摄取增量记忆单测（kb_seen 表：重复同步不再重复入库）。"""

from __future__ import annotations

from deployfix.kb.ingest import ingest_github


def _fake_fetch(whitelist, token="", max_issues=30):
    items = [
        {"repo": w, "number": i, "title": f"Error in service {i}",
         "body": "Deployment failed because of an error in the configuration file with details." * 2,
         "html_url": f"https://github.com/{w}/issues/{i}"}
        for w in whitelist for i in (1, 2)
    ]
    return items, []


def test_incremental_no_duplicate(tmp_path):
    state = tmp_path / "fetch_state.db"
    first, _ = ingest_github(["a/b"], tmp_path, state, fetch=_fake_fetch)
    assert len(first) >= 2                    # 两个 issue 都入库（每 issue ≥1 块）

    second, _ = ingest_github(["a/b"], tmp_path, state, fetch=_fake_fetch)
    assert second == []                       # 全部已见 → 零新增（增量生效）


def test_new_issue_appears_next_round(tmp_path):
    state = tmp_path / "fetch_state.db"
    calls = {"n": 0}

    def fetch_evolving(whitelist, token="", max_issues=30):
        calls["n"] += 1
        items = [
            {"repo": "a/b", "number": 1, "title": "Error one",
             "body": "Deployment failed because of a configuration problem with details." * 2,
             "html_url": "https://github.com/a/b/issues/1"},
        ]
        if calls["n"] >= 2:
            items.append({"repo": "a/b", "number": 2, "title": "Error two",
                          "body": "Another deployment failure detailed here with enough text." * 2,
                          "html_url": "https://github.com/a/b/issues/2"})
        return items, []

    first, _ = ingest_github(["a/b"], tmp_path, state, fetch=fetch_evolving)
    second, _ = ingest_github(["a/b"], tmp_path, state, fetch=fetch_evolving)
    assert len(first) >= 1 and len(second) >= 1      # 第二轮只增加新出现的 issue 2
    assert second[0].url == "https://github.com/a/b/issues/2"
