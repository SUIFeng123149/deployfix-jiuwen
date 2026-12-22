//go:build windows

package packaging

// Windows 上**没有 POSIX x 位**：`clientSystemFS.Access` 走扩展名那一条分支，
// 这个函数根本不会被调用 —— 但符号必须存在（`runtime.GOOS` 那个判断是运行期的）。
//
// **不假装**有 x 位（与 linux_package 的登记同族）。
func unixAccessExecutable(path string) bool { return false }
