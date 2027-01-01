package setupwizard

import (
	"errors"
	"sync/atomic"

	"deployfix/src/internal/gateenv"
)

const (
	EnvAllowWrite      = "DEPLOYFIX_SETUPWIZARD_ALLOW_WRITE"
	EnvAllowSubprocess = "DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS"
)

func GateNames() []string { return []string{EnvAllowWrite, EnvAllowSubprocess} }

func NewGateNames() []string { return []string{EnvAllowWrite} }

func GateNote(env string) string { return "（未执行：闸门未开：" + env + "=1）" }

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

// 两个单例（生产原语用）。
var (
	// ErrWriteGateClosed 写盘闸门关着（把 API key 写进用户配置）。
	ErrWriteGateClosed = GateClosedError{Env: EnvAllowWrite, What: "把 API key 写进用户配置"}
	// ErrSubprocessGateClosed 子进程闸门关着。
	ErrSubprocessGateClosed = GateClosedError{Env: EnvAllowSubprocess, What: "命令"}
)

// GateClosedWrite 如实回答"写盘闸门是不是关着"。
func GateClosedWrite(getenv func(string) string) bool { return !gateenv.On(getenv, EnvAllowWrite) }

// GateClosedSubprocess 如实回答"子进程闸门是不是关着"。
func GateClosedSubprocess(getenv func(string) string) bool {
	return !gateenv.On(getenv, EnvAllowSubprocess)
}

// IsGateClosed 认出"闸门关着"这一类错误。
func IsGateClosed(err error) bool {
	if err == nil {
		return false
	}
	var typed GateClosedError
	return errors.As(err, &typed)
}

var (
	writeCalls    atomic.Int64
	externalCalls atomic.Int64
)

// WriteCalls 生产写盘原语真的写了几次（用户配置文件 + 备份）。
func WriteCalls() int64 { return writeCalls.Load() }

// ExternalCalls 生产子进程原语真的起了几次进程（安装命令 / 平台启动命令 / 容器探测）。
func ExternalCalls() int64 { return externalCalls.Load() }

func ResetSentinels() {
	writeCalls.Store(0)
	externalCalls.Store(0)
}
