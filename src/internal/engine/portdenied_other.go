//go:build !windows

package engine

import "syscall"

// errnoAccessDenied 认出「绑定被系统拒绝」（而不是「有人占着」）的错误码。
//
// POSIX：`EACCES`（13）/ `EPERM`（1）—— 低端口或内核策略（含 `ip_local_reserved_ports`）
// 都会以这两种形式拒绝普通用户 `bind`。
func errnoAccessDenied(errno syscall.Errno) bool {
	return errno == syscall.EACCES || errno == syscall.EPERM
}
