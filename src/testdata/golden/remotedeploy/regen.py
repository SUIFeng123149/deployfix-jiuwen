r"""远端编排链（`src/deployfix/remote_deploy.py`，350 行）金标的参考侧生成器（P3 第十五块）。

用法（**在 ext4 沙盒里跑**，输出写回 D: 权威副本）：

    bash /mnt/d/.new_project/_scratch/inner.sh regen remotedeploy               # --check
    bash /mnt/d/.new_project/_scratch/inner.sh regen remotedeploy \
        --out-dir /mnt/d/.new_project/deployfix/testdata/golden/remotedeploy   # 重新生成

Go 侧对位的包是 **`internal/connections`**（不是 `internal/remote`）—— 理由在
`internal/connections/deploy.go` 的文件头：参考实现那两份 import 在 Go 里只有
`connections → remote` 这一个方向可行（反过来成环）。重放在
`internal/connections/deploy_golden_test.go`。

**这一层冻的是什么**（判据 | 参考实现 | 冻住的是）：

| 判据 | 参考实现 | 冻住的是 |
|---|---|---|
| 编排主循环 | `deploy` | `session.start` 的 params、事件流去重、EOF 后的两分支（终态 vs 掉线）、重连补发、`end_reason` 六档 |
| 事件去重 | `_record` | **只对 int 且非 bool 的 `seq` 去重**（`seq=0` / 缺 `seq` 一律照收） |
| 审批 | `_handle_approval` | 字段合并次序（`payload` → 帧顶层 `request_id`/`tier`/`danger` → `detail`→`description`→`command`）、`allow` 裁决、回传形状、记录里 `command[:200]` 与进度句里 `[:80]` |
| 审批策略 | `make_approval_policy`（`connections.py`） | 「T0 只读且非 danger 且不含 sudo」才自动放行；**T3 / danger 永不自动放行** |
| 空闲超时 | `_pump` | **先比较再重置**（v0.20.0 的那个真实 bug 的形状） |
| 事件上限 | `_pump` | `max_events` 触顶就停（防远端循环输出刷爆内存） |
| 补发 | `resume_session` | `replayable=False` 时**不许假装补齐**（`note` 如实进结果） |
| 引导 | `_maybe_bootstrap` | 四档 `action`（reuse/blocked/push/skipped）+ `blocked` 短路 + `force` 只影响"要不要真的推" |
| 结果视图 | `to_dict` / `summary_line` / `last_seq` / `ok` | 键序与**逐字文案**（含 `elapsed_s` 的 `round(x, 2)`、`:.1f`、`state or 未知`） |

**注入面**（全部是"出网 / 起进程 / 真时钟"）：

| 参考实现里的名字 | 换成 |
|---|---|
| `open_channel` 形参 | 假 opener（按 `open.raise_times` 抛 `RuntimeError`，其余返回**协议级假通道**） |
| 假通道的方法 | `call`（按 `channels[].responses` 查表 / `errors` 抛 `RemoteError`）、`read_event`（按 `events` 依次弹，`null` = EOF）、`respond_approval`、`close`、`on_approval` 可赋值 |
| `remote_deploy.time` | 假 time 模块（`monotonic()` = `start + step × 第几次调用`、`sleep()` 只记账）—— `elapsed_s` 与超时才可复现 |
| `remote.probe` | 假探测（罐头 `RemoteProbe` 或抛 `RuntimeError`） |
| `remote.bootstrap` | 假推包（只记 `(label, force)`，可抛） |
| `remote.plan_bootstrap` | **不注入**：它是纯函数（真实现），版本从 `bundle.json` 读 |
| `decide` 形参 | 用例的 `decide`（true/false）；缺省 ⇒ `None` ⇒ 走真 `make_approval_policy` |

**一次真 ssh、一次真出网、一次真写盘都没有**：`channels` 是纯内存假件，`probe`/`bootstrap`
是假件，`bundle` 只在临时目录里造一份 `bundle.json`（供纯函数 `plan_bootstrap` 读版本）。
**真通道（`remote.AgentChannel.open` → 真 ssh）没有任何一条用例走到** —— 本机 Windows OpenSSH
在 DSH 沙箱进程树里被拦（`ssh -V` 返回 255 零输出），那一部分**没有真机证据**，
如实写进 docs 与 `_scratch/round_p3_15/evidence.log`。

**掩码**：临时目录 → `<TMP>`、真实 home/解释器/用户名/主机名 → `<HOME>`/`<EXE>`/`<USER>`/`<HOST>`。
`calls` 里的异常类名**不掩**：两侧都靠"注入点把 Python 异常类名带进契约"对齐
（Go 侧的假错误实现 `PyTypeName() string`，见 `folderpick` 域的同一手法）。
"""
from __future__ import annotations

import argparse
import contextlib
import json
import pathlib
import sys
import tempfile
import types

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]  # testdata/golden/<域>/regen.py → deployfix/
sys.path.insert(0, str(ROOT.parent / "python-reference"))   # `_ref`（参考实现已归档）
from _ref import ensure_on_path  # noqa: E402  （找不到会响亮回错，绝不静默）

ensure_on_path()

from deployfix import remote as R  # noqa: E402
from deployfix import remote_deploy as RD  # noqa: E402

RESOURCES: tuple = ()

# ── 记账（`calls`）────────────────────────────────────────────────────────────
CALLS: list = []
PYHOME = str(pathlib.Path.home())
EXE = str(sys.executable)
BUNDLE_VERSION = "1.2.3"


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


def rec(op: str, *payload) -> None:
    """`calls` 记账宏：一条调用 = `{op: true}`（无参）或 `{op: 参数}` / `{op: [参数, …]}`。"""
    if len(payload) == 0:
        CALLS.append({op: True})
    elif len(payload) == 1:
        CALLS.append({op: jsonable(payload[0])})
    else:
        CALLS.append({op: [jsonable(item) for item in payload]})


# ── 掩码 ─────────────────────────────────────────────────────────────────────
def _mask(text, tmp: str) -> str:
    out = str(text)
    pairs = [(tmp, "<TMP>"), (PYHOME, "<HOME>"), (EXE, "<EXE>")]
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


def _mask_obj(value, tmp: str):
    if isinstance(value, dict):
        return {str(_mask(key, tmp)): _mask_obj(item, tmp) for key, item in value.items()}
    if isinstance(value, list):
        return [_mask_obj(item, tmp) for item in value]
    if isinstance(value, str):
        return _mask(value, tmp)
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


# ── 注入 / 还原 ──────────────────────────────────────────────────────────────
def _snapshot() -> dict:
    saved: dict = {}
    _put(saved, "rd_time", RD.time)
    _put(saved, "remote_probe", R.probe)
    _put(saved, "remote_bootstrap", R.bootstrap)
    return saved


ORIGINALS = _snapshot()


@contextlib.contextmanager
def injected(case: dict, tmp: str):
    saved = _snapshot()
    RD.time = make_fake_time(case)
    R.probe = make_fake_probe(case)
    R.bootstrap = make_fake_bootstrap(case)
    CALLS.clear()
    try:
        yield
    finally:
        RD.time = saved["rd_time"]
        R.probe = saved["remote_probe"]
        R.bootstrap = saved["remote_bootstrap"]
        CALLS.clear()


def _assert_restored() -> None:
    now = _snapshot()
    if set(now) != set(ORIGINALS):
        raise AssertionError("_snapshot 的键集变了："
                             + "、".join(sorted(set(now) ^ set(ORIGINALS))))
    leaked = [name for name, value in ORIGINALS.items() if now[name] is not value]
    if CALLS:
        leaked.append("CALLS")
    if leaked:
        raise AssertionError("regen 没有还原这些模块级名字：" + "、".join(leaked))


# ── 假件 ─────────────────────────────────────────────────────────────────────
def make_fake_time(case: dict):
    spec = case.get("clock") or {}
    start = float(spec.get("start", 1000.0))
    step = float(spec.get("step", 0.5))
    state = {"n": 0}
    module = types.ModuleType("time")

    def monotonic() -> float:
        value = start + step * state["n"]
        state["n"] += 1
        return value

    def sleep(seconds) -> None:
        rec("sleep", seconds)

    module.monotonic = monotonic
    module.sleep = sleep
    return module


def make_fake_probe(case: dict):
    def probe(target, **_kwargs):
        rec("probe", target.label)
        spec = case.get("probe")
        if spec is None:
            return R.RemoteProbe()
        if spec.get("raise"):
            raise RuntimeError(str(spec["raise"]))
        return R.RemoteProbe(
            reachable=bool(spec.get("reachable")),
            os_name=str(spec.get("os") or ""),
            arch=str(spec.get("arch") or ""),
            python=str(spec.get("python") or ""),
            python_version=str(spec.get("python_version") or ""),
            installed=bool(spec.get("installed")),
            installed_version=str(spec.get("installed_version") or ""),
            error=str(spec.get("error") or ""),
        )
    return probe


def make_fake_bootstrap(case: dict):
    def bootstrap(target, bundle, *, force: bool = False, say=None, **_kwargs):
        rec("bootstrap", target.label, bool(force))
        if case.get("bootstrap_raise"):
            raise RuntimeError(str(case["bootstrap_raise"]))
        return R.BootstrapPlan(target=target, probe=R.RemoteProbe(), action="push")
    return bootstrap


class FakeChannel:
    """协议级假通道：`call` 查表、`read_event` 依脚本弹、审批原样记录。"""

    def __init__(self, case: dict, index: int):
        channels = case.get("channels") or [{}]
        spec = channels[min(index - 1, len(channels) - 1)] if channels else {}
        self.responses = dict(spec.get("responses") or {})
        self.errors = dict(spec.get("errors") or {})
        self.events = list(spec.get("events") or [])
        self.on_approval = None

    def call(self, method, params):
        rec("call", method, params)
        if method in self.errors:
            raise R.RemoteError(str(self.errors[method]))
        return dict(self.responses.get(method) or {})

    def read_event(self):
        rec("read_event")
        if not self.events:
            return None
        return self.events.pop(0)

    def respond_approval(self, params, *, allow: bool = False):
        rec("respond_approval", params, bool(allow))

    def close(self):
        rec("close")


def make_opener(case: dict):
    state = {"n": 0}
    spec = case.get("open") or {}

    def opener(target):
        state["n"] += 1
        rec("open", state["n"], target.label)
        if state["n"] <= int(spec.get("raise_times") or 0):
            raise RuntimeError(str(spec.get("message") or "ssh 连不上"))
        return FakeChannel(case, state["n"])
    return opener


def make_decide(case: dict):
    if "decide" not in case:
        return None
    verdict = bool(case["decide"])

    def decide(params):
        rec("decide", params)
        return verdict
    return decide


def make_target(case: dict) -> R.RemoteTarget:
    spec = case.get("target") or {}
    return R.RemoteTarget(
        host=str(spec.get("host") or ""),
        user=str(spec.get("user") or ""),
        port=int(spec.get("port") or 0),
        root="~/.deployfix/agent",
        python="python3",
    )


# ── 逐条用例 ─────────────────────────────────────────────────────────────────
def run_case(case: dict, tmp: str) -> dict:
    bundle = ""
    if case.get("bundle"):
        bundle = str(pathlib.Path(tmp) / "bundle")
    kwargs = {}
    if not case.get("omit_mission"):
        # **不写 `or "bringup"`**：`mission=""`（诊断）是一个合法值，用 `or` 会把它悄悄换成
        # 部署托底 —— 那正是"Go 零值 ≠ Python 默认值"那条纪律的反面（参考实现自己会原样透传）。
        kwargs["mission"] = str(case["mission"]) if "mission" in case else "bringup"
    if not case.get("omit_auto_deploy"):
        kwargs["auto_deploy"] = bool(case.get("auto_deploy", True))
    if "max_reconnects" in case:
        kwargs["max_reconnects"] = int(case["max_reconnects"])
    if "max_events" in case:
        kwargs["max_events"] = int(case["max_events"])
    if "read_timeout_s" in case:
        kwargs["read_timeout_s"] = float(case["read_timeout_s"])
    if "poll_s" in case:
        kwargs["poll_s"] = float(case["poll_s"])
    with injected(case, tmp):
        result = RD.deploy(
            make_target(case), str(case.get("location") or ""),
            open_channel=make_opener(case),
            on_event=lambda event: rec("on_event", event),
            decide=make_decide(case),
            auto_allow_tier0=bool(case.get("auto_allow_tier0", False)),
            bootstrap=bool(case.get("bootstrap", False)),
            bundle=bundle or None,
            force_bootstrap=bool(case.get("force_bootstrap", False)),
            say=lambda message: rec("say", message),
            **kwargs,
        )
        calls = jsonable([dict(item) for item in CALLS])
    CALLS.clear()
    return {
        "result": _mask_obj(jsonable(result.to_dict()), tmp),
        "summary_line": _mask(result.summary_line(), tmp),
        "events": _mask_obj(jsonable(result.events), tmp),
        "approvals": _mask_obj(jsonable(result.approvals), tmp),
        "calls": _mask_obj(calls, tmp),
    }


def build(cases: dict) -> dict:
    tmp = tempfile.mkdtemp(prefix="df-remotedeploy-")
    bundle_dir = pathlib.Path(tmp) / "bundle"
    bundle_dir.mkdir(parents=True, exist_ok=True)
    (bundle_dir / "bundle.json").write_text(
        json.dumps({"version": BUNDLE_VERSION}), encoding="utf-8")
    forbidden = [item for item in _live_sensitive() if item]
    out = {}
    leaked = []
    for case in cases.get("cases", []):
        row = run_case(case, tmp)
        out[case["id"]] = row
        blob = json.dumps(row, ensure_ascii=False)
        leaked.extend(f"{case['id']}:<敏感值 {len(needle)} 字符>"
                      for needle in forbidden if needle in blob)
    _assert_restored()
    with contextlib.suppress(OSError):
        import shutil

        shutil.rmtree(tmp, ignore_errors=True)
    if leaked:
        raise AssertionError("敏感值泄漏进金标：" + "、".join(leaked))
    return {
        "note": "由 regen.py 跑参考实现（`src/deployfix/remote_deploy.py`，350 行）生成；"
                "注入面：假 opener + 协议级假通道 + 假 time 模块 + 假 remote.probe/bootstrap"
                "（`calls` 逐条记录 open/call/read_event/on_event/say/decide/respond_approval/"
                "close/probe/bootstrap）。**一次真 ssh、一次真出网、一次真写盘都没有**；"
                "真通道（AgentChannel → 真 ssh）没有任何一条用例走到 —— 那一段**没有真机证据**。"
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
    if RD.__name__ != "deployfix.remote_deploy" or not hasattr(RD, "deploy"):
        raise SystemExit(f"参考实现 import 错了：{RD!r}")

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
