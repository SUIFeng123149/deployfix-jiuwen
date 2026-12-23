package engine

import "syscall"

// errnoAccessDenied 认出「绑定被系统拒绝」（而不是「有人占着」）的错误码。
//
// Windows：`WSAEACCES`（10013）—— TCP 排除段把这段端口保留时，`net.Listen` 报的就是它
// （错误文案「访问权限不允许」，用户看着像方言，其实是 `bind` 的 EACCES）。
// 5 是 `ERROR_ACCESS_DENIED`，同样属于「系统不让」。
func errnoAccessDenied(errno syscall.Errno) bool {
	return errno == 10013 || errno == 5
}
