# 单 Agent 与多 Agent 对照

> 状态：**内容核对到 v0.56.176**（首次生成于 2026-11-29）
>
> 本文数据由 `integrations/jiuwen/verify/report.py` 从评估结果生成。单体 Agent
> 的 token 来自 `sessions.db`，多 Agent 的 token 来自 openJiuwen `llm.log`。
> 未执行或未采集的数据不记为 0。

| 模式 | 成功率 | 平均耗时（秒） | 平均 token | 样本数 |
|---|---|---|---|---|
| 单体 Agent | 83.3%（15/18） | 77.0 | 108,038 | 18 |
| 四专职 Agent + 固定流程编排 | 83.3%（15/18） | 208.6 | 81,065 | 18 |

## 1. 指标与判定

- 成功率：多 Agent 不低于单体 Agent。
- 平均 token：多 Agent 不超过单体 Agent 的 80%。

### 1.1 结果

- 成功率满足条件：83.3% 不低于 83.3%。
- token 使用量满足条件：81,065 不超过 108,038 的 80%，实际减少 25.0%。

## 2. 复现方法

以下命令均从仓库根目录执行。

```bash
# 单体 Agent
bash integrations/jiuwen/verify/run-eval.py \
  --out .ojw-eval-home/monolith.json
python integrations/jiuwen/verify/tokens.py \
  --workdir .ojw-eval-home/eval-work \
  --out .ojw-eval-home/monolith-tokens.json

# 四 Agent
python integrations/jiuwen/verify/run-eval-agents.py \
  --out .ojw-eval-home/agents.json
python integrations/jiuwen/verify/agents-tokens.py \
  --log logs/logs/llm.log

# 本报告
python integrations/jiuwen/verify/report.py \
  --single .ojw-eval-home/monolith.json \
  --single-tokens .ojw-eval-home/monolith-tokens.json \
  --multi .ojw-eval-home/agents.json \
  --multi-tokens .ojw-eval-home/agents-tokens.json \
  --out docs/jiuwen-demo/compare.md
```

## 3. 测试条件

两档使用同一批 18 个场景，并固定采用实验选定的模型配置。该模型只用于提高实验
可复现性，不是 DeployFix 或 openJiuwen 集成的产品默认模型。每档仅运行一轮；多 Agent
另有两次运行的通过数为 14/18 和 15/18，因此本表不足以证明长期稳定性。

