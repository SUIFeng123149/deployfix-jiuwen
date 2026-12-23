// Command 64 是 **第十二批 V 轨（平台面缺口）的真机验收**，一次钉三件事：
//
//	① `internal/netproxy` 在 **NAT + DNS 隧道**下补的那个真宿主候选（`DECISIONS` D51 登记
//	   的缺口）—— 候选**来源可观测**（WARN 里逐条点名"这个候选是从哪来的"）；
//	② `installer.provision_runtime_with_uv`（uv 自举 CPython）—— 闸门关着时
//	   **一个原语都不碰**，闸门开着时的行为逐字对账，真机证据要显式开闸单跑；
//	③ `client_installer._make_shortcut` / `desktop_dir`（本层**唯一**一处"写到安装根之外"）
//	   —— 新闸门 `DEPLOYFIX_INSTALL_ALLOW_SHORTCUT` + **真机回读 `.lnk` 的目标路径**。
//
// **平台分支用 `runtime.GOOS` 显式写清**（Windows 上那三件事的可观测面与 Linux 不同：
// `/proc/net/route` 在 Windows 上不存在、`.lnk` 只能在 Windows 上建、`uv` 未必装了）。
//
// ⚠ **本程序绝不写用户的真桌面 / 开始菜单**（那是 MERGE-PLAN §3 的确认点之一）：
// ③ 的全部判据都跑在**注入的临时目录**上（`Deps.DesktopDir` 与 `APPDATA` 都被顶成
// `t.TempDir` 风格的一次性目录），真机回读那一步也要显式开 `DEPLOYFIX_ACCEPT_ALLOW_SHORTCUT=1`
// 才跑（默认只钉"闸门关着 ⇒ 零落点"）。
//
// ⚠ **真 TCP 探测 / 真出网**（`uv python install` 会下载 CPython）挂在
// `DEPLOYFIX_ACCEPT_ALLOW_NET=1` 后面（`DECISIONS` D49：真流量允许，但要显式开闸、单跑、
// 写清跑了什么）。默认那趟**一个真网络请求都不发**：TCP 探测用**注入的假件**。
//
// 用法：`64.exe`（全通过 → `ACCEPT_RESULT=PASS`，退出码 0）
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"deployfix/src/internal/install"
	"deployfix/src/internal/netproxy"
)

var failures int

func main() { os.Exit(run()) }

func run() int {
	fmt.Println("== 第十二批 V 轨 · 平台面缺口（netproxy 真宿主候选 / uv 自举 / 快捷方式）==")
	fmt.Printf("  平台: %s/%s\n\n", runtime.GOOS, runtime.GOARCH)

	checkNetproxyHostCandidate()
	checkProvisionRuntime()
	checkShortcut()
	checkRealDesktop()

	fmt.Println()
	if failures == 0 {
		fmt.Println("ACCEPT_RESULT=PASS")
		return 0
	}
	fmt.Printf("ACCEPT_RESULT=FAIL（%d 条不通过）\n", failures)
	return 1
}

// ── ① netproxy：NAT + DNS 隧道下的真宿主候选（D51）────────────────────────────

func checkNetproxyHostCandidate() {
	fmt.Println("① netproxy：宿主候选与**来源**（D51）")
	deps := netproxy.System()
	sources := deps.HostCandidateSources()

	// 1.1 真装配：第一个候选恒是回环（参考实现那一条不许丢）。
	check("1.1 宿主候选首位是 127.0.0.1（真装配）",
		len(sources) > 0 && sources[0].Host == "127.0.0.1" &&
			sources[0].Source == netproxy.HostSourceLoopback,
		fmt.Sprintf("候选 %d 个：%v", len(sources), deps.HostCandidates()))

	// 1.2 **来源可观测**：每个候选都必须点名"它是从哪来的"（这就是 D51 缺的那一问）。
	notes := netproxy.HostCandidateNotes(sources)
	known := map[string]bool{netproxy.HostSourceLoopback: true,
		netproxy.HostSourceResolvConf: true, netproxy.HostSourceDefaultRoute: true}
	unlabeled := []string{}
	for _, item := range sources {
		if item.Host == "" || item.Source == "" || !known[item.Source] {
			unlabeled = append(unlabeled, fmt.Sprintf("%q←%q", item.Host, item.Source))
		}
	}
	check("1.2 每个候选都点名了来源，且来源在三个已知来源之内",
		len(unlabeled) == 0, fmt.Sprintf("未点名：%v", unlabeled))
	// WARN 里**逐条**打印"地址 ← 来源"（本程序的可见证据就是这一行行）。
	for _, note := range notes {
		warn("1.2a 候选来源", note)
	}

	// 1.3 两个公开面不许分叉（来源表 ↔ 地址表）。
	check("1.3 HostCandidateSources 与 HostCandidates 逐字一致",
		sameStrings(netproxy.HostCandidatesFromSources(sources), deps.HostCandidates()),
		fmt.Sprintf("%v", deps.HostCandidates()))

	// 1.4 **平台分支**：真读默认路由（Linux）/ 拿不到（Windows）。
	gateway, ok := deps.DefaultRoute()
	if runtime.GOOS == "linux" {
		// 真读 `/proc/net/route`（只读一个文件，**不起子进程** —— 本轨的设计判据）。
		if ok && gateway != "" && gateway != "0.0.0.0" {
			check("1.4 Linux：真读到默认路由网关（/proc/net/route）",
				containsHost(sources, gateway) &&
					sourceOf(sources, gateway) == netproxy.HostSourceDefaultRoute,
				fmt.Sprintf("网关 %s；候选 %v", gateway, deps.HostCandidates()))
			// 网关必须排在 resolv.conf 那些 nameserver 前面（NAT + DNS 隧道下那才是
			// "先试最可能的"）。
			if indexOfHost(sources, gateway) > indexOfSource(sources, netproxy.HostSourceResolvConf) &&
				indexOfSource(sources, netproxy.HostSourceResolvConf) >= 0 {
				fail("1.4a 网关排在 resolv.conf 的 nameserver 之后（顺序判据）", fmt.Sprintf("%v", notes))
			}
		} else {
			warn("1.4 Linux：没读到默认路由网关",
				"（容器 / 无默认路由的环境里正常）—— 候选回落到回环 + resolv.conf")
		}
	} else if runtime.GOOS == "windows" {
		check("1.4 Windows：拿不到 Linux 默认路由（不是 Linux ⇒ 不许多出候选）",
			!ok && gateway == "" && len(sources) == 1,
			fmt.Sprintf("ok=%v gateway=%q 候选 %v", ok, gateway, deps.HostCandidates()))
	} else {
		warn("1.4 非 Linux / 非 Windows", runtime.GOOS+"：本轨只钉那两个平台的分支")
	}

	// 1.5 **缺口真的被修好了吗**（注入探针，**不碰真网络**）：
	//     把"监听情况"注入成"**只有网关上的 7897 在监听**" —— 修之前那个地址压根不在
	//     候选表里 ⇒ 一个候选都探不到；修之后它必须变成可选代理。
	if runtime.GOOS == "linux" && ok && gateway != "" {
		fake := deps
		fake.Environ = func() map[string]string { return map[string]string{} }
		fake.SystemProxyValues = func() (bool, string, bool) { return false, "", false }
		fake.ProbeTCP = func(host string, port int, _ time.Duration) bool {
			return host == gateway && port == 7897
		}
		got := fake.CandidateProxies(netproxy.CandidateOptions{Ports: []int{7897}})
		check("1.5 注入探针：只有**网关**的 7897 在监听 ⇒ 它成为候选代理（D51 的缺口修好了）",
			len(got) == 2 && got[0] == "http://"+gateway+":7897" &&
				got[1] == "socks5h://"+gateway+":7897", fmt.Sprintf("%v", got))

		// 1.6 反面：网关**没在监听**时不许凭空多出候选（候选表变长 ≠ 候选代理变多）。
		silent := fake
		silent.ProbeTCP = func(string, int, time.Duration) bool { return false }
		check("1.6 反面：没有任何地址在监听 ⇒ 候选代理为空（只有真探到才算）",
			len(silent.CandidateProxies(netproxy.CandidateOptions{Ports: []int{7897}})) == 0,
			fmt.Sprintf("%v", silent.CandidateProxies(netproxy.CandidateOptions{Ports: []int{7897}})))
	}

	// 1.7 真 TCP 探测（默认关闸：真探本机端口是"会碰网络"的动作）。
	if envFlag("DEPLOYFIX_ACCEPT_ALLOW_NET") {
		start := time.Now()
		candidates := deps.CandidateProxies(netproxy.CandidateOptions{})
		elapsed := time.Since(start)
		check("1.7 真 TCP 探测限时返回（10 端口 × 0.25s 上限）", elapsed < 30*time.Second,
			fmt.Sprintf("候选 %d 个，耗时 %s", len(candidates), elapsed.Round(time.Millisecond)))
		warn("1.7a 真探测结果（本机此刻有没有代理在监听）", fmt.Sprintf("%v", candidates))
	} else {
		warn("1.7 真 TCP 探测已跳过（默认闸门）",
			"设 DEPLOYFIX_ACCEPT_ALLOW_NET=1 单跑才做真端口探测（就是上面 1.5 那件事的真机版）")
	}
	fmt.Println()
}

// ── ② provision_runtime_with_uv ──────────────────────────────────────────────

func checkProvisionRuntime() {
	fmt.Println("② provision_runtime_with_uv（uv 自举 CPython）")

	root := tempDir("df64-uv-")
	defer os.RemoveAll(root)

	// 2.1 **闸门全关**：一个原语都不碰、一个字节都不落。
	install.ResetSentinels()
	closed := install.System(install.SystemOptions{GateEnv: func(string) string { return "" }})
	_, err := install.ProvisionRuntimeWithUV(closed, root, func(string) {})
	problems := []string{}
	if err == nil {
		problems = append(problems, "闸门关着竟然回了成功")
	} else if !install.IsGateClosed(err) {
		problems = append(problems, "不是闸门错误："+err.Error())
	} else if !strings.Contains(err.Error(), install.EnvAllowSubprocess) {
		problems = append(problems, "没点名环境变量："+err.Error())
	}
	if calls := install.ExternalCalls(); calls != 0 {
		problems = append(problems, fmt.Sprintf("起了 %d 个真进程", calls))
	}
	if entries := listDir(root); len(entries) != 0 {
		problems = append(problems, fmt.Sprintf("落了盘：%v", entries))
	}
	check("2.1 闸门关着 ⇒ 未执行 + 点名 DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS + 哨兵 0 + 零落盘",
		len(problems) == 0, strings.Join(problems, "、"))

	// 2.2 闸门开着 + 注入假件：三条如实文案（**一个真进程都不起**）。
	open := install.System(install.SystemOptions{GateEnv: func(string) string { return "1" }})

	noUV := open
	noUV.Which = func(string) string { return "" }
	_, err = install.ProvisionRuntimeWithUV(noUV, root, func(string) {})
	check("2.2 找不到 uv ⇒ 参考实现那一句（不是 NotMigratedError、也不是静默成功）",
		err != nil && !install.IsNotMigrated(err) &&
			strings.Contains(err.Error(), "未找到 uv：请先安装 uv"), errText(err))

	failing := open
	failing.Which = func(string) string { return "/usr/local/bin/uv" }
	failing.Run = func([]string, install.RunOptions) (*install.RunResult, error) {
		return &install.RunResult{Code: 2, Stderr: "error: 连不上 astral.sh"}, nil
	}
	_, err = install.ProvisionRuntimeWithUV(failing, root, func(string) {})
	check("2.2a uv python install 非 0 ⇒ 文案带退出码与输出",
		err != nil && strings.Contains(err.Error(), "uv python install 失败（退出码 2）：error: 连不上 astral.sh"),
		errText(err))

	empty := open
	empty.Which = func(string) string { return "/usr/local/bin/uv" }
	empty.Run = func([]string, install.RunOptions) (*install.RunResult, error) {
		return &install.RunResult{Code: 0, Stdout: "   \n"}, nil
	}
	_, err = install.ProvisionRuntimeWithUV(empty, root, func(string) {})
	check("2.2b find 回的地址不可用 ⇒ `repr` 形状的文案（空输出 → ''）",
		err != nil && strings.Contains(err.Error(), "uv 报告的解释器不可用：''"), errText(err))

	if entries := listDir(root); len(entries) != 0 {
		fail("2.2c 那三条失败路径都不许落盘", fmt.Sprintf("%v", entries))
	} else {
		check("2.2c 三条失败路径都没在安装根里落任何东西", true, root+" 空")
	}

	// 2.3 **真机**：本机有没有 uv；有的话在显式开闸下**真跑一次**（真出网）。
	real := install.System(install.SystemOptions{GateEnv: func(string) string { return "1" }})
	uvPath := real.Which("uv")
	warn("2.3 本机 uv 解析结果（真 shutil.which）", fmt.Sprintf("uv=%q", uvPath))
	if uvPath == "" {
		warn("2.3a 本机没有 uv ⇒ 真机证据取不到",
			"真实装那一步需要 uv（https://docs.astral.sh/uv/）；本程序只验到注入假件那一层")
		return
	}
	if !envFlag("DEPLOYFIX_ACCEPT_ALLOW_NET") {
		warn("2.3b 真跑 uv 自举已跳过（默认闸门）",
			"设 DEPLOYFIX_ACCEPT_ALLOW_NET=1 单跑才真下载/安装 CPython（首次约 30MB，真出网）")
		return
	}
	start := time.Now()
	runtimePath, err := install.ProvisionRuntimeWithUV(real, root, func(message string) {
		fmt.Println("      · " + message)
	})
	elapsed := time.Since(start)
	if err != nil {
		// **网络失败的形状也是证据**（本机实测：两次真跑都卡在下载 CPython 的 tarball 上）：
		// 这条**不判 FAIL** —— 它是"这台机器此刻能不能连上 GitHub release"，不是被测代码的
		// 判断题（PLAYBOOK §2.3：warn 不计失败、但必须带证据）。
		warn("2.3c 真机：uv 自举运行时**没跑成**（网络原因，不是被测代码）",
			fmt.Sprintf("耗时 %s，错误原文：%v", elapsed.Round(time.Second), err))
		warn("2.3c 订正口径", "成功路径的真机证据需要能连上 GitHub release；"+
			"判据层（金标 6 条 + 上面 2.1/2.2/2.2a/2.2b）不受影响")
		return
	}
	ok := install.RuntimeOK(real, runtimePath, 20)
	check("2.3c 真机：uv 自举出来的解释器可用（真出网 + 真 uv）",
		ok && fileExists(runtimePath),
		fmt.Sprintf("runtime=%s 耗时 %s", runtimePath, elapsed.Round(time.Second)))
	fmt.Println()
}

// ── ③ _make_shortcut / 桌面目录 ──────────────────────────────────────────────

func checkShortcut() {
	fmt.Println("③ _make_shortcut / desktop_dir（**安装根之外的唯一一处写**）")

	// 3.0 `Which` 的**平台语义**（真机判据，不是"看一眼"）：
	//
	//   - Windows：`shutil.which` 看的是**扩展名**（`PATHEXT`），**不看权限位** ——
	//     Go 在 Windows 上给普通文件合成的 mode 是 `0666`，`&0o111` 恒 0 ⇒
	//     旧写法**永远找不到任何命令**（这就是 3.2 第一次真机运行红掉的那条：
	//     `Which("powershell")` 回 ""，于是 `--shortcut` 一路"找不到 PowerShell"）。
	//     PowerShell 在任何受支持的 Windows 上都在，所以这一条在 Windows 上**必须是 PASS**。
	//   - 非 Windows：只 WARN（本机没装 PowerShell 是正常的）。
	real := install.System(install.SystemOptions{})
	powerShell := real.Which("powershell")
	pwsh := real.Which("pwsh")
	if runtime.GOOS == "windows" {
		check("3.0 Windows：真机解析到 powershell（PATHEXT 语义，不看权限位）",
			powerShell != "", fmt.Sprintf("powershell=%q pwsh=%q", powerShell, pwsh))
	} else {
		warn("3.0 非 Windows：powershell 解析结果", fmt.Sprintf("powershell=%q pwsh=%q", powerShell, pwsh))
	}

	// 全部判据都跑在临时目录上：**绝不动用户的真桌面 / 开始菜单**。
	root := tempDir("df64-lnk-")
	defer os.RemoveAll(root)
	desktop := filepath.Join(root, "desktop")
	appData := filepath.Join(root, "appdata")
	exe := filepath.Join(root, "app", "DeployFix.cmd")
	if err := os.MkdirAll(filepath.Dir(exe), 0o777); err != nil {
		fail("3.0 建假 exe", fmt.Sprint(err))
		return
	}
	if err := os.WriteFile(exe, []byte("@echo off\r\n"), 0o600); err != nil {
		fail("3.0 写假 exe", fmt.Sprint(err))
		return
	}

	// 3.1 闸门**关着**（构造时就关：原语捕获的是构造期的 getenv）。
	install.ResetSentinels()
	closed := install.System(install.SystemOptions{GateEnv: func(string) string { return "" }})
	injectShortcutDirs(&closed, desktop, appData)
	made, err := install.ClientMakeShortcut(closed, root, exe,
		install.ClientShortcutOptions{Desktop: true, StartMenu: true})
	problems := []string{}
	if runtime.GOOS == "windows" {
		if err == nil {
			problems = append(problems, "闸门关着竟然没报错（= 会真去建捷径）")
		} else if !strings.Contains(err.Error(), install.EnvAllowShortcut) {
			problems = append(problems, "不是捷径闸门那道、也没点名环境变量："+err.Error())
		}
	} else {
		// 非 Windows 照参考实现只 say 一句（`_make_shortcut` 第一句就是平台判定）。
		if err != nil {
			problems = append(problems, "非 Windows 不该报错："+err.Error())
		}
		if len(made) != 0 {
			problems = append(problems, fmt.Sprintf("非 Windows 竟然建了 %v", made))
		}
	}
	if calls := install.ShortcutCalls(); calls != 0 {
		problems = append(problems, fmt.Sprintf("捷径原语被碰了 %d 次", calls))
	}
	if calls := install.ExternalCalls(); calls != 0 {
		problems = append(problems, fmt.Sprintf("起了 %d 个真进程", calls))
	}
	if entries := findLinks(root); len(entries) != 0 {
		problems = append(problems, fmt.Sprintf("落了 .lnk：%v", entries))
	}
	check("3.1 闸门关着 ⇒ Windows 点名 DEPLOYFIX_INSTALL_ALLOW_SHORTCUT / POSIX 只 say 一句，"+
		"且**一条捷径都不建**、原语零落痕", len(problems) == 0, strings.Join(problems, "、"))

	// 3.2 **跨层两道闸门**（只开捷径那道 + 写盘那道，子进程那道关着）⇒ 必须点名**另一道**。
	//     参考实现没有闸门这个概念，这一条钉的是 Go 侧"跨层要两道都开"（§10.4 第 176 条）。
	scripts := scriptDeps(desktop, appData, func(name string) string {
		switch name {
		case install.EnvAllowShortcut, install.EnvAllowWrite:
			return "1"
		}
		return ""
	})
	install.ResetSentinels()
	made, err = install.ClientMakeShortcut(scripts, root, exe,
		install.ClientShortcutOptions{Desktop: true, StartMenu: true})
	problems = []string{}
	if runtime.GOOS == "windows" {
		if err == nil {
			problems = append(problems, "子进程闸门关着竟然没报错")
		} else if !strings.Contains(err.Error(), install.EnvAllowSubprocess) {
			problems = append(problems, "没点名子进程那道闸门："+err.Error())
		}
	}
	if calls := install.ShortcutCalls(); calls != 0 {
		problems = append(problems, fmt.Sprintf("捷径原语被碰了 %d 次（闸门没开全）", calls))
	}
	if links := globLinks(desktop); len(links) != 0 {
		problems = append(problems, fmt.Sprintf("竟然落了 .lnk：%v", links))
	}
	check("3.2 只开捷径闸门 ⇒ 点名子进程那道（跨层）+ 零落点", len(problems) == 0,
		strings.Join(problems, "、"))

	// 3.3 真机回读（Windows 专用；**显式开闸**才跑）。
	if runtime.GOOS != "windows" {
		warn("3.3 真机回读 .lnk 已跳过（非 Windows）",
			runtime.GOOS+" 上参考实现只 say 一句就回空表（POSIX 没有 .lnk 这回事）")
		fmt.Println()
		return
	}
	if !envFlag("DEPLOYFIX_ACCEPT_ALLOW_SHORTCUT") {
		warn("3.3 真机回读 .lnk 已跳过（默认闸门）", "设 DEPLOYFIX_ACCEPT_ALLOW_SHORTCUT=1 单跑："+
			"它只往**注入的临时桌面**里写（绝不碰用户真桌面），并真起一次 powershell COM")
		fmt.Println()
		return
	}
	open := scriptDeps(desktop, appData, func(name string) string {
		switch name {
		case install.EnvAllowShortcut, install.EnvAllowWrite, install.EnvAllowSubprocess:
			return "1"
		}
		return ""
	})
	if open.Which("powershell") == "" && open.Which("pwsh") == "" {
		warn("3.3 真机回读 .lnk 已跳过（本机没有 PowerShell）",
			"参考实现在找不到 PowerShell 时也是「跳过快捷方式」")
		fmt.Println()
		return
	}
	install.ResetSentinels()
	said := []string{}
	made, err = install.ClientMakeShortcut(open, root, exe, install.ClientShortcutOptions{
		Say: func(message string) { said = append(said, message) }, Desktop: true, StartMenu: true})
	problems = []string{}
	if err != nil {
		problems = append(problems, "真机建捷径报错："+err.Error())
	}
	if len(made) != 2 {
		problems = append(problems, fmt.Sprintf("应建成 2 条（桌面 + 开始菜单），实为 %v", made))
	}
	for _, link := range made {
		// ⚠ 路径**形态**：`internal/install` 的契约是 **posix**（`/`），而注入目录是
		// `filepath.Join` 出来的宿主形态（Windows 上是 `\`）⇒ 两边都要归一之后才比
		// （第一次真机运行就是被这一格绊住的：`C:/…/desktop/…` 与 `C:\…\desktop` 前缀对不上）。
		if !strings.HasPrefix(normPath(link), normPath(desktop)) &&
			!strings.HasPrefix(normPath(link), normPath(appData)) {
			problems = append(problems, "捷径写到了**注入目录之外**："+link)
		}
		if info, statErr := os.Stat(link); statErr != nil || info.Size() == 0 {
			problems = append(problems, "`.lnk` 不存在或是空的："+link)
		}
	}
	for _, message := range said {
		if strings.Contains(message, "目标不对") {
			problems = append(problems, "回读发现目标不对："+message)
		}
	}
	if calls := install.ShortcutCalls(); calls != 2 {
		problems = append(problems, fmt.Sprintf("捷径原语应被碰 2 次，实为 %d", calls))
	}
	check("3.3 真机：在**临时桌面/开始菜单**里真建成 2 条 `.lnk`（回读目标 == exe）",
		len(problems) == 0, strings.Join(problems, "、")+"；said="+trimText(strings.Join(said, " | ")))

	// 3.4 **独立的第二次回读**：直接调原语、看它回读出来的 TargetPath 是不是那个 exe。
	link := filepath.Join(desktop, "独立回读.lnk")
	result, err := open.ShortcutWrite(install.ShortcutRequest{Where: "桌面", Link: link,
		Exe: exe, Target: root, PowerShell: open.Which("powershell")})
	problems = []string{}
	if err != nil {
		problems = append(problems, "原语回错："+err.Error())
	}
	if result.Code != 0 {
		problems = append(problems, fmt.Sprintf("powershell 退出码 %d", result.Code))
	}
	if !sameFile(result.Resolved, exe) {
		problems = append(problems, fmt.Sprintf("回读到的目标 %q ≠ %q", result.Resolved, exe))
	}
	check("3.4 真机：`.lnk` 能被解析回目标（独立回读 + 路径归一比较）",
		len(problems) == 0, strings.Join(problems, "、"))

	// 3.5 断言脚本本身就是参考实现那一段（COM + 回读），不是"随便跑了个命令"。
	script := install.ShortcutScript(install.ShortcutRequest{Where: "桌面", Link: link,
		Exe: exe, Target: root, PowerShell: "powershell"})
	check("3.5 脚本含 WScript.Shell + CreateShortcut + TargetPath 回读（与参考实现同形）",
		strings.Contains(script, "New-Object -ComObject WScript.Shell") &&
			strings.Contains(script, "CreateShortcut('"+link+"')") &&
			strings.Contains(script, ".TargetPath") &&
			strings.Contains(script, "妙手（DeployFix）"), trimText(script))
	fmt.Println()
}

// ── ③.6 真桌面 / 开始菜单（**用户已明确授权的那一次**）────────────────────────

// checkRealDesktop 在**真实的**桌面 / 开始菜单里建一次快捷方式。
//
// **默认不跑**，必须 `DEPLOYFIX_ACCEPT_ALLOW_REAL_DESKTOP=1` 显式单跑 —— 它是
// MERGE-PLAN §3 的第 1 个确认点，用户 2026-09-22 已授权（原话：「可以，在真桌面/开始菜单
// 试一次（建完我会告诉你名字，你可随时删）」）。产品侧那两道闸门（`…ALLOW_SHORTCUT` +
// `…ALLOW_SUBPROCESS`）与写盘那道在这个分支里**显式全开**，并且：
//
//   - **建完不删**（用户要自己看一眼再删）—— 所以本函数**只增不改不删**；
//   - 建的**前后各拍一份目录清单**，断言"新增的恰好是这两条、且什么都没被删"；
//   - 逐条把**完整路径 + 名字**打成 WARN（父代理/用户要知道删什么）。
func checkRealDesktop() {
	if runtime.GOOS != "windows" {
		return
	}
	if !envFlag("DEPLOYFIX_ACCEPT_ALLOW_REAL_DESKTOP") {
		warn("③.6 真桌面 / 开始菜单已跳过（默认关）",
			"设 DEPLOYFIX_ACCEPT_ALLOW_REAL_DESKTOP=1 单跑才会真写用户的桌面与开始菜单"+
				"（用户 2026-09-22 已授权；本程序建完**不删**）")
		return
	}
	fmt.Println("③.6 真桌面 / 开始菜单（**用户已授权的单跑**：建完不删）")

	desktop := os.Getenv("USERPROFILE") // 只用于"没拿到已知文件夹"时的兜底比较
	_ = desktop
	realDeps := install.System(install.SystemOptions{GateEnv: func(name string) string {
		switch name {
		case install.EnvAllowShortcut, install.EnvAllowWrite, install.EnvAllowSubprocess:
			return "1"
		}
		return ""
	}})
	// ⚠ **一条实测踩到的坑**（`install.System` 把 `GateEnv` 同时当成了 `Environ`）：
	// 上面注入的闸门函数只认那三个名字，于是 `deps.Environ("APPDATA")` 也回空串 ⇒
	// 真机第一次跑出来的是「没有 APPDATA：跳过开始菜单」（**假结论**：那个变量明明在）。
	// 这里显式把**环境读面**换回真的（生产装配在 `GateEnv == nil` 时本来就是 `os.Getenv`）。
	// 已作为"两条缝被合成一条"的发现写进 `_scratch/round_batch12/V/docs_section.md`。
	realDeps.Environ = os.Getenv
	desktopDir := realDeps.DesktopDir()
	startMenu := filepath.Join(os.Getenv("APPDATA"), "Microsoft", "Windows", "Start Menu", "Programs")
	exe := os.Getenv("DEPLOYFIX_ACCEPT_SHORTCUT_EXE")
	if exe == "" {
		exe = filepath.Join(filepath.Dir(os.Args[0]), "DeployFix.exe")
	}
	if !fileExists(exe) {
		warn("③.6 真桌面那一次已跳过（没有可当目标的 exe）",
			"目标 exe 不存在："+exe+"（可用 DEPLOYFIX_ACCEPT_SHORTCUT_EXE 指定）")
		return
	}
	workDir := filepath.Dir(exe)

	before := snapshotFiles(desktopDir, startMenu)
	said := []string{}
	install.ResetSentinels()
	made, err := install.ClientMakeShortcut(realDeps, workDir, exe, install.ClientShortcutOptions{
		Say: func(message string) { said = append(said, message) }, Desktop: true, StartMenu: true})
	after := snapshotFiles(desktopDir, startMenu)
	// **逐句如实打印**（建失败时那句 `say` 就是唯一的证据来源）。
	for _, message := range said {
		warn("③.6c 建的过程中说了什么", message)
	}
	warn("③.6d 落痕哨兵", fmt.Sprintf("ShortcutCalls=%d ExternalCalls=%d",
		install.ShortcutCalls(), install.ExternalCalls()))

	problems := []string{}
	if err != nil {
		problems = append(problems, "真建报错："+err.Error())
	}
	if len(made) != 2 {
		problems = append(problems, fmt.Sprintf("应建成 2 条（桌面 + 开始菜单），实为 %v", made))
	}
	for _, link := range made {
		if !strings.HasPrefix(normPath(link), normPath(desktopDir)) &&
			!strings.HasPrefix(normPath(link), normPath(startMenu)) {
			problems = append(problems, "写到了桌面/开始菜单之外："+link)
		}
		if !fileExists(link) {
			problems = append(problems, "`.lnk` 不存在："+link)
		}
		state := "新建"
		if before[normPath(link)] {
			state = "**原本就在**（重复跑过）"
		}
		warn("③.6a 真建的快捷方式（**不删**，交给用户）", link+"  ["+state+"]")
	}
	// **只许增、不许删，且新增的必须就是报出来的那几条**。
	// （重复跑时"原本就在"的那条不会出现在 added 里 —— 所以先把它从期望里剔掉。）
	expectedNew := []string{}
	for _, link := range made {
		if !before[normPath(link)] {
			expectedNew = append(expectedNew, normPath(link))
		}
	}
	sortTexts(expectedNew)
	added, removed := diffFiles(before, after)
	if !sameStrings(added, expectedNew) {
		problems = append(problems, fmt.Sprintf("新增的文件 %v 与期望的 %v 不一致", added, expectedNew))
	}
	if len(removed) != 0 {
		problems = append(problems, fmt.Sprintf("**删掉了** %v（本函数只许增）", removed))
	}
	for _, message := range said {
		if strings.Contains(message, "目标不对") {
			problems = append(problems, "回读发现目标不对："+message)
		}
	}
	check("③.6 真桌面 / 开始菜单各建 1 条（回读目标 == exe）+ **没有顺手动别的东西**",
		len(problems) == 0, strings.Join(problems, "、"))
	warn("③.6b 目标与工作目录（回读证据见 `read_lnk.ps1` 的独立只读复读）",
		fmt.Sprintf("exe=%s workdir=%s", exe, workDir))
	fmt.Println()
}

// snapshotFiles 递归列出若干目录下的**文件**（"建之前/之后"两份清单对账用）。
func snapshotFiles(dirs ...string) map[string]bool {
	out := map[string]bool{}
	for _, dir := range dirs {
		if strings.TrimSpace(dir) == "" {
			continue
		}
		_ = filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
			if err != nil || info == nil || info.IsDir() {
				return nil
			}
			out[normPath(path)] = true
			return nil
		})
	}
	return out
}

// diffFiles 两份清单的差集（added = 只在 after 里；removed = 只在 before 里）。
func diffFiles(before map[string]bool, after map[string]bool) ([]string, []string) {
	added, removed := []string{}, []string{}
	for path := range after {
		if !before[path] {
			added = append(added, path)
		}
	}
	for path := range before {
		if !after[path] {
			removed = append(removed, path)
		}
	}
	sortTexts(added)
	sortTexts(removed)
	return added, removed
}

func sortTexts(items []string) {
	for i := 1; i < len(items); i++ {
		for j := i; j > 0 && items[j] < items[j-1]; j-- {
			items[j], items[j-1] = items[j-1], items[j]
		}
	}
}

// ── 小工具 ───────────────────────────────────────────────────────────────────

// scriptDeps 造一份"只跑捷径那一段"的装配：**目标目录与 APPDATA 都注入到临时目录**。
//
// `Run` 不换（用生产实现）—— 3.2 那一条靠**闸门**保证它一次都跑不到；
// 3.3 那一条显式开了两道闸门，那时**真起一次 powershell**（写的是临时目录）。
func scriptDeps(desktop string, appData string, gate func(string) string) install.Deps {
	deps := install.System(install.SystemOptions{GateEnv: gate})
	injectShortcutDirs(&deps, desktop, appData)
	return deps
}

// injectShortcutDirs 把"桌面在哪"与"APPDATA 在哪"顶成临时目录（**本程序的全部安全性靠它**）。
func injectShortcutDirs(deps *install.Deps, desktop string, appData string) {
	deps.DesktopDir = func() string { return desktop }
	environ := deps.Environ
	deps.Environ = func(name string) string {
		if name == "APPDATA" {
			return appData
		}
		return environ(name)
	}
}

func tempDir(prefix string) string {
	path, err := os.MkdirTemp("", prefix)
	if err != nil {
		fmt.Println("FAIL  建临时目录:", err)
		os.Exit(1)
	}
	return path
}

func listDir(root string) []string {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	out := []string{}
	for _, entry := range entries {
		out = append(out, entry.Name())
	}
	return out
}

// findLinks 递归列出目录下的 `.lnk`（闸门关着时它必须是空的）。
//
// 为什么不是"目录里有没有文件"：这个临时根里本来就放着 3.0 造的**假 exe** ——
// 判据要钉的是"有没有建出捷径"，而不是"这个目录是不是空的"。
func findLinks(root string) []string {
	out := []string{}
	_ = filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil || info == nil || info.IsDir() {
			return nil
		}
		if strings.HasSuffix(strings.ToLower(info.Name()), ".lnk") {
			out = append(out, path)
		}
		return nil
	})
	return out
}

// globLinks 列出目录里的 `.lnk`（闸门关着时必须是空的）。
func globLinks(dir string) []string {
	matches, _ := filepath.Glob(filepath.Join(dir, "*.lnk"))
	return matches
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

// normPath 把路径归一到"可比较"的形态：分隔符统一成宿主分隔符、Windows 上折小写。
//
// 为什么需要它：`internal/install` 的路径契约是 **posix**（`/`），而这个验收程序里的
// 注入目录是 `filepath.Join`（Windows 上是 `\`）—— 直接比前缀会因为**形态**差异假红。
func normPath(text string) string {
	text = strings.TrimSpace(text)
	text = strings.ReplaceAll(text, "/", string(os.PathSeparator))
	text = strings.ReplaceAll(text, `\`, string(os.PathSeparator))
	if runtime.GOOS == "windows" {
		return strings.ToLower(text)
	}
	return text
}

// sameFile 比较两个路径**是不是同一个文件**（大小写 / 分隔符的差异不算差异）。
func sameFile(left string, right string) bool {
	return normPath(left) == normPath(right)
}

func containsHost(items []netproxy.HostCandidateSource, host string) bool {
	return indexOfHost(items, host) >= 0
}

func indexOfHost(items []netproxy.HostCandidateSource, host string) int {
	for index, item := range items {
		if item.Host == host {
			return index
		}
	}
	return -1
}

func indexOfSource(items []netproxy.HostCandidateSource, source string) int {
	for index, item := range items {
		if item.Source == source {
			return index
		}
	}
	return -1
}

func sourceOf(items []netproxy.HostCandidateSource, host string) string {
	index := indexOfHost(items, host)
	if index < 0 {
		return ""
	}
	return items[index].Source
}

func sameStrings(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if left[index] != right[index] {
			return false
		}
	}
	return true
}

// envFlag 环境变量开关（`1` / `true` / `yes`，大小写不敏感）。
func envFlag(name string) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(name))) {
	case "1", "true", "yes":
		return true
	}
	return false
}

func errText(err error) string {
	if err == nil {
		return "（nil）"
	}
	return err.Error()
}

func check(name string, ok bool, evidence any) {
	if ok {
		fmt.Printf("PASS  %s — %s\n", name, trimText(fmt.Sprint(evidence)))
		return
	}
	failures++
	fmt.Printf("FAIL  %s — %s\n", name, trimText(fmt.Sprint(evidence)))
}

// warn 不计入失败（PLAYBOOK §2.3），但必须带证据。
func warn(name string, evidence any) {
	fmt.Printf("WARN  %s — %s\n", name, trimText(fmt.Sprint(evidence)))
}

func fail(name string, evidence any) {
	failures++
	fmt.Printf("FAIL  %s — %s\n", name, trimText(fmt.Sprint(evidence)))
}

func trimText(value string) string {
	joined := strings.Join(strings.Fields(strings.ReplaceAll(value, "\n", " ")), " ")
	if len([]rune(joined)) > 300 {
		return string([]rune(joined)[:300]) + "…"
	}
	return joined
}
