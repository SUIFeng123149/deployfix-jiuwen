"""组件模板 / 脚手架（`src/deployfix/intake/scaffold.py`，678 行）金标的参考侧生成器。

用法（ext4 沙盒里跑，输出写回 D: 权威副本）：

  python3 testdata/golden/templates/regen.py \
      --out-dir /mnt/d/.new_project/deployfix/testdata/golden/templates

**本域冻 `intake/scaffold.py` 的模板面 + 生成面**（它是 `/api/meta` 那块唯一缺的拼图）：

| 组（`fn`） | 对应的参考实现 | 钉住的判据 |
|---|---|---|
| `load_templates` | `load_templates` / `_TEMPLATE_DIR` | 目录按**文件名排序**取 `*.toml`、目录不存在/为空的**文案**、目录内容**真读**（只数次数、不进 calls） |
| `template_from_toml` | `template_from_toml` / `_declarative_builder` | `hook` / `service`（镜像取自 `services/registry.py` 单一事实来源）/ 缺字段的兜底 / 报错文案 |
| `registry` | 模块级 `TEMPLATES` + `validate_templates(TEMPLATES)` | 16 个模板的**原始字段**（含 `Param` 的 10 个字段）与 `public()` 视图 |
| `catalog` | `template_catalog` | `/api/meta` 的 `templates` 段（**行序与每行的键序都是契约**） |
| `preview` | `Template.build(default_params(tpl))` | 每个模板的**逐字文件内容**、`file_order`、镜像/端口/健康地址/资源/notes |
| `match` | `match_templates` / `find_template` / `_exact_hit` | ASCII 词边界 vs CJK 子串、得分、按 (-score, key) 排序 |
| `validate_templates` | `validate_templates` | key 重复 / 空别名 / 别名过短（ASCII 3、CJK 2）/ 别名冲突 / 跨模板子串包含（**逐字文案**） |
| `param_public` | `Param.public` | 密值 `default` 一律不回传、`type` 的三档、`env` 的兜底、`save_hint` 的默认话术 |
| `validate_params` | `validate_params` | 必填 / 选项合法性（**逐字文案**） |
| `split_params` | `split_params` | 密值换成 `${ENV}` 引用、公开值原样 |
| `default_workspace` | `default_workspace` | `[scaffold].workspace` 或 `~/deployfix-workspace`，**`~` 展开是注入的** |
| `read_meta` | `read_meta` | 缺失/损坏/不是 dict → `{}`；成功原样回 |
| `generate_project` | `generate_project` + `_start_script` | 落盘清单与**顺序**、密值只进敏感目录、`start.sh`/`start.ps1`/`SECRETS.md`/README 追加、`.deployfix-scaffold.json` 的逐字内容、非空目录的报错文案 |
| `generate_with_llm` | `generate_with_llm` / `_extract_yaml` / `_facts_from_compose` | LLM 兜底的**全部纯逻辑**（prompt 拼装 + `text[:600]` 截断、围栏提取、facts 提取、slug、落盘）；gateway 与 yaml 都是**注入的**（金标里一次真连接都没有） |

**注入面（本域读/写的"机器"）**

| 假件 | 对应的真读写点 |
|---|---|
| 假文件系统（`Tree`） | `Path.read_text` / `is_dir` / `exists` / `glob` / `iterdir` / `mkdir` / `write_text` |
| 假 `Path.expanduser` | `~` 展开（HOME 属于跑测试那台机器）—— **`os.environ` 不用注入**：整条 `Path.expanduser` 都被换掉了（`os.environ` 那一路在 CPython 里只是 `Path.expanduser` 的实现细节，仍然注入一个假 `environ` 只会让 ruff 报 `B003`、契约上也没有观测点） |
| 假 `secrets_store.load` / `save` | 敏感值仓（读写 `~/.deployfix/secrets/`）；`slug_for` 是**纯函数**故不注入（§10.4 第 87 条） |
| 假 `services.compose.resolve_compose` | compose 命令探测（**真跑子进程**）；另有一条用例让它抛异常，冻住 `docker compose` 那条兜底 |
| 假 gateway（`generate_with_llm(gateway=…)` 的**真入参**） | LLM 网关（**真出网**）；`(messages, temperature)` 逐字进 `calls` |
| 假 `yaml.safe_load` | PyYAML（Go 侧是注入点 `YAMLLoader`：Go 没有 YAML 解析器） |

**四条纪律**（与 `toolchain` 域同源）：

1. **放行的仓库数据文件要单独计数**（§10.4 第 68 / 84 条）：`src/deployfix/intake/templates/*.toml`
   是**单一事实来源**、Go 侧读它的 embed 副本 —— 假文件系统对它**例外放行**（真读、不进 `calls`），
   只把 `is_dir` / `glob` / `read` 的**次数**记进结果。假掉它 = 整张注册表变空 = 一切结论都塌。
2. **注入成对 `finally` 还原**（§11.1 / §10.4 第 47 条）：本域动了 12 个模块级名字 + 本文件自己的
   `TREE` / `SECRETS` / `COMPOSE` / `GATEWAY_CONTENT` / `YAML_RESULT`；收尾的 `_assert_restored()`
   拿导入期的**身份**逐个比 —— 漏一个立刻在**本域**炸（`templates` 在字母序上排在 `toolchain`
   之前，泄漏会打到 `toolchain` —— 那看起来像"那个域自己坏了"）。
3. **报错只冻"给用户看的怎么办"那一半**（§10.2）：异常**类名前缀**一律掩码成 `<EXC>`，
   消息正文逐字保留（`TemplateError` 也被掩码 —— 它是 `ValueError` 的子类，类名是实现细节）。
4. **`calls` 是"读了哪些机器"的清单**（§10.4 第 87 条）：`template_catalog` / `match_templates` /
   `validate_templates` 这些**纯函数**一个 `calls` 都不该有；有的话就是注入点设计错了。

**Go 侧对位的包**：`internal/intake`（`intake.go` / `value.go` / `toml.go` / `hook.go` /
`match.go` / `catalog.go` / `generate.go` / `llm.go` / `system.go`）。
"""
from __future__ import annotations

import argparse
import contextlib
import dataclasses
import fnmatch
import hashlib
import json
import pathlib
import re
import sys
import types

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]
sys.path.insert(0, str(ROOT.parent / "python-reference"))   # `_ref`（参考实现已归档）
from _ref import ensure_on_path  # noqa: E402  （找不到会响亮回错，绝不静默）

ensure_on_path()

import yaml  # noqa: E402

from deployfix import secrets_store as SS  # noqa: E402
from deployfix.intake import scaffold as S  # noqa: E402
from deployfix.services import compose as COMPOSE  # noqa: E402

HOME_DIR = "/home/tester"
DEFAULT_SAVE_PATH = "/home/tester/.deployfix/secrets/ws-minio.env"
SECRETS_DIR = pathlib.Path("/fake/secrets")

# 放行的仓库数据文件（单一事实来源；Go 读 embed 副本）
REAL_TPL_DIR = S._TEMPLATE_DIR
TEMPLATE_RESOURCES = tuple(sorted(path.name for path in REAL_TPL_DIR.glob("*.toml")))

CALLS: list = []
READS = {"dir": 0, "glob": 0, "read": 0}
TREE = None                    # 当前用例的假文件系统
SECRETS: dict = {}             # 当前用例的"敏感目录里已经存了什么"
COMPOSE_RESULT: list = []      # 当前用例的 compose 命令（真实现会跑子进程）
GATEWAY_CONTENT = ""           # 当前用例的假 LLM 返回
GATEWAY_RAISE = ""             # 当前用例的假 LLM 网关要不要抛
YAML_RESULT: object = None     # 当前用例的假 YAML 解析结果
YAML_RAISE = False             # 当前用例的假 YAML 解析器要不要抛

_EXC_TYPES = {
    "OSError": OSError,
    "RuntimeError": RuntimeError,
    "KeyError": KeyError,
    "ValueError": ValueError,
    "TypeError": TypeError,
    "FileNotFoundError": FileNotFoundError,
    "FileExistsError": FileExistsError,
    "PermissionError": PermissionError,
    "AttributeError": AttributeError,
    "IndexError": IndexError,
    "UnicodeDecodeError": UnicodeDecodeError,
    "TemplateError": S.TemplateError,
}

# 异常**类名前缀**掩码表（docs §10.2）。`TemplateError` 也是 `ValueError` 的子类 —— 类名属实现细节。
_EXC_NAMES = tuple(_EXC_TYPES)
_MASK_EXC_RE = re.compile(r"\b(" + "|".join(_EXC_NAMES) + r"): ")


def mask_exc(text: str) -> str:
    """把 `TemplateError: boom` 掩码成 `<EXC>: boom`（消息正文逐字保留）。"""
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


def sha256_text(text: str) -> str:
    return hashlib.sha256(str(text).encode("utf-8")).hexdigest()


# ── 假文件系统 ────────────────────────────────────────────────────────────────
class Tree:
    """一棵**可变**的假文件系统树（`generate_project` 会 mkdir / write_text）。

    用例里的 `fs` 段：`dirs`（目录）/ `files`（文件）/ `read`（文件 + 文本内容）。

    `iterdir` 的顺序 = 声明（或创建）顺序 —— 真机上那是文件系统顺序、本来就不确定；
    参考实现只问"有没有东西"（`any(iter(root.iterdir()))`），所以顺序不进契约。
    """

    def __init__(self, case: dict) -> None:
        spec = case.get("fs") or {}
        self.kind: dict[str, str] = {}
        self.order: list[str] = []
        self.content: dict[str, str] = {}
        for path in spec.get("dirs") or []:
            self._put(str(path), "dir")
        for path in spec.get("files") or []:
            self._put(str(path), "file")
        for path, text in (spec.get("read") or {}).items():
            self.content[str(path)] = str(text)
            self._put(str(path), "file")

    def _put(self, path: str, kind: str) -> None:
        if path not in self.kind:
            self.order.append(path)
        self.kind[path] = kind

    def children(self, path: str) -> list:
        prefix = path.rstrip("/") + "/"
        return [item for item in self.order
                if item.startswith(prefix) and "/" not in item[len(prefix):]]

    def exists(self, path: str) -> bool:
        return path in self.kind

    def is_dir(self, path: str) -> bool:
        return self.kind.get(path) == "dir"

    def mkdir(self, path: str, parents: bool = False, exist_ok: bool = False) -> None:
        if self.is_dir(path) and not exist_ok:
            raise FileExistsError(17, "File exists", path)
        if parents:
            for parent in reversed(list(pathlib.PurePosixPath(path).parents)):
                text = str(parent)
                if text not in ("", "/", "."):
                    self._put(text, "dir")
        self._put(path, "dir")

    def write_text(self, path: str, data: str) -> None:
        self._put(path, "file")
        self.content[path] = str(data)

    def glob(self, pattern: str) -> list:
        return sorted(item for item in self.order if fnmatch.fnmatch(item, pattern))


def _is_exempt(path: str) -> bool:
    """放行的仓库数据文件（模板目录）—— 真读、不进 calls，只数次数。"""
    text = str(path)
    real = str(REAL_TPL_DIR)
    return text == real or text.startswith(real + "/")


# ── 注入面 ───────────────────────────────────────────────────────────────────
def _snapshot() -> dict:
    return {
        "read_text": pathlib.Path.read_text,
        "is_dir": pathlib.Path.is_dir,
        "exists": pathlib.Path.exists,
        "iterdir": pathlib.Path.iterdir,
        "mkdir": pathlib.Path.mkdir,
        "write_text": pathlib.Path.write_text,
        "glob": pathlib.Path.glob,
        "expanduser": pathlib.Path.expanduser,
        "ss_load": SS.load,
        "ss_save": SS.save,
        "compose": COMPOSE.resolve_compose,
        "yaml_load": yaml.safe_load,
    }


ORIGINALS = _snapshot()


def _fake_read_text(self, encoding=None, errors=None):
    if _is_exempt(self):
        READS["read"] += 1
        # 走**导入期**的 `Path.read_text`（`Path.open` 本域没换，所以这条不会绕回假件）
        return ORIGINALS["read_text"](self, encoding=encoding, errors=errors)
    key = str(self)
    CALLS.append({"read": key})
    if key in TREE.content:
        return TREE.content[key]
    raise FileNotFoundError(2, "No such file or directory", key)


def _fake_is_dir(self):
    if _is_exempt(self):
        READS["dir"] += 1
        return ORIGINALS["is_dir"](self)
    CALLS.append({"is_dir": str(self)})
    return TREE.is_dir(str(self))


def _fake_exists(self):
    CALLS.append({"exists": str(self)})
    return TREE.exists(str(self))


def _fake_iterdir(self):
    CALLS.append({"iterdir": str(self)})
    return [pathlib.Path(item) for item in TREE.children(str(self))]


def _fake_mkdir(self, mode=0o777, parents=False, exist_ok=False):
    CALLS.append({"mkdir": str(self)})
    return TREE.mkdir(str(self), parents=parents, exist_ok=exist_ok)


def _fake_write_text(self, data, encoding=None, errors=None, newline=None):
    CALLS.append({"write": str(self)})
    TREE.write_text(str(self), str(data))
    return len(str(data))


def _fake_glob(self, pattern):
    if _is_exempt(self):
        READS["glob"] += 1
        return ORIGINALS["glob"](self, pattern)
    CALLS.append({"glob": [str(self), str(pattern)]})
    base = str(self).rstrip("/")
    return [pathlib.Path(item) for item in TREE.glob(f"{base}/{pattern}")]


def fake_expanduser(self):
    """`Path.expanduser()` 的替身（POSIX 上它就是读 `HOME`）。"""
    CALLS.append({"expanduser": str(self)})
    text = str(self)
    if not text.startswith("~"):
        return pathlib.Path(text)
    rest = text[1:]
    return pathlib.Path(HOME_DIR + rest)


def fake_ss_load(slug, *, config=None):
    CALLS.append({"secret_load": str(slug)})
    return dict(SECRETS)


def fake_ss_save(slug, values, *, config=None, merge=True):
    CALLS.append({"secret_save": [str(slug), jsonable(dict(values))]})
    SECRETS.update(dict(values))
    return pathlib.Path(DEFAULT_SAVE_PATH)


def fake_resolve_compose(*, config=None, runner=None):
    CALLS.append({"compose": True})
    if COMPOSE_RESULT is None:
        raise RuntimeError("compose 探测失败（金标里冻结的异常分支）")
    return list(COMPOSE_RESULT)


class _FakeMessage:
    def __init__(self, content: str) -> None:
        self.content = content


class _FakeGateway:
    """假 LLM 网关（**真入参**：`generate_with_llm(gateway=…)`）。

    把 `(messages, temperature)` 逐字记进 calls —— 于是"prompt 怎么拼、截断到几个字符"
    也是契约，而金标里**一次真连接都没有**。
    """

    def __init__(self, content: str, raise_with: str = "") -> None:
        self.content = content
        self.raise_with = str(raise_with or "")

    def chat(self, messages, temperature=None):
        CALLS.append({"chat": [jsonable(messages), temperature]})
        if self.raise_with:
            raise _raise_from(self.raise_with)
        return types.SimpleNamespace(content=GATEWAY_CONTENT)


def fake_yaml_load(text):
    CALLS.append({"yaml": str(text)})
    if YAML_RAISE:
        raise ValueError("yaml 解析失败（金标里冻结的异常分支）")
    return YAML_RESULT


@contextlib.contextmanager
def injected(case: dict):
    """把"读/写这台机器"的输入全换掉，**finally 里逐项还原**（§11.1 / §10.4 第 47 条）。"""
    global TREE, SECRETS, COMPOSE_RESULT, GATEWAY_CONTENT, GATEWAY_RAISE, YAML_RESULT, YAML_RAISE
    saved = _snapshot()
    TREE = Tree(case)
    SECRETS = {str(k): str(v) for k, v in (case.get("secrets_store") or {}).items()}
    compose = case.get("compose")
    COMPOSE_RESULT = None if compose in (None, "raise") else [str(item) for item in compose]
    GATEWAY_CONTENT = str((case.get("gateway") or {}).get("content") or "")
    GATEWAY_RAISE = str((case.get("gateway") or {}).get("raise") or "")
    YAML_RESULT = case.get("yaml") if case.get("yaml") is not None else {"_unset": True}
    YAML_RAISE = bool(case.get("yaml_raise"))
    READS.update({"dir": 0, "glob": 0, "read": 0})

    pathlib.Path.read_text = _fake_read_text
    pathlib.Path.is_dir = _fake_is_dir
    pathlib.Path.exists = _fake_exists
    pathlib.Path.iterdir = _fake_iterdir
    pathlib.Path.mkdir = _fake_mkdir
    pathlib.Path.write_text = _fake_write_text
    pathlib.Path.glob = _fake_glob
    pathlib.Path.expanduser = fake_expanduser
    SS.load = fake_ss_load
    SS.save = fake_ss_save
    COMPOSE.resolve_compose = fake_resolve_compose
    yaml.safe_load = fake_yaml_load
    try:
        yield
    finally:
        pathlib.Path.read_text = saved["read_text"]
        pathlib.Path.is_dir = saved["is_dir"]
        pathlib.Path.exists = saved["exists"]
        pathlib.Path.iterdir = saved["iterdir"]
        pathlib.Path.mkdir = saved["mkdir"]
        pathlib.Path.write_text = saved["write_text"]
        pathlib.Path.glob = saved["glob"]
        pathlib.Path.expanduser = saved["expanduser"]
        SS.load = saved["ss_load"]
        SS.save = saved["ss_save"]
        COMPOSE.resolve_compose = saved["compose"]
        yaml.safe_load = saved["yaml_load"]
        TREE = None
        SECRETS = {}
        COMPOSE_RESULT = []
        GATEWAY_CONTENT = ""
        GATEWAY_RAISE = ""
        YAML_RESULT = None
        YAML_RAISE = False
        CALLS.clear()


def _assert_restored() -> None:
    """收尾自检：11 个模块级名字 + 本文件自己的 5 个全局必须都回到开跑前的身份。"""
    now = _snapshot()
    leaked = [name for name, value in ORIGINALS.items() if now[name] is not value]
    for name, value in (("TREE", TREE), ("SECRETS", SECRETS),
                        ("COMPOSE_RESULT", COMPOSE_RESULT),
                        ("GATEWAY_CONTENT", GATEWAY_CONTENT), ("YAML_RESULT", YAML_RESULT)):
        if value not in (None, {}, [], ""):
            leaked.append(name)
    if GATEWAY_RAISE != "" or YAML_RAISE:
        leaked.append("GATEWAY_RAISE/YAML_RAISE")
    if leaked:
        raise AssertionError("regen 没有还原这些模块级名字：" + "、".join(leaked))


# ── 逐条用例 ─────────────────────────────────────────────────────────────────
def param_from_case(spec: dict) -> S.Param:
    return S.Param(
        key=str(spec["key"]),
        label=str(spec.get("label") or spec["key"]),
        default=str(spec.get("default") or ""),
        choices=tuple(str(item) for item in spec.get("choices") or ()),
        kind=str(spec.get("kind") or spec.get("type") or "text"),
        secret=bool(spec.get("secret")),
        env=str(spec.get("env") or ""),
        required=bool(spec.get("required")),
        hint=str(spec.get("hint") or ""),
        save_hint=str(spec.get("save_hint") or ""),
    )


def param_dump(param: S.Param) -> dict:
    return {field.name: jsonable(getattr(param, field.name))
            for field in dataclasses.fields(param)}


def template_dump(tpl: S.Template) -> dict:
    return {
        "key": tpl.key,
        "title": tpl.title,
        "aliases": list(tpl.aliases),
        "category": tpl.category,
        "description": tpl.description,
        "param_raw": [param_dump(param) for param in tpl.params],
        "param_public": [param.public() for param in tpl.params],
    }


def preview_dump(rendered: S.RenderedProject) -> dict:
    return {
        "files": dict(rendered.files),
        "file_order": list(rendered.files),
        "images": list(rendered.images),
        "port": rendered.port,
        "health_url": rendered.health_url,
        "mem_mb": rendered.mem_mb,
        "disk_gb": rendered.disk_gb,
        "notes": list(rendered.notes),
    }


def scaffold_dump(result: S.ScaffoldResult) -> dict:
    root = str(result.root)
    files = {}
    for rel in result.files:
        target = f"{root.rstrip('/')}/{rel}"
        files[rel] = sha256_text(TREE.content.get(target, ""))
    meta_path = f"{root.rstrip('/')}/{S.META_NAME}"
    return {
        "root": root,
        "written": list(result.files),
        "digests": files,
        "project": preview_dump(result.project),
        "secrets_path": str(result.secrets_path) if result.secrets_path else None,
        "secret_vars": list(result.secret_vars),
        "start_hint": result.start_hint,
        "save_hint": result.save_hint,
        "meta": TREE.content.get(meta_path, ""),
    }


def template_for(case: dict) -> S.Template:
    key = case.get("template")
    if key is None:
        raise SystemExit("用例缺 template")            # pragma: no cover
    tpl = S.get_template(str(key))
    if tpl is None:
        raise SystemExit(f"没有这个模板：{key}")        # pragma: no cover
    return tpl


def _opt(case: dict, *names) -> dict:
    """只把用例里**真的写了**的关键字入参传下去（"没写" ≠ "写了 null"）。"""
    return {name: case[name] for name in names if name in case}


#: 会抛异常的 fn（结果折成 `{"value": …, "error": …}`，与 `toolchain` 域的安装面同形）。
RAISING_FNS = frozenset({
    "load_templates", "template_from_toml", "preview", "validate_templates",
    "generate_project", "generate_with_llm",
})


def dispatch(case: dict):
    fn = case["fn"]
    if fn not in RAISING_FNS:
        return _dispatch(case)
    try:
        return {"value": jsonable(_dispatch(case)), "error": None}
    except Exception as exc:                       # noqa: BLE001 —— 用户看到的就是这句话
        return {"value": None, "error": mask_exc(str(exc))}


def _dispatch(case: dict):
    fn = case["fn"]
    if fn == "load_templates":
        def once() -> dict:
            templates = S.load_templates(
                pathlib.Path(str(case["dir"])) if "dir" in case else None)
            return {"keys": [tpl.key for tpl in templates]}

        result = once()
        for _ in range(int(case.get("repeat", 1)) - 1):
            result = once()
        result["repeat"] = int(case.get("repeat", 1))
        result["globs"] = READS["glob"]
        result["reads"] = READS["read"]
        return result
    if fn == "template_from_toml":
        tpl = S.template_from_toml(case["data"], pathlib.Path(str(case["source"])))
        out = template_dump(tpl)
        if case.get("rendered"):
            out["preview"] = preview_dump(tpl.build(S.default_params(tpl)))
        return out
    if fn == "preview":
        if "data" in case:
            tpl = S.template_from_toml(case["data"], pathlib.Path(str(case["source"])))
        else:
            tpl = template_for(case)
        params = case.get("params")
        merged = S.default_params(tpl)
        if params is not None:
            merged = {**merged, **{str(k): str(v) for k, v in params.items()}}
        out = preview_dump(tpl.build(merged))
        out["key"] = tpl.key
        out["title"] = tpl.title
        return out
    if fn == "registry":
        return {"keys": S.template_keys(),
                "templates": [template_dump(tpl) for tpl in S.TEMPLATES]}
    if fn == "catalog":
        return {"rows": S.template_catalog()}
    if fn == "match":
        return [{"key": match.template.key, "alias": match.alias, "score": match.score}
                for match in S.match_templates(case.get("text") or "")]
    if fn == "find":
        tpl = S.find_template(case.get("text") or "")
        return tpl.key if tpl is not None else None
    if fn == "validate_templates":
        templates = tuple(
            S.Template(key=str(item["key"]), title=str(item.get("title") or item["key"]),
                       aliases=tuple(str(alias) for alias in item.get("aliases") or ()),
                       params=(), build=lambda params: None,
                       description="", category="other")
            for item in case.get("templates") or ())
        S.validate_templates(templates)
        return "ok"
    if fn == "param_public":
        return param_from_case(case["param"]).public()
    if fn == "validate_params":
        return S.validate_params(template_for(case), case.get("values"))
    if fn == "split_params":
        public, secrets = S.split_params(template_for(case), case.get("values"))
        return {"public": public, "secrets": secrets}
    if fn == "default_workspace":
        return str(S.default_workspace(*([case["config"]] if "config" in case else [])))
    if fn == "read_meta":
        return S.read_meta(str(case["root"]))
    if fn == "generate_project":
        result = S.generate_project(
            template_for(case), case.get("params"),
            case.get("out_dir"),
            force=bool(case.get("force")),
            config=case.get("config"))
        return scaffold_dump(result)
    if fn == "generate_with_llm":
        result = S.generate_with_llm(
            case.get("text") or "",
            config=case.get("config"),
            gateway=_FakeGateway(GATEWAY_CONTENT, GATEWAY_RAISE),
            out_dir=case.get("out_dir"),
            force=bool(case.get("force")))
        return None if result is None else scaffold_dump(result)
    raise SystemExit(f"未知 fn：{fn}")               # pragma: no cover


def run_case(case: dict) -> dict:
    """跑一条用例 → `{"result": …, "calls": [...]}`（与其余域同形）。"""
    CALLS.clear()
    with injected(case):
        result = dispatch(case)
        calls = jsonable([dict(item) for item in CALLS])
    CALLS.clear()
    return {"result": jsonable(result), "calls": calls}


GROUPS = (
    ("load_cases", "load_templates"),
    ("toml_cases", "template_from_toml"),
    ("registry_cases", "registry"),
    ("catalog_cases", "catalog"),
    ("preview_cases", "preview"),
    ("match_cases", "match"),
    ("validate_cases", "validate_templates"),
    ("params_cases", "params"),
    ("workspace_cases", "workspace"),
    ("meta_cases", "read_meta"),
    ("generate_cases", "generate"),
    ("llm_cases", "generate_with_llm"),
)

#: 资源（16 个模板 TOML）逐字节拷进 Go 包做 embed；sha256 写进 expected.json 防漂移
RESOURCES = TEMPLATE_RESOURCES


def build(cases: dict, res_dir: pathlib.Path) -> dict:
    out: dict = {}
    out["constants"] = {
        "META_NAME": S.META_NAME,
        "TEMPLATE_DIR": REAL_TPL_DIR.name,
        "TEMPLATE_FILES": list(TEMPLATE_RESOURCES),
        "HOOKS": sorted(S.HOOKS),
        "MIN_ASCII_ALIAS": S._MIN_ASCII_ALIAS,
        "MIN_CJK_ALIAS": S._MIN_CJK_ALIAS,
        "SECRET_SAVE_HINT": ("这份值请自行妥善保存：只写到本机敏感目录，"
                             "不写进项目、日志与会话记录"),
        "DEFAULT_WORKSPACE": "~/deployfix-workspace",
        "LLM_PROMPT": S._LLM_PROMPT,
        "PROMPT_TEXT_LIMIT": 600,
        "DEFAULT_COMPOSE": "docker compose",
        "resources_sha256": {name: hashlib.sha256(
            (REAL_TPL_DIR / name).read_bytes()).hexdigest() for name in TEMPLATE_RESOURCES},
        "resources_dir": "internal/intake/templates",
    }
    for cases_group, expected_group in GROUPS:
        out[expected_group] = {case["id"]: run_case(case)
                               for case in cases.get(cases_group, [])}
    _assert_restored()
    return {
        "note": "由 regen.py 跑参考实现生成（`intake/scaffold.py` 的模板面 + 生成面）。"
                "文件系统 / `~` 展开 / `secrets_store.load|save` / "
                "`services.compose.resolve_compose` / LLM gateway / `yaml.safe_load` "
                "全是注入的 —— **不读本机状态、不出网、不起任何子进程、不写用户目录**；"
                "仓库里的 `intake/templates/*.toml` 走真读且只记次数（它是单一事实来源，"
                "假掉它整张注册表就空了）。报错只冻'给用户看的怎么办'那一半，"
                "异常类名前缀掩码成 `<EXC>`。**不要手改**",
        **out,
    }


def render(expected: dict) -> str:
    return json.dumps(expected, ensure_ascii=False, indent=2, sort_keys=True) + "\n"


def copy_resources(res_dir: pathlib.Path) -> None:
    import shutil

    res_dir.mkdir(parents=True, exist_ok=True)
    for name in RESOURCES:
        shutil.copyfile(REAL_TPL_DIR / name, res_dir / name)


def artifacts(cases: dict, *, out_dir: pathlib.Path | None = None,
              res_dir: pathlib.Path | None = None) -> dict:
    target = pathlib.Path(out_dir) if out_dir else HERE
    # 资源落点按 `--out-dir` 推（`<root>/testdata/golden/templates` → `<root>/internal/intake/templates`），
    # 于是"在沙盒里跑、写回 D: 权威副本"是默认行为。
    base = (pathlib.Path(res_dir) if res_dir
            else target.parents[2] / "internal" / "intake" / "templates")
    files = {target / "expected.json": render(build(cases, base))}
    # 资源表也进 `artifacts`：`--check` 于是能一并验"仓库数据文件的副本有没有漂"
    for name in RESOURCES:
        files[base / name] = (REAL_TPL_DIR / name).read_text(encoding="utf-8")
    return files


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--out-dir", default=str(HERE))
    ap.add_argument("--res-dir", default="")
    ap.add_argument("--check", action="store_true")
    opts = ap.parse_args()

    res_dir = pathlib.Path(opts.res_dir) if opts.res_dir else (
        pathlib.Path(opts.out_dir).parents[2] / "internal" / "intake" / "templates")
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
        f"；资源表 {len(RESOURCES)} 个已拷到 {res_dir}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
