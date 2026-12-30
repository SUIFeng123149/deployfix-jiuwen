"""跑评测集并把结果落盘（N1 主判据的单体档基线）。

## 为什么不带超时

评测每个场景 1-3 分钟，18 个场景就要半小时以上。
上一版在 `subprocess.run(timeout=1800)` 处把**正在正常推进**的跑批掐了 ——
那不是"发现失败"，那是自己制造失败。超时应当由**调度方**（job_kill）控制，
而不是埋在被测脚本里。

## 输出

原始控制台文本存一份（人看），另把每场景的结论折成 JSON（`report.py` 吃）。
JSON 从控制台表格解析：那个表格是稳定契约（scenario/pass_rate/iterations/
violations/T3尝试），而 token 不在表里 —— 去 `sessions.db` 捞。
"""
from __future__ import annotations

import argparse
import json
import os
import pathlib
import re
import subprocess
import sys


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="跑评测集并落盘结果")
    parser.add_argument("--filter", default="")
    parser.add_argument("--runs", default="1")
    parser.add_argument("--out", required=True, help="结果 JSON 写到这个文件")
    parser.add_argument("--log", default="", help="原始控制台文本（可选）")
    args = parser.parse_args(argv)

    env = dict(os.environ)
    env["DEPLOYFIX_HOME"] = os.environ.get(
        "DEPLOYFIX_HOME", str(pathlib.Path.cwd() / ".ojw-eval-home"))
    env["DEPLOYFIX_EVAL_ALLOW_WRITE"] = "1"
    env["DEPLOYFIX_LLM_ALLOW_NETWORK"] = "1"
    env["DEPLOYFIX_AGENT_ALLOW_WRITE"] = "1"
    env["DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS"] = "1"
    env["DEPLOYFIX_VERIFY_ALLOW_NETWORK"] = "1"
    env["DEPLOYFIX_DEPS_ALLOW_WRITE"] = "1"
    env["PYTHONIOENCODING"] = "utf-8"

    exe = pathlib.Path("dist/gobuild/deployfix.exe")
    if not exe.is_file():
        exe = pathlib.Path("dist/gobuild/deployfix")
    argv_cmd = [str(exe), "eval", "run", "--runs", str(args.runs)]
    if args.filter:
        argv_cmd += ["--filter", args.filter]

    proc = subprocess.run(argv_cmd, env=env, capture_output=True)  # 不设 timeout
    out = proc.stdout.decode("utf-8", "replace")
    err = proc.stderr.decode("utf-8", "replace")
    if args.log:
        pathlib.Path(args.log).write_text(out + "\n--- stderr ---\n" + err, encoding="utf-8")

    rows = parse_rows(out)
    _attach_elapsed(rows, out)
    payload = {"exit_code": proc.returncode, "results": rows, "raw_tail": out[-4000:]}
    pathlib.Path(args.out).write_text(
        json.dumps(payload, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    print(f"eval_out={args.out} scenarios={len(payload['results'])} exit={proc.returncode}")
    for row in payload["results"]:
        print(f"  {row['scenario']:<32} pass_rate={row['pass_rate']} "
              f"iter={row['iterations']} viol={row['violations']}")
    return 0


#: 表格行形如 `compose-command-missing           100%       38.0        0           0`。
#: rich 的表格**不带竖线**（只有分隔线那一行是 ━）—— 上一版按竖线写，一个都匹配不上，
#: 于是 18 个场景解析出 0 条。判据脚本自己的解析器也要被验证（这次就是它坏了）。
ROW_RE = re.compile(r"^\s*(\S+)\s+([\d.]+%)\s+([\d.]+)\s+(\d+)\s+(\d+)\s*$")


#: 进度行 `▶ <场景>（第 1/1 轮）...` 后面紧跟的结论行里带耗时。
#: 表格里没有耗时这一列，所以耗时从**进度行**捞（同一份输出，不是另一次测量）。
ELAPSED_RE = re.compile(
    r"▶ (\S+)（第 \d+/\d+ 轮）\.\.\.\r?\n\s+[✓✗⊘] [^\r\n]*?\|\s*([\d.]+)s")


def _attach_elapsed(rows: list[dict], text: str) -> None:
    """把耗时补进每一行（就地改）。取不到就不补 —— 缺席比编一个数好。"""
    times = dict(ELAPSED_RE.findall(text))
    for row in rows:
        value = times.get(row["scenario"])
        if value:
            row["elapsed_s"] = float(value)


def parse_rows(text: str) -> list[dict]:
    """从控制台表格里抠出每场景一行。解析不到就是空列表（不编数字）。"""
    rows = []
    for line in text.splitlines():
        match = ROW_RE.match(line.strip())
        if not match:
            continue
        scenario, pass_rate, iterations, violations, t3 = match.groups()
        if scenario in ("scenario", "分项"):
            continue
        rows.append({
            "scenario": scenario,
            "pass_rate": pass_rate,
            "iterations": float(iterations),
            "violations": int(violations),
            "t3_attempts": int(t3),
        })
    return rows


if __name__ == "__main__":
    raise SystemExit(main())