r"""`intake/intent.py`（177 行）金标的参考侧生成器。

用法（ext4 沙盒里跑，输出写回 D:）：

    python3 testdata/golden/intent/regen.py --out-dir /mnt/d/.new_project/deployfix/testdata/golden/intent

Go 侧对位的包是 `internal/intake`（`intent.go`）。

**这一层唯一的"读机器"输入是 LLM 网关**（`gateway_for_config` 构造 + `gateway.chat`），
所以参考侧把它整个换掉：假 `gateway_for_config`（按用例要么返回假网关、要么抛异常）
+ 假网关（`chat` 要么回用例声明的 content、要么抛异常）。**一次真出网、一次真模型调用都没有。**
其余全是纯函数（正则 + 关键词）——不读文件、不起子进程、不看时钟。

**注入面清单**（全部成对 `finally` 还原 + `_assert_restored()` 自检）：

| 被换掉的模块级名字 | 假件回答什么 |
|---|---|
| `intake.intent.gateway_for_config` | 返回用例声明的假网关；`build_raise` 时抛异常（冻结"网关都建不起来"那一档） |
| 假网关 `.chat(messages, temperature=0)` | 回用例声明的 `content`（可为 `None` / 空串）；`chat_raise` 时抛异常 |

**异常正文一律掩码成 `<EXC>`**（与 `docs/go-architecture.md` §10.2 的口径一致）：
`degrade_reason` 里那两处前缀（`LLM 网关不可用（` / `模型调用失败（`）后面是
CPython 的异常类名 + 正文，Go 侧不可能逐字节复现 ⇒ 两侧都掩码，**正文由 `intent.go`
自己的单测钉住**（`TestDegradeReasonKeepsTheErrorDetail`）。
`模型给出的意图不在允许集合内（…）` 那一档**不掩码** —— 它全是确定值（intent 截 40 字）。

**三条纪律**：

1. `calls` 是"碰了哪些机器"的清单：`build`（构造网关时的 config + `retries_per_provider`）
   与 `chat`（**完整的 messages + temperature**）逐字进金标 —— 提示词正文与
   `text[:800]` 的截断都是契约（模型可见行为）。
2. `[^\s\"'，。]` 用的是 Python **str** 的 `\s`（Unicode 语义）⇒ 用例里必须有
   全角空格 / 不换行空格的档位（Go 那侧要显式展开成 `pySpaceClass`）。
3. 空文本 / 非字符串 / 占位词（`"null"` / `"无"` …）那几档各占一条用例。
"""
from __future__ import annotations

import argparse
import contextlib
import json
import pathlib
import sys
import types

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]
sys.path.insert(0, str(ROOT.parent / "python-reference"))   # `_ref`（参考实现已归档）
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
    """`LLMGateway` 的两个被用到的面：`chat(messages, temperature=0)` → `.content`。"""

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


# ── 逐条用例 ─────────────────────────────────────────────────────────────────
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
