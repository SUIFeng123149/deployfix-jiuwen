"""HTTP 面金标的参考侧生成器（python: src/deployfix/web/app.py）。

用法（ext4 沙盒里跑，输出写回 D:）：
  python3 testdata/golden/http/regen.py --out-dir /mnt/d/.new_project/deployfix/testdata/golden/http

做法：**在临时 DEPLOYFIX_HOME 里起真实的 FastAPI app**（`TestClient`，不起网络端口），
按 cases.json 的请求集合逐条打，记录：

  - 状态码；
  - Content-Type；
  - 响应体：JSON → **掩码后的规范化文本**；HTML → 字节数 + sha256（与 spike 4 同一套判据）。

掩码只做两类（都可审计，写进 expected.json 的 masks）：
  ① 值掩码：ISO 时间戳 → `<TS>`、临时 home 路径 → `<TMP>`；
  ② 键掩码：cases.json 的 mask_keys（运行时长/时间戳/pid/磁盘数字）+ 密钥键一律 `<REDACTED>`。
其余**原样钉住** —— 掩得越多契约越松。

**另外一处不是"掩码"而是"输入侧冻结"**（`frozen_probes()`）：能力探测（docker/toolchain/ollama）与
`/api/v1/storage` 的「临时残留」都取决于**这台机器此刻的状态**（`/tmp` 里现存的 `deployfix-*`/`_MEI*`），
所以冻在**输入函数**上（`_run`/`_junk_dirs`…），让派生逻辑与话术仍是真实现 —— 见 §11.2 的规矩。

为什么这是"可执行规格"：Go 引擎（P3）必须逐条对齐这份状态码 + JSON 形状；差异要么修，
要么进 allowed_differences.json 并写理由。
"""
from __future__ import annotations

import argparse
import contextlib
import hashlib
import json
import os
import pathlib
import re
import shutil
import sys
import tempfile
import types

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]
sys.path.insert(0, str(ROOT.parent / "python-reference"))   # `_ref`（参考实现已归档）
from _ref import ensure_on_path  # noqa: E402  （找不到会响亮回错，绝不静默）

ensure_on_path()

from deployfix import capabilities as caps_mod  # noqa: E402
from deployfix import config as cfg  # noqa: E402
from deployfix import container_env as ce_mod  # noqa: E402
from deployfix import diagnostics as diag_mod  # noqa: E402
from deployfix import engine as engine_mod  # noqa: E402
from deployfix import storage as storage_mod  # noqa: E402
from deployfix import toolchain as toolchain_mod  # noqa: E402
from deployfix.env import fingerprint as fp_mod  # noqa: E402
from deployfix.web.app import create_app  # noqa: E402

SECRET_KEYS = ("api_key", "apikey", "token", "secret", "password", "authorization")
SECRET_VALUE_RE = re.compile(r"\bsk-[A-Za-z0-9_-]{8,}\b")
ISO_RE = re.compile(r"\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:[+-]\d{2}:\d{2}|Z)?")

# 第七族（v0.56.81）冻住的**宿主运行时状态**的值 —— 说明见 `frozen_probes()` 里那一段。
# 内核取一个与 `capabilities` 域金标**同一个**冻结值，方便两个域对照着看。
# ⚠ 两个字面量都**不派生自本机**（派生就等于没冻）。
FROZEN_KERNEL = "6.8.0-45-generic"
FROZEN_PLATFORM = "Linux-6.8.0-45-generic-x86_64-with-glibc2.35"


@contextlib.contextmanager
def frozen_probes():
    """**冻结"本机状态"类探测**，只让接口逻辑本身进金标。

    为什么必须这么做：`/api/v1/capabilities`（以及内嵌它的 `connections/capabilities`、
    `diagnostics`、`meta`）的内容取决于**这台机器此刻的状态** —— docker 守护进程在不在跑、
    `~/.deployfix/tools` 里装了哪些工具链、本机 Ollama 有没有起。这些都不是契约，
    却会让金标间歇性变红（本轮就撞上了：之前的自检探针把 Docker Desktop 拉起来了）。
    冻结点选在**输入侧**（探测函数）而不是输出侧 —— 这样 `missing_capabilities` 的派生逻辑、
    `forms` 分支、host 组装**仍然是真实现**在跑。
    """

    def fake_run(args, timeout=0):
        joined = " ".join(str(a) for a in args)
        if args and str(args[0]).endswith("docker") and "version" in joined:
            return 0, "Docker version 27.3.1, build ce12230"
        return 1, ""

    fixed_container_env = {
        "platform": "linux", "in_wsl": True, "state": "daemon_down",
        "headline": "Docker 已安装但守护进程没在跑",
        "detail": "docker info 退出码 1（金标里冻结的探测）",
        "steps": ["启动 Docker Desktop，等托盘图标变绿；", "等它变成运行中后重试。"],
        "actions": ["auto_start_docker"], "docker_cli": True,
        "docker_path": "/usr/bin/docker", "daemon_ok": False, "ostype": "",
        "server_version": "", "desktop_installed": False, "desktop_path": "",
        "wsl_available": False, "wsl_detail": "", "ready": False,
    }
    fixed_toolchain = {"kind": "install",
                       "detail": "将自动安装（金标里冻结的工具链行）", "installable": True}
    # `/api/v1/storage` 的「临时残留」那一组取的是**本机 temp 目录此刻的内容**（`deployfix-*`/`_MEI*`）——
    # 与上面的能力探测同一类"机器状态漂移"：不冻结，金标就会在两次运行之间随机变红
    # （v0.56.54 收尾时撞上了：`deployfix-deb-ccj42as5` vs `deployfix-deb-gae5l954`）。
    # **在输入侧冻结**：造两个尺寸确定的假残留；`footprint()` / `cleanup_temp()` 仍走真实现。
    junk_root = pathlib.Path(tempfile.mkdtemp(prefix="df-golden-junk-"))
    fixtures = []
    for name, size in (("deployfix-deb-golden", 2048), ("_MEI424242", 1024)):
        path = junk_root / name
        path.mkdir(parents=True, exist_ok=True)
        (path / "payload.bin").write_bytes(b"x" * size)
        fixtures.append(path)
    saved_junk = storage_mod._junk_dirs
    storage_mod._junk_dirs = lambda: list(fixtures)
    saved = (caps_mod._run, caps_mod._container_env_dict, caps_mod._probe_ollama,
             caps_mod._resolve_row)
    saved_probe = ce_mod.probe
    # **第五种"机器状态漂移"：PATH 上有没有某个工具链**（P1 第八包收尾时撞上）。
    # `diagnostics` 的 `toolchains.json` 走的是**真** `toolchain.list_installed()`，
    # 而它的 `host` 列是"本机 PATH 上的版本" —— 于是"跑守卫的那个 shell 有没有把 go 放进
    # PATH"直接决定金标红不红（本轮实测：`source _scratch/goenv.sh` 之后，
    # Go 工具链那行的 `host` 从 `""` 变成 `1.22.12`，守卫立刻变红，而代码一行没动）。
    # 与上面几条同一套修法：**在输入侧冻结**（`host_tool` 固定回"没探到"），
    # 行的 key/title/version/顺序、以及派生逻辑仍然是真实现。
    saved_host_tool = toolchain_mod.host_tool
    toolchain_mod.host_tool = lambda spec: (None, None)
    caps_mod._run = fake_run
    caps_mod._container_env_dict = lambda: dict(fixed_container_env)
    caps_mod._probe_ollama = lambda *args, **kwargs: False
    caps_mod._resolve_row = lambda key, config: dict(fixed_toolchain)
    # **冻在真正的源头**（v0.56.55 收尾时撞上的第三个"机器状态漂移"口子）：容器环境不止
    # `capabilities._container_env_dict()` 一条路 —— `/api/v1/meta` 走的是
    # `web._container_env_summary()` → `container_env.summary_for_ui()` → `probe()`。
    # 只冻前一条路时，`meta` 用例会跟着**这台机器此刻的 Docker 状态**漂移
    # （本轮就这样红过一次：金标记的是"就绪"，机器上守护进程停了）。
    ce_mod.probe = lambda *args, **kwargs: _FrozenEnv(fixed_container_env)
    # **第六种"机器状态漂移"：PATH 上突然多了一个工具链**（第十七条轨道收尾时撞上，2026-09-23 16:05）。
    # 一手证据：`/usr/local/bin/kubectl` 是 **Docker Desktop 的 WSL 集成**当天 16:05:39 塞进来的
    # 符号链接（指向 `/mnt/wsl/docker-desktop/cli-tools/usr/local/bin/kubectl`，**真能跑**：
    # `kubectl version --client` → `Client Version: v1.36.1`）；它一出现，
    # `capabilities._cli_present(env, "kubectl")` 的两条来源**同时**变真 ——
    # ① env 指纹那格 `kubectl_version`（`env/fingerprint._kubectl_version()` 真探 PATH）、
    # ② 兜底的 `shutil.which("kubectl")` ⇒ `forms.k8s` 由 `false` 变 `true`、
    # 那条「未检测到 kubectl / helm」的 info 也消失 ⇒ **代码一行没动的金标当场红**
    # （`tests/test_go_golden.py::…[http]`，2026-09-23 的闸门里）。
    # 与上面 `host_tool` 那条同一套修法：**两条来源都在输入侧冻住** —— `kubectl` / `helm` 一律
    # "这台机器上没有"；其它 `which` 查询（`systemctl`）与其它指纹字段原样走真实现
    # （`shutil` 只在**本模块的全局名**上被换掉，真实的 `shutil` 模块不受影响）。
    saved_shutil = caps_mod.shutil
    caps_mod.shutil = types.SimpleNamespace(
        which=lambda name: None if name in ("kubectl", "helm", "systemctl")
        else saved_shutil.which(name))
    saved_kubectl_version = fp_mod._kubectl_version
    saved_helm_version = fp_mod._helm_version
    fp_mod._kubectl_version = lambda: None
    fp_mod._helm_version = lambda: None

    # ── 第七族（v0.56.81）：**宿主运行时状态**（内核 / PID1-systemd / 真实家目录的 KB）─────
    #
    # 为什么必须补这一族：前六族冻的是"这台机器此刻的**服务**状态"（docker / ollama / 工具链 /
    # 临时残留 / PATH），下面这几个是"这台机器的**身份与数据**状态" —— 同样会漂，而且**已经真漂过**：
    # 2026-10-02 重建 WSL 之后 `kernel` 由 `6.18.33.2` 变 `6.18.40.1`、PID1 由 systemd 变 init、
    # `~/deployfix-data/kb`（连同 `kb.db`）没了 ⇒ `kb.cases` 由 `292` 变 `0`。不冻它们，这份金标就
    # **跨宿主不可复现**，而那种红会一直盖住真回归。
    #
    # 冻在哪一层 —— 与上面六族**同一套机制：冻输入、派生逻辑仍是真实现**（不是把输出改掉）：
    #   · `kernel` —— 冻 `collect_env()` 返回值里的那一格（`caps_mod._host()` 优先读指纹字段
    #     `_attr(env, "kernel", "")`，而 `env/fingerprint.py::collect_env()` 填的是
    #     `platform.release()` = 真内核）。同一个指纹对象还喂给 `connections_capabilities`
    #     与诊断包里的 `capabilities.json` ⇒ 三处一起冻住。
    #   · `systemd` —— 冻 `which`（与上面 kubectl/helm 同一条缝）：`_systemd_available()` 第一句
    #     就是 `shutil.which("systemctl") is None` ⇒ 之后**连 `/run/systemd/system` 与
    #     `/proc/1/comm` 都不用读**。
    #   · `kb.cases` / `kb.vector_index_present` —— 冻 `_kb_path()`：把它指到一个**空的**冻结
    #     临时目录 ⇒ `(path/"chroma").is_dir()` 与 `(path/"kb.db").is_file()` 都为假
    #     ⇒ `vector_index_present=false` / `cases=0`；**不碰 sqlite、不读真实家目录**。
    #     与 `storage_mod._junk_dirs`（冻"临时残留从哪来"）是同一手法。
    #   · `meta.json` 与诊断包里的 `platform` 串（`platform.platform()` 把内核**嵌进了字符串**，
    #     只冻键不冻它是漏的）—— 冻 `diagnostics.platform.platform()`；`system()` / `release()` /
    #     `python_version()` 仍透传真实现（别处要用，别把整个模块换名字空间）。
    #
    # ⚠ **有意不冻**（如实登记，见 `handoff/CURRENT.md` 的下一轮候选）：`distro`（读真
    #   `/etc/os-release`）/ `arch` / `is_wsl` / `python` / `shell` / `elevation` / `vector_deps`
    #   —— 它们是**发行版与环境构建**级的值（不是"这台机器此刻的运行时状态"），最近一次重建 WSL
    #   没让它们变；要连它们一起冻，得把整个 `host` 段换成"注入的假指纹"，那是另一档改动。
    frozen_kb_dir = pathlib.Path(tempfile.mkdtemp(prefix="df-golden-kb-"))
    saved_collect_env = caps_mod.collect_env
    saved_kb_path = caps_mod._kb_path
    saved_diag_platform = diag_mod.platform

    def frozen_collect_env(*args, **kwargs):
        """真指纹 + 只把 `kernel` 那一格换成冻结值。

        用 `model_copy(update=…)`（pydantic v2 的仓库既有写法）而不是"就地赋值 + 盲 except"：
        它**不改原对象**，而且对将来可能出现的 `frozen=True` 模型同样成立 —— 于是不需要一个
        只服务"将来"的盲 catch（ruff `BLE001`；v0.56.81 第一次跑闸门就是被它挡下的）。
        """
        return saved_collect_env(*args, **kwargs).model_copy(update={"kernel": FROZEN_KERNEL})

    caps_mod.collect_env = frozen_collect_env
    caps_mod._kb_path = lambda config: frozen_kb_dir
    diag_mod.platform = types.SimpleNamespace(
        platform=lambda: FROZEN_PLATFORM,
        system=saved_diag_platform.system,
        release=saved_diag_platform.release,
        python_version=saved_diag_platform.python_version,
    )
    caps_mod.invalidate_cache()          # 别让 30s 缓存里的"真实探测结果"漏进金标
    try:
        yield
    finally:
        (caps_mod._run, caps_mod._container_env_dict, caps_mod._probe_ollama,
         caps_mod._resolve_row) = saved
        ce_mod.probe = saved_probe
        caps_mod.shutil = saved_shutil
        fp_mod._kubectl_version = saved_kubectl_version
        fp_mod._helm_version = saved_helm_version
        storage_mod._junk_dirs = saved_junk
        toolchain_mod.host_tool = saved_host_tool
        caps_mod.collect_env = saved_collect_env
        caps_mod._kb_path = saved_kb_path
        diag_mod.platform = saved_diag_platform
        shutil.rmtree(junk_root, ignore_errors=True)
        shutil.rmtree(frozen_kb_dir, ignore_errors=True)
        caps_mod.invalidate_cache()


class _FrozenEnv:
    """假 `ContainerEnv`：既能当属性包（`summary_for_ui` 用），也有 `to_dict()`（能力表用）。"""

    def __init__(self, payload: dict) -> None:
        self._payload = dict(payload)

    def __getattr__(self, name: str):
        payload = object.__getattribute__(self, "_payload")
        if name in payload:
            return payload[name]
        raise AttributeError(name)

    def to_dict(self) -> dict:
        return dict(self._payload)


@contextlib.contextmanager
def seeded_streams():
    """预置三条 SSE 活流的**队列/缓冲**（帧格式 + 补发语义才冻得住）。

    为什么冻得住：参考实现的三条流都是**有限**形态 —— `while` 循环在
    `done and index >= len(queue)` 时 `break`。所以只要在打请求**之前**把队列填好并置
    `done=True`，`TestClient` 就会毫秒级返回**完整帧序列**，而**不跑真自检、不真连远端、不起容器**
    （本机事故原型见 docs §10.4 第 55 条）。这也正是文档里写的"有限事件 + 主动断开"的冻法。

    三处都是**真类**（`SessionWorker` / `ProgressJob` / `_RemoteBridge`）真跑它们的
    `event_stream` / `stream` / `sse` —— 不是 regen 自己搭的假流（§10.4 第 133 条：
    测试自己搭的桶不算桶）。
    """
    from deployfix.web import app as webapp

    saved = (dict(webapp._WORKERS), dict(webapp._JOBS), dict(webapp._REMOTE_BRIDGES))
    try:
        # ① 会话流：两条事件 + 结束；另有一条"空且已结束"（零帧）。
        worker = webapp.SessionWorker("", {}, "sse0001")
        worker._push({"type": "state", "payload": {"state": "DIAGNOSE"}})
        worker._push({"type": "tool_call", "payload": {"name": "exec_command"}})
        worker.done = True
        webapp._WORKERS["sse0001"] = worker
        empty_worker = webapp.SessionWorker("", {}, "sse0002")
        empty_worker.done = True
        webapp._WORKERS["sse0002"] = empty_worker

        # ② 自检进度流（`ProgressJob`）：两条 progress + 一条 job_done。
        job = webapp.ProgressJob()
        job.push("progress", {"message": "正在检查 Docker…"})
        job.push("progress", {"message": "正在检查端口占用…"})
        job.push("job_done", {"result": {"blocked": False, "summary": "环境自检通过"},
                              "transient": True})
        job.done = True
        webapp._JOBS["ssejob0001"] = job

        # ③ 远端桥（`_RemoteBridge`）：三条事件（**含一条 seq=0**）+ 结束。
        # `seq=0` 那条是**故意的**：参考实现的补发过滤是 `if seq and seq <= after`
        # —— 假值 seq 永不因补发被跳过，这条边界必须有骨架钉住。
        bridge = webapp._RemoteBridge({})
        bridge._on_event({"type": "step", "seq": 1, "payload": {"text": "正在推送引擎分发包…"}})
        bridge._on_event({"type": "step", "seq": 2, "payload": {"text": "远端解压完成"}})
        bridge._on_event({"type": "step", "seq": 0,
                          "payload": {"text": "seq=0 的事件不参与补发过滤"}})
        bridge.done = True
        webapp._REMOTE_BRIDGES["sserem0001"] = bridge
        yield
    finally:
        webapp._WORKERS.clear()
        webapp._WORKERS.update(saved[0])
        webapp._JOBS.clear()
        webapp._JOBS.update(saved[1])
        webapp._REMOTE_BRIDGES.clear()
        webapp._REMOTE_BRIDGES.update(saved[2])
        # **自检器**（§10.4 第 84 条的规矩）：出了这个上下文，三个全局必须与进来时逐键相同。
        # 为什么必须有：`build()` 也会被 `tests/test_go_golden.py` 在**同一个 pytest 进程**里调用
        # —— 漏还原会把"预置的活会话"泄漏给同一进程里后面的用例（那是别的域红，而金标全绿）。
        for name, want in (("_WORKERS", saved[0]), ("_JOBS", saved[1]),
                           ("_REMOTE_BRIDGES", saved[2])):
            got = dict(getattr(webapp, name))
            if got != want:
                raise AssertionError(
                    f"seeded_streams 没把 {name} 还原（漏还原会污染同一 pytest 进程里后面的用例）")


def interpreter_candidates() -> set[str]:
    """当前解释器在同一个 venv 里的所有名字（`python` / `python3` / `python3.10`）。

    三个都要掩：`sys.executable` 取哪一个取决于**启动方式**（`uv run python` vs pytest），
    而金标不该因此红。顺带把 `resolve()` 之后的那份（系统解释器）也掩上。

    **按长度倒序**：`.../bin/python` 是 `.../bin/python3` 的前缀，先替换短的那个会留下一个
    孤零零的 `3`（`<PYTHON>3`）—— 这正是"掩码顺序"这类坑的经典形态。
    """
    interpreter = pathlib.Path(sys.executable)
    out = {str(interpreter), str(interpreter.resolve())}
    for stem in ("python", "python3",
                 f"python{sys.version_info.major}.{sys.version_info.minor}"):
        out.add(str(interpreter.parent / stem))
    return sorted((item for item in out if item and item != "/"), key=len, reverse=True)


def _ref_roots() -> list[str]:
    """Python 参考实现的**落点**（包目录与它上面两层），用于 `<REFROOT>` 掩码。

    参考实现已归档出 `src/`（2026-10-07）⇒ 跑本域 regen 时它被按需解包到仓库外；
    `remote_bundle` 的产物候选是从包位置往上数推导出来的绝对路径，会把那个临时落点带进金标。
    """
    roots: list[str] = []
    try:
        import _ref

        pkg = _ref.ref_package_dir()
        roots += [str(pkg), str(pkg.parent), str(pkg.parent.parent)]
    except ImportError:
        # 参考实现没解包时（`python-reference/_ref.py` 不在 `sys.path` 上）：
        # 交给**下方** `sys.modules["deployfix"]` 那条路兜底 —— 不静默、也不炸。
        # 只吞 ImportError（不是盲 `except Exception`）：别的异常应当冒出来。
        pass
    mod = sys.modules.get("deployfix")
    if mod is not None and getattr(mod, "__file__", None):
        pkg = pathlib.Path(mod.__file__).resolve().parent
        roots += [str(pkg), str(pkg.parent), str(pkg.parent.parent)]
    # 长的先替换（否则短的会把长的切坏）
    return sorted({r for r in roots if r and r != "/"}, key=len, reverse=True)


def mask_value(text: str, home: str, mask_keys: set[str] | None = None) -> str:
    """值掩码：时间戳、临时 home 路径、真实用户 home，以及**嵌在字符串里的 JSON** 的易变键。

    第三种是必须的：`/api/v1/diagnostics` 里有一栏就是把能力的 JSON **序列化成字符串**
    塞进来的（`capabilities.json`），里面的 `pid` 每次不同 —— 不处理它就没法复现金标。
    只替换标量值（保留形状），并把"这里本来是个会变的数"如实标记成 `<MASKED>`。
    """
    out = ISO_RE.sub("<TS>", text)
    # 解释器路径 → `<PYTHON>`（**同一个 venv 里 `python`/`python3`/`python3.10` 是三个名字**）：
    # 谁启动 regen 决定 `sys.executable` 是哪一个 —— `uv run python` 给 `.../bin/python3`，
    # pytest 给 `.../bin/python`。只掩"当前这一个"会让金标绑死在"用哪种方式跑守卫"上
    # （P1 第八包收尾实测：`uv run python --check` 一致、pytest 守卫红，差的就是这个字段）。
    for candidate in interpreter_candidates():
        out = out.replace(candidate, "<PYTHON>")    # 真实用户 home（`~/.deployfix`、工作区默认根）→ `<HOME>`：既避免把本机用户名带进仓库，
    # 也让金标不绑死在某台机器上。
    real_home = os.path.expanduser("~")
    for candidate in {real_home, str(pathlib.Path(real_home).resolve())}:
        if candidate and candidate != "/":
            out = out.replace(candidate, "<HOME>")
    for candidate in {home, str(pathlib.Path(home).resolve())}:
        if candidate:
            out = out.replace(candidate, "<TMP>")
            out = out.replace(candidate.replace(os.sep, "/"), "<TMP>")

    # 参考实现自己的落点 → `<REFROOT>`：Python 参考实现**已归档出 `src/`**（2026-10-07），
    # 跑本域 regen 时它被按需解包到仓库外；而产物候选是"从包位置往上数"推导出的绝对路径，
    # 会把那个临时落点带进金标 —— 不掩它就把金标绑死在"这次解到哪个目录"上（实测踩到）。
    for candidate in _ref_roots():
        if candidate and candidate != "/":
            out = out.replace(candidate, "<REFROOT>")
            out = out.replace(candidate.replace(os.sep, "/"), "<REFROOT>")
    # 保险丝：万一哪天真把 key 写进了响应，金标里也不能留原文（铁律 6）
    out = SECRET_VALUE_RE.sub("<SECRET>", out)
    for key in sorted(mask_keys or ()):
        pattern = re.compile(
            r'("' + re.escape(key) + r'"\s*:\s*)(?:"[^"]*"|[-+0-9.eE]+|true|false|null)'
        )
        out = pattern.sub(r'\1"<MASKED>"', out)
    return out


def mask(obj, home: str, mask_keys: set[str]):
    """递归掩码：键掩码优先，再做值掩码。"""
    if isinstance(obj, dict):
        out = {}
        for key, value in obj.items():
            low = key.lower()
            if low in SECRET_KEYS or any(low.endswith("_" + secret) for secret in SECRET_KEYS):
                out[key] = "<REDACTED>"
            elif low in mask_keys:
                out[key] = "<MASKED>"
            else:
                out[key] = mask(value, home, mask_keys)
        return out
    if isinstance(obj, list):
        return [mask(item, home, mask_keys) for item in obj]
    if isinstance(obj, str):
        return mask_value(obj, home, mask_keys)
    return obj


def route_inventory(app) -> list[str]:
    """app 自己注册的全部路由（`METHOD path`，排序）。

    **排除 FastAPI 自带的那 4 条**（`/docs`、`/docs/oauth2-redirect`、`/openapi.json`、`/redoc`）——
    它们不是"妙手的接口契约"，是框架的调试页。剩下的正是文档里说的 **51 条路由**。
    """
    framework = {row.split(" ", 1)[1] for row in FRAMEWORK_ROUTES}
    rows = [
        f"{method} {getattr(route, 'path', '')}"
        for route in app.routes
        if getattr(route, "path", "") not in framework
        for method in sorted(getattr(route, "methods", None) or [])
        if method not in ("HEAD", "OPTIONS")
    ]
    return sorted(rows)


FRAMEWORK_ROUTES = ["GET /docs", "GET /docs/oauth2-redirect", "GET /openapi.json", "GET /redoc"]


def route_template_of(method: str, path: str) -> str:
    """把请求折叠成路由模板（`GET /api/sessions/deadbeef0000` → `GET /api/sessions/{session_id}`）。

    **必须带方法**：`/api/v1/settings` 同时有 GET 与 PATCH，只看路径会认错。
    匹配方式是按段比（模板里 `{...}` 的段落算通配），路径参数名拿不到也没关系。

    **查询串先摘掉**：SSE 的远端那条流用 `?after=N` 续传（`GET …/events?after=1`），
    不摘的话最后一段会变成 `events?after=1` 而认不出路由 → 覆盖率自检会报"没覆盖"。
    """
    path = path.split("?", 1)[0]
    parts = path.split("/")
    for template in ROUTE_TEMPLATES:
        verb, pattern = template.split(" ", 1)
        if verb != method:
            continue
        candidate = pattern.split("/")
        if len(candidate) != len(parts):
            continue
        if all(want.startswith("{") and want.endswith("}") or want == got
               for want, got in zip(candidate, parts, strict=True)):
            return template
    return ""


ROUTE_TEMPLATES: list[str] = []


def check_coverage(app, cases: dict) -> dict:
    """**路由覆盖自检**：51 条 = 已覆盖 ∪ cases.json 的 known_uncovered（逐条写原因）。

    漏一条就抛错（守卫会红，提示去 cases.json 补一条原因或补一个用例）——
    这样新加路由时不可能"悄悄没进契约"。
    """
    global ROUTE_TEMPLATES
    inventory = route_inventory(app)
    ROUTE_TEMPLATES = inventory
    known = dict(cases.get("known_uncovered", {}))
    covered: set[str] = set()
    unmatched: list[str] = []
    for case in cases["requests"]:
        template = route_template_of(case["method"], case["path"])
        if template:
            covered.add(template)
        else:
            unmatched.append(f"{case['method']} {case['path']}")
    unknown_keys = sorted(set(known) - set(inventory))
    if unknown_keys:
        raise SystemExit(f"known_uncovered 里有不存在的路由：{unknown_keys}")
    missing = [row for row in inventory if row not in covered and row not in known]
    if missing:
        raise SystemExit(
            "以下路由既没有用例也没有在 cases.json 的 known_uncovered 里写原因：\n  "
            + "\n  ".join(missing)
            + "\n（补一个请求用例，或补一条 known_uncovered 原因）")
    # 有些路由"被打了但没打全"（例如 SSE 端点：未命中形状有用例，活流要真跑自检/真会话）——
    # 这种情况既在 covered 里也在 known_uncovered 里，必须显式报告，否则数字对不上会让人以为算错了。
    partial = sorted(set(covered) & set(known))
    return {
        "total": len(inventory),
        "inventory": inventory,
        "covered": sorted(covered),
        "partially_covered": partial,
        "uncovered": {row: known[row] for row in sorted(known)},
        "unmatched_requests": sorted(unmatched),
        "summary": (f"{len(inventory)} 条路由：{len(covered) - len(partial)} 条已覆盖 / "
                    f"{len(partial)} 条只覆盖了未命中形状 / "
                    f"{len(known) - len(partial)} 条有意不覆盖（逐条写了原因）"),
    }


def body_of(case: dict, home: str):
    """请求体里的 `<TMP>` 占位符换成真实临时目录（用例不能写死本机的临时路径）。"""
    payload = case.get("json")
    if payload is None:
        return None
    return json.loads(json.dumps(payload).replace("<TMP>", home))


def run_requests(client, cases: dict, token: str, home: str) -> dict:
    mask_keys = {key.lower() for key in cases.get("mask_keys", [])}
    out = {}
    for case in cases["requests"]:
        headers = {}
        if case.get("auth", True):
            headers["X-DeployFix-Token"] = case.get("token", token)
        # SSE 的补发语义靠请求头（`Last-Event-ID`）——用例可以显式给（P3 第一块）。
        headers.update(case.get("headers") or {})
        response = client.request(case["method"], case["path"],
                                  headers=headers, json=body_of(case, home))
        content_type = response.headers.get("content-type", "")
        record: dict = {
            "method": case["method"],
            "path": case["path"],
            "auth": bool(case.get("auth", True)),
            "status": response.status_code,
            "content_type": content_type,
        }
        if content_type.startswith("text/event-stream"):
            # SSE：**帧序列**逐条钉住（sha256 那种整段摘要看不出帧形状哪儿变了）。
            # `split("\n\n")` 与 Go 侧的对账口径完全一致（一帧 = `id:`/`data:` 行 + 空行）。
            record["body_kind"] = "sse"
            record["frames"] = [mask_value(frame, home, mask_keys)
                                for frame in response.text.split("\n\n") if frame]
        elif "json" in content_type:
            try:
                body = response.json()
            except ValueError:
                record["body_kind"] = "invalid-json"
                record["text"] = mask_value(response.text, home, mask_keys)
            else:
                record["body"] = mask(body, home, mask_keys)
        else:
            raw = response.content
            record["body_kind"] = "binary"
            # ⚠ **首页（`text/html`）不记"页面身份"**（v0.56.56 换锚，D66）：界面源是
            # Go 侧的 `internal/webstatic/static/index.html`，改界面不该等于改金标。
            # 那条判据由 `webstatic` 域的 `constants` 用例（从界面源算两个数）+ Go 的
            # `TestEmbeddedIndexMatchesConstants` / `internal/web/static_test.go` /
            # 真机 `acceptance/38` ④.7/④.8 承担。**其它二进制（如 payload）照旧记**。
            if not content_type.startswith("text/html"):
                record["bytes"] = len(raw)
                record["sha256"] = hashlib.sha256(raw).hexdigest()
        out[case["id"]] = record
    return out


def build(cases: dict) -> dict:
    """跑一遍参考实现。

    **必须还原环境**：这个函数也会被 `tests/test_go_golden.py` 在**同一个 pytest 进程**里调用
    （守卫要确认"金标 == 参考实现"），所以 `DEPLOYFIX_HOME` / `cfg.APP_DIR` / `engine.read_token`
    都要在 finally 里放回去 —— 否则会污染同一会话里后面的用例。
    """
    saved = {
        "APP_DIR": cfg.APP_DIR,
        "CONFIG_FILE": cfg.CONFIG_FILE,
        "home_env": os.environ.get("DEPLOYFIX_HOME"),
        "read_token": engine_mod.read_token,
        # `capabilities.py` 是 `from deployfix.config import APP_DIR` **按值绑定**的（导入期常量）
        # —— 所以只改 cfg.APP_DIR 不够：谁先导入它，谁就决定了 `/api/v1/capabilities` 里的 home。
        # 这里显式导入再改写，金标才不会随"导入顺序"变（命令行跑与 pytest 里跑结果不同，就是它）。
        "caps_APP_DIR": caps_mod.APP_DIR,
    }
    with tempfile.TemporaryDirectory(prefix="df-http-") as tmp:
        home = pathlib.Path(tmp)
        try:
            # 与 tests/test_web*.py 同一套隔离手法：临时 HOME + 默认配置 + 固定 token
            cfg.APP_DIR = home
            cfg.CONFIG_FILE = home / "config.toml"
            caps_mod.APP_DIR = home
            os.environ["DEPLOYFIX_HOME"] = str(home)
            cfg.write_default_config(path=home / "config.toml", force=True)
            token = cases["token"]
            engine_mod.read_token = lambda: token

            from fastapi.testclient import TestClient

            app = create_app()
            coverage = check_coverage(app, cases)
            with frozen_probes(), seeded_streams(), TestClient(app) as client:
                responses = run_requests(client, cases, token, str(home))
        finally:
            cfg.APP_DIR = saved["APP_DIR"]
            cfg.CONFIG_FILE = saved["CONFIG_FILE"]
            caps_mod.APP_DIR = saved["caps_APP_DIR"]
            engine_mod.read_token = saved["read_token"]
            if saved["home_env"] is None:
                os.environ.pop("DEPLOYFIX_HOME", None)
            else:
                os.environ["DEPLOYFIX_HOME"] = saved["home_env"]

        return {
            "note": "由 regen.py 用**参考实现**（真 FastAPI app + TestClient + 临时 HOME）生成，**不要手改**",
            "masks": {
                "value": ["ISO 时间戳 → <TS>", "临时 home 路径 → <TMP>", "真实用户 home → <HOME>",
                          "sk-… 形态的密钥 → <SECRET>（保险丝）"],
                "keys": sorted(key.lower() for key in cases.get("mask_keys", [])),
                "secrets": ["api_key/apikey/token/secret/password/authorization → <REDACTED>"],
            },
            "token": "<TOKEN>",
            "routes": coverage,
            "responses": responses,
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
    print(f"已写 expected.json：{len(expected['responses'])} 个请求用例；{expected['routes']['summary']}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
