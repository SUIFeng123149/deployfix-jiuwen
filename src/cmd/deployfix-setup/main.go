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

type options struct {
	help       bool
	selftest   bool
	dryRun     bool
	root       string
	jsonOut    bool
	jsonPath   string
	silent     bool
	uninstall  bool
	purge      bool
	yes        bool
	noShortcut bool
	withDocker bool
	noDocker   bool
	unknown    []string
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
	if opened := install.FillGateDefaults(setupGateNames(), os.LookupEnv, os.Setenv); len(opened) > 0 {
		_, _ = fmt.Fprintln(stdout, "缺省闸门已补齐："+strings.Join(opened, "、"))
	}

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
		Root:      opts.root,
		Shortcut:  !opts.noShortcut,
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
		StopRunning: func(root string) ([]string, error) {
			return win.StopRunningClient(winDeps, root)
		},
	})
}

// ── 缺省闸门 ────────────────────────────────────────────────────────────────

func setupGateDefaults() []string {
	return install.FillGateDefaults(setupGateNames(), os.LookupEnv, os.Setenv)
}

// setupGateNames 是"装一遍要用到的那四道"（写盘 / 子进程 / 快捷方式 / 注册表）。
func setupGateNames() []string {
	return []string{install.EnvAllowWrite, install.EnvAllowSubprocess, install.EnvAllowShortcut,
		win.EnvAllowRegistry}
}

// ── 只读预演 ────────────────────────────────────────────────────────────────

func printPlan(stdout io.Writer, winDeps win.Deps, root string) {
	_, _ = fmt.Fprintln(stdout, "【预演】只打印将要做的动作，什么都不改：")
	source := setupinstall.PlanSource{Root: root}
	if probed, err := winDeps.DockerPlan(); err == nil {
		source.Docker = setupinstall.DockerPlanFromObject(probed)
		source.Root = root
		source.Payload = EmbeddedPayloadInfo(version)
	} else {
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
