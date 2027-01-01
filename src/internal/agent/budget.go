package agent

import (
	"strconv"

	"deployfix/src/internal/pyjson"
)

func IsDeployMission(mission string) bool {
	return mission == "bringup" || mission == "deploy"
}

// usedTokens `_used_tokens()`：prompt + completion 累计。
func (a *Agent) usedTokens() int {
	return a.usage["prompt_tokens"] + a.usage["completion_tokens"]
}

func (a *Agent) budgetPct() float64 {
	if a.budgetLimit <= 0 {
		return 0.0
	}
	return 100.0 * float64(a.usedTokens()) / float64(a.budgetLimit)
}

func roundHalfEven(value float64, digits int) float64 {
	text := strconv.FormatFloat(value, 'f', digits, 64)
	parsed, err := strconv.ParseFloat(text, 64)
	if err != nil {
		return value
	}
	return parsed
}

func (a *Agent) BudgetState() *pyjson.Object {
	stage := "explore"
	if a.guardsSuspended() {
		stage = "closure"
	}
	return budgetStateOf(a.usedTokens(), a.budgetLimit, a.budgetPct(), a.iterationNow,
		a.locatedRootCause, a.locatedBy, stage, a.toolCallCount)
}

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

func BudgetStateForTest() *pyjson.Object {
	return budgetStateOf(0, 0, 0.0, 0, false, "", "explore", 0)
}

func (a *Agent) guardsSuspended() bool {
	return a.locatedRootCause || a.forcedClose
}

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

func (a *Agent) askBudget(reason string, message string) string {
	info := pyjson.NewObjectFrom()
	appendFields(info, a.BudgetState())
	info.Set("reason", reason)
	info.Set("message", message)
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

func (a *Agent) closureThreshold() float64 {
	threshold := 100.0 - a.closureReserve
	if a.budgetAsk > 0 && a.budgetAsk < threshold {
		threshold = a.budgetAsk
	}
	return threshold
}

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
		a.budgetWarned = true
		notice := pyjson.NewObjectFrom()
		appendFields(notice, a.BudgetState())
		notice.Set("reason", "token_budget_warn")
		notice.Set("message", "token 预算已用 "+itoa(int(pct))+"%")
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

func (a *Agent) recordExploration(progressed bool) int {
	if progressed {
		a.exploreStreak = 0
		return 0
	}
	a.exploreStreak++
	return a.exploreStreak
}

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
