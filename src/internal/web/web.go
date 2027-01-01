package web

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

const InjectionPointCount = 19

// SystemOptions 生产装配里"由调用方决定"的部分（引擎启动处给）。
type SystemOptions struct {
	Version string
	// Home 引擎数据目录（`config.APP_DIR`）。
	Home string
	// ConfigFile 配置文件路径（`config.CONFIG_FILE`）。
	ConfigFile string
	Token      func() string
	IndexHTML  string
	PID        int
	GateEnv    func(string) string
	Environ    func() map[string]string
	Stat       StatFunc
	WriteFile  func(path string, text string) error
	ExpandHome string
	BaseDir    string

	Intake         *intake.Deps
	Selfcheck      *selfcheck.Deps
	Deps           *deps.Deps
	Envfingerprint *envfingerprint.Deps
	Tools          *tools.Deps
	Procs          *procs.Deps
	Sessions       *store.Store
	FolderPick     *folderpick.Deps
	Backfill       *BackfillDeps
	AgentDepsFor   func(session *LiveSession, sessionDir string) agent.Deps
	ProgressJobs   *httpapi.ProgressJobs
	RemoteDeploy   *RemoteDeployDeps
}

// System 是装好的整个 Web 面。
type System struct {
	Options  SystemOptions
	Deps     httpapi.Deps
	Backfill BackfillDeps
	// Server HTTP 面（含 v1 鉴权中间件）。
	Server        *httpapi.Server
	Workers       *Workers
	Sessions      *store.Store
	RemoteBridges *RemoteBridges
	Static        webstatic.Deps
	RunnerOptions SessionRunnerOptions
}

func (s *System) Handler() http.Handler {
	handler := s.Server.Handler()
	if s.Options.IndexHTML != "" {
		return handler
	}
	return s.Static.Handler(handler)
}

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
	sessionTools := func(session *LiveSession) tools.Deps {
		if opts.Tools != nil {
			return *opts.Tools
		}
		return tools.System(tools.SystemOptions{
			GateEnv: getenv,
			Events:  logLineSink{bus: session.Bus},
			Pids:    procsRecorder{home: home, deps: procsDeps},
			Config:  loadConfig(),
			Cancel:  session.CancelSignal(),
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
		return SelfcheckPayload(selfcheckDeps, SelfcheckInputs{
			Env: envFacts(envfingerprint.CollectEnv(envDeps)), Config: cfg, AutoFix: false,
			ReadMeta: intakeDeps.ReadMeta,
			ComposeFacts: func(path string) ([]int, []string) {
				return selfcheck.ComposeFacts(selfcheckDeps, path)
			},
		})
	}

	deployedEnv := deployed.SystemEnv(home)

	folderPickDeps := folderpick.System()
	if opts.FolderPick != nil {
		folderPickDeps = *opts.FolderPick
	}

	reuser := reuse.System(reuse.SystemOptions{GateEnv: getenv})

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
				Registry: portObserverRegistry{
					inner: sessionRegistry{
						registry: tools.DefaultRegistry(),
						deps:     sessionTools(session),
					},
					session: session,
				},
				Cancel: session.CancelSignal(),
			})
		}
	}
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
		AgentDepsFor:            agentDepsFor,
		WriteFile:               writeFile,
		Backfill:                backfillDeps,
		BackfillEnabled:         true,
		AutoStartJiuwen:         autoStartJiuwen,
		AutoStartJiuwenWithRoot: autoStartJiuwenWithRoot,
		WaitJiuwen:              jiuwen.Wait,
		CancelJiuwen:            jiuwen.Cancel,
		JiuwenSession:           jiuwenSession,
		ScopeAttach:             workers.AttachScopeUnits,
	}
	workers.Runner = RunSession(runnerOptions)

	progressJobs := opts.ProgressJobs
	if progressJobs == nil {
		progressJobs = httpapi.NewProgressJobs(nil, 0)
	}

	expandedHome := expandHome(opts.ExpandHome)
	askDeps := AskDeps{
		Home:       expandedHome,
		LoadConfig: loadConfig,
		Cwd:        func() string { return workers.BaseDir },
		Path:       func(value string) AskPath { return NewAskPath(value) },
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
				return nil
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
	deployedEnv.CommandsFn = sessionCommandsReader(sessions)
	static := webstatic.System(webstatic.SystemOptions{GateEnv: getenv, Version: opts.Version})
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
		ListDeployed: func() ([]map[string]any, error) {
			rows := deployedEnv.ListWithStatus()
			out := make([]map[string]any, 0, len(rows))
			for index, row := range rows {
				switch row.(type) {
				case map[string]any, *pyjson.Object:
					mapped := capabilities.ObjectAsMap(row)
					backend := backendPortsOf(intakeDeps, pyStrOr(mapped["root"]))
					if points := deployedRowEndpointsWith(home, mapped, backend); points != nil {
						mapped["access_points"] = points
					}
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
		LLMPresets:          func() any { return LLMPresets() },
		LLMModels: func(provider string, baseURL string, apiKey string) (any, error) {
			return LLMModels(LLMModelsDeps{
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
		LiveSession: func(sessionID string) (any, bool) {
			session, present := workers.Get(sessionID)
			if !present {
				return nil, false
			}
			return session.Status(), true
		},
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
			return SelfcheckWork(intakeDeps, selfcheckDeps, envDeps, loadConfig(),
				location, fix, progress)
		},
		SessionsCreate: func(location string, mission string, deployMode string,
			deployDir any, port any, text string) (any, error) {
			options, err := workers.NormalizeDeployOptions(deployDir, port)
			if err != nil {
				return nil, optionsStatusError(err)
			}
			if goal := intake.ExtractGoal(text, &location); goal != "" {
				options.Set("goal", goal)
			}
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
		Ask: func(body *pyjson.Object) (any, error) { return Ask(askDeps, body) },
		DeployedStopHolders: func(itemID string, targets []any) (any, bool) {
			row, found := deployedEnv.Get(itemID)
			if !found {
				return nil, false
			}
			return deployedEnv.StopHolders(row, targets), true
		},
		DeployedAction: func(itemID string, action string) (any, bool) {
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
			return pyjson.NewObjectFrom(pyjson.F("ok", deployedEnv.Remove(itemID))), true
		},
		StorageDataSetDir: func(target string, migrate bool, move bool,
			dryRun bool) (any, error) {
			if migrate {
				return storageDeps.Migrate(target, move, dryRun), nil
			}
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
			return folderPickDeps.ChooseFolder(initial, folderpick.DefaultTimeout), nil
		},
		OpenFolder: func(location string) (any, error) {
			return deployedEnv.OpenPath(location), nil
		},
		RemoteEvents:         bridges.Events,
		RemoteSessionStart:   bridges.StartRoute,
		RemoteSessionApprove: bridges.Approve,
		RemoteSessionStop:    bridges.Stop,
	}
	if sessions != nil {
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
				Health: func(targets []rollback.Target) rollback.StoppedProbe {
					return rollback.ProbeStoppedTargets(targets, net.DialTimeout, httpProbe)
				},
				Serving: func(targets []rollback.Target) rollback.ServingProbe {
					return rollback.ProbeServingTargets(targets, net.DialTimeout, httpProbe)
				},
			}, sessionID)
		}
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
	system.RemoteBridges = bridges
	if sessions != nil {
		system.Deps.ListSessions = workers.List
	} else {
		system.Deps.ListSessions = func() ([]map[string]any, error) { return []map[string]any{}, nil }
	}
	system.Server = httpapi.New(system.Deps)
	return system
}

func OpenSessions(home string) (*store.Store, error) {
	return store.Open(filepath.Join(home, "sessions.db"))
}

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

type sessionRegistry struct {
	registry *tools.ToolRegistry
	deps     tools.Deps
}

func (r sessionRegistry) Schemas() []any { return r.registry.Schemas() }

func (r sessionRegistry) Execute(name string, args *pyjson.Object, ctx *agent.Context) tools.ToolResult {
	return r.registry.Execute(r.deps, name, args, ctx.ToolContext)
}

type procsRecorder struct {
	home string
	deps procs.Deps
}

func (p procsRecorder) Record(pid int, root string, cwd string, argv []string, sessionID string,
	sessionDir string, port int, logPath string, label string) {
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
