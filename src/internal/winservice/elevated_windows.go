//go:build windows

package winservice

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

// systemTokenElevation 是 `is_elevated()` 的 Windows 真实现 ——
// 问的是**进程 token** 的 `TokenElevation`，不是"用户名是不是 Administrator"
// （后者在 UAC 下完全不可靠：管理员账号的普通进程也是未提权的）。
//
// 回 `(值, 拿得到吗)` 两个值：
//
//	OpenProcessToken 失败 / GetTokenInformation 失败  → `(false, false)`（**如实说不知道**）
//	查得到                                            → `(elevated, true)`
//
// 这是 `internal/verify` 那条「`winservice.is_elevated()` 的 token 检查**未迁** →
// 如实回"不知道"」登记的**销账点**（见 `internal/verify/system.go` 与
// `internal/verify/winservice.go` 的注释）：本轮起那两个机制由本包实现，
// 提权判定不再一律按"未提权"处置。
//
// 用 `golang.org/x/sys/windows`（`go.mod` 里本就有这个模块，原为 sqlite 的间接依赖）：
// 它把 `advapi32` 的三个入口（`OpenProcessToken` / `GetTokenInformation` /
// `CloseHandle`）包成了类型安全的调用 —— 比自己写 `syscall.NewLazyDLL` 少一层
// 手工 `unsafe` 指针，也少一份"参数顺序抄错"的机会。
func systemTokenElevation() (bool, bool) {
	process, err := windows.GetCurrentProcess()
	if err != nil {
		return false, false
	}
	token := windows.Token(0)
	if err := windows.OpenProcessToken(process, windows.TOKEN_QUERY, &token); err != nil {
		return false, false
	}
	defer func() { _ = token.Close() }()

	var elevated uint32
	var returned uint32
	err = windows.GetTokenInformation(token, windows.TokenElevation,
		(*byte)(unsafe.Pointer(&elevated)), uint32(unsafe.Sizeof(elevated)), &returned)
	if err != nil {
		return false, false
	}
	return elevated != 0, true
}
