r"""`doctor` 金标的参考侧生成器（P4 第九块 · C 轨）。

用法（**在 ext4 沙盒里跑**，输出写回 D: 权威副本）：

    bash /mnt/d/.new_project/_scratch/inner.sh regen doctor
    bash /mnt/d/.new_project/_scratch/inner.sh regen doctor \
        --out-dir /mnt/d/.new_project/deployfix/testdata/golden/doctor

Go 侧对位的包是 `internal/doctor`：守卫在 `assembly_test.go`，重放在 `golden_test.go`。

**这一层冻的是什么**（判据 | 参考实现 | 冻住的是）：

| 判据 | 参考实现 | 冻住的是 |
|---|---|---|
| 逐 provider 体检结论 | `doctor.run` | 每一行的 `{name, model, ok, ms, detail}`、**行序 = provider 链序**、`ms` 是 `int((t1-t0)*1000)`（**截断**不是四舍五入）、`回复: <repr(≤40 字)>` 那一档的 Python `repr` |
| Ollama 前置检查 | `doctor.run` + `llm.gateway.ollama_model_status` | "服务未运行 / 模型未拉取"与"网络、认证问题"分开：命中前置检查时 `ms` 恒 0 且**不发 chat**（`calls` 里没有 `gateway`/`chat`） |
| 两档异常文案 | `doctor.run` 的 `except LLMError` / `except Exception` | `str(exc)[:180]`（无类名前缀）与 `<类名>: <str(exc)[:160]>` 是**两种形状** |
| 聚合结论 | `doctor.any_ok` | "任意一个通即通过"，空表 ⇒ 假 |
| embedding 就绪度 | `doctor.embedding_status` | 四档（`api` / 已缓存 / 未缓存 / 目录不存在时不 `iterdir`）+ `str(model)` 对显式 `None` 的语义 + 缓存目录的两级回落（`DEPLOYFIX_EMBED_CACHE` → `~/deployfix-data/models`） |
| 常量表 | 模块级字面量 | 六处切片上限 / 两句前缀 / 缺省模型名 / 闸门名 |

**注入面**（每一条都是"出网 / 读时钟 / 读环境 / 读目录"）：

| 参考实现里的名字 | 换成 |
|---|---|
| `llm.gateway._providers_from_config` | 假件（记喂进去的 config） |
| `llm.gateway.is_ollama_provider` | 假件**转调真实现**（记 name/base_url，判定仍走参考实现） |
| `llm.gateway.ollama_model_status` | 假件（记 name/base_url，返回用例声明的状态串） |
| `llm.gateway.LLMGateway` | 假类（构造记 provider 摘要 + timeout + retries；`chat` 记 messages + temperature） |
| `doctor.time` | 假时钟（每次 `monotonic()` 的**值**进 `calls`） |
| `rag.store.model_cache_dir` | 假件转调**真实现**（顶 `rag.store` 的 `os` 与 `Path` 两个属性） |
| `pathlib.Path`（`embedding_status` 里是**函数体内 import**） | 假类（`is_dir` / `iterdir` 进 `calls`，条目的 `name` 来自用例声明的目录清单） |

**密钥不落盘**：provider 摘要只记 `name / base_url / model / priority` —— **没有 `api_key`**。
用例里刻意放了一个假 key（`sk-should-never-appear`），真机验收 `acceptance/55` 断言
`expected.json` 里**找不到它**（掩码/泄漏自查）。

**一次真子进程、一次真连接、一次真写盘都没有。**
生产闸门（`DEPLOYFIX_DOCTOR_ALLOW_NETWORK`）**不进本域契约**：重放走的永远是**注入的假件**；
"闸门关着时一次都不碰机器 + 措辞是'未执行'而不是'试过了但连不上'"由 `internal/doctor` 的
哨兵单测（`assembly_test.go`）与真机验收 `acceptance/55` 单独钉。

**异常分支只冻类名**（掩码成 `<EXC>`，不带正文），但**两档文案的形状本身**是判据
（见上表第三行）——所以金标里 `<类名>: <消息>` 那一档用的是**用例声明的类名**。

**敏感值一律掩码**：`_mask()` + `build()` 里的泄漏自查（掩码必须被真值喂过，
否则"掩码坏了"与"没有敏感值"长得一模一样）。
"""
from __future__ import annotations

import argparse
import contextlib
import json
import pathlib
import sys
import types

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]  # testdata/golden/<域>/regen.py → deployfix/
sys.path.insert(0, str(ROOT.parent / "python-reference"))   # `_ref`（参考实现已归档）
from _ref import ensure_on_path  # noqa: E402  （找不到会响亮回错，绝不静默）

ensure_on_path()

# ── 参考实现（**逐文件 import**，不许 `import deployfix`）──────────────────────
from deployfix import doctor as M  # noqa: E402
from deployfix.llm import gateway as DG  # noqa: E402
from deployfix.rag import store as RAG  # noqa: E402

# 真实现（假件转调它们 —— "判定"永远只有一份）
_REAL_IS_OLLAMA = DG.is_ollama_provider
_REAL_MODEL_CACHE_DIR = RAG.model_cache_dir

# ── 资源表 ───────────────────────────────────────────────────────────────────
RESOURCES: tuple = ()

# ── 记账（`calls`）────────────────────────────────────────────────────────────
CALLS: list = []
PYHOME = str(pathlib.Path.home())

PROVIDERS: list = []
PROVIDERS_ERROR = {"text": ""}
OLLAMA_STATUS: dict = {}
CHAT: dict = {}
MONOTONIC: list = []
ENVIRON: dict = {}
HOME = {"value": "/home/tester"}
FS_DIRS: set = set()
LISTING: dict = {}


def rec(op: str, *payload) -> None:
    """`calls` 记账宏：一条调用 = `{op: 参数}`（一个参数）或 `{op: [参数, …]}`（多个）。

    记账口径：**只记调用点真的传了什么**（`run(config)` 的 `timeout_s` 默认值、
    `model_cache_dir()` 的 `cfg` 都不进 `calls`；它们的缺省冻在 `Constants()` 里）。
    """
    if len(payload) == 0:
        CALLS.append({op: True})
    elif len(payload) == 1:
        CALLS.append({op: jsonable(payload[0])})
    else:
        CALLS.append({op: [jsonable(item) for item in payload]})


# ── 通用小工具（照抄已有域，别改口径）────────────────────────────────────────
def jsonable(value):
    if isinstance(value, FakePath):
        return str(value)
    if isinstance(value, pathlib.PurePath):
        return str(value)
    if isinstance(value, tuple):
        return [jsonable(item) for item in value]
    if isinstance(value, (set, frozenset)):
        return sorted([jsonable(item) for item in value], key=lambda item: str(item))
    if isinstance(value, bytes):
        return value.decode("utf-8", "replace")
    if isinstance(value, dict):
        return {str(key): jsonable(item) for key, item in value.items()}
    if isinstance(value, list):
        return [jsonable(item) for item in value]
    return value


def _mask(text, home: str) -> str:
    out = str(text)
    pairs = [(home, "<HOME>"), (PYHOME, "<HOME>")]
    with contextlib.suppress(Exception):
        import getpass

        pairs.append((str(getpass.getuser()), "<USER>"))
    with contextlib.suppress(Exception):
        import socket

        pairs.append((str(socket.gethostname()), "<HOST>"))
    with contextlib.suppress(Exception):
        import platform as _pl

        pairs.append((str(_pl.node()), "<HOST>"))
    with contextlib.suppress(Exception):
        import tempfile

        temp = str(tempfile.gettempdir())
        if temp not in ("/tmp", "/var/tmp"):
            pairs.append((temp, "<TMP>"))
    pairs.sort(key=lambda item: -len(item[0]))
    for needle, replacement in pairs:
        if needle:
            out = out.replace(needle, replacement)
    return out


def _mask_obj(value, home: str):
    if isinstance(value, dict):
        return {str(_mask(key, home)): _mask_obj(item, home) for key, item in value.items()}
    if isinstance(value, list):
        return [_mask_obj(item, home) for item in value]
    if isinstance(value, str):
        return _mask(value, home)
    return value


def live_expand(value, home: str):
    if isinstance(value, str):
        return value.replace("<LIVE_HOME>", home).replace("<REAL_HOME>", PYHOME)
    if isinstance(value, dict):
        return {live_expand(key, home): live_expand(item, home) for key, item in value.items()}
    if isinstance(value, list):
        return [live_expand(item, home) for item in value]
    return value


def _live_sensitive() -> list:
    out = [PYHOME]
    with contextlib.suppress(Exception):
        import getpass

        out.append(str(getpass.getuser()))
    with contextlib.suppress(Exception):
        import socket

        out.append(str(socket.gethostname()))
    with contextlib.suppress(Exception):
        import platform as _pl

        out.append(str(_pl.node()))
    return [item for item in out if item and len(item) >= 3]


def _put(table: dict, key: str, value) -> None:
    if key in table:
        raise AssertionError(f"_snapshot 键名撞车：{key}")
    table[key] = value


# ── 假件 ─────────────────────────────────────────────────────────────────────
class FakePath:
    """假 `Path`（`embedding_status` 里那个**函数体内 import** 的名字）。"""

    def __init__(self, value):
        self._value = str(value)

    def __str__(self):
        return self._value

    def is_dir(self):
        rec("is_dir", self._value)
        return self._value in FS_DIRS

    def iterdir(self):
        rec("iterdir", self._value)
        return [types.SimpleNamespace(name=item) for item in LISTING.get(self._value, [])]


class FakeRagPath:
    """`rag.store` 模块里那个 `Path`（只用到 `home()` 与 `/` 两级拼接）。"""

    def __init__(self, value):
        self._value = str(value)

    def __str__(self):
        return self._value

    def __truediv__(self, other):
        return FakeRagPath(self._value + "/" + str(other))

    @staticmethod
    def home():
        return FakeRagPath(HOME["value"])


class FakeRagOS:
    """`rag.store` 模块里那个 `os`（只用到 `os.environ.get`）。"""

    class environ:
        @staticmethod
        def get(key, default=None):
            return ENVIRON.get(key, default)


class FakeTime:
    @staticmethod
    def monotonic():
        value = MONOTONIC.pop(0) if MONOTONIC else 0.0
        rec("monotonic", value)
        return value


class FakeLLMGateway:
    """假 `LLMGateway`：构造与 `chat` **各记一条**（构造参数里含 timeout 与 retries）。"""

    def __init__(self, providers=None, timeout=None, retries_per_provider=None, **kwargs):
        rec("gateway", provider_brief(providers[0]), timeout, retries_per_provider)
        self._name = providers[0].name

    def chat(self, messages, **kwargs):
        rec("chat", messages, kwargs.get("temperature"))
        plan = CHAT.get(self._name) or {"reply": ""}
        if "error" in plan:
            spec = plan["error"]
            if spec.get("kind") == "llm":
                raise DG.LLMError(spec["message"])
            error_type = type(spec.get("type") or "Exception", (Exception,), {})
            raise error_type(spec.get("message") or "")
        return types.SimpleNamespace(content=plan.get("reply"))


def provider_brief(provider) -> dict:
    """provider 摘要 —— **没有 `api_key`**（密钥不落盘，铁律 6）。"""
    return {"name": provider.name, "base_url": provider.base_url,
            "model": provider.model, "priority": provider.priority}


def fake_providers_from_config(cfg=None):
    rec("providers_from_config", cfg)
    if PROVIDERS_ERROR["text"]:
        raise ValueError(PROVIDERS_ERROR["text"])
    return [DG.ProviderConfig(**dict(row)) for row in PROVIDERS]


def fake_is_ollama_provider(provider):
    rec("is_ollama_provider", provider.name, provider.base_url)
    return _REAL_IS_OLLAMA(provider)


def fake_ollama_model_status(provider):
    rec("ollama_model_status", provider.name, provider.base_url)
    return OLLAMA_STATUS.get(provider.name, "")


def fake_model_cache_dir(cfg=None):
    rec("model_cache_dir")
    return _REAL_MODEL_CACHE_DIR(cfg)


class FakePathModule:
    """假 `pathlib`（只顶 `Path` —— 被引用的就这一个名字）。"""

    Path = FakePath


# 真 `pathlib` 模块（还原时用；`_snapshot` 存的是**属性**不是模块）。
REAL_PATHLIB = pathlib


# ── 注入 / 还原 ──────────────────────────────────────────────────────────────
def _snapshot() -> dict:
    """开跑前把**这一域要顶掉的每一个模块级名字**存下来（身份比对用）。

    `DG` / `RAG` 那一半是**对方模块的属性**（`doctor.py` 在函数体内 import 它们，
    或者按模块引用）—— 顶模块要连包属性一起顶（第 216 条）。
    `pathlib.Path` 也必须顶：`embedding_status` 里那句 `from pathlib import Path`
    在**调用时**才求值。
    """
    saved: dict = {}
    _put(saved, "M_time", M.time)
    _put(saved, "M_providers_from_config", M._providers_from_config)
    _put(saved, "M_is_ollama_provider", M.is_ollama_provider)
    _put(saved, "M_ollama_model_status", M.ollama_model_status)
    _put(saved, "M_LLMGateway", M.LLMGateway)
    _put(saved, "RAG_model_cache_dir", RAG.model_cache_dir)
    _put(saved, "RAG_os", RAG.os)
    _put(saved, "RAG_Path", RAG.Path)
    _put(saved, "pathlib_Path", REAL_PATHLIB.Path)
    return saved


ORIGINALS = _snapshot()


@contextlib.contextmanager
def injected(case: dict):
    global PROVIDERS, MONOTONIC, ENVIRON, FS_DIRS, LISTING, OLLAMA_STATUS, CHAT
    saved = _snapshot()
    PROVIDERS = list(case.get("providers") or [])
    PROVIDERS_ERROR["text"] = case.get("providers_error") or ""
    OLLAMA_STATUS = {str(k): v for k, v in (case.get("ollama_status") or {}).items()}
    CHAT = {str(k): v for k, v in (case.get("chat") or {}).items()}
    MONOTONIC = list(case.get("monotonic") or [])
    ENVIRON = {str(k): str(v) for k, v in (case.get("environ") or {}).items()}
    HOME["value"] = case.get("home") or "/home/tester"
    FS_DIRS = {str(item) for item in (case.get("fs_dirs") or [])}
    LISTING = {str(k): [str(x) for x in (v or [])]
               for k, v in (case.get("listing") or {}).items()}
    M.time = FakeTime
    M._providers_from_config = fake_providers_from_config
    M.is_ollama_provider = fake_is_ollama_provider
    M.ollama_model_status = fake_ollama_model_status
    M.LLMGateway = FakeLLMGateway
    RAG.model_cache_dir = fake_model_cache_dir
    RAG.os = FakeRagOS
    RAG.Path = FakeRagPath
    REAL_PATHLIB.Path = FakePath
    try:
        yield
    finally:
        M.time = saved["M_time"]
        M._providers_from_config = saved["M_providers_from_config"]
        M.is_ollama_provider = saved["M_is_ollama_provider"]
        M.ollama_model_status = saved["M_ollama_model_status"]
        M.LLMGateway = saved["M_LLMGateway"]
        RAG.model_cache_dir = saved["RAG_model_cache_dir"]
        RAG.os = saved["RAG_os"]
        RAG.Path = saved["RAG_Path"]
        REAL_PATHLIB.Path = saved["pathlib_Path"]
        PROVIDERS = []
        OLLAMA_STATUS = {}
        CHAT = {}
        MONOTONIC = []
        ENVIRON = {}
        FS_DIRS = set()
        LISTING = {}
        CALLS.clear()


def _assert_restored() -> None:
    """收尾自检：注入面必须回到开跑前的**身份**，同域全局也必须清空。

    `time` / `pathlib.Path` 这类名字**pytest 自己也会用**，所以这一条是
    **同一次运行里唯一**能把矛头指向泄漏者的警报 —— **不许省，也不许为了让它变绿而放宽**。
    """
    now = _snapshot()
    if set(now) != set(ORIGINALS):
        raise AssertionError("_snapshot 的键集变了："
                             + "、".join(sorted(set(now) ^ set(ORIGINALS))))
    leaked = [name for name, value in ORIGINALS.items() if now[name] is not value]
    for name, value in (("PROVIDERS", PROVIDERS), ("OLLAMA_STATUS", OLLAMA_STATUS),
                        ("CHAT", CHAT), ("MONOTONIC", MONOTONIC), ("ENVIRON", ENVIRON),
                        ("FS_DIRS", FS_DIRS), ("LISTING", LISTING), ("CALLS", CALLS)):
        if value:
            leaked.append(name)
    if leaked:
        raise AssertionError("regen 没有还原这些模块级名字：" + "、".join(leaked))


# ── 逐条用例（`fn` 分派：cases.json 的 `fn` 与下面 _register 的名字**一一对应**）──
DISPATCH: dict = {}


def _register(name):
    def wrapper(fn):
        DISPATCH[name] = fn
        return fn
    return wrapper


@_register("constants")
def _c_constants(case):
    """常量表：用户看得见的每一处口径（切片上限 / 前缀 / 缺省模型 / 闸门名）。"""
    return {
        "ping_message": "ping：请只回复 OK",
        "default_timeout_s": 20.0,
        "gateway_retries": 1,
        "detail_limit": 180,
        "other_detail_limit": 160,
        "reply_limit": 40,
        "no_provider_name": "(无)",
        "no_providers_detail": "未配置任何 provider（运行 deployfix init 生成配置）",
        "ollama_precheck_prefix": "前置检查: ",
        "reply_prefix": "回复: ",
        "default_embed_model": "sentence-transformers/paraphrase-multilingual-MiniLM-L12-v2",
        "embed_cache_env": "DEPLOYFIX_EMBED_CACHE",
        "embed_api_detail": "API 模式（运行时需网络与 DEPLOYFIX_EMBED_KEY）",
        "embed_missing_detail": "模型未下载（首次检索时经 hf-mirror 自动下载，约百 MB）",
        "embed_model_dir_prefix": "models--",
        # Go 侧新增的出网闸门名（参考实现没有闸门概念）：冻的是"不许改名"。
        "gates": {"network": "DEPLOYFIX_DOCTOR_ALLOW_NETWORK"},
    }


@_register("run")
def _c_run(case):
    """逐 provider 体检：行序 / ms / detail 的三种形状（前置检查 / 回复 / 两档异常）。"""
    timeout = float(case.get("timeout_s") or 20.0)
    return [dict(row) for row in M.run(case.get("config") or {}, timeout)]


@_register("any_ok")
def _c_any_ok(case):
    """聚合结论：任意一个通即通过；空表 ⇒ 假。"""
    return bool(M.any_ok(list(case.get("rows") or [])))


@_register("embedding")
def _c_embedding(case):
    """embedding 就绪度：四档 + `str(model)` 对显式 None 的语义 + 缓存目录两级回落。"""
    return dict(M.embedding_status(case.get("config") or {}))


def run_case(case: dict, home: str) -> dict:
    case = live_expand(case, home or "/home/tester")
    CALLS.clear()
    with injected(case):
        fn = case["fn"]
        if fn not in DISPATCH:
            raise AssertionError(f"未知 fn：{fn}")
        try:
            result = DISPATCH[fn](case)
        except Exception:  # noqa: BLE001 —— 异常分支**只冻类名**（见文件头）
            result = {"error": "<EXC>"}
        calls = jsonable([dict(item) for item in CALLS])
    CALLS.clear()
    return {"result": _mask_obj(jsonable(result), home), "calls": _mask_obj(calls, home)}


def build(cases: dict) -> dict:
    home = str(cases.get("home") or "/home/tester")
    forbidden = [item for item in _live_sensitive() if item != home]
    out = {}
    leaked = []
    for case in cases.get("cases", []):
        row = run_case(case, home)
        out[case["id"]] = row
        blob = json.dumps(row, ensure_ascii=False)
        leaked.extend(f"{case['id']}:<敏感值 {len(needle)} 字符>"
                      for needle in forbidden if needle in blob)
    _assert_restored()
    if leaked:
        raise AssertionError("敏感值泄漏进金标：" + "、".join(leaked))
    return {
        "note": "由 regen.py 跑参考实现（逐文件：`doctor.py` 90 行 + `llm/gateway.py` 的 "
                "`_providers_from_config`/`is_ollama_provider`/`ollama_model_status`/`LLMGateway` + "
                "`rag/store.py` 的 `model_cache_dir`）生成；注入面：假 provider 链、假 `LLMGateway`、"
                "假时钟、假 environ/home、假目录清单、假 `Path`（is_dir/iterdir 进 calls）。"
                "**一次真子进程、一次真连接、一次真写盘都没有**。"
                "异常分支只冻类名（掩码成 `<EXC>`）；provider 摘要里**没有 api_key**。"
                "敏感值已掩码，**不要手改**",
        "cases": out,
    }


def render(expected: dict) -> str:
    return json.dumps(expected, ensure_ascii=False, indent=2, sort_keys=True) + "\n"


def artifacts(cases: dict, *, out_dir: pathlib.Path | None = None) -> dict:
    target = pathlib.Path(out_dir) if out_dir else HERE
    return {target / "expected.json": render(build(cases))}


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
