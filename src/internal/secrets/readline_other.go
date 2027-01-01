//go:build !windows

package secrets

import (
	"fmt"
	"os"
	"runtime"
	"unsafe"

	"golang.org/x/sys/unix"
)

const (
	// linux：TCGETS / TCSETS。
	termiosGetLinux = 0x5401
	termiosSetLinux = 0x5402
	// darwin / *BSD：TIOCGETA / TIOCSETA。
	termiosGetBSD = 0x40487413
	termiosSetBSD = 0x80487414
	// linux 的 PTY 面：TIOCSPTLCK（解锁从设备）/ TIOCGPTN（取从设备号）。
	ptyUnlockLinux = 0x40045431
	ptyNumberLinux = 0x80045430
)

// termiosRequests 按平台给 (取值, 设值) 两个 ioctl 请求号。
func termiosRequests() (uint, uint) {
	switch runtime.GOOS {
	case "darwin", "freebsd", "netbsd", "openbsd", "dragonfly":
		return termiosGetBSD, termiosSetBSD
	}
	return termiosGetLinux, termiosSetLinux
}

// isTerminalFile 这个文件是不是交互终端（termios 取得回来 = 是）。
func isTerminalFile(file *os.File) bool {
	if file == nil {
		return false
	}
	get, _ := termiosRequests()
	_, err := unix.IoctlGetTermios(int(file.Fd()), get)
	return err == nil
}

// echoEnabled 现在这个终端上回显是开着的吗（自证 / 测试用）。
func echoEnabled(file *os.File) (bool, error) {
	get, _ := termiosRequests()
	state, err := unix.IoctlGetTermios(int(file.Fd()), get)
	if err != nil {
		return false, err
	}
	return state.Lflag&unix.ECHO != 0, nil
}

func setEchoEnabled(file *os.File, enabled bool) error {
	get, set := termiosRequests()
	state, err := unix.IoctlGetTermios(int(file.Fd()), get)
	if err != nil {
		return err
	}
	if enabled {
		state.Lflag |= unix.ECHO
	} else {
		state.Lflag &^= unix.ECHO
	}
	return unix.IoctlSetTermios(int(file.Fd()), set, state)
}

func disableEcho(file *os.File) (func() error, error) {
	get, set := termiosRequests()
	original, err := unix.IoctlGetTermios(int(file.Fd()), get)
	if err != nil {
		return nil, err
	}
	hidden := *original
	hidden.Lflag &^= unix.ECHO
	if err := unix.IoctlSetTermios(int(file.Fd()), set, &hidden); err != nil {
		return nil, err
	}
	return func() error { return unix.IoctlSetTermios(int(file.Fd()), set, original) }, nil
}

func openPTY() (*os.File, *os.File, error) {
	if runtime.GOOS != "linux" {
		return nil, nil, fmt.Errorf("这一平台（%s）没有 PTY 自证（只实现了 linux）", runtime.GOOS)
	}
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		return nil, nil, err
	}
	unlock := int32(0)
	if _, _, errno := unix.Syscall(unix.SYS_IOCTL, master.Fd(), ptyUnlockLinux,
		uintptr(unsafe.Pointer(&unlock))); errno != 0 {
		_ = master.Close()
		return nil, nil, errno
	}
	number := int32(0)
	if _, _, errno := unix.Syscall(unix.SYS_IOCTL, master.Fd(), ptyNumberLinux,
		uintptr(unsafe.Pointer(&number))); errno != 0 {
		_ = master.Close()
		return nil, nil, errno
	}
	slave, err := os.OpenFile(fmt.Sprintf("/dev/pts/%d", number), os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		_ = master.Close()
		return nil, nil, err
	}
	return master, slave, nil
}

func EchoRoundTrip() (bool, string) {
	master, slave, err := openPTY()
	if err != nil {
		return false, "开不了伪终端（无法自证）：" + err.Error()
	}
	defer func() { _ = master.Close() }()
	defer func() { _ = slave.Close() }()
	if !isTerminalFile(slave) {
		return false, "伪终端从设备没有被认成终端（termios 取不回来）"
	}
	get, set := termiosRequests()
	original, err := unix.IoctlGetTermios(int(slave.Fd()), get)
	if err != nil {
		return false, "读不到初始 termios：" + err.Error()
	}
	defer func() { _ = unix.IoctlSetTermios(int(slave.Fd()), set, original) }()
	if err := setEchoEnabled(slave, true); err != nil {
		return false, "把回显摆成「开」失败：" + err.Error()
	}
	if on, err := echoEnabled(slave); err != nil || !on {
		return false, fmt.Sprintf("摆成「开」之后 ECHO 仍是 %v（err=%v）", on, err)
	}
	restore, err := disableEcho(slave)
	if err != nil {
		return false, "关回显失败：" + err.Error()
	}
	during, duringErr := echoEnabled(slave)
	if duringErr != nil || during {
		_ = restore()
		return false, fmt.Sprintf("关回显**没生效**（ECHO 仍为 %v，err=%v）", during, duringErr)
	}
	if err := restore(); err != nil {
		return false, "恢复回显失败：" + err.Error()
	}
	after, err := echoEnabled(slave)
	if err != nil || !after {
		return false, fmt.Sprintf("恢复回显**没生效**（ECHO 为 %v，err=%v）", after, err)
	}
	return true, "真 PTY 上：摆到「开」→ 关掉（读期间 ECHO=0）→ 恢复（ECHO=1），再还原最初那份 termios"
}
