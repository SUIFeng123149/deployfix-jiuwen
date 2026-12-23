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

// ── 生产装配 ─────────────────────────────────────────────────────────────────
//
// `System` 把 `Deps` 的 9 个注入点接到**已经迁完的包**上。它不是"入口"：机器事实
// （版本 / 数据目录 / 环境 / 两条输出流 / prog 名）**全部由调用方给** ——
// 这一层因此**一个机器原语都不持有**（`os` / `os/exec` / `net` / `syscall` 一个都不 import，
// 由 `TestLayerOwnsNoPrimitive` 的源码守卫钉住）。
//
// 入口在 `cmd/deployfix`（它读 `os.Args` / `os.Environ` / `os.Stdout`，用
// `config.AppDirOf` / `config.ConfigPathOf` 解析家目录指针文件 —— 与参考实现的 `__main__.py` 同侧）。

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
	// Environ 环境读取（必填 —— 闸门状态只看这一个入口）。
	Environ func(string) string
	// Stdout / Stderr 两条输出流（必填）。
	Stdout io.Writer
	Stderr io.Writer
	// Width 终端宽度（0 → 80）。
	Width int
	// Specs 工具链表缓存（nil → `toolchain.SystemSpecsState()` 那一份进程级缓存）。
	Specs *toolchain.SpecsState
	// Registry 模板注册表（nil → `intake.SystemRegistry()`）。
	Registry *intake.Registry
	// ConnectionsEnv 连接层的数据目录覆盖（nil → 用 Environ 里的 `DEPLOYFIX_HOME`）。
	ConnectionsEnv map[string]string
	// BaseDir `dopt.normalize(..., base_dir=…)` 的**基目录**（参考实现是 `os.getcwd()`）。
	//
	// 为什么是纯值字段而不是本层自己取：`internal/cli` **一个机器原语都不许持有**
	//（`TestLayerOwnsNoPrimitive` 连 `os` 都禁）⇒ 取 cwd 只能由入口给（与 `Version` /
	// `ProgName` / `Width` 同一档）。
	//
	// ⚠ **空值的语义**：`--deploy-dir` 给**相对路径**时**原样保留**（不接到 cwd 上）。
	// 参考实现接的是 `os.getcwd()`。当前入口（`cmd/deployfix`）**还没给这一格**
	// ⇒ 生产上暂时就是"原样保留"那一档（绝对路径不受影响）；补一行即可（见 docs_section
	// 的"合并轮 / 入口待办"）。
	BaseDir string
}

// System 生产装配。缺必填项**当场 panic**（响亮，不静默）。
//
// **自己调 `.Require()`**（第八批阶段 A / F 轨补上；原登记在 `internal/assemblyguard` 的例外表里，
// 那是一条跨轨边界的"移交"—— 现在闭合）：本层与 `internal/folderpick` 是**同一类真漏洞** ——
// `Deps` 有 `Require()`（15 个注入点逐项点名），但构造函数不调它、包里也没有测试对 `System()` 的
// 产物调 `Require()`（`assembly_test.go` 只对**手工拼的** `Deps` 调）⇒ 那 15 个注入点里
// "逐项非 nil"那圈判据**此前恒假**（`any(nil func) != nil`，§10.4 第 69 条），漏接要等用户
// 敲到那条命令才炸。`Run()` 那边"不在这里断言"的既有设计**不变**：未迁移的命令一个钩子都不需要，
// 断言由命令体自己调；这里断言的是**生产装配本身**是完整的（`System()` 15 个钩子全填，
// 所以这一句在生产上是纯增益）。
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

	// ① 配置读取（`config.load_config`）：错误按"没有用户配置"处理 —— 参考实现的
	//    `settings.snapshot()` 也把解析失败折成默认值（`load_config` 在 settings 里被兜住）。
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
		// `config.write_config_values(path, scalars=…, providers=…)` —— 参考实现的两个默认参数
		// 是 `section="llm"` / `create_sections=True`（`config.py` 的签名逐字如此）。
		WriteValues: func(scalars []settings.Scalar, providers []any) ([]string, error) {
			rows := make([][3]any, 0, len(scalars))
			for _, scalar := range scalars {
				rows = append(rows, [3]any{scalar.Section, scalar.Key, scalar.Value})
			}
			// `providers=None` 与"空表"是**两件事**：前者"不动这一段"，后者"把这一段重写成空"。
			// 参考实现的 `write_config_values(providers=None)` 就来自 `settings.apply` 在
			// 没有 providers 项时的传参 —— 传空表会把 `[[llm.providers]]` 整段重写并算成"改动过"
			// （金标 `config_set_ok` 只该报 1 项，实测踩到过这条）。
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

	// ② 工具链：探版本的**子进程闸门在 `internal/toolchain` 自己的生产原语上**
	//    （`EnvAllowProbe` = `DEPLOYFIX_TOOLCHAIN_ALLOW_PROBE`，默认关着）。
	toolDeps := toolchain.System(toolchain.SystemOptions{Specs: opts.Specs, GateEnv: env})
	toolSpecs := toolDeps.Specs

	// ③ 模板 / 连接 / 会话。
	registry := opts.Registry
	if registry == nil {
		registry = intake.SystemRegistry()
	}
	connectionDeps := connections.System()
	connectionOptions := connections.Options{Environ: opts.ConnectionsEnv}

	// ④ 引擎生命周期（`internal/engine`）：**闸门与落痕哨兵都在那一层的生产原语上**，
	//    本层只是把调用方已经解析好的数据目录/环境/闸门读取接过去。
	//
	//    ⚠ `AppDir` 必须显式给（不能用 `internal/engine` 的默认值 `config.AppDir`）：
	//    CLI 的 `Home` 是调用方解析出来的家目录（`cmd/deployfix` 走 `config.AppDirOf`），
	//    两者分叉就会出现"CLI 读 A、引擎写 B"这种最难查的错。
	//
	//    `CreateApp` = `web/app.py::create_app()` 的生产装配面（P3 第六块的 `internal/web`
	//    + P3 第八块的 `internal/webstatic`）：`Serve` 拿到的是**真 `http.Handler`**，
	//    其中 `/` 由 `go:embed` 的 `web/static/index.html` 副本服务 —— 这就是
	//    "`engine serve` 起来了但 `/` 是 404 白屏"那个缺口的落点（DECISIONS D35 ②）。
	//    会话库在**引擎自己的数据目录**里开（`web.OpenSessions`），与其它端点同源。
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

	// ④ 开箱向导（P5）：`internal/setupwizard` 的生产 deps —— 它的 `BuildCaps` 是
	//    `capabilities`、`RunSelfcheck` 是 `internal/selfcheck`、写 key 是
	//    `internal/config.SetLLMAPIKey`，三道原语上各自挂着闸门（见 `setupwizard/gates.go`）。
	wizardDeps := setupwizard.System(setupwizard.SystemOptions{
		Version:    opts.Version,
		Home:       home,
		ConfigFile: configFile,
		GateEnv:    env,
	})

	// 第十三批 · S3 轨：`ask` 的交互输入面 —— **进程级一份**（`os.Stdin` + 唯一的
	// 缓冲读入器 + 探测出来的 TTY 事实），提示语落 `opts.Stdout`。
	lineStream := secrets.SystemStream(opts.Stdout)

	// 第十一批 · H 轨：本批新接的命令钩子按组拆在 `run_*.go` 的 `system<组>` 里，
	// 每组只往 `deps` 上填**自己那一组**字段（`systemWire` 一处调用），最后统一 `Require()`。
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
		// `pick-folder`（隐藏子命令）：判据层整份在 `internal/folderpick` ——
		// 这里只把"参数 + 输出流"转过去（`cli/main.py` 也是 `fp.main([initial])` 一行）。
		// 生产那一份用 `folderpick.System()`（它的 `Run` 是 `internal/proc.RunText`：
		// 全树唯一的子进程入口）。
		PickFolder: func(args []string, out io.Writer) int {
			return folderpick.System().Main(args, out)
		},
		// ── 开箱向导（P5）：判据层整份在 `internal/setupwizard` ──────────────────
		//
		// 生产 deps 与 CLI 共用**同一个** `ConfigFile`（向导读 A、CLI 写 B 是最难查的错），
		// 闸门入口也共用 `opts.Environ`（关着时：子进程一个不起、配置一个字节不改）。
		// `_setup_provision`（`cli/main.py`）在这一层拼成缺省 provisioner：
		// `--backend` 覆盖 key、`build_capabilities(app_cfg)` 出计划、真执行走 `run_provision`。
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
		// SetupPrompt 的**读**那一半走 `lineStream`（与 `ask` 的四段对话框**共享同一个**
		// 缓冲读入器）—— 见 `lineStream` 的说明：两个 `bufio.Reader` 叠在同一个 fd 上
		// 会把预读的字节留在其中一个里（"用户输了三行、第二行凭空消失"）。
		// **契约一个字都没变**：提示写 `out`、EOF / 非交互 → 空串（`Interactive=false`
		// ⇒ 读到脚本喂进来的输入照样读，与 `setupwizard.systemPrompt` 逐条同义）。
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
		// ── 体检（第十批 · C 轨）：判据层整份在 `internal/doctor` ──────────────────
		//
		// 闸门入口复用 `opts.Environ`（与 `toolchain` / `settings` / `wizard` 同一个入口）：
		// 出网闸门 `DEPLOYFIX_DOCTOR_ALLOW_NETWORK` 关着时，`internal/doctor` 的两处原语
		// （`NewProvider` / `OllamaStatus`）**自己先拒绝**，本层不做任何"替它决定"的事。
		// `DoctorRun` 每次现造 deps：`doctor.System` 只是把包内真实现接到 `Deps` 上（无状态、
		// 无缓存），造一次的开销只有几个闭包 —— 换来的是"钩子与生产装配同源"（不许出现
		// 第二份装配）。
		DoctorRun: func(options doctor.CommandOptions) (doctor.CommandResult, error) {
			return doctor.RunCommand(doctor.System(doctor.SystemOptions{GateEnv: opts.Environ}),
				options)
		},
	}
	systemWire(&deps, facts)
	return deps.Require()
}

// systemFacts 是各组的 `system<组>` 接线函数**都要读**的那几个机器事实。
//
// 为什么要有这个结构：第十一批的 26 条命令各有一组钩子，接线函数按组拆在 `run_*.go` 里
// （别把 `System()` 撑成几百行）；每个 `system<组>` 只往 `Deps` 上填**自己那一组**字段，
// 谁都不许读机器 —— 机器事实一律从这里进（与 `SystemOptions` 同一条纪律：
// 版本 / 数据目录 / 配置文件 / 环境 / 两条输出流**全部由调用方给**）。
type systemFacts struct {
	// Version `deployfix.__version__`。
	Version string
	// Home 数据目录（`config.APP_DIR`）。
	Home string
	// ConfigFile 配置文件路径（`config.CONFIG_FILE`）。
	ConfigFile string
	// Environ 环境读取（**闸门状态只看这一个入口**）。
	Environ func(string) string
	// Stdout / Stderr 两条输出流（少数钩子需要往流上写东西，例：`eval` 的进度）。
	Stdout io.Writer
	Stderr io.Writer
	// Width 终端宽度（0 → 80）。
	Width int
	// ConnectionsEnv 连接层的数据目录覆盖（`DEPLOYFIX_HOME`；`connections.Options.Environ`）。
	ConnectionsEnv map[string]string
	// BaseDir `dopt.normalize(..., base_dir=…)` 的基目录（`SystemOptions.BaseDir`；
	// 空 = 相对路径原样保留）。
	BaseDir string
	// Registry 模板注册表（`ask` 的 `get_template` / `match_templates` / `template_keys`
	// 都走它 —— 与 `Deps.Templates` 那个清单钩子**同一份实例**）。
	Registry *intake.Registry
	// LineStream `ask` 的四段对话框 + `SetupPrompt` 共用的**唯一**交互输入面
	//（`os.Stdin` + 一个缓冲读入器 + 探测出来的 TTY 事实；`System()` 里造一次）。
	LineStream secrets.Stream
}

// loadConfig 读一份配置（**按"没有用户配置"处理**：与 `System()` 里那个 `loadCooked`
// 逐字同口径 —— 解析失败折成空表，绝不因为配置文件坏了而让整条命令不可用）。
func (f systemFacts) loadConfig() map[string]any {
	table, err := config.LoadConfig(f.ConfigFile)
	if err != nil || table == nil {
		return map[string]any{}
	}
	return table
}

// Run 是一条命令的入口：跑 argv，返回退出码。
//
// 值层面的默认值在这里补齐（宽度 / prog 名 / 输出流）；**注入点不在这里断言** ——
// 未迁移的命令一个钩子都不需要，`Require()` 由真正要跑的那些命令体自己调
// （缺钩子 = 装配错误 → 当场 panic 点名，见 `Deps.Require`）。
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

// implementedCommands 是**本轮真的接了实现**的命令路径（覆盖账本的"已实现"那一半）。
//
// 它与 `notMigrated` 必须**恰好覆盖命令树的全部命令**（`TestEveryCommandIsImplementedOrRegistered`
// 现算）；也必须与金标重放的"已实现"清单一致（`golden_test.go` 的 `cliCases`）。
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
	// `pick-folder`（隐藏子命令，P3 第十三块接线）：`internal/folderpick` 把
	// `folder_pick.py` 的五个公开名整份迁过来了 ⇒ 命令体只是转发。
	//
	// 与 `engine serve` 同一档：**它在已实现清单里但不在金标域里**（弹系统对话框 =
	// 交互面，没法在进程内重放）—— 命令体由 `pickfolder_test.go` 用注入的 `PickFolder`
	// 单独钉，协议本身由金标域 `folderpick`（27 例）与真机验收 `acceptance/47` 钉。
	"pick-folder": true,
	// `setup`（P5 接线）：`setup_wizard.py` 整模块迁到 `internal/setupwizard` ⇒ 命令体
	// （`run.go::commandSetup`）真跑：`--yes` / `--json` / 交互判定 / 三步编排 / 阻断项退出码。
	//
	// 与 `pick-folder` 同一档：**它在已实现清单里但不在 `testdata/golden/cli` 的用例里**
	// （那一屏是 rich 面板 + 活的机器探测，没法在 click 的进程内重放；`testdata/golden/cli`
	// 是既有金标域，本轮不碰）—— 命令体由 `setup_test.go` 用注入的钩子单独钉，
	// 判据本体由金标域 `setupwizard`（96 例）与真机 `acceptance/50` 钉。
	"setup": true,
	// `doctor`（第十批 · C 轨接线）：`doctor.py`（90 行）整模块迁到 `internal/doctor`
	// （`RunCommand` 把参考实现那五件事按**同一顺序**串好）⇒ 命令体（`run.go::commandDoctor`）
	// 只做"逐行写出 / 配置错误 → 1 / 全不可达 → 1"。
	//
	// 与 `setup` / `pick-folder` 同一档：**在已实现清单里但不在 `testdata/golden/cli` 的用例里**
	// （那一屏要真出网体检 provider，没法在 click 的进程内重放）—— 命令体由
	// `internal/cli` 的接线单测钉，判据本体由金标域 `doctor`（31 例）与真机 `acceptance/55` 钉。
	"doctor": true,

	// ── 第十一批 · H 轨（CLI 命令体装配：26 条里**真接了 23 条**）──────────────────
	//
	// 这 23 条的判据层都早已迁完（各自有金标域与验收程序），欠的只是"读 flag → 调包 →
	// 打印/回码"。每一条都由 `internal/cli` 的接线单测（注入钩子 + 断言退出码/stdout）
	// 单独钉；判据本体在金标域里（`checker` 46 / `evalrun` 66 / `gc` / `diag` /
	// `selfcheck` / `toolchain` / `deps` / `kb` / `agentstdio` / `winservice` /
	// `connections` 各自的用例）。
	//
	// **不在** `testdata/golden/cli` 的用例里（金标域只有 34 条 invocation，且
	// `testdata/golden/cli` 是既有域、本轮不碰）：它们的命令体是"活的机器探测 + 表格"，
	// 没法在 click 的进程内重放 —— 与 `setup` / `doctor` / `pick-folder` 同一档。
	"init":          true,
	"config":        true, // 裸 `config`（不带子命令时的回调）
	"check":         true, // 第十批 C 轨留下的命令体（`internal/checker.RunCommand`）
	"eval run":      true, // 第十批 D 轨留下的命令体（`internal/eval`）
	"gc":            true,
	"diag":          true,
	"selfcheck":     true,
	"deps up":       true,
	"deps down":     true,
	"tools install": true,
	"tools remove":  true,
	"kb search":     true,
	"kb case":       true,
	// 第十一批追加（G 轨交付 KB 写面之后）：`kb` 的**写面/出网面**五条也接了 ——
	// 闸门关着时**原样**打印 `kb.ErrWriteGateClosed` / `kb.ErrNetworkGateClosed` 并**非 0 退出**
	// （绝不许折成"没有匹配／完成 0 条"那个形状）。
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

	// ── 第十二批 · S 轨（判据层在第十一批 · F 轨就绪，缺的只是命令体）────────────────
	//
	// 三条：`report`（`internal/ui.SessionReport` + `internal/store` 读面 +
	// `git diff --stat` + KB 案例关联 + `--out` 落盘）、`replay`
	//（`internal/ui.ReplayTranscript` + `internal/agent` 的轨迹路径）、
	// `rollback`（`internal/agent.PerformRollback` + `internal/sandbox.SnapshotManager`）。
	//
	// 与 `setup` / `doctor` / `pick-folder` 同一档：**在已实现清单里但不在
	// `testdata/golden/cli` 的用例里**（那三条的判据面是"活的会话库 + 真 git 子进程 +
	// 真文件恢复"，没法在 click 的进程内重放）—— 命令体由 `internal/cli` 的接线单测钉
	//（注入钩子 + 断言退出码/stdout/关键行），判据本体由金标域 `session`(25) /
	// `uireport`(35) 与真机 `acceptance/61` 钉。
	"report":   true,
	"replay":   true,
	"rollback": true,
	// 第十二批 · S 轨（下半）：三条远端面 —— 判据层在 `internal/connections`
	//（第九批 W7/W8）+ `internal/secrets`（凭据库），第十一批只接了另外四条。
	//
	//	`remote secret`  凭据现状 / 存 / 删（`--stdin` 与 `--from-env` **真跑**；
	//	                 交互式不回显输入**没有原语** ⇒ 那一档响亮回"未执行" + 退出码 3）
	//	`remote doctor`  远程部署就绪自检（本机侧四项 + 每台目标一行）
	//	`remote deploy`  真 ssh 编排（事件直播 + 本地审批策略；D49 允许真 ssh）
	//
	// 与上面三条同一档：不在 `testdata/golden/cli` 的 invocation 里（判据面是
	// "活的凭据库 + 真 ssh"，没法在 click 的进程内重放）—— 接线单测 + 真机 `acceptance/61`。
	"remote secret": true,
	"remote doctor": true,
	"remote deploy": true,

	// ── 第十二批 · S2 轨（把剩下的命令体接完：会话三条 + C 组四条）──────────────────
	//
	// **T 组三条**（`diagnose` / `up` / `resume`）：判据层是 T 轨刚落盘的
	// `internal/web` 本地会话路（`NewLocalSession` / `RunToCompletion` / `TerminalPolicy` /
	// `RenderersConsumer`）+ 第十一批的 `internal/agent` 会话生命周期
	//（`StartSession` / `FinalizeSession`）。命令体在 `internal/cli/run_diagnose.go`，
	// 生产装配在 `system_session.go`。
	//
	// **C 组四条**（`client` / `update` / `install-client` / `uninstall-client`）：
	// 判据层分别在 `internal/clientshell` / `internal/release` / `internal/install`
	//（三条 `install*`/`update` 都会**真写安装目录** ⇒ 验收一律用临时 `--root`，D52）。
	//
	// 与前面每一批同一档：**在已实现清单里但不在 `testdata/golden/cli` 的用例里**
	//（判据面是"活的引擎 + 真凭据库 + 真安装目录 + 真网络"，没法在 click 的进程内重放）——
	// 命令体由 `internal/cli` 的接线单测钉（注入钩子 + 断言退出码/stdout 关键行），
	// 判据本体由金标域 `clientshell` / `release` / `install` 与两平台验收钉。
	//
	// ⚠ **`ask` 也在这一批销账**（第十三批 · S3 轨）：它是会话四条里最后一条，
	// 缺的不是判据层，而是**两块交互原语**（「带 EOF 语义的读行」+「不回显读一行」）——
	// 那两块落在 `internal/secrets/readline.go`（平台分文件），命令体在
	// `internal/cli/run_ask.go`，注入面 `ReadLineEOF` / `ReadSecretHidden`（110 → 112）。
	// 至此 `notMigrated` **清零**：命令树里每一条有命令体的命令都真跑。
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
