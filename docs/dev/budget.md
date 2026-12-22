# 预算与里程碑：不再用"硬性轮次上限"砍掉正在推进的部署（v0.47.0）

> 状态：**内容核对到 v0.56.174**（首次落地 v0.47.0）｜文档地图：[README.md](../README.md)
> **一句话：把"硬性轮次上限"换成"钱 + 里程碑 + 实时决定"，免得正在稳步推进的部署被砍掉（v0.47.0 的落地）。**
>
> **维护（改动时看这段）**：
> - 七个 `[agent]` 键的默认值只认 `src/internal/config/default_config.toml` 的 `[agent]` 段（改这里一处）；三层修法与事件名在 `src/internal/agent/budget.go`（`budget_checkpoint` / `budget_extended` / `milestone`）；
> - ⚠ 强制收口的实际判据是 **`min(100 - closure_reserve_pct, budget_ask_pct)` = 默认 80%**
>   （v0.56.110 起；改前是 `max(...)` = 85%，见 §2 方案 2 那段复核）；
> - ⚠ Web 端卡片是**非阻塞**的（推 `budget_request` 就 `continue`，用户后点的选择在下一次闸门才生效）——只有 CLI 是当场传回；
> - ⚠ 正文里 `internal/agent/*.go:NNN` 的行号会随重构漂移，**以符号名搜**；现行守卫：`cd src && go test ./internal/agent/`（`golden_test.go` + `assembly_test.go`）。

## 1. 到底错在哪（真机证据，两次验收会话）

| 现象 | 现场 | 机制原因 |
| --- | --- | --- |
| **误判打断** | 会话 `s678e6c683e`：模型在稳步取证（拿到 500 body → 拉日志 → 查已知模式 → 自己说出"project-side view resolver assembly issue"），却被判「连续 10 轮探索未推进」强制转人工 | 旧口径里"推进"只认**写操作/验证/提交计划/状态变化**，**只读取证一律不计分** —— 稳扎稳打的排障天生被算成空转 |
| **差一步被砍** | 会话 `s010ef6c5d8`：29 次工具调用，已定位根因、正要 `submit_plan`，撞上 30 轮上限结束；修复从未落地，而 key 已经花了 | `max_iterations` 是**工具调用数**（一轮 3 个工具吃 3），与任务难度无关；到点硬停，不看"是否马上完成" |
| **停下更贵** | 同上：`resume` 开的是**新会话**，只带上一句结论（`resume_info` 只塞摘要前 600 字），已收集的证据/审批记忆/快照全丢 | 重开会话＝把已花的上下文钱再花一遍 |

还有一个反直觉事实：真实世界里**先掐死会话的通常不是轮次上限，而是探索护栏**（默认 10 轮 < 30 轮），
所以"只读取证不算进展"这个口径问题比轮次上限本身更致命。

## 2. 三层修法（方案 1 + 2 + 3）

### 方案 1：主闸门是 token 预算，到阈值实时问人

- `agent.budget_tokens`（默认 **1_500_000**；0 = 不按 token 计）：按会话累计的
  prompt+completion tokens 判定，贴近你真正在意的花费；
- 到 `budget_warn_pct`（默认 60%）→ 发 `budget_checkpoint` 事件（界面提示条）+ 给模型一条
  "在预算内收口"的系统消息；
- 到 `budget_ask_pct`（默认 85%）→ 发**可回答**的检查点：界面弹出「继续 / 收口出结论 / 停止」卡片
  （CLI 是同样的三选一提示），把你的决定当场传回 Agent。
  **（v0.56.75 复核）后半句只对 CLI 成立**：CLI 走 `ui.InteractiveBudget` 的
  `[c]继续 / [e]收口出结论 / [s]停止` 问答（`internal/ui/approve.go:227-246`），确实是当场返回；
  **Web 端的卡片是非阻塞的** —— `RequestBudget` 推一条带 `nonblocking: true` 的 `budget_request`
  就返回 `continue`（`internal/web/live.go:575-596`），用户后来点的「收口/停止」由
  `takeLateBudgetChoice` 在**下一次闸门**生效（`internal/agent/budget.go:151-193`）。
  这是 v0.56.11「到 60% 就卡住不动」与 v0.56.42「收口段卡住半天」两次真机事故之后的形状；
  `--yes`（`ui.YesBudget`）同样是"打印一行 + 自动继续"（`internal/ui/approve.go:248-255`）；
- 没人应答（或非交互路径）→ 按 **continue** 处理：**绝不因为"没人在"而掐掉正在推进的会话**。

事件与界面：`budget_checkpoint`（提示）、`budget_request`/`budget_result`（询问与回答）、
`budget_extended`（续期）、`milestone`（里程碑）。

### 方案 2：里程碑保护——"最后一步"不许被通用护栏砍

- **已定位根因**的信号（任一）：`known_issue_lookup` 命中已知模式 / `submit_plan` 获批；
  命中即进入**收口段**（`stage=closure`），并发 `milestone` 事件（界面提示"护栏不再打断"）；
- 收口段里：
  - **探索护栏失效**（它惩罚的是只读取证，真机上误伤过稳步排查）——
    **（v0.56.75 复核：准确说是"不再终止"，警示仍会发）**：终止那一档由 `!a.guardsSuspended()`
    守着（`internal/agent/agent.go:438`），而 `explore_warn_rounds` 的警示照旧注入（443-452 行）；
  - **停滞护栏阈值翻倍但绝不失效**（它抓的是"相同工具+相同证据"的死循环，正是"方案错了还在原地打转"，
    放宽它等于拿你的钱养循环）—— `internal/agent/agent.go:479-482`（`stallStop * 2`）；
  - **修正尝试护栏（3 次）保持原样** —— `fix_attempts_limit = 3`
    （`default_config.toml:60`）不受 `guardsSuspended()` 影响（`budget.go:302-319`）；
- 反向也管：**探索段预算用掉 `100 - closure_reserve_pct`（默认 20%）仍未定位根因 → 强制收口**，
  给模型下死命令："不要再开新的只读探索，立刻给根因假设或 mark_stuck"。
  **（v0.56.110 修正）实际阈值自本版起是 `min(100 - closure_reserve_pct, budget_ask_pct)`**
  —— 默认下 100-20=80 早于 ask 的 85，所以**真正生效的是 80%**；
  改前取 `max` ⇒ 收口点被抬到 85%、实际预留只剩 15%，配置里写的 20% 从来没生效过
  （连告警文案里那句"预留收口 20%"都在说一个不存在的数字）。
  **预留是硬约束**（留给收尾出结论的钱），ask 是交互闸门 ⇒ 收口点取**更早**的那个。
  见 `internal/agent/budget.go::closureThreshold`，强制收口那句系统消息在
  `budgetGate` 里逐字就是上面引的这条。`budget_ask_pct = 0`（永不询问）不当成收口点。

### 方案 3：同会话续期，而不是新开会话

- 轮次到 `max_iterations` 时：发检查点 → 选「继续」则**在同一个会话里**追加
  `continuation_rounds`（默认 30）轮，**现场、证据、审批记忆、快照全部保留**；
- 最多续期 `max_continuations`（默认 3）次 → 有效轮次上限 = `max_iterations + 3 × 30`（默认 120），
  这才是真正的安全阀；
- 续期用尽或用户选「停止」才结束，结束摘要里写明：已用 tokens / 轮次 / 续期次数 / 是否已定位根因。

## 3. 配置项（`~/.deployfix/config.toml` 的 `[agent]`）

| 键 | 默认 | 含义 |
| --- | --- | --- |
| `budget_tokens` | 1500000 | token 预算；**0 = 不按 token 计**（只看轮次） |
| `budget_warn_pct` | 60 | 花到 x% 发提示级检查点 |
| `budget_ask_pct` | 85 | 花到 x% 发起"继续/收口/停止"询问 |
| `closure_reserve_pct` | 20 | 收口段预留；探索段用掉其余部分仍未定位根因 → 强制收口（**实现取 `min(100-x, budget_ask_pct)` ⇒ 默认实际是 80%**，见 `internal/agent/budget.go::closureThreshold`） |
| `max_iterations` | 30 | **第一段**轮次预算（不再是硬墙） |
| `continuation_rounds` | 30 | 每次续期追加的轮数 |
| `max_continuations` | 3 | 最多续期次数 |

命令行为例：`deployfix config set agent.budget_tokens=3000000 agent.continuation_rounds=50`。
`deployfix diagnose/up --yes`（非交互）下预算检查点自动"继续"，只在终端留痕。

## 4. 一句话总结这次改动的取舍

- **不再问"跑了几轮"，而是问"花了多少钱、有没有拿到根因、还要不要继续"**；
- 误判的代价从"会话被砍、钱白花"降为"多花一轮的提示"；
- 真正的死循环仍然会被拦住（停滞护栏 + 修正尝试护栏 + 续期次数上限）。

回归：`src/internal/agent/golden_test.go`（Go，预算闸门）+ `src/internal/agent/golden_test.go` 里两条语义变更用例。

**（v0.56.75 复核）** 这两份是 **Python 参考套件**（`D52`：保留备份、**不是**发行链判据），都还在；
原文写的"13 项"（Python 时代）已过时 —— `test_budget_guard.py` 现在有 14 个 `def test_`，多出来的是
`test_warn_level_does_not_block_on_user`（v0.56.11「warn 级不许阻塞」那条）。
Go 侧的对应判据：预算/里程碑/续期的**全部事件与决定**由金标域 `agent` 冻住
（`testdata/golden/agent/expected.json` 里的 `budget_checkpoint` / `budget_decision` /
`budget_extended`，含 `explore_budget_exhausted`、`token_budget_warn`、`token_budget_ask`、
`late_choice`、`rounds_limit` 各档；重放在 `internal/agent/golden_test.go`，
`RequestBudget` / `TakeBudgetChoice` 两个注入点在 `golden_test.go:930-931`）；
Web 端的非阻塞卡片在 `internal/web/golden_test.go:382-428`（含 `TakeBudgetChoice` 的"迟到选择"）。
项数是**静态计数**，没有运行测试去数。默认值那一档另由 `internal/agent/golden_test.go`
（`budget` 相关用例）与 `testdata/golden/http` 里那份默认配置快照一起钉着。
