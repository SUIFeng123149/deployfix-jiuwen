// 命令 `deployfix-client` —— Go 版**产品入口**（双击那个 exe；装机后的
// `%LOCALAPPDATA%\DeployFix\app\DeployFix\DeployFix.exe` 就是它）。
//
// # 它做四件"入口才有资格做"的事（业务一行都不写 —— **没有第二份装配**）
//
//	① 接回父控制台（`-H=windowsgui` 的代价，见下）；
//	② 给"用户这一次跑要用到的那几道闸门"补**缺省值**（`productGateDefaults`，见下）；
//	③ 定这一次跑哪条命令（`clientArgv`，见下）；
//	④ `agent --stdio` 那条协议通道（与 `cmd/deployfix` **同一份实现**）。
//
// 然后用 `cli.System(...)` 装配、`cli.Run(deps, argv)` 跑 —— 与 `cmd/deployfix` 走的是
// **同一条**装配与命令树。**为什么要有这个入口**：`client` 命令是给人双击的
// （起引擎 → 开界面 → 前台），而 `cmd/deployfix` 是**控制台**子系统 —— 双击它会在
// 界面前先弹一个黑框。`-H=windowsgui` 只能由**构建期**给（见
// `_scratch/round_batch16/blockD/build_client_release.sh` 的 `WINDOWS_LDFLAGS`）。
//
// # 为什么它必须能跑**所有**命令字（第十六条轨道块 D 的一手发现）
//
// 这个 exe 不只是"双击开界面"：装机链**整条都靠调它**——
//
//	装后自检   `DeployFix.exe version` / `DeployFix.exe templates --json`
//	           （`internal/install/client.go:835,838` 的 `ClientVerifyInstall`，不过就回滚）
//	更新       `DeployFix.exe update --from <zip> --root <root>`
//	           （`_scratch/install_vX.ps1`；延迟替换脚本 `release/apply.go` 也按
//	            `IMAGENAME eq DeployFix.exe` 等它退出）
//	远程通道   `DeployFix.exe agent --stdio`
//
// 第十五条轨道那份 `clientArgv` 把"认不出的第一条 token"折成 `client <token>`
// （当时的理由：本入口的职责只有开客户端）—— 那样上面四条**全部走错命令**
// （`version` 会被当成 `client version` ⇒ 自检不过 ⇒ 安装回滚）。⇒ 现在**具名命令原样转发**。
//
// 版本：与 `cmd/deployfix` 同一口径（`-ldflags "-X main.version=<版本>"`，缺省
// `0.0.0-dev` —— **不假装是某个真版本**）。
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
	"deployfix/src/internal/install/win"
	"deployfix/src/internal/secrets"
)

// version 由构建期注入（`-ldflags "-X main.version=0.56.55"`）。
var version = "0.0.0-dev"

func main() {
	// ⓪ **askpass 模式**（被 ssh 拉起时走这条：`ssh` 把助手 `DeployFix.exe` 作为子进程起，
	// 第一个参数是提示语）。这是 Windows 上密码登录的**唯一**通路：ssh 只接受真 `.exe`
	// 当 `SSH_ASKPASS`，脚本助手在 Windows 上根本不执行（`CreateProcess` 不认 `.cmd`/`.sh`）。
	//
	// 判据是**环境变量**而不是命令行开关：ssh 只负责把 `SSH_ASKPASS` 指到我们，提示语作为
	// argv 进来，它不知道任何 `--askpass` 之类的约定。所以这里与 `internal/secrets` 的
	// `AskpassMode` 是同一份判据（`DEPLOYFIX_ASKPASS_FILE` 由我们自己设 —— 见 `Askpass()`）。
	//
	// ⚠ 必须排在**所有输出之前**：askpass 模式下 stdout 是**密码通道**（ssh 把它原样读走），
	// 混进一句人话就等于给出一个错误密码。
	if keychain := secrets.RuntimeKeychain(); keychain.AskpassMode() {
		os.Exit(keychain.AskpassMain(os.Args[1:]))
	}

	// ① **先接回父控制台**（在任何输出之前）：GUI 子系统的 exe 从 cmd/PowerShell 调用时
	// **没有标准输出句柄** ⇒ `version` / `templates --json` / `update --from …` 的输出
	// 会写进虚空（"响亮回非 0"在 GUI 子系统里不等于"人看得见"，第十四条轨道刚修过同形状）。
	// 已经被重定向成管道/文件时（安装器的装后自检、更新器读 JSON）它**一个字节都不动** ——
	// 判据在 `internal/install/win/console.go` 的两条短路里。
	attachParentConsole()

	// ② **必须先补闸门缺省、再快照环境表**：下面那张 `environ` 是**启动那一刻的**进程环境，
	// 先快照后补的话，`cli.System` 的 `Environ` 读到的是"闸门都没设"的那一份 ⇒
	// 引擎第一步就回"闸门未开"（本入口自己开了、后面的装配却看不见 —— v0.56.55 真机实测踩到）。
	argv := clientArgv(os.Args[1:])
	if opened := productGateDefaults(); len(opened) > 0 && clientRunIsInteractive(argv) {
		// **如实说**（不静默开闸门）—— 但**只在"人直接用的那条路"上说**，见 `clientRunIsInteractive`：
		// 机器读的输出通道（`version` / `templates --json` / `update --from`）上多一句人话，
		// 调用方就会**解析失败**。这不是推测：第十六条轨道块 D 的真机向导安装（第十六次实测）
		// 就是被这一行打红的 —— 装后自检把 stdout+stderr 拼起来再解析 `templates --json` 的 JSON，
		// 正文后面跟着这一行 ⇒ `looksLikeTemplates` 解析失败 ⇒ 自检失败 ⇒ **整个安装被回滚**
		// （一手证据：`_scratch/round_batch16/blockD/setup_http_install_temp.log`）。
		os.Stderr.WriteString("deployfix-client: 本次给缺省开着的闸门补上：" +
			strings.Join(opened, "、") + "\n")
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
	cwd, _ := os.Getwd()
	home := config.AppDirOf(environ)
	configFile := config.ConfigPathOf(environ)

	// ④ `agent --stdio`：stdout 是**协议通道**，与 `cmd/deployfix` 同一份"认出 + 跑掉"。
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
	os.Exit(cli.Run(deps, argv))
}

// clientRunIsInteractive 判"这一次跑的是不是**人直接用的那条路**"（双击，或人在终端里敲
// `deployfix-client` / `deployfix-client --url-only`）。
//
// 判据只有一条：**argv 里没有具名命令字**（`clientArgv` 已经把"没有参数"和"只有开关"两种
// 形状都折成 `client …`）。
//
// 为什么"补了哪几道闸门"这句**只在这条路上**打：其余命令字（`version` / `templates --json` /
// `update --from …` / `engine …` / `agent --stdio`）都是**机器读的输出通道** ——
// 装后自检把 stdout+stderr 拼起来解析 `templates --json` 的 JSON、更新器读 `--json`、
// `agent --stdio` 那条 NDJSON 连一字节人话都不能夹。多打一行 = 让对方**解析失败**
// （第十六条轨道块 D 真机实测：向导的装后自检就是这么红的，整个安装被回滚）。
//
// 闸门照旧**全都补**（这只决定"说还是不说"，不决定"做还是不做"）。
func clientRunIsInteractive(argv []string) bool {
	return len(argv) == 0 || argv[0] == "client"
}

// attachParentConsole 是 ①：把"有没有标准输出句柄"这件事交给全树唯一那份原语
// （`internal/install/win`，`cmd/deployfix-setup` 用的是同一份 —— 不另造第二份）。
//
// 非 Windows 上 `AttachParentConsole` 自己就短路回 false（`deps.OSName() != "nt"`），
// 所以这里不需要构建标签。失败不报错：那只是"命令行看不到输出"，不该让产品崩。
func attachParentConsole() {
	winDeps := win.System(win.SystemOptions{GateEnv: os.Getenv})
	_ = win.AttachParentConsole(winDeps)
}

// clientArgv 定"这一次跑哪条命令"。
//
//	没有参数            → `client`（★ 默认就是"开客户端"：起引擎 + 开窗口 + 前台）
//	第一条以 `-` 开头    → `client <那些开关>`（`--url-only` / `--no-window` / `--setup` …）
//	其余（具名命令）     → **原样转发**
//
// 最后那条不是可选项：**装机链整条都在调这个 exe 的命令字**（文件头那张表）——
// `version` / `templates --json`（装后自检，不过就回滚）、`update --from`（更新）、
// `engine serve`（引擎**用自己**拉起来）、`agent --stdio`（远程通道）。
// 第十五条轨道那条"认不出就折成 `client <token>`"在这里是**静默走错命令**的形状。
func clientArgv(args []string) []string {
	if len(args) == 0 {
		return []string{"client"}
	}
	if strings.HasPrefix(args[0], "-") {
		return append([]string{"client"}, args...)
	}
	return args
}

// productGateDefaults 给"产品入口这一次跑要用到的那几道闸门"补缺省值，返回**真的补了**哪几个。
//
// # 为什么产品入口要补（一手核实：参考实现里根本没有闸门这一族）
//
// 全树 grep `src/deployfix/**` 的 `DEPLOYFIX_*_ALLOW_*` = **0 命中** ⇒ 闸门是 Go 迁移期
// 给自动化通路（单测 / 验收 / CI）加的保险。而**这个 exe 就是用户双击/脚本调的那一个**：
// 闸门默认全关时它"双击没反应"（第十五条轨道）、向导"装不动"（`DEPLOYFIX_INSTALL_ALLOW_WRITE`）、
// `update --from` 回"未执行（闸门未开）"—— 每一条都是**装出来的产品比 Python 版少做一截**。
//
// 口径（照 `internal/clientshell` 那条既有先例：宿主进程 = "用户点了一下"的结果，不挂闸门）：
//   - **只在环境里没有这个变量时**补 `=1`（`LookupEnv` 分得开"没设"与"设成空"）；
//   - 用户设过就**一个字都不动** —— 想关掉的人（自动化、排查）照旧关得掉；
//   - 补了哪几个**如实打一行**（绝不静默开闸门）。
//
// 机制只有一份（`install.FillGateDefaults`），名单由入口给（`productGateNames`）。
func productGateDefaults() []string {
	return install.FillGateDefaults(productGateNames(), os.LookupEnv, os.Setenv)
}

// productGateNames 是产品入口要补的闸门清单 —— **实现搬到了 `internal/gates`**（v0.56.156）。
//
// 搬家的唯一理由：这份清单现在有两个使用者 —— 这个客户端（双击/壳）与**裸 CLI 的部署类命令**
// （`cmd/deployfix` 的 `up` / `diagnose` / `resume` / `ask`，见 `gates.DemoVerbs`）。
// 抄两份必然分叉（`DECISIONS` D34）。这里保留同名转发，是因为守卫
// `TestProductGateNamesCoverEveryAllowGate` 与本包既有测试都按名字调它。
func productGateNames() []string {
	return gates.Names()
}

// productGateExclusions 是产品入口刻意不补的闸门 —— 同 `internal/gates.Exclusions()`（理由写在那边）。
func productGateExclusions() map[string]string {
	return gates.Exclusions()
}
