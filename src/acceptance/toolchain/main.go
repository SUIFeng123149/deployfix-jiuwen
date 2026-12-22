// Command toolchain 是 **P2 第十二/十三块的真机验收**：`internal/toolchain` 的**生产装配**
// 在真机上真的能读出仓库里那份 `toolchains.toml`、真的用 `which` 问 PATH、真的写出 shim、
// 真的算出安装计划 / `toolchain_env` 的形态，并且**两道闸门关着时如实报告"未进行"**。
//
// 为什么必须真机跑一次：金标与单测里的注入点**永远是注入的**（§10.4 第 33/43 条），
// 于是"生产装配漏一处"在它们眼里完全看不见 —— 真读嵌入表、真 `which`、真文件系统、
// 真 `~` 展开、**真写 shim / 真读回 / 真删掉**只在真机上才作数。这一层还多一条：
// `resolve` 的结论会**进能力表给用户看**，`install` 的结论会**真的动用户的磁盘**。
//
// # 安全纪律（用户明令，违反 = 这一轮白干）
//
// 本程序**绝不出网、绝不起容器、绝不真装任何东西**；两处会碰外部世界的路都挂在显式闸门后面
// （默认关着），本程序**故意不开闸门**，并用"落痕哨兵"证明关着时零副作用：
//
//	DEPLOYFIX_TOOLCHAIN_ALLOW_PROBE=1     真跑 `<tool> -v` 探版本
//	DEPLOYFIX_TOOLCHAIN_ALLOW_INSTALL=1   真出网下载 / 真解包 / 真写盘装东西
//
// 为什么这台机器特别怕（2026-09-19 实测，代价是重启电脑，连踩两次）：本 WSL **当时**是 **mirrored
// 网络模式**，"真起子进程做探测 / 真出网"这一类动作把 DSH Desktop 宿主应用打断过网
// （§10.4 第 55 条）。哨兵命令用的是 `/bin/sh -c 'touch <文件>'` / `cmd /c 'echo sentinel> <文件>'`：
// 即使闸门被人拆掉，它也只是摸一个临时文件，不碰网络、不碰 PATH 上的工具链。
//
// **安装面一律只在临时目录里做**（`os.MkdirTemp` 造一个假 `~/.deployfix/tools`）：
// 写 shim / 列表 / 环境变量 / 删除全在那一棵树上，跑完删掉。
//
// 用法：`toolchain-accept`（全通过 → `ACCEPT_RESULT=PASS`，退出码 0）；
// `WARN`/`SKIP` 不计入失败，但必须带证据（PLAYBOOK §2.3）。
package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"deployfix/src/internal/capabilities"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/toolchain"
)

var failures int

func main() { os.Exit(run()) }

func run() int {
	fmt.Println("== P2 第十二/十三块真机验收 · internal/toolchain（表 / which / resolve / 安装面 / 闸门）==")
	fmt.Printf("  平台: %s/%s   pid=%d\n\n", runtime.GOOS, runtime.GOARCH, os.Getpid())

	if value := strings.TrimSpace(os.Getenv(toolchain.EnvAllowProbe)); value != "" {
		warn("0.1 探版本闸门被显式打开，本程序只读的纪律会被破坏",
			fmt.Sprintf("%s=%s（真机验收不该开闸门）", toolchain.EnvAllowProbe, value))
	}
	if value := strings.TrimSpace(os.Getenv(toolchain.EnvAllowInstall)); value != "" {
		warn("0.2 安装闸门被显式打开，本程序「只写临时目录」的纪律会被破坏",
			fmt.Sprintf("%s=%s（真机验收不该开闸门）", toolchain.EnvAllowInstall, value))
	}

	// 闸门关着（不设任何闸门环境）—— 与生产默认一致。
	deps := toolchain.System(toolchain.SystemOptions{
		GateEnv: func(string) string { return "" },
		Specs:   toolchain.NewSpecsState(toolchain.LoadSpecs),
	})

	checkAssembly(deps)
	checkEmbeddedTable(deps)
	checkRealReads(deps)
	checkResolveOnRealTable(deps)
	checkGateClosedNoSpawn(deps)
	checkInstallFace(deps)
	checkCapsWiring()

	fmt.Println()
	if failures == 0 {
		fmt.Println("ACCEPT_RESULT=PASS")
		return 0
	}
	fmt.Printf("ACCEPT_RESULT=FAIL（%d 条不通过）\n", failures)
	return 1
}

// checkAssembly 19 个注入点逐个点名（装配缺口的真机版守卫）。
func checkAssembly(deps toolchain.Deps) {
	points := []struct {
		name    string
		missing bool
	}{
		{"Which", deps.Which == nil},
		{"FS", deps.FS == nil},
		{"WriteFS", deps.WriteFS == nil},
		{"ReadBytes", deps.ReadBytes == nil},
		{"ReadText", deps.ReadText == nil},
		{"Chmod", deps.Chmod == nil},
		{"StatMode", deps.StatMode == nil},
		{"Downloader", deps.Downloader == nil},
		{"FetchText", deps.FetchText == nil},
		{"Extractor", deps.Extractor == nil},
		{"ExpandUser", deps.ExpandUser == nil},
		{"Platform.System", deps.Platform.System == nil},
		{"Platform.Machine", deps.Platform.Machine == nil},
		{"Runner", deps.Runner == nil},
		{"Specs", deps.Specs == nil},
		{"HostOS", deps.HostOS == nil},
		{"CRLF", deps.CRLF == nil},
		{"Environ", deps.Environ == nil},
		{"PathSep", deps.PathSep == ""},
	}
	missing := []string{}
	for _, point := range points {
		if point.missing {
			missing = append(missing, point.name)
		}
	}
	check("1.1 生产装配的 19 个注入点一个不缺", len(missing) == 0,
		fmt.Sprintf("缺 %v（共 %d 个）", missing, len(points)))
}

// checkEmbeddedTable 真读仓库里那份表（单一事实来源），并核对"缓存只读一次"。
func checkEmbeddedTable(deps toolchain.Deps) {
	reads := 0
	state := toolchain.NewSpecsState(func() (toolchain.Specs, error) {
		reads++
		return toolchain.LoadSpecs()
	})
	first, err := state.Specs()
	if err != nil {
		fail("2.1 真读嵌入的 "+toolchain.SpecsFileName+"（不能为空表）",
			fmt.Sprintf("err=%v", err))
		return
	}
	second, _ := state.Specs()
	check("2.1 真读嵌入的 "+toolchain.SpecsFileName+"（表顺序 = 文件声明序）",
		strings.Join(first.Keys, ",") == "maven,gradle,java,node,go,python,cargo,dotnet,php,ruby,make",
		fmt.Sprintf("keys=%v", first.Keys))
	check("2.2 表只读一次（第二次走模块级缓存 `_SPECS`）",
		reads == 1 && len(second.Keys) == len(first.Keys),
		fmt.Sprintf("loader 被调用 %d 次", reads))

	maven, ok := first.Get("maven")
	// urls 只判「至少一条、且都指向这一版的包」：条数会变（v0.56.169 就删掉过两个早已 404 的源），
	// 钉死 3 条等于把「换源」本身判成失败。判据要盯「这份 spec 装得上」，不是「源有几条」。
	urlsOK := len(maven.URLs) > 0
	for _, url := range maven.URLs {
		if !strings.Contains(url, "apache-maven-"+maven.Version+"-bin.tar.gz") {
			urlsOK = false
		}
	}
	check("2.3 maven 这条 spec 的字段来自真表（title/version/min_version/urls）",
		ok && maven.Title == "Apache Maven" && maven.Version == "3.9.9" &&
			maven.MinVersion == "3.8" && urlsOK,
		fmt.Sprintf("title=%q version=%q min=%q urls=%d bin=%q",
			maven.Title, maven.Version, maven.MinVersion, len(maven.URLs), maven.Bin))
	python, _ := first.Get("python")
	check("2.4 `bin = \"\"` 的显式空语义（Python embeddable 的可执行文件在安装根）",
		python != nil && python.Bin == "" && maven.Bin == "bin",
		fmt.Sprintf("python.bin=%q maven.bin=%q", python.Bin, maven.Bin))
}

// checkRealReads 真 `which` / 真文件系统 / 真 `~` 展开。
func checkRealReads(deps toolchain.Deps) {
	// 真 which：拿一个"本机一定有"的名字问 PATH（Windows 上 cmd.exe / Linux 上 sh）。
	name := "sh"
	if runtime.GOOS == "windows" {
		name = "cmd.exe"
	}
	found := deps.Which(name)
	check("3.1 真 which（PATH 上的 "+name+"）", found != "",
		fmt.Sprintf("which(%s)=%q（空 = 真机判据没接上）", name, found))

	// 真文件系统：拿本程序自己的可执行文件与一个目录问两种问法。
	// **判据必须是"两种问法给出不同的答案"**：只认 is_file 的那种实现会把目录也当文件。
	self, err := os.Executable()
	if err != nil {
		warn("3.2 真文件系统", fmt.Sprintf("拿不到自己的可执行文件路径：%v", err))
		return
	}
	dir := filepath.Dir(self)
	check("3.2 真文件系统（is_file 与 exists 两种问法都对）",
		deps.FS.IsFile(self) && !deps.FS.IsFile(dir) && deps.FS.Exists(dir) &&
			!deps.FS.Exists(filepath.Join(dir, "df-no-such-file-xyz")),
		fmt.Sprintf("is_file(self)=%v is_file(dir)=%v exists(dir)=%v",
			deps.FS.IsFile(self), deps.FS.IsFile(dir), deps.FS.Exists(dir)))

	// 真 `~` 展开（`config.ExpandUser`）。分隔符两种都要认：`config.ExpandUser` 走
	// `filepath.Join`，Windows 上给的是**反斜杠**（真机验收第一版就假红在这里）。
	home := deps.ExpandUser("~")
	toolsDir := toolchain.ToolsDir(deps, nil)
	suffix := strings.HasSuffix(toolsDir, ".deployfix/tools") ||
		strings.HasSuffix(toolsDir, `.deployfix\tools`)
	check("3.3 真 `~` 展开（tools_dir 落在用户目录下，两种分隔符都认）",
		home != "" && home != "~" && strings.HasPrefix(toolsDir, home) && suffix,
		fmt.Sprintf("~=%q tools_dir=%q", home, toolsDir))

	// 真平台事实（`platform.system()` / `platform.machine()`）。
	check("3.4 真平台事实（platform.system / machine）",
		deps.Platform.System() != "" && deps.Platform.Machine() != "",
		fmt.Sprintf("system=%q machine=%q", deps.Platform.System(), deps.Platform.Machine()))
}

// checkResolveOnRealTable 真表 + 真 which + 闸门关着 → 一条**如实的**结论。
func checkResolveOnRealTable(deps toolchain.Deps) {
	plan, err := toolchain.Resolve(deps, "maven", nil, map[string]any{},
		toolchain.ResolveOptions{})
	if err != nil || plan == nil {
		fail("4.1 真表上 resolve(maven) 应当给出一条结论",
			fmt.Sprintf("plan=%v err=%v", plan, err))
		return
	}
	kinds := []string{"wrapper", "host", "user", "install", "container", "none"}
	check("4.1 真表上 resolve(maven) 给出六级策略里的一条",
		contains(kinds, plan.Kind) && plan.Detail != "" && plan.Title == "Apache Maven",
		fmt.Sprintf("kind=%q label=%q detail=%q", plan.Kind, plan.Label(), plan.Detail))

	// 闸门关着 → 版本一定是"没探到"（nil），而且**绝不许**出现"版本不够"这种没探过的结论。
	fakeConclusion := ""
	for _, note := range plan.Notes {
		if strings.Contains(note, "< 要求") {
			fakeConclusion = note
		}
	}
	check("4.2 闸门关着 → host_version 一定是 nil（如实「没探到」，而不是「版本 X」）",
		plan.HostVersion == nil && fakeConclusion == "",
		fmt.Sprintf("host_version=%v notes=%v 假结论=%q", plan.HostVersion, plan.Notes, fakeConclusion))

	if plan.Kind == "host" {
		check("4.3 走 T1 时 detail 如实写「（版本未知）」",
			strings.Contains(plan.Detail, "（版本未知）"), fmt.Sprintf("detail=%q", plan.Detail))
		warn("4.3b 闸门关着 → 走 T1 的形态（登记在案的有意差异）",
			"参考实现开着闸门时会真跑 `<tool> -v`；本机 PATH 上有 mvn 但版本没探（"+
				"闸门关着时给的是参考实现「探测失败/输出认不出」那条**既有**分支）："+
				"装了低于 min_version 的 maven 的机器上，开闸门会给 install/container")
	} else {
		warn("4.3 本机没走到 T1（kind="+plan.Kind+"），「版本未知」那条断言本轮不适用",
			fmt.Sprintf("detail=%q（装了 maven 的机器会走到）", plan.Detail))
	}

	// 认不出的 key → `None`（不是 error），与参考实现一致。
	unknown, err := toolchain.Resolve(deps, "ghost-tool", nil, map[string]any{},
		toolchain.ResolveOptions{})
	check("4.4 认不出的 key → (nil, nil)（参考实现的 None，不是错误）",
		unknown == nil && err == nil, fmt.Sprintf("plan=%v err=%v", unknown, err))

	// `resolve_for_project`：maven 这一类 local 形态要的工具链表。
	root := ""
	plans, err := toolchain.ResolveForProject(deps, &root, map[string]any{}, "maven",
		toolchain.ResolveOptions{}, map[string]toolchain.HostProbe{})
	check("4.5 resolve_for_project(\"maven\") 给出 maven 那一条",
		err == nil && len(plans) == 1 && plans[0].Key == "maven",
		fmt.Sprintf("plans=%d err=%v", len(plans), err))
}

// checkGateClosedNoSpawn 「落痕哨兵」证明闸门关着时探版本**一个子进程都没起**。
//
// 判据是副作用：真跑了那条命令，文件必然出现。只看返回值分不开"没起"与"起了但失败"。
// 合成一条 spec：它的"探版本命令"就是哨兵命令，于是走的是与真表**同一条**代码路径。
func checkGateClosedNoSpawn(deps toolchain.Deps) {
	sentinel := filepath.Join(os.TempDir(), fmt.Sprintf("df-toolchain-sentinel-%d", os.Getpid()))
	_ = os.Remove(sentinel)

	var argv []string
	if runtime.GOOS == "windows" {
		argv = []string{"cmd", "/c", "echo sentinel> " + sentinel}
	} else {
		argv = []string{"/bin/sh", "-c", "touch " + sentinel}
	}
	spec := &toolchain.Spec{
		Key:        "sentinel",
		Title:      "哨兵",
		Executable: argv[0],
		Probe:      argv,
		VersionRe:  `(\S+)`,
		MinVersion: "99",
	}
	state := toolchain.NewSpecsState(toolchain.LoadSpecs)
	state.Seed(toolchain.Specs{Keys: []string{"sentinel"},
		Items: map[string]*toolchain.Spec{"sentinel": spec}})
	gated := toolchain.System(toolchain.SystemOptions{
		GateEnv: func(string) string { return "" },
		Specs:   state,
	})

	// ① 直接问 runner：闸门关着 → 点名闸门的 error，且**不落痕**。
	_, _, err := gated.Runner(argv, toolchain.ProbeTimeoutS)
	trace := exists(sentinel)
	check("5.1 闸门关着时探版本 runner **一次子进程都不起**（落痕哨兵）",
		!trace && err != nil && strings.Contains(err.Error(), toolchain.EnvAllowProbe),
		fmt.Sprintf("argv=%v err=%v 哨兵文件=%v", argv, err, trace))

	// ② 整条 resolve 走一遍：走 T1 也只有「（版本未知）」，同样不落痕。
	plan, _ := toolchain.Resolve(gated, "sentinel", nil, nil, toolchain.ResolveOptions{})
	trace = exists(sentinel)
	if trace {
		_ = os.Remove(sentinel)
	}
	check("5.2 闸门关着时 resolve 也一次子进程都不起（哨兵 + 如实「版本未知」）",
		!trace && plan != nil && plan.HostVersion == nil &&
			strings.Contains(plan.Detail, "（版本未知）"),
		fmt.Sprintf("kind=%q detail=%q 哨兵文件=%v", planKind(plan), planDetail(plan), trace))

	// ③ 闸门不是写死的关着：开着时它**会**去走探测原语。判据用一条**不存在的命令** ——
	//    `exec` 在 LookPath 阶段就失败了（**一个子进程都不会真起来**），但那条 error
	//    与"闸门关着"的 error 能分开，于是"闸门真能开"有了真机证据。
	open := toolchain.System(toolchain.SystemOptions{
		GateEnv: func(string) string { return "1" },
		Specs:   state,
	})
	_, _, openErr := open.Runner([]string{"df-no-such-tool-xyz"}, toolchain.ProbeTimeoutS)
	check("5.3 闸门开着时**确实**去走探测原语（拿一条不存在的命令问：起不来但不报「闸门关着」）",
		openErr != nil && !errors.Is(openErr, toolchain.ErrProbeGateClosed),
		fmt.Sprintf("err=%v（关着时是 %v；两者必须区分得开）", openErr, toolchain.ErrProbeGateClosed))

	check("5.4 闸门状态可查询（诊断/验收能说明结论来源）",
		toolchain.GateClosedProbe(func(string) string { return "" }) &&
			!toolchain.GateClosedProbe(func(string) string { return "1" }),
		fmt.Sprintf("%s：空=%v 1=%v", toolchain.EnvAllowProbe,
			toolchain.GateClosedProbe(func(string) string { return "" }),
			toolchain.GateClosedProbe(func(string) string { return "1" })))
}

// checkCapsWiring 能力表那一条：`internal/capabilities` 的 `Resolve` 注入点接的是**真**工具链，
// 而且 `ResolveRow` 能把真 `*toolchain.Plan` 折成用户看到的那一行（对象分支靠反射取值）。
func checkCapsWiring() {
	deps := capabilities.System(capabilities.SystemOptions{
		Version: "0.0.0-accept",
		Home:    os.TempDir(),
	})
	value, err := deps.Resolve("maven", nil, map[string]any{})
	plan, ok := value.(*toolchain.Plan)
	check("6.1 能力表的 Resolve 注入点交回真 *toolchain.Plan（不再是「未迁移」的 error）",
		err == nil && ok && plan != nil && plan.Key == "maven" && plan.Title == "Apache Maven",
		fmt.Sprintf("value=%T err=%v", value, err))

	row := capabilities.ResolveRow("maven", map[string]any{}, deps.Resolve)
	kind, _ := row.Get("kind")
	detail, _ := row.Get("detail")
	check("6.2 ResolveRow 能把真 Plan 折成 {kind, detail, installable}（对象分支真读到了）",
		kind == plan.Kind && detail == plan.Detail && detail != "",
		fmt.Sprintf("row={kind:%v detail:%v installable:%v}", kind, detail, fieldOf(row, "installable")))
}

// checkInstallFace 是 **P2 第十三块**那一半的真机判据：安装面的生产装配真的算得出
// 安装计划 / shim 内容 / `toolchain_env` 的形态，而**两道闸门关着时如实说"没进行"**。
//
// 三条纪律：① 全部只碰**临时目录**（`os.MkdirTemp` 造一个假 `~/.deployfix/tools`）；
// ② 一次网络都不碰（`file://` 那条真原语用的是临时目录里的文件）；
// ③ 闸门关着时的判据是**落痕**（目标目录建没建出来），不只是看返回值。
func checkInstallFace(deps toolchain.Deps) {
	table, err := toolchain.LoadSpecs()
	if err != nil {
		fail("7.0 真读工具链表", fmt.Sprintf("err=%v", err))
		return
	}
	maven, _ := table.Get("maven")
	if maven == nil {
		fail("7.0 真表里应当有 maven", "Get(maven) 给了 nil")
		return
	}
	root, err := os.MkdirTemp("", "df-toolchain-accept-")
	if err != nil {
		fail("7.0 造临时目录", fmt.Sprintf("err=%v", err))
		return
	}
	defer os.RemoveAll(root)
	toolsDir := filepath.Join(root, "tools")
	config := map[string]any{"toolchain": map[string]any{"dir": toolsDir}}

	// 7.1 安装计划（`install_dir` / `tools_dir` / `shim_dir`）：真表 + 真配置算出来的路径。
	//
	// ⚠ 断言必须**两种分隔符都认**（§10.4 第 60/81 条，这是第三次踩）：`config.ExpandUser`
	// 在 Windows 上给的是**反斜杠**的宿主路径，而本层的路径代数走 `pytext.PosixPathJoin`
	// （POSIX 词法）→ 结果是 `C:\…\tools/maven-3.9.9` 这种**混合**写法；参考实现在 Windows 上
	// 用 `WindowsPath` 给全反斜杠 —— 功能等价（Windows API 两者都认），显示不一致，登记在 §12.12。
	planDir := toolchain.InstallDir(deps, maven, config)
	shimDir := toolchain.ShimDir(deps, config)
	check("7.1 真表 + 真配置算出安装目录 / shim 目录（两种分隔符都认）",
		hasSuffixAny(planDir, "tools/maven-3.9.9", `tools\maven-3.9.9`) &&
			hasSuffixAny(shimDir, "tools/bin", `tools\bin`),
		fmt.Sprintf("install_dir=%q shim_dir=%q", planDir, shimDir))

	// 7.2 shim 内容（用户磁盘上看到的字节）：wrapper 优先那行 + `exec <fallback> "$@"`。
	exe := filepath.Join(planDir, "bin", "mvn")
	script := toolchain.ShimScript(maven, exe, "")
	check("7.2 shim 内容（POSIX）含项目 wrapper 优先与 exec 兜底",
		strings.HasPrefix(script, "#!/bin/sh\n") &&
			strings.Contains(script, `if [ -x "./mvnw" ]; then exec ./mvnw "$@"; fi`) &&
			strings.Contains(script, `exec `+exe+` "$@"`) &&
			strings.HasSuffix(script, "\n"),
		fmt.Sprintf("%d 字节；第一行=%q", len(script), firstLine(script)))
	winScript := toolchain.ShimScriptWindows(maven, "docker run --rm -i mvn", "")
	check("7.3 shim 内容（Windows .cmd）用 CRLF + `exit /b %ERRORLEVEL%`",
		strings.HasPrefix(winScript, "@echo off\r\n") &&
			strings.Contains(winScript, `mvnw.cmd`) &&
			strings.HasSuffix(winScript, "exit /b %ERRORLEVEL%\r\n"),
		fmt.Sprintf("%d 字节；CRLF 段数=%d", len(winScript),
			strings.Count(winScript, "\r\n")))

	// 7.4 真写 shim（临时目录）：写出来 + 读回逐字一致（+ POSIX 上的可执行位）。
	//
	// ⚠ 可执行位只在 POSIX 上判：Windows 的 `chmod` 只翻转"只读"那一位（Python 的
	// `Path.chmod` 也一样），所以那里如实 `WARN` 而不是 `FAIL`（§10.4 第 81 条的同族）。
	target, err := toolchain.WriteShim(deps, maven, exe, config, "Linux")
	if err != nil {
		fail("7.4 真写 shim", fmt.Sprintf("err=%v", err))
	} else {
		data, readErr := os.ReadFile(target)
		info, statErr := os.Stat(target)
		wrote := readErr == nil && statErr == nil && string(data) == script
		check("7.4 真写 shim（内容逐字读回）", wrote,
			fmt.Sprintf("target=%q mode=%v err=%v/%v", target, modeOf(info), readErr, statErr))
		if runtime.GOOS == "windows" {
			warn("7.4b shim 的 0755 可执行位在 Windows 上没有意义（chmod 只翻转只读位）",
				fmt.Sprintf("mode=%v（参考实现的 Path.chmod 同样如此）", modeOf(info)))
		} else {
			check("7.4b shim 的 0755 可执行位", info != nil && info.Mode().Perm() == 0o755,
				fmt.Sprintf("mode=%v", modeOf(info)))
		}
	}

	// 7.5 装一个假的"已装 maven / java-17"，看 `list_installed` / `toolchain_env` 的形态。
	fakeExe := filepath.Join(planDir, "bin", "mvn")
	if mkErr := os.MkdirAll(filepath.Dir(fakeExe), 0o755); mkErr == nil {
		_ = os.WriteFile(fakeExe, []byte("#!/bin/sh\n"), 0o644)
	}
	javaDir := filepath.Join(toolsDir, "java-17")
	_ = os.MkdirAll(filepath.Join(javaDir, "bin"), 0o755)
	rows, err := toolchain.ListInstalled(deps, config)
	if err != nil || len(rows) != table.Len() {
		fail("7.5 list_installed 每张表一行", fmt.Sprintf("rows=%d err=%v", len(rows), err))
	} else {
		first, _ := rows[0].(*pyjson.Object)
		installed, _ := first.Get("installed")
		expect := map[string]any{
			"key": "maven", "title": "Apache Maven", "version": "3.9.9",
			"installed": planDir, "shim": target,
		}
		ok := true
		detail := ""
		for key, want := range expect {
			got, _ := first.Get(key)
			if got != want {
				ok = false
				detail += fmt.Sprintf("%s: got=%v want=%v; ", key, got, want)
			}
		}
		check("7.5 list_installed 的每一列来自真文件系统（installed/shim 都是真路径）",
			ok, fmt.Sprintf("installed=%v %s", installed, detail))
	}

	env, err := toolchain.ToolchainEnv(deps, config)
	if err != nil {
		fail("7.6 toolchain_env 形态", fmt.Sprintf("err=%v", err))
	} else {
		pathValue, _ := env.Get("PATH")
		text, _ := pathValue.(string)
		javaHome, _ := env.Get("JAVA_HOME")
		// 同样两种分隔符都认（见 7.1 的说明）：`planDir` / `shimDir` 由被测代码自己产出，
		// 所以断言拿**它们**去比 PATH，别再自己 `filepath.Join` 一份。
		//
		// 拆成三条（而不是一条大断言）：真机上一旦假红，"是哪一段没进 PATH"要一眼看得出来。
		hasShim := strings.Contains(text, shimDir)
		hasInstallBin := strings.Contains(text, planDir+"/bin")
		// JAVA_HOME 是**被测代码自己产出**的基准（别再拿自己 `filepath.Join` 的 javaDir 去比：
		// Windows 上两者只差分隔符 —— 真机第一版就是这么假红的，§10.4 第 90 条）。
		javaHomeText, _ := javaHome.(string)
		hasJavaBin := javaHomeText != "" && strings.Contains(text, javaHomeText+"/bin") &&
			hasSuffixAny(javaHomeText, "/java-17", `\java-17`)
		check("7.6a toolchain_env 的 PATH 含 shim 目录", hasShim, fmt.Sprintf("shimDir=%q", shimDir))
		check("7.6b toolchain_env 的 PATH 含已装工具的 bin", hasInstallBin,
			fmt.Sprintf("planDir=%q", planDir))
		check("7.6c toolchain_env 的 PATH 含被选中的 JDK bin、JAVA_HOME 指 JDK 根",
			hasJavaBin, fmt.Sprintf("javaHome=%q（应有的 javaDir=%q；pathsep=%q）PATH=%q",
				javaHomeText, javaDir, deps.PathSep, text))
	}

	// 7.7 **闸门关着**：`Install` 如实点名闸门，且**连目标目录都不建**（落痕判据）。
	gateRoot := filepath.Join(root, "gated")
	gateConfig := map[string]any{"toolchain": map[string]any{"dir": gateRoot}}
	dest, err := toolchain.Install(deps, maven, gateConfig, toolchain.InstallOptions{})
	if _, statErr := os.Stat(gateRoot); statErr == nil {
		fail("7.7 闸门关着时不该建出工具目录", fmt.Sprintf("stat=%v", statErr))
	} else {
		check("7.7 闸门关着时 install 点名闸门返回、**零磁盘副作用**",
			dest == "" && errors.Is(err, toolchain.ErrInstallGateClosed) &&
				strings.Contains(err.Error(), toolchain.EnvAllowInstall),
			fmt.Sprintf("dest=%q err=%v", dest, err))
	}

	// 7.8 三个装东西的原语同样被挡（且不落痕）。
	_, fetchErr := deps.FetchText("https://127.0.0.1:1/never.sha512", 1)
	unpackErr := deps.Extractor.ExtractTar(filepath.Join(root, "never.tar.gz"),
		filepath.Join(root, "never-unpack"), 1)
	check("7.8 侧车取法 / 解包器在闸门关着时都点名闸门（一次连接、一个字节都不动）",
		errors.Is(fetchErr, toolchain.ErrInstallGateClosed) &&
			errors.Is(unpackErr, toolchain.ErrInstallGateClosed) &&
			!pathExists(filepath.Join(root, "never-unpack")),
		fmt.Sprintf("fetchErr=%v unpackErr=%v", fetchErr, unpackErr))

	// 7.9 闸门**不是写死的关着**：`file://` 那条真原语走一遍（临时文件，零网络）。
	source := filepath.Join(root, "payload.bin")
	if writeErr := os.WriteFile(source, []byte("payload"), 0o644); writeErr == nil {
		openDeps := toolchain.System(toolchain.SystemOptions{
			GateEnv: func(string) string { return "1" },
			Specs:   toolchain.NewSpecsState(toolchain.LoadSpecs),
		})
		destFile := filepath.Join(root, "copied.bin")
		dlErr := openDeps.Downloader("file://"+source, destFile, 5)
		copied, readErr := os.ReadFile(destFile)
		check("7.9 闸门开着时确实走真原语（`file://` 真拷，零网络）",
			dlErr == nil && readErr == nil && string(copied) == "payload",
			fmt.Sprintf("err=%v 内容=%q", dlErr, copied))
	} else {
		warn("7.9 闸门开着时的真原语", fmt.Sprintf("造样本失败：%v", writeErr))
	}

	// 7.10 真删（临时目录）：安装目录 + shim 都清掉，且**不动本机**。
	changed, err := toolchain.Remove(deps, "maven", config)
	check("7.10 remove 真删安装目录与 shim（只动用户级目录）",
		err == nil && changed && !pathExists(planDir) && !pathExists(target),
		fmt.Sprintf("changed=%v err=%v planDir=%v shim=%v", changed, err,
			pathExists(planDir), pathExists(target)))
}

func modeOf(info os.FileInfo) any {
	if info == nil {
		return "<nil>"
	}
	return info.Mode().Perm()
}

// hasSuffixAny 认多种分隔符写法（真机验收的断言也是跨平台代码，§10.4 第 81 条）。
func hasSuffixAny(path string, suffixes ...string) bool {
	for _, suffix := range suffixes {
		if strings.HasSuffix(path, suffix) {
			return true
		}
	}
	return false
}

func pathExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func firstLine(text string) string {
	if index := strings.IndexByte(text, '\n'); index >= 0 {
		return text[:index]
	}
	return text
}

func planKind(plan *toolchain.Plan) string {
	if plan == nil {
		return ""
	}
	return plan.Kind
}

func planDetail(plan *toolchain.Plan) string {
	if plan == nil {
		return ""
	}
	return plan.Detail
}

// ── 小工具 ───────────────────────────────────────────────────────────────────

func contains(items []string, want string) bool {
	for _, item := range items {
		if item == want {
			return true
		}
	}
	return false
}

// fieldOf 取保序对象里的一格（能力表那一行的 `installable`）。
func fieldOf(obj *pyjson.Object, key string) any {
	value, _ := obj.Get(key)
	return value
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func check(name string, ok bool, evidence any) {
	if ok {
		fmt.Printf("PASS  %s — %s\n", name, trim(evidence))
		return
	}
	failures++
	fmt.Printf("FAIL  %s — %s\n", name, trim(evidence))
}

func fail(name string, evidence any) {
	failures++
	fmt.Printf("FAIL  %s — %s\n", name, trim(evidence))
}

// warn 不计入失败（PLAYBOOK §2.3），但必须带证据。
func warn(name string, evidence any) {
	fmt.Printf("WARN  %s — %s\n", name, trim(evidence))
}

func trim(value any) string {
	joined := strings.Join(strings.Fields(strings.ReplaceAll(fmt.Sprint(value), "\n", " ")), " ")
	if len([]rune(joined)) > 240 {
		return string([]rune(joined)[:240]) + "…"
	}
	return joined
}
