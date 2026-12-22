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

// 本文件是确定性执行档的**生产装配**（`internal/directexec` 的 `Deps` 五格接真实现）。
//
// 口径与 `verify.System` / `checker.System` / `deployed.System` 一致：装配集中在一个函数里，
// hermetic 测试塞假件（一次子进程都不起），生产这一份才真碰机器。
//
// # 复用，不重造
//
//	子进程      `proc.RunText` / `proc.Start`（全树唯一入口；容错解码 + 隐藏控制台 + 超时）
//	常驻服务    `deployed.Env.SpawnBackground`（起完**等一小会儿确认它还活着**、秒死不登记、
//	            输出落 `deploy-logs/`、pid 记进 procs.json —— 与界面「启动」同一条面）
//	验证        `checker.RunCommand`（`check --init` + 执行；`up` 的收尾体检用的同一个）
//	登记        `deployed.Register`（web 回填用的同一个）
//	审批级别    `sandbox.AnalyzeCommand`（Agent 的 exec_command 用的同一个）
//
// # 子进程闸门：为什么这里不新增一道
//
// `internal/tools` 的 `gatedRunner` 自己挂 `DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS`（防"模型随手
// 起进程"）。确定性档跑的是**用户敲 `up` 要求执行的部署步骤**，与 `deployfix check` /
// `deployfix up` 既有那条链同一条授权（`cmd/deployfix` 的 `engineGateDefaults` 在 `up` 上
// 补的正是那几道）⇒ 这里不重复挂：多一道就是"用户敲了 up 还被执行器反向拒绝"。
// 闸门仍在**原语自己那一层**（`proc` 没有闸门，但它只被这两条已授权的链调用）。

// SystemOptions 是生产装配由调用方决定的几格。
type SystemOptions struct {
	// Home 数据目录（`deploy-logs` 与 `procs.json` 都在它下面）。必填。
	Home string
	// Approve 审批（**必填**：交互面只有调用方知道）。
	Approve Approver
	// Report 一行用户可见输出（**必填**：本层不自带输出流）。
	Report func(line string)
	// CheckRun `checker.RunCommand`（**必填**：收尾验证就是它）。
	CheckRun func(checker.CommandOptions) (checker.CommandResult, error)
	// Register `deployed.Register`（**必填**：登记面与 web 回填同一份）。
	Register func(deployed.RegisterOptions) (*registry.Item, error)
	// GateEnv 读闸门环境（nil → 走 `proc` 的默认继承）。
	GateEnv func(string) string
	// Platform `sys.platform` 口径（切词用；nil → 空 = 按非 Windows 切）。
	Platform string
	// OutputTailLines 失败报告里带多少行输出尾部（0 → 默认 30）。
	OutputTailLines int
}

// System 装配**生产用**的 `Deps`。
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

// backgroundRunner 是常驻服务原语：**复用** `deployed.Env.SpawnBackground`。
//
// 为什么复用而不是自己 `proc.Start`：那一段里藏着三条真机事故的修法（起完等 1.2s 确认
// 不是秒死、秒死不登记 pid、日志落 deploy-logs + 把真正监听的子进程也登记进来）。
// 自己写一遍就是**第二套"起服务"口径** —— 正是卡上点名的分叉。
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

// envPairs 把 env 表摊成 `KEY=VALUE`（nil 表 → nil 切片 = 继承父进程环境）。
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
