package web

// v0.56.99（P1-⑤）：**终局报文里的那个 N 必须是终局现场量出来的**。
//
// 被钉的真实病灶：`scopeWatcher.check()` 只在**第一拍非空**时 fire 一次就 `return`
//（"探针只跑一次"是 v0.56.79 立下、被 `TestScopeWatcherFiresExactlyOnceWithOneNotification`
// 逐条数着探针调用次数钉住的既有契约，**不改**）⇒ `observed` 冻结在首拍，而
// `scopeTerminalSummary` 读的正是它。可交付面是**会变的**：
//
//	① 变少 —— agent 真把前端 clone 进来了（或候选 README 被替换掉）；
//	② 变多 —— 首拍之后才把 `yudao-ui/*/README.md` 铺开（会话起手是空目录，v0.56.79 的原始场景）。
//
// 于是同一次会话、同一份终局现场，报出来的「本次探测到 N 个交付单元从未进入部署范围」
// 取决于**轮询与 agent 谁先跑** —— 计数不可复现，而这个 N 是要顶格写进用户结论、
// 并随 `backfill` 落进 `deployed.json.last_message` 的。
//
// 修法（**不动生命周期**，只在消费点补一次现场读数）：`run.go` 在算终局摘要之前调
// `watcher.RefreshObserved()`；`observed` 照实覆盖（**探到空也覆盖** —— 全部到齐就是
// "没有缺口"这个结论本身），`probed` 记"至少探过一拍"以便读侧在**首拍为空**时也不丢读数。
//
// ⚠ 判据强度如实登记：③是**源码字符串**判据（只保证顺序，把接线写成死代码照样绿）；
// 真正跑起来的是①与② —— 它们用的是**真 `scopeWatcher`**（真 goroutine、真 ticker、
// 真 `fire()`），只是探针是桩。

import (
	"os"
	"strings"
	"sync"
	"testing"

	"deployfix/src/internal/pyjson"
)

// TestRefreshObservedReplacesTheFrozenFirstReading 是①与②的主判据：
// **刷新之后报的是现场那一份，不是首拍那一份**（两个方向都钉）。
func TestRefreshObservedReplacesTheFrozenFirstReading(t *testing.T) {
	session := newScopeSession()

	// 三拍读数：首拍 1 个 → 现场变 2 个（多出一个）→ 现场全到齐（0 个）。
	readings := [][]*pyjson.Object{
		{newScopeUnit("yudao-ui-admin-vue3", "https://gitee.com/yudaocode/yudao-ui-admin-vue3")},
		{
			newScopeUnit("yudao-ui-admin-vue3", "https://gitee.com/yudaocode/yudao-ui-admin-vue3"),
			newScopeUnit("yudao-ui-admin-vue2", "https://gitee.com/yudaocode/yudao-ui-admin-vue2"),
		},
		{},
	}
	var mu sync.Mutex
	index := 0
	probe := func() []*pyjson.Object {
		mu.Lock()
		defer mu.Unlock()
		if index >= len(readings) { // 探多了就停在最后那一拍，别越界
			return readings[len(readings)-1]
		}
		out := readings[index]
		index++
		return out
	}

	watcher := StartScopeWatcher(session, probe)
	if watcher == nil {
		t.Fatal("Web 形态应当起观察者（返回 nil 说明判据的前提就不成立）")
	}
	watcher.Wait() // 首拍非空 ⇒ fire 一次即退出（既有契约）

	// 基线：改前 `scopeTerminalSummary` 读到的就是这一份（1 个）。
	if got := scopeGapNoticeFor(session, watcher.ObservedUnits()); !strings.Contains(got, "1 个交付单元") {
		t.Fatalf("首拍那一份是基线（改前它在终局被原样复用），实际报的是：%q", got)
	}
	if got := scopeGapNoticeFor(session, watcher.ObservedUnits()); strings.Contains(got, "vue2") {
		t.Fatalf("首拍里本来没有 vue2，基线就不该点名它：%q", got)
	}

	// ① 现场变多（首拍之后才铺开的那一个必须被看见）。
	watcher.RefreshObserved()
	got := scopeGapNoticeFor(session, watcher.ObservedUnits())
	if !strings.Contains(got, "2 个交付单元") {
		t.Errorf("刷新之后必须报**现场**那 2 个（改前会一直报首拍的 1 个），实际：%q", got)
	}
	if !strings.Contains(got, "yudao-ui-admin-vue2") {
		t.Errorf("现场新出现的那一个必须被点名，实际：%q", got)
	}

	// ② 现场变少到 0（全到齐）—— **空读数同样是结论**，不许拿首拍那份继续报缺口。
	watcher.RefreshObserved()
	if got := scopeGapNoticeFor(session, watcher.ObservedUnits()); got != "" {
		t.Errorf("全部到齐之后不许再报缺口（这正是「计数不可复现」的另一半），实际：%q", got)
	}
	// 探到空 **不等于** "没探过"：读侧仍要有读数（否则②那本"实测现实"台账会误判成没观测）。
	if watcher.ObservedUnits() == nil {
		t.Error("探到空也算探过 ⇒ ObservedUnits() 不该回到 nil")
	}
}

// TestRefreshObservedKeepsTheTerminalReadingWhenTheFirstProbeWasEmpty 是**另一半**：
//
// 「起手是空目录」（v0.56.79 的原始现场：`D:\yudao` 起手空 ⇒ 首拍探到 0 条 ⇒ 从来没
// `fired`）时，终局现场已经铺开了 —— 这一份**必须**报出来。若读侧还看 `fired`，
// 这个读数会被 `ObservedUnits() == nil` 静默丢掉，缺口照样看不见（等于没修）。
func TestRefreshObservedKeepsTheTerminalReadingWhenTheFirstProbeWasEmpty(t *testing.T) {
	session := newScopeSession()
	var mu sync.Mutex
	var next []*pyjson.Object
	probed := make(chan struct{}, 1)
	probe := func() []*pyjson.Object {
		mu.Lock()
		defer mu.Unlock()
		select {
		case probed <- struct{}{}:
		default:
		}
		return next
	}

	watcher := StartScopeWatcher(session, probe)
	if watcher == nil {
		t.Fatal("Web 形态应当起观察者")
	}
	loopUntil(t, "观察者开始探测", func() bool { return len(probed) > 0 })
	watcher.Stop()
	watcher.Wait()

	if got := watcher.ObservedUnits(); got != nil {
		t.Fatalf("首拍探到空 ⇒ 还没探索过，ObservedUnits() 应当是 nil，实际 %#v", got)
	}

	mu.Lock()
	next = []*pyjson.Object{
		newScopeUnit("yudao-ui-admin-vue3", "https://gitee.com/yudaocode/yudao-ui-admin-vue3"),
	}
	mu.Unlock()

	watcher.RefreshObserved()
	got := scopeGapNoticeFor(session, watcher.ObservedUnits())
	if !strings.Contains(got, "1 个交付单元") {
		t.Errorf("起手空目录 + 终局才铺开现场 ⇒ 这个缺口必须报出来，实际：%q", got)
	}
	if !strings.Contains(got, "yudao-ui-admin-vue3") {
		t.Errorf("要逐条点名，实际：%q", got)
	}

	// nil 观察者（CLI 形态 / 没起观察者那条路）不许 panic。
	var nilWatcher *scopeWatcher
	nilWatcher.RefreshObserved()
}

// TestRunSessionRefreshesTheScopeReadingBeforeTheTerminalSummary 是③：**接线的顺序**判据。
//
// 两条"便宜判据"的已知弱点都在这里堵一道（放水反证实测踩到过）：
//
//	① 只 `Contains("watcher.RefreshObserved()")` 会被**注释掉的那一行**骗过
//	   ⇒ 这里比的是**整行 trim 之后逐字等于**那句话（注释行的 trim 以 `//` 开头，匹配不上）；
//	② 只验"出现过"会被**写在组装之后**骗过（等于没修，报文已经拼完了）
//	   ⇒ 这里比的是**两句话在源码里的先后位置**。
func TestRunSessionRefreshesTheScopeReadingBeforeTheTerminalSummary(t *testing.T) {
	source, err := os.ReadFile("run.go")
	if err != nil {
		t.Fatalf("读 run.go 失败：%v", err)
	}
	refreshLine, terminalLine := -1, -1
	for number, line := range strings.Split(string(source), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "watcher.RefreshObserved()" && refreshLine < 0 {
			refreshLine = number
		}
		if strings.Contains(line, "scopeTerminalSummary(session, watcher, report.Summary)") && terminalLine < 0 {
			terminalLine = number
		}
	}
	if refreshLine < 0 {
		t.Fatal("`run.go` 必须以一句**真的会执行**的 `watcher.RefreshObserved()` 收尾（P1-⑤ 的接线）；" +
			"只有注释里写着它不算")
	}
	if terminalLine < 0 {
		t.Fatal("`run.go` 里那句终局组装不见了（v0.56.84 的接缝）")
	}
	if refreshLine > terminalLine {
		t.Errorf("`RefreshObserved()`（第 %d 行）必须在 `scopeTerminalSummary(...)`（第 %d 行）**之前**，"+
			"否则刷新的那一份读数到不了报文里", refreshLine+1, terminalLine+1)
	}
}
