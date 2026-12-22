package cli

import (
	"deployfix/src/internal/directexec"
	"deployfix/src/internal/models"
	"deployfix/src/internal/pyjson"
)

// ── M6 · N5：`[deploy].executor = "direct"` 的连接点（**只加一个分支**）─────────────
//
// 卡（docs/dev/deploy-coverage-plan.md §4.7）点名了三条硬约束，本文件逐条对应：
//
//	① **不能加命令行开关**（命令树是冻结契约：根 32 subs / 214 参数 / command_tree.json）
//	   ⇒ 执行器只能来自配置档 + 环境变量：解析在 `internal/config.DeployExecutor`
//	   （唯一一份判据），`internal/directexec` 只转发，本层只消费结论；
//	② **与 Agent 路径同一套判据** ⇒ 起服务的 argv 来自 `intake.DeriveExecSteps`（与 verify /
//	   deployed 共用 `compose.Invocation`）、收尾验证复用 `checker.RunCommand`（`postDeployCheck`
//	   用的同一个函数）、登记走 `deployed.Register`（web 回填用的同一个）；
//	③ **默认路径逐字节不变** ⇒ 分支只在 `executor == direct` 时进；否则 `runDiagnose` 原样照跑
//	   （金标 `agent` 域一个字节都不动）。
//
// # 连接点选在 `runDiagnose` 的哪一步、为什么
//
// 选在 **⑩ 自检闸门之后、⑪ 起会话之前**：前置五段（加载配置 / 部署方式归一 / 部署要求确认 /
// 项目接入 / 形态冲突 + 画像表 + 再读配置 + 自检闸门）**两条路完全共用** —— 那正是卡上
// "预检 → 起服务 → 验证 → 登记"里"预检"的那一段，也是"同一套判据"最容易分叉的地方。
// 放在这里，确定性档**一个前置都不重写**。
//
// ⑪ 起会话与 ⑮ `AgentSessionRun` 是"Agent 循环"那一段，正是本档要**绕过**的东西（不建会话
// 目录、不调模型、不花 token）。
//
// # 两处如实登记（不是顺手省掉）
//
//  1. ⑫（local 依赖编排）与 ⑬（部署预检表）在 ⑩ 之后，本档在这里返回 ⇒ **不走**。依赖编排是
//     `deps up` 那条命令的动作，确定性档不代跑（多跑一遍就可能起两套容器）；预检表那几行的
//     事实（形态 / 栈 / docker / 运行时）在 ⑦ 的画像表里已经打过了。
//  2. ⑯（收尾体检 `postDeployCheck`）**也不走** —— 确定性档的验证**就是** `check --init` +
//     执行那一段（见 `internal/directexec.System` 的 `Verify`），再调一次等于把同一份清单
//     连跑两遍。判据没有少：那是同一个 `checker.RunCommand`。

// directExecution 是"这一趟要不要走确定性档"的**唯一判据**。
//
// 只认 `mission == "bringup"`（`up`）：`diagnose` / `resume` 是**排障**语义，而确定性档做的是
// "按步骤部署"。把排障也折进来，等于给 `diagnose` 一条"跑一遍部署脚本"的意外语义 ——
// 卡上写的是 `up` 的确定性路径。条件不满足时一律返回 (false, "", nil) = 走原路。
func directExecution(appConfig map[string]any, mission string,
	getenv func(string) string) (bool, string, error) {
	if mission != "bringup" {
		return false, "", nil
	}
	return directexec.UseDirect(appConfig, getenv)
}

// DirectRunOptions 是交给 `Deps.DirectRun` 的那一份输入（**纯值** —— 本层不持有机器原语，
// 与 `AgentSessionRunOptions` 同一条纪律）。
type DirectRunOptions struct {
	// Profile 项目画像（`prepare_project` 的那一份，与 Agent 路径**同一个**）。
	Profile *models.ProjectProfile
	// Port 用户 `--port` 给的端口（0 = 没给）。
	Port int
	// Yes `--yes`（审批走 `ui.YesApprover`：**T3 仍然不放行**）。
	Yes bool
	// Config 本次的整份配置（intake 装配与验证都要它）。
	Config map[string]any
	// Source 执行器来源（`config.DeployExecutor` 给的那一句；打给用户看，不是契约）。
	Source string
}

// runDirectExecution 是确定性档的命令体（**只编排，不拼命令**）。
//
// 退出码口径与 `postDeployCheck` 一致：
//
//	成功（起服务 + 验证 + 登记都过）→ 0
//	任何一段没成                    → 1（失败**只报事实**，不排障）
func runDirectExecution(deps Deps, cfg DirectRunOptions) int {
	if deps.DirectRun == nil {
		// 装配缺这一格 = 装配错误：**响亮**（绝不静默回落 agent 路径 —— 那会让用户以为
		// "无 LLM 档"生效了，而其实在花钱调模型）。
		writeConsole(deps, "确定性执行档（executor=direct）没装配好：缺 DirectRun 钩子。"+
			"请把 [deploy].executor 改回 agent（默认），或重新安装产品\n")
		return ExitBusiness
	}
	return deps.DirectRun(cfg)
}

// selfcheckSkipLLM 回答"自检要不要跳过「LLM 就绪」那一段"。
//
// 只在确定性档为真：那条路上一个 token 都不花，"缺 LLM"是**已知前提**而不是缺口
// （见 `selfcheck.Options.SkipLLM`）。默认档（agent）恒 false ⇒ 那一段照跑照判。
func selfcheckSkipLLM(useDirect bool) bool { return useDirect }

// deployPort 从部署要求里取端口（`dopt.normalize` 之后的那个值；没有 ⇒ 0）。
//
// 与 `deployOptionsFlow` 里读端口的方式是**同一对判据**（`objectGet` + `intNumber`）：
// 不新造一套"端口怎么读"的口径。
func deployPort(options *pyjson.Object) int {
	if value, present := objectGet(options, "port"); present && value != nil {
		return intNumber(value)
	}
	return 0
}
