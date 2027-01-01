package setupwizard

import (
	"bufio"
	"errors"
	"io"
	"os"
	"strings"
	"time"

	"deployfix/src/internal/capabilities"
	"deployfix/src/internal/config"
	"deployfix/src/internal/containerenv"
	"deployfix/src/internal/proc"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/selfcheck"
	"deployfix/src/internal/shellenv"
)

// SystemOptions 生产装配里"由调用方决定"的部分。
type SystemOptions struct {
	Version    string
	Home       string
	ConfigFile string
	GateEnv    func(string) string
	Environ    func() map[string]string
	State      *capabilities.BuildState
}

func System(opts SystemOptions) Deps {
	if opts.Version == "" {
		panic("setupwizard: System 需要 Version（能力表要它；Go 侧没有 __version__ 模块级常量）")
	}
	if opts.ConfigFile == "" {
		panic("setupwizard: System 需要 ConfigFile（读配置与写 API key 的落点必须与 CLI 同源）")
	}
	getenv := opts.GateEnv
	if getenv == nil {
		getenv = os.Getenv
	}
	configFile := opts.ConfigFile
	home := opts.Home

	capDeps := capabilities.System(capabilities.SystemOptions{
		Version: opts.Version,
		Home:    home,
		State:   opts.State,
		GateEnv: getenv,
		Environ: opts.Environ,
	})
	// 自检引擎（复用 `internal/selfcheck`，本层只决定"交给它什么"）。
	selfcheckDeps := selfcheck.System(selfcheck.SystemOptions{GateEnv: getenv})

	return Deps{
		IsTTY: systemIsTTY,
		LoadConfig: func() (map[string]any, error) {
			return config.LoadConfig(configFile)
		},
		ConfigPath: func() string { return configFile },
		BuildCaps: func(cfg map[string]any) *pyjson.Object {
			return capabilities.Build(capDeps, capabilities.BuildOptions{Config: cfg})
		},
		LookPath:    lookPath,
		IsFile:      systemIsFile,
		DesktopPath: gatedDesktopPath(getenv),
		SetLLMAPIKey: gatedSetLLMAPIKey(getenv, func() string {
			return configFile
		}),
		RunSelfcheck: func(cfg map[string]any, autoFix bool, progress func(string)) *selfcheck.Report {
			options := selfcheck.DefaultOptions()
			options.Config = cfg
			options.AutoFix = autoFix
			options.Progress = progress
			return selfcheck.RunSelfCheck(selfcheckDeps, options)
		},
		Run:     gatedRun(getenv),
		Prompt:  systemPrompt,
		GateEnv: getenv,
	}.Require()
}

// ── 生产原语（每一条都是"读机器 / 写机器 / 起子进程"）─────────────────────────

func systemIsTTY() bool {
	info, err := os.Stdin.Stat()
	if err != nil {
		return false
	}
	return info.Mode()&os.ModeCharDevice != 0
}

func lookPath(name string) (string, bool) {
	found := shellenv.LookPath(name)
	return found, found != ""
}

func systemIsFile(path string) bool {
	if path == "" {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

var stdinReader = bufio.NewReader(os.Stdin)

func systemPrompt(prompt string, out io.Writer) string {
	if out != nil {
		_, _ = io.WriteString(out, prompt)
	}
	line, err := stdinReader.ReadString('\n')
	if err != nil && line == "" {
		return ""
	}
	return strings.TrimRight(line, "\r\n")
}

func gatedRun(getenv func(string) string) func([]string, int) (*proc.Result, error) {
	return func(argv []string, timeoutSeconds int) (*proc.Result, error) {
		if GateClosedSubprocess(getenv) {
			return nil, ErrSubprocessGateClosed
		}
		if len(argv) == 0 {
			return nil, errors.New("setupwizard: 空 argv")
		}
		externalCalls.Add(1)
		options := proc.Options{}
		if timeoutSeconds > 0 {
			options.Timeout = time.Duration(timeoutSeconds) * time.Second
		}
		return proc.RunText(argv, options)
	}
}

func gatedSetLLMAPIKey(getenv func(string) string, configFile func() string) func(string) (string, error) {
	return func(key string) (string, error) {
		if GateClosedWrite(getenv) {
			return "", ErrWriteGateClosed
		}
		writeCalls.Add(1)
		return config.SetLLMAPIKey(key, configFile(), "")
	}
}

func gatedDesktopPath(getenv func(string) string) func() (string, error) {
	return func() (string, error) {
		if capabilities.GateClosedContainer(getenv) {
			return "", GateClosedError{Env: capabilities.EnvAllowContainer, What: "容器环境探测"}
		}
		externalCalls.Add(1)
		env := containerenv.System().Probe(containerenv.ProbeOptions{})
		if env == nil {
			return "", errors.New("setupwizard: 容器环境探测没有结果")
		}
		return env.DesktopPath, nil
	}
}
