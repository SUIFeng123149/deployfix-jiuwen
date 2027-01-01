package cli

import (
	"io"
	"path/filepath"

	"deployfix/src/internal/config"
	"deployfix/src/internal/connections"
	"deployfix/src/internal/doctor"
	"deployfix/src/internal/engine"
	"deployfix/src/internal/folderpick"
	"deployfix/src/internal/intake"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/secrets"
	"deployfix/src/internal/settings"
	"deployfix/src/internal/setupwizard"
	"deployfix/src/internal/store"
	"deployfix/src/internal/toolchain"
	"deployfix/src/internal/web"
)

// SystemOptions 生产装配里"由调用方决定"的部分（缺一个就 panic，不许静默兜底）。
type SystemOptions struct {
	// Version `deployfix.__version__`（必填）。
	Version string
	// ProgName 用法行里的程序名（必填；入口按 `filepath.Base(os.Args[0])` 给）。
	ProgName string
	// Home 数据目录（`config.APP_DIR`），必填。
	Home string
	// ConfigFile 配置文件路径（`config.CONFIG_FILE`），必填。
	ConfigFile string
	Environ    func(string) string
	// Stdout / Stderr 两条输出流（必填）。
	Stdout         io.Writer
	Stderr         io.Writer
	Width          int
	Specs          *toolchain.SpecsState
	Registry       *intake.Registry
	ConnectionsEnv map[string]string
	BaseDir        string
}

func System(opts SystemOptions) Deps {
	switch {
	case opts.Version == "":
		panic("cli: System 需要 Version（`deployfix.__version__`）")
	case opts.ProgName == "":
		panic("cli: System 需要 ProgName")
	case opts.Home == "":
		panic("cli: System 需要 Home（数据目录）")
	case opts.ConfigFile == "":
		panic("cli: System 需要 ConfigFile")
	case opts.Environ == nil:
		panic("cli: System 需要 Environ")
	case opts.Stdout == nil || opts.Stderr == nil:
		panic("cli: System 需要 Stdout / Stderr")
	}

	home := opts.Home
	configFile := opts.ConfigFile
	env := opts.Environ
	width := opts.Width
	if width <= 0 {
		width = 80
	}

	loadCooked := func() map[string]any {
		table, err := config.LoadConfig(configFile)
		if err != nil || table == nil {
			return map[string]any{}
		}
		return table
	}

	settingsDeps := settings.Deps{
		LoadConfig: loadCooked,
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
					if row, ok := item.(map[string]any); ok {
						providerRows = append(providerRows, row)
						continue
					}
					if row, ok := item.(*pyjson.Object); ok {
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

	toolDeps := toolchain.System(toolchain.SystemOptions{Specs: opts.Specs, GateEnv: env})
	toolSpecs := toolDeps.Specs

	registry := opts.Registry
	if registry == nil {
		registry = intake.SystemRegistry()
	}
	connectionDeps := connections.System()
	connectionOptions := connections.Options{Environ: opts.ConnectionsEnv}

	var engineDeps engine.Deps
	engineDeps = engine.System(engine.SystemOptions{
		Version: opts.Version,
		GateEnv: env,
		AppDir:  func() string { return home },
		CreateApp: func() (any, error) {
			sessions, err := web.OpenSessions(home)
			if err != nil {
				return nil, err
			}
			system := web.Build(web.SystemOptions{
				Version:    opts.Version,
				Home:       home,
				ConfigFile: configFile,
				Token: func() string {
					token, _ := engineDeps.ReadToken(nil)
					return token
				},
				GateEnv:  env,
				Sessions: sessions,
			})
			return system.Handler(), nil
		},
	})

	wizardDeps := setupwizard.System(setupwizard.SystemOptions{
		Version:    opts.Version,
		Home:       home,
		ConfigFile: configFile,
		GateEnv:    env,
	})

	lineStream := secrets.SystemStream(opts.Stdout)

	facts := systemFacts{
		Version:        opts.Version,
		Home:           home,
		ConfigFile:     configFile,
		Environ:        env,
		Stdout:         opts.Stdout,
		Stderr:         opts.Stderr,
		Width:          width,
		ConnectionsEnv: opts.ConnectionsEnv,
		BaseDir:        opts.BaseDir,
		Registry:       registry,
		LineStream:     lineStream,
	}
	deps := Deps{
		Version:  opts.Version,
		ProgName: opts.ProgName,
		Home:     opts.Home,
		Width:    width,
		Stdout:   opts.Stdout,
		Stderr:   opts.Stderr, LoadConfig: func() (map[string]any, error) { return config.LoadConfig(configFile) },
		SettingsSnapshot: func() map[string]any { return settings.Snapshot(settingsDeps) },
		SettingsApply: func(items []any) (map[string]any, error) {
			return settings.Apply(items, settingsDeps)
		},
		Templates: func() ([]any, error) { return registry.Catalog() },
		ToolList: func(cfg map[string]any) ([]any, error) {
			return toolchain.ListInstalled(toolDeps, cfg)
		},
		ToolImage: func(key string) (string, bool) {
			if toolSpecs == nil {
				return "", false
			}
			spec, err := toolSpecs.Get(key)
			if err != nil || spec == nil {
				return "", false
			}
			return spec.ContainerImage, true
		},
		ToolsDir: func(cfg map[string]any) string { return toolchain.ToolsDir(toolDeps, cfg) },
		ListRemotes: func() ([]any, error) {
			rows, err := connectionDeps.ListRemotes(connectionOptions)
			if err != nil {
				return nil, err
			}
			out := make([]any, 0, len(rows))
			for _, row := range rows {
				out = append(out, row)
			}
			return out, nil
		},
		Sessions: func(limit int) ([]any, error) {
			db, err := store.Open(filepath.Join(home, "sessions.db"))
			if err != nil {
				return nil, err
			}
			defer func() { _ = db.Close() }()
			rows, err := db.List(limit)
			if err != nil {
				return nil, err
			}
			out := make([]any, 0, len(rows))
			for _, row := range rows {
				out = append(out, row)
			}
			return out, nil
		},

		EngineStart: func(config map[string]any, host string, port int,
			waitS float64) (*engine.Info, error) {
			return engineDeps.Start(config, engine.StartOptions{
				Host: host, Port: port, WaitS: &waitS,
			})
		},
		EngineStop: func(config map[string]any, timeout float64) (bool, error) {
			return engineDeps.Stop(config, engine.StopOptions{Timeout: &timeout})
		},
		EngineStatus: func(config map[string]any) (*engine.Info, error) {
			return engineDeps.Status(config), nil
		},
		EngineTokenPath: func(config map[string]any) string {
			return engineDeps.TokenPath(config)
		},
		EngineServe: func(host string, port int) error {
			return engineDeps.Serve(host, port)
		},
		PickFolder: func(args []string, out io.Writer) int {
			return folderpick.System().Main(args, out)
		},
		SetupRun: func(options setupwizard.RunSetupOptions) (*setupwizard.SetupResult, error) {
			if options.Provisioner == nil {
				override := options.BackendOverride
				options.Provisioner = func(key string) (bool, string, error) {
					ok, message := setupwizard.Provision(wizardDeps, options.Config, key, override,
						nil)
					return ok, message, nil
				}
			}
			return setupwizard.RunSetup(wizardDeps, options)
		},
		SetupInteractive: wizardDeps.IsTTY,
		SetupPrompt: func(prompt string, out io.Writer) string {
			stream := lineStream
			stream.Out = out
			stream.Interactive = false
			result := secrets.ReadLineEOF(stream, prompt)
			if result.Kind != secrets.LineInput {
				return ""
			}
			return result.Text
		},
		DoctorRun: func(options doctor.CommandOptions) (doctor.CommandResult, error) {
			return doctor.RunCommand(doctor.System(doctor.SystemOptions{GateEnv: opts.Environ}),
				options)
		},
	}
	systemWire(&deps, facts)
	return deps.Require()
}

type systemFacts struct {
	// Version `deployfix.__version__`。
	Version string
	// Home 数据目录（`config.APP_DIR`）。
	Home string
	// ConfigFile 配置文件路径（`config.CONFIG_FILE`）。
	ConfigFile string
	Environ    func(string) string
	// Stdout / Stderr 两条输出流（少数钩子需要往流上写东西，例：`eval` 的进度）。
	Stdout io.Writer
	Stderr io.Writer
	Width  int
	// ConnectionsEnv 连接层的数据目录覆盖（`DEPLOYFIX_HOME`；`connections.Options.Environ`）。
	ConnectionsEnv map[string]string
	// BaseDir `dopt.normalize(..., base_dir=…)` 的基目录（`SystemOptions.BaseDir`；
	// 空 = 相对路径原样保留）。
	BaseDir    string
	Registry   *intake.Registry
	LineStream secrets.Stream
}

func (f systemFacts) loadConfig() map[string]any {
	table, err := config.LoadConfig(f.ConfigFile)
	if err != nil || table == nil {
		return map[string]any{}
	}
	return table
}

func Run(deps Deps, argv []string) int {
	if deps.Width <= 0 {
		deps.Width = 80
	}
	if deps.ProgName == "" {
		deps.ProgName = "deployfix"
	}
	if deps.Stdout == nil {
		deps.Stdout = discard{}
	}
	if deps.Stderr == nil {
		deps.Stderr = discard{}
	}
	return execute(deps, argv)
}

var implementedCommands = map[string]bool{
	"version":       true,
	"status":        true,
	"templates":     true,
	"tools list":    true,
	"remote list":   true,
	"config get":    true,
	"config set":    true,
	"config list":   true,
	"engine start":  true,
	"engine stop":   true,
	"engine status": true,
	"engine serve":  true,
	"pick-folder":   true,
	"setup":         true,
	"doctor":        true,

	"init":                true,
	"config":              true, // 裸 `config`（不带子命令时的回调）
	"check":               true, // 第十批 C 轨留下的命令体（`internal/checker.RunCommand`）
	"eval run":            true, // 第十批 D 轨留下的命令体（`internal/eval`）
	"gc":                  true,
	"diag":                true,
	"selfcheck":           true,
	"deps up":             true,
	"deps down":           true,
	"tools install":       true,
	"tools remove":        true,
	"kb search":           true,
	"kb case":             true,
	"kb review":           true,
	"kb vote":             true,
	"kb drop":             true,
	"kb reindex":          true,
	"kb sync":             true,
	"agent":               true,
	"web":                 true,
	"service plan":        true,
	"service install":     true,
	"service uninstall":   true,
	"service status":      true,
	"remote add":          true,
	"remote remove":       true,
	"remote probe":        true,
	"remote capabilities": true,

	"report":        true,
	"replay":        true,
	"rollback":      true,
	"remote secret": true,
	"remote doctor": true,
	"remote deploy": true,

	"diagnose":         true,
	"up":               true,
	"resume":           true,
	"ask":              true,
	"client":           true,
	"update":           true,
	"install-client":   true,
	"uninstall-client": true,
}

type discard struct{}

func (discard) Write(data []byte) (int, error) { return len(data), nil }
