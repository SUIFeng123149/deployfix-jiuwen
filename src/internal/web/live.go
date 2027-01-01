package web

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

type Runner func(session *LiveSession) *pyjson.Object

// LiveSession 一条活会话。
type LiveSession struct {
	// ID 会话 id（`s` + 10 位十六进制）。
	ID   string
	Home string
	// Location 项目位置（目录或 git URL）。
	Location   string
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
	policy *LocalPolicy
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

	NewRequestID func() string

	AwaitApproval func(session *LiveSession, reqID string, sliceSeconds float64) bool

	timeoutS   float64
	heartbeatS float64

	attachMu sync.Mutex
	// rootSet 本会话的根集合（`exec_command` 的 cwd 白名单）；接入项目后建。
	rootSet     *tools.RootSet
	projectRoot string
	// components 主项目之外的组件（保序 = 接入顺序）。
	components []*pyjson.Object
	// extraMsgs 待喂给 Agent 的"用户消息"（抽干语义）。
	extraMsgs []string

	questionMu      sync.Mutex
	questionOpen    bool
	questionWaiters chan struct{}

	scopeMu           sync.Mutex
	scopeProbe        func() []*pyjson.Object
	scopeUnits        []*pyjson.Object
	scopeDone         bool
	scopeAttach       func(selected []string, units []*pyjson.Object) []*pyjson.Object
	approvalSelection map[string][]string

	approvalOutcomes map[string]*approvalOutcome

	planMu          sync.Mutex
	approvedPlan    []string
	hasApprovedPlan bool

	portMu       sync.Mutex
	portObserved *portCollector

	mwMu               sync.Mutex
	middlewareObserved *middlewareCollector

	scopeWatchMu sync.Mutex
	scopeWatcher *scopeWatcher
}

func (s *LiveSession) AttachScopeWatcher(watcher *scopeWatcher) {
	s.scopeWatchMu.Lock()
	s.scopeWatcher = watcher
	s.scopeWatchMu.Unlock()
}

func (s *LiveSession) scopeWatcherHandle() *scopeWatcher {
	s.scopeWatchMu.Lock()
	defer s.scopeWatchMu.Unlock()
	return s.scopeWatcher
}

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

func (s *LiveSession) SeedComponent(component *pyjson.Object) bool {
	if component == nil {
		return false
	}
	s.attachMu.Lock()
	defer s.attachMu.Unlock()
	s.components = append(s.components, component)
	return true
}

type approvalOutcome struct {
	approved bool
	answered bool
}

func (s *LiveSession) usesLocalPolicy() bool { return s.policy != nil }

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

func (s *LiveSession) ApprovedPlan() []string {
	s.planMu.Lock()
	defer s.planMu.Unlock()
	out := make([]string, len(s.approvedPlan))
	copy(out, s.approvedPlan)
	return out
}

func (s *LiveSession) planApproved() bool {
	s.planMu.Lock()
	defer s.planMu.Unlock()
	return s.hasApprovedPlan
}

func (s *LiveSession) declareApprovalOutcome(reqID string, outcome approvalOutcome) {
	s.mu.Lock()
	if s.approvalOutcomes == nil {
		s.approvalOutcomes = map[string]*approvalOutcome{}
	}
	s.approvalOutcomes[reqID] = &outcome
	s.mu.Unlock()
}

func (s *LiveSession) takeApprovalOutcome(reqID string) *approvalOutcome {
	s.mu.Lock()
	defer s.mu.Unlock()
	outcome := s.approvalOutcomes[reqID]
	delete(s.approvalOutcomes, reqID)
	return outcome
}

func (s *LiveSession) SetScopeProbe(probe func() []*pyjson.Object) {
	s.scopeMu.Lock()
	s.scopeProbe = probe
	s.scopeMu.Unlock()
}

func (s *LiveSession) SetScopeAttach(fn func(selected []string, units []*pyjson.Object) []*pyjson.Object) {
	s.scopeMu.Lock()
	s.scopeAttach = fn
	s.scopeMu.Unlock()
}

func (s *LiveSession) attachScopeUnits(selected []string, units []*pyjson.Object) []*pyjson.Object {
	s.scopeMu.Lock()
	fn := s.scopeAttach
	s.scopeMu.Unlock()
	if fn == nil || len(selected) == 0 {
		return nil
	}
	return fn(selected, units)
}

func (s *LiveSession) scopeUnitsOrNil() []*pyjson.Object {
	s.scopeMu.Lock()
	defer s.scopeMu.Unlock()
	if s.scopeDone {
		return s.scopeUnits
	}
	if s.scopeProbe == nil {
		return nil
	}
	s.scopeDone = true
	s.scopeUnits = s.scopeProbe()
	return s.scopeUnits
}

func (s *LiveSession) portCollector() *portCollector {
	s.portMu.Lock()
	defer s.portMu.Unlock()
	return s.portObserved
}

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

func (s *LiveSession) observeToolResult(name string, args *pyjson.Object, result tools.ToolResult) {
	collector := s.ensurePortCollector("", nil)
	collector.observe(name, args, result)
	s.observeMiddleware(name, args, result)
	if watcher := s.scopeWatcherHandle(); watcher != nil {
		watcher.nudge()
	}
}

type portObserverRegistry struct {
	inner   agent.Registry
	session *LiveSession
}

func (r portObserverRegistry) Schemas() []any { return r.inner.Schemas() }

func (r portObserverRegistry) Execute(name string, args *pyjson.Object,
	ctx *agent.Context) tools.ToolResult {
	r.session.AwaitUserQuestion()
	if r.session != nil && args != nil {
		func() {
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

func (s *LiveSession) takeApprovalSelection(reqID string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.approvalSelection[reqID]
	delete(s.approvalSelection, reqID)
	return out
}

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
		ID:               id,
		Location:         location,
		Mission:          mission,
		DeployOptions:    options,
		ResumeOf:         resumeOf,
		AppConfig:        config,
		Bus:              bus,
		queue:            httpapi.NewEventQueue(),
		cancelCh:         make(chan struct{}),
		approvalWaiters:  map[string]chan struct{}{},
		approvalResults:  map[string]bool{},
		approvalCurrent:  map[string]*pyjson.Object{},
		approvalOutcomes: map[string]*approvalOutcome{},
		budgetChoices:    map[string]string{},
		budgetPending:    map[string]*pyjson.Object{},
		AwaitApproval:    defaultAwaitApproval,
		timeoutS:         timeout,
		heartbeatS:       heartbeat,
	}
	return session
}

func (s *LiveSession) SetRunner(runner Runner) {
	s.runner = runner
}

func (s *LiveSession) SetLocalPolicy(policy LocalPolicy) {
	policy = policy.Require()
	s.policy = &policy
}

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

func (s *LiveSession) lateBudgetHandler() func() string {
	if s.policy != nil {
		return nil
	}
	return s.TakeBudgetChoice
}

// Queue 把事件队列交出去（SSE 那条路：`httpapi.Deps.SessionEvents`）。
func (s *LiveSession) Queue() *httpapi.EventQueue { return s.queue }

func (s *LiveSession) SessionDir() string {
	return LocalSessionDirOf(s.Home, s.ID)
}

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

func (s *LiveSession) Start() {
	if s.runner == nil {
		panic("web: LiveSession 没装 Runner（`SetRunner`）—— 起了会话也不会跑任何判据")
	}
	go func() { s.RunToCompletion() }()
}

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

func (s *LiveSession) Result() *pyjson.Object {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.result
}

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

func (s *LiveSession) RequestApproval(req tools.ApprovalRequest) bool {
	approved, _, _ := s.RequestApprovalChecked(req, nil)
	return approved
}

func (s *LiveSession) RequestApprovalChecked(req tools.ApprovalRequest,
	scopeUnits func() []*pyjson.Object) (bool, *approvalOutcome, []string) {
	if s.isCancelled() {
		return false, &approvalOutcome{}, nil
	}
	reqID := s.newRequestID()
	command := req.Command
	scopePayload := []any{}
	if scopeUnits != nil {
		for _, unit := range scopeUnits() {
			scopePayload = append(scopePayload, unit)
		}
	} else if req.Kind == "plan" {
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
	if req.PlanVerification != "" {
		s.approvalCurrent[reqID].Set("plan_verification", req.PlanVerification)
	}
	if len(scopePayload) > 0 {
		s.approvalCurrent[reqID].Set("scope_units", scopePayload)
	}
	s.approvalOrder = append(s.approvalOrder, reqID)
	card := s.approvalCurrent[reqID]
	waiter := make(chan struct{})
	s.approvalWaiters[reqID] = waiter
	s.mu.Unlock()
	s.Push("approval_request", card)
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
	selection := s.takeApprovalSelection(reqID)
	outcome := s.takeApprovalOutcome(reqID)
	if outcome == nil {
		outcome = &approvalOutcome{}
	}
	outcome.approved = approved
	outcome.answered = answered
	if approved && req.Kind == "plan" {
		s.recordApprovedPlan(req.PlanSteps)
	}
	if !answered {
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
	if approved && len(selection) > 0 && scopeUnits == nil && req.Kind != "question" {
		s.PushUserMessage(approvalSelectionMessage(selection, s.scopeUnitsOrNil()))
	}
	return approved, outcome, selection
}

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
	s.approvalOutcomes[reqID] = &approvalOutcome{approved: approved, answered: true}
	s.mu.Unlock()
	close(waiter)
	s.Push("approval_result", pyjson.NewObjectFrom(
		pyjson.F("req_id", reqID), pyjson.F("approved", approved)))
	return true
}

func (s *LiveSession) AskUser(question string, options []string) (string, bool) {
	if s == nil || s.isCancelled() {
		return "", false
	}
	if s.BeginUserQuestion() {
		defer s.EndUserQuestion()
	}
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

func (s *LiveSession) TakeBudgetChoice() string {
	s.mu.Lock()
	s.budgetPending = map[string]*pyjson.Object{}
	s.budgetOrder = nil
	if len(s.budgetChoices) == 0 {
		s.mu.Unlock()
		return ""
	}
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

func (s *LiveSession) CancelSignal() <-chan struct{} {
	return s.cancelCh
}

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
