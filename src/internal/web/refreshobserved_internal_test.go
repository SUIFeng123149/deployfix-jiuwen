package web

import (
	"os"
	"strings"
	"sync"
	"testing"

	"deployfix/src/internal/pyjson"
)

func TestRefreshObservedReplacesTheFrozenFirstReading(t *testing.T) {
	session := newScopeSession()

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
	watcher.Wait()

	// 基线：改前 `scopeTerminalSummary` 读到的就是这一份（1 个）。
	if got := scopeGapNoticeFor(session, watcher.ObservedUnits()); !strings.Contains(got, "1 个交付单元") {
		t.Fatalf("首拍那一份是基线（改前它在终局被原样复用），实际报的是：%q", got)
	}
	if got := scopeGapNoticeFor(session, watcher.ObservedUnits()); strings.Contains(got, "vue2") {
		t.Fatalf("首拍里本来没有 vue2，基线就不该点名它：%q", got)
	}

	watcher.RefreshObserved()
	got := scopeGapNoticeFor(session, watcher.ObservedUnits())
	if !strings.Contains(got, "2 个交付单元") {
		t.Errorf("刷新之后必须报**现场**那 2 个（改前会一直报首拍的 1 个），实际：%q", got)
	}
	if !strings.Contains(got, "yudao-ui-admin-vue2") {
		t.Errorf("现场新出现的那一个必须被点名，实际：%q", got)
	}

	watcher.RefreshObserved()
	if got := scopeGapNoticeFor(session, watcher.ObservedUnits()); got != "" {
		t.Errorf("全部到齐之后不许再报缺口（这正是「计数不可复现」的另一半），实际：%q", got)
	}
	if watcher.ObservedUnits() == nil {
		t.Error("探到空也算探过 ⇒ ObservedUnits() 不该回到 nil")
	}
}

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
