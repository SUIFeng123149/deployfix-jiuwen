package setupwizard

// 生产装配 —— 把 `Deps` 的 12 个注入点接上**真实现**（照 `internal/intake` / `internal/verify` /
// `internal/winservice` 的模式：装配集中在一处 + `Require()` 逐项点名 + 守卫单测）。
//
// **闸门挂在生产原语上**（§10.4 第 108 条）：
//
//	Run（安装命令 / 平台启动命令）        → DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS
//	SetLLMAPIKey（写用户 config.toml）    → DEPLOYFIX_SETUPWIZARD_ALLOW_WRITE
//	DesktopPath（容器环境探测）           → DEPLOYFIX_CAPS_ALLOW_CONTAINER（**复用 capabilities 那道**：
//	                                        真探 docker/WSL 会把本机网络打断，见 §10.4 第 55 条）
//
// 关着时三道都如实回"未执行（闸门未开：…）"，**不返回**参考实现里"命令失败 / 文件写不了"
// 那个形状（用户会以为真的试过了）。落痕哨兵 `ExternalCalls()` / `WriteCalls()` 只在
// **真起进程 / 真写盘**之前 +1。
//
// **能力表 / 自检的闸门不在本层**：`capabilities.System` 与 `selfcheck.System` 各自把
// 闸门挂在自己的生产原语上（`DEPLOYFIX_CAPS_ALLOW_*` / `DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS` /
// `DEPLOYFIX_SELFCHECK_ALLOW_*`），本层只把"读闸门环境"这一个入口转给它们。

import (
	"bufio"
	"errors"
	"io"
	"os"
	"strings"
	"time"

	"deployfix/src/internal/capabilities"
	"deployfix/src/internal/config"
	"deployfix/src/internal/containerenv"
	"deployfix/src/internal/proc"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/selfcheck"
	"deployfix/src/internal/shellenv"
)

// SystemOptions 生产装配里"由调用方决定"的部分。
type SystemOptions struct {
	// Version 引擎版本（`deployfix.__version__`）；**必填** —— 能力表要它（`capabilities.System` 会 panic）。
	Version string
	// Home 引擎数据目录（`config.APP_DIR`）；空 → `config.AppDirOf(nil)`。
	Home string
	// ConfigFile 用户配置文件路径（`config.CONFIG_FILE`；读配置与写 API key 的落点）。
	//
	// **必填**：`internal/cli` 那边是同一个 `ConfigFile`（CLI 读 A、向导写 B 是最难查的错）。
	ConfigFile string
	// GateEnv 读闸门环境（nil → `os.Getenv`）。单测/验收传"全空"以**只跑闸门关着的那条路**。
	GateEnv func(string) string
	// Environ 进程环境（nil → `os.Environ()`）：只喂 `capabilities.System` 的
	// `Host.Environ` 与 `_safe_config` 的 `DEPLOYFIX_HOME`（**与 GateEnv 刻意分开**，
	// 照 `internal/winservice` 的接法）。
	Environ func() map[string]string
	// State 能力表的进程内缓存（nil → `capabilities` 自己那一份）。
	State *capabilities.BuildState
}

// System 是**生产用**的 `Deps`（12 个注入点全部接上真实现）。
func System(opts SystemOptions) Deps {
	if opts.Version == "" {
		panic("setupwizard: System 需要 Version（能力表要它；Go 侧没有 __version__ 模块级常量）")
	}
	if opts.ConfigFile == "" {
		panic("setupwizard: System 需要 ConfigFile（读配置与写 API key 的落点必须与 CLI 同源）")
	}
	getenv := opts.GateEnv
	if getenv == nil {
		getenv = os.Getenv
	}
	configFile := opts.ConfigFile
	home := opts.Home

	// 能力表（判据的单一事实来源）：装配在 capabilities 自己的 `System` 里，
	// 本层只用它 + 本层的 config 调 `Build`（对应参考实现的 `build_capabilities(config)`）。
	capDeps := capabilities.System(capabilities.SystemOptions{
		Version: opts.Version,
		Home:    home,
		State:   opts.State,
		GateEnv: getenv,
		Environ: opts.Environ,
	})
	// 自检引擎（复用 `internal/selfcheck`，本层只决定"交给它什么"）。
	selfcheckDeps := selfcheck.System(selfcheck.SystemOptions{GateEnv: getenv})

	return Deps{
		IsTTY: systemIsTTY,
		LoadConfig: func() (map[string]any, error) {
			return config.LoadConfig(configFile)
		},
		ConfigPath: func() string { return configFile },
		BuildCaps: func(cfg map[string]any) *pyjson.Object {
			return capabilities.Build(capDeps, capabilities.BuildOptions{Config: cfg})
		},
		LookPath:    lookPath,
		IsFile:      systemIsFile,
		DesktopPath: gatedDesktopPath(getenv),
		SetLLMAPIKey: gatedSetLLMAPIKey(getenv, func() string {
			return configFile
		}),
		RunSelfcheck: func(cfg map[string]any, autoFix bool, progress func(string)) *selfcheck.Report {
			// `run_selfcheck(project_root=None, config=config, auto_fix=fix, progress=say)`：
			// 其余入参走 `DefaultOptions()`（= 参考实现的默认值），**env 不传**
			// （参考实现那一支就是 `env=None` ⇒ `getattr(None, …)` 全落默认）。
			options := selfcheck.DefaultOptions()
			options.Config = cfg
			options.AutoFix = autoFix
			options.Progress = progress
			return selfcheck.RunSelfCheck(selfcheckDeps, options)
		},
		Run:     gatedRun(getenv),
		Prompt:  systemPrompt,
		GateEnv: getenv,
	}.Require()
}

// ── 生产原语（每一条都是"读机器 / 写机器 / 起子进程"）─────────────────────────

// systemIsTTY 复刻 `sys.stdin.isatty()`（`--yes` / `--json` 与管道都会让它为假
// ⇒ 向导退化成纯只读，这正是参考实现的"绝不因没有输入而崩"）。
func systemIsTTY() bool {
	info, err := os.Stdin.Stat()
	if err != nil {
		return false
	}
	return info.Mode()&os.ModeCharDevice != 0
}

// lookPath 是 `shutil.which` 的对位（与 `internal/folderpick` 同一份口径：
// `internal/shellenv.LookPath` 是全树唯一一处 `exec.LookPath`）。
func lookPath(name string) (string, bool) {
	found := shellenv.LookPath(name)
	return found, found != ""
}

// systemIsFile 是 `os.path.isfile` 的对位（**只读**，不挂闸门）。
func systemIsFile(path string) bool {
	if path == "" {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

// stdinReader 是**进程级一份**的缓冲读（照着"逐行问答"的语义）：
// 每次问答都新建 `bufio.Reader` 会把用户下一行的输入提前吞进那个临时缓冲区 ⇒
// 第二次提问永远读不到（真实事故形状）。
var stdinReader = bufio.NewReader(os.Stdin)

// systemPrompt 是 `typer.prompt(text, default="", show_default=False)` 的对位：
// 把提示写进 `out`，再从 stdin 读一行。
//
// **非交互 / EOF 一律回空串**（参考实现的 `except (EOFError, typer.Abort): return ""`）——
// 向导绝不因"没有输入"而崩，也绝不把 EOF 当成"用户填了个值"。
func systemPrompt(prompt string, out io.Writer) string {
	if out != nil {
		_, _ = io.WriteString(out, prompt)
	}
	line, err := stdinReader.ReadString('\n')
	if err != nil && line == "" {
		return ""
	}
	return strings.TrimRight(line, "\r\n")
}

// gatedRun 生产子进程原语：**闸门挂在它身上**（关着时一个进程都不起）。
//
// **子进程只能从 `internal/proc` 起**（源码守卫 `TestNoBareExecOutsideProcPackage`）——
// 容错解码 + 隐藏控制台 + 超时 + 杀子进程只有那一处实现。
func gatedRun(getenv func(string) string) func([]string, int) (*proc.Result, error) {
	return func(argv []string, timeoutSeconds int) (*proc.Result, error) {
		if GateClosedSubprocess(getenv) {
			return nil, ErrSubprocessGateClosed
		}
		if len(argv) == 0 {
			return nil, errors.New("setupwizard: 空 argv")
		}
		externalCalls.Add(1)
		options := proc.Options{}
		if timeoutSeconds > 0 {
			options.Timeout = time.Duration(timeoutSeconds) * time.Second
		}
		return proc.RunText(argv, options)
	}
}

// gatedSetLLMAPIKey 生产写盘原语：**闸门挂在它身上**（关着时一个字节都不落盘）。
//
// 走的是 `internal/config.SetLLMAPIKey`（**行级替换、保留注释与格式、写前备份 `.bak`、
// 幂等**那一份唯一实现），落点是 CLI 同一个 `ConfigFile`。
func gatedSetLLMAPIKey(getenv func(string) string, configFile func() string) func(string) (string, error) {
	return func(key string) (string, error) {
		if GateClosedWrite(getenv) {
			return "", ErrWriteGateClosed
		}
		writeCalls.Add(1)
		return config.SetLLMAPIKey(key, configFile(), "")
	}
}

// gatedDesktopPath 生产容器环境探测原语：**复用 `capabilities` 的容器探测闸门**
// （`DEPLOYFIX_CAPS_ALLOW_CONTAINER`）—— 真探 docker/WSL 会把本机网络打断（§10.4 第 55 条）。
//
// 关着时如实回 error（不是"没装 Docker Desktop"那个形状）：调用方（`StartPlan`）
// 据此回 nil，**绝不退到别名** —— 那会弹「找不到应用」把用户带去应用商店（v0.56.42 的实病）。
//
// 本层只读探测结果的 `desktop_path` 一格（参考实现同样只读这一格）。
func gatedDesktopPath(getenv func(string) string) func() (string, error) {
	return func() (string, error) {
		if capabilities.GateClosedContainer(getenv) {
			return "", GateClosedError{Env: capabilities.EnvAllowContainer, What: "容器环境探测"}
		}
		externalCalls.Add(1)
		env := containerenv.System().Probe(containerenv.ProbeOptions{})
		if env == nil {
			return "", errors.New("setupwizard: 容器环境探测没有结果")
		}
		return env.DesktopPath, nil
	}
}
