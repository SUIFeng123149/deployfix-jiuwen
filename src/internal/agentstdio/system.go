package agentstdio

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"sync"
	"time"

	"deployfix/src/internal/capabilities"
	"deployfix/src/internal/config"
	"deployfix/src/internal/intake"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/store"
	"deployfix/src/internal/web"
)

// ── 生产装配 ─────────────────────────────────────────────────────────────────
//
// `System` 把 `Deps` 的 17 个注入点接上。它**不是入口**：机器事实（版本 / 数据目录 /
// 环境 / 三条流）全部由调用方给 —— 入口在 `cmd/deployfix`（它读 `os.Args`，并在
// `agent --stdio` 这一条上直接进本包）。
//
// **三个上游缝里有两个是真实现、一个如实登记未迁移**（§10.4 第 75 条：未迁移要响亮，
// 不要静默降级）：
//
//	真实现：Capabilities（`internal/capabilities`）/ Store（`internal/store`，只读）
//	       / **WorkerFactory（W7 已接线：`internal/web` 的会话执行器，惰性构造）**
//	未迁移：Selfcheck（`web/app.py::_selfcheck_payload`）/ Classify 的上一版
//	       （`intake/intent.py::classify_intent` **P3 第十块已接上真实现**）
//
// `Selfcheck` 未迁移那一份落在**另一条轨道**（`internal/web` / `internal/httpapi`）的文件里 ——
// 按 D29（判据分叉纪律）**不硬接**：造一份平行实现就等于造第二个真相源。

// SystemOptions 生产装配里"由调用方决定"的部分。
type SystemOptions struct {
	// Version 引擎版本（`deployfix.__version__`）；**必填**，空则 panic。
	Version string
	// Stdin / Stdout / Stderr 三条流（nil → `os.Stdin` / `os.Stdout` / `os.Stderr`）。
	//
	// 单测/验收传内存流，于是"喂字节序列 → 断言输出帧序列"与真机走同一条代码路径。
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
	// GateEnv 读闸门环境（nil → `os.Getenv`）。单测传"全空"以只跑闸门关着的那条路。
	//
	// 本层**自己不判**任何闸门（没有危险原语）：它只把同一个读取入口转发给
	// `internal/capabilities` 的生产装配（那三/四道闸门挂在各自的原语上）。
	GateEnv func(string) string
	// Home 数据目录（`config.APP_DIR`；空 → 现算 `config.AppDirOf(nil)`）——`session.list` 的库落点。
	Home string
	// ConfigPath 配置文件（空 → `config.ConfigPathOf(nil)`）。
	ConfigPath string
	// Config 已加载的配置（`run_stdio_agent(config=load_config())` 传进来的那个值）。
	// nil → 调用时现读（`loadConfig`）。
	Config any
	// Capabilities 能力表来源（nil → `internal/capabilities` 的真表，挂它自己的闸门）。
	Capabilities func() any
	// Store 会话清单（nil → `internal/store` 的只读适配器）。
	Store Store
	// WorkerFactory 会话执行器工厂（nil → **生产装配**：`internal/web` 的会话执行器，
	// 惰性构造，见 `webWorkerFactory`）。
	//
	// 为什么要开这个口子：真机验收与单测要能换成假 worker（"一条真会话都不跑"）；
	// 生产路径**必须**是 `internal/web` 那一份（参考实现 `_default_worker_factory` 就是
	// 惰性 import `deployfix.web.app.SessionWorker` —— 同一份代码，没有第二个真相源）。
	WorkerFactory WorkerFactory
}

// System 是**生产用**的 `Deps`。缺必填项当场 panic（响亮，不静默）。
func System(opts SystemOptions) Deps {
	if opts.Version == "" {
		panic("agentstdio: System 需要 Version（Go 侧没有 __version__ 模块级常量，" +
			"引擎版本必须由启动处给；钉一个常量会让每次 bump 都漏一处）")
	}
	getenv := opts.GateEnv
	if getenv == nil {
		getenv = os.Getenv
	}
	stdin := opts.Stdin
	if stdin == nil {
		stdin = os.Stdin
	}
	stdout := opts.Stdout
	if stdout == nil {
		stdout = os.Stdout
	}
	stderr := opts.Stderr
	if stderr == nil {
		stderr = os.Stderr
	}
	configPath := opts.ConfigPath
	if configPath == "" {
		configPath = config.ConfigPathOf(nil)
	}
	home := opts.Home

	provider := opts.Capabilities
	if provider == nil {
		// 惰性：`capabilities.System` 只装缝，真正的探测发生在第一次 `Build`。
		capsDeps := capabilities.System(capabilities.SystemOptions{
			Version: opts.Version,
			Home:    home,
			GateEnv: getenv,
		})
		provider = func() any {
			return capabilities.Build(capsDeps, capabilities.BuildOptions{})
		}
	}
	sessionStore := opts.Store
	if sessionStore == nil {
		explicit := home
		sessionStore = &storeAdapter{pathOf: func() string {
			if explicit != "" {
				return explicit + "/sessions.db"
			}
			// 路径**调用时**解析（导入期常量会漏掉 `DEPLOYFIX_HOME` 的变化，§10.4 第 18 条）。
			return config.AppDirOf(nil) + "/sessions.db"
		}}
	}

	loaded := opts.Config
	workerFactory := opts.WorkerFactory
	if workerFactory == nil {
		workerFactory = webWorkerFactory(webWorkerOptions{
			Version:    opts.Version,
			Home:       home,
			ConfigPath: configPath,
			GateEnv:    getenv,
		})
	}
	deps := Deps{
		Stdin:  stdin,
		Stdout: stdout,
		Stderr: stderr,

		Version:        opts.Version,
		PID:            os.Getpid,
		RuntimeVersion: func() string { return runtime.Version() },
		Clock: &Clock{
			Now: func() float64 {
				return float64(time.Now().UnixNano()) / float64(time.Second)
			},
			Sleep: func(seconds float64) {
				time.Sleep(time.Duration(seconds * float64(time.Second)))
			},
		},
		UUID:  randomHex,
		Spawn: func(run func()) { go run() },

		WorkerFactory: workerFactory,
		Store:         sessionStore,

		Capabilities:      provider,
		NormalizeLocation: normalizeLocation,
		Classify:          intentClassify(intake.System(intake.SystemOptions{GateEnv: getenv})),
		Selfcheck:         notMigratedSelfcheck,

		GateEnv: getenv,
		Config: func() any {
			if loaded != nil {
				return loaded
			}
			return loadConfig(configPath)
		},
		LoadConfig: func() map[string]any { return loadConfig(configPath) },
	}
	return deps.Require()
}

// SystemSmoke 是装配自检（单测与真机验收共用同一份清单，避免"测试自己列一张表"）。
//
// 它**不碰机器**：三条流都是内存流，闸门读取全空 —— `System` 里所有"惰性"的部分
// （能力表 / 会话库）都在第一次调用时才构造。
func SystemSmoke() error {
	deps := System(SystemOptions{
		Version: "0.0.0-smoke",
		Stdin:   emptyReader{},
		Stdout:  io.Discard,
		Stderr:  io.Discard,
		GateEnv: func(string) string { return "" },
	})
	if count := InjectionPointCount(); count != 17 {
		return errors.New("agentstdio: 注入点个数变了（单测/验收的表要同步）")
	}
	_ = deps.Require()
	if deps.Version != "0.0.0-smoke" {
		return errors.New("agentstdio: Version 没有被原样接上（钉死的常量会让每次 bump 都漏一处）")
	}
	info := New(deps).agentInfo()
	if version, _ := info.Get("version"); version != "0.0.0-smoke" {
		return errors.New("agentstdio: agent.version 没有走注入的 Version")
	}
	return nil
}

type emptyReader struct{}

func (emptyReader) Read([]byte) (int, error) { return 0, io.EOF }

// ── 生产原语 ────────────────────────────────────────────────────────────────

// randomHex 是 `Deps.UUID` 的生产实现（`uuid.uuid4().hex` 的等价物：32 hex）。
func randomHex() string {
	buffer := make([]byte, 16)
	if _, err := rand.Read(buffer); err != nil {
		// 随机源坏了是**环境级故障**：绝不返回可预测的会话 id（那会让两个会话撞 id）。
		panic("agentstdio: 随机源不可用：" + err.Error())
	}
	return hex.EncodeToString(buffer)
}

// loadConfig 复刻 `_load_config`：读引擎配置；配置坏了也不能让会话起不来（→ 空配置）。
func loadConfig(path string) map[string]any {
	table, err := config.LoadConfig(path)
	if err != nil || table == nil {
		return map[string]any{}
	}
	return table
}

// normalizeLocation 是 `Deps.NormalizeLocation` 的生产实现：
// `normalize_location(location) or location`（归一化失败就用原值）。
func normalizeLocation(location string) string {
	if out := intake.NormalizeLocation(location); out != nil && *out != "" {
		return *out
	}
	return location
}

// ── 上游缝：一个真实现（W7）+ 一个如实登记未迁移 ────────────────────────────────

// webWorkerOptions 是"惰性构造 Web 装配"需要的那几个机器事实（与 `SystemOptions` 同源）。
type webWorkerOptions struct {
	Version    string
	Home       string
	ConfigPath string
	GateEnv    func(string) string
}

// webWorkerFactory 是 `Deps.WorkerFactory` 的**生产实现**（W7：`session.start` 在 Go 侧真的
// 起得了会话）。
//
// 参考实现 `_default_worker_factory` 是**惰性** import `deployfix.web.app.SessionWorker`：
// "起 agent 只为 ping/selfcheck"的路径不该拖起重依赖。Go 侧照抄"惰性"这一条 —— `web.Build`
// 只在**第一次真的起会话**时构造一次（`sync.Once` 缓存；`System()` 本身不碰机器、也不构造
// 任何一层，见 `SystemSmoke`）。
//
// 装配失败**响亮**（不静默返回"起了个什么都不跑的会话"）：构造 panic（缺必填项）折成
// `NotMigratedError` 之外的点名错误 —— 它**不是**"未迁移"，而是"装配坏了"，所以用
// `AssemblyError` 区分（§10.4 第 75 / 162 条：两种情况对用户含义不同，不能混成一句话）。
func webWorkerFactory(opts webWorkerOptions) WorkerFactory {
	var once sync.Once
	var system *web.System
	var failure string
	return func(sessionID string, location string, mission string,
		autoDeploy bool) (Worker, error) {
		once.Do(func() {
			defer func() {
				if recovered := recover(); recovered != nil {
					failure = fmt.Sprint(recovered)
				}
			}()
			system = web.Build(web.SystemOptions{
				Version:    opts.Version,
				Home:       opts.Home,
				ConfigFile: opts.ConfigPath,
				GateEnv:    opts.GateEnv,
			})
		})
		if failure != "" {
			return nil, AssemblyError{Module: "internal/web 的 Web 装配",
				Detail: "构造会话执行器时失败：" + failure}
		}
		worker, err := system.Workers.SpawnAgentWorker(sessionID, location, mission)
		if err != nil {
			return nil, err
		}
		// `autoDeploy` 刻意**不传给 worker**（参考实现同样不传，见 `agent_stdio.py` 的
		// docstring：是否部署已由调用方折算成 mission）。
		_ = autoDeploy
		return worker, nil
	}
}

// AssemblyError 是"装配坏了"（与 `NotMigratedError` 区分开）：模块名 + 一句人话。
//
// 为什么不复用 `NotMigratedError`：那一类的含义是"这一步**还没迁**"，而这一类的含义是
// "迁了，但**装不上**" —— 用户与维护者要做的事完全不同（一个是等下一轮，一个是修装配）。
type AssemblyError struct {
	Module string
	Detail string
}

func (e AssemblyError) Error() string {
	text := e.Module + " 装配失败"
	if e.Detail != "" {
		text += "：" + e.Detail
	}
	return text
}

// intentClassify 是 `Deps.Classify` 的生产实现（`agent_stdio._classify`，P3 第十块接上）。
//
// 参考实现那三行：
//
//	decision = classify_intent(text, config=app_cfg)
//	location = decision.location
//	if location and not looks_like_project(location): location = None
//	return decision.intent, location
//
// 两句都在 `internal/intake` 里（`ClassifyIntent` / `LooksLikeProject`，**同一份判据**），
// 这里只做装配 —— 于是"自然语言 → 意图/路径"这条链在 Go 侧也真的能跑：
// `classify_intent` 自带关键词兜底（LLM 不可用不阻塞入口），而"路径不像工程就丢掉"
// 那一步读的是真机器（生产 = 真文件系统；`intake.Deps` 由调用方注入）。
func intentClassify(deps intake.Deps) ClassifyFunc {
	return func(text string, cfg any) (string, *string, error) {
		config, _ := cfg.(map[string]any)
		decision := deps.ClassifyIntent(text, intake.ClassifyOptions{Config: config})
		location := decision.Location
		if location != nil && !deps.LooksLikeProject(*location) {
			location = nil
		}
		return decision.Intent, location, nil
	}
}

// notMigratedSelfcheck 是 `Deps.Selfcheck` 的生产实现（`web/app.py::_selfcheck_payload`）。
func notMigratedSelfcheck(location string, fix bool) (*pyjson.Object, error) {
	return nil, NotMigratedError{
		Module: "web/app.py::_selfcheck_payload（配 preflight/selfcheck.py）",
		Detail: "部署前自检报告的生产装配面还没迁到 Go（判据层 internal/selfcheck 已迁完）",
	}
}

// ── 会话清单适配器（`internal/store` → 本层的 `Store`）────────────────────────

// storeAdapter 把 `*store.Store` 折成 `Store`。
//
// 与 CLI 的 `status` 走**同一条路**（`internal/cli/system.go` 的 `Sessions`）：
// 库不存在时 `store.Open` 会建一个空库（参考实现的 `SessionStore` 同样会）。
// 这条写入不是本层新增的原语，本层因此**不为它造闸门**（§10.4 第 176 / 193 条）。
type storeAdapter struct {
	pathOf func() string
}

func (s *storeAdapter) List(limit int) ([]*pyjson.Object, error) {
	db, err := store.Open(s.pathOf())
	if err != nil {
		return nil, err
	}
	defer func() { _ = db.Close() }()
	return db.List(limit)
}
