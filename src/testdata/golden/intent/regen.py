from __future__ import annotations

import argparse
import contextlib
import json
import pathlib
import sys
import types

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]
sys.path.insert(0, str(ROOT.parent / "python-reference"))
from _ref import ensure_on_path  # noqa: E402  （找不到会响亮回错，绝不静默）

ensure_on_path()

from deployfix.intake import intent as IT  # noqa: E402

CALLS: list = []
GATEWAY = None
BUILD_RAISE: str | None = None

# 只有这两处前缀后面是"CPython 的异常类名 + 正文"（见文件头第 2 段）。
_MASK_PREFIXES = ("LLM 网关不可用（", "模型调用失败（")


def mask_reason(reason: str) -> str:
    """把"异常类名 + 正文"那段掩码成 `<EXC>`（Go 侧 `intent.go` 有同形的一份）。"""
    for prefix in _MASK_PREFIXES:
        if reason.startswith(prefix):
            return prefix + "<EXC>）"
    return reason


def jsonable(value):
    if isinstance(value, pathlib.PurePath):
        return str(value)
    if isinstance(value, tuple):
        return [jsonable(item) for item in value]
    if isinstance(value, dict):
        return {str(key): jsonable(item) for key, item in value.items()}
    if isinstance(value, list):
        return [jsonable(item) for item in value]
    return value


# ── 假 LLM 网关 ───────────────────────────────────────────────────────────────
class FakeGateway:

    def __init__(self, spec: dict) -> None:
        self.spec = dict(spec or {})

    def chat(self, messages, temperature=0):
        CALLS.append({"chat": {"messages": jsonable(messages),
                               "temperature": temperature}})
        raise_text = self.spec.get("chat_raise")
        if raise_text is not None:
            raise RuntimeError(str(raise_text))
        return types.SimpleNamespace(content=self.spec.get("content"))


def fake_gateway_for_config(config=None, retries_per_provider=None):
    """`gateway_for_config(config, retries_per_provider=1)` 的替身。"""
    CALLS.append({"build": {"config": jsonable(config),
                            "retries_per_provider": retries_per_provider}})
    if BUILD_RAISE is not None:
        raise RuntimeError(BUILD_RAISE)
    return GATEWAY


# ── 注入 / 还原 ───────────────────────────────────────────────────────────────
def _snapshot() -> dict:
    return {"gateway_for_config": IT.gateway_for_config}


ORIGINALS = _snapshot()


@contextlib.contextmanager
def injected(case: dict):
    global GATEWAY, BUILD_RAISE
    saved = _snapshot()
    spec = case.get("llm") or {}
    GATEWAY = FakeGateway(spec)
    BUILD_RAISE = spec.get("build_raise")
    IT.gateway_for_config = fake_gateway_for_config
    try:
        yield
    finally:
        IT.gateway_for_config = saved["gateway_for_config"]
        GATEWAY = None
        BUILD_RAISE = None
        CALLS.clear()


def _assert_restored() -> None:
    """收尾自检：模块级名字 + 两个用例输入全局必须都回到开跑前的身份。"""
    now = _snapshot()
    leaked = [name for name, value in ORIGINALS.items() if now[name] is not value]
    if GATEWAY is not None:
        leaked.append("GATEWAY")
    if BUILD_RAISE is not None:
        leaked.append("BUILD_RAISE")
    if leaked:
        raise AssertionError("regen 没有还原这些模块级名字：" + "、".join(leaked))


def _decision(value) -> dict:
    return {
        "intent": value.intent,
        "location": value.location,
        "note": value.note,
        "confidence": value.confidence,
        "degraded": value.degraded,
        "label": value.label,
        "degrade_reason": mask_reason(value.degrade_reason),
    }


_KEY_TABLES = {
    "debug": lambda: IT._DEBUG_KEYS,
    "preflight": lambda: IT._PREFLIGHT_KEYS,
    "deploy": lambda: IT._DEPLOY_KEYS,
}


def dispatch(case: dict):
    fn = case["fn"]
    text = str(case.get("text") or "")
    if fn == "classify":
        if case.get("inject") == "direct":
            return _decision(IT.classify_intent(text, config=case.get("config"),
                                                gateway=GATEWAY))
        return _decision(IT.classify_intent(text, config=case.get("config")))
    if fn == "rule_fallback":
        return _decision(IT._rule_fallback(text, case.get("reason") or ""))
    if fn == "extract_location":
        return IT._extract_location(text)
    if fn == "clean_location":
        return IT._clean_location(case.get("value"))
    if fn == "normalize_llm_location":
        return IT._normalize_llm_location(case.get("value"))
    if fn == "hit":
        return IT._hit(text.lower(), _KEY_TABLES[str(case.get("table"))]())
    raise AssertionError(f"未知 fn：{fn}")


def run_case(case: dict) -> dict:
    CALLS.clear()
    with injected(case):
        result = dispatch(case)
        calls = jsonable([dict(item) for item in CALLS])
    CALLS.clear()
    return {"result": jsonable(result), "calls": calls}


def build(cases: dict) -> dict:
    out = {"cases": {case["id"]: run_case(case) for case in cases.get("cases", [])}}
    out["constants"] = {
        "INTENTS": list(IT.INTENTS),
        "NULLISH": sorted(IT._NULLISH),
        "DEBUG_KEYS": list(IT._DEBUG_KEYS),
        "PREFLIGHT_KEYS": list(IT._PREFLIGHT_KEYS),
        "DEPLOY_KEYS": list(IT._DEPLOY_KEYS),
        "LLM_PROMPT": IT._LLM_PROMPT,
    }
    _assert_restored()
    return {
        "note": "由 regen.py 跑参考实现（`intake/intent.py`）生成；假 `gateway_for_config` "
                "+ 假网关 `.chat`（messages + temperature 逐字进 calls）。**不出网、不调模型、"
                "不读文件、不起子进程**。异常正文掩码成 `<EXC>`（正文由 Go 侧单测钉）。"
                "**不要手改**",
        **out,
    }


def render_expected(expected: dict) -> str:
    return json.dumps(expected, ensure_ascii=False, indent=2, sort_keys=True) + "\n"


def artifacts(cases: dict, *, out_dir: pathlib.Path | None = None) -> dict:
    target = pathlib.Path(out_dir) if out_dir else HERE
    return {target / "expected.json": render_expected(build(cases))}


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--out-dir", default=str(HERE))
    ap.add_argument("--check", action="store_true")
    opts = ap.parse_args()

    cases = json.loads((HERE / "cases.json").read_text(encoding="utf-8"))
    files = artifacts(cases, out_dir=pathlib.Path(opts.out_dir))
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
    print(f"已写 expected.json：cases {len(expected['cases'])} 条")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
