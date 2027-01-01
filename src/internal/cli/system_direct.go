package cli

import (
	"strings"

	"deployfix/src/internal/deployed"
	"deployfix/src/internal/directexec"
	"deployfix/src/internal/intake"
	"deployfix/src/internal/registry"
	"deployfix/src/internal/ui"
)

// systemDirect 装配确定性执行档的钩子（只在 `executor=direct` 时被调到）。
func systemDirect(depsOut *Deps, ctx systemFacts) {
	depsOut.DirectRun = func(opts DirectRunOptions) int {
		return runDirect(*depsOut, ctx, opts)
	}
}

func runDirect(deps Deps, ctx systemFacts, opts DirectRunOptions) int {
	for _, line := range directHeaderLines(opts) {
		writeConsole(deps, line+"\n")
	}
	if opts.Profile == nil {
		writeConsole(deps, "✗ 确定性执行档：没有项目画像（接入阶段就没拿到东西）\n")
		return ExitBusiness
	}

	intakeDeps := intake.System(intake.SystemOptions{
		Config:  opts.Config,
		GateEnv: ctx.Environ,
	})
	plan, err := directexec.Plan(opts.Profile, directexec.Options{
		Port: opts.Port, Intake: intakeDeps,
	})
	if err != nil {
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
