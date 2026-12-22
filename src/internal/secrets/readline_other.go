//go:build !windows

package secrets

import (
	"fmt"
	"os"
	"runtime"
	"unsafe"

	"golang.org/x/sys/unix"
)

// POSIX 那一半：终端判定 + 关回显（termios）+ "一次真机自证"。
//
// 为什么**不起 `stty` 子进程**（用户明令 + 教训 176「能就地做就别起子进程」）：
// 起子进程会凭空多一条**子进程原语**（于是又要给它挂闸门、写守卫、在验收里解释它），
// 而这件事在内核接口上只是一次 ioctl。`golang.org/x/sys` **本来就是直接依赖**
//（`internal/install/desktop_windows.go` 已在用它）⇒ `go.mod` 一个字节都不用动。
//
// ⚠ 与 `creds_other.go` / `version_other.go` 同一个惯例：平台分文件（`!windows`）。
// 请求号**自己写死数字**（linux 的 `TCGETS`/`TCSETS` 与 BSD/macOS 的
// `TIOCGETA`/`TIOCSETA` 常量名不同）—— 这样这个文件在 `!windows` 的平台上都编得过，
// 而运行时按 `runtime.GOOS` 选一组。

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

// setEchoEnabled 把回显设成**指定状态**（自证用：先把回显摆到已知状态，"关掉它"才可观测）。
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

// disableEcho 关掉这个终端上的回显，返回**恢复函数**。
//
// 语义：取当前 termios → 清 `ECHO` → 设回去；恢复函数把**原样**那份设回来
// （不是"再把 ECHO 打开"—— 原始状态可能本来就关着，那样一"恢复"反而开了回显）。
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

// openPTY 开一对真伪终端（`/dev/ptmx` + `/dev/pts/N`）。
//
// 用途：`EchoRoundTrip` 与单测要在**没有真终端**的环境里（CI / `go test`）证
// "回显真的关得掉、也真的恢复得回来" —— 这是唯一不需要假装 TTY 的做法。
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

// EchoRoundTrip 是"回显真的关得掉、也真的恢复得回来"的**一次真机自证**。
//
// 四步（**不看调用者的初始状态** ⇒ 自动化环境里也做得了；第一版要求"初始必须是开的"，
// 在 Windows 的验收环境里那条前提不成立（控制台被父进程留在"关"的状态）⇒ 自证只能报 WARN）：
//
//	① 记下**原样**那份 termios；
//	② 把回显摆到**已知的"开"**（"关掉它"这件事才可观测）；
//	③ `disableEcho` ⇒ 查：必须是关的；再恢复 ⇒ 查：必须是开的；
//	④ 无论如何把**原样**那份设回去（不是"设成开"）。
//
// 为什么要有它：`ReadSecretHidden` 的"不回显"在**单平台**上是结构性不可见的
// （Linux 上没有终端、Windows 上 `go test` 跑不了 —— 见教训 235 那一族）。
// 这里不依赖**当前进程**的 stdin：自己开一对真 PTY，在自己的从设备上做。
//
// 返回值：`ok=false` + `detail` 说明"这一平台/这一环境做不了自证"（**不是**被测代码错）。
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
	// ④ 无论如何把原样那份设回去（连"中间某一步失败"那条路也还原）。
	defer func() { _ = unix.IoctlSetTermios(int(slave.Fd()), set, original) }()
	// ② 已知状态：开。
	if err := setEchoEnabled(slave, true); err != nil {
		return false, "把回显摆成「开」失败：" + err.Error()
	}
	if on, err := echoEnabled(slave); err != nil || !on {
		return false, fmt.Sprintf("摆成「开」之后 ECHO 仍是 %v（err=%v）", on, err)
	}
	// ③ 关 → 查 → 恢复 → 查。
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
