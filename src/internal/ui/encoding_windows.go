//go:build windows

package ui

import (
	"strconv"
	"syscall"
	"unsafe"
)

// `target_encoding` / `can_encode` 的生产实现（**Windows 原生**侧）—— 这一层就是
// v0.24.0 那次真机事故的现场：中文 Windows 的控制台代码页是 **936(GBK)**，`✓` 不在里面。
//
// **不引新依赖**：全部走 `syscall.NewLazyDLL`（与 `internal/winhost/console_windows.go`
// 同一手法）。**只读、不改机器状态**：`GetConsoleOutputCP` / `GetACP` / `GetConsoleMode` /
// `WideCharToMultiByte` 都是查询 ⇒ 本层**没有原语可挂闸门**（第 176 / 193 条）。
var (
	kernel32ui              = syscall.NewLazyDLL("kernel32.dll")
	procGetConsoleOutputCP  = kernel32ui.NewProc("GetConsoleOutputCP")
	procGetACP              = kernel32ui.NewProc("GetACP")
	procGetConsoleMode      = kernel32ui.NewProc("GetConsoleMode")
	procWideCharToMultiByte = kernel32ui.NewProc("WideCharToMultiByte")
)

// systemTargetEncoding 复刻 CPython 在 Windows 上给 `sys.stdout.encoding` 定的值：
//
//   - **是控制台** → `cp<GetConsoleOutputCP()>`（中文 Windows 上就是 `cp936`）；
//   - **被重定向 / 不是控制台** → `cp<GetACP()>`（CPython 退回区域 ANSI 代码页，
//     **不是** UTF-8 —— 这一档就是"非 TTY / 重定向时怎么办"）。
func systemTargetEncoding(stream string) string {
	if streamIsConsole(stream) {
		return "cp" + strconv.FormatUint(uint64(getConsoleOutputCP()), 10)
	}
	return "cp" + strconv.FormatUint(uint64(getAnsiCodePage()), 10)
}

// streamIsConsole 问 OS"这条流挂不挂控制台"（拿不到句柄 / 不是控制台 → false）。
func streamIsConsole(stream string) bool {
	handle := syscall.Stdout
	if stream == "stderr" {
		handle = syscall.Stderr
	}
	var mode uint32
	ok, _, _ := procGetConsoleMode.Call(uintptr(handle), uintptr(unsafe.Pointer(&mode)))
	return ok != 0
}

func getConsoleOutputCP() uint32 {
	code, _, _ := procGetConsoleOutputCP.Call()
	return uint32(code)
}

func getAnsiCodePage() uint32 {
	code, _, _ := procGetACP.Call()
	return uint32(code)
}

// systemCodePageCanEncode 问 **OS**"这个代码页能不能表示这段文本"——
// 这是 Python `text.encode("cp936")` 的等价判据，也是唯一不靠猜的做法。
//
// `WideCharToMultiByte` 有个坑：**默认字符**（`lpDefaultChar`）会让"表示不了"的字符
// 静默变成 `?` **而函数照样成功** ⇒ 必须传 `lpUsedDefaultChar` 并检查它。
// （Python 的 `str.encode` 在这种情况是**抛异常**，所以那一格必须判 false。）
func systemCodePageCanEncode(code uint32, text string) bool {
	if text == "" {
		return true
	}
	wide, err := syscall.UTF16FromString(text)
	if err != nil { // 内嵌 NUL 之类：Python 侧也是不可编码
		return false
	}
	length := uintptr(len(wide) - 1) // 去掉尾部 NUL
	need, _, _ := procWideCharToMultiByte.Call(uintptr(code), 0,
		uintptr(unsafe.Pointer(&wide[0])), length, 0, 0, 0, 0)
	if need == 0 {
		return false
	}
	buffer := make([]byte, need)
	usedDefault := int32(0)
	written, _, _ := procWideCharToMultiByte.Call(uintptr(code), 0,
		uintptr(unsafe.Pointer(&wide[0])), length,
		uintptr(unsafe.Pointer(&buffer[0])), need, 0,
		uintptr(unsafe.Pointer(&usedDefault)))
	return written != 0 && usedDefault == 0
}
