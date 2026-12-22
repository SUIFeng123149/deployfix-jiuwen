//go:build !windows

package main

import "syscall"

// pidAlive 是验收自己的存活判定，**故意不走 winhost.PidAlive**。
//
// 为什么：WSL 里 winhost.System() 是 "interop 模式"（IsWindows(d)==true），PidAlive 走的是
// tasklist 查 **Windows 进程表** —— Linux 侧那个 pid 在那里永远查不到，于是"永远判死"。
// 后果是**假绿**：①.1（超时后孙进程该死）不管修没修都会绿；①.2（正常结束后孙进程该活）
// 反过来必红。这条判据在 WSL 上必须直接问 Linux 自己（kill(pid, 0)）。
func pidAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	return syscall.Kill(pid, syscall.Signal(0)) == nil
}
