package engine

// v0.56.136：客户端壳要能"现读一次引擎此刻用的 token"。
//
// 为什么要这个：引擎每次 start 都会重发 token（见 `engine.go` 头注「每次 start 重发，
// 旧 token 立即失效」），而界面地址里的 token 是**导航那一刻**写进 URL 的。引擎一重启
// （换版、托盘退出再打开、崩了被拉起），已经开着的那一页就全是 401 —— 真机症状是设置页
// 整页显示「读取失败：缺少或错误的 X-DeployFix-Token」、点保存只回「没有改动」，用户原话
// 「全都保存不上」。壳知道数据目录，所以这一格由这里出：**只读**、读不到就当没有。

import (
	"os"
	"path/filepath"
	"strings"
)

// TokenOnDisk 读 `<home>/engine/token`（trim 过）。文件不在 / 空 / 读不动 ⇒ 空串。
//
// 之所以是**裸读**而不是走 `Deps.FS`：这里没有任何写面、也不起子进程，只是一次
// "看一眼盘上现在是什么"（写面仍然只有 `WriteToken` 走闸门）。调用方拿到空串时的
// 既定口径是"不知道就别动用户的页面"。
func TokenOnDisk(home string) string {
	if home == "" {
		return ""
	}
	raw, err := os.ReadFile(filepath.Join(home, "engine", TokenFileName))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(raw))
}
