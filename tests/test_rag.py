"""BM25（SQLite FTS5）与混合检索单测。"""

from __future__ import annotations

from deployfix.rag.bm25 import BM25Index
from deployfix.rag.hybrid import merge_scores


def test_bm25_ranks_relevant(tmp_path):
    idx = BM25Index(tmp_path / "test.db")
    idx.add("d1", "docker 端口冲突", "http://x/1",
            "Error response from daemon: port 8080 is already allocated")
    idx.add("d2", "python 依赖", "http://x/2",
            "ModuleNotFoundError: No module named 'pandas'")
    hits = idx.search("port 8080 already allocated docker", top_k=5)
    assert hits and hits[0]["doc_id"] == "d1"


def test_bm25_escapes_query(tmp_path):
    idx = BM25Index(tmp_path / "test.db")
    idx.add("d1", "x", "u", "error code ERESOLVE dependency conflict")
    assert idx.search('"quoted; AND weird' , top_k=3) is not None   # 不抛异常
    assert idx.search("", top_k=3) == []


def test_bm25_punctuation_query_returns_rows(tmp_path):
    """回归：带 IP/端口/标点的真实报错查询也能命中（之前整条 AND 落空）。"""
    idx = BM25Index(tmp_path / "test.db")
    idx.add("d1", "port conflict", "u1",
            "listen tcp 0.0.0.0:8080 bind: address already in use, docker compose up failed")
    idx.add("d2", "unrelated", "u2", "workflow timeout on license renewal")
    hits = idx.search("listen tcp 0.0.0.0:8080 bind: address already in use", top_k=5)
    assert hits and hits[0]["doc_id"] == "d1"


def test_merge_scores_combines_dual_recall():
    dense = [{"doc_id": "a", "score": 0.1, "title": "A"}, {"doc_id": "b", "score": 0.9, "title": "B"}]
    bm25 = [{"doc_id": "b", "score": -1.0, "title": "B"}, {"doc_id": "c", "score": -3.0, "title": "C"}]
    merged = merge_scores(dense, bm25, top_k=3)
    ids = [m["doc_id"] for m in merged]
    assert ids[0] == "b"          # 双路都命中的优先
    assert set(ids) == {"a", "b", "c"}


def test_merge_scores_empty_side():
    dense = [{"doc_id": "a", "score": 0.2}]
    assert merge_scores(dense, [], top_k=5)[0]["doc_id"] == "a"
    assert merge_scores([], [], top_k=5) == []


def test_chunker_limits_and_overlaps():
    from deployfix.rag.chunker import chunk_text

    text = "字" * 1200
    chunks = chunk_text(text, size=500, overlap=50)
    assert len(chunks) == 3
    assert all(len(c) <= 500 for c in chunks)
    assert chunks[1][:10] == chunks[0][-50:-40]   # 重叠窗口衔接


def test_chunker_short_text():
    from deployfix.rag.chunker import chunk_text

    assert chunk_text("短文本") == ["短文本"]


# ── v0.8.13 索引/嵌入审计回归 ─────────────────────────────────────────────
def test_bm25_trigram_cjk_substring_matches(tmp_path):
    """trigram 分词：中文子串可命中（unicode61 把整块 CJK 当一个 token → 中文查询失效）。"""
    idx = BM25Index(tmp_path / "t.db")
    idx.add("d1", "中文案例", "u", "端口冲突修复：Docker 8080 已被占用，更换端口后恢复")
    hits = idx.search("端口冲突", top_k=5)
    assert hits and hits[0]["doc_id"] == "d1"
    assert idx.search("占", top_k=3) == []        # <3 字词在 trigram 下丢弃（不抛异常）


def test_bm25_legacy_unicode61_migrates_to_trigram(tmp_path):
    """旧库自动迁移：unicode61 → trigram 重建并保留全部行（kb_chunks 原文支撑，无数据丢失）。"""
    import sqlite3

    db = tmp_path / "legacy.db"
    conn = sqlite3.connect(db)
    conn.execute("CREATE VIRTUAL TABLE kb_fts USING fts5(text, title, url, doc_id, tokenize='unicode61')")
    conn.execute("CREATE TABLE kb_chunks (doc_id TEXT PRIMARY KEY, text TEXT)")
    conn.execute("INSERT INTO kb_fts (text, title, url, doc_id) VALUES (?,?,?,?)",
                 ("端口冲突修复方案：8080 已被占用", "t", "u1", "d1"))
    conn.executemany("INSERT INTO kb_chunks VALUES (?,?)", [("d1", "端口冲突修复方案：8080 已被占用")])
    conn.commit()
    conn.close()

    idx = BM25Index(db)
    row = idx.conn.execute("SELECT sql FROM sqlite_master WHERE name='kb_fts'").fetchone()
    assert "trigram" in (row[0] or "")
    hits = idx.search("冲突修复", top_k=5)          # unicode61 时代整块 token 命中不了
    assert hits and hits[0]["doc_id"] == "d1"
    assert idx.search("资源占用", top_k=3) == []     # 无关文本不匹配


def test_embedder_doc_query_modes():
    """非对称模型（bge 类）文档/查询分离：embed_docs→embed、embed→query_embed。"""
    from deployfix.rag.store import Embedder

    emb = Embedder({"model": "m"})
    calls: list = []

    class FakeModel:
        def embed(self, texts):
            calls.append(("embed", list(texts)))
            return [[0.1] for _ in texts]

        def query_embed(self, texts):
            calls.append(("query_embed", list(texts)))
            return [[0.2] for _ in texts]

    emb._model = FakeModel()
    assert emb.embed(["query-text"]) == [[0.2]]
    assert emb.embed_docs(["doc-text"]) == [[0.1]]
    assert calls == [("query_embed", ["query-text"]), ("embed", ["doc-text"])]


def test_vector_store_model_mismatch_guard(tmp_path):
    """防串模型守卫：换 embedding 模型后打开旧向量库 → 明确报错（reindex 指引），
    而不是静默产出垃圾结果。"""
    from deployfix.rag.store import Embedder, VectorStore

    VectorStore(tmp_path / "vec", Embedder({"model": "model-a"}))
    try:
        VectorStore(tmp_path / "vec", Embedder({"model": "model-b"}))
        raise AssertionError("应触发模型不匹配守卫")
    except RuntimeError as exc:
        assert "reindex" in str(exc) and "model-a" in str(exc)
