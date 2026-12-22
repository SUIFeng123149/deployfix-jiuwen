"""容器环境探测（`container_env.py`）金标的参考侧生成器。

用法（ext4 沙盒里跑，输出写回 D:）：
  python3 testdata/golden/container_env/regen.py --out-dir /mnt/d/.new_project/deployfix/testdata/golden/container_env

**范围**：`_decide_state` / `_steps_for` / `_windows_desktop_paths` / `_desktop_from_docker_path` /
`_registry_uninstall_names` / `_probe_desktop` / `_probe_wsl` / `probe` / `summary_for_ui` /
`launch_desktop` / 缓存。**机器读全部注入**：环境变量 / `sys.platform` / `os.name` /
`shutil.which` / 命令执行 / 文件存在性 / 卸载注册表 / `platform.release()`。

两条纪律在这里：**绝不抛**（探不到就标未知）、**不猜**（Docker Desktop 是否存在看**安装痕迹**，
不看 PATH）。第七个状态 `wsl_missing` 是 v0.45.0 用户实测场景的核心：一台既没 WSL 也没装
Docker Desktop 的 Windows 上，旧文案直接说"安装 Docker Desktop 并勾选 WSL Integration" ——
中间那两步硬前置（`wsl --install` 要管理员 + 重启）当时**从来没被检查过**。

路径分隔符：`FakePath` 按传入基串里有没有 `\\` 决定用哪种分隔符，用例统一给 POSIX 形态
（Go 侧用 `filepath.Join`，金标比较时把 `\\` 归一成 `/` —— 见 Go 测试的文件头注释）。

注入点（`finally` 逐项还原 —— §11.1 的规矩）：`container_env.os` / `container_env.sys` /
`container_env.shutil` / `container_env.Path` / `container_env.time` /
`container_env._platform_release` / `container_env._registry_uninstall_names` / `sys.modules["winreg"]`。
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
ROOT = HERE.parents[2]
sys.path.insert(0, str(ROOT.parent / "python-reference"))   # `_ref`（参考实现已归档）
from _ref import ensure_on_path  # noqa: E402  （找不到会响亮回错，绝不静默）

ensure_on_path()

from deployfix import container_env as C  # noqa: E402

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
        real_home = os.path.expanduser("~")
        if real_home and real_home != "/":
            out = out.replace(real_home, "<HOME>")
        return out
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

class FakePath:
    """只实现 `container_env` 用到的那几样：`/`、`is_file()`、`name`、`parent(s)`、`str()`。"""

    def __init__(self, value, files):
        self._value = str(value)
        self._files = {str(item) for item in (files or [])}

    def __truediv__(self, other):
        base = self._value.rstrip("\\/")
        sep = "\\" if "\\" in self._value else "/"
        return FakePath(f"{base}{sep}{other}", self._files)

    def is_file(self):
        lowered = {item.lower() for item in self._files}
        return self._value in self._files or self._value.lower() in lowered

    def __str__(self):
        return self._value

    def __repr__(self):
        return f"FakePath({self._value!r})"

    @property
    def name(self):
        return self._value.replace("\\", "/").rstrip("/").split("/")[-1]

    @property
    def parent(self):
        parts = self._value.replace("\\", "/").rstrip("/").split("/")
        return FakePath("/".join(parts[:-1]) or "/", self._files)

    @property
    def parents(self):
        out = []
        current = self
        while True:
            ancestor = current.parent
            if str(ancestor) == str(current):
                break
            out.append(ancestor)
            current = ancestor
            if len(out) > 12:
                break
        return out


class FakeWinreg(types.ModuleType):
    """最小的 `winreg` 替身（只够 `_registry_uninstall_names` 用）。"""

    HKEY_LOCAL_MACHINE = "HKLM"
    HKEY_CURRENT_USER = "HKCU"

    def __init__(self, spec: dict):
        super().__init__("winreg")
        self._spec = spec or {}

    @contextlib.contextmanager
    def OpenKey(self, root, sub):                        # 照抄 winreg 的 API 名
        roots = self._spec.get("roots") or {}
        if not isinstance(root, tuple):
            if root in (self._spec.get("error_roots") or []):
                raise OSError("打不开")
            fixtures = roots.get(root) or {}
            if sub not in fixtures and len(fixtures) == 0:
                raise OSError("没有这个子键")
            yield ("root", root)
            return
        _kind, root_name = root
        items = roots.get(root_name) or {}
        if sub not in items and sub not in (self._spec.get("error_values") or []):
            raise OSError("没有这个项")
        yield ("item", root_name, sub)

    def QueryInfoKey(self, key):                         # 照抄 winreg 的 API 名
        _kind, root_name = key
        return (len((self._spec.get("roots") or {}).get(root_name) or {}), 0, 0)

    def EnumKey(self, key, index):                       # 照抄 winreg 的 API 名
        _kind, root_name = key
        return list((self._spec.get("roots") or {}).get(root_name) or {})[index]

    def QueryValueEx(self, key, name):                   # 照抄 winreg 的 API 名
        _kind, root_name, sub = key
        items = (self._spec.get("roots") or {}).get(root_name) or {}
        if sub in (self._spec.get("error_values") or []):
            raise OSError("没有这个值")
        return (items[sub], 1)


def fake_runner(replies: list, log: list):
    """按"参数里出现的子串"命中的 `_run` 替身（`probe` 会问 docker 与 wsl 两件事）。"""

    def run(argv, timeout=20):
        log.append({"argv": [str(item) for item in argv], "timeout": timeout})
        joined = " ".join(str(item) for item in argv)
        for reply in replies or []:
            if reply.get("contains") and reply["contains"] in joined:
                return int(reply.get("rc", 0)), str(reply.get("out", ""))
        return int((replies or [{}])[-1].get("rc", 1)), str((replies or [{}])[-1].get("out", ""))

    return run


@contextlib.contextmanager
def patched(case: dict, tmp: str):
    case = case or {}
    real = {
        "os": C.os, "sys": C.sys, "shutil": C.shutil, "path": C.Path, "time": C.time,
        "release": C._platform_release,
        "registry": C._registry_uninstall_names,
        "winreg": sys.modules.get("winreg"),
    }
    environ = {key: subst(value, tmp) for key, value in (case.get("environ") or {}).items()}
    files = [subst(item, tmp) for item in (case.get("files") or [])]
    C.os = types.SimpleNamespace(
        name=case.get("os_name") or "posix", environ=environ,
        path=types.SimpleNamespace(isfile=lambda path: str(path) in files))
    C.sys = types.SimpleNamespace(platform=case.get("sys_platform") or "linux")
    which_map = {key: subst(value, tmp) if value else None
                 for key, value in (case.get("which") or {}).items()}
    C.shutil = types.SimpleNamespace(which=lambda name: which_map.get(name))
    C.Path = lambda value: FakePath(subst(str(value), tmp), files)
    clock = {"now": 1000.0}
    C.time = types.SimpleNamespace(monotonic=lambda: clock["now"])
    C._platform_release = lambda: case.get("platform_release") or ""
    if "registry" in case:
        C._registry_uninstall_names = lambda: list(case["registry"] or [])
    if case.get("registry_winreg") is not None:
        sys.modules["winreg"] = FakeWinreg(case["registry_winreg"])
    else:
        sys.modules.pop("winreg", None)
    try:
        yield clock
    finally:
        C.os = real["os"]
        C.sys = real["sys"]
        C.shutil = real["shutil"]
        C.Path = real["path"]
        C.time = real["time"]
        C._platform_release = real["release"]
        C._registry_uninstall_names = real["registry"]
        if real["winreg"] is None:
            sys.modules.pop("winreg", None)
        else:
            sys.modules["winreg"] = real["winreg"]


# ── 各条判据 ─────────────────────────────────────────────────────────────────

def env_of(spec: dict) -> C.ContainerEnv:
    """按用例给的字段造一个探测结果（只喂 `_decide_state` / `_steps_for` 用）。"""
    env = C.ContainerEnv()
    for key in ("platform", "in_wsl", "docker_cli", "docker_path", "daemon_ok", "ostype",
                "server_version", "desktop_installed", "desktop_path", "wsl_available",
                "wsl_detail"):
        if key in spec:
            setattr(env, key, spec[key])
    return env


def call_probe(case: dict, tmp: str) -> dict:
    log: list = []
    with patched(case, tmp):
        env = C.probe(fake_runner(case.get("replies") or [], log), force=True)
    return {"env": jsonable(env.to_dict()), "headline": env.headline,
            "steps": list(env.steps), "actions": list(env.actions), "ready": env.ready,
            "calls": log}


def call_cache(case: dict, tmp: str) -> dict:
    """缓存：第一次真探、第二次必须命中缓存（不再起子进程）、过期后重探、`force=True` 绕缓存。

    用**调用序号**当版本号（`v1`/`v2`…）：缓存命中时版本号不变，重探时才涨 —— 一眼看得出。
    只探 docker（把 `wsl` 的 which 留空）→ 每次探测正好一次子进程调用。
    """
    log: list = []

    def indexed(argv, timeout=20):
        log.append({"argv": [str(item) for item in argv], "timeout": timeout})
        return 0, f"linux|v{len(log)}"

    with patched(case, tmp) as clock:
        C.reset_cache()
        real_run = C._run
        C._run = indexed
        try:
            first = C.probe(use_cache=True)
            second = C.probe(use_cache=True)
            calls_after_second = len(log)
            clock["now"] += C._CACHE_TTL_S + 1
            after_ttl = C.probe(use_cache=True)
            forced = C.probe(use_cache=True, force=True)
        finally:
            C._run = real_run
            C.reset_cache()
    return {"first": first.server_version, "second": second.server_version,
            "calls_after_second": calls_after_second, "after_ttl": after_ttl.server_version,
            "forced": forced.server_version, "total_calls": len(log)}


def build(cases: dict) -> dict:
    out: dict = {}
    with __import__("tempfile").TemporaryDirectory(prefix="df-containerenv-") as tmp:
        out["constants"] = {"READY": C.READY, "DAEMON_DOWN": C.DAEMON_DOWN,
                            "WINDOWS_CONTAINERS": C.WINDOWS_CONTAINERS,
                            "CLI_MISSING": C.CLI_MISSING, "DESKTOP_MISSING": C.DESKTOP_MISSING,
                            "WSL_MISSING": C.WSL_MISSING, "UNKNOWN": C.UNKNOWN,
                            "STATE_HEADLINE": dict(C.STATE_HEADLINE),
                            "CACHE_TTL_S": C._CACHE_TTL_S}
        out["decide_state"] = {
            case["id"]: C._decide_state(env_of(case.get("env") or {}))
            for case in cases["decide_state_cases"]}
        out["steps"] = {}
        for case in cases["steps_cases"]:
            env = env_of(case.get("env") or {})
            steps, actions = C._steps_for(case["state"], env)
            out["steps"][case["id"]] = {"steps": list(steps), "actions": list(actions)}
        out["desktop_paths"] = {}
        for case in cases["desktop_paths_cases"]:
            with patched(case, tmp):
                out["desktop_paths"][case["id"]] = mask(
                    [str(item) for item in C._windows_desktop_paths()], tmp)
        out["desktop_from_docker_path"] = {}
        for case in cases["desktop_from_docker_path_cases"]:
            with patched(case, tmp):
                out["desktop_from_docker_path"][case["id"]] = mask(
                    C._desktop_from_docker_path(subst(case.get("docker_path") or "", tmp)), tmp)
        out["registry_names"] = {}
        for case in cases["registry_names_cases"]:
            with patched(case, tmp):
                out["registry_names"][case["id"]] = C._registry_uninstall_names()
        out["probe_desktop"] = {}
        for case in cases["probe_desktop_cases"]:
            with patched(case, tmp):
                installed, path = C._probe_desktop(
                    subst(case.get("docker_path") or "", tmp),
                    fake_runner(case.get("replies") or [], []))
                out["probe_desktop"][case["id"]] = mask(
                    {"installed": installed, "path": path}, tmp)
        out["probe_wsl"] = {}
        for case in cases["probe_wsl_cases"]:
            log: list = []
            with patched(case, tmp):
                available, detail = C._probe_wsl(fake_runner(case.get("replies") or [], log))
                out["probe_wsl"][case["id"]] = mask(
                    {"available": available, "detail": detail, "calls": log}, tmp)
        out["probe"] = {}
        for case in cases["probe_cases"]:
            out["probe"][case["id"]] = mask(call_probe(case, tmp), tmp)
        out["summary"] = {}
        for case in cases["summary_cases"]:
            with patched(case, tmp):
                with contextlib.suppress(Exception):
                    C.reset_cache()
                env = C.probe(fake_runner(case.get("replies") or [], []), force=True)
            out["summary"][case["id"]] = mask(C.summary_for_ui(env), tmp)
        out["launch_desktop"] = {}
        for case in cases["launch_desktop_cases"]:
            log: list = []
            with patched(case, tmp):
                env = C.ContainerEnv()
                env.desktop_path = subst(case.get("desktop_path") or "", tmp)
                launched, message = C.launch_desktop(
                    env=env, run=fake_runner(case.get("replies") or [], log))
                out["launch_desktop"][case["id"]] = mask(
                    {"launched": launched, "message": message, "calls": log}, tmp)
        out["cache"] = {}
        for case in cases["cache_cases"]:
            out["cache"][case["id"]] = mask(call_cache(case, tmp), tmp)
    return {
        "note": "由 regen.py 跑参考实现（环境/平台/which/执行器/文件存在性/注册表全注入）生成，"
                "**不要手改**",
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
        ("decide_state", "steps", "desktop_paths", "desktop_from_docker_path",
         "registry_names", "probe_desktop", "probe_wsl", "probe", "summary",
         "launch_desktop", "cache")))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
