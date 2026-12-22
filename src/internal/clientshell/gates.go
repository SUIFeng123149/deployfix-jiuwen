package clientshell

import (
	"sync/atomic"

	"deployfix/src/internal/gateenv"
)

// 闸门（默认全关，**挂在生产原语上**）。
//
// 两个环境变量都是**复用**既有的那一道（名字逐字节相同，装配守卫 `assembly_test.go`
// 有相等断言）：探引擎 health 的那一次出网就是 `internal/engine` 的那个原语，
// 打开浏览器的那一次子进程就是全仓库共享的那一道。
//
// **本层没有写盘原语** ⇒ **不新增写闸门**（§10.4 第 176 条）。
const (
	// EnvAllowSubprocess 闸门：真起子进程（打开系统浏览器 = `webbrowser.open` 的真实动作）。
	EnvAllowSubprocess = "DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS"
	// EnvAllowNetwork 闸门：真探引擎 `/api/v1/health`（**与 `internal/engine` 逐字节相同**）。
	EnvAllowNetwork = "DEPLOYFIX_ENGINE_ALLOW_NETWORK"
)

// GateClosedError 生产原语在闸门关着时交回的 error。
//
// 措辞是"**这一步没做**"（`<什么>未执行（闸门未开：<ENV>=1）`），**不是**参考实现里
// "打开浏览器失败（…）"那个"试过了但失败"的形状 —— 后者会让用户去查浏览器，
// 而真正的原因是闸门没开。
type GateClosedError struct {
	Env  string
	What string
}

func (e GateClosedError) Error() string {
	return e.What + "未执行（闸门未开：" + e.Env + "=1）"
}

// Is 让 `errors.Is(err, ErrNetworkGateClosed)` 按**闸门名**判等。
func (e GateClosedError) Is(target error) bool {
	switch other := target.(type) {
	case GateClosedError:
		return other.Env == e.Env
	case *GateClosedError:
		return other != nil && other.Env == e.Env
	}
	return false
}

var (
	// ErrSubprocessGateClosed 打开浏览器那道闸门关着。
	ErrSubprocessGateClosed = GateClosedError{Env: EnvAllowSubprocess, What: "打开系统浏览器"}
	// ErrNetworkGateClosed 探引擎 health 那道闸门关着。
	ErrNetworkGateClosed = GateClosedError{Env: EnvAllowNetwork, What: "探引擎 health"}
)

// GateNote 是闸门关着时给用户看的那句如实说明（`%s` = 环境变量名）。
func GateNote(env string) string { return "（未执行：闸门未开：" + env + "=1）" }

// GateClosedSubprocess 如实回答"子进程闸门是不是关着"。
func GateClosedSubprocess(getenv func(string) string) bool {
	return !gateenv.On(getenv, EnvAllowSubprocess)
}

// GateClosedNetwork 如实回答"出网闸门是不是关着"。
func GateClosedNetwork(getenv func(string) string) bool {
	return !gateenv.On(getenv, EnvAllowNetwork)
}

// ── 落痕哨兵 ─────────────────────────────────────────────────────────────────
//
// 关着闸门时它们必须**恒 0**（单测 + 反证 + 真机验收三处都断言）：哨兵在真起进程 /
// 真出网**之前** +1，所以"关了闸门却还是有落痕"当场就是红的。

var (
	externalCalls atomic.Int64
	networkCalls  atomic.Int64
)

// ExternalCalls 生产子进程原语真的起了几次进程（打开浏览器）。
func ExternalCalls() int64 { return externalCalls.Load() }

// NetworkCalls 生产出网原语真的发了几次请求（探引擎 health）。
func NetworkCalls() int64 { return networkCalls.Load() }

// ResetSentinels 把哨兵清零（单测 / 验收分段测量用）。
func ResetSentinels() {
	externalCalls.Store(0)
	networkCalls.Store(0)
}
