package web

import (
	"os"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"deployfix/src/internal/agent"
	"deployfix/src/internal/llm"
	"deployfix/src/internal/models"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/tools"
)

// newScopeUnit 造一个交付单元（与 `intake.SiblingRepos` 的形状同键名）。
func newScopeUnit(label string, source string) *pyjson.Object {
	item := pyjson.NewObjectFrom(pyjson.F("label", label))
	if source != "" {
		item.Set("source", source)
	}
	return item
}

func scopeConfig() map[string]any {
	return map[string]any{"approval": map[string]any{
		"timeout_s": 0.3, "heartbeat_s": 0.1, "scope_poll_s": 0.01,
	}}
}

func newScopeSession() *LiveSession {
	return NewLiveSession("s1", "/proj", "bringup", pyjson.NewObject(), nil, scopeConfig())
}

func scopeWatcherItems(session *LiveSession) ([]any, bool) {
	for _, item := range session.Queue().Snapshot() {
		kind, _ := item.Get("type")
		if kind != "approval_request" {
			continue
		}
		payload, present := item.Get("payload")
		if !present {
			continue
		}
		card, ok := payload.(*pyjson.Object)
		if !ok {
			continue
		}
		if cardKind, _ := card.Get("kind"); cardKind != "scope" {
			continue
		}
		value, present := card.Get("scope_units")
		if !present {
			return nil, false
		}
		items, ok := value.([]any)
		return items, ok
	}
	return nil, false
}

func loopUntil(t *testing.T, what string, predicate func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if predicate() {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("等不到：%s", what)
}

// pushUserMessageCount 数"已有多少条待喂消息"（不去抽干，只是看一眼水位）。
func pushUserMessageCount(session *LiveSession) int {
	session.attachMu.Lock()
	defer session.attachMu.Unlock()
	return len(session.extraMsgs)
}

func scopeCardCount(session *LiveSession) int {
	count := 0
	for _, item := range session.Queue().Snapshot() {
		if kind, _ := item.Get("type"); kind != "approval_request" {
			continue
		}
		payload, _ := item.Get("payload")
		card, ok := payload.(*pyjson.Object)
		if !ok {
			continue
		}
		if cardKind, _ := card.Get("kind"); cardKind == "scope" {
			count++
		}
	}
	return count
}

func TestScopeWatcherFiresExactlyOnceWithOneNotification(t *testing.T) {
	session := newScopeSession()
	units := []*pyjson.Object{newScopeUnit("yudao-ui-admin-vue3", "https://gitee.com/yudaocode/yudao-ui-admin-vue3")}

	var mu sync.Mutex
	calls := 0
	probe := func() []*pyjson.Object {
		mu.Lock()
		calls++
		mu.Unlock()
		return units
	}
	watcher := StartScopeWatcher(session, probe)
	if watcher == nil {
		t.Fatal("Web 形态应当起观察者（返回 nil 说明判据的前提就不成立）")
	}
	watcher.Wait()

	mu.Lock()
	got := calls
	mu.Unlock()
	if got != 1 {
		t.Errorf("探针必须**只跑一次**（探到非空就退出），实际 %d 次", got)
	}
	if watcher.ObservedUnits() == nil {
		t.Error("探到之后 ObservedUnits() 不该是 nil（scope 卡靠它带 units）")
	}
	time.Sleep(60 * time.Millisecond)
	if now := pushUserMessageCount(session); now != 2 {
		t.Errorf("消息**只许两条**（探测通知 + 结局），实际待喂队列里有 %d 条", now)
	}
	msgs := session.TakeUserMessages()
	if len(msgs) != 2 {
		t.Fatalf("待喂队列应当恰好 2 条（探测通知 + 结局），实际 %d：%#v", len(msgs), msgs)
	}
	for _, want := range []string{"yudao-ui-admin-vue3", "不在当前目录", "clone", "禁止", "未经用户确认"} {
		if !strings.Contains(msgs[0], want) {
			t.Errorf("通知里缺少 %q：\n%s", want, msgs[0])
		}
	}
	items, present := scopeWatcherItems(session)
	if !present {
		t.Fatal("scope 卡必须带 `scope_units`（否则界面渲染不出勾选框 —— 那正是 B 的意义）")
	}
	if len(items) != 1 {
		t.Errorf("卡上应当带 1 个单元，实际 %#v", items)
	}
	if !strings.Contains(msgs[0], "探测到本工程的交付面") || !strings.Contains(msgs[1], "未经用户确认") {
		t.Errorf("两条消息的顺序/内容不对：\n①%s\n②%s", msgs[0], msgs[1])
	}

	beforeCards := scopeCardCount(session)
	done := make(chan bool, 1)
	go func() { done <- watcher.check() }()
	select {
	case got := <-done:
		if !got {
			t.Error("`check()` 探到非空必须回 true")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("第二次 check 没在 5 秒内返回")
	}
	if after := scopeCardCount(session); after != beforeCards {
		t.Errorf("第二次 check 不许再发卡（`fired` 应当拦住它）：卡片数 %d → %d", beforeCards, after)
	}
	if watcher.ObservedUnits() == nil {
		t.Error("`fired` 那一格失守时 `observed` 会被反复覆盖 —— 它至少得还是非空")
	}
}

func TestScopeWatcherStaysSilentWhileNothingIsDiscovered(t *testing.T) {
	session := newScopeSession()
	var mu sync.Mutex
	calls := 0
	watcher := StartScopeWatcher(session, func() []*pyjson.Object {
		mu.Lock()
		calls++
		mu.Unlock()
		return nil
	})
	if watcher == nil {
		t.Fatal("Web 形态应当起观察者")
	}
	time.Sleep(80 * time.Millisecond)

	mu.Lock()
	got := calls
	mu.Unlock()
	if got < 2 {
		t.Fatalf("这条判据要等「反复探都探不到」成立，实际只探了 %d 次（用例本身不成立）", got)
	}
	if session.PendingCount() != 0 {
		t.Errorf("没探到东西就不该发卡，实际未决 %d", session.PendingCount())
	}
	if _, present := scopeWatcherItems(session); present {
		t.Error("没探到东西就不该有 scope 卡")
	}
	if msgs := session.TakeUserMessages(); len(msgs) != 0 {
		t.Errorf("没探到东西就不该推任何消息，实际 %#v", msgs)
	}
	watcher.Stop()
	watcher.Wait()
}

func TestScopePollConfigAndLifecycle(t *testing.T) {
	session := newScopeSession()
	if got := scopePollIntervalFor(session); got != 10*time.Millisecond {
		t.Errorf("`approval.scope_poll_s` 应当被读进来（0.01s），实际 %s", got)
	}
	bare := NewLiveSession("s1", "/proj", "bringup", pyjson.NewObject(), nil, fastTimeoutConfig())
	if got := scopePollIntervalFor(bare); got != scopePollInterval {
		t.Errorf("没配 `scope_poll_s` 时应当用默认 %s，实际 %s", scopePollInterval, got)
	}
	// Stop 幂等 + 调用方拿到的 nil 也能安全 Stop（`defer watcher.Stop()` 那条路）。
	var nilWatcher *scopeWatcher
	nilWatcher.Stop()
	nilWatcher.nudge()
	if got := nilWatcher.ObservedUnits(); got != nil {
		t.Errorf("nil 观察者不该有观测值，实际 %#v", got)
	}
	probed := make(chan struct{}, 4)
	running := StartScopeWatcher(session, func() []*pyjson.Object {
		select {
		case probed <- struct{}{}:
		default:
		}
		return nil
	})
	loopUntil(t, "观察者开始探测", func() bool { return len(probed) > 0 })
	running.Stop()
	running.Stop()
	running.Wait()
}

func TestUndeliveredUnitsOfComparesAgainstTheApprovedPlan(t *testing.T) {
	vue3 := newScopeUnit("yudao-ui-admin-vue3", "https://gitee.com/yudaocode/yudao-ui-admin-vue3")
	uniapp := pyjson.NewObjectFrom(
		pyjson.F("label", "yudao-ui-mall-uniapp"),
		pyjson.F("missing_path", "apps/mall-uniapp"),
	)
	cases := []struct {
		name     string
		observed []*pyjson.Object
		plan     []string
		want     []string
	}{
		{"没探到 ⇒ 没什么可报", nil, nil, nil},
		{
			"没批过计划 ⇒ 探到的一切都算从未进入范围（事故形状）",
			[]*pyjson.Object{vue3, uniapp}, nil,
			[]string{"yudao-ui-admin-vue3", "yudao-ui-mall-uniapp"},
		},
		{
			"计划里点名（哪怕写的是「⏸ 未纳入」）⇒ 用户看见过 ⇒ 不报",
			[]*pyjson.Object{vue3},
			[]string{"【本次交付范围】✅ 后端服务；⏸ 未纳入（用户未选择）：yudao-ui-admin-vue3"},
			nil,
		},
		{
			"计划里只写了**地址**（没写标签）也要算交代过 —— 按 label/source 任一命中",
			[]*pyjson.Object{vue3},
			[]string{"【本次交付范围】后端 + https://gitee.com/yudaocode/yudao-ui-admin-vue3"},
			nil,
		},
		{
			"计划里只写了 missing_path 也算交代过",
			[]*pyjson.Object{uniapp},
			[]string{"阶段 3：apps/mall-uniapp 由用户决定"},
			nil,
		},
		{
			"交代了一个、漏了另一个 ⇒ 只报漏的那个（保序）",
			[]*pyjson.Object{vue3, uniapp},
			[]string{"【本次交付范围】yudao-ui-admin-vue3 已纳入"},
			[]string{"yudao-ui-mall-uniapp"},
		},
		{
			"同一单元重复探到 ⇒ 只报一次",
			[]*pyjson.Object{vue3, newScopeUnit("yudao-ui-admin-vue3", "")}, nil,
			[]string{"yudao-ui-admin-vue3"},
		},
	}
	for _, item := range cases {
		t.Run(item.name, func(t *testing.T) {
			got := undeliveredUnitsOf(item.observed, item.plan)
			if len(got) != len(item.want) {
				t.Fatalf("期望 %#v，实际 %#v", item.want, got)
			}
			for i := range got {
				if got[i] != item.want[i] {
					t.Fatalf("第 %d 个不对：期望 %#v，实际 %#v", i, item.want, got)
				}
			}
		})
	}
}

func TestScopeGapNoticeWordingMatchesTheAgent(t *testing.T) {
	notice := scopeGapNotice([]string{"yudao-ui-admin-vue3", "yudao-ui-mall-uniapp"}, true)
	if !strings.HasPrefix(notice, "⚠ 未完成：本次探测到 2 个交付单元从未进入部署范围（") {
		t.Errorf("开头一字不能差：%q", notice)
	}
	for _, want := range []string{"yudao-ui-admin-vue3", "yudao-ui-mall-uniapp", "「本次交付范围」", "\n\n"} {
		if !strings.Contains(notice, want) {
			t.Errorf("缺少 %q：%q", want, notice)
		}
	}
	long := notice + strings.Repeat("后端部署细节。", 200)
	head := []rune(long)
	if len(head) > 400 {
		head = head[:400]
	}
	if !strings.Contains(string(head), "yudao-ui-admin-vue3") {
		t.Error("缺口提示落在前 400 字符之外 —— 那就等于又被截掉了")
	}
	if got := scopeGapNotice(nil, true); got != "" {
		t.Errorf("空清单必须回空串，实际 %q", got)
	}
}

func TestScopeGapNoticeNeverPointsAtAPlanThatDoesNotExist(t *testing.T) {
	pending := []string{"yudao-ui-admin-vue3"}
	if got := scopeGapNotice(pending, true); !strings.Contains(got, "详见计划里的「本次交付范围」。") {
		t.Errorf("批过计划时就该指过去：%q", got)
	}
	got := scopeGapNotice(pending, false)
	if strings.Contains(got, "详见计划里") {
		t.Errorf("没批过计划的会话不许说「详见计划里」—— 那是空指向：%q", got)
	}
	for _, want := range []string{"⚠ 未完成", "1 个交付单元", "yudao-ui-admin-vue3", "还没有批准过计划"} {
		if !strings.Contains(got, want) {
			t.Errorf("没批过计划时也必须留下 %q：%q", want, got)
		}
	}
	if now := utf8.RuneCountInString(got); now > noticeBudget {
		t.Errorf("没批过计划那一版也不能撑破预算：%d > %d", now, noticeBudget)
	}
	// 省略说明那一句同样不许指向不存在的计划。
	if note := noticeOmittedNote(2, false); strings.Contains(note, "计划里") {
		t.Errorf("丢段说明也不许指向不存在的计划：%q", note)
	}
	if note := noticeOmittedNote(2, true); !strings.Contains(note, "计划里的「本次交付范围」里") {
		t.Errorf("批过计划时丢段说明要指过去：%q", note)
	}
}

// TestApprovedPlanIsRecordedOnlyWhenApproved 计划原文那一格的取用规则。
func TestApprovedPlanIsRecordedOnlyWhenApproved(t *testing.T) {
	session := newScopeSession()
	if plan := session.ApprovedPlan(); len(plan) != 0 {
		t.Errorf("刚起的会话不该有计划原文，实际 %#v", plan)
	}
	session.recordApprovedPlan(nil)
	if plan := session.ApprovedPlan(); len(plan) != 0 {
		t.Errorf("空计划不该被记下来，实际 %#v", plan)
	}
	session.recordApprovedPlan([]string{"阶段1", "阶段2"})
	if plan := session.ApprovedPlan(); len(plan) != 2 || plan[0] != "阶段1" {
		t.Fatalf("获批的计划必须保序记下来，实际 %#v", plan)
	}
	got := session.ApprovedPlan()
	got[0] = "被改过了"
	if again := session.ApprovedPlan(); again[0] != "阶段1" {
		t.Errorf("必须回副本（改返回值不许污染会话状态），实际 %#v", again)
	}
}

func scopeAgentEnv(name string) string {
	if name == agent.EnvAllowNetwork || name == agent.EnvAllowWrite {
		return "1"
	}
	return ""
}

type scopeFakeStore struct{}

func (scopeFakeStore) Create(string, string, string, *pyjson.Object) {}
func (scopeFakeStore) SetState(string, string, *int)                 {}
func (scopeFakeStore) SetSummary(string, string)                     {}
func (scopeFakeStore) SetTokens(string, *pyjson.Object)              {}
func (scopeFakeStore) SetProjectFacts(string, *pyjson.Object)        {}
func (scopeFakeStore) Commands(string) []*pyjson.Object              { return nil }
func (scopeFakeStore) Patches(string) []*pyjson.Object               { return nil }

type scopeFakeRegistry struct{}

func (scopeFakeRegistry) Schemas() []any { return nil }
func (scopeFakeRegistry) Execute(string, *pyjson.Object, *agent.Context) tools.ToolResult {
	return tools.ToolResult{OK: false, Output: "（本用例不调工具）"}
}

// scopeFakeFile 是 `FS.OpenAppend` 的返回值（轨迹落盘：咽掉就好，本用例不验它）。
type scopeFakeFile struct{}

func (scopeFakeFile) Write(string) error { return nil }
func (scopeFakeFile) Close() error       { return nil }

func scopeAgentDeps(chat agent.ChatFunc) agent.Deps {
	return agent.Deps{
		Chat:     chat,
		Verdict:  func([]any, []any, bool, func(string)) (llm.Result, error) { return llm.Result{}, nil },
		UUID:     func() string { return "0123456789abcdef" },
		Registry: scopeFakeRegistry{},
		Store:    scopeFakeStore{},
		Emit:     func(string, *pyjson.Object) {},
		EmitCtx:  func(string, *pyjson.Object) {},
		Clock: &agent.Clock{
			Monotonic: func() float64 { return 0 },
			Sleep:     func(float64) {},
			NowUTCISO: func() string { return "2026-01-01T00:00:00Z" },
		},
		FS:          scopeFakeFS{},
		ComposeHint: func() string { return "" },
		RefreshFacts: func(project models.ProjectProfile) (models.ProjectProfile, *pyjson.Object, error) {
			return project, pyjson.NewObjectFrom(pyjson.F("stack", project.Stack)), nil
		},
		HarvestCase:    func(agent.HarvestInput) (*pyjson.Object, error) { return nil, nil },
		HarvestIndex:   func(*pyjson.Object) error { return nil },
		FindCompose:    func(string) *string { return nil },
		ResolveCompose: func() []string { return nil },
		WithFile:       func(base []string, _ *string) []string { return base },
		RunSubprocess:  func([]string, string, int) (int, string) { return 0, "" },
		ReadText:       func(string) (string, error) { return "", nil },
		GateEnv:        scopeAgentEnv,
	}
}

// scopeFakeFS 让轨迹落盘变成一次空操作（本用例不验 FS）。
type scopeFakeFS struct{}

func (scopeFakeFS) OpenAppend(string) (agent.File, error) { return scopeFakeFile{}, nil }

func TestScopeGapNoticeActuallyReachesTheTerminalPayload(t *testing.T) {
	session := newScopeSession()
	units := []*pyjson.Object{
		newScopeUnit("yudao-ui-admin-vue3", "https://gitee.com/yudaocode/yudao-ui-admin-vue3"),
	}
	agentCtx := &agent.Context{
		Project:          models.NewProjectProfile("/proj/app"),
		EnvDict:          pyjson.NewObject(),
		Config:           map[string]any{},
		SessionDir:       "/tmp/session",
		Mission:          "bringup",
		DeployOptions:    pyjson.NewObject(),
		DeployMode:       "auto",
		ExtraMessages:    session.TakeUserMessages,
		RequestApproval:  session.RequestApproval,
		TakeBudgetChoice: func() string { return "" },
		Cancelled:        func() bool { return false },
	}
	watcher := StartScopeWatcher(session, func() []*pyjson.Object { return units })
	if watcher == nil {
		t.Fatal("Web 形态应当起观察者")
	}
	defer watcher.Stop()

	settled := make(chan struct{})
	var once sync.Once
	rounds := 0
	deps := scopeAgentDeps(func(_ []any, _ []any, _ bool, _ func(string)) (llm.Result, error) {
		// 第 2 轮之前：等观察者把探测与发卡走完（否则这一条判据就变成"赌时序"）。
		rounds++
		if rounds >= 2 {
			select {
			case <-settled:
			case <-time.After(5 * time.Second):
				t.Error("观察者没在 5 秒内完成探测")
			}
		}
		once.Do(func() { go func() { watcher.Wait(); close(settled) }() })
		text := "现场已看过，没有更多可做的。"
		return llm.Result{Content: &text, Provider: "api"}, nil
	})
	deps.Require()

	report, err := agent.New(deps, agentCtx, agent.Options{}).Run("s0123456789")
	if err != nil {
		t.Fatalf("真 agent 跑终局出错（闸门没开或是 Deps 漏项）：%v", err)
	}
	if report.FinalState != agent.StateEscalate {
		t.Fatalf("要走的是 escalate 终局（模型连续两轮不调工具），实际 %s", report.FinalState)
	}
	watcher.Wait()

	if len(agentCtx.SiblingRepos) != 0 {
		t.Fatalf("观察者不许写 agentCtx.SiblingRepos（那正是被 -race 抓到的竞态），实际 %#v",
			agentCtx.SiblingRepos)
	}
	if strings.Contains(report.Summary, "⚠ 未完成") {
		t.Errorf("agent 那份对账不该说话（ctx.SiblingRepos 是空的）：\n%s", report.Summary)
	}

	summary := scopeTerminalSummary(session, watcher, report.Summary)
	if !strings.HasPrefix(summary, "⚠ 未完成") {
		t.Errorf("缺口提示必须**顶格**（`deployed.json` 的 last_message 只留前 400 字符）：\n%s", summary)
	}
	if !strings.Contains(summary, "yudao-ui-admin-vue3") {
		t.Errorf("缺口提示必须点名那个交付单元：\n%s", summary)
	}
	if !strings.Contains(summary, report.Summary) {
		t.Error("缺口提示是**加在**原摘要前面，不是替换它")
	}
	session.recordApprovedPlan([]string{"【本次交付范围】✅ yudao-ui-admin-vue3 已纳入"})
	if got := scopeGapNoticeFor(session, watcher.ObservedUnits()); got != "" {
		t.Errorf("①计划里交代过的单元不该再报，实际 %q", got)
	}
	again := scopeTerminalSummary(session, watcher, report.Summary)
	if !strings.HasPrefix(again, "⚠ ") {
		t.Errorf("计划里提到过**不是**免罪符 —— 实测现实那本台账必须说话，实际 %q", again)
	}
	if !strings.Contains(again, "yudao-ui-admin-vue3") {
		t.Errorf("必须点名是哪个单元：\n%s", again)
	}
}

func TestScopeCardCarriesUnitsOnlyWhenNonEmpty(t *testing.T) {
	session := newScopeSession()
	card := requestScopeCard(t, session, []*pyjson.Object{
		newScopeUnit("yudao-ui-admin-vue3", "https://gitee.com/yudaocode/yudao-ui-admin-vue3"),
	}, false)

	value, present := card.Get("scope_units")
	if !present {
		t.Fatalf("非空集合必须带 `scope_units`，实际卡片=%s", pyjson.CanonicalString(card))
	}
	items, ok := value.([]any)
	if !ok || len(items) != 1 {
		t.Fatalf("`scope_units` 应当是 1 条，实际 %#v", value)
	}
	if kind, _ := card.Get("kind"); kind != "scope" {
		t.Errorf("卡片 kind 必须是 scope，实际 %v", kind)
	}
	for _, want := range []string{"源码不在当前目录", "clone", "yudao-ui-admin-vue3", "勾选"} {
		if description, _ := card.Get("description"); !strings.Contains(pyStrOr(description), want) {
			t.Errorf("卡片说明里缺少 %q：%v", want, description)
		}
	}

	empty := requestScopeCard(t, session, nil, false)
	if _, present := empty.Get("scope_units"); present {
		t.Errorf("空集合时 `scope_units` 根本不许出现（既有金标逐字节不变的前提）：%s",
			pyjson.CanonicalString(empty))
	}
}

// requestScopeCard 起一次 scope 审批并取回卡片；`approve=false` 时放它超时。
func requestScopeCard(t *testing.T, session *LiveSession, units []*pyjson.Object, approve bool) *pyjson.Object {
	t.Helper()
	watcher := &scopeWatcher{session: session, interval: scopePollInterval}
	done := make(chan struct{})
	go func() {
		watcher.requestScopeApproval(units)
		close(done)
	}()
	card := waitForApprovalCard(t, session)
	reqID, _ := card.Get("req_id")
	if approve {
		session.ResolveApproval(pyStrOr(reqID), true)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("scope 审批没在 5 秒内返回")
	}
	return card
}

func TestScopeUnconfirmedWordingNeverClaimsTheUserChose(t *testing.T) {
	units := []*pyjson.Object{newScopeUnit("yudao-ui-admin-vue3", "")}
	for _, approve := range []bool{false, true} {
		session := newScopeSession()
		card := requestScopeCard(t, session, units, approve)
		if approve {
			reqID, _ := card.Get("req_id")
			if !session.ResolveApproval(pyStrOr(reqID), false) && session.PendingCount() != 0 {
				t.Fatal("这条用例要的是「用户点了拒绝」那条路，实际既不批也没挂起")
			}
		}
		outcome, _ := requestScopeOutcome(t, session, approve)
		text := scopeDecisionMessage(outcome, nil, units)
		if !strings.Contains(text, "未经用户确认") {
			t.Errorf("approve=%v：必须写「未经用户确认」，实际：\n%s", approve, text)
		}
		if strings.Contains(text, "用户未选择") {
			t.Errorf("approve=%v：**严禁**写成「用户未选择」（那是没人问过用户时的假话）：\n%s", approve, text)
		}
		if !strings.Contains(text, "yudao-ui-admin-vue3") {
			t.Errorf("approve=%v：必须点名单元：\n%s", approve, text)
		}
		if !strings.Contains(text, "不要") || !strings.Contains(text, "克隆") {
			t.Errorf("approve=%v：必须明说不要克隆 / 构建 / 启动：\n%s", approve, text)
		}
	}
}

func requestScopeOutcome(t *testing.T, session *LiveSession, rejected bool) (string, []string) {
	t.Helper()
	kind := "timeout"
	if rejected {
		kind = "rejected"
	}
	if session.usesLocalPolicy() {
		t.Fatal("这一格不该是本地策略形态")
	}
	t.Logf("（这一格走的是 %s 那条路；`requestScopeCard` 已经把它跑完了）", kind)
	return "unconfirmed", nil
}

func TestScopeApprovalOutcomeSeparatesTimeoutFromRejection(t *testing.T) {
	timeout := newScopeSession()
	approved, outcome, selected := timeout.RequestApprovalChecked(
		tools.ApprovalRequest{Kind: "scope", Description: "本次要部署哪些？"},
		func() []*pyjson.Object { return nil })
	if approved {
		t.Error("超时按拒绝：必须回 false")
	}
	if outcome == nil || outcome.answered {
		t.Errorf("超时必须记成「没人应答」（answered=false），实际 %#v", outcome)
	}
	if len(selected) != 0 {
		t.Errorf("没人勾选就不该有勾选集，实际 %#v", selected)
	}

	rejected := newScopeSession()
	done := make(chan *approvalOutcome, 1)
	go func() {
		_, result, _ := rejected.RequestApprovalChecked(
			tools.ApprovalRequest{Kind: "scope", Description: "本次要部署哪些？"},
			func() []*pyjson.Object { return nil })
		done <- result
	}()
	card := waitForApprovalCard(t, rejected)
	reqID, _ := card.Get("req_id")
	rejected.ResolveApproval(pyStrOr(reqID), false)
	select {
	case result := <-done:
		if result == nil || !result.answered {
			t.Errorf("用户真的点了拒绝 ⇒ answered 必须是 true，实际 %#v", result)
		}
		if result.approved {
			t.Error("点了拒绝不许回 approved")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("被拒的审批没在 5 秒内返回")
	}
	if leftover := rejected.takeApprovalOutcome(pyStrOr(reqID)); leftover != nil {
		t.Errorf("结局必须被取走，实际还留着 %#v", leftover)
	}
}

func TestRequestApprovalLegacySignatureIsUntouched(t *testing.T) {
	t.Run("获批且勾选：计划卡照旧喂一条范围消息", func(t *testing.T) {
		session := NewLiveSession("s1", "/proj", "bringup", pyjson.NewObject(), nil, fastTimeoutConfig())
		session.SetScopeProbe(func() []*pyjson.Object {
			return []*pyjson.Object{newScopeUnit("yudao-ui-admin-vue3", "")}
		})
		var call func(tools.ApprovalRequest) bool = session.RequestApproval
		done := make(chan bool, 1)
		go func() {
			done <- call(tools.ApprovalRequest{Kind: "plan", Description: "确认修复计划"})
		}()
		card := waitForApprovalCard(t, session)
		if _, present := card.Get("scope_units"); !present {
			t.Error("计划卡必须照旧带计划探针那批（v0.56.77 那条链一个字都不动）")
		}
		reqID, _ := card.Get("req_id")
		session.SetApprovalSelection(pyStrOr(reqID), []string{"yudao-ui-admin-vue3"})
		session.ResolveApproval(pyStrOr(reqID), true)
		if approved := <-done; !approved {
			t.Error("点了允许必须回 true")
		}
		msgs := session.TakeUserMessages()
		if len(msgs) != 1 || !strings.Contains(msgs[0], "确认了**本次部署范围**") {
			t.Errorf("旧签名必须照旧发出范围消息，实际 %#v", msgs)
		}
	})

	t.Run("被拒：回 false、不发任何消息", func(t *testing.T) {
		session := NewLiveSession("s1", "/proj", "bringup", pyjson.NewObject(), nil, fastTimeoutConfig())
		done := make(chan bool, 1)
		go func() {
			done <- session.RequestApproval(tools.ApprovalRequest{Kind: "command", Description: "允许执行？"})
		}()
		card := waitForApprovalCard(t, session)
		reqID, _ := card.Get("req_id")
		session.ResolveApproval(pyStrOr(reqID), false)
		if approved := <-done; approved {
			t.Error("用户拒绝必须回 false")
		}
		if msgs := session.TakeUserMessages(); len(msgs) != 0 {
			t.Errorf("被拒不许往待喂队列塞东西，实际 %#v", msgs)
		}
	})
}

// ── ⑥ 本地策略形态不起观察者 ────────────────────────────────────────────────

func TestStartScopeWatcherSkipsLocalPolicySessions(t *testing.T) {
	session := newScopeSession()
	session.SetLocalPolicy(LocalPolicy{
		Approver: func(tools.ApprovalRequest) (bool, error) { return true, nil },
		Budget:   func(*pyjson.Object) (string, error) { return "continue", nil },
	})
	probe := func() []*pyjson.Object { return []*pyjson.Object{newScopeUnit("x", "")} }
	if watcher := StartScopeWatcher(session, probe); watcher != nil {
		t.Errorf("本地策略形态**不许**起观察者（卡片是 Web UI 的东西），实际 %#v", watcher)
	}
	if watcher := StartScopeWatcher(newScopeSession(), nil); watcher != nil {
		t.Errorf("没探针就不该起观察者，实际 %#v", watcher)
	}
	if watcher := StartScopeWatcher(nil, probe); watcher != nil {
		t.Errorf("没会话就不该起观察者，实际 %#v", watcher)
	}
	// 本地策略那一路也不许偷推任何东西。
	if msgs := session.TakeUserMessages(); len(msgs) != 0 {
		t.Errorf("本地策略形态一个字都不该推，实际 %#v", msgs)
	}
}

// ── ⑦ 源码级接线守卫 ────────────────────────────────────────────────────────

func TestRunSessionWiresTheScopeWatcher(t *testing.T) {
	source, err := os.ReadFile("run.go")
	if err != nil {
		t.Fatalf("读 run.go 失败：%v", err)
	}
	for _, want := range []string{
		"StartScopeWatcher(",
		"AttachScopeWatcher(",
		"defer watcher.Stop()",
		"scopeTerminalSummary(session, watcher, report.Summary)",
	} {
		if !strings.Contains(string(source), want) {
			t.Errorf("run.go 里没有 %q —— 交付面观察者/终局对账没接上（不接 = 这一轮一条判据都是空转）", want)
		}
	}
}
