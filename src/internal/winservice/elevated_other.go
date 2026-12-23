//go:build !windows

package winservice

// systemTokenElevation 在非 Windows 上**根本不会被调用**：
// `IsElevated()` 先判 `IsWindows(deps, "")`，非 Windows 直接回"不知道"
// （与参考实现一致 —— Python 的 `is_elevated()` 在非 Windows 上**不 import ctypes**，
// 连碰都不碰）。
//
// 留这个实现是为了让 `Deps.Require()` 在 Linux 上也接得上（装配点逐项非 nil），
// 而且**如实**：没有 token 可查 → `(false, false)`。
func systemTokenElevation() (bool, bool) { return false, false }
