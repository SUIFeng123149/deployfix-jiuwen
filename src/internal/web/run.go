package web

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"deployfix/src/internal/agent"
	"deployfix/src/internal/deps"
	"deployfix/src/internal/envfingerprint"
	"deployfix/src/internal/events"
	"deployfix/src/internal/hostpath"
	"deployfix/src/internal/intake"
	"deployfix/src/internal/jiuwenbridge"
	"deployfix/src/internal/models"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/rollback"
	"deployfix/src/internal/selfcheck"
	"deployfix/src/internal/sessionstate"
	"deployfix/src/internal/stackid"
	"deployfix/src/internal/store"
	"deployfix/src/internal/tools"
)

// SessionRunnerOptions 是生产 Runner 的装配输入（每一条会话共用一份）。
type SessionRunnerOptions struct {
	// Home 数据目录（`cfg.APP_DIR`）：会话目录与 `sessions.db` 都在它下面。
	Home       string
	Config     map[string]any
	LoadConfig func() map[string]any
	GateEnv    func(string) string
	// Intake `internal/intake` 的生产装配（`PrepareProject` / `FactsOf` / `AccessPoints`）。
	Intake intake.Deps
	// Selfcheck `internal/selfcheck` 的生产装配（自检闸门那条路）。
	Selfcheck selfcheck.Deps
	// Deps `internal/deps` 的生产装配（local 形态的依赖编排；`deploy_method != "local"` 不用）。
	Deps deps.Deps
	// CollectEnv `collect_env()`（`env` 事实）。
	CollectEnv   func() *envfingerprint.Fingerprint
	AgentDepsFor func(session *LiveSession, sessionDir string) agent.Deps
	// NewSessionID 会话 id（`s{10 hex}`）。
	NewSessionID func() string
	WriteFile    func(path string, text string) error
	Backfill     BackfillDeps

	ScopeAttach func(sessionID string, selected []string,
		units []*pyjson.Object, projectRoot string) []*pyjson.Object
	BackfillEnabled bool

	AutoStartJiuwen func(runID, project, mission, deployMethod, goal string,
		approval jiuwenbridge.AuthorizeSession) (jiuwenbridge.Status, error)
	// AutoStartJiuwenWithRoot also carries the approved source URL and expected
	// clone root. The URL is data owned by IntakeScout, not guessed from prose.
	AutoStartJiuwenWithRoot func(runID, project, expectedRoot, mission,
		deployMethod, sourceURL, goal string,
		approval jiuwenbridge.AuthorizeSession) (jiuwenbridge.Status, error)
	WaitJiuwen func(ctx context.Context, runID string) jiuwenbridge.Status
	// CancelJiuwen stops the active four-Agent run when the user cancels the
	// owning deployment session.
	CancelJiuwen func(runID string) bool
	// JiuwenSession is the owning LiveSession's tool/approval surface. The
	// bridge uses only its already-gated RequestApproval callback.
	JiuwenSession    func(session *LiveSession) jiuwenbridge.AuthorizeSession
	JiuwenSessionDir func(sessionID, sessionDir string) string
}

func (o SessionRunnerOptions) CurrentConfig() map[string]any {
	if o.LoadConfig != nil {
		if config := o.LoadConfig(); config != nil {
			return config
		}
	}
	if o.Config == nil {
		return map[string]any{}
	}
	return o.Config
}

// RunSession 是 `SessionWorker._run` 的 Go 版（`Runner`）。
func RunSession(opts SessionRunnerOptions) Runner {
	return func(session *LiveSession) *pyjson.Object {
		local := opts
		local.Config = opts.CurrentConfig()
		sessionDir := hostpath.Concat(hostpath.Concat(local.Home, "sessions"), session.ID)
		ctx, result := runSessionSafely(local, session, sessionDir)
		persistTerminalState(local.Home, session.ID, result)
		recordHealthBaseline(local.Home, session.ID, func(targets []rollback.Target) map[int]string {
			return rollback.Reachability(targets, nil)
		})
		if ctx != nil && local.WriteFile != nil {
			parts := make([]string, 0, len(ctx.BgPids))
			for _, pid := range ctx.BgPids {
				parts = append(parts, itoa(pid))
			}
			_ = local.WriteFile(hostpath.Concat(sessionDir, "bg_pids.json"),
				`{"pids": [`+joinStrings(parts, ", ")+`]}`)
			session.publishAccessPointsSidecar(sessionDir, local.WriteFile)
			session.publishMiddlewareSidecar(sessionDir, local.WriteFile)
		}
		return result
	}
}

func runSessionSafely(opts SessionRunnerOptions, session *LiveSession,
	sessionDir string) (ctx *tools.ToolContext, result *pyjson.Object) {
	defer func() {
		if recovered := recover(); recovered != nil {
			ctx = nil
			result = pyjson.NewObjectFrom(
				pyjson.F("state", "ERROR"),
				pyjson.F("summary", "内部错误终止: "+tools.PyExcString(recovered)),
			)
			// 事件面上也留一句：否则前端只看到会话"突然结束"，时间线上没有任何解释。
			session.Push("state_warning", pyjson.NewObjectFrom(pyjson.F("message",
				"会话内部错误（已隔离，不影响其它会话）: "+tools.PyExcString(recovered))))
		}
	}()
	return runSessionInner(opts, session, sessionDir)
}

func askUserHandler(session *LiveSession) func(string, []string) (string, bool) {
	if session == nil || session.usesLocalPolicy() {
		return nil
	}
	return session.AskUser
}

func sessionDirPath(dir string) (string, error) {
	if dir == "" {
		return "", errors.New("web: 空会话目录")
	}
	return hostpath.Concat(dir, "bg_pids.json"), nil
} // runSessionInner 是 `_run` 的 try 主体（返回工具上下文供 finally 用）。
func runSessionInner(opts SessionRunnerOptions, session *LiveSession,
	sessionDir string) (*tools.ToolContext, *pyjson.Object) {
	db, err := store.Open(hostpath.Concat(opts.Home, "sessions.db"))
	if err != nil {
		return nil, errorResult(err)
	}
	defer func() { _ = db.Close() }()

	destDir := ""
	expectedRoot := ""
	expectedGitURL := ""
	goal := ""
	if session.DeployOptions != nil {
		if value, present := session.DeployOptions.Get("deploy_dir"); present {
			if text, ok := value.(string); ok && text != "" {
				destDir = text
			}
		}
		if value, present := session.DeployOptions.Get("goal"); present {
			if text, ok := value.(string); ok {
				goal = strings.TrimSpace(text)
			}
		}
	}
	if destDir != "" {
		expectedRoot = destDir
	}
	if expectedRoot != "" {
		session.SetSourceRoot(expectedRoot)
	}
	if expectedRoot == "" {
		if normalized := intake.NormalizeLocation(session.Location); normalized != nil &&
			!intake.LooksLikeGitURL(*normalized) {
			expectedRoot = *normalized
		}
	}
	locationValue := session.Location
	if intake.IsRemote(&locationValue) && expectedRoot == "" {
		if fallback := defaultRemoteDeployDir(locationValue); fallback != "" {
			expectedRoot = fallback
		}
	}
	if intake.IsRemote(&locationValue) && expectedRoot != "" {
		if normalized := intake.NormalizeLocation(session.Location); normalized != nil {
			expectedGitURL = *normalized
			if err := opts.Intake.FS.MkdirAll(expectedRoot); err != nil {
				return nil, errorResult(err)
			}
		}
	}
	profile, err := opts.Intake.BuildProfile(expectedRoot, nil, []string{
		intake.WarnEmptyUnknown,
	})
	if err != nil {
		return nil, errorResult(err)
	}
	recordStarted(db, session, profile)
	if session.Cancelled() {
		recordCancelled(db, session, profile)
		return nil, cancelledResult()
	}
	if opts.CollectEnv == nil {
		return nil, errorResult(errors.New("web: CollectEnv 未装配"))
	}
	facts := opts.CollectEnv()
	if session.Cancelled() {
		recordCancelled(db, session, profile)
		return nil, cancelledResult()
	}

	ctx := tools.NewToolContext(*profile, envModels(facts), sessionDir)
	session.seedAccessPoints(profile, sessionDir, opts.WriteFile)
	session.seedBackendTargets(profile.Root, opts.Intake)
	session.seedMiddlewareRoot(profile.Root)
	session.SetProjectRoot(profile.Root, ctx.RootSet)
	ctx.Config = opts.Config
	ctx.Events = logLineSink{bus: session.Bus}
	if opts.Intake.DetectFS != nil {
		ctx.RecheckDeployMethod = func(root string) string {
			method, _, _ := opts.Intake.DetectDeployMethodDeep(root)
			return method
		}
	}
	ctx.IO = tools.NewRunIO(sessionDir, 0)
	approval := session.approvalHandler()
	budget := session.budgetHandler()
	lateBudget := session.lateBudgetHandler()
	ctx.RequestApproval = approval
	ctx.RequestBudget = func(info map[string]any) string {
		return budget(mapToObject(info))
	}
	ctx.TakeBudgetChoice = lateBudget
	ctx.CancelEvent = session.isCancelled
	ctx.Store = auditStoreAdapter{db: db}
	ctx.SessionID = session.ID
	ctx.Mission = session.Mission
	ctx.DeployOptions = objectToMap(session.DeployOptions)
	ctx.DeployMode = session.DeployMode
	ctx.ResumeInfo = resumeInfo(session.ResumeOf)

	if profile.DeployMethod == "local" {
		items, err := deps.DetectDependencies(opts.Deps, profile.Root, profile.Stack, profile.DeployMethod)
		if err == nil {
			if ready, err := deps.EnsureDeps(opts.Deps, items, profile.Root); err == nil {
				ctx.DepsReady = ready
			}
		}
	}
	if session.Cancelled() {
		recordCancelled(db, session, profile)
		return nil, cancelledResult()
	}

	session.Push("project_ready", projectReadyPayload(session, profile, ctx, facts))
	// 项目真正接入后默认启动四 Agent。这里在 Go 侧触发，不依赖浏览器是否还开着；
	// bridge 自己会拒绝重复启动，失败则如实进入会话时间线，不阻塞主部署流程。
	if opts.AutoStartJiuwen != nil || opts.AutoStartJiuwenWithRoot != nil {
		var approval jiuwenbridge.AuthorizeSession
		if opts.JiuwenSession != nil {
			approval = opts.JiuwenSession(session)
		}
		var started jiuwenbridge.Status
		var startErr error
		if opts.AutoStartJiuwenWithRoot != nil {
			started, startErr = opts.AutoStartJiuwenWithRoot(
				session.ID, profile.Root, expectedRoot, session.Mission,
				profile.DeployMethod, expectedGitURL, goal, approval)
		} else {
			started, startErr = opts.AutoStartJiuwen(
				session.ID, profile.Root, session.Mission,
				profile.DeployMethod, goal, approval)
		}
		if startErr != nil {
			session.Push("state_warning", pyjson.NewObjectFrom(
				pyjson.F("message",
					"openJiuwen 四 Agent 自动启动失败："+startErr.Error())))
		} else if started.Status == jiuwenbridge.StatusRunning && opts.WaitJiuwen != nil {
			runID := strings.TrimSpace(started.RunID)
			if runID == "" {
				runID = session.ID
			}
			return ctx, runJiuwenSession(opts, db, session, sessionDir,
				profile, expectedRoot, runID)
		}
	}

	evidence := stackEvidence(opts, profile)

	if session.Mission == "bringup" {
		section, _ := opts.Config["selfcheck"].(map[string]any)
		if pyTruthyDefault(section["enabled"], true) {
			if session.Cancelled() {
				recordCancelled(db, session, profile)
				return nil, cancelledResult()
			}
			payload, err := SelfcheckPayload(opts.Selfcheck, SelfcheckInputs{
				Env:        envFacts(facts),
				Config:     opts.Config,
				Profile:    profile,
				AutoFix:    pyTruthyDefault(section["auto_fix"], true),
				DeployMode: session.DeployMode,
				ReadMeta:   opts.Intake.ReadMeta,
				ComposeFacts: func(path string) ([]int, []string) {
					return selfcheck.ComposeFacts(opts.Selfcheck, path)
				},
			})
			if err != nil {
				return ctx, errorResult(err)
			}
			session.Push("selfcheck_report", payload)
			if blocked, _ := payload.Get("blocked"); pyTruthy(blocked) &&
				pyTruthyDefault(section["block_on_error"], true) {
				manual, _ := payload.Get("manual")
				summary := "部署前自检未通过（存在需人工处理的阻断项）：" +
					joinTitles(manual)
				result := pyjson.NewObjectFrom(
					pyjson.F("state", "BLOCKED"),
					pyjson.F("summary", summary),
					pyjson.F("iterations", 0),
					pyjson.F("tool_calls", 0),
					pyjson.F("project", intake.FactsOf(profile)),
					pyjson.F("stack_evidence", evidence.Object()),
				)
				if points, present := accessPointsField(session); present {
					result.Set("access_points", points)
				}
				recordBlocked(db, session.ID, profile, payload, summary)
				return ctx, result
			}
		}
	}
	if intake.IsRemote(&locationValue) && expectedRoot != "" {
		if refreshed, refreshErr := opts.Intake.PrepareProject(
			expectedRoot, nil); refreshErr == nil {
			profile = refreshed
		} else {
			session.Push("state_warning", pyjson.NewObjectFrom(
				pyjson.F("message",
					"IntakeScout 未把源码接入目标目录："+refreshErr.Error())))
			return ctx, errorResult(refreshErr)
		}
	}

	if opts.AgentDepsFor == nil {
		return ctx, errorResult(errors.New("web: AgentDepsFor 未装配"))
	}
	agentDeps := opts.AgentDepsFor(session, sessionDir)
	stream := true
	siblingItems := opts.Intake.SiblingRepos(profile.Root)
	siblings := make([]any, 0, len(siblingItems))
	for _, item := range siblingItems {
		siblings = append(siblings, item)
	}
	scopeRoot := profile.Root
	session.SetScopeProbe(func() []*pyjson.Object {
		return opts.Intake.SiblingRepos(scopeRoot)
	})
	if opts.ScopeAttach != nil {
		attach := opts.ScopeAttach
		session.SetScopeAttach(func(selected []string, units []*pyjson.Object) []*pyjson.Object {
			return attach(session.ID, selected, units, scopeRoot)
		})
	}
	requiredServices := CollectRequiredServices(profile.Root, opts.Intake, opts.Deps)
	agentCtx := &agent.Context{
		ToolContext:      ctx,
		Project:          *profile,
		EnvDict:          agent.EnvDictOf(envModels(facts)),
		Config:           opts.Config,
		Events:           busEmit(session.Bus),
		SessionDir:       sessionDir,
		Mission:          session.Mission,
		DeployOptions:    session.DeployOptions,
		DeployMode:       session.DeployMode,
		DepsReady:        ctx.DepsReady,
		ResumeInfo:       ctx.ResumeInfo,
		SessionID:        session.ID,
		ToolOutputChars:  ctx.ToolOutputChars,
		RequestApproval:  approval,
		RequestBudget:    budget,
		TakeBudgetChoice: lateBudget,
		AskUser:          askUserHandler(session),
		Cancelled:        session.isCancelled,
		IO:               ctx.IO,
		Components:       componentList(session),
		SiblingRepos:     siblings,
		RequiredServices: requiredServices,
		ExtraMessages:    session.TakeUserMessages,
	}
	watcher := StartScopeWatcher(session, func() []*pyjson.Object {
		return opts.Intake.SiblingRepos(scopeRoot)
	}, func() []*pyjson.Object {
		if !requiredServicesLanded(opts.Intake.DetectFS, scopeRoot) {
			return nil
		}
		return requiredServicesObjects(CollectRequiredServices(scopeRoot, opts.Intake, opts.Deps))
	})
	if watcher != nil {
		watcher.SetRealitySources(profile.Root, opts.Intake.DetectFS)
	}
	session.AttachScopeWatcher(watcher)
	if watcher != nil {
		defer watcher.Stop()
	}
	instance := agent.New(agentDeps, agentCtx, agent.Options{StreamLLM: &stream})

	report, err := instance.Run(session.ID)
	if err != nil {
		return ctx, errorResult(err)
	}
	session.setReport(&report)
	state := string(report.FinalState)
	if session.Cancelled() {
		state = "CANCELLED"
	}
	if watcher != nil {
		watcher.SetBackgroundPids(ctx.BgPids)
	}
	summary := report.Summary
	if watcher != nil {
		watcher.RefreshObserved()
		summary = scopeTerminalSummary(session, watcher, report.Summary)
	}
	recordTerminalSummary(db, session.ID, summary, &report)
	incomplete := terminalIncomplete(&report, summary)
	result := pyjson.NewObjectFrom(
		pyjson.F("state", state),
		pyjson.F("summary", summary),
		pyjson.F("iterations", report.Iterations),
		pyjson.F("tool_calls", len(report.ToolCalls)),
		pyjson.F("project", sessionDoneFacts(&agentCtx.Project)),
		pyjson.F("stack_evidence", evidence.Object()),
	)
	if points, present := accessPointsField(session); present {
		result.Set("access_points", points)
	}
	if len(ctx.BgPids) > 0 {
		result.Set("background_pids", pyjson.AsList(ctx.BgPids))
	}
	if session.Mission == "bringup" && opts.BackfillEnabled {
		backfillSafely(opts.Backfill, BackfillInput{
			Project:      &agentCtx.Project,
			Profile:      profile,
			State:        state,
			Summary:      summary,
			SessionID:    session.ID,
			Location:     session.Location,
			Incomplete:   incomplete,
			Images:       evidence.Images,
			Components:   session.Components(),
			AccessPoints: session.accessPointsOrNil(),
		}, db)
	}
	return ctx, result
}

// observedJiuwenPorts returns only verified service observations. A failure
// row, a control-plane URL, or a non-port observation must never become a
// user-facing access point.
func observedJiuwenPorts(status jiuwenbridge.Status) []int {
	points := observedJiuwenPoints(status)
	ports := make([]int, 0, len(points))
	for _, point := range points {
		ports = append(ports, point.Port)
	}
	return ports
}

func observedJiuwenPoints(status jiuwenbridge.Status) []ObservedPoint {
	points := []ObservedPoint{}
	seen := map[int]bool{}
	for _, row := range status.Observations {
		if !row.OK || row.Port <= 0 || row.Port > 65535 || seen[row.Port] {
			continue
		}
		if row.Tool != "wait_service_ready" && row.Tool != "http_probe" &&
			row.Tool != "verify_probe" {
			continue
		}
		sandboxed := row.Sandboxed || row.ExecutionPlane == "sandbox"
		scheme := ""
		candidate := strings.TrimSpace(row.URL)
		if candidate == "" {
			candidate = strings.TrimSpace(row.PreviewURL)
		}
		if candidate != "" {
			parsed, err := url.Parse(candidate)
			if err != nil {
				continue
			}
			host := strings.ToLower(parsed.Hostname())
			allowedHost := host == "127.0.0.1" || host == "localhost" ||
				host == "0.0.0.0" || host == "::1"
			if sandboxed && strings.HasSuffix(host, ".localhost") {
				allowedHost = true
			}
			if !allowedHost {
				continue
			}
			scheme = strings.ToLower(parsed.Scheme)
			if scheme != "http" && scheme != "https" {
				scheme = ""
			}
		}
		preview := ""
		if sandboxed {
			preview = strings.TrimSpace(row.PreviewURL)
			if preview == "" && strings.HasSuffix(strings.ToLower(strings.TrimSpace(row.URL)), ".localhost") {
				preview = row.URL
			}
		}
		seen[row.Port] = true
		points = append(points, ObservedPoint{Port: row.Port, Scheme: scheme,
			Sandboxed: sandboxed, PreviewURL: preview})
	}
	return points
}

func retainJiuwenObservedPorts(session *LiveSession, status jiuwenbridge.Status) {
	if session == nil || len(status.Observations) == 0 {
		return
	}
	points := observedJiuwenPoints(status)
	if len(points) > 0 {
		session.RetainObservedPoints(points)
		sandboxed := make([]int, 0, len(points))
		for _, point := range points {
			if point.Sandboxed {
				sandboxed = append(sandboxed, point.Port)
			}
		}
		if len(sandboxed) > 0 {
			for _, point := range points {
				if point.PreviewURL != "" {
					if collector := session.portCollector(); collector != nil {
						collector.markSandboxPortsFromPreview(point.PreviewURL)
					}
				}
			}
			session.MarkSandboxPorts(sandboxed)
		}
	}
}

// authoritativeJiuwenStatus verifies the runtime's own structured verdict
// against the actual host observations before it is allowed to become HARVEST.
func authoritativeJiuwenStatus(status jiuwenbridge.Status) bool {
	if !status.WorkflowComplete || status.ProjectVerdict != "healthy" {
		return false
	}
	verification := status.Verification
	if verification == nil {
		if len(status.Observations) == 0 {
			return true
		}
		return len(observedJiuwenPorts(status)) > 0
	}
	health, _ := verification["project_health"].(string)
	if strings.ToLower(strings.TrimSpace(health)) != "healthy" {
		return false
	}
	// A script project without a listening port is valid only when the
	// structured verifier explicitly recorded a passed/executed script.
	if passed, ok := verification["passed"].(bool); ok && !passed {
		return false
	}
	if len(status.Observations) == 0 {
		if passed, _ := verification["passed"].(bool); !passed {
			executed, _ := verification["executed_script"].(bool)
			script, _ := verification["script_evidence"].(map[string]any)
			if !executed && len(script) == 0 {
				return false
			}
		}
	}
	for _, row := range status.Observations {
		if row.OK && row.Port > 0 && row.Port <= 65535 &&
			(row.Tool == "wait_service_ready" || row.Tool == "http_probe" ||
				row.Tool == "verify_probe") {
			return true
		}
	}
	if executed, _ := verification["executed_script"].(bool); executed {
		return true
	}
	script, _ := verification["script_evidence"].(map[string]any)
	return len(script) > 0
}

func runJiuwenSession(opts SessionRunnerOptions, db *store.Store,
	session *LiveSession, sessionDir string,
	profile *models.ProjectProfile, expectedRoot, runID string) *pyjson.Object {
	waitCh := make(chan jiuwenbridge.Status, 1)
	go func() {
		waitCh <- opts.WaitJiuwen(context.Background(), runID)
	}()

	var status jiuwenbridge.Status
	select {
	case <-session.CancelSignal():
		if opts.CancelJiuwen != nil {
			opts.CancelJiuwen(runID)
		}
		recordCancelled(db, session, profile)
		return cancelledResult()
	case status = <-waitCh:
	}

	if session.Cancelled() {
		if opts.CancelJiuwen != nil {
			opts.CancelJiuwen(runID)
		}
		recordCancelled(db, session, profile)
		return cancelledResult()
	}
	if status.RunID != "" && status.RunID != runID {
		session.Push("state_warning", pyjson.NewObjectFrom(
			pyjson.F("message", "openJiuwen 状态属于另一条会话，无法作为本次结论")))
	}

	if expectedRoot != "" && opts.Intake.DetectFS != nil {
		if refreshed, err := opts.Intake.PrepareProject(expectedRoot, nil); err == nil {
			profile = refreshed
			session.SetProjectRoot(profile.Root, nil)
			session.SetSourceRoot(profile.Root)
			session.seedAccessPoints(profile, sessionDir, opts.WriteFile)
			session.seedBackendTargets(profile.Root, opts.Intake)
			recordProjectSnapshot(db, session, profile)
			session.Push("project_facts", intake.FactsOf(profile))
		} else {
			session.Push("state_warning", pyjson.NewObjectFrom(pyjson.F("message",
				"四 Agent 完成后刷新项目事实失败："+err.Error())))
		}
	}

	retainJiuwenObservedPorts(session, status)
	evidence := stackEvidence(opts, profile)
	state := "ESCALATE"
	if authoritativeJiuwenStatus(status) {
		state = "HARVEST"
	}
	summary := jiuwenSessionSummary(status)
	result := pyjson.NewObjectFrom(
		pyjson.F("state", state),
		pyjson.F("summary", summary),
		pyjson.F("iterations", jiuwenAgentIterations(status)),
		pyjson.F("tool_calls", 0),
		pyjson.F("project", sessionDoneFacts(profile)),
		pyjson.F("stack_evidence", evidence.Object()),
		pyjson.F("workflow_completed", status.WorkflowComplete),
		pyjson.F("project_verdict", status.ProjectVerdict),
	)
	if points, present := accessPointsField(session); present {
		result.Set("access_points", points)
	}
	if session.Mission == "bringup" && opts.BackfillEnabled {
		backfillSafely(opts.Backfill, BackfillInput{
			Project:      profile,
			Profile:      profile,
			State:        state,
			Incomplete:   state == "HARVEST" && !authoritativeJiuwenStatus(status),
			Summary:      summary,
			SessionID:    session.ID,
			Location:     session.Location,
			Images:       evidence.Images,
			Components:   session.Components(),
			AccessPoints: session.accessPointsOrNil(),
		}, db)
	}
	_ = db.SetSummary(session.ID, summary)
	return result
}

func jiuwenSessionSummary(status jiuwenbridge.Status) string {
	var head string
	if status.WorkflowComplete && status.ProjectVerdict == "healthy" {
		head = "四 Agent 工作流已完成：项目健康验证通过"
	} else {
		detail := strings.TrimSpace(status.Error)
		if detail == "" {
			detail = strings.TrimSpace(status.Detail)
		}
		if detail == "" {
			detail = "项目未通过最终验证"
		}
		head = "四 Agent 工作流未通过：" + detail
	}
	var lines []string
	lines = append(lines, head)
	for _, row := range status.AgentProgress {
		text := strings.TrimSpace(row.Summary)
		if text == "" {
			continue
		}
		if status.WorkflowComplete && row.Name != "Verifier" {
			continue
		}
		if !status.WorkflowComplete &&
			row.Name != "Verifier" && row.Name != "DependencyPlanner" &&
			row.Name != "Diagnoser" {
			continue
		}
		lines = append(lines, row.Name+"："+text)
	}
	text := strings.Join(lines, "\n")
	if runes := []rune(text); len(runes) > 1600 {
		text = string(runes[:1600])
	}
	return text
}

func jiuwenAgentIterations(status jiuwenbridge.Status) int {
	count := 0
	for _, row := range status.AgentProgress {
		if row.Status != jiuwenbridge.StatusReady {
			count++
		}
	}
	if count == 0 {
		return 1
	}
	return count
}

func stackEvidence(opts SessionRunnerOptions, profile *models.ProjectProfile) stackid.Evidence {
	evidence := stackid.Empty()
	if profile == nil {
		return evidence
	}
	if profile.ComposeFile != nil && *profile.ComposeFile != "" {
		path := *profile.ComposeFile
		_, images := selfcheck.ComposeFacts(opts.Selfcheck, path)
		evidence.Add("compose:"+path, images)
	}
	if profile.Dockerfile != nil && *profile.Dockerfile != "" {
		path := *profile.Dockerfile
		evidence.Add("dockerfile:"+path, dockerfileImages(opts, path))
	}
	return evidence
}

func dockerfileImages(opts SessionRunnerOptions, path string) []string {
	if path == "" || opts.Intake.DetectFS == nil {
		return nil
	}
	text, err := opts.Intake.DetectFS.ReadText(path)
	if err != nil {
		return nil
	}
	out := []string{}
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if len(trimmed) < 5 || !strings.EqualFold(trimmed[:4], "FROM") {
			continue
		}
		fields := strings.Fields(trimmed)
		if len(fields) < 2 {
			continue
		}
		image := fields[1]
		if image == "" || strings.HasPrefix(image, "--") {
			continue
		}
		out = append(out, image)
	}
	return out
}

func cancelledResult() *pyjson.Object {
	return pyjson.NewObjectFrom(
		pyjson.F("state", "CANCELLED"),
		pyjson.F("summary", "已按你的请求停止（在准备阶段就停下了：还没有开始改动项目）"),
		pyjson.F("iterations", 0),
		pyjson.F("tool_calls", 0),
	)
}

func recordStarted(db *store.Store, session *LiveSession, profile *models.ProjectProfile) {
	recordProjectSnapshot(db, session, profile)
}

// recordProjectSnapshot writes or refreshes the project facts attached to a
// session row. The Jiuwen path uses it after a remote clone to replace the
// empty staging profile with the real project root and health targets.
func recordProjectSnapshot(db *store.Store, session *LiveSession,
	profile *models.ProjectProfile) {
	if db == nil || session == nil || profile == nil {
		return
	}
	defer func() { _ = recover() }()
	_ = db.EnsureCreated(session.ID, profile.Root, profile.DeployMethod, pyjson.NewObjectFrom(
		pyjson.F("stack", profile.Stack),
		pyjson.F("stacks", pyjson.AsList(profile.Stacks)),
		pyjson.F("started_by", "web"),
		pyjson.F("mission", session.Mission),
		pyjson.F("health_ports", healthPortsOf(profile.HealthTargets)),
		pyjson.F("health_targets", healthTargetsPayload(profile.HealthTargets)),
	))
}

func healthPortsOf(targets []models.HealthTarget) []any {
	out := make([]any, 0, len(targets))
	seen := make(map[int]bool, len(targets))
	for index := range targets {
		target := targets[index]
		if target.Port == nil || target.Origin == "expose" {
			continue
		}
		port := *target.Port
		if port <= 0 || port > 65535 || seen[port] {
			continue
		}
		seen[port] = true
		out = append(out, port)
	}
	return out
}

func healthTargetsPayload(targets []models.HealthTarget) []any {
	out := make([]any, 0, len(targets))
	seen := make(map[int]bool, len(targets))
	for index := range targets {
		target := targets[index]
		if target.Port == nil || target.Origin == "expose" {
			continue
		}
		port := *target.Port
		if port <= 0 || port > 65535 || seen[port] {
			continue
		}
		path := ""
		if target.HTTPPath != nil {
			path = *target.HTTPPath
		}
		seen[port] = true
		out = append(out, pyjson.NewObjectFrom(
			pyjson.F("port", port),
			pyjson.F("path", path),
			pyjson.F("origin", target.Origin),
		))
	}
	return out
}

func recordCancelled(db *store.Store, session *LiveSession, profile *models.ProjectProfile) {
	if db == nil || session == nil || profile == nil {
		return
	}
	_ = db.EnsureCreated(session.ID, profile.Root, profile.DeployMethod, pyjson.NewObjectFrom(
		pyjson.F("stack", profile.Stack),
		pyjson.F("stacks", pyjson.AsList(profile.Stacks)),
		pyjson.F("cancelled_by", "user"),
	))
	_ = db.SetState(session.ID, "CANCELLED", nil)
}

func defaultRemoteDeployDir(location string) string {
	normalized := intake.NormalizeLocation(location)
	if normalized == nil {
		return ""
	}
	name := strings.TrimSuffix(strings.TrimSuffix(strings.TrimSpace(*normalized), "/"), ".git")
	if index := strings.LastIndexAny(name, "/\\:"); index >= 0 {
		name = name[index+1:]
	}
	name = strings.TrimSpace(name)
	if name == "" || name == "." || name == ".." {
		return ""
	}
	workspace, err := os.UserHomeDir()
	if err != nil || workspace == "" {
		return ""
	}
	return filepath.Join(workspace, "deployfix-workspace", name)
}

func sessionDoneFacts(project *models.ProjectProfile) *pyjson.Object {
	return intake.FactsOf(project)
}

func backfillSafely(deps BackfillDeps, input BackfillInput, db *store.Store) {
	defer func() { _ = recover() }()
	if db != nil && deps.Commands == nil {
		deps.Commands = func(sessionID string) ([]*pyjson.Object, error) {
			return db.Commands(sessionID)
		}
	}
	_, _ = BackfillDeployed(deps, input)
}

func projectReadyPayload(session *LiveSession, profile *models.ProjectProfile,
	ctx *tools.ToolContext, facts *envfingerprint.Fingerprint) *pyjson.Object {
	targets := []any{}
	for _, target := range profile.HealthTargets {
		service := ""
		if target.ComposeService != nil {
			service = *target.ComposeService
		}
		port := 0
		if target.Port != nil {
			port = *target.Port
		}
		targets = append(targets, pyTextValue(service)+":"+itoa(port))
	}
	warnings := []any{}
	for _, warning := range profile.Warnings {
		warnings = append(warnings, warning)
	}
	payload := pyjson.NewObjectFrom(
		pyjson.F("run_id", session.ID),
		pyjson.F("project_root", profile.Root),
		pyjson.F("stack", profile.Stack),
		pyjson.F("deploy_method", profile.DeployMethod),
		pyjson.F("local_hint", profile.LocalHint),
		pyjson.F("mission", session.Mission),
		pyjson.F("health_targets", targets),
		pyjson.F("endpoints", intake.AccessPoints(profile)),
		pyjson.F("deps_ready", pyjson.AsList(ctx.DepsReady)),
		pyjson.F("warnings", warnings),
		pyjson.F("deploy_options", copyObject(session.DeployOptions)),
		pyjson.F("deploy_mode", session.DeployMode),
	)
	if expected := session.ExpectedRoot(); expected != "" &&
		filepath.Clean(expected) != filepath.Clean(profile.Root) {
		payload.Set("expected_root", expected)
	}
	if points := session.accessPointsOrNil(); points != nil {
		payload.Set("access_points", points)
	}
	return payload
}

func accessPointsField(session *LiveSession) (any, bool) {
	if points := session.accessPointsOrNil(); points != nil {
		return points, true
	}
	return nil, false
}

func recordBlocked(db *store.Store, sessionID string, profile *models.ProjectProfile,
	payload *pyjson.Object, summary string) {
	defer func() { _ = recover() }()
	_ = db.EnsureCreated(sessionID, profile.Root, profile.DeployMethod,
		pyjson.NewObjectFrom(pyjson.F("stack", profile.Stack),
			pyjson.F("blocked_by", "selfcheck")))
	_ = db.SetState(sessionID, "BLOCKED", nil)
	manual, _ := payload.Get("manual")
	details := []string{}
	if rows, ok := manual.([]any); ok {
		for index, row := range rows {
			if index >= 3 {
				break
			}
			if item, ok := row.(*pyjson.Object); ok {
				title, _ := item.Get("title")
				detail, _ := item.Get("detail")
				text := pyTextValue(detail)
				if len([]rune(text)) > 120 {
					text = string([]rune(text)[:120])
				}
				details = append(details, pyTextValue(title)+"："+text)
			}
		}
	}
	text := summary
	if len(details) > 0 {
		text = summary + "\n阻断项：" + joinStrings(details, "；")
	}
	if len([]rune(text)) > 500 {
		text = string([]rune(text)[:500])
	}
	_ = db.SetSummary(sessionID, text)
}

func recordHealthBaseline(home, sessionID string, reach func([]rollback.Target) map[int]string) {
	if home == "" || sessionID == "" || reach == nil {
		return
	}
	defer func() { _ = recover() }()
	db, err := store.Open(hostpath.Concat(home, "sessions.db"))
	if err != nil {
		return
	}
	defer db.Close()
	record, err := db.Get(sessionID)
	if err != nil || record == nil {
		return
	}
	targets := recordProbeTargets(record)
	if len(targets) == 0 {
		return
	}
	baseline := reach(targets)
	if len(baseline) == 0 {
		return
	}
	fields := make([]pyjson.Field, 0, len(baseline))
	for port, state := range baseline {
		fields = append(fields, pyjson.F(itoa(port), state))
	}
	_ = db.SetProjectFacts(sessionID, pyjson.NewObjectFrom(pyjson.F("health_baseline", pyjson.NewObjectFrom(fields...))))
}

func RecordHealthBaselineForTest(home, sessionID string, reach func([]rollback.Target) map[int]string) {
	recordHealthBaseline(home, sessionID, reach)
}

func persistTerminalState(home, sessionID string, result *pyjson.Object) {
	if result == nil || sessionID == "" || home == "" {
		return
	}
	value, present := result.Get("state")
	state, ok := value.(string)
	if !present || !ok || !sessionstate.Terminal(state) {
		return
	}
	defer func() { _ = recover() }()
	db, err := store.Open(hostpath.Concat(home, "sessions.db"))
	if err != nil {
		return
	}
	defer func() { _ = db.Close() }()
	_ = db.SetState(sessionID, state, nil)
}

func recordTerminalSummary(db *store.Store, sessionID, summary string, report *agent.Report) {
	if report != nil && summary == report.Summary && len(report.Undelivered) == 0 {
		return
	}
	defer func() { _ = recover() }()
	_ = db.SetSummary(sessionID, summary)
}

func terminalIncomplete(report *agent.Report, summary string) bool {
	if report == nil {
		return false
	}
	return len(report.Undelivered) > 0 || summary != report.Summary
}

func resumeInfo(resumeOf *pyjson.Object) string {
	if resumeOf == nil {
		return ""
	}
	id := ""
	if value, present := resumeOf.Get("id"); present {
		id = pyTextValue(value)
	} else {
		id = "?"
	}
	state, _ := resumeOf.Get("state")
	summary, _ := resumeOf.Get("summary")
	text := pyTextValue(summary)
	if len([]rune(text)) > 600 {
		text = string([]rune(text)[:600])
	}
	return "上次会话 " + id + " 的状态为 " + pyTextValue(state) + "；结论: " + text
}

func errorResult(err error) *pyjson.Object {
	return pyjson.NewObjectFrom(
		pyjson.F("state", "ERROR"),
		pyjson.F("summary", pythonErrorText(err)),
	)
}

func pythonErrorText(err error) string {
	if err == nil {
		return "NoneType: None"
	}
	var named interface{ PyTypeName() string }
	if errors.As(err, &named) {
		return named.PyTypeName() + ": " + err.Error()
	}
	return err.Error()
}

// ── 注入面之间的小适配 ─────────────────────────────────────────────────────

type auditStoreAdapter struct{ db *store.Store }

func (a auditStoreAdapter) AddCommand(sessionID string, argv []string, tier int,
	approval string, exitCode *int) {
	if a.db == nil {
		return
	}
	items := make([]any, 0, len(argv))
	for _, item := range argv {
		items = append(items, item)
	}
	_ = a.db.AddCommand(sessionID, items, tier, approval, exitCode)
}

func (a auditStoreAdapter) AddPatch(sessionID string, path string, approved bool, diff string) {
	if a.db == nil {
		return
	}
	_ = a.db.AddPatch(sessionID, path, approved, diff)
}

func (a auditStoreAdapter) StartCommand(sessionID string, argv []string, tier int,
	approval string) (int64, error) {
	if a.db == nil {
		return 0, nil
	}
	items := make([]any, 0, len(argv))
	for _, item := range argv {
		items = append(items, item)
	}
	return a.db.StartCommand(sessionID, items, tier, approval)
}

func (a auditStoreAdapter) FinishCommand(id int64, exitCode *int, endReason string) error {
	if a.db == nil {
		return nil
	}
	return a.db.FinishCommand(id, exitCode, endReason)
}

func (a auditStoreAdapter) DiscardCommand(id int64) error {
	if a.db == nil {
		return nil
	}
	return a.db.DiscardCommand(id)
}

type logLineSink struct{ bus *events.Bus }

func (s logLineSink) EmitLogLine(line string) {
	if s.bus == nil {
		return
	}
	s.bus.Emit(events.NewEvent("log_line", pyjson.NewObjectFrom(pyjson.F("line", line))))
}

func (s logLineSink) EmitStateWarning(message string) {
	if s.bus == nil {
		return
	}
	s.bus.Emit(events.NewEvent("state_warning", pyjson.NewObjectFrom(pyjson.F("message", message))))
}

func busEmit(bus *events.Bus) agent.EmitFunc {
	if bus == nil {
		return func(string, *pyjson.Object) {}
	}
	return func(kind string, payload *pyjson.Object) {
		bus.Emit(events.NewEvent(kind, payload))
	}
}

func envModels(facts *envfingerprint.Fingerprint) models.EnvFingerprint {
	out := models.NewEnvFingerprint()
	if facts == nil {
		return out
	}
	out.System = facts.System
	out.Machine = facts.Machine
	out.Platform = facts.Platform
	out.Kernel = facts.Kernel
	out.DockerVersion = facts.DockerVersion
	out.ComposeVersion = facts.ComposeVersion
	out.KubectlVersion = facts.KubectlVersion
	out.HelmVersion = facts.HelmVersion
	out.Runtimes = stringPtrMap(facts.Runtimes)
	out.RuntimeExec = stringMap(facts.RuntimeExec)
	out.Tools = stringPtrMap(facts.Tools)
	out.EnvKind = facts.EnvKind
	out.DiskFreeGB = facts.DiskFreeGB
	out.ProxyEnv = facts.ProxyEnv
	out.PortsInUse = append([]int{}, facts.PortsInUse...)
	out.FreeMemMB = facts.FreeMemMB
	out.CPUCount = facts.CPUCount
	return out
}

// envFacts 把指纹折成自检要的那五格（`internal/selfcheck.EnvFacts`，见它的注释）。
func envFacts(facts *envfingerprint.Fingerprint) selfcheck.EnvFacts {
	out := selfcheck.EnvFacts{}
	if facts == nil {
		return out
	}
	out.EnvKind = facts.EnvKind
	out.PortsInUse = append([]int{}, facts.PortsInUse...)
	out.FreeMemMB = facts.FreeMemMB
	out.DiskFreeGB = facts.DiskFreeGB
	out.ProxyEnv = facts.ProxyEnv
	return out
}

func stringPtrMap(source *pyjson.Object) map[string]*string {
	if source == nil {
		return nil
	}
	out := map[string]*string{}
	for _, field := range source.Fields() {
		text := pyTextValue(field.Value)
		value := text
		out[field.Key] = &value
	}
	return out
}

func stringMap(source *pyjson.Object) map[string]string {
	if source == nil {
		return nil
	}
	out := map[string]string{}
	for _, field := range source.Fields() {
		out[field.Key] = pyTextValue(field.Value)
	}
	return out
}

func objectToMap(source *pyjson.Object) map[string]any {
	out := map[string]any{}
	if source == nil {
		return out
	}
	for _, field := range source.Fields() {
		out[field.Key] = field.Value
	}
	return out
}

func mapToObject(source map[string]any) *pyjson.Object {
	out := pyjson.NewObject()
	keys := make([]string, 0, len(source))
	for key := range source {
		keys = append(keys, key)
	}
	sortStrings(keys)
	for _, key := range keys {
		out.Set(key, source[key])
	}
	return out
}

func pyTruthyDefault(value any, fallback bool) bool {
	if value == nil {
		return fallback
	}
	return pyTruthy(value)
}

func joinTitles(manual any) string {
	rows, ok := manual.([]any)
	if !ok {
		return ""
	}
	titles := []string{}
	for _, row := range rows {
		if item, ok := row.(*pyjson.Object); ok {
			title, _ := item.Get("title")
			titles = append(titles, pyTextValue(title))
		}
	}
	return joinStrings(titles, "；")
}

func joinStrings(items []string, sep string) string {
	out := ""
	for index, item := range items {
		if index > 0 {
			out += sep
		}
		out += item
	}
	return out
}

func randomHex(count int) string {
	buffer := make([]byte, (count+1)/2)
	if _, err := rand.Read(buffer); err != nil {
		return "0badc0de" + strings.Repeat("0", max(0, count-8))
	}
	return hex.EncodeToString(buffer)[:count]
}
