package agent

import (
	"errors"
	"strings"

	"deployfix/src/internal/llm"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
	"deployfix/src/internal/tools"
	"deployfix/src/internal/verify"
)

func (a *Agent) onSubmitPlan(call llm.ToolCall, msgs *[]any, iteration int) int {
	steps := listValue(objectValue(call.ParsedArguments, "steps"))
	a.goState(StatePlan, nil)
	planSteps := make([]string, 0, len(steps))
	for _, item := range steps {
		planSteps = append(planSteps, pyStr(item))
	}
	verification := strings.TrimSpace(objectStr(call.ParsedArguments, "verification"))
	approved := false
	if a.ctx.RequestApproval != nil {
		approved = a.ctx.RequestApproval(tools.ApprovalRequest{
			Kind:             "plan",
			Description:      "确认修复计划",
			PlanSteps:        planSteps,
			PlanVerification: verification,
		})
	}
	if approved && len(steps) > 0 {
		a.flow.Go(StateApprove, a.ctx.SessionID, nil)
		a.approvedPlan = planSteps
		a.gotApprovedPlan = true
		a.resetFixCycle()
		a.NoteRootCause("submit_plan")
		encoded := stepsJSON(steps)
		if verification != "" {
			encoded += "\n验证方式：" + verification
		}
		appendMsg(msgs, a.toolResultMsg(call, "计划已获用户批准: "+encoded))
		appendMsg(msgs, msg("user",
			"（系统）修复计划已获用户批准："+encoded+"\n请开始执行最小修复步骤。"))
		payload := pyjson.NewObjectFrom(pyjson.F("steps", steps))
		if verification != "" {
			payload.Set("verification", verification)
		}
		a.deps.EmitCtx("plan_approved", payload)
		return iteration + 1
	}
	if approved && len(steps) == 0 {
		a.flow.Go(StateDiagnose, a.ctx.SessionID, nil)
		appendMsg(msgs, a.toolResultMsg(call, "计划未包含任何步骤，已驳回"))
		appendMsg(msgs, msg("user",
			"（系统）你的修复计划未包含步骤（steps 为空），未获批准。"+
				"请提交包含具体步骤的计划，或调用 mark_stuck。"))
		return iteration + 1
	}
	a.flow.Go(StateDiagnose, a.ctx.SessionID, nil)
	appendMsg(msgs, a.toolResultMsg(call, "用户拒绝了该修复计划"))
	appendMsg(msgs, msg("user",
		"（系统）用户拒绝了该计划。请缩小范围/提供替代方案后重新提交计划；或调用 mark_stuck。"))
	return iteration + 1
}

func (a *Agent) onAskUser(call llm.ToolCall, msgs *[]any, iteration int) int {
	question := strings.TrimSpace(objectStr(call.ParsedArguments, "question"))
	if question == "" {
		appendMsg(msgs, a.toolResultMsg(call, "question 为空：请写清你要问用户什么"))
		appendMsg(msgs, msg("user",
			"（系统）ask_user 的 question 是空的，没有发出去。请把要问的那一句话写进 question，"+
				"或改用 mark_stuck 说明卡点。"))
		return iteration + 1
	}
	var options []string
	for _, item := range listValue(objectValue(call.ParsedArguments, "options")) {
		if text := strings.TrimSpace(pyStr(item)); text != "" {
			options = append(options, text)
		}
	}
	answer, answered := "", false
	if a.ctx.AskUser != nil {
		answer, answered = a.ctx.AskUser(question, options)
	}
	if !answered {
		appendMsg(msgs, a.toolResultMsg(call, "用户没有回答这个问题："))
		appendMsg(msgs, msg("user",
			"（系统）这个环境里问不到用户（或用户没有回答）：「"+question+"」。"+
				"请按已有证据自己做一个**可回滚**的决定继续推进，并在终局报告里写明"+
				"你替用户定的是什么、为什么；拿不准就 mark_stuck。"))
		return iteration + 1
	}
	appendMsg(msgs, a.toolResultMsg(call, "用户回答："+answer))
	appendMsg(msgs, msg("user",
		"（系统）用户回答了你刚才的提问「"+question+"」："+answer+"\n请按这个回答继续。"))
	if a.deps.Emit != nil {
		a.deps.Emit("user_answered", pyjson.NewObjectFrom(
			pyjson.F("question", question), pyjson.F("answer", answer)))
	}
	return iteration + 1
}

func (a *Agent) onMarkDone(call llm.ToolCall, msgs *[]any, iteration int, report *Report) *Report {
	summary := objectStr(call.ParsedArguments, "summary")
	iter := iteration
	a.goState(StateVerify, &iter)
	probeArgs := verifyProbeArgsFromMarkDone(call.ParsedArguments)
	probe := a.executeTool("verify_probe", probeArgs, true)
	unverifiedNote, unverified := verify.Degraded(probe.Output)
	a.logTurn(pyjson.NewObjectFrom(
		pyjson.F("kind", "tool"),
		pyjson.F("name", "verify_probe"),
		pyjson.F("internal", true),
		pyjson.F("ok", probe.OK),
		pyjson.F("args", probeArgs),
		pyjson.F("output_tail", pytext.TailRunes(probe.Output, 600)),
	))
	a.deps.Emit("verify_result", pyjson.NewObjectFrom(pyjson.F("ok", probe.OK)))
	appendMsg(msgs, a.toolResultMsg(call, "[verify_probe]\n"+probe.Output))
	if probe.OK {
		if gaps := a.unaddressedServices(summary, probe.Output); len(gaps) > 0 {
			if a.markServiceGapRefused() {
				reason := serviceGapReason(gaps)
				if summary != "" {
					reason += "\n\n【模型自己的收工说明】\n" +
						pytext.TruncateRunes(summary, serviceGapConfessionRunes)
				}
				return a.escalate(report, msgs, reason, false)
			}
			next := iteration + 1
			a.flow.Go(StateDiagnose, a.ctx.SessionID, &next)
			appendMsg(msgs, msg("user", serviceGapMessage(gaps)))
			return nil
		}
		a.flow.Go(StateSuccess, a.ctx.SessionID, nil)
		done := summary
		if done == "" {
			done = "修复完成并验证通过"
			if unverified {
				// 降级跑的时候连这句兜底都不能用：它写着「验证通过」。
				done = "部署动作已完成"
			}
		}
		if unverified {
			done = unverifiedPrefix(unverifiedNote) + done
		}
		pending := a.undeliveredUnits()
		a.deps.Store.SetSummary(report.SessionID, noteTerminal(pending, a.gotApprovedPlan, done))
		a.refreshProjectFacts()
		a.harvestCase(report.SessionID, summary)
		report.Undelivered = pending
		report.FinalState = StateSuccess
		report.Summary = summary
		if report.Summary == "" {
			report.Summary = probe.Output
		}
		if unverified {
			report.Summary = unverifiedPrefix(unverifiedNote) + report.Summary
		}
		report.Summary = noteTerminal(pending, a.gotApprovedPlan, report.Summary)
		report.Iterations = iteration
		report.Usage = a.usageObject()
		a.persistUsage(report.SessionID)
		a.flow.Go(StateHarvest, a.ctx.SessionID, nil) // 终态
		report.FinalState = StateHarvest
		// 修复尝试计数归零：新周期从零开始（成功即终局，无需保留）。
		a.resetFixCycle()
		return report
	}
	// 验证失败：确认性修改后的连续失败计入硬护栏。
	act := a.onVerifyFailure()
	if act == "stop" {
		return a.escalate(report, msgs,
			"连续 "+itoa(a.fixAttempts)+" 次确认性修改后验证未通过（上限 "+
				itoa(a.fixAttemptLimit)+" 次）——已自动转人工；建议 resume 时提交新根因"+
				"假设或说明卡点与已排除项。", false)
	}
	if act == "warn" {
		appendMsg(msgs, msg("user",
			"（系统）已连续 "+itoa(a.fixAttempts)+" 次确认性修改后验证"+
				"未通过（上限 "+itoa(a.fixAttemptLimit)+"）。请 mark_stuck "+
				"说明卡点与已排除项，或提交新的根因假设（submit_plan，"+
				"批准后重设计数）。"))
	}
	next := iteration + 1
	a.flow.Go(StateDiagnose, a.ctx.SessionID, &next)
	appendMsg(msgs, msg("user",
		"（系统）验证未通过。请基于 verify_probe 的输出继续诊断（计入迭代）。"))
	return nil
}

func unverifiedPrefix(note string) string {
	return "⚠ 部署动作已完成，但这次没有验证：" + note + "\n" +
		"（结论只能算「已交付、未验证」。要真验证，请在能连上目标环境、且装了对应 kubectl / helm 的机器上重跑一次。）\n\n"
}

func (a *Agent) onToolCall(call llm.ToolCall, msgs *[]any, iteration int, report *Report) int {
	for _, name := range ControlToolNames {
		if call.Name == name {
			return iteration + 1 // 防御：控制工具不会走到这里
		}
	}
	a.toolCallCount++
	if a.ctx.IO != nil {
		a.ctx.IO.ToolIndex = a.toolCallCount
	}
	result := a.executeTool(call.Name, call.ParsedArguments, false)
	argsText, err := pyjson.Serialize(call.ParsedArguments)
	if err != nil {
		argsText = ""
	}
	report.ToolCalls = append(report.ToolCalls,
		call.Name+"("+pytext.TruncateRunes(argsText, 120)+")")
	toolLog := pyjson.NewObjectFrom(
		pyjson.F("kind", "tool"),
		pyjson.F("name", call.Name),
		pyjson.F("ok", result.OK),
		pyjson.F("args", call.ParsedArguments),
		pyjson.F("output_tail", pytext.TailRunes(result.Output, 600)),
	)
	a.logTurn(toolLog)
	if call.Name == "exec_command" && !result.OK && a.firstFailureOutput == "" {
		a.firstFailureOutput = pytext.TruncateRunes(result.Output, 2000)
	}
	if call.Name == "known_issue_lookup" && result.OK && dataInt(result.Data, "matched", 0) > 0 {
		keys := dataList(result.Data, "keys")
		parts := make([]string, 0, len(keys))
		for _, item := range keys {
			parts = append(parts, pyStr(item))
		}
		a.NoteRootCause("known_issue_lookup:" + joinStrings(parts, ","))
	}
	progressWrite := result.OK &&
		(call.Name == "exec_command" || call.Name == "fs_patch") &&
		dataInt(result.Data, "tier", 0) >= 1
	progressRead := result.OK && call.Name == "exec_command" && !progressWrite &&
		a.noteReadOnlyCommand(call.ParsedArguments)
	if (call.Name == "verify_probe" && result.OK) || progressWrite {
		a.turnProgress = true
		if progressWrite {
			a.turnKind = "write"
		} else {
			a.turnKind = "verify"
		}
	} else if result.OK && a.turnKind == "" && (isEvidenceTool(call.Name) || progressRead) {
		a.turnProgress = true
		a.turnKind = "evidence"
	}
	if progressWrite {
		a.fixAttemptHasWrite = true // 确认性修改已发生（修复尝试周期开始）
	}
	if call.Name == "verify_probe" && result.OK {
		// 验证成功 = 本修复-验证周期收口：计数归零（新周期从零开始）。
		a.resetFixCycle()
	}
	verifyFailureAct := ""
	if call.Name == "verify_probe" && !result.OK {
		verifyFailureAct = a.onVerifyFailure()
	}
	a.deps.Emit("tool_call", toolCallEventPayload(call.Name, result))
	appendMsg(msgs, a.toolResultMsg(call, "["+call.Name+"] "+result.Output))
	if verifyFailureAct != "" {
		appendMsg(msgs, msg("user",
			"（系统）已连续 "+itoa(a.fixAttempts)+" 次确认性修改后验证未通过"+
				"（上限 "+itoa(a.fixAttemptLimit)+"）。请 mark_stuck 说明卡点与已排除项，"+
				"或提交新的根因假设（submit_plan，批准后重设计数）。"))
	}
	if result.OK && (call.Name == "exec_command" || call.Name == "fs_patch") &&
		dataInt(result.Data, "tier", 0) >= 1 && a.canEnterExecute() {
		iter := iteration
		a.goState(StateExecute, &iter)
	}
	return iteration + 1
}

func (a *Agent) canEnterExecute() bool {
	switch a.flow.State {
	case StateExecute, StateDiagnose, StateApprove:
		return true
	}
	return CanTransition(a.flow.State, StateDiagnose)
}

func (a *Agent) goState(target State, iteration *int) bool {
	if a.flow.State == target {
		return true
	}
	if !CanTransition(a.flow.State, target) {
		if !CanTransition(a.flow.State, StateDiagnose) {
			return false
		}
		a.flow.Go(StateDiagnose, a.ctx.SessionID, iteration)
	}
	a.flow.Go(target, a.ctx.SessionID, iteration)
	return true
}

func verifyProbeArgsFromMarkDone(args *pyjson.Object) *pyjson.Object {
	out := pyjson.NewObjectFrom()
	if args == nil {
		return out
	}
	for _, key := range []string{"url", "port", "path", "service"} {
		if value, present := args.Get(key); present {
			out.Set(key, value)
		}
	}
	return out
}

func (a *Agent) executeTool(name string, args *pyjson.Object, internal bool) tools.ToolResult {
	if args == nil {
		args = pyjson.NewObjectFrom()
	}
	return a.deps.Registry.Execute(name, args, a.ctx)
}

// ── 转人工统一出口 ─────────────────────────────────────────────────────────

func withEvidenceGaps(reason string, args *pyjson.Object) string {
	gaps := []string{}
	for _, item := range listValue(objectValue(args, "evidence_gaps")) {
		text := strings.TrimSpace(pyStr(item))
		if text != "" {
			gaps = append(gaps, text)
		}
	}
	if len(gaps) == 0 {
		return reason
	}
	lines := make([]string, 0, len(gaps)+1)
	lines = append(lines, reason, "缺失的证据：")
	for _, gap := range gaps {
		lines = append(lines, "- "+gap)
	}
	return strings.Join(lines, "\n")
}

func (a *Agent) escalate(report *Report, msgs *[]any, reason string, noVerdict bool) *Report {
	a.flow.Go(StateEscalate, a.ctx.SessionID, nil)
	a.refreshProjectFacts() // 结论要带上"真识别出来的"项目事实
	verdict := ""
	if !noVerdict && a.verdictEnabled {
		verdict = a.verdictSummary(*msgs)
	}
	summary := reason
	if verdict != "" {
		summary = reason + "\n\n【终局判定】\n" + verdict
	}
	pending := a.undeliveredUnits()
	a.deps.Store.SetSummary(report.SessionID, noteTerminal(pending, a.gotApprovedPlan, summary))
	report.Undelivered = pending
	report.FinalState = StateEscalate
	report.Summary = noteTerminal(pending, a.gotApprovedPlan, summary)
	report.Iterations = a.iterationNow
	report.Usage = a.usageObject()
	a.persistUsage(report.SessionID)
	return report
}

func (a *Agent) verdictSummary(messages []any) string {
	facts := []string{}
	if a.firstFailureOutput != "" {
		facts = append(facts, "首个失败输出: "+pytext.TruncateRunes(a.firstFailureOutput, 300))
	}
	for i := len(messages) - 1; i >= 0; i-- {
		if messageRole(messages[i]) == "tool" {
			facts = append(facts, "最后工具结果: "+pytext.TruncateRunes(messageContent(messages[i]), 300))
			break
		}
	}
	facts = append(facts, "工具调用总数: "+itoa(a.toolCallCount))
	prompt := "你是部署排障终局分析。一次诊断会话未达成成功结论。请基于以下事实给出" +
		"【终局判定】，开头一行必须是四选一标签：" +
		"「健康无异常 / 无法复现 / 有故障未修复 / 有进展未完成」，然后 3-5 句说明：" +
		"1) 为什么这样判定；2) 卡点；3) 最有效的下一步（需要什么信息/在哪执行什么命令）。\n" +
		joinStrings(facts, "\n")
	if a.deps.Verdict == nil {
		return ""
	}
	result, err := a.deps.Verdict([]any{msg("user", prompt)}, nil, false, nil)
	if err != nil {
		return ""
	}
	return pytext.TruncateRunes(trimSpace(result.ContentOrEmpty()), 800)
}

func (a *Agent) refreshProjectFacts() *pyjson.Object {
	before := [2]string{a.ctx.Project.Stack, a.ctx.Project.DeployMethod}
	updated, facts, err := a.deps.RefreshFacts(a.ctx.Project)
	if err != nil {
		a.deps.Emit("state_warning", pyjson.NewObjectFrom(pyjson.F("message",
			"项目事实刷新失败（不影响本次结论）: "+excText(err))))
		return pyjson.NewObjectFrom()
	}
	a.ctx.Project = updated
	if facts == nil {
		facts = pyjson.NewObjectFrom()
	}
	after := [2]string{a.ctx.Project.Stack, a.ctx.Project.DeployMethod}
	if after != before {
		facts.Set("refreshed_from", pyjson.NewObjectFrom(
			pyjson.F("stack", before[0]),
			pyjson.F("deploy_method", before[1]),
		))
		a.deps.Emit("state_warning", pyjson.NewObjectFrom(pyjson.F("message",
			"项目就位后重新识别：技术栈「"+after[0]+"」、部署方式「"+after[1]+
				"」（接入时是「"+before[0]+"」/「"+before[1]+"」）")))
	}
	a.deps.Emit("project_facts", facts)
	if a.ctx.SessionID != "" {
		a.deps.Store.SetProjectFacts(a.ctx.SessionID, facts)
	}
	return facts
}

func (a *Agent) harvestCase(sessionID string, summary string) {
	input := HarvestInput{
		SessionID:     sessionID,
		ProjectRoot:   a.ctx.Project.Root,
		DeployMethod:  a.ctx.Project.DeployMethod,
		Stack:         a.ctx.Project.Stack,
		Commands:      a.deps.Store.Commands(sessionID),
		Patches:       a.deps.Store.Patches(sessionID),
		SessionDir:    a.ctx.SessionDir,
		Summary:       summary,
		FailingOutput: a.firstFailureOutput,
		EnvSnapshot:   a.ctx.envObject(),
	}
	harvested, err := a.deps.HarvestCase(input)
	if err != nil {
		a.deps.Emit("state_warning", pyjson.NewObjectFrom(pyjson.F("message",
			"案例沉淀失败（不影响本次修复）: "+excText(err))))
		return
	}
	caseID := ""
	sigHash := ""
	if harvested != nil {
		caseID = objectStr(harvested, "id")
		sigHash = objectStr(harvested, "sig_hash")
	}
	a.deps.Emit("case_harvested", pyjson.NewObjectFrom(
		pyjson.F("case_id", caseID),
		pyjson.F("sig_hash", sigHash),
	))
	if err := a.deps.HarvestIndex(harvested); err != nil {
		a.deps.Emit("state_warning", pyjson.NewObjectFrom(pyjson.F("message",
			"案例沉淀失败（不影响本次修复）: "+excText(err))))
	}
}

func (a *Agent) persistUsage(sessionID string) {
	a.deps.Store.SetTokens(sessionID, a.usageObject())
}

// usageObject 是 `dict(self._usage)` 的保序形状（prompt 在前、completion 在后）。
func (a *Agent) usageObject() *pyjson.Object {
	return pyjson.NewObjectFrom(
		pyjson.F("prompt_tokens", a.usage["prompt_tokens"]),
		pyjson.F("completion_tokens", a.usage["completion_tokens"]),
	)
}

func listValue(value any) []any {
	if items, ok := value.([]any); ok {
		return items
	}
	return []any{}
}

func toolCallEventPayload(name string, result tools.ToolResult) *pyjson.Object {
	payload := pyjson.NewObjectFrom(
		pyjson.F("name", name),
		pyjson.F("ok", result.OK),
		pyjson.F("output_tail", pytext.TailRunes(result.Output, 400)),
		pyjson.F("log_index", dataInt(result.Data, "log_index", 0)),
	)
	if result.ApprovalUsed {
		payload.Set("approval_used", true)
	}
	if code, present := dataValue(result.Data, "exit_code"); present && code != nil {
		payload.Set("exit_code", code)
	}
	if reason := dataText(result.Data, "end_reason"); reason != "" {
		payload.Set("end_reason", reason)
	}
	return payload
}

func dataValue(data *pyjson.Object, key string) (any, bool) {
	if data == nil {
		return nil, false
	}
	return data.Get(key)
}

func dataText(data *pyjson.Object, key string) string {
	value, present := dataValue(data, key)
	if !present || value == nil {
		return ""
	}
	return pyStr(value)
}

func dataInt(data *pyjson.Object, key string, fallback int) int {
	if data == nil {
		return fallback
	}
	value, present := data.Get(key)
	if !present {
		return fallback
	}
	return pyIntOr(value, fallback)
}

// dataList 取 `result.data.get(key) or []`。
func dataList(data *pyjson.Object, key string) []any {
	if data == nil {
		return []any{}
	}
	value, present := data.Get(key)
	if !present {
		return []any{}
	}
	return listValue(value)
}

func stepsJSON(steps []any) string {
	text, err := pyjson.Serialize(steps)
	if err != nil {
		return "[]"
	}
	return text
}

func excText(err error) string {
	if err == nil {
		return ""
	}
	return pythonExcName(err) + ": " + err.Error()
}

func pythonExcName(err error) string {
	var named interface{ PythonExcName() string }
	if errors.As(err, &named) {
		return named.PythonExcName()
	}
	return "Exception"
}

type NotMigratedError struct {
	// Module 是还没迁的模块（点名字符串，用户可见）。
	Module string
	PyName string
	// Detail 是给用户看的一句话。
	Detail string
}

func (e NotMigratedError) Error() string {
	text := e.Module + " 未迁移"
	if e.Detail != "" {
		text += "：" + e.Detail
	}
	return text
}

func (e NotMigratedError) PythonExcName() string {
	if e.PyName == "" {
		return "NotMigratedError"
	}
	return e.PyName
}

// joinStrings 是 `",".join(...)` / `"\n".join(...)` 的短别名。
func joinStrings(items []string, sep string) string {
	out := ""
	for i, item := range items {
		if i > 0 {
			out += sep
		}
		out += item
	}
	return out
}

const exploreReadRepeat = 2

func (a *Agent) noteReadOnlyCommand(args *pyjson.Object) bool {
	if a.exploreReadSeen == nil {
		a.exploreReadSeen = map[string]int{}
	}
	key := readOnlyCommandKey(args)
	if key == "" {
		return false
	}
	a.exploreReadSeen[key]++
	return a.exploreReadSeen[key] <= exploreReadRepeat
}

func readOnlyCommandKey(args *pyjson.Object) string {
	if args == nil {
		return ""
	}
	parts := []string{}
	if value, ok := args.Get("argv"); ok && !isFalsy(value) {
		if items, isList := value.([]any); isList {
			for _, item := range items {
				parts = append(parts, pyStr(item))
			}
		}
	}
	if len(parts) == 0 {
		if text := objectStr(args, "command"); text != "" {
			parts = append(parts, text)
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return strings.Join(parts, "\u0000")
}

func trimSpace(text string) string {
	return strings.TrimSpace(text)
}

var evidenceToolNames = map[string]bool{
	"read_file":          true,
	"search":             true,
	"logs_fetch":         true,
	"http_probe":         true,
	"kb_search":          true,
	"known_issue_lookup": true,
	"env_plan":           true,
	"wait_service_ready": true,
	"service_events":     true,
}

// isEvidenceTool 判断某个工具名是否属于"只读取证"类（见 evidenceToolNames）。
func isEvidenceTool(name string) bool { return evidenceToolNames[name] }
