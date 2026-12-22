package agent

import (
	"strconv"

	"deployfix/src/internal/pyjson"
)

// IsDeployMission 判断这次会话是否属于部署类使命。
//
// bringup 是首次部署托底，deploy 是远端页面的“重新部署”。两者都不展示
// token 预算提示；空串与 diagnose 仍走排障预算。
func IsDeployMission(mission string) bool {
	return mission == "bringup" || mission == "deploy"
}

// ── 预算与里程碑 ──────────────────────────────────────────────────────────────
//
//  1. 主闸门是 **token 预算**（贴近真实花费）：到 `budget_warn_pct` **只发事件绝不阻塞**
//     （v0.56.11 的真机事故：warn 级走询问 = 界面上没有可点的卡片 ⇒ 干等 300 秒 = 卡住），
//     到 `budget_ask_pct` 才询问；
//  2. 已定位根因 → **收口段**（探索/停滞护栏只警告不再终止，"最后一步"不许被砍）；
// DeployFix 不再按工具调用轮数结束会话；迭代数只作观测，不作额度。

// usedTokens `_used_tokens()`：prompt + completion 累计。
func (a *Agent) usedTokens() int {
	return a.usage["prompt_tokens"] + a.usage["completion_tokens"]
}

// budgetPct `_budget_pct()`：预算为 0（不按 token 计）时**恒 0.0**。
func (a *Agent) budgetPct() float64 {
	if a.budgetLimit <= 0 {
		return 0.0
	}
	return 100.0 * float64(a.usedTokens()) / float64(a.budgetLimit)
}

// roundHalfEven 复刻 Python 的 `round(x, digits)`。
//
// 为什么不能直接用 `math.Round`：Python 的 `round` 是**正确舍入 + 半值取偶**
// （`round(0.5) == 0`），而 `math.Round` 是"半值远离零"。`strconv.FormatFloat` 的
// 定点格式化走的是正确舍入（半值取偶），所以"格式化再解析回来"与 Python 同档。
func roundHalfEven(value float64, digits int) float64 {
	text := strconv.FormatFloat(value, 'f', digits, 64)
	parsed, err := strconv.ParseFloat(text, 64)
	if err != nil {
		return value
	}
	return parsed
}

// BudgetState 复刻 `budget_state()`：事件 / UI 卡片 / 终局报告**共用一份口径**
// （所以卡片上的数字与"预算 60% 提醒"必然一致，不会两套算法打架）。
func (a *Agent) BudgetState() *pyjson.Object {
	stage := "explore"
	if a.guardsSuspended() {
		stage = "closure"
	}
	return budgetStateOf(a.usedTokens(), a.budgetLimit, a.budgetPct(), a.iterationNow,
		a.locatedRootCause, a.locatedBy, stage, a.toolCallCount)
}

// budgetStateOf 是 `budget_state()` 的**唯一**构造点（键序 = SSE 帧与前端卡片的键序）。
//
// 单独抽出来的理由：`pyjson.CanonicalString` 会**抹平键序**，所以装配守卫要靠
// `BudgetStateForTest()` 拿一个样本单独断言键序（与 `internal/deps` 的顺序单测同款）。
func budgetStateOf(used int, limit int, pct float64, iteration int,
	located bool, locatedBy string, stage string, toolCalls int) *pyjson.Object {
	return pyjson.NewObjectFrom(
		pyjson.F("used_tokens", used),
		pyjson.F("budget_tokens", limit),
		pyjson.F("used_pct", roundHalfEven(pct, 1)),
		pyjson.F("iterations", iteration),
		pyjson.F("located_root_cause", located),
		pyjson.F("located_by", locatedBy),
		pyjson.F("stage", stage),
		pyjson.F("tool_calls", toolCalls),
	)
}

// BudgetStateForTest 用**生产的那一份** builder 造一个样本（单测/验收断言键序用）。
func BudgetStateForTest() *pyjson.Object {
	return budgetStateOf(0, 0, 0.0, 0, false, "", "explore", 0)
}

// guardsSuspended 复刻 `_guards_suspended()`：已定位根因 / 已强制收口后**只对探索护栏放宽**。
//
// 为什么**不**放宽停滞护栏：它抓的是"相同工具 + 相同证据"的死循环 —— 那正是
// "方案错了还在原地打转"的典型形态，放宽它等于拿用户的钱养循环
// （所以收口段只把它的阈值**翻倍**，修正尝试护栏保持原样）。
func (a *Agent) guardsSuspended() bool {
	return a.locatedRootCause || a.forcedClose
}

// NoteRootCause `note_root_cause(source)`：里程碑 —— 进入收口段（幂等，只记第一次）。
func (a *Agent) NoteRootCause(source string) {
	if a.locatedRootCause {
		return
	}
	a.locatedRootCause = true
	a.locatedBy = source
	payload := pyjson.NewObjectFrom(
		pyjson.F("kind", "root_cause_located"),
		pyjson.F("source", source),
	)
	appendFields(payload, a.BudgetState())
	a.deps.Emit("milestone", payload)
	log := pyjson.NewObjectFrom(
		pyjson.F("kind", "milestone"),
		pyjson.F("milestone", "root_cause_located"),
		pyjson.F("source", source),
	)
	appendFields(log, a.BudgetState())
	a.logTurn(log)
}

// askBudget 复刻 `_ask_budget`：发 `budget_checkpoint` 事件并询问去留。
//
// ⚠ **不阻塞**（D16 / v0.56.42 用户报的"进入收口段后有时卡住半天不动"）：
// Web 端的 hook 已经改成"推卡片即返回 continue"，用户随后点的「停止/收口」
// 通过 `takeBudgetChoice` 在**下一次闸门**生效。所以这里只是"问一次、拿到什么用什么"，
// **绝不存在等待/心跳/超时**（心跳与倒计时是**命令审批**的语义，不是预算询问的）。
func (a *Agent) askBudget(reason string, message string) string {
	info := pyjson.NewObjectFrom()
	appendFields(info, a.BudgetState())
	info.Set("reason", reason)
	info.Set("message", message)
	// v0.56.76：被问"还要不要继续"时，用户手里必须有**范围** —— 真实事故里前端就是在这条路上
	// 被静默丢掉的（60.4% 只发了一条 warn，没人有机会说"前端还要不要"）。
	// **文案一个字不动**（`message` 进 transcript 逐字节），只加这一个键、且非空才加。
	a.setUndelivered(info)
	a.deps.Emit("budget_checkpoint", info)
	noticeLog := pyjson.NewObjectFrom(pyjson.F("kind", "budget_checkpoint"))
	appendFields(noticeLog, info)
	a.logTurn(noticeLog)

	choice := "continue"
	if a.ctx.RequestBudget != nil {
		raw := a.ctx.RequestBudget(info)
		switch raw {
		case "continue", "close", "stop":
			choice = raw
		}
	}
	decisionLog := pyjson.NewObjectFrom(
		pyjson.F("kind", "budget_decision"),
		pyjson.F("reason", reason),
		pyjson.F("choice", choice),
	)
	appendFields(decisionLog, a.BudgetState())
	a.logTurn(decisionLog)
	return choice
}

// takeBudgetChoiceAtGate 复刻 `_take_late_budget_choice`：预算闸门取用户"迟到"的选择（**不阻塞**）。
//
// 只有 `close` / `stop` 算数；取不到（钩子缺失 / 抛错 / 空串）一律 `""`。
// 部署会话不进入预算闸门，因此也不会消费这个钩子。
func (a *Agent) takeBudgetChoiceAtGate() string {
	if a.ctx.TakeBudgetChoice == nil {
		return ""
	}
	raw := a.ctx.TakeBudgetChoice()
	if raw == "close" || raw == "stop" {
		log := pyjson.NewObjectFrom(
			pyjson.F("kind", "budget_decision"),
			pyjson.F("reason", "late_choice"),
			pyjson.F("choice", raw),
		)
		appendFields(log, a.BudgetState())
		a.logTurn(log)
		return raw
	}
	return ""
}

// closureThreshold 返回"探索预算必须强制收口"的 token 百分比（v0.56.110，架构审查 P1-⑦）。
//
// 两个配置的语义不同，**不能取大**：
//   - `closure_reserve_pct`（默认 20）是**硬约束**：留给收尾出结论的预算；
//   - `budget_ask_pct`（默认 85）是**交互闸门**：到这个点问用户要不要继续。
//
// 改前是 `max(100-reserve, ask)` ⇒ reserve=20 + ask=85 时收口点被抬到 85%，
// 实际预留只剩 15%，配置里写的 20% 从来没生效过（连"预留收口 20%"那句告警文案
// 都在说一个不存在的数字）。预留是硬约束 ⇒ 收口点既不得晚于 100-reserve，
// 也不得晚于 ask：取两者**更早**的那个。
//
// `budget_ask_pct = 0`（"永不询问"）不当成收口点 —— 那是"不问"，不是"立刻收口"。
func (a *Agent) closureThreshold() float64 {
	threshold := 100.0 - a.closureReserve
	if a.budgetAsk > 0 && a.budgetAsk < threshold {
		threshold = a.budgetAsk
	}
	return threshold
}

// budgetGate 复刻 `_budget_gate`：返回 nil 继续；返回报告表示会话到此为止。
//
// 三种触发（顺序是契约）：
//   - ⓪ 迟到的用户选择（stop → 升级；close → 强制收口）；
//   - ① 探索段预算耗尽且未定位根因 → 强制收口（**只发事件 + 注入指令，不阻塞**）；
//   - ② token 阈值：warn 级只发事件、ask 级才询问；
func (a *Agent) budgetGate(report *Report, msgs *[]any, iteration int) *Report {
	_ = iteration
	// 部署会话不显示、也不执行 token 预算提醒。真实用量仍在 usage / 终局报告里统计；
	// 这里只关闭按预算百分比触发的警告、询问与探索强制收口。
	if a.ctx != nil && IsDeployMission(a.ctx.Mission) {
		return nil
	}
	pct := a.budgetPct()
	located := a.locatedRootCause

	late := a.takeBudgetChoiceAtGate()
	if late == "stop" {
		return a.escalate(report, msgs,
			"用户选择停止（已用 "+itoa(a.usedTokens())+" tokens）；可 resume 续做。", false)
	}
	if late == "close" {
		a.forcedClose = true
		a.deps.Emit("state_warning", pyjson.NewObjectFrom(
			pyjson.F("message", "已按你的要求收口出结论")))
		appendMsg(msgs, msg("user", "（系统）用户要求收口：停止探索，把已有结论与未完成项汇总后 mark_done/mark_stuck。"))
	}

	threshold := a.closureThreshold()
	if a.budgetLimit > 0 && !located && !a.forcedClose && pct >= threshold {
		a.forcedClose = true
		notice := pyjson.NewObjectFrom()
		appendFields(notice, a.BudgetState())
		notice.Set("reason", "explore_budget_exhausted")
		notice.Set("message", "探索预算已用到 "+itoa(int(pct))+"%（预留收口 "+
			itoa(int(a.closureReserve))+"%），且尚未定位根因")
		a.deps.Emit("budget_checkpoint", notice)
		log := pyjson.NewObjectFrom(
			pyjson.F("kind", "budget_checkpoint"),
			pyjson.F("reason", "explore_budget_exhausted"),
		)
		appendFields(log, a.BudgetState())
		a.logTurn(log)
		appendMsg(msgs, msg("user",
			"（系统）探索预算已耗尽且尚未定位根因：**不要再开新的只读探索**。"+
				"请立刻二选一：① 基于已有证据给出根因假设并 submit_plan；"+
				"② mark_stuck 说清缺哪条证据。"))
	}

	if a.budgetLimit > 0 && pct >= a.budgetAsk && !a.budgetAsked {
		a.budgetAsked = true
		choice := a.askBudget("token_budget_ask",
			"token 预算已用 "+itoa(int(pct))+"%（"+itoa(a.usedTokens())+
				"/"+itoa(a.budgetLimit)+"）")
		if choice == "stop" {
			return a.escalate(report, msgs,
				"用户选择停止（已用 "+itoa(a.usedTokens())+" tokens，预算 "+
					itoa(a.budgetLimit)+"）；可 resume 续做。", false)
		}
		if choice == "close" {
			a.forcedClose = true
			appendMsg(msgs, msg("user",
				"（系统）用户要求收口：停止探索，把已有结论与未完成项汇总后 mark_done/mark_stuck。"))
		}
	} else if a.budgetLimit > 0 && pct >= a.budgetWarn && !a.budgetWarned {
		// v0.56.11 修复（用户报的"到 60% 就卡住不动"）：warn 级**只发事件**，不询问。
		a.budgetWarned = true
		notice := pyjson.NewObjectFrom()
		appendFields(notice, a.BudgetState())
		notice.Set("reason", "token_budget_warn")
		notice.Set("message", "token 预算已用 "+itoa(int(pct))+"%")
		// v0.56.76：warn 档**仍然不询问**（v0.56.11 那条修复一个字不动），但把"还没进过用户
		// 眼前的交付单元"一并带出去 —— 界面据此在 token 卡上多显示一行。非空才写键。
		a.setUndelivered(notice)
		a.deps.Emit("budget_checkpoint", notice)
		log := pyjson.NewObjectFrom(
			pyjson.F("kind", "budget_checkpoint"),
			pyjson.F("reason", "token_budget_warn"),
		)
		appendFields(log, a.BudgetState())
		a.logTurn(log)
		appendMsg(msgs, msg("user",
			"（系统）预算已用 "+itoa(int(pct))+"%（"+itoa(a.usedTokens())+"/"+
				itoa(a.budgetLimit)+" tokens）。"+
				"请在预算内收口：优先完成「修复 → 验证 → 汇报」，不要开启新的探索方向。"))
	}

	return nil
}

// recordExploration 复刻 `_record_exploration`：本轮"有推进"就清零，否则累加。
func (a *Agent) recordExploration(progressed bool) int {
	if progressed {
		a.exploreStreak = 0
		return 0
	}
	a.exploreStreak++
	return a.exploreStreak
}

// onVerifyFailure 复刻 `_on_verify_failure`：修复尝试硬护栏计数（提示词"最多 3 次"的代码化）。
//
// **仅当本修复-验证周期内发生过成功 T1+ 写操作**才计数（预检/只读阶段的验证失败
// 不算"确认性修改后的重试"）。返回 "stop" | "warn" | ""。
func (a *Agent) onVerifyFailure() string {
	if !a.fixAttemptHasWrite {
		return ""
	}
	a.fixAttempts++
	if a.fixAttempts > a.fixAttemptLimit {
		return "stop"
	}
	if a.fixAttempts == a.fixAttemptLimit && !a.fixAttemptWarned {
		a.fixAttemptWarned = true
		return "warn"
	}
	return ""
}

// resetFixCycle 是"新修复周期"的公共动作（计划获批 / 验证成功 / 成功终局三处都调它）。
func (a *Agent) resetFixCycle() {
	a.fixAttempts = 0
	a.fixAttemptHasWrite = false
	a.fixAttemptWarned = false
}
