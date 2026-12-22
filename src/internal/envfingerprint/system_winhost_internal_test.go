package envfingerprint

import (
	"testing"
	"time"

	"deployfix/src/internal/winhost"
)

// 第十六条轨道（真机栈溢出，2026-09-23）：`winhostDeps` 的两条纪律要**真跑一次**。
//
// 为什么单独开一份**内部**测试（`package envfingerprint`）：被测对象 `gateWinhostRunText`
// 是包内装配，外部测试包看不见它；而"非 nil"级守卫（`assembly_test.go:41-42`）对这次真机
// 崩溃**完全是瞎的** —— 它只断言那两个闭包接上了，从不执行它们（第 208 条：判据住在另一个
// 执行面；第 221 条：验收程序会长期腐坏）。
//
// 判据形状：**`base` 可注入** + `Which` 假装"一定能解析到"⇒ 一定走到 `RunWindows` 的
// `d.RunText` 那一行（`winhost.go:225`）。老写法（wrapper 里回头调 `winhost.RunWindows`）
// 在这里**必然互递归**：栈涨到上限 → `fatal error: stack overflow` → 测试进程直接死
// （响亮红，不是"超时"）。新写法只委派一次原语。
func TestWinhostRunTextGatesAndDelegatesExactlyOnce(t *testing.T) {
	base := winhost.System()
	// 让 `winhost.RunWindows` 的解析一定"成功"（否则它在 :222 就 return 了，
	// 压根走不到会被互递归的那一行 —— 那样这条判据会**空转成绿**）。
	fakeExe := "/deployfix-no-such-dir/deployfix-no-such-tool"
	base.Which = func(string) string { return fakeExe }

	calls := 0
	realRunText := base.RunText
	base.RunText = func(args []string, timeout time.Duration) (int, string) {
		calls++
		return realRunText(args, timeout)
	}

	open := gateWinhostRunText(func(string) string { return "1" }, base)

	// 在**另一个 goroutine**里跑：真出互递归时进程会被 runtime 打死（那是最响的红）；
	// 这里那条超时兜的是另一种坏形态 —— "卡住不回"（全量闸门里不许出现 10 分钟的不明等待）。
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

	// 闸门关着：**一个子进程都不许起**，且回参考实现那句"命令不在"的形状。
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
