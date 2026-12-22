//go:build !windows

package containerenv

// systemUninstallNames 非 Windows 上没有"卸载注册表项"这回事 —— 与参考实现同口径
// （`if os.name != "nt": return []`）。
func systemUninstallNames() []string { return []string{} }
