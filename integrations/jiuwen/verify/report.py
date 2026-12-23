"""Generate the single-agent and multi-agent comparison report.

The generator only formats evaluation results. It does not invoke a model or
manufacture measurements. Token usage is read from the evaluator records:
``sessions.db`` for the single-agent run and ``llm.log`` for the multi-agent
run. Missing values are reported as not run, never as zero.
"""
from __future__ import annotations

import argparse
import json
import pathlib
from typing import Any


HEADER = "| 档位 | 成功率 | 平均耗时(s) | 平均 token | 样本数 |"
SEP = "|---|---|---|---|---|"


def _fmt(value: Any) -> str:
    if value is None:
        return "未跑"
    if isinstance(value, float):
        return f"{value:.2f}"
    return str(value)


def summarize(payload: dict[str, Any] | None, label: str,
              sidecar: dict[str, Any] | None = None) -> tuple[str, dict[str, Any]]:
    """把一份 eval 结果折成一行，同时回一份**机器可读**的摘要供判据判断。

    缺字段写「未跑」，**不补 0**。
    """
    runs = (payload or {}).get("runs") or (payload or {}).get("results") or []
    total = len(runs)
    if total == 0:
        return f"| {label} | 未跑 | 未跑 | 未跑 | 0 |", {"runs": 0}

    passed = sum(1 for run in runs if _success(run))
    # 耗时的键名两种都认：引擎评测给 `elapsed_s`，外部 JSON 习惯写 `duration_s`。
    # 只认一个会让「明明有数据」变成「未采集」。
    durations = [_duration(run) for run in runs]
    durations = [d for d in durations if d is not None]
    # 每次运行的 token：优先取行内 usage；没有就从 sidecar 拿**均值口径**的同名总数
    per_run = [_tokens(run) for run in runs]
    per_run = [v for v in per_run if v is not None]

    avg_tokens: float | None = None
    if per_run:
        avg_tokens = sum(per_run) / len(per_run)
    elif sidecar and sidecar.get("total_tokens") and total:
        avg_tokens = sidecar["total_tokens"] / total

    success_rate = passed / total
    avg_duration = sum(durations) / len(durations) if durations else None
    row = (f"| {label} | {success_rate * 100:.1f}% | "
           f"{_fmt(round(avg_duration, 1) if avg_duration is not None else None)} | "
           f"{_fmt(round(avg_tokens) if avg_tokens is not None else None)} | {total} |")
    return row, {
        "runs": total,
        "success_rate": success_rate,
        "avg_duration_s": avg_duration,
        "avg_tokens": avg_tokens,
    }


def _success(run: dict[str, Any]) -> bool:
    """一行算不算「通过」。

    `pass_rate` 是引擎评测表格的原生字段（形如 `"100%"` / `"0%"`），
    要先看它 —— 只看 `success` 会让 18 个场景全被判成失败（成功率 0%），
    那是最容易被信以为真的假数字。
    """
    rate = run.get("pass_rate")
    if isinstance(rate, str) and rate.endswith("%"):
        try:
            return float(rate[:-1]) >= 100.0
        except ValueError:
            pass
    if isinstance(rate, (int, float)):
        return float(rate) >= 1.0
    for key in ("success", "ok", "passed"):
        if key in run:
            return bool(run[key])
    status = str(run.get("status", "")).lower()
    return status in {"success", "pass", "passed", "ok"}


def _duration(run: dict[str, Any]) -> float | None:
    for key in ("elapsed_s", "duration_s"):
        value = run.get(key)
        if isinstance(value, (int, float)):
            return float(value)
    return None


def _tokens(run: dict[str, Any]) -> float | None:
    usage = run.get("tokens") or run.get("usage")
    if not isinstance(usage, dict):
        return None
    prompt = usage.get("prompt_tokens")
    completion = usage.get("completion_tokens")
    if isinstance(prompt, (int, float)) and isinstance(completion, (int, float)):
        return float(prompt) + float(completion)
    return None


def verdict(single: dict[str, Any], multi: dict[str, Any]) -> list[str]:
    """判据结论。**每条都要说清依据**，不达标就说不达标。"""
    lines = []
    if not single.get("runs") or not multi.get("runs"):
        missing = "单体" if not single.get("runs") else "四 Agent"
        lines.append(f"- **无法判定**：{missing}档还没跑（缺数据不构成通过）。")
        return lines

    s_rate, m_rate = single["success_rate"], multi["success_rate"]
    if m_rate + 1e-9 >= s_rate:
        lines.append(f"- 成功率 **达标**：多 Agent {m_rate:.1%} ≥ 单体 {s_rate:.1%}。")
    else:
        lines.append(f"- 成功率 **未达标**：多 Agent {m_rate:.1%} < 单体 {s_rate:.1%}。")

    s_tok, m_tok = single.get("avg_tokens"), multi.get("avg_tokens")
    if not s_tok or not m_tok:
        lines.append("- token **未采集**：两档都拿到数字才算，缺一不算。")
        return lines
    delta = (m_tok - s_tok) / s_tok * 100
    if m_tok <= s_tok * 0.8:
        lines.append(f"- token **达标**：多 Agent {m_tok:,.0f} ≤ 单体 {s_tok:,.0f} 的 80%"
                     f"（实际 {delta:+.1f}%）。")
    else:
        lines.append(f"- token **未达标**：多 Agent {m_tok:,.0f} vs 单体 {s_tok:,.0f}"
                     f"（{delta:+.1f}%，要求 ≤ -20%）。")
    return lines


def build(single: dict[str, Any] | None, multi: dict[str, Any] | None,
          single_tokens: dict[str, Any] | None = None,
          multi_tokens: dict[str, Any] | None = None) -> str:
    single_row, single_sum = summarize(single, "单体 Agent", single_tokens)
    multi_row, multi_sum = summarize(multi, "四专职 Agent + 固定流程编排", multi_tokens)

    lines = [
        "# 单 Agent 与多 Agent 对照",
        "",
        "> 状态：**内容核对到 v0.56.176**（首次生成于 2026-11-29）",
        ">",
        "> 本文数据由 `integrations/jiuwen/verify/report.py` 从评估结果生成。单体 Agent",
        "> 的 token 来自 `sessions.db`，多 Agent 的 token 来自 openJiuwen `llm.log`。",
        "> 未执行或未采集的数据不记为 0。",
        "",
        HEADER,
        SEP,
        single_row,
        multi_row,
        "",
        "## 1. 指标与判定",
        "",
        "- 成功率：多 Agent 不低于单体 Agent。",
        "- 平均 token：多 Agent 不超过单体 Agent 的 80%。",
        "",
        "### 1.1 结果",
        "",
        *verdict(single_sum, multi_sum),
        "",
        "## 2. 复现方法",
        "",
        "以下命令均从仓库根目录执行。",
        "",
        "```bash",
        "# 单体 Agent",
        "bash integrations/jiuwen/verify/run-eval.py \\",
        "  --out .ojw-eval-home/monolith.json",
        "python integrations/jiuwen/verify/tokens.py \\",
        "  --workdir .ojw-eval-home/eval-work \\",
        "  --out .ojw-eval-home/monolith-tokens.json",
        "",
        "# 四 Agent",
        "python integrations/jiuwen/verify/run-eval-agents.py \\",
        "  --out .ojw-eval-home/agents.json",
        "python integrations/jiuwen/verify/agents-tokens.py \\",
        "  --log logs/logs/llm.log",
        "",
        "# 本报告",
        "python integrations/jiuwen/verify/report.py \\",
        "  --single .ojw-eval-home/monolith.json \\",
        "  --single-tokens .ojw-eval-home/monolith-tokens.json \\",
        "  --multi .ojw-eval-home/agents.json \\",
        "  --multi-tokens .ojw-eval-home/agents-tokens.json \\",
        "  --out docs/jiuwen-demo/compare.md",
        "```",
        "",
        "## 3. 测试条件",
        "",
        "两档使用同一批 18 个场景和固定测试模型 `mistral-large-latest`。该模型只用于",
        "形成可重复的对照实验，不是 DeployFix 的默认模型。每档仅运行一轮；多 Agent",
        "另有两次运行的通过数为 14/18 和 15/18，因此本表不足以证明长期稳定性。",
        "",
    ]
    return "\n".join(lines)


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="生成单/多 Agent 对照报告")
    parser.add_argument("--single", help="单体档的 eval JSON")
    parser.add_argument("--single-tokens", help="单体档的 token JSON")
    parser.add_argument("--multi", help="多 Agent 档的 eval JSON")
    parser.add_argument("--multi-tokens", help="多 Agent 档的 token JSON")
    parser.add_argument("--out", help="写到这个文件（默认打印到 stdout）")
    args = parser.parse_args(argv)

    def load(path: str | None) -> dict[str, Any] | None:
        if not path:
            return None
        return json.loads(pathlib.Path(path).read_text(encoding="utf-8"))

    text = build(load(args.single), load(args.multi),
                 load(args.single_tokens), load(args.multi_tokens))
    if args.out:
        pathlib.Path(args.out).write_text(text + "\n", encoding="utf-8")
        print(f"report={args.out}")
        return 0
    print(text)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
