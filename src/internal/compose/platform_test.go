package compose_test

import "runtime"

// composeFileSeparatorOnWindows 是判据侧的平台问法（生产实现的 switch 在 invocation.go）。
//
// 单独一个文件是为了让它**可 grep**：测试里任何地方要用"平台分隔符"都走这里，
// 别在断言里写死 `:` 或 `;`（那会让 Linux 与 Windows 两边的判据分叉）。
func composeFileSeparatorOnWindows() bool { return runtime.GOOS == "windows" }
