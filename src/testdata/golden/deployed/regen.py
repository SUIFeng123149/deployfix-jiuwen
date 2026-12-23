"""已部署项目登记 + 端口归属与冲突 + **状态与启停**金标的参考侧生成器。

（python: src/deployfix/deployed.py）

用法（ext4 沙盒里跑，输出写回 D:）：
  python3 testdata/golden/deployed/regen.py --out-dir /mnt/d/.new_project/deployfix/testdata/golden/deployed

注入点 —— 全部 monkeypatch，`finally` 还原（§11.1 的规矩：**动过的全局状态必须还原**）：
  - `_port_open`（端口有没有人应）、`_listen_rows`（监听表）、`_process_cmdline`（命令行）、
    `procs.parent_map`（父链）、`tracked_processes`（"谁的端口"映射，直接给注入值）；
  - **`winhost` 四个原语**（`pid_alive`/`process_command`/`process_created`/`kill_pid`）——
    `procs.Deps()` 的默认值就是取它们，所以换掉这一处，"谁还活着"在 Linux 上也能逐条对账；
  - **`procs.Deps` 换成"注入版工厂"**（`for_root` / `stop_project` 内部 `Deps()` 拿到的是注入结果）；
  - `_run`（compose 命令的执行器，**记录 argv/cwd/timeout** —— 命令形态是契约）、
    `_compose_cmd`（compose 探测的最终 argv）、`listeners_snapshot`、
    `procs.stop_project` / `procs.holders` / `procs.record`、`fs_clean.remove_tree`、
    `config.APP_DIR`（数据目录，日志与会话日志都在它下面）；
  - **后台起进程的三个边界**：`subprocess.Popen`（假的 child 对象）、`time`（固定 clock + 不睡）、
    `uuid.uuid4`（固定后缀）→ 于是"起了又秒死 / 真的活下来 / Popen 自己报错"三条路都能对账，
    且日志文件名**逐字可复现**；
  - `compose` 域的 `_run`（探测表 → 候选顺序/回落路径）。

其余全是**真实现**：派生语义、话术、去重、自愈写盘、日志汇总都照跑。
"""
from __future__ import annotations

import argparse
import contextlib
import json
import os
import pathlib
import sys
import tempfile
import types

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]
sys.path.insert(0, str(ROOT.parent / "python-reference"))   # `_ref`（参考实现已归档）
from _ref import ensure_on_path  # noqa: E402  （找不到会响亮回错，绝不静默）

ensure_on_path()

import deployfix.config as CFG  # noqa: E402
import deployfix.fs_clean as FS  # noqa: E402
import deployfix.winhost as WH  # noqa: E402
from deployfix import deployed as D  # noqa: E402
from deployfix import procs as P  # noqa: E402
from deployfix.services import compose as COMPOSE  # noqa: E402

HOME_TOKEN = "<HOME>"
TMP_TOKEN = "<TMP>"


# ── 通用 ─────────────────────────────────────────────────────────────────────

def make_facts(facts: dict) -> dict:
    alive = {int(pid) for pid in facts.get("alive", [])}
    cmdline = {int(k): v for k, v in (facts.get("cmdline") or {}).items()}
    parents = {int(k): int(v) for k, v in (facts.get("parents") or {}).items()}
    open_ports = {int(port) for port in facts.get("open", [])}
    listeners = [dict(row) for row in (facts.get("listeners") or [])]
    return {"alive": alive, "cmdline": cmdline, "parents": parents,
            "open": open_ports, "listeners": listeners}


def tracked_from(rows: list, facts: dict) -> dict:
    """用注入的 procs.json 行 + 活着的事实，跑**真** `tracked_processes`（deps 注入 → 不走缓存）。"""
    ports: dict[str, set[int]] = {}
    pids: dict[int, str] = {}
    for row in rows:
        root = row.get("root") or ""
        if not root or int(row.get("pid") or 0) not in facts["alive"]:
            continue
        key = P._norm(root)
        pid = int(row["pid"])
        pids[pid] = key
        port = int(row.get("port") or 0)
        if port > 0:
            ports.setdefault(key, set()).add(port)
    return {"ports": ports, "pids": pids}


def subst(value, tmp: str):
    """把 case 里的 `<HOME>` 换成真实的临时数据目录（递归）。"""
    if isinstance(value, str):
        return value.replace(HOME_TOKEN, tmp)
    if isinstance(value, list):
        return [subst(item, tmp) for item in value]
    if isinstance(value, dict):
        return {key: subst(item, tmp) for key, item in value.items()}
    return value


def mask(value, tmp: str):
    """把结果里的临时目录换回 `<TMP>`（否则金标不可复现）。"""
    if isinstance(value, str):
        return value.replace(tmp, TMP_TOKEN)
    if isinstance(value, list):
        return [mask(item, tmp) for item in value]
    if isinstance(value, dict):
        return {str(key): mask(item, tmp) for key, item in value.items()}
    return value


def jsonable(value):
    if isinstance(value, set):
        return sorted(value)
    if isinstance(value, dict):
        return {str(key): jsonable(item) for key, item in value.items()}
    if isinstance(value, (list, tuple)):
        return [jsonable(item) for item in value]
    return value


# ── 注入 ─────────────────────────────────────────────────────────────────────

class Stub:
    """假 child 对象（`subprocess.Popen` 的替身）：有 `pid`/`poll()` 就够本层用了。"""

    def __init__(self, pid: int, exit_code: int | None) -> None:
        self.pid = pid
        self._exit = exit_code

    def poll(self):
        return self._exit


@contextlib.contextmanager
def patched(facts: dict, tracked: dict, inject: dict, tmp: str):
    """按 case 的 facts/inject 换掉平台原语与命令执行（`finally` 逐项还原）。"""
    win = dict(inject.get("winhost") or {})
    alive = {int(pid) for pid in win.get("alive", sorted(facts["alive"]))}
    cmdline = {int(k): v for k, v in (win.get("cmdline") or facts["cmdline"]).items()}
    killable = {int(pid) for pid in win.get("kill", [])}
    kill_removes = bool(win.get("kill_removes"))

    saved = {
        "D._port_open": D._port_open, "D._listen_rows": D._listen_rows,
        "D._process_cmdline": D._process_cmdline, "D.tracked_processes": D.tracked_processes,
        "D.listeners_snapshot": D.listeners_snapshot, "D._compose_cmd": D._compose_cmd,
        "D._run": D._run, "D._pid_alive": D._pid_alive, "D._SPAWN_PROBE_S": D._SPAWN_PROBE_S,
        "D.time": D.time, "D.uuid": D.uuid, "D.subprocess": D.subprocess,
        "P.parent_map": P.parent_map, "P.Deps": P.Deps, "P.record": P.record,
        "P.stop_project": P.stop_project, "P.holders": P.holders,
        "CFG.APP_DIR": CFG.APP_DIR, "FS.remove_tree": FS.remove_tree,
        "WH.pid_alive": WH.pid_alive, "WH.process_command": WH.process_command,
        "WH.process_created": WH.process_created, "WH.kill_pid": WH.kill_pid,
        "COMPOSE._run": COMPOSE._run, "COMPOSE._cache": dict(COMPOSE._cache),
    }

    listeners = [dict(row) for row in facts["listeners"]]
    run_calls: list[dict] = []
    spawn_calls: list[dict] = []
    record_calls: list[dict] = []
    save_calls: list[dict] = []

    def injected_runner(argv, *, cwd="", timeout=120):
        run_calls.append({"argv": [str(a) for a in argv], "cwd": str(cwd), "timeout": timeout})
        spec = inject.get("run") or {}
        return int(spec.get("code", 0)), str(spec.get("out", ""))

    def injected_spawn(argv, cwd, row):
        spawn_calls.append({"argv": [str(a) for a in argv], "cwd": str(cwd)})
        queue = spawn_queue
        if not queue:
            raise SystemExit("spawn 注入用完了（金标用例给的条数少于实际调用次数）")
        item = queue.pop(0)
        return bool(item.get("ok")), str(item.get("message", "")), int(item.get("pid") or 0)

    spawn_queue = [dict(item) for item in (inject.get("spawn") or [])]

    def injected_deps(**kwargs):
        return real_deps(
            alive=kwargs.get("alive") or (lambda pid: int(pid) in alive),
            cmdline=kwargs.get("cmdline") or (lambda pid: cmdline.get(int(pid), "")),
            created=kwargs.get("created") or (lambda pid: None),
            kill=kwargs.get("kill") or (lambda pid: False),
        )

    def injected_record(*args, **kwargs):
        record_calls.append({"args": list(args), "kwargs": dict(kwargs)})
        return None

    def injected_stop_project(root, *, deps=None):
        return dict(inject.get("stop_project") or {})

    def injected_holders(root):
        return [dict(item) for item in (inject.get("holders") or [])]

    def injected_remove_tree(path, **kwargs):
        spec = inject.get("remove_tree") or {"ok": True, "why": ""}
        return bool(spec.get("ok")), str(spec.get("why", ""))

    real_deps = saved["P.Deps"]

    # 假 child：活着 = poll() 永远 None；死了 = 立即返回退出码
    popen_error = bool(inject.get("popen_error"))
    popen_alive = bool(inject.get("popen_alive"))
    popen_exit = int(inject.get("popen_exit", 3))

    def fake_popen(argv, **kwargs):
        if popen_error:
            raise FileNotFoundError(2, "No such file or directory")
        return Stub(pid=111, exit_code=None if popen_alive else popen_exit)

    clock = {"now": 1000.0}

    def monotonic():
        clock["now"] += 0.0
        return clock["now"]

    D._port_open = lambda port, timeout=0.3: int(port) in facts["open"]
    D._listen_rows = lambda: [dict(row) for row in listeners]
    D._process_cmdline = lambda pid: cmdline.get(int(pid or 0), "")
    D.tracked_processes = lambda ttl=2.0, deps=None: tracked
    D.listeners_snapshot = lambda ttl=2.0: [dict(row) for row in listeners]
    D._run = injected_runner
    if "compose_argv" in inject:
        argv = inject["compose_argv"]
        D._compose_cmd = lambda entry="": [str(a) for a in argv]
    D._pid_alive = lambda pid: popen_alive
    D._SPAWN_PROBE_S = 0.0
    real_time = saved["D.time"]
    D.time = types.SimpleNamespace(time=lambda: 1111111111.0, monotonic=monotonic,
                                   sleep=lambda seconds: None,
                                   strftime=real_time.strftime, gmtime=real_time.gmtime)
    D.uuid = types.SimpleNamespace(
        uuid4=lambda: types.SimpleNamespace(hex="deadbeefdeadbeef"))
    D.subprocess = types.SimpleNamespace(Popen=fake_popen, STDOUT=-2)

    P.parent_map = lambda processes=None: dict(facts["parents"])
    P.Deps = injected_deps
    P.record = injected_record
    P.stop_project = injected_stop_project
    P.holders = injected_holders

    def injected_wh_alive(pid):
        return int(pid) in alive

    def injected_wh_cmdline(pid):
        return cmdline.get(int(pid), "")

    def injected_wh_created(pid):
        return None

    def injected_wh_kill(pid, *, force=False, tree=False):
        pid = int(pid)
        if pid not in killable:
            return False
        if kill_removes:
            alive.discard(pid)
        return True

    WH.pid_alive = injected_wh_alive
    WH.process_command = injected_wh_cmdline
    WH.process_created = injected_wh_created
    WH.kill_pid = injected_wh_kill

    CFG.APP_DIR = pathlib.Path(tmp)
    FS.remove_tree = injected_remove_tree

    # compose 探测：`_run` 换成查表（表里没有 = 探不到），并在每条用例前后清缓存
    probe_table = {str(k): v for k, v in (inject.get("probe") or {}).items()}
    probe_raise = bool(inject.get("raise"))

    def compose_run(argv, timeout=20):
        if probe_raise:
            raise OSError("探测本身出错（模拟）")
        key = " ".join(str(a) for a in argv)
        spec = probe_table.get(key)
        if spec is None:
            return -1, ""
        return int(spec[0]), str(spec[1])

    COMPOSE._run = compose_run
    COMPOSE.invalidate_cache()

    saved_save = D.save

    def counting_save(rows):
        save_calls.append({"ids": [r.id for r in rows]})
        return saved_save(rows)

    D.save = counting_save

    try:
        yield {"run_calls": run_calls, "spawn_calls": spawn_calls,
               "record_calls": record_calls, "save_calls": save_calls,
               "spawn": injected_spawn, "runner": injected_runner}
    finally:
        D.save = saved_save
        for key, value in saved.items():
            if key == "COMPOSE._cache":
                COMPOSE._cache.update(value)
                continue
            target, _, attr = key.partition(".")
            module = {"D": D, "P": P, "CFG": CFG, "FS": FS, "WH": WH, "COMPOSE": COMPOSE}[target]
            setattr(module, attr, value)
        COMPOSE.invalidate_cache()


# ── 用例执行 ──────────────────────────────────────────────────────────────────

def find_item(rows: list, item_id):
    return next((row for row in rows if row.id == item_id), None)


def action_case(case: dict, tmp: str) -> dict:
    facts = make_facts(subst(case.get("facts") or {}, tmp))
    procs_rows = subst(case.get("procs") or [], tmp)
    deployed_rows = subst(case.get("deployed") or [], tmp)
    args = subst(case.get("args") or {}, tmp)
    inject = subst(case.get("inject") or {}, tmp)
    fn = case["fn"]

    write_registry(deployed_rows, procs_rows)
    make_dirs(case, deployed_rows, args, tmp)
    write_files(case, tmp)

    tracked = tracked_from(procs_rows, facts)
    with patched(facts, tracked, inject, tmp) as ctx:
        D._invalidate_runtime_caches()
        rows = D.load()
        item = find_item(rows, args.get("item_id"))
        out: dict = {}
        if fn == "status":
            listeners = facts["listeners"] if args.get("with_listeners") else None
            out["result"] = D.status(item, listeners=listeners)
        elif fn == "list":
            out["result"] = D.list_with_status()
        elif fn == "start":
            out["result"] = D.start(item, spawn=ctx["spawn"] if inject.get("spawn") else None)
        elif fn == "stop":
            out["result"] = D.stop(item)
        elif fn == "down":
            out["result"] = D.down(item)
        elif fn == "purge":
            out["result"] = D.purge(item, delete_files=bool(args.get("delete_files", True)))
            out["remaining"] = [row.id for row in D.load()]
        elif fn == "restart":
            out["result"] = D.restart(item, spawn=ctx["spawn"] if inject.get("spawn") else None)
        elif fn == "logs":
            out["result"] = D.logs(item, tail=int(args.get("tail", 80)))
        elif fn == "open_folder":
            out["result"] = D.open_folder(item, opener=injected_opener(inject))
        elif fn == "open_path":
            out["result"] = D.open_path(args.get("path", ""), opener=injected_opener(inject))
        elif fn == "stop_holders":
            out["result"] = D.stop_holders(item, args.get("targets") or [])
        elif fn == "spawn":
            out["result"] = list(D._spawn_background(
                [str(a) for a in args["argv"]], pathlib.Path(item.start_cwd or item.root), item))
            out["recorded"] = [capture_record(call) for call in ctx["record_calls"]]
        elif fn == "procs_message":
            out["result"] = D._procs_message(str(args.get("prefix", "")), args.get("result") or {})
        elif fn == "session_open":
            out["result"] = D.session_open_commands(str(args.get("session_id", "")),
                                                    store=fake_store(inject))
        elif fn == "refresh_start":
            out["result"] = D.refresh_start_commands(item, store=fake_store(inject))
            after = find_item(D.load(), item.id)
            out["stored"] = {"start_cmd": list(after.start_cmd),
                             "start_cmds": [list(c) for c in after.start_cmds]}
            out["save_calls"] = len(ctx["save_calls"])
        else:
            raise SystemExit(f"未知 fn：{fn}")

        if inject.get("run"):
            out["run_calls"] = ctx["run_calls"]
        if inject.get("spawn"):
            out["spawn_calls"] = ctx["spawn_calls"]
    return mask(jsonable(out), tmp)


def injected_opener(inject: dict):
    spec = inject.get("opener")
    if spec is None:
        return None
    return lambda path: (bool(spec.get("ok")), str(spec.get("message", "")))


def fake_store(inject: dict):
    """`session_open_commands` 的假 store（只实现 `commands(sid)`）。"""
    if inject.get("store_error"):
        class Boom:
            def commands(self, sid):
                raise OSError("读不到会话库（模拟）")

        return Boom()
    commands = inject.get("commands")
    if commands is None:
        return None

    class Fake:
        def commands(self, sid):
            return [dict(item) for item in commands]

    return Fake()


def capture_record(call: dict) -> dict:
    """`procs.record(...)` 的关键字（**只取入参** —— cmdline/created/registered 是环境事实）。"""
    result = {}
    for key in ("pid", "root", "cwd", "argv", "session_dir", "port", "label", "session_id",
                "log_path"):
        if key in call["kwargs"]:
            result[key] = call["kwargs"][key]
    return result


def make_dirs(case: dict, deployed_rows: list, args: dict, tmp: str) -> None:
    """把 case 里要用到的目录建出来（`missing_dirs` 除外 —— 那些是**故意不存在**的）。"""
    missing = {subst(item, tmp) for item in (case.get("missing_dirs") or [])}
    wanted: list[str] = []
    for row in deployed_rows:
        for key in ("root", "start_cwd"):
            value = row.get(key) or ""
            if value.startswith(tmp):
                wanted.append(value)
    entry = args.get("path")
    if isinstance(entry, str) and entry.startswith(tmp):
        wanted.append(entry)
    for path in wanted:
        if path in missing:
            continue
        pathlib.Path(path).mkdir(parents=True, exist_ok=True)


def write_files(case: dict, tmp: str) -> None:
    for raw, body in (case.get("files") or {}).items():
        path = pathlib.Path(subst(raw, tmp))
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(body, encoding="utf-8")


def write_registry(rows: list, procs_rows: list) -> None:
    D.save([D.Deployed(**{k: v for k, v in row.items() if k in D.Deployed.__dataclass_fields__})
            for row in rows])
    P.save([P.Proc(**{k: v for k, v in row.items() if k in P.Proc.__dataclass_fields__})
            for row in procs_rows])


def compose_case(case: dict) -> list:
    """compose 探测：跑**真** `_compose_cmd`（只把探测执行器换成查表）。"""
    saved_run = COMPOSE._run
    spec = case.get("probe") or {}
    raise_ = bool(case.get("raise"))

    def probe_run(argv, timeout=20):
        if raise_:
            raise OSError("探测本身出错（模拟）")
        item = spec.get(" ".join(str(a) for a in argv))
        if item is None:
            return -1, ""
        return int(item[0]), str(item[1])

    COMPOSE._run = probe_run
    COMPOSE.invalidate_cache()
    try:
        return [str(a) for a in D._compose_cmd("")]
    finally:
        COMPOSE._run = saved_run
        COMPOSE.invalidate_cache()


# ── 原有分组 ──────────────────────────────────────────────────────────────────

def registry_case(case: dict, tmp: str) -> dict:
    facts = make_facts(subst(case.get("facts") or {}, tmp))
    tracked = tracked_from(subst(case.get("procs") or [], tmp), facts)
    args = subst(case.get("args") or {}, tmp)
    fn = case["fn"]
    with patched(facts, tracked, {}, tmp):
        rows = D.load()
        item = find_item(rows, args.get("item_id"))
        listeners = facts["listeners"] if args.get("with_listeners") else None
        if fn == "declared_conflicts":
            result = D.declared_conflicts(rows)
        elif fn == "attribution":
            result = D.port_attribution(item, listeners=listeners)
        elif fn == "conflicts":
            result = D.port_conflicts(item, rows=rows, listeners=listeners)
        elif fn == "owners":
            result = D.port_owners(int(args["port"]), listeners=facts["listeners"])
        elif fn == "conflict_report":
            result = D.port_conflict_report(int(args["port"]), listeners=facts["listeners"])
        elif fn == "tracked":
            info = D.tracked_processes()
            result = {"ports": {root: sorted(ports) for root, ports in info["ports"].items()},
                      "pids": {str(pid): root for pid, root in info["pids"].items()}}
        else:
            raise SystemExit(f"未知 fn：{fn}")
    return mask(jsonable(result), tmp)


# ── P3 第十一块新增分组：`register`（**写面**）─────────────────────────────────
#
# 这一组冻的是 `deployed.register` 的**写面契约**（`internal/deployed/register.go` 的对位）：
#   ① 按 **`(expanduser(root), target)`** 去重合并（同 root 重复登记只出一条；换 target 出两条）；
#   ② `_apply_starts` / `_apply_ports` / `_apply_env_patches` 的**叠加与覆盖**语义
#      （显式传空 = 保留旧值；`form` 无条件覆盖；`env_patches` 按 key 合并、新值优先）；
#   ③ `last_message` 的**逐字文本**（`ask` 传的就是「已确认部署」那句）；
#   ④ 坏文件 / 老格式（裸列表）的**降级**（读不到 / 坏了 → 空表，**不抛**）；
#   ⑤ `root` 是仓库/网址 → **响亮报错**，且**报错之前一个字节都不写盘**。
#
# 注入面只有两个（其余全是**真实现**：`load` / `save` / `_slug` / `_apply_*` / `str(Path)`）：
#   - `D.uuid`（`uuid.uuid4().hex[:10]` → 新行 id 可复现）；
#   - `D._now`（`deployed_at` / `updated_at` 的时钟）。
# **一次真写盘都没有**：`DEPLOYFIX_HOME` 指向 `build()` 里的临时目录（与既有分组同一个）。
#
# **路径一律用字面量（`/srv/...`），不用 `<HOME>`** —— 这一组的输出里出现的是**登记数据**
# （用户给的 root），不是数据目录；用 `<HOME>` 会要求 Go 侧也做一遍替换，白白多一个注入面。
# 临时目录只出现在**文件位置**上，永远不进输出。


def write_raw_registry(text) -> None:
    """按 case 直接把 `deployed.json` 写成**原始文本**（`None` = 让文件不存在）。"""
    path = D.registry_path()
    if text is None:
        if path.exists():
            path.unlink()
        return
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(text, encoding="utf-8")


def seed_registry(case: dict) -> None:
    spec = case.get("initial")
    if spec == "broken":
        # 坏 JSON：`load()` 必须降级成空表（管理页要能打开），**不是**抛。
        write_raw_registry("{ 这不是 JSON")
        return
    if spec == "bare_list":
        # 老版本/手写的裸列表也认。
        write_raw_registry(json.dumps(jsonable(case.get("rows") or []), ensure_ascii=False))
        return
    if spec:
        write_raw_registry(json.dumps({"schema": 1, "updated_at": "2000-01-01T00:00:00Z",
                                       "deployed": jsonable(spec)}, ensure_ascii=False))
        return
    write_raw_registry(None)


def register_case(case: dict) -> dict:
    """跑 `deployed.register`（逐次记 `{ok, row}` / `{ok: false, error, message}`），再读最终整张表。"""
    seed_registry(case)
    ids = list(case.get("ids") or [])
    stamps = list(case.get("stamps") or [])
    saved_uuid, saved_now = D.uuid, D._now

    class FakeUUID:
        @staticmethod
        def uuid4():
            return types.SimpleNamespace(hex=ids.pop(0) if ids else "0" * 32)

    def fake_now() -> str:
        return stamps.pop(0) if stamps else "2000-01-01T00:00:00Z"

    D.uuid, D._now = FakeUUID, fake_now
    calls: list[dict] = []
    try:
        for kwargs in case.get("calls") or []:
            try:
                row = D.register(**kwargs)
                calls.append({"ok": True, "row": row.to_dict()})
            except Exception as exc:                        # noqa: BLE001 —— 只冻类名（掩码）+ 逐字文案
                calls.append({"ok": False, "error": "<EXC>", "message": str(exc)})
    finally:
        D.uuid, D._now = saved_uuid, saved_now
    table = [row.to_dict() for row in D.load()]
    return jsonable({"calls": calls, "table": table})



def build(cases: dict) -> dict:
    saved_home = os.environ.get("DEPLOYFIX_HOME")
    try:
        with tempfile.TemporaryDirectory(prefix="df-deployed-") as tmp:
            os.environ["DEPLOYFIX_HOME"] = tmp
            registry = {}
            for case in cases["registry_cases"]:
                write_registry(subst(case.get("deployed") or [], tmp),
                               subst(case.get("procs") or [], tmp))
                registry[case["id"]] = registry_case(case, tmp)
            actions = {}
            for case in cases["action_cases"]:
                actions[case["id"]] = action_case(case, tmp)
            register = {}
            for case in cases["register_cases"]:
                register[case["id"]] = register_case(case)
    finally:
        if saved_home is None:
            os.environ.pop("DEPLOYFIX_HOME", None)
        else:
            os.environ["DEPLOYFIX_HOME"] = saved_home
    return {
        "note": "由 regen.py 跑参考实现（平台与探测注入）生成，**不要手改**",
        "parse_ss": {c["id"]: parse_ss(c["text"]) for c in cases["parse_ss_cases"]},
        "registry": registry,
        "compose": {c["id"]: compose_case(c) for c in cases["compose_cases"]},
        "actions": actions,
        "register": register,
    }


def parse_ss(text: str) -> list[dict]:
    """复刻 `_posix_listeners` 的解析（拿到 `ss` 输出之后那一段）。"""
    rows: list[dict] = []
    for line in (text or "").splitlines():
        fields = line.split()
        if len(fields) < 4:
            continue
        local = fields[3]
        tail = local.rsplit(":", 1)[-1].strip("[]")
        if not tail.isdigit():
            continue
        match = D._SS_PID_RE.search(line)
        rows.append({"proto": "tcp", "local": local, "port": int(tail),
                     "pid": int(match.group(1)) if match else 0})
    return rows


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
    print(f"已写 expected.json：parse_ss {len(expected['parse_ss'])}、"
          f"registry {len(expected['registry'])}、compose {len(expected['compose'])}、"
          f"actions {len(expected['actions'])}、register {len(expected['register'])}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
