"""LLM 网关 + 提示词（`src/deployfix/llm/gateway.py` 402 行 + `llm/prompts.py` 227 行）金标的参考侧生成器。

用法（ext4 沙盒里跑，输出写回 D: 权威副本）：

  python3 testdata/golden/llm/regen.py \
      --out-dir /mnt/d/.new_project/deployfix/testdata/golden/llm

**这一域冻什么**（`llm` 也是 `internal/intake` 那两处"响亮登记的未迁移"里 `Gateway` 的真实现，
以及 `/api/v1/llm*` 那四条的底座）：

| 组（`fn`） | 对应的参考实现 | 钉住的判据 |
|---|---|---|
| `providers_from_config` | `_providers_from_config` / `ProviderConfig` | 没有 `model` 的行被丢掉、按 `priority` **稳定排序**、缺字段走默认值、`cfg=None` 走 `load_config()`、**读了几次配置**（`config_reads`） |
| `gateway_for_config` | `gateway_for_config` | 超时取自 `[llm].timeout_s`（缺省 240s）、显式 `timeout` 覆盖、非法 timeout 吞掉、**provider 链为空时回落到默认配置文件**（cfg 也空 → 再读一次配置） |
| `is_ollama` | `is_ollama_provider` | 命中四选一（`11434` / `ollama` / `localhost` / `127.0.0.1`，大小写不敏感）/ `None` 兜底 |
| `ollama_status` | `ollama_model_status` | 非 ollama provider **一次连接都不发**（`calls` 为空）、HTTP != 200 / 没有模型 / 模型没拉 / tag 匹配 / 异常兜底文案 |
| `parse_tool_calls` | `_parse_tool_calls` | `arguments` 非法 JSON → 空字典、缺 `function` / 缺 `id` 的兜底、`"{}"` 默认 |
| `chat` | `LLMGateway.chat` / `_chat_chain` / `_chat_once` | **按什么顺序试了哪条路由**（sticky `_cursor` → 代理链 → 直连）、瞬态重试与退避（`1.5s/3s`）、4xx 不重试、全失败文案 + 代理提示 + 本地模型就绪度提示、HTTP 状态码透传、`Authorization` 头 |
| `stream` | `_chat_once_stream` | SSE 逐段 `on_delta`、`data:` 前缀/`[DONE]`/坏 JSON 行的跳过、按 `index` 拼接的 `tool_calls` 分片、`usage`、**没吐字时退回非流式 / 吐过字就如实报错** |
| `prompt` | `prompts.build_context_message` | 首条用户消息的**逐字文本**（含用户指定目录端口 / compose 命令 / 环境指纹 / 本地步骤 / 依赖栈 / 续诊 / 提示 / 证据九段） |

**注入面（本域读/写的"机器"）**

| 假件 | 对应的真读写点 |
|---|---|
| 假 `httpx.Client` | 所有 HTTP 出网（chat / 流式 / Ollama 就绪度探测）—— `calls` 里逐条记 `method` / `url` / `headers` / `json` / `timeout` / `trust_env` / `stream` |
| 假 `os.environ` | `_has_proxy_env` / `_proxy_hint` / `DEPLOYFIX_API_KEY` 兜底（§10.4 第 67 条） |
| 假 `gateway.load_config` | provider 链的来源；**读了几次**进结果（§10.4 第 84 条） |
| 假 `time.sleep` | 瞬态重试的退避（1.5s/3s）—— 真 sleep 会让金标慢且不可控 |

**四条纪律**：

1. **金标里一次真连接都不许发生**（§10.4 第 55 / 66 条）：所有出网点都换成假 `httpx.Client`，
   `calls` 能看出"按什么顺序试了哪条路由、什么情况下回退"。
2. **密钥/令牌永不进金标**：`Authorization` 头里的 token 一律掩码成 `<MASKED>`（仓库铁律 6），
   provider 的 api_key 值**不进结果**（只留 `has_api_key` 布尔）；`build()` 收尾会**自查**
   （拿用例里出现过的每一个真 key 去搜序列化后的 expected.json，命中就报错）。
3. **注入成对 `finally` 还原** + `_assert_restored()` 自检器（§10.4 第 47 / 84 / 91 条）：
   本域动了 4 个模块级名字（`httpx.Client` / `os.environ` / `gateway.load_config` /
   `time.sleep`）与本文件自己的 6 个全局。`llm` 在字母序上排在 `http` / `registry` 之前
   还是之后都不重要 —— **唯一**的警报是自检器（反证脚本里有阴性对照）。
4. **报错只冻"给用户看的怎么办"那一半**（§10.2）：异常**类名**掩码成 `<EXC>`，
   消息正文逐字（`所有 LLM provider 均失败：…`、`Ollama 未运行/不可达（<EXC>: …）`）。

**Go 侧对位的包**：`internal/llm`（`llm.go` / `providers.go` / `gateway.go` / `ollama.go` /
`status.go` / `prompts.go` / `system.go`）。
"""
from __future__ import annotations

import argparse
import contextlib
import hashlib
import json
import os
import pathlib
import re
import sys
import time

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]
sys.path.insert(0, str(ROOT.parent / "python-reference"))   # `_ref`（参考实现已归档）
from _ref import ensure_on_path  # noqa: E402  （找不到会响亮回错，绝不静默）

ensure_on_path()

import httpx  # noqa: E402

from deployfix.llm import gateway as G  # noqa: E402
from deployfix.llm import prompts as P  # noqa: E402

# ── 本域的全局状态（每条例句重置；`_assert_restored()` 逐个验）────────────────
CALLS: list = []
HTTP_SCRIPT: list = []          # 当前用例脚本化的 HTTP 应答（按顺序消费，用完后复用最后一条）
ENV: dict = {}                  # 当前用例的假 environ
CONFIG: object = {}             # 当前用例的假 load_config() 返回值
CONFIG_RAISE = ""               # 假 load_config 要不要抛
CONFIG_READS = 0                # 读了几次配置（§10.4 第 84 条的口径：只数次数、不记路径）
SCRIPT_INDEX = 0
DELTAS: list = []               # 流式用例收到的文本增量

# 假件看过/放行过的全部真 key（收尾自查用）
SECRETS_SEEN: set[str] = set()

# 异常**类名**掩码表（docs §10.2）。消息正文逐字保留。
# `LLMError` 也进表：它是参考实现自己的异常类，类名属实现细节（与 `TemplateError` 同一条口径）。
_EXC_TYPES = {
    "RuntimeError": RuntimeError,
    "ValueError": ValueError,
    "TypeError": TypeError,
    "KeyError": KeyError,
    "AttributeError": AttributeError,
    "IndexError": IndexError,
    "OSError": OSError,
    "ConnectError": httpx.ConnectError,
    "ReadTimeout": httpx.ReadTimeout,
    "ConnectTimeout": httpx.ConnectTimeout,
    "ProxyError": httpx.ProxyError,
    "HTTPError": httpx.HTTPError,
    "JSONDecodeError": json.JSONDecodeError,
    "LLMError": G.LLMError,
}
_MASK_EXC_RE = re.compile(r"\b(" + "|".join(_EXC_TYPES) + r"): ")
_AUTH_RE = re.compile(r"(?i)^(bearer)\s+\S+$")

#: 环境变量里**属于密钥**的那些（值进"泄露自查"名单，绝不许出现在金标文本里）。
_KEY_ENV_NAMES = frozenset({"DEPLOYFIX_API_KEY"})


def mask_exc(text: str) -> str:
    """把 `ConnectError: boom` 掩码成 `<EXC>: boom`（消息正文逐字保留）。"""
    return _MASK_EXC_RE.sub("<EXC>: ", str(text))


def _raise_from(text: str) -> BaseException:
    name, _, message = str(text).partition(": ")
    return _EXC_TYPES.get(name, RuntimeError)(message)


def jsonable(value):
    if isinstance(value, tuple):
        return [jsonable(item) for item in value]
    if isinstance(value, pathlib.PurePath):
        return str(value)
    if isinstance(value, dict):
        return {str(key): jsonable(item) for key, item in value.items()}
    if isinstance(value, list):
        return [jsonable(item) for item in value]
    return value


def mask_secret(text: str) -> str:
    """`Authorization: Bearer <token>` 里的 token 一律掩码（铁律 6：密钥永不落盘）。"""
    masked = _AUTH_RE.sub(r"\1 <MASKED>", str(text))
    for secret in SECRETS_SEEN:
        if secret and secret in masked:
            masked = masked.replace(secret, "<MASKED>")
    return masked


def mask_headers(headers: dict) -> dict:
    return {str(key): mask_secret(value) for key, value in headers.items()}


# ── 假 httpx.Client ──────────────────────────────────────────────────────────


class _FakeResponse:
    def __init__(self, entry: dict) -> None:
        self._entry = dict(entry)
        self.status_code = int(entry.get("status", 200))
        self._json = entry.get("json")
        self._text = entry.get("text")
        self._lines = [str(item) for item in entry.get("lines") or []]

    @property
    def text(self) -> str:
        if self._text is not None:
            return str(self._text)
        return json.dumps(self._json, ensure_ascii=False)

    def json(self):
        if self._json is None:
            raise json.JSONDecodeError("Expecting value", "", 0)
        return json.loads(json.dumps(self._json))

    def read(self) -> bytes:
        return self.text.encode("utf-8")

    def iter_lines(self):
        yield from self._lines
        raise_from = self._entry.get("lines_raise")
        if raise_from:
            raise _raise_from(str(raise_from))


class _FakeStreamCtx:
    def __init__(self, response: _FakeResponse) -> None:
        self._response = response

    def __enter__(self) -> _FakeResponse:
        return self._response

    def __exit__(self, *exc) -> bool:
        return False


def _next_entry() -> dict:
    """取下一条脚本化应答（用完后**复用最后一条** —— `calls` 已经把次数冻住了）。"""
    global SCRIPT_INDEX
    if not HTTP_SCRIPT:
        raise RuntimeError("HTTP 脚本为空（用例没写 http 段）")
    entry = HTTP_SCRIPT[min(SCRIPT_INDEX, len(HTTP_SCRIPT) - 1)]
    SCRIPT_INDEX += 1
    if isinstance(entry, dict) and entry.get("raise"):
        raise _raise_from(str(entry["raise"]))
    return entry


def _record(method: str, url: str, *, headers=None, body=None, timeout=None,
            trust_env: bool, stream: bool) -> None:
    item: dict = {"method": method, "url": str(url), "stream": bool(stream),
                  "trust_env": bool(trust_env)}
    if headers is not None:
        item["headers"] = mask_headers(headers)
    if body is not None:
        item["json"] = jsonable(dict(body))
    if timeout is not None:
        item["timeout"] = {"total": float(timeout.read), "connect": float(timeout.connect)}
    CALLS.append({"http": item})


class _FakeClient:
    """假 `httpx.Client`：**一次真连接都不发**，把每次交换逐字记进 `calls`。

    记的是"发出去的那一份"（method / url / headers / json / timeout / trust_env / stream）——
    于是"直连回退时 `trust_env` 翻转""重试了几次""按什么顺序试了哪条路由"都是契约。
    """

    def __init__(self, timeout=None, transport=None, trust_env=True) -> None:
        self._timeout = timeout
        self._transport = transport
        self._trust_env = trust_env

    def __enter__(self):
        return self

    def __exit__(self, *exc) -> bool:
        return False

    def close(self) -> None:
        return None

    def get(self, url, **kwargs):
        _record("GET", url, timeout=self._timeout, trust_env=self._trust_env, stream=False)
        return _FakeResponse(_next_entry())

    def post(self, url, headers=None, json=None, **kwargs):
        _record("POST", url, headers=headers, body=json, timeout=self._timeout,
                trust_env=self._trust_env, stream=False)
        return _FakeResponse(_next_entry())

    def stream(self, method, url, headers=None, json=None, **kwargs):
        _record(method, url, headers=headers, body=json, timeout=self._timeout,
                trust_env=self._trust_env, stream=True)
        return _FakeStreamCtx(_FakeResponse(_next_entry()))


def fake_sleep(seconds) -> None:
    CALLS.append({"sleep": float(seconds)})


def fake_load_config(*args, **kwargs):
    global CONFIG_READS
    CONFIG_READS += 1
    if CONFIG_RAISE:
        raise _raise_from(CONFIG_RAISE)
    return json.loads(json.dumps(CONFIG if CONFIG is not None else {}))


# ── 注入面 ───────────────────────────────────────────────────────────────────
def _snapshot() -> dict:
    return {
        "httpx_client": httpx.Client,
        "environ": os.environ,
        "load_config": G.load_config,
        "sleep": time.sleep,
    }


ORIGINALS = _snapshot()


@contextlib.contextmanager
def injected(case: dict):
    """把"读/写这台机器"的输入全换掉，**finally 里逐项还原**（§11.1 / §10.4 第 47 条）。"""
    global HTTP_SCRIPT, ENV, CONFIG, CONFIG_RAISE, CONFIG_READS, SCRIPT_INDEX, DELTAS
    saved = _snapshot()
    HTTP_SCRIPT = [dict(item) for item in (case.get("http") or [])]
    ENV = {str(k): str(v) for k, v in (case.get("env") or {}).items()}
    CONFIG = case.get("config") if "config" in case else {}
    CONFIG_RAISE = str(case.get("config_raise") or "")
    CONFIG_READS = 0
    SCRIPT_INDEX = 0
    DELTAS = []
    for name, value in ENV.items():
        # 只有 **key 类**环境变量进"密钥名单"：代理地址之类会（正当地）出现在用户可见文案里。
        if value and name.upper() in _KEY_ENV_NAMES:
            SECRETS_SEEN.add(value)
    for provider in case.get("providers") or []:
        key = str(provider.get("api_key") or "")
        if key and key not in G._PLACEHOLDER_KEYS:
            SECRETS_SEEN.add(key)

    httpx.Client = _FakeClient                     # type: ignore[assignment]
    # 经模块名改写（`G.os.environ`）—— 与 capabilities / toolchain 两个域同一个手法：
    # `os.environ = …` 这种直写会被 ruff 的 B003 拦下，而它改的本来就是**同一个模块对象**。
    G.os.environ = dict(ENV)
    G.load_config = fake_load_config
    time.sleep = fake_sleep
    try:
        yield
    finally:
        httpx.Client = saved["httpx_client"]       # type: ignore[assignment]
        G.os.environ = saved["environ"]
        G.load_config = saved["load_config"]
        time.sleep = saved["sleep"]
        HTTP_SCRIPT = []
        ENV = {}
        CONFIG = {}
        CONFIG_RAISE = ""
        CONFIG_READS = 0
        SCRIPT_INDEX = 0
        DELTAS = []
        CALLS.clear()


def _assert_restored() -> None:
    """收尾自检：4 个模块级名字 + 本文件自己的全局必须都回到开跑前的身份/空值。"""
    now = _snapshot()
    leaked = [name for name, value in ORIGINALS.items() if now[name] is not value]
    for name, value in (("HTTP_SCRIPT", HTTP_SCRIPT), ("ENV", ENV), ("CONFIG", CONFIG),
                        ("DELTAS", DELTAS)):
        if value not in (None, {}, [], ""):
            leaked.append(name)
    if CONFIG_RAISE != "" or CONFIG_READS != 0 or SCRIPT_INDEX != 0:
        leaked.append("CONFIG_RAISE/CONFIG_READS/SCRIPT_INDEX")
    if leaked:
        raise AssertionError("regen 没有还原这些模块级名字：" + "、".join(leaked))


# ── 逐条用例 ─────────────────────────────────────────────────────────────────
def _opt(case: dict, *names) -> dict:
    return {name: case[name] for name in names if name in case}


def provider_from(spec: dict) -> G.ProviderConfig:
    return G.ProviderConfig(**{str(k): v for k, v in spec.items()})


def provider_dump(provider: G.ProviderConfig) -> dict:
    """provider 行**绝不带 api_key 值**（铁律 6）—— 只留"有没有配"这个布尔。"""
    return {"name": provider.name, "base_url": provider.base_url, "model": provider.model,
            "priority": provider.priority, "has_api_key": bool(provider.api_key)}


def result_dump(result: G.LLMResult) -> dict:
    return {
        "content": result.content,
        "provider": result.provider,
        "usage": jsonable(result.usage),
        "tool_calls": [
            {"id": call.id, "name": call.name, "arguments": call.arguments,
             "parsed_arguments": jsonable(call.parsed_arguments)}
            for call in result.tool_calls
        ],
    }


def toolcall_dump(call: G.ToolCall) -> dict:
    return {"id": call.id, "name": call.name, "arguments": call.arguments,
            "parsed_arguments": jsonable(call.parsed_arguments)}


def gateway_from(case: dict) -> G.LLMGateway:
    gateway = G.LLMGateway(
        providers=[provider_from(item) for item in case.get("providers") or []],
        timeout=float(case.get("timeout", 240.0)),
        retries_per_provider=int(case.get("retries", 3)),
        transport=object() if case.get("transport") else None,
    )
    # sticky（`_cursor`）与直连记忆（`_no_proxy`）都是**跨调用的状态**，行为全看它们 →
    # 用例显式把它们摆到起始位置上（不然只能靠"先跑一次再跑一次"间接冻住）。
    gateway._cursor = int(case.get("cursor", 0))
    gateway._no_proxy = bool(case.get("no_proxy"))
    return gateway


def gateway_state(gateway: G.LLMGateway) -> dict:
    """网关的跨调用状态（都影响后续行为与用户可见文案）。"""
    return {"cursor": gateway._cursor, "no_proxy": bool(gateway._no_proxy),
            "fell_back_direct": bool(gateway._fell_back_direct),
            "failures": jsonable(dict(gateway._failures))}


def _dispatch(case: dict):
    fn = case["fn"]
    if fn == "providers_from_config":
        if "cfg" in case:
            providers = G._providers_from_config(case["cfg"])
        else:
            providers = G._providers_from_config()
        return {"providers": [provider_dump(item) for item in providers],
                "config_reads": CONFIG_READS}
    if fn == "gateway_for_config":
        gateway = G.gateway_for_config(
            case.get("cfg"),
            **_opt(case, "retries_per_provider", "timeout", "transport"))
        return {"providers": [provider_dump(item) for item in gateway.providers],
                "timeout": gateway.timeout,
                "retries": gateway.retries_per_provider,
                "config_reads": CONFIG_READS}
    if fn == "is_ollama":
        return G.is_ollama_provider(provider_from(case["provider"]))
    if fn == "ollama_status":
        return G.ollama_model_status(provider_from(case["provider"]))
    if fn == "parse_tool_calls":
        return [toolcall_dump(call) for call in G._parse_tool_calls(case.get("calls") or [])]
    if fn == "chat":
        gateway = gateway_from(case)
        result = gateway.chat(case.get("messages") or [],
                              **_opt(case, "tools", "temperature", "stream"))
        out = result_dump(result)
        out.update(gateway_state(gateway))
        return out
    if fn == "stream":
        gateway = gateway_from(case)

        def on_delta(text: str) -> None:
            DELTAS.append(text)

        result = gateway.chat(case.get("messages") or [], stream=True, on_delta=on_delta,
                              **_opt(case, "tools", "temperature"))
        out = result_dump(result)
        out.update(gateway_state(gateway))
        return {"result": out, "deltas": list(DELTAS)}
    if fn == "prompt":
        return P.build_context_message(case.get("context") or {})
    raise SystemExit(f"未知 fn：{fn}")               # pragma: no cover


#: 会抛异常的 fn（结果折成 `{"value": …, "error": …}`，与 `templates` 域同形）。
RAISING_FNS = frozenset({"providers_from_config", "gateway_for_config", "ollama_status", "chat",
                         "stream", "prompt"})


def mask_tree(value):
    """把结果里**所有字符串**过一遍 `mask_exc`。

    为什么不能只掩 `error` 那一半：Ollama 就绪度那三句文案把异常类名**写在正文里**
    （`Ollama 未运行/不可达（ConnectError: …）`），它是**成功**返回的一句话 ——
    按"只掩 error 分支"的口径就会把 CPython 的类名冻进契约（金标第一版就红了）。
    """
    if isinstance(value, str):
        return mask_exc(value)
    if isinstance(value, dict):
        return {key: mask_tree(item) for key, item in value.items()}
    if isinstance(value, list):
        return [mask_tree(item) for item in value]
    return value


def dispatch(case: dict):
    fn = case["fn"]
    if fn not in RAISING_FNS:
        return mask_tree(jsonable(_dispatch(case)))
    try:
        return {"value": mask_tree(jsonable(_dispatch(case))), "error": None}
    except Exception as exc:                       # noqa: BLE001 —— 用户看到的就是这句话
        return {"value": None, "error": mask_exc(str(exc))}


def run_case(case: dict) -> dict:
    """跑一条用例 → `{"result": …, "calls": [...]}`（与其余域同形）。"""
    CALLS.clear()
    with injected(case):
        result = dispatch(case)
        calls = jsonable([dict(item) for item in CALLS])
    CALLS.clear()
    return {"result": jsonable(result), "calls": calls}


GROUPS = (
    ("provider_cases", "providers_from_config"),
    ("gateway_config_cases", "gateway_for_config"),
    ("is_ollama_cases", "is_ollama"),
    ("ollama_status_cases", "ollama_status"),
    ("toolcall_cases", "parse_tool_calls"),
    ("chat_cases", "chat"),
    ("stream_cases", "stream"),
    ("prompt_cases", "prompt"),
)

#: 提示词逐字节拷进 Go 包做 embed（`llm/prompts.py` 的那两段里**有反引号**，
#: Go 的原始字符串字面量放不下；与 `internal/intake/templates/` 同一个先例）。
RESOURCES = ("system_v1.txt", "system_up.txt")
PROMPT_SOURCES = {
    "system_v1.txt": P.SYSTEM_PROMPT_V1,
    "system_up.txt": P.SYSTEM_PROMPT_UP,
}


def build(cases: dict, res_dir: pathlib.Path) -> dict:
    out: dict = {}
    out["constants"] = {
        "PLACEHOLDER_KEYS": sorted(G._PLACEHOLDER_KEYS),
        "PROXY_ENV_KEYS": list(G._PROXY_ENV_KEYS),
        "PROXY_HINT_KEYS": list(G._PROXY_HINT_KEYS),
        "DEFAULT_TIMEOUT": 240.0,
        "DEFAULT_CONNECT_TIMEOUT": 10.0,
        "DEFAULT_RETRIES_PER_PROVIDER": 3,
        "GATEWAY_FOR_CONFIG_RETRIES": 1,
        "RETRY_BACKOFF_BASE": 1.5,
        "OLLAMA_TIMEOUT": {"total": 3.0, "connect": 2.0},
        "API_KEY_ENV": "DEPLOYFIX_API_KEY",
        "SYSTEM_PROMPT_V1_SHA256": hashlib.sha256(
            P.SYSTEM_PROMPT_V1.encode("utf-8")).hexdigest(),
        "SYSTEM_PROMPT_UP_SHA256": hashlib.sha256(
            P.SYSTEM_PROMPT_UP.encode("utf-8")).hexdigest(),
        "resources_sha256": {name: hashlib.sha256(
            text.encode("utf-8")).hexdigest() for name, text in PROMPT_SOURCES.items()},
        "resources_dir": "internal/llm/prompts",
    }
    for cases_group, expected_group in GROUPS:
        out[expected_group] = {case["id"]: run_case(case)
                               for case in cases.get(cases_group, [])}
    _assert_restored()
    payload = {
        "note": "由 regen.py 跑参考实现生成（`llm/gateway.py` + `llm/prompts.py`）。"
                "HTTP / environ / `load_config` / `time.sleep` 全是注入的 —— "
                "**一次真连接都不发**；`calls` 记的是每次 HTTP 交换（method / url / "
                "headers / json / timeout / trust_env / stream），于是"
                "'按什么顺序试了哪条路由、什么情况下回退'也是契约。"
                "报错只冻'给用户看的怎么办'那一半，异常类名掩码成 `<EXC>`；"
                "`Authorization` 头里的 token 掩码成 `<MASKED>`、provider 的 api_key 值"
                "只留 `has_api_key` 布尔（密钥永不进金标）。**不要手改**",
        **out,
    }
    _assert_no_secrets(payload)
    return payload


def _assert_no_secrets(payload: dict) -> None:
    """收尾自查：用例里出现过的每一个真 key 都不许出现在金标文本里（铁律 6）。"""
    text = json.dumps(payload, ensure_ascii=False)
    leaked = sorted(secret for secret in SECRETS_SEEN if secret and secret in text)
    if leaked:
        raise AssertionError(f"密钥泄漏进金标了（{len(leaked)} 个）："
                             f"{[item[:4] + '…' for item in leaked]}")


def render(expected: dict) -> str:
    return json.dumps(expected, ensure_ascii=False, indent=2, sort_keys=True) + "\n"


def copy_resources(res_dir: pathlib.Path) -> None:
    res_dir.mkdir(parents=True, exist_ok=True)
    for name, text in PROMPT_SOURCES.items():
        (res_dir / name).write_text(text, encoding="utf-8")


def artifacts(cases: dict, *, out_dir: pathlib.Path | None = None,
              res_dir: pathlib.Path | None = None) -> dict:
    target = pathlib.Path(out_dir) if out_dir else HERE
    base = (pathlib.Path(res_dir) if res_dir
            else target.parents[2] / "internal" / "llm" / "prompts")
    files = {target / "expected.json": render(build(cases, base))}
    # 提示词副本也进 `artifacts`：`--check` 于是能一并验"两份提示词有没有漂"
    for name, text in PROMPT_SOURCES.items():
        files[base / name] = text
    return files


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--out-dir", default=str(HERE))
    ap.add_argument("--res-dir", default="")
    ap.add_argument("--check", action="store_true")
    opts = ap.parse_args()

    res_dir = pathlib.Path(opts.res_dir) if opts.res_dir else (
        pathlib.Path(opts.out_dir).parents[2] / "internal" / "llm" / "prompts")
    cases = json.loads((HERE / "cases.json").read_text(encoding="utf-8"))
    files = artifacts(cases, out_dir=pathlib.Path(opts.out_dir), res_dir=res_dir)
    if opts.check:
        bad = [str(p) for p, want in files.items()
               if not p.exists() or p.read_text(encoding="utf-8") != want]
        if bad:
            print(f"与参考实现不一致：{bad}（跑 regen.py 重新生成）", file=sys.stderr)
            return 1
        print(f"金标与参考实现一致（{len(files)} 个文件）")
        return 0
    for path, content in files.items():
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(content, encoding="utf-8")
    expected = json.loads(files[pathlib.Path(opts.out_dir) / "expected.json"])
    print("已写 expected.json：" + "、".join(
        f"{group} {len(expected[group])}" for _, group in GROUPS) +
        f"；提示词 {len(RESOURCES)} 份已拷到 {res_dir}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
