//go:build windows

package win

import (
	"os"
	"syscall"
)

// 生产**控制台原语**（只有 Windows 才编进来）。
//
// **只用标准库 `syscall`**（与 `registry_windows.go` 同一条口径）：
// `golang.org/x/sys/windows` 在本仓库的 `go.mod` 里是 `// indirect`，
// 为了两个 Win32 调用把它变成直接依赖属于**共享资源的改动**（`go.mod` 归合并轮）——
// 而 `AttachConsole` / `GetStdHandle` 标准库都有，够用。
//
// **绝不抛、绝不猜**（与 `internal/winhost` 的控制台原语同一条纪律）：
// 拿不到就回 false，失败只是"命令行看不到输出"，不该让安装器崩掉。

var (
	kernel32          = syscall.NewLazyDLL("kernel32.dll")
	procAttachConsole = kernel32.NewProc("AttachConsole")
)

// attachParentProcess 复刻 ctypes 的 `ATTACH_PARENT_PROCESS`（`(DWORD)-1`）。
const attachParentProcess = ^uintptr(0)

// systemStdoutPresent 是 `sys.stdout is not None` 的 **Go 对位**。
//
// 为什么不能照抄字形：Go 的 `os.Stdout` 是包级变量，**永不为 nil**（窗口版产物也一样），
// 所以"是不是 None"这条判据在 Go 里恒真、等于没判。于是换成一个**语义等价的问题**：
// **本进程有没有一个标准输出句柄**（Windows GUI 子系统的 exe 从 Explorer/双击启动时
// 没有 —— 与 PyInstaller `console=False` 的 `sys.stdout is None` 逐字对应）。
//
// **刻意不用 `GetConsoleMode`**：输出被重定向到文件/管道时它也会失败，
// 而那正是"已经有输出通道、别动它"的情形（照参考实现必须回 true）。
func systemStdoutPresent() bool {
	handle, err := syscall.GetStdHandle(syscall.STD_OUTPUT_HANDLE)
	if err != nil {
		return false
	}
	return handle != 0 && handle != syscall.InvalidHandle
}

// systemAttachConsole 复刻 `attach_parent_console` 的**平台那一半**：
// `AttachConsole(ATTACH_PARENT_PROCESS)` 成功之后重开 `CONOUT$` 并接到
// `os.Stdout` / `os.Stderr` 上（参考实现那两行 `sys.stdout = open("CONOUT$", …)`）。
//
// **这两个文件句柄故意不关**（参考实现的原话）：它们要替换标准输出活到进程结束。
func systemAttachConsole() bool {
	code, _, _ := procAttachConsole.Call(attachParentProcess)
	if code == 0 {
		return false
	}
	out, err := os.OpenFile("CONOUT$", os.O_WRONLY, 0)
	if err != nil {
		return false
	}
	errOut, errErr := os.OpenFile("CONOUT$", os.O_WRONLY, 0)
	if errErr != nil {
		return false
	}
	os.Stdout = out
	os.Stderr = errOut
	return true
}
