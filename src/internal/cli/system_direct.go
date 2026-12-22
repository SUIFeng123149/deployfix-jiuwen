package cli

import (
	"strings"

	"deployfix/src/internal/deployed"
	"deployfix/src/internal/directexec"
	"deployfix/src/internal/intake"
	"deployfix/src/internal/registry"
	"deployfix/src/internal/ui"
)

// ── M6 · N5：确定性执行档的**生产装配**（`Deps.DirectRun` 那一格）──────────────────
//
// 口径与其余 `system<组>` 一致：机器事实从 `systemFacts` 进，本函数只把已经迁完、闸门已经
// 在原语上的包接上。`internal/cli` **不新增任何原语**（`TestLayerOwnsNoPrimitive` 钉着）：
// 五格注入全部来自 `internal/directexec.System`，这里只补"审批 / 输出 / 验证 / 登记"四样本
// 已经在本层出现过的装配（与 `sessionPolicy` 对 `web.TerminalPolicy` 的关系同形）。

// systemDirect 装配确定性执行档的钩子（只在 `executor=direct` 时被调到）。
func systemDirect(depsOut *Deps, ctx systemFacts) {
	depsOut.DirectRun = func(opts DirectRunOptions) int {
		return runDirect(*depsOut, ctx, opts)
	}
}

// runDirect 是 `Deps.DirectRun` 的生产实现。
//
// 顺序（**判据层在 `internal/directexec`，本函数只喂原语**）：
//
//	① 出计划（这一步就会拒掉不支持的形态 —— **动任何机器之前**）
//	② 逐步执行（失败即停）
//	③ 收尾验证（`check --init` + 执行）
//	④ 登记（`deployed.Register`）
func runDirect(deps Deps, ctx systemFacts, opts DirectRunOptions) int {
	for _, line := range directHeaderLines(opts) {
		writeConsole(deps, line+"\n")
	}
	if opts.Profile == nil {
		writeConsole(deps, "✗ 确定性执行档：没有项目画像（接入阶段就没拿到东西）\n")
		return ExitBusiness
	}

	// intake 装配：与 `deps up` / `selfcheck` 同一个 `intakeSystem` 的形状（**不另造**第二个
	// "项目接入"口径）。配置用出发时那一份（`opts.Config`）：确定性档不重读配置。
	intakeDeps := intake.System(intake.SystemOptions{
		Config:  opts.Config,
		GateEnv: ctx.Environ,
	})
	plan, err := directexec.Plan(opts.Profile, directexec.Options{
		Port: opts.Port, Intake: intakeDeps,
	})
	if err != nil {
		// 计划期失败 = **一步都没跑**。原样转述理由（那是"事实 + 该往哪走"，不是猜测）。
		for _, line := range splitReportLines(err.Error()) {
			writeConsole(deps, "✗ "+line+"\n")
		}
		return ExitBusiness
	}

	execDeps := directexec.System(directexec.SystemOptions{
		Home:     ctx.Home,
		Approve:  directApprover(deps, ctx, opts.Yes),
		Report:   func(line string) { writeConsole(deps, line+"\n") },
		CheckRun: deps.CheckRun,
		Register: func(options deployed.RegisterOptions) (*registry.Item, error) {
			return deployed.Register(deployed.RegisterSystem(ctx.Home), options)
		},
	})
	return directOutcomeCode(deps, directexec.Run(execDeps, plan))
}

// directApprover 把 `--yes` / 交互折成 `directexec.Approver`（**与 `sessionPolicy` 同一档**）。
//
// `--yes` ⇒ `ui.YesApprover`（**T3 仍然拒绝**：`up --yes` 在 Agent 路径下也不放行危险操作）；
// 否则 ⇒ `ui.InteractiveApprover`（问答通道 = `sessionAsk`，EOF 折成拒绝 = fail-closed）。
//
// 本函数**先过策略层**（`directexec.Approved` 调 `sandbox.DecideApproval`），只有 `user` 那一档
// 才把请求交出去问 —— 与 `internal/tools` 的 `exec_command` 顺序一致。
func directApprover(deps Deps, ctx systemFacts, yes bool) directexec.Approver {
	host := NewHostConsole(deps)
	uiDeps := ui.System(ui.SystemOptions{Stdout: ctx.Stdout})
	console := ui.MakeConsole(uiDeps, host)
	var ask ui.Approver
	if yes {
		ask = ui.YesApprover(console)
	} else {
		ask = ui.InteractiveApprover(uiDeps, console, sessionAsk(deps))
	}
	approvalCfg := approvalTableOf(deps)
	return func(request directexec.ApprovalRequest) (bool, error) {
		return directexec.Approved(request.Analysis, approvalCfg, func(
			converted directexec.ApprovalRequest) (bool, error) {
			return ask(converted.ToTools())
		}, request)
	}
}

// approvalTableOf 取 `[approval]` 段（与 `internal/tools` 的 `approvalConfig` 同一份口径）。
//
// 确定性档不另读一份配置：审批档位来自**同一次 load_config** 的结果（`deps.LoadConfig`），
// 与 Agent 路径用的是同一张表。
func approvalTableOf(deps Deps) map[string]any {
	if deps.LoadConfig == nil {
		return map[string]any{}
	}
	table, err := deps.LoadConfig()
	if err != nil || table == nil {
		return map[string]any{}
	}
	section, ok := table["approval"].(map[string]any)
	if !ok {
		return map[string]any{}
	}
	return section
}

// directOutcomeCode 把执行事实折成退出码。
//
// 口径与 `postDeployCheck` 一致（**灰不是红**）：验证没跑起来 ⇒ 不改退出码；验证跑了且不通过
// ⇒ 1；登记没写成 ⇒ 不改退出码（服务是好的，只是这次没留下记录）。
func directOutcomeCode(deps Deps, outcome directexec.Outcome) int {
	if outcome.PlanErr != nil {
		writeConsole(deps, "✗ "+outcome.PlanErr.Error()+"\n")
		return ExitBusiness
	}
	if outcome.Facts.Failed() {
		return ExitBusiness
	}
	if outcome.VerifyErr != nil || !outcome.Verified {
		if outcome.VerifyErr != nil {
			return ExitOK
		}
		return ExitBusiness
	}
	return ExitOK
}

// directHeaderLines 是确定性档开跑前那几句（用户得知道"这一次不走模型"）。
//
// 措辞刻意与 Agent 路径那句（`开始部署（Agent 循环）：…`）**不同**：两条路的差别就是
// "用不用模型"，用户必须一眼看得出自己在哪条路上。
func directHeaderLines(opts DirectRunOptions) []string {
	lines := []string{
		"开始部署（确定性执行档，不调用模型、不消耗 token）：形态 = " +
			opts.Profile.DeployMethod +
			"（本档只支持 compose / local / script），目标 = 按步骤部署并验证",
	}
	if opts.Source != "" {
		lines = append(lines, "执行器来源："+opts.Source)
	}
	return lines
}

// splitReportLines 把一段多行错误折成逐行（排版用；不改写正文）。
func splitReportLines(text string) []string {
	out := []string{}
	for _, line := range strings.Split(strings.TrimRight(text, "\n"), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		out = append(out, line)
	}
	return out
}
