package install

import (
	"errors"
	"sync/atomic"

	"deployfix/src/internal/gateenv"
)

const (
	EnvAllowWrite      = "DEPLOYFIX_INSTALL_ALLOW_WRITE"
	EnvAllowSubprocess = "DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS"
	EnvAllowShortcut   = "DEPLOYFIX_INSTALL_ALLOW_SHORTCUT"
)

func GateNote(env string) string {
	return "（未执行：闸门未开：" + env + "=1）"
}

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
	// ErrWriteGateClosed 写盘的闸门关着。
	ErrWriteGateClosed = GateClosedError{Env: EnvAllowWrite, What: "写盘"}
	// ErrSubprocessGateClosed 子进程的闸门关着。
	ErrSubprocessGateClosed = GateClosedError{Env: EnvAllowSubprocess, What: "命令"}
	ErrShortcutGateClosed   = GateClosedError{Env: EnvAllowShortcut, What: "在桌面 / 开始菜单建快捷方式"}
)

// GateClosedWrite 如实回答"写盘闸门是不是关着"。
func GateClosedWrite(getenv func(string) string) bool { return !gateenv.On(getenv, EnvAllowWrite) }

// GateClosedSubprocess 如实回答"子进程闸门是不是关着"。
func GateClosedSubprocess(getenv func(string) string) bool {
	return !gateenv.On(getenv, EnvAllowSubprocess)
}

// GateClosedShortcut 如实回答"建捷径的闸门是不是关着"。
func GateClosedShortcut(getenv func(string) string) bool {
	return !gateenv.On(getenv, EnvAllowShortcut)
}

// IsGateClosed 认出"闸门关着"这一类错误。
func IsGateClosed(err error) bool {
	if err == nil {
		return false
	}
	var typed GateClosedError
	return errors.As(err, &typed)
}

func FillGateDefaults(names []string, lookup func(string) (string, bool),
	set func(string, string) error) []string {
	opened := []string{}
	seen := map[string]bool{}
	for _, name := range names {
		if seen[name] {
			continue
		}
		seen[name] = true
		if _, present := lookup(name); present {
			continue
		}
		if err := set(name, "1"); err == nil {
			opened = append(opened, name)
		}
	}
	return opened
}

var (
	externalCalls atomic.Int64
	writeCalls    atomic.Int64
	shortcutCalls atomic.Int64
)

// ExternalCalls 生产子进程原语真的起了几次进程。
func ExternalCalls() int64 { return externalCalls.Load() }

// WriteCalls 生产写盘原语真的写了几次（安装 / 清单 / 启动器 / 回滚删目录）。
func WriteCalls() int64 { return writeCalls.Load() }

func ShortcutCalls() int64 { return shortcutCalls.Load() }

func ResetSentinels() {
	externalCalls.Store(0)
	writeCalls.Store(0)
	shortcutCalls.Store(0)
}
