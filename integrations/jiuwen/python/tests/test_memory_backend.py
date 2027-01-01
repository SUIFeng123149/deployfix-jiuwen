from __future__ import annotations

import asyncio
import sys
import threading
import time
import types

import pytest

from ojw import memory_backend


@pytest.fixture(autouse=True)
def _clean():
    memory_backend.reset()
    yield
    memory_backend.reset()


def test_gate_off_means_no_backend(monkeypatch):
    monkeypatch.setenv(memory_backend.GATE_ENV, "0")
    assert memory_backend.gate_value("0") is False
    assert memory_backend.instance() is None
    assert "未打开" in memory_backend.last_error()


def test_gate_reads_same_truthy_set_as_go(monkeypatch):
    for raw, want in [("1", True), ("true", True), ("YES", True),
                      ("0", False), ("off", False), ("", False), (None, False)]:
        assert memory_backend.gate_value(raw) is want, raw


def test_memory_uses_the_active_deployfix_model(monkeypatch, tmp_path):
    seen = {}

    class Memory:
        async def register_store(self, **kwargs):
            seen["store"] = kwargs

        async def set_scope_config(self, scope, config):
            seen["scope"] = (scope, config)

        def set_config(self, config):
            seen["config"] = config

    class Embedded:
        def __init__(self, **kwargs):
            self.kwargs = kwargs

    class Engine:
        def __init__(self, **kwargs):
            self.kwargs = kwargs

    class Vector:
        pass

    class DbStore:
        def __init__(self, engine):
            self.engine = engine

    modules = {
        "openjiuwen.core.foundation.llm.schema.config": {
            "ModelClientConfig": Embedded,
            "ModelRequestConfig": Embedded,
        },
        "openjiuwen.core.foundation.store.base_embedding": {
            "EmbeddingConfig": Embedded,
        },
        "openjiuwen.core.foundation.store.kv.db_based_kv_store": {
            "DbBasedKVStore": DbStore,   # same shape as DefaultDbStore(engine)
        },
        "openjiuwen.core.foundation.store": {
            "create_vector_store": lambda *args, **kwargs: Vector(),
        },
        "openjiuwen.core.foundation.store.db.default_db_store": {
            "DefaultDbStore": DbStore,
        },
        "openjiuwen.core.memory": {
            "MemoryEngineConfig": Engine,
            "MemoryScopeConfig": Engine,
        },
        "openjiuwen.core.retrieval.embedding.api_embedding": {
            "APIEmbedding": Embedded,
        },
        "sqlalchemy.ext.asyncio": {
            "create_async_engine": lambda url: url,
        },
        "ojw.agents.assembly": {
            "resolve_model_settings": lambda getenv=None: {
                "api_base": "https://api.mistral.ai/v1",
                "model": "deepseek-chat",
                "provider": "OpenAI",
                "api_key": "secret",
            },
        },
    }
    for name, attrs in modules.items():
        monkeypatch.setitem(sys.modules, name, types.SimpleNamespace(**attrs))

    def resolve(value):
        if not hasattr(value, "__await__"):
            return value
        try:
            loop = asyncio.get_running_loop()
        except RuntimeError:
            return asyncio.run(value)
        box = {}

        def run():
            box["value"] = asyncio.run(value)

        thread = threading.Thread(target=run)
        thread.start()
        thread.join()
        return box["value"]

    monkeypatch.setattr(memory_backend, "_resolve", resolve)
    monkeypatch.setattr(memory_backend, "_storage_dir", lambda: str(tmp_path))

    memory_backend._configure(Memory(), getenv={
        "DEPLOYFIX_API_KEY": "secret",
    }.get)

    request = seen["config"].kwargs["default_model_cfg"].kwargs
    client = seen["config"].kwargs["default_model_client_cfg"].kwargs
    assert request["model"] == "deepseek-chat"
    assert client["api_base"] == "https://api.mistral.ai/v1"
    assert seen["store"]["embedding_model"].kwargs["config"].kwargs["base_url"] == (
        memory_backend.DEFAULT_EMBED_BASE)
    assert isinstance(seen["store"]["kv_store"], DbStore), (
        "memory backend must persist its KV index (DbBasedKVStore), got "
        + type(seen["store"]["kv_store"]).__name__)


def test_unavailable_backend_raises_so_degrade_is_visible(monkeypatch):
    monkeypatch.setenv(memory_backend.GATE_ENV, "1")
    monkeypatch.setattr(memory_backend, "instance", lambda getenv=None: None)
    with pytest.raises(memory_backend.MemoryBackendUnavailable):
        memory_backend.recall("boom")
    assert memory_backend.remember({"signature": "x"}) is False


def test_instance_is_cached_and_reset(monkeypatch):
    monkeypatch.setenv(memory_backend.GATE_ENV, "1")
    sentinel = object()
    calls: list[int] = []

    class FakeLongTermMemory:
        def __init__(self):
            calls.append(1)

    monkeypatch.setattr(memory_backend, "_tried", False)
    monkeypatch.setattr(memory_backend, "_memory", sentinel)
    assert memory_backend.instance() is sentinel
    assert calls == []

    memory_backend.reset()
    monkeypatch.setattr(memory_backend, "_tried", True)  # 模拟「尝试过、不可用」
    assert memory_backend.instance() is None


def test_recall_failure_returns_empty_not_fake(monkeypatch):

    class BrokenMemory:
        def search_user_mem(self, *a, **k):
            raise RuntimeError("vector store down")

    monkeypatch.setattr(memory_backend, "instance", lambda getenv=None: BrokenMemory())
    assert memory_backend.recall("anything") == []


def test_recall_folds_results_into_dicts(monkeypatch):
    class Hit:
        def __init__(self, content, score):
            self.content = content
            self.score = score

    class Memory:
        def search_user_mem(self, query, num, user_id=None, scope_id=None):
            assert num == 3
            return [Hit("起 mysql 容器", 0.9)]

    monkeypatch.setattr(memory_backend, "instance", lambda getenv=None: Memory())
    hits = memory_backend.recall("ECONNREFUSED", k=3)
    assert len(hits) == 1
    assert hits[0]["fix"] == "起 mysql 容器"
    assert hits[0]["source"] == "jiuwen"


def test_remember_returns_false_when_backend_missing(monkeypatch):
    monkeypatch.setattr(memory_backend, "instance", lambda getenv=None: None)
    assert memory_backend.remember({"signature": "s", "fix": "f"}) is False


def test_recall_reads_openjiuwen_mem_info_content(monkeypatch):
    class MemInfo:
        mem_id = "mem-1"
        content = "错误特征：ECONNREFUSED；根因：mysql 容器没起；修复：起 mysql 容器"
        type = "episodic"
        timestamp = None

    class MemResult:
        mem_info = MemInfo()
        score = 0.91

    class Memory:
        def search_user_mem(self, query, num, user_id=None, scope_id=None):
            return [MemResult()]

    memory_backend.reset()
    monkeypatch.setattr(memory_backend, "instance", lambda getenv=None: Memory())
    hits = memory_backend.recall("ECONNREFUSED", k=3)

    assert len(hits) == 1
    assert hits[0]["source"] == "jiuwen"
    assert "起 mysql 容器" in hits[0]["fix"]
    assert hits[0]["fix"] != ""
    assert hits[0]["score"] == pytest.approx(0.91)


def test_fold_prefers_mem_info_content_over_outer_text(monkeypatch):
    class MemInfo:
        mem_id = "mem-2"
        content = "正文在 mem_info 里"
        query = ""

    class MemResult:
        mem_info = MemInfo()
        content = "顶层旧字段"
        score = 0.5

    hit = memory_backend._fold(MemResult())
    assert hit["fix"] == "正文在 mem_info 里"
    assert hit["signature"] == "mem-2"


def test_fold_still_supports_plain_hit_objects(monkeypatch):
    class Hit:
        content = "起容器"
        score = 0.8

    hit = memory_backend._fold(Hit())
    assert hit["fix"] == "起容器"
    assert hit["source"] == "jiuwen"


def test_case_text_is_natural_language_not_json():
    text = memory_backend._case_text({"signature": "ECONNREFUSED", "root_cause": "端口没起来",
                                      "fix": "起容器"})
    assert "ECONNREFUSED" in text and "起容器" in text
    assert "{" not in text and "}" not in text


# ── 端到端：后端挂了，bridge 必须秒级降级（N4-b 的真接版本） ────────────────
def test_bridge_degrades_when_backend_is_down(monkeypatch):
    from ojw import memory_bridge

    memory_backend.reset()
    monkeypatch.setenv(memory_backend.GATE_ENV, "1")
    monkeypatch.setattr(memory_backend, "instance", lambda getenv=None: None)

    memory_bridge.install(
        jiuwen_recall=memory_backend.recall,
        sqlite_recall=lambda sig, k: [{"signature": sig, "fix": "本机案例"}],
    )
    started = time.monotonic()
    hits = memory_bridge.recall("port is already allocated", k=3)
    elapsed = time.monotonic() - started

    assert elapsed < 2.0, f"降级太慢：{elapsed:.2f}s"
    assert memory_bridge.last_mode() == "sqlite"
    assert hits and hits[0]["fix"] == "本机案例"

def test_remember_never_lies_when_backend_is_async():
    import asyncio

    class AsyncMemory:
        def __init__(self):
            self.calls = 0

        async def add_messages(self, *a, **k):
            self.calls += 1
            return None

    memory = AsyncMemory()
    memory_backend.reset()
    memory_backend.install_for_tests(memory, message_builder=lambda text: (text, object()))
    ok = memory_backend.remember({"signature": "s", "fix": "f"})
    assert ok is (memory.calls == 1), f"calls={memory.calls} ok={ok}（未 await 却说写成功）"
    assert memory.calls == 1, "后端可用时应当真的写入一次"


def test_recall_awaits_async_search():
    class AsyncMemory:
        async def search_user_mem(self, query, num, user_id=None, scope_id=None):
            class Hit:
                content = "起容器"
                score = 0.8
            return [Hit()]

    memory_backend.reset()
    memory_backend.install_for_tests(AsyncMemory())
    hits = memory_backend.recall("ECONNREFUSED", k=3)
    assert len(hits) == 1 and hits[0]["fix"] == "起容器"
