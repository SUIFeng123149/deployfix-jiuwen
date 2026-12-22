// 命令 `deployfix` —— Go 版 CLI 的入口（对应参考实现的 `src/deployfix/__main__.py`）。
//
// 入口**只做五件"读机器"的事**，然后交给 `internal/cli`（那一层一个原语都不持有）：
//
//	① 环境（`os.Environ`）→ `config.AppDirOf` / `config.ConfigPathOf` 解析数据目录
//	   （`DEPLOYFIX_HOME` > `~/.deployfix/home.txt` > `~/.deployfix`，见 `config` 的指针文件约定）；
//	② 两条输出流（stdout / stderr）；
//	③ 终端宽度（`COLUMNS`，缺省 80 —— rich 在非 tty 下也是 80，金标就是它）；
//	④ prog 名（`filepath.Base(os.Args[0])`；参考实现由 click 从调用现场推）；
//	⑤ **`agent --stdio` 这一条的特殊接线**（见下）——它是唯一**不能**经由 `internal/cli`
//	   的命令：那一层的 stdout 是"给人看的控制台"，而这里 stdout 是**协议通道**
//	   （NDJSON 单行帧，混进一句人话就撕碎整条流）。
//	   ⚠ "认出 + 跑掉"那份实现住在 `internal/agentstdio.RunStdioIfRequested` ——
//	   **产品入口 `cmd/deployfix-client` 也要它**，抄两份必然分叉（D34）。
//
// 版本：Go 侧没有 `deployfix.__version__` 这个模块级事实源，由构建期用
// `-ldflags "-X main.version=<版本>"` 注入；缺省 `0.0.0-dev`（**不假装是某个真版本**）。
package main

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"deployfix/src/internal/agentstdio"
	"deployfix/src/internal/cli"
	"deployfix/src/internal/config"
	"deployfix/src/internal/gates"
	"deployfix/src/internal/install"
)

// version 由构建期注入（`-ldflags "-X main.version=0.56.55"`）。
var version = "0.0.0-dev"

func main() {
	// v0.56.156：**人敲的部署类命令 = 那一次同意**（与 `client` 双击同义）。
	//
	// 闸门这一族参考实现里 0 命中（Go 迁移期给自动化通路加的保险），而裸 CLI 从来不补它 ⇒
	// 装完直接 `deployfix up demo` 会在建会话目录那一步回「未执行（闸门未开：…）」，
	// 一条命令都跑不下去。补法/口径见 `DECISIONS` D108。
	//
	// ⚠ 必须发生在下面那次 environ 快照**之前**：`cli.SystemOptions.Environ` 读的是快照。
	if opened := engineGateDefaults(os.Args[1:], os.Stdin); len(opened) > 0 {
		_, _ = os.Stderr.WriteString("本次给缺省开着的闸门补上：" + strings.Join(opened, "、") + "\n")
	}
	environ := map[string]string{}
	for _, entry := range os.Environ() {
		if index := strings.Index(entry, "="); index > 0 {
			environ[entry[:index]] = entry[index+1:]
		}
	}
	width := 0
	if raw := environ["COLUMNS"]; raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 {
			width = parsed
		}
	}
	home := config.AppDirOf(environ)
	configFile := config.ConfigPathOf(environ)

	// `cli.SystemOptions.BaseDir` —— 参考实现 `dopt.normalize(..., base_dir=os.getcwd())` 的**基目录**：
	// `--deploy-dir` 给**相对路径**时要接到 cwd 上（绝对路径不受影响）。取不到 cwd ⇒ 空串
	// （= 相对路径原样保留，与没这一格时的行为一致）。第十二批 · S2 轨登记的交接项。
	cwd, _ := os.Getwd()

	// `deployfix agent --stdio`（P2 远程通道 / 客户端壳的管道入口）——
	// 参考实现是 `agent()` 命令体里 `run_stdio_agent(config=load_config())`；
	// **为什么不在 `internal/cli` 里接**：见文件头 ⑤。
	if handled, code := agentstdio.RunStdioIfRequested(os.Args[1:], agentstdio.EntryOptions{
		Version:    version,
		Environ:    environ,
		Home:       home,
		ConfigFile: configFile,
		Stdin:      os.Stdin,
		Stdout:     os.Stdout,
		Stderr:     os.Stderr,
	}); handled {
		os.Exit(code)
	}

	deps := cli.System(cli.SystemOptions{
		Version:    version,
		ProgName:   filepath.Base(os.Args[0]),
		Home:       home,
		ConfigFile: configFile,
		BaseDir:    cwd,
		Environ:    func(key string) string { return environ[key] },
		Stdout:     os.Stdout,
		Stderr:     os.Stderr,
		Width:      width,
	})
	os.Exit(cli.Run(deps, os.Args[1:]))
}

// engineGateDefaults 在「人敲的部署类命令」这一条路上替用户补上产品闸门。
//
// 闸门清单**只有一份**：`gates.Names()`（`internal/gates`）—— 与 `deployfix-client` 双击那次补的是同一张表，
// 抄两份必然分叉（D34）。两道判据缺一不可：
//
//	① 命令是 `up` / `diagnose` / `resume` / `ask`（`gates.DeployVerbs`）—— 这几条的共同点是
//	   「用户的意图就是让它去动这个项目」；`eval`（真 Docker + 占端口）、`service install`（写注册表）、
//	   `kb sync`（大批出网）那些**不补**：替用户顺手同意那么多件事，就是伪造的同意。
//	② stdin 是**终端**（字符设备）—— 人敲的才叫同意。管道 / CI / 验收程序（`up … | tee`、脚本、单测）
//	   里闸门**照旧关着**，那些路径要自己显式 export（`install.FillGateDefaults` 只补"根本没设"的变量，
//	   用户自己想关也关得掉）。
//
//	   判据是 Stat() 的字符设备位，与 internal/setupwizard 的 IsTTY、
//	   internal/install/win 的 StdinIsTTY **同一条**（都不引 x/term）。副作用要说清：
//	   /dev/null 也是字符设备 ⇒ 喂 /dev/null 的脚本按 ② 算「终端」。要确证闸门关着
//	   （比如验收程序断言「闸门未开」文案），用**管道**喂 stdin，或自己 export 成 0。
//
// 返回值是"这一次真补上的变量名"，由调用方打一行到 stderr —— 绝不静默开闸门。
func engineGateDefaults(argv []string, stdin *os.File) []string {
	if len(argv) == 0 || !gates.DeployVerbs(argv[0]) {
		return nil
	}
	if !isTerminal(stdin) {
		return nil
	}
	return install.FillGateDefaults(gates.Names(), os.LookupEnv, os.Setenv)
}

// isTerminal 判 stdin 是不是终端：只看 `Stat()` 的字符设备位，不引第三方库。
// Windows 上 `os.Stdin` 指向控制台时同样是字符设备，所以两端一条判据。
// `golang.org/x/term` / `go-isatty` 都不在 `go.mod`，仓库里两处同类判据（`internal/setupwizard` 的
// `IsTTY`、`internal/install/win` 的 `StdinIsTTY`）也是这么写的 —— 三条口径一致比「更精确」重要。
// **它不排除 `/dev/null`**：那同样是字符设备，所以喂 `/dev/null` 的脚本按「终端」对待。
// 要让闸门确凿关着（例如验收程序断言「闸门未开」文案），用管道喂 stdin，或自己 export 成 0。
func isTerminal(stdin *os.File) bool {
	if stdin == nil {
		return false
	}
	info, err := stdin.Stat()
	if err != nil {
		return false
	}
	return info.Mode()&os.ModeCharDevice != 0
}
