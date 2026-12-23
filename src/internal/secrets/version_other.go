//go:build !windows

package secrets

// windowsFileVersion 只在原生 Windows 上有意义（从 exe 的文件资源里取版本）。
// 其它平台一律返回空串 —— `SSHVersion` 只会在 `Windows == true` 时调它，而金标里那条
// "Windows 上管道拿不到版本"的用例正是要钉住"拿不到就返回空串，别编"。
func windowsFileVersion(path string) string { return "" }
