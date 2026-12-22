//go:build !windows

package win

// listRunningNative 在非 Windows 上恒"这一档不可用"（真实现见 `stoprunning_windows.go`）。
//
// 为什么留一个桩、而不是把整条路都用构建标签切掉：`RunningUnder` 是**跨平台可测**的
// （单测在 Linux 沙盒里跑，`deps` 全是假件）—— 桩让"这一档不可用 ⇒ 必须响亮回错"成为
// **可断言的行为**，而不是编译期消失（否则 Linux 上那条判据根本不存在，§10.4 第 208 条）。
func listRunningNative(string, string) ([]RunningProcess, bool) { return nil, false }
