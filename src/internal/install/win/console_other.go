//go:build !windows

package win

// 非 Windows 上的两条控制台原语**如实回"没有"**（不是打桩：这一层的判据在
// `os.name != "nt"` 那一句上就短掉了 —— 参考实现在 Linux 上同样一个字节都不碰）。
//
// 断言：`console_test.go` 的 `TestAttachParentConsoleShortCircuits`（两平台都跑，
// 走的是**注入**的缝）+ 金标域 `winsetup` 的 `attach_parent_console_*` 用例。

// systemStdoutPresent 在非 Windows 上没有意义（`AttachParentConsole` 先按 `os.name` 短掉），
// 如实回"有"—— 于是**不可能**因为这条缝而多走一步（宁可少做，不许多做）。
func systemStdoutPresent() bool { return true }

// systemAttachConsole 在非 Windows 上**没有这个调用**（`AttachConsole` 是 Win32 API）。
func systemAttachConsole() bool { return false }
