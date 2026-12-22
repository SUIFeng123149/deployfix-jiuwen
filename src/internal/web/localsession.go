package web

// 本地（CLI / 远程宿主）会话的装配 —— `diagnose` / `up` / `ask` / `resume` 四条命令缺的那一块。
//
// 参考实现（逐行对位，行号是 `src/deployfix/cli/main.py` @ v0.56.55）：
//
//	| 参考实现 | 干什么 | 本文件的对位 |
//	|---|---|---|
//	| `_run_diagnose:888` | `approver = yes_approver(console) if yes else interactive_approver(console)` | `TerminalPolicy`（Auto=yes 那一档） |
//	| `:912` | `request_budget=(yes_budget(console) if yes else interactive_budget(console))` | 同上（预算那一半） |
//	| `:903-921` | `ctx = ToolContext(...)`（events / io / store / approvals / mission / deploy_options / resume_info） | `run.go::runSessionInner`（**同一份**，本层只把审批/预算换成本地策略） |
//	| `:926-935` | `gateway = LLMGateway(...)` → `Agent(gateway, …).run(session_id=…)` | `RunSession`（`agent.System` 的 `Chat`/`Verdict` 原语） |
//	| `:955` | `render_report(console, report)` | `(*LiveSession).Report()` + `internal/ui.RenderReport` |
//	| `:783-790`（`ask`） | 进门那几行 | **不在这里**（`internal/agent/session.go::AskEntryLines`，第十一批 F1 已迁） |
//
// ── 为什么是"薄一层"而不是"另造一份会话"（用户硬要求：Web 怎么起会话，CLI 就怎么起）──
//
// 本文件**一个新判据都不造**：
//
//   - 「起一条会话」= `NewLiveSession`（`live.go`，第九批 W7）；
//   - 「跑一遍」= `RunSession`（`run.go`，第九批）—— 本层只是把它的装配输入从 `Build`
//     那里**借过来**（`System.RunnerOptions` / `System.AgentDepsFor`，都是 `Build` 已经算好的那一份）；
//   - 「审批 / 预算」= `internal/ui` 的 `interactive_approver` / `yes_approver` /
//     `interactive_budget` / `yes_budget`（判据层，金标域 `ui` 冻结）—— 本层只做**形状适配**；
//   - 「终端渲染」= `internal/ui` 的 `make_renderers` / `render_report`（同上）。
//
// 于是"CLI 与 Web 起的是同一种会话"这件事在**类型上**就是同一个结构体（`SystemOptions`）
// 与同一份 Runner（`RunSession(SessionRunnerOptions)`），不是靠两处人肉对齐。
//
// ── 闸门账（**先数原语、再定闸门数**：§10.4 第 176 / 193 条）────────────────────
//
// 本文件碰机器的原语：**0 条**（不建目录、不写盘、不出网、不起子进程）。所有原语都在
// 被调的那几层上各自挂着闸门（`internal/agent` 的 `EnvAllowNetwork` / `EnvAllowWrite`、
// `internal/tools` 的子进程闸门、`internal/llm` 的 `DEPLOYFIX_LLM_ALLOW_NETWORK`）。
// ⇒ **新增闸门 0 道**。
//
// ── 安全面：审批**永不**静默放行（D10）─────────────────────────────────────────
//
// 三条口径写在这里，验收 `acceptance/62` 逐条钉住：
//
//  1. **缺 Approver = 拒绝一切**（`LocalPolicy.Approve` 的 fail-closed 出口），
//     而且 `.Require()` 会在装配期**当场 panic 点名**（缺一块装配要响亮，不要静默降级）；
//  2. **回调出错 = 拒绝**（`error` 非 nil ⇒ false + `Notice` 留痕）："打印失败/问答通道坏了"
//     与"用户拒绝了"是两件事，但**都不放行** —— 绝不许把前者折成后者之外的第三种（放行）；
//  3. **T3（`danger`）永不自动放行**：判据在 `internal/ui` 的 `yes_approver`（`--yes` 那一档
//     打印 `--yes 不自动放行危险操作（T3）: …` 并回 false）；交互档要求**逐字输入 `danger`**
//     才放行。本层**不重造**这条判据，也不提供任何"auto=true 就放行一切"的开关。

import (
	"fmt"
	"io"
	"os"
	"strings"

	"deployfix/src/internal/events"
	"deployfix/src/internal/hostpath"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/tools"
	"deployfix/src/internal/ui"
)

// ── 本地策略（审批 + 预算）─────────────────────────────────────────────────────

// LocalApprover 是"宿主本地审批策略"的 Go 形状（= `internal/ui.Approver` 的形状）。
//
// 返回 `(放行?, error)`：`error` 非 nil = **这一步没做成**（面板打印失败 / 问答通道坏了），
// 与"用户拒绝了"是两件事 —— 但**都不放行**（见文件头的安全面第 2 条）。
type LocalApprover func(request tools.ApprovalRequest) (bool, error)

// LocalBudget 是"宿主本地预算点选策略"的 Go 形状（= `internal/ui.BudgetChooser` 的形状）。
//
// 返回值只认 `continue` / `close` / `stop`（`agent.askBudget` 的口径：其它值一律当 continue）。
type LocalBudget func(info *pyjson.Object) (string, error)

// LocalPolicy 一条本地会话的审批 + 预算策略。
//
// **零值不是"全放行"**：零值 = 什么都不放行（`Approve` 回 false、`BudgetChoice` 回 continue），
// 而且 `Require()` 会当场点名 panic —— 装配期就该把这一格填上。
type LocalPolicy struct {
	// Approver 审批策略（**必填**）。生产 = `TerminalPolicy(...)`。
	Approver LocalApprover
	// Budget 预算点选策略（**必填**）。生产 = `TerminalPolicy(...)`。
	Budget LocalBudget
	// Notice 本层"策略回调出错"的如实出口（nil → 写 stderr）。
	//
	// 注意分工：`--yes 不自动放行危险操作（T3）：…` 那句**由 `internal/ui` 自己**往 console 打
	// （它是判据层的一部分，走金标），**不走这里**；这里只通报"策略本身回了个 error"。
	Notice func(text string)
}

// Require 逐项判 nil —— 缺哪个就点哪个的名。
//
// 为什么缺一项要 panic 而不是"默认放行/默认拒绝悄悄继续"：缺 Approver 的会话在真机上的表现是
// "**每条命令都等 300 秒然后超时拒绝**"（Web 桥）或者"**一问就拒绝**"（零值本地策略）——
// 两种都像"用户自己没点"，没有任何东西会响。装配错误必须响亮（§10.4 第 75 / 162 条）。
func (p LocalPolicy) Require() LocalPolicy {
	missing := make([]string, 0, 2)
	if p.Approver == nil {
		missing = append(missing, "Approver")
	}
	if p.Budget == nil {
		missing = append(missing, "Budget")
	}
	if len(missing) > 0 {
		panic("web: LocalPolicy 装配不全，缺：" + strings.Join(missing, "、") +
			"（缺 Approver = 每条命令无人应答；缺 Budget = 预算检查点无人应答。" +
			"生产装配 = `web.TerminalPolicy(...)`；**绝不许**用一个恒真的闭包顶上）")
	}
	return p
}

// Approve 是交给 `tools.ToolContext.RequestApproval` / `agent.Context.RequestApproval` 的出口。
//
// **fail-closed**：缺 Approver / 回 error ⇒ `false` + 留痕。这条出口**永不**返回"因为没人管所以放行"。
func (p LocalPolicy) Approve(request tools.ApprovalRequest) bool {
	if p.Approver == nil {
		p.notice("web: 本地审批策略缺失（LocalPolicy.Approver 为 nil）—— 按**拒绝**处理：" +
			describeRequest(request))
		return false
	}
	allowed, err := p.Approver(request)
	if err != nil {
		p.notice("web: 本地审批这一步没做成（" + err.Error() + "）—— 按**拒绝**处理：" +
			describeRequest(request))
		return false
	}
	return allowed
}

// BudgetChoice 是交给 `agent.Context.RequestBudget` 的出口（**非阻塞语义由 agent 那一层定**，
// 本层只负责"拿到什么返回什么"）。
//
// 缺 Budget / 回 error ⇒ `"continue"`：预算点是**软闸门**，参考实现的默认值就是 continue
// （`tools/ctx.py:72` 的 `request_budget: Callable[[dict], str] = lambda info: "continue"`）；
// 与命令审批（fail-closed）**有意不一样** —— 那一条是安全边界，这一条不是。
func (p LocalPolicy) BudgetChoice(info *pyjson.Object) string {
	if p.Budget == nil {
		return "continue"
	}
	choice, err := p.Budget(info)
	if err != nil {
		p.notice("web: 本地预算询问这一步没做成（" + err.Error() + "）—— 按 continue 处理")
		return "continue"
	}
	switch choice {
	case "continue", "close", "stop":
		return choice
	}
	return "continue"
}

// notice 走策略自己的留痕出口；没接 → 写 stderr（**绝不静默**）。
func (p LocalPolicy) notice(text string) {
	if p.Notice != nil {
		p.Notice(text)
		return
	}
	_, _ = io.WriteString(os.Stderr, text+"\n")
}

// describeRequest 是留痕里那句"是哪一条审批"（命令优先，其次说明）。
func describeRequest(request tools.ApprovalRequest) string {
	detail := request.Command
	if detail == "" {
		detail = request.Description
	}
	if detail == "" {
		detail = request.Kind
	}
	return detail
}

// ── 生产装配：把 `internal/ui` 的终端策略接上 ────────────────────────────────────

// TerminalPolicyOptions 是 `TerminalPolicy` 的输入。
type TerminalPolicyOptions struct {
	// Console `ui.MakeConsole(...)` 建好的安全控制台（**必填**）：审批面板、危险操作留痕、
	// 预算那一行都往它写。nil ⇒ 当场 panic 点名（面板没地方画的审批 = 用户看不见的审批）。
	Console *ui.SafeConsole
	// Ask 审批问答通道（`ui.AskFunc`）。
	//
	// nil → `ui.InteractiveApprover` 的默认实现（一律 `ErrEOF`）⇒ 操作审批那一档
	// **按拒绝处理**（"输入流已关闭，按拒绝处理"）—— 这正是"头less / 管道执行不挂死、不裸崩"
	// 那条判据（`ui/approve.go` 的降级路 ①）。
	Ask ui.AskFunc
	// Auto `--yes`：`ui.YesApprover` + `ui.YesBudget`。
	//
	// **T3（`danger`）仍然不放行**：`yes_approver` 打印
	// `--yes 不自动放行危险操作（T3）: <命令>` 并回 false（D10 的二刻闸，刻意保留）。
	Auto bool
	// Deps `internal/ui` 的注入面；nil → `ui.System(ui.SystemOptions{})` 的生产装配。
	// 验收/单测传假件（例如"目标编码 = cp936"）以跑字符降级那几档。
	Deps *ui.Deps
}

// TerminalPolicy 把 `internal/ui` 的两条终端策略接成本地会话要的那一格。
//
// **判据一个字都不重造**：`Auto=false` → `ui.InteractiveApprover` / `ui.InteractiveBudget`；
// `Auto=true` → `ui.YesApprover` / `ui.YesBudget`。金标域 `ui` 已经把那两条的
// 每一问的提示语 / choices / 默认值 / 三条降级路 / "`--yes` 不放过 T3" 全冻住了。
func TerminalPolicy(opts TerminalPolicyOptions) LocalPolicy {
	if opts.Console == nil {
		panic("web: TerminalPolicy 需要 Console（`ui.MakeConsole(...)`）—— " +
			"没有它，审批面板与危险操作留痕都没地方写，用户会以为\"没人问过\"")
	}
	uiDeps := ui.System(ui.SystemOptions{})
	if opts.Deps != nil {
		uiDeps = *opts.Deps
	}
	console := opts.Console
	if opts.Auto {
		// `--yes`：不问答，但 **T3 一律拒绝**（`ui.YesApprover` 的判据）。
		return LocalPolicy{
			Approver: LocalApprover(ui.YesApprover(console)),
			Budget: func(info *pyjson.Object) (string, error) {
				return ui.YesBudget(console, info)
			},
		}.Require()
	}
	approver := ui.InteractiveApprover(uiDeps, console, opts.Ask)
	return LocalPolicy{
		Approver: LocalApprover(approver),
		Budget: func(info *pyjson.Object) (string, error) {
			return ui.InteractiveBudget(console, info)
		},
	}.Require()
}

// ── 事件出口 ──────────────────────────────────────────────────────────────────

// RenderersConsumer 把 `ui.MakeRenderers(console)` 折成 `LocalSessionOptions.OnEvent` 的形状。
//
// 按事件类型过滤（与参考实现 `events.subscribe(lambda e, t=…, h=…: h(e) if e.type == t else None)`
// 逐字同一条：**一个事件只被它自己的渲染器消费**）。
//
// `renderers` 里没有的事件类型 ⇒ 什么都不做（那是"这条链不打这种事件"，不是错误）。
// 渲染函数回 error ⇒ 交给 `onError`（`events.Subscriber` 没有 error 通道，
// 而参考实现是"订阅者抛错向上传播" ⇒ **绝不许静默吞掉**；onError 为 nil 时写 stderr）。
func RenderersConsumer(renderers map[string]func(events.Event) error,
	onError func(error)) func(kind string, payload *pyjson.Object) {
	report := onError
	if report == nil {
		report = func(err error) {
			_, _ = io.WriteString(os.Stderr, "web: 事件渲染失败："+err.Error()+"\n")
		}
	}
	return func(kind string, payload *pyjson.Object) {
		render, present := renderers[kind]
		if !present {
			return
		}
		if err := render(events.NewEvent(kind, payload)); err != nil {
			report(err)
		}
	}
}

// ── 本地会话的装配输入 ────────────────────────────────────────────────────────

// LocalSessionOptions 起一条"本地（CLI / 远程宿主）会话"的全部输入。
type LocalSessionOptions struct {
	// System 与 `web.Build` **同一份**装配输入：子装配覆盖（`Intake` / `Selfcheck` / `Deps` /
	// `Envfingerprint` / `Tools` / `Procs` / `AgentDepsFor` / `Backfill` / `FolderPick` /
	// `ProgressJobs` / `RemoteDeploy`）全在它里面 ——
	// "CLI 与 Web 起的是同一种会话"这条要求在**类型上**就是同一个结构体。
	//
	// `Sessions` 不用给（本地会话自己按 `Home` 开库，`runSessionInner` 里那一份）。
	System SystemOptions

	// SessionID 会话 id（`s{10 hex}`）。**必填**，而且必须是 `agent.StartSession(...)`
	// 返回的那一个：会话目录**由它建**（`mkdir -p`，挂 `DEPLOYFIX_AGENT_ALLOW_WRITE`），
	// 本层**不建目录**（"会话目录 → 路径"只允许一份语义，见 `SessionDir()`）。
	SessionID string
	// Location 项目位置（本地目录或 git URL）。
	Location string
	// Mission ""=排障 | "bringup"=部署托底（系统提示词切换 + 自检闸门）。
	Mission string
	// DeployMode 部署方式偏好（**已 normalize**；"" → 取配置里的 `[deploy].mode`，
	// 与 `SessionWorker.__init__` 同一条判据 `sessionDeployMode`）。
	DeployMode string
	// DeployOptions 用户确认的部署要求（保序；`deploy_dir` / `port`）；nil = 没有。
	DeployOptions *pyjson.Object
	// ResumeOf 续诊种子（上一会话记录）；nil = 不是续诊。
	// 种子文本由 `run.go::resumeInfo` 算（与参考实现 `main.py:918` 同一条路），本层不重造。
	ResumeOf *pyjson.Object

	// Policy 本地审批 + 预算策略（**必填**；生产 = `TerminalPolicy(...)`）。
	Policy LocalPolicy

	// OnEvent 每一条会话事件的消费者（**必填**）。
	// CLI 侧 = `RenderersConsumer(ui.MakeRenderers(console), onErr)`。
	// 没接 = 一条会话跑完了而用户屏幕上什么都没发生（"像卡住了"）。
	OnEvent func(kind string, payload *pyjson.Object)

	// Backfill 会话收尾要不要做登记回填（`_backfill_deployed`，W3）。
	//
	// **默认 false**：参考实现里只有 Web 那条路（`web/app.py::_run`）做回填，
	// CLI 的 `_run_diagnose`（`diagnose` / `up` / `ask` / `resume`）**不做** —— 逐字同形。
	Backfill bool
}

// LocalSessionInjectionPointCount 是本地会话装配**必须接上**的注入点个数。
//
// 它是一根**独立于清单的锚**（一个写死的数，不许写成 `len(...)`）：`LocalSessionOptions` 的
// 必填格数、清单条数、这个数**三条对齐**（`reflect` 现算在 `assembly_test.go`，
// 清单 vs 本函数在真机验收 `acceptance/62` ①.1）。
//
// **4**（第十二批 · T 轨新增）：`SessionID` / `Policy.Approver` / `Policy.Budget` / `OnEvent`。
// 口径：只数"**这一层自己无法给默认值**"的那些 —— `System.GateEnv` / `Stat` / `WriteFile`
// 缺了有生产默认（`os.Getenv` / `os.Stat` / `os.WriteFile`），不算；`DeployOptions` /
// `ResumeOf` 本来就是"可选输入"（nil 有确定语义）。
const LocalSessionInjectionPointCount = 4

// LocalSessionInjectionPoint 是本地会话装配的一个注入点（与 `internal/cli` 的
// `InjectionPoint` 同一条口径：清单只有一份，`Require()`、单测、真机验收都消费它）。
type LocalSessionInjectionPoint struct {
	// Name 这一格的名字（`Require()` 的 panic 点名、单测与验收报表里的那一格）。
	Name string
	// Missing 逐项判断"这一格没接上"。**必须**在这一格的具体字段上直接判
	// （`== nil` / `== ""`），不许装箱进 `any` 再判空（§10.4 第 69 条）。
	Missing func(LocalSessionOptions) bool
	// Drop 把这一格置空：单测与真机验收用它做"少一个必须点名 panic"的反证。
	Drop func(*LocalSessionOptions)
}

// localSessionInjectionPoints 是**唯一一份**本地会话注入点清单（顺序 = 结构体里的声明顺序）。
var localSessionInjectionPoints = []LocalSessionInjectionPoint{
	{Name: "SessionID",
		Missing: func(o LocalSessionOptions) bool { return o.SessionID == "" },
		Drop:    func(o *LocalSessionOptions) { o.SessionID = "" }},
	{Name: "Policy.Approver",
		Missing: func(o LocalSessionOptions) bool { return o.Policy.Approver == nil },
		Drop:    func(o *LocalSessionOptions) { o.Policy.Approver = nil }},
	{Name: "Policy.Budget",
		Missing: func(o LocalSessionOptions) bool { return o.Policy.Budget == nil },
		Drop:    func(o *LocalSessionOptions) { o.Policy.Budget = nil }},
	{Name: "OnEvent",
		Missing: func(o LocalSessionOptions) bool { return o.OnEvent == nil },
		Drop:    func(o *LocalSessionOptions) { o.OnEvent = nil }},
}

// LocalSessionInjectionPoints 返回清单的**副本**（调用方改不动包内那一份）。
func LocalSessionInjectionPoints() []LocalSessionInjectionPoint {
	out := make([]LocalSessionInjectionPoint, len(localSessionInjectionPoints))
	copy(out, localSessionInjectionPoints)
	return out
}

// Require 断言每一个必填格都接上了 —— 缺哪个就点哪个的名。
func (o LocalSessionOptions) Require() LocalSessionOptions {
	missing := make([]string, 0, LocalSessionInjectionPointCount)
	for _, point := range localSessionInjectionPoints {
		if point.Missing(o) {
			missing = append(missing, point.Name)
		}
	}
	if len(missing) > 0 {
		panic("web: LocalSessionOptions 装配不全，缺：" + strings.Join(missing, "、") +
			"（缺 SessionID ⇒ 会话目录不知道在哪、轨迹与审计全落错地方；" +
			"缺 Policy.Approver ⇒ 每条命令无人应答；缺 Policy.Budget ⇒ 预算检查点无人应答；" +
			"缺 OnEvent ⇒ 用户看不到任何进展 —— 全是假结论）")
	}
	return o
}

// ── 装配：造一条本地会话 ──────────────────────────────────────────────────────

// SpawnLocalSession 在**这一份已经装好的** Web 装配上造一条本地会话（**不跑**）。
//
// 三件事，顺序即契约：
//
//  1. `opts.Require()` —— 缺必填格当场点名 panic（第一句就是它，免得后面半装的样子看起来像正常）；
//  2. `opts.System` 的必填项由 `Build` 校验（缺 Version/Home/ConfigFile ⇒ 同样当场点名）；
//  3. 造会话：**Runner = `RunSession(system.RunnerOptions)`**（与 Web 端**同一份**
//     `SessionRunnerOptions`，只有 `BackfillEnabled` 随 `opts.Backfill`）+ 本地策略 + 事件出口。
//
// `opts.SessionID` 必须来自 `agent.StartSession(...)`（会话目录已经建好）；
// 本层**不建目录**：路径拼接只有 `SessionDir()` 一份语义。
func (s *System) SpawnLocalSession(opts LocalSessionOptions) (*LiveSession, error) {
	opts = opts.Require()
	if s == nil {
		panic("web: SpawnLocalSession 的 System 是 nil（先 `web.Build(...)`）")
	}
	// 配置**按会话现读**（`RunnerOptions.CurrentConfig()`）：与 `RunSession` 里那一句同一份口径，
	// 否则会话对象与 Runner 会拿着两份不同时代的配置（设置页存完 key 之后尤其明显）。
	config := s.RunnerOptions.CurrentConfig()
	deployMode, err := sessionDeployMode(opts.DeployMode, config)
	if err != nil {
		return nil, err
	}
	session := NewLiveSession(opts.SessionID, opts.Location, opts.Mission,
		opts.DeployOptions, opts.ResumeOf, config)
	session.Home = opts.System.Home
	session.DeployMode = deployMode
	session.SetLocalPolicy(opts.Policy)

	// Runner 与 Web 端**同一份**装配，只有"收尾要不要回填登记"这一格按调用方给的开关走
	// （参考实现里只有 Web 那条路回填）。
	runnerOptions := s.RunnerOptions
	runnerOptions.BackfillEnabled = opts.Backfill
	session.SetRunner(RunSession(runnerOptions))

	// 事件出口：总线订阅者。`SubscribeBus()` 仍照 Web 形态接上（`tool_index` 的自增在那里，
	// 队列没人读也不花什么），用户可见的那一份由 `opts.OnEvent` 消费。
	session.SubscribeBus()
	session.Bus.Subscribe(func(event events.Event) {
		opts.OnEvent(event.Type, event.Payload)
	})
	return session, nil
}

// NewLocalSession = `Build(opts.System).SpawnLocalSession(opts)` 的一步到位写法
// （CLI 用得最多的那一条：`diagnose` / `up` / `ask` / `resume` 都只需要这一个调用）。
//
// **装配期不碰机器**（`Build` 的纪律照旧：真子进程 / 真出网 / 真写盘都推迟到 Runner 里）。
func NewLocalSession(opts LocalSessionOptions) (*LiveSession, error) {
	opts = opts.Require()
	return Build(opts.System).SpawnLocalSession(opts)
}

// LocalSessionSmoke 是装配自检：本地会话装配的注入面逐项非 nil，且个数与包自报一致
// （装配守卫与真机验收 `acceptance/62` 都调它 —— 两处同一份清单）。
//
// 它**不碰任何机器**：只建表、只判 nil。
func LocalSessionSmoke() error {
	if count := LocalSessionInjectionPointCount; count != len(localSessionInjectionPoints) {
		return fmt.Errorf("web: 本地会话注入点个数变了（清单 %d 条、包自报 %d 个）",
			len(localSessionInjectionPoints), count)
	}
	for _, point := range localSessionInjectionPoints {
		if point.Missing == nil || point.Drop == nil {
			return fmt.Errorf("web: 本地会话注入点 %s 的判据/反证入口是 nil", point.Name)
		}
	}
	return nil
}

// LocalSessionDirOf 是本地会话目录的**唯一一份**拼接口径
// （`<home>/sessions/<session_id>`，与 `agent.SessionDirOf` / `Workers.SessionDir` 同形）。
//
// 为什么在这里再写一次而不是 import `internal/agent`：依赖方向是 `web → agent` 已经存在，
// 但"会话目录"这条语义的**真源**必须只有一个 —— 三处（`agent.SessionDirOf` /
// `Workers.SessionDir` / 这里）在验收里现算对账（`acceptance/62` ②.10），
// 谁改了都会被当场抓住。
func LocalSessionDirOf(home string, sessionID string) string {
	return hostpath.Concat(hostpath.Concat(home, "sessions"), sessionID)
}
