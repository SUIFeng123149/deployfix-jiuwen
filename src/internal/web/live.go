package web

// 活会话（参考实现 `web/app.py::SessionWorker` + `_WORKERS`，283–765 行）。
//
// 这一层是"把 Agent 跑起来并推事件"的装配面：一条会话 = 后台 goroutine（`Runner`）
// + 事件队列（SSE 直接消费）+ **阻塞审批桥** + 取消/超时。
//
// 三件事在参考实现里是**用户可见契约**，逐条照抄：
//
//  1. **事件形状**：`_push` 追加单调 `seq`，帧由 `httpapi.writeEventStream` 写
//     （`id: N` + `data: {type,payload,seq}` + 空行）—— 直接复用 P3 第一块冻结的那条队列；
//  2. **审批是唯一阻塞的询问**（D16）：等待期间每 `heartbeat_s` 推一条 `waiting`
//     （界面据此显示倒计时），临近超时（≤30s）先推一条 `state_warning`；
//     **超时 = 拒绝**，取消 = 全部挂起审批按拒绝出队；
//  3. **预算询问非阻塞**（D16）：推卡片后**立刻**返回 `continue`，用户的迟到点选由
//     `TakeBudgetChoice()` 在下一轮闸门取走；`ResolveBudget` 只认"真发过的 req_id"
//     （伪造/过期 → false → 路由回 409）。
//
// ⚠ **审批永不在通道里自动应答**（D10）：这条桥只把请求交给**本机 UI**，谁点谁算。

import (
	"slices"
	"strings"
	"sync"
	"time"

	"deployfix/src/internal/agent"
	"deployfix/src/internal/events"
	"deployfix/src/internal/httpapi"
	"deployfix/src/internal/jiuwenbridge"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
	"deployfix/src/internal/tools"
)

// Runner 是"跑一遍这条会话"的那一步（参考实现 `SessionWorker._run` 的整段）。
//
// **注入点**：生产实现在 `run.go`（`intake.PrepareProject` → `ToolContext` →
// `agent.System` + `agent.New().Run()`）；金标/单测喂假件 —— 于是"一次真子进程、
// 一次真出网、一次真写盘都没有"这条纪律在这一层也成立。
type Runner func(session *LiveSession) *pyjson.Object

// LiveSession 一条活会话。
type LiveSession struct {
	// ID 会话 id（`s` + 10 位十六进制）。
	ID string
	// Home 数据目录（`cfg.APP_DIR`）—— 本地（CLI）会话由 `SpawnLocalSession` 从
	// `SystemOptions.Home` 填，`SessionDir()` 靠它算。Web 那条路（`Workers.Spawn`）**不填**
	// （Web 侧不需要：会话目录由 `Workers.SessionDir(id)` 给）。
	Home string
	// Location 项目位置（目录或 git URL）。
	Location string
	// SourceRoot is the current session's explicit source destination. It is
	// only set by this session runner so Agent progress from another project
	// is not presented as this session's current intake.
	SourceRoot string
	// ExpectedRootHint is the approved destination captured before
	// preparation. project_ready carries it when the real profile root differs.
	ExpectedRootHint string
	// Mission ""=排障 | "bringup"=部署托底。
	Mission string
	// DeployMode 部署方式偏好（已 normalize）。
	DeployMode string
	// DeployOptions 用户确认的部署要求（保序；`deploy_dir` / `port`）。
	DeployOptions *pyjson.Object
	// ResumeOf 续诊种子（上一会话记录；nil = 不是续诊）。
	ResumeOf *pyjson.Object
	// AppConfig 已加载配置。
	AppConfig map[string]any
	// Bus 会话事件总线（Agent / 工具往它 Emit）。
	Bus *events.Bus

	queue  *httpapi.EventQueue
	runner Runner
	// policy 本地（终端 / 远程宿主）策略；**nil = Web 形态**（审批走本机 UI 的那条桥）。
	// 装了它之后审批与预算**都走本地策略**（`approvalHandler` / `budgetHandler`）。
	policy *LocalPolicy
	// report 终局报告（`agent.Report`，`run.go` 在 Runner 返回时留给这一格）。
	// `Result()` 是折给 Web 前端看的 5 键 dict，喂不进 `ui.RenderReport` ⇒ 这一格不能省。
	report *agent.Report

	mu              sync.Mutex
	cancelCh        chan struct{}
	cancelled       bool
	done            bool
	result          *pyjson.Object
	toolCount       int
	approvalOrder   []string
	approvalWaiters map[string]chan struct{}
	approvalResults map[string]bool
	approvalCurrent map[string]*pyjson.Object
	budgetOrder     []string
	budgetChoices   map[string]string
	budgetChoiceSeq []string
	budgetPending   map[string]*pyjson.Object
	budgetRecent    []string

	// NewRequestID 是 req_id 的随机源（`uuid.uuid4().hex[:10]`；nil → 真随机）。
	// 注入它是为了金标/单测可复现（与 `UUID` 在 `internal/agent` 里的角色相同）。
	NewRequestID func() string

	// AwaitApproval 是"等前端点一下"的那一片等待（参考实现 `wet.wait(timeout=slice_s)`）。
	// 返回 true = 有人应答 / 已取消，false = 这一片超时。
	AwaitApproval func(session *LiveSession, reqID string, sliceSeconds float64) bool

	timeoutS   float64
	heartbeatS float64

	// ── 第 2 条（前后端分离两仓）：组件、根集合、"中途插话" ────────────────────
	//
	// 三段状态同属"会话进行中还能改"的那一面，共用一把锁（`attachMu`）：
	// 写入方只有 `POST /api/sessions/{id}/attach` 与 Runner 接入项目那一步，
	// 读取方是 Agent 的每一轮（`TakeUserMessages`）与 HTTP 读接口。
	attachMu sync.Mutex
	// rootSet 本会话的根集合（`exec_command` 的 cwd 白名单）；接入项目后建。
	rootSet *tools.RootSet
	// projectRoot 已接入的项目根（**接入完成前为空** ⇒ attach 回 409）。
	projectRoot string
	// components 主项目之外的组件（保序 = 接入顺序）。
	components []*pyjson.Object
	// extraMsgs 待喂给 Agent 的"用户消息"（抽干语义）。
	extraMsgs []string

	// ── v0.56.104：向用户**提问**的卡片必须真的挡住 agent ────────────────────────
	//
	// 用户 2026-10-17 原话（第 1 条）：「向用户提问的卡片（不是T1,T2,T3这种权限执行卡片）
	// 并没有进行阻塞，导致后面的进程继续进行，即出现新的权限执行卡片」。
	//
	// 现场是 v0.56.77 那张「本次要部署哪些？」的确认卡：它由**交付面探测协程**
	// （`scopewatch.go::fire`）发出，发卡那一句 `RequestApprovalChecked` 只挡住 watcher
	// **自己的** goroutine（那里的注释原话就是"**不在 agent 的线程上**"）⇒ agent 主循环
	// 一点都不知道，继续跑下一个工具、于是又弹 T2/T3 的权限卡：用户面前同时挂着两叠卡，
	// 而"到底部署哪些"那张没人管。
	//
	// 落点是两处 agent **每一步必经**的接缝（都在 web 层，`internal/agent` 一个字不用改）：
	//   - `TakeUserMessages`（agent 主循环每轮开工前唯一的抽干口，`agent.go` 的
	//     `a.ctx.ExtraMessages()`）；
	//   - `portObserverRegistry.Execute`（每一次工具调用之前）。
	// 卡片还挂着（`questionOpen`）就**停在这儿**；卡片有了结局（勾选/拒绝/超时）由
	// `EndUserQuestion` 放行；会话取消（`cancelCh` 关闭）也立刻放行 —— 让主循环自己报"已取消"，
	// 而不是把取消咽成一次超时。
	//
	// **不嵌套**：`BeginUserQuestion` 在已经挂着一张时返回 false（谁先发谁负责关），
	// 免得两个 watcher 互相把对方的闸门关掉。
	questionMu      sync.Mutex
	questionOpen    bool
	questionWaiters chan struct{}

	// ── v0.56.77：交付范围"真的要你勾选" ────────────────────────────────────────
	//
	// scopeProbe 是**交付面探针**。为什么是"探针"而不是会话起跑时算一次的快照：
	// 真实形状里用户给的是**空目录**、源码由 agent 在**会话里** clone ⇒ 起跑那一刻探测
	// **什么都看不到**（2026-10-01 实测：会话第一条就是 `dir D:\yudao-test` = 0 个文件，
	// 而计划里写着"源码已 clone 到 D:\yudao-test"）。所以改成**在计划审批那一刻**
	// 现探一次（那时源码才真的在手上），结果缓存。
	// **nil = 没接**（CLI / 金标 / 单测）⇒ 一次都不调用，既有行为逐字节不变。
	scopeMu    sync.Mutex
	scopeProbe func() []*pyjson.Object
	scopeUnits []*pyjson.Object
	scopeDone  bool
	// scopeAttach 是**勾选后的接入口**（v0.56.193）：用户在某张带勾选框的卡上选中了哪些
	// 交付单元 ⇒ 把它们真的接进来（clone 落位 / 加进 cwd 白名单 / 登记成一行）。
	//
	// 为什么挂在 LiveSession 上、由装配层注入（与 SetScopeProbe 同形）：这一层只认
	// 「勾了哪些 label」，而「label → 仓库地址 → 落位 → 登记」全在 Workers（attach.go）。
	// **nil = 没接**（CLI / 金标 / 单测）⇒ 一次都不调用，既有路径零行为变化。
	scopeAttach func(selected []string, units []*pyjson.Object) []*pyjson.Object
	// approvalSelection 用户在计划审批卡上勾选的交付单元（req_id → 勾选的 label，保序）。
	approvalSelection map[string][]string

	// ── v0.56.79：审批的**结局**（给"未经用户确认"那条措辞用）────────────────────
	//
	// 为什么必须记下来：`RequestApproval` 只回一个 bool，"用户点了拒绝"与"压根没人答（超时）"
	// 在返回值上长得一模一样 —— 而这两件事在喂给模型的话里**必须分开说**：
	// v0.56.76 那次事故里最难看的正是"没人问过用户，结论里却写「用户未选择」"。
	// 于是这里把结局**在卡片还挂着的时候就写下去**（谁先写谁算，见 `declareApprovalOutcome`），
	// 调用方等回来之后 `takeApprovalOutcome` 取走（取走语义，不留残留）。
	approvalOutcomes map[string]*approvalOutcome

	// ── v0.56.79：用户**批准过的那份计划原文**（终局对账 C 的原料）─────────────────
	//
	// 为什么 web 层要自己留一份：终局对账（C）现在是**web 层自己的实现**
	// （`scopewatch.go::undeliveredUnitsOf`），它要回答"某个探测到的交付单元到底有没有
	// 进过用户眼前" —— 而"进过用户眼前"这件事的**唯一证据**就是用户批过的那份计划原文。
	// web 层在 `RequestApproval` 里本来就看得见 `req.PlanSteps`，所以在这里留一份，
	// **不去读 `internal/agent` 的未导出状态**（`a.approvedPlan` 拿不到，也不该拿）。
	//
	// 只在**获批且非空**时写（与 `agent.actions.go::onSubmitPlan` 对 `approvedPlan` 的
	// 赋值条件一致：驳回/空计划都不算"进过用户眼前"）。**false = 本会话没批过计划**
	// ⇒ 那种会话里探测到的一切都算"从未进入部署范围"（正是这次事故的形状）。
	//
	// ⚠ 用自己的锁（不并进上面那把 `scopeMu`）：那把锁管的是 v0.56.77 的**计划探针缓存**，
	// 两者生命周期不同（探针缓存一次性写入，这一格每次计划获批都可能更新）。
	planMu          sync.Mutex
	approvedPlan    []string
	hasApprovedPlan bool

	// ── v0.56.78：「打开应用」要指向前端 ────────────────────────────────────────
	//
	// access point 采集器（**每会话一份**，见 `accesspoints.go`）：把工具注册中心
	// `Execute` 观察到的"真跑通过"的端口 + `profile.HealthTargets` 里宿主可达的那批
	// 攒成 `access_points`（新顶层键）—— 用户报的"点「打开应用」打开的是后端 API"
	// 就是因为 `endpoints` 只认 `HealthTargets`，前端 8080 只在 `http_probe` 里出现过。
	//
	// **nil = 没启用**（CLI / 金标 / 单测不装观察器）⇒ `access_points` 这一格根本不出现，
	// 既有路径零行为变化。
	portMu       sync.Mutex
	portObserved *portCollector

	// ── v0.56.82：中间件并进"停止/启动"的生命周期 ───────────────────────────────
	//
	// 中间件采集器（**每会话一份**，见 `middleware.go`）：把 `exec_command` 真跑成功的
	// "起中间件"compose 命令记下来，会话收尾落 sidecar
	// （`<sessionDir>/middleware.json` + 项目内 `<root>/.deployfix/start-middleware.cmd`）
	// —— 用户报的「停止和启动的时侯并不会带上这些中间件」就是因为那条命令
	// **哪都没被记下来**（容器的生命周期归 Docker，不是登记进程）。
	//
	// **nil = 没启用**（CLI / 金标 / 单测不装观察器）⇒ 不写文件、不改启动面，
	// 既有路径零行为变化。
	mwMu               sync.Mutex
	middlewareObserved *middlewareCollector

	// ── v0.56.79：交付面观察者（源码落地后主动探测）────────────────────────────
	//
	// **nil = 没起**（本地策略形态 / 单测 / 金标 —— 见 `StartScopeWatcher` 的三条 nil 路）。
	// 它只被两件事用到：① `observeToolResult` 顺手叫醒它（加速，不承担判断）；
	// ② `runSessionInner` 的 `defer watcher.Stop()`（会话结束就停）。
	//
	// ⚠ 名字带 `watch` 前缀：`scopeMu` / `scopeProbe` / `scopeUnits` 已经被 v0.56.77 的
	// **计划探针**占着（那条链一个字都不动），两组状态混一把锁就是把两件事绑死。
	scopeWatchMu sync.Mutex
	scopeWatcher *scopeWatcher
}

// AttachScopeWatcher 把本会话的交付面观察者挂上（`runSessionInner` 起的那个）。
//
// 与 `SetScopeProbe` / `ensurePortCollector` 同一条形状：**不挂 = 一次都不碰**
// （单测 / 金标 / CLI 走这条）⇒ 既有路径零行为变化。
func (s *LiveSession) AttachScopeWatcher(watcher *scopeWatcher) {
	s.scopeWatchMu.Lock()
	s.scopeWatcher = watcher
	s.scopeWatchMu.Unlock()
}

// scopeWatcherHandle 取本会话的交付面观察者（没挂 ⇒ nil）。
func (s *LiveSession) scopeWatcherHandle() *scopeWatcher {
	s.scopeWatchMu.Lock()
	defer s.scopeWatchMu.Unlock()
	return s.scopeWatcher
}

// SetProjectRoot 记下"已接入的项目根 + 根集合"（`runSessionInner` 在 `PrepareProject`
// 之后调）——attach 靠它算组件落位，`exec_command` 靠根集合判 cwd 白名单。
//
// v0.56.69（用户第 3 条）：**顺带把"继承/预置"来的组件根也放进白名单** —— 续跑（`Resume`）与
// "完成后接入"都是在会话跑起来**之前**就把组件写进清单的（那时根集合还不存在，`AddComponent`
// 会拒），根只能等到这一刻补进去。刚起的会话 `components` 一定是空的 ⇒ 对既有路径零行为变化。
func (s *LiveSession) SetProjectRoot(root string, roots *tools.RootSet) {
	s.attachMu.Lock()
	s.projectRoot = root
	if roots != nil {
		s.rootSet = roots
		for _, item := range s.components {
			if value := pyStrOr(objectField(item, "root")); value != "" {
				roots.Add(value)
			}
		}
	}
	s.attachMu.Unlock()
}

// ProjectRoot 已接入的项目根（**没接入完 → 空串**）。
func (s *LiveSession) ProjectRoot() string {
	s.attachMu.Lock()
	defer s.attachMu.Unlock()
	return s.projectRoot
}

// SourceRoot returns the source destination expected by this session.
func (s *LiveSession) SourceRootPath() string {
	s.attachMu.Lock()
	defer s.attachMu.Unlock()
	return s.SourceRoot
}

// SetSourceRoot records the source destination this session expects even
// before the directory has been cloned.
func (s *LiveSession) SetSourceRoot(root string) {
	s.attachMu.Lock()
	s.SourceRoot = root
	s.ExpectedRootHint = root
	s.attachMu.Unlock()
}

// ExpectedRoot returns the approved source/deploy destination captured at
// intake. It can differ from ProjectRoot after IntakeScout clones the source.
func (s *LiveSession) ExpectedRoot() string {
	s.attachMu.Lock()
	defer s.attachMu.Unlock()
	return s.ExpectedRootHint
}

// rootSetHandle 取根集合（attach 往里加根；可能为 nil —— 还没接入项目）。
func (s *LiveSession) rootSetHandle() *tools.RootSet {
	s.attachMu.Lock()
	defer s.attachMu.Unlock()
	return s.rootSet
}

// Components 当前的组件清单（副本；保序 = 接入顺序）。
func (s *LiveSession) Components() []*pyjson.Object {
	s.attachMu.Lock()
	defer s.attachMu.Unlock()
	out := make([]*pyjson.Object, 0, len(s.components))
	out = append(out, s.components...)
	return out
}

// AddComponent 追加一个组件并把它落进根集合；**根集合不在 → false**（还没接入项目，
// 调用方据此回 409，而不是把一个组件记在"没有根的会话"上）。
func (s *LiveSession) AddComponent(component *pyjson.Object, root string) bool {
	s.attachMu.Lock()
	defer s.attachMu.Unlock()
	if s.rootSet == nil {
		return false
	}
	s.components = append(s.components, component)
	s.rootSet.Add(root)
	return true
}

// SeedComponent 预置一个组件（**不需要根集合**）。
//
// v0.56.69（用户第 3 条）：续跑（`Resume`）与"完成后接入"都是在会话**跑起来之前**就要把组件
// 写进清单的，而根集合要等 `PrepareProject` 才建（`run.go:160`）⇒ 那条路用这一格；
// 根等 `SetProjectRoot` 时一起进白名单。会话**跑起来之后**接进来的仍走 `AddComponent`
// （那条会顺手把根加进白名单，语义更紧）。
func (s *LiveSession) SeedComponent(component *pyjson.Object) bool {
	if component == nil {
		return false
	}
	s.attachMu.Lock()
	defer s.attachMu.Unlock()
	s.components = append(s.components, component)
	return true
}

// ── v0.56.77：交付面探针 + 勾选回传 ────────────────────────────────────────────

// approvalOutcome 是一次审批的**结局**（v0.56.79，见 `LiveSession.approvalOutcomes`）。
//
// `answered == false` = **没人应答**（超时 / 会话被取消）—— 与"用户点了拒绝"是两件事，
// 措辞上必须分开（"未经用户确认" vs "用户拒绝了"）。
type approvalOutcome struct {
	approved bool
	answered bool
}

// usesLocalPolicy 这条会话的审批是不是走**本地策略**（CLI / 远程宿主）。
//
// v0.56.79 拿它判"要不要起交付面观察者"：观察者会推一张 **Web UI 的卡片**，
// 而装了本地策略的会话（CLI / 远程宿主）**不该有 Web 卡片**（`approvalHandler` 的注释
// 写着同一件事）⇒ 那条路**根本不起观察者**，行为一个字不变。
func (s *LiveSession) usesLocalPolicy() bool { return s.policy != nil }

// recordApprovedPlan 记下"用户**批准过**的那份计划原文"（终局对账 C 的原料）。
//
// **只在获批且非空时写** —— 与 `agent.actions.go::onSubmitPlan` 给 `a.approvedPlan`
// 赋值的条件逐条一致（驳回 / 空计划都不算"进过用户眼前"）。被驳回**不覆盖**前一次获批的
// 那一份：用户看见过的东西不会因为后来的一次驳回就"没看见过"。
//
// 为什么这一格值得存在：C（终局对账）要判"某个探测到的交付单元到底有没有进过用户眼前"，
// 而**唯一证据**就是这份原文。web 层在 `RequestApproval` 里拿得到 `req.PlanSteps`，
// 于是不必去读 `internal/agent` 的未导出状态（`a.approvedPlan` 拿不到，也不该拿）。
func (s *LiveSession) recordApprovedPlan(planSteps []string) {
	if len(planSteps) == 0 {
		return
	}
	copied := make([]string, len(planSteps))
	copy(copied, planSteps)
	s.planMu.Lock()
	s.approvedPlan = copied
	s.hasApprovedPlan = true
	s.planMu.Unlock()
}

// ApprovedPlan 取"用户批准过的那份计划原文" + "本会话到底批过计划没有"。
//
// 第二个返回值是**必须**的：空计划原文与"压根没批过计划"是两件不同的事 ——
// 后者意味着**没有任何单元进过用户眼前**（这次事故的形状：会话里一条 `submit_plan` 都没有），
// 前者只是"批了一份没说范围的计划"。两个都算"没交代"，但混成一个 `len()==0` 会让
// 判据分不清"没批过"与"批了个空的"。
func (s *LiveSession) ApprovedPlan() []string {
	s.planMu.Lock()
	defer s.planMu.Unlock()
	out := make([]string, len(s.approvedPlan))
	copy(out, s.approvedPlan)
	return out
}

// planApproved 取"本会话到底批过计划没有"（加锁读；字段同名不便再起同名方法）。
//
// 零值 false = 没批过计划 = 探测到的一切都算未交付（这次事故的形状：会话里一条
// `submit_plan` 都没有）。终局摘要的收尾指向靠它：没批过就不许说「详见计划里」。
func (s *LiveSession) planApproved() bool {
	s.planMu.Lock()
	defer s.planMu.Unlock()
	return s.hasApprovedPlan
}

// declareApprovalOutcome 写下结局（**先到先算、只写一次**）。
//
// 为什么要"只写一次"：卡片刚挂上时先按"没人应答"记一笔（这是**兜底**，保证超时那条路
// 一定有一个诚实的结局），此后 `ResolveApproval` 里的那一笔要能**盖住**它 ——
// 用 `LoadOrStore` 的话顺序就反了：用户点得比兜底早时，真结局会被"没人应答"顶掉。
// 反过来（兜底盖住真结局）在这一层不会发生：兜底那一笔在**卡片注册之后、等待之前**写下，
// 而用户的应答只可能发生在那之后。
func (s *LiveSession) declareApprovalOutcome(reqID string, outcome approvalOutcome) {
	s.mu.Lock()
	if s.approvalOutcomes == nil {
		s.approvalOutcomes = map[string]*approvalOutcome{}
	}
	s.approvalOutcomes[reqID] = &outcome
	s.mu.Unlock()
}

// takeApprovalOutcome 取走结局（**取走语义**，与 `takeApprovalSelection` 同一形状）。
func (s *LiveSession) takeApprovalOutcome(reqID string) *approvalOutcome {
	s.mu.Lock()
	defer s.mu.Unlock()
	outcome := s.approvalOutcomes[reqID]
	delete(s.approvalOutcomes, reqID)
	return outcome
}

// SetScopeProbe 装"交付面探针"（`runSessionInner` 在接入项目之后调）。
//
// 探针只在**计划审批那一刻**被调用一次（结果缓存）—— 见 `LiveSession.scopeProbe` 的注释。
// **不装 = 一次都不调用**（CLI / 金标 / 单测），所以既有路径零行为变化。
func (s *LiveSession) SetScopeProbe(probe func() []*pyjson.Object) {
	s.scopeMu.Lock()
	s.scopeProbe = probe
	s.scopeMu.Unlock()
}

// SetScopeAttach 装「勾选后接进来」的实现（装配层在 `run.go` 里与 `SetScopeProbe` 相邻装）。
//
// 传 nil 或从不调用 ⇒ 勾选只产生一条「本次部署范围」消息（v0.56.77 至今的行为），
// 仓储的落位与登记不发生 —— CLI / 金标 / 单测走的就是这条。
func (s *LiveSession) SetScopeAttach(fn func(selected []string, units []*pyjson.Object) []*pyjson.Object) {
	s.scopeMu.Lock()
	s.scopeAttach = fn
	s.scopeMu.Unlock()
}

// attachScopeUnits 把「用户勾了的交付单元」交给接入口（**没装就什么都不做**），回接进来的组件。
//
// 取走语义与本类其余回调一致：勾选集合只喂一次。调用点只有两处（`scopewatch.go` 的
// scope 卡获批、`live.go` 的计划卡获批），它们各自都在「用户真的勾了东西」分支里。
func (s *LiveSession) attachScopeUnits(selected []string, units []*pyjson.Object) []*pyjson.Object {
	s.scopeMu.Lock()
	fn := s.scopeAttach
	s.scopeMu.Unlock()
	if fn == nil || len(selected) == 0 {
		return nil
	}
	return fn(selected, units)
}

// scopeUnitsOrNil 取"探测到的交付单元"（**首次调用现探、之后吃缓存**）。
//
// 探针为 nil、或探到空 ⇒ 回 nil ⇒ 卡片上那一格**根本不出现**（既有卡片键集合逐字节不变）。
func (s *LiveSession) scopeUnitsOrNil() []*pyjson.Object {
	s.scopeMu.Lock()
	defer s.scopeMu.Unlock()
	if s.scopeDone {
		return s.scopeUnits
	}
	if s.scopeProbe == nil {
		// ⚠ **还没装** ⇒ 不落"已探"标记：装了之后仍要探一次（"第一次调用就定终身"会把
		// 一个尚未装配的瞬态永久固化下来）。生产里探针在会话起跑时就装好了，这条只是兜底。
		return nil
	}
	s.scopeDone = true
	s.scopeUnits = s.scopeProbe()
	return s.scopeUnits
}

// ── v0.56.78：「打开应用」指向的端口（采集器）────────────────────────────────

// portCollector 取本会话的采集器（**没启用 ⇒ nil**）。
func (s *LiveSession) portCollector() *portCollector {
	s.portMu.Lock()
	defer s.portMu.Unlock()
	return s.portObserved
}

// ensurePortCollector 建/取本会话的采集器，并把一批候选先种进去。
//
// **幂等**：已经有了就只补种子（`runSessionInner` 里 `PrepareProject` 之后调一次，
// 而 agent 刷新过项目事实之后可能再调一次 —— 后一次只补新端口，不推翻既有顺序）。
func (s *LiveSession) ensurePortCollector(method string, seed []accessPointCandidate) *portCollector {
	s.portMu.Lock()
	collector := s.portObserved
	if collector == nil {
		collector = &portCollector{labels: map[int]string{}, schemes: map[int]string{}}
		s.portObserved = collector
	}
	if method != "" {
		collector.mu.Lock()
		collector.method = method
		collector.mu.Unlock()
	}
	s.portMu.Unlock()
	if len(seed) > 0 {
		collector.seedWith(seed)
	}
	return collector
}

// observeToolResult 把一次工具调用的结果交给采集器（**只读观察**，不改返回值）。
//
// 观察器（`portObserverRegistry`）在 `Execute` 原样拿到结果**之后**调它一次 —— 于是
// `ToolResult` 的内容与 `calls` 台账（`internal/tools` 域）都不受影响。
func (s *LiveSession) observeToolResult(name string, args *pyjson.Object, result tools.ToolResult) {
	// **没种也补一个**：生产路径上 `seedAccessPoints` 在跑 Agent 之前一定先调（见 `run.go`），
	// 这一句只是兜底 —— 观察到一个端口却因为"采集器还没建"把它丢掉，就是这次事故的同类。
	collector := s.ensurePortCollector("", nil)
	collector.observe(name, args, result)
	// v0.56.82：同一个只读观察点顺手记一笔"起中间件的 compose 命令"（见 `middleware.go`）——
	// 中间件容器的生命周期归 Docker（不是登记进程），不记下来「停止/启动」就永远带不上它们。
	s.observeMiddleware(name, args, result)
	// v0.56.79：顺手**叫醒**交付面观察者（只做加速、不承担判断 —— 它自己的定时器照跑，
	// 所以"探到非空只推一次"这件事仍然只有 watcher 一个落点）。没挂 ⇒ 什么都不做。
	if watcher := s.scopeWatcherHandle(); watcher != nil {
		watcher.nudge()
	}
}

// portObserverRegistry 是**只读观察**接缝：嵌 `agent.Registry` 的实现，只覆写 `Execute`。
//
// 用户报的现象（「打开应用」指到后端 API）与工具**执行结果**直接相关：只有"真跑通过"的
// 端口才值得给用户一个按钮（`accessPoints` 那句"拿不准就不给，绝不给点不开的链接"同一口径）。
// 于是这里先调原方法拿 `result`，**再只看不改地记一笔**，最后**原样返回** ——
//
//   - `Schemas()` / 其它方法全部**原样透传**（嵌进去的那一份说了算）；
//   - 不新增 `Emit`、不改 `ToolResult`（`internal/tools` 域的 `calls` 台账逐笔比对）；
//   - 没装观察器（`portObserved == nil`）⇒ `Execute` 与不包一模一样。
type portObserverRegistry struct {
	inner   agent.Registry
	session *LiveSession
}

func (r portObserverRegistry) Schemas() []any { return r.inner.Schemas() }

// Execute 先执行、后观察、**原样返回**（观察抛 panic 也不能影响工具结果）。
//
// ⚠ v0.56.85：**执行之前**多了一步"注入 compose 项目标签"（`injectMiddlewareProjectLabel`，
// 见 `middlewaregroup.go`）—— 这是本接缝对"只读"纪律的**唯一**一次突破，理由只有一条：
// Docker 标签**创建后不可改**（`docker update` 没有 `--label` 这个选项，实测回
// `unknown flag: --label`），所以"事后贴标签"这条路不存在，只能在创建容器的命令**跑之前**
// 把它塞进 argv。边界：只动 `exec_command` 的 `argv` 一格、只在 `docker run`/`docker create`
// 且 argv 里还没有那个标签、且 cwd 落在本会话根集合里时才动；`Execute` 的**返回值仍然原样透传**。
// 用户看得见的是**改过之后的** argv（审批卡取的是注入后分析出来的 `analysis.Display()`；
// transcript 的 `tool` 记录在工具返回之后序列化同一个对象）—— 细节见那个文件头。
func (r portObserverRegistry) Execute(name string, args *pyjson.Object,
	ctx *agent.Context) tools.ToolResult {
	// v0.56.104：**提问闸门**（用户第 1 条）。有一张"向用户提问"的卡还挂着时，
	// 连一个工具都不许起 —— 否则就是"卡片没人答、进程继续跑、又弹一张权限卡"的现场。
	// 这是 agent 每一次工具调用的唯一入口（`agent/actions.go` 的 `a.deps.Registry.Execute`）。
	r.session.AwaitUserQuestion()
	if r.session != nil && args != nil {
		func() {
			// 注入抛 panic 也**不能**影响工具结果（与下面那步观察同一条纪律）。
			defer func() { _ = recover() }()
			r.session.injectMiddlewareProjectLabel(name, args)
		}()
	}
	result := r.inner.Execute(name, args, ctx)
	if r.session != nil {
		func() {
			defer func() { _ = recover() }()
			r.session.observeToolResult(name, args, result)
		}()
	}
	return result
}

// SetApprovalSelection 记下"用户在计划审批卡上勾选的交付单元"。
//
// **为什么单开一个方法、不改 `ResolveApproval` 的签名**：那条签名被 `agentstdio` 的
// `approval.resolve` 协议（跨连接审批桥也走它）与金标冻着；本轮这个勾选是**界面独有**的加法，
// 不该把协议面一起拽动。
func (s *LiveSession) SetApprovalSelection(reqID string, selected []string) {
	if reqID == "" || len(selected) == 0 {
		return
	}
	s.mu.Lock()
	if s.approvalSelection == nil {
		s.approvalSelection = map[string][]string{}
	}
	s.approvalSelection[reqID] = selected
	s.mu.Unlock()
}

// takeApprovalSelection 取走某个 req_id 的勾选（**取走语义**：只喂一次，未批准也清掉不残留）。
func (s *LiveSession) takeApprovalSelection(reqID string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.approvalSelection[reqID]
	delete(s.approvalSelection, reqID)
	return out
}

// approvalSelectionMessage 拼"用户勾选的交付范围"那条系统消息（喂给模型，下一轮生效）。
//
// **未勾选的必须逐条点名** —— 只说勾了哪些，模型极可能按自己原来的想法把剩下的也做掉；
// 而这次事故的教训恰恰是"范围必须由用户拍板"。
func approvalSelectionMessage(selected []string, units []*pyjson.Object) string {
	lines := []string{"（系统）用户在批准计划时确认了**本次部署范围**（勾选的才做）："}
	for _, label := range selected {
		lines = append(lines, "  ✅ "+label)
	}
	excluded := []string{}
	for _, unit := range units {
		label := pyStrOr(objectField(unit, "label"))
		if label == "" {
			continue
		}
		hit := false
		for _, chosen := range selected {
			if chosen == label {
				hit = true
				break
			}
		}
		if !hit {
			excluded = append(excluded, label)
		}
	}
	if len(excluded) > 0 {
		lines = append(lines, "  ⏸ 用户**没有勾选**（本次不要部署它们）："+strings.Join(excluded, "、"))
	}
	lines = append(lines, "请严格按这个范围执行：没勾选的单元不要克隆、不要构建、不要启动；"+
		"终局报告里按这个范围如实列出（已做 / 未纳入 + 原因）。")
	return strings.Join(lines, "\n")
}

// PushUserMessage 把一条"用户消息"塞进待喂队列（Agent 每轮开工前抽干一次）。
func (s *LiveSession) PushUserMessage(text string) {
	if text == "" {
		return
	}
	s.attachMu.Lock()
	s.extraMsgs = append(s.extraMsgs, text)
	s.attachMu.Unlock()
}

// TakeUserMessages 抽干待喂队列（**抽干语义**：拿到就没了，不会每轮重复喂）。
//
// 这是 `agent.Context.ExtraMessages` 的实现：Agent 那边每轮调一次。
//
// v0.56.104：**先过提问闸门**（`AwaitUserQuestion`）—— 有一张"向用户提问"的卡还挂着时，
// agent 的主循环就停在这一句上（这是它每轮唯一必经的抽干口）。理由与三处取舍见
// `LiveSession.questionMu` 那一段注释；用户原话是「提问的卡片并没有进行阻塞」。
func (s *LiveSession) TakeUserMessages() []string {
	s.AwaitUserQuestion()
	s.attachMu.Lock()
	defer s.attachMu.Unlock()
	if len(s.extraMsgs) == 0 {
		return nil
	}
	out := s.extraMsgs
	s.extraMsgs = nil
	return out
}

// BeginUserQuestion 登记"有一张向用户提问的卡**已经挂出去**了"，并让 agent 停在闸门前。
//
// 返回 false = 已经有一张挂着（不嵌套：先发的那一张负责收尾），调用方**不要**再 End。
// 发卡方（目前只有 `scopewatch.go::fire`）必须在发卡**之前**调它 —— 之后 agent 的每一次
// `TakeUserMessages` / `Execute` 都会等 `EndUserQuestion`。
func (s *LiveSession) BeginUserQuestion() bool {
	if s == nil {
		return false
	}
	s.questionMu.Lock()
	defer s.questionMu.Unlock()
	if s.questionOpen {
		return false
	}
	s.questionOpen = true
	s.questionWaiters = make(chan struct{})
	return true
}

// EndUserQuestion 宣告"那张提问卡有结局了"（勾选 / 拒绝 / 超时三档都算结局）⇒ 放行等待方。
//
// 幂等：没有挂着的卡时是空操作（避免调用方漏配 Begin 时 panic 在 close 上）。
func (s *LiveSession) EndUserQuestion() {
	if s == nil {
		return
	}
	s.questionMu.Lock()
	defer s.questionMu.Unlock()
	if !s.questionOpen {
		return
	}
	s.questionOpen = false
	if s.questionWaiters != nil {
		close(s.questionWaiters)
		s.questionWaiters = nil
	}
}

// AwaitUserQuestion 在"提问卡还挂着"时阻塞；没有挂着的卡就是一次空操作（立即返回）。
//
// 取消也放行：`cancelCh` 关闭时返回，让主循环走它自己那条"会话已被用户取消"的出口。
// 用循环而不是单次 select，是为了在"刚放行、紧接着又挂上第二张"时仍然正确。
func (s *LiveSession) AwaitUserQuestion() {
	if s == nil {
		return
	}
	for {
		s.questionMu.Lock()
		open, waiters := s.questionOpen, s.questionWaiters
		s.questionMu.Unlock()
		if !open {
			return
		}
		if waiters == nil {
			// 竞态兜底：`BeginUserQuestion` 与 `EndUserQuestion` 之间只可能落在这里的
			// 一瞬间（`questionOpen` 与 `questionWaiters` 同锁写入，正常到不了）。
			continue
		}
		select {
		case <-waiters:
		case <-s.cancelCh:
			return
		}
	}
}

// NewLiveSession 造一条**还没跑**的活会话（对应 `SessionWorker(...)` 的构造）。
//
// `timeoutS` ≤ 0 用参考实现的默认 300s；`heartbeatS` ≤ 0 用 5s
// （参考实现从 `app_cfg["approval"]` 读这两个值）。
func NewLiveSession(id, location, mission string, options *pyjson.Object,
	resumeOf *pyjson.Object, config map[string]any) *LiveSession {
	timeout, heartbeat := 300.0, 5.0
	if section, ok := config["approval"].(map[string]any); ok {
		if value, ok := section["timeout_s"]; ok {
			timeout = pyFloatOrZero(value)
		}
		if value, ok := section["heartbeat_s"]; ok {
			heartbeat = pyFloatOrZero(value)
		}
	}
	if heartbeat < 0.05 {
		heartbeat = 0.05
	}
	bus := events.NewBus()
	session := &LiveSession{
		ID:              id,
		Location:        location,
		Mission:         mission,
		DeployOptions:   options,
		ResumeOf:        resumeOf,
		AppConfig:       config,
		Bus:             bus,
		queue:           httpapi.NewEventQueue(),
		cancelCh:        make(chan struct{}),
		approvalWaiters: map[string]chan struct{}{},
		approvalResults: map[string]bool{},
		approvalCurrent: map[string]*pyjson.Object{},
		// v0.56.79：审批**结局**（"没人应答" vs "用户点了拒绝" —— 措辞必须分开）。
		approvalOutcomes: map[string]*approvalOutcome{},
		budgetChoices:    map[string]string{},
		budgetPending:    map[string]*pyjson.Object{},
		AwaitApproval:    defaultAwaitApproval,
		timeoutS:         timeout,
		heartbeatS:       heartbeat,
	}
	return session
}

// SetRunner 装上"跑一遍"的实现（装配点；没装 → `Start` 当场 panic 点名）。
func (s *LiveSession) SetRunner(runner Runner) {
	s.runner = runner
}

// SetLocalPolicy 装**本地策略**（终端 / 远程宿主的审批与预算）。
//
// 装了之后：`approvalHandler` / `budgetHandler` 都返回本地策略 —— Web 审批桥那两条
// （`RequestApproval` / `RequestBudget`）在这条会话上**一次都不会被调用**（也就不会推
// `approval_request` 卡片、不会等 300 秒）。没装（零值）= Web 形态，行为一个字不变。
func (s *LiveSession) SetLocalPolicy(policy LocalPolicy) {
	policy = policy.Require()
	s.policy = &policy
}

// approvalHandler 取这条会话的审批出口：**本地策略优先**，没装才走 Web 审批桥
// （参考实现 `_run_diagnose` 的 `ctx.request_approval = approver` vs
// `SessionWorker.request_approval` 的两条路）。
func (s *LiveSession) approvalHandler() func(tools.ApprovalRequest) bool {
	if s.policy != nil {
		return s.policy.Approve
	}
	return s.RequestApproval
}

// JiuwenApproval is the narrow bridge from an already-analyzed MCP T2/T3
// request to this session's existing browser card. Tool execution remains in
// deployfix-mcp; this method only returns the user's decision.
func (s *LiveSession) JiuwenApproval(request jiuwenbridge.RequestApproval) bool {
	return s.approvalHandler()(tools.ApprovalRequest{
		Kind: request.Kind, Tier: request.Tier, Danger: request.Danger,
		Description: request.Description, Command: request.Command,
		Diff: request.Diff,
	})
}

// budgetHandler 取这条会话的预算出口（本地策略优先）。
func (s *LiveSession) budgetHandler() func(*pyjson.Object) string {
	if s.policy != nil {
		return s.policy.BudgetChoice
	}
	return s.RequestBudget
}

// lateBudgetHandler 取"迟到选择"的出口。
//
// **本地形态回 nil**：参考实现里 CLI 的 `ToolContext` **没有** `take_budget_choice`
// （`core/agent.py:531` 是 `getattr(self.ctx, "take_budget_choice", None)` ⇒ CLI 侧恒 None），
// 而 `agent.takeLateBudgetChoice` 对 nil 钩子的行为是"没有迟到选择"（回 ""）—— 逐字同形。
func (s *LiveSession) lateBudgetHandler() func() string {
	if s.policy != nil {
		return nil
	}
	return s.TakeBudgetChoice
}

// Queue 把事件队列交出去（SSE 那条路：`httpapi.Deps.SessionEvents`）。
func (s *LiveSession) Queue() *httpapi.EventQueue { return s.queue }

// SessionDir 这条会话的目录（`<Home>/sessions/<ID>`）。
//
// **与 `agent.SessionDirOf(home, id)` / `Workers.SessionDir(id)` 逐字节同形**（三处一份语义，
// 真机验收 `acceptance/62` ②.5 现算对账）。`Home` 没填（Web 形态）时退回 `Workers` 的口径。
func (s *LiveSession) SessionDir() string {
	return LocalSessionDirOf(s.Home, s.ID)
}

// Report 终局报告（`agent.Report`；未结束 / 不是真跑过 → nil）。
//
// **为什么要有它**：`ui.RenderReport(console, report)` 要的是原始 `agent.Report`
// （`FinalState` / `Summary` / `Usage` / `ToolCalls` / `Iterations` / `SessionID`），
// 而 `Result()` 是折给 Web 前端看的 5 键 dict —— 两者**不是**一个对象。
func (s *LiveSession) Report() *agent.Report {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.report
}

// setReport 留终局报告（`run.go` 的 Runner 在 `agent.Run` 返回后调）。
func (s *LiveSession) setReport(report *agent.Report) {
	s.mu.Lock()
	s.report = report
	s.mu.Unlock()
}

// SubscribeBus 把事件总线接到队列上（参考实现 `_subscribe_bus`：**只订阅一次**）。
//
// 那条 `tool_call` 的 `tool_index` 是"第几次工具调用"（v0.56.48：前端拿它去拉
// `logs/NNN-*-run.out`，编号必须同源）。
func (s *LiveSession) SubscribeBus() {
	s.Bus.Subscribe(func(event events.Event) {
		payload := copyObject(event.Payload)
		if event.Type == "tool_call" {
			s.mu.Lock()
			s.toolCount++
			index := s.toolCount
			s.mu.Unlock()
			payload.Set("tool_index", index)
		}
		s.Push(event.Type, payload)
	})
}

// Push 推一条事件（`_push`：`seq` 自增追加）。
func (s *LiveSession) Push(kind string, payload *pyjson.Object) {
	s.queue.Push(kind, payload)
}

// Start 起后台 goroutine（`start()`）。
//
// **没装 Runner = 装配错误**：这里当场 panic 点名，绝不"起了个什么都没做的会话"
// （§10.4 第 75 / 162 条：未迁移要响亮，不要静默降级）。
func (s *LiveSession) Start() {
	if s.runner == nil {
		panic("web: LiveSession 没装 Runner（`SetRunner`）—— 起了会话也不会跑任何判据")
	}
	go func() { s.RunToCompletion() }()
}

// RunToCompletion 把这条会话**同步跑到终态**（本地 / 前台形态；`Start` 的同步兄弟）。
//
// 与 `Start` 的唯一区别是**不另起 goroutine**：CLI 是前台命令（与 `web` / `agent --stdio`
// 同一档），事件由订阅者（`ui.MakeRenderers`）**同步**消费；返回的就是 `Result()`。
// 跑完照 Web 形态收尾（`Finish`：落 `result` + 推 `session_done` + 关队列）。
//
// **没装 Runner = 装配错误**（与 `Start` 同一条纪律，同一条文案）。
func (s *LiveSession) RunToCompletion() *pyjson.Object {
	if s.runner == nil {
		panic("web: LiveSession 没装 Runner（`SetRunner`）—— 起了会话也不会跑任何判据")
	}
	result := s.runner(s)
	if result == nil {
		result = pyjson.NewObjectFrom(
			pyjson.F("state", "ERROR"),
			pyjson.F("summary", "内部错误终止: Runner 没有返回结果"),
			pyjson.F("iterations", 0), pyjson.F("tool_calls", 0))
	}
	s.Finish(result)
	return result
}

// Finish 落终局并收尾（参考实现 `_run` 的 `finally`：`done=True` + `session_done` 帧）。
//
// `Start` 在 Runner 返回后调它；单测/验收也可以**显式**调它来预置一个"已结束的活会话"
// （SSE 的有限帧序列就是这么冻住的 —— 不起 goroutine，帧序完全确定）。
func (s *LiveSession) Finish(result *pyjson.Object) {
	s.mu.Lock()
	s.result = result
	s.done = true
	s.mu.Unlock()
	s.Push("session_done", result)
	s.queue.Close()
}

// Done 会话是否结束（`worker.done`）。
func (s *LiveSession) Done() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.done
}

// TimeoutS / HeartbeatS 是审批等待的两个窗口（`worker.timeout_s` / `worker.heartbeat_s`）。
func (s *LiveSession) TimeoutS() float64   { return s.timeoutS }
func (s *LiveSession) HeartbeatS() float64 { return s.heartbeatS }

// AdoptApprovalCard 把一张审批卡挂进未决清单（参考实现的 `_approval_current[id]`），
// 返回它的应答通道。与 `httpapi.ProgressJobs.Adopt` 同一手法，两处真实需求：
// ① 装配方要把"别的地方已经在等的审批"接进这条桥；
// ② 单测/验收要预置**确定性**的未决状态（`pending()` 的形状才冻得住）。
// 生产的正常路径永远是 `RequestApproval`。
func (s *LiveSession) AdoptApprovalCard(card *pyjson.Object) chan struct{} {
	reqID := ""
	if card != nil {
		if value, present := card.Get("req_id"); present {
			reqID = pyTextValue(value)
		}
	}
	if reqID == "" {
		reqID = s.newRequestID()
		if card == nil {
			card = pyjson.NewObject()
		}
		card.Set("req_id", reqID)
	}
	waiter := make(chan struct{})
	s.mu.Lock()
	s.approvalCurrent[reqID] = card
	s.approvalOrder = append(s.approvalOrder, reqID)
	s.approvalWaiters[reqID] = waiter
	s.mu.Unlock()
	return waiter
}

// Cancelled 是否被用户主动取消（终局标记用）。
func (s *LiveSession) Cancelled() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cancelled
}

// Result 终局结果（未结束 → nil；`GET /api/sessions/{id}` 的活会话分支直接回它）。
func (s *LiveSession) Result() *pyjson.Object {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.result
}

// Status 是 `GET /api/sessions/{id}` 命中活会话时的响应体
// （`{"session_id", "done", "result"}` —— **键序是契约**）。
func (s *LiveSession) Status() *pyjson.Object {
	s.mu.Lock()
	result := s.result
	done := s.done
	s.mu.Unlock()
	var value any
	if result != nil {
		value = result
	}
	return pyjson.NewObjectFrom(
		pyjson.F("session_id", s.ID),
		pyjson.F("done", done),
		pyjson.F("result", value),
	)
}

// ── 审批桥（供工具层调用；阻塞至前端决策 / 超时 / 取消）────────────────────────

// RequestApproval 复刻 `request_approval(req)`：推卡片 → 分片等待（每片推心跳）→
// 超时按拒绝、取消按拒绝并标注 `cancelled`。
//
// v0.56.79：实现搬到 `RequestApprovalChecked`（它多一个"这张卡带哪一批交付单元"的回调），
// 这一格**签名与语义一个字没动** —— 既有调用方（`internal/agent` 的计划审批、
// 工具层的命令审批）走的就是这里。
func (s *LiveSession) RequestApproval(req tools.ApprovalRequest) bool {
	approved, _, _ := s.RequestApprovalChecked(req, nil)
	return approved
}

// RequestApprovalChecked 是 `RequestApproval` 的**带结局**版本（v0.56.79）。
//
// 两处加法（都不碰协议面、不碰金标）：
//
//	① `scopeUnits` 非 nil ⇒ 卡片上按**这一批**加 `scope_units`（**空则不加键**）。
//	   为什么不能只靠 `req.Kind` 判：`live.go` 里那一格（v0.56.77）读的是**计划探针**
//	   （`scopeUnitsOrNil`），而 v0.56.79 的 `scope` 卡要的是**会话中途探索到的那一批** ——
//	   两者来源不同，混用会让"起跑时目录还空着"的会话又拿不到勾选框。
//	② 结局（`approvalOutcome`）**在卡片注册之后、等待之前**写一笔兜底：
//	   `answered=false`。用户真答了会被 `ResolveApproval` 那一笔盖掉（见 `declareApprovalOutcome`）。
//	   为什么要兜底：`RequestApproval` 只回 bool，"超时没人答"与"用户点了拒绝"在返回面上
//	   长得一样 —— 而 v0.56.79 那条消息（"未经用户确认"）**必须**把这两件事分开说。
//
// 第三个返回值是**这张卡的勾选**（`selected`）—— 勾选在 `RequestApproval` 里是"取走"的，
// 只有发起方（`scopewatch.go`）需要它，所以放在这一格返回，而不是让调用方再去猜。
func (s *LiveSession) RequestApprovalChecked(req tools.ApprovalRequest,
	scopeUnits func() []*pyjson.Object) (bool, *approvalOutcome, []string) {
	if s.isCancelled() {
		return false, &approvalOutcome{}, nil
	}
	reqID := s.newRequestID()
	command := req.Command
	// v0.56.77：**计划审批那一刻**现探一次交付面（源码这时才真的在手上 —— 见 `scopeProbe`
	// 的注释），探到才往卡片上加 `scope_units`，界面据此渲染勾选框。
	// **非空才加键** ⇒ 既有 `webapi` 金标（审批卡 8 键）逐字节不变；探针没装 ⇒ 一次都不调。
	scopePayload := []any{}
	if scopeUnits != nil {
		for _, unit := range scopeUnits() {
			scopePayload = append(scopePayload, unit)
		}
	} else if req.Kind == "plan" {
		// v0.56.79：**计划卡照旧**走计划探针；`scope` 卡走上面那条回调。
		// `plan` 之外、又没给回调 ⇒ 一律按空处理（既有行为：那一格不出现）。
		for _, unit := range s.scopeUnitsOrNil() {
			scopePayload = append(scopePayload, unit)
		}
	}
	s.mu.Lock()
	s.approvalCurrent[reqID] = pyjson.NewObjectFrom(
		pyjson.F("req_id", reqID),
		pyjson.F("kind", req.Kind),
		pyjson.F("tier", req.Tier),
		pyjson.F("danger", req.Danger),
		pyjson.F("description", req.Description),
		pyjson.F("command", command),
		pyjson.F("diff", pytext.TruncateRunes(req.Diff, 4000)),
		pyjson.F("plan_steps", pyjson.AsList(req.PlanSteps)),
	)
	// v0.56.108（P1-⑩）：模型给了"怎么验证"才加这一格（空串时不出现 —— 与
	// `scope_units` 同一口径：没有的东西不要在卡片上占一格）。
	if req.PlanVerification != "" {
		s.approvalCurrent[reqID].Set("plan_verification", req.PlanVerification)
	}
	if len(scopePayload) > 0 { // 非空才加：空清单时这一格**根本不出现**
		s.approvalCurrent[reqID].Set("scope_units", scopePayload)
	}
	s.approvalOrder = append(s.approvalOrder, reqID)
	card := s.approvalCurrent[reqID]
	waiter := make(chan struct{})
	s.approvalWaiters[reqID] = waiter
	s.mu.Unlock()
	s.Push("approval_request", card)
	// **兜底结局**（卡片已经挂上、还没开始等）：没人应答就是这一笔。
	s.declareApprovalOutcome(reqID, approvalOutcome{approved: false, answered: false})

	limit := s.timeoutS
	if limit < 0 {
		limit = 0
	}
	waited := 0.0
	for {
		slice := s.heartbeatS
		if limit > 0 {
			remaining := limit - waited
			slice = s.heartbeatS
			if remaining < slice {
				slice = remaining
			}
			if slice < 0.05 {
				slice = 0.05
			}
		}
		ready := s.AwaitApproval(s, reqID, slice)
		waited += slice
		if ready || s.isCancelled() {
			break
		}
		if limit > 0 && waited >= limit {
			break
		}
		if limit > 0 && limit-waited <= 30 {
			s.Push("state_warning", pyjson.NewObjectFrom(pyjson.F("message",
				"审批等待已 "+itoa(int(waited))+"s，还有 "+itoa(int(limit-waited))+
					"s 就超时（超时按拒绝处理）——请到对话区点一下确认卡")))
		}
		remainingS := 0
		if limit > 0 {
			remainingS = int(limit - waited)
		}
		s.Push("waiting", pyjson.NewObjectFrom(
			pyjson.F("req_id", reqID), pyjson.F("kind", "approval"),
			pyjson.F("elapsed_s", int(waited)), pyjson.F("timeout_s", int(limit)),
			pyjson.F("remaining_s", remainingS),
			pyjson.F("command", command)))
	}
	s.mu.Lock()
	approved, answered := s.approvalResults[reqID]
	delete(s.approvalResults, reqID)
	delete(s.approvalWaiters, reqID)
	delete(s.approvalCurrent, reqID)
	s.approvalOrder = removeString(s.approvalOrder, reqID)
	s.mu.Unlock()
	// v0.56.77：把"用户勾了哪些"取走（**未批准也取走** ⇒ 不残留）。
	// `agentstdio` 的 `approval.resolve` 不带勾选 ⇒ 这里恒为空 ⇒ 协议面零变化。
	selection := s.takeApprovalSelection(reqID)
	// v0.56.79：结局（**先取兜底那一笔**，下面是真结局时覆盖它）。
	outcome := s.takeApprovalOutcome(reqID)
	if outcome == nil {
		outcome = &approvalOutcome{}
	}
	outcome.approved = approved
	outcome.answered = answered
	// v0.56.79：**计划卡获批**时把这份计划原文记下来（终局对账 C 的唯一证据来源）。
	//
	// 位置有意为之：必须在等待**结束之后**（`approved` 这时才拿到），且只在
	// `kind == "plan"` 上认 —— `scope` 卡也带 `plan_steps`，但那是**提示文案**不是计划；
	// 把它当计划记下去，会让"没交计划"的会话误判成"批过计划"（那正是这次事故的形状）。
	// 放在两条"没人应答 / 被取消"的 return **之前**：`approved` 为 false 时它是空操作。
	if approved && req.Kind == "plan" {
		s.recordApprovedPlan(req.PlanSteps)
	}
	if !answered { // 没人应答 → 真超时
		s.Push("approval_result", pyjson.NewObjectFrom(
			pyjson.F("req_id", reqID), pyjson.F("approved", false),
			pyjson.F("timeout", true), pyjson.F("cancelled", s.isCancelled())))
		return false, outcome, selection
	}
	if s.isCancelled() && !approved {
		s.Push("approval_result", pyjson.NewObjectFrom(
			pyjson.F("req_id", reqID), pyjson.F("approved", false),
			pyjson.F("cancelled", true)))
		return false, outcome, selection
	}
	// v0.56.190：**提问卡（`ask_user`）的答案不走这条路** —— 它不是"用户勾了交付范围"，
	// 而是一句自由文本答案，由 `AskUser` 自己取走并回给模型（见那里的注释）。
	// 两处都发会让模型同时收到"用户在批准计划时确认了范围"和"用户回答了你的提问"，
	// 前者是假话（这次压根没有计划）。
	if approved && len(selection) > 0 && scopeUnits == nil && req.Kind != "question" {
		// 用户勾过的范围**必须传到模型手上**，否则它按自己原来的想法把没勾的也做掉 ——
		// 走既有的"中途插话"通道（Agent 每轮开工前抽干一次）。
		//
		// ⚠ v0.56.79：**只给"计划卡"那一类发**（`scopeUnits == nil` 时才是它）。
		// `scope` 卡那一批勾选由**发起方**（`scopewatch.go` 的 `scopeDecisionMessage`）报 ——
		// 两处都发会让同一个勾选集合喂两遍，而且两边对"未勾选"的措辞口径不同（第 198 条）。
		s.PushUserMessage(approvalSelectionMessage(selection, s.scopeUnitsOrNil()))
	}
	return approved, outcome, selection
}

// ResolveApproval 复刻 `resolve_approval`：只认**挂起中**的 req_id。
func (s *LiveSession) ResolveApproval(reqID string, approved bool) bool {
	s.mu.Lock()
	waiter, present := s.approvalWaiters[reqID]
	if !present {
		s.mu.Unlock()
		return false
	}
	s.approvalResults[reqID] = approved
	delete(s.approvalCurrent, reqID)
	s.approvalOrder = removeString(s.approvalOrder, reqID)
	// v0.56.79：用户**真的答了** ⇒ 结局记成"有人应答"（盖掉卡片挂上时那一笔兜底）。
	// 顺序上安全：兜底那一笔在 `RequestApprovalChecked` 里**卡片注册之后、等待之前**写下，
	// 而这条路径只可能在卡片挂上之后被调到。
	s.approvalOutcomes[reqID] = &approvalOutcome{approved: approved, answered: true}
	s.mu.Unlock()
	close(waiter)
	s.Push("approval_result", pyjson.NewObjectFrom(
		pyjson.F("req_id", reqID), pyjson.F("approved", approved)))
	return true
}

// AskUser 是 `ask_user` 工具的应答器（v0.56.190）：**推一张卡，阻塞等用户回答一句话**。
//
// 为什么复用审批那条通道而不是新造一套事件：
//
//	① 前端已经有一套"卡片挂着 → 用户点了 → POST /approve → 等待方醒来"的完整链路
//	   （含超时、取消、重连时 `GET /pending` 重建卡片）。新造一套等于把这三件事重写一遍。
//	② agent 的**提问闸门**（`BeginUserQuestion`/`EndUserQuestion`）本来就挂在这条路上 ——
//	   卡片挂着时 agent 的每轮 `TakeUserMessages` 与每次工具 `Execute` 都会停住。
//
// 与审批卡的**两处差别**（都靠 `Kind == "question"` 区分）：
//
//	· 答案不是一个 bool，而是**自由文本**（或用户点了某个候选）⇒ 走 `approvalSelection`
//	  那条"字符串数组"的通道回传，这里取第一条（前端只会放一条）；
//	· `approved` 的语义改成"**用户答了**"：点候选/输入文字 = true，点跳过 = false。
//
// 返回 `(answer, answered)`：`answered == false` 覆盖"超时 / 取消 / 用户点跳过"三种，
// 与"用户答了个空串"分开（后者也是 answered=true）。
func (s *LiveSession) AskUser(question string, options []string) (string, bool) {
	if s == nil || s.isCancelled() {
		return "", false
	}
	// 闸门先挂上：卡片发出去之前就挡住 agent（`onAskUser` 此刻还在这张卡里等，但
	// watcher / 别的 goroutine 触发的工具调用必须一起停住 —— 与 scope 卡同一条纪律）。
	if s.BeginUserQuestion() {
		defer s.EndUserQuestion()
	}
	// 候选答案走 `PlanSteps`（前端按 `kind == "question"` 把它渲染成可点的候选按钮，
	// 而**不是**计划步骤的 <pre>）；问题本身走 `Description`。
	approved, _, selection := s.RequestApprovalChecked(tools.ApprovalRequest{
		Kind:        "question",
		Description: question,
		PlanSteps:   options,
	}, nil)
	if !approved || len(selection) == 0 {
		return "", false
	}
	return selection[0], true
}

// ── 预算检查点桥（v0.47.0；**非阻塞**，D16）──────────────────────────────────

// RequestBudget 复刻 `request_budget(info)`：推卡片并**立刻**返回 `continue`。
func (s *LiveSession) RequestBudget(info *pyjson.Object) string {
	if s.isCancelled() {
		return "stop"
	}
	reqID := s.newRequestID()
	payload := copyObject(info)
	payload.Set("req_id", reqID)
	payload.Set("kind", "budget")
	payload.Set("choices", []any{"continue", "close", "stop"})
	payload.Set("nonblocking", true)
	s.mu.Lock()
	s.budgetPending[reqID] = payload
	s.budgetOrder = append(s.budgetOrder, reqID)
	s.budgetRecent = append(s.budgetRecent, reqID)
	if len(s.budgetRecent) > 20 {
		s.budgetRecent = s.budgetRecent[len(s.budgetRecent)-20:]
	}
	s.mu.Unlock()
	s.Push("budget_request", payload)
	return "continue"
}

// TakeBudgetChoice 复刻 `take_budget_choice()`：取走"迟到"的选择（没有 → `""`），
// 同时让没被回答的询问卡过期（否则「待确认」徽标会一直亮着 —— 那是在撒谎）。
func (s *LiveSession) TakeBudgetChoice() string {
	s.mu.Lock()
	s.budgetPending = map[string]*pyjson.Object{}
	s.budgetOrder = nil
	if len(s.budgetChoices) == 0 {
		s.mu.Unlock()
		return ""
	}
	// `next(iter(self._budget_choices))` = **最早被回答**的那一条（dict 插入序）——
	// 所以这里必须用"回答顺序"而不是"发卡顺序"。
	reqID := ""
	for _, key := range s.budgetChoiceSeq {
		if _, present := s.budgetChoices[key]; present {
			reqID = key
			break
		}
	}
	if reqID == "" {
		s.mu.Unlock()
		return ""
	}
	choice := s.budgetChoices[reqID]
	delete(s.budgetChoices, reqID)
	s.budgetChoiceSeq = removeString(s.budgetChoiceSeq, reqID)
	s.budgetRecent = removeString(s.budgetRecent, reqID)
	s.mu.Unlock()
	if choice == "close" || choice == "stop" {
		s.Push("budget_result", pyjson.NewObjectFrom(
			pyjson.F("req_id", reqID), pyjson.F("choice", choice), pyjson.F("late", true)))
		return choice
	}
	return ""
}

// ResolveBudget 复刻 `resolve_budget`：只接受"真实发过的询问"（伪造/太老 → false → 409）。
func (s *LiveSession) ResolveBudget(reqID string, choice string) bool {
	s.mu.Lock()
	_, pending := s.budgetPending[reqID]
	if !pending && !slices.Contains(s.budgetRecent, reqID) {
		s.mu.Unlock()
		return false
	}
	s.budgetChoices[reqID] = choice
	if !slices.Contains(s.budgetChoiceSeq, reqID) {
		s.budgetChoiceSeq = append(s.budgetChoiceSeq, reqID)
	}
	delete(s.budgetPending, reqID)
	s.budgetOrder = removeString(s.budgetOrder, reqID)
	waiter, hasWaiter := s.approvalWaiters[reqID]
	delete(s.approvalWaiters, reqID)
	s.mu.Unlock()
	if hasWaiter {
		close(waiter) // 兼容仍在阻塞等待的调用方（CLI / 测试替身）
	}
	return true
}

// Pending 复刻 `pending()`：当前**未决**的询问（审批 + 预算）—— 界面重连时据此重建卡片。
//
// 键序：`session_id / approvals / budgets / count / done`（**契约**）。
func (s *LiveSession) Pending() *pyjson.Object {
	s.mu.Lock()
	approvals := make([]any, 0, len(s.approvalOrder))
	for _, reqID := range s.approvalOrder {
		if card, present := s.approvalCurrent[reqID]; present {
			approvals = append(approvals, copyObject(card))
		}
	}
	budgets := make([]any, 0, len(s.budgetOrder))
	for _, reqID := range s.budgetOrder {
		if card, present := s.budgetPending[reqID]; present {
			budgets = append(budgets, copyObject(card))
		}
	}
	done := s.done
	s.mu.Unlock()
	return pyjson.NewObjectFrom(
		pyjson.F("session_id", s.ID),
		pyjson.F("approvals", approvals),
		pyjson.F("budgets", budgets),
		pyjson.F("count", len(approvals)+len(budgets)),
		pyjson.F("done", done),
	)
}

// PendingCount 只取"未决个数"（`GET /api/sessions` 的 `waiting` 徽标用它）。
func (s *LiveSession) PendingCount() int {
	value, _ := s.Pending().Get("count")
	return pyIntOrZero(value)
}

// Cancel 复刻 `cancel()`：置标志 + 解除所有挂起审批 + 通知前端。
func (s *LiveSession) Cancel() bool {
	s.mu.Lock()
	if s.done || s.cancelled {
		cancelled := s.cancelled
		s.mu.Unlock()
		return cancelled
	}
	s.cancelled = true
	waiters := make([]chan struct{}, 0, len(s.approvalWaiters))
	for reqID, waiter := range s.approvalWaiters {
		s.approvalResults[reqID] = false
		waiters = append(waiters, waiter)
	}
	s.approvalWaiters = map[string]chan struct{}{}
	close(s.cancelCh)
	s.mu.Unlock()
	for _, waiter := range waiters {
		close(waiter)
	}
	s.Push("session_cancelled", pyjson.NewObject())
	return true
}

// ── 内部 ───────────────────────────────────────────────────────────────────

func (s *LiveSession) isCancelled() bool {
	select {
	case <-s.cancelCh:
		return true
	default:
		return false
	}
}

// CancelSignal 是本会话的取消通道（v0.56.109，架构审查 P0-①）。
//
// 通道在 `NewLiveSession` 建好、由 `Cancel()` close，此后**永不重建** ⇒ 直接返回它是安全的
// （不需要 `mu`）。给 `agent.SystemOptions.Cancel` 用：一路传到 `llm.Gateway.Cancel`，
// 于是"用户点停止 → 在途的那次 LLM 出网立刻返回"。
func (s *LiveSession) CancelSignal() <-chan struct{} {
	return s.cancelCh
}

// newRequestID 复刻 `uuid.uuid4().hex[:10]`（交给装配方注入，金标才能可复现）。
func (s *LiveSession) newRequestID() string {
	if s.NewRequestID != nil {
		return s.NewRequestID()
	}
	return randomHex(10)
}

// defaultAwaitApproval 是生产等待：直接等应答通道 / 取消 / 这一片超时。
func defaultAwaitApproval(session *LiveSession, reqID string, sliceSeconds float64) bool {
	session.mu.Lock()
	waiter := session.approvalWaiters[reqID]
	cancel := session.cancelCh
	session.mu.Unlock()
	if waiter == nil {
		return true
	}
	timer := time.NewTimer(time.Duration(sliceSeconds * float64(time.Second)))
	defer timer.Stop()
	select {
	case <-waiter:
		return true
	case <-cancel:
		return true
	case <-timer.C:
		return false
	}
}

// copyObject 复刻 `dict(payload or {})`（浅拷贝，**键序保留**）。
func copyObject(source *pyjson.Object) *pyjson.Object {
	out := pyjson.NewObject()
	if source == nil {
		return out
	}
	for _, field := range source.Fields() {
		out.Set(field.Key, field.Value)
	}
	return out
}

func removeString(items []string, want string) []string {
	out := items[:0]
	for _, item := range items {
		if item != want {
			out = append(out, item)
		}
	}
	return out
}
