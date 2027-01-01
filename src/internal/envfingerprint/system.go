package envfingerprint

import (
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"deployfix/src/internal/compose"
	"deployfix/src/internal/config"
	"deployfix/src/internal/proc"
	"deployfix/src/internal/shellenv"
	"deployfix/src/internal/toolchain"
	"deployfix/src/internal/winhost"
)

const EnvAllowSubprocess = "DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS"

// SystemOptions 生产装配里"由启动处决定"的部分。
type SystemOptions struct {
	GateEnv func(string) string
	Environ func(string) string
}

var systemRunner = defaultSystemRunner

var externalCalls atomic.Int64

func ExternalCalls() int64 { return externalCalls.Load() }

func ResetExternalCalls() { externalCalls.Store(0) }

func GateClosed(getenv func(string) string) bool {
	if getenv == nil {
		getenv = os.Getenv
	}
	switch strings.ToLower(strings.TrimSpace(getenv(EnvAllowSubprocess))) {
	case "1", "true", "yes", "on":
		return false
	}
	return true
}

func System(opts SystemOptions) Deps {
	getenv := opts.GateEnv
	if getenv == nil {
		getenv = os.Getenv
	}
	environ := opts.Environ
	if environ == nil {
		environ = os.Getenv
	}
	facts := systemPlatform()
	deps := Deps{
		Which:    shellenv.LookPath,
		Run:      gatedRunner(getenv),
		Platform: func() PlatformFacts { return facts },
		Environ:  environ,
		CPUCount: func() (int, bool) { return runtime.NumCPU(), true },
		ReadText: systemReadText,
		OpenText: systemReadText,
		Exists:   systemExists,
		ResolveCompose: func() []string {
			return compose.System(compose.SystemOptions{GateEnv: getenv}).ResolveCompose(nil)
		},
		NativeWindows:      func() bool { return runtime.GOOS == "windows" },
		WindowsListenPorts: func() []int { return winhost.ListenPorts(winhostDeps(getenv), 0) },
		WindowsMemoryMB:    func() (int, bool, int, bool) { return winhost.MemoryMB(winhostDeps(getenv)) },
		Decode:             proc.DecodeOutput,
		GateEnv:            getenv,
	}
	deps.Require()
	return deps
}

func gatedRunner(getenv func(string) string) RunFunc {
	return func(argv []string, timeoutSeconds int) ([]byte, []byte, error) {
		if GateClosed(getenv) {
			return nil, nil, ErrSubprocessGateClosed
		}
		return systemRunner(argv, timeoutSeconds)
	}
}

func defaultSystemRunner(argv []string, timeoutSeconds int) ([]byte, []byte, error) {
	externalCalls.Add(1)
	options := proc.Options{}
	if timeoutSeconds > 0 {
		options.Timeout = time.Duration(timeoutSeconds) * time.Second
	}
	result, err := proc.RunText(argv, options)
	if err != nil {
		return nil, nil, err
	}
	if result == nil {
		return nil, nil, nil
	}
	return []byte(result.Stdout), []byte(result.Stderr), nil
}

func systemReadText(path string) (string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return strings.ToValidUTF8(string(raw), ""), nil
}

func systemExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func systemPlatform() PlatformFacts {
	system := toolchain.PythonSystem()
	machine := toolchain.PythonMachine()
	release := systemRelease()
	return PlatformFacts{
		System:   system,
		Machine:  machine,
		Platform: strings.Join([]string{system, release, machine}, "-"),
		Release:  release,
	}
}

// systemRelease 对应 `platform.release()`：Linux 读 `/proc/sys/kernel/osrelease`；
// 其它平台如实空串（Windows 上 CPython 给的是 "10"/"11" 那种主版本号，Go 侧没有这个事实，
// 能力表在 Windows 上用的是 `Host.Platform.Win32Ver` 那条真读注册表的路）。
func systemRelease() string {
	if runtime.GOOS != "linux" {
		return ""
	}
	if text, err := systemReadText(OSReleasePath); err == nil {
		return strings.TrimSpace(text)
	}
	return ""
}

func winhostDeps(getenv func(string) string) winhost.Deps {
	return gateWinhostRunText(getenv, winhost.System())
}

func gateWinhostRunText(getenv func(string) string, deps winhost.Deps) winhost.Deps {
	runText := deps.RunText
	deps.RunText = func(args []string, timeout time.Duration) (int, string) {
		if GateClosed(getenv) {
			return 127, ""
		}
		return runText(args, timeout)
	}
	return deps
}

func ExpandUser(path string) string { return config.ExpandUser(path) }

func FormatCPU(count *int) string {
	if count == nil {
		return "None"
	}
	return strconv.Itoa(*count)
}
