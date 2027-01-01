package winservice

import (
	"os"
	"runtime"
	"strings"
	"time"

	"deployfix/src/internal/proc"
	"deployfix/src/internal/shellenv"
	"deployfix/src/internal/winhost"
)

// SystemOptions 生产装配里"由调用方决定"的部分。
type SystemOptions struct {
	Environ func(string) string
	GateEnv func(string) string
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
	deps := Deps{
		Platform:       sysPlatform,
		Which:          shellenv.LookPath,
		Environ:        environ,
		Getcwd:         systemGetcwd,
		HomeDir:        systemHomeDir,
		FS:             systemFS{getenv: getenv},
		Run:            gatedRun(getenv),
		ServiceState:   systemServiceState(gatedRun(getenv)),
		TokenElevation: systemTokenElevation,
		GateEnv:        getenv,
	}
	return deps.Require()
}

func sysPlatform() string {
	if runtime.GOOS == "windows" {
		return "win32"
	}
	return runtime.GOOS
}

func systemGetcwd() string {
	dir, err := os.Getwd()
	if err != nil {
		return "."
	}
	return dir
}

func systemHomeDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return home
}

type systemFS struct {
	getenv func(string) string
}

func (f systemFS) IsFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func (f systemFS) MkdirAll(path string) error {
	if GateClosedWrite(f.getenv) {
		return ErrWriteGateClosed
	}
	writeCalls.Add(1)
	return os.MkdirAll(path, 0o755)
}

func (f systemFS) WriteText(path string, text string, newline string) error {
	if GateClosedWrite(f.getenv) {
		return ErrWriteGateClosed
	}
	writeCalls.Add(1)
	return os.WriteFile(path, []byte(text), 0o644)
}

func (f systemFS) Unlink(path string) error {
	if GateClosedWrite(f.getenv) {
		return ErrWriteGateClosed
	}
	writeCalls.Add(1)
	return os.Remove(path)
}

func gatedRun(getenv func(string) string) func([]string, int) (int, string) {
	return func(argv []string, timeoutSeconds int) (int, string) {
		if GateClosedSubprocess(getenv) {
			return 1, ErrSubprocessGateClosed.Error()
		}
		if len(argv) == 0 {
			return 1, "winservice: 空 argv"
		}
		externalCalls.Add(1)
		options := proc.Options{}
		if timeoutSeconds > 0 {
			options.Timeout = time.Duration(timeoutSeconds) * time.Second
		}
		result, err := proc.RunText(argv, options)
		if result == nil {
			return 1, "winservice: 起不了子进程（" + strings.Join(argv, " ") + "）"
		}
		text := result.Stdout + result.Stderr
		if err != nil && result.ReturnCode == 0 {
			return 1, text
		}
		if text == "" && err != nil {
			text = err.Error()
		}
		return result.ReturnCode, text
	}
}

func systemServiceState(run func([]string, int) (int, string)) func(string) ScState {
	host := winhost.System()
	host.RunText = func(args []string, timeout time.Duration) (int, string) {
		seconds := int(timeout / time.Second)
		return run(args, seconds)
	}
	return func(name string) ScState {
		result := winhost.ServiceState(host, name)
		return ScState{Exists: result.Exists, State: result.State, RawState: result.RawState}
	}
}
