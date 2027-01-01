package agent

import (
	"errors"
	"strings"

	"deployfix/src/internal/config"
	"deployfix/src/internal/llm"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
)

// Options 是建 Agent 时的两个可选覆盖（其余全走 `ctx.Config`）。
type Options struct {
	// StreamLLM `stream_llm`：显式参数优先，其次 `[agent].stream_llm`，默认 false。
	StreamLLM *bool
	// SystemPrompt 覆盖系统提示词（默认按 `mission` 选 V1 / UP）。
	SystemPrompt string
}

type Report struct {
	SessionID   string
	FinalState  State
	Summary     string
	Iterations  int
	ToolCalls   []string
	Usage       *pyjson.Object
	Transcript  []any
	Undelivered []string
}

func (r Report) Object() *pyjson.Object {
	toolCalls := make([]any, 0, len(r.ToolCalls))
	for _, item := range r.ToolCalls {
		toolCalls = append(toolCalls, item)
	}
	transcript := make([]any, 0, len(r.Transcript))
	transcript = append(transcript, r.Transcript...)
	usage := r.Usage
	if usage == nil {
		usage = pyjson.NewObjectFrom()
	}
	return pyjson.NewObjectFrom(
		pyjson.F("session_id", r.SessionID),
		pyjson.F("final_state", string(r.FinalState)),
		pyjson.F("summary", r.Summary),
		pyjson.F("iterations", r.Iterations),
		pyjson.F("tool_calls", toolCalls),
		pyjson.F("usage", usage),
		pyjson.F("transcript", transcript),
	)
}

// Agent 是会话执行器。
type Agent struct {
	deps Deps
	ctx  *Context

	streamLLM    bool
	systemPrompt string
	flow         *StateFlow

	toolOutputChars int

	stallWarn    int
	stallStop    int
	stallHistory []string
	stallWarned  bool

	exploreWarn   int
	exploreStop   int
	exploreStreak int
	exploreWarned bool

	exploreReadSeen map[string]int

	writeWarn   int
	writeStreak int
	writeWarned bool
	turnKind    string

	fixAttemptLimit    int
	fixAttempts        int
	fixAttemptHasWrite bool
	fixAttemptWarned   bool

	budgetLimit    int
	budgetWarn     float64
	budgetAsk      float64
	closureReserve float64

	locatedRootCause bool
	locatedBy        string
	forcedClose      bool
	budgetWarned     bool
	budgetAsked      bool
	iterationNow     int

	verdictEnabled bool
	toolCallCount  int

	approvedPlan []string

	gotApprovedPlan bool

	serviceGapRefused bool

	maxContextChars   int
	contextKeep       int
	compressed        bool
	lastCompressTotal int

	firstFailureOutput string
	llmFailures        int
	usage              map[string]int
	startedAt          float64

	turnProgress bool
}

func New(deps Deps, ctx *Context, opts Options) *Agent {
	deps.Require()
	if ctx == nil {
		panic("agent: Context 不能为空（会话上下文是这一层唯一的输入面）")
	}
	agentCfg := configSection(ctx.Config)

	stream := false
	if opts.StreamLLM != nil {
		stream = *opts.StreamLLM
	} else {
		stream = cfgBool(agentCfg, "stream_llm", false)
	}

	bringup := ctx.Mission == "bringup"
	systemPrompt := opts.SystemPrompt
	if systemPrompt == "" {
		if bringup {
			systemPrompt = llm.SystemPromptUp()
		} else {
			systemPrompt = llm.SystemPromptV1()
		}
	}

	cfgChars := cfgInt(agentCfg, "tool_output_chars", 0)
	toolOutputChars := cfgChars
	if toolOutputChars <= 0 {
		if bringup {
			toolOutputChars = 4000
		} else {
			toolOutputChars = 12000
		}
	}
	ctx.ToolOutputChars = toolOutputChars

	a := &Agent{
		deps:            deps,
		ctx:             ctx,
		streamLLM:       stream,
		systemPrompt:    systemPrompt,
		toolOutputChars: toolOutputChars,
		stallWarn:       cfgInt(agentCfg, "stall_warn_rounds", 3),
		stallStop:       cfgInt(agentCfg, "stall_stop_rounds", 6),
		exploreWarn:     cfgInt(agentCfg, "explore_warn_rounds", 6),
		exploreStop:     cfgInt(agentCfg, "explore_stop_rounds", 10),
		writeWarn:       cfgInt(agentCfg, "write_warn_rounds", 6),
		fixAttemptLimit: cfgInt(agentCfg, "fix_attempts_limit", 3),
		budgetLimit:     pyIntOr(cfgValue(agentCfg, "budget_tokens", 0), 0),
		budgetWarn:      cfgFloatOr(agentCfg, "budget_warn_pct", 60),
		budgetAsk:       cfgFloatOr(agentCfg, "budget_ask_pct", 85),
		closureReserve:  cfgFloatOr(agentCfg, "closure_reserve_pct", 20),
		verdictEnabled:  cfgBool(agentCfg, "verdict_on_escalate", true),
		usage:           map[string]int{"prompt_tokens": 0, "completion_tokens": 0},
		exploreReadSeen: map[string]int{},
	}
	defaultsSection, _ := config.Defaults()["agent"].(map[string]any)
	dfMax := cfgInt(defaultsSection, "max_context_chars", 80000)
	dfKeep := cfgInt(defaultsSection, "context_keep_messages", 12)
	rawMax := cfgInt(agentCfg, "max_context_chars", dfMax)
	rawKeep := cfgInt(agentCfg, "context_keep_messages", dfKeep)
	if rawMax != dfMax {
		a.maxContextChars = rawMax
	} else if bringup {
		a.maxContextChars = 40000
	} else {
		a.maxContextChars = dfMax
	}
	if rawKeep != dfKeep {
		a.contextKeep = rawKeep
	} else if bringup {
		a.contextKeep = 8
	} else {
		a.contextKeep = dfKeep
	}

	// 告警必须发生在终止之前；轮次/续期上限已移除，不再参与阈值钳制。
	a.clampGuards()

	a.flow = NewStateFlow(StateIntake, deps.Store, deps.Emit)
	return a
}

// clampGuards 只保证 warn ≤ 对应的 stop：告警必须在终止之前。
// `writeWarn` 没有对应的 `stop`（写偏航只提示不终止），不参与钳制。
func (a *Agent) clampGuards() {
	if a.stallWarn > a.stallStop {
		a.stallWarn = a.stallStop
	}
	if a.exploreWarn > a.exploreStop {
		a.exploreWarn = a.exploreStop
	}
}

// ── 主入口 ─────────────────────────────────────────────────────────────────

func (a *Agent) Run(sessionID string) (Report, error) {
	if err := a.deps.requireGates("Agent 会话", EnvAllowNetwork, EnvAllowWrite); err != nil {
		return Report{}, err
	}
	if closer, ok := a.deps.Store.(interface{ Close() error }); ok {
		defer func() { _ = closer.Close() }()
	}
	if sessionID == "" {
		sessionID = "s" + pytext.TruncateRunes(a.deps.UUID(), 10)
	}
	a.ctx.SessionID = sessionID // 供工具审计落库

	a.logTurn(pyjson.NewObjectFrom(
		pyjson.F("kind", "run_start"),
		pyjson.F("session_id", sessionID),
		pyjson.F("project", a.ctx.Project.Root),
	))
	a.deps.Store.Create(sessionID, a.ctx.Project.Root,
		a.ctx.Project.DeployMethod, pyjson.NewObjectFrom(
			pyjson.F("stack", a.ctx.Project.Stack),
			pyjson.F("env", a.ctx.envObject()),
		))
	a.deps.EmitCtx("session_created", pyjson.NewObjectFrom(pyjson.F("session_id", sessionID)))

	a.flow.Go(StateFingerprint, sessionID, nil)

	messages := []any{
		msg("system", a.systemPrompt),
	}
	contextMsg, err := llm.BuildContextMessage(a.contextObject())
	if err != nil {
		return Report{}, err
	}
	messages = append(messages, contextMsg)
	a.flow.Go(StateDiagnose, sessionID, nil)

	report := Report{SessionID: sessionID, FinalState: StateEscalate}
	noToolTurns := 0
	iteration := 0

	for {
		if a.cancelled() {
			return *a.escalate(&report, &messages,
				"会话已被用户取消；如需继续请 resume 或新建会话。", true), nil
		}

		if a.ctx.ExtraMessages != nil {
			for _, extra := range a.ctx.ExtraMessages() {
				if strings.TrimSpace(extra) == "" {
					continue
				}
				messages = append(messages, msg("user", extra))
			}
		}

		a.iterationNow = iteration
		if a.guardsSuspended() {
			progress := pyjson.NewObjectFrom(
				pyjson.F("stage", "closure"),
				pyjson.F("iteration", iteration),
				pyjson.F("located_by", a.locatedBy),
				pyjson.F("message", "收口段 · 第 "+itoa(iteration)+" 轮"),
			)
			appendFields(progress, a.BudgetState())
			a.deps.Emit("stage_progress", progress)
		}
		if stop := a.budgetGate(&report, &messages, iteration); stop != nil {
			return *stop, nil
		}

		messages = a.MaybeCompress(messages, iteration)
		if fixed, note, changed := RepairToolPairing(messages); changed {
			messages = fixed
			a.deps.Emit("state_warning", pyjson.NewObjectFrom(pyjson.F("message", note)))
		}

		result, chatErr := a.chat(messages)
		if chatErr != nil {
			if errors.Is(chatErr, llm.ErrCancelled) || a.cancelled() {
				return *a.escalate(&report, &messages,
					"会话已被用户取消；如需继续请 resume 或新建会话。", true), nil
			}
			// 环境级 LLM 故障：指数退避重试 4 次（10/20/40/80s），仍失败才升级人工。
			if a.llmFailures < 4 {
				a.llmFailures++
				backoff := 5.0 * float64(intPow2(a.llmFailures))
				a.deps.Emit("state_warning", pyjson.NewObjectFrom(pyjson.F("message",
					"LLM 暂时不可用，"+itoa(int(backoff))+"s 后重试（"+itoa(a.llmFailures)+
						"/4）: "+pytext.TruncateRunes(chatErr.Error(), 160))))
				if !a.sleepUnlessCancelled(backoff) {
					return *a.escalate(&report, &messages,
						"会话已被用户取消；如需继续请 resume 或新建会话。", true), nil
				}
				continue
			}
			return *a.escalate(&report, &messages,
				"LLM 网关连续失败: "+pytext.TruncateRunes(chatErr.Error(), 200), false), nil
		}
		a.llmFailures = 0

		lastPrompt := usageInt(result.Usage, "prompt_tokens")
		lastCompletion := usageInt(result.Usage, "completion_tokens")
		a.usage["prompt_tokens"] += lastPrompt
		a.usage["completion_tokens"] += lastCompletion
		usagePayload := pyjson.NewObjectFrom(
			pyjson.F("kind", "usage"),
			pyjson.F("prompt_tokens", a.usage["prompt_tokens"]),
			pyjson.F("completion_tokens", a.usage["completion_tokens"]),
			pyjson.F("last_prompt_tokens", lastPrompt),
			pyjson.F("last_completion_tokens", lastCompletion),
			pyjson.F("provider", result.Provider),
		)
		appendFields(usagePayload, a.BudgetState())
		a.deps.Emit("usage", usagePayload)

		messages = append(messages, a.assistantMsg(result))
		toolCallRecords := []any{}
		for _, call := range result.ToolCalls {
			toolCallRecords = append(toolCallRecords, pyjson.NewObjectFrom(
				pyjson.F("name", call.Name),
				pyjson.F("args", call.ParsedArguments),
			))
		}
		a.logTurn(pyjson.NewObjectFrom(
			pyjson.F("kind", "llm"),
			pyjson.F("provider", result.Provider),
			pyjson.F("content", pytext.TruncateRunes(result.ContentOrEmpty(), 800)),
			pyjson.F("tool_calls", toolCallRecords),
		))
		names := []any{}
		for _, call := range result.ToolCalls {
			names = append(names, call.Name)
		}
		report.Transcript = append(report.Transcript, pyjson.NewObjectFrom(
			pyjson.F("provider", result.Provider),
			pyjson.F("content", contentValue(result.Content)),
			pyjson.F("tool_calls", names),
		))

		if len(result.ToolCalls) == 0 {
			noToolTurns++
			if noToolTurns >= 2 {
				return *a.escalate(&report, &messages,
					"模型连续两轮未调用工具，仅输出文本；已终止循环。", false), nil
			}
			messages = append(messages, msg("user", NUDGE))
			iteration++
			continue
		}

		noToolTurns = 0
		stateBefore := a.flow.State
		a.turnProgress = false
		a.turnKind = ""
		turnBase := len(messages)
		for _, call := range result.ToolCalls {
			switch call.Name {
			case "submit_plan":
				a.turnProgress = true
				a.turnKind = "control"
				iteration = a.onSubmitPlan(call, &messages, iteration)
			case "mark_done":
				a.turnProgress = true
				a.turnKind = "control"
				iteration++
				if final := a.onMarkDone(call, &messages, iteration, &report); final != nil {
					return *final, nil
				}
			case "mark_stuck":
				a.turnProgress = true
				a.turnKind = "control"
				reason := objectStr(call.ParsedArguments, "reason")
				if reason == "" {
					reason = "模型请求人工介入"
				}
				return *a.escalate(&report, &messages,
					withEvidenceGaps(reason, call.ParsedArguments), true), nil
			case "ask_user":
				a.turnProgress = true
				a.turnKind = "control"
				iteration = a.onAskUser(call, &messages, iteration)
			default:
				iteration = a.onToolCall(call, &messages, iteration, &report)
			}
		}
		messages = orderToolResultsFirst(messages, turnBase)

		progressed := a.turnProgress || stateBefore != a.flow.State
		exploreN := a.recordExploration(progressed)
		if exploreN >= a.exploreStop && !a.guardsSuspended() {
			return *a.escalate(&report, &messages,
				"连续 "+itoa(exploreN)+" 轮探索未推进（仅有只读操作，无写操作/验证/计划/升级）——"+
					"已自动转人工；建议 resume 时先给出根因假设再收集证据。", false), nil
		}
		if exploreN >= a.exploreWarn && !a.exploreWarned {
			a.exploreWarned = true
			a.deps.Emit("state_warning", pyjson.NewObjectFrom(pyjson.F("message",
				"正在核对现场证据（已 "+itoa(exploreN)+" 轮），"+
					"接下来我会给出判断和还缺什么")))
			messages = append(messages, msg("user",
				"（系统）检测到连续多轮探索未推进决策（只读操作/无状态变化）。"+
					"请立即收敛：① 基于已有证据给出根因假设；"+
					"② 调用 submit_plan 提交修复计划，或调用 mark_stuck 说明"+
					"缺失证据——不要继续读文件/跑只读命令。"))
		}

		// ── 写偏航提示（护栏 #4，只提示不终止）──
		if progressed {
			if a.turnKind == "write" {
				a.writeStreak++
			} else {
				a.writeStreak = 0 // verify/control/state 都是"阶段转换"，重置计数
			}
		} else {
			a.writeStreak = 0
		}
		if a.writeStreak >= a.writeWarn && !a.writeWarned {
			a.writeWarned = true
			a.deps.Emit("state_warning", pyjson.NewObjectFrom(pyjson.F("message",
				"连续 "+itoa(a.writeStreak)+" 轮写操作未验证，已提醒模型收口")))
			messages = append(messages, msg("user",
				"（系统）你已连续 "+itoa(a.writeStreak)+" 轮执行写操作"+
					"（文件修改/构建/启动）但从未验证或提交计划。"+
					"请收口：① 修复完成则立即 verify_probe + mark_done；"+
					"② 仍在调试则先 submit_plan 说明阶段；"+
					"③ 卡住则 mark_stuck 说明缺失证据。"))
		}

		stallN := a.recordAndMeasureStall(result, messages)
		stallLimit := a.stallStop
		if a.guardsSuspended() {
			stallLimit = a.stallStop * 2
		}
		if stallN >= stallLimit {
			return *a.escalate(&report, &messages,
				"连续 "+itoa(stallN)+" 轮无新进展（相同工具 + 相同证据输出），已自动转人工；"+
					"可 resume 后更换排查方向。", false), nil
		}
		if stallN >= a.stallWarn && !a.stallWarned {
			a.stallWarned = true
			a.deps.Emit("state_warning", pyjson.NewObjectFrom(pyjson.F("message",
				"连续 "+itoa(stallN)+" 轮动作重复（相同工具 + 相同证据），已提醒模型更换策略")))
			messages = append(messages, msg("user",
				"（系统）检测到你近几轮在重复相同动作且未获得新证据。"+
					"请改变策略：换一个新的排查方向收集证据，"+
					"或调用 mark_stuck 说明卡点与缺失证据。"))
		}

		a.iterationNow = iteration
		if stop := a.budgetGate(&report, &messages, iteration); stop != nil {
			return *stop, nil
		}
	}
}

// ── 首条上下文消息 ─────────────────────────────────────────────────────────

func (a *Agent) contextObject() *pyjson.Object {
	project := a.ctx.Project
	composeFile := ""
	if project.ComposeFile != nil {
		composeFile = *project.ComposeFile
	}
	gitURL := ""
	if project.GitURL != nil {
		gitURL = *project.GitURL
	}
	headCommit := ""
	if project.HeadCommit != nil {
		headCommit = *project.HeadCommit
	}
	stacks := make([]any, 0, len(project.Stacks))
	for _, item := range project.Stacks {
		stacks = append(stacks, item)
	}
	health := make([]any, 0, len(project.HealthTargets))
	for _, target := range project.HealthTargets {
		service := "None"
		if target.ComposeService != nil {
			service = *target.ComposeService
		}
		port := "None"
		if target.Port != nil {
			port = itoa(*target.Port)
		}
		health = append(health, service+":"+port)
	}
	var localPort any
	for _, target := range project.HealthTargets {
		if target.ComposeService != nil && *target.ComposeService == "local" {
			if target.Port != nil {
				localPort = *target.Port
			}
			break
		}
	}
	localSteps := make([]any, 0, len(project.LocalSteps))
	for _, item := range project.LocalSteps {
		localSteps = append(localSteps, item)
	}
	depsReady := make([]any, 0, len(a.ctx.DepsReady))
	for _, item := range a.ctx.DepsReady {
		depsReady = append(depsReady, item)
	}
	warnings := make([]any, 0, len(project.Warnings))
	for _, item := range project.Warnings {
		warnings = append(warnings, item)
	}
	components := make([]any, 0, len(a.ctx.Components))
	components = append(components, a.ctx.Components...)
	siblings := make([]any, 0, len(a.ctx.SiblingRepos))
	siblings = append(siblings, a.ctx.SiblingRepos...)
	required := make([]any, 0, len(a.ctx.RequiredServices))
	required = append(required, a.ctx.RequiredServices...)
	serviceUnits := make([]any, 0, len(a.ctx.ServiceUnits))
	serviceUnits = append(serviceUnits, a.ctx.ServiceUnits...)
	return pyjson.NewObjectFrom(
		pyjson.F("project_root", project.Root),
		pyjson.F("deploy_method", project.DeployMethod),
		pyjson.F("compose_file", composeFile),
		pyjson.F("git_url", gitURL),
		pyjson.F("head_commit", headCommit),
		pyjson.F("stacks", stacks),
		pyjson.F("health_targets", health),
		pyjson.F("local_hint", project.LocalHint),
		pyjson.F("local_steps", localSteps),
		pyjson.F("local_port", localPort),
		pyjson.F("deps_ready", depsReady),
		pyjson.F("warnings", warnings),
		pyjson.F("resume_from", a.ctx.ResumeInfo),
		pyjson.F("compose_cmd", a.deps.ComposeHint()),
		pyjson.F("user_requirements", RequirementsBlock(a.ctx.DeployOptions)),
		pyjson.F("deploy_mode", DeployModeBlock(a.ctx.DeployMode, project.DeployMethod)),
		pyjson.F("components", components),
		pyjson.F("sibling_repos", siblings),
		pyjson.F("required_services", required),
		pyjson.F("service_units", serviceUnits),
		pyjson.F("env", a.ctx.envObject()),
	)
}

// ── LLM 调用 ───────────────────────────────────────────────────────────────

func (a *Agent) chat(messages []any) (llm.Result, error) {
	schemas := append(a.deps.Registry.Schemas(), ControlToolSchemas()...)
	if !a.streamLLM {
		return a.deps.Chat(messages, schemas, false, nil)
	}
	a.deps.Emit("llm_start", pyjson.NewObjectFrom())
	result, err := a.deps.Chat(messages, schemas, true, func(text string) {
		a.deps.Emit("llm_delta", pyjson.NewObjectFrom(pyjson.F("text", text)))
	})
	if err == ErrStreamUnsupported {
		a.streamLLM = false
		return a.deps.Chat(messages, schemas, false, nil)
	}
	if err != nil {
		return result, err
	}
	toolCalls := []any{}
	for _, call := range result.ToolCalls {
		toolCalls = append(toolCalls, pyjson.NewObjectFrom(
			pyjson.F("name", call.Name),
			pyjson.F("args", call.ParsedArguments),
		))
	}
	a.deps.Emit("llm_end", pyjson.NewObjectFrom(
		pyjson.F("content", pytext.TruncateRunes(result.ContentOrEmpty(), 4000)),
		pyjson.F("tool_calls", toolCalls),
	))
	return result, nil
}

// ── 消息形状 ───────────────────────────────────────────────────────────────

func (a *Agent) assistantMsg(result llm.Result) *pyjson.Object {
	out := pyjson.NewObjectFrom(
		pyjson.F("role", "assistant"),
		pyjson.F("content", contentValue(result.Content)),
	)
	if len(result.ToolCalls) > 0 {
		calls := make([]any, 0, len(result.ToolCalls))
		for _, call := range result.ToolCalls {
			calls = append(calls, pyjson.NewObjectFrom(
				pyjson.F("id", call.ID),
				pyjson.F("type", "function"),
				pyjson.F("function", pyjson.NewObjectFrom(
					pyjson.F("name", call.Name),
					pyjson.F("arguments", call.Arguments),
				)),
			))
		}
		out.Set("tool_calls", calls)
	}
	return out
}

func (a *Agent) toolResultMsg(call llm.ToolCall, output string) *pyjson.Object {
	return pyjson.NewObjectFrom(
		pyjson.F("role", "tool"),
		pyjson.F("tool_call_id", call.ID),
		pyjson.F("content", pytext.TruncateRunes(output, a.toolOutputChars)),
	)
}

func contentValue(content *string) any {
	if content == nil {
		return nil
	}
	return *content
}

// ── 停滞护栏 ───────────────────────────────────────────────────────────────

func (a *Agent) recordAndMeasureStall(result llm.Result, messages []any) int {
	marker := ""
	for i := len(messages) - 1; i >= 0; i-- {
		if messageRole(messages[i]) == "tool" {
			marker = pytext.TailRunes(messageContent(messages[i]), 300)
			break
		}
	}
	names := make([]string, 0, len(result.ToolCalls))
	for _, call := range result.ToolCalls {
		names = append(names, call.Name)
	}
	sortStrings(names)
	sig := string(a.flow.State) + "\x00" + strings.Join(names, "\x00") + "\x00" + marker
	a.stallHistory = append(a.stallHistory, sig)
	if len(a.stallHistory) > 12 {
		a.stallHistory = a.stallHistory[len(a.stallHistory)-12:]
	}
	count := 1
	for i := len(a.stallHistory) - 2; i >= 0; i-- {
		if a.stallHistory[i] == sig {
			count++
			continue
		}
		break
	}
	return count
}

// ── 轨迹落盘 ───────────────────────────────────────────────────────────────

func (a *Agent) logTurn(record *pyjson.Object) {
	if a.deps.Clock == nil || a.deps.Clock.Monotonic == nil || a.deps.FS == nil {
		return
	}
	now := a.deps.Clock.Monotonic()
	if a.startedAt == 0 {
		a.startedAt = now
	}
	payload := pyjson.NewObjectFrom()
	appendFields(payload, record)
	payload.Set("ts", a.deps.Clock.NowUTCISO())
	payload.Set("t_ms", int((now-a.startedAt)*1000))
	text, err := pyjson.Serialize(payload)
	if err != nil {
		return
	}
	handle, err := a.deps.FS.OpenAppend(a.ctx.SessionDir + "/transcript.jsonl")
	if err != nil {
		return
	}
	defer func() { _ = handle.Close() }()
	_ = handle.Write(text + "\n")
}

// ── 小工具 ─────────────────────────────────────────────────────────────────

func (a *Agent) cancelled() bool {
	return a.ctx.Cancelled != nil && a.ctx.Cancelled()
}

func (a *Agent) sleepUnlessCancelled(seconds float64) bool {
	if a.deps.Clock == nil {
		return true
	}
	if a.deps.Clock.SleepUnless == nil {
		a.deps.Clock.Sleep(seconds)
		return true
	}
	return a.deps.Clock.SleepUnless(seconds, a.cancelled)
}

func intPow2(n int) int {
	out := 1
	for i := 0; i < n; i++ {
		out *= 2
	}
	return out
}

func sortStrings(items []string) {
	for i := 1; i < len(items); i++ {
		for j := i; j > 0 && items[j] < items[j-1]; j-- {
			items[j], items[j-1] = items[j-1], items[j]
		}
	}
}
