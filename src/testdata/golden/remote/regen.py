"""远程目标/传输层（`remote.py` 的数据与命令形态面）金标的参考侧生成器。

用法（ext4 沙盒里跑，输出写回 D:）：
  python3 testdata/golden/remote/regen.py --out-dir /mnt/d/.new_project/deployfix/testdata/golden/remote

**范围**：`remote.py` 的「探测 + 计划 + bootstrap + ssh 命令形态」这一段（第 1–450 行）。
`AgentChannel`（ssh + stdio 协议通道）与 CLI 属于 P2，本轮不冻（见 docs §11.8）。

注入点（`finally` 逐项还原 —— §11.1 的规矩）：
  - `remote.shutil.which`（找 ssh）、`remote.run_text`（真跑命令的那一层）；
  - `keychain.askpass_env`（密码交付的"秘密存活期"上下文管理器）；
  - `remote.os`（**只**为 `ssh_env(base=None)` 那条路准备确定性的环境，替换成
    只有 `environ` 的 SimpleNamespace，绝不去 patch 真的 `os` 模块）；
  - 命令执行走**参数注入**的 runner：记录 **argv + timeout + env**（"argv 里永远没有密码"
    是这一层的核心契约，密码只经 `SSH_ASKPASS`/`DEPLOYFIX_ASKPASS_FILE` 交付）。
"""
from __future__ import annotations

import argparse
import contextlib
import json
import os
import pathlib
import re
import shlex
import sys
import tempfile
import types
import zipfile

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]
sys.path.insert(0, str(ROOT.parent / "python-reference"))   # `_ref`（参考实现已归档）
from _ref import ensure_on_path  # noqa: E402  （找不到会响亮回错，绝不静默）

ensure_on_path()

from deployfix import keychain as K  # noqa: E402
from deployfix import remote as R  # noqa: E402

TMP_TOKEN = "<TMP>"

# 两侧的异常体系不同（Go 没有 Python 的异常类名）→ 「调用本身失败」的**细节**整段掩掉，
# 只钉"哪一类失败"（§10.2 报错文案不进契约）。
ERR_RE = re.compile(r"(SSH 调用失败：).*")
# 通道组只掩**开头**的异常类名（那一组的 `error` 就是"起进程失败/握手失败"两类）。
CHANNEL_EXC_RE = re.compile(r"^[A-Za-z_*][A-Za-z0-9_.*]*: ")


def subst(value, tmp: str):
    if isinstance(value, str):
        return value.replace(TMP_TOKEN, tmp)
    if isinstance(value, list):
        return [subst(item, tmp) for item in value]
    if isinstance(value, dict):
        return {key: subst(item, tmp) for key, item in value.items()}
    return value


def mask(value, tmp: str):
    if isinstance(value, str):
        out = value.replace(tmp, TMP_TOKEN)
        if sys.executable:
            out = out.replace(sys.executable, "<PYTHON>")
        real_home = os.path.expanduser("~")
        if real_home and real_home != "/":
            out = out.replace(real_home, "<HOME>")
        return ERR_RE.sub(r"\1<ERR>", out)
    if isinstance(value, list):
        return [mask(item, tmp) for item in value]
    if isinstance(value, dict):
        return {str(key): mask(item, tmp) for key, item in value.items()}
    return value


def jsonable(value):
    if isinstance(value, dict):
        return {str(key): jsonable(item) for key, item in value.items()}
    if isinstance(value, (list, tuple)):
        return [jsonable(item) for item in value]
    if isinstance(value, pathlib.Path):
        return str(value)
    return value


def frozen(value: dict) -> dict:
    """把 case 里给的环境变量表折成确定性的 dict。"""
    return {str(key): str(item) for key, item in (value or {}).items()}


@contextlib.contextmanager
def patched(facts: dict):
    """换掉 which / run_text / askpass_env / os（**全部还原**）。"""
    facts = facts or {}
    table = dict(facts.get("which") or {})
    real = {"which": R.shutil.which, "run_text": R.run_text,
            "askpass_env": K.askpass_env, "os": R.os,
            "client_version": R._client_version}

    R.shutil.which = lambda name: table.get(name)
    # 握手里的客户端版本**必须注入**：钉死真版本号会让金标跟着版本 bump 一起红
    # （http/cli 域就吃过这个亏），这里固定成 `9.9.9`，Go 侧也注入同一个值。
    R._client_version = lambda: "9.9.9"

    if "run_text" in facts and facts["run_text"] is not None:
        canned = dict(facts["run_text"])

        def fake_run_text(argv, timeout=None, env=None, **_kw):
            fake_run_text.seen.append({"argv": [str(a) for a in argv], "timeout": timeout,
                                       "env": dict(env) if env is not None else None})
            return types.SimpleNamespace(returncode=int(canned.get("code", 0)),
                                         stdout=str(canned.get("stdout", "")),
                                         stderr=str(canned.get("stderr", "")))

        fake_run_text.seen = []
        R.run_text = fake_run_text

    if "askpass" in facts and facts["askpass"] is not None:
        canned_env = frozen(facts["askpass"])

        @contextlib.contextmanager
        def fake_askpass_env(secret, **_kw):
            yield dict(canned_env)

        K.askpass_env = fake_askpass_env

    if "environ" in facts and facts["environ"] is not None:
        R.os = types.SimpleNamespace(environ=frozen(facts["environ"]))

    try:
        yield
    finally:
        R.shutil.which = real["which"]
        R.run_text = real["run_text"]
        K.askpass_env = real["askpass_env"]
        R.os = real["os"]
        R._client_version = real["client_version"]


def canned_runner(case: dict, calls: list):
    """按顺序作答的罐头 runner（记录 argv/timeout/env）。"""
    pending = [dict(entry) for entry in (case.get("canned") or [])]
    index = 0

    def run(argv, timeout=None, env=None):
        nonlocal index
        args = [str(a) for a in argv]
        calls.append({"argv": args, "timeout": timeout,
                      "env": dict(env) if env is not None else None})
        if index < len(pending):
            entry = pending[index]
            index += 1
            if entry.get("raise_remote"):
                raise R.RemoteError(str(entry.get("out") or "remote boom"))
            if entry.get("raise"):
                raise RuntimeError(str(entry.get("out") or "boom"))
            return int(entry.get("code", 0)), str(entry.get("out", ""))
        return 1, ""

    return run


def target_kwargs(case: dict) -> dict:
    kwargs = dict(case.get("kwargs") or {})
    if "askpass_env" in kwargs:
        kwargs["askpass_env"] = frozen(kwargs["askpass_env"])
    return kwargs


def call_target(case: dict) -> dict:
    """target 组：解析 + 四个派生视图（dest/label/uses_password/to_dict）。"""
    error = None
    payload = None
    try:
        target = R.RemoteTarget.parse(case["spec"], **target_kwargs(case))
        payload = {"dest": target.dest, "label": target.label,
                   "uses_password": target.uses_password,
                   "to_dict": jsonable(target.to_dict())}
    except R.RemoteError as exc:
        error = f"{type(exc).__name__}: {exc}"
    return {"result": jsonable(payload), "error": error}


def call_ssh_argv(case: dict) -> dict:
    target = R.RemoteTarget.parse(case["spec"], **target_kwargs(case))
    return {"argv": target.ssh_argv(case.get("command", ""))}


def call_ssh_env(case: dict) -> dict:
    target = R.RemoteTarget.parse(case["spec"], **target_kwargs(case))
    base = case.get("base")
    env = target.ssh_env(frozen(case.get("extra")), None if base is None else frozen(base))
    return {"env": env}


def call_probe(case: dict, tmp: str) -> dict:
    target = R.RemoteTarget.parse(case["spec"], **target_kwargs(case))
    calls: list = []
    runner = canned_runner(case, calls)
    error = None
    payload = None
    raw = ""
    try:
        result = R.probe(target, runner=runner, timeout=int(case.get("timeout", 30)))
        payload = jsonable(result.to_dict())
        raw = result.raw
    except R.RemoteError as exc:
        # `RemoteError` 是**原样上抛**的（"本机没有 ssh"这类不该被当成"探测失败"吞掉）
        error = f"{type(exc).__name__}: {exc}"
    return {"probe": payload, "raw": raw, "calls": calls, "error": error}


def call_explain(case: dict) -> dict:
    target = R.RemoteTarget.parse(case["spec"], **target_kwargs(case))
    return {"text": R._explain_ssh_failure(int(case["code"]), case.get("output", ""), target)}


def make_bundle(case: dict, case_root: pathlib.Path) -> pathlib.Path:
    """按 case 的 `bundle` 规格**造真文件**（两侧造同一份，见 Go 侧同名函数）。"""
    spec = dict(case.get("bundle") or {})
    kind = spec.get("kind", "zip")
    path = case_root / spec.get("name", "bundle.zip")
    if kind == "missing":
        return path
    if kind == "dir":
        path.mkdir(parents=True, exist_ok=True)
        if spec.get("version") is not None:
            (path / "bundle.json").write_text(
                json.dumps({"version": spec["version"]}, ensure_ascii=False), encoding="utf-8")
        return path
    if kind == "raw":
        path.write_bytes(b"\0" * int(spec.get("size", 1024)))
        return path
    if kind == "badzip":
        path.write_bytes(b"not a zip at all")
        return path
    with zipfile.ZipFile(path, "w") as archive:
        if kind == "badjson":
            archive.writestr("bundle.json", "{not json")
        elif kind == "noversion":
            archive.writestr("bundle.json", json.dumps({"name": "x"}))
        elif kind == "null_version":
            archive.writestr("bundle.json", json.dumps({"version": None}))
        elif kind == "noentry":
            archive.writestr("other.json", "{}")
        else:
            archive.writestr("bundle.json",
                             json.dumps({"version": spec.get("version", "")}))
    return path


def call_bundle_version(case: dict, case_root: pathlib.Path) -> dict:
    path = make_bundle(case, case_root)
    return {"version": R._bundle_version(path)}


def call_plan(case: dict, case_root: pathlib.Path) -> dict:
    target = R.RemoteTarget.parse(case["spec"], **target_kwargs(case))
    probe_result = R.RemoteProbe(**{key: value for key, value in (case.get("probe") or {}).items()
                                    if key in {"reachable", "os_name", "arch", "python",
                                               "python_version", "installed", "installed_version",
                                               "error", "raw"}})
    path = make_bundle(case, case_root)
    plan = R.plan_bootstrap(target, path, probe_result=probe_result,
                            force=bool(case.get("force")))
    return {"action": plan.action, "reason": plan.reason, "steps": list(plan.steps),
            "to_dict": jsonable(plan.to_dict())}


def call_bootstrap(case: dict, case_root: pathlib.Path) -> dict:
    target = R.RemoteTarget.parse(case["spec"], **target_kwargs(case))
    path = make_bundle(case, case_root)
    calls: list = []
    runner = canned_runner(case, calls)
    pushed: list = []
    said: list = []

    def push(_target, local, remote_path, *, runner=None, say=None):
        pushed.append({"local": pathlib.Path(local).name, "remote": remote_path})
        if case.get("push_raises"):
            raise R.RemoteError(str(case["push_raises"]))

    error = None
    plan = None
    try:
        plan = R.bootstrap(target, path, force=bool(case.get("force")), say=said.append,
                           runner=runner, push=push, timeout=int(case.get("timeout", 600)))
    except R.RemoteError as exc:
        error = f"{type(exc).__name__}: {exc}"
    return {"error": error, "say": said, "calls": calls, "pushed": pushed,
            "plan": None if plan is None else jsonable(plan.to_dict()),
            "steps": None if plan is None else list(plan.steps)}


def call_run_ssh(case: dict) -> dict:
    error = None
    result = None
    try:
        result = R._run_ssh([str(a) for a in case["argv"]], timeout=int(case.get("timeout", 60)),
                            env=None if case.get("env") is None else frozen(case["env"]))
        result = {"code": result[0], "out": result[1]}
    except R.RemoteError as exc:
        error = f"{type(exc).__name__}: {exc}"
    seen = getattr(R.run_text, "seen", [])
    return {"result": jsonable(result), "error": error, "run_text_calls": jsonable(list(seen))}


class _FakeStdin:
    """写端：`protocol.write_message(stream, ...)` 会调 `write`/`flush`。"""

    def __init__(self, sink: list):
        self.sink = sink
        self.closed = False

    def write(self, text: str) -> None:
        self.sink.append(text)

    def flush(self) -> None:
        return None

    def close(self) -> None:
        self.closed = True


class _FakeStdout:
    """读端：`protocol.read_message(stream)` 会调 `readline(limit)`（没有 `.buffer` → 文本分支）。"""

    def __init__(self, frames: list):
        self.frames = frames

    def readline(self, limit: int = -1) -> str:
        if not self.frames:
            return ""
        entry = self.frames.pop(0)
        if entry.get("eof"):
            return ""
        return json.dumps(entry, ensure_ascii=False) + "\n"


class FakeChannel:
    """协议通道的替身：按脚本喂帧、记录写出去的帧（**不看真子进程**）。

    `frames` 是"远端会回什么"（每项：`{"method": ..., "params": ..., "result": ..., "error": ...}`
    或 `{"eof": true}`）；`spawn_error` 让"起进程"这一步失败。
    """

    def __init__(self, case: dict, calls: list):
        self.case = case
        self.calls = calls
        self.writes: list = []          # 写出去的帧（`stdin.write`）
        self.spawns: list = []          # 起进程的记录（argv + env）
        self.stdin = _FakeStdin(self.writes)
        self.stdout = _FakeStdout([dict(item) for item in (case.get("frames") or [])])
        self.killed = False
        self.waited = False

    def wait(self, timeout=None) -> int:
        self.waited = True
        return int(self.case.get("exit_code", 0))

    def kill(self) -> None:
        self.killed = True

    @property
    def closed(self) -> bool:
        return self.stdin.closed or self.waited or self.killed


def call_channel(case: dict, tmp: str) -> dict:
    """通道组：握手 + 一次 `call` + `read_event` 序列 + 审批应答 + 关闭。

    **argv 与 env 由 case 里的目标自己算**（`ssh_argv(...)` + `askpass_scope` + `ssh_env`），
    与参考实现里 `AgentChannel.open` 那条默认路径逐字一致；spawn 只要把替身交回去。
    """
    target = R.RemoteTarget.parse(case["spec"], **target_kwargs(case))
    calls: list = []
    fake = FakeChannel(case, calls)

    def spawn(_target):
        argv = target.ssh_argv(
            f"DEPLOYFIX_AGENT_PY={shlex.quote(target.python)} "
            f"{shlex.quote(target.root + '/engine')} agent --stdio")
        with target.askpass_scope() as extra:
            env = target.ssh_env(extra)
        fake.spawns.append({"argv": [str(a) for a in argv],
                            "env": None if env is None else dict(env)})
        if case.get("spawn_error"):
            raise RuntimeError(str(case["spawn_error"]))
        return fake

    error = None
    payload = None
    events = []
    approval = None
    try:
        channel = R.AgentChannel.open(target, spawn=spawn,
                                      timeout=float(case.get("timeout", 30)))
        payload = {"capabilities": jsonable(dict(channel.capabilities))}
        result = channel.call(case.get("method", "session.replay"),
                              dict(case.get("params") or {}))
        payload["call_result"] = jsonable(result)
        for _ in range(int(case.get("read_events", 0))):
            item = channel.read_event()
            if item is None:
                events.append(None)
                break
            events.append(jsonable(item))
        if case.get("respond_approval") is not None:
            channel.respond_approval(dict(case["respond_approval"]),
                                     allow=bool(case.get("allow", True)))
        approval = bool(channel.on_approval(dict(case.get("approval_params") or {})))
        exit_code = channel.close()
        payload["close_code"] = exit_code
    except (R.RemoteError, RuntimeError) as exc:
        error = f"{type(exc).__name__}: {exc}"
    return {"result": payload, "error": error, "events": events, "approval": approval,
            "frames_written": fake.writes, "spawns": fake.spawns, "closed": fake.closed}


def build(cases: dict) -> dict:
    out: dict = {}
    with tempfile.TemporaryDirectory(prefix="df-remote-") as tmp:
        out["constants"] = {"DEFAULT_REMOTE_ROOT": R.DEFAULT_REMOTE_ROOT,
                            "SSH_BASE_OPTS": list(R.SSH_BASE_OPTS),
                            "SSH_ASKPASS_OPTS": list(R.SSH_ASKPASS_OPTS)}

        out["without_opt"] = {}
        for case in cases["without_opt_cases"]:
            out["without_opt"][case["id"]] = list(
                R._without_opt(tuple(case["opts"]), case["value"]))

        out["target"] = {}
        for case in cases["target_cases"]:
            out["target"][case["id"]] = mask(call_target(case), tmp)

        out["ssh_argv"] = {}
        for case in cases["ssh_argv_cases"]:
            with patched(case):
                out["ssh_argv"][case["id"]] = mask(jsonable(call_ssh_argv(case)), tmp)

        out["ssh_env"] = {}
        for case in cases["ssh_env_cases"]:
            case = subst(case, tmp)
            with patched(case):
                out["ssh_env"][case["id"]] = mask(jsonable(call_ssh_env(case)), tmp)

        out["probe_parse"] = {}
        for case in cases["probe_parse_cases"]:
            out["probe_parse"][case["id"]] = jsonable(
                R._parse_probe(case.get("output", "")).to_dict())

        out["probe"] = {}
        for case in cases["probe_cases"]:
            root = os.path.join(tmp, case["id"])
            os.makedirs(root, exist_ok=True)
            with patched(subst(case, root)):
                out["probe"][case["id"]] = mask(jsonable(call_probe(case, root)), tmp)

        out["explain"] = {}
        for case in cases["explain_cases"]:
            out["explain"][case["id"]] = mask(call_explain(case), tmp)

        out["bundle_version"] = {}
        for case in cases["bundle_version_cases"]:
            root = pathlib.Path(tmp) / case["id"]
            root.mkdir(parents=True, exist_ok=True)
            out["bundle_version"][case["id"]] = mask(
                jsonable(call_bundle_version(case, root)), tmp)

        out["plan"] = {}
        for case in cases["plan_cases"]:
            root = pathlib.Path(tmp) / case["id"]
            root.mkdir(parents=True, exist_ok=True)
            out["plan"][case["id"]] = mask(jsonable(call_plan(case, root)), tmp)

        out["bootstrap"] = {}
        for case in cases["bootstrap_cases"]:
            root = pathlib.Path(tmp) / case["id"]
            root.mkdir(parents=True, exist_ok=True)
            with patched(subst(case, str(root))):
                out["bootstrap"][case["id"]] = mask(jsonable(call_bootstrap(case, root)), tmp)

        out["run_ssh"] = {}
        for case in cases["run_ssh_cases"]:
            with patched(case):
                out["run_ssh"][case["id"]] = mask(jsonable(call_run_ssh(case)), tmp)

        out["quote"] = {case["id"]: shlex.quote(case["text"]) for case in cases["quote_cases"]}

        out["channel"] = {}
        for case in cases["channel_cases"]:
            root = os.path.join(tmp, case["id"])
            os.makedirs(root, exist_ok=True)
            with patched(subst(case, root)):
                payload = mask(jsonable(call_channel(case, root)), tmp)
            # 异常类名不进契约（§10.2）：注入的 spawn 抛的是普通异常，Go 里类型名不同 →
            # 只掩前缀（`RuntimeError: boom` → `<ERR>: boom`），消息本身照比。
            if payload.get("error"):
                payload["error"] = CHANNEL_EXC_RE.sub("<ERR>: ", payload["error"])
            out["channel"][case["id"]] = payload
    return {
        "note": "由 regen.py 跑参考实现（which/run_text/askpass/命令执行注入）生成，**不要手改**",
        **out,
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
    print("已写 expected.json：" + "、".join(
        f"{key} {len(expected[key])}" for key in
        ("without_opt", "target", "ssh_argv", "ssh_env", "probe_parse", "probe", "explain",
         "bundle_version", "plan", "bootstrap", "run_ssh", "quote", "channel")))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
