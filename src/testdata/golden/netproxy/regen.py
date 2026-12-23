"""代理自动探测与克隆回落（`netproxy.py`）金标的参考侧生成器。

用法（ext4 沙盒里跑，输出写回 D:）：
  python3 testdata/golden/netproxy/regen.py --out-dir /mnt/d/.new_project/deployfix/testdata/golden/netproxy

**范围**：`_looks_network_error` / `system_proxy` / `env_proxies` / `host_candidates` /
`candidate_proxies` / `_git_argv` / `clone` / `git_available`。
**机器读全部注入**：环境变量、平台（win/linux）、注册表（假的 `winreg` 模块）、TCP 探测、
`/etc/resolv.conf`、`shutil.which`、`subprocess.run`。**没有真网络、没有真注册表、没有真 git**。

两条**记录在案的有意差异**（Go 侧不照抄，原因写在 docs §10.4）：
  - 畸形 `/etc/resolv.conf`（`nameserver` 后面没有 IP）参考实现会 `IndexError` **崩掉**
    （只 catch 了 `OSError`）—— Go 侧保守跳过该行；
  - 参考实现的 `is_windows()` 依赖 `os.name`，本生成器把 `netproxy.os` 整个换成替身
    （只给 `name`/`environ`），**绝不去 patch 真的 `os` 模块**（§10.4 第 46 条的老坑）。

注入点（`finally` 逐项还原 —— §11.1 的规矩）：`netproxy.os` / `netproxy.sys` /
`netproxy.shutil` / `netproxy.probe_tcp` / `netproxy.Path` / `netproxy.is_windows` /
`netproxy.is_linux` / `sys.modules["winreg"]`。
"""
from __future__ import annotations

import argparse
import contextlib
import json
import os
import pathlib
import re
import subprocess
import sys
import types

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]
sys.path.insert(0, str(ROOT.parent / "python-reference"))   # `_ref`（参考实现已归档）
from _ref import ensure_on_path  # noqa: E402  （找不到会响亮回错，绝不静默）

ensure_on_path()

from deployfix import netproxy as N  # noqa: E402

TMP_TOKEN = "<TMP>"
# 异常类名不进契约（§10.2）：`PermissionError: …` → `<ERR>: …`（与本目录其它域同一条规则）
EXC_PREFIX_RE = re.compile(r"(^|[：:])[A-Za-z_*][A-Za-z0-9_.*]*: ")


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
        real_home = os.path.expanduser("~")
        if real_home and real_home != "/":
            out = out.replace(real_home, "<HOME>")
        return EXC_PREFIX_RE.sub(r"\1<ERR>: ", out)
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


# ── 替身 ─────────────────────────────────────────────────────────────────────

class FakeWinreg(types.ModuleType):
    """最小的 `winreg` 替身（只够 `system_proxy` 用）。"""

    HKEY_CURRENT_USER = object()

    def __init__(self, spec: dict):
        super().__init__("winreg")
        self._spec = spec or {}

    @contextlib.contextmanager
    def OpenKey(self, _root, _sub):                       # 照抄 winreg 的 API 名（OpenKey/QueryValueEx）
        if self._spec.get("error") == "open":
            raise OSError("打不开注册表项")
        yield "fake-key"

    def QueryValueEx(self, _key, name):
        if self._spec.get("error") == "value":
            raise OSError("没有这个值")
        if name == "ProxyEnable":
            return (int(self._spec.get("enabled") or 0), 4)
        return (str(self._spec.get("server") or ""), 1)


@contextlib.contextmanager
def patched(case: dict):
    """把"读这台机器"的那些输入全换成 case 给的（**全部还原**）。"""
    case = case or {}
    real = {
        "os": N.os, "sys": N.sys, "shutil": N.shutil, "path": N.Path,
        "probe": N.probe_tcp, "is_windows": N.is_windows, "is_linux": N.is_linux,
        "winreg": sys.modules.get("winreg"),
    }
    environ = dict(case.get("environ") or {})
    N.os = types.SimpleNamespace(name=("nt" if case.get("os_name") == "nt" else "posix"),
                                 environ=environ)
    N.sys = types.SimpleNamespace(platform=case.get("sys_platform") or "linux")
    N.shutil = types.SimpleNamespace(which=lambda name: case.get("which"))
    N.is_windows = lambda: bool(case.get("is_windows"))
    N.is_linux = lambda: bool(case.get("is_linux"))

    resolv = case.get("resolv_conf")
    real_path = pathlib.Path

    def fake_path(value):                                # `/etc/resolv.conf` 换成手写字面量
        if str(value) == "/etc/resolv.conf":
            def read_text(encoding="utf-8"):             # 签名对齐 pathlib（关键词调用）
                _ = encoding
                if resolv is None:
                    raise OSError("没有这个文件")
                return resolv
            return types.SimpleNamespace(read_text=read_text)
        return real_path(value)

    N.Path = fake_path
    listening = set(case.get("listening") or [])
    N.probe_tcp = lambda host, port, _timeout=0.25: f"{host}:{port}" in listening

    if case.get("is_windows") and case.get("registry") is not None:
        sys.modules["winreg"] = FakeWinreg(case["registry"])
    else:
        sys.modules.pop("winreg", None)
    try:
        yield
    finally:
        N.os = real["os"]
        N.sys = real["sys"]
        N.shutil = real["shutil"]
        N.Path = real["path"]
        N.probe_tcp = real["probe"]
        N.is_windows = real["is_windows"]
        N.is_linux = real["is_linux"]
        if real["winreg"] is None:
            sys.modules.pop("winreg", None)
        else:
            sys.modules["winreg"] = real["winreg"]


# ── 注入还原自检（**唯一警报**）───────────────────────────────────────────────
#
# `patched()` 的还原写在 `finally` 里 —— 但"写得对不对"以前**没人验**：少还原一个属性时
# 后面的用例会拿着被污染的模块跑，而 `regen --check` 只看 expected.json 与参考实现是否一致
# （§10.4 第 47 / 151 条那一族：漏还原 + 关自检器 ⇒ `--check` 照样报"一致"）。
_ORIGINALS = {"os": N.os, "sys": N.sys, "shutil": N.shutil, "Path": N.Path,
              "probe_tcp": N.probe_tcp, "is_windows": N.is_windows, "is_linux": N.is_linux}
_ORIGINAL_WINREG = sys.modules.get("winreg")


def _snapshot() -> dict:
    """把注入过的那几个名字**抓一份现值**（与 `_ORIGINALS` 比对用）。"""
    return {name: getattr(N, name) for name in _ORIGINALS}


def _assert_restored(case_id: str) -> None:
    """每个用例跑完都必须**逐项还原**（漏一个就当场抛，不许悄悄继续）。"""
    current = _snapshot()
    leaked = sorted(name for name, want in _ORIGINALS.items() if current[name] is not want)
    if leaked:
        raise AssertionError(f"用例 {case_id} 跑完没还原：{leaked}（注入泄漏 ⇒ 金标会跟着机器变）")
    if sys.modules.get("winreg") is not _ORIGINAL_WINREG:
        raise AssertionError(f"用例 {case_id} 跑完没还原 sys.modules['winreg']")


def fake_runner(replies: list, log: list):
    """按顺序消费罐头回复的 `subprocess.run` 替身（**argv 与 env 都记下来**）。"""
    queue = list(replies)

    def run(argv, **kwargs):
        log.append({"argv": jsonable(argv), "env": dict(kwargs.get("env") or {}),
                    "timeout": kwargs.get("timeout"), "check": kwargs.get("check"),
                    "capture_output": bool(kwargs.get("capture_output")),
                    "text": bool(kwargs.get("text"))})
        reply = queue.pop(0) if queue else {"code": 1, "out": "（罐头用完了）"}
        if reply.get("timeout") is not None:
            raise subprocess.TimeoutExpired(argv, reply["timeout"])
        if reply.get("oserror") is not None:
            raise OSError(reply["oserror"])
        return types.SimpleNamespace(returncode=int(reply.get("code") or 0),
                                     stdout=str(reply.get("out") or ""),
                                     stderr=str(reply.get("err") or ""))

    return run


# ── 各条判据 ─────────────────────────────────────────────────────────────────

def call_clone(case: dict, tmp: str) -> dict:
    log: list = []
    dest = pathlib.Path(subst(case.get("dest") or (tmp + "/clone"), tmp))
    with patched(case):
        out = N.clone(str(case["url"]), dest, say=lambda _m: None,
                      run=fake_runner(case.get("replies") or [], log),
                      candidates=case.get("candidates"),
                      direct_timeout=int(case.get("direct_timeout", N.DIRECT_TIMEOUT_S)),
                      proxy_timeout=int(case.get("proxy_timeout", N.PROXY_TIMEOUT_S)))
    return {"result": jsonable(out), "calls": log}


def build(cases: dict) -> dict:
    out: dict = {}
    with __import__("tempfile").TemporaryDirectory(prefix="df-netproxy-") as tmp:
        out["constants"] = {"DEFAULT_PORTS": list(N.DEFAULT_PORTS),
                            "DIRECT_TIMEOUT_S": N.DIRECT_TIMEOUT_S,
                            "PROXY_TIMEOUT_S": N.PROXY_TIMEOUT_S,
                            "NO_RETRY_MARKERS": list(N._NO_RETRY_MARKERS)}
        out["looks_network_error"] = {
            case["id"]: N._looks_network_error(case.get("text") or "")
            for case in cases["looks_network_error_cases"]}
        out["system_proxy"] = {}
        for case in cases["system_proxy_cases"]:
            with patched(case):
                out["system_proxy"][case["id"]] = N.system_proxy(case.get("environ"))
            _assert_restored(case["id"])
        out["env_proxies"] = {
            case["id"]: N.env_proxies(case.get("environ") or {})
            for case in cases["env_proxies_cases"]}
        out["host_candidates"] = {}
        for case in cases["host_candidates_cases"]:
            with patched(case):
                out["host_candidates"][case["id"]] = N.host_candidates()
            _assert_restored(case["id"])
        out["candidate_proxies"] = {}
        for case in cases["candidate_proxies_cases"]:
            with patched(case):
                out["candidate_proxies"][case["id"]] = N.candidate_proxies(
                    environ=case.get("environ") or {},
                    ports=case.get("ports"),
                    hosts=case.get("hosts"))
            _assert_restored(case["id"])
        out["git_argv"] = {
            case["id"]: mask(N._git_argv(str(case["url"]),
                                         pathlib.Path(subst(case["dest"], tmp)),
                                         case.get("proxy") or ""), tmp)
            for case in cases["git_argv_cases"]}
        out["clone"] = {}
        for case in cases["clone_cases"]:
            out["clone"][case["id"]] = mask(call_clone(case, tmp), tmp)
        out["git_available"] = {}
        for case in cases["git_available_cases"]:
            with patched(case):
                out["git_available"][case["id"]] = N.git_available()
            _assert_restored(case["id"])
    return {
        "note": "由 regen.py 跑参考实现（环境/平台/注册表/TCP 探测/resolv.conf/默认路由/which/run 全注入）"
                "生成，**不要手改**",
        **out,
    }


def render(expected: dict) -> str:
    return json.dumps(expected, ensure_ascii=False, indent=2, sort_keys=True) + "\n"


def artifacts(cases: dict, *, out_dir: pathlib.Path | None = None) -> dict:
    target = pathlib.Path(out_dir) if out_dir else HERE
    text = render(build(cases))
    # **掩码自检**：`<TMP>` 一次都没出现 ⇒ 掩码器根本没被真值喂过（这条判据是在自检
    # "掩码这条路到底有没有被执行"，不是"输出好不好看"）。
    if TMP_TOKEN not in text:
        raise AssertionError(f"掩码自检失败：输出里一次都没有 {TMP_TOKEN}（掩码器没被真值喂过）")
    return {target / "expected.json": text}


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
        ("looks_network_error", "system_proxy", "env_proxies", "host_candidates",
         "candidate_proxies", "git_argv", "clone", "git_available")))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
