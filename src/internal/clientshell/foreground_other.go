//go:build !windows

package clientshell

// 非 Windows 的前台化：**没有这条路**（参考实现里 `_force_foreground` 的那一段被
// `if os.name == "nt"` 挡住，非 Windows 只剩"置顶 + 前端 JS 聚焦"）。
//
// 如实做成空实现：`AcquireDLL` / 两个调用都是 no-op —— 它们**本来就不会被调用**
// （`ForceForeground` 先判 `OSName() == "nt"`）。
type noopForeground struct{}

func systemForeground() ForegroundOps { return noopForeground{} }

func (noopForeground) AcquireDLL(name string)       {}
func (noopForeground) ShowWindow(hwnd int, cmd int) {}
func (noopForeground) SetForegroundWindow(hwnd int) {}
