r"""`setupwizard/*` 金标的参考侧生成器（P5 —— `setup_wizard.py` 整模块迁移）。

用法（**在 ext4 沙盒里跑**，输出写回 D: 权威副本）：

    # 一致性检查（内循环最常用 —— 走 inner.sh；别手敲 uv run：那会去校验/同步依赖）
    bash /mnt/d/.new_project/_scratch/inner.sh regen setupwizard

    # 重新生成（改完 cases.json 或参考实现之后）
    bash /mnt/d/.new_project/_scratch/inner.sh regen setupwizard \
        --out-dir /mnt/d/.new_project/deployfix/testdata/golden/setupwizard

Go 侧对位的包是 `internal/setupwizard`：守卫在 `assembly_test.go`，重放在 `golden_test.go`。

**这一层冻的是什么**（判据 | 参考实现 | 冻住的是）：

| 判据 | 参考实现 | 冻住的是 |
|---|---|---|
| 平台归一 | `os_key` | `darwin/mac/macos/osx` → `macos`、`win*` → `windows`、其余 → `linux`（含空串/None/带空白） |
| 后端规格表 | `_backend_spec` / `_backend_row` | **数据表真身**（`services/container_backends.toml` 的 title/licensing/install/note 与键序）+ `_backend_row` 的两支（选中的在 `container` 本身、其余在 `candidates`；**参考实现里没人调它**，见下） |
| 装后端的计划 | `provisioning_plan` | `os_key → install[os]` 取命令、**三条件**（有配方 / 首 token 在 PATH 上 / 不需要提权）、`sudo` 子串与 `windows+docker`、`macos+cask` 两条提权规则、**逐字 detail**（四条分支）、`to_dict` 的 **8 键键序**；`which` 的**调用个数与顺序**进 `calls` |
| 起后端的计划 | `start_plan` | macOS 的 `["open","-a","Docker"]`、**Windows+docker 只认真实 exe**（`.exe` 后缀 + `os.path.isfile`，**解析不到就回 None、绝不退到别名**）、探测失败/空路径/非 exe/文件不在 四档；windows+docker 那一支**不查 PATH**（`calls` 为空） |
| LLM 就绪度 | `llm_step` | ok/warn/block 三档的**逐字 detail 与 actions**（含 `help:` 的 URL）、`online` 的判定（名字不是 ollama 且 `configured`）、交互写 key 的两条异常路（空答案=不写、写失败=**只把原因缀在 detail 上**）、`applied`/`changed` |
| 容器后端就绪度 | `container_step` | 五档（守护进程可用含 `｜远程 Docker`／装了没起（启动/提权两条）／完全没装（**从 `missing_capabilities` 的 `install:` 挑**、跳过 `install:vector-extras`））、交互确认的四档（不可用/要提权**都不代跑**、用户取消、真执行）、**逐字话术** |
| 部署前自检 | `selfcheck_step` | 交给 `run_selfcheck` 的 **kwargs**（`project_root=None` / `config` / `auto_fix` / `progress=say`）、`counts` 三档合成 detail、`[:3]` 的 manual 名称与 `actions`、`extra` 三键、`applied=bool(fixed)` |
| 编排 | `run_setup` | 三步的顺序与 `config_path`、`blocked`、**`next` = 前 6 个 action**、`with_selfcheck=False` 少一步、`config=None` 时读 `load_config()`、`system` 一路传下去 |
| 真执行安装 | `run_provision` | `command.split()` 与 `list(command)` 两种入径、`runner` 覆盖 vs `proc.run_text(argv, timeout=…)`、**失败/异常/空输出三档话术**、输出**末 3 行**用 `｜` 连接 |

**注入面**（每一条都是"读机器 / 写盘 / 起子进程 / 出网"）：

| 参考实现里的名字 | 换成 | 进 `calls` 的字段 |
|---|---|---|
| `which`（`provisioning_plan` / `start_plan` / `container_step` 的形参） | 假 which（只认用例列出的名字） | `which` → 被查的名字 |
| `container_env.probe`（`start_plan` 的 `probe_env` 缺省值 + `container_step` 里 `start_plan` 的缺省） | 假探测（按 `probe.desktop_path` 造一个只有 `desktop_path` 的对象；`probe.raise` 档**抛异常**走"探测失败就手动"那条真分支） | `probe` → `true` |
| `os.path.isfile`（Windows+docker 那一支） | 假件（按 `probe.isfile` 回；**只在 `start_plan` 调用期间武装**，免得把无关调用也记进去） | `isfile` → 被查的路径 |
| `config.set_llm_api_key`（`llm_step` 的 `set_key` 缺省值） | 假件（回一个固定路径；`set_key_raises` 档抛） | `set_key` → 用户粘贴的值 |
| `preflight.selfcheck.run_selfcheck` | 假件（**喂真 `Report`** ⇒ `counts`/`fixed`/`manual`/`blocked` 走的都是真实现） | `selfcheck` → `{project_root, auto_fix, has_config}`；`say` → 进度回调用例里的 `report.progress` |
| `proc.run_text`（`run_provision` 的缺省 runner） | 假件（按 `proc` 档回 `returncode`/`stdout`/`stderr`） | `run_text` → `[argv, timeout]` |
| `capabilities.build_capabilities`（`run_setup` 的 `build_caps` 缺省值） | 假件（回用例里的 `caps`）—— 是**安全网**：本域每个 `run_setup` 用例都显式注入 `build_caps`，缺了也绝不许走真实现 | `build_caps` → `true` |
| `config.load_config`（`run_setup(config=None)`） | 假件（回用例里的 `load_config`） | `load_config` → `true` |
| `config.CONFIG_FILE`（`SetupResult.config_path`） | 按用例覆写成一个**假路径**（`/home/tester/.config/deployfix/config.toml`） | ——（逐字进 `config_path`） |
| `sys.stdin.isatty`（**CLI 那一层**，不在本模块里） | —— | ——（`interactive` 由用例直接给：本域冻的是"给了 `interactive` 之后怎么走"，不是"怎么判断终端"） |

**一次真子进程、一次真写盘、一次真出网、一次真探测都没有。**
生产闸门（子进程沿用 `DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS`、写盘本层新增
`DEPLOYFIX_SETUPWIZARD_ALLOW_WRITE`）**不进本域契约**：重放走的永远是注入的假件，
"闸门关着时一次都不碰机器"由 `internal/setupwizard/assembly_test.go` 的哨兵单测与真机验收
`acceptance/50` 单独钉。

**三处如实登记的差异**（都写在这里，不靠"看起来一样"）：

1. **死形参/死 helper 照搬不误**：`llm_step(config=…)`、`selfcheck_step(runner=…)`、
   `run_provision(backend, …)` 三处的形参在参考实现函数体里**一次都没被读**；
   `_backend_row` 在参考实现里**没有任何调用点**。Go 侧照搬（保留形参并写明"死形参"）
   并把 `_backend_row` 也冻进本域 —— 它们是这一模块的**既有形状**，不是本轮的改法。
2. **注入面形状**：参考实现的 `which` / `probe_env` / `set_key` / `runner` 都是**函数形参带默认值**，
   Go 没有关键字默认值 ⇒ 它们落在 `Deps`（`LookPath` / `DesktopPath` / `SetLLMAPIKey` / `Run`）
   上，调用点可选覆盖（`RunOptions`）。**`probe_env` 另外收窄成"只抽 `desktop_path`"**：
   参考实现只读 `getattr(env, "desktop_path", "")` 这一格，Go 侧把 `os.path.isfile`
   单独作为 `Deps.IsFile`（保留"真 exe 才认"那条判据）⇒ 两支的**判据与结果都一致**，
   只是注入点的形状更窄。
3. **两条空转判据**（`go-lessons` 第 208/218 条同族，**如实登记、不删代码**）：
   ① `provisioning_plan` 的 `elif manager and which(manager) is None` 支在**当前数据表下不可达**
   （12 条 install 命令里，非提权的那几条首 token 恒等于包管理器名 ⇒ "首 token 找到、包管理器没找到"
   不可能同时成立）；② `container_step` 的 `plan is None` 支同样不可达
   （`missing_capabilities` 给的 `install:<pick>` 只可能落在 docker/podman/nerdctl 三个后端上，
   而这三个后端在三个平台上都有配方）。两支都由 `setupwizard_test.go` 用**注入的假数据表**
   单独钉（金标冻不了它们 —— 真实数据表走不到）。

**敏感值一律掩码**（`_mask()` + `build()` 里的泄漏自查）：本域没有 `<REAL_HOME>` 用例
（`config_file` / 写 key 的落点都是假路径），掩码仍必须被真值喂过。
"""
from __future__ import annotations

import argparse
import contextlib
import json
import os
import pathlib
import sys
import types

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]  # testdata/golden/<域>/regen.py → deployfix/
sys.path.insert(0, str(ROOT.parent / "python-reference"))   # `_ref`（参考实现已归档）
from _ref import ensure_on_path  # noqa: E402  （找不到会响亮回错，绝不静默）

ensure_on_path()

# ── 参考实现（**逐文件 import**，不许 `import deployfix`）──────────────────────
from deployfix import capabilities as CAP  # noqa: E402
from deployfix import config as CFG  # noqa: E402
from deployfix import container_env as CE  # noqa: E402
from deployfix import proc as PROC  # noqa: E402
from deployfix import setup_wizard as M  # noqa: E402
from deployfix.preflight import selfcheck as SC  # noqa: E402

# 本域不拷任何资源文件（`_backend_spec` 读的那份 TOML 由 `services` 域自己的金标冻着：
# 那份文件是**同一个字节副本**，本域只冻"从它派生出什么"）。
RESOURCES: tuple = ()

# ── 记账（`calls`）────────────────────────────────────────────────────────────
CALLS: list = []
PYHOME = str(pathlib.Path.home())
EXE = str(sys.executable)
DEFAULT_HOME = "/home/tester"


def rec(op: str, *payload) -> None:
    """`calls` 记账宏：一条调用 = `{op: 参数}`（一个参数）或 `{op: [参数, …]}`（多个）。"""
    if len(payload) == 0:
        CALLS.append({op: True})
    elif len(payload) == 1:
        CALLS.append({op: jsonable(payload[0])})
    else:
        CALLS.append({op: [jsonable(item) for item in payload]})


# ── 通用小工具（照抄已有域，别改口径）────────────────────────────────────────
def jsonable(value):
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
    pairs = [(home, "<HOME>"), (PYHOME, "<HOME>"), (EXE, "<EXE>")]
    # 解释器在同一个 venv 里的几个名字（`python` / `python3` / `python3.10`）都要掩 ——
    # 谁启动 regen 决定 `sys.executable` 是哪一个（口径照抄 http / wininstall / folderpick 域）。
    interpreter = pathlib.Path(EXE)
    pairs.extend((str(interpreter.parent / stem), "<EXE>")
                 for stem in ("python", "python3",
                              f"python{sys.version_info.major}.{sys.version_info.minor}"))
    with contextlib.suppress(Exception):
        pairs.append((str(interpreter.resolve()), "<EXE>"))
    with contextlib.suppress(Exception):
        import getpass

        pairs.append((str(getpass.getuser()), "<USER>"))
    with contextlib.suppress(Exception):
        import socket

        pairs.append((str(socket.gethostname()), "<HOST>"))
    with contextlib.suppress(Exception):
        import platform as _pl

        pairs.append((str(_pl.node()), "<HOST>"))
    # **按长度倒序**：`.../bin/python` 是 `.../bin/python3` 的前缀（掩码顺序是经典坑）。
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


def _live_sensitive() -> list:
    out = [PYHOME, EXE]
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
    """**显式 put**：键名撞车当场抛（字典静默去重会让自检器失明）。"""
    if key in table:
        raise AssertionError(f"_snapshot 键名撞车：{key}")
    table[key] = value


# ── 假件 ────────────────────────────────────────────────────────────────────

class _FakeEnv:
    """假 `container_env.ContainerEnv`：本模块只读它的 `desktop_path` 一格。"""

    def __init__(self, desktop_path: str):
        self.desktop_path = desktop_path


# Windows+docker 那一支的 `os.path.isfile` 假件：**只在 start_plan 调用期间武装**
# （不武装时回落真实现 —— 那只是读盘，且不记进 calls，不会污染契约）。
_ISFILE = {"armed": False, "value": False, "real": os.path.isfile}


def _fake_isfile(path):
    if _ISFILE["armed"]:
        rec("isfile", str(path))
        return bool(_ISFILE["value"])
    return _ISFILE["real"](path)


def _make_which(case: dict):
    found = [str(name) for name in (case.get("which") or [])]

    def which(name):
        # 记账记的是**被查的名字**（返回值只影响 is not None 这一档）。
        rec("which", str(name))
        return ("/fake/bin/" + str(name)) if str(name) in found else None

    return which


def _make_probe(case: dict):
    probe = case.get("probe") or {}

    def prober():
        rec("probe", True)
        if probe.get("raise"):
            raise RuntimeError("容器环境探测失败")
        return _FakeEnv(str(probe.get("desktop_path") or ""))

    return prober


def _make_say():
    def say(message):
        rec("say", str(message))

    return say


def _make_ask(answer: str):
    def ask(prompt):
        rec("ask", str(prompt))
        return answer

    return ask


def _make_set_key(case: dict):
    path = pathlib.Path(str(case.get("set_key_path") or (DEFAULT_HOME + "/.config/deployfix/"
                                                         "config.toml")))

    def set_key(value):
        rec("set_key", str(value))
        if case.get("set_key_raises"):
            raise RuntimeError(str(case["set_key_raises"]))
        return path

    return set_key


def _make_run_text(case: dict):
    def run_text(argv, **kwargs):
        rec("run_text", [str(item) for item in argv], kwargs.get("timeout"))
        spec = case.get("proc") or {}
        if spec.get("raise"):
            raise RuntimeError(str(spec["raise"]))
        return types.SimpleNamespace(returncode=int(spec.get("rc") or 0),
                                     stdout=str(spec.get("stdout") or ""),
                                     stderr=str(spec.get("stderr") or ""))

    return run_text


def _make_run_selfcheck(case: dict):
    """假 `run_selfcheck`：**喂真 `Report`**（`counts`/`fixed`/`manual`/`blocked` 走真实现）。"""
    spec = case.get("report") or {}
    checks = [SC.Check(key=str(item.get("key") or ""), title=str(item.get("title") or ""),
                       status=str(item.get("status") or ""), detail=str(item.get("detail") or ""),
                       fix=str(item.get("fix") or ""), fixed=bool(item.get("fixed")),
                       manual=bool(item.get("manual")))
              for item in (spec.get("checks") or [])]
    report = SC.Report(checks=checks)

    def run_selfcheck(*, project_root=None, env=None, config=None, compose_path=None, images=(),
                      ports=(), mem_mb=0, disk_gb=0.0, compose_required=False, auto_fix=True,
                      auto_pull=True, auto_remap_ports=True, auto_start_docker=True,
                      auto_install_tools=True, tool_installer=None, pull_timeout_s=600,
                      daemon_wait_s=120, mirrors=(), platform=None, deploy_method="",
                      deploy_mode="auto", local_viable=False, runner=None, prober=None,
                      sleeper=None, progress=None):
        rec("selfcheck", {"project_root": project_root, "auto_fix": auto_fix,
                          "has_config": config is not None})
        if progress is not None and spec.get("progress"):
            progress(str(spec["progress"]))
        return report

    return run_selfcheck


def _make_build_caps(case: dict):
    def build_caps(config):
        rec("build_caps", True)
        return dict(case.get("caps") or {})

    return build_caps


def _make_load_config(case: dict):
    def load_config():
        rec("load_config", True)
        return dict(case.get("load_config") or {})

    return load_config


# ── 注入 / 还原 ──────────────────────────────────────────────────────────────
def _snapshot() -> dict:
    """开跑前把**这一域要顶掉的每一个名字**存下来（身份比对用）。"""
    saved: dict = {}
    _put(saved, "sc_run_selfcheck", SC.run_selfcheck)
    _put(saved, "proc_run_text", PROC.run_text)
    _put(saved, "cfg_set_llm_api_key", CFG.set_llm_api_key)
    _put(saved, "cfg_load_config", CFG.load_config)
    _put(saved, "cfg_config_file", CFG.CONFIG_FILE)
    _put(saved, "ce_probe", CE.probe)
    _put(saved, "cap_build_capabilities", CAP.build_capabilities)
    _put(saved, "os_path_isfile", os.path.isfile)
    return saved


ORIGINALS = _snapshot()


@contextlib.contextmanager
def injected(case: dict):
    saved = _snapshot()
    SC.run_selfcheck = _make_run_selfcheck(case)
    PROC.run_text = _make_run_text(case)
    CFG.set_llm_api_key = _make_set_key(case)
    CFG.load_config = _make_load_config(case)
    CFG.CONFIG_FILE = str(case.get("config_file")
                          or (DEFAULT_HOME + "/.config/deployfix/config.toml"))
    CE.probe = _make_probe(case)
    CAP.build_capabilities = _make_build_caps(case)
    os.path.isfile = _fake_isfile
    CALLS.clear()
    try:
        yield
    finally:
        SC.run_selfcheck = saved["sc_run_selfcheck"]
        PROC.run_text = saved["proc_run_text"]
        CFG.set_llm_api_key = saved["cfg_set_llm_api_key"]
        CFG.load_config = saved["cfg_load_config"]
        CFG.CONFIG_FILE = saved["cfg_config_file"]
        CE.probe = saved["ce_probe"]
        CAP.build_capabilities = saved["cap_build_capabilities"]
        os.path.isfile = saved["os_path_isfile"]
        _ISFILE["armed"] = False
        CALLS.clear()


def _assert_restored() -> None:
    """收尾自检：注入面必须回到开跑前的**身份**，同域全局也必须清空。"""
    now = _snapshot()
    if set(now) != set(ORIGINALS):
        raise AssertionError("_snapshot 的键集变了："
                             + "、".join(sorted(set(now) ^ set(ORIGINALS))))
    leaked = [name for name, value in ORIGINALS.items() if now[name] is not value]
    if CALLS:
        leaked.append("CALLS")
    if leaked:
        raise AssertionError("regen 没有还原这些模块级名字：" + "、".join(leaked))


# ── 逐条用例（`fn` 分派）─────────────────────────────────────────────────────
DISPATCH: dict = {}


def _register(name):
    def wrapper(fn):
        DISPATCH[name] = fn
        return fn
    return wrapper


@_register("os_key")
def _c_os_key(case):
    """平台归一：`darwin/mac/macos/osx` / `win*` / 其余（空串与 None 都落到 linux）。"""
    return M.os_key(case.get("system"))


@_register("backend_spec")
def _c_backend_spec(case):
    """后端规格表（**真数据表**：`services/container_backends.toml`）。"""
    return M._backend_spec(str(case.get("backend") or ""))


@_register("backend_row")
def _c_backend_row(case):
    """从 caps 里找该后端的**检测**信息（选中在 `container` 本身、其余在 `candidates`）。"""
    return M._backend_row(dict(case.get("caps") or {}), str(case.get("backend") or ""))


@_register("provisioning_plan")
def _c_provisioning_plan(case):
    plan = M.provisioning_plan(str(case.get("backend") or ""), dict(case.get("caps") or {}),
                               system=case.get("system"), which=_make_which(case))
    return None if plan is None else plan.to_dict()


@_register("start_plan")
def _c_start_plan(case):
    _ISFILE["armed"] = True
    _ISFILE["value"] = bool((case.get("probe") or {}).get("isfile", True))
    try:
        out = M.start_plan(str(case.get("backend") or ""), dict(case.get("caps") or {}),
                           system=case.get("system"), which=_make_which(case),
                           probe_env=_make_probe(case))
    finally:
        _ISFILE["armed"] = False
    return out


@_register("llm_step")
def _c_llm_step(case):
    answer = case.get("ask")
    result = M.llm_step(dict(case.get("caps") or {}), config=dict(case.get("config") or {}),
                        interactive=bool(case.get("interactive")),
                        ask=None if answer is None else _make_ask(str(answer)),
                        say=_make_say())
    return result.to_dict()


@_register("container_step")
def _c_container_step(case):
    provisioner = None
    if case.get("provisioner") is not None:
        spec = case["provisioner"]

        def provisioner(key, _spec=spec):
            rec("provisioner", str(key))
            if _spec.get("raise"):
                raise RuntimeError(str(_spec["raise"]))
            return bool(_spec.get("ok")), str(_spec.get("message") or "")

    runner = None
    if case.get("runner") is not None:
        spec = case["runner"]

        def runner(argv, timeout, _spec=spec):
            rec("runner", [str(item) for item in argv], int(timeout))
            if _spec.get("raise"):
                raise RuntimeError(str(_spec["raise"]))
            return None

    answer = case.get("ask")
    result = M.container_step(dict(case.get("caps") or {}),
                              interactive=bool(case.get("interactive")),
                              ask=None if answer is None else _make_ask(str(answer)),
                              say=_make_say(), runner=runner, provisioner=provisioner,
                              system=case.get("system"), which=_make_which(case))
    return result.to_dict()


@_register("selfcheck_step")
def _c_selfcheck_step(case):
    config = case.get("config")
    result = M.selfcheck_step(dict(config) if isinstance(config, dict) else None,
                              say=_make_say(), fix=bool(case.get("fix", True)), runner=None)
    return result.to_dict()


@_register("run_setup")
def _c_run_setup(case):
    provisioner = None
    if case.get("provisioner") is not None:
        spec = case["provisioner"]

        def provisioner(key, _spec=spec):
            rec("provisioner", str(key))
            if _spec.get("raise"):
                raise RuntimeError(str(_spec["raise"]))
            return bool(_spec.get("ok")), str(_spec.get("message") or "")

    answer = case.get("ask")
    config = case.get("config")
    result = M.run_setup(dict(config) if isinstance(config, dict) else None,
                         interactive=bool(case.get("interactive")),
                         say=_make_say(),
                         ask=None if answer is None else _make_ask(str(answer)),
                         runner=None, provisioner=provisioner,
                         system=case.get("system"),
                         with_selfcheck=bool(case.get("with_selfcheck", True)),
                         build_caps=_make_build_caps(case))
    return result.to_dict()


@_register("run_provision")
def _c_run_provision(case):
    runner = None
    if case.get("runner") is not None:
        spec = case["runner"]

        def runner(argv, _spec=spec):
            rec("runner", [str(item) for item in argv])
            if _spec.get("raise"):
                raise RuntimeError(str(_spec["raise"]))
            out = str(_spec.get("stdout") or "") + str(_spec.get("stderr") or "")
            return int(_spec.get("rc") or 0), out

    ok, message = M.run_provision(str(case.get("backend") or ""), case.get("command"),
                                  runner=runner, timeout=int(case.get("timeout") or 900))
    return [bool(ok), str(message)]


def run_case(case: dict, home: str) -> dict:
    CALLS.clear()
    with injected(case):
        fn = case["fn"]
        if fn not in DISPATCH:
            raise AssertionError(f"未知 fn：{fn}")
        try:
            result = DISPATCH[fn](case)
        except Exception:  # noqa: BLE001 —— 异常分支**只冻类名**（掩码成 `<EXC>`）
            result = {"error": "<EXC>"}
        calls = jsonable([dict(item) for item in CALLS])
    CALLS.clear()
    return {"result": _mask_obj(jsonable(result), home), "calls": _mask_obj(calls, home)}


def _self_check(cases: dict, expected: dict) -> None:
    """① 用例 id **唯一**；② `expected` 的键集与 `cases` **逐个相等**（不多不少）。"""
    ids = [str(case.get("id") or "") for case in cases.get("cases", [])]
    if any(not item for item in ids):
        raise AssertionError("有用例没有 id")
    duplicates = sorted({item for item in ids if ids.count(item) > 1})
    if duplicates:
        raise AssertionError("用例 id 重复：" + "、".join(duplicates))
    got = set(expected.get("cases", {}))
    want = set(ids)
    if got != want:
        raise AssertionError(f"expected 与 cases 的键不相等：缺失 {sorted(want - got)}；"
                             f"多余 {sorted(got - want)}")
    if len(ids) != len(want):
        raise AssertionError(f"用例条数对不上：cases {len(ids)} / 唯一 {len(want)}")


def build(cases: dict) -> dict:
    home = str(cases.get("home") or DEFAULT_HOME)
    forbidden = [item for item in _live_sensitive() if item != home]
    out = {}
    leaked = []
    for case in cases.get("cases", []):
        row = run_case(case, home)
        out[str(case["id"])] = row
        blob = json.dumps(row, ensure_ascii=False)
        leaked.extend(f"{case['id']}:<敏感值 {len(needle)} 字符>"
                      for needle in forbidden if needle in blob)
    _assert_restored()
    if leaked:
        raise AssertionError("敏感值泄漏进金标：" + "、".join(leaked))
    return {
        "note": "由 regen.py 跑参考实现（`src/deployfix/setup_wizard.py`，11 个公开名）生成；"
                "注入面：假 which / 假 `container_env.probe` / 假 `os.path.isfile`（只在 "
                "start_plan 期间武装）/ 假 `config.set_llm_api_key` / 假 "
                "`preflight.selfcheck.run_selfcheck`（喂**真** `Report`）/ 假 `proc.run_text` / "
                "假 `capabilities.build_capabilities`（安全网）/ 假 `config.load_config` + "
                "覆写 `config.CONFIG_FILE`。**一次真子进程、一次真写盘、一次真出网、一次真探测"
                "都没有**。生产闸门（`DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS` / "
                "`DEPLOYFIX_SETUPWIZARD_ALLOW_WRITE`）**不进本域契约**：重放走的永远是注入的假件，"
                "闸门关着时零落痕由 `assembly_test.go` 与真机 `acceptance/50` 单独钉。"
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

    # **参考实现必须真的是它**（import 到自己头上了就是灾难）。
    if M.__name__ != "deployfix.setup_wizard" or not hasattr(M, "run_setup"):
        raise SystemExit(f"参考实现 import 错了：{M!r}")

    cases = json.loads((HERE / "cases.json").read_text(encoding="utf-8"))
    files = artifacts(cases, out_dir=pathlib.Path(opts.out_dir))
    # **自核两种模式都跑**（id 唯一 + expected 键集与 cases 逐个相等）：
    # 只跑"生成"那一路等于把 --check 变成一条没有自检的判据。
    expected = json.loads(files[pathlib.Path(opts.out_dir) / "expected.json"])
    _self_check(cases, expected)
    print(f"自核：cases {len(expected['cases'])} 条，id 唯一 + expected 键逐个相等 ✓")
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
    print(f"已写 expected.json：cases {len(expected['cases'])} 条")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
