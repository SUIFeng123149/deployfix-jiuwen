r"""`backfill/*` 金标的参考侧生成器（P3 第十三块 · W3）。

用法（**在 ext4 沙盒里跑**，输出写回 D: 权威副本）：

    bash /mnt/d/.new_project/_scratch/inner.sh regen backfill
    bash /mnt/d/.new_project/_scratch/inner.sh regen backfill \
        --out-dir /mnt/d/.new_project/deployfix/testdata/golden/backfill

Go 侧对位的包是 `internal/web`（`BackfillDeployed`）：重放在 `golden_test.go`，
真原语判据在 `backfill_test.go`（真写一次 `deployed.json`），装配守卫也在那儿。

**这一层冻的是什么**（判据 | 参考实现 | 冻住的是）：

| 判据 | 参考实现 | 冻住的是 |
|---|---|---|
| 交给 `register` 的那一份 **kwargs** | `_backfill_deployed` 620–630 | 七格事实的**取值与优先级**：`ports`（健康目标 + 真起过）、`port`（`facts.port or ports[0]`）、`start_cmds`（本次会话起的优先 + 还活着的、**全量去重**）、`start_cwd`、`entry`、`log_hint`、`env_patches`、`last_result`/`last_message`、`url`、`source`/`commit`/`session_id` |
| `form` 的**唯一分支** | 579 / 621 | `deploy_method ∈ {compose,dockerfile,helm,k8s,deps,container}` → `compose`，其余 → `local` |
| `entry` 的两档优先级 | 581–587 | 容器形态保 `facts.compose_file`；本地形态**优先项目自带的启动脚本**（`find_run_script`） |
| 进程来源的**两趟** | 569–572 | `for_root(root)` 一趟 + `for_root(root, alive_only=True)` 一趟；"本次会话起的"与"还活着的历史服务"的**次序** |
| 摘要截断 | 629 | `[:400]` 是**字符**不是字节 |
| 老假登记的清理 | 631–638 | `root` 像 URL **且** `source in (location, row.root)` 才 `remove`（三条判据的与） |

**注入面**（每一条都是"读机器 / 起子进程 / 写盘"）：

| 参考实现里的名字 | 换成 |
|---|---|
| `deployed.register` | 假件（**kwargs 逐字进 `calls`**） |
| `deployed.load` / `deployed.remove` | 假件（`calls` 记一次 `load` 与逐条 `remove`） |
| `deployed.looks_like_url` | **真实现**（纯正则，是判据本身） |
| `procs.for_root` | 假件（`calls` 记 `(root, alive_only)`）；返回的行是**真 `Proc` dataclass**（于是 `p not in mine` 的字段值比较语义是真的） |
| `intake.discover.facts_of` | 假件（回用例的 `facts`；`calls` 记项目 root） |
| `intake.deploy_detect.find_run_script` | 假件（回用例给的脚本路径；`calls` 记 root） |
| `ctx.store.commands` | 假件（`calls` 记 session_id） |
| `intake.reuse.env_patches_from_scripts` | **真实现**，且**真读盘**：用例声明的启动脚本由 regen 真写到临时工程目录里（真实 IO） |
| `intake.reuse.env_patches_from_commands` / `merge_env_patches` | **真实现**（纯函数） |

**为什么把 `reuse.pick-folder` 那三个函数留真**：环境补丁的**合并优先级**（脚本里的先、
会话命令的后）就是这一段契约的一部分 —— 把它们也假掉，金标就只能冻"调用过"，冻不住顺序。
真实现读的是**临时目录里的真脚本**（真实 IO），所以"`source` 是相对路径、不含本机路径"这条
也顺带被钉住。

**假件怎么顶**（`go-lessons` 第 216 条：`from deployfix import X` 走**包属性**）：
本域**不换模块对象**，而是直接顶 `deployfix.deployed` / `deployfix.procs` /
`deployfix.intake.discover` / `deployfix.intake.deploy_detect` 上**被引用到的那几个属性**
（那正是第 216 条教训的正解：引用解析到的就是属性）；`_snapshot()` 逐个记下原值，
`_assert_restored()` 按**身份**比对 —— 漏还原一项就是往后面的用例泄漏一个假件。

**一次真子进程、一次真出网都没有；写盘只有两处，都在临时目录里**：regen 自己写用例声明的
启动脚本、`tempfile.TemporaryDirectory` 的清理。**生产闸门不进本域契约**（本层一个原语都不新起）。

**异常分支只冻类名**：本段在参考实现里整段被 `with contextlib.suppress(Exception)` 包着，
所以"出错"在这条路上表现为**没有 `register` 调用**（而不是抛）—— 用例 `register_raises`
冻的就是它：`register` 抛了之后**不再清假登记**（参考实现的 `register` 在清理之前）。
"""
from __future__ import annotations

import argparse
import contextlib
import copy
import json
import pathlib
import sys
import tempfile

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]  # testdata/golden/<域>/regen.py → deployfix/
sys.path.insert(0, str(ROOT.parent / "python-reference"))   # `_ref`（参考实现已归档）
from _ref import ensure_on_path  # noqa: E402  （找不到会响亮回错，绝不静默）

ensure_on_path()

# ── 参考实现（**逐文件 import**，不许 `import deployfix`）──────────────────────
from deployfix import deployed as dp_mod  # noqa: E402
from deployfix import procs as pr_mod  # noqa: E402
from deployfix.intake import deploy_detect as detect_mod  # noqa: E402
from deployfix.intake import discover as discover_mod  # noqa: E402
from deployfix.web import app as webapp  # noqa: E402

RESOURCES: tuple = ()

CALLS: list = []
PYHOME = str(pathlib.Path.home())
# 每一条用例换一次：这一条用例的真临时工程目录（掩码时换成 `<TMP>`）。
CASE_ROOT = ""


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
    pairs = [(home, "<HOME>"), (PYHOME, "<HOME>")]
    if CASE_ROOT:
        pairs.append((str(CASE_ROOT), "<TMP>"))
        pairs.append((str(pathlib.Path(CASE_ROOT).resolve()), "<TMP>"))
    with contextlib.suppress(Exception):
        import getpass

        pairs.append((str(getpass.getuser()), "<USER>"))
    with contextlib.suppress(Exception):
        import socket

        pairs.append((str(socket.gethostname()), "<HOST>"))
    with contextlib.suppress(Exception):
        import platform as _pl

        pairs.append((str(_pl.node()), "<HOST>"))
    # **按长度倒序**（`.../proj/back` 是 `.../proj` 的前缀：先替换短的会留下半截路径）。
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


def live_expand(value, root: str, home: str = "/home/tester"):
    """把用例里的三个占位符换成真值。

    - `<TMP>` → **这一条用例的真临时工程目录**（regen 真把它建出来、真写 `files` 里的脚本；
      掩码时换回 `<TMP>`）；
    - `<LIVE_HOME>` → 固定 home（与其余域同口径）；
    - `<REAL_HOME>` → **跑 regen 这台机器**的真 home（掩码必须被真值喂过：
      掩码坏了 → `expected.json` 里出现真 home → `build()` 的敏感值自查当场抛）。
    """
    if isinstance(value, str):
        return (value.replace("<TMP>", root).replace("<LIVE_HOME>", home)
                .replace("<REAL_HOME>", PYHOME))
    if isinstance(value, dict):
        return {live_expand(key, root, home): live_expand(item, root, home)
                for key, item in value.items()}
    if isinstance(value, list):
        return [live_expand(item, root, home) for item in value]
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
    """**显式 put**：键名撞车当场抛（字典静默去重会让自检器失明）。"""
    if key in table:
        raise AssertionError(f"_snapshot 键名撞车：{key}")
    table[key] = value


# ── 假件：被引用到的**属性**（包属性路径；第 216 条教训的正解）──────────────────
class _FakeCtx:
    """`ToolContext` 里这一层用得到的两格：`project` 与 `store`。"""

    def __init__(self, project, store):
        self.project = project
        self.store = store


class _FakeStore:
    def __init__(self, commands):
        self._commands = commands

    def commands(self, session_id):
        rec("commands", session_id)
        return copy.deepcopy(self._commands)


class _FakeReport:
    def __init__(self, summary):
        self.summary = summary


class _Project:
    """假项目对象：`facts_of` 与 `health_targets` 两处读它。"""

    def __init__(self, root, health_targets):
        self.root = root
        self.health_targets = [_Target(item) for item in health_targets]


class _Target:
    def __init__(self, item):
        self.compose_service = item.get("compose_service")
        self.port = item.get("port")
        self.origin = item.get("origin", "ports")


class _Profile:
    """`prepare_project` 的那一份：这一层只用它的 `.root`（`facts.root` 缺席时的兜底）。"""

    def __init__(self, root):
        self.root = root


def make_fakes(case: dict):
    """造这一条用例的七个假件（每个都对应参考实现里的一个调用点）。"""
    root = str(case.get("root") or "")
    pids_alive = {int(pid) for pid in (case.get("alive_pids") or [])}
    # ⚠ 用**真 `Proc` dataclass**：`p not in mine` 的语义就是它的 `__eq__`（字段值比较）。
    # （纯风格：原来是 `for` + `append` 的循环 —— ruff `PERF401`，改成等价的推导式。）
    procs = [
        pr_mod.Proc(pid=int(row.get("pid") or 0), root=str(row.get("root") or ""),
                    cwd=str(row.get("cwd") or ""),
                    argv=[str(a) for a in (row.get("argv") or [])],
                    session_id=str(row.get("session_id") or ""),
                    port=int(row.get("port") or 0),
                    label=str(row.get("label") or ""))
        for row in (case.get("procs") or [])
    ]

    def fake_for_root(root, *, deps=None, alive_only=False):
        rec("for_root", str(root), bool(alive_only))
        key = pr_mod._norm(root)
        rows = [row for row in procs if pr_mod._norm(row.root) == key]
        if not alive_only:
            return rows
        # `forget(...)`（把已退出的登记摘掉）那一笔**写盘**不进本域契约：
        # 它在 `procs` 域自己的金标里冻着，这里只回"还活着的那几条"。
        return [row for row in rows if row.pid in pids_alive]

    def fake_register(**kwargs):
        rec("register", {str(key): jsonable(value) for key, value in sorted(kwargs.items())})
        if case.get("register_raises"):
            raise RuntimeError("登记表写不进去（用例注入）")
        return dp_mod.Deployed(root=str(kwargs.get("root") or ""))

    def fake_load():
        rec("load")
        return [dp_mod.Deployed(id=str(row.get("id") or ""), root=str(row.get("root") or ""),
                                source=str(row.get("source") or ""))
                for row in case.get("rows") or []]

    def fake_remove(item_id):
        rec("remove", str(item_id))
        return True

    def fake_facts_of(project):
        rec("facts_of", str(getattr(project, "root", "")))
        return copy.deepcopy(case.get("facts") or {})

    def fake_find_run_script(root):
        rec("find_run_script", str(root))
        target = case.get("find_run_script")
        if not target:
            return None
        return pathlib.Path(str(target))

    store = _FakeStore(case.get("commands") or []) if case.get("store", True) else None
    ctx = _FakeCtx(_Project(root, case.get("health_targets") or []), store)
    profile = _Profile(str(case.get("profile_root") or root))
    summary = str(case.get("summary") or "")
    if case.get("summary_repeat"):
        char, count = case["summary_repeat"]
        summary = str(char) * int(count)
    report = _FakeReport(summary)
    return {
        "for_root": fake_for_root, "register": fake_register, "load": fake_load,
        "remove": fake_remove, "facts_of": fake_facts_of,
        "find_run_script": fake_find_run_script,
    }, ctx, profile, report


# ── 注入 / 还原 ──────────────────────────────────────────────────────────────
def _snapshot() -> dict:
    """开跑前把**这一域要顶掉的每一个属性**存下来（身份比对用）。"""
    saved: dict = {}
    for name, module in (("deployed_register", dp_mod), ("deployed_load", dp_mod),
                         ("deployed_remove", dp_mod), ("procs_for_root", pr_mod),
                         ("discover_facts_of", discover_mod),
                         ("detect_find_run_script", detect_mod)):
        attribute = name.split("_", 1)[1]
        _put(saved, name, getattr(module, attribute))
    return saved


ORIGINALS = _snapshot()


@contextlib.contextmanager
def injected(case: dict):
    saved = _snapshot()
    fakes, ctx, profile, report = make_fakes(case)
    dp_mod.register = fakes["register"]
    dp_mod.load = fakes["load"]
    dp_mod.remove = fakes["remove"]
    pr_mod.for_root = fakes["for_root"]
    discover_mod.facts_of = fakes["facts_of"]
    detect_mod.find_run_script = fakes["find_run_script"]
    CALLS.clear()
    try:
        yield ctx, profile, report
    finally:
        dp_mod.register = saved["deployed_register"]
        dp_mod.load = saved["deployed_load"]
        dp_mod.remove = saved["deployed_remove"]
        pr_mod.for_root = saved["procs_for_root"]
        discover_mod.facts_of = saved["discover_facts_of"]
        detect_mod.find_run_script = saved["detect_find_run_script"]
        # ⚠ **不要**在这里 `CALLS.clear()`：调用记录是这一域的主要产出，
        # `run_case` 还要读它（第一版就是这么把 `calls` 弄空的 —— 金标全空、测试全绿）。


def _assert_restored() -> None:
    """收尾自检：注入面必须回到开跑前的**身份**，同域全局也必须清空。"""
    now = _snapshot()
    if set(now) != set(ORIGINALS):
        raise AssertionError("_snapshot 的键集变了："
                             + "、".join(sorted(set(now) ^ set(ORIGINALS))))
    leaked = [name for name, value in ORIGINALS.items() if now[name] is not value]
    for name, value in (("CALLS", CALLS), ("CASE_ROOT", CASE_ROOT)):
        if value:
            leaked.append(name)
    if leaked:
        raise AssertionError("regen 没有还原这些模块级名字：" + "、".join(leaked))


# ── 逐条用例（`fn` 分派）─────────────────────────────────────────────────────
DISPATCH: dict = {}


def _register(name):
    def wrapper(fn):
        DISPATCH[name] = fn
        return fn
    return wrapper


@_register("backfill")
def _c_backfill(case):
    """整段 `SessionWorker._backfill_deployed`（判据 = `calls` 里那次 `register` 的 kwargs）。"""
    with injected(case) as (ctx, profile, report):
        worker = webapp.SessionWorker(str(case.get("location") or ""), {},
                                      str(case.get("session_id") or ""), mission="bringup")
        registered = False
        # 参考实现在 `_run` 里整段 `with contextlib.suppress(Exception)`：
        # **出错 = 没有 register 调用**（不是抛出去）—— 用例 `register_raises` 冻的就是它。
        try:
            worker._backfill_deployed(ctx, profile, str(case.get("state") or ""), report)
            registered = True
        except Exception:  # noqa: BLE001 —— 与调用方那句 suppress 同口径
            registered = False
    return {"registered": registered}


def run_case(case: dict, home: str) -> dict:
    global CASE_ROOT
    CALLS.clear()
    CASE_ROOT = ""
    # 每一条用例一个**真临时工程目录**：用例声明的启动脚本真写进去（`env_patches_from_scripts`
    # 真读它 —— 那是这一域唯一的"真 IO"），场景里的 `<TMP>` 占位符也换成它。
    with tempfile.TemporaryDirectory(prefix="df-golden-backfill-") as tmp:
        # 临时目录**本身就是**这一条用例的工程目录（用例里的 `<TMP>` 就是它）。
        root = pathlib.Path(tmp)
        CASE_ROOT = str(root)
        live = live_expand(copy.deepcopy(case), str(root), home)
        for name, text in (live.get("files") or {}).items():
            path = root / name
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_text(str(text), encoding="utf-8")
        # 用例自己的 root 与 facts.root 必须是**同一个**占位符族（否则就是把两条事实写矛盾了）：
        # 不一致的用例在 regen 阶段就当场抛，而不是生成一份看着正常的金标。
        facts_root = (live.get("facts") or {}).get("root") or ""
        if facts_root and facts_root != live["root"]:
            raise AssertionError(f"facts.root 与用例 root 对不上：{facts_root!r} "
                                 f"vs {live['root']!r}")
        fn = live["fn"]
        if fn not in DISPATCH:
            raise AssertionError(f"未知 fn：{fn}")
        try:
            result = DISPATCH[fn](live)
        except Exception:  # noqa: BLE001 —— 异常分支**只冻类名**（见文件头）
            result = {"error": "<EXC>"}
        calls = jsonable([dict(item) for item in CALLS])
    CALLS.clear()
    row = {"result": _mask_obj(jsonable(result), home), "calls": _mask_obj(calls, home)}
    CASE_ROOT = ""
    return row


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
        "note": "由 regen.py 跑参考实现（`web/app.py:545-638` 的 `SessionWorker._backfill_deployed`）"
                "生成；注入面：`deployed.{register,load,remove}` + `procs.for_root` + "
                "`intake.discover.facts_of` + `intake.deploy_detect.find_run_script` 全部顶成假件"
                "（逐条进 calls），而 `deployed.looks_like_url` 与 `intake.reuse` 的三个函数"
                "走**真实现**（`env_patches_from_scripts` 真读临时工程目录里的真脚本）。"
                "**一次真子进程、一次真出网都没有；写盘只有临时目录里的用例脚本。**"
                "`p not in mine` 用的是**真 `Proc` dataclass**（字段值比较）。"
                "异常分支只冻类名（掩码成 `<EXC>`）；敏感值已掩码，**不要手改**",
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

    if not hasattr(webapp.SessionWorker, "_backfill_deployed"):
        raise SystemExit("参考实现里找不到 SessionWorker._backfill_deployed —— 参考实现换了？")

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
