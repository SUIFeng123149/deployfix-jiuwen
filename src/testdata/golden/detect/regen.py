r"""形态识别面（`src/deployfix/intake/locations.py` + `stack_detect.py` + `deploy_detect.py`）
金标的参考侧生成器。

用法（ext4 沙盒里跑，输出写回 D:）：

    python3 testdata/golden/detect/regen.py --out-dir /mnt/d/.new_project/deployfix/testdata/golden/detect

**本域冻三个模块的全部纯逻辑**（一个域，不拆 —— 它们是同一条链：`locations` 归一化入口、
`stack_detect` 认技术栈、`deploy_detect` 定部署形态 + 健康目标，彼此没有循环依赖）：

| 组（`fn`） | 对应的参考实现 | 钉住的判据 |
|---|---|---|
| `looks_like_git_url` | `locations.looks_like_git_url` | 五个 URL 前缀 + `.git` 后缀（本地路径 `.git` 结尾也算） |
| `strip_url_tail` | `locations.strip_url_tail` / `_URL_RE` | URL 开头的输入只取 URL 片段、去掉尾随中英文标点；**本地路径原样保留**（含空格）；`_URL_RE` 认不出时的 `split()[0]` 兜底 |
| `normalize_location` | `locations.normalize_location` | 去首尾空白/反引号/引号、`None`/非字符串/空串 → `None`、只留引号 → `None` |
| `extract_url` | `locations.extract_url` | 自由文本里第一个 URL（全角标点是终止符，半角 `,;()` 不是） |
| `detect_stacks` | `stack_detect.detect_stacks` / `_search_roots` | 标记文件**用 `.exists()` 问**（不是 `is_file`）、常见子目录（仅一层）、`*.csproj` 走 `rglob`、**栈序 = STACK_MARKERS 声明序** |
| `primary_stack` | `stack_detect.primary_stack` | 优先级取自 `models.STACK_PRIORITY`（node > python > go > java > …），空/不认得 → `unknown` |
| `find_compose` | `deploy_detect.find_compose` | 根目录优先、`COMPOSE_NAMES` 名字序、`COMPOSE_DIRS` 子目录序（仅一层） |
| `find_dockerfile` | `deploy_detect.find_dockerfile` | `Dockerfile` > `Containerfile` > 三个变体、常见子目录 |
| `find_script` | `deploy_detect.find_script` | **平台自己的脚本名排前面**（`shellenv.default_script_names`）、根目录先于 `deploy`/`scripts` |
| `find_systemd_units` | `deploy_detect.find_systemd_units` | `*.service` 的 **stem**、根目录 `glob` + `SYSTEMD_DIRS` 递归、两处都显式排序 |
| `find_run_script` | `deploy_detect.find_run_script` | 先按名字找（`find_script`），再退回 `*.sh` → `*.ps1` → `*.bat` 的排序首项 |
| `find_helm_chart` | `deploy_detect.find_helm_chart` | 必须同目录有 `values.yaml` 或 `templates/`；根 → `iterdir` 子目录 → `K8S_MANIFEST_DIRS` 及其子目录 |
| `find_k8s_manifests` | `deploy_detect.find_k8s_manifests` | 只读前 4000 字符、**子串**匹配五种工作负载 kind、跳过 `.` 开头的文件、读失败跳过、`*.yaml` 全部先于 `*.yml` |
| `detect_deploy_method` | `deploy_detect.detect_deploy_method` | 七级优先级 compose > dockerfile > script > systemd > helm > k8s > local > unknown；compose 命中时**照样**回一个 dockerfile |
| `detect_local_kind` | `deploy_detect.detect_local_kind` | local 子类的优先级表（maven > gradle > node > python > go > rust > dotnet > php > make）；`php` 要 `artisan` + `composer.json` **双命中** |
| `detect_local_kinds` | `deploy_detect.detect_local_kinds` | 主组件 + 次级组件（`LOCAL_SUBDIRS` 序）、同 kind 的子目录不重复、`unknown` 不进表 |
| `derive_script_port` | `deploy_detect.derive_script_port` / `_SCRIPT_PORT_PATTERNS` | 两条正则的**先后**、`\d{2,5}` 边界、读失败 → `None` |
| `derive_script_steps` | `deploy_detect.derive_script_steps` | `shellenv.script_argv` 的平台分流 + **项目内相对路径** + `Path(plan.tool).name` 去 `.exe/.cmd/.bat`；跑不了时给"为什么跑不了" |
| `derive_local_steps` | `deploy_detect.derive_local_steps` + `_node_pm`/`_py_pm`/`find_python_entry`/`_make_run_target` | 九个 local 子类各自的建议步骤与端口（用户可见文案逐字） |
| `maven_port` | `deploy_detect._maven_port` | properties / YAML 嵌套两种写法、`#` 注释、`server:` 段被别的键打断就退出、`InetSocketAddress(n)` 兜底、默认 8080 |
| `python_port` | `deploy_detect._python_port` | 四个入口文件的**读取顺序**与 `port\s*[=:]` |
| `node_port` | `deploy_detect._node_dev_port` / `_node_frontend_default` / `_first_port` | 四级证据链：scripts → `.env*` → 入口 `listen()` → 前端框架默认（**只有确属前端才回落默认端口**） |
| `parse_port` | `deploy_detect._parse_port` | `"host:container"` 取宿主端口、`/udp` 这类协议后缀一律拒绝、非数字 head → `None` |
| `derive_health_targets` | `deploy_detect.derive_health_targets` | 每个 service 一条 `HealthTarget`（`model_dump()` 八格）、`healthcheck` 标记、`ports` 先于 `expose`、非 dict 服务行跳过、解析/打开失败静默 `[]` |
| `looks_like_project` | `discover.looks_like_project` | 先归一化再判定：四个 URL 前缀为真；本地路径看 `expanduser().exists()`；`OSError` → False |
| `repo_name` | `discover._repo_name` | 只保留 `[A-Za-z0-9_.-]`、其余折成 `-`、`strip("-.")`、空 → `repo`（克隆缓存目录名） |
| `head_commit` | `discover._head_commit` | `git -C <root> rev-parse HEAD` 的 **argv 逐字** + `rc != 0` / stdout 空 → `None` |
| `clone_repo` | `discover._clone` | 成功 → 没代理就不加告警、走代理加一条（用户可见文案逐字）；失败 → `RuntimeError` 的正文逐字（`（已尝试：…）`） |
| `prepare_project` | `discover.prepare_project` | 本地分支（`resolve`/`is_dir`/`_build_profile`）与 git URL 分支（`APP_DIR/projects/<name>-<sha1[:10]>`、`mkdir`、克隆、失败清理、`dest_dir` 非空 → `FileExistsError`）；错误分支只冻 `<EXC>` + 正文 |
| `parse_workloads` | `k8s_parse.parse_workloads` | 多文档 `\n---\n` 切分、`{{` 跳过、kind 收 WORKLOAD_KINDS、`metadata.name` 缺失跳过、`metadata.namespace or default_ns`、三者去重**保序** |
| `read_ns_override` | `k8s_parse.read_ns_override` | 四个候选路径的**顺序**、只认非空字符串、解析失败/读不到继续下一个 |
| `split_docs` | `k8s_parse._split_docs` | `\n---\n` 切分 + 丢掉空白片段；读不到 → `[]` |

**注入面（本域读的"机器"，全部成对 `finally` 还原 + `_assert_restored()` 自检器）**：
**假文件系统**（`Path.exists` / `is_file` / `is_dir` / `iterdir` / `glob` / `rglob` /
`read_text` / `open` / `read_bytes` / `resolve` / `expanduser` / `mkdir` + `shutil.rmtree`）、
假 `shutil.which`（`shellenv` 用它挑解释器）、
假 `sys.platform`（参考实现的 `find_script(platform_name=None)` 与 `_is_windows()` 都读它）、
假 `deploy_detect.yaml` **与假 `k8s_parse.yaml`**（两个模块级名字各换一份"只回答用例声明的
解析结果"的替身）、**假 `subprocess.run`**（`git rev-parse`：argv/timeout 逐字进 `calls`）、
**假 `netproxy.clone`**（URL + 落点 + 该次直连尝试的 argv 全进 `calls`）、
假 `discover.config.APP_DIR`（克隆缓存根）、假 `Path.home` 语义（`expanduser` 的 `~` 落点）。
**一次真子进程、一次真网络、一次真读盘、一次真写盘都没有。**

**P2 第十七块补的第 5 条纪律（`discover` 本机面）**：这一半会 **`git clone`（出网）** 与
**起子进程（`git rev-parse`）**，所以参考侧把它们换成假件；Go 侧同名的两道**生产闸门**
（`DEPLOYFIX_INTAKE_ALLOW_CLONE` / `…ALLOW_SUBPROCESS`，默认关着）**不进本域契约**：
金标重放走的是**注入的假件**（= 任务里说的"开着时走真原语（假件）"那一档），
"闸门关着时一个原语都不碰"由 `internal/intake` 的单测与真机验收单独钉。

**四条纪律**：

1. **枚举顺序不是契约**（docs §10.4 第 53 条）：`iterdir` / `glob` / `rglob` 的返回顺序在真机上
   就是文件系统顺序 —— 参考实现在**每一个会把结果拿去判断的地方**都写了 `sorted()`，本域的假件
   按用例里的**声明序**返回；`_maven_port` 的 `rglob("application*.yml")` 是**少数没排序**的地方，
   所以那几组用例一律只放**一个**匹配文件（顺序敏感的地方不冻结，只冻结"找到了哪个"）。
2. **`Path.glob` 与 `glob.glob` 的隐藏文件语义不同**（实测：`pathlib` 的 `*` **匹配** `.hidden.yaml`，
   `glob.glob` 不匹配）—— 假件按 `pathlib` 的语义实现（`find_k8s_manifests` 里那句
   `f.name.startswith(".")` 因此是**活代码**，有用例钉住）。
3. **`.ps1` 的 `read_bytes`（编码提示）不进 `calls`**：那条读在 `internal/shellenv` 内部，
   已由 `shellenv` 域自己冻住；本域只冻"提示有没有出现"（用例里的 `.ps1` 都是 ASCII/无内容，
   提示恒为空串）。同理，**无扩展名脚本的 shebang 探测**也不进本域（它会真读文件，
   `shellenv` 域已冻）。
4. **报错只冻"给用户看的怎么办"那一半**：本域没有把异常正文带进结果的路径（读失败一律静默
   `None`/`[]`），所以没有 `<EXC>` 掩码。

**暴露出来的两条"参考实现怪癖"（照抄）**：

- `find_k8s_manifests` 的 kind 判据是**子串**：`kind: DeploymentConfig` 也算 Deployment。
- `DefaultScriptNames` 把**另一个平台**的脚本名也追加在列表里（只是排在后面）—— 于是在 Linux 上
  只有 `deploy.ps1` 的项目照样会被判成 `script` 形态。

**Go 侧对位的包**：`internal/intake`（`locations.go` / `stack.go` / `detect.go` / `ports.go` /
`steps.go` / `health.go`）。
"""
from __future__ import annotations

import argparse
import contextlib
import fnmatch
import json
import pathlib
import subprocess
import sys

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]
sys.path.insert(0, str(ROOT.parent / "python-reference"))   # `_ref`（参考实现已归档）
from _ref import ensure_on_path  # noqa: E402  （找不到会响亮回错，绝不静默）

ensure_on_path()

from deployfix import netproxy as NP  # noqa: E402
from deployfix import shellenv as SE  # noqa: E402
from deployfix.intake import deploy_detect as DD  # noqa: E402
from deployfix.intake import discover as DIS  # noqa: E402
from deployfix.intake import k8s_parse as KP  # noqa: E402
from deployfix.intake import locations as LOC  # noqa: E402
from deployfix.intake import stack_detect as SD  # noqa: E402
from deployfix.models import ProjectProfile as PP  # noqa: E402

DEFAULT_ROOT = "/proj"
DEFAULT_HOST_PLATFORM = "linux"

CALLS: list = []
TREE = None
HOST_PLATFORM = DEFAULT_HOST_PLATFORM
YAML_RESULT = None
YAML_RAISE = False
# P2 第十七块（`discover` 本机面 / `k8s_parse`）新增的"读机器"输入。
YAML_BY_TEXT: dict = {}
YAML_RAISE_TEXTS: set = set()
HOME_DIR = "/home/tester"
APP_DIR = "/home/tester/.deployfix"
RUNNER: dict = {}
RUNNER_RAISE = ""
RUNNER_BY_ARGV: dict = {}
CLONE_RESULT: dict = {}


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


# ── 假文件系统 ────────────────────────────────────────────────────────────────
class Tree:
    """一棵只读的假文件系统树。

    用例里的 `fs` 段：`dirs`（目录）/ `files`（文件，内容为空 → 读会失败）/
    `read`（文件 + 文本内容）。**`iterdir`/`glob`/`rglob` 的顺序 = 声明序**。
    """

    def __init__(self, case: dict) -> None:
        spec = case.get("fs") or {}
        self.kind: dict[str, str] = {}
        self.order: list[str] = []
        self.content: dict[str, str] = {}
        self.extra_exists: set[str] = set()
        for path in spec.get("dirs") or []:
            self._put(str(path), "dir")
        for path in spec.get("files") or []:
            self._put(str(path), "file")
        for path, text in (spec.get("read") or {}).items():
            self.content[str(path)] = str(text)
            self._put(str(path), "file")
        # `exists`："存在但既不是文件也不是目录"（只有 `.exists()` 说是）——
        # `detect_stacks` 用的正是这一问法，所以这条得能表达出来。
        for path in spec.get("exists") or []:
            self.extra_exists.add(str(path).rstrip("/") or "/")

    def _put(self, path: str, kind: str) -> None:
        path = path.rstrip("/") or "/"
        if path not in self.kind:
            self.order.append(path)
        self.kind[path] = kind

    def _children(self, path: str) -> list:
        prefix = (path.rstrip("/") or "") + "/"
        return [item for item in self.order
                if item.startswith(prefix) and "/" not in item[len(prefix):]]

    def exists(self, path: str) -> bool:
        return path in self.kind or path in self.extra_exists

    def is_file(self, path: str) -> bool:
        return self.kind.get(path) == "file"

    def is_dir(self, path: str) -> bool:
        return self.kind.get(path) == "dir"

    def listdir(self, path: str) -> list:
        return self._children(path)

    def glob(self, base: str, pattern: str, recursive: bool = False) -> list:
        base = base.rstrip("/") or "/"
        if recursive:
            prefix = base + "/"
            items = [item for item in self.order if item.startswith(prefix)]
        else:
            items = self._children(base)
        return [item for item in items if fnmatch.fnmatch(item.rsplit("/", 1)[-1], pattern)]

    def text(self, path: str) -> str:
        if path in self.content:
            return self.content[path]
        raise FileNotFoundError(2, "No such file or directory", path)


class _FakeHandle:
    def __init__(self, data: bytes) -> None:
        self.data = data

    def read(self, _size: int = -1) -> object:
        if isinstance(self.data, bytes):
            data, self.data = self.data, b""
            return data
        data, self.data = self.data, ""
        return data

    def readline(self, size: int = -1) -> object:
        data = self.read()
        return data[:size] if size and size > 0 else data

    def close(self) -> None:
        return None

    def __enter__(self):
        return self

    def __exit__(self, *exc) -> bool:
        return False


# ── 假 Path 方法 ──────────────────────────────────────────────────────────────
def _fake_exists(self) -> bool:
    CALLS.append({"exists": str(self)})
    return TREE.exists(str(self))


def _fake_is_file(self) -> bool:
    CALLS.append({"file": str(self)})
    return TREE.is_file(str(self))


def _fake_is_dir(self) -> bool:
    CALLS.append({"is_dir": str(self)})
    return TREE.is_dir(str(self))


def _fake_iterdir(self):
    CALLS.append({"iterdir": str(self)})
    return [pathlib.Path(item) for item in TREE.listdir(str(self))]


def _fake_glob(self, pattern, **kwargs):
    CALLS.append({"glob": [str(self), str(pattern)]})
    return [pathlib.Path(item) for item in TREE.glob(str(self), str(pattern))]


def _fake_rglob(self, pattern):
    CALLS.append({"rglob": [str(self), str(pattern)]})
    return [pathlib.Path(item) for item in TREE.glob(str(self), str(pattern), recursive=True)]


def _fake_read_text(self, encoding=None, errors=None):
    CALLS.append({"read": str(self)})
    return TREE.text(str(self))


def _fake_read_bytes(self) -> bytes:
    # 刻意**不进 calls**：这条读（`.ps1` 的编码提示）在 Go 侧发生在 `internal/shellenv`
    # 内部，已由 `shellenv` 域冻住；本域只冻"提示有没有出现"（见文件头纪律 3）。
    return TREE.text(str(self)).encode("utf-8")


def _fake_open(self, mode="r", buffering=-1, encoding=None, errors=None, newline=None):
    CALLS.append({"open": [str(self), str(mode)]})
    data = TREE.text(str(self))
    return _FakeHandle(data.encode("utf-8") if "b" in str(mode) else data)


# ── P2 第十七块：discover 本机面新增的四个"读/写机器"原语 ──────────────────────
def _fake_resolve(self, strict=False):
    """`Path.resolve()` 也是**读机器**（会 stat 各层父目录解析符号链接）。

    假件按"原样返回"实现：路径**不存在**时 CPython 的 `resolve()` 本来就只做
    `abspath` + `normpath`（不做符号链接解析），本域所有用例的路径都不存在
    （假文件系统里的树没有真身），所以这一条与真实现同结果。
    """
    CALLS.append({"resolve": str(self)})
    return pathlib.Path(str(self))


def _fake_expanduser(self):
    """`Path.expanduser()`：`~` 落点由用例声明（`home`），**不进真 HOME**。"""
    CALLS.append({"expanduser": str(self)})
    text = str(self)
    if text == "~":
        return pathlib.Path(HOME_DIR)
    if text.startswith("~/"):
        return pathlib.Path(HOME_DIR + text[1:])
    return pathlib.Path(text)


def _fake_mkdir(self, mode=0o777, parents=False, exist_ok=False):
    """`Path.mkdir(parents=True, exist_ok=True)`：只记调用，**不真建目录**。"""
    CALLS.append({"mkdir": [str(self), bool(parents), bool(exist_ok)]})
    return None


def fake_rmtree(path, ignore_errors=False, **kwargs):
    """`shutil.rmtree(dest, ignore_errors=True)`（克隆失败后的半成品清理）。"""
    CALLS.append({"rmtree": [str(path), bool(ignore_errors)]})
    return None


def fake_subprocess_run(argv, **kwargs):
    """假 `subprocess.run`：只回答用例声明的 rc/stdout（argv 与 timeout **逐字**进 calls）。

    `capture_output` / `text` / `errors` / `check` 是**调用约定**（Go 侧的注入点签名就是
    这套约定），不逐条进契约 —— 冻的是"跑了哪条命令、给了多少超时"。

    P2 第十八块起支持**按 argv 回答**（`runner_by_argv`）：`prepare_project(dest_dir=…)` 的
    复用判定（`reuse.same_origin` → `reuse.git_facts`）会连问五条 `git -C …` 命令，
    一份 `runner` 答不了它们 —— 而旧的 302 条用例仍然只声明 `runner`（逐字节未变）。
    """
    key = " ".join(str(item) for item in argv)
    CALLS.append({"run": [str(item) for item in argv], "timeout": int(kwargs.get("timeout") or 0)})
    if RUNNER_RAISE == "timeout":
        raise subprocess.TimeoutExpired(cmd=argv, timeout=kwargs.get("timeout"))
    if RUNNER_RAISE == "oserror":
        raise OSError("runner 起不来（金标里冻结的异常分支）")
    return _FakeCompleted(RUNNER_BY_ARGV.get(key) or RUNNER)


class _FakeCompleted:
    """`subprocess.CompletedProcess` 的子集（`_head_commit` 只读 returncode / stdout）。"""

    def __init__(self, spec: dict) -> None:
        self.args = spec.get("args") or []
        self.returncode = int(spec.get("returncode") or 0)
        self.stdout = str(spec.get("stdout") or "")
        self.stderr = str(spec.get("stderr") or "")


def fake_netproxy_clone(url, dest, *, say=None, **kwargs):
    """假 `netproxy.clone`：**不 clone 任何东西**，只回答用例声明的结果。

    `calls` 里记 `{url, dest, argv}`：`argv` 是参考实现自己那份"直连尝试"的命令构造
    （`netproxy._git_argv(url, dest, "")` → `["git", "clone", "--depth", "1", url, dest]`）——
    这样"**是否 `--depth`**"这条也进了契约，而 `--depth` 不在本函数的参数里。
    """
    CALLS.append({"clone": {"url": str(url), "dest": str(dest),
                            "argv": [str(item) for item in NP._git_argv(str(url), str(dest), "")]}})
    return dict(CLONE_RESULT)


# ── 假 yaml / which / sys.platform ───────────────────────────────────────────
class _FakeYAML:
    """`deploy_detect.yaml` / `k8s_parse.yaml` 的替身：只回答用例声明的解析结果（绝不真解析）。

    P2 第十七块起支持**按文本**回答（`yaml_by_text` / `yaml_raise_texts`）—— `discover`
    的 k8s 分支会把**多份清单**喂进来，一份一份地给结果才冻得住"哪一份被跳过了"。
    """

    def __init__(self, error_type) -> None:
        self.YAMLError = error_type

    def safe_load(self, stream):
        text = stream.read() if hasattr(stream, "read") else str(stream)
        CALLS.append({"yaml": str(text)})
        if text in YAML_RAISE_TEXTS:
            raise self.YAMLError("yaml 解析失败（金标里冻结的异常分支）")
        if text in YAML_BY_TEXT:
            return YAML_BY_TEXT[text]
        if YAML_RAISE:
            raise self.YAMLError("yaml 解析失败（金标里冻结的异常分支）")
        return YAML_RESULT


def fake_which(name):
    CALLS.append({"which": str(name)})
    return WHICH.get(str(name))


WHICH: dict = {}


# ── 注入 / 还原 ───────────────────────────────────────────────────────────────
def _snapshot() -> dict:
    return {
        "exists": pathlib.Path.exists,
        "is_file": pathlib.Path.is_file,
        "is_dir": pathlib.Path.is_dir,
        "iterdir": pathlib.Path.iterdir,
        "glob": pathlib.Path.glob,
        "rglob": pathlib.Path.rglob,
        "read_text": pathlib.Path.read_text,
        "read_bytes": pathlib.Path.read_bytes,
        "open": pathlib.Path.open,
        "resolve": pathlib.Path.resolve,
        "expanduser": pathlib.Path.expanduser,
        "mkdir": pathlib.Path.mkdir,
        "rmtree": NP.shutil.rmtree,
        "subprocess_run": subprocess.run,
        "netproxy_clone": NP.clone,
        "which": SE.shutil.which,
        "yaml": DD.yaml,
        "k8s_yaml": KP.yaml,
        "app_dir": DIS.config.APP_DIR,
        "sys_platform": sys.platform,
    }


ORIGINALS = _snapshot()
_REAL_YAML = DD.yaml


@contextlib.contextmanager
def injected(case: dict):
    """把"读这台机器"的输入全换掉，**finally 里逐项还原**（docs §11.1 / §10.4 第 47 条）。"""
    global TREE, HOST_PLATFORM, YAML_RESULT, YAML_RAISE, WHICH
    global YAML_BY_TEXT, YAML_RAISE_TEXTS, HOME_DIR, APP_DIR, RUNNER, RUNNER_RAISE, CLONE_RESULT
    global RUNNER_BY_ARGV
    saved = _snapshot()
    TREE = Tree(case)
    HOST_PLATFORM = str(case.get("host_platform") or DEFAULT_HOST_PLATFORM)
    YAML_RESULT = jsonable(case.get("yaml"))
    YAML_RAISE = bool(case.get("yaml_raise"))
    YAML_BY_TEXT = {str(key): jsonable(value)
                    for key, value in (case.get("yaml_by_text") or {}).items()}
    YAML_RAISE_TEXTS = {str(item) for item in (case.get("yaml_raise_texts") or [])}
    HOME_DIR = str(case.get("home") or "/home/tester")
    APP_DIR = str(case.get("app_dir") or "/home/tester/.deployfix")
    RUNNER = dict(case.get("runner") or {})
    RUNNER_RAISE = str(case.get("runner_raise") or "")
    RUNNER_BY_ARGV = {str(key): dict(value)
                      for key, value in (case.get("runner_by_argv") or {}).items()}
    CLONE_RESULT = dict(case.get("clone_result") or {})
    WHICH = {str(k): str(v) for k, v in (case.get("which") or {}).items()}
    pathlib.Path.exists = _fake_exists
    pathlib.Path.is_file = _fake_is_file
    pathlib.Path.is_dir = _fake_is_dir
    pathlib.Path.iterdir = _fake_iterdir
    pathlib.Path.glob = _fake_glob
    pathlib.Path.rglob = _fake_rglob
    pathlib.Path.read_text = _fake_read_text
    pathlib.Path.read_bytes = _fake_read_bytes
    pathlib.Path.open = _fake_open
    pathlib.Path.resolve = _fake_resolve
    pathlib.Path.expanduser = _fake_expanduser
    pathlib.Path.mkdir = _fake_mkdir
    NP.shutil.rmtree = fake_rmtree
    subprocess.run = fake_subprocess_run
    NP.clone = fake_netproxy_clone
    SE.shutil.which = fake_which
    DD.yaml = _FakeYAML(_REAL_YAML.YAMLError)
    KP.yaml = _FakeYAML(_REAL_YAML.YAMLError)
    DIS.config.APP_DIR = pathlib.Path(APP_DIR)
    sys.platform = HOST_PLATFORM
    try:
        yield
    finally:
        pathlib.Path.exists = saved["exists"]
        pathlib.Path.is_file = saved["is_file"]
        pathlib.Path.is_dir = saved["is_dir"]
        pathlib.Path.iterdir = saved["iterdir"]
        pathlib.Path.glob = saved["glob"]
        pathlib.Path.rglob = saved["rglob"]
        pathlib.Path.read_text = saved["read_text"]
        pathlib.Path.read_bytes = saved["read_bytes"]
        pathlib.Path.open = saved["open"]
        pathlib.Path.resolve = saved["resolve"]
        pathlib.Path.expanduser = saved["expanduser"]
        pathlib.Path.mkdir = saved["mkdir"]
        NP.shutil.rmtree = saved["rmtree"]
        subprocess.run = saved["subprocess_run"]
        NP.clone = saved["netproxy_clone"]
        SE.shutil.which = saved["which"]
        DD.yaml = saved["yaml"]
        KP.yaml = saved["k8s_yaml"]
        DIS.config.APP_DIR = saved["app_dir"]
        sys.platform = saved["sys_platform"]
        TREE = None
        HOST_PLATFORM = DEFAULT_HOST_PLATFORM
        YAML_RESULT = None
        YAML_RAISE = False
        YAML_BY_TEXT = {}
        YAML_RAISE_TEXTS = set()
        HOME_DIR = "/home/tester"
        APP_DIR = "/home/tester/.deployfix"
        RUNNER = {}
        RUNNER_RAISE = ""
        RUNNER_BY_ARGV = {}
        CLONE_RESULT = {}
        WHICH = {}
        CALLS.clear()


def _assert_restored() -> None:
    """收尾自检：**22 个模块级名字**必须都回到开跑前的身份。

    这条是"漏还原"的第一道警报 —— 漏了的话，同一次 pytest 进程里**排在后面的域**
    会拿到假的文件系统 / 假的 sys.platform 而变红，而那种红看起来像"那个域自己坏了"
    （docs §10.4 第 47 / 84 / 91 / 106 条）。
    """
    now = _snapshot()
    leaked = [name for name, value in ORIGINALS.items() if now[name] is not value]
    if TREE is not None:
        leaked.append("TREE")
    if HOST_PLATFORM != DEFAULT_HOST_PLATFORM:
        leaked.append("HOST_PLATFORM")
    if WHICH:
        leaked.append("WHICH")
    if YAML_RESULT is not None or YAML_RAISE:
        leaked.append("YAML_RESULT")
    if YAML_BY_TEXT or YAML_RAISE_TEXTS:
        leaked.append("YAML_BY_TEXT")
    if HOME_DIR != "/home/tester":
        leaked.append("HOME_DIR")
    if APP_DIR != "/home/tester/.deployfix":
        leaked.append("APP_DIR")
    if RUNNER or RUNNER_RAISE or RUNNER_BY_ARGV:
        leaked.append("RUNNER")
    if CLONE_RESULT:
        leaked.append("CLONE_RESULT")
    if leaked:
        raise AssertionError("regen 没有还原这些模块级名字：" + "、".join(leaked))


# ── 逐条用例 ─────────────────────────────────────────────────────────────────
def _root(case: dict) -> pathlib.Path:
    return pathlib.Path(str(case.get("root") or DEFAULT_ROOT))


def _rel(path) -> str | None:
    return str(path) if path is not None else None


def _error_shape(exc: BaseException) -> dict:
    """异常分支的形状：**类名掩码成 `<EXC>`、正文逐字**（docs §10.2）。

    为什么掩类名：Go 的错误类型体系与 Python 完全不同（`ValueError` vs `*intake.Error`），
    而"正文"是**用户看得见的那一半**（`v1_detect` 把它拼进 `识别失败：{exc}`）—— 那一半必须逐字。
    """
    return {"error": "<EXC>", "message": str(exc)}


def _profile(case: dict):
    """把用例里声明的画像 JSON 还原成参考实现的 `ProjectProfile`（`facts_of` / `access_points` 用）。

    这两个函数是**纯函数**（不读机器）—— 所以它们的用例只声明一份画像，`calls` 恒为空。
    """
    return PP(**case["profile"])


def dispatch(case: dict):
    fn = case["fn"]
    if fn == "looks_like_git_url":
        return LOC.looks_like_git_url(str(case.get("location") or ""))
    if fn == "strip_url_tail":
        return LOC.strip_url_tail(str(case.get("text") or ""))
    if fn == "normalize_location":
        return LOC.normalize_location(case.get("location"))
    if fn == "extract_url":
        return LOC.extract_url(str(case.get("text") or ""))
    if fn == "detect_stacks":
        return SD.detect_stacks(_root(case))
    if fn == "primary_stack":
        return SD.primary_stack([str(item) for item in case.get("stacks") or []])
    if fn == "find_compose":
        return _rel(DD.find_compose(_root(case)))
    if fn == "find_dockerfile":
        return _rel(DD.find_dockerfile(_root(case)))
    if fn == "find_script":
        return _rel(DD.find_script(_root(case), platform_name=case.get("platform_name")))
    if fn == "find_systemd_units":
        return list(DD.find_systemd_units(_root(case)))
    if fn == "find_run_script":
        return _rel(DD.find_run_script(_root(case)))
    if fn == "find_helm_chart":
        return _rel(DD.find_helm_chart(_root(case)))
    if fn == "find_k8s_manifests":
        return [str(p) for p in DD.find_k8s_manifests(_root(case))]
    if fn == "detect_deploy_method":
        method, compose, dockerfile = DD.detect_deploy_method(_root(case))
        return [method, _rel(compose), _rel(dockerfile)]
    if fn == "detect_local_kind":
        return DD.detect_local_kind(_root(case))
    if fn == "detect_local_kinds":
        return [[label, kind] for label, kind in DD.detect_local_kinds(_root(case))]
    if fn == "derive_script_port":
        return DD.derive_script_port(pathlib.Path(str(case["script"])))
    if fn == "derive_script_steps":
        steps, port = DD.derive_script_steps(_root(case), platform_name=case.get("platform_name"))
        return [list(steps), port]
    if fn == "derive_local_steps":
        steps, port = DD.derive_local_steps(str(case["kind"]), _root(case))
        return [list(steps), port]
    if fn == "maven_port":
        return DD._maven_port(_root(case))
    if fn == "python_port":
        return DD._python_port(_root(case))
    if fn == "node_port":
        return DD._node_dev_port(_root(case))
    if fn == "parse_port":
        return DD._parse_port(case.get("spec"))
    if fn == "derive_health_targets":
        compose = case.get("compose")
        targets = DD.derive_health_targets(
            pathlib.Path(str(compose)) if compose is not None else None,
            str(case.get("stack") or "unknown"))
        return [target.model_dump() for target in targets]
    # ── P2 第十七块：`discover` 的本机面 + `k8s_parse` ────────────────────────
    if fn == "looks_like_project":
        return DIS.looks_like_project(str(case.get("location") or ""))
    if fn == "repo_name":
        return DIS._repo_name(str(case.get("url") or ""))
    if fn == "head_commit":
        try:
            return DIS._head_commit(_root(case))
        except Exception as exc:                      # noqa: BLE001 —— 冻结"异常会冒泡"这条
            return _error_shape(exc)
    if fn == "clone_repo":
        notes: list = []
        try:
            DIS._clone(str(case.get("url") or ""), pathlib.Path(str(case.get("dest") or "")),
                       notes=notes)
        except Exception as exc:                      # noqa: BLE001 —— 失败分支是用户可见文案
            return {**_error_shape(exc), "notes": notes}
        return {"notes": notes}
    if fn == "prepare_project":
        dest_dir = case.get("dest_dir")
        try:
            profile = DIS.prepare_project(str(case.get("location") or ""), dest_dir)
        except Exception as exc:                      # noqa: BLE001 —— 同上
            return _error_shape(exc)
        return profile.model_dump()
    if fn == "parse_workloads":
        files = [pathlib.Path(str(item)) for item in case.get("files") or []]
        return KP.parse_workloads(files, default_ns=str(case.get("default_ns") or "default"))
    if fn == "read_ns_override":
        return KP.read_ns_override(_root(case))
    if fn == "split_docs":
        path = pathlib.Path(str(case.get("path") or ""))
        return list(KP._split_docs(path))
    if fn == "facts_of":
        return DIS.facts_of(_profile(case))
    if fn == "access_points":
        return DIS.access_points(_profile(case))
    # ── P2 第十九块：`discover.refresh_facts`（刷新面：`_STALE_WHEN_READY` 三条告警的撤销）──
    if fn == "refresh_facts":
        return _refresh_facts(case)
    raise AssertionError(f"未知 fn：{fn}")


def _refresh_facts(case: dict):
    """`refresh_facts(profile)` 的两种形态：

    - 只给 `profile`（`_STALE_WHEN_READY` 的撤销是纯函数那一档）；
    - 给 `profile` + `fs`（走 `_build_profile` 重新探测一次 —— 假文件树）。

    返回**前后两份**画像（`before` / `after`）—— 这样"原样返回"与"只改了几个字段"
    两种结果都能逐字冻住（`model_copy` 出来的是一份新对象，值相同）。
    """
    profile = _profile(case)
    before = profile.model_dump()
    after = DIS.refresh_facts(profile)
    return {"before": before, "after": after.model_dump()}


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
        "GIT_URL_PREFIXES": list(LOC.GIT_URL_PREFIXES),
        "URL_STOP": LOC.URL_STOP,
        "URL_TRAILING": LOC._TRAILING,
        "STALE_WHEN_READY": list(DIS._STALE_WHEN_READY),
        "STACK_MARKERS": [[name, list(markers)] for name, markers in SD.STACK_MARKERS],
        "STACK_SUBDIRS": list(SD.STACK_SUBDIRS),
        "COMPOSE_NAMES": list(DD.COMPOSE_NAMES),
        "COMPOSE_DIRS": list(DD.COMPOSE_DIRS),
        "DOCKERFILE_DIRS": list(DD.DOCKERFILE_DIRS),
        "DOCKERFILE_NAMES": [DD.DOCKERFILE_NAME, DD.CONTAINERFILE_NAME,
                             *DD.DOCKERFILE_VARIANTS],
        "SCRIPT_DIRS": list(DD.SCRIPT_DIRS),
        "SYSTEMD_DIRS": list(DD.SYSTEMD_DIRS),
        "K8S_MANIFEST_DIRS": list(DD.K8S_MANIFEST_DIRS),
        "K8S_KIND_MARKERS": list(DD.K8S_KIND_MARKERS),
        "LOCAL_MARKERS": [[name, list(markers)] for name, markers in DD.LOCAL_MARKERS],
        "LOCAL_SUBDIRS": list(DD.LOCAL_SUBDIRS),
        "PYTHON_ENTRIES": list(DD.PYTHON_ENTRIES),
        "NODE_ENV_FILES": list(DD._NODE_ENV_FILES),
        "NODE_ENTRY_FILES": list(DD._NODE_ENTRY_FILES),
        "NODE_FRONTEND_DEFAULTS": [[name, port] for name, port in DD._NODE_FRONTEND_DEFAULTS],
        "NODE_FRONTEND_CONFIGS": [[name, port] for name, port in DD._NODE_FRONTEND_CONFIGS],
        # P2 第十七块：`k8s_parse` 的工作负载 kind 表（**声明序**就是"算不算工作负载"的判据）。
        "WORKLOAD_KINDS": list(KP.WORKLOAD_KINDS),
        # 刻意不冻 `SCRIPT_NAMES` / `WINDOWS_SCRIPT_NAMES`：它们在参考实现里是**死常量**
        # （`find_script` 走的是 `shellenv.default_script_names`），Go 侧照旧不搬。
    }
    _assert_restored()
    return {"note": "由 regen.py 跑参考实现生成（文件系统（exists/is_file/is_dir/iterdir/glob/"
                    "rglob/read_text/open/read_bytes/resolve/expanduser/mkdir + shutil.rmtree）/ "
                    "shutil.which / sys.platform / deploy_detect.yaml / k8s_parse.yaml / "
                    "subprocess.run（git rev-parse）/ netproxy.clone / config.APP_DIR 全是注入的，"
                    "**不读本机状态、不起子进程、不出网**）。"
                    "枚举顺序不是契约：假件按用例声明序返回，参考实现自己排序的地方才排序。"
                    "**不要手改**", **out}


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
