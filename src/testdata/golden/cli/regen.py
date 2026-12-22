"""CLI 面金标的参考侧生成器（python: src/deployfix/cli/main.py）。

用法（ext4 沙盒里跑，输出写回 D:）：
  python3 testdata/golden/cli/regen.py --out-dir /mnt/d/.new_project/deployfix/testdata/golden/cli

两种跑法，都有必要：

  - **进程内**（`typer.testing.CliRunner`）：快、确定，与 `tests/test_web_settings_api.py` 同一套隔离
    （临时 `DEPLOYFIX_HOME` + 默认配置）—— 覆盖命令树、参数校验、退出码与全部表格输出；
  - **真起进程**（`python -m deployfix …`）：走 `__main__`（家目录指针解析那一段），
    并钉住"真进程的 prog 名"（`python -m deployfix` vs CliRunner 的 `root`）—— 这两点进程内测不到。

记录『退出码 + stdout + stderr』（掩码后逐字）。掩码与 http 域同一套：临时 home → `<TMP>`、
真实 home → `<HOME>`、ISO 时间戳 → `<TS>`；另外 `sys.executable` → `<PYTHON>`。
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
import tempfile

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]
sys.path.insert(0, str(ROOT.parent / "python-reference"))   # `_ref`（参考实现已归档）
from _ref import ensure_on_path  # noqa: E402  （找不到会响亮回错，绝不静默）

ensure_on_path()

from deployfix import capabilities as caps_mod  # noqa: E402
from deployfix import config as cfg  # noqa: E402
from deployfix import toolchain as toolchain_mod  # noqa: E402
from deployfix.cli.main import app as cli_app  # noqa: E402

ISO_RE = re.compile(r"\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:[+-]\d{2}:\d{2}|Z)?")


@contextlib.contextmanager
def frozen_toolchains():
    """**冻结工具链探测**：`tools list` 读的是本机真实状态（`~/.deployfix/tools` 里装了什么、
    PATH 上有没有 mvn/gradle），而那是**机器状态不是契约** —— 不冻就会间歇性变红
    （同一台机器上装了工具、或自检自动装了工具都会变）。

    只替换"输入"（`list_installed`）：表格渲染、`tools_dir()` 的打印、退出码都还是真实现。
    """
    fixed_rows = [
        {"key": "maven", "title": "Apache Maven", "version": "3.9.9",
         "installed": "", "host": "3.6.3", "shim": ""},
        {"key": "gradle", "title": "Gradle", "version": "8.10.2",
         "installed": "", "host": "", "shim": ""},
    ]
    saved = toolchain_mod.list_installed
    toolchain_mod.list_installed = lambda config=None: [dict(row) for row in fixed_rows]
    try:
        yield
    finally:
        toolchain_mod.list_installed = saved


def mask(text: str, home: str) -> str:
    """掩码：时间戳 → `<TS>`、临时 home → `<TMP>`、真实 home → `<HOME>`、解释器 → `<PYTHON>`。"""
    out = ISO_RE.sub("<TS>", text)
    for candidate, placeholder in ((str(pathlib.Path(sys.executable)), "<PYTHON>"),
                                   (str(pathlib.Path(sys.executable).resolve()), "<PYTHON>"),
                                   (os.path.expanduser("~"), "<HOME>")):
        if candidate and candidate != "/":
            out = out.replace(candidate, placeholder)
    for candidate in (home, str(pathlib.Path(home).resolve())):
        if candidate:
            out = out.replace(candidate, "<TMP>")
    return out


def run_inproc(argv: list[str], home: str) -> dict:
    from typer.testing import CliRunner

    result = CliRunner().invoke(cli_app, argv, catch_exceptions=True)
    record = {
        "mode": "inproc",
        "argv": argv,
        "exit_code": result.exit_code,
        "stdout": mask(result.stdout or "", home),
        "stderr": mask(getattr(result, "stderr", "") or "", home),
    }
    exception = result.exception
    if exception is not None and not isinstance(exception, SystemExit):
        # typer/click 自己处理的错误不会走到这里；真异常如实记（金标会红，说明参考实现崩了）
        record["exception"] = type(exception).__name__
    return record


def run_process(argv: list[str], home: str, timeout: float) -> dict:
    env = dict(os.environ, DEPLOYFIX_HOME=home, NO_COLOR="1")
    # check=False 是**故意的**：退出码非 0 正是要记录的东西（1 = 业务失败、2 = 用法错误）
    proc = subprocess.run([sys.executable, *argv], env=env, cwd=home, check=False,
                          capture_output=True, text=True, timeout=timeout)
    return {
        "mode": "process",
        "argv": [mask(item, home) for item in [sys.executable, *argv]],
        "exit_code": proc.returncode,
        "stdout": mask(proc.stdout or "", home),
        "stderr": mask(proc.stderr or "", home),
    }


def build(cases: dict) -> dict:
    """跑一遍参考实现（**必须还原环境**：守卫会在同一个 pytest 进程里调用它）。"""
    saved = {
        "APP_DIR": cfg.APP_DIR,
        "CONFIG_FILE": cfg.CONFIG_FILE,
        "caps_APP_DIR": caps_mod.APP_DIR,
        "home_env": os.environ.get("DEPLOYFIX_HOME"),
    }
    with tempfile.TemporaryDirectory(prefix="df-cli-") as tmp:
        home = pathlib.Path(tmp)
        try:
            cfg.APP_DIR = home
            cfg.CONFIG_FILE = home / "config.toml"
            caps_mod.APP_DIR = home
            os.environ["DEPLOYFIX_HOME"] = str(home)
            cfg.write_default_config(path=home / "config.toml", force=True)

            records = {}
            with frozen_toolchains():
                for case in cases["invocations"]:
                    argv = list(case["argv"])
                    if case.get("mode") == "process":
                        records[case["id"]] = run_process(argv, str(home),
                                                         float(cases.get("process_timeout_s", 60)))
                    else:
                        records[case["id"]] = run_inproc(argv, str(home))
        finally:
            cfg.APP_DIR = saved["APP_DIR"]
            cfg.CONFIG_FILE = saved["CONFIG_FILE"]
            caps_mod.APP_DIR = saved["caps_APP_DIR"]
            if saved["home_env"] is None:
                os.environ.pop("DEPLOYFIX_HOME", None)
            else:
                os.environ["DEPLOYFIX_HOME"] = saved["home_env"]

        return {
            "note": "由 regen.py 跑**参考实现**（CliRunner 进程内 + 两条真起进程）生成，**不要手改**",
            "masks": {
                "value": ["ISO 时间戳 → <TS>", "临时 home → <TMP>", "真实 home → <HOME>",
                          "解释器路径 → <PYTHON>"],
            },
            "invocations": records,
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
    codes = sorted({rec["exit_code"] for rec in expected["invocations"].values()})
    print(f"已写 expected.json：{len(expected['invocations'])} 条命令用例"
          f"（出现的退出码：{codes}）")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
