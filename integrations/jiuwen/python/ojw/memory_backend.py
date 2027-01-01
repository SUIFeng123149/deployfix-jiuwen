from __future__ import annotations

import asyncio
import concurrent.futures
import inspect
import os
import threading
from typing import Any, Callable

#: 开关名（与 Go 侧 `export.GatesFrom` 同源）。
GATE_ENV = "DEPLOYFIX_JIUWEN_MEMORY"

TRUTHY = frozenset({"1", "true", "yes"})

_ASYNC_TIMEOUT_S = 120.0

#: 默认 user / scope（openJiuwen 的默认值，显式写出来便于对账）。
DEFAULT_USER = "deployfix"
DEFAULT_SCOPE = "diagnose"

_lock = threading.Lock()
_memory: Any | None = None
_tried = False
_error: str = ""
_message_builder: Callable[[str], Any] | None = None
_loop_obj: asyncio.AbstractEventLoop | None = None
_loop_lock = threading.Lock()


def gate_value(raw: str | None) -> bool:
    return (raw or "").strip().lower() in TRUTHY


def last_error() -> str:
    return _error


def reset() -> None:
    """丢掉缓存的实例（单测与「换配置重连」用）。"""
    global _memory, _tried, _error
    with _lock:
        _memory, _tried, _error = None, False, ""


def available(getenv=os.environ.get) -> bool:
    """后端是否真的可用（开关开 + 能构造出 LongTermMemory）。"""
    return instance(getenv=getenv) is not None


def active() -> bool:
    """返回是否已构造后端；不触发重连或网络请求。"""
    return _memory is not None


def instance(getenv=os.environ.get) -> Any | None:
    global _memory, _tried, _error
    with _lock:
        if _memory is not None:
            return _memory
        if _tried:
            return None
        _tried = True
        if not gate_value(getenv(GATE_ENV)):
            _error = f"{GATE_ENV} 未打开"
            return None
        try:
            from openjiuwen.core.memory import LongTermMemory  # type: ignore
        except BaseException as exc:  # noqa: BLE001 - 探测不许抛
            _error = f"openjiuwen 不可导入：{exc}"
            return None
        try:
            memory = LongTermMemory()
        except BaseException as exc:  # noqa: BLE001 - 构造失败也按不可用处理
            _error = f"LongTermMemory 构造失败：{exc}"
            return None
        try:
            _configure(memory, getenv)
        except CredentialUnavailableError:
            # 每次探测重读凭据，设置页保存后无需重启。
            _tried = False
            _error = "记忆后端已配置，但尚未填写模型凭据"
            return None
        except EmbeddingUnavailableError as exc:
            _tried = False
            _error = str(exc)
            return None
        except BaseException as exc:  # noqa: BLE001 - 接一半就不可用，照实记下
            _error = f"LongTermMemory 配置失败：{exc}"
            return None
        _memory = memory
        _error = ""
        return _memory


class MemoryBackendUnavailable(RuntimeError):
    pass


class CredentialUnavailableError(RuntimeError):
    """模型配置有效，但共享凭据为空。"""


class EmbeddingUnavailableError(RuntimeError):
    """记忆后端已构造，但缺少语义 embedding 配置。"""


def recall(query: str, k: int = 5, getenv=os.environ.get) -> list[dict[str, Any]]:
    memory = instance(getenv=getenv)
    if memory is None:
        raise MemoryBackendUnavailable(last_error() or "长期记忆后端不可用")
    try:
        hits = _resolve(memory.search_user_mem(
            query, k, user_id=DEFAULT_USER, scope_id=DEFAULT_SCOPE
        ))
        folded = _resolve(_fold_async(hits))
        return folded if isinstance(folded, list) else []
    except BaseException:  # noqa: BLE001 - 单次召回失败不该打死 DIAGNOSE
        return []


async def _fold_async(hits: Any) -> list[dict[str, Any]]:
    return [_fold(hit) for hit in (hits or [])]


def _fold(hit: Any) -> dict[str, Any]:
    info = getattr(hit, "mem_info", None)
    text = (
        getattr(info, "content", None)
        or getattr(hit, "content", None)
        or getattr(hit, "text", None)
    )
    if text is None:
        text = str(hit)
    signature = (
        getattr(hit, "query", None)
        or getattr(info, "query", None)
        or getattr(info, "mem_id", None)
        or ""
    )
    root_cause = (
        getattr(hit, "root_cause", None)
        or getattr(info, "root_cause", None)
        or ""
    )
    try:
        score = float(getattr(hit, "score", 0.0) or 0.0)
    except (TypeError, ValueError):
        score = 0.0
    return {
        "signature": str(signature or ""),
        "root_cause": str(root_cause or ""),
        "fix": str(text),
        "score": score,
        "source": "jiuwen",
    }


def remember(case: dict[str, Any], getenv=os.environ.get) -> bool:
    memory = instance(getenv=getenv)
    if memory is None:
        return False
    try:
        message, agent_config = _build_message(_case_text(case))
        result = _resolve(memory.add_messages(
            [message], agent_config, user_id=DEFAULT_USER,
            scope_id=DEFAULT_SCOPE, gen_mem=True
        ))
        # add_messages returns an awaitable; _resolve normally runs it to
        # completion. An un-awaited coroutine/future is never proof of a write.
        if inspect.isawaitable(result) or inspect.iscoroutine(result):
            close = getattr(result, "close", None)
            if close is not None:
                close()
            return False
        # Explicit False is the SDK's own failure signal (some versions
        # return it when the memory stage was skipped).
        if result is False:
            return False
        return True
    except BaseException:  # noqa: BLE001 - 写入是尽力而为
        return False


def _loop() -> asyncio.AbstractEventLoop:
    global _loop_obj, _loop_lock
    with _loop_lock:
        if _loop_obj is None or _loop_obj.is_closed():
            loop = asyncio.new_event_loop()
            thread = threading.Thread(target=loop.run_forever, daemon=True,
                                      name="ojw-memory-loop")
            thread.start()
            _loop_obj = loop
        return _loop_obj


def _resolve(value: Any) -> Any:
    if not inspect.iscoroutine(value):
        return value
    try:
        running = asyncio.get_running_loop()
    except RuntimeError:
        running = None
    if running is not None:
        box: dict[str, Any] = {}

        def target() -> None:
            try:
                box["value"] = asyncio.run(value)
            except BaseException as exc:  # noqa: BLE001
                box["error"] = exc

        worker = threading.Thread(target=target, daemon=True)
        worker.start()
        worker.join(_ASYNC_TIMEOUT_S)
        if worker.is_alive():
            raise TimeoutError(f"异步调用超过 {_ASYNC_TIMEOUT_S}s 未返回")
        if "error" in box:
            raise box["error"]
        return box.get("value")
    future = asyncio.run_coroutine_threadsafe(value, _loop())
    try:
        return future.result(_ASYNC_TIMEOUT_S)
    except concurrent.futures.TimeoutError as exc:
        future.cancel()
        raise TimeoutError(f"异步调用超过 {_ASYNC_TIMEOUT_S}s 未返回") from exc

def _build_message(text: str) -> tuple[Any, Any]:
    builder = _message_builder
    if builder is not None:
        return builder(text)
    from openjiuwen.core.memory import AgentMemoryConfig  # type: ignore
    from openjiuwen.core.foundation.llm.schema.message import UserMessage  # type: ignore

    return UserMessage(content=text), AgentMemoryConfig()


def install_for_tests(memory: Any, message_builder: Callable[[str], Any] | None = None) -> None:
    """单测用：直接塞一个后端实例（绕过开关与构造），可选塞一个消息构造器。"""
    global _memory, _tried, _error, _message_builder
    with _lock:
        _memory, _tried, _error = memory, True, ""
        _message_builder = message_builder


def _case_text(case: dict[str, Any]) -> str:
    """把一条案例折成一段可被记忆层理解的自然语言（不要 JSON 糊上去）。"""
    signature = str(case.get("signature", "")).strip()
    root_cause = str(case.get("root_cause", "")).strip()
    fix = str(case.get("fix", "")).strip()
    parts = []
    if signature:
        parts.append(f"错误特征：{signature}")
    if root_cause:
        parts.append(f"根因：{root_cause}")
    if fix:
        parts.append(f"修复：{fix}")
    return "；".join(parts) or "（空案例）"


#: embedding 的默认端点（与 LLM 的 base_url 不同：这里要带 /embeddings）。
DEFAULT_EMBED_BASE = "https://api.mistral.ai/v1/embeddings"
#: embedding 模型名。
DEFAULT_EMBED_MODEL = "mistral-embed"


def _storage_dir() -> str:
    """记忆的落盘目录（chroma + sqlite 都放这儿）。"""
    root = os.environ.get("DEPLOYFIX_HOME") or os.path.join(os.path.expanduser("~"), ".deployfix")
    path = os.path.join(root, "jiuwen-memory")
    os.makedirs(path, exist_ok=True)
    return path


def _configure(memory: Any, getenv=os.environ.get) -> dict[str, str]:
    import pathlib

    from openjiuwen.core.foundation.llm.schema.config import (  # type: ignore
        ModelClientConfig, ModelRequestConfig)
    from openjiuwen.core.foundation.store.base_embedding import EmbeddingConfig  # type: ignore
    from openjiuwen.core.foundation.store.kv.db_based_kv_store import DbBasedKVStore  # type: ignore
    from openjiuwen.core.memory import MemoryEngineConfig  # type: ignore
    from openjiuwen.core.retrieval.embedding.api_embedding import APIEmbedding  # type: ignore

    base = getenv("DEPLOYFIX_JIUWEN_API_BASE") or ""
    model = getenv("DEPLOYFIX_JIUWEN_MODEL") or ""
    provider = getenv("DEPLOYFIX_JIUWEN_MODEL_PROVIDER") or ""
    api_key = (getenv("DEPLOYFIX_API_KEY") or
               getenv("DEPLOYFIX_JIUWEN_API_KEY") or "")
    if not (api_key and base and model):
        from ojw.agents.assembly import resolve_model_settings

        active = resolve_model_settings(getenv=lambda key: "")
        api_key = api_key or active["api_key"]
        base = base or active["api_base"]
        model = model or active["model"]
        provider = provider or active["provider"]
    if not api_key:
        raise CredentialUnavailableError
    provider = provider or "OpenAI"
    embed_base = getenv("DEPLOYFIX_JIUWEN_EMBED_BASE") or ""
    embed_model = getenv("DEPLOYFIX_JIUWEN_EMBED_MODEL") or DEFAULT_EMBED_MODEL
    embedding_credential = getenv("DEPLOYFIX_JIUWEN_EMBED_API_KEY") or api_key
    if not embed_base:
        from urllib.parse import urlparse

        # 只有当前 API 本身属于 Mistral 时，才把同一凭据用于默认 embedding。
        if (urlparse(base).hostname or "").lower() == "api.mistral.ai":
            embed_base = DEFAULT_EMBED_BASE
        else:
            raise EmbeddingUnavailableError(
                "记忆语料存储已就绪；尚未配置兼容的 embedding 服务。"
                "请设置 DEPLOYFIX_JIUWEN_EMBED_BASE（完整的 /embeddings 端点）"
                "与 DEPLOYFIX_JIUWEN_EMBED_MODEL。"
            )

    from openjiuwen.core.foundation.store import create_vector_store  # type: ignore
    from openjiuwen.core.foundation.store.db.default_db_store import DefaultDbStore  # type: ignore
    from sqlalchemy.ext.asyncio import create_async_engine  # type: ignore

    home = pathlib.Path(_storage_dir())
    vector = create_vector_store("chroma", persist_directory=str(home / "chroma"))
    if vector is None:
        raise RuntimeError("chroma 向量库建不起来（是否没装 chromadb？）")
    engine = create_async_engine(
        "sqlite+aiosqlite:///" + str(home / "memory.db").replace("\\", "/"))
    embedding = APIEmbedding(config=EmbeddingConfig(
        model_name=embed_model, base_url=embed_base, api_key=embedding_credential))

    _resolve(memory.register_store(
        kv_store=DbBasedKVStore(engine), vector_store=vector,
        db_store=DefaultDbStore(engine), embedding_model=embedding))
    request_cfg = ModelRequestConfig(model=model, temperature=0.2)
    client_cfg = ModelClientConfig(client_provider=provider, api_key=api_key,
                                   api_base=base, verify_ssl=True)
    embedding_cfg = EmbeddingConfig(model_name=embed_model, base_url=embed_base,
                                    api_key=embedding_credential)
    memory.set_config(MemoryEngineConfig(default_model_cfg=request_cfg,
                                         default_model_client_cfg=client_cfg))

    from openjiuwen.core.memory import MemoryScopeConfig  # type: ignore

    _resolve(memory.set_scope_config(DEFAULT_SCOPE, MemoryScopeConfig(
        model_cfg=request_cfg, model_client_cfg=client_cfg,
        embedding_cfg=embedding_cfg)))
    return {
        "api_base": base, "model": model,
        "embed_base": embed_base, "embed_model": embed_model,
    }
