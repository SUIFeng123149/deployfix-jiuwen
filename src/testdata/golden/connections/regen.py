"""连接管理（`connections.py` 的登记表 / 凭据引用 / 体检 / 能力维度 / 审批桥）金标的参考侧生成器。

用法（ext4 沙盒里跑，输出写回 D:）：
  python3 testdata/golden/connections/regen.py --out-dir /mnt/d/.new_project/deployfix/testdata/golden/connections

**范围**：`registry`（`~/.deployfix/remotes.json`）+ `Credential`/`RemoteEntry` + 名称归一 +
健康检查（`check_health`/`check_all`/`explain_failure`）+ 能力维度合并 + 审批桥。
**不在本轮**（要 `AgentChannel` / `capabilities` 模块）：`resume_session` / `reconnect` /
`collect_capabilities` / `_remote_capabilities` / `local_capabilities` —— 见 docs §11.9。

注入点（`finally` 逐项还原 —— §11.1 的规矩）：
  - **时间**：`connections.time` 换成只有 `strftime`/`gmtime`/`monotonic`/`sleep` 的替身
    （注册表里写 `updated_at`/`created_at`/`last_seen_at`，健康检查算 `elapsed_ms` —— 不冻就没法比）；
  - **凭据库**：`keychain.backend` / `keychain.get_ref` / `keychain.set_secret` /
    `keychain.purge_ref`（记录调用、"哪些引用下有真值"由 case 给）；
  - **远端探测**：`remote.probe`（换成罐头结果或抛错 —— 真跑 ssh 就不可复现了）；
  - **私钥收紧**：`secrets_store.ensure_private_key`（罐头 `{ok, changed, message}`）；
  - **数据目录**：每条用例一个真临时 home（`config={"home": <dir>}`）—— **注册表读写是真实现**。

掩码：临时 home → `<TMP>`、真实 home → `<HOME>`、报错细节（Go 侧没有 Python 的异常类名）→ `<ERR>`。
"""
from __future__ import annotations

import argparse
import contextlib
import json
import os
import pathlib
import sys
import tempfile

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]
sys.path.insert(0, str(ROOT.parent / "python-reference"))   # `_ref`（参考实现已归档）
from _ref import ensure_on_path  # noqa: E402  （找不到会响亮回错，绝不静默）

ensure_on_path()

from deployfix import connections as C  # noqa: E402
from deployfix import keychain as K  # noqa: E402
from deployfix import remote as R  # noqa: E402
from deployfix import secrets_store as S  # noqa: E402

TMP_TOKEN = "<TMP>"
FIXED_STAMP = "2026-09-19T00:00:00Z"
# 「调用本身失败」的细节两侧必然不同（Python 的异常类名 Go 里没有）→ 整段掩掉（§10.2）。
# 注意要**停在包裹用的右括号/分隔符前**：参考实现的文案形如「（写新凭据失败：RuntimeError: denied）」，
# 整段吃掉会把那个 `）` 也吞了（两侧就"结构"不一致了）。
ERR_MARKERS = ("注册表读取失败", "读旧凭据失败", "写新凭据失败", "SSH 调用失败")

# `check_health` 兜底分支里的异常类名前缀（`RuntimeError: boom` → `<ERR>: boom`）：
# Go 没有 Python 的异常类名，但它确实有"错误类型"，所以只掩前缀、留下消息本身。
EXC_PREFIX_RE = __import__("re").compile(r"(^|[：:])[A-Za-z_*][A-Za-z0-9_.*]*: ")
# 只用"前面是分隔符"这一半：`重连失败（试了 N 次）：RuntimeError: boom` 里**外层**的
# `RemoteError:` 要留着（那是这一层自己的错误类型），只掩里层那个注入异常的类名。
INNER_EXC_RE = __import__("re").compile(r"([：:])[A-Za-z_*][A-Za-z0-9_.*]*: ")


def mask_err(text: str) -> str:
    for marker in ERR_MARKERS:
        head = marker + "："
        index = text.find(head)
        while index >= 0:
            start = index + len(head)
            end = len(text)
            for stop in ("）", "｜"):
                found = text.find(stop, start)
                if 0 <= found < end:
                    end = found
            text = text[:start] + "<ERR>" + text[end:]
            index = text.find(head, start + len("<ERR>"))
    return text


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
        return mask_err(out)
    if isinstance(value, list):
        return [mask(item, tmp) for item in value]
    if isinstance(value, dict):
        return {str(key): mask(item, tmp) for key, item in value.items()}
    return value


def jsonable(value):
    if isinstance(value, pathlib.Path):
        return str(value)
    if isinstance(value, dict):
        return {str(key): jsonable(item) for key, item in value.items()}
    if isinstance(value, (list, tuple)):
        return [jsonable(item) for item in value]
    return value


class FakeTime:
    """确定性时间：`strftime` 固定串、`monotonic` 每次 +0.25s（健康检查的 `elapsed_ms`）。"""

    def __init__(self):
        self.clock = 1000.0
        self.slept: list[float] = []

    def strftime(self, fmt, t=None):
        return FIXED_STAMP

    def gmtime(self):
        return None

    def monotonic(self):
        self.clock += 0.25
        return self.clock

    def sleep(self, seconds):
        self.slept.append(seconds)


class FakeKeychain:
    """罐头凭据库：`refs` 决定"哪些引用下有真值"，并记录调用。"""

    def __init__(self, case: dict, calls: list):
        self.spec = dict(case.get("keychain") or {})
        self.refs = dict(self.spec.get("refs") or {})
        self.calls = calls
        self.fail_get = self.spec.get("fail_get")
        self.fail_set = self.spec.get("fail_set")
        self.fail_purge = self.spec.get("fail_purge")

    def backend(self, which=None):
        info = dict(self.spec.get("backend") or
                    {"name": "libsecret", "available": True, "detail": "`secret-tool`（金标）"})
        return K.Backend(**info) if hasattr(K, "Backend") else _BackendShim(info)

    def get_ref(self, ref, which=None):
        self.calls.append({"op": "get_ref", "ref": ref})
        if self.fail_get:
            raise RuntimeError(str(self.fail_get))
        return self.refs.get(ref) or ""

    def set_secret(self, account, secret, service=None, **kwargs):
        self.calls.append({"op": "set_secret", "account": account, "service": service,
                           "secret": secret})
        if self.fail_set:
            raise RuntimeError(str(self.fail_set))
        self.refs[K.ref_for(account, service=service)] = secret

    def purge_ref(self, ref):
        self.calls.append({"op": "purge_ref", "ref": ref})
        if self.fail_purge:
            raise RuntimeError(str(self.fail_purge))
        self.refs.pop(ref, None)
        return True


class _BackendShim:
    """`keychain.backend()` 的返回物：只要有 `to_dict()` 与 `available`/`detail` 就够。"""

    def __init__(self, info: dict):
        self._info = dict(info)

    def __getattr__(self, name):
        return self._info.get(name)

    def to_dict(self):
        return dict(self._info)


@contextlib.contextmanager
def patched(case: dict, calls: list):
    case = case or {}
    fake_time = FakeTime()
    fake_kc = FakeKeychain(case, calls)
    real = {"time": C.time, "backend": K.backend, "get_ref": K.get_ref,
            "set_secret": K.set_secret, "purge_ref": K.purge_ref,
            "probe": R.probe, "ensure": S.ensure_private_key}

    C.time = fake_time
    K.backend = fake_kc.backend
    K.get_ref = fake_kc.get_ref
    K.set_secret = fake_kc.set_secret
    K.purge_ref = fake_kc.purge_ref

    probe_spec = case.get("probe")
    probes_by_label = case.get("probes")

    def fake_probe(target, runner=None, timeout=30):
        if case.get("probe_error"):
            raise RuntimeError(str(case["probe_error"]))
        data = dict(probe_spec or {})
        if probes_by_label is not None:
            data = dict(probes_by_label.get(target.label) or {})
        return R.RemoteProbe(reachable=bool(data.get("reachable")), os_name=str(data.get("os") or ""),
                             arch=str(data.get("arch") or ""), python=str(data.get("python") or ""),
                             python_version=str(data.get("python_version") or ""),
                             installed=bool(data.get("installed")),
                             installed_version=str(data.get("installed_version") or ""),
                             error=str(data.get("error") or ""), raw=str(data.get("raw") or ""))

    R.probe = fake_probe
    ensure_spec = case.get("ensure_key")

    def fake_ensure(path):
        return dict(ensure_spec if ensure_spec is not None
                    else {"ok": True, "changed": False, "message": ""})

    S.ensure_private_key = fake_ensure
    # 本机能力表：**永远注入**（`capabilities.build_capabilities` 会读这台机器的真实状态）。
    # `local_caps == None` → 让 `suppress(Exception)` 那条分支现形（本机列缺席）。
    #
    # ⚠ **必须还原**（§11.1 的规矩）：守卫在**同一个 pytest 进程**里跑所有域的 regen，
    # 而 `http` 域按字母序排在 `connections` 后面 —— 不还原就会把这个假函数留在模块上，
    # 让 http 的 `/api/v1/connections/capabilities` 少掉"本机"那一列（本轮就被咬了一次）。
    saved_local = C.local_capabilities
    local_spec = case.get("local_caps")

    def fake_local_capabilities(config=None, caps_builder=None):
        if local_spec is None:
            raise RuntimeError("本机能力表在金标里被冻结成「取不到」")
        return dict(local_spec)

    C.local_capabilities = fake_local_capabilities
    try:
        yield
    finally:
        C.local_capabilities = saved_local
        C.time = real["time"]
        K.backend = real["backend"]
        K.get_ref = real["get_ref"]
        K.set_secret = real["set_secret"]
        K.purge_ref = real["purge_ref"]
        R.probe = real["probe"]
        S.ensure_private_key = real["ensure"]


def call_with_registry(case: dict, root: str, func):
    """按 case 预置注册表，再跑 `func(config)`（**注册表读写都是真实现**）。"""
    config = {"home": root}
    pre = case.get("pre")
    if pre is not None:
        path = pathlib.Path(root) / C.REGISTRY_NAME
        path.parent.mkdir(parents=True, exist_ok=True)
        if pre == "missing":
            with contextlib.suppress(OSError):
                path.unlink()
        else:
            path.write_text(pre if isinstance(pre, str)
                            else json.dumps(pre, ensure_ascii=False, indent=2), encoding="utf-8")
            # 预置文件的权限显式定成 0644（Go 侧测试同样处理）：否则 `registry_mode` 会随 umask 漂
            with contextlib.suppress(OSError):
                path.chmod(0o644)
    return config, func(config)


def read_registry_text(root: str):
    path = pathlib.Path(root) / C.REGISTRY_NAME
    if not path.is_file():
        return None, ""
    mode = oct(path.stat().st_mode & 0o777)
    return mode, path.read_text(encoding="utf-8")


def entries_to_dict(entries) -> dict:
    return {name: entries[name].to_dict() for name in sorted(entries)}


def call_registry_op(case: dict, root: str) -> dict:
    """登记表的写操作：`add` / `enable_password` / `update` / `remove` / `update_probe`。"""
    op = case["op"]
    out = {"error": None, "notes": None, "entry": None}
    keychain_calls: list = []
    with patched(case, keychain_calls):
        def run(config):
            kwargs = dict(case.get("kwargs") or {})
            if op == "add":
                return C.add_remote(case["spec"], config=config, **kwargs)
            if op == "enable_password":
                return C.enable_password_credential(case["name"], config=config)
            if op == "update":
                return C.update_remote(case["name"], config=config, **kwargs)
            if op == "remove":
                return C.remove_remote(case["name"], config=config)
            if op == "update_probe":
                probe = C.probe_from_dict(dict(case.get("probe") or {}))
                return C.update_probe(case["name"], probe, config=config)
            raise AssertionError(op)

        try:
            config = {"home": root}
            pre = case.get("pre")
            if pre is not None:
                path = pathlib.Path(root) / C.REGISTRY_NAME
                path.parent.mkdir(parents=True, exist_ok=True)
                path.write_text(pre if isinstance(pre, str)
                                else json.dumps(pre, ensure_ascii=False, indent=2),
                                encoding="utf-8")
                with contextlib.suppress(OSError):
                    path.chmod(0o644)
            result = run(config)
        except C.RegistryError as exc:
            out["error"] = f"{type(exc).__name__}: {exc}"
            result = None

    if isinstance(result, tuple):
        entry, notes = result
        out["notes"] = list(notes)
    elif result is None:
        entry = None
    elif isinstance(result, bool):
        out["entry"] = None
        out["removed"] = result
        entry = None
    else:
        entry = result
    if entry is not None:
        out["entry"] = jsonable(entry.to_dict())
    mode, text = read_registry_text(root)
    out["registry_mode"] = mode
    out["registry"] = text
    out["keychain_calls"] = keychain_calls
    return out


def call_health(case: dict, root: str) -> dict:
    entry = C.RemoteEntry.from_dict(dict(case["entry"]))
    calls: list = []
    with patched(case, calls):
        result = C.check_health(entry, timeout=int(case.get("timeout", 30)))
    return {"result": jsonable(result.to_dict()), "summary": result.summary(),
            "keychain_calls": calls}


def call_check_all(case: dict, root: str) -> dict:
    calls: list = []
    with patched(case, calls):
        config = {"home": root}
        path = pathlib.Path(root) / C.REGISTRY_NAME
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(json.dumps(case["pre"], ensure_ascii=False, indent=2), encoding="utf-8")
        results = C.check_all(config=config, only_enabled=bool(case.get("only_enabled", True)),
                              write_back=bool(case.get("write_back", True)))
    _, text = read_registry_text(root)
    return {"results": [jsonable(item.to_dict()) for item in results],
            "registry": text, "keychain_calls": calls}


class FakeAgentChannel:
    """协议通道的替身：按 `responses` 脚本应答，记录 `call`，并可被换掉审批策略。"""

    def __init__(self, case: dict, calls: list, spec: dict | None = None):
        self.case = case
        self.calls = calls
        spec = spec or {}
        self.method_responses = [dict(item) for item in (spec.get("responses") or
                                                         case.get("responses") or [])]
        self.capabilities = dict(spec.get("capabilities") or case.get("capabilities") or {})
        self.closed = False
        self.on_approval = staticmethod(lambda _params: False)

    def call(self, method, params=None):
        self.calls.append({"method": method, "params": jsonable(dict(params or {}))})
        if not self.method_responses:
            raise R.RemoteError("远端通道已关闭（金标：应答脚本用完了）")
        entry = self.method_responses.pop(0)
        if entry.get("error"):
            raise R.RemoteError(str(entry["error"]))
        return dict(entry.get("result") or {})

    def close(self):
        self.closed = True
        return int(self.case.get("exit_code", 0))


def call_resume(case: dict) -> dict:
    calls: list = []
    channel = FakeAgentChannel(case, calls)
    slept: list = []
    result = C.resume_session(channel, case["session_id"],
                              since_seq=int(case.get("since_seq", 0)),
                              attempts=int(case.get("attempts", 3)),
                              backoff_s=float(case.get("backoff", 0.5)), sleep=slept.append)
    return {"to_dict": jsonable(result.to_dict()), "events": jsonable(result.events),
            "calls": calls, "slept": slept}


def call_reconnect(case: dict, root: str) -> dict:
    calls: list = []
    opened: list = []

    def opener(target):
        opened.append(target.label)
        if len(opened) <= int(case.get("open_fail_times", 0)):
            raise RuntimeError("boom")
        return FakeAgentChannel(case, calls)

    slept: list = []
    error = None
    payload = None
    entry_data = case.get("entry")
    if entry_data is not None:
        subject = C.RemoteEntry.from_dict(dict(entry_data))
    else:
        subject = R.RemoteTarget.parse(case["spec"])
    with patched(case, calls):
        try:
            channel, result = C.reconnect(
                subject, case["session_id"], since_seq=int(case.get("since_seq", 0)),
                open_channel=opener, attempts=int(case.get("attempts", 3)),
                backoff_s=float(case.get("backoff", 0.5)), sleep=slept.append,
                on_approval=(lambda _p: bool(case["on_approval"]))
                if case.get("on_approval") is not None else None)
            payload = {"resume": jsonable(result.to_dict()),
                       "on_approval": bool(channel.on_approval(
                           dict(case.get("approval_params") or {}))),
                       "close": channel.close()}
        except R.RemoteError as exc:
            error = f"{type(exc).__name__}: {exc}"
    return {"result": payload, "error": error, "opened": opened, "calls": calls,
            "slept": slept}


def call_collect(case: dict, root: str) -> dict:
    calls: list = []

    def opener(target):
        calls.append({"label": target.label,
                      "askpass_path": bool(target.askpass_secret)})
        spec = dict((case.get("channels") or {}).get(target.label) or {})
        if spec.get("fail"):
            raise RuntimeError("boom")
        return FakeAgentChannel(case, calls, spec)

    with patched(case, calls):
        merged = C.collect_capabilities(config={"home": root},
                                        include_local=bool(case.get("include_local", True)),
                                        open_channel=opener,
                                        remote_names=case.get("remote_names"))
    rows = {dim: merged.row(dim) for dim in (case.get("rows") or [])}
    return {"to_dict": jsonable(merged.to_dict()), "rows": rows, "names": merged.names(),
            "opened": calls}


def build(cases: dict) -> dict:
    out: dict = {}
    with tempfile.TemporaryDirectory(prefix="df-conn-") as tmp:
        out["constants"] = {"REGISTRY_NAME": C.REGISTRY_NAME, "REGISTRY_SCHEMA": C.REGISTRY_SCHEMA,
                            "LOCAL_NAME": C.LOCAL_NAME, "DIMENSIONS": list(C.DIMENSIONS)}

        out["normalize_name"] = {}
        for case in cases["normalize_name_cases"]:
            try:
                out["normalize_name"][case["id"]] = {"name": C.normalize_name(case["text"])}
            except C.RegistryError as exc:
                out["normalize_name"][case["id"]] = {
                    "error": f"{type(exc).__name__}: {exc}"}

        out["suggest_name"] = {}
        for case in cases["suggest_name_cases"]:
            try:
                out["suggest_name"][case["id"]] = {"name": C.suggest_name(case["spec"])}
            except C.RegistryError as exc:
                out["suggest_name"][case["id"]] = {"error": f"{type(exc).__name__}: {exc}"}

        out["password_ref"] = {case["id"]: C.password_ref_for(case["name"])
                               for case in cases["password_ref_cases"]}

        out["credential"] = {}
        for case in cases["credential_cases"]:
            credential = (C.Credential(**case["kwargs"]) if "kwargs" in case
                          else C.Credential.from_dict(dict(case.get("data") or {})))
            out["credential"][case["id"]] = {"kind": credential.kind,
                                             "to_dict": jsonable(credential.to_dict())}

        out["entry"] = {}
        for case in cases["entry_cases"]:
            try:
                entry = C.RemoteEntry.from_dict(dict(case["data"]))
                out["entry"][case["id"]] = {"spec": entry.spec, "label": entry.label,
                                            "to_dict": jsonable(entry.to_dict())}
            except (ValueError, TypeError) as exc:
                out["entry"][case["id"]] = {"error": f"{type(exc).__name__}: {exc}"}

        out["registry_path"] = {}
        for case in cases["registry_path_cases"]:
            case = subst(case, tmp)
            path = C.registry_path(case.get("config"),
                                   environ=dict(case.get("environ") or {}))
            out["registry_path"][case["id"]] = mask({"path": str(path)}, tmp)

        out["registry_load"] = {}
        for case in cases["registry_load_cases"]:
            root = os.path.join(tmp, case["id"])
            os.makedirs(root, exist_ok=True)
            path = pathlib.Path(root) / C.REGISTRY_NAME
            if case.get("file") is not None:
                path.write_text(case["file"], encoding="utf-8")
            try:
                entries = C.load_registry({"home": root})
                out["registry_load"][case["id"]] = {"entries": entries_to_dict(entries),
                                                    "error": None}
            except C.RegistryError as exc:
                out["registry_load"][case["id"]] = {
                    "entries": None, "error": f"{type(exc).__name__}: {exc}"}
            out["registry_load"][case["id"]] = mask(out["registry_load"][case["id"]], tmp)

        out["registry_save"] = {}
        for case in cases["registry_save_cases"]:
            root = os.path.join(tmp, case["id"])
            os.makedirs(root, exist_ok=True)
            entries = {}
            for item in case["entries"]:
                entry = C.RemoteEntry.from_dict(dict(item))
                entries[entry.name] = entry
            with patched(case, []):
                path = C.save_registry(entries, {"home": root})
            mode, text = read_registry_text(root)
            out["registry_save"][case["id"]] = mask(
                {"path": str(path), "mode": mode, "text": text}, tmp)

        out["registry_op"] = {}
        for case in cases["registry_op_cases"]:
            root = os.path.join(tmp, case["id"])
            os.makedirs(root, exist_ok=True)
            out["registry_op"][case["id"]] = mask(call_registry_op(case, root), tmp)

        out["get_remote"] = {}
        for case in cases["get_remote_cases"]:
            root = os.path.join(tmp, case["id"])
            os.makedirs(root, exist_ok=True)
            path = pathlib.Path(root) / C.REGISTRY_NAME
            path.write_text(json.dumps(case["pre"], ensure_ascii=False, indent=2), encoding="utf-8")
            try:
                entry = C.get_remote(case["name"], config={"home": root})
                out["get_remote"][case["id"]] = {"entry": jsonable(entry.to_dict()), "error": None}
            except C.RegistryError as exc:
                out["get_remote"][case["id"]] = {
                    "entry": None, "error": f"{type(exc).__name__}: {exc}"}
            out["get_remote"][case["id"]] = mask(out["get_remote"][case["id"]], tmp)

        out["probe_from_dict"] = {case["id"]: C.probe_from_dict(dict(case["data"])).to_dict()
                                  for case in cases["probe_from_dict_cases"]}

        out["list_remotes"] = {}
        for case in cases["list_remotes_cases"]:
            root = os.path.join(tmp, case["id"])
            os.makedirs(root, exist_ok=True)
            path = pathlib.Path(root) / C.REGISTRY_NAME
            path.write_text(json.dumps(case["pre"], ensure_ascii=False, indent=2), encoding="utf-8")
            out["list_remotes"][case["id"]] = jsonable(
                C.list_remotes(config={"home": root}))

        out["health"] = {}
        for case in cases["health_cases"]:
            root = os.path.join(tmp, case["id"])
            os.makedirs(root, exist_ok=True)
            payload = mask(call_health(case, root), tmp)
            # 异常类名不进契约（§10.2）：`check_health` 的兜底分支是 `{type(exc).__name__}: {exc}`，
            # 而 Go 里没有 Python 的异常类名 → **只掩这个前缀**（后面那句 `boom` 要留下）。
            payload["result"]["detail"] = EXC_PREFIX_RE.sub(r"\1<ERR>: ",
                                                            payload["result"]["detail"])
            payload["summary"] = EXC_PREFIX_RE.sub(r"\1<ERR>: ", payload["summary"])
            out["health"][case["id"]] = payload

        out["explain"] = {}
        for case in cases["explain_cases"]:
            entry = C.RemoteEntry.from_dict(dict(case["entry"]))
            out["explain"][case["id"]] = {"text": C.explain_failure(case["error"], entry)}

        out["looks_actionable"] = {case["id"]: C._looks_actionable(case["error"])
                                   for case in cases["looks_actionable_cases"]}

        out["check_all"] = {}
        for case in cases["check_all_cases"]:
            root = os.path.join(tmp, case["id"])
            os.makedirs(root, exist_ok=True)
            out["check_all"][case["id"]] = mask(call_check_all(case, root), tmp)

        out["dedupe"] = {case["id"]: C.dedupe_events([dict(e) for e in case["events"]],
                                                     since_seq=int(case.get("since_seq", 0)))
                         for case in cases["dedupe_cases"]}

        out["dimensions"] = {case["id"]: C.capability_dimensions(dict(case["caps"]))
                             for case in cases["dimensions_cases"]}

        out["toolchain_cell"] = {case["id"]: C._toolchain_cell(dict(case["toolchains"]))
                                 for case in cases["toolchain_cell_cases"]}

        out["merge"] = {}
        for case in cases["merge_cases"]:
            merged = C.merge_capabilities(dict(case["sources"]))
            rows = {dim: merged.row(dim) for dim in (case.get("rows") or [])}
            out["merge"][case["id"]] = {"to_dict": jsonable(merged.to_dict()), "rows": rows,
                                        "names": merged.names()}

        out["approval"] = {}
        for case in cases["approval_cases"]:
            decide = None
            if case.get("decide") is not None:
                answer = bool(case["decide"])

                def decide(params, _answer=answer):
                    return _answer

            policy = C.make_approval_policy(decide,
                                            auto_allow_tier0=bool(case.get("auto_allow_tier0", True)))
            params = dict(case["params"])
            out["approval"][case["id"]] = {"direct": C.approval_policy(
                params, decide=decide, auto_allow_tier0=bool(case.get("auto_allow_tier0", True))),
                "callback": bool(policy(params))}

        out["resume"] = {}
        for case in cases["resume_cases"]:
            with patched(case, []):
                out["resume"][case["id"]] = mask(jsonable(call_resume(case)), tmp)

        out["reconnect"] = {}
        for case in cases["reconnect_cases"]:
            root = os.path.join(tmp, case["id"])
            os.makedirs(root, exist_ok=True)
            payload = mask(jsonable(call_reconnect(case, root)), tmp)
            # 异常类名不进契约（§10.2）：`重连失败（试了 N 次）：RuntimeError: boom` → 只掩**里层**
            if payload.get("error"):
                payload["error"] = INNER_EXC_RE.sub(r"\1<ERR>: ", payload["error"])
            out["reconnect"][case["id"]] = payload

        out["collect"] = {}
        for case in cases["collect_cases"]:
            root = os.path.join(tmp, case["id"])
            os.makedirs(root, exist_ok=True)
            path = pathlib.Path(root) / C.REGISTRY_NAME
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_text(json.dumps(case["pre"], ensure_ascii=False, indent=2), encoding="utf-8")
            with contextlib.suppress(OSError):
                path.chmod(0o644)
            out["collect"][case["id"]] = mask(jsonable(call_collect(case, root)), tmp)
    return {
        "note": "由 regen.py 跑参考实现（时间/凭据库/远端探测/私钥收紧全部注入）生成，**不要手改**",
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
        ("normalize_name", "suggest_name", "password_ref", "credential", "entry", "registry_path",
         "registry_load", "registry_save", "registry_op", "get_remote", "probe_from_dict",
         "list_remotes", "health", "explain", "looks_actionable", "check_all", "dedupe",
         "dimensions", "toolchain_cell", "merge", "approval", "resume", "reconnect",
         "collect")))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
