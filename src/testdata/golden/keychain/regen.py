"""凭据真值接线金标的参考侧生成器（python: src/deployfix/keychain.py）。

用法（ext4 沙盒里跑，输出写回 D:）：
  python3 testdata/golden/keychain/regen.py --out-dir /mnt/d/.new_project/deployfix/testdata/golden/keychain

注入点（`finally` 逐项还原 —— §11.1 的规矩）：
  - `_is_windows`（平台判定）、`shutil.which`（后端探测）；
  - `sys.frozen` / `sys.executable`（"打包版产物自身当助手"那条路）；
  - `os.environ["DISPLAY"]`（askpass 的 env 里会带上它）；
  - 命令执行走**参数注入**的 runner（`set_secret(..., runner=)`），并**记录 argv 与 stdin**
    —— "密码不进 argv、只进 stdin" 是这一层的核心契约。

**Windows 凭据管理器（ctypes/advapi32）不注入**：金标跑在 Linux 上，那段只能由**真机验收**覆盖
（与 Python 侧同源）；这里只钉 `backend()` 在"平台名说 win 但进程不在 Windows"与"真 Windows 上加载
advapi32 失败"两种情况下**如实降级**的形状。
"""
from __future__ import annotations

import argparse
import contextlib
import json
import os
import pathlib
import stat as stat_mod
import sys
import tempfile

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]
sys.path.insert(0, str(ROOT.parent / "python-reference"))   # `_ref`（参考实现已归档）
from _ref import ensure_on_path  # noqa: E402  （找不到会响亮回错，绝不静默）

ensure_on_path()

from deployfix import keychain as K  # noqa: E402

TMP_TOKEN = "<TMP>"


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
        out = out.replace(real_home, "<HOME>")
        return ERR_RE.sub(r"\1（<ERR>）", out)
    if isinstance(value, list):
        return [mask(item, tmp) for item in value]
    if isinstance(value, dict):
        return {str(key): mask(item, tmp) for key, item in value.items()}
    return value


# 报错文案不进契约（§10.2）：ctypes 在 Linux 上加载 advapi32 的**错误细节**两侧必然不同
# （Python 是 `AttributeError: module 'ctypes' has no attribute 'WinDLL'`，Go 侧根本没有 ctypes）
# → 只钉"哪一步失败了"（加载 advapi32），细节（含它后面的 `：原因`）整段掩成 `<ERR>`。
# 真 Windows 上这条分支根本不会走到（那边 available=true），所以不影响真机判据。
ERR_RE = __import__("re").compile(r"(加载 advapi32 失败)（[^（）]*）(：.*)?")


def jsonable(value):
    if isinstance(value, dict):
        return {str(key): jsonable(item) for key, item in value.items()}
    if isinstance(value, (list, tuple)):
        return [jsonable(item) for item in value]
    return value


@contextlib.contextmanager
def patched(facts: dict):
    """换掉平台判定 / which / frozen / DISPLAY（全部还原）。"""
    facts = facts or {}
    table = dict(facts.get("which") or {})
    real = {"is_windows": K._is_windows, "which": K.shutil.which,
            "frozen": getattr(sys, "frozen", None), "has_frozen": hasattr(sys, "frozen"),
            "display": os.environ.get("DISPLAY"), "has_display": "DISPLAY" in os.environ}

    K._is_windows = lambda: bool(facts.get("native_windows"))
    K.shutil.which = lambda name: table.get(name)
    if "frozen" in facts:
        sys.frozen = bool(facts["frozen"])
    os.environ.pop("DISPLAY", None)
    try:
        yield
    finally:
        K._is_windows = real["is_windows"]
        K.shutil.which = real["which"]
        if real["has_frozen"]:
            sys.frozen = real["frozen"]
        else:
            with contextlib.suppress(AttributeError):
                del sys.frozen
        if real["has_display"]:
            os.environ["DISPLAY"] = real["display"]
        else:
            os.environ.pop("DISPLAY", None)


def canned_runner(case: dict, calls: list) -> object:
    pending = [dict(entry) for entry in (case.get("canned") or [])]

    def run(argv, *, input_text=None):
        args = [str(a) for a in argv]
        calls.append({"argv": args, "input": input_text if input_text is not None else ""})
        for index, entry in enumerate(pending):
            if [str(a) for a in entry["argv"]] == args:
                if entry.get("once"):
                    pending.pop(index)
                return int(entry.get("code", 0)), str(entry.get("out", ""))
        return 1, ""

    return run


def call_secret(case: dict) -> dict:
    calls: list = []
    runner = canned_runner(case, calls)
    kwargs = {"service": case.get("service", K.SERVICE),
              "which": lambda name: (case.get("which") or {}).get(name),
              "runner": runner, "platform_name": case.get("platform")}
    fn = {"set": K.set_secret, "get": K.get_secret, "delete": K.delete_secret}[case["fn"]]
    error = None
    result = None
    try:
        if case["fn"] == "set":
            result = fn(case["account"], case.get("secret", ""), **kwargs).to_dict()
        else:
            result = fn(case["account"], **kwargs)
    except K.KeychainError as exc:
        error = f"{type(exc).__name__}: {exc}"
    return {"result": jsonable(result), "error": error, "calls": calls}


def call_ref(case: dict, purge: bool) -> dict:
    calls: list = []
    runner = canned_runner(case, calls)
    fn = K.purge_ref if purge else K.get_ref
    result = fn(case["ref"], which=lambda name: (case.get("which") or {}).get(name),
                runner=runner, platform_name=case.get("platform"))
    return {"result": jsonable(result), "calls": calls}


def file_state(path: pathlib.Path) -> dict:
    with contextlib.suppress(OSError):
        return {"exists": True, "mode": oct(stat_mod.S_IMODE(path.stat().st_mode)),
                "content": path.read_text(encoding="utf-8", errors="replace")}
    return {"exists": False, "mode": "", "content": ""}


def askpass_case(case: dict, tmp: str) -> dict:
    directory = pathlib.Path(subst(case["directory"], tmp))
    error = None
    payload = None
    try:
        prepared = K.askpass(case.get("secret", ""), directory=directory,
                             program=case.get("program"),
                             frozen=case.get("frozen"), windows=case.get("windows"))
        payload = {"program": prepared.program, "env": dict(prepared.env),
                   "detail": prepared.detail,
                   "temporary": [str(p) for p in prepared.temporary]}
    except K.KeychainError as exc:
        error = f"{type(exc).__name__}: {exc}"
    files = {p.name: file_state(p) for p in sorted(directory.glob("*"))} if directory.is_dir() else {}
    return {"result": jsonable(payload), "error": error, "files": files}


def main_case(case: dict, tmp: str) -> dict:
    path = pathlib.Path(subst("<TMP>/askpass-secret", tmp))
    if case.get("secret") is not None:
        path.write_text(case["secret"], encoding="utf-8")
        os.chmod(path, 0o600)
    argv = [] if case.get("prompt") is None else [case["prompt"]]
    saved = os.environ.get("DEPLOYFIX_ASKPASS_FILE")
    import io

    buffer = io.StringIO()
    os.environ["DEPLOYFIX_ASKPASS_FILE"] = str(path)
    try:
        with contextlib.redirect_stdout(buffer):
            code = K.askpass_main(argv)
    finally:
        if saved is None:
            os.environ.pop("DEPLOYFIX_ASKPASS_FILE", None)
        else:
            os.environ["DEPLOYFIX_ASKPASS_FILE"] = saved
    return {"rc": code, "stdout": buffer.getvalue()}


def case_root(tmp: str, case_id: str) -> str:
    """**每条用例一个自己的子目录**：askpass 会真写文件/真删文件，共用目录会互相干扰
    （第一版就踩了：上一条留下的 `askpass.sh` 被算进了下一条的 `files`）。"""
    path = os.path.join(tmp, case_id)
    os.makedirs(path, exist_ok=True)
    return path


def build(cases: dict) -> dict:
    out: dict = {}
    with tempfile.TemporaryDirectory(prefix="df-keychain-") as tmp:
        out["constants"] = {"SERVICE": K.SERVICE, "REF_PREFIX": K.REF_PREFIX,
                            "NON_PASSWORD_ANSWER": K.NON_PASSWORD_ANSWER,
                            "PASSWORD_HINTS": list(K._PASSWORD_HINTS)}
        out["backend"] = {}
        for case in cases["backend_cases"]:
            with patched(case):
                info = K.backend(which=lambda name, case=case: (case.get("which") or {}).get(name),
                                 platform_name=case.get("platform"))
            out["backend"][case["id"]] = mask(jsonable(info.to_dict()), tmp)
        out["ref"] = {c["id"]: K.ref_for(c["name"], service=c.get("service", K.SERVICE))
                      for c in cases["ref_cases"]}
        out["parse_ref"] = {c["id"]: (list(K.parse_ref(c["ref"])) if K.parse_ref(c["ref"]) else None)
                            for c in cases["parse_ref_cases"]}
        out["secret"] = {}
        for case in cases["secret_cases"]:
            with patched(case):
                out["secret"][case["id"]] = mask(jsonable(call_secret(case)), tmp)
        out["ref_io"] = {}
        for case in cases["ref_io_cases"]:
            with patched(case):
                out["ref_io"][case["id"]] = mask(
                    jsonable(call_ref(case, purge=case["id"].startswith("purge"))), tmp)
        out["answer"] = {c["id"]: K.askpass_answer(c["prompt"], c["secret"])
                         for c in cases["answer_cases"]}
        out["askpass"] = {}
        for case in cases["askpass_cases"]:
            root = case_root(tmp, case["id"])
            case = subst(case, root)
            with patched(case):
                out["askpass"][case["id"]] = mask(jsonable(askpass_case(case, root)), tmp)
        out["mode"] = {}
        for case in cases["mode_cases"]:
            root = case_root(tmp, case["id"])
            case = subst(case, root)
            value = case.get("env_file") or ""
            saved = os.environ.get("DEPLOYFIX_ASKPASS_FILE")
            if value:
                os.environ["DEPLOYFIX_ASKPASS_FILE"] = value
            else:
                os.environ.pop("DEPLOYFIX_ASKPASS_FILE", None)
            try:
                out["mode"][case["id"]] = K.askpass_mode()
            finally:
                if saved is None:
                    os.environ.pop("DEPLOYFIX_ASKPASS_FILE", None)
                else:
                    os.environ["DEPLOYFIX_ASKPASS_FILE"] = saved
        out["main"] = {}
        for case in cases["main_cases"]:
            root = case_root(tmp, case["id"])
            with patched(case):
                out["main"][case["id"]] = mask(jsonable(main_case(case, root)), tmp)
        out["supported"] = {}
        for case in cases["supported_cases"]:
            root = case_root(tmp, case["id"])
            case = subst(case, root)
            if case.get("file"):
                path = pathlib.Path(subst(case["file"]["path"], tmp))
                path.parent.mkdir(parents=True, exist_ok=True)
                path.write_text(case["file"]["content"], encoding="utf-8")
            out["supported"][case["id"]] = K.askpass_supported(
                subst(case["ssh_path"], tmp), max_bytes=int(case.get("max_bytes", 8 << 20)))
        out["version"] = {c["id"]: K.format_file_version(c["ms"], c["ls"])
                          for c in cases["version_cases"]}
        out["sshver"] = {}
        for case in cases["sshver_cases"]:
            calls: list = []
            runner = canned_runner(subst(case, tmp), calls)
            with patched(case):
                out["sshver"][case["id"]] = mask(
                    K.ssh_version(subst(case["ssh_path"], tmp), runner=runner), tmp)
        out["summary"] = {}
        for case in cases["summary_cases"]:
            with patched(case):
                out["summary"][case["id"]] = mask(jsonable(K.summarize(
                    which=lambda name, case=case: (case.get("which") or {}).get(name),
                    platform_name=case.get("platform"))), tmp)
    return {
        "note": "由 regen.py 跑参考实现（平台判定/which/frozen/命令执行注入）生成，**不要手改**",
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
        ("backend", "ref", "parse_ref", "secret", "ref_io", "answer", "askpass", "mode",
         "main", "supported", "version", "sshver", "summary")))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
