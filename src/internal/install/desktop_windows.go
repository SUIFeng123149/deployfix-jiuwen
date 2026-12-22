//go:build windows

package install

import "golang.org/x/sys/windows"

// 用户桌面目录 —— Windows 那一半（第十二批 V 轨）。
//
// **为什么走 `golang.org/x/sys/windows` 而不是手搓 `syscall.NewLazyDLL`**：
// `golang.org/x/sys` 在 `go.mod` 里**本就是直接依赖**（v0.22.0 ⇒ 不引新依赖、不动
// `go.mod`/`go.sum`），而且 `windows.KnownFolderPath` **已经把两件容易写错的事**
// 包在里面了 —— `SHGetKnownFolderPath` 的调用 + `CoTaskMemFree` 释放
// （参考实现 `client_installer.desktop_dir` 是 `ctypes` 手搓的，还得自己
// `ole32.CoTaskMemFree`）。`internal/winservice/elevated_windows.go` 是同一个先例。
//
// **它只读**（"桌面在哪"），所以**不挂闸门**：真正的越界写是 `ShortcutWrite` 那条原语
// （§10.4 第 176 条：先数原语再定闸门数）。
func knownFolderDesktop() (string, bool) {
	path, err := windows.KnownFolderPath(windows.FOLDERID_Desktop, windows.KF_FLAG_DEFAULT)
	if err != nil || path == "" {
		return "", false
	}
	return path, true
}

// desktopDirOS 是 `desktop_dir()` 里那个"用 API 拿"的分支；拿不到时回 `ok=false`
// 让调用方走拼路径的兜底（**与参考实现同一层次**：它也是 `contextlib.suppress`
// 之后回落到 `%USERPROFILE%\Desktop`）。
func desktopDirOS() (string, bool) { return knownFolderDesktop() }
