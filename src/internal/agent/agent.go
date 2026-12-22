package agent

import (
	"errors"
	"strings"

	"deployfix/src/internal/config"
	"deployfix/src/internal/llm"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
)

// Agent 主循环：状态机约束下的 ReAct（`core/agent.py` 1068 行）。
//
// 控制工具（由本层拦截，**不走注册中心**）：
//
//	submit_plan(steps)   DIAGNOSE→PLAN→APPROVE（用户批准计划）
//	mark_done(summary)   →VERIFY（先跑 verify_probe）→SUCCESS
//	mark_stuck(reason)   →ESCALATE
//
// 其余工具调用一律经注册中心执行（审批在工具内部完成）。
//
// **每轮顺序**（`prompt.md` §3.11，Go 里保持同一顺序）：
// 取消检查 → 收口段心跳 → 预算闸门 → 状态重钉 DIAGNOSE → 上下文压缩 → LLM 调用 →
// usage 事件 → 追加 assistant 消息 → 分发 tool_calls → 探索护栏 → 写偏航警示 →
// 停滞护栏 → 预算闸门（二次）。
//
// **数值即契约**：护栏/预算/压缩的每一个阈值都来自 `[agent]` 配置段（默认值见
// `config/default_config.toml`），改一位就改用户可感知行为 —— 金标 `constants`
// 与各场景用例逐格钉住。

// defaultMaxIterations 是 `[agent].max_iterations` **缺席**时的兜底。
//
// 它必须等于 `config.Defaults()` 里那一格（`default_config.toml` 的 30）—— 2026-10-23 之前
// 这里写的是 8，而配置默认值是 30：走"没有默认值的配置表"（单测 / 验收 / 老调用方自己拼的表）
// 建出来的 Agent 只有 8 轮，生产装配建出来的有 30 轮，**同一句话两种行为**。
// 两处相等由 `defaults_internal_test.go` 钉住（改配置默认值忘了改这里 ⇒ 红）。
const defaultMaxIterations = 30

// Options 是建 Agent 时的两个可选覆盖（其余全走 `ctx.Config`）。
type Options struct {
	// StreamLLM `stream_llm`：显式参数优先，其次 `[agent].stream_llm`，默认 false。
	StreamLLM *bool
	// SystemPrompt 覆盖系统提示词（默认按 `mission` 选 V1 / UP）。
	SystemPrompt string
}

// Report 复刻 `AgentReport`（终局结论 + 用量 + 轨迹摘要）。
type Report struct {
	SessionID  string
	FinalState State
	Summary    string
	Iterations int
	ToolCalls  []string
	Usage      *pyjson.Object
	Transcript []any
	// Undelivered v0.56.99（P0-②）：终局时**从未进过用户眼前**的交付单元
	// （`undeliveredUnits()` 的原样快照；空 = 交付对账没话说）。
	//
	// ⚠ **刻意不进 `Object()`**：那一格喂的是金标 `run` 用例的 `result`（五个键，
	// 逐字节冻结）—— 多一个键就打穿金标。它的消费方是 web 侧
	// （`web::terminalIncomplete`），用来判"本次交付算不算完成"。
	Undelivered []string
}

// Object 把报告折成保序对象（金标 `run` 用例的 `result` 就是它）。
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

	maxIterations   int
	toolOutputChars int

	stallWarn    int
	stallStop    int
	stallHistory []string
	stallWarned  bool

	exploreWarn   int
	exploreStop   int
	exploreStreak int
	exploreWarned bool

	writeWarn   int
	writeStreak int
	writeWarned bool
	turnKind    string

	fixAttemptLimit    int
	fixAttempts        int
	fixAttemptHasWrite bool
	fixAttemptWarned   bool

	budgetLimit        int
	budgetWarn         float64
	budgetAsk          float64
	closureReserve     float64
	continuationRounds int
	maxContinuations   int
	continuationsUsed  int

	locatedRootCause bool
	locatedBy        string
	forcedClose      bool
	budgetWarned     bool
	budgetAsked      bool
	iterationNow     int

	verdictEnabled bool
	toolCallCount  int

	// approvedPlan 是**已获批**那份计划的步骤原文（v0.56.76）。
	//
	// 为什么要留住它：交付对账要看"**用户批过的范围里到底有没有提到**某个探测到的交付单元"
	// —— 这是个纯字符串事实（计划里出现了那个标签/地址 ⇒ 用户看见过并批了），
	// 不是让模型自己判"做完没有"。`onSubmitPlan` 的局部变量出了函数就没了，所以在此留一份。
	// 没有它 ⇒ 交付对账退化成"探测到就算没做"（会把用户明确排除掉的单元也报成未完成）。
	approvedPlan []string

	// gotApprovedPlan 记"本会话到底**批过**计划没有"（v0.56.106）。
	//
	// 与 `len(approvedPlan) > 0` 的差别只在语义上、但决定一句用户可见的文案：
	// 没批过计划的会话里，终局摘要不许说"详见计划里的「本次交付范围」"—— 那是空指向
	// （真机 `s492ac7e53a`：49 条事件里一条 `submit_plan` 都没有，用户点过去什么都没有）。
	// 与 `web/live.go::hasApprovedPlan` 同义、同赋值条件（驳回 / 空计划都不算）。
	gotApprovedPlan bool

	// serviceGapRefused 记"已经因为**外部服务交付面没到齐**拒过一次 mark_done"（v0.56.103 / P2-⑥）。
	//
	// 两级护栏，与 `fixAttemptWarned` 同族：第一次拒（推一条带缺口清单的消息让它接着干），
	// 第二次仍带缺口 ⇒ 转人工。为什么不一次就转人工：用户的意图是"给我配上"，
	// 直接转人工只是把"没配 MySQL"翻译成"请人工处理"，用户仍要再开一轮。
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

// New 建一个 Agent（逐项 `Require()`：缺一个注入点当场 panic 点名）。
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

	// 缺这一格时的兜底取自 **config 的默认值**（`default_config.toml` 的 30），不再自己写
	// 一个数（以前这里是 8，与 `config.Defaults()` 的 30 分叉 —— 走"没有默认值的配置表"
	// 建出来的 Agent 只有 8 轮，走生产装配的有 30 轮，同一句话两种行为）。
	// 两处相等由 `defaults_internal_test.go` 钉住：改了配置默认值而不改这里会红。
	maxIterations := cfgInt(agentCfg, "max_iterations", defaultMaxIterations)
	// 部署托底（bringup）合法工作量远大于排障（建集群/apply/等待/滚动迭代）：
	// 预算下限 90 次工具调用，防"大项目 30 轮打不通"。
	if bringup && maxIterations < 90 {
		maxIterations = 90
	}

	// `<= 0` 而不是 `== 0`：这一格的值直接进 `pytext.TruncateRunes(output, n)`，
	// 而负数在那里是"不截"（2026-11-03 收敛后不会 panic，但会把**整段**工具输出塞进上下文，
	// 预算当场爆掉）。配置写错时按"没配"处理，比按字面执行安全。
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
		deps:               deps,
		ctx:                ctx,
		streamLLM:          stream,
		systemPrompt:       systemPrompt,
		maxIterations:      maxIterations,
		toolOutputChars:    toolOutputChars,
		stallWarn:          cfgInt(agentCfg, "stall_warn_rounds", 3),
		stallStop:          cfgInt(agentCfg, "stall_stop_rounds", 6),
		exploreWarn:        cfgInt(agentCfg, "explore_warn_rounds", 6),
		exploreStop:        cfgInt(agentCfg, "explore_stop_rounds", 10),
		writeWarn:          cfgInt(agentCfg, "write_warn_rounds", 6),
		fixAttemptLimit:    cfgInt(agentCfg, "fix_attempts_limit", 3),
		budgetLimit:        pyIntOr(cfgValue(agentCfg, "budget_tokens", 0), 0),
		budgetWarn:         cfgFloatOr(agentCfg, "budget_warn_pct", 60),
		budgetAsk:          cfgFloatOr(agentCfg, "budget_ask_pct", 85),
		closureReserve:     cfgFloatOr(agentCfg, "closure_reserve_pct", 20),
		continuationRounds: cfgIntOr(agentCfg, "continuation_rounds", 30),
		maxContinuations:   cfgIntOr(agentCfg, "max_continuations", 3),
		verdictEnabled:     cfgBool(agentCfg, "verdict_on_escalate", true),
		usage:              map[string]int{"prompt_tokens": 0, "completion_tokens": 0},
	}
	if a.continuationRounds < 0 {
		a.continuationRounds = 0
	}
	if a.maxContinuations < 0 {
		a.maxContinuations = 0
	}

	// 成本二期：压缩触发分任务默认 —— 部署托底更激进（40k 字符 / 保留 8 条）；
	// 用户显式配置（≠默认模板值）优先。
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

	// 护栏/预算一致性（协同死角修复）：护栏阈值必须 ≤ 预算 —— 否则"预算先到，
	// 护栏整体失效"（如 max_iterations=5 + explore_stop=10 时探索护栏永不触发）。
	// 相等时护栏仍先于底部预算检查触发（循环时序保证），故钳制到预算即恢复有效。
	//
	// v0.56.110（架构审查 P0-④）：**三条 warn 阈值也一起钳**。改前只钳 stop，
	// 于是配 `max_iterations=5` 时 `explore_stop` 被钳到 5、`explore_warn` 仍 6 ⇒
	// 告警永远发不出来就被终止（而告警的全部作用就是"在被终止前提醒模型收敛"）。
	a.clampGuards()

	// v0.56.109（架构审查 §2.2）：起点从 DIAGNOSE 改成 INTAKE —— `Run` 一进门就补记
	// INTAKE → FINGERPRINT → DIAGNOSE（见 `Run` 里那段注释）。原来直接以 DIAGNOSE 起步，
	// 于是 INTAKE / FINGERPRINT 两态在整个生命周期里**一次都不会出现**。
	a.flow = NewStateFlow(StateIntake, deps.Store, deps.Emit)
	return a
}

// clampGuards 把"护栏 / 预算"阈值钳到同一条预算里（v0.56.110，架构审查 P0-④）。
//
// 两条不变式（顺序有讲究 —— 先钳 stop 到预算，再把 warn 钳到 stop）：
//
//	① stop ≤ max_iterations：预算先到、护栏整体失效是协同死角；
//	② warn ≤ 对应的 stop  ：告警必须发生在终止**之前**，否则它永远发不出来。
//
// **只降不升**：配置一个更小的 warn（或 0 = 关掉）是一件有意义的事，
// 这里不许把它抬回去；默认配置下（30 / 3 / 6 / 6 / 10）一次都不会触发。
//
// ⚠ `writeWarn` **不参与**这条钳制（有意）：它没有对应的 `stop`（写偏航只提示不终止），
// 所以"告警排在终止之后"这个病灶它根本没有；而把它钳到一个小预算（如 2）会让**第二轮
// 写操作**就弹一条"你连续写了好几轮"的提醒 —— 那是噪音，不是收敛提示。历史教训同族：
// 告警的意义是"在被终止前提醒"，不是"越早越好"。
func (a *Agent) clampGuards() {
	if a.stallStop > a.maxIterations {
		a.stallStop = a.maxIterations
	}
	if a.exploreStop > a.maxIterations {
		a.exploreStop = a.maxIterations
	}
	if a.stallWarn > a.stallStop {
		a.stallWarn = a.stallStop
	}
	if a.exploreWarn > a.exploreStop {
		a.exploreWarn = a.exploreStop
	}
}

// ── 主入口 ─────────────────────────────────────────────────────────────────

// Run 复刻 `Agent.run()`：返回终局报告。
//
// **进门第一步是闸门**：两道闸门（LLM 出网 / 写会话目录）有一道关着 → 如实回
// `GatesClosedError`（点名环境变量），**一个字节都不写、一次出网都不发**，
// 也**不返回**参考实现里"LLM 网关连续失败 / 预算耗尽"那个形状（那是"试过了但失败"）。
func (a *Agent) Run(sessionID string) (Report, error) {
	if err := a.deps.requireGates("Agent 会话", EnvAllowNetwork, EnvAllowWrite); err != nil {
		return Report{}, err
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

	// v0.56.109（架构审查 §2.2）：**让 INTAKE / FINGERPRINT 真的有入口**。
	//
	// 审查发现 11 态里有 3 个（INTAKE / FINGERPRINT / OBSERVE）在全仓库**一次 `.Go` 都
	// 没有**，于是时间线永远从 DIAGNOSE 开始 —— 用户看不到"接入中 → 采集指纹 → 诊断中"
	// 这三步，状态机也就只剩一个状态名在闪。
	//
	// 这里补前两个（都是**已经发生过的事**的补记，不改变任何决策）：
	//   ① INTAKE      会话行已落库、`session_created` 已发（= 接入完成）；
	//   ② FINGERPRINT 首条上下文消息里带着 `env` 指纹（= 指纹已采集）。
	// 初始态因此从 DIAGNOSE 改成 INTAKE（`NewStateFlow(StateIntake, ...)`）。
	//
	// **OBSERVE 仍然没有入口，这是有意的**：它是"执行后观察"的中间态，而本产品的观察
	// 是**模型自己调工具**做的（`verify_probe` / `logs_fetch` / `service_events`），
	// 没有一段"引擎在观察"的代码可以挂进去。硬造一个入口只会让时间线说谎。
	a.flow.Go(StateFingerprint, sessionID, nil)

	messages := []any{
		msg("system", a.systemPrompt),
	}
	contextMsg, err := llm.BuildContextMessage(a.contextObject())
	if err != nil {
		return Report{}, err
	}
	messages = append(messages, contextMsg)
	// 指纹已进上下文 ⇒ 补记 FINGERPRINT → DIAGNOSE（第一次真正的诊断从这里开始）。
	a.flow.Go(StateDiagnose, sessionID, nil)

	report := Report{SessionID: sessionID, FinalState: StateEscalate}
	noToolTurns := 0
	iteration := 0

	for {
		if a.cancelled() {
			return *a.escalate(&report, &messages,
				"会话已被用户取消；如需继续请 resume 或新建会话。", true), nil
		}

		// v0.56.60（第 2 条）：会话进行中用户在**同一个会话**里追加了仓库/要求 —— 抽干一次，
		// 当作用户消息接到对话末尾，下一轮模型就能看见。
		// **nil = 没这条通道**（CLI / 金标 / 单测 ⇒ 一次调用都没有）⇒ 老行为逐字不变。
		// 这里**不发新事件**（事件种类表是前后端两面对账的契约，不为一句话去加一格）——
		// 「我补了一句」这条气泡由发起的那个界面自己画（`POST …/attach` 的响应里带着回显文案）。
		if a.ctx.ExtraMessages != nil {
			for _, extra := range a.ctx.ExtraMessages() {
				if strings.TrimSpace(extra) == "" {
					continue
				}
				messages = append(messages, msg("user", extra))
			}
		}

		a.iterationNow = iteration
		// v0.56.42：收口段每轮发一次"在做什么"—— 收口段正是重活最密集的地方，
		// 用户最需要看到"它在动"（以前这里只有一屏不动，看着就是卡死）。
		if a.guardsSuspended() {
			progress := pyjson.NewObjectFrom(
				pyjson.F("stage", "closure"),
				pyjson.F("iteration", iteration),
				pyjson.F("max_iterations", a.maxIterations),
				pyjson.F("located_by", a.locatedBy),
				pyjson.F("message", "收口段 · 第 "+itoa(iteration)+" 轮（上限 "+
					itoa(a.maxIterations)+"）"),
			)
			appendFields(progress, a.BudgetState())
			a.deps.Emit("stage_progress", progress)
		}
		if stop := a.budgetGate(&report, &messages, iteration); stop != nil {
			return *stop, nil
		}

		// v0.56.125（架构审查 R3）：这里**不再**每轮把状态压回 DIAGNOSE。
		//
		// 旧写法（迁移以来一直在）是：
		//     if a.flow.State != StateApprove && a.flow.State != StateExecute {
		//         a.flow.Go(StateDiagnose, sessionID, &iter)
		//     }
		// 后果是 PLAN / VERIFY 从来活不过一轮 —— 时间线永远弹回 DIAGNOSE，存进
		// sessions.state 的那一格也就只有 DIAGNOSE；11 态里 PLAN / APPROVE / OBSERVE /
		// VERIFY 实际上从没在时间线上「停住」过。
		//
		// 当初会这么写是因为：写操作要落到 EXECUTE，而**冻结的**转移表里 PLAN / VERIFY /
		// OBSERVE 都没有 →EXECUTE 的边（只有 DIAGNOSE / APPROVE 有）。现在改成**在真正
		// 要写之前搭桥**（`actions.go::enterExecute`：先回 DIAGNOSE 再进 EXECUTE，两步都是
		// 合法边），而不是提前每轮把状态抹平。这样「没发生转移」就真的不发事件，
		// 时间线才显示得出模型还停在 PLAN / VERIFY。
		messages = a.MaybeCompress(messages, iteration)
		// v0.56.106：**发送前的最后一次协议自检**（治的是"一处顺序写错 = 整个会话永久卡死"）。
		// 真机事故 `s492ac7e53a`：`assistant(tool_calls)` 后面被插了一条 user 提醒，DeepSeek 回
		// HTTP 400，而下面的重试分支只睡眠重发、消息数组一字不改 ⇒ 连发 4 次全 400、转人工。
		// 顺序已经改对了（`actions.go::onToolCall`），这一格是兜底：任何未来的注入点再写错，
		// 也只会让这一轮"修好再发 + 告警"，而不是把会话打死。
		if fixed, note, changed := RepairToolPairing(messages); changed {
			messages = fixed
			a.deps.Emit("state_warning", pyjson.NewObjectFrom(pyjson.F("message", note)))
		}

		result, chatErr := a.chat(messages)
		if chatErr != nil {
			// v0.56.109（架构审查 P0-①）：取消不是"LLM 故障"，不该记一次失败再退避重试。
			// 网关已经在途请求上掐掉之后回这一条，主循环立刻走取消出口。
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
				// v0.56.109（P0-①）：这一段等待原来是裸 Sleep，最长 80 秒不查取消
				// （4 次重试的退避合计 150 秒）。现在让生产装配的 Clock 分片等待，
				// 等待期间用户点停止即立刻返回；假时钟不设 SleepUnless ⇒ 金标照旧只记
				// 一次 `sleep`，调用形状逐字节不变。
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
		// v0.56.17（用户要的"实时消耗的 token 卡片"）：每轮 LLM 调用后发一次用量快照。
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
		// v0.56.106：记下本轮开始前的长度 —— 分发完要把本回合追加的消息做一次稳定分区
		// （见循环后的 `orderToolResultsFirst`）。真机事故 `s492ac7e53a` 同族：
		// 一条 assistant 带多个 tool_calls 时，中间某个处理器插一条 `user` 提醒，
		// 后面的 tool 响应就排到 user 之后 ⇒ DeepSeek 回 HTTP 400。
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
				// mark_done 也是 1 次工具调用（原漏计 → 预算口径不一致）。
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
				// v0.56.190：**部署过程中问用户一句话**（用户第 2 条）。
				//
				// 它是**阻塞**的：`onAskUser` 推一张卡并等用户真答完（或超时/取消），
				// 然后把答案写成一条 user 消息回到模型手上。所以这里它算 1 次工具调用、
				// 算"有推进"（它拿到了本地机器上没有的信息），但**不算** write/verify 那两类
				// 阶段转换 —— 与 submit_plan 同一档（`turnKind = "control"`）。
				a.turnProgress = true
				a.turnKind = "control"
				iteration = a.onAskUser(call, &messages, iteration)
			default:
				iteration = a.onToolCall(call, &messages, iteration, &report)
			}
		}
		// v0.56.106：本回合追加的消息里，把 `tool` 响应整体提到 `user` 注入之前
		// （两者各自内部**保序**，只做一次稳定分区）。为什么在**循环层**修而不是逐个
		// 处理器修：一个 turn 里可能有多个 tool_calls，任何一个处理器插一条 `user`
		// 提醒，排在它后面的 tool 响应就变成 `assistant(tool_calls) → user → tool`
		// —— 协议要求 tool 响应紧跟 assistant，DeepSeek 直接回 HTTP 400。
		messages = orderToolResultsFirst(messages, turnBase)

		// ── 探索护栏：连续多轮"无推进"＝探索空转 ──
		// 注：max_iterations 按"工具调用数"计费，护栏必须先于上限检查。
		// v0.47.0：进入收口段后**只警告不终止** —— 真机教训：稳扎稳打的取证被判空转、
		// 以及在收敛瞬间被砍掉修复。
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
				"连续 "+itoa(exploreN)+" 轮探索未推进，已提醒模型收敛")))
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

		// ── 无进展护栏：连续"相同工具 + 相同证据"＝空转 ──
		// 收口段阈值翻倍（允许"改→验证→再改"的往复），但**绝不失效**。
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

		// 预算闸门（轮次续期 / token 阈值 / 强制收口）—— 每轮结束再判一次。
		a.iterationNow = iteration
		if stop := a.budgetGate(&report, &messages, iteration); stop != nil {
			return *stop, nil
		}
	}
}

// ── 首条上下文消息 ─────────────────────────────────────────────────────────

// contextObject 复刻 `run()` 里那个 context 字典（**键序 = 求值序 = 契约序**）。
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
	// 待交付的外部服务（v0.56.103，P0-①）：与 `components` / `siblings` 同一套口径 ——
	// **空就是空数组**，于是老会话与全部既有金标的首条用户消息逐字节不变。
	required := make([]any, 0, len(a.ctx.RequiredServices))
	required = append(required, a.ctx.RequiredServices...)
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
		pyjson.F("env", a.ctx.envObject()),
		// ⚠ v0.56.110（架构审查 P1-⑤）：这里**曾经**有一格 `pyjson.F("evidence", []any{})`。
		//
		// 它对应 `llm/prompts.go` 的「# 最近观察到的错误证据」整段渲染，但**永远是空数组**：
		// `contextObject` 只在 `Run` 进门时被调用**一次**（`BuildContextMessage` 也只在那里调），
		// 那一刻本会话还一次工具调用都没发生 ⇒ 把 `a.firstFailureOutput` 接进来也仍是空串。
		// 审计里的建议（"只差没接"）在时序上不成立 —— 接了只会得到同一份空数组。
		//
		// 所以这一格删掉，而不是留一个"看起来有证据通道"的假接口：会话中途观察到的错误
		// 证据走的是既有三条真通道（工具结果原文 / `MaybeCompress` 的 digest /
		// `verdictSummary` 的事实清单）。`llm.BuildContextMessage` 的渲染分支保留
		// （它是被 `llm` 域金标直接喂数据冻住的通用渲染器，将来真有前置证据的调用方可以传）。
	)
}

// ── LLM 调用 ───────────────────────────────────────────────────────────────

// chat 复刻 `_chat`：流式开启时逐段发 `llm_delta`（Web 打字机效果）。
//
// 网关不接受流式参数时（`ErrStreamUnsupported`）自动退回普通调用并**关闭流式**，
// 保证既有行为与第三方 gateway 兼容。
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

// assistantMsg 复刻 `_assistant_msg`（键序：role / content / tool_calls）。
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

// toolResultMsg 复刻 `_tool_result_msg`（内容按 `tool_output_chars` 截断）。
func (a *Agent) toolResultMsg(call llm.ToolCall, output string) *pyjson.Object {
	return pyjson.NewObjectFrom(
		pyjson.F("role", "tool"),
		pyjson.F("tool_call_id", call.ID),
		pyjson.F("content", pytext.TruncateRunes(output, a.toolOutputChars)),
	)
}

// contentValue 复刻 `result.content`（None 保持 null，不折成空串）。
func contentValue(content *string) any {
	if content == nil {
		return nil
	}
	return *content
}

// ── 停滞护栏 ───────────────────────────────────────────────────────────────

// recordAndMeasureStall 复刻 `_record_and_measure_stall`：
// 签名 = （状态 + 排序后的工具名集合 + 最后一条工具输出的末 300 字符）；
// 返回"连续相同轮数"。历史窗口 12 条（deque maxlen=12）。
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

// logTurn 复刻 `_log_turn`：`transcript.jsonl` 追加，每条带 `ts`（UTC ISO）+
// `t_ms`（距会话开始的毫秒）—— 用户报「卡住半天不动」时，没有时间信息就无法复盘。
//
// 参考实现**只吞 `OSError`**（落盘失败不打断会话）；Go 侧把 FS 的错误同样咽掉
// （生产 FS 在写闸门关着时回错，而 `Run` 已经在进门第一步拦住了那一种情形）。
func (a *Agent) logTurn(record *pyjson.Object) {
	// v0.56.116：**尽力而为的旁路**不许把会话带走 —— 没装时钟 / 没装 FS 的单测装配
	// （它们只调 `onMarkDone` 这类局部函数，不带整台虚拟机）原先会在这一行空指针崩掉。
	// 参考实现那边同样是"落盘失败不打断会话"，这里把"没得落"也算进同一档。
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

// sleepUnlessCancelled 等 `seconds` 秒，但期间一旦被取消就立刻返回 false
// （v0.56.109，架构审查 P0-①）。
//
// 生产装配的 `Clock.SleepUnless` 按 200ms 分片轮询；假时钟（金标/验收）不设这个字段 ⇒
// 退化成一次 `Clock.Sleep(seconds)`，记录的 `sleep` 调用与改动前逐字节相同 —— 这就是
// 为什么这个能力挂在**新字段**上而不是改 `Sleep` 的语义（后者会让 4 条重试用例全红）。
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
