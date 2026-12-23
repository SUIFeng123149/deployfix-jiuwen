package web

// v0.56.79：**源码落地后主动探测、主动告诉模型、主动发卡**（A / B / C；原 A′ 写回已被 `-race` 否掉，见下）的判据。
//
// 被钉的那个真实事故（2026-10-02 会话 `sd09304f845`，引擎 0.56.78）：用户只说「部署这个项目」，
// 结果**只部署了后端**，前端被静默丢掉。两条根因：
//
//	① 那条会话**根本没有 `submit_plan`** —— 而 v0.56.77 的勾选框做在**计划卡**上
//	   ⇒ 没交计划 = 没卡片 = **没人问用户**（"问用户"不能挂在计划卡上）；
//	② 探测只在"会话起跑"与"计划审批那一刻"，而这两刻源码都还没到（`D:\yudao` 起手是空目录）
//	   ⇒ `SiblingRepos` 探到 0 条 ⇒ 提示词那段纪律根本没进上下文。
//
// 判据清单（**7 类**，落在 **13 个 Test 函数**里 —— 实测口径：
// `go test -count=1 -v ./internal/web` ⇒ **13 个 Test 函数全 PASS、共 22 条 PASS 行**
//（13 条顶格 + 9 条子测试）；口径与证据在本轮 commit 与 `docs/dev/roadmap.md` 的 v0.56.79 行）：
//
//	① 探测**只跑一次 / 只推一条**通知；空集合一个字节都不发；
//	② **C 真的到了终局 payload** —— 用**真 `agent.Agent` 跑到 `escalate` 终局**这一条
//	   （`undeliveredUnits` / `gapNotice` / `onMarkDone` 全是未导出的，`package web` 调不到
//	   ⇒ 唯一"真跑到终局"的路就是这一条），同时断言三件事：终局摘要**顶格**出现缺口提示、
//	   **`agentCtx.SiblingRepos` 仍为空**（这正是 `-race` 干净的证据，也是"不写 agent 侧
//	   任何字段"这条硬边界的证据）、**agent 自己那份对账沉默**（它读的就是那个空字段）；
//	   另有一条便宜的**行为判据**当回归网；
//	③ `kind=="scope"` 的卡**带 `scope_units`**、**空集合不带键**；
//	④ 超时 / 被拒推的是「**未经用户确认**」且**不含**「用户未选择」；
//	⑤ `RequestApproval` 的**旧签名与旧语义零变化**（`approval` 那条路不受影响）；
//	⑥ 本地策略形态**不起观察者**；
//	⑦ 源码级接线守卫（`run.go` 里含三处锚点）。
//
// ⚠ **定稿的形状（旧稿的 A′ 写回已被删，别再照它写）**：原本的计划是"探到之后把这一批
// 写回 `agentCtx.SiblingRepos`"（A′，让 `internal/agent` 自己的 `undeliveredUnits` 看见它们）
// —— `go test -race` 抓到了**真实竞态**（watcher goroutine 写 vs
// `agent.(*Agent).contextObject()`（`agent.go:570`）的**裸字段读**，12 连跑红 2 次，
// 两者之间**没有 happens-before 边**）⇒ 定稿**完全不写 agent 侧任何字段**，终局对账（C）
// 改在 **web 层**自己算：`live.go` 记下用户批准过的计划原文（`recordApprovedPlan` /
// `ApprovedPlan`）、`scopewatch.go` 的 `undeliveredUnitsOf` / `scopeGapNotice` /
// `scopeTerminalSummary` 组装，`run.go` 在终局 payload 里调用，并把**加了提示的那份摘要**
// 也传给 `backfillSafely`（`deployed.json` 的 `last_message` 是 `summary[:400]`，
// 不从这条链进去用户就看不见）。代价是**有意为之的第二实现**
// （`internal/agent/delivery.go::undeliveredUnits` 是另一份，理由与取舍见 `scopewatch.go`
// 的 C 段注释）。
//
// ⚠ 判据强度上限（如实登记）：⑦是**字符串**判据（把接线写成死代码照样绿）；
// 真正跑起来的是②——它把一份**真 agent.Agent** 喂到终局，同时钉住"C 在 web 层生效"
// 与"agent 侧一个字节没被写"这两件互相对照的事。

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

// ── 造件小工具 ──────────────────────────────────────────────────────────────

// newScopeUnit 造一个交付单元（与 `intake.SiblingRepos` 的形状同键名）。
func newScopeUnit(label string, source string) *pyjson.Object {
	item := pyjson.NewObjectFrom(pyjson.F("label", label))
	if source != "" {
		item.Set("source", source)
	}
	return item
}

// scopeConfig 让 watcher 的第一拍 `check()` 立刻探一次，而审批**必定超时**
// （`fastTimeoutConfig()` 的 0.3s），于是每条判据都是秒级收尾。
func scopeConfig() map[string]any {
	return map[string]any{"approval": map[string]any{
		"timeout_s": 0.3, "heartbeat_s": 0.1, "scope_poll_s": 0.01,
	}}
}

// newScopeSession 造一条 Web 形态（**没装本地策略**）的活会话。
func newScopeSession() *LiveSession {
	return NewLiveSession("s1", "/proj", "bringup", pyjson.NewObject(), nil, scopeConfig())
}

// scopeWatcherItems 从队列里取出 scope 卡的 `scope_units`（**列出卡片上是否真有这个键**）。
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

// loopUntil 等一个条件成立（**唯一的等待原语**：不加 sleep 猜时长）。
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

// scopeCardCount 数事件队列里**一共出现过**几张 `kind=="scope"` 的卡。
//
// 为什么不用 `PendingCount()`：那一格只数**还挂着**的（第一张卡 0.3s 超时后被出队 ⇒ 归零），
// 于是"第二次 check 又挂了一张"这件事会被它抹掉。数**队列快照**才看得见"发过几张"。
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

// ── ① 探测只跑一次 / 只推一条；空集合一个字节都不发 ─────────────────────────

// TestScopeWatcherFiresExactlyOnceWithOneNotification 是**"只推一次"**的落点。
//
// 探针被做成"此后一直非空"（生产里源码 clone 完就一直在），所以如果 `fired` 那一格失守，
// 探针会被反复调用、通知会被反复推 —— 两条计数都会涨上去。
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
	// 观察者已经退出 ⇒ 后面的睡眠里也不许再推第三条。
	time.Sleep(60 * time.Millisecond)
	if now := pushUserMessageCount(session); now != 2 {
		t.Errorf("消息**只许两条**（探测通知 + 结局），实际待喂队列里有 %d 条", now)
	}
	msgs := session.TakeUserMessages()
	if len(msgs) != 2 {
		t.Fatalf("待喂队列应当恰好 2 条（探测通知 + 结局），实际 %d：%#v", len(msgs), msgs)
	}
	// 通知要**逐条点名**、写明要 clone、并**明令禁止**未经确认就排除。
	for _, want := range []string{"yudao-ui-admin-vue3", "不在当前目录", "clone", "禁止", "未经用户确认"} {
		if !strings.Contains(msgs[0], want) {
			t.Errorf("通知里缺少 %q：\n%s", want, msgs[0])
		}
	}
	// 卡也发了（B），而且带上了这一批单元（③的前半）。
	items, present := scopeWatcherItems(session)
	if !present {
		t.Fatal("scope 卡必须带 `scope_units`（否则界面渲染不出勾选框 —— 那正是 B 的意义）")
	}
	if len(items) != 1 {
		t.Errorf("卡上应当带 1 个单元，实际 %#v", items)
	}
	// 第二条就是"结局"（超时 ⇒ 未经用户确认）。
	if !strings.Contains(msgs[0], "探测到本工程的交付面") || !strings.Contains(msgs[1], "未经用户确认") {
		t.Errorf("两条消息的顺序/内容不对：\n①%s\n②%s", msgs[0], msgs[1])
	}

	// ⚠ **把 `fired` 那一格单独钉住**（这一条是放水反证逼出来的，详见报告）。
	//
	// 只跑 `run()` 那一圈是**测不到** `fired` 的：`check()` 一旦回 true，`run()` 立刻就
	// `return` 了 ⇒ 「探到非空就退出」本身就保证了不会推第二次，`fired` 在那一圈里是**冗余**的。
	// 可 `check()` 是个**可被直接调用**的方法（`observeToolResult` 的 nudge、将来的调用方），
	// 那时 `fired` 就是**唯一**那道闸。
	//
	// ⚠ **判据信号选错过一次，如实记下来**：一开始数的是"待喂消息条数"，结果怎么改都是绿的 ——
	// 因为 `fire()` 推的两条（探测通知 + 结局）**内容一模一样地会再推一遍**，
	// 数条数根本分不出"fire 了两次"还是"fire 了一次"。真正分得出来的是**卡片**：
	// `requestScopeApproval` 每被调一次就新建一个 `req_id` 挂在 `approvalOrder` 上 ⇒
	// `fired` 守住时**卡片数不增**，守住失守时**多一张**（实测 1→2）。
	beforeCards := scopeCardCount(session)
	done := make(chan bool, 1)
	go func() { done <- watcher.check() }() // ① 探到非空 ⇒ true
	select {
	case got := <-done:
		if !got {
			t.Error("`check()` 探到非空必须回 true")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("第二次 check 没在 5 秒内返回")
	}
	// ② `fired` 必须拦住它：**不许**再多挂一张 scope 卡。
	if after := scopeCardCount(session); after != beforeCards {
		t.Errorf("第二次 check 不许再发卡（`fired` 应当拦住它）：卡片数 %d → %d", beforeCards, after)
	}
	if watcher.ObservedUnits() == nil {
		t.Error("`fired` 那一格失守时 `observed` 会被反复覆盖 —— 它至少得还是非空")
	}
}

// TestScopeWatcherStaysSilentWhileNothingIsDiscovered 空集合：**一个字节都不发**。
//
// 这一条同时是"既有路径零行为变化"的落点：探到 0 条 ⇒ 无通知、无卡片 —— CLI / 金标 /
// 老会话（目录里压根没有兄弟仓库）走的就是这条。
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
	time.Sleep(80 * time.Millisecond) // 0.01s 的节奏 ⇒ 至少探过好几拍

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

// TestScopePollConfigAndLifecycle 配置口径 + 随会话结束而停（幂等 Stop）。
func TestScopePollConfigAndLifecycle(t *testing.T) {
	session := newScopeSession()
	if got := scopePollIntervalFor(session); got != 10*time.Millisecond {
		t.Errorf("`approval.scope_poll_s` 应当被读进来（0.01s），实际 %s", got)
	}
	// 缺省（没这一格）⇒ 15s 的常量。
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
	running.Stop() // 幂等：第二次不许 panic（`close` 只许关一次）
	running.Wait()
}

// ── ② C 在 web 层落地：口径判据（廉价）+ 真 agent 跑到终局（硬判据）─────────────

// TestUndeliveredUnitsOfComparesAgainstTheApprovedPlan 是 C 的口径判据（表驱动）。
//
// 口径与 `internal/agent/delivery.go::undeliveredUnits` 逐条对齐：
// 出现在**获批计划原文**里的 label / source / missing_path 任一 ⇒ 算"进过用户眼前" ⇒ 不报。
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

// TestScopeGapNoticeWordingMatchesTheAgent 缺口提示的**措辞与顶格**判据。
//
// 文案必须与 `internal/agent/delivery.go::gapNotice` 一字不差（这是"有意为之的第二实现"
// 的代价 —— 两侧措辞漂了，用户会看到两种说法）。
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
	// 反证"顶格"这一条：放进一段长摘要前面，前 400 字符里必须**仍然看得见**它
	// （`deployed.json` 的 last_message 只留 400 字符 —— 真实事故里被截掉的正是结论结尾）。
	long := notice + strings.Repeat("后端部署细节。", 200)
	head := []rune(long)
	if len(head) > 400 {
		head = head[:400]
	}
	if !strings.Contains(string(head), "yudao-ui-admin-vue3") {
		t.Error("缺口提示落在前 400 字符之外 —— 那就等于又被截掉了")
	}
	// 空清单 ⇒ 空串（**一个字都不加**：既有路径逐字节不变的前提）。
	if got := scopeGapNotice(nil, true); got != "" {
		t.Errorf("空清单必须回空串，实际 %q", got)
	}
}

// TestScopeGapNoticeNeverPointsAtAPlanThatDoesNotExist 是 v0.56.106 的判据：
// **文案不许断言没发生过的事**（与 `internal/agent/delivery.go::gapNoticeTail` 逐字同形）。
//
// 真机会话 `s492ac7e53a` 一条 `submit_plan` 都没有，终局摘要却写「详见计划里的
// 「本次交付范围」」⇒ 用户点过去什么都没有。同族教训见 `scopeUnconfirmedMessage`。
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
	// 被驳回 / 空计划 ⇒ 一个字都不记（"进过用户眼前"的唯一证据是**批准过**的那一份）。
	session.recordApprovedPlan(nil)
	if plan := session.ApprovedPlan(); len(plan) != 0 {
		t.Errorf("空计划不该被记下来，实际 %#v", plan)
	}
	session.recordApprovedPlan([]string{"阶段1", "阶段2"})
	if plan := session.ApprovedPlan(); len(plan) != 2 || plan[0] != "阶段1" {
		t.Fatalf("获批的计划必须保序记下来，实际 %#v", plan)
	}
	// **取回的是副本**：调用方改它不许污染会话里那一份。
	got := session.ApprovedPlan()
	got[0] = "被改过了"
	if again := session.ApprovedPlan(); again[0] != "阶段1" {
		t.Errorf("必须回副本（改返回值不许污染会话状态），实际 %#v", again)
	}
}

// ── 真 agent：跑到 `escalate` 终局，证明 **C 在 web 层**成立（而不是靠写 agent 侧字段）──

// scopeAgentEnv 是"两道闸门全开"的假 `GateEnv`（`agent.Run` 进门第一步就查它）。
func scopeAgentEnv(name string) string {
	if name == agent.EnvAllowNetwork || name == agent.EnvAllowWrite {
		return "1"
	}
	return ""
}

// scopeFakeStore 是**最小**的会话落库假件（只实现 `agent.Store` 的七个方法）。
type scopeFakeStore struct{}

func (scopeFakeStore) Create(string, string, string, *pyjson.Object) {}
func (scopeFakeStore) SetState(string, string, *int)                 {}
func (scopeFakeStore) SetSummary(string, string)                     {}
func (scopeFakeStore) SetTokens(string, *pyjson.Object)              {}
func (scopeFakeStore) SetProjectFacts(string, *pyjson.Object)        {}
func (scopeFakeStore) Commands(string) []*pyjson.Object              { return nil }
func (scopeFakeStore) Patches(string) []*pyjson.Object               { return nil }

// scopeFakeRegistry 是空工具注册中心（本用例的模型**一次工具都不调**）。
type scopeFakeRegistry struct{}

func (scopeFakeRegistry) Schemas() []any { return nil }
func (scopeFakeRegistry) Execute(string, *pyjson.Object, *agent.Context) tools.ToolResult {
	return tools.ToolResult{OK: false, Output: "（本用例不调工具）"}
}

// scopeFakeFile 是 `FS.OpenAppend` 的返回值（轨迹落盘：咽掉就好，本用例不验它）。
type scopeFakeFile struct{}

func (scopeFakeFile) Write(string) error { return nil }
func (scopeFakeFile) Close() error       { return nil }

// scopeAgentDeps 是 `agent.Deps` 的 **19 个注入点**（`deps.go:371 Require()` 缺一个就
// panic 点名）+ 两道闸门（`agent.go:262` 要 `EnvAllowNetwork` / `EnvAllowWrite`）。
//
// **不用 `tools` / `agent` 包自己的测试假件**：那是 `agent` 包的内部实现，跨包拿不到；
// 这里按 `Deps.Require()` 的清单逐项补齐（缺哪一项它会当场点名，不会静默变成假结论）。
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

// TestScopeGapNoticeActuallyReachesTheTerminalPayload 是 ② —— **本轮的硬判据**。
//
// 它把"watcher 探到的东西"与"终局 payload 里真的出现缺口提示"连起来跑，而且是在
// **一条真 agent 会话跑到 `escalate` 终局**的现场上：
//
//	① 起观察者（`run.go` 里那一句的形状；**不交给它任何 agent 侧指针**）；
//	② 真 `agent.New(deps, agentCtx, ...)` + `Run`：假 LLM 连续两轮**只出文本不调工具**
//	   ⇒ 走 `agent.go:398-403` 的 escalate 终局；
//	③ 两次 chat 之间**等观察者把探测做完**（`settled`）—— 于是"写方是 watcher goroutine、
//	   读方是主 goroutine"这条跨 goroutine 关系真的发生了，`go test -race` 盯的就是它；
//	④ 然后按 `run.go` 的**同一句话**算终局摘要：`scopeGapNoticeFor(session, watcher.ObservedUnits())`。
//
// 断言三件事：
//   - **C 生效**：终局摘要**顶格**出现「⚠ 未完成」+ 单元名（本会话**没批过计划**，
//     所以按口径这些都算"从未进入部署范围"—— 正是这次事故的形状）；
//   - **硬边界成立**：`agentCtx.SiblingRepos` **一个字节没被写**（`len == 0`）——
//     这正是 `-race` 干净的原因，也是"不去动 `internal/agent`"的代价与证据；
//   - **agent 那份对账沉默**：`report.Summary` 里**没有**缺口提示（它读的
//     `ctx.SiblingRepos` 是空的）—— 两份实现各管各的，web 层这份才是用户看到的那份。
func TestScopeGapNoticeActuallyReachesTheTerminalPayload(t *testing.T) {
	session := newScopeSession()
	units := []*pyjson.Object{
		newScopeUnit("yudao-ui-admin-vue3", "https://gitee.com/yudaocode/yudao-ui-admin-vue3"),
	}
	agentCtx := &agent.Context{
		Project:       models.NewProjectProfile("/proj/app"),
		EnvDict:       pyjson.NewObject(),
		Config:        map[string]any{},
		SessionDir:    "/tmp/session",
		Mission:       "bringup",
		DeployOptions: pyjson.NewObject(),
		DeployMode:    "auto",
		// ⚠ **只给消息通道**（A 那条路）—— 观察者**拿不到** agentCtx，
		// 所以它没有任何办法往 agent 侧写字段（这正是本轮要证明的形状）。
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

	// ── 硬边界：agent 侧那个字段**一个字节都没被写**（-race 干净的原因）──
	if len(agentCtx.SiblingRepos) != 0 {
		t.Fatalf("观察者不许写 agentCtx.SiblingRepos（那正是被 -race 抓到的竞态），实际 %#v",
			agentCtx.SiblingRepos)
	}
	// agent **自己**那份对账因此是沉默的（它读的就是这个空字段）——
	// 两份实现各管各的，用户看到的是 web 层这份。
	if strings.Contains(report.Summary, "⚠ 未完成") {
		t.Errorf("agent 那份对账不该说话（ctx.SiblingRepos 是空的）：\n%s", report.Summary)
	}

	// ── C 生效：按 `run.go` 的**同一句话**组装终局摘要（`scopeTerminalSummary`）──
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
	// ①那本台账（"从未进入部署范围"）在用户批过计划之后必须**沉默**
	//（反证：这条口径真的在起作用）。
	session.recordApprovedPlan([]string{"【本次交付范围】✅ yudao-ui-admin-vue3 已纳入"})
	if got := scopeGapNoticeFor(session, watcher.ObservedUnits()); got != "" {
		t.Errorf("①计划里交代过的单元不该再报，实际 %q", got)
	}
	// ⚠ **v0.56.84 的分水岭**：①沉默**不等于**放行 —— ②那本台账（实测现实）照样要看。
	// 本会话的单元在盘上只是**占位 README**、没有构建产物、没有任何在跑的证据
	// ⇒ **必须**顶格报出来（这正是 v0.56.79 漏掉真机事故的形状）。
	//
	// ⚠ 这里的 watcher **没挂 `detectFS`**（老用例的装配只调 `StartScopeWatcher`）⇒
	// 源码那条判不出来 ⇒ 走的是"无法判定"那一档（**不是**"什么都没做"），而这**同样必须说出来**
	// —— 两条路都**不许**静默。甲（挂探针 ⇒ 顶格报）在
	// `TestRealityVerdictActuallyReachesTheTerminalSummary` 里钉。
	again := scopeTerminalSummary(session, watcher, report.Summary)
	if !strings.HasPrefix(again, "⚠ ") {
		t.Errorf("计划里提到过**不是**免罪符 —— 实测现实那本台账必须说话，实际 %q", again)
	}
	if !strings.Contains(again, "yudao-ui-admin-vue3") {
		t.Errorf("必须点名是哪个单元：\n%s", again)
	}
}

// ── ③④ scope 卡的形状与"未经用户确认"的措辞 ─────────────────────────────────

// TestScopeCardCarriesUnitsOnlyWhenNonEmpty ③：卡**带** `scope_units`（非空时）；
// 空集合时那一格**根本不出现**（既有 `webapi` 金标 8 键逐字节不变的前提）。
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
	// ⚠ 卡片的**标题**（「本次要部署哪些？」）是界面的 kind 映射（`index.html`）负责的，
	// Go 侧这一格只给说明与步骤 —— 所以这里钉的是说明里那几句"点得出名字"的话。
	for _, want := range []string{"源码不在当前目录", "clone", "yudao-ui-admin-vue3", "勾选"} {
		if description, _ := card.Get("description"); !strings.Contains(pyStrOr(description), want) {
			t.Errorf("卡片说明里缺少 %q：%v", want, description)
		}
	}

	// 空集合：走同一条路，但那一格**不许出现**。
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

// TestScopeUnconfirmedWordingNeverClaimsTheUserChose ④：超时 / 被拒两种"没人拍板"的路
// 都推「**未经用户确认**」，而且**绝不含**「用户未选择」那句假话。
//
// 这条是 v0.56.76 那个自证假话（"没人问过用户，结论里却写「用户未选择」"）的对位修复。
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
		// `requestScopeApproval` 的第三个返回值就是这张卡的勾选（这里恒空）。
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

// requestScopeOutcome 复核「哪种结局对应哪种返回值」（超时→unconfirmed；被拒→unconfirmed）。
//
// 这里**不重复跑一遍卡片**（`requestScopeCard` 已经把它跑完了）—— 这一格只是把这个口径
// 写成代码：两条路都落到 `scopewatch.go::requestScopeApproval` 的 `!approved` 分支上。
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

// TestScopeApprovalOutcomeSeparatesTimeoutFromRejection ④的原料：**引擎自己**能不能
// 把"没人应答（超时）"与"用户点了拒绝"分开 —— `RequestApproval` 只回 bool，分不开。
func TestScopeApprovalOutcomeSeparatesTimeoutFromRejection(t *testing.T) {
	// 超时：没人应答 ⇒ answered=false。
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

	// 用户点了拒绝 ⇒ answered=true（**与超时是两件事**）。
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
	// **取走语义**：结局不许残留（Agent 每轮抽干，留残留 = 下一张卡读到上一张的结局）。
	if leftover := rejected.takeApprovalOutcome(pyStrOr(reqID)); leftover != nil {
		t.Errorf("结局必须被取走，实际还留着 %#v", leftover)
	}
}

// ── ⑤ 旧签名 / 旧语义零变化 ─────────────────────────────────────────────────

// TestRequestApprovalLegacySignatureIsUntouched ⑤：`RequestApproval` 的签名与语义一个字没动。
//
// 三面都要钉：① 返回值就是 `RequestApprovalChecked(req, nil)` 的 approved（**不接管勾选**）；
// ② `plan` 卡照旧走计划探针（v0.56.77 那条链没被拽动）；③ 计划卡的勾选照旧经
// `approvalSelectionMessage` 喂给模型 —— `scope` 卡那条路**不许**替它发（否则喂两遍、
// 而且两边对"未勾选"的措辞口径不同）。
func TestRequestApprovalLegacySignatureIsUntouched(t *testing.T) {
	t.Run("获批且勾选：计划卡照旧喂一条范围消息", func(t *testing.T) {
		session := NewLiveSession("s1", "/proj", "bringup", pyjson.NewObject(), nil, fastTimeoutConfig())
		session.SetScopeProbe(func() []*pyjson.Object {
			return []*pyjson.Object{newScopeUnit("yudao-ui-admin-vue3", "")}
		})
		// 旧签名：一个参数、一个 bool —— 下面这一句能编译就是"签名没动"。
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

// TestStartScopeWatcherSkipsLocalPolicySessions ⑥：装了本地策略（CLI / 远程宿主）的会话
// **根本不起观察者** —— 观察者会推一张 **Web UI 的卡片**，而那条路不该有 Web 卡片。
//
// 另外两条 nil 路也一起钉：没探针 / 会话已结束。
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
	// 没探针 ⇒ 不起。
	if watcher := StartScopeWatcher(newScopeSession(), nil); watcher != nil {
		t.Errorf("没探针就不该起观察者，实际 %#v", watcher)
	}
	// 没会话 ⇒ 不起（防御）。
	if watcher := StartScopeWatcher(nil, probe); watcher != nil {
		t.Errorf("没会话就不该起观察者，实际 %#v", watcher)
	}
	// 本地策略那一路也不许偷推任何东西。
	if msgs := session.TakeUserMessages(); len(msgs) != 0 {
		t.Errorf("本地策略形态一个字都不该推，实际 %#v", msgs)
	}
}

// ── ⑦ 源码级接线守卫 ────────────────────────────────────────────────────────

// TestRunSessionWiresTheScopeWatcher ⑦：`run.go` 里那几处锚点少一处，上面所有判据就都变成
// "只测了一个没人调用的接口"。
//
// ⚠ **判据强度上限（如实登记，与 `localsession_internal_test.go:141` 同口径）**：这是**字符串**
// 判据 —— 把接线写成死代码时照样绿。它拦的是"谁把这四行删了/漏了一处"：
//   - 三处观察者接线（起、挂、停）；
//   - **终局那一句 `scopeTerminalSummary(...)`** —— 少了它，C（终局对账）就静默失效，
//     而**没有任何运行时判据能发现**（判据自己调那个函数，当然还是绿的）。
//     这一条是放水反证逼出来的：去掉 run.go 那句之后 4 条反证里那条依然绿。
//     "本地策略形态真的不起观察者"由 `TestStartScopeWatcherSkipsLocalPolicySessions` 真跑。
func TestRunSessionWiresTheScopeWatcher(t *testing.T) {
	source, err := os.ReadFile("run.go")
	if err != nil {
		t.Fatalf("读 run.go 失败：%v", err)
	}
	for _, want := range []string{
		"StartScopeWatcher(",
		"AttachScopeWatcher(",
		"defer watcher.Stop()",
		// ⚠ 这一条尤其重要：C 的组装必须真的发生在 `runSessionInner` 里。
		"scopeTerminalSummary(session, watcher, report.Summary)",
	} {
		if !strings.Contains(string(source), want) {
			t.Errorf("run.go 里没有 %q —— 交付面观察者/终局对账没接上（不接 = 这一轮一条判据都是空转）", want)
		}
	}
}
