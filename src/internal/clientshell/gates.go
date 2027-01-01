package clientshell

import (
	"sync/atomic"

	"deployfix/src/internal/gateenv"
)

const (
	// EnvAllowSubprocess 闸门：真起子进程（打开系统浏览器 = `webbrowser.open` 的真实动作）。
	EnvAllowSubprocess = "DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS"
	EnvAllowNetwork    = "DEPLOYFIX_ENGINE_ALLOW_NETWORK"
)

type GateClosedError struct {
	Env  string
	What string
}

func (e GateClosedError) Error() string {
	return e.What + "未执行（闸门未开：" + e.Env + "=1）"
}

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

var (
	externalCalls atomic.Int64
	networkCalls  atomic.Int64
)

// ExternalCalls 生产子进程原语真的起了几次进程（打开浏览器）。
func ExternalCalls() int64 { return externalCalls.Load() }

// NetworkCalls 生产出网原语真的发了几次请求（探引擎 health）。
func NetworkCalls() int64 { return networkCalls.Load() }

func ResetSentinels() {
	externalCalls.Store(0)
	networkCalls.Store(0)
}
