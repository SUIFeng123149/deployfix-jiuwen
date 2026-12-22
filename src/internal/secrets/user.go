package secrets

import (
	"os"
	"os/user"
)

// currentUserName 当前用户名（Python `getpass.getuser()` 的位置）。
//
// 顺序与 getpass 一致：先问系统账户库，再看环境变量；**拿不到就返回空串**
// （调用方据此走"不做改动"的保守分支，绝不拿空名字去 icacls 授权）。
func currentUserName() string {
	if current, err := user.Current(); err == nil && current.Username != "" {
		return current.Username
	}
	for _, key := range []string{"LOGNAME", "USER", "LNAME", "USERNAME"} {
		if value := os.Getenv(key); value != "" {
			return value
		}
	}
	return ""
}
