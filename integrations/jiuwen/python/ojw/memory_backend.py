"""长期记忆的真实后端（N4）：把 `memory_bridge` 接到 openJiuwen LongTermMemory。

## 分工（三层，各管一段，互不越界）

| 层 | 文件 | 管什么 |
|---|---|---|
| 纪律 | `memory_bridge.py` | 超时、降级、如实报 mode —— **不认识 openjiuwen** |
| 后端 | `memory_backend.py`（本文件） | 真的调 LongTermMemory；不可用就返回 None |
| 装配 | 调用方 | 把后端塞给 bridge：`memory_bridge.install(jiuwen_recall=…)` |

这样分层的原因：bridge 的判据是「不可用时秒级降级」，backend 的判据是
「可用时真的召回」。混在一个文件里，两条判据会互相污染（一边装不上，
另一边连降级都测不了）。

## 关键约束

- **`instance()` 不可用时返回 None，不抛** —— 探测阶段抛栈没有意义；
- **`recall()` 在不可用时抛 `MemoryBackendUnavailable`，而不是返回 `[]`** ——
  这一条是踩出来的：返回空列表会被 bridge 记成 `mode=jiuwen`（「问了但没有」），
  于是「后端根本没接上」被统计成「接了但没命中」，命中率就成了假数据。
  空列表**只**在真的问过且真的没有时返回；
- **单次召回失败返回空列表** —— 后端在、但这一问挂了，对 DIAGNOSE 的影响与「没命中」相同；
- `LongTermMemory` 的构造很重（会拉 embedding 配置），所以**懒加载 + 缓存**。
"""
from __future__ import annotations

import asyncio
import inspect
import os
import threading
from typing import Any, Callable

#: 开关名（与 Go 侧 `export.GatesFrom` 同源）。
GATE_ENV = "DEPLOYFIX_JIUWEN_MEMORY"

#: 与 Go 侧同口径：只认这三个词。
TRUTHY = frozenset({"1", "true", "yes"})

#: 异步调用在独立线程里跑时的等待上限（秒）。记忆是增强，不是前置。
_ASYNC_TIMEOUT_S = 30.0

#: 默认 user / scope（openJiuwen 的默认值，显式写出来便于对账）。
DEFAULT_USER = "deployfix"
DEFAULT_SCOPE = "diagnose"

_lock = threading.Lock()
_memory: Any | None = None
_tried = False
_error: str = ""
#: 单测注入的消息构造器（None ⇒ 用 openJiuwen 的真实类型）。
_message_builder: Callable[[str], Any] | None = None
#: 常驻事件循环与它的锁（懒建；见 `_loop()`）。
_loop_obj: asyncio.AbstractEventLoop | None = None
_loop_lock = threading.Lock()


def gate_value(raw: str | None) -> bool:
    """`DEPLOYFIX_JIUWEN_MEMORY` 的取值口径（与 Go / 装配层同源）。"""
    return (raw or "").strip().lower() in TRUTHY


def last_error() -> str:
    """上一次后端构造失败的原因（空串 = 没失败过）。

    暴露它而不是吞掉：运维要能分清「开关没开」「装不上」「连不上」三种情况。
    """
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
    """拿（并缓存）一个 LongTermMemory。任何一步失败都返回 None，**不抛**。"""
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
    """后端不可用 —— 与「问过但没有」是两种状态，必须让调用方分得清。"""


class CredentialUnavailableError(RuntimeError):
    """模型配置有效，但共享凭据为空。"""


class EmbeddingUnavailableError(RuntimeError):
    """记忆后端已构造，但缺少语义 embedding 配置。"""


def recall(query: str, k: int = 5, getenv=os.environ.get) -> list[dict[str, Any]]:
    """召回 Top-K。

    后端不可用 ⇒ 抛 `MemoryBackendUnavailable`（bridge 据此记 `mode=sqlite`）；
    真的问过但没有 ⇒ 返回空列表（bridge 记 `mode=jiuwen`）。
    这两种状态混在一起，命中率就无从统计 —— 宁可抛，不许糊。
    """
    memory = instance(getenv=getenv)
    if memory is None:
        raise MemoryBackendUnavailable(last_error() or "长期记忆后端不可用")
    try:
        hits = _resolve(memory.search_user_mem(
            query, k, user_id=DEFAULT_USER, scope_id=DEFAULT_SCOPE
        ))
    except BaseException:  # noqa: BLE001 - 单次召回失败不该打死 DIAGNOSE
        return []
    return [_fold(hit) for hit in (hits or [])]


def _fold(hit: Any) -> dict[str, Any]:
    """把一条 MemResult 折成可 JSON 化的 dict（键名与案例库口径一致）。"""
    text = getattr(hit, "content", None) or getattr(hit, "text", None)
    if text is None:
        text = str(hit)
    return {
        "signature": str(getattr(hit, "query", "") or ""),
        "root_cause": str(getattr(hit, "root_cause", "") or ""),
        "fix": str(text),
        "score": float(getattr(hit, "score", 0.0) or 0.0),
        "source": "jiuwen",
    }


def remember(case: dict[str, Any], getenv=os.environ.get) -> bool:
    """沉淀一条案例。返回是否**真的**写进去了（false 由 bridge 回落 SQLite）。

    openJiuwen 的写入入口是 `add_messages`（要 BaseMessage 列表 + AgentMemoryConfig），
    比「塞一个 dict」重得多；这里只在后端就绪时尝试，失败一律返回 False ——
    绝不假装写成功（那条记忆下次会话召不回来，却让人以为沉淀过了）。
    """
    memory = instance(getenv=getenv)
    if memory is None:
        return False
    try:
        message, agent_config = _build_message(_case_text(case))
        _resolve(memory.add_messages(
            [message], agent_config, user_id=DEFAULT_USER,
            scope_id=DEFAULT_SCOPE, gen_mem=True
        ))
    except BaseException:  # noqa: BLE001 - 写入是尽力而为
        return False
    return True




# ── 异步适配（2026-11-29 实测）：LongTermMemory 的两个入口都是 coroutine ──────
#
# 这一层是踩出来的。同步调用拿到的是 coroutine 对象而不是结果：
#   · `list(coroutine or [])` 抛 TypeError ⇒ 被吞掉 ⇒ 召回永远为空；
#   · `remember` 不检查返回值，未 await 也返回 True ⇒ **假绿**（声称写成功但没写）。
# 所以这里必须真的把 coroutine 跑完，跑不完就如实失败。
#
# 为什么不是无脑 asyncio.run：调用方可能已经在事件循环里（FastAPI/uvicorn 场景），
# `asyncio.run` 会直接抛「event loop is already running」。
def _loop() -> asyncio.AbstractEventLoop:
    """进程级**常驻**事件循环（后台线程里跑）。

    为什么不能每次 `asyncio.run`：openJiuwen 的 HTTP 客户端、chroma 客户端、
    sqlalchemy 引擎都是**绑在创建它们那个 loop 上**的。第一次调用建好连接，
    `asyncio.run` 一返回 loop 就关了，第二次调用立刻：

      · `RuntimeError: Event loop is closed`（LLM 请求），
      · `No embedding model available`（scope 缓存跨 loop 失效）。

    实测（2026-11-30）：三条案例里第二条 `remember` 直接 0.0s 失败，
    第三问的召回全落到 sqlite —— 看着像「记忆不好用」，其实是循环被关掉了。
    常驻一个 loop，所有调用都在同一个 loop 里排队，连接才能复用。
    """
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
    """把 coroutine 在**常驻 loop** 里跑完；不是 coroutine 就原样返回。"""
    if not inspect.iscoroutine(value):
        return value
    try:
        running = asyncio.get_running_loop()
    except RuntimeError:
        running = None
    if running is not None:
        # 已经在某个 loop 里：不能再往常驻 loop 上排（会死等），
        # 也不能嵌套 asyncio.run。退到独立线程跑一个新 loop —— 这条路上
        # 连接复用拿不到，但至少不会把调用方卡死。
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
    return future.result(_ASYNC_TIMEOUT_S)

def _build_message(text: str) -> tuple[Any, Any]:
    """造 openJiuwen 的 (UserMessage, AgentMemoryConfig)。

    单独抽出来是为了让「异步契约」能在**没有 openjiuwen 的机器上**也验到：
    测试注入一个假构造器，就能测「coroutine 有没有被 await 完」这件事本身。
    """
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


# ── 真实后端配置（2026-11-30 真机接通）────────────────────────────────────
#
# 只构造 LongTermMemory() 是不够的：它没有 LLM、没有 kv/vector/db 存储、没有
# embedding，`add_messages` 会直接抛 `LLM is not initialized`，`search_user_mem`
# 抛 `Failed to get scope LLM`。表现就是「后端在，但永远写不进也召不回」。
#
# 下面这套配置是照着 openjiuwen 0.1.21 的 examples 逐项对出来的：
#   · kv     = InMemoryKVStore（进程内，够用且不落盘）
#   · vector = chroma（内置后端，需要 `chromadb`；没装就如实不可用）
#   · db     = sqlite via aiosqlite（记忆原文与会话历史）
#   · embed  = APIEmbedding + EmbeddingConfig。
#
# ⚠ embedding 的 `base_url` 必须是**完整端点**（`.../v1/embeddings`），
# 传 `.../v1` 会 404 —— 这个坑 APIEmbedding 不校验，只在请求时炸。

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
    """把 LLM / 存储 / embedding 都接到一个裸 LongTermMemory 上。

    任何一环缺失就抛 —— 由 `instance()` 兜住并记进 `last_error()`。
    绝不「接了一半就当可用」：那会让 `remember` 返回 True 而实际什么也没写。
    返回最终生效的模型与 embedding 配置，供状态页区分「后端未接上」和
    「记忆已启用、但未配置语义 embedding」。
    """
    import pathlib

    from openjiuwen.core.foundation.llm.schema.config import (  # type: ignore
        ModelClientConfig, ModelRequestConfig)
    from openjiuwen.core.foundation.store.base_embedding import EmbeddingConfig  # type: ignore
    from openjiuwen.core.foundation.store.kv.in_memory_kv_store import InMemoryKVStore  # type: ignore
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
        kv_store=InMemoryKVStore(), vector_store=vector,
        db_store=DefaultDbStore(engine), embedding_model=embedding))
    request_cfg = ModelRequestConfig(model=model, temperature=0.2)
    client_cfg = ModelClientConfig(client_provider=provider, api_key=api_key,
                                   api_base=base, verify_ssl=True)
    embedding_cfg = EmbeddingConfig(model_name=embed_model, base_url=embed_base,
                                    api_key=embedding_credential)
    memory.set_config(MemoryEngineConfig(default_model_cfg=request_cfg,
                                         default_model_client_cfg=client_cfg))

    # ⚠ scope 配置也必须设：`_get_scope_embedding_model()` 只从**scope 的**
    # `embedding_cfg` 取向量模型，取不到就打 `No embedding model available`，
    # 然后召回永远 0 条 —— 而 `register_store(embedding_model=...)` 只是兜底，
    # 在这个版本里并不生效（实测 2026-11-30）。
    from openjiuwen.core.memory import MemoryScopeConfig  # type: ignore

    _resolve(memory.set_scope_config(DEFAULT_SCOPE, MemoryScopeConfig(
        model_cfg=request_cfg, model_client_cfg=client_cfg,
        embedding_cfg=embedding_cfg)))
    return {
        "api_base": base, "model": model,
        "embed_base": embed_base, "embed_model": embed_model,
    }
