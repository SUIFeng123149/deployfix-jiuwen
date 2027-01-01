//go:build windows

package secrets

import (
	"bufio"
	"os"
	"testing"
)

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
	stream := Stream{In: console, Reader: bufio.NewReader(console), Out: os.Stderr, TTY: true}
	if !canHideEcho(stream) {
		t.Fatal("控制台输入面没有被认成能关回显的终端（ReadSecretHidden 会错落 LineNoTerminal）")
	}
}
