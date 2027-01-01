package directexec

import (
	"errors"
	"strings"
	"time"

	"deployfix/src/internal/config"
	"deployfix/src/internal/intake"
	"deployfix/src/internal/models"
)

// ExecutorAgent / ExecutorDirect 是本层对外的两个取值（转发 `internal/config` 的常量）。
const (
	ExecutorAgent  = config.ExecutorAgent
	ExecutorDirect = config.ExecutorDirect
	// EnvExecutor 读环境变量的名字（`DEPLOYFIX_EXECUTOR`）。
	EnvExecutor = config.EnvExecutor
)

// ResolveExecutor 解析这次该用哪个执行器（返回归一取值 + 来源 + 错误）。
func ResolveExecutor(appConfig map[string]any, getenv func(string) string) (string, string, error) {
	return config.DeployExecutor(appConfig, getenv)
}

func UseDirect(appConfig map[string]any, getenv func(string) string) (bool, string, error) {
	value, source, err := ResolveExecutor(appConfig, getenv)
	if err != nil {
		return false, source, err
	}
	return value == ExecutorDirect, source, nil
}

// ── 计划 ────────────────────────────────────────────────────────────────────

type ExecutionPlan struct {
	Profile *models.ProjectProfile
	Steps   []intake.ExecStep
	// Port 用户指定的端口（0 = 没指定；只有纯静态站需要它）。
	Port int
}

func Plan(profile *models.ProjectProfile, opts Options) (*ExecutionPlan, error) {
	if profile == nil {
		return nil, errors.New("没有项目画像——接入阶段就没拿到东西，本档无法继续")
	}
	if !SupportsForm(profile.DeployMethod) {
		return nil, &UnsupportedError{
			Form: profile.DeployMethod,
			Why: "本档只覆盖 compose / local / script 三形态（确定性执行没有" +
				"「模型现场想办法」这一步，其余形态的启动动作本来就依赖模型）",
		}
	}
	steps, err := depsOf(opts).DeriveExecSteps(profile, opts.Port)
	if err != nil {
		return nil, err
	}
	if len(steps) == 0 {
		return nil, errors.New("没有推导出任何可执行步骤——这一档不该走到这里（intake 应当要么给步骤、要么给理由）")
	}
	if profile.DeployMethod == "local" && !hasObservableTarget(profile) {
		return nil, &UnsupportedError{
			Form: profile.DeployMethod,
			Why: "这个 local 项目没有任何健康目标端口（栈 " + profile.Stack + "），" +
				"而本档没有「后台进程台账」可交——验证必然落到「什么都没启动」。" +
				"请用 `--port` 指定端口，或用 Agent 档",
		}
	}
	return &ExecutionPlan{Profile: profile, Steps: steps, Port: opts.Port}, nil
}

type Options struct {
	// Port 部署时用户指定的端口（`--port`；0 = 没指定）。
	Port int
	// Intake `intake.Deps` 的装配（本层不自己造：它要带闸门/配置/FS，那些是调用方知道的）。
	Intake intake.Deps
}

func depsOf(opts Options) intake.Deps { return opts.Intake }

func SupportsForm(method string) bool {
	switch method {
	case "compose", "local", "script":
		return true
	}
	return false
}

func hasObservableTarget(profile *models.ProjectProfile) bool {
	for _, target := range profile.HealthTargets {
		if target.Port != nil && *target.Port != 0 {
			return true
		}
	}
	return false
}

type UnsupportedError struct {
	// Form 部署形态（`profile.DeployMethod`）。
	Form string
	Why  string
}

func (e *UnsupportedError) Error() string {
	return "确定性执行档（executor=direct）不支持这个项目：" + e.Why +
		"（形态：" + e.Form + "）。用 executor=agent（默认）或先跑 deployfix diagnose 定位"
}

// ── 事实 ────────────────────────────────────────────────────────────────────

type StepResult struct {
	// Index 第几步（从 0 起）。
	Index int
	// Step 那一步（命令 / cwd / 说明）。
	Step     intake.ExecStep
	ExitCode int
	// Output 输出尾部（已按上限截断；空 = 没输出）。
	Output string
	// Err 原语自己的错误（起不来 / 超时 / 闸门关着）；nil = 命令真的跑完了。
	Err error
	// Started 开始时刻（`time.Time`；失败报告里用不上，留给调用方算耗时）。
	Started time.Time
	// Duration 这一步跑了多久。
	Duration time.Duration
}

func (r StepResult) OK() bool { return r.Err == nil && r.ExitCode == 0 }

type Facts struct {
	Results  []StepResult
	FailedAt int
}

// Failed 报告这一趟是不是失败了。
func (f Facts) Failed() bool { return f.FailedAt >= 0 }

func (f Facts) Failure() (StepResult, bool) {
	if !f.Failed() || f.FailedAt >= len(f.Results) {
		return StepResult{}, false
	}
	return f.Results[f.FailedAt], true
}

func (f Facts) FailureLines() []string {
	result, ok := f.Failure()
	if !ok {
		return nil
	}
	lines := []string{
		"✗ 第 " + itoa(result.Index+1) + " 步失败：" + result.Step.Note,
		"  命令：" + strings.Join(result.Step.Argv, " "),
		"  工作目录：" + result.Step.Dir,
	}
	if result.Err != nil {
		lines = append(lines, "  原语错误："+result.Err.Error())
	} else {
		lines = append(lines, "  退出码："+itoa(result.ExitCode))
	}
	if strings.TrimSpace(result.Output) != "" {
		lines = append(lines, "  输出尾部：")
		for _, line := range strings.Split(strings.TrimRight(result.Output, "\n"), "\n") {
			lines = append(lines, "    "+line)
		}
	}
	lines = append(lines, "（确定性执行档到这里就停：本档不做排障。要看原因/让它试着修，用 "+
		"deployfix diagnose <项目>，或把 [deploy].executor 改回 agent 再 up）")
	return lines
}

// itoa 小整数转文本（避免为一行引入 strconv 之外的东西；本包只用它拼序号/退出码）。
func itoa(value int) string {
	if value == 0 {
		return "0"
	}
	digits := ""
	negative := value < 0
	if negative {
		value = -value
	}
	for value > 0 {
		digits = string(rune('0'+value%10)) + digits
		value /= 10
	}
	if negative {
		return "-" + digits
	}
	return digits
}
