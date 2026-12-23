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

// ── 会话四条（`diagnose` / `up` / `resume`）的生产装配（第十二批 · S2 轨）──────────
//
// 判据层是 T 轨刚落盘的 `internal/web` 本地会话路（`NewLocalSession` / `RunToCompletion` /
// `TerminalPolicy` / `RenderersConsumer`）与第十一批的 `internal/agent` 会话生命周期
// （`StartSession` / `FinalizeSession`）。**本层重造的东西为零**：
//
//	审批 / 预算   `web.TerminalPolicy`（`--yes` 走 `Auto: true`，**T3 二道闸在 `internal/ui`**）
//	事件直播      `web.RenderersConsumer(ui.MakeRenderers(console), …)`
//	会话目录      `agent.SessionDirOf`（`web.SpawnLocalSession` 不建目录，所以先 StartSession）
//	终局面板      `ui.RenderReport(console, *session.Report())`
//	收尾          `prune_sessions`（**另一半见下面 `finalizeLocalSession` 的注释**）
//
// 宿主 Console 复用 S 轨那一份（`NewHostConsole`）—— **不许**各自再拼一份宿主
//（第二份宿主 = 第二套"用户看到的字"，见 `run_report.go` 的注释）。

// systemSession 装配会话三命令的 6 条钩子。
func systemSession(depsOut *Deps, ctx systemFacts) {
	sessionDeps := agent.SessionSystem(agent.SessionOptions{GateEnv: ctx.Environ})
	snapshotDeps := sandbox.SnapshotSystem(sandbox.SystemOptions{GateEnv: ctx.Environ})
	// `~` 展开的家目录：借 `internal/release.HomeDir()`（全树唯一一处**导出的**
	// `os.UserHomeDir` 访问器）。登记在 docs_section §3：将来应当由 `internal/hostpath`
	// 或 `internal/config` 自己给一个家目录事实源，那时这一处改成调它。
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
		// `base_dir=os.getcwd()`：`internal/cli` 不许持有 `os`（`TestLayerOwnsNoPrimitive`）
		// ⇒ 基目录由入口经 `SystemOptions.BaseDir` 给（空 = 相对路径原样保留，见 run_diagnose.go 的文件头）。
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

// runLocalSession 是 `AgentSessionRun` 的生产实现：装配 → 跑到终态 → 终局面板 → 收尾。
//
// 退出码与参考实现 `_run_diagnose` 的三条路一致：
//
//	成功（终局报告拿到了）          → 0（先 `ui.RenderReport` 打终局面板）
//	会话折成 ERROR（内部错误）      → 1（打那一句"内部错误（会话 … 已记录）"+ 续诊提示）
//	会话折成 BLOCKED（自检阻断）    → 1（打它自己的 summary）
//
// **收尾在任何一条路上都发生**（参考实现写在 `finally` 里，教训 228）。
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
			// `BaseDir` 与 `ExpandHome` **不在这里给**：`web.Build` 那份装配自己
			// 按 `os.Getwd()` / `os.UserHomeDir()` 取（生产路径），本层只给闸门入口。
		},
		SessionID:     opts.Boot.ID,
		Location:      opts.Location,
		Mission:       opts.Mission,
		DeployMode:    opts.DeployMode,
		DeployOptions: opts.DeployOptions,
		ResumeOf:      opts.ResumeOf,
		// `--yes` **只**走 `sessionPolicy` 里那一个开关（见它的注释）。
		Policy: sessionPolicy(console, sessionAsk(*depsOut), opts),
		OnEvent: web.RenderersConsumer(renderers, func(renderErr error) {
			// 参考实现的订阅者抛错会向上传播；`events.Subscriber` 没有 error 通道
			// ⇒ 接线方必须**说出来**（绝不许静默吞）。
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
		// 没拿到终局报告 = 会话**没跑完**（`web.RunSession` 折成了 ERROR / BLOCKED）。
		// 这两条都**非 0**，且都要说清"会话 id 已记录"（用户才能续诊 / 出报告）。
		code = ExitBusiness
		for _, line := range sessionFailureLines(opts.Boot.ID, result) {
			writeConsole(*depsOut, line+"\n")
		}
	}
	finalizeLocalSession(ctx, sessionDeps)
	return code
}

// finalizeLocalSession 是参考实现那个 `finally`（`write_bg_pids` + `prune_sessions`）
// 的**后一半**。
//
// ⚠ **为什么不做 `write_bg_pids`**：`web.RunSession` 收尾时已经往
// `<sessionDir>/bg_pids.json` 写过一份（**真 pids**，形状与 `gc.WriteBGPIDs` 逐字节相同；
// 见 `internal/web/run.go` 的 `RunSession`）。而 `gc.WriteBGPIDs` 是**无条件覆写**的 ——
// 本层若按 `agent.FinalizeSession(deps, boot, nil, …)` 再写一次，就会把那份真清单
// **覆盖成空**（`gc` / `rollback` 后续都会据此漏掉后台残留）。
// 所以：同一份文件、同一形状的那一半由**手里有真 pids 的那一层**做，本层只做回收。
//
// 回收失败**不阻断**（参考实现整段 `with contextlib.suppress(Exception)`）。
func finalizeLocalSession(ctx systemFacts, sessionDeps agent.SessionDeps) {
	db, err := store.Open(filepath.Join(ctx.Home, "sessions.db"))
	if err != nil {
		return
	}
	defer func() { _ = db.Close() }()
	sessionDeps.PruneSessions(db, agent.SessionsDirOf(ctx.Home),
		agent.PruneKeep, agent.PruneMaxAgeDays, time.Now().UTC())
}

// sessionFailureLines 把"没跑完"折成用户看到的那几行。
//
// ⚠ **一处登记差异**：参考实现把 `LLMError` 与其它异常分成两条文案
// （`LLM 网关错误: {exc}` / `内部错误（会话 {id} 已记录）: {type}: {exc}`）。
// Go 侧跨层时**类型已经丢了**：`internal/llm.Error` 只带 `Message`
// （口径是 `api(...): HTTP 503: …`，见 `internal/llm.ExcText`），而
// `web.RunSession` 折出来的 `errorResult` 只有 `{state, summary}` 两个键
// ⇒ 这一层分不出两条。**如实选一条**：打「内部错误…」那一条（`summary` 原样带出真正的
// 失败原因），并把 BLOCKED 那一条分开（它有确定语义）。
//
// 建议（跨层，不在本轨写权）：给 `internal/llm.Error` 加 `PyTypeName()`，或让
// `web.errorResult` 多带一个 `kind`，两条文案就能分开。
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

// sessionPolicy 是本地会话的**审批 + 预算策略**（`web.TerminalPolicy` 的唯一调用点）。
//
// 为什么把它从闭包里抽出来（第十二批 · S2 轨，反证 ③ 抓到的一处**判据空洞**）：
// `Auto` 这一格原来直接写在 `AgentSessionRun` 的**生产闭包**里，而接线单测注入的是**替身钩子**
// （整份替换 `AgentSessionRun`）⇒ **把 `Auto: opts.Yes` 改成 `Auto: false`，一个测试都不会红**
// （教训 225 的同族：`doctor` 的 `AllFailedMessage` 当年也是这样"没人判"）。
// 抽成函数之后，`session_policy_internal_test.go` 能**直接观察**它：
//
//	`--yes`（Auto=true）⇒ 非危险的审批请求**不问就放行**（问答通道一次都不调）；
//	                  且 **T3（danger）仍然不放行**（D10 的二道闸在 `internal/ui`）；
//	交互档（Auto=false）⇒ 会问（问答通道被调用），EOF 时按**拒绝**处理（fail-closed）。
//
// **绝不许**在这里自己写"全放行"闭包：那等于绕开 `internal/ui.YesApprover` 里那道
// `danger` 二道闸（`Deps.Deps` 的注释与 T 轨 `interface.md` §2.5 都点名了这一点）。
//
// 入参收的是**整个 `opts`**（不是 `yes bool`）：这样"命令体的那一格 ⇒ 策略的 `Auto`"
// 这条映射就落在**同一个可判的表达式**里 —— 测试传 `AgentSessionRunOptions{Yes: true}` /
// `{Yes: false}` 两档，就能把 `Auto: opts.Yes` 这一行钉住（第一版收 `yes bool` 时，
// 调用点那一格 `opts.Yes` 仍然没人判）。
func sessionPolicy(console *ui.SafeConsole, ask ui.AskFunc,
	opts AgentSessionRunOptions) web.LocalPolicy {
	return web.TerminalPolicy(web.TerminalPolicyOptions{
		Console: console,
		Ask:     ask,
		Auto:    opts.Yes,
	})
}

// sessionAsk 是 `ui.AskFunc` 的 CLI 实现：把 `Deps.SetupPrompt` 拼成审批问答通道。
// 形状是 `func(prompt string, choices []string, def string) (string, error)`；CLI 侧把
// `choices` / `def` 附进提示语（`internal/ui` 只收答案，校验在它那边）。
//
// ⚠ **空串必须折成 `ui.ErrEOF`**（本层唯一的判据，也是最要紧的一条）：
//
//   - `ui.InteractiveApprover` 对**非法输入是"重问"**（`for { … continue }`）；
//   - 而 `Deps.SetupPrompt` 的契约是"EOF / 非交互 → 空串"；
//
// 两者一撞就是一个**在管道 / CI 里无限重问**的死循环。折成 `ErrEOF` 之后走的是
// `ui.InteractiveApprover` 那条既有降级路（「输入流已关闭，按拒绝处理」→ 回 false）。
//
// 代价（登记在 docs_section §3）：**回车接受默认值**（`def = "y"`）在 Go 侧也变成"拒绝"——
// 与参考实现不同。这是**刻意选的方向**：审批这一档宁可 fail-closed；要恢复"回车=默认"
// 必须先有一个**带 EOF 语义**的读行原语（`typer.prompt` 的 `EOFError` 对位），
// 那不在本轨写权内（落点建议：`internal/secrets` / `internal/hostpath`）。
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

// deployReuse 复刻 `cli/main.py::_with_reuse`（208–232）：给部署要求补上**复用事实**。
//
// 整段在参考实现里是 `with contextlib.suppress(Exception)`（探测失败 / 没有可复用的事实
// → 原样返回，**绝不影响部署**）⇒ 这里用一个 recover 兜住装配期 panic（`Require()` 那类）。
// 返回值 = 要打的那句 `复用提示：…`（"" = 没什么可说的）。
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
	// 登记行按 `str(r.root)` 展开后与目标目录**逐字相等**捞出（`deployed.load()` 的读面；
	// 坏文件降级成空表由 `registry.Deployed.Load` 自己负责）。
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
