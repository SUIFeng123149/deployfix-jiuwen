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

// 本文件是**执行 + 收尾**：逐步跑计划 → 失败即停 → 收尾走既有的验证与登记。
//
// 两条纪律（卡上点名）：
//
//	① 每一步都走**既有原语**：子进程 `Runner`（生产 = `internal/proc`，闸门与容错解码都在
//	   那一层）、审批 `Approver`（生产 = `internal/ui` 的 YesApprover，**T3 仍然不放行**）；
//	② 验证与登记**与 Agent 路径同一套判据**：verify 的三个策略 + deployed.Register，
//	   本层一个判据都不另写（"另写一份"就是第二套口径，卡上点名的分叉）。

// Runner 是一条命令的执行原语（本层**只有**这一格能起子进程）。
//
// 生产实现 = `proc.RunText`（`cmd/deployfix` 那一侧装配；本包不 import `proc` 是为了让
// hermetic 测试能整个换掉它）。env 为空 ⇒ 继承父进程环境（与 `proc.Options.Env` 同语义）。
type Runner func(argv []string, cwd string, env map[string]string,
	timeoutSeconds int) (RunResult, error)

// RunResult 是一次前台执行的结局（与 `verify.RunResult` 同形状，但**本层自己的类型**：
// 执行原语不该被验证层的冻结签名绑住）。
type RunResult struct {
	Code   int
	Stdout string
	Stderr string
}

// BackgroundRunner 是常驻服务的启动原语（起完**不阻塞**：成败由后面的验证判定）。
//
// 生产实现走 `proc.Start`（它的 `Setsid` 让服务在 CLI 退出后继续跑 —— 与"我的项目"里
// 点启动是同一套语义）。返回错误 = 起不来（原语层失败），nil = 进程已经起来了。
type BackgroundRunner func(argv []string, cwd string, env map[string]string) error

// Approver 是审批（**与 Agent 路径同一档**：`--yes` 走 `ui.YesApprover`，危险操作仍然拒绝）。
//
// request 的字段形状就是 `tools.ApprovalRequest`（本层只用到 Kind / Tier / Danger /
// Description / Command 五格），用独立结构是为了不把 tools 包拖进本层的依赖面。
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

// ToTools 把本层的审批请求换成 `tools.ApprovalRequest`（审批层的入参形状）。
//
// 为什么要这一层转换：本包**不 import `internal/tools`**（那是 Agent 的工具面；确定性档不该
// 依赖它 —— 依赖了就会有人顺手在这里调工具）。所以由调用方（`internal/cli`，它本来就认识
// tools）做这一格映射，本包只给字段。
func (r ApprovalRequest) ToTools() tools.ApprovalRequest {
	return tools.ApprovalRequest{
		Kind: r.Kind, Tier: r.Tier, Danger: r.Danger,
		Description: r.Description, Command: r.Command,
	}
}

// Deps 是执行面的全部注入（**五格**；缺哪格就 panic 点名 —— 缺一格都会造出假结论）。
type Deps struct {
	// Run 前台执行（**必填**）。
	Run Runner
	// RunBackground 常驻服务启动（**必填**：compose / local / script 都有常驻那一步）。
	RunBackground BackgroundRunner
	// Approve 审批（**必填**：缺它一条命令都不许跑）。
	Approve Approver
	// Analyze 把 argv 翻成审批分析（**必填**：与 Agent 路径同一套 T 级判据，
	// 生产 = `AnalysisFunc`（`sandbox.AnalyzeCommand` 的薄封装）；缺它就只能瞎猜级别）。
	Analyze func(argv []string, cwd string) (*Analysis, error)
	// Verify 收尾验证（**必填**：与 Agent 路径**同一套判据**）。
	//
	// 生产实现 = `checker.RunCommand`（`check --init` + 执行）—— 与 `up` 的收尾体检
	// （`cli.postDeployCheck`）是**同一个函数**：本档不另写一份"起没起来"的判据，也不在这里
	// 按形态分派（分派表本身就是第二份口径）。checker 自己把 compose_ps / 端口探针 / helm
	// 交给 `internal/verify` 那套判据。
	Verify func(plan *ExecutionPlan, facts *Facts) (bool, []string, error)
	// Register 登记（**必填**：与 web 回填写同一个 `deployed.Register`）。
	Register func(opts deployed.RegisterOptions) (bool, error)
	// Report 往用户那里写一行（**必填**：本层不自带输出流）。
	Report func(line string)
	// OutputTailLines 失败报告里带多少行输出尾部（0 → 默认 30）。
	OutputTailLines int
}

// Require 逐项判 nil —— 缺哪个就点哪个的名。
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
	Facts Facts
	// Verified 验证结论（没走到验证那一步 ⇒ false + VerifyErr 说明为什么没走到）。
	Verified bool
	// VerifyLines 验证层给的逐条结论（**原文照抄**，本层不改写）。
	VerifyLines []string
	// VerifyErr 验证自己没跑起来的错误（nil = 真的跑过了）。
	VerifyErr error
	// Registered 登记成功（false + RegisterErr 说明为什么没登记成）。
	Registered bool
	// RegisterErr 登记失败的错误。
	RegisterErr error
	// Planned 计划阶段就没通过（这时 Facts 是空的、一步都没跑）。
	PlanErr error
}

// OK 报告这一趟是不是**全部通过**（计划 / 执行 / 验证 / 登记四段都成）。
func (o Outcome) OK() bool {
	return o.PlanErr == nil && !o.Facts.Failed() && o.Verified && o.Registered
}

// StepTimeout 是前台步骤的默认超时（秒）；步骤自己给了就用步骤的。
const StepTimeout = 1800

// Run 逐步执行计划（**失败即停**），成功后收尾：验证 → 登记。
//
// 返回值是**事实**：谁失败了、退出码多少、输出尾部是什么（`FailureLines` 折成用户可见的
// 那几行）。本层不做排障、不猜原因。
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

	// ── 收尾 ①：验证（**与 Agent 路径同一套判据**）─────────────────────────────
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

	// ── 收尾 ②：登记（**与 web 回填同一份 `deployed.Register`**）───────────────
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

// runStep 跑一步（前台 / 常驻两条原语，**共用同一套审批**）。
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
		// 常驻服务：起得来就算这一步成（**成败由验证判定**，不在这里猜）。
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

// StepCountNote 是"这一趟几步"那句话（**只给文案用**）。
//
// 抬头由调用方打（`internal/cli` 的 `directHeaderLines`）—— 本层不自带输出流，
// 所以它只提供这个数字，不自己拼整句（"两处各拼一份文案必然分叉"，见 D34 同族）。
func (p *ExecutionPlan) StepCountNote() string { return itoa(len(p.Steps)) }

// tailLines 取输出尾部的 n 行（n <= 0 → 默认 30 行）。
//
// 取尾部而不是头部：失败的原因几乎总在最后几行（编译错误 / compose 的 Conflict / 端口占用）。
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

// FormOf 把 `DeployMethod` 折成登记表的 `form` 取值 —— **转发 `web.registeredForm` 的口径**。
//
// 为什么需要它：那一份映射是 `internal/web` 的包内函数（`registeredForm`），而本档不建会话、
// 不经过 web；登记面必须与"会话回填"写下**同一个值**，否则同一个项目在两种执行路径下会被
// 「我的项目」认成两种形态。所以这里只保留一条**显式**映射，并由源码守卫
// `TestRegisteredFormMatchesWeb` 拿 web 那一份逐条对账（两处同时改才不红 —— 即"口径只有一份、
// 但落点各自可见"）。
func FormOf(deployMethod string) string {
	switch deployMethod {
	case "compose", "dockerfile", "helm", "k8s", "systemd":
		return deployMethod
	}
	return "local"
}

// RegisterOptions 把执行事实折成登记参数（**字段口径与 web 回填一致**）。
//
// 只填"确定性档真的知道"的那几格：root / form / entry / 端口 / URL / 启动命令 / 结论。
// 会话号、来源、镜像、环境补丁那些**不编**（本档没有会话、没有 clone、没有模型试出来的
// 环境变量 —— 编一个就是假证据）。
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

// entryPorts 是"这次部署的端口清单"（用户给的排第一，其余按健康目标序去重）。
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
