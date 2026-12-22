//go:build !windows

package install

// 非 Windows 上"桌面"没有已知文件夹 API 可问（参考实现里那个 `if os.name == "nt"`
// 分支根本不会进来）⇒ 恒 `ok=false`，由调用方走 `%USERPROFILE%` / `~` 的兜底。
//
// 注意：**兜底出来的那个路径在 POSIX 上不会被用到** —— `_make_shortcut` 第一句就是
// 平台判定（非 Windows 直接 say 一句回空表），所以这条只读原语在 Linux/macOS 上
// 只有"能装配、能注入"的意义（真机判据里它是被**临时目录**顶掉的那一条）。
func desktopDirOS() (string, bool) { return "", false }
