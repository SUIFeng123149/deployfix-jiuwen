package agent

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"time"

	"deployfix/src/internal/compose"
	"deployfix/src/internal/config"
	"deployfix/src/internal/envfingerprint"
	"deployfix/src/internal/events"
	"deployfix/src/internal/intake"
	"deployfix/src/internal/kb"
	"deployfix/src/internal/llm"
	"deployfix/src/internal/models"
	"deployfix/src/internal/proc"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/store"
	"deployfix/src/internal/tools"
)

// ── 生产装配（每一个注入点都接真实现；能碰机器的原语全挂闸门 + 落痕哨兵）──────

// ErrNetworkGateClosed / ErrWriteGateClosed / ErrSubprocessGateClosed 是**原语层**交回的
// error（业务层第一次判定在 `Run` / `PerformRollback` 的进门第一步）。
var (
	ErrNetworkGateClosed    = GatesClosedError{What: "LLM 对话", Envs: []string{EnvAllowNetwork}}
	ErrWriteGateClosed      = GatesClosedError{What: "写会话目录", Envs: []string{EnvAllowWrite}}
	ErrSubprocessGateClosed = GatesClosedError{What: "回滚的 compose down", Envs: []string{EnvAllowSubprocess}}
)

// SystemOptions 生产装配里"由调用方决定"的部分。
type SystemOptions struct {
	// GateEnv 读闸门环境（nil → `os.Getenv`）。单测/验收传"全空"以**只跑闸门关着的那条路**。
	GateEnv func(string) string
	// Config 已加载的配置（nil → 调用时 `config.LoadConfig`）。
	Config map[string]any
	// SessionDir 会话目录（`transcript.jsonl` 落在这里）。
	SessionDir string
	// Events Agent 自己的事件总线（nil → 新开一条空总线）。
	Events *events.Bus
	// CtxEvents `ctx.events`（nil → 与 Events 同一条）。
	CtxEvents *events.Bus
	// SessionDB 会话库路径（nil → 数据目录下的 `sessions.db`）。
	SessionDB string
	// Registry 工具注册中心（nil → 生产默认注册表 + 生产 `tools.Deps`）。
	Registry Registry
	// Store 会话落库（nil → `internal/store` 的惰性适配器）。
	Store Store
	// Chat 主对话原语（nil → `internal/llm` 的生产网关，**挂网络闸门**）。
	Chat ChatFunc
	// Verdict 终局判定原语（nil → `internal/llm` 的生产网关，retries=1 / 超时上限 60s）。
	Verdict ChatFunc
	// Cancel 取消信号（v0.56.109，架构审查 P0-①）；nil = 永不取消。
	//
	// 生产由 web 层按会话装配（`session.cancelSignal()`，就是那个点「停止」时 close 的通道）。
	// 它一路传到 `llm.Gateway.Cancel`，于是**在途的那次出网**能被掐掉；不设时一切照旧。
	Cancel <-chan struct{}
}

// System 是**生产用**的 `Deps`（19 个注入点全部接上真实现）。
//
// **P3 第十四块之后一处"未迁移"都不剩**：`RefreshFacts` 接 `intakeDeps.RefreshFacts`
// （判据层早就迁完，缺的只是这一行）、`HarvestCase` / `HarvestIndex` 接
// `internal/kb` 的**写面**（`kb.HarvestSystem`：真写 `kb.db`，闸门
// `DEPLOYFIX_KB_ALLOW_WRITE`，默认关）。参考实现那两处本来就捕一切异常只发
// `state_warning`，所以"KB 不可用"仍然只是"这一步没成"，不影响本次修复的结论
// （`actions.go` 的 `refreshProjectFacts` / `harvestCase` 一个字都没改）。
func System(opts SystemOptions) Deps {
	getenv := opts.GateEnv
	if getenv == nil {
		getenv = os.Getenv
	}

	intakeDeps := intake.System(intake.SystemOptions{GateEnv: getenv})
	composeDeps := compose.System(compose.SystemOptions{GateEnv: getenv})
	// 写面（落案例 + write-through 索引）：只建结构体，**不碰机器**（写连接是惰性的）。
	kbDeps := kb.HarvestSystem(kb.SystemOptions{GateEnv: getenv})

	bus := opts.Events
	if bus == nil {
		bus = events.NewBus()
	}
	ctxBus := opts.CtxEvents
	if ctxBus == nil {
		ctxBus = bus
	}
	emit := funcBusEmit(bus)
	emitCtx := funcBusEmit(ctxBus)

	registry := opts.Registry
	if registry == nil {
		registry = registryAdapter{
			registry: tools.DefaultRegistry(),
			deps: tools.System(tools.SystemOptions{GateEnv: getenv, Events: nil, Config: opts.Config,
				Cancel: opts.Cancel}),
		}
	}
	sessionStore := opts.Store
	if sessionStore == nil {
		// 路径**调用时**解析（`config.APP_DIR` 那种导入期常量会漏掉 `DEPLOYFIX_HOME`
		// 的变化，§10.4 第 18 条）；顺带让 `System()` 本身**一次机器读都没有**
		// （装配守卫只建 Deps、不碰机器）。
		explicit := opts.SessionDB
		sessionStore = &storeAdapter{
			pathOf: func() string {
				if explicit != "" {
					return explicit
				}
				return config.AppDirOf(nil) + "/sessions.db"
			},
			warn: func(text string) {
				emit("state_warning", pyjson.NewObjectFrom(pyjson.F("message", text)))
			},
		}
	}
	chat := opts.Chat
	if chat == nil {
		chat = llmChat(getenv, opts.Config, false, opts.Cancel)
	}
	verdict := opts.Verdict
	if verdict == nil {
		verdict = llmChat(getenv, opts.Config, true, opts.Cancel)
	}

	deps := Deps{
		Chat:     chat,
		Verdict:  verdict,
		UUID:     randomHex,
		Registry: registry,

		Store:   sessionStore,
		Emit:    emit,
		EmitCtx: emitCtx,
		Clock: &Clock{
			Monotonic: func() float64 {
				return float64(time.Now().UnixNano()) / float64(time.Second)
			},
			Sleep: func(seconds float64) {
				time.Sleep(time.Duration(seconds * float64(time.Second)))
			},
			// v0.56.109（架构审查 P0-①）：重试退避原来是一整段 `time.Sleep`，最长 80 秒
			// 不查取消（四段合计 150 秒）。这里改成分片等待，每片问一次「停了吗」。
			// 片长取 200ms：取消的感知延迟压到人眼察觉不到的量级，轮询本身的开销可忽略。
			SleepUnless: func(seconds float64, cancelled func() bool) bool {
				const slice = llm.CancelPollInterval
				remaining := seconds
				for remaining > 0 {
					if cancelled != nil && cancelled() {
						return false
					}
					step := slice
					if remaining < step {
						step = remaining
					}
					time.Sleep(time.Duration(step * float64(time.Second)))
					remaining -= step
				}
				return !(cancelled != nil && cancelled())
			},
			NowUTCISO: func() string { return time.Now().UTC().Format("2006-01-02T15:04:05Z") },
		},
		FS: gatedFS{gate: getenv},

		ComposeHint: composeHint(composeDeps, getenv),
		// 重新探测项目形态：判据层（`intake.Deps.RefreshFacts`）早就迁完了，这里只是把
		// 它接上 + 叠一次 `facts_of`（参考实现是两句：`self.ctx.project = refresh_facts(...)`
		// 之后才 `facts_of(self.ctx.project)` —— **顺序**进 agent 域金标）。
		RefreshFacts: func(project models.ProjectProfile) (models.ProjectProfile, *pyjson.Object, error) {
			updated, err := intakeDeps.RefreshFacts(&project)
			if err != nil {
				return models.ProjectProfile{}, nil, err
			}
			if updated == nil {
				// 参考实现 `refresh_facts` 永远回一个画像；nil 当"原样"处理，绝不 panic。
				updated = &project
			}
			return *updated, intake.FactsOf(updated), nil
		},
		// 成功路径的两个写面：案例落库（`kb/harvest.py`）+ write-through 索引（`kb/search.py`）。
		HarvestCase: func(input HarvestInput) (*pyjson.Object, error) {
			loaded, err := loadedConfig(opts.Config)
			if err != nil {
				return nil, err
			}
			caseRow, err := kb.HarvestSession(kbDeps, loaded, input)
			if err != nil {
				return nil, err
			}
			return caseRow.Object(), nil
		},
		HarvestIndex: func(caseObj *pyjson.Object) error {
			loaded, err := loadedConfig(opts.Config)
			if err != nil {
				return err
			}
			caseRow, err := kb.CaseFromObject(caseObj)
			if err != nil {
				return err
			}
			_, err = kb.HarvestIndexCase(kbDeps, loaded, caseRow)
			return err
		},

		FindCompose:    intakeDeps.FindCompose,
		ResolveCompose: func() []string { return composeDeps.ResolveCompose(opts.Config) },
		WithFile:       composeWithFile,
		RunSubprocess:  gatedSubprocess(getenv),
		ReadText:       osReadText,
		GateEnv:        getenv,
	}
	return deps.Require()
}

// RollbackSystem 是**回滚**那一层的生产装配（照 `System` 的规矩：原语挂闸门 + 哨兵）。
//
// `snapshot` 是**必填**（会话级对象，不属于进程级装配）——缺它当场 panic 点名
// （`RollbackDeps.Require()`），绝不让"没备份"被当成"没有文件要恢复"。
func RollbackSystem(opts SystemOptions, snapshot SnapshotRollback) RollbackDeps {
	getenv := opts.GateEnv
	if getenv == nil {
		getenv = os.Getenv
	}
	intakeDeps := intake.System(intake.SystemOptions{GateEnv: getenv})
	composeDeps := compose.System(compose.SystemOptions{GateEnv: getenv})
	deps := RollbackDeps{
		Snapshot:       snapshot,
		FindCompose:    intakeDeps.FindCompose,
		ResolveCompose: func() []string { return composeDeps.ResolveCompose(opts.Config) },
		WithFile:       composeWithFile,
		RunSubprocess:  gatedSubprocess(getenv),
		ReadText:       osReadText,
		GateEnv:        getenv,
	}
	return deps.Require()
}

// funcBusEmit 把 `*events.Bus` 折成 `EmitFunc`。
func funcBusEmit(bus *events.Bus) EmitFunc {
	if bus == nil {
		return func(string, *pyjson.Object) {}
	}
	return func(kind string, payload *pyjson.Object) {
		bus.Emit(events.NewEvent(kind, payload))
	}
}

// ── 生产原语（**只在闸门开着时才可能被调到**）──────────────────────────────

// loadedConfig 取"这次会话用的配置"：显式给的优先，否则**调用时**读盘。
//
// 参考实现 `_harvest_case` 用的是 `self.ctx.config`（会话上下文里那一份）；Go 的注入点
// 拿不到 `ctx`，装配里能拿到的就是 `SystemOptions.Config`（与 `llmChat` /
// `ResolveCompose` 同一条口径）。**路径在调用时解析**（不在装配期），否则会漏掉
// `DEPLOYFIX_HOME` 的变化（§10.4 第 18 条）。
func loadedConfig(explicit map[string]any) (map[string]any, error) {
	if len(explicit) > 0 {
		return explicit, nil
	}
	return config.LoadConfig(config.ConfigPathOf(nil))
}

// llmChat 是 `Deps.Chat` / `Deps.Verdict` 的生产实现。
//
// 闸门关着时**进门第一步**就回 `ErrNetworkGateClosed`（点名环境变量 + §10.4 第 55 条）：
// 不碰 HTTP 原语、不读配置、不解析响应，也**不返回**参考实现里"所有 provider 都试过、
// 都失败了"那个汇总 —— 那是"试过、没成"，而我们**一次都没试**。
func llmChat(getenv func(string) string, cfg map[string]any, verdict bool,
	cancel <-chan struct{}) ChatFunc {
	return func(messages []any, schemas []any, stream bool, onDelta func(string)) (llm.Result, error) {
		if GateClosedNetwork(getenv) {
			return llm.Result{}, ErrNetworkGateClosed
		}
		addSentinel(&networkCalls)
		sys := llm.System(llm.SystemOptions{GateEnv: getenv})
		loaded := cfg
		if len(loaded) == 0 {
			var err error
			loaded, err = config.LoadConfig(config.ConfigPathOf(nil))
			if err != nil {
				return llm.Result{}, err
			}
		}
		providers, err := sys.ProvidersFromConfig(loaded)
		if err != nil {
			return llm.Result{}, err
		}
		timeout := llmTimeout(loaded)
		retries := llm.DefaultRetriesPerProvider
		options := llm.ChatOptions{Tools: schemas, Stream: stream, OnDelta: onDelta}
		if verdict {
			if timeout > 60 {
				timeout = 60
			}
			retries = 1
			options = llm.ChatOptions{Temperature: 0}
		}
		gateway := llm.NewGateway(sys, providers, timeout, retries)
		// v0.56.109（P0-①）：把会话的取消通道装到网关上 —— 它管三件事：进门查一次、
		// 每次重试前再查、在途请求靠 context 掐掉（`llm/system.go::systemHTTP.Do`）。
		gateway.Cancel = cancel
		return gateway.Chat(messages, options)
	}
}

// llmTimeout 取 `[llm].timeout_s`（缺失/坏值 → `llm.DefaultTimeout`）。
func llmTimeout(cfg map[string]any) float64 {
	section, ok := cfg["llm"].(map[string]any)
	if !ok {
		return llm.DefaultTimeout
	}
	value, present := section["timeout_s"]
	if !present {
		return llm.DefaultTimeout
	}
	if parsed, ok := floatValue(value); ok {
		return parsed
	}
	return llm.DefaultTimeout
}

// registryAdapter 是 `Registry` 的生产实现（生产默认注册表 + 生产 `tools.Deps`）。
type registryAdapter struct {
	registry *tools.ToolRegistry
	deps     tools.Deps
}

func (r registryAdapter) Schemas() []any { return r.registry.Schemas() }

func (r registryAdapter) Execute(name string, args *pyjson.Object, ctx *Context) tools.ToolResult {
	return r.registry.Execute(r.deps, name, args, ctx.toolContext())
}

// gatedFS 是 `FS` 的生产实现：写闸门关着时一次都不写盘（哨兵恒 0）。
type gatedFS struct {
	gate func(string) string
}

func (g gatedFS) OpenAppend(path string) (File, error) {
	if GateClosedWrite(g.gate) {
		return nil, ErrWriteGateClosed
	}
	addSentinel(&writeCalls)
	handle, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o644)
	if err != nil {
		return nil, err
	}
	return &osFile{handle: handle}, nil
}

type osFile struct{ handle *os.File }

func (f *osFile) Write(text string) error {
	_, err := f.handle.WriteString(text)
	return err
}

func (f *osFile) Close() error { return f.handle.Close() }

// gatedSubprocess 是 `Deps.RunSubprocess` 的生产实现（回滚的 compose down）。
func gatedSubprocess(getenv func(string) string) func(argv []string, cwd string, timeoutSeconds int) (int, string) {
	return func(argv []string, cwd string, timeoutSeconds int) (int, string) {
		if GateClosedSubprocess(getenv) {
			return -1, ErrSubprocessGateClosed.Error()
		}
		addSentinel(&externalCalls)
		if len(argv) == 0 {
			return -1, ""
		}
		timeout := time.Duration(timeoutSeconds) * time.Second
		if timeoutSeconds <= 0 {
			timeout = 300 * time.Second
		}
		result, err := proc.RunText(argv, proc.Options{Dir: cwd, Timeout: timeout})
		if err != nil || result == nil {
			return -1, ""
		}
		return result.ReturnCode, result.Stderr
	}
}

// composeWithFile 是 `Deps.WithFile` / `RollbackDeps.WithFile` 的生产实现。
//
// `nil` = 参考实现里的 `None`（不加 `-f`；`compose.WithFile` 收空串即不加）。
func composeWithFile(base []string, composeFile *string) []string {
	if composeFile == nil {
		return compose.WithFile(base, "")
	}
	return compose.WithFile(base, *composeFile)
}

// composeHint 是 `Deps.ComposeHint` 的生产实现。
//
// 参考实现里 `_compose_command_hint` 捕一切异常 → `""`（探测失败不影响会话）；
// Go 侧如实照抄那一档：**子进程闸门关着 → `""`**（`compose.System` 的生产探测
// 自己挂同一道闸门，连 `http`/进程原语都不会碰）。
func composeHint(composeDeps compose.Deps, getenv func(string) string) func() string {
	return func() string {
		if GateClosedSubprocess(getenv) {
			return ""
		}
		probe, err := composeDeps.ProbeCompose(compose.ProbeOptions{})
		if err != nil || len(probe.Cmd) == 0 {
			return ""
		}
		version := ""
		if probe.Version != "" {
			version = "｜" + probe.Version
		}
		return joinStrings(probe.Cmd, " ") + "（" + probe.Label + version + "）"
	}
}

// osReadText 是 `Deps.ReadText` 的生产实现（回滚读 `bg_pids.json`）。
func osReadText(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return proc.DecodeUTF8Replace(data), nil
}

// randomHex 是 `Deps.UUID` 的生产实现（`uuid.uuid4().hex` 的等价物：32 hex）。
func randomHex() string {
	buffer := make([]byte, 16)
	if _, err := rand.Read(buffer); err != nil {
		// 随机源坏了是**环境级故障**：绝不返回可预测的会话 id（那会让两个会话撞 id）。
		panic("agent: 随机源不可用：" + err.Error())
	}
	return hex.EncodeToString(buffer)
}

// ── 会话落库适配器（`internal/store` → 本层的 `Store`）────────────────────────

// storeAdapter 把 `*store.Store` 的"返回 error"折成"发一条 state_warning"。
//
// 为什么不让 `Store` 的方法返回 error：参考实现里 `store.*` 抛异常会直接打断会话；
// Go 侧把"落库失败"收在装配层，**不让库坏了吞掉一次已经跑完的修复结论**
// （有意差异，登记在 §13.7 ④）。
type storeAdapter struct {
	pathOf func() string
	warn   func(string)
	db     *store.Store
}

func (s *storeAdapter) handle() *store.Store {
	if s.db != nil {
		return s.db
	}
	opened, err := store.Open(s.pathOf())
	if err != nil {
		s.fail("会话库打开失败（结论仍会照常给出）: " + err.Error())
		return nil
	}
	s.db = opened
	return s.db
}

// Close releases the lazily opened session database. Agent.Run closes stores
// that implement io.Closer so long-lived web workers do not retain one SQLite
// handle per finished session. Clearing s.db also makes a later reuse reopen the
// database instead of touching a closed handle.
func (s *storeAdapter) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	db := s.db
	s.db = nil
	return db.Close()
}

func (s *storeAdapter) fail(text string) {
	if s.warn != nil {
		s.warn(text)
	}
}

// Create 建会话行 —— 走 `EnsureCreated`（**已经存在时改写事实、不打回初始态**）：
// 准备阶段（clone / 环境采集 / 依赖编排 / 自检）一开始 `web.recordStarted` 就会先写一行，
// 到这里这一次建行必然撞上同一个 id；撞上不是错误，但后来这份 payload（`stack` + `env`）
// 必须还是落得下去（v0.56.99，审计链 —— 详见 `store.EnsureCreated`）。
func (s *storeAdapter) Create(sessionID string, projectRoot string, deployMethod string, payload *pyjson.Object) {
	db := s.handle()
	if db == nil {
		return
	}
	if err := db.EnsureCreated(sessionID, projectRoot, deployMethod, payload); err != nil {
		s.fail("会话创建落库失败: " + err.Error())
	}
}

func (s *storeAdapter) SetState(sessionID string, state string, iteration *int) {
	db := s.handle()
	if db == nil {
		return
	}
	if err := db.SetState(sessionID, state, iteration); err != nil {
		s.fail("会话状态落库失败: " + err.Error())
	}
}

func (s *storeAdapter) SetSummary(sessionID string, summary string) {
	db := s.handle()
	if db == nil {
		return
	}
	if err := db.SetSummary(sessionID, summary); err != nil {
		s.fail("会话结论落库失败: " + err.Error())
	}
}

func (s *storeAdapter) SetTokens(sessionID string, usage *pyjson.Object) {
	db := s.handle()
	if db == nil {
		return
	}
	if err := db.SetTokens(sessionID, usage); err != nil {
		s.fail("用量落库失败: " + err.Error())
	}
}

func (s *storeAdapter) SetProjectFacts(sessionID string, facts *pyjson.Object) {
	db := s.handle()
	if db == nil {
		return
	}
	if err := db.SetProjectFacts(sessionID, facts); err != nil {
		s.fail("项目事实落库失败: " + err.Error())
	}
}

func (s *storeAdapter) Commands(sessionID string) []*pyjson.Object {
	db := s.handle()
	if db == nil {
		return nil
	}
	rows, err := db.Commands(sessionID)
	if err != nil {
		s.fail("命令审计读取失败: " + err.Error())
		return nil
	}
	return rows
}

func (s *storeAdapter) Patches(sessionID string) []*pyjson.Object {
	db := s.handle()
	if db == nil {
		return nil
	}
	rows, err := db.Patches(sessionID)
	if err != nil {
		s.fail("补丁审计读取失败: " + err.Error())
		return nil
	}
	return rows
}

// ── 生产装配守卫（`System()` 自检）──────────────────────────────────────────

// SystemSmoke 是装配自检：`System(...)` / `RollbackSystem(...)` 建出来的两张表逐项非 nil
// （装配守卫与真机验收都调它 —— 两处同一份清单，避免"测试自己列一张表"）。
//
// 它**不碰任何机器**：`System` 里所有"惰性"的部分（LLM 网关 / 会话库 / 注册表）
// 都在第一次调用时才构造，而这里只做 `Require()` 的逐项点名。
func SystemSmoke() error {
	deps := System(SystemOptions{GateEnv: func(string) string { return "" }})
	if count := InjectionPointCount(); count != 19 {
		return errors.New("agent: 注入点个数变了（单测/验收的表要同步）")
	}
	_ = deps.Require()
	rollback := RollbackSystem(SystemOptions{GateEnv: func(string) string { return "" }},
		nilSnapshotForSmoke{})
	if count := RollbackInjectionPointCount(); count != 7 {
		return errors.New("agent: 回滚注入点个数变了（单测/验收的表要同步）")
	}
	_ = rollback.Require()
	return nil
}

// nilSnapshotForSmoke 是**只用于装配自检**的空快照（`RollbackSystem` 的形状要求
// 调用方给一个 Snapshot；它不碰机器、也不实现任何业务语义）。
type nilSnapshotForSmoke struct{}

func (nilSnapshotForSmoke) RollbackFiles() []string { return nil }

// ProbeWriteSentinels 是给验收程序读三个落痕哨兵的薄封装（金标/单测直接用导出的
// `ExternalCalls` / `NetworkCalls` / `WriteCalls`）。
func ProbeWriteSentinels() (int64, int64, int64) {
	return ExternalCalls(), NetworkCalls(), WriteCalls()
}

// EnvDictOf 把 `models.EnvFingerprint` 折成 `model_dump()` 形状的保序对象。
//
// 为什么在这里：`internal/envfingerprint` 里的 `Fingerprint.ToDict()` 是**唯一**一份
// 键序事实源（17 格），这里只做一次字段搬运，不重排、不增删。
func EnvDictOf(env models.EnvFingerprint) *pyjson.Object {
	fingerprint := envfingerprint.Fingerprint{
		System:         env.System,
		Machine:        env.Machine,
		Platform:       env.Platform,
		Kernel:         env.Kernel,
		DockerVersion:  env.DockerVersion,
		ComposeVersion: env.ComposeVersion,
		KubectlVersion: env.KubectlVersion,
		HelmVersion:    env.HelmVersion,
		Runtimes:       stringMapObject(env.Runtimes),
		RuntimeExec:    stringMapObject(env.RuntimeExec),
		Tools:          stringMapObject(env.Tools),
		EnvKind:        env.EnvKind,
		DiskFreeGB:     env.DiskFreeGB,
		ProxyEnv:       env.ProxyEnv,
		PortsInUse:     env.PortsInUse,
		FreeMemMB:      env.FreeMemMB,
		CPUCount:       env.CPUCount,
	}
	return fingerprint.ToDict()
}

// stringMapObject 把 Go map 折成保序对象（**按键排序** —— Go 的 map 没有插入序，
// 与 `internal/tools/builtin.go` 同一条登记口径）。
func stringMapObject(source any) *pyjson.Object {
	out := pyjson.NewObject()
	switch typed := source.(type) {
	case map[string]*string:
		keys := make([]string, 0, len(typed))
		for key := range typed {
			keys = append(keys, key)
		}
		sortStrings(keys)
		for _, key := range keys {
			if typed[key] == nil {
				out.Set(key, nil)
				continue
			}
			out.Set(key, *typed[key])
		}
	case map[string]string:
		keys := make([]string, 0, len(typed))
		for key := range typed {
			keys = append(keys, key)
		}
		sortStrings(keys)
		for _, key := range keys {
			out.Set(key, typed[key])
		}
	}
	return out
}
