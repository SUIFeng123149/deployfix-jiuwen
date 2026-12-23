r"""`dockersetup` 金标的参考侧生成器（P4 第八块）。

用法（**在 ext4 沙盒里跑**，输出写回 D: 权威副本）：

    # 一致性检查（内循环最常用 —— 走 inner.sh；别手敲 uv run：那会去校验/同步依赖）
    bash /mnt/d/.new_project/_scratch/inner.sh regen dockersetup

    # 重新生成（改完 cases.json 或参考实现之后）
    bash /mnt/d/.new_project/_scratch/inner.sh regen dockersetup \
        --out-dir /mnt/d/.new_project/deployfix/testdata/golden/dockersetup

Go 侧对位的包是 `internal/install/win`：装配守卫在 `docker_assembly_test.go`，
重放在 `docker_golden_test.go`。

**这一层冻的是什么**（判据 | 参考实现 | 冻住的是）：

| 判据 | 参考实现 | 冻住的是 |
|---|---|---|
| `detect` | `docker_setup.detect_docker` | 装没装 / 服务状态那一行怎么解析 / 引擎能不能应答 / `engine_note` 的 200 字截断 / `installed` 的两条来源 |
| `is_admin` | `docker_setup.is_admin` | **`net session` 退出码 == 0** 这条口径（**不是** token 检查）+ 非 Windows 恒假 |
| `plan` | `docker_setup.plan_docker` | 三档（ready / install / start）+ 文案 + **键序**（`need_ask`/`kind`/`state`/`blocked`/`message`） |
| `install` | `docker_setup.install_docker` | 五条出口（reuse / blocked / winget / 下载+安装 / 等待）+ 每一步的真实结果 + `say` **逐字进度文本** + 结果 dict 的**键序** |
| `relaunch` | `docker_setup.relaunch_as_admin` | 非 Windows 恒假（Windows 那一支**未迁**，见下） |
| `constants` | 模块级四个字面量 | 四个常量一个都不许漂 |

**注入面**（每一条都是"读机器 / 写机器 / 起子进程 / 出网 / 读时钟"）：

| 参考实现里的名字 | 换成 |
|---|---|
| `docker_setup.shutil.which` | 假 `which`（进 `calls`） |
| `docker_setup.os.name` / `os.environ` | 假 `os`（`environ` 进 `calls`） |
| `docker_setup.DOCKER_DESKTOP_EXE`（`.exists()`） | 假 Path（`exists` 进 `calls`） |
| `runner=`（`_run` 的对位） | 假 runner（**argv + timeout** 进 `calls`） |
| `downloader=`（`urlretrieve` 的对位） | 假下载器（**url + 落地路径**进 `calls`；可抛） |
| `launcher=`（`Popen` 的对位） | 假启动器（**exe**进 `calls`；可抛） |
| `say=` | 假 `say`（**逐字文本**进 `calls` —— 它就是页面上那条进度文本） |
| `time.time()` / `time.sleep(5)` | 假时钟（**不进 `calls`**，见下） |

**一次真子进程、一次真连接、一次真写盘、一次真弹窗都没有。**

# 三条口径（都是"会不会变成假判据"的决定）

1. **时钟不进 `calls`**：Python 的 `time.time()` 是 float、Go 的 `Now` 是 `time.Time`；
   把两者的字面量对齐会引进一条**与判据无关**的格式判据。轮询次数由 runner 的调用序列钉住
   （每次探测 = 固定几条 argv），"缺省 `wait_s=240` 那一档"由 Go 侧单测
   `TestInstallDockerWaitDefaultIsTwoForty` 单独钉（`go-lessons.md` 第 223 条）。
2. **`install` 的重型分支**：本域**永远**注入假 downloader / launcher，并且断言它们**只被记录、
   不被真调用**（真调用会下一个 500MB 的安装器）。下载失败那条用例用的是**假下载器抛异常**，
   不是真网络失败。
3. **异常只冻类名**：`install_docker` 的 `except Exception` 折出来的那句人话里带
   `type(exc).__name__` —— 金标里记的是**参考实现真正会给出的类名**（`OSError`），
   Go 侧用注入的 `ErrorType` 对齐那一格（`str(exc)` 那一半逐字比）。

**敏感值一律掩码**：`_mask()` + `build()` 里的泄漏自查（掩码必须被真值喂过，
否则"掩码坏了"与"没有敏感值"长得一模一样）。

# 一处如实登记（不静默放过）

`docker_setup.relaunch_as_admin` 的 **Windows 那一支没迁**（D4：提权步骤永不代跑）——
本域只冻非 Windows 那一支（照参考实现回 `False`，且**一次 runner 调用都没有**）。
Windows 那一支在 Go 侧**响亮回 `*NotMigratedError`**，登记在 `notmigrated.go`，
断言在 `docker_assembly_test.go` 与 `acceptance/53`。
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
from deployfix import docker_setup as DS  # noqa: E402

if DS.__name__ != "deployfix.docker_setup":
    raise SystemExit(f"参考实现 import 错了：{DS!r} != deployfix.docker_setup")

DESKTOP_PATH = str(DS.DOCKER_DESKTOP_EXE)

# ── 记账（`calls`）────────────────────────────────────────────────────────────
CALLS: list = []
CLOCK = {"now": 0.0}


def jsonable(value):
    if isinstance(value, pathlib.PurePath):
        return str(value)
    if isinstance(value, tuple):
        return [jsonable(item) for item in value]
    if isinstance(value, list):
        return [jsonable(item) for item in value]
    if isinstance(value, dict):
        return {str(key): jsonable(item) for key, item in value.items()}
    return value


def rec(op: str, *payload) -> None:
    """`calls` 记账宏：一条调用 = `{op: 参数}` / `{op: [参数, …]}`。

    **注入面里不许直接 `CALLS.append`**：手写容易漏字段，而"哪一条没记账"是看不出来的洞。
    """
    if len(payload) == 0:
        CALLS.append({op: True})
    elif len(payload) == 1:
        CALLS.append({op: jsonable(payload[0])})
    else:
        CALLS.append({op: [jsonable(item) for item in payload]})


# ── 掩码 ──────────────────────────────────────────────────────────────────────
def _live_sensitive() -> list:
    out = []
    with contextlib.suppress(Exception):
        out.append(str(pathlib.Path.home()))
    import os
    for name in ("USERNAME", "USER", "LOGNAME"):
        value = os.environ.get(name) or ""
        if len(value) >= 3:
            out.append(value)
    with contextlib.suppress(Exception):
        import socket
        out.append(socket.gethostname())
    return [item for item in out if item]


def _mask(text) -> str:
    out = str(text)
    for needle in _live_sensitive():
        out = out.replace(needle, "<HOME>" if needle.startswith("/") or ":" in needle
                          else "<MASKED>")
    return out


def _mask_obj(value):
    if isinstance(value, str):
        return _mask(value)
    if isinstance(value, dict):
        return {_mask_obj(k): _mask_obj(v) for k, v in value.items()}
    if isinstance(value, list):
        return [_mask_obj(item) for item in value]
    return value


# ── 假件 ──────────────────────────────────────────────────────────────────────
def _put(table: dict, key: str, value) -> None:
    """**显式 put**：键名撞车当场抛（字典静默去重会让自检器失明）。"""
    if key in table:
        raise AssertionError(f"_snapshot 键名撞车：{key}")
    table[key] = value


def _snapshot() -> dict:
    """开跑前把**这一域要顶掉的每一个模块级名字**存下来（身份比对用）。"""
    saved: dict = {}
    _put(saved, "DS.shutil", DS.shutil)
    _put(saved, "DS.os", DS.os)
    _put(saved, "DS.time", DS.time)
    _put(saved, "DS.DOCKER_DESKTOP_EXE", DS.DOCKER_DESKTOP_EXE)
    return saved


ORIGINALS = _snapshot()


def _assert_restored() -> None:
    """收尾自检：注入面必须回到开跑前的**身份**。

    `shutil` / `os` / `time` 这些模块级名字 **pytest 自己也会用**（而且 `DS.time` 被顶掉之后
    `time.sleep` 就不再真的睡），所以这一条是**同一次运行里唯一**能把矛头指向泄漏者的警报 ——
    **不许省，也不许为了让它变绿而放宽**。
    """
    now = _snapshot()
    if set(now) != set(ORIGINALS):
        raise AssertionError("_snapshot 的键集变了："
                             + "、".join(sorted(set(now) ^ set(ORIGINALS))))
    leaked = [name for name, value in ORIGINALS.items() if now[name] is not value]
    for name, value in (("CALLS", CALLS),):
        if value:
            leaked.append(name)
    if leaked:
        raise AssertionError("regen 没有还原这些模块级名字：" + "、".join(leaked))


class _FakeDesktop:
    """假的 `DOCKER_DESKTOP_EXE`（只用到 `.exists()` 与 `str()`）。

    **每次调用现读 `state["desktop"]`**：装完那一步会把它翻成 True（"装上之后痕迹就出现了"
    —— 与真机器同形，也让"等就绪"那一支有路可走）。
    """

    def __init__(self, state: dict):
        self._state = state

    def exists(self) -> bool:
        rec("exists", DESKTOP_PATH)
        return bool(self._state.get("desktop"))

    def __str__(self) -> str:
        return DESKTOP_PATH

    def __fspath__(self) -> str:
        return DESKTOP_PATH


class _FakeEnviron:
    """假的 `os.environ`：**只用到 `.get(name, default)`**（那正是参考实现用到的全部）。"""

    def __init__(self, values: dict):
        self._values = dict(values or {})

    def get(self, name, default=None):
        rec("environ", name)
        return self._values.get(name, default)


def _fake_which(state: dict):
    def which(name):
        rec("which", name)
        value = state.get(name)
        return value or None
    return which


def _fake_environ(state: dict):
    return _FakeEnviron(state.get("environ") or {})


def _after_install(state: dict) -> None:
    """"装完那一刻机器就变了"：docker 出现 / 引擎起来 / 安装痕迹出现。

    没有这一步，"等引擎就绪"那一支在假件下**永远走不到**（`which` 是静态的）——
    那会让"装完 → 就绪"这条最重要的出口变成一条没人走过的判据（`go-lessons.md` 第 208 条）。
    """
    if state.get("docker_after"):
        state["docker"] = state["docker_after"]
    if state.get("desktop_after"):
        state["desktop"] = True
    if state.get("engine_ok_after"):
        state["engine_ok"] = True


def _fake_runner(state: dict):
    """假 `runner`：按用例声明的状态回答那几条命令，并把 argv + timeout 记进 `calls`。"""
    counter = {"version": 0}

    def run(argv, *, timeout=60):
        argv = [str(item) for item in argv]
        rec("run", argv, timeout)
        head = argv[0]
        docker_exe = state.get("docker") or ""
        if docker_exe and head == docker_exe and "version" in argv:
            counter["version"] += 1
            ready = bool(state.get("engine_ok"))
            after = int(state.get("ready_after") or 0)
            if after and counter["version"] >= after:
                ready = True
            if ready:
                return 0, state.get("engine_version") or ""
            return 1, state.get("engine_note") or ""
        if docker_exe and head == docker_exe and "compose" in argv:
            if state.get("compose_ok"):
                return 0, state.get("compose_version") or "Docker Compose version v2.29.0"
            return 1, ""
        if head == "sc":
            line = state.get("service_line") or ""
            return (0, line) if line else (1, "")
        if head == "net":
            return (0, "") if state.get("admin") else (2, "Access is denied.")
        if state.get("winget") and head == state["winget"]:
            _after_install(state)
            return int(state.get("winget_rc") or 0), state.get("winget_out") or ""
        if len(argv) >= 3 and argv[1] == "install" and argv[2] == "--quiet":
            _after_install(state)
            return int(state.get("installer_rc") or 0), state.get("installer_out") or ""
        return 1, ""

    return run


def _fake_downloader(state: dict):
    def downloader(url, target):
        rec("download", str(url), str(target))
        if state.get("download_fails"):
            raise OSError("连接被重置")
        return None
    return downloader


def _fake_launcher(state: dict):
    def launcher(path):
        rec("launch", str(path))
        if state.get("launch_fails"):
            raise OSError("Docker Desktop 起不来")
        return None
    return launcher


def _fake_say():
    def say(message):
        rec("say", str(message))
    return say


def _fake_sleep(seconds):
    # 不记 `calls`（见文件头口径 ①：时钟那一格不进契约）。
    CLOCK["now"] += float(seconds)


def _fake_time_module():
    return types.SimpleNamespace(time=lambda: CLOCK["now"], sleep=_fake_sleep)


@contextlib.contextmanager
def injected(state: dict):
    """把 `docker_setup` 的模块级机器面换成假件（`runner` 等由调用方传）。"""
    global CLOCK
    saved = _snapshot()
    CLOCK = {"now": 0.0}
    DS.shutil = types.SimpleNamespace(which=_fake_which(state))
    DS.os = types.SimpleNamespace(environ=_fake_environ(state), name=state.get("os_name") or "posix")
    DS.time = _fake_time_module()
    DS.DOCKER_DESKTOP_EXE = _FakeDesktop(state)
    try:
        yield
    finally:
        DS.shutil = saved["DS.shutil"]
        DS.os = saved["DS.os"]
        DS.time = saved["DS.time"]
        DS.DOCKER_DESKTOP_EXE = saved["DS.DOCKER_DESKTOP_EXE"]


# ── 逐条用例（`fn` 分派）──────────────────────────────────────────────────────
DISPATCH: dict = {}


def _register(name):
    def wrapper(fn):
        DISPATCH[name] = fn
        return fn
    return wrapper


def _state(case: dict) -> dict:
    """取（并**记住**）这一条用例的机器状态。

    **必须是同一份对象**：注入面里有两个消费者 —— 模块级假件（`which` / `_FakeDesktop` /
    `os.environ`）与函数参数（`runner` / `downloader` / `launcher`）。装完那一刻
    `_after_install()` 会改这份状态（docker 出现 / 引擎起来）—— 如果两边各持一份拷贝，
    "装完 → 就绪"那条出口就会被**静默跳过**（第一版就是这样：`after` 还是 `docker=""`）。
    """
    if "_state" not in case:
        case["_state"] = dict(case.get("state") or {})
    return case["_state"]


@_register("detect")
def _c_detect(case):
    """`detect_docker`（10 格返回值的**值 + 键序**）。"""
    state = _state(case)
    return DS.detect_docker(runner=_fake_runner(state),
                            environ=_fake_environ(state))


@_register("is_admin")
def _c_is_admin(case):
    """`is_admin`（**`net session` 退出码 == 0** 那条口径）。"""
    state = _state(case)
    return DS.is_admin(runner=_fake_runner(state))


@_register("plan")
def _c_plan(case):
    """`plan_docker`（三档 + 文案 + 键序）。"""
    state = _state(case)
    return DS.plan_docker(runner=_fake_runner(state))


@_register("install")
def _c_install(case):
    """`install_docker`（五条出口 + `say` 逐字进度文本 + 结果 dict 的键序）。"""
    state = _state(case)
    wait = case.get("wait_s")
    kwargs = {"say": _fake_say(), "runner": _fake_runner(state),
              "downloader": _fake_downloader(state), "launcher": _fake_launcher(state)}
    if wait is not None:
        kwargs["wait_s"] = int(wait)
    return DS.install_docker(**kwargs)


@_register("relaunch")
def _c_relaunch(case):
    """`relaunch_as_admin`（只冻非 Windows 那一支 —— Windows 那一支**未迁**）。"""
    # 第十批合并轮（纯风格等价改写）：这里原来有一行 `state = _state(case)`（F841 死代码）。
    # `_state()` 是**纯查表**（无副作用）⇒ 删掉调用**行为等价**；金标 `expected.json` 逐字节未变。
    return DS.relaunch_as_admin([])


@_register("constants")
def _c_constants(case):
    """常量表：会被用户看见的口径常量逐个列出来（缺一个就是一个漂移入口）。"""
    return {
        "DOCKER_DESKTOP_EXE": str(DS.DOCKER_DESKTOP_EXE),
        "DOCKER_DESKTOP_URL": DS.DOCKER_DESKTOP_URL,
        "DOCKER_SERVICE": DS.DOCKER_SERVICE,
        "WINGET_ID": DS.WINGET_ID,
    }


def _run_case(case: dict) -> dict:
    """跑一条用例：只在 `injected()` 里跑（**机器面全是假件**），返回 (result, calls)。"""
    CALLS.clear()
    state = _state(case)
    with injected(state):
        fn = case["fn"]
        if fn not in DISPATCH:
            raise AssertionError(f"未知 fn：{fn}")
        try:
            result = DISPATCH[fn](case)
        except Exception:  # noqa: BLE001 —— 异常分支**只冻类名**（见文件头）
            result = {"error": "<EXC>"}
        calls = jsonable([dict(item) for item in CALLS])
    CALLS.clear()
    return {"result": jsonable(result), "calls": calls}


# ── 组装 ──────────────────────────────────────────────────────────────────────
GROUPS = (("detect_cases", "detect"), ("admin_cases", "admin"), ("plan_cases", "plan"),
          ("install_cases", "install"), ("misc_cases", "misc"))


def _assert_ids(cases: dict, groups: dict) -> None:
    """自核：cases 里的 id ↔ expected 的键**逐个相等且唯一**（每个分组各判一次）。"""
    for cases_key, expected_key in GROUPS:
        want = [str(case["id"]) for case in (cases.get(cases_key) or [])]
        if len(set(want)) != len(want):
            raise AssertionError(f"{cases_key}: cases 里有重复 id：{want}")
        got = list(groups[expected_key])
        if sorted(got) != sorted(want):
            raise AssertionError(
                f"{cases_key}: cases 与 expected 的键不相等：缺 {sorted(set(want) - set(got))}、"
                f"多 {sorted(set(got) - set(want))}")

        print(f"  自核 {expected_key}: {len(want)} 例（id ↔ expected 键逐个相等且唯一）")


def build(cases: dict) -> dict:
    home = str(cases.get("home") or "/home/tester")
    # 第十批合并轮（纯风格等价改写）：原来这里是 `snapshot = _snapshot()`（F841 死代码）。
    # `_snapshot()` 是**纯函数**（`ORIGINALS = _snapshot()` 在导入期已经调过一次，无副作用）
    # ⇒ 删掉这一行**行为等价**；金标逐字节未变。
    forbidden = [item for item in _live_sensitive() if item != home]
    buckets = {expected: {} for _, expected in GROUPS}
    for cases_key, expected_key in GROUPS:
        for case in cases.get(cases_key) or []:
            buckets[expected_key][str(case["id"])] = _mask_obj(_run_case(case))
    buckets["constants"] = _mask_obj({"result": _c_constants({}), "calls": []})
    _assert_restored()
    _assert_ids(cases, buckets)
    leaked = []
    for name, group in buckets.items():
        for case_id, row in group.items():
            blob = json.dumps(row, ensure_ascii=False)
            leaked.extend(f"{name}/{case_id}:<敏感值 {len(needle)} 字符>"
                          for needle in forbidden if needle in blob)
    if leaked:
        raise AssertionError("敏感值泄漏进金标：" + "、".join(leaked))
    return {
        "note": "由 regen.py 跑参考实现生成（`docker_setup.py` 242 行：真 detect_docker / "
                "is_admin / install_docker / plan_docker / relaunch_as_admin，"
                "**假 runner + 假下载器 + 假启动器 + 假 shutil/os/time/DOCKER_DESKTOP_EXE**）。"
                "**一次真子进程、一次真连接、一次真写盘都没有**；`calls` 冻的是**机器面的实参、"
                "次序与超时** + `say` 的逐字进度文本。时钟那一格不进 `calls`（口径见 regen.py 文件头 ①）。"
                "`relaunch_as_admin` 只冻非 Windows 那一支（Windows 那一支未迁，见文件头）。"
                "敏感值已掩码，**不要手改**",
        **buckets,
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
    total = sum(len(expected.get(key) or {}) for _, key in GROUPS)
    print(f"已写 expected.json：{total} 条（+ constants 1 条）")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
