package web

import (
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"deployfix/src/internal/intake"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/tools"
)

const scopePollInterval = 15 * time.Second

type scopeWatcher struct {
	session  *LiveSession
	probe    func() []*pyjson.Object
	interval time.Duration

	root     string
	detectFS intake.DetectFS
	bgPids   []int

	realityExtra *scopeRuntime

	mu       sync.Mutex
	observed []*pyjson.Object // 探到的那一份（给 scope 卡与终局对账用）
	fired    bool
	probed   bool

	requiredProbe func() []*pyjson.Object
	requiredFired bool

	notify chan struct{} // 观察接缝的"叫醒"信号（缓冲 1，非阻塞）
	stop   chan struct{}
	once   sync.Once
	done   chan struct{} // 退出后关闭（单测据此等干净收尾，不泄漏 goroutine）
}

const (
	noticeBudget       = 280
	noticeListBudget   = 60
	noticeReasonBudget = 40
	noticeReasonWidth  = 180
	// noticeNameRunes 是单个单元名的上限（防御退化输入：一条 500 字的"名字"）。
	noticeNameRunes    = 40
	noticeAgentCeiling = 120
)

func clipNotice(notice string, budget int) string {
	runes := []rune(notice)
	if len(runes) <= budget {
		return notice
	}
	const suffix = "…\n\n"
	room := budget - len([]rune(suffix))
	if room < 0 {
		room = 0
	}
	return string(runes[:room]) + suffix
}

func clipList(items []string, budget int) ([]string, int) {
	used := 0
	for index, item := range items {
		cost := utf8.RuneCountInString(item)
		if index > 0 {
			cost++ // 一个分隔符
		}
		if used+cost > budget && index > 0 {
			return items[:index], len(items) - index
		}
		used += cost
	}
	return items, 0
}

// clipText 把一段文本按 rune 截到 n（带省略号，免得看起来像一个正常结束的句子）。
func clipText(text string, n int) string {
	runes := []rune(text)
	if len(runes) <= n || n <= 0 {
		return text
	}
	if n == 1 {
		return "…"
	}
	return string(runes[:n-1]) + "…"
}

// enumerated 点名列清单（预算内），被省下的折成「…等 N 个」。
func enumerated(names []string) string {
	return enumeratedWith(names, noticeListBudget)
}

func enumeratedWith(names []string, budget int) string {
	kept, dropped := clipList(names, budget)
	clipped := make([]string, 0, len(kept))
	for _, name := range kept {
		clipped = append(clipped, clipText(name, noticeNameRunes))
	}
	out := strings.Join(clipped, "、")
	if dropped > 0 {
		out += "…等 " + itoa(dropped) + " 个"
	}
	return out
}

func enumeratedReasons(reasons []string) string {
	kept, dropped := clipList(reasons, noticeReasonBudget)
	clipped := make([]string, 0, len(kept))
	for _, reason := range kept {
		clipped = append(clipped, clipText(reason, noticeReasonWidth))
	}
	out := strings.Join(clipped, "\n  ")
	if dropped > 0 {
		out += "\n  …另有 " + itoa(dropped) + " 条理由从略"
	}
	return out
}

func StartScopeWatcher(session *LiveSession,
	probe func() []*pyjson.Object,
	required ...func() []*pyjson.Object) *scopeWatcher {
	if session == nil || probe == nil || session.usesLocalPolicy() || session.Done() {
		return nil
	}
	watcher := &scopeWatcher{
		session:  session,
		probe:    probe,
		interval: scopePollIntervalFor(session),
		notify:   make(chan struct{}, 1),
		stop:     make(chan struct{}),
		done:     make(chan struct{}),
	}
	if len(required) > 0 && required[0] != nil {
		watcher.requiredProbe = required[0]
	}
	go watcher.run()
	return watcher
}

func scopePollIntervalFor(session *LiveSession) time.Duration {
	interval := scopePollInterval
	if section, ok := session.AppConfig["approval"].(map[string]any); ok {
		if value, present := section["scope_poll_s"]; present {
			seconds := pyFloatOrZero(value)
			if seconds > 0 {
				interval = time.Duration(seconds * float64(time.Second))
			}
		}
	}
	if interval < 5*time.Millisecond {
		interval = 5 * time.Millisecond
	}
	return interval
}

func (w *scopeWatcher) Stop() {
	if w == nil {
		return
	}
	w.once.Do(func() { close(w.stop) })
}

func (w *scopeWatcher) Wait() {
	if w == nil {
		return
	}
	<-w.done
}

func (w *scopeWatcher) nudge() {
	if w == nil {
		return
	}
	select {
	case w.notify <- struct{}{}:
	default:
	}
}

func (w *scopeWatcher) run() {
	defer close(w.done)
	ticker := time.NewTicker(w.interval)
	defer ticker.Stop()
	for {
		scopeDone := w.check()
		requiredDone := w.checkRequired()
		if scopeDone && requiredDone {
			return
		}
		select {
		case <-w.stop:
			return
		case <-ticker.C:
		case <-w.notify:
		}
	}
}

func (w *scopeWatcher) check() bool {
	units := w.probe()
	w.mu.Lock()
	if w.fired { // 兜底：并发/重复进入时也只推一次
		w.mu.Unlock()
		return true
	}
	w.observed = units
	w.probed = true
	if len(units) == 0 {
		w.mu.Unlock()
		return false
	}
	w.fired = true
	w.mu.Unlock()
	w.fire(units)
	return true
}

func (w *scopeWatcher) checkRequired() bool {
	w.mu.Lock()
	probe := w.requiredProbe
	already := w.requiredFired
	w.mu.Unlock()
	if probe == nil || already {
		return true
	}
	units := probe()
	if len(units) == 0 {
		return false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.requiredFired { // 兜底：并发/重复进入时也只推一次
		return true
	}
	w.session.PushUserMessage(requiredServicesMessage(units))
	w.requiredFired = true
	return true
}

func (w *scopeWatcher) RefreshObserved() {
	if w == nil {
		return
	}
	units := w.probe()
	w.mu.Lock()
	w.observed = units
	w.probed = true
	w.mu.Unlock()
}

func (w *scopeWatcher) ObservedUnits() []*pyjson.Object {
	if w == nil {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.fired && !w.probed {
		return nil
	}
	return w.observed
}

func (w *scopeWatcher) SetRealitySources(root string, detectFS intake.DetectFS) {
	if w == nil {
		return
	}
	w.mu.Lock()
	w.root, w.detectFS = root, detectFS
	w.mu.Unlock()
}

// SetBackgroundPids 记下终局那一刻的后台进程（`run.go` 在终局那一步快照进来）。
func (w *scopeWatcher) SetBackgroundPids(pids []int) {
	if w == nil {
		return
	}
	w.mu.Lock()
	w.bgPids = append([]int(nil), pids...)
	w.mu.Unlock()
}

func (w *scopeWatcher) scopeRuntimeSnapshot() scopeRuntime {
	if w == nil {
		return scopeRuntime{}
	}
	w.mu.Lock()
	root, detectFS := w.root, w.detectFS
	bgPids := append([]int(nil), w.bgPids...)
	extra := w.realityExtra
	w.mu.Unlock()
	snapshot := scopeRuntime{
		root:           root,
		fs:             detectFS,
		observedPorts:  w.session.PortSnapshot(),
		componentNames: lowerComponentNames(w.session.Components()),
		approvedPlan:   w.session.ApprovedPlan(),
		bgPids:         bgPids,
	}
	if extra != nil {
		if extra.observedPorts != nil {
			snapshot.observedPorts = extra.observedPorts
		}
		if extra.componentNames != nil {
			snapshot.componentNames = extra.componentNames
		}
	}
	return snapshot
}

func (w *scopeWatcher) fire(units []*pyjson.Object) {
	if w.session.BeginUserQuestion() {
		defer w.session.EndUserQuestion()
	}
	w.session.PushUserMessage(scopeDiscoveredMessage(units))
	outcome, selected := w.requestScopeApproval(units)
	attached := w.session.attachScopeUnits(selected, units)
	w.session.PushUserMessage(scopeDecisionMessage(outcome, selected, units))
	if text := scopeAttachMessage(attached); text != "" {
		w.session.PushUserMessage(text)
	}
}

func (w *scopeWatcher) requestScopeApproval(units []*pyjson.Object) (string, []string) {
	items := units
	approved, outcome, selected := w.session.RequestApprovalChecked(tools.ApprovalRequest{
		Kind:        "scope",
		Description: scopeCardDescription(units),
		PlanSteps:   scopeCardSteps(units),
	}, func() []*pyjson.Object { return items })
	if !approved {
		return "unconfirmed", selected
	}
	if len(selected) == 0 {
		if outcome != nil && !outcome.answered {
			return "unconfirmed", selected
		}
		return "empty-pick", selected
	}
	return "selected", selected
}

// ── 三条消息（用户可见 / 模型可见的措辞都在这一个文件里）────────────────────────

func scopeDiscoveredMessage(units []*pyjson.Object) string {
	lines := []string{"（系统）**探测到本工程的交付面不止当前目录**：会话进行中读到了 " +
		itoa(len(units)) + " 个后端之外/独立的交付单元 ——"}
	for _, unit := range units {
		lines = append(lines, "  "+scopeUnitLine(unit))
	}
	lines = append(lines,
		"这些单元的源码**不在当前目录里**（要 clone 才能部署），所以"+
			"「本目录里没有 package.json / 没有前端源码」**不构成「无法部署它」的理由**。",
		"⚠ **禁止**在未经用户确认的情况下把它们排除出本次部署范围。"+
			"我同时发了一张「本次要部署哪些？」的确认卡，**以用户的勾选为准**。")
	return strings.Join(lines, "\n")
}

func scopeDecisionMessage(outcome string, selected []string, units []*pyjson.Object) string {
	switch outcome {
	case "selected":
		return approvalSelectionMessage(selected, units)
	case "empty-pick":
		return "（系统）用户在「本次要部署哪些？」的确认卡上点了允许，但**没有勾选任何交付单元** ⇒ " +
			"本次部署范围就只含当前目录这一个单元；上面点名的单元**不要**克隆 / 构建 / 启动，" +
			"终局报告里如实列出（未纳入 + 原因：用户没有勾选）。"
	default:
		return scopeUnconfirmedMessage(units)
	}
}

func scopeUnconfirmedMessage(units []*pyjson.Object) string {
	names := scopeUnitNames(units)
	listed := "这些单元"
	if len(names) > 0 {
		listed = strings.Join(names, "、")
	}
	return "（系统）用户**没有确认**要部署 " + listed + " ⇒ " +
		"本次**不要**克隆 / 构建 / 启动它们，也不要因为它们「部署不了」就改口说前端不存在；" +
		"终局报告里必须**如实列出**（未纳入 + 原因：**未经用户确认**）。"
}

// undeliveredUnitsOf 返回"探到了、却从未出现在用户批准过的计划里"的交付单元（保序去重）。
func undeliveredUnitsOf(observed []*pyjson.Object, approvedPlan []string) []string {
	if len(observed) == 0 {
		return nil
	}
	planText := strings.Join(approvedPlan, "\n")
	out := []string{}
	seen := map[string]bool{}
	for _, unit := range observed {
		label := pyStrOr(objectField(unit, "label"))
		source := pyStrOr(objectField(unit, "source"))
		missing := pyStrOr(objectField(unit, "missing_path"))
		key := label
		if key == "" {
			key = source
		}
		if key == "" {
			key = missing
		}
		if key == "" || seen[key] {
			continue
		}
		if mentionedInText(planText, label, source, missing) {
			continue
		}
		seen[key] = true
		out = append(out, key)
	}
	return out
}

func mentionedInText(haystack string, needles ...string) bool {
	if haystack == "" {
		return false
	}
	for _, needle := range needles {
		if needle != "" && strings.Contains(haystack, needle) {
			return true
		}
	}
	return false
}

func scopeGapNotice(pending []string, hasPlan bool) string {
	if len(pending) == 0 {
		return ""
	}
	return clipNotice("⚠ 未完成：本次探测到 "+itoa(len(pending))+" 个交付单元从未进入部署范围（"+
		enumerated(pending)+"）"+scopeGapNoticeTail(hasPlan)+"\n\n", noticeBudget)
}

func scopeGapNoticeTail(hasPlan bool) string {
	if hasPlan {
		return "—— 详见计划里的「本次交付范围」。"
	}
	return "—— 还没有批准过计划，这些交付单元都没进过你的确认。"
}

func scopeTerminalSummary(session *LiveSession, watcher *scopeWatcher,
	reportSummary string) string {
	hasPlan := session.planApproved()
	notice := scopeTerminalNotice(session, watcher, watcher.ObservedUnits(), hasPlan)
	if notice == "" {
		return reportSummary
	}
	return enforceNoticeBudget(notice, hasPlan) + reportSummary
}

const noticeOmittedReserve = 60

func noticeOmittedNote(dropped int, hasPlan bool) string {
	where := "逐条证据在会话终局记录里"
	if hasPlan {
		where = "逐条证据在会话终局记录与计划里的「本次交付范围」里"
	}
	return "（另有 " + itoa(dropped) + " 段告警因篇幅从略 —— " + where + "）\n\n"
}

func enforceNoticeBudget(notice string, hasPlan bool) string {
	if len([]rune(notice)) <= noticeBudget {
		return notice
	}
	segments := []string{}
	for _, segment := range strings.SplitAfter(notice, "\n\n") {
		if segment != "" {
			segments = append(segments, segment)
		}
	}
	budget := noticeBudget - noticeOmittedReserve
	kept := []string{}
	used := 0
	for index, segment := range segments {
		cost := len([]rune(segment))
		if index > 0 && used+cost > budget {
			break
		}
		kept = append(kept, segment)
		used += cost
	}
	out := strings.Join(kept, "")
	if dropped := len(segments) - len(kept); dropped > 0 {
		if note := noticeOmittedNote(dropped, hasPlan); len([]rune(out))+len([]rune(note)) <= noticeBudget {
			out += note
		}
	}
	return out
}

func scopeGapNoticeFor(session *LiveSession, observed []*pyjson.Object) string {
	pending := undeliveredUnitsOf(observed, session.ApprovedPlan())
	if len(pending) == 0 {
		return ""
	}
	return scopeGapNotice(pending, session.planApproved())
}

func scopeTerminalNotice(session *LiveSession, watcher *scopeWatcher,
	observed []*pyjson.Object, hasPlan bool) string {
	parts := []string{}
	if pending := undeliveredUnitsOf(observed, session.ApprovedPlan()); len(pending) > 0 {
		parts = append(parts, scopeGapNotice(pending, hasPlan))
	}
	if notice := scopeRealityNotice(watcher, observed); notice != "" {
		parts = append(parts, notice)
	}
	if len(parts) == 0 {
		return ""
	}
	return strings.Join(parts, "")
}

func scopeRealityNotice(watcher *scopeWatcher, observed []*pyjson.Object) string {
	if len(observed) == 0 {
		return ""
	}
	verdicts := scopeRealityVerdicts(observed, watcher.scopeRuntimeSnapshot())
	nothing, undetermined := splitScopeVerdicts(verdicts)
	out := ""
	if names, why := namesAndReasons(nothing); len(names) > 0 {
		out += scopeNothingNotice(names, why, len(observed))
	}
	if names, why := namesAndReasons(undetermined); len(names) > 0 {
		out += scopeUndeterminedNotice(names, why, len(observed))
	}
	return out
}

// splitScopeVerdicts 把判决按状态分两堆（保序）。
func splitScopeVerdicts(verdicts []ScopeUnitVerdict) (nothing, undetermined []ScopeUnitVerdict) {
	for _, verdict := range verdicts {
		switch verdict.Status {
		case ScopeStatusNothing:
			nothing = append(nothing, verdict)
		case ScopeStatusUndeterminable:
			undetermined = append(undetermined, verdict)
		}
	}
	return nothing, undetermined
}

func namesAndReasons(verdicts []ScopeUnitVerdict) ([]string, []string) {
	names := make([]string, 0, len(verdicts))
	reasons := make([]string, 0, len(verdicts))
	for _, verdict := range verdicts {
		names = append(names, verdict.Name)
		reasons = append(reasons, verdict.Name+" —— "+strings.Join(verdict.Reasons, "；"))
	}
	return names, reasons
}

func scopeNothingNotice(names []string, reasons []string, total int) string {
	return clipNotice("⚠ 未完成：获批范围里 "+itoa(len(names))+
		" 个交付单元**实际什么都没做**（源码没到 / 没有构建产物 / 没有在跑的证据）—— "+
		"**计划里写过它不等于做了它**。逐条判据（共探测到 "+itoa(total)+" 个单元）：\n  "+
		enumeratedReasons(reasons)+"\n\n", noticeBudget)
}

func scopeUndeterminedNotice(names []string, reasons []string, total int) string {
	return clipNotice("⚠ 无法判定：本次探测到 "+itoa(total)+" 个交付单元，其中 "+itoa(len(names))+
		" 个**证据不足、判不出来**（既不能确认已部署，也不能断定没做 —— 请自己核对）。"+
		"缺什么证据（每条以单元名开头）：\n  "+
		enumeratedReasons(reasons)+"\n\n", noticeBudget)
}

func lowerComponentNames(components []*pyjson.Object) []string {
	out := []string{}
	for _, component := range components {
		for _, key := range []string{"label", "name", "path"} {
			text := strings.ToLower(strings.TrimSpace(pyStrOr(objectField(component, key))))
			if text != "" {
				out = append(out, text)
			}
		}
	}
	return out
}

// ── 卡片文案 ───────────────────────────────────────────────────────────────

func scopeCardDescription(units []*pyjson.Object) string {
	lines := []string{"本工程还有 " + itoa(len(units)) +
		" 个交付单元，它们的**源码不在当前目录**（要 clone 才能部署）："}
	for _, unit := range units {
		lines = append(lines, "  • "+scopeUnitTitle(unit))
	}
	lines = append(lines, "要不要一起 clone + 部署？下面逐条勾选（不勾的本次不做）。")
	return strings.Join(lines, "\n")
}

func scopeCardSteps(units []*pyjson.Object) []string {
	return []string{
		"本卡与「计划」无关：**没交计划也会有这张卡**（这次事故里就是一条 `submit_plan` 都没有）。",
		"不勾选的单元本次**不克隆 / 不构建 / 不启动**；终局报告里会按你的勾选如实列出。",
		"一个都不勾也请点「允许」——那等于告诉它「本次只做当前目录」。",
	}
}

func scopeUnitTitle(unit *pyjson.Object) string {
	for _, key := range []string{"label", "source", "missing_path"} {
		if text := pyStrOr(objectField(unit, key)); text != "" {
			return text
		}
	}
	return "（未命名单元）"
}

// scopeUnitNames 取一串单元的名字（保序去重；给消息里的"点名"用）。
func scopeUnitNames(units []*pyjson.Object) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, unit := range units {
		title := scopeUnitTitle(unit)
		if title == "" || title == "（未命名单元）" || seen[title] {
			continue
		}
		seen[title] = true
		out = append(out, title)
	}
	return out
}

func scopeUnitLine(unit *pyjson.Object) string {
	parts := []string{"• " + scopeUnitTitle(unit)}
	if kind := pyStrOr(objectField(unit, "kind")); kind != "" {
		parts = append(parts, "类型 "+kind)
	}
	if source := pyStrOr(objectField(unit, "source")); source != "" {
		parts = append(parts, "源码 "+source+"（要 clone）")
	}
	if missing := pyStrOr(objectField(unit, "missing_path")); missing != "" {
		parts = append(parts, "编排里指向 "+missing+"（本地不存在）")
	}
	if evidence := pyStrOr(objectField(unit, "evidence")); evidence != "" {
		parts = append(parts, "证据 "+evidence)
	}
	return strings.Join(parts, " · ")
}
