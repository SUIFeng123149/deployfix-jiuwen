package win

import (
	"errors"
	"sync/atomic"

	"deployfix/src/internal/gateenv"
)

const (
	EnvAllowRegistry   = "DEPLOYFIX_WININSTALL_ALLOW_REGISTRY"
	EnvAllowWrite      = "DEPLOYFIX_INSTALL_ALLOW_WRITE"
	EnvAllowSubprocess = "DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS"
)

func GateNames() []string {
	return []string{EnvAllowRegistry, EnvAllowWrite, EnvAllowSubprocess}
}

func NewGateNames() []string { return []string{EnvAllowRegistry} }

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
	// ErrRegistryGateClosed 注册表闸门关着。
	ErrRegistryGateClosed = GateClosedError{Env: EnvAllowRegistry, What: "写注册表"}
	// ErrWriteGateClosed 写盘闸门关着。
	ErrWriteGateClosed = GateClosedError{Env: EnvAllowWrite, What: "写盘"}
	// ErrSubprocessGateClosed 子进程闸门关着。
	ErrSubprocessGateClosed = GateClosedError{Env: EnvAllowSubprocess, What: "命令"}
)

// GateClosedRegistry 如实回答"注册表闸门是不是关着"。
func GateClosedRegistry(getenv func(string) string) bool {
	return !gateenv.On(getenv, EnvAllowRegistry)
}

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
	registryCalls atomic.Int64
	writeCalls    atomic.Int64
	externalCalls atomic.Int64
)

// RegistryCalls 生产注册表原语真的写了几次（新增哨兵）。
func RegistryCalls() int64 { return registryCalls.Load() }

// WriteCalls 生产写盘原语真的写了几次（结果 JSON / engine.zip 拷贝 / 临时目录）。
func WriteCalls() int64 { return writeCalls.Load() }

// ExternalCalls 生产子进程原语真的起了几次进程（`winget` / `<exe> version`）。
func ExternalCalls() int64 { return externalCalls.Load() }

func ResetSentinels() {
	registryCalls.Store(0)
	writeCalls.Store(0)
	externalCalls.Store(0)
	netCalls.Store(0)
}
