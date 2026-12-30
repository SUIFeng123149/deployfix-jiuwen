package web

// 生产 Runner：把一条会话**真跑起来**（参考实现 `web/app.py::SessionWorker._run`，640–759 行）。
//
// 这一步是"`/api/ask` 那条链"的会话本体：准备项目 → 采集环境 → 建会话目录 → 落库 →
// 建工具上下文 → 推 `project_ready` → （bringup）跑部署前自检闸门 → **跑 Agent 主循环** →
// 推终局事实。闸门与落痕哨兵都不在这一层：LLM 出网在 `internal/llm`、子进程在
// `internal/agent` / `internal/tools` 的生产原语上（本层只**组装**它们）。
//
// ⚠ **两处如实登记"未接"**（不造桩、不静默）：
//   - `_backfill_deployed`（把会话里得到的真实端口/启动命令回填「我的项目」登记）：
//     它横跨 `deployed` 登记写面 + `procs` + `intake/reuse` 的环境补丁合并，
//     属于另一块的工作量 → **本轮不接**，登记在 `docs_section.md` ④；
//   - `ctx.bg_pids` 的 `bg_pids.json` 落盘：走注入的 `WriteFile`（金标喂假件，
//     于是"一次真写盘都没有"仍然成立）。

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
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
	Home string
	// Config 已加载配置（`_load_cfg()`）—— 装配期那一份，也是 `LoadConfig` 缺省时的回落。
	Config map[string]any
	// LoadConfig **按会话现读**配置（`_load_cfg()`）。
	//
	// 为什么必须有它（第十九条轨道，用户 2026-09-23 报的）：设置页里每一项都写着"生效范围"，
	// `llm.providers` 那一档标的是 **session（新会话生效）**；而 Runner 原先整场只用装配期那一份
	// 快照 ⇒ 引擎起来之后在设置页里填的 api_key，**后面开的每一条新会话都读不到**（用户看到的是
	// 「新会话还是显示没有可用的 LLM provider」）。参考实现是每条会话现读 `_load_cfg()`。
	//
	// nil（单测 / 金标）⇒ 用 `Config`（装配期那一份），行为一个字不变。
	LoadConfig func() map[string]any
	// GateEnv 读闸门环境（nil → `os.Getenv`）。
	GateEnv func(string) string
	// Intake `internal/intake` 的生产装配（`PrepareProject` / `FactsOf` / `AccessPoints`）。
	Intake intake.Deps
	// Selfcheck `internal/selfcheck` 的生产装配（自检闸门那条路）。
	Selfcheck selfcheck.Deps
	// Deps `internal/deps` 的生产装配（local 形态的依赖编排；`deploy_method != "local"` 不用）。
	Deps deps.Deps
	// CollectEnv `collect_env()`（`env` 事实）。
	CollectEnv func() *envfingerprint.Fingerprint
	// AgentDepsFor 造这一条会话的 Agent 注入面（`agent.System`：事件总线与会话目录
	// **必须按会话**接线，否则多条会话的事件会串到一起）。
	AgentDepsFor func(session *LiveSession, sessionDir string) agent.Deps
	// NewSessionID 会话 id（`s{10 hex}`）。
	NewSessionID func() string
	// WriteFile 写 `bg_pids.json`（生产 = `os.WriteFile`；金标喂假件）。
	WriteFile func(path string, text string) error
	// Backfill 会话收尾的登记回填注入面（`_backfill_deployed`）—— P3 第十三块（W3）。
	//
	// **为什么在会话收尾**：部署时登记用的是用户填的端口（本地形态常常是 0），而真实端口、
	// 真的启动命令只有会话跑完才有。不回填，「我的项目」里那条记录就停在半份事实
	// （没有端口、没有启动命令 ⇒ 界面「启动」按不动）。
	Backfill BackfillDeps

	// ScopeAttach 「勾选即接进来」的落点（v0.56.193）：用户在某张带勾选框的卡上选中了哪些
	// 交付单元 ⇒ clone 落位 / 加进 cwd 白名单 / 登记成一行（`Workers.AttachScopeUnits`）。
	//
	// **nil = 不接**（单测 / 金标 / CLI 的某些装配）⇒ 勾选只产生一条范围消息，
	// 既有行为零变化。为什么是 Runner 的一格而不是 `internal/web` 的全局：接入口要
	// `Workers`（`Get` / `componentRoot` / `saveComponents` / `registerAttachedComponent`），
	// 而那套东西由 `Build` 装配 —— 与 `Backfill` 同一条理由、同一种形状。
	ScopeAttach func(sessionID string, selected []string,
		units []*pyjson.Object, projectRoot string) []*pyjson.Object
	// BackfillEnabled 收尾要不要**真的**做那次回填。
	//
	// **默认 false = 与参考实现逐字同形**：只有 Web 那条路（`web/app.py::_run`）做
	// `_backfill_deployed`，CLI 的 `_run_diagnose`（`diagnose` / `up` / `ask` / `resume`）
	// **不做**。`Build`（Web 装配）把它置 true；本地会话按 `LocalSessionOptions.Backfill` 走。
	//
	// **为什么做成显式开关而不是"传空 BackfillDeps"**：空表会让 `BackfillDeployed` 的
	// `Require()` panic，而 `backfillSafely` 会把它**吞掉**（那是给真机上一次回填失败用的），
	// 于是"刻意不接"与"忘了接"长得一模一样 —— 第 75 条那一类假账。开关是写下来的决定。
	BackfillEnabled bool

	// AutoStartJiuwen 是“项目接入后自动运行四 Agent”的落点。
	//
	// nil = 不接（CLI / 单测 / 金标）⇒ 既有路径零行为变化。Web 装配会把它接到
	// openJiuwen bridge；启用并启动成功时四 Agent 流程接管本次部署，启动失败或
	// 显式关闭时才回落到原来的 Go Agent 主循环。
	AutoStartJiuwen func(runID, project, mission, deployMethod, goal string,
		approval jiuwenbridge.AuthorizeSession) (jiuwenbridge.Status, error)
	// AutoStartJiuwenWithRoot also carries the approved source URL and expected
	// clone root. The URL is data owned by IntakeScout, not guessed from prose.
	AutoStartJiuwenWithRoot func(runID, project, expectedRoot, mission,
		deployMethod, sourceURL, goal string,
		approval jiuwenbridge.AuthorizeSession) (jiuwenbridge.Status, error)
	// WaitJiuwen waits for the four-Agent run that owns the session. When set
	// together with a successful start, the legacy Go agent is not started in
	// parallel with IntakeScout/DependencyPlanner/Diagnoser/Verifier.
	WaitJiuwen func(ctx context.Context, runID string) jiuwenbridge.Status
	// CancelJiuwen stops the active four-Agent run when the user cancels the
	// owning deployment session.
	CancelJiuwen func(runID string) bool
	// JiuwenSession is the owning LiveSession's tool/approval surface. The
	// bridge uses only its already-gated RequestApproval callback.
	JiuwenSession func(session *LiveSession) jiuwenbridge.AuthorizeSession
}

// CurrentConfig 取"这一条会话要用的配置"：有现读钩子就现读，否则回装配期那份快照。
//
// **按会话调、不缓存**：设置页的「生效范围 = session」就是在这一句上兑现的。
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
		// **每条会话现读配置**（`opts` 是捕获进来的共享值 ⇒ 只改局部副本，不写回：
		// 多条会话是并发的，改了它就是把别人的配置也换掉）。
		local := opts
		local.Config = opts.CurrentConfig()
		sessionDir := hostpath.Concat(hostpath.Concat(local.Home, "sessions"), session.ID)
		ctx, result := runSessionSafely(local, session, sessionDir)
		// v0.56.126（架构审查 R4）：**终局必须写进库** —— 以前只有 agent 那 11 态与
		// CANCELLED / BLOCKED 会落盘，ERROR（panic 兜底 / 准备阶段失败）从来不写。
		persistTerminalState(local.Home, session.ID, result)
		// v0.56.135：**把「会话结束时这些端口通不通」记下来** —— 以后回滚时，
		// 这一份基线是区分「回滚把它停掉了」与「它压根没起来过」的唯一证据。
		recordHealthBaseline(local.Home, session.ID, func(targets []rollback.Target) map[int]string {
			return rollback.Reachability(targets, nil)
		})
		// `finally`：后台进程清单落盘（gc 命令据此回收跨会话残留）。
		// **字节形状照抄** `json.dumps({"pids": [...]})`（默认分隔符 `, ` / `: `、无尾换行）
		// —— 与 `internal/gc.WriteBGPIDs` 同一形状，只是走注入点以便金标零写盘。
		if ctx != nil && local.WriteFile != nil {
			parts := make([]string, 0, len(ctx.BgPids))
			for _, pid := range ctx.BgPids {
				parts = append(parts, itoa(pid))
			}
			_ = local.WriteFile(hostpath.Concat(sessionDir, "bg_pids.json"),
				`{"pids": [`+joinStrings(parts, ", ")+`]}`)
			// v0.56.82：**访问点与中间件的 sidecar 都在这里落盘**（与 `bg_pids.json` 同一条
			// 回落链）。为什么不能在起跑时写：
			//   - `access_points` 的端口来自**跑过之后**才知道的工具结果（`http_probe` 探通的 80
			//     在后半程才出现）——v0.56.78 只在起跑写一次 ⇒ 真机上 sidecar 从来没落过盘
			//     （实测 `~/.deployfix/sessions/*/access_points.json` **0 个**，12 条会话全无）；
			//   - 中间件那批更是如此：起跑时那条 `docker compose up -d mysql redis` 还没跑。
			// 收尾写一次 = "真跑通过的端口/中间件"与落盘内容一一对应。
			session.publishAccessPointsSidecar(sessionDir, local.WriteFile)
			session.publishMiddlewareSidecar(sessionDir, local.WriteFile)
		}
		return result
	}
}

// runSessionSafely 是 `runSessionInner` 的**兜底外壳**（v0.56.109，架构审查 P0-②）。
//
// 为什么必须有它：`RunSession` 返回的那个闭包跑在 `LiveSession.Start` 起的 goroutine 里
// （`live.go:827`），而那个 goroutine 没有 recover、`agent.Run` 里也一个都没有 ——
// 于是 agent / tools / store 任何一处 panic 都是**整个进程崩**，用户看到的是
// 「引擎没了、正在跑的其它会话全断」，而不是「这条会话失败了」。
//
// 语义与参考实现的 `except Exception` 对齐：折成 `{"state":"ERROR","summary":...}`
// 交回给 `RunToCompletion`（它本来就有 nil 兜底，这里给的是**有内容**的那一份）。
// 上下文照常返回 nil ⇒ 上面那段 finally 不会去写半截 sidecar。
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

// askUserHandler 是 `agent.Context.AskUser` 的生产实现（v0.56.190）。
//
// **走本地策略的会话（CLI / 远程宿主）返回 nil** —— 那条路上没有"推一张卡等用户答"的通道，
// 而伪造一个答案比不问更糟：模型会按一个它自己编的端口范围继续干，用户完全不知情。
// 返回 nil 之后 `onAskUser` 会如实告诉模型"这个环境里问不到用户"，让它自己做一个可回滚的决定。
//
// Web 形态走 `LiveSession.AskUser`：推 `kind == "question"` 的卡、阻塞等答案、答案原样回传。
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
	// URL intake should start in a safe staging directory. IntakeScout must
	// stay visibly active while the approved source/clone lands in its final
	// expected root, instead of starting after Go has already cloned it.
	locationValue := session.Location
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
	// v0.56.99（审计链）：**库行从准备阶段就有**。
	//
	// 以前库行只由 `agent.Run` 的第一句 `Store.Create` 写，而准备阶段（clone / 环境采集 /
	// 依赖编排 / 自检）全排在它前面 ⇒ 这段窗口里被硬杀（掉电 / 关 VM / 任务管理器结束进程）
	// 的会话**一条记录都没有**：目录与日志留在磁盘上，库里却查不到 —— 界面上凭空消失、
	// 审计链断档。真机佐证：`sa43e93e8af`（06:47 clone）与 `s3da73a8e79`（06:45 npm install）
	// 两条只在 `sessions.db-wal` 的未提交帧里留下过痕迹，主库里一条都没有。
	// 现在一拿到 `profile` 就写一行（与 `recordCancelled` / `recordBlocked` 同一套键）。
	recordStarted(db, session, profile)
	// v0.56.72（用户报的「点了停止也停不下来」）：**准备阶段也要能停**。
	//
	// 实测口径（`_scratch/round_p3/probe_switchback.ps1`）：从 `PrepareProject`（clone）到
	// `EnsureDeps`（依赖编排）这一段以前**只有终局那一次**取消检查（下面 agent 跑完那一处），
	// 期间引擎**既不推事件也不理会 cancel** ⇒ ① 用户在这段时间切回会话只看到空白（事件队列是空的）；
	// ② 点停止虽然拿到 `session_cancelled`（按钮变灰、徽标变「取消中」），但**永远等不到结束**。
	// 这里在几个天然的分段点各查一次（clone 之后、环境采集之后、依赖编排之后、自检之前）——
	// **只在被取消时才生效**，正常路径一个字节都不变。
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
	// v0.56.78：「打开应用」指向前端。**采集的初始种子** —— 会话起跑时 `profile.HealthTargets`
	// 里宿主可达的那批端口先进采集器（那些端口**不经过任何工具调用**，只靠观察就会漏），
	// 之后 `wait_service_ready` / `http_probe` 真跑通过的端口再并进来（`portObserverRegistry`）。
	// 顺手把这一份落成会话目录里的 sidecar（`<sessionDir>/access_points.json`）——
	// 与 `bg_pids.json` 同一份写盘原语（注入点），于是金标/单测仍然零真写盘。
	session.seedAccessPoints(profile, sessionDir, opts.WriteFile)
	// v0.56.105（用户报的第 2 条：卡片「打开」默认指后端端口）：把**前端配置里点名的后端
	// 地址**也种进来并标成 `backend`。判 `kind` 时它排在端口号启发式前面，于是
	// `ruoyi` 那种"后端就在 8080"的项目不会再被 `frontendPorts` 认成前端。
	session.seedBackendTargets(profile.Root, opts.Intake)
	// v0.56.82：记下项目根 —— 收尾时要把中间件启动脚本写进**项目内**
	// （`<root>/.deployfix/start-middleware.cmd`），那是"启动面带中间件"的落点。
	session.seedMiddlewareRoot(profile.Root)
	// 第 2 条（前后端分离两仓）：把"已接入的项目根 + 根集合"交给会话 ——
	// attach 靠它算组件落位（拿不到就 409），`exec_command` 靠根集合判 cwd 白名单。
	session.SetProjectRoot(profile.Root, ctx.RootSet)
	ctx.Config = opts.Config
	ctx.Events = logLineSink{bus: session.Bus}
	// v0.56.103（P2-⑦ 判据①）：**现读形态**的接缝 —— `ctx.Project.DeployMethod` 是接入那一刻
	// 的快照，会话里形态变了（agent 自己写了 compose 文件 / 清了目录）它不会跟着变。
	// 这里接的是 `intake` 的同一份探测（与 `PrepareProject` 走同一套优先级），**代价是每次
	// 验证类工具调用读一次盘**（只读、只读几个候选文件名，不递归扫树）。
	// 探测回 `unknown` 时 `liveDeployMethod` 不采纳（"没探到"不是"形态变了"的证据）。
	if opts.Intake.DetectFS != nil {
		ctx.RecheckDeployMethod = func(root string) string {
			// v0.56.106（②）：用**深一层**那一版 —— 真机 `s492ac7e53a` 的仓库是 agent
			// 后来 clone 到 `<root>/RuoYi-Vue3/` 的，根上永远探不出形态；浅那一版只会
			// 一直回 `unknown`，而 `liveDeployMethod` 对 `unknown` 是"不采纳"。
			method, _, _ := opts.Intake.DetectDeployMethodDeep(root)
			return method
		}
	}
	ctx.IO = tools.NewRunIO(sessionDir, 0)
	// **审批 / 预算的出口按会话定**：装了本地策略（CLI / 远程宿主）就走本地策略，
	// 没装（Web 形态）才走本机 UI 的那条桥 —— 见 `live.go` 的三个 handler。
	// 这一句是"CLI 与 Web 起同一种会话、但审批走各自的路"的唯一落点。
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

	// local 模式依赖编排（与 CLI 一致）：**失败不阻断会话**（参考实现 `with suppress`）。
	if profile.DeployMethod == "local" {
		items, err := deps.DetectDependencies(opts.Deps, profile.Root, profile.Stack, profile.DeployMethod)
		if err == nil {
			if ready, err := deps.EnsureDeps(opts.Deps, items, profile.Root); err == nil {
				ctx.DepsReady = ready
			}
		}
	}
	// v0.56.72：依赖编排（装依赖/拉镜像可能很久）之后也查一次取消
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

	// v0.56.70（用户第 2 条）：**编排声明层（L2）**的技术栈/镜像证据。
	//
	// 为什么要单独一层：L1（`intake.DetectStacks`）只认依赖清单 + 7 个写死的子目录名，
	// 对**纯 compose 工程**（内置模板生成的 redis/flink/grafana 就是）恒为 `unknown`
	// ⇒ 卡片上「技术栈」画 `—`、「镜像」更是一个字都没有。这里看的是**编排声明**：
	// compose 的 `image:`（复用 `selfcheck.ComposeFacts` 的第二个返回值，`RunSession` 手上就有）
	// 与 Dockerfile 的 `FROM`。**L1 一个字都不动**（`detect` 域 313 例逐例冻着 `calls`）。
	//
	// ⚠ 落点是**终局 payload 的新顶层键**（`stack_evidence`），**不许写进 `facts_of`**
	// —— `detect` 域的 6 处 `facts_of` 与 `webapi` 的逐字节键序都冻着。
	evidence := stackEvidence(opts, profile)

	if session.Mission == "bringup" {
		section, _ := opts.Config["selfcheck"].(map[string]any)
		if pyTruthyDefault(section["enabled"], true) {
			// v0.56.72：自检（探 docker/端口/镜像，可能几十秒）之前再查一次取消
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
				// v0.56.78：照 `stack_evidence` 的先例（新顶层键、**不许写进 `facts_of`**）——
				// 被自检挡住这条终态也带上采集到的访问点，**空则不加键**。
				if points, present := accessPointsField(session); present {
					result.Set("access_points", points)
				}
				recordBlocked(db, session.ID, profile, payload, summary)
				return ctx, result
			}
		}
	}
	// A URL clone is owned by IntakeScout. Rebuild the profile after that
	// handoff, so DependencyPlanner targets the actual source rather than the
	// empty staging directory seen before intake.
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
	// **把 agent 上下文留一个句柄**：`_backfill_deployed` 读的是 `ctx.project`
	// ——`_refresh_project_facts`（`internal/agent/actions.go`）会把重新探测的项目写回
	// 这个上下文，所以回填必须拿**刷新之后**的那一份（不是进循环前的那一份）。
	// 交付范围（v0.56.76，用户原话「正常来讲应该询问用户需要部署哪些吧，而不是自己闷头干
	// 只弄出来一个后端，然后直接把前端丢了」）：把**探测到的兄弟仓库**交给 Agent 上下文，
	// 提示词据此要求「计划首项必须列本次交付范围」。
	//
	// **只读探测**（`intake.Deps.SiblingRepos`：读文档 / `.gitmodules` / compose），
	// 不落盘、不起子进程、不出网 —— 与 `detect.go` 那一层同性质，所以不需要新闸门。
	// 认不出就回空列表 ⇒ 空数组让提示词那一段不出现，既有行为逐字节不变。
	//
	// **为什么在这一层调**（而不是塞进 `PrepareProject` / `BuildProfile`）：那两个入口被
	// 金标域的 `calls` 台账逐笔盯着（"读了哪些机器、按什么顺序"），而金标由**冻结的 Python
	// 参考实现**生成、补不回来 ⇒ 在它们里面新增一次真实读盘必红。`runSessionInner` 只有
	// **源码级接线守卫**（见 `siblings_wiring_test.go`），是唯一安全的接缝。
	siblingItems := opts.Intake.SiblingRepos(profile.Root)
	siblings := make([]any, 0, len(siblingItems))
	for _, item := range siblingItems {
		siblings = append(siblings, item)
	}
	// v0.56.77：**计划审批那一刻再探一次** —— "真的要你勾选"靠的是这一次，不是上面那次。
	//
	// 为什么两次都要：上面那次让"源码已经在手"的会话（本地非空目录 / 由 `PrepareProject`
	// 克隆）**一开始**就带上范围纪律；这一次兜住"用户给的是**空目录**、源码由 agent 在
	// **会话里** clone"那条路 —— 2026-10-01 实测：起跑时 `dir D:\yudao-test` = **0 个文件**，
	// 上面那次探测一无所获 ⇒ 计划里一个前端都没被列出来（用户原话「前端一个都没选择」）。
	//
	// 探针只在计划审批时被调用一次（`LiveSession` 内缓存）；**没装 ⇒ 一次都不调**
	// （金标 / 单测 / CLI 走这条）⇒ 既有路径零行为变化。
	scopeRoot := profile.Root
	session.SetScopeProbe(func() []*pyjson.Object {
		return opts.Intake.SiblingRepos(scopeRoot)
	})
	// v0.56.193：勾选即接进来（与上面那个探针同一处装配；**没给就不装** ⇒ 零行为变化）。
	if opts.ScopeAttach != nil {
		attach := opts.ScopeAttach
		session.SetScopeAttach(func(selected []string, units []*pyjson.Object) []*pyjson.Object {
			return attach(session.ID, selected, units, scopeRoot)
		})
	}
	// ── P0-②/P0-③/P0-④（v0.56.103）：**待交付的外部服务** ─────────────────────────
	//
	// 与 `SiblingRepos` 同一层、同一条理由（`PrepareProject` / `BuildProfile` 被金标域的
	// `calls` 台账逐笔盯着，只有 `runSessionInner` 是安全接缝），但**时机相反**：
	//
	//	SiblingRepos 起跑那一刻通常就有（README 里写着别处的仓库地址）；
	//	这一本要等**源码落地**才探得出来（`package.json` / `pom.xml` / `application.yml`）。
	//
	// 真实事故（`se10b382021` / `s9a53d4386f`）里用户给的是一个**待 clone 的空目录**
	// ⇒ 起跑那一刻形态 `unknown`、盘上什么都没有。所以这里做**两次**：
	//
	//	① 现在（源码可能早就在手：本地非空目录 / 由 `PrepareProject` 克隆的）⇒ 进首条上下文消息；
	//	② 会话进行中**源码一落地就再探一次** ⇒ `StartScopeWatcher` 的第二条探针（下面），
	//	   探到就以一条**用户消息**推给模型 —— 走既有"中途插话"通道，**不写 agent 侧字段**。
	//
	// 两次都是**只读探测**（`deps.ProbeServices` + `intake.ProxyTargets` +
	// `intake.CapabilityEvidence`：读清单 / 读配置 / 读文档，不落盘、不起子进程、不出网）
	// ⇒ 与 `SiblingRepos` 同性质，不需要新闸门。零证据 ⇒ 空数组 ⇒ 首条上下文消息逐字节不变。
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
		// v0.56.190（用户第 2 条）：**部署过程中真的能问用户**。
		//
		// 走本地策略的会话（CLI / 远程宿主）没有这条通道：那里 `AskUser` 保持 nil，
		// `onAskUser` 会如实回"这个环境里问不到用户"并让模型自己定 —— 而不是伪造答案。
		AskUser:   askUserHandler(session),
		Cancelled: session.isCancelled,
		IO:        ctx.IO,
		// 第 2 条：本会话已接入的组件进**首条上下文消息**（`llm.BuildContextMessage` 的
		// `components` 段）；之后接进来的走"用户消息"通道（`ExtraMessages`，每轮抽干）。
		// **都在这里取一次快照**：`agent.New` 之后组件只增不改（`AddComponent` 是 append）。
		Components:   componentList(session),
		SiblingRepos: siblings,
		// P0-①（v0.56.103）：**待交付的外部服务**（中间件 / 后端仓库）。
		// 与 `SiblingRepos` **并列不复用**：那一本的语义是"另一个仓库"，这一本还包含
		// MySQL / Redis 这类**不属于任何仓库**的交付单元。
		RequiredServices: requiredServices,
		ExtraMessages:    session.TakeUserMessages,
	}
	// ── A（v0.56.79）：**源码落地后主动探测、主动告诉模型** ────────────────────────
	//
	// watcher 探到非空就依次做三件事（`scopewatch.go::fire`）：`PushUserMessage` 通知模型
	// （走既有的"中途插话"通道，`TakeUserMessages` 每轮抽干）、发一张 `kind=="scope"` 的
	// 确认卡、把结局再报给模型。
	//
	// ⚠ **它不往 agent 侧写任何字段**（早先那版 A′ 写回 `agentCtx.SiblingRepos` 已按
	// `-race` 的实测结论删掉）：watcher 的第一拍是**立刻** check，而 agent 进门就读那个
	// 字段（`agent.go:570`），两者没有 happens-before 边 ⇒ 真实竞态。
	// 终局对账（C）因此改在 **web 层**做，见下面 `scopeGapNoticeFor` 那一段。
	// ── P0-④（v0.56.103）：**源码一落地就再探一次"还需要哪些外部服务"** ────────────
	//
	// 为什么非有不可：上面那一次（`requiredServices`）跑在**起跑那一刻**，而真实事故里
	// 用户给的是**待 clone 的空目录** —— 那一刻 `deps.ProbeServices` 一路都探不到
	// （`package.json` 还没被 clone 进来）。"再探一次"这件事**以前从来没有人做**，
	// 于是"这个工程要 MySQL / Redis"这句话**永远没有机会进到模型眼前**。
	//
	// 时机由观察者负责（它的第一拍是立刻、之后每 `scope_poll_s` 一拍；工具跑完还会
	// `nudge` 一次）：**源码真的落地了**（`requiredServicesLanded`：root 或常见子目录里
	// 出现构建标记）才真去探 —— 探测里那几次 `RGlob`（Spring 配置）在 `node_modules`
	// 那种体量上每 15 秒跑一次是不可接受的。
	//
	// ⚠ 它是**构造参数**而不是一个 `Set…` 方法：`StartScopeWatcher` 内部立刻
	// `go watcher.run()`，而 `run()` 的退出条件是"两条探针**各自**收工"。晚装的话第一拍
	// 会看到 `requiredProbe == nil` 并据此判"这一路收工"，一旦主探针同一拍也探到非空，
	// `run()` 当场退出 ⇒ **第二条探针永远等不到那一拍**（第一版就是这么写的，判据当场抓住）。
	//
	// **不传 ⇒ 这一路一次都不跑**（单测 / CLI / 金标走这条）⇒ 既有行为零变化。
	watcher := StartScopeWatcher(session, func() []*pyjson.Object {
		return opts.Intake.SiblingRepos(scopeRoot)
	}, func() []*pyjson.Object {
		if !requiredServicesLanded(opts.Intake.DetectFS, scopeRoot) {
			return nil
		}
		return requiredServicesObjects(CollectRequiredServices(scopeRoot, opts.Intake, opts.Deps))
	})
	// v0.56.84：把"实测现实"那本台账的原料挂给观察者（**引擎自己的观测**，不是模型的话）：
	// 项目根 + **只读文件系统问法**（`opts.Intake.DetectFS` 就是 `SiblingRepos` 用的那一份，
	// 不另造第二份读盘面）。终局对账据此查"源码到底到了没有"。
	// **不挂**（`DetectFS` 为 nil 的装配）⇒ 源码那条判不出来 ⇒ 走"无法判定"如实说。
	if watcher != nil {
		watcher.SetRealitySources(profile.Root, opts.Intake.DetectFS)
	}
	// 给**工具观察接缝**留一个句柄：`observeToolResult` 每跑完一次工具就顺手叫醒它一次
	// （只做加速、不承担判断 —— 判断节奏全在 watcher 里，于是"只推一次"只有一个落点）。
	session.AttachScopeWatcher(watcher)
	if watcher != nil {
		// **随会话结束而停**（硬要求①）：`Stop` 幂等（`sync.Once`），重复调用安全。
		defer watcher.Stop()
	}
	instance := agent.New(agentDeps, agentCtx, agent.Options{StreamLLM: &stream})

	report, err := instance.Run(session.ID)
	if err != nil {
		return ctx, errorResult(err)
	}
	// 留一份**原始报告**：`ui.RenderReport` 要它（`Result()` 那 5 键 dict 喂不进），
	// 本地（CLI）会话的终局面板靠这一格。
	session.setReport(&report)
	state := string(report.FinalState)
	if session.Cancelled() {
		state = "CANCELLED"
	}
	// ── C（v0.56.79 / v0.56.84）：终局对账 —— **总是在这里跑**（不依赖模型交计划）──────
	//
	// ## v0.56.84：从"看计划文本"改成"**看实测现实**"
	//
	// v0.56.79 比的是"这些单元有没有在**用户批准的计划文本**里被交代过"，不是"它们**到底
	// 有没有被部署**" ⇒ 一份"提到过前端"的计划（真机会话 `sf13a63cf74` 的第 6 步
	// 「【前端】clone https://gitee.com/yudaocode/yudao-ui-admin-vue3」）就能让对账通过，
	// **哪怕前端从来没被部署**。用户原话：「怎么这回又不部署前端了，明明都给我选项卡让我选择了」。
	//
	// 现在由**引擎自己**持有"用户期望 vs 实测现实"的台账（`scopereality.go`），
	// 逐条查三样**硬证据**：源码真的到了吗（不是占位 README）/ 真被构建过吗 /
	// **真的在跑吗**（端口快照 + 已接入组件交叉验证）。三条一条都没做到 ⇒ **顶格报**，
	// **不管计划里提没提过它**；判不出来 ⇒ **如实说"无法判定"**（不许放行、也不许误报）。
	//
	// 模型**绕过不了**：它只提供 `report.Summary` 这段文本，顶格提示由引擎加在它**前面**，
	// 而三样证据（文件系统 / 端口采集器 / 组件清单）模型一个都碰不到。
	//
	// 口径与 `internal/agent/delivery.go::undeliveredUnits` 的①那本台账逐条对齐
	// （**有意为之的第二实现**，理由见 `scopewatch.go` 的 C 段注释：要复用 agent 那份就得
	// 并发写 `agentCtx.SiblingRepos`，而 agent 侧是裸字段读 ⇒ UB；给读侧加同步是硬边界）。
	//
	// 为什么必须顶格：`deployed.json` 的 `last_message` 是 `summary[:400]`（金标钉着，
	// `src/**` 按 D52 不能动），真实事故里被截掉的恰好是结论结尾那段"未完成项"。
	// 空 ⇒ **一个字都不加**（既有路径逐字节不变）。
	if watcher != nil {
		// 终局这一刻的后台进程快照（引擎登记过的常驻进程）——"在跑"的第二条证据。
		watcher.SetBackgroundPids(ctx.BgPids)
	}
	summary := report.Summary
	if watcher != nil {
		// v0.56.99（P1-⑤）：**终局这一刻再探一次交付面** —— `observed` 原本冻结在首拍，
		// 于是同一份现场报出来的「N 个交付单元」取决于轮询与 agent 谁先跑（计数不可复现）。
		// 见 `scopeWatcher.RefreshObserved` 的注释。
		watcher.RefreshObserved()
		summary = scopeTerminalSummary(session, watcher, report.Summary)
	}
	// v0.56.99（P0-②）：**这一份就是用户看到的结论**，所以会话记录也得写成它
	// （口径与"什么时候写"见 `recordTerminalSummary` 的注释）。
	//
	// 改前：`sessions.summary` 是 agent 在 `mark_done`/`escalate` 里写的那一份
	// （**不含** web 层的两条顶格提示），而 `deployed.json` 的 `last_message` 用的是
	// **下面这份** ⇒ 同一次会话，「会话记录」说 `修复完成并验证通过`、
	// 「我的项目」那张卡说 `⚠ 未完成：…`，用户按前者判断"成功了"。
	recordTerminalSummary(db, session.ID, summary, &report)
	// v0.56.99（P0-③）：本次交付**算不算完成** —— 两本台账任一说"没到齐"就不算：
	//   - `report.Undelivered` 非空 ⇒ 模型那本台账（`agent/delivery.go::undeliveredUnits`）说了话；
	//   - `summary != report.Summary` ⇒ 观察者那本台账（`scopeTerminalSummary`）加了话。
	// 它决定 `deployed.json` 的 `last_result` 记 `ok` 还是 `partial`。
	incomplete := terminalIncomplete(&report, summary)
	result := pyjson.NewObjectFrom(
		pyjson.F("state", state),
		pyjson.F("summary", summary),
		pyjson.F("iterations", report.Iterations),
		pyjson.F("tool_calls", len(report.ToolCalls)),
		pyjson.F("project", sessionDoneFacts(&agentCtx.Project)),
		// v0.56.70（用户第 2 条）：编排声明层的证据（镜像 + 由镜像认出的技术栈）
		pyjson.F("stack_evidence", evidence.Object()),
	)
	// v0.56.78（用户报的「打开应用打开的是后端 API 48080」）：终局也带上访问点 ——
	// 界面那张成功卡与报告按钮优先读 `access_points`（前端类排第一由前端排）。
	// **空则不加键**（既有路径零行为变化）；`project` / `facts` / `endpoints` 一个字都不动。
	if points, present := accessPointsField(session); present {
		result.Set("access_points", points)
	}
	if len(ctx.BgPids) > 0 {
		result.Set("background_pids", pyjson.AsList(ctx.BgPids))
	}
	// v0.56.43（用户报的「本地部署的项目启动/停止/日志都不好使」）：会话结束是**唯一**能拿到
	// "真实端口 / 真的启动命令 / 启动脚本"的时刻 —— 把事实回填进「我的项目」。
	// 参考实现在 `mission == "bringup"` 且整段 `with contextlib.suppress(Exception)` 下做。
	//
	// ⚠ **只有 Web 那条路做**（`BackfillEnabled`；参考实现里 CLI 的 `_run_diagnose` 不做）——
	// 这是"哪些形态会写 `deployed.json`"的**唯一**开关，显式写在装配输入里。
	if session.Mission == "bringup" && opts.BackfillEnabled {
		backfillSafely(opts.Backfill, BackfillInput{
			Project: &agentCtx.Project,
			Profile: profile,
			State:   state,
			// ⚠ 传的是**加了缺口提示的那一份**（不是 `report.Summary`）：
			// `deployed.json` 的 `last_message` 就是它截前 400 字符 ⇒ 缺口提示必须从这里进去，
			// 否则"顶格"只顶在返回给前端的 payload 上，用户下次打开「我的项目」又看不见了。
			Summary:   summary,
			SessionID: session.ID,
			Location:  session.Location,
			// v0.56.99（P0-③）：交付没到齐 ⇒ `last_result` 记 `partial`，不记 `ok`。
			Incomplete: incomplete,
			// v0.56.70（用户第 2 条）：镜像也要落进登记表 —— 否则卡片有数、
			// 「我的项目」详情卡的「镜像」照旧空（`index.html` 那一行读 `row.images`）。
			Images: evidence.Images,
			// v0.56.96（在册缺陷④）：本会话**接入的组件清单**（取终局那一刻的，
			// 不是 `agent.New` 之前那份快照）—— 回填靠它才知道"哪个 cwd 算哪个组件"。
			Components: session.Components(),
			// v0.56.107（在册缺陷③）：本会话**真跑通过**的访问点 —— 健康目标里只有
			// 基础设施时（LabSystem 的 compose 只有 mysql/redis），登记表的入口端口靠这一格
			// 才知道真实入口是 80 / 8080，而不是 MySQL 的 3307。
			AccessPoints: session.accessPointsOrNil(),
		}, db)
	}
	return ctx, result
}

// runJiuwenSession keeps the owning deployment session alive while the four
// Agent graph performs intake, dependency planning/deployment, diagnosis, and
// verification. The legacy Go agent must not run beside it: two agents writing
// the same worktree produced duplicate approvals and let the Go agent ask for
// a repository URL while IntakeScout was already cloning it.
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

	evidence := stackEvidence(opts, profile)
	state := "ESCALATE"
	if status.WorkflowComplete && status.ProjectVerdict == "healthy" {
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

// stackEvidence 是**编排声明层（L2）**的证据采集（用户第 2 条）。
//
// 数据源两条，都是现成的：
//   - compose 的 `image:` —— 复用 `selfcheck.ComposeFacts` 的**第二个返回值**
//     （`internal/selfcheck/facts.go:39`；`run.go` 的自检那一段本来就在用它算端口）；
//   - Dockerfile 的 `FROM` —— 复用 `intake.ImageKind` 的同一张表（`internal/intake/envreq.go:108`）。
//
// **失败档一律"空证据"**（文件不在 / 没写 `image` / YAML 坏 / 路径空）：这一层是"锦上添花"，
// 读不到就不填，绝不硬猜 —— 与 `selfcheck.ComposeFacts` 的失败口径一致。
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

// dockerfileImages 读 Dockerfile 的 `FROM` 基础镜像（**只看文件在不在、读不读得到**；
// 认不认得出组件由 `stackid` 的白名单决定 —— 与 `intake.ParseDockerfiles` 同一口径）。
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

// cancelledResult 是**准备阶段被叫停**时的终局回报（v0.56.72）。
//
// 形状与正常收尾一致（同一批键），`state=CANCELLED` —— 前端据此画「已停止」并把
// 「继续 / 再跑一轮」摆出来（治 B10）；文案如实说明"在准备阶段就停下了、没开始改动项目"。
func cancelledResult() *pyjson.Object {
	return pyjson.NewObjectFrom(
		pyjson.F("state", "CANCELLED"),
		pyjson.F("summary", "已按你的请求停止（在准备阶段就停下了：还没有开始改动项目）"),
		pyjson.F("iterations", 0),
		pyjson.F("tool_calls", 0),
	)
}

// recordStarted 在**准备阶段一开始**就写下会话行（v0.56.99，审计链）。
//
// 与 `recordCancelled` / `recordBlocked` 用的是同一套键（`stack` / `stacks`）与同一个写入原语：
// `store.EnsureCreated`（已存在时只改写"这次会话是什么"的几格，不打回初始态）——
// 因为 `agent.Run` 那一次建行总会撞上同一个 id，而它带来的 `env` 的事实必须仍然落得下去。
//
// 失败不阻断：库里没有这一行，会话照跑（这是记审计，不是闸门）。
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
		// 健康目标的**端口**落到会话行里（v0.56.132）：回滚之后要能回答
		// 「这些端口还有人在听吗」，而这件事只有这一刻知道 —— `profile` 不落库，
		// 会话结束后就再也推导不出来了。只存端口：其它字段回滚阶段用不上。
		pyjson.F("health_ports", healthPortsOf(profile.HealthTargets)),
		// v0.56.134：端口之外还留**路径** —— 回滚后端口能连上时，靠它能问清"是这套服务还在跑，
		// 还是别人占了这个端口"。只存判定要用的两样（端口 + 路径），别把整个 profile 塞进库。
		pyjson.F("health_targets", healthTargetsPayload(profile.HealthTargets)),
	))
}

// healthPortsOf 从健康目标里挑出**宿主端口**（去重、保序、跳过 expose）。
//
// 为什么要跳过 `origin=expose`：那种端口只在容器网络里可达，宿主机上本来就连不上，
// 拿它去判"还有没有人在听"会得到一个永远正确、也永远没用的"没人听"。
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

// healthTargetsPayload 把健康目标折成 [{"port":..,"path":"..","origin":".."}]（v0.56.134）。
//
// 与 healthPortsOf 的分工：端口那一份给**只认端口**的旧逻辑兜底（v0.56.132 的会话没有
// health_targets 时仍能探），这一份给**带复核**的新逻辑用。没有 port 的目标（纯 k8s 资源、
// 无端口的 systemd 单元）在这里没有可问的东西，跳过 —— 它们由容器/进程那一路去核验。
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

// recordCancelled 把"准备阶段被叫停"的会话也写进历史（v0.56.72）。
//
// 为什么要写：库行是 `agent.Run` 第一句 `Store.Create` 写的，而准备阶段（clone / 环境采集 /
// 依赖编排 / 自检）全在它前面 ⇒ 这段时间被叫停的会话**一条记录都没有**：既不在「进行中」
// （活会话表里是有的，但侧栏是按库行现算的），也不在「历史」⇒ 界面上凭空消失。
// 被自检挡住那条路早就有 `recordBlocked` 兜着，这里补上同类的一笔（失败不阻断收尾）。
//
// v0.56.99：这一笔现在多半是**改写**而不是新建 —— 准备阶段一开始 `recordStarted` 就写过行了
// （同一扇窗口的根治），所以这里也必须走 `EnsureCreated`（`Create` 撞 id 会整句失败）。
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

// sessionDoneFacts 是**终局回报**里那一格 `project`（v0.56.59 修的一处**迁移保真度 bug**）。
//
// 参考实现的两个分支用的是**两份不同的**事实：
//
//	`app.py:706`（被自检阻断那条）→ `facts_of(profile)`   —— 接入那一刻的
//	`app.py:727`（**成功**那条）    → `facts_of(ctx.project)` —— agent 刷新之后的
//
// Go 侧原来两处都写 `intake.FactsOf(profile)`，而 `profile` 是 `PrepareProject` 的返回值、
// **全程没被重新赋值**（刷新后的那份在 `agentCtx.Project`，由
// `internal/agent/actions.go` 的 `_refresh_project_facts` 写回）。
//
// 后果是**用户看得见**的：终局 payload 会覆盖前端 live 的 `project_facts`
// （`index.html` 的 `Object.assign({}, S.project, p.project)`）⇒ **当场那张成功卡**显示的是
// "接入时空目录"的旧事实（部署方式/技术栈 `unknown`、端口 0），而**刷新页面或从历史打开反而是对的**
// （历史走库里落的那份 payload —— 那是刷新后写的）。
//
// 抽成函数只为一件事：让"用的是哪一份事实"**可被单测钉住**（见 `run_internal_test.go`）。
func sessionDoneFacts(project *models.ProjectProfile) *pyjson.Object {
	return intake.FactsOf(project)
}

// backfillSafely 复刻参考实现那句 `with contextlib.suppress(Exception): self._backfill_deployed(...)`。
//
// **登记失败不影响部署**：会话结论已经拿到了，回填只是让「我的项目」那条记录更完整
// （参考实现的注释也是这个意思："落库失败不影响流程"）。所以这一层吞掉 panic 与 error。
//
// ⚠ **装配缺口别指望这里看得见**：`BackfillDeps.Require()` 会 panic，被这一层吞掉 ——
// 那是**故意的**（真机上一次回填失败不该把已经跑完的部署打成 ERROR）。装配的判据在
// `internal/web/assembly_test.go`（逐项非 nil）与 `TestBackfillWritesRealDeployedJSON`
// （真写一次 `deployed.json`）里，那两条不经过这个吞异常的壳。
func backfillSafely(deps BackfillDeps, input BackfillInput, db *store.Store) {
	defer func() { _ = recover() }()
	if db != nil && deps.Commands == nil {
		// 参考实现：`store = getattr(ctx, "store", None)` —— 会话库在这一层是
		// **按会话**注入的（装配期还没有会话，所以 `System.Backfill.Commands` 是 nil）。
		deps.Commands = func(sessionID string) ([]*pyjson.Object, error) {
			return db.Commands(sessionID)
		}
	}
	_, _ = BackfillDeployed(deps, input)
}

// projectReadyPayload 是 `project_ready` 那条事件（**键序是契约**：前端起始卡片直接读）。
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
	// v0.56.78：`access_points`（与 `endpoints` 同形 + `kind` 粗分类）**只在非空时才加** ——
	// 采集器没启用（CLI / 金标 / 单测）或一个端口都没有 ⇒ 这个键**根本不出现**，
	// 于是既有的 `project_ready` 逐字节不变（这条事件**没有任何金标**，但"零行为变化"
	// 仍然是纪律：见 `tests`/`docs/dev/go-architecture.md` §10.4 第 75 条）。
	if points := session.accessPointsOrNil(); points != nil {
		payload.Set("access_points", points)
	}
	return payload
}

// accessPointsField 取终局 payload 里那一格 `access_points`（**空 ⇒ 不加键**）。
//
// 照 `stack_evidence` 的先例（`stackevidence_internal_test.go` 数的是它出现 2 处的
// **源码级守卫**，本函数**不去动那个计数**）：新顶层键只在有值时出现，既有的
// `project` / `facts` 一个字都不动。
func accessPointsField(session *LiveSession) (any, bool) {
	if points := session.accessPointsOrNil(); points != nil {
		return points, true
	}
	return nil, false
}

// recordBlocked 把"被自检挡住"的会话写进历史（`_record_blocked`；落库失败不影响流程）。
//
// v0.56.99：写入原语改成 `EnsureCreated` —— 准备阶段一开始 `recordStarted` 就写过行了，
// `Create` 撞同一个 id 会整句失败（那一格的 payload / project_root 就更新不了）。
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

// recordTerminalSummary v0.56.99（P0-②）：把**用户真正看到的那份终局摘要**写回会话记录。
//
// 为什么要在 web 层再写一次：`sessions.summary` 是 agent 在 `mark_done` / `escalate`
// 里写的，而两条顶格提示里有一条 —— 观察者那本台账（`scopeTerminalSummary`）——
// **只有 web 层算得出来** ⇒ 不补这一笔，同一次会话的「会话记录」与「我的项目」那张卡
// 就是两份互相矛盾的结论（历史事故：前者说 `修复完成并验证通过`、后者说 `⚠ 未完成：…`）。
//
// 什么时候写（**两本台账任一说"没到齐"就写一次**）：
//   - `summary != report.Summary` ⇒ 观察者那本说了话；
//   - `len(report.Undelivered) > 0` ⇒ 模型那本说了话。
//
// 后者**看似多余**（agent 那条路自己也把提示写进会话记录了）—— 留着是为了让
// **"会话记录 == 用户看到的结论"成为 web 层的不变式**，而不是依赖 agent 那一格的写法：
// 两处文本在"缺摘要"时并不相同（记录用友好兜底 `修复完成并验证通过`、报告改用
// `verify_probe` 的输出），重复写同文本也无害。
//
// **两本台账都没说话 ⇒ 一个字都不动**（既有路径零行为变化：`mark_done` 缺摘要时那句
// 友好兜底是被金标钉着的口径，无条件覆盖会把它冲掉）。
// 落库失败不影响流程（与 `recordBlocked` 同口径）。
// recordHealthBaseline 把「会话结束时这些端口通不通」写进 `facts.health_baseline`（v0.56.135）。
//
// 为什么在收尾而不是在起跑：基线要描述的是**部署跑完之后**的现场 —— 起跑时这些端口
// 大多还没被占用（服务还没起来），记下来的基线会把"部署成功"一律写成"不通"。
//
// 为什么容错到"什么都不做"：这是记账，不是闸门（与 v0.56.126 的 `persistTerminalState` 同一条纪律）。
// 读不到库、没有目标、探测没结果、写库失败 —— 都只是这一次没留下证据，回滚那边会退回"基线未知"的措辞。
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

// RecordHealthBaselineForTest 只是把 `recordHealthBaseline` 露给外部测试包用（`web_test`）。
//
// 为什么需要它：这条路径的输入是「探测函数」，而探测在测试里必须是假的（不许连真端口），
// 输出又落在一个真实 sqlite 文件里 —— 只能从包外驱动。
func RecordHealthBaselineForTest(home, sessionID string, reach func([]rollback.Target) map[int]string) {
	recordHealthBaseline(home, sessionID, reach)
}

// persistTerminalState 把「这次会话真的结束了」写进 sessions.state（v0.56.126，架构审查 R4）。
//
// 为什么需要：agent 只写它自己那 11 态；三条 worker 结局里只有 `CANCELLED`（`recordCancelled`）
// 与 `BLOCKED`（`recordBlocked`）有专门函数写库，**`ERROR` 从来没落过盘** —— `runSessionSafely`
// 的 panic 兜底、`errorResult` 的准备阶段失败都只回结果、不碰库。后果是那条会话在库里停在
// `DIAGNOSE`：界面把它当「诊断中」、`internal/gc` 永远不回收它的目录、`bg_pids.json` 里的
// 残留也永远不清理。
//
// 判据：
//   - 只有 `sessionstate.Terminal` 的值才写 —— 非终态由 agent 自己负责，这里不抢；
//   - 找不到行时 UPDATE 是空操作（准备阶段就失败、`recordStarted` 还没写行）：**不凭空造行**，
//     那种会话由 `gc.PruneOrphanDirs` 的年龄闸门兜（v0.56.101）。
//   - 落库失败不影响收尾（与 `recordBlocked` 同一条口径：这是记账，不是闸门）。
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

// terminalIncomplete v0.56.99（P0-③）：本次终局的**交付对账**有没有说"没到齐"。
//
// 两本台账（**有意为之的第二实现**，理由见 `scopewatch.go` 的 C 段注释）任一说"没到齐"
// 即不完整 —— 消费方是 `BackfillInput.Incomplete`（把 `last_result` 从 `ok` 降成 `partial`）：
//   - 模型那本：`report.Undelivered` 非空（`agent/delivery.go::undeliveredUnits` 的原样快照）；
//   - 观察者那本：`scopeTerminalSummary` 改写过终局摘要（`summary != report.Summary`）。
func terminalIncomplete(report *agent.Report, summary string) bool {
	if report == nil {
		return false
	}
	return len(report.Undelivered) > 0 || summary != report.Summary
}

// resumeInfo 复刻 `resume_info=(f"上次会话 {id} 的状态为 {state}；结论: {summary[:600]}")`。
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

// errorResult 复刻 `except Exception` 那条：`{"state":"ERROR","summary":f"{type(exc).__name__}: {exc}"}`。
func errorResult(err error) *pyjson.Object {
	return pyjson.NewObjectFrom(
		pyjson.F("state", "ERROR"),
		pyjson.F("summary", pythonErrorText(err)),
	)
}

// pythonErrorText 复刻 `f"{type(exc).__name__}: {exc}"`（能自报名字的错误优先）。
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

// auditStoreAdapter 把 `*store.Store` 接到 `tools.AuditStore`（返回的 error 吞掉：
// 参考实现里审计落库失败不该打断一次已经跑完的修复 —— 与 `internal/agent` 的
// `storeAdapter` 同一条口径）。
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

// 下面三个是 `tools.CommandAudit`（v0.56.164，候选 ⑪）：开跑先落一行、结束回填、没起来就撤。
// 有它们在，一条卡住的命令在 `commands` 里就是"看得见的 NULL"，而不是查无此行。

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

// logLineSink 把事件总线接到 `tools.EventSink`（`log_line`）+ `tools.StateWarner`
// （`state_warning`，v0.56.103 P2-⑦ 判据①）。
//
// payload 形状照抄参考实现：`{"line": str(raw).rstrip("\n")[:2000]}`（`tools/builtin.py`）。
type logLineSink struct{ bus *events.Bus }

func (s logLineSink) EmitLogLine(line string) {
	if s.bus == nil {
		return
	}
	s.bus.Emit(events.NewEvent("log_line", pyjson.NewObjectFrom(pyjson.F("line", line))))
}

// EmitStateWarning 让**工具面**也能推 `state_warning`（v0.56.103）。
//
// 为什么让工具面自己推、而不回到 agent 层（那儿有现成的 `refreshProjectFacts` 先例）：
// 事故里"形态变了"这件事**只有工具面当场知道**（`verify_probe` 现读一次盘才发现），
// agent 层看不到；且 agent 金标把每一次 `Emit` 都逐笔记进 `calls` 台账，回到 agent 层
// 会动到 12 条 `mark_done` 用例的期望。工具面推则是**可选接口 + 类型断言**：
// 没实现这一面的装配（`agent.System` 的 `Events: nil`、金标假件）一个字节都不变。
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

// envModels 把 `envfingerprint.Fingerprint` 折成 `models.EnvFingerprint`
// （两个结构体是**两层各自的公共类型**，不做别名 —— 这里显式逐字段映射）。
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

// pyTruthyDefault 复刻 `section.get(key, fallback)` + `if <value>`：**键缺席**用默认值，
// 键在但假值就走假值那一支（与 `_run` 里 `sc_cfg.get("enabled", True)` 同款）。
func pyTruthyDefault(value any, fallback bool) bool {
	if value == nil {
		return fallback
	}
	return pyTruthy(value)
}

// joinTitles 复刻 `"；".join(m["title"] for m in payload["manual"])`。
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

// randomHex 是 `uuid.uuid4().hex[:N]` 的替身（会话 id / req_id 的随机源）。
//
// 用 `crypto/rand`：会话 id 进库、进会话目录名，**跨进程不许撞**（拿一个自造 PRNG
// 顶替随机源 = 长跑引擎里迟早出现两条会话同名）。
func randomHex(count int) string {
	buffer := make([]byte, (count+1)/2)
	if _, err := rand.Read(buffer); err != nil {
		// 随机源坏了：**响亮**退化成一个可辨认的前缀（绝不静默返回同一个 id）。
		return "0badc0de" + strings.Repeat("0", max(0, count-8))
	}
	return hex.EncodeToString(buffer)[:count]
}
