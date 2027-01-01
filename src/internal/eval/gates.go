package eval

import (
	"errors"
	"strings"
	"sync/atomic"

	"deployfix/src/internal/gateenv"
)

const (
	EnvAllowWrite      = "DEPLOYFIX_EVAL_ALLOW_WRITE"
	EnvAllowPortOccupy = "DEPLOYFIX_EVAL_ALLOW_PORT_OCCUPY"
	EnvAllowSubprocess = "DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS"
)

func GateNames() []string { return []string{EnvAllowWrite, EnvAllowPortOccupy, EnvAllowSubprocess} }

const EnvWithKB = "DEPLOYFIX_EVAL_WITH_KB"

func WithKBRequested(getenv func(string) string) bool {
	if getenv == nil {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(getenv(EnvWithKB))) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

func NewGateNames() []string { return []string{EnvAllowWrite, EnvAllowPortOccupy} }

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

// 三个单例（生产原语用）。
var (
	// ErrWriteGateClosed 写盘闸门关着（copytree / rmtree / mkdir）。
	ErrWriteGateClosed = GateClosedError{Env: EnvAllowWrite, What: "评测工作目录的写入"}
	// ErrPortGateClosed 占端口闸门关着。
	ErrPortGateClosed = GateClosedError{Env: EnvAllowPortOccupy, What: "本机端口占位"}
	// ErrSubprocessGateClosed 子进程闸门关着。
	ErrSubprocessGateClosed = GateClosedError{Env: EnvAllowSubprocess, What: "命令"}
)

// GateClosedWrite 如实回答"写盘闸门是不是关着"。
func GateClosedWrite(getenv func(string) string) bool { return !gateenv.On(getenv, EnvAllowWrite) }

// GateClosedPortOccupy 如实回答"占端口闸门是不是关着"。
func GateClosedPortOccupy(getenv func(string) string) bool {
	return !gateenv.On(getenv, EnvAllowPortOccupy)
}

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
	writeCalls      atomic.Int64
	externalCalls   atomic.Int64
	portOccupyCalls atomic.Int64
)

// WriteCalls 生产写盘原语真的写了几次（copytree / rmtree / mkdir）。
func WriteCalls() int64 { return writeCalls.Load() }

// ExternalCalls 生产子进程原语真的起了几次进程。
func ExternalCalls() int64 { return externalCalls.Load() }

// PortOccupyCalls 生产占端口原语真的占了几次。
func PortOccupyCalls() int64 { return portOccupyCalls.Load() }

func ResetSentinels() {
	writeCalls.Store(0)
	externalCalls.Store(0)
	portOccupyCalls.Store(0)
}
