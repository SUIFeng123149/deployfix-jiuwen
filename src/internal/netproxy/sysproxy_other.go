//go:build !windows

package netproxy

// systemProxyValues 非 Windows 上没有"系统代理（WinINET 注册表）"这个概念 ——
// 与参考实现同口径（`if not is_windows(): return []`）。`ok=false` 表示"读不到"。
func systemProxyValues() (bool, string, bool) { return false, "", false }
