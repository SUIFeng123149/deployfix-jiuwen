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

var (
	ErrNetworkGateClosed    = GatesClosedError{What: "LLM 对话", Envs: []string{EnvAllowNetwork}}
	ErrWriteGateClosed      = GatesClosedError{What: "写会话目录", Envs: []string{EnvAllowWrite}}
	ErrSubprocessGateClosed = GatesClosedError{What: "回滚的 compose down", Envs: []string{EnvAllowSubprocess}}
)

// SystemOptions 生产装配里"由调用方决定"的部分。
type SystemOptions struct {
	GateEnv func(string) string
	Config  map[string]any
	// SessionDir 会话目录（`transcript.jsonl` 落在这里）。
	SessionDir string
	Events     *events.Bus
	CtxEvents  *events.Bus
	SessionDB  string
	Registry   Registry
	Store      Store
	Chat       ChatFunc
	Verdict    ChatFunc
	Cancel     <-chan struct{}
}

func System(opts SystemOptions) Deps {
	getenv := opts.GateEnv
	if getenv == nil {
		getenv = os.Getenv
	}

	intakeDeps := intake.System(intake.SystemOptions{GateEnv: getenv})
	composeDeps := compose.System(compose.SystemOptions{GateEnv: getenv})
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
		RefreshFacts: func(project models.ProjectProfile) (models.ProjectProfile, *pyjson.Object, error) {
			updated, err := intakeDeps.RefreshFacts(&project)
			if err != nil {
				return models.ProjectProfile{}, nil, err
			}
			if updated == nil {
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

func loadedConfig(explicit map[string]any) (map[string]any, error) {
	if len(explicit) > 0 {
		return explicit, nil
	}
	return config.LoadConfig(config.ConfigPathOf(nil))
}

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
		gateway.Cancel = cancel
		return gateway.Chat(messages, options)
	}
}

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

func composeWithFile(base []string, composeFile *string) []string {
	if composeFile == nil {
		return compose.WithFile(base, "")
	}
	return compose.WithFile(base, *composeFile)
}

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

func randomHex() string {
	buffer := make([]byte, 16)
	if _, err := rand.Read(buffer); err != nil {
		panic("agent: 随机源不可用：" + err.Error())
	}
	return hex.EncodeToString(buffer)
}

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

type nilSnapshotForSmoke struct{}

func (nilSnapshotForSmoke) RollbackFiles() []string { return nil }

func ProbeWriteSentinels() (int64, int64, int64) {
	return ExternalCalls(), NetworkCalls(), WriteCalls()
}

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
