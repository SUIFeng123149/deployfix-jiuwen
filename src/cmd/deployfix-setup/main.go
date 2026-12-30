// 命令 `DeployFix-Setup.exe` —— Inno Setup 的**内层安装器**（无界面）。
//
// # 它现在是什么（2026-12-16 起）
//
// 用户 2026-12-16 拍板：「原来老的 windows 的 setup 引导不要再留着了，现在只用 innosetup，
// 老的直接删掉」。于是这个 exe **不再起任何界面**：它是 `deployfix-inno-*.exe` 在
// `PrepareToInstall` 里摊到 `{tmp}` 然后静默调一次的内层载荷 ——
//
//	DeployFix-Setup.exe /S --root "{app}" --no-shortcut [--with-docker|--no-docker]
//
// 落盘 / `install.json` / 启动器 / `engine.zip` / ARP 登记全在 `internal/install/win` 里
// （这里只做装配与形状转换，D29：同一种判据不留第二份）。用户侧只剩 Inno 一个向导。
//
// # 删掉的是什么（都不再存在，别再找）
//
//	本地回环 Web 面（`127.0.0.1:0` + `go:embed` 向导页 + SSE + 一次性令牌/交换码）
//	宿主三档降级链（Edge 应用模式 → 默认浏览器 → 手动地址）—— 搬到 `internal/clientshell`，
//	客户端壳还在用；本入口**不再起窗口**
//	`--console`（打印计划 + 手动入口，等 Ctrl-C）、`--gui` / `--elevate` / `--elevate-command`、
//	`pick-folder` 隐藏子命令（那是向导页「浏览…」用的；真正的 `pick-folder` 在客户端 `DeployFix.exe`）
//	单实例接管（`instance.go`）、弹框通道（`notice.go`）—— 静默内层不需要
//
// # 保留的三条路（**自动化只看前两条**）
//
//	/S [--root <目录>] [--no-shortcut] [--with-docker|--no-docker] [--json [<文件>]]
//	     静默安装（Inno 与 winget / 企业分发都走这条）：装完就走，不起界面、不自动打开应用。
//	     结果落 stdout（末行 `SETUP_UNATTENDED=OK|FAIL|NOT_INSTALLED`），退出码 0/1/2。
//	--uninstall [--purge] [--yes]
//	     卸载（默认**保留**数据目录）。`--purge` 连数据目录一起删、**必须**同时给 `--yes`。
//	--selftest [--json]
//	     只验装配与载荷、**一个动作都不做**（构建脚本与 `acceptance/66` 走这条）。
//	--dry-run
//	     只读预演：打印将要做的动作，**不落盘**、立刻退出。
//	-h / --help 与认不出的参数：打印用法、退出码 2（**不静默忽略** —— 那会让调用方以为装上了）。
//
// # 退出码
//
//	0  正常（含 `--selftest` PASS、`--dry-run` 打印完）
//	1  业务失败（`--selftest` FAIL、安装失败）
//	2  参数不对 / 这个 exe 里没有内嵌安装包
package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"deployfix/src/internal/install"
	"deployfix/src/internal/install/win"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/setupinstall"
)

// version 由构建期注入（`-ldflags "-X main.version=0.56.55"`）；缺省**不假装**是某个真版本。
var version = "0.0.0-dev"

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// run 是生产那一条（`main` 只做 `os.Exit`）。单测直接调它，不碰真进程。
func run(argv []string, stdout io.Writer, stderr io.Writer) int {
	opts := parseArgs(argv)
	if opts.help {
		printUsage(stdout)
		return 0
	}
	if len(opts.unknown) > 0 {
		_, _ = fmt.Fprintf(stderr, "✗ 认不出的参数：%s\n", strings.Join(opts.unknown, " "))
		printUsage(stderr)
		return 2
	}

	// `-H=windowsgui` 编出来的 exe 从 cmd/PowerShell 调用时没有标准输出句柄 ⇒ 接回父控制台
	// （原语在 `internal/install/win`）。接不回来时结果只在文件里（`--json <文件>`），
	// 这是「窗口版 exe 静默调」的既有口径，别在这里改成弹框 —— 静默内层不许弹任何东西。
	winDeps := win.System(win.SystemOptions{GateEnv: os.Getenv})
	if win.AttachParentConsole(winDeps) {
		stdout, stderr = os.Stdout, os.Stderr
	}

	if opts.selftest {
		report, code := runSelftest(selftestOptions{
			Version: version, Exe: executablePath(), Environ: os.Getenv, Out: stdout, JSON: opts.jsonOut,
		})
		if opts.jsonPath != "" {
			writeJSONFile(opts.jsonPath, report.Object(), stderr)
		}
		return code
	}

	if opts.dryRun {
		printPlan(stdout, winDeps, opts.root)
		_, _ = fmt.Fprintln(stdout, "  （预演结束：什么都没改。）")
		if opts.jsonPath != "" {
			writeJSONFile(opts.jsonPath, pyjson.NewObjectFrom(
				pyjson.F("action", "dry-run"), pyjson.F("ok", true),
				pyjson.F("root", opts.root)), stderr)
		}
		return 0
	}

	return runUnattended(opts, stdout, stderr, winDeps)
}

// options 是这一入口认的全部开关（**只剩无界面那几条**）。
type options struct {
	help     bool
	selftest bool
	dryRun   bool
	root     string
	jsonOut  bool
	jsonPath string
	// ── 静默（无人应答）安装那一组 ──────────────────────────────────────────────
	//
	// 为什么必须接：winget / 企业分发的调用形态就是 `Setup.exe /S`，而它们**只读退出码**；
	// Inno 的内层调用也是这条路。
	silent     bool
	uninstall  bool
	purge      bool
	yes        bool
	noShortcut bool
	withDocker bool
	noDocker   bool
	// unknown 是认不出的参数（**不静默忽略**：静默忽略会让 winget 以为装上了）。
	unknown []string
}

// parseArgs 认开关（长名与 `/x` 两种写法都收；`--` 之后全当参数，不特殊解释）。
func parseArgs(argv []string) options {
	var out options
	for index := 0; index < len(argv); index++ {
		arg := argv[index]
		low := strings.ToLower(strings.TrimSpace(arg))
		switch {
		case low == "-h" || low == "--help" || low == "/?" || low == "/help":
			out.help = true
		case low == "--selftest":
			out.selftest = true
		case low == "--dry-run" || low == "--what-if" || low == "-n":
			out.dryRun = true
		case low == "--root" || low == "--dir":
			if index+1 < len(argv) {
				index++
				out.root = argv[index]
			} else {
				out.unknown = append(out.unknown, arg)
			}
		case low == "--json":
			out.jsonOut = true
			// 紧跟一个非开关的词 ⇒ 那是结果文件路径（参考实现 `--json <file>` 的用法）。
			if index+1 < len(argv) && !strings.HasPrefix(argv[index+1], "-") {
				index++
				out.jsonPath = argv[index]
			}
		case low == "/s" || low == "--silent" || low == "-s" || low == "/silent" ||
			low == "/quiet" || low == "/qn":
			out.silent = true
		case low == "--uninstall" || low == "/uninstall" || low == "-u":
			out.uninstall = true
		case low == "--purge":
			out.purge = true
		case low == "--yes" || low == "-y" || low == "/y":
			out.yes = true
		case low == "--shortcut" || low == "/shortcut":
			out.noShortcut = false
		case low == "--no-shortcut" || low == "/noshortcut":
			out.noShortcut = true
		case low == "--with-docker" || low == "--docker":
			out.withDocker = true
		case low == "--no-docker":
			out.noDocker = true
		default:
			out.unknown = append(out.unknown, arg)
		}
	}
	return out
}

// ── 静默（无人应答）安装 / 卸载 ──────────────────────────────────────────────

// runUnattended 是 `/S`（静默装）与 `--uninstall [--purge] [--yes]` 那条路。
//
// ## 语义（**无人应答时不许有默认同意**）
//
//   - 静默装：`root` 用 `--root`，缺省走平台用户级位置；**默认建快捷方式、不碰 Docker、
//     不自动打开应用**（后两项是"要不要在你机器上再装东西 / 弹窗"的决定，无人应答时**不做**
//     比"默认做"安全）；
//   - `--with-docker` 才把 Docker 那一档交给底座；`--no-docker` 显式跳过；
//   - **`--purge` 必须与 `--yes` 同给**（删数据目录不可逆，无人应答时不许默认同意）；
//   - 一切结果**落 stdout**（调用方读得到），退出码只有 0（成功）/ 1（失败）/ 2（用法或前提）。
func runUnattended(opts options, stdout, stderr io.Writer, winDeps win.Deps) int {
	fail := func(message string) int {
		_, _ = fmt.Fprintln(stdout, "SETUP_UNATTENDED=FAIL")
		_, _ = fmt.Fprintln(stdout, message)
		_, _ = fmt.Fprintln(stderr, message)
		return 1
	}

	if opts.purge && !opts.yes {
		_, _ = fmt.Fprintln(stdout, "✗ `--purge` 会删数据目录（不可逆）：无人应答时必须显式 `--yes` 一起给。")
		return 2
	}
	if opts.withDocker && opts.noDocker {
		_, _ = fmt.Fprintln(stdout, "✗ `--with-docker` 与 `--no-docker` 同时给了，不知道你要哪一档。")
		return 2
	}
	// 闸门缺省：写盘 / 子进程 / 快捷方式 / 注册表四道**默认全关**（迁移期给自动化加的保险，
	// 参考实现里没有这一族）。补的口径：只补环境里**没有**的、用户设过的一个字不动、补了哪几个
	// 如实打一行 —— "静默开闸门"与"用户以为没开"都不行。
	//
	// **装与卸都补**：卸载同样要删安装根、删 ARP、删开始菜单（旧实现漏了这一档 ⇒ `--uninstall`
	// 会回「写盘未执行（闸门未开）」而装得进去卸不掉，2026-12-16 真机实测撞到）。
	if opened := install.FillGateDefaults(setupGateNames(), os.LookupEnv, os.Setenv); len(opened) > 0 {
		_, _ = fmt.Fprintln(stdout, "缺省闸门已补齐："+strings.Join(opened, "、"))
	}

	// 卸载走**已有**那份实现（`deployfix uninstall-client` 调的就是它）——
	// 不在这里另写一套"删哪里、留什么"的判据（§10.4：同一种判据两份就会分叉）。
	if opts.uninstall {
		deps := install.System(install.SystemOptions{GateEnv: winDeps.Environ})
		result, err := install.ClientUninstall(deps, install.ClientUninstallOptions{
			Root:  opts.root,
			Purge: opts.purge,
			Say:   func(message string) { _, _ = fmt.Fprintln(stdout, message) },
		})
		if err != nil {
			return fail("✗ 卸载失败：" + err.Error())
		}
		removed, root := false, ""
		if result != nil {
			if value, ok := result.Get("removed"); ok {
				removed = value == true
			}
			if value, ok := result.Get("root"); ok {
				if text, isText := value.(string); isText {
					root = text
				}
			}
		}
		if !removed {
			_, _ = fmt.Fprintln(stdout, "SETUP_UNATTENDED=NOT_INSTALLED")
			_, _ = fmt.Fprintln(stdout, "未安装（检查位置："+root+"）")
			return 1
		}
		_, _ = fmt.Fprintln(stdout, "SETUP_UNATTENDED=OK")
		_, _ = fmt.Fprintln(stdout, "✓ 已卸载："+root)
		return 0
	}

	// ── 静默装 ──────────────────────────────────────────────────────────────
	client, hasPayload := FindEmbeddedClient()
	if !hasPayload {
		return fail("✗ 这个 Setup.exe 里**没有内嵌安装包**（构建方式不对）：" +
			"把客户端产物 zip 放进 `cmd/deployfix-setup/payload/` 再编一次。")
	}
	// Inno may run this payload while C: is nearly full. Stage its embedded
	// client ZIP beside --root when supplied, then fall back to the system temp.
	stagingBase := payloadStagingBase(opts.root, os.Environ())
	dir, err := os.MkdirTemp(stagingBase, "deployfix-setup-")
	if err != nil {
		return fail("✗ 建临时目录失败：" + err.Error())
	}
	defer func() { _ = os.RemoveAll(dir) }()
	payloadPath, err := ExtractEmbeddedFile(client, dir)
	if err != nil {
		return fail("✗ 摊开内嵌载荷失败：" + err.Error())
	}

	actions := productionActions(winDeps, payloadPath, opts.root, func(format string, args ...any) {
		_, _ = fmt.Fprintf(stdout, format+"\n", args...)
	})
	request := setupinstall.InstallRequest{
		Root:     opts.root,
		Shortcut: !opts.noShortcut,
		// 无人应答 ⇒ **不**自动打开应用（那会弹一个窗口出来）。
		OpenAfter: false,
		Docker:    "",
		DryRun:    false,
	}
	switch {
	case opts.withDocker:
		request.Docker = "install"
	case opts.noDocker:
		request.Docker = "no"
	}
	jobID := "unattended-" + strconv.FormatInt(time.Now().UnixNano(), 10)
	result, err := actions.Install(jobID, request, func(progress setupinstall.Progress) {
		_, _ = fmt.Fprintf(stdout, "  [%3.0f%%] %s\n", progress.Fraction*100, progress.Text)
	})
	if err != nil {
		return fail("✗ 静默安装失败：" + err.Error())
	}
	if !result.OK {
		_, _ = fmt.Fprintln(stdout, "SETUP_UNATTENDED=FAIL")
		_, _ = fmt.Fprintln(stdout, "✗ 静默安装未成功："+result.Reason)
		for _, line := range result.LogTail {
			_, _ = fmt.Fprintln(stdout, "  "+line)
		}
		return 1
	}
	_, _ = fmt.Fprintln(stdout, "SETUP_UNATTENDED=OK")
	_, _ = fmt.Fprintln(stdout, "✓ 静默安装完成")
	return 0
}

// payloadStagingBase separates the setup payload from the final install
// directory while keeping it on the same drive as --root. The client
// installer later extracts another ZIP, so staging beside root would make
// the installer clean up its own currently running payload.
func payloadStagingBase(root string, environ []string) string {
	if strings.TrimSpace(root) != "" {
		if drive := filepath.VolumeName(filepath.Clean(root)); drive != "" {
			return drive + string(filepath.Separator)
		}
	}
	values := make(map[string]string, len(environ))
	for _, item := range environ {
		name, value, found := strings.Cut(item, "=")
		if found {
			values[strings.ToUpper(name)] = value
		}
	}
	for _, name := range []string{"DEPLOYFIX_SETUP_STAGE_ROOT", "DEPLOYFIX_HOME"} {
		value := strings.TrimSpace(values[name])
		if value == "" {
			continue
		}
		if drive := filepath.VolumeName(filepath.Clean(value)); drive != "" {
			return drive + string(filepath.Separator)
		}
	}
	return ""
}

// productionActions 是产品那份装配（`win.System` 的产物 + 内嵌载荷 + 真停进程原语）。
func productionActions(winDeps win.Deps, payloadPath string, root string,
	logf func(string, ...any)) setupinstall.Actions {
	return setupinstall.RealActions(setupinstall.RealOptions{
		Win:     &winDeps,
		Payload: payloadPath,
		Root:    root,
		Info:    EmbeddedPayloadInfo(version),
		Logf:    logf,
		// 生产这条路上把"装之前先停掉本根里在跑的妙手"接上（用户 2026-09-24 报的
		// 「没装成功：remove … Access is denied.」就修在这里 + `PerformInstall` 的次序）。
		// **只在这里接**：单测直接调 `RealActions(...)` 时这一格是空缝 ⇒ 不会平白多起一条 PowerShell。
		StopRunning: func(root string) ([]string, error) {
			return win.StopRunningClient(winDeps, root)
		},
	})
}

// ── 缺省闸门 ────────────────────────────────────────────────────────────────

// setupGateDefaults 给"装一遍要用到的那几道闸门"补缺省值，返回**真的补了**哪几个。
func setupGateDefaults() []string {
	return install.FillGateDefaults(setupGateNames(), os.LookupEnv, os.Setenv)
}

// setupGateNames 是"装一遍要用到的那四道"（写盘 / 子进程 / 快捷方式 / 注册表）。
func setupGateNames() []string {
	return []string{install.EnvAllowWrite, install.EnvAllowSubprocess, install.EnvAllowShortcut,
		win.EnvAllowRegistry}
}

// ── 只读预演 ────────────────────────────────────────────────────────────────

// printPlan 是 `--dry-run` 那一屏（**只读**：一个动作都不做、一个字节都不写）。
//
// 安装位置那一行**不依赖 Docker 探测**：探 Docker 那一步在闸门关着时会响亮回错，而"装到哪"
// 与 Docker 无关 ⇒ 探不动时用一份只带 `Root` 的 `PlanSource` 走**同一份** `BuildPlan`
// （D29：位置策略只有一份实现，入口不重写第二遍）。
func printPlan(stdout io.Writer, winDeps win.Deps, root string) {
	_, _ = fmt.Fprintln(stdout, "【预演】只打印将要做的动作，什么都不改：")
	source := setupinstall.PlanSource{Root: root}
	if probed, err := winDeps.DockerPlan(); err == nil {
		source.Docker = setupinstall.DockerPlanFromObject(probed)
		source.Root = root
		source.Payload = EmbeddedPayloadInfo(version)
	} else {
		// 闸门关着（`DEPLOYFIX_*_ALLOW_*` 默认全关）⇒ 探不动是**正常**的，如实说。
		_, _ = fmt.Fprintf(stdout, "  · Docker        **没探到**（%v）—— 真装时会重新探一次\n", err)
	}
	plan := setupinstall.BuildPlan(source, "windows", os.Getenv, installRootDefault(winDeps))
	_, _ = fmt.Fprintf(stdout, "  · 安装到        %s（来源 %s；默认 %s）\n",
		plan.Root, plan.RootSource, plan.RootDefault)
	if plan.Docker.Kind != "" {
		_, _ = fmt.Fprintf(stdout, "  · Docker        %s\n", plan.Docker.StateText)
	}
	_, _ = fmt.Fprintf(stdout, "  · 需要管理员    %v（只在要装 Docker 时需要；装完就不用）\n", plan.NeedsAdmin)
	if client, ok := FindEmbeddedClient(); ok {
		_, _ = fmt.Fprintf(stdout, "  · 内嵌载荷      %s（%.1f MB）\n", client.Name,
			float64(client.Size)/(1<<20))
	} else {
		_, _ = fmt.Fprintln(stdout, "  · 内嵌载荷      **没有**（这个 exe 装不了东西 —— 构建方式不对）")
	}
	_, _ = fmt.Fprintln(stdout, "  · 登记到 Windows「应用和功能」（卸载不需要管理员）")
	// 这一行**故意用 `io.WriteString`** 而不是 `fmt.Fprintln`：正文里有 `%USERPROFILE%`，
	// `go vet` 的 printf 检查会把它当成 `%U` 指令报一条假红（判据不该被文案形状绊住）。
	_, _ = io.WriteString(stdout, "  · 用户数据目录  "+`%USERPROFILE%\.deployfix`+" 不会被改动\n")
}

// installRootDefault 把"平台默认安装位置"包成本层的注入形状（薄转发 `install.ClientDefaultRoot`）。
func installRootDefault(winDeps win.Deps) setupinstall.InstallRootDefault {
	base := install.System(install.SystemOptions{GateEnv: winDeps.Environ})
	return func(platform string) (string, string) {
		root := install.ClientDefaultRoot(base, platform)
		if strings.TrimSpace(winDeps.Environ("DEPLOYFIX_INSTALL_ROOT")) != "" {
			return root, "env"
		}
		return root, "default"
	}
}

// ── 小工具 ──────────────────────────────────────────────────────────────────

// executablePath 取本程序自己的路径（拿不到 ⇒ 空串，报告里如实写"空"，不编造）。
func executablePath() string {
	path, err := os.Executable()
	if err != nil {
		return ""
	}
	return path
}

// writeJSONFile 把结果写一份 JSON（`--json <文件>`：静默安装看不到 stdout 时，脚本靠这个文件）。
func writeJSONFile(path string, payload *pyjson.Object, stderr io.Writer) {
	text, err := pyjson.Indent(payload, "  ")
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "⚠ 序列化结果失败：%v\n", err)
		return
	}
	if err := os.WriteFile(path, []byte(text+"\n"), 0o644); err != nil {
		_, _ = fmt.Fprintf(stderr, "⚠ 写结果文件失败（%s）：%v\n", path, err)
	}
}

// printUsage 是 `-h` 那一屏（也印在参数错误时 —— 不猜用户想干什么）。
func printUsage(out io.Writer) {
	_, _ = fmt.Fprintf(out, `DeployFix-Setup（妙手安装器的内层载荷，单文件 %s）

这个 exe 是被 Inno Setup 那个安装包静默调用的内层安装器，**本身不起界面**。
用户请直接双击 deployfix-inno-windows-x86_64-<版本>.exe。

用法：
  DeployFix-Setup.exe /S [--root <目录>] [--no-shortcut] [--no-docker | --with-docker] [--json [<文件>]]
      静默安装：装完就走，不起界面、不自动打开应用。结果落 stdout
      （末行 SETUP_UNATTENDED=OK|FAIL|NOT_INSTALLED），退出码 0/1/2。
  DeployFix-Setup.exe --uninstall [--purge] [--yes]
      卸载（默认**保留**数据目录）。--purge 连数据目录一起删、**必须**同时给 --yes
      （无人应答时不许默认同意不可逆的动作）。
  DeployFix-Setup.exe --selftest [--json]
      只验装配与载荷、一个动作都不做（构建脚本与验收走这条）。
  DeployFix-Setup.exe --dry-run
      只读预演：打印将要做的动作，不起界面、不落盘。
  DeployFix-Setup.exe -h
      这一屏。

安全口径：**永不代跑提权**（要管理员时会如实告诉你，不自己拉 UAC）；
卸载默认保留用户数据目录，--purge 必须配 --yes。
`, version)
}
