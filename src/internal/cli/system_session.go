package cli

import (
	"path/filepath"
	"strings"
	"time"

	"deployfix/src/internal/agent"
	"deployfix/src/internal/hostpath"
	"deployfix/src/internal/intake"
	"deployfix/src/internal/pyjson"
	reg "deployfix/src/internal/registry"
	"deployfix/src/internal/release"
	"deployfix/src/internal/reuse"
	"deployfix/src/internal/sandbox"
	"deployfix/src/internal/store"
	"deployfix/src/internal/ui"
	"deployfix/src/internal/web"
)

// systemSession 装配会话三命令的 6 条钩子。
func systemSession(depsOut *Deps, ctx systemFacts) {
	sessionDeps := agent.SessionSystem(agent.SessionOptions{GateEnv: ctx.Environ})
	snapshotDeps := sandbox.SnapshotSystem(sandbox.SystemOptions{GateEnv: ctx.Environ})
	userHome := release.HomeDir()

	depsOut.AgentSessionStart = func(resumeID string) (agent.SessionBoot, error) {
		return agent.StartSession(sessionDeps, ctx.Home, resumeID)
	}
	depsOut.AgentSessionRun = func(opts AgentSessionRunOptions) int {
		return runLocalSession(depsOut, ctx, sessionDeps, opts)
	}

	// 部署要求（`up` 那一条路的三个原语）。
	stat := statFuncOf(snapshotDeps)
	depsOut.DeployOptionsNormalize = func(raw *pyjson.Object) (*pyjson.Object, error) {
		return web.NormalizeOptions(raw, ctx.BaseDir, userHome, stat)
	}
	depsOut.DeployOptionsSuggest = func(location string) *pyjson.Object {
		var source *string
		if location != "" {
			source = &location
		}
		return intakeSystem(ctx).Suggest(source, "", nil)
	}
	depsOut.DeployOptionsPortInUse = func(port int) bool {
		value := port
		return intakeSystem(ctx).ProbePortInUse(&value)
	}
	depsOut.DeployReuse = func(opts *pyjson.Object, location string) string {
		return deployReuse(ctx, snapshotDeps, userHome, opts, location)
	}
}

// statFuncOf 把 `internal/sandbox` 的只读 FS 折成 `web.StatFunc`（`path.exists()` + `path.is_dir()`）。
func statFuncOf(deps sandbox.SnapshotDeps) web.StatFunc {
	return func(path string) (bool, bool) {
		if !deps.FS.Exists(path) {
			return false, false
		}
		return true, !deps.FS.IsFile(path)
	}
}

func runLocalSession(depsOut *Deps, ctx systemFacts, sessionDeps agent.SessionDeps,
	opts AgentSessionRunOptions) int {
	host := NewHostConsole(*depsOut)
	uiDeps := ui.System(ui.SystemOptions{Stdout: ctx.Stdout})
	console := ui.MakeConsole(uiDeps, host)
	renderers := ui.MakeRenderers(console)

	session, err := web.NewLocalSession(web.LocalSessionOptions{
		System: web.SystemOptions{
			Version:    ctx.Version,
			Home:       ctx.Home,
			ConfigFile: ctx.ConfigFile,
			GateEnv:    ctx.Environ,
		},
		SessionID:     opts.Boot.ID,
		Location:      opts.Location,
		Mission:       opts.Mission,
		DeployMode:    opts.DeployMode,
		DeployOptions: opts.DeployOptions,
		ResumeOf:      opts.ResumeOf,
		Policy:        sessionPolicy(console, sessionAsk(*depsOut), opts),
		OnEvent: web.RenderersConsumer(renderers, func(renderErr error) {
			writeText(depsOut.Stderr, "事件渲染失败："+renderErr.Error()+"\n")
		}),
	})
	if err != nil {
		writeConsole(*depsOut, err.Error()+"\n")
		finalizeLocalSession(ctx, sessionDeps)
		return ExitBusiness
	}

	result := session.RunToCompletion()
	code := ExitOK
	if report := session.Report(); report != nil {
		if renderErr := ui.RenderReport(console, *report); renderErr != nil {
			writeText(depsOut.Stderr, renderErr.Error()+"\n")
		}
	} else {
		code = ExitBusiness
		for _, line := range sessionFailureLines(opts.Boot.ID, result) {
			writeConsole(*depsOut, line+"\n")
		}
	}
	finalizeLocalSession(ctx, sessionDeps)
	return code
}

func finalizeLocalSession(ctx systemFacts, sessionDeps agent.SessionDeps) {
	db, err := store.Open(filepath.Join(ctx.Home, "sessions.db"))
	if err != nil {
		return
	}
	defer func() { _ = db.Close() }()
	sessionDeps.PruneSessions(db, agent.SessionsDirOf(ctx.Home),
		agent.PruneKeep, agent.PruneMaxAgeDays, time.Now().UTC())
}

func sessionFailureLines(sessionID string, result *pyjson.Object) []string {
	state := pyStr(rowGet(result, "state"))
	summary := pyStr(rowGet(result, "summary"))
	if state == "BLOCKED" {
		return []string{summary}
	}
	return []string{
		"内部错误（会话 " + sessionID + " 已记录）: " + summary,
		"可运行 deployfix resume " + sessionID + " 续诊，或 report 查看已执行审计。",
	}
}

func sessionPolicy(console *ui.SafeConsole, ask ui.AskFunc,
	opts AgentSessionRunOptions) web.LocalPolicy {
	return web.TerminalPolicy(web.TerminalPolicyOptions{
		Console: console,
		Ask:     ask,
		Auto:    opts.Yes,
	})
}

func sessionAsk(deps Deps) ui.AskFunc {
	return func(prompt string, choices []string, def string) (string, error) {
		if deps.SetupPrompt == nil {
			return "", ui.ErrEOF
		}
		text := prompt
		if len(choices) > 0 {
			text += "（" + strings.Join(choices, "/") + "）"
		}
		if def != "" {
			text += "[" + def + "]"
		}
		answer := strings.TrimSpace(deps.SetupPrompt(text, deps.Stdout))
		if answer == "" {
			return "", ui.ErrEOF
		}
		return answer, nil
	}
}

func deployReuse(ctx systemFacts, snapshotDeps sandbox.SnapshotDeps, userHome string,
	opts *pyjson.Object, location string) (summary string) {
	defer func() {
		if recover() != nil {
			summary = ""
		}
	}()
	target := ""
	if value, present := opts.Get("deploy_dir"); present {
		target = pyStr(value)
	}
	if target == "" && location != "" && !intake.IsURLSource(&location) {
		target = location
	}
	if target == "" {
		return ""
	}
	base := hostpath.ExpandUser(target, userHome)
	if !snapshotDeps.FS.Exists(base) || snapshotDeps.FS.IsFile(base) {
		return ""
	}
	var row *reg.Item
	rows, _ := reg.Deployed.Load(ctx.Home)
	for _, candidate := range rows {
		root := candidate.Str("root")
		if root == "" {
			continue
		}
		if hostpath.ExpandUser(root, userHome) == base {
			row = candidate
			break
		}
	}
	reuser := reuse.System(reuse.SystemOptions{GateEnv: ctx.Environ})
	report := reuser.Inspect(&base, reuse.InspectOptions{Row: web.AskReuseRow(row),
		Source: location})
	if report == nil || !reuse.WorthReporting(report) {
		return ""
	}
	opts.Set("reuse", report)
	if truthy(rowGet(report, "reuse")) {
		return pyStr(rowGet(report, "summary"))
	}
	return ""
}
