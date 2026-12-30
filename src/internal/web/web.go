package web

// Package web 是**整个 Web 面的生产装配**（参考实现 `web/app.py::create_app()` + 引擎启动处
// 那一段）：把已经迁完的各层接到 `internal/httpapi` 的注入面上，并给出
// `engine serve` 真正要跑的那个 `http.Handler`。
//
// 这是 P3 第三块登记的「`engine serve` 缺 `web/app.py::create_app` 生产装配面」的落点：
// `internal/engine.Serve` 的流程早就迁完了（隐藏控制台 → 对齐数据目录 → token 幂等 → 起 App），
// 缺的就是**这个 App**。
//
// # 注入纪律
//
//   - **没接的钩子 = 那个端点不注册**（404）——与 httpapi 的规矩一致；
//   - 本层**只组装**：每一道闸门与落痕哨兵都长在各自的生产原语上
//     （`internal/llm` 出网 / `internal/selfcheck` 自检 / `internal/agent`·`internal/tools` 子进程）；
//   - `Build` **不碰机器**：所有"读机器"的部分都推迟到闭包里第一次被调用。

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"deployfix/src/internal/agent"
	"deployfix/src/internal/capabilities"
	"deployfix/src/internal/config"
	"deployfix/src/internal/connections"
	"deployfix/src/internal/containerenv"
	"deployfix/src/internal/deployed"
	"deployfix/src/internal/deps"
	"deployfix/src/internal/diag"
	"deployfix/src/internal/doctor"
	"deployfix/src/internal/envfingerprint"
	"deployfix/src/internal/folderpick"
	"deployfix/src/internal/gc"
	"deployfix/src/internal/httpapi"
	"deployfix/src/internal/intake"
	"deployfix/src/internal/jiuwenbridge"
	"deployfix/src/internal/llm"
	"deployfix/src/internal/models"
	"deployfix/src/internal/packaging"
	"deployfix/src/internal/procs"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/registry"
	"deployfix/src/internal/reuse"
	"deployfix/src/internal/rollback"
	"deployfix/src/internal/selfcheck"
	"deployfix/src/internal/settings"
	"deployfix/src/internal/storage"
	"deployfix/src/internal/store"
	"deployfix/src/internal/toolchain"
	"deployfix/src/internal/tools"
	"deployfix/src/internal/webstatic"
)

// InjectionPointCount 是这一层**直接持有**的注入点个数（装配守卫用它钉"别悄悄少一个"）。
//
// 口径与 `httpapi.Deps` 的钩子账本不同：这里数的是"本层要自己决定接什么"的那些，
// 而 httpapi 的账本是"钩子为 nil 就不注册"的那些端点。
//
// **19**（P3 第十五块 +1）：新增的是 `SystemOptions.RemoteDeploy`（远端编排链的注入面 ——
// "真 ssh 还是协议级假件"由本层决定，`acceptance/51` 就是靠它把整条链搬进离线验收）。
const InjectionPointCount = 19

// SystemOptions 生产装配里"由调用方决定"的部分（引擎启动处给）。
type SystemOptions struct {
	// Version 引擎版本（`deployfix.__version__`）；**必填**。
	Version string
	// Home 引擎数据目录（`config.APP_DIR`）。
	Home string
	// ConfigFile 配置文件路径（`config.CONFIG_FILE`）。
	ConfigFile string
	// Token 当前引擎 token（`engine.read_token()`；nil → 恒空 = 不锁）。
	Token func() string
	// IndexHTML 首页静态文件的**盘上路径**（"" = 用 `internal/webstatic` 的 `go:embed`
	// 副本 —— 那才是生产路径）。给一个非空路径 = 显式走"从盘上读"那条（httpapi 的
	// `GET /{$}` → `http.ServeFile`）：金标与单测用它指到源码树里那份。
	IndexHTML string
	// PID 引擎自己的 pid（0 → `os.Getpid`）。
	PID int
	// GateEnv 读闸门环境（nil → `os.Getenv`）。
	GateEnv func(string) string
	// Environ 进程环境（nil → `os.Environ()` 折成表）。
	Environ func() map[string]string
	// Stat `normalize_dir` 的存在性判定（nil → `os.Stat`）。
	Stat StatFunc
	// WriteFile 写 `bg_pids.json`（nil → `os.WriteFile`）。
	WriteFile func(path string, text string) error
	// ExpandHome `~` 展开用的家目录（"" → `os.UserHomeDir()`）。
	ExpandHome string
	// BaseDir `dopt.normalize(..., base_dir=...)` 的基目录（参考实现是 `os.getcwd()`）。
	BaseDir string

	// ── 子装配（nil → 各自的生产 `System()`；验收/单测用来指向临时目录）─────────
	Intake         *intake.Deps
	Selfcheck      *selfcheck.Deps
	Deps           *deps.Deps
	Envfingerprint *envfingerprint.Deps
	Tools          *tools.Deps
	Procs          *procs.Deps
	// Sessions 会话库句柄（httpapi 的会话详情那条路要它；nil → 由调用方
	// `OpenSessions()` 或干脆不接会话端点）。
	Sessions *store.Store
	// FolderPick 目录选择器的注入面（nil → `folderpick.System()`）。
	//
	// **为什么要它**：真机验收**不许弹 GUI**（§10.4 第 55 条），而 `pick-folder` 那条端点
	// 的判据是"起一个短命子进程、拿它的一行 JSON" —— 验收注入一个**记录并回答**的 runner
	// 就能把路由体、话术、`ok/path/cancelled` 三条形状全验掉（真弹框留给用户）。
	FolderPick *folderpick.Deps
	// Backfill 会话收尾的登记回填注入面（nil → 由 `Build` 按已迁的各层装）。
	// 验收/单测用它把某一格换成假件（真机验收要"真跑一次回填、核 deployed.json 落点"，
	// 见 `acceptance/47` 与 `internal/web` 的 `TestBackfillWritesRealDeployedJSON`）。
	Backfill *BackfillDeps
	// AgentDepsFor 按会话造 Agent 注入面（nil → 生产装配）。
	AgentDepsFor func(session *LiveSession, sessionDir string) agent.Deps
	// ProgressJobs 自检任务表（nil → 新建一张）。
	ProgressJobs *httpapi.ProgressJobs
	// RemoteDeploy 远端编排链的注入面（nil → 生产：真 ssh 通道 + 真注册表）。
	//
	// **为什么要它**：编排线会真出网/真 ssh，而"三条端点 + 桥 + SSE + 审批回传"这一整段
	// 离线可验的部分必须能在没有 ssh 的机器上跑（`acceptance/51` 注入协议级假通道）。
	RemoteDeploy *RemoteDeployDeps
}

// System 是装好的整个 Web 面。
type System struct {
	Options SystemOptions
	// Deps 交给 `httpapi.New` 的注入面（逐项已经接上）。
	Deps httpapi.Deps
	// Backfill 会话收尾的登记回填注入面（**生产装配好的那一份**；
	// 装配守卫逐项判非 nil —— `Commands` 除外，它是"按会话注入"的那一格）。
	Backfill BackfillDeps
	// Server HTTP 面（含 v1 鉴权中间件）。
	Server *httpapi.Server
	// Workers 活会话表（参考实现的 `_WORKERS`）。
	Workers *Workers
	// Sessions 会话库句柄（没接就是 nil → 会话端点不注册）。
	Sessions *store.Store
	// RemoteBridges 远端会话桥表（参考实现的 `_REMOTE_BRIDGES`）。
	RemoteBridges *RemoteBridges
	// Static UI 静态文件的落点（`internal/webstatic`：`go:embed` 的
	// `web/static/index.html`）—— `Options.IndexHTML` 为空时由 `Handler()` 接管 `/`。
	Static webstatic.Deps
	// RunnerOptions 是**这一份装配**里 Web 会话 Runner 的装配输入（`RunSession` 的入参）。
	//
	// 为什么留在 `System` 上：本地（CLI / 远程宿主）会话要用**同一份**装配起会话
	// （`SpawnLocalSession`），而 `Build` 里这十几项子装配是局部变量 —— 不留一份就只能抄一遍。
	// （按会话造 Agent 注入面的那一格在 `RunnerOptions.AgentDepsFor` 里，不另开一格：
	// 两个字段存同一个值 = 迟早分叉。）
	RunnerOptions SessionRunnerOptions
}

// Handler 是 `engine serve` 要跑的那个 `http.Handler`（`uvicorn.run(app, …)` 的对位）。
//
// `/` 由谁服务（两条路，**判据一致**，见 `internal/webstatic` 的包注释）：
//
//   - `Options.IndexHTML` 非空 → 走 httpapi 自己注册的 `GET /{$}`（`http.ServeFile`，盘上那份）；
//   - 否则（**生产**）→ `internal/webstatic` 接管 `/`：GET → `go:embed` 的副本（200），
//     其余方法 → `405 + Allow: GET`。**引擎产物于是是单个二进制** —— `/` 不依赖
//     任何运行时文件（"引擎起来了 `/` 却 404 白屏"这个缺口从根上消掉）。
func (s *System) Handler() http.Handler {
	handler := s.Server.Handler()
	if s.Options.IndexHTML != "" {
		return handler
	}
	return s.Static.Handler(handler)
}

// Build 装配整个 Web 面。缺必填项**当场 panic 点名**（响亮，不静默 —— §10.4 第 75 条）。
func Build(opts SystemOptions) *System {
	switch {
	case opts.Version == "":
		panic("web: Build 需要 Version（`deployfix.__version__`）")
	case opts.Home == "":
		panic("web: Build 需要 Home（数据目录）")
	case opts.ConfigFile == "":
		panic("web: Build 需要 ConfigFile")
	}
	getenv := opts.GateEnv
	if getenv == nil {
		getenv = os.Getenv
	}
	environOf := opts.Environ
	if environOf == nil {
		environOf = osEnvironMap
	}
	stat := opts.Stat
	if stat == nil {
		stat = osStat
	}
	writeFile := opts.WriteFile
	if writeFile == nil {
		writeFile = osWriteFile
	}
	home, configFile := opts.Home, opts.ConfigFile

	intakeDeps := intakeValue(opts, getenv)
	selfcheckDeps := selfcheckValue(opts, getenv)
	depsDeps := depsValue(opts, getenv)
	envDeps := envValue(opts, getenv)
	procsDeps := procsValue(opts)
	loadConfig := func() map[string]any {
		table, err := config.LoadConfig(configFile)
		if err != nil || table == nil {
			return map[string]any{}
		}
		return table
	}
	// 工具层**按会话**装配：`Events`（`log_line`）与 `Pids`（后台服务登记）都与会话绑定。
	// `opts.Tools != nil` 时整份交给调用方（验收/单测用来指向假件）。
	sessionTools := func(session *LiveSession) tools.Deps {
		if opts.Tools != nil {
			return *opts.Tools
		}
		return tools.System(tools.SystemOptions{
			GateEnv: getenv,
			Events:  logLineSink{bus: session.Bus},
			Pids:    procsRecorder{home: home, deps: procsDeps},
			// v0.56.161：`agent.command_idle_timeout_s` 要按**会话**读一次（会话自己带 config），
			// 不能缓存到外壳层 —— 同一进程里不同会话的配置可以不同（D58 同一口径）。
			Config: loadConfig(),
			// v0.56.163：停止按钮要真能杀掉正在跑的前台命令。`CancelSignal()` 的通道由 `Cancel()`
			// 关闭、永不重建（v0.56.109 就是给在途 LLM 出网用的），子进程侧借用同一个信号源，
			// 不另造一套取消状态。
			Cancel: session.CancelSignal(),
		})
	}

	capsDeps := capabilities.System(capabilities.SystemOptions{
		Version: opts.Version, Home: home, GateEnv: getenv, Environ: environOf,
	})
	llmDeps := llm.System(llm.SystemOptions{GateEnv: getenv})

	settingsDeps := settings.Deps{
		LoadConfig: loadConfig,
		Defaults:   config.Defaults(),
		ConfigPath: func() string { return configFile },
		WriteValues: func(scalars []settings.Scalar, providers []any) ([]string, error) {
			rows := make([][3]any, 0, len(scalars))
			for _, scalar := range scalars {
				rows = append(rows, [3]any{scalar.Section, scalar.Key, scalar.Value})
			}
			// `providers=None` 与"空表"是两件事（见 `internal/cli` 的同一段注释）。
			var providerRows []map[string]any
			if providers != nil {
				providerRows = make([]map[string]any, 0, len(providers))
				for _, item := range providers {
					switch row := item.(type) {
					case map[string]any:
						providerRows = append(providerRows, row)
					case *pyjson.Object:
						converted := map[string]any{}
						for _, field := range row.Fields() {
							converted[field.Key] = field.Value
						}
						providerRows = append(providerRows, converted)
					}
				}
			}
			return config.WriteConfigValues(configFile, rows, providerRows, "llm", true)
		},
	}

	cxDeps := connections.SystemWithLocalCapabilities(
		func(cfg map[string]any) (map[string]any, error) {
			return capabilities.ObjectAsMap(capabilities.Build(capsDeps,
				capabilities.BuildOptions{Config: cfg})), nil
		})
	cxDeps.AppDir = func() string { return home }
	cxDeps.Environ = environOf
	connectionsWiring := httpapi.SystemConnections(cxDeps, getenv)

	diagDeps := diag.System()
	// 用户第 3 条：`POST /api/v1/llm/verify` 复用 **doctor** 那条"逐 provider 真发一次最简
	// 请求"的路（参考实现的 verify 就是 `doctor.run(load_config())`）。doctor 自己那道闸门
	// （`DEPLOYFIX_DOCTOR_ALLOW_NETWORK`）与 `internal/llm` 里层那道**都要开**才真出网。
	doctorDeps := doctor.System(doctor.SystemOptions{GateEnv: getenv})
	diagDeps.Environ = environOf
	diagDeps.AppDir = func() string { return home }
	diagDeps.ConfigPath = func() string { return configFile }
	diagDeps.Version = opts.Version
	diagDeps.Executable = executablePath()
	diagDeps.LoadConfig = loadConfig
	diagDeps.BuildCaps = func(cfg map[string]any) (any, error) {
		return capabilities.Build(capsDeps, capabilities.BuildOptions{Config: cfg}), nil
	}
	diagDeps.EngineLogPath = func() string { return filepath.Join(home, "engine", "engine.log") }
	diagDeps.ListToolchains = func(cfg map[string]any) (any, error) {
		return toolchain.ListInstalled(toolchain.System(toolchain.SystemOptions{GateEnv: getenv}), cfg)
	}
	diagDeps.ListSessions = func(limit int) (any, error) { return listSessionSummaries(home, limit) }
	diagDeps.RunSelfcheck = func(cfg map[string]any) (any, error) {
		// ⚠ v0.56.71（用户第 4 条 · §5 Q20）：**诊断包这一档的自检必须是只读的**。
		// 这里原来是 `AutoFix: true` —— 也就是说"拉一份脱敏诊断包"这个动作**可以改工程文件**
		// （`internal/selfcheck/fix.go` 的 auto_remap_ports 会重写 compose 并留 `.bak`）。
		// 「一键体检」的承诺是**绝不改文件**，判据是"工程目录 sha256 前后逐字节相同"。
		return SelfcheckPayload(selfcheckDeps, SelfcheckInputs{
			Env: envFacts(envfingerprint.CollectEnv(envDeps)), Config: cfg, AutoFix: false,
			ReadMeta: intakeDeps.ReadMeta,
			ComposeFacts: func(path string) ([]int, []string) {
				return selfcheck.ComposeFacts(selfcheckDeps, path)
			},
		})
	}

	deployedEnv := deployed.SystemEnv(home)

	// 目录选择器（`pick-folder` 那条端点的生产原语）。**判据层在 `internal/folderpick`**，
	// 这里只决定"用哪一份注入面"：`opts.FolderPick` 非 nil 时整份交给调用方
	// （真机验收要"不弹 GUI 也能验端点与话术"，见 `acceptance/47`）。
	folderPickDeps := folderpick.System()
	if opts.FolderPick != nil {
		folderPickDeps = *opts.FolderPick
	}

	// `internal/reuse` 的生产装配：`/api/ask` 的 reuse 报告与**会话收尾的环境补丁**共用一份
	// （两个调用点要的 `~` 展开 / git 闸门 / 只读文件系统是同一套）。
	reuser := reuse.System(reuse.SystemOptions{GateEnv: getenv})

	// ── 会话收尾的登记回填（W3 `_backfill_deployed`）的生产注入面 ──────────────
	//
	// 逐项**薄转发**到已迁的层（第 198 条）：`deployed.Register` 写登记、`procs.ForRoot`
	// 读"本项目名下的后台进程"、`intake.FactsOf` 出项目事实、`intake.Deps.FindRunScript`
	// 找启动脚本、`reuse` 的三个纯函数合环境补丁、`registry.Deployed.Load` + `deployed.Remove`
	// 清老版本的假登记。
	//
	// `Commands` **刻意留 nil**：它由 `RunSession` 按**这一条会话**的库句柄注入
	// （`runSessionInner` 里那个 `db`）—— 装配期还没有会话，填不了。
	backfillDeps := BackfillDeps{
		Home: home,
		Register: func(options deployed.RegisterOptions) error {
			_, err := deployed.Register(deployed.RegisterSystem(home), options)
			return err
		},
		ForRoot: func(root string, aliveOnly bool) []*registry.Item {
			return procs.ForRoot(home, root, procsDeps, aliveOnly)
		},
		FactsOf:       func(project *models.ProjectProfile) *pyjson.Object { return intake.FactsOf(project) },
		FindRunScript: func(root string) *string { return intakeDeps.FindRunScript(root, "") },
		EnvPatchesFromScripts: func(root string) []any {
			return pyjson.AsList(reuser.EnvPatchesFromScripts(root))
		},
		EnvPatchesFromCommands: func(commands []any) []any {
			return pyjson.AsList(reuse.EnvPatchesFromCommands(commands, ""))
		},
		MergeEnvPatches: func(groups ...[]any) []any {
			return pyjson.AsList(reuse.MergeEnvPatches(groups...))
		},
		LoadRows:     func() ([]*registry.Item, error) { return registry.Deployed.Load(home) },
		Remove:       func(id string) bool { return deployedEnv.Remove(id) },
		LooksLikeURL: func(text string) bool { return deployed.LooksLikeURL(text) },
	}
	if opts.Backfill != nil {
		backfillDeps = *opts.Backfill
	}

	// 活会话：生产 Runner + 活会话表（`_WORKERS`）。
	workers := NewWorkers(home)
	workers.Config = loadConfig
	workers.Stat = stat
	// 第 2 条：组件清单落 `<sessionDir>/attachments.json` —— 与 `bg_pids.json` 同一份写盘原语。
	workers.WriteFile = writeFile
	workers.ExpandHome = expandHome(opts.ExpandHome)
	workers.BaseDir = opts.BaseDir
	if workers.BaseDir == "" {
		workers.BaseDir = cwd()
	}
	agentDepsFor := opts.AgentDepsFor
	if agentDepsFor == nil {
		agentDepsFor = func(session *LiveSession, sessionDir string) agent.Deps {
			return agent.System(agent.SystemOptions{
				GateEnv:    getenv,
				Config:     session.AppConfig,
				SessionDir: sessionDir,
				Events:     session.Bus,
				CtxEvents:  session.Bus,
				SessionDB:  workers.DBPath(),
				// v0.56.78：「打开应用」指向前端 —— 工具注册中心外面**再包一层只读观察**
				// （`portObserverRegistry`，见 `accesspoints.go`）：`wait_service_ready` /
				// `http_probe` 真跑通过的端口进本会话的采集器。**只包不改**：`Execute` 的
				// 返回值原样透传，`internal/tools` 的 `calls` 台账不受影响。
				Registry: portObserverRegistry{
					inner: sessionRegistry{
						registry: tools.DefaultRegistry(),
						deps:     sessionTools(session),
					},
					session: session,
				},
				// v0.56.109（架构审查 P0-①）：把本会话的取消通道一路接到 LLM 网关 ——
				// 用户点「停止」之后，**在途的那次出网**立刻返回，而不是等满 240s 超时。
				Cancel: session.CancelSignal(),
			})
		}
	}
	// **Runner 的装配输入留一份在 `System` 上**：本地（CLI）会话（`SpawnLocalSession`）
	// 要的是**同一份**装配（这就是"CLI 与 Web 起同一种会话"那句要求的落点）——
	// 否则 `diagnose` / `up` 只能把 `Build` 里这十几行子装配再抄一遍（两处人肉对齐 = 迟早分叉）。
	// The Web process and the child must resolve the same isolated runtime.
	// In particular, a development/test engine often sits beside a stale
	// junction while DEPLOYFIX_JIUWEN_RUNTIME names the exact current copy.
	runtimeDir := strings.TrimSpace(getenv("DEPLOYFIX_JIUWEN_RUNTIME"))
	jiuwen := jiuwenbridge.New(jiuwenbridge.Options{
		Home:       home,
		RuntimeDir: runtimeDir,
		LoadConfig: loadConfig,
		ProbeModel: func(model, baseURL, apiKey string) error {
			provider := llm.ProviderConfig{
				Name: "openJiuwen", BaseURL: baseURL, Model: model, APIKey: apiKey,
			}
			gateway := llm.NewGateway(llmDeps, []llm.ProviderConfig{provider},
				doctor.DefaultTimeout, doctor.GatewayRetries)
			_, err := gateway.Chat([]any{map[string]any{
				"role": "user", "content": "ping",
			}}, llm.ChatOptions{Temperature: 0})
			return err
		},
		Environ: func() []string {
			return os.Environ()
		},
	})
	autoStartJiuwen := func(runID, project, mission, deployMethod, goal string,
		approval jiuwenbridge.AuthorizeSession) (jiuwenbridge.Status, error) {
		section, _ := loadConfig()["jiuwen"].(map[string]any)
		agents, _ := section["agents"].(map[string]any)
		enabled := true
		if value, ok := agents["enabled"].(bool); ok {
			enabled = value
		}
		if !enabled {
			return jiuwenbridge.Status{}, nil
		}
		return jiuwen.Start(jiuwenbridge.RunRequest{
			RunID:   runID,
			Project: project, Mission: mission, DeployMethod: deployMethod,
			Goal:    goal,
			Session: approval,
		})
	}
	autoStartJiuwenWithRoot := func(runID, project, expectedRoot, mission,
		deployMethod, sourceURL, goal string,
		approval jiuwenbridge.AuthorizeSession) (jiuwenbridge.Status, error) {
		section, _ := loadConfig()["jiuwen"].(map[string]any)
		agents, _ := section["agents"].(map[string]any)
		enabled := true
		if value, ok := agents["enabled"].(bool); ok {
			enabled = value
		}
		if !enabled {
			return jiuwenbridge.Status{}, nil
		}
		return jiuwen.Start(jiuwenbridge.RunRequest{
			RunID:   runID,
			Project: project, ExpectedRoot: expectedRoot,
			SourceURL: sourceURL, Goal: goal,
			Mission: mission, DeployMethod: deployMethod,
			Session: approval,
		})
	}
	jiuwenSession := func(session *LiveSession) jiuwenbridge.AuthorizeSession {
		return session.JiuwenApproval
	}
	runnerOptions := SessionRunnerOptions{
		Home:       home,
		Config:     loadConfig(),
		LoadConfig: loadConfig,
		GateEnv:    getenv,
		Intake:     intakeDeps,
		Selfcheck:  selfcheckDeps,
		Deps:       depsDeps,
		CollectEnv: func() *envfingerprint.Fingerprint {
			return envfingerprint.CollectEnv(envDeps)
		},
		AgentDepsFor: agentDepsFor,
		WriteFile:    writeFile,
		// W3：会话收尾的登记回填（`_backfill_deployed`）—— **Web 这条路做，CLI 那条不做**
		// （参考实现的口径）。本地会话（`SpawnLocalSession`）按调用方的开关覆盖这一格。
		Backfill:                backfillDeps,
		BackfillEnabled:         true,
		AutoStartJiuwen:         autoStartJiuwen,
		AutoStartJiuwenWithRoot: autoStartJiuwenWithRoot,
		WaitJiuwen:              jiuwen.Wait,
		CancelJiuwen:            jiuwen.Cancel,
		JiuwenSession:           jiuwenSession,
		// v0.56.193（用户 m04088 的方案 B）：交付范围卡上「勾了就真的接进来」。
		//
		// 接入口本体是 `Workers.AttachScopeUnits`（clone 落位 / 加 cwd 白名单 / 落清单 /
		// 登记一行），这里只是把它接成 Runner 的一格 —— 与 `Backfill` 同一条理由：
		// 那套东西要 `Workers` 的装配，而 `Workers` 就在本函数里。
		ScopeAttach: workers.AttachScopeUnits,
	}
	workers.Runner = RunSession(runnerOptions)

	progressJobs := opts.ProgressJobs
	if progressJobs == nil {
		progressJobs = httpapi.NewProgressJobs(nil, 0)
	}

	// ── `/api/ask` 的生产注入面（`web.AskDeps` 的 25 项）───────────────────────
	//
	// 三条纪律：
	//   ① **能薄转发的一律转发**到已迁的层（`internal/intake` / `internal/deployed` /
	//      `internal/reuse` / `internal/containerenv`），本层不重造判据（第 198 条）；
	//   ② 三处"调用方要自己组装"的在这里收口：`deployed.port_conflict_report`（要自己备
	//      监听表/父子表 + 把 map 折成参考实现的键序）、`reuse.inspect`（`*registry.Item`
	//      → `*reuse.Row`）、`generate_project`（`HasOutDir=true`）；
	//   ③ **本层新增 0 道闸门**（第 176 / 193 条）：出网 / 子进程 / 写盘的原语各自挂在自己的
	//      生产层上（`intake` 的 clone 与 subprocess、`reuse` 的 git、`selfcheck`、`llm`），
	//      `/api/ask` 只是把已经挂了闸门的那几条接起来。**唯一一处例外**是容器环境探测：
	//      它与 `/api/meta` 走**同一道**闸门（`capabilities.GateClosedContainer`）——
	//      闸门关着时一次 `docker`/`wsl` 子进程都不起，`askContainerEnvWarning` 拿到
	//      「未探明」→ **不给警示**（如实：没探过，而不是"探过且炸了"）。
	expandedHome := expandHome(opts.ExpandHome)
	askDeps := AskDeps{
		Home:       expandedHome,
		LoadConfig: loadConfig,
		// `os.getcwd()`：与 `Workers.BaseDir` **同一个值**（`dopt.normalize(base_dir=…)`）。
		Cwd:  func() string { return workers.BaseDir },
		Path: func(value string) AskPath { return NewAskPath(value) },
		ClassifyIntent: func(text string, config map[string]any) intake.IntentDecision {
			return intakeDeps.ClassifyIntent(text, intake.ClassifyOptions{Config: config})
		},
		Templates: intakeDeps.Templates,
		DefaultWorkspace: func(config map[string]any) AskPath {
			return NewAskPath(intakeDeps.DefaultWorkspace(config))
		},
		GenerateProject: func(tpl *intake.Template, params *intake.Params, outDir string,
			config map[string]any, force bool) (*intake.ScaffoldResult, error) {
			return intakeDeps.GenerateProject(tpl, intake.GenerateOptions{
				Params: params, OutDir: outDir, HasOutDir: true, Force: force, Config: config})
		},
		ReadMeta: func(root string) *pyjson.Object { return intakeDeps.ReadMeta(root) },
		PrepareProject: func(location string) (*models.ProjectProfile, error) {
			return intakeDeps.PrepareProject(location, nil)
		},
		CollectEnv: func() *envfingerprint.Fingerprint {
			return envfingerprint.CollectEnv(envDeps)
		},
		SelfcheckPayload: func(env *envfingerprint.Fingerprint, config map[string]any,
			profile *models.ProjectProfile, deployMode string) (any, error) {
			return SelfcheckPayload(selfcheckDeps, SelfcheckInputs{
				Env: envFacts(env), Config: config, Profile: profile, AutoFix: true,
				DeployMode: deployMode, ReadMeta: intakeDeps.ReadMeta,
				ComposeFacts: func(path string) ([]int, []string) {
					return selfcheck.ComposeFacts(selfcheckDeps, path)
				},
			})
		},
		SpawnSession: func(location *string, mission string, config map[string]any,
			options *pyjson.Object, deployMode string) (string, error) {
			return workers.Spawn(derefString(location), mission, options, deployMode)
		},
		NormalizeOptions: func(raw *pyjson.Object, baseDir string) (*pyjson.Object, error) {
			return NormalizeOptions(raw, baseDir, expandedHome, stat)
		},
		EnsureDir:      func(path string) (string, error) { return intakeDeps.EnsureDir(path) },
		ProbePortInUse: func(port *int) bool { return intakeDeps.ProbePortInUse(port) },
		DetectPort:     func(root *string) *int { return intakeDeps.DetectPort(root) },
		DetectDeployMethod: func(root string) (string, string) {
			method, compose, _ := intakeDeps.DetectDeployMethod(root, "")
			return method, derefString(compose)
		},
		PortConflictReport: func(port int) *pyjson.Object {
			return AskPortOwner(deployed.PortConflictReport(port, deployedEnv.Deps, nil, nil))
		},
		SameOrigin: func(root string, url *string) bool { return reuser.SameOrigin(root, url) },
		RemoteOf:   func(root string) string { return reuser.RemoteOf(root) },
		ContainerEnvProbe: func() *containerenv.Env {
			if capabilities.GateClosedContainer(getenv) {
				return nil // 未探测 → 不给警示（见上面 ③）
			}
			return containerenv.System().Probe(containerenv.ProbeOptions{})
		},
		LoadDeployed: func() []*registry.Item {
			// `deployed.load()` 的"坏文件降级成空表"由 `registry.Deployed.Load` 自己负责
			// （那一条判据冻在 `deployed` 域里），这里不重复判。
			rows, _ := registry.Deployed.Load(home)
			return rows
		},
		ReuseInspect: func(root string, opts reuse.InspectOptions) *pyjson.Object {
			return reuser.Inspect(&root, opts)
		},
		RegisterDeployed: func(opts deployed.RegisterOptions) (*registry.Item, error) {
			return deployed.Register(deployed.RegisterSystem(home), opts)
		},
	}

	storageDeps := storage.System()
	storageDeps.Environ = environOf
	storageDeps.AppDir = func() string { return home }

	// ── 远端编排链（W8）：三条写端点 + 桥 + 事件流的生产装配 ────────────────────
	//
	// 逐项薄转发（第 198 条）：注册表是 `connections.Deps.GetRemote`、编排线是
	// `connections.Deps.DeployEntry`（那一条自己再转发通道/补发/审批策略/推包四条真原语）。
	// `opts.RemoteDeploy` 非 nil 时整份交给调用方（离线验收注入协议级假通道 —— 真 ssh
	// 在本机 DSH 沙箱的进程树里被拦，那一部分留给真机）。
	remoteDeps := RemoteDeployDeps{}
	if opts.RemoteDeploy != nil {
		remoteDeps = *opts.RemoteDeploy
	}
	if remoteDeps.Registry == nil {
		remoteDeps.Registry = func(name string, config map[string]any) (connections.Entry, error) {
			return cxDeps.GetRemote(name, connections.Options{Config: config})
		}
	}
	if remoteDeps.Deploy == nil {
		remoteDeps.Deploy = func(entry connections.Entry, options connections.DeployOptions,
			wiring connections.DeployWiring) connections.RemoteDeployResult {
			return cxDeps.DeployEntry(entry, options, wiring)
		}
	}
	bridges := NewRemoteBridges()
	bridges.LoadConfig = loadConfig
	bridges.Registry = remoteDeps.Registry
	bridges.Deploy = remoteDeps.Deploy
	bridges.Wiring = remoteDeps.Wiring

	sessions := opts.Sessions
	// ── v0.56.98：`deployed.Env.CommandsFn` 的生产接线 ─────────────────────────
	//
	// **缺的这一格让参考实现的两件事在生产里一直没生效**：
	//
	//   - v0.56.46 的「老登记自愈」——点启动时从会话记录把"会话结束时还开着"的命令补齐；
	//   - v0.56.97 的「按 cwd 只收自己那一行」——多组件项目里点哪一行就起哪一行。
	//
	// 两件事都长在 `deployed.SessionOpenCommands` 上，而它进门第一句就是
	// `if sid == "" || env.CommandsFn == nil { return [][]string{} }`
	// （`internal/deployed/lifecycle.go:823-830`）。`deployed.SystemEnv` 不设这一格
	// （`internal/deployed/actions.go:110-118`），本层此前也没接 ⇒ **生产上它恒为 nil**
	// ⇒ 上面两件事一次都没跑过（`deployed` 域的判据全绿，因为它们自己注入假件）。
	//
	// 参考实现同一条路是「`session_open_commands(session_id, store=None)` 里自己开
	// `<APP_DIR>/sessions.db`」（`python-reference/src/deployfix/deployed.py:190-197`）——
	// HTTP 启动路径只传 row，没有 store 可传。Go 侧的对位就是这一格：
	//
	//	`deployed.Env.CommandsFn = sessionCommandsReader(sessions)`。
	//
	// **与 `BackfillDeps.Commands` 是同一条纪律，但位置不同**：那一格由 `RunSession` 按
	// **这一条会话**的库句柄注入（`runSessionInner` 里那个 `db`，见上面 `:319-320` 的注释）；
	// 这一格是**整个 Web 面共用一份**（引擎只有一个数据目录、一个 `sessions.db`），
	// 所以装配期就能接上，也必须在装配期接上（点启动时没有"当前会话"这个概念）。
	//
	// `sessions == nil`（没接会话库的装配）⇒ 这一格保持 nil = 老行为逐字节不变
	// （宁可读不到，也不凭空猜一条启动命令）。
	deployedEnv.CommandsFn = sessionCommandsReader(sessions)
	// UI 静态文件的落点（`/`）：`go:embed` 的那份副本 —— 装配期就确认它在（副本不在 =
	// 构建缺陷，当场响亮；否则用户看到的是白屏）。
	static := webstatic.System(webstatic.SystemOptions{GateEnv: getenv})
	system := &System{Options: opts, Workers: workers, Sessions: sessions, Static: static,
		Backfill: backfillDeps, RunnerOptions: runnerOptions}
	system.Deps = httpapi.Deps{
		Version:         opts.Version,
		ProtocolVersion: httpapi.ProtocolVersion,
		Token:           opts.Token,
		PID:             opts.PID,
		IndexHTML:       opts.IndexHTML,
		GateEnv:         getenv,
		Jiuwen: &httpapi.JiuwenDeps{
			Status: jiuwen.Status,
			Probe: func() jiuwenbridge.Status {
				return jiuwen.Probe(context.Background())
			},
			Start:  jiuwen.Start,
			Events: jiuwen.Events,
		},

		Footprint:   storageDeps.Footprint,
		CleanupTemp: storageDeps.CleanupTemp,
		ListRemotes: func() ([]map[string]any, error) {
			rows, err := cxDeps.ListRemotes(connections.Options{})
			if err != nil {
				return nil, err
			}
			out := make([]map[string]any, 0, len(rows))
			for _, row := range rows {
				out = append(out, row)
			}
			return out, nil
		},
		// ⚠ 这一层是**行形状的收口**，判据是"**一行都不许静默丢**"：
		// `deployed.Env.ListWithStatus()` 给的是**保序对象**（`*pyjson.Object`，
		// 它要保住登记表里的字段序），而这里的返回类型是 `[]map[string]any`。
		// 第一版写成 `if item, ok := row.(map[string]any); ok` ⇒ **每一行都断言失败、
		// 每一行都被丢掉**，而函数照样回 `(空表, nil)` ⇒ `/api/v1/deployed` 永远是
		// `{"deployed":[]}`、界面上「我的项目」里什么都没有（用户 2026-09-24 报的现象）。
		// 单测/金标全绿：那条端点上的金标假件直接回 `[]map[string]any{}`（形状"对"但空），
		// 假件永远走不到这个适配层 —— 只有**真装配 + 真登记表**才现形。
		// 所以这里：认识的形状**逐行转**（折一次，与其它保序对象同一个助手），
		// 不认识的形状**响亮回错**（把"少一条"变成 HTTP 500 + 点名类型，绝不静默）。
		ListDeployed: func() ([]map[string]any, error) {
			rows := deployedEnv.ListWithStatus()
			out := make([]map[string]any, 0, len(rows))
			for index, row := range rows {
				switch row.(type) {
				case map[string]any, *pyjson.Object:
					mapped := capabilities.ObjectAsMap(row)
					// v0.56.82 第 ③ 件：把本会话的访问点 sidecar 作为**非空才出现**的顶层键
					// 附在这一行上 —— 于是「我的项目」列表行也能显示前端入口。
					// **冻结面一个字都不动**：`port` / `ports` / `url` 照旧由
					// `internal/deployed` + `registry.DeployedFields` 那 22 格算出来。
					// v0.56.105（用户报的第 2 条）：把 `row.root` 上**前端配置点名的后端端口**
					// 一起传进去 —— 老 sidecar 里把 8080 后端写成了 `frontend`，读的时候就地纠正，
					// 于是**不用重新部署**，那张卡片的「打开」也指回前端。
					backend := backendPortsOf(intakeDeps, pyStrOr(mapped["root"]))
					if points := deployedRowEndpointsWith(home, mapped, backend); points != nil {
						mapped["access_points"] = points
					}
					// v0.56.95（用户 m14867 场景 · 缺陷③）：项目级分组键（侧车
					// `deployed_groups.json`，**不是 `deployed.json` 的第 23 格** —— 那是冻结的
					// 22 字段、参考实现吐不出来，加一格就是两域金标必红，见 `group.go` 文件头）。
					//
					// 同样**非空才挂**：没记过的老登记一个字都不多 ⇒ 界面回落 `session_id` 老口径，
					// 既有形状逐字节不变。
					if group := deployedRowGroup(home, mapped); group != "" {
						mapped["group"] = group
					}
					out = append(out, mapped)
				default:
					return nil, fmt.Errorf(
						"web: deployed 列表第 %d 行的形状不认识：%T（静默丢行会让「我的项目」少一条）",
						index, row)
				}
			}
			return out, nil
		},
		CollectSessions: func() (map[string]any, error) {
			const keep, maxAge = 20, 14
			return map[string]any{
				"removed_sessions": gcPruneSessions(sessions, home, keep, maxAge),
				"removed_orphans":  gcPruneOrphans(sessions, home),
				"kept":             keep, "max_age_days": maxAge,
			}, nil
		},
		SettingsSnapshot: func() (map[string]any, error) { return settings.Snapshot(settingsDeps), nil },
		SettingsApply:    func(items any) (map[string]any, error) { return settings.Apply(items, settingsDeps) },
		Capabilities: func(refresh bool) (any, error) {
			useCache := !refresh
			caps := capabilities.Build(capsDeps, capabilities.BuildOptions{UseCache: &useCache})
			caps.Set("capabilities_missing", capabilities.Missing(caps))
			return caps, nil
		},
		ConnectionCapabilities: func(local bool, timeout int, names []string) (map[string]any, error) {
			merged, err := cxDeps.CollectCapabilities(
				connections.Options{Config: loadConfig(), Environ: environOf()},
				connections.CollectOptions{IncludeLocal: local, Timeout: timeout, RemoteNames: names})
			if err != nil {
				return nil, err
			}
			return merged.ToDict(), nil
		},
		MetaTemplates:       func() ([]any, error) { return intakeDeps.Templates.Catalog() },
		ContainerEnvSummary: func() any { return capsDeps.ContainerEnv() },
		Templates:           func() ([]any, error) { return intakeDeps.TemplateRows(nil) },
		TemplatePreview:     func(key string) (any, error) { return intakeDeps.Preview(key) },
		LLMStatus:           func() any { return llmDeps.Status() },
		LLMSetKey:           func(apiKey, provider any) (any, error) { return llmDeps.SetKey(apiKey, provider) },
		// ── 用户第 3 条：供应商预设 / 联网取模型 / 测试连接（补迁移）──────────
		//
		// 三条都是**薄转发**（判据在 `internal/llm` 与 `internal/web/llmapi.go`）：
		// 预设表是编译进去的那一张（界面不给第二份）；取模型走**既有闸门**（`llmDeps.HTTP`
		// 就是 `GatedHTTP`，闸门关着时一次连接都不发）；测试连接复用 `internal/doctor`
		// 那条"逐 provider 真发一次最简请求"的路（它自己那道闸门也照旧生效）。
		LLMPresets: func() any { return LLMPresets() },
		LLMModels: func(provider string, baseURL string, apiKey string) (any, error) {
			return LLMModels(LLMModelsDeps{
				// `loadConfig()` 是"读坏了回空表"的宽松版；这里要 `(cfg, err)` 那条口，
				// 于是包一层（读坏了当空表 —— 取模型清单不该因为配置文件坏了而 500）。
				LoadConfig:          func() (map[string]any, error) { return loadConfig(), nil },
				ProvidersFromConfig: llmDeps.ProvidersFromConfig,
				Environ:             llmDeps.Environ,
				NewGateway: func(provider llm.ProviderConfig) *llm.Gateway {
					return llm.NewGateway(llmDeps, []llm.ProviderConfig{provider},
						llm.ListModelsTimeout, llm.GatewayForConfigRetries)
				},
			}, provider, baseURL, apiKey)
		},
		LLMVerify: func(provider string) (any, error) {
			return LLMVerify(LLMVerifyDeps{
				LoadConfig: func() (map[string]any, error) { return loadConfig(), nil },
				Run: func(cfg map[string]any) ([]doctor.Row, error) {
					return doctor.Run(doctorDeps, cfg, doctor.DefaultTimeout)
				},
				RealKeys: func(cfg map[string]any) []string {
					rows, err := llmDeps.ProvidersFromConfig(cfg)
					if err != nil {
						rows = nil
					}
					return RealKeysFromProviders(rows, llmDeps.Environ(llm.APIKeyEnv))
				},
			}, provider)
		},
		Detect: func(location string) (any, error) { return intakeDeps.DetectProject(location) },
		Bundle: func() (any, error) {
			return packaging.System().FindEngineBundle(packaging.FindOptions{}), nil
		},

		Connections: connectionsWiring,
		Diagnostics: func(withSelfcheck bool, sessionCount int, anonymize bool) (*diag.Bundle, error) {
			return diagDeps.Collect(diag.CollectOptions{Config: loadConfig(),
				WithSelfcheck: withSelfcheck, Sessions: sessionCount, Anonymize: anonymize}), nil
		},
		DeployedDetail: func(itemID string) (map[string]any, bool) { return deployedEnv.Detail(itemID) },
		Sessions:       sessions,
		SessionFiles:   workers.SessionDir,
		SessionFacts: func(root string) (any, bool) {
			profile, err := intakeDeps.RefreshFacts(&models.ProjectProfile{Root: root})
			if err != nil || profile == nil {
				return nil, false
			}
			return intake.FactsOf(profile), true
		},
		// **活会话**：查活会话表（查不到 → 端点回"会话不存在"，与参考实现同一分支）。
		LiveSession: func(sessionID string) (any, bool) {
			session, present := workers.Get(sessionID)
			if !present {
				return nil, false
			}
			return session.Status(), true
		},
		// 未决询问载荷（`{session_id, approvals, budgets, count, done}`）——
		// 与上面那条**不是一个对象**，所以是两条钩子（P3 第一块合成一条，真机验收 ③.5 抓到过）。
		SessionPending: func(sessionID string) (any, bool) {
			session, present := workers.Get(sessionID)
			if !present {
				return nil, false
			}
			return session.Pending(), true
		},
		SessionEvents: func(sessionID string) (*httpapi.EventQueue, bool) {
			session, present := workers.Get(sessionID)
			if !present {
				return nil, false
			}
			return session.Queue(), true
		},
		SelfcheckJobs: progressJobs,
		SelfcheckWork: func(location string, fix bool, progress func(string)) (any, error) {
			// 配置**按请求现读**（参考实现 `_load_cfg()` 就在 `work()` 里面）——
			// 装配期快照会让"设置页刚存的 api_key"在这次自检里看不见。
			return SelfcheckWork(intakeDeps, selfcheckDeps, envDeps, loadConfig(),
				location, fix, progress)
		},
		// ── P3 第六块：会话写接口 + 自检同步端点 ──────────────────────────────
		SessionsCreate: func(location string, mission string, deployMode string,
			deployDir any, port any, text string) (any, error) {
			options, err := workers.NormalizeDeployOptions(deployDir, port)
			if err != nil {
				// **补齐状态码**（同 `attach`）：`*OptionsError` 不带 `HTTPStatus()`，
				// 不折的话用户看到的是 500「内部错误」，而不是"端口越界"那句原话。
				return nil, optionsStatusError(err)
			}
			// v0.56.103（P1-⑤）：界面「直接部署」档发来的**整句原文**在这里落成交付要求。
			//
			// 为什么在这一层而不是接口层：剥位置要用**规范化之后**的 `location`
			// （`sessionsCreate` 收到的是原文，可能带尾随标点）。剥不出东西 ⇒ 不写这一格
			// ⇒ 返回体与首条上下文**逐字节不变**（`ask` 金标那 4 条 `spawn_session` 冻着
			// `deploy_options` 恰好两键，`webapi` 域 8 条冻着 `NormalizeOptions` 的产物）。
			if goal := intake.ExtractGoal(text, &location); goal != "" {
				options.Set("goal", goal)
			}
			// `"bringup" if body.mission == "bringup" else ""`（**只认这一个字面量**）。
			resolved := ""
			if mission == "bringup" {
				resolved = "bringup"
			}
			sessionID, err := workers.Spawn(location, resolved, options, deployMode)
			if err != nil {
				return nil, err
			}
			return pyjson.NewObjectFrom(
				pyjson.F("session_id", sessionID),
				pyjson.F("deploy_options", options),
			), nil
		},
		SessionCancel: func(sessionID string) (any, error) { return workers.Cancel(sessionID) },
		// ── 第 2 条（前后端分离两仓）：会话进行中再接入一个仓库 + 读组件清单 ──────
		//
		// 两条都是**薄转发**（判据在 `internal/web/attach.go`）：本层不重造白名单、
		// 不自己拼文案。
		SessionAttach: func(sessionID string, location string, role string,
			deployDir any, port any) (any, error) {
			return workers.AttachComponent(sessionID, location, role, deployDir, port)
		},
		SessionComponents: func(sessionID string) (any, error) {
			return workers.SessionComponents(sessionID)
		}, SessionResume: func(sessionID string) (any, error) { return workers.Resume(sessionID) },
		SessionApprove: func(sessionID string, reqID string, choice string,
			hasChoice bool, approved bool, selected []string) (any, error) {
			return workers.Approve(sessionID, reqID, choice, hasChoice, approved, selected)
		},
		SessionDelete: func(sessionID string) (any, error) { return workers.Delete(sessionID) },
		SelfcheckRun: func(location string, fix bool) (any, error) {
			return SelfcheckWork(intakeDeps, selfcheckDeps, envDeps, loadConfig(), location, fix, nil)
		},
		// ── P3 第十一块后半：自然语言入口 `POST /api/ask` ─────────────────────
		// 25 个注入点逐条接上（`askDeps` 在下面装），**本层不重造判据**。
		Ask: func(body *pyjson.Object) (any, error) { return Ask(askDeps, body) },
		// ── P3 第十三块：`deployed` 写/动作面 + 存储位置 + 目录选择器（W4 六条端点）──
		//
		// 六条钩子**全都薄转发**到已迁的层（`internal/deployed` 的 `Get`/`Action`/`Remove`/
		// `Purge`、`internal/storage` 的 `Migrate`、`internal/config` 的 `SetHomePointer`、
		// `internal/folderpick`）—— 本层不重造判据（第 198 条）。
		DeployedStopHolders: func(itemID string, targets []any) (any, bool) {
			row, found := deployedEnv.Get(itemID)
			if !found {
				return nil, false
			}
			return deployedEnv.StopHolders(row, targets), true
		},
		DeployedAction: func(itemID string, action string) (any, bool) {
			// **次序照抄参考实现**：先在路由里查项目（不在 → 404），再逐条认动作
			// （不认识 → 400）⇒「项目不存在 + 动作拼错」回 404。三档的契约写在
			// `httpapi.Deps.DeployedAction` 的注释里。
			row, found := deployedEnv.Get(itemID)
			if !found {
				return nil, false
			}
			payload, known := deployedEnv.Action(row, action)
			if !known {
				return nil, true
			}
			return payload, true
		},
		DeployedRemove: func(itemID string, purge bool) (any, bool) {
			if purge {
				row, found := deployedEnv.Get(itemID)
				if !found {
					return nil, false
				}
				return deployedEnv.Purge(row, true), true
			}
			// `deployed.remove(item_id)` 只摘登记（**不动容器/文件**）→ `{"ok": <bool>}`。
			return pyjson.NewObjectFrom(pyjson.F("ok", deployedEnv.Remove(itemID))), true
		},
		StorageDataSetDir: func(target string, migrate bool, move bool,
			dryRun bool) (any, error) {
			if migrate {
				return storageDeps.Migrate(target, move, dryRun), nil
			}
			// 参考实现：`path = cfg.set_home_pointer(target)` → `str(path)`。
			path, err := config.SetHomePointer(target)
			if err != nil {
				return nil, &HTTPError{Status: http.StatusBadRequest,
					Message: "设置失败：" + err.Error()}
			}
			return pyjson.NewObjectFrom(
				pyjson.F("ok", true), pyjson.F("target", path),
				pyjson.F("message", "数据目录已指向 "+path+
					"；**需要重启引擎/客户端**才生效（旧数据仍在原处，可用「迁移」搬过去）"),
			), nil
		},
		PickFolder: func(initial string) (any, error) {
			// 短命子进程弹系统目录选择器；拿不到 GUI 时**如实回** `{ok:false, message}` ——
			// 那是参考实现的正常返回（不是错误码），所以这里 error 恒为 nil。
			return folderPickDeps.ChooseFolder(initial, folderpick.DefaultTimeout), nil
		},
		OpenFolder: func(location string) (any, error) {
			return deployedEnv.OpenPath(location), nil
		},
		// ── P3 第十五块：远端编排链（W8）───────────────────────────────────────
		//
		// 四条钩子一起接（三条写 + 一条事件流）：**共用同一个"桥存在性"判据**
		// （`RemoteEvents` 是桥的活流；桥在 → 有流），于是不会出现"能开桥但看不到事件"的半成品。
		// 拒绝形状是 `{"error": {code, message}}`（这三条**不是** FastAPI 的 `{"detail": …}`）。
		RemoteEvents:         bridges.Events,
		RemoteSessionStart:   bridges.StartRoute,
		RemoteSessionApprove: bridges.Approve,
		RemoteSessionStop:    bridges.Stop,
	}
	// ── 2026-10-23（R1）：会话回滚入口 ────────────────────────────────────────────
	//
	// 判据在 `sessionrollback.go`（三条"能不能"），真跑的那一下走 **CLI 与界面共用**的
	// `internal/rollback.Perform`（7 条注入点只接一遍 —— 接错的表现是"回滚跑过了、文件没回来"）。
	//
	// **会话库没开就不挂**（与别处同一口径：没接线 → 端点不注册 → 404 而不是假装成功）。
	// `Config` / `GateEnv` 都是**调用时现读**（闸门状态看的是这一次请求时的环境，
	// 配置则是"设置页刚存的"要能立刻看见 —— 装配期快照会漏掉变化，§10.4 第 18 条）。
	if sessions != nil {
		// 预览（只读）与执行**同一份判据层**：`rollbackTarget` 那三道检查只写一次，
		// 于是"能预览"和"能执行"不会出现两种口径（一个说能、一个说不能）。
		system.Deps.SessionRollbackPlan = func(sessionID string) (any, error) {
			return SessionRollbackPlan(SessionRollbackDeps{
				Sessions:   sessions,
				SessionDir: workers.SessionDir,
				Running: func(id string) bool {
					session, present := workers.Get(id)
					return present && !session.Done()
				},
				Plan: func(sessionDir string, projectRoot string,
					deployMethod string) (rollback.Preview, error) {
					return rollback.Plan(rollback.Options{
						Config:  loadConfig,
						Environ: getenv,
					}, sessionDir, projectRoot, deployMethod)
				},
			}, sessionID)
		}
		system.Deps.SessionRollback = func(sessionID string) (any, error) {
			return SessionRollback(SessionRollbackDeps{
				Sessions:   sessions,
				SessionDir: workers.SessionDir,
				Running: func(id string) bool {
					session, present := workers.Get(id)
					return present && !session.Done()
				},
				Perform: func(sessionDir string, projectRoot string,
					deployMethod string) ([]string, error) {
					// M3 · D2：这条路由**已经要求**请求体带 `{"confirm": true}`
					// （`httpapi.sessionRollback`，不给就 400、钩子一次都不调）⇒ 走到这里
					// 时用户已经显式确认过。所以界面这条走**确认档**：k8s / helm / systemd
					// 会真的执行「资源下线」（系统级单元只印命令，D4）。
					// CLI 的 `rollback` 子命令（没有 --confirm 参数，命令树冻结）仍走 `Perform`。
					return rollback.PerformConfirmed(rollback.Options{
						Config:  loadConfig,
						Environ: getenv,
					}, sessionDir, projectRoot, deployMethod)
				},
				Verify: func(sessionDir string, projectRoot string,
					deployMethod string) (rollback.Check, error) {
					return rollback.Verify(rollback.Options{
						Config:  loadConfig,
						Environ: getenv,
					}, sessionDir, projectRoot, deployMethod)
				},
				// 端口/HTTP 探测都只连回环地址，不碰外网 ⇒ 不需要 `DEPLOYFIX_VERIFY_ALLOW_NETWORK`
				// （那是"允许出网"的闸门，不是"允许看本机端口"的闸门）。
				Health: func(targets []rollback.Target) rollback.StoppedProbe {
					// v0.56.134：端口能连上时再发一次 HTTP —— 分得清"这套服务还在跑"
					// 与"别人占了这个端口"，而这两种情况用户要做的事完全不同。
					return rollback.ProbeStoppedTargets(targets, net.DialTimeout, httpProbe)
				},
				// 回滚**之前**那张相（v0.56.140）：与上面同一个 `recordProbeTargets`、同一个
				// `httpProbe`（绕代理、不跟跳转），保证"回滚前"和"回滚后"问的是同一批目标、
				// 用的是同一把尺子 —— 两套口径会得出自相矛盾的两句话。
				Serving: func(targets []rollback.Target) rollback.ServingProbe {
					return rollback.ProbeServingTargets(targets, net.DialTimeout, httpProbe)
				},
			}, sessionID)
		}
		// 重新核验（v0.56.134）：与执行/预览共用 `rollbackTarget` 那三道检查，
		// 只是把「现在再问一次」这件事单独暴露出来。
		system.Deps.SessionRollbackCheck = func(sessionID string) (any, error) {
			return SessionRollbackCheck(SessionRollbackDeps{
				Sessions:   sessions,
				SessionDir: workers.SessionDir,
				Running: func(id string) bool {
					session, present := workers.Get(id)
					return present && !session.Done()
				},
				Health: func(targets []rollback.Target) rollback.StoppedProbe {
					return rollback.ProbeStoppedTargets(targets, net.DialTimeout, httpProbe)
				},
			}, sessionID)
		}
	}
	// 桥表挂到 System 上（验收/单测要看"桥有没有被回收"、拿它的 Stream 读帧）。
	system.RemoteBridges = bridges
	if sessions != nil {
		system.Deps.ListSessions = workers.List
	} else {
		system.Deps.ListSessions = func() ([]map[string]any, error) { return []map[string]any{}, nil }
	}
	system.Server = httpapi.New(system.Deps)
	return system
}

// OpenSessions 开会话库（`<Home>/sessions.db`）—— 交给调用方决定什么时候真建库。
func OpenSessions(home string) (*store.Store, error) {
	return store.Open(filepath.Join(home, "sessions.db"))
}

// sessionCommandsReader 把会话库的 `commands` 读面折成 `deployed.Env.CommandsFn` 要的形状
// （参考实现 `deployed.session_open_commands(session_id, store=None)` 里"自己开库"那一段的对位）。
//
// 两件事都靠它才在生产里真的跑起来（见 `Build` 里那一段注释）：
//   - v0.56.46 老登记自愈（点启动时补齐"会话结束时还开着"的命令）；
//   - v0.56.97 按 cwd 只收自己那一行的命令（多组件项目点哪行起哪行）。
//
// `sessions == nil` ⇒ 返回 nil（= 这一格不接，`SessionOpenCommands` 直接回空表，
// 老行为逐字节不变）。**不许在这里兜底造命令**：读不到就如实读不到。
//
// `argv` 这一格**保持 JSON 文本原样**：`store.Commands` 的注释写明「argv 是 JSON 文本，
// 与 Python 一致不在这里解析」，解析由 `deployed.SessionOpenCommands` 自己做
// （`internal/deployed/lifecycle.go:823-853` 里那段 `pyjson.Decode`）—— 折两次会把
// "解不开的行跳过"这条判据从 `deployed` 域挪到本层，那是两处口径。
//
// **v0.56.171 起只读「还开着的」行**（`store.OpenCommands`：`exit_code` 与 `end_reason` 都
// 为 NULL）。以前这里是 `sessions.Commands` 全读，过滤靠调用方那一个 `exit_code != nil`
// 兜底 —— 那等于把判据交给「每个调用方都记得过滤」。而它下游是「启动」按钮：多返回一条
// 已经结束的命令，用户点一下就把死进程再拉一遍。判据放在 SQL 里，调用方不必再讲纪律。
func sessionCommandsReader(sessions *store.Store) deployed.Commands {
	if sessions == nil {
		return nil
	}
	return func(sessionID string) ([]map[string]any, error) {
		rows, err := sessions.OpenCommands(sessionID)
		if err != nil {
			return nil, err
		}
		out := make([]map[string]any, 0, len(rows))
		for _, row := range rows {
			out = append(out, capabilities.ObjectAsMap(row))
		}
		return out, nil
	}
}

// SelfcheckWork 是 `POST /api/selfcheck` 与 `/api/selfcheck/start` 的工作体
// （参考实现 `selfcheck(body)` / `selfcheck_start(work)` 里的那段）。
//
// 三条判据照抄：
//   - 空 `location` → 不接项目，直接出载荷（没有 `project` 段）；
//   - 项目接入失败 → 报错（路由转成 **400 +「项目接入失败: …」**）；
//   - 成功 → 载荷末尾**追加** `project`（`{root, stack, deploy_method}`，键序照抄）。
//
// `config` **必须由调用方按请求现取**（参考实现那两处都是 `_selfcheck_payload(env, _load_cfg(), …)`
// —— 在 `work()` 里面读，不是装配期快照）。第十九条轨道之前这里写死的是 `map[string]any{}`，
// 后果（用户 2026-09-23 报的）：「设置页存了 api_key，新会话里 LLM 那一行还是
// **LLM 就绪 — 没有可用的 LLM provider（api_key 是占位符且无本地兜底）**」——
// 空配置 ⇒ `providers` 为空 ⇒ `CheckLLM` 直接落最后那一档，用户配的东西一个字节都没读到。
func SelfcheckWork(intakeDeps intake.Deps, selfcheckDeps selfcheck.Deps,
	envDeps envfingerprint.Deps, config map[string]any, location string, fix bool,
	progress func(string)) (any, error) {
	if config == nil {
		config = map[string]any{}
	}
	build := func(profile *models.ProjectProfile) (*pyjson.Object, error) {
		payload, err := SelfcheckPayload(selfcheckDeps, SelfcheckInputs{
			Env:      envFacts(envfingerprint.CollectEnv(envDeps)),
			Config:   config,
			Profile:  profile,
			AutoFix:  fix,
			Progress: progress,
			ReadMeta: intakeDeps.ReadMeta,
			ComposeFacts: func(path string) ([]int, []string) {
				return selfcheck.ComposeFacts(selfcheckDeps, path)
			},
		})
		if err != nil {
			return nil, err
		}
		if profile != nil {
			payload.Set("project", ProjectSummary(profile))
		}
		return payload, nil
	}
	if location == "" {
		return build(nil)
	}
	profile, err := intakeDeps.PrepareProject(location, nil)
	if err != nil {
		return nil, &HTTPError{Status: 400, Message: "项目接入失败: " + err.Error()}
	}
	return build(profile)
}

// ── 子装配（nil → 生产 `System()`）────────────────────────────────────────────

func intakeValue(opts SystemOptions, getenv func(string) string) intake.Deps {
	if opts.Intake != nil {
		return *opts.Intake
	}
	return intake.System(intake.SystemOptions{GateEnv: getenv})
}

func selfcheckValue(opts SystemOptions, getenv func(string) string) selfcheck.Deps {
	if opts.Selfcheck != nil {
		return *opts.Selfcheck
	}
	return selfcheck.System(selfcheck.SystemOptions{GateEnv: getenv})
}

func depsValue(opts SystemOptions, getenv func(string) string) deps.Deps {
	if opts.Deps != nil {
		return *opts.Deps
	}
	return deps.System(deps.SystemOptions{GateEnv: getenv})
}

func envValue(opts SystemOptions, getenv func(string) string) envfingerprint.Deps {
	if opts.Envfingerprint != nil {
		return *opts.Envfingerprint
	}
	return envfingerprint.System(envfingerprint.SystemOptions{GateEnv: getenv})
}

func procsValue(opts SystemOptions) procs.Deps {
	if opts.Procs != nil {
		return *opts.Procs
	}
	return procs.System()
}

// ── 生产助手 ───────────────────────────────────────────────────────────────

// sessionRegistry 把 `internal/tools` 的注册表接到 `agent.Registry`。
//
// 为什么要自己包一层：`agent.System` 的默认注册表把 `tools.SystemOptions.Events`
// 硬编码成 `nil`，于是 `log_line`（命令边跑边逐行推）到不了 SSE 帧；
// 这一层手里有**会话总线**，就按会话接上。
type sessionRegistry struct {
	registry *tools.ToolRegistry
	deps     tools.Deps
}

func (r sessionRegistry) Schemas() []any { return r.registry.Schemas() }

func (r sessionRegistry) Execute(name string, args *pyjson.Object, ctx *agent.Context) tools.ToolResult {
	return r.registry.Execute(r.deps, name, args, ctx.ToolContext)
}

// procsRecorder 把 `internal/procs` 接到 `tools.BgRecorder`（后台启的服务登记进 `procs.json`）。
type procsRecorder struct {
	home string
	deps procs.Deps
}

func (p procsRecorder) Record(pid int, root string, cwd string, argv []string, sessionID string,
	sessionDir string, port int, logPath string, label string) {
	// ⚠ 两个签名的**最后两个参数顺序相反**（`tools.BgRecorder` 是 `(logPath, label)`、
	// `procs.Record` 是 `(label, logPath)`）—— 照抄时最容易在这里把日志路径与标签互换。
	procs.Record(p.home, p.deps, pid, root, cwd, argv, sessionID, sessionDir, port, label, logPath)
}

// listSessionSummaries 是诊断包要的"最近会话摘要"（`diag.ListSessions`）。
func listSessionSummaries(home string, limit int) (any, error) {
	db, err := store.Open(filepath.Join(home, "sessions.db"))
	if err != nil {
		return []any{}, err
	}
	defer func() { _ = db.Close() }()
	rows, err := db.List(limit)
	if err != nil {
		return []any{}, err
	}
	out := make([]any, 0, len(rows))
	for _, row := range rows {
		out = append(out, row)
	}
	return out, nil
}

func gcPruneSessions(db *store.Store, home string, keep int, maxAge int) []string {
	if db == nil {
		return []string{}
	}
	return gc.PruneSessions(db, filepath.Join(home, "sessions"), keep, maxAge, timeNowUTC())
}

func gcPruneOrphans(db *store.Store, home string) []string {
	known := map[string]bool{}
	if db != nil {
		if rows, err := db.List(1000); err == nil {
			for _, row := range rows {
				id, _ := row.Get("id")
				known[pyStrOr(id)] = true
			}
		}
	}
	return gc.PruneOrphanDirs(filepath.Join(home, "sessions"), known, gc.OrphanMinAgeDays, timeNowUTC())
}

// ── 小的生产助手 ─────────────────────────────────────────────────────────────

func osEnvironMap() map[string]string {
	out := map[string]string{}
	for _, item := range os.Environ() {
		for index := 0; index < len(item); index++ {
			if item[index] == '=' {
				out[item[:index]] = item[index+1:]
				break
			}
		}
	}
	return out
}

func osStat(path string) (bool, bool) {
	info, err := os.Stat(path)
	if err != nil {
		return false, false
	}
	return true, info.IsDir()
}

func osWriteFile(path string, text string) error {
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		_ = os.MkdirAll(dir, 0o755)
	}
	return os.WriteFile(path, []byte(text), 0o644)
}

func expandHome(value string) string {
	if value != "" {
		return value
	}
	if home, err := os.UserHomeDir(); err == nil {
		return home
	}
	return ""
}

func cwd() string {
	dir, err := os.Getwd()
	if err != nil {
		return ""
	}
	return dir
}

// derefString 复刻 `str(x or "")`（`nil` → ""；`_spawn_session` / `detect_deploy_method`
// 这两处传的就是可能为 nil 的指针）。
func derefString(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func executablePath() string {
	path, err := os.Executable()
	if err != nil || path == "" {
		return ""
	}
	return path
}

// timeNowUTC 是回收窗口的"现在"（`datetime.now(timezone.utc)`）。
func timeNowUTC() time.Time { return time.Now().UTC() }
