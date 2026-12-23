r"""`k8s_env.py`（135 行）金标的参考侧生成器。

用法（ext4 沙盒里跑，输出写回 D:）：

    python3 testdata/golden/k8s_env/regen.py --out-dir /mnt/d/.new_project/deployfix/testdata/golden/k8s_env

Go 侧对位的包是 `internal/k8senv`。

**这一层冻的是什么**：`env_plan` 工具在 k8s/helm 形态下给用户的**完整建议命令序列**
（kind 二进制安装 / 写 kind 配置 / `kind create cluster` / 等待节点 Ready）以及
`kind_config_yaml` 的**逐字节文本**（containerd registry mirrors 的缩进与引号写法）——
用户会把它复制出去执行，所以差一个空格都算契约。

**注入面**（每一条都是"读机器 / 起子进程"）：

| 参考实现里的名字 | 换成 |
|---|---|
| `k8s_env.shutil.which` | 假 which（用例声明的路径表） |
| `k8s_env.subprocess.run`（`_capture`） | 假 run（argv + 整数秒超时**逐字进 `calls`**；可声明超时/ENOENT） |
| `re`（正则） | **真实现**（纯函数） |

**一次真子进程、一次真读这台机器的盘都没有。**

**生产闸门不进本域契约**：Go 侧生产原语（子进程）挂闸门（默认关着），金标重放走的永远是
**注入的假件**；"闸门关着时一个进程都不起"由 `internal/k8senv` 的哨兵单测与真机验收单独钉。
"""
from __future__ import annotations

import argparse
import contextlib
import json
import pathlib
import shutil as _shutil_mod
import subprocess as _subprocess_mod
import sys
import types

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]
sys.path.insert(0, str(ROOT.parent / "python-reference"))   # `_ref`（参考实现已归档）
from _ref import ensure_on_path  # noqa: E402  （找不到会响亮回错，绝不静默）

ensure_on_path()

from deployfix import k8s_env as KE  # noqa: E402

CALLS: list = []
WHICH: dict = {}
RUNS: dict = {}
RUN_RAISE: dict = {}


def jsonable(value):
    if isinstance(value, pathlib.PurePath):
        return str(value)
    if isinstance(value, tuple):
        return [jsonable(item) for item in value]
    if isinstance(value, dict):
        return {str(key): jsonable(item) for key, item in value.items()}
    if isinstance(value, (list, set)):
        return [jsonable(item) for item in value]
    return value


def _mask(text, home: str) -> str:
    """按既有词表掩码 home / 用户名 / 主机名 / **机器相关**临时目录。

    **不掩 `/tmp` / `/var/tmp`**：参考实现里 `cfg_path = "/tmp/deployfix-kind-config.yaml"`
    是**源码字面量**（不是"这台机器的临时目录"），两平台都写 `/tmp` —— 把它掩成 `<TMP>`
    会让契约里多出一个占位符（那是假差异，§10.4 第 123 条的同族）。
    """
    out = str(text)
    pairs = [(home, "<HOME>"), (str(pathlib.Path.home()), "<HOME>")]
    with contextlib.suppress(Exception):
        import getpass

        pairs.append((str(getpass.getuser()), "<USER>"))
    with contextlib.suppress(Exception):
        import socket

        pairs.append((str(socket.gethostname()), "<HOST>"))
    with contextlib.suppress(Exception):
        import platform as _pl

        pairs.append((str(_pl.node()), "<HOST>"))
    with contextlib.suppress(Exception):
        import tempfile

        temp = str(tempfile.gettempdir())
        if temp not in ("/tmp", "/var/tmp"):
            pairs.append((temp, "<TMP>"))
    pairs.sort(key=lambda item: -len(item[0]))
    for needle, replacement in pairs:
        if needle:
            out = out.replace(needle, replacement)
    return out


def _mask_obj(value, home: str):
    if isinstance(value, dict):
        return {str(_mask(k, home)): _mask_obj(v, home) for k, v in value.items()}
    if isinstance(value, list):
        return [_mask_obj(item, home) for item in value]
    if isinstance(value, str):
        return _mask(value, home)
    return value


def _live_sensitive() -> list:
    out = [str(pathlib.Path.home())]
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


# ── 假件 ────────────────────────────────────────────────────────────────────
def fake_which(name):
    CALLS.append({"which": str(name)})
    value = WHICH.get(str(name))
    return value or None


class _Completed:
    def __init__(self, rc, out, err):
        self.returncode = rc
        self.stdout = out
        self.stderr = err


def fake_run(args, **kwargs):
    argv = [str(item) for item in args]
    CALLS.append({"run": argv, "timeout": kwargs.get("timeout"),
                  "text": bool(kwargs.get("text")), "check": bool(kwargs.get("check"))})
    key = " ".join(argv)
    kind = RUN_RAISE.get(key)
    if kind == "timeout":
        raise _subprocess_mod.TimeoutExpired(cmd=argv, timeout=kwargs.get("timeout"))
    if kind == "oserror":
        raise OSError(2, "No such file or directory")
    spec = RUNS.get(key) or {"rc": 0, "stdout": "", "stderr": ""}
    return _Completed(int(spec.get("rc") or 0), str(spec.get("stdout") or ""),
                      str(spec.get("stderr") or ""))


def _snapshot() -> dict:
    return {
        "shutil": KE.shutil,
        "subprocess": KE.subprocess,
    }


ORIGINALS = _snapshot()


@contextlib.contextmanager
def injected(case: dict):
    global WHICH, RUNS, RUN_RAISE
    saved = _snapshot()
    WHICH = {str(k): str(v) for k, v in (case.get("which") or {}).items() if v}
    RUNS = {str(k): dict(v) for k, v in (case.get("run") or {}).items()}
    RUN_RAISE = {str(k): str(v) for k, v in (case.get("run_raise") or {}).items()}

    KE.shutil = types.SimpleNamespace(which=fake_which)
    KE.subprocess = types.SimpleNamespace(run=fake_run,
                                          TimeoutExpired=_subprocess_mod.TimeoutExpired)
    try:
        yield
    finally:
        KE.shutil = saved["shutil"]
        KE.subprocess = saved["subprocess"]
        WHICH = {}
        RUNS = {}
        RUN_RAISE = {}
        CALLS.clear()


def _assert_restored() -> None:
    """收尾自检：两个模块级名字必须回到原模块身份。

    pytest 自己也在用 `subprocess`（`INTERNALERROR` 的先例见 §10.4 第 115 条），
    所以这一条是**同一次运行里唯一**能把矛头指向泄漏者的警报。
    """
    leaked = []
    if KE.shutil is not _shutil_mod:
        leaked.append("shutil")
    if KE.subprocess is not _subprocess_mod:
        leaked.append("subprocess")
    for name, value in (("WHICH", WHICH), ("RUNS", RUNS), ("RUN_RAISE", RUN_RAISE)):
        if value:
            leaked.append(name)
    if leaked:
        raise AssertionError("regen 没有还原这些模块级名字：" + "、".join(leaked))


# ── 逐条用例 ────────────────────────────────────────────────────────────────
def _node_tag(case: dict) -> dict:
    return {"tag": KE.node_tag_for(case.get("kind"))}


def _kind_config(case: dict) -> dict:
    mirrors = case.get("mirrors")
    if mirrors is None:
        value = KE.kind_config_yaml(None, case.get("node_image"))
    else:
        value = KE.kind_config_yaml([str(item) for item in mirrors], case.get("node_image"))
    return {"yaml": value}


def _cluster_plan(case: dict) -> dict:
    return jsonable(KE.cluster_plan(case.get("config") or {}))


def _constants(case: dict) -> dict:
    return {
        "default_mirrors": [str(item) for item in KE.DEFAULT_MIRRORS],
        "kind_node_tags": {str(k): str(v) for k, v in KE.KIND_NODE_TAGS.items()},
        "default_kind_version": KE.DEFAULT_KIND_VERSION,
    }


DISPATCH = {
    "node_tag": _node_tag,
    "kind_config": _kind_config,
    "cluster_plan": _cluster_plan,
    "constants": _constants,
}


def run_case(case: dict) -> dict:
    CALLS.clear()
    with injected(case):
        fn = case["fn"]
        if fn not in DISPATCH:
            raise AssertionError(f"未知 fn：{fn}")
        result = DISPATCH[fn](case)
        calls = jsonable([dict(item) for item in CALLS])
    CALLS.clear()
    return {"result": jsonable(result), "calls": calls}


def build(cases: dict) -> dict:
    home = str(cases.get("home") or "/home/tester")
    forbidden = [item for item in _live_sensitive() if item != home]
    out = {}
    leaked = []
    for case in cases.get("cases", []):
        row = run_case(case)
        row = {"result": _mask_obj(row["result"], home), "calls": _mask_obj(row["calls"], home)}
        out[case["id"]] = row
        blob = json.dumps(row, ensure_ascii=False)
        leaked.extend(f"{case['id']}:<敏感值 {len(needle)} 字符>"
                      for needle in forbidden if needle in blob)
    _assert_restored()
    if leaked:
        raise AssertionError("敏感值泄漏进金标：" + "、".join(leaked))
    return {
        "note": "由 regen.py 跑参考实现（`k8s_env.py`）生成；假 which / 假 subprocess.run"
                "（argv + 整数秒超时逐字进 calls）。**一次真子进程、一次真读盘都没有**。"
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
