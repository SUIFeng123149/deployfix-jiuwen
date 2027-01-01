package envfingerprint

import (
	"testing"
	"time"

	"deployfix/src/internal/winhost"
)

func TestWinhostRunTextGatesAndDelegatesExactlyOnce(t *testing.T) {
	base := winhost.System()
	fakeExe := "/deployfix-no-such-dir/deployfix-no-such-tool"
	base.Which = func(string) string { return fakeExe }

	calls := 0
	realRunText := base.RunText
	base.RunText = func(args []string, timeout time.Duration) (int, string) {
		calls++
		return realRunText(args, timeout)
	}

	open := gateWinhostRunText(func(string) string { return "1" }, base)

	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = winhost.RunWindows(open, []string{"deployfix-no-such-tool"}, time.Second)
	}()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("winhost.RunWindows 30 秒没回来：闸门后的那一步可能又回头调了 winhost.RunWindows（互递归）")
	}
	if calls != 1 {
		t.Errorf("闸门开着时应当**恰好委派一次**原语（worker 跑了几次子进程 = %d）—— "+
			"0 次说明没走到原语（互递归/被吞了）、>1 次说明多跑了一遍（两边都在解析 exe）", calls)
	}

	closed := gateWinhostRunText(func(string) string { return "" }, base)
	before := calls
	code, output := closed.RunText([]string{fakeExe}, time.Second)
	if code != 127 || output != "" {
		t.Errorf("闸门关着时应当回 (127, \"\")，实际 (%d, %q)", code, output)
	}
	if calls != before {
		t.Errorf("闸门关着时不许真起子进程（原语被调了 %d 次）", calls-before)
	}
}
