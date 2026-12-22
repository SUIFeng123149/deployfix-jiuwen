"""知识库检索模式（v0.13.1）：默认纯 BM25、向量检索为可选依赖。

为什么要有这些测试：v0.13.1 把 chromadb + fastembed（约 55MB，含 onnxruntime）从**必需依赖**
降级为可选 extras（客户端一键安装的减重前提）。必须钉住三件事：
① 默认模式下重依赖**根本不被导入**；② 没有依赖也能真的检索到东西（不是"降级即残废"）；
③ 用户显式开启向量却缺依赖时，给出**可复制**的安装指引，而不是崩或静默。
"""

from __future__ import annotations

import sys

import pytest

from deployfix.kb.models import KBDoc
from deployfix.kb.search import KnowledgeBase
from deployfix.rag.store import VectorDepsMissing

_HEAVY = ("chromadb", "fastembed", "onnxruntime", "tokenizers")


@pytest.fixture(autouse=True)
def _cheap_capability_probes(monkeypatch):
    """能力表测试只关心 `kb` 段：把昂贵的真实探测换掉，避免每条测试等 ~5s。

    换掉的是**探测实现**（collect_env / 子进程 runner / ollama / 工具链解析），
    被测代码路径（`_kb()` 的模式判定与缓存逻辑）保持原样。
    """
    import deployfix.capabilities as caps_mod
    from deployfix.env.fingerprint import EnvFingerprint

    monkeypatch.setattr(caps_mod, "collect_env", lambda: EnvFingerprint())
    monkeypatch.setattr(caps_mod, "_run", lambda argv, timeout=8: (127, ""))
    monkeypatch.setattr(caps_mod, "_probe_ollama", lambda *_a, **_kw: False)
    monkeypatch.setattr(caps_mod, "_toolchain_rows", lambda _cfg, _inj: {})
    yield


def _kb_cfg(tmp_path, **extra) -> dict:
    return {"kb": {"path": str(tmp_path / "kb"), **extra}}


def _doc(doc_id: str, text: str, title: str = "文档") -> KBDoc:
    return KBDoc(doc_id=doc_id, source="kb", url="https://example.invalid/doc",
                 title=title, stack="node", text=text, chunk_index=0)


# ── ① 默认 = 纯 BM25，且不导入重依赖 ───────────────────────────────────────

def test_default_mode_is_bm25_and_light(tmp_path):
    missing_before = [m for m in _HEAVY if m not in sys.modules]
    kb = KnowledgeBase(_kb_cfg(tmp_path))
    assert kb.mode == "bm25"
    assert kb.vector is None and kb.embedder is None
    assert kb.vector_enabled is False
    for mod in missing_before:               # 之前没导入的，构造后也不该被导入
        assert mod not in sys.modules, f"{mod} 不该在 bm25 模式下被导入"


def test_bm25_only_actually_retrieves(tmp_path):
    """降级不等于残废：默认模式必须能真检索到文档（FTS5 trigram 支持中文）。

    注：trigram + AND 语义要求查询词（≥3 字）在文档中**成短语出现**——这里按真实用法
    用报错原文查询（Agent 也是拿现场报错去检索）。
    """
    kb = KnowledgeBase(_kb_cfg(tmp_path))
    kb.index_docs([
        _doc("d1", "docker compose up 失败：端口 8080 已被占用", "端口冲突修复"),
        _doc("d2", "maven 构建失败：找不到符号", "Java 编译错误"),
    ])
    res = kb.search("docker compose 端口 8080 已被占用")
    assert res["hits"], "纯 BM25 模式应能命中（否则'默认可用'是假的）"
    assert res["hits"][0]["doc_id"] == "d1"
    assert res["mode"] == "bm25"             # 结果里带回模式，前端/日志可解释"为什么只有关键词命中"

    assert kb.search("maven 构建失败 找不到符号")["hits"][0]["doc_id"] == "d2"


def test_bm25_index_survives_without_vector(tmp_path):
    """bm25 模式下 reindex/drop_docs 不因"没有向量库"而炸（客户端默认路径必须干净）。"""
    kb = KnowledgeBase(_kb_cfg(tmp_path))
    kb.index_docs([_doc("d1", "端口 8080 已被占用"), _doc("d2", "找不到符号 编译失败")])
    assert kb.reindex() == 0                                  # 无向量库可重建 → 0（CLI 给提示）
    assert kb.drop_docs("https://example.invalid/%") == 2     # 删 bm25 文档照常工作
    assert kb.search("端口 8080 已被占用")["hits"] == []


# ── ② 显式开启向量：依赖在 → 正常；依赖缺 → 降级 + 指引 ─────────────────────

@pytest.mark.slow
def test_vector_mode_when_deps_present(tmp_path):
    """真开 chromadb 向量库（~11s）：进 slow 层，提交闸门仍会跑。"""
    kb = KnowledgeBase(_kb_cfg(tmp_path, vector=True))
    assert kb.mode == "vector" and kb.vector is not None
    assert kb.vector_error == ""


def test_vector_mode_degrades_when_deps_missing(tmp_path, monkeypatch):
    """模拟"用户装了默认包，却开了 [kb].vector"——必须降级并给出安装命令。"""
    import deployfix.rag.store as store

    def boom(path, embedder):
        raise VectorDepsMissing("chromadb")

    monkeypatch.setattr(store, "VectorStore", boom)
    kb = KnowledgeBase(_kb_cfg(tmp_path, vector=True))
    assert kb.mode == "bm25"                 # 自动降级，不抛给调用方
    assert kb.vector is None
    assert "deployfix[vector]" in kb.vector_error
    assert "chromadb" in kb.vector_error
    # 降级后依然能检索（bm25 路径不受影响）
    kb.index_docs([_doc("d1", "端口 8080 已被占用 冲突")])
    assert kb.search("端口 8080 已被占用")["hits"]


def test_vector_deps_missing_message_is_actionable():
    msg = str(VectorDepsMissing("chromadb"))
    assert "pip install 'deployfix[vector]'" in msg
    assert "BM25" in msg                     # 明确告知"不装也能用"


# ── ③ 能力表如实上报（引擎/客户端据此渲染） ─────────────────────────────────

def test_capabilities_report_bm25_by_default(tmp_path, monkeypatch):
    import deployfix.capabilities as caps_mod

    monkeypatch.setattr(caps_mod, "_kb_path", lambda config: tmp_path / "kb")
    caps = caps_mod.build_capabilities({"kb": {"vector": False}})
    assert caps["kb"]["mode"] == "bm25"
    assert caps["kb"]["vector"] is False
    assert caps["kb"]["vector_requested"] is False


def test_capabilities_flag_missing_vector_deps_as_actionable(tmp_path, monkeypatch):
    import deployfix.capabilities as caps_mod

    monkeypatch.setattr(caps_mod, "_kb_path", lambda config: tmp_path / "kb")
    monkeypatch.setattr(caps_mod, "_vector_deps_available", lambda: False)
    caps = caps_mod.build_capabilities({"kb": {"vector": True}})
    caps["capabilities_missing"] = caps_mod.missing_capabilities(caps)

    assert caps["kb"]["mode"] == "bm25" and caps["kb"]["vector_requested"] is True
    assert "deployfix[vector]" in caps["kb"]["vector_error"]
    item = next((m for m in caps["capabilities_missing"] if m["key"] == "kb_vector"), None)
    assert item is not None, "开了向量却没依赖 = 可行动缺口，必须出现在缺项里"
    assert "install:vector-extras" in item["actions"]


def test_capabilities_advisory_when_bm25_default(monkeypatch, tmp_path):
    import deployfix.capabilities as caps_mod

    monkeypatch.setattr(caps_mod, "_kb_path", lambda config: tmp_path / "kb")
    caps = caps_mod.build_capabilities({"kb": {"vector": False}})
    notes = caps_mod.advisory_notes(caps)
    assert any(n["key"] == "kb_vector" for n in notes)
    assert not [m for m in caps_mod.missing_capabilities(caps) if m["key"] == "kb_vector"]


def test_capabilities_tells_existing_users_how_to_restore_vector(monkeypatch, tmp_path):
    """老用户已有向量索引：提示必须是"怎么恢复"（设 [kb].vector=true），而不是"怎么安装"。"""
    import deployfix.capabilities as caps_mod

    kb_dir = tmp_path / "kb"
    (kb_dir / "chroma").mkdir(parents=True)
    monkeypatch.setattr(caps_mod, "_kb_path", lambda config: kb_dir)
    monkeypatch.setattr(caps_mod, "_vector_deps_available", lambda: True)
    caps = caps_mod.build_capabilities({"kb": {"vector": False}})
    note = next(n for n in caps_mod.advisory_notes(caps) if n["key"] == "kb_vector")
    assert "config:kb.vector" in note["actions"]
    assert "[kb].vector = true" in note["message"]


@pytest.mark.parametrize("requested, deps, indexed, expect_mode", [
    (False, True, True, "bm25"),        # 没开 → 一律 bm25
    (True, False, True, "bm25"),        # 开了但没依赖 → 降级
    (True, True, False, "bm25"),        # 有依赖但没建索引 → 降级
    (True, True, True, "vector"),       # 三件事齐了才生效
])
def test_kb_mode_truth_table(tmp_path, monkeypatch, requested, deps, indexed, expect_mode):
    import deployfix.capabilities as caps_mod

    kb_dir = tmp_path / "kb"
    if indexed:
        (kb_dir / "chroma").mkdir(parents=True)
    monkeypatch.setattr(caps_mod, "_kb_path", lambda config: kb_dir)
    monkeypatch.setattr(caps_mod, "_vector_deps_available", lambda: deps)
    caps = caps_mod.build_capabilities({"kb": {"vector": requested}})
    assert caps["kb"]["mode"] == expect_mode
