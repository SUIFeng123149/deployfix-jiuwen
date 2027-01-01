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
sys.path.insert(0, str(ROOT.parent / "python-reference"))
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
CONFIG_READS = 0
SCRIPT_INDEX = 0
DELTAS: list = []               # 流式用例收到的文本增量

# 假件看过/放行过的全部真 key（收尾自查用）
SECRETS_SEEN: set[str] = set()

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
        if value and name.upper() in _KEY_ENV_NAMES:
            SECRETS_SEEN.add(value)
    for provider in case.get("providers") or []:
        key = str(provider.get("api_key") or "")
        if key and key not in G._PLACEHOLDER_KEYS:
            SECRETS_SEEN.add(key)

    httpx.Client = _FakeClient                     # type: ignore[assignment]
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


def _opt(case: dict, *names) -> dict:
    return {name: case[name] for name in names if name in case}


def provider_from(spec: dict) -> G.ProviderConfig:
    return G.ProviderConfig(**{str(k): v for k, v in spec.items()})


def provider_dump(provider: G.ProviderConfig) -> dict:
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
    except Exception as exc:
        return {"value": None, "error": mask_exc(str(exc))}


def run_case(case: dict) -> dict:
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
