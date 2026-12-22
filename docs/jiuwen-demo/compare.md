# 单 Agent vs 多 Agent 对照报告

> 状态：**内容核对到 v0.56.176**（首次落地 2026-11-29，由 `verify/report.py` 生成）
>
> 数字全部来自**被测系统自己写的账**：单体档读 `sessions.db` 的 `tokens`，
> 四 Agent 档读 openJiuwen 的 `llm.log`。未采集的格子写「未采集」，
> 没跑过的档位写「未跑」，**不补 0**。

| 档位 | 成功率 | 平均耗时(s) | 平均 token | 样本数 |
|---|---|---|---|---|
| 单体 11 态 Agent | 83.3% | 77.00 | 108038 | 18 |
| 四专职 Agent + 固定顺序编排 | 83.3% | 208.60 | 81065 | 18 |

## 判据

- 成功率：多 Agent **不下降**；
- 平均 token：多 Agent **≤ 单体的 80%**。

### 本次结论

- 成功率 **达标**：多 Agent 83.3% ≥ 单体 83.3%。
- token **达标**：多 Agent 81,065 ≤ 单体 108,038 的 80%（实际 -25.0%）。

## 复算方式

```bash
# 单体档
bash integrations/jiuwen/verify/run-eval.py --out .ojw-eval-home/monolith.json
python integrations/jiuwen/verify/tokens.py --workdir .ojw-eval-home/eval-work \
  --out .ojw-eval-home/monolith-tokens.json
# 四 Agent 档
python verify/run-eval-agents.py --out .ojw-eval-home/agents.json
python integrations/jiuwen/verify/agents-tokens.py --log logs/logs/llm.log
# 本报告
python integrations/jiuwen/verify/report.py --single … --single-tokens … \
  --multi … --multi-tokens … --out docs/jiuwen-demo/compare.md
```

> 两档跑的是**同一批 18 个场景、同一个模型**（`mistral-large-latest`），
> 唯一变量是「谁在决策」。

