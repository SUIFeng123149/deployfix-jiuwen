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

// 三个动作处理（`_on_submit_plan` / `_on_mark_done` / `_on_tool_call`）+ 转人工统一出口。
//
// 控制类工具由**本层**拦截（不进注册中心）：`submit_plan` 走"计划审批"，
// `mark_done` 强制先跑 `verify_probe`，`mark_stuck` 立即升级。

// onSubmitPlan 复刻 `_on_submit_plan`：PLAN → 审批 → 获批则 APPROVE + 记根因。
func (a *Agent) onSubmitPlan(call llm.ToolCall, msgs *[]any, iteration int) int {
	steps := listValue(objectValue(call.ParsedArguments, "steps"))
	// v0.56.125：直连边不存在时经 DIAGNOSE 中转（见 goState），不再靠主循环每轮压状态。
	a.goState(StatePlan, nil)
	planSteps := make([]string, 0, len(steps))
	for _, item := range steps {
		planSteps = append(planSteps, pyStr(item))
	}
	// v0.56.108（P1-⑩）：可选"怎么验证"。空串 = 模型没给（旧金标与旧会话全走这一支）。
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
		// v0.56.76：留住**用户批过的**计划原文 —— 交付对账（`undeliveredUnits`）靠它判
		// "某个探测到的交付单元到底有没有进过用户眼前"。空计划不算（下面那条驳回分支）。
		a.approvedPlan = planSteps
		// v0.56.106：单独记一笔"批过计划"—— 终局摘要的收尾指向靠它（驳回 / 空计划都不置位）。
		a.gotApprovedPlan = true
		// 新根因计划获批 = 新修复周期：尝试计数归零
		// （提示词语义：按根因/步骤重试 3 次）。
		a.resetFixCycle()
		// 里程碑：计划获批 = 根因已定 → 收口段。
		a.NoteRootCause("submit_plan")
		encoded := stepsJSON(steps)
		// v0.56.108（P1-⑩）：给了验证方式就把这句话钉进回执 —— 后面 `mark_done` 要过
		// `verify_probe` 与交付面闸门，这里先把"模型自己承诺的验证方式"摆在它眼前。
		if verification != "" {
			encoded += "\n验证方式：" + verification
		}
		appendMsg(msgs, a.toolResultMsg(call, "计划已获用户批准: "+encoded))
		appendMsg(msgs, msg("user",
			"（系统）修复计划已获用户批准："+encoded+"\n请开始执行最小修复步骤。"))
		// 事件负载只在模型真给了验证方式时才多一个字段 —— 旧会话/旧金标的负载形状不变
		// （事件是前端消费面，凭空多一个空字段等于改了所有人的订阅形状）。
		payload := pyjson.NewObjectFrom(pyjson.F("steps", steps))
		if verification != "" {
			payload.Set("verification", verification)
		}
		a.deps.EmitCtx("plan_approved", payload)
		return iteration + 1
	}
	if approved && len(steps) == 0 {
		// 修正：批准了空计划 → 明确的驳回提示（原逻辑误报"用户拒绝"）。
		a.flow.Go(StateDiagnose, a.ctx.SessionID, nil)
		appendMsg(msgs, a.toolResultMsg(call, "计划未包含任何步骤，已驳回"))
		appendMsg(msgs, msg("user",
			"（系统）你的修复计划未包含步骤（steps 为空），未获批准。"+
				"请提交包含具体步骤的计划，或调用 mark_stuck。"))
		return iteration + 1
	}
	// 计划被拒 → 回 DIAGNOSE（PLAN 无 DIAGNOSE 转移 → 否则每轮非法转移警示）。
	a.flow.Go(StateDiagnose, a.ctx.SessionID, nil)
	appendMsg(msgs, a.toolResultMsg(call, "用户拒绝了该修复计划"))
	appendMsg(msgs, msg("user",
		"（系统）用户拒绝了该计划。请缩小范围/提供替代方案后重新提交计划；或调用 mark_stuck。"))
	return iteration + 1
}

// onAskUser 是 `ask_user` 的处理器（v0.56.190，用户第 2 条）：**部署过程中真的能问用户**。
//
// 为什么这个能力必须有（用户原话）：「万一用户有专门的需求就是这个项目只能用 6300-6400
// 范围的端口，但是模型自己随便搞了一个 10000 的端口，会让用户体验下滑」。确认卡不问端口之后，
// "只有用户知道"的约束（端口范围 / 要不要连库 / 要不要保留数据卷）没有别的落点了。
//
// 三条纪律：
//
//	① **阻塞**：`delegate` 那条路上（`LiveSession.AskUser`）等用户真答完才返回 ——
//	   问了没人答就等于"这次没问到"，模型拿到的是那句如实的"用户没有回答"。
//	② **不猜**：没有 `delegate` 的装配（CLI / agentstdio / 金标假件）回一句"这个环境里
//	   问不了用户"，而不是伪造一个答案（伪造答案 = 让模型按幻觉继续干）。
//	③ **答案原样进上下文**：用户怎么答的就怎么给模型，不做任何"理解"或改写。
func (a *Agent) onAskUser(call llm.ToolCall, msgs *[]any, iteration int) int {
	question := strings.TrimSpace(objectStr(call.ParsedArguments, "question"))
	if question == "" {
		appendMsg(msgs, a.toolResultMsg(call, "question 为空：请写清你要问用户什么"))
		appendMsg(msgs, msg("user",
			"（系统）ask_user 的 question 是空的，没有发出去。请把要问的那一句话写进 question，"+
				"或改用 mark_stuck 说明卡点。"))
		return iteration + 1
	}
	// 候选答案只做**逐项转字符串**，不做去重/排序 —— 顺序就是模型给的顺序（用户按它选）。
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
		// 三种"没答"（没人接这条路 / 用户超时 / 用户点了跳过）对模型是**同一件事**：
		// 你没拿到答案。措辞必须如实，且要给出路 —— 否则模型会卡在原地重问一遍。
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
	// 事件是前端消费面：没装总线（金标假件 / CLI）就当没订阅者，**不许**因此 panic。
	if a.deps.Emit != nil {
		a.deps.Emit("user_answered", pyjson.NewObjectFrom(
			pyjson.F("question", question), pyjson.F("answer", answer)))
	}
	return iteration + 1
}

// onMarkDone 复刻 `_on_mark_done`：强制 VERIFY → 内部跑 `verify_probe` →
// 成功才 SUCCESS → HARVEST + 沉淀案例；失败按"确认性修改后的验证失败"计数。
func (a *Agent) onMarkDone(call llm.ToolCall, msgs *[]any, iteration int, report *Report) *Report {
	// `str(tc.parsed_arguments.get("summary", ""))` —— **缺键给空串**（不是 `str(None)`）；
	// 下面那句 `summary or "修复完成并验证通过"` 就靠这个假值档（§10.4 第 178 条）。
	summary := objectStr(call.ParsedArguments, "summary")
	iter := iteration
	a.goState(StateVerify, &iter)
	// v0.56.110（架构审查 P0-②）：把模型在 `mark_done` 里写的**验证目标**透给这次验证。
	// 改前这里是 `pyjson.NewObjectFrom()`（恒空参数）⇒ 模型说"验 8085"与引擎实际探什么
	// 之间没有通路。参数与 `verify_probe` 同名对位，空则逐字回到老行为。
	probeArgs := verifyProbeArgsFromMarkDone(call.ParsedArguments)
	probe := a.executeTool("verify_probe", probeArgs, true)
	// v0.56.141（`CURRENT.md` 产品能力审查 P2）：验证**降级**跑的时候（缺 kubectl / helm、
	// 集群连不上），`probe.OK` 仍然是 true —— 那是 D15 的「环境限制不算部署失败」。
	// 但「放行」不等于「验过了」：这一格必须写进结论，否则一次**零集群证据**的部署
	// 会与一次真验过 Pod 的部署显示成同一句话（验收面 D74/D78 的同一条纪律）。
	unverifiedNote, unverified := verify.Degraded(probe.Output)
	// v0.56.116（候选③）：这一次**不是模型发起的**工具调用，所以它以前一条轨迹都不留 ——
	// 现场 `se12c916940` 的 `transcript.jsonl` 里两次 `mark_done` 只有 2 条 llm、**0 条 tool**，
	// 用户回放时看不到"引擎内部又跑了一次 verify_probe、它说了什么"，只看到模型反复说"我来验证"。
	// 修法：把它当成一条 tool 轨迹落盘，用 `internal` 标记它与模型主动调用的区别
	// （前端/回放能分开统计，不必猜）。落盘失败照旧被 logTurn 咽掉，不影响会话。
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
		// ── v0.56.103（P2-⑥）交付面闸门：外部服务没到齐就不许收工 ─────────────
		//
		// 为什么必须在这里拦（而不是靠 escalate 或靠模型自觉）：
		// 真机事故 `s9a53d4386f` 里，agent 只起了前端、`http_probe` 看到一个 200，
		// 就在 mark_done 的 summary 里写着「另需 MySQL:3306 建 ry-vue 库导入 SQL +
		// Redis 后方可用」，然后自称"已成功部署并运行"。
		// 终局放行历史上只看 `probe.OK` 这一件事 —— **模型自己都招了，产品还按
		// 「服务能打开」宣布成功**。见 `required_gaps.go` 的完整推演。
		//
		// 两级：第一次拒（回 DIAGNOSE 让它接着干），第二次仍带缺口 ⇒ 转人工。
		// `unaddressedServices` 在 `ctx.RequiredServices` 为空时恒回 nil
		// ⇒ 既有金标（agent 域 90 条）逐字节不变。
		if gaps := a.unaddressedServices(summary, probe.Output); len(gaps) > 0 {
			if a.markServiceGapRefused() {
				// 第二次仍带缺口 ⇒ 转人工。**模型自己那段收工说明要一起带上**：
				// 用户需要看到它到底声称做了什么、又是怎么说的（事故里那句自认
				// 「另需 MySQL:3306 建 ry-vue 库导入 SQL + Redis 后方可用」就是
				// 最有价值的一手证据）。缺口理由顶格在前，`last_message` 的
				// 400 字那一刀砍不掉它。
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
		// v0.56.99（P0-②）：**交付对账先算，再决定两个落点各写什么** —— 会话记录
		// (`sessions.summary`) 与报告 (`report.Summary`) 走**同一支** `noteTerminal`
		// 贴上**同一条**顶格提示。
		//
		// 改前的病灶：提示只加在 `report.Summary` 上 ⇒ web 收尾用终局摘要回填
		// `deployed.json` 的 `last_message`，于是「我的项目」那张卡说 `⚠ 未完成…`、
		// 而「会话记录」说 `修复完成并验证通过` —— 同一次会话两份互相矛盾的结论。
		//
		// `harvestCase` 的入参仍是**原始** `summary`：知识库案例里不该混进"这次的流程状态"。
		pending := a.undeliveredUnits()
		a.deps.Store.SetSummary(report.SessionID, noteTerminal(pending, a.gotApprovedPlan, done))
		// v0.56.42：**先**刷新项目事实再沉淀案例 —— 否则案例里记的是接入时的
		// `unknown`（项目是 agent 自己 clone/构建出来的，接入时目录还空着）。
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
		// v0.56.76 交付对账：探测到、却**从未进过用户眼前**的交付单元，顶格写在报告开头。
		// 空 ⇒ 一个字都不加（既有金标逐字节不变）。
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

// unverifiedPrefix 是「这次没验证」的顶格结论（v0.56.141，`CURRENT.md` 产品能力审查 P2）。
//
// 为什么放在**摘要最前面**：用户看会话卡时第一眼就该知道这不是「已验证通过」，
// 而不是读完一整段自述、到末尾才发现有一行写着「环境未安装 kubectl」。
//
// 为什么**不改** `probe.OK` 与 `FinalState`：从一台没有 kubeconfig 的机器上远程部署
// k8s 是**合法路径**，把「确认不了」判成失败会把这条路堵死（D15）。这一层只改「结论怎么说」，
// 不改「放不放行」—— 与 D81 的「先写观察、再写原因」是同一条纪律。
func unverifiedPrefix(note string) string {
	return "⚠ 部署动作已完成，但这次没有验证：" + note + "\n" +
		"（结论只能算「已交付、未验证」。要真验证，请在能连上目标环境、且装了对应 kubectl / helm 的机器上重跑一次。）\n\n"
}

// onToolCall 复刻 `_on_tool_call`：普通工具调用（**审批在工具内部完成**）。
func (a *Agent) onToolCall(call llm.ToolCall, msgs *[]any, iteration int, report *Report) int {
	for _, name := range ControlToolNames {
		if call.Name == name {
			return iteration + 1 // 防御：控制工具不会走到这里
		}
	}
	// v0.56.48：**先**把本次工具调用的序号交给 RunIO —— 落盘文件名与前端
	// `tool_index` 必须同源，否则"详情"面板会拿到别的命令的输出（或 404）。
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
	// 里程碑：命中已知故障模式 = 已定位根因 → 进入收口段
	// （真机教训：命中之后模型还要读几个文件确认，此时通用护栏不许再终止会话）。
	if call.Name == "known_issue_lookup" && result.OK && dataInt(result.Data, "matched", 0) > 0 {
		keys := dataList(result.Data, "keys")
		parts := make([]string, 0, len(keys))
		for _, item := range keys {
			parts = append(parts, pyStr(item))
		}
		a.NoteRootCause("known_issue_lookup:" + joinStrings(parts, ","))
	}
	// 探索护栏判定：验证探测（须 ok —— 失败的验证不算推进，否则"每轮混一次失败验证"
	// 可永久免疫探索护栏）/ 成功的 T1+ 写操作 = 本轮"推进"。
	//
	// v0.56.108 P0-④：**成功的只读取证也算推进**（`turnKind="evidence"`）。
	// 改前只有写操作与验证算推进，于是「read_file → search → logs_fetch → http_probe」
	// 这条提示词明确要求的证据链在护栏眼里全是空转：bringup 会话（90 轮预算）里连读
	// 6 个文件就 exploreWarn、读 10 个就强行转人工。
	//
	// v0.56.196（用户 m02385 第 1 条：评估「连续 6 轮探索未推进」还有没有意义）。
	//
	// 结论：**护栏要留，判据要补一格**。旧判据把成功的只读 `exec_command` 一律算空转，
	// 真机后果是**正常取证的会话被反复提醒** —— 实测 `s9f05720ef3`（一次完全成功的
	// compose 部署）连续 11 轮被判空转，其中 **9 轮是 exec_command**（docker ps / logs / curl）。
	// 纯编排工程没有源码可读，`exec_command` 就是唯一取证手段，判据等于在惩罚正确做法。
	//
	// 为什么不能干脆一律算推进：历史金标四个「空转」用例（run_explore_warn / run_explore_stop /
	// run_stall_stop / run_write_warn）全是**同一条只读 exec_command 反复跑**。所以按**命令内容**
	// 去重：同一 argv 前 `exploreReadRepeat` 次算推进，第 N+1 次起不算 —— 这既承认
	// 「换着花样查」是有进展的，也仍然抓得住「原地打转」。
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
		// 证据类只给 `turnProgress`：不给 `fixAttemptHasWrite`、不推进状态机
		// （那两个是写操作/验证的语义），也不覆盖本轮已有的 write/verify 判定。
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
	// 修复尝试硬护栏的计数：确认性修改后的验证失败 → 计数（**顺序有讲究**，见下）。
	//
	// ⚠ v0.56.106：计数与**注入消息**必须分开 —— 只在这里算，注入放到工具结果消息**之后**
	// （下面那一小段）。历史事故（会话 `s492ac7e53a`）就是这里先把一条 `role=user` 的系统
	// 提醒插进消息数组，导致 `assistant(tool_calls=[verify_probe])` 后面紧跟的是 `user`
	// 而不是 `tool` —— DeepSeek 服务端直接回
	// `HTTP 400: An assistant message with 'tool_calls' must be followed by tool messages`，
	// 而重试分支只 `Sleep` + `continue`、消息数组一字不改 ⇒ 同一份非法历史连发 4 次，
	// 会话永久卡死（10+20+40+80 秒空转后转人工）。
	//
	// 协议硬约束：**assistant 带 tool_calls ⇒ 下一条必须是 tool**（`MessagesValid` 判的就是
	// 这一条）。所以"系统想说的话"只能排在 tool 结果**后面**：它会被模型当成下一轮的输入，
	// 语义上一样（模型照样读到），协议上合法。
	verifyFailureAct := ""
	if call.Name == "verify_probe" && !result.OK {
		verifyFailureAct = a.onVerifyFailure()
	}
	a.deps.Emit("tool_call", toolCallEventPayload(call.Name, result))
	appendMsg(msgs, a.toolResultMsg(call, "["+call.Name+"] "+result.Output))
	// 系统提醒排在 tool 结果**之后**（v0.56.106 的顺序修复：放前面会造出
	// `assistant(tool_calls) → user` 的非法序列，DeepSeek 回 HTTP 400）。
	if verifyFailureAct != "" {
		appendMsg(msgs, msg("user",
			"（系统）已连续 "+itoa(a.fixAttempts)+" 次确认性修改后验证未通过"+
				"（上限 "+itoa(a.fixAttemptLimit)+"）。请 mark_stuck 说明卡点与已排除项，"+
				"或提交新的根因假设（submit_plan，批准后重设计数）。"))
	}
	// 仅「写入级」（T1+ / patch）成功的操作才推进到 EXECUTE；T0 只读不改变状态。
	// v0.56.125（架构审查 R3）：判定从「状态是不是三选一」改成「还能不能走到 EXECUTE」，
	// 于是 PLAN / VERIFY / OBSERVE 也能写东西（先回 DIAGNOSE 再进 EXECUTE，见 enterExecute），
	// 不必再靠「每轮把状态压回 DIAGNOSE」来保转移合法。
	if result.OK && (call.Name == "exec_command" || call.Name == "fs_patch") &&
		dataInt(result.Data, "tier", 0) >= 1 && a.canEnterExecute() {
		iter := iteration
		a.goState(StateExecute, &iter)
	}
	return iteration + 1
}

// canEnterExecute 判断当前状态还能不能走到 EXECUTE。
//
// 依据是**冻结的**转移表（`state.go::AllowedTransitions`，金标逐格钉住）：只有 DIAGNOSE
// 与 APPROVE 有 →EXECUTE 的边；PLAN / VERIFY / OBSERVE / ESCALATE 要先回 DIAGNOSE。
// SUCCESS / HARVEST 是终局，不再回到执行。
func (a *Agent) canEnterExecute() bool {
	switch a.flow.State {
	case StateExecute, StateDiagnose, StateApprove:
		return true
	}
	return CanTransition(a.flow.State, StateDiagnose)
}

// goState 走一步状态转移；**直连边不存在时先回 DIAGNOSE 再走**。
//
// 背景（v0.56.125，架构审查 R3）：主循环以前每轮开头都把状态压回 DIAGNOSE，
// 图的就是"下一步想去哪都合法"。代价是 PLAN / VERIFY 活不过一轮，而且那条规则
// 会把"其实没发生任何转移"也记成一次跳转（时间线上看是 DIAGNOSE 反复自跳）。
// 现在改成**只在真要转移时搭桥**：`SUCCESS` / `HARVEST` 之外的状态都能经 DIAGNOSE 中转。
//
// 返回 false = 连中转都走不通（终局态），调用方不必再管。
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

// verifyProbeArgsFromMarkDone 从 `mark_done` 的参数里挑出**验证目标**那几格，
// 原样交给内部那次 `verify_probe`（v0.56.110，架构审查 P0-②）。
//
// 为什么用白名单挑、而不是把整份参数直接递过去：
//   - `mark_done` 的 `summary` 只对用户有意义，`verify_probe` 收它没有意义；
//   - 只有这四格是 `verify_probe` 的**契约参数**（`tools/verifytools.go::applyExplicitTargets`
//     认的就是 url / port / path / service），多递一个键等于偷偷扩大那个工具的入参面。
//
// 返回的永远是**新对象**（不是 nil）：`executeTool` 收 nil 也兜得住，但"空对象"才是
// 老行为的形状 —— 既有金标里那次 `verify_probe` 的入参逐字节不变。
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

// executeTool 走注册中心（`_on_mark_done` 里的那次调用**不算** `_on_tool_call`，
// 所以不在这里记 `_tool_call_count` / `report.tool_calls`）。
func (a *Agent) executeTool(name string, args *pyjson.Object, internal bool) tools.ToolResult {
	if args == nil {
		args = pyjson.NewObjectFrom()
	}
	return a.deps.Registry.Execute(name, args, a.ctx)
}

// ── 转人工统一出口 ─────────────────────────────────────────────────────────

// withEvidenceGaps 把 `mark_stuck` 的 `evidence_gaps` 拼进转人工理由（v0.56.108，P2-⑫）。
//
// # 为什么必须接上
//
// `evidence_gaps` 从 schema 存在起就被**完全忽略**：`ControlToolSchemas()` 声明了它、
// `system_v1.txt` 也教模型"说清缺什么证据"，可 `agent.go` 的 `mark_stuck` 分支只读
// `reason` —— 模型认真列的三条缺口一条都没进 `report.Summary`，用户看到的仍是
// 「缺证据」这种没下文的一句话。声明一个字段却不用它，比不声明更坏：模型会以为自己
// 的输入被采纳了。
//
// 形状照抄参考实现的 `_on_mark_stuck`：空列表 / 缺键 / 非字符串项都跳过，
// 拼不上就不拼（**旧会话与旧金标的摘要逐字节不变**）。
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

// escalate 复刻 `_escalate`：状态/摘要/用量落库；默认附加"终局判定"
// （区分 健康无异常 / 无法复现 / 有故障未修复 / 有进展未完成 —— 用户最关心的问题）。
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
	// v0.56.99（P0-②）：卡住收场同样对账，且**会话记录与报告走同一支 `noteTerminal`**
	// （口径与 mark_done 那条逐字一致；改前同样只动 `report.Summary`）。
	pending := a.undeliveredUnits()
	a.deps.Store.SetSummary(report.SessionID, noteTerminal(pending, a.gotApprovedPlan, summary))
	report.Undelivered = pending
	report.FinalState = StateEscalate
	report.Summary = noteTerminal(pending, a.gotApprovedPlan, summary)
	// v0.56.110（架构审查 P0-④）：`Iterations` **只用一个单位 = 工具调用轮次**
	// （也是成功路径 `onMarkDone` 使用的那个数）。
	//
	// 改前这里是 `assistants`（assistant 消息条数）——同一个字段两个含义：成功会话报
	// "迭代 12"（工具调用数）、转人工会话报"迭代 5"（模型说了几句话），下游三处
	// （`ui/render.go` / `web/run.go` / `eval/eval.go`）却当成同一个数用，两个 5 和 12
	// 根本不可比。`a.iterationNow` 是主循环每轮开头记下的同一个 `iteration`，
	// 取消发生在第一轮之前时它就是 0（那一条真的一个工具都没调）。
	report.Iterations = a.iterationNow
	report.Usage = a.usageObject()
	a.persistUsage(report.SessionID)
	return report
}

// verdictSummary 复刻 `_verdict_summary`：轻量单次调用，把会话事实压成易读结论。
//
// 失败**静默降级**（保住原始升级理由）；不追加 usage（降级调用不计入）。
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

// refreshProjectFacts 复刻 `_refresh_project_facts`：项目**就位之后**重新探测形态/技术栈。
//
// 纪律：探测是附加价值 —— **出错绝不抛**（发一条 `state_warning` 即可）。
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

// harvestCase 复刻 `_harvest_case`：成功后自动沉淀案例；KB 失败不影响主流程。
//
// 两步**次序是契约**：`harvest_session` → 发 `case_harvested` → `harvest_index_case`
// （参考实现如此；所以是两个注入点，不是一个）。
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

// persistUsage 复刻 `_persist_usage`（用量落库失败不影响主流程 → 生产适配器自己吞）。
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

// ── 值语义小工具（假值表 / 容器形态都显式分档，§10.4 第 158 / 178 条）──────────

// listValue 复刻 `x or []`：非列表一律空列表。
func listValue(value any) []any {
	if items, ok := value.([]any); ok {
		return items
	}
	return []any{}
}

// toolCallEventPayload 组 `tool_call` 事件的负载（v0.56.174 抽出来，单测直接钉它）。
//
// 前四个键与顺序**逐字未变**（agent 金标冻着：name / ok / output_tail / log_index）。
// 后面三组只在工具**真的**报了的时候才出现 —— 旧事件负载逐字节不变，前端按"键在不在"判断：
//   - `approval_used`：这次消耗过人工审批（v0.56.110，架构审查 P1-⑥）；
//   - `exit_code`：命令**非零**退出、或**没拿到退出码**（-1）时（v0.56.174）；
//   - `end_reason`：为什么没拿到退出码（timeout / idle / cancelled / start-failed）。
//
// 远端会话详情页就靠后两个键说清「为什么没有退出码」。**前端不许猜死因** ——
// 事件里没有的东西，界面上就不许长出来（v0.56.173 的边界，D131）。
func toolCallEventPayload(name string, result tools.ToolResult) *pyjson.Object {
	payload := pyjson.NewObjectFrom(
		pyjson.F("name", name),
		pyjson.F("ok", result.OK),
		pyjson.F("output_tail", pytext.TailRunes(result.Output, 400)),
		// v0.56.48：这条工具调用落盘的**确切编号**（前端「详情」按它去拉完整输出）。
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

// dataValue 取 `result.data.get(key)`（缺失/无 data → `(nil, false)`）。
func dataValue(data *pyjson.Object, key string) (any, bool) {
	if data == nil {
		return nil, false
	}
	return data.Get(key)
}

// dataText 取 `result.data.get(key)` 的字符串形态（缺失/空 → 空串）。
func dataText(data *pyjson.Object, key string) string {
	value, present := dataValue(data, key)
	if !present || value == nil {
		return ""
	}
	return pyStr(value)
}

// dataInt 取 `result.data.get(key, default)` 再 `int(...)`（**`json.Number` 也要认**）。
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

// stepsJSON 复刻 `json.dumps(steps, ensure_ascii=False)`。
func stepsJSON(steps []any) string {
	text, err := pyjson.Serialize(steps)
	if err != nil {
		return "[]"
	}
	return text
}

// excText 复刻参考实现里 `f"{type(exc).__name__}: {exc}"`（异常**类名**进用户可见文案）。
//
// Go 的 error 没有 Python 类名，所以由错误自己报上名来（`pythonExcName`）；
// 认不出的一律折成 `Exception`（§10.2：两侧异常体系不同）。
func excText(err error) string {
	if err == nil {
		return ""
	}
	return pythonExcName(err) + ": " + err.Error()
}

// pythonExcName 取"参考实现里那个异常类名"。
func pythonExcName(err error) string {
	var named interface{ PythonExcName() string }
	if errors.As(err, &named) {
		return named.PythonExcName()
	}
	return "Exception"
}

// NotMigratedError 是"上游模块还没迁"这一类错误的**响亮登记**。
//
// 它不是"静默返回成功值的桩"：调用方（`refreshProjectFacts` / `harvestCase`）
// 会把它折成一条点名模块的 `state_warning` —— 与参考实现里那两个 `except Exception`
// 分支**同形状**（那条分支本来就是"这一步没成"）。
type NotMigratedError struct {
	// Module 是还没迁的模块（点名字符串，用户可见）。
	Module string
	// PyName 是参考实现里那一步会抛的异常类名（金标逐字对账）。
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

// PythonExcName 让 `excText` 拿到与参考实现一致的类名。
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

// exploreReadRepeat 是同一条只读命令**计入推进**的最多次数（v0.56.196）。
//
// 为什么是 2 而不是 1：第一次跑是取证，第二次跑通常是为了“刚才没看清 / 输出被截断”
// 再看一遍 —— 这也是真取证。第三次起就是原地打转了。
const exploreReadRepeat = 2

// noteReadOnlyCommand 记一次只读 `exec_command` 并回答“这条命令算不算本次推进”。
//
// 判据是**命令内容去重**（见 `exploreReadSeen`）：同一 argv 前 `exploreReadRepeat` 次算推进。
// 命令归一化与 `internal/tools.ExecCommand` 的取参口径一致（`argv` 优先，退 `command` 串），
// 但对齐粒度只到“这串字一样不一样”—— 够用，且不需要那一层的平台归一化（`PlanCommand`
// 会把 `cmd /c foo` 改写成别的形状，拿它当键反而会让同一件事被算成两件）。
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

// readOnlyCommandKey 把一次 `exec_command` 的参数折成去重键（取不到 → `""`）。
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

// trimSpace 复刻 `str.strip()`（Python 的 strip 去的是 Unicode 空白）。
func trimSpace(text string) string {
	return strings.TrimSpace(text)
}

// evidenceToolNames 是"成功调用即视为取到新证据"的只读工具（v0.56.108 P0-④）。
//
// 判定口径：**这个工具成功返回，意味着模型拿到了它上一轮没有的信息**。
// 因此刻意**不含** `exec_command`（它既能读也能写，且历史金标拿它当"空转"样本）、
// 也不含 `env_info`（回的是接入时的环境快照，同一会话里反复调永远是同一份内容 ——
// 那正是 `stall` 护栏要抓的空转）。`verify_probe` 有它自己的判定（必须 ok 且算 verify），
// 不在这里重复。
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
