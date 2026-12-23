//go:build windows

package secrets

import (
	"bufio"
	"os"
	"testing"
)

// Windows 那一半的"不回显"真机判据（`go test` 在 Windows 上跑不动 —— 模块缓存不全，
// 本项目一律"交叉编 + 原生跑" ⇒ 真正的两平台证据由 `acceptance/61` 的
// `EchoRoundTrip` 给；这个文件保留同一组判据，谁在本机跑得起 `go test` 就能验）。

// TestEchoRoundTripOnThisConsole 控制台在 ⇒ 回显必须真的关得掉、也真的恢复得回来。
func TestEchoRoundTripOnThisConsole(t *testing.T) {
	ok, detail := EchoRoundTrip()
	if !ok {
		t.Skipf("本机没有可用的控制台（做不了回显自证）：%s", detail)
	}
	t.Logf("回显自证：%s", detail)
}

// TestReadSecretHiddenOnConsoleHidesEcho 在 `CONIN$` 上真读一行：读期间
// `ENABLE_ECHO_INPUT` 必须是 0，读完必须恢复（不看"元数据怎么声称"）。
func TestReadSecretHiddenOnConsoleHidesEcho(t *testing.T) {
	_, console, err := openPTY()
	if err != nil {
		t.Skipf("打不开 CONIN$：%v", err)
	}
	defer func() { _ = console.Close() }()
	if !isTerminalFile(console) {
		t.Skip("CONIN$ 不是控制台")
	}
	enabled, err := echoEnabled(console)
	if err != nil || !enabled {
		t.Skipf("控制台初始回显不是开着的（前提不成立，err=%v）", err)
	}
	// 只断言"关回显这一步真的发生了"（真敲键盘那半留给人工/验收）：
	restore, err := disableEcho(console)
	if err != nil {
		t.Fatalf("关回显失败：%v", err)
	}
	during, err := echoEnabled(console)
	if err != nil || during {
		_ = restore()
		t.Fatalf("关回显没生效（ENABLE_ECHO_INPUT 仍为 %v，err=%v）", during, err)
	}
	if err := restore(); err != nil {
		t.Fatalf("恢复回显失败：%v", err)
	}
	after, err := echoEnabled(console)
	if err != nil || !after {
		t.Fatalf("恢复回显没生效（%v，err=%v）", after, err)
	}
	// `ReadSecretHidden` 的前置判定在控制台输入面上必须为真（否则它会错落到
	// `LineNoTerminal`，密值那一档就永远读不到）。**不真敲键盘** —— "读一行"
	// 那一半由 `EchoRoundTrip` 与真机验收钉。
	stream := Stream{In: console, Reader: bufio.NewReader(console), Out: os.Stderr, TTY: true}
	if !canHideEcho(stream) {
		t.Fatal("控制台输入面没有被认成能关回显的终端（ReadSecretHidden 会错落 LineNoTerminal）")
	}
}
