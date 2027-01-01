package directexec

import (
	"errors"
	"path/filepath"
	"time"

	"deployfix/src/internal/checker"
	"deployfix/src/internal/deployed"
	"deployfix/src/internal/proc"
	"deployfix/src/internal/registry"
	"deployfix/src/internal/shellenv"
)

// SystemOptions 是生产装配由调用方决定的几格。
type SystemOptions struct {
	// Home 数据目录（`deploy-logs` 与 `procs.json` 都在它下面）。必填。
	Home            string
	Approve         Approver
	Report          func(line string)
	CheckRun        func(checker.CommandOptions) (checker.CommandResult, error)
	Register        func(deployed.RegisterOptions) (*registry.Item, error)
	GateEnv         func(string) string
	Platform        string
	OutputTailLines int
}

func System(opts SystemOptions) Deps {
	if opts.Home == "" {
		panic("directexec: System 需要 Home（deploy-logs 与 procs.json 的落点）")
	}
	if opts.Approve == nil || opts.Report == nil || opts.CheckRun == nil || opts.Register == nil {
		panic("directexec: System 需要 Approve / Report / CheckRun / Register 四格" +
			"（缺 Approve = 替用户点头；缺 Report = 用户什么都看不到；" +
			"缺 CheckRun = 成败是假的；缺 Register = 等于没部署过）")
	}
	env := opts.GateEnv
	platform := opts.Platform
	verifyOne := func(plan *ExecutionPlan, _ *Facts) (bool, []string, error) {
		if plan == nil || plan.Profile == nil {
			return false, nil, errors.New("没有计划可验证")
		}
		lines := []string{}
		init, err := opts.CheckRun(checker.CommandOptions{Location: plan.Profile.Root, Init: true})
		if err != nil {
			return false, lines, err
		}
		lines = append(lines, init.Messages...)
		result, err := opts.CheckRun(checker.CommandOptions{Location: plan.Profile.Root})
		lines = append(lines, result.Messages...)
		if err != nil {
			return false, lines, err
		}
		return result.ExitCode == 0, lines, nil
	}
	register := func(options deployed.RegisterOptions) (bool, error) {
		if _, err := opts.Register(options); err != nil {
			return false, err
		}
		return true, nil
	}
	return Deps{
		Run:           procRunner(env),
		RunBackground: backgroundRunner(opts),
		Approve:       opts.Approve,
		Analyze: AnalysisFunc(func(text string) ([]string, error) {
			return shellenv.SplitCommandLine(text, platform)
		}),
		Verify:          verifyOne,
		Register:        register,
		Report:          opts.Report,
		OutputTailLines: opts.OutputTailLines,
	}.Require()
}

// procRunner 是前台执行原语（`proc.RunText`）。
func procRunner(getenv func(string) string) Runner {
	return func(argv []string, cwd string, env map[string]string,
		timeoutSeconds int) (RunResult, error) {
		options := proc.Options{Dir: cwd, Env: envPairs(env)}
		if timeoutSeconds > 0 {
			options.Timeout = time.Duration(timeoutSeconds) * time.Second
		}
		result, err := proc.RunText(argv, options)
		if err != nil {
			return RunResult{}, err
		}
		return RunResult{Code: result.ReturnCode, Stdout: result.Stdout, Stderr: result.Stderr}, nil
	}
}

func backgroundRunner(opts SystemOptions) BackgroundRunner {
	env := deployed.SystemEnv(opts.Home)
	return func(argv []string, cwd string, extra map[string]string) error {
		item := registry.NewItem(registry.Deployed)
		item.Set("name", filepath.Base(cwd))
		item.Set("root", cwd)
		ok, message, _ := env.SpawnBackground(argv, cwd, item)
		if !ok {
			return errors.New(message)
		}
		return nil
	}
}

func envPairs(env map[string]string) []string {
	if len(env) == 0 {
		return nil
	}
	out := make([]string, 0, len(env))
	for key, value := range env {
		out = append(out, key+"="+value)
	}
	return out
}
