package web

// 部署要求（参考实现 `src/deployfix/intake/deploy_options.py`，329 行）—— **本文件只是转发**。
//
// # 为什么只剩转发（P3 第十块）
//
// P3 第六块为了 `POST /api/sessions` 能起来，把 `normalize` 面（`normalize_dir` /
// `parse_port`）**部分迁**在了这个文件里（模块其余面当时仍未迁）。P3 第十块把整个模块
// 迁进 `internal/intake`（`deployoptions.go`）之后，这里如果留着原来那份，判据就有
// **两份实现** —— 那正是 `go-lessons.md` 第 198 条要防的事（"共享原语修对之后，
// 第二实现会立刻变成新的不一致源"）。所以：
//
//   - 类型是**别名**（`OptionsError` / `StatFunc`）—— 不是新类型，`errors.As` /
//     类型断言跨包照样成立（`httpapi` 把 `*web.OptionsError` 转成 400 的那条路不变）；
//   - 函数是**单行转发**，签名一个字没改（`internal/web` 里的调用点与真机验收
//     `acceptance/39` 都还在用 `web.ParsePort`）；
//   - **行为一个字没变**：`webapi` 金标域那 8 条 `deploy_options` 用例（`normalize_dir` /
//     `parse_port` 的四档）继续逐字节对账 —— 它们现在对的是 `internal/intake` 的实现。
//
// ⚠ **一处仍然有效的登记差异**：`str.isdigit()`（Python）认 Unicode 十进制数字，实现只认
// **ASCII** 数字（同 `internal/selfcheck.ComposeFacts` 的登记，现在落在 `intake.ParsePort`）。
// 它只在"用户手打全角数字端口"这条路上分叉，而那条路两侧都**响亮报错**，
// 不会静默接受一个非法端口。

import (
	"errors"

	"deployfix/src/internal/hostpath"
	"deployfix/src/internal/intake"
	"deployfix/src/internal/pyjson"
)

// 端口范围（`PORT_MIN, PORT_MAX = 1, 65535`）。
const (
	PortMin = intake.PortMin
	PortMax = intake.PortMax
)

// OptionsError 对应 `OptionsError`：部署要求非法（端口越界 / 目录被文件占用…）——
// 路由转成 **400 + 原样文案**（用户看到的就是原因本身）。
type OptionsError = intake.OptionsError

// StatFunc 是 `normalize_dir` 唯一要碰的文件系统原语（`path.exists()` / `path.is_dir()`）。
type StatFunc = intake.StatFunc

// ParsePort 复刻 `parse_port(value)`：返回 `(port, error)`；`nil` = "没指定，自动"。
func ParsePort(value any) (*int, error) { return intake.ParsePort(value) }

// NormalizeDir 复刻 `normalize_dir(value, base_dir=...)`：用户给的部署目录 → 绝对路径字符串。
//
// `home` 对应 `Path(...).expanduser()` 的 `~` 落点（生产 = 进程家目录；金标喂固定值）。
func NormalizeDir(value any, baseDir string, home string, stat StatFunc) (string, error) {
	return intake.NormalizeDir(value, baseDir, expandWith(home), stat)
}

// NormalizeOptions 复刻 `normalize(raw, base_dir=...)`：校验前端传来的部署要求 →
// 干净的 `{deploy_dir, port}`（**键序是契约**：`deploy_dir` 在前）。
func NormalizeOptions(raw *pyjson.Object, baseDir string, home string,
	stat StatFunc) (*pyjson.Object, error) {
	return intake.NormalizeOptions(raw, baseDir, expandWith(home), stat)
}

// expandWith 把"家目录字符串"折成 `Path.expanduser()` 那个形状（`internal/hostpath`
// 是全仓库唯一一份 `~` 展开）。
func expandWith(home string) func(string) string {
	return func(path string) string { return hostpath.ExpandUser(path, home) }
}

// optionsStatusError 把部署要求那套错误（`*OptionsError`）折成**带状态码**的 `*HTTPError`（400）。
//
// 为什么需要：`*OptionsError` 只有 `Error()`、**没有** `HTTPStatus()`，而 `httpapi.respondError`
// 是按 `HTTPStatus()` 认"这条错误自带状态码"的 ⇒ 不折的话会掉进 500「内部错误」，
// 用户看不到真正的理由（例如「端口 99999 超出范围 1-65535」）。
// 参考实现这两条路都是 `HTTPException(400, str(exc))`，这里补齐这一折。
func optionsStatusError(err error) error {
	var optionsErr *OptionsError
	if errors.As(err, &optionsErr) {
		return &HTTPError{Status: 400, Message: optionsErr.Message}
	}
	return err
}
