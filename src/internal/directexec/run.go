package directexec

import (
	"errors"
	"strings"
	"time"

	"deployfix/src/internal/deployed"
	"deployfix/src/internal/intake"
	"deployfix/src/internal/models"
	"deployfix/src/internal/tools"
)

type Runner func(argv []string, cwd string, env map[string]string,
	timeoutSeconds int) (RunResult, error)

type RunResult struct {
	Code   int
	Stdout string
	Stderr string
}

type BackgroundRunner func(argv []string, cwd string, env map[string]string) error

type Approver func(request ApprovalRequest) (bool, error)

// ApprovalRequest 是一条命令的审批请求（`tools.ApprovalRequest` 的子集，字段同名）。
type ApprovalRequest struct {
	Kind        string
	Tier        int
	Danger      bool
	Description string
	Command     string
	// Analysis 同一条命令的分析结果（`Approved` 拿它再过一遍策略表；nil = 没过分析）。
	Analysis *Analysis
}

func (r ApprovalRequest) ToTools() tools.ApprovalRequest {
	return tools.ApprovalRequest{
		Kind: r.Kind, Tier: r.Tier, Danger: r.Danger,
		Description: r.Description, Command: r.Command,
	}
}

type Deps struct {
	Run             Runner
	RunBackground   BackgroundRunner
	Approve         Approver
	Analyze         func(argv []string, cwd string) (*Analysis, error)
	Verify          func(plan *ExecutionPlan, facts *Facts) (bool, []string, error)
	Register        func(opts deployed.RegisterOptions) (bool, error)
	Report          func(line string)
	OutputTailLines int
}

func (d Deps) Require() Deps {
	missing := []string{}
	add := func(name string, absent bool) {
		if absent {
			missing = append(missing, name)
		}
	}
	add("Run", d.Run == nil)
	add("RunBackground", d.RunBackground == nil)
	add("Approve", d.Approve == nil)
	add("Analyze", d.Analyze == nil)
	add("Verify", d.Verify == nil)
	add("Register", d.Register == nil)
	add("Report", d.Report == nil)
	if len(missing) > 0 {
		panic("directexec: Deps 装配不全，缺：" + strings.Join(missing, "、") +
			"（缺 Run 一步都跑不了、缺 RunBackground 常驻服务起不来、缺 Approve 等于替用户点头、" +
			"缺 Analyze 审批级别是假的、缺 Verify 成败是假的、缺 Register 等于没部署过）")
	}
	return d
}

// Outcome 是一次确定性执行的总事实（调用方据此决定退出码与要不要再跑收尾体检）。
type Outcome struct {
	// Facts 执行事实（失败即停；全部成功时 FailedAt = -1）。
	Facts       Facts
	Verified    bool
	VerifyLines []string
	// VerifyErr 验证自己没跑起来的错误（nil = 真的跑过了）。
	VerifyErr   error
	Registered  bool
	RegisterErr error
	// Planned 计划阶段就没通过（这时 Facts 是空的、一步都没跑）。
	PlanErr error
}

func (o Outcome) OK() bool {
	return o.PlanErr == nil && !o.Facts.Failed() && o.Verified && o.Registered
}

// StepTimeout 是前台步骤的默认超时（秒）；步骤自己给了就用步骤的。
const StepTimeout = 1800

func Run(deps Deps, plan *ExecutionPlan) Outcome {
	deps = deps.Require()
	outcome := Outcome{Facts: Facts{FailedAt: -1}}
	if plan == nil || plan.Profile == nil {
		outcome.PlanErr = errors.New("没有执行计划——本档不该走到这里")
		return outcome
	}

	for index, step := range plan.Steps {
		result := runStep(deps, index, step)
		outcome.Facts.Results = append(outcome.Facts.Results, result)
		if result.OK() {
			deps.Report("✓ 第 " + itoa(index+1) + "/" + itoa(len(plan.Steps)) + " 步：" + step.Note)
			continue
		}
		outcome.Facts.FailedAt = index
		for _, line := range outcome.Facts.FailureLines() {
			deps.Report(line)
		}
		return outcome
	}

	ok, lines, err := deps.Verify(plan, &outcome.Facts)
	outcome.VerifyLines = lines
	outcome.VerifyErr = err
	if err != nil {
		deps.Report("⚠ 验证没跑起来：" + err.Error())
		deps.Report("（部署动作已经完成，但这一次没能自己验一遍 —— 可以稍后手动跑 deployfix check " +
			plan.Profile.Root + "）")
		return outcome
	}
	outcome.Verified = ok
	for _, line := range lines {
		deps.Report(line)
	}
	if !ok {
		deps.Report("✗ 验证未通过（确定性执行档不做排障：要看原因用 deployfix diagnose " +
			plan.Profile.Root + "）")
		return outcome
	}

	registered, registerErr := deps.Register(RegisterOptions(plan))
	outcome.Registered = registered
	outcome.RegisterErr = registerErr
	if registerErr != nil {
		deps.Report("⚠ 登记没写成：" + registerErr.Error())
		deps.Report("（服务是起来的、验证也过了，只是「我的项目」里这次没留下这一条）")
	} else {
		deps.Report("✓ 已登记到「我的项目」：" + plan.Profile.Root)
	}
	return outcome
}

func runStep(deps Deps, index int, step intake.ExecStep) StepResult {
	result := StepResult{Index: index, Step: step, Started: time.Now()}
	display := strings.Join(step.Argv, " ")

	// 审批：与 Agent 路径同一档（T 级来自同一个 `Analyze`；危险操作在 `--yes` 下也拒绝）。
	analysis, err := deps.Analyze(step.Argv, step.Dir)
	if err != nil {
		result.Err = errors.New("命令解析失败：" + err.Error())
		result.Duration = time.Since(result.Started)
		return result
	}
	tier, danger, reason := 0, false, ""
	if analysis != nil {
		tier, danger, reason = analysis.Tier, analysis.Danger, analysis.Reason
	}
	approved, err := deps.Approve(ApprovalRequest{
		Kind: "command", Tier: tier, Danger: danger, Analysis: analysis,
		Description: "确定性执行档：" + step.Note + "（" + reason + "）",
		Command:     display,
	})
	if err != nil {
		result.Err = errors.New("审批没问成：" + err.Error())
		result.Duration = time.Since(result.Started)
		return result
	}
	if !approved {
		result.Err = errors.New("没有批准这条命令（未执行）")
		result.Duration = time.Since(result.Started)
		return result
	}

	if step.Background {
		if err := deps.RunBackground(step.Argv, step.Dir, step.ExtraEnv); err != nil {
			result.Err = err
			result.Output = ""
		}
		result.Duration = time.Since(result.Started)
		return result
	}

	timeout := step.TimeoutSeconds
	if timeout <= 0 {
		timeout = StepTimeout
	}
	ran, err := deps.Run(step.Argv, step.Dir, step.ExtraEnv, timeout)
	result.ExitCode = ran.Code
	result.Output = tailLines(ran.Stdout+"\n"+ran.Stderr, deps.OutputTailLines)
	result.Err = err
	result.Duration = time.Since(result.Started)
	return result
}

func (p *ExecutionPlan) StepCountNote() string { return itoa(len(p.Steps)) }

func tailLines(text string, lines int) string {
	if lines <= 0 {
		lines = 30
	}
	text = strings.TrimRight(text, "\n")
	if strings.TrimSpace(text) == "" {
		return ""
	}
	all := strings.Split(text, "\n")
	kept := []string{}
	for _, line := range all {
		if strings.TrimSpace(line) == "" {
			continue
		}
		kept = append(kept, line)
	}
	if len(kept) <= lines {
		return strings.Join(kept, "\n")
	}
	return strings.Join(kept[len(kept)-lines:], "\n")
}

func FormOf(deployMethod string) string {
	switch deployMethod {
	case "compose", "dockerfile", "helm", "k8s", "systemd":
		return deployMethod
	}
	return "local"
}

func RegisterOptions(plan *ExecutionPlan) deployed.RegisterOptions {
	profile := plan.Profile
	opts := deployed.RegisterOptions{
		Root:       profile.Root,
		Form:       FormOf(profile.DeployMethod),
		LastResult: "ok",
		LastMessage: "确定性执行档（executor=direct）部署并验证通过：" +
			itoa(len(plan.Steps)) + " 步全部成功",
		Port: plan.Port,
	}
	if profile.ComposeFile != nil {
		opts.Entry = *profile.ComposeFile
	}
	opts.Ports = entryPorts(profile, plan.Port)
	if len(opts.Ports) > 0 {
		opts.Port = opts.Ports[0]
		opts.URL = "http://localhost:" + itoa(opts.Port)
	}
	// 启动命令：compose 形态没有"启动命令"这一说（entry 就是 compose 文件）；local/script 有。
	if profile.DeployMethod == "local" || profile.DeployMethod == "script" {
		cmds := [][]string{}
		for _, step := range plan.Steps {
			if step.Background {
				cmds = append(cmds, step.Argv)
			}
		}
		if len(cmds) > 0 {
			opts.StartCmds = cmds
			opts.StartCmd = cmds[0]
			opts.StartCwd = plan.Steps[len(plan.Steps)-1].Dir
		} else if len(plan.Steps) > 0 {
			opts.StartCmd = plan.Steps[len(plan.Steps)-1].Argv
			opts.StartCmds = [][]string{opts.StartCmd}
			opts.StartCwd = plan.Steps[len(plan.Steps)-1].Dir
		}
	}
	return opts
}

func entryPorts(profile *models.ProjectProfile, port int) []int {
	ports := []int{}
	add := func(value int) {
		if value == 0 {
			return
		}
		for _, seen := range ports {
			if seen == value {
				return
			}
		}
		ports = append(ports, value)
	}
	add(port)
	for _, target := range profile.HealthTargets {
		if target.Port != nil {
			add(*target.Port)
		}
	}
	return ports
}
