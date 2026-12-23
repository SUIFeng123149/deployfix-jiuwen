// Package directexec 是 M6 · N5「无 LLM 的确定性部署档」的执行层
// （docs/dev/deploy-coverage-plan.md §4.7）。
//
// # 它是什么 / 不是什么
//
// `[deploy].executor = "direct"` （或 `DEPLOYFIX_EXECUTOR=direct`）时，`up` 不进 Agent 循环，
// 而是**按 intake 推导出来的步骤顺序执行**：每一步走既有的 `internal/proc` 与既有的审批策略，
// 失败即停、只报事实（不排障、不猜、不消耗 token）。
//
// # 防分叉（卡上点名的停手条件）
//
// 本包**一条命令都不拼**：所有 argv 都来自 `intake.Deps.DeriveExecSteps`（那是"可执行步骤"的
// 唯一实现，与 `compose.Invocation` 一起构成唯一拼装点）。源码守卫
// `TestDirectExecPackageAssemblesNoCommands` 钉住这一点：本包源码里不许出现
// `"docker"` / `"compose"` / `"npm"` / `"python"` 这类命令字面量，也不许出现
// `append(…, "up", "-d")` 这种拼装。要新增一步 ⇒ 去 `intake` 加分支，**不许在这里加**。
//
// # 判据层一个都不重造
//
//	起服务   intake.DeriveExecSteps（← compose.Invocation / shellenv.ScriptArgv / 同批判据函数）
//	验证     verify.VerifyCompose / verify.VerifyLocal / verify.VerifyScript（**与 Agent 路径同一套**）
//	登记     deployed.Register（**与 web 回填同一套**字段口径）
//
// # 边界
//
//   - 只支持 compose / local / script 三形态；其余形态如实拒绝（并指向 `diagnose`）；
//   - 不做排障：失败只报事实（退出码 + 输出尾部）+ 指向 `deployfix diagnose`；
//   - 不碰 LLM、不建会话目录：这条路上一个 token 都不花（也就没有"模型帮忙改配置"）。
package directexec

import (
	"errors"
	"strings"
	"time"

	"deployfix/src/internal/config"
	"deployfix/src/internal/intake"
	"deployfix/src/internal/models"
)

// ── 一个执行器的"名字"（配置档解析的唯一入口在 `internal/config`）────────────────
//
// 这里只做**转发**：解析规则（环境变量 > 配置 > 默认 agent、认不出则响亮报错）只有一份
// （`config.DeployExecutor`）。`internal/cli` 调本函数，不自己去解释 `[deploy]` 段。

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

// UseDirect 是 “[deploy].executor` 归一后 **是不是 direct** 的一行判据。
//
// 认不出的值 **回落成 agent + 如实回错**：调用方必须把错误打出来、并按 agent 走
// （见 `internal/cli` 的连接点）—— 宁可走老路，也不许因为写错一个词就悄悄进了另一条执行路径。
func UseDirect(appConfig map[string]any, getenv func(string) string) (bool, string, error) {
	value, source, err := ResolveExecutor(appConfig, getenv)
	if err != nil {
		return false, source, err
	}
	return value == ExecutorDirect, source, nil
}

// ── 计划 ────────────────────────────────────────────────────────────────────

// ExecutionPlan 是一条**已定稿**的执行计划：投影自 intake 的结论，本层只补齐"验证/登记要什么"。
//
// 它**不持有任何命令**（那在 Steps 里，且只能来自 `intake.DeriveExecSteps`）——
// 计划与命令分开，是为了让"计划能不能做"（形态是否支持）在**动任何一台机器之前**就有结论。
type ExecutionPlan struct {
	// Profile 项目画像（`prepare_project` 的那一份；验证与登记都读它）。
	Profile *models.ProjectProfile
	// Steps 有序可执行步骤（**唯一来源 = intake.DeriveExecSteps**）。
	Steps []intake.ExecStep
	// Port 用户指定的端口（0 = 没指定；只有纯静态站需要它）。
	Port int
}

// Plan 把画像翻成执行计划（`opts` 只收"用户给了什么"，不做探测）。
//
// 三个能力缺口在这里一次性说清（**动任何一台机器之前**）：
//
//	① 形态不在 compose / local / script 三档 ⇒ 如实拒绝；
//	② 这一档推导不出可执行命令 ⇒ 原样转述 intake 的理由；
//	③ 本地形态但没有可观测目标 ⇒ **拒绝**（验证会判"什么都没启动"，那等于拿占位符当用户的错）。
//
// ③ 是刻意的：`verify.VerifyLocal` 对"无端口目标 + 无后台进程"判失败（v0.8.10 的空转成功
// 漏洞）—— 本档没有"后台进程 id 台账"可交，所以那一条必然落到"什么都观测不到"。与其等到
// 部署完再报一个用户没法改的失败，不如在计划期就如实说不支持。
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

// Options 是计划阶段的输入（只有用户给的值，**不探测**）。
type Options struct {
	// Port 部署时用户指定的端口（`--port`；0 = 没指定）。
	Port int
	// Intake `intake.Deps` 的装配（本层不自己造：它要带闸门/配置/FS，那些是调用方知道的）。
	Intake intake.Deps
}

// depsOf 取 intake 装配（零值 = 空装配 ⇒ 推导会如实失败，绝不静默成功）。
func depsOf(opts Options) intake.Deps { return opts.Intake }

// SupportsForm 是"本档覆盖哪三形态"的**唯一判据**（文案与判据都读它）。
func SupportsForm(method string) bool {
	switch method {
	case "compose", "local", "script":
		return true
	}
	return false
}

// hasObservableTarget 报告"这个画像有没有可观测目标"（验证层判据的投影）。
//
// 与 `verify.VerifyLocal` 的判据同源：它只认"端口目标"与"后台进程"。本档不产进程台账，
// 所以只看端口目标。
func hasObservableTarget(profile *models.ProjectProfile) bool {
	for _, target := range profile.HealthTargets {
		if target.Port != nil && *target.Port != 0 {
			return true
		}
	}
	return false
}

// UnsupportedError 是"本档不做这一档"的**响亮**错误（正文写清形态与理由）。
type UnsupportedError struct {
	// Form 部署形态（`profile.DeployMethod`）。
	Form string
	// Why 为什么本档不做（用户看得懂的一句话）。
	Why string
}

func (e *UnsupportedError) Error() string {
	return "确定性执行档（executor=direct）不支持这个项目：" + e.Why +
		"（形态：" + e.Form + "）。用 executor=agent（默认）或先跑 deployfix diagnose 定位"
}

// ── 事实 ────────────────────────────────────────────────────────────────────

// StepResult 是**一步**的事实（退出码 + 输出尾部；本层不解释、不归类）。
type StepResult struct {
	// Index 第几步（从 0 起）。
	Index int
	// Step 那一步（命令 / cwd / 说明）。
	Step intake.ExecStep
	// ExitCode 退出码（**只对前台步骤有意义**；后台步骤恒 0，成败由验证判定）。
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

// OK 报告这一步是不是**干净地**跑完了（原语没报错且前台退出码为 0）。
func (r StepResult) OK() bool { return r.Err == nil && r.ExitCode == 0 }

// Facts 是整条执行路上"发生过什么"的**事实清单**（失败时调用方只许照抄，不许解释）。
type Facts struct {
	// Results 逐条事实（保序；跑到哪算到哪 —— 失败即停，后面的不出现）。
	Results []StepResult
	// FailedAt 第一个失败步骤的下标（-1 = 全部成功）。
	FailedAt int
}

// Failed 报告这一趟是不是失败了。
func (f Facts) Failed() bool { return f.FailedAt >= 0 }

// Failure 返回第一个失败步骤的事实（没有失败 ⇒ 零值 + false）。
func (f Facts) Failure() (StepResult, bool) {
	if !f.Failed() || f.FailedAt >= len(f.Results) {
		return StepResult{}, false
	}
	return f.Results[f.FailedAt], true
}

// FailureLines 把失败折成**只报事实**的几行（退出码 + 输出尾部 + 指向 diagnose）。
//
// 这是本档的"不做排障"边界：不猜原因、不建议改什么（那是 `diagnose` / Agent 档的事）。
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
