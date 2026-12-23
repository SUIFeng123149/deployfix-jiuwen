// Command netenv 是 **P1 第十二包的真机验收**：代理探测与克隆回落（`internal/netproxy`）
// ＋ 容器环境探测（`internal/containerenv`）。
//
// 为什么必须真机：金标冻住了"argv / 回落顺序 / 状态判定 / 文案"，但**冻不住装配** ——
// 「真注册表读得到系统代理吗」「真 TCP 探测会不会挂住」「真 git 子进程跑得起来吗」
// 「真 `docker info` / `wsl -l -q` 回的是什么」「没有确定的 exe 时**真的不启动**吗」这五件事
// 只有真机判（v0.56.42 用户报的「强制启动 docker → 弹『找不到应用』跳应用商店」就死在最后一条）。
//
// ⚠ **本程序默认只做"读"：不探测端口、不发任何出网请求、不拉起 docker。**
// 本机实测（2026-09-19，连踩两次）：**当时**这台机器的 WSL 是 **mirrored 网络模式**
// （`/etc/resolv.conf` 的 nameserver 就是 Windows 宿主 `10.255.255.254`）——
// 一旦真去 TCP 探测 / 真去 clone 一个 `https://` 地址 / 执行 `docker info`（WSL interop →
// Windows 的 `docker.exe`，会把 Docker Desktop 拉起来重配 WSL 网络），**DSH Desktop 这个宿主
// 应用会直接断网，只能重启电脑才能恢复**（日志恰好停在 2.3 那一步）。
// ⚠ **环境已变（2026-09-22，用户自己切的）**：`wslinfo --networking-mode` = **`nat`**
// （WSL 拿到 `172.24.x.x/20`、宿主在 vEthernet 网关那一侧；`resolv.conf` 里那个 `10.255.255.254`
// **仍然在**，但它在 NAT 下是**DNS 隧道**地址、不是宿主回环）。风险因此弱了，**但闸门仍是政策**：
// 默认全关（见 `DECISIONS` **D51**；`docker info` 经 interop 拉起 Docker Desktop 这条风险**与网络模式无关**）。
// 因此真实探测一律挂在显式闸门后面：
//
//	DEPLOYFIX_ACCEPT_ALLOW_NET=1      真 TCP 探测 + 真 https 失败回落
//	DEPLOYFIX_ACCEPT_ALLOW_DOCKER=1   执行 docker / wsl.exe
//
// **默认那趟仍有价值**：它验的是真装配（真注册表 / 真 `/etc/resolv.conf` / 真 `which` /
// 真 git 本地克隆 / 真 TTL 缓存 / 真状态与步骤自洽），只是不碰"会让宿主断网"的那几件事。
//
// ⚠ **口径订正（用户 2026-09-22 澄清 → `handoff/DECISIONS.md` D49）**：上面那两道闸门后面的
// 动作**本身是允许的** —— 被禁止的是**改 WSL 的网络配置**（写 `/etc/resolv.conf`、
// `wsl --set-networking-mode`、`.wslconfig` 的 network 段、导出/改写 `http_proxy` /
// `https_proxy` / `ALL_PROXY`、`iptables` / `netsh` / 防火墙、WSL 网络注册表与 DNS），
// 因为那会让**宿主 DSH Desktop 断网**（恢复要重启电脑）。真实 TCP 探测 / 真 https 请求 /
// 真 `docker` 调用**不是**被禁的动作：需要真出网证据时**显式**打开闸门单独跑本程序即可
// （别为了"扫全"顺手开）。默认仍然全关。
//
// 判据：
//  1. **代理候选**：真环境变量 → 真注册表（Windows）→ 真 `/etc/resolv.conf`（WSL 宿主 IP）→
//     真 TCP 探测（限时，绝不挂住）；
//  2. **克隆**：用**真 git** 克隆一个刚建的**本地**仓库（不走网络）→ 必须 `ok`、代理为空；
//     克隆一个不存在的路径 → **不触发**代理回落（"不是网络问题"）；克隆一个没人监听的
//     `https://127.0.0.1:1/…` → 触发回落但候选为空 → 文案里给出下一步；
//  3. **容器环境**：真注册表 / 真安装痕迹 / 真状态判定 → 状态与步骤自洽
//     （就绪 ⇒ 无步骤；未就绪 ⇒ 有步骤且有可执行动作）；
//  4. **不启动别名**：`LaunchDesktop` 在没有确定 exe 时**什么都不做**（绝不让 Windows 弹
//     「找不到应用」）—— 只在"探测到没有 exe"时才调它，**不产生副作用**。
//
// 用法：`netenv-accept.exe`（全通过 → `ACCEPT_RESULT=PASS`，退出码 0）
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"deployfix/src/internal/containerenv"
	"deployfix/src/internal/netproxy"
	"deployfix/src/internal/proc"
)

var failures int

func main() { os.Exit(run()) }

func run() int {
	fmt.Println("== P1 第十二包 · 代理探测/克隆回落 + 容器环境（真机验收）==")
	fmt.Printf("  平台: %s/%s\n\n", runtime.GOOS, runtime.GOARCH)

	checkNetproxy()
	checkContainerenv()

	fmt.Println()
	if failures == 0 {
		fmt.Println("ACCEPT_RESULT=PASS")
		return 0
	}
	fmt.Printf("ACCEPT_RESULT=FAIL（%d 条不通过）\n", failures)
	return 1
}

func checkNetproxy() {
	deps := netproxy.System()
	environ := deps.Environ()

	// ⚠ **默认只做"读"**：不探测端口、不发任何出网请求。
	// 本机实测（2026-09-19）：**当时**本 WSL 是 **mirrored 网络模式**（`/etc/resolv.conf` 的 nameserver
	// 就是 Windows 宿主 `10.255.255.254`），一旦真的去 TCP 探测 / 真去 clone 一个 https 地址，
	// **DSH Desktop 这个宿主应用会直接断网、只能重启电脑**（连续两次复现，日志停在 2.3 那一步）。
	// **2026-09-22 用户已把 WSL 切到 NAT**（`wslinfo --networking-mode` = `nat`）⇒ 那条机制弱了，
	// 但闸门是**政策**、默认仍关（`DECISIONS` **D51**）。
	// 所以真实探测 / 真实 https 回落一律挂在显式闸门后面：
	//   DEPLOYFIX_ACCEPT_ALLOW_NET=1      真 TCP 探测 + 真 https 失败回落
	//   DEPLOYFIX_ACCEPT_ALLOW_DOCKER=1   执行 docker / wsl.exe（见下）
	allowNet := envFlag("DEPLOYFIX_ACCEPT_ALLOW_NET")

	// 1. 候选代理（读的部分：环境变量 / 注册表 / resolv.conf）
	envProxies := deps.EnvProxies(environ)
	check("1.1 环境变量代理（真读 os.environ）", true,
		fmt.Sprintf("命中 %d 个：%v", len(envProxies), envProxies))

	system := deps.SystemProxy(environ)
	if runtime.GOOS == "windows" {
		if len(system) == 0 {
			warn("1.2 Windows 系统代理（真读注册表 WinINET）", "注册表里没开系统代理（正常）")
		} else {
			check("1.2 Windows 系统代理（真读注册表 WinINET）", true, fmt.Sprintf("%v", system))
		}
	} else {
		check("1.2 非 Windows 不读系统代理", len(system) == 0, fmt.Sprintf("%v", system))
	}

	hosts := deps.HostCandidates()
	check("1.3 宿主候选地址含 127.0.0.1（真读 /etc/resolv.conf）",
		len(hosts) > 0 && hosts[0] == "127.0.0.1", fmt.Sprintf("%v", hosts))
	if len(hosts) > 1 {
		warn("1.3a 解析到了宿主地址（WSL 里代理常开在宿主上）",
			fmt.Sprintf("%v —— 探测这些地址的端口**必须先开闸门**", hosts))
	}

	// 1.4 候选顺序（**注入探针**：不碰真网络，只验装配与顺序）
	fake := deps
	fake.ProbeTCP = func(host string, port int, _ time.Duration) bool { return port == 7890 }
	fake.SystemProxyValues = func() (bool, string, bool) { return false, "", false }
	fake.Environ = func() map[string]string { return map[string]string{} }
	ordered := fake.CandidateProxies(netproxy.CandidateOptions{Hosts: []string{"127.0.0.1"}})
	check("1.4 候选顺序（注入探针：只有 7890 在监听 → http 在前、socks5h 在后）",
		len(ordered) == 2 && ordered[0] == "http://127.0.0.1:7890" &&
			ordered[1] == "socks5h://127.0.0.1:7890", fmt.Sprintf("%v", ordered))

	if allowNet {
		start := time.Now()
		candidates := deps.CandidateProxies(netproxy.CandidateOptions{})
		elapsed := time.Since(start)
		check("1.5 真 TCP 探测限时返回（10 个端口 × 0.25s 上限）", elapsed < 20*time.Second,
			fmt.Sprintf("候选 %d 个，耗时 %s", len(candidates), elapsed.Round(time.Millisecond)))
		if len(candidates) == 0 {
			warn("1.5a 本机没探测到在监听的代理端口（正常，不影响判据）", "候选 0 个")
		}
	} else {
		warn("1.5 真 TCP 探测已跳过（默认闸门）",
			"设 DEPLOYFIX_ACCEPT_ALLOW_NET=1 才跑 —— 本机实测真探测会把 DSH Desktop 的网打断")
	}
	check("1.6 git 可用性（真 shutil.which）", true, fmt.Sprintf("git=%v", deps.GitAvailable()))

	// 2. 真 git：**本地**仓库（不走网络，安全）
	root, err := os.MkdirTemp("", "df-accept-netenv-")
	if err != nil {
		check("2.0 建临时目录", false, fmt.Sprint(err))
		return
	}
	defer os.RemoveAll(root)
	if !deps.GitAvailable() {
		warn("2.1 真 git 克隆（本地仓库）", "本机没有 git —— 只能验到『找不到 git』这条路")
		return
	}
	origin := filepath.Join(root, "origin")
	if code, out := runGit([]string{"init", "-q", "-b", "main", origin}); code != 0 {
		warn("2.1 真 git 克隆（本地仓库）", fmt.Sprintf("git init 失败：%v", out))
		return
	}
	writeFile(filepath.Join(origin, "README.md"), "hello\n")
	runGit([]string{"-C", origin, "add", "-A"})
	runGit([]string{"-C", origin, "-c", "user.email=accept@example.com",
		"-c", "user.name=accept", "commit", "-q", "-m", "init"})

	dest := filepath.Join(root, "clone-ok")
	result := deps.Clone(origin, dest, netproxy.CloneOptions{Say: func(string) {}})
	check("2.1 真 git 克隆本地仓库 → ok 且没用代理",
		result.OK && result.Proxy == "" && exists(filepath.Join(dest, "README.md")),
		fmt.Sprintf("ok=%v proxy=%q attempts=%d err=%s", result.OK, result.Proxy,
			len(result.Attempts), trim(result.Err)))

	missing := filepath.Join(root, "does-not-exist")
	result = deps.Clone(missing, filepath.Join(root, "clone-missing"),
		netproxy.CloneOptions{Say: func(string) {}})
	check("2.2 克隆不存在的路径 → 不触发代理回落（只有一次尝试）",
		!result.OK && len(result.Attempts) == 1,
		fmt.Sprintf("attempts=%d err=%s", len(result.Attempts), trim(result.Err)))

	if !allowNet {
		fmt.Println("SKIP  2.3 真 https 失败回落（默认闸门；日志实测停在过这一步，见程序头注释）")
	} else {
		refused := deps.Clone("https://127.0.0.1:1/none.git", filepath.Join(root, "clone-refused"),
			netproxy.CloneOptions{Candidates: []string{}, DirectTimeout: 20 * time.Second,
				Say: func(string) {}})
		check("2.3 没人监听的 https → 回落分支给出下一步（候选为空）",
			!refused.OK && strings.Contains(refused.Err, "HTTPS_PROXY") && len(refused.Attempts) == 1,
			fmt.Sprintf("ok=%v attempts=%d err=%s", refused.OK, len(refused.Attempts),
				trim(refused.Err)))
	}

	// 3. argv 里不许有"全局配置"的痕迹（代理只走 -c 临时参数）
	argv := netproxy.GitArgv("https://example.com/x.git", "dest", "http://127.0.0.1:7890")
	joined := strings.Join(argv, " ")
	check("3.1 代理只经 -c 临时参数（不碰 git 全局配置）",
		strings.Contains(joined, "-c http.proxy=http://127.0.0.1:7890") &&
			strings.Contains(joined, "-c https.proxy=http://127.0.0.1:7890") &&
			!strings.Contains(joined, "config"), trim(joined))
}

func checkContainerenv() {
	deps := containerenv.System()
	containerenv.ResetCache()

	// ⚠ **闸门**：默认不执行 docker / wsl.exe（执行它会拉起 Docker Desktop → 重配 WSL 网络 →
	// 把正在用 `wsl -d …` 的调用方断链）。只把 which 的结果如实报出来。
	dockerPath := deps.Which("docker")
	wslPath := deps.Which("wsl")
	allowDocker := dockerAllowed()
	if !allowDocker {
		deps.Which = func(string) string { return "" }
		deps.Run = func([]string, int) (int, string) { return 127, "command not found" }
		warn("0.1 本轮不碰 docker / wsl.exe（默认闸门）",
			fmt.Sprintf("解析到 docker=%s wsl=%s —— 执行它会拉起 Docker Desktop、重配 WSL 网络，"+
				"把正在用 `wsl -d …` 的调用方（DSH 工具链）一起断掉；"+
				"要看完整探测就设 DEPLOYFIX_ACCEPT_ALLOW_DOCKER=1", dockerPath, wslPath))
	}
	_ = dockerPath
	_ = wslPath

	start := time.Now()
	env := deps.Probe(containerenv.ProbeOptions{Force: true, NoCache: true})
	elapsed := time.Since(start)
	check("4.1 真探测在限时内返回", elapsed < 60*time.Second,
		fmt.Sprintf("耗时 %s state=%s", elapsed.Round(time.Millisecond), env.State))
	check("4.2 平台与运行平台一致",
		(runtime.GOOS == "windows" && env.Platform == "win32") ||
			(runtime.GOOS == "linux" && env.Platform == "linux") ||
			(runtime.GOOS != "windows" && runtime.GOOS != "linux"),
		"platform="+env.Platform)
	check("4.3 状态是七个之一且 headline 非空", knownState(env.State) && env.Headline != "",
		fmt.Sprintf("state=%s headline=%s", env.State, env.Headline))
	check("4.4 ready 与 state 自洽", env.Ready() == (env.State == containerenv.Ready),
		fmt.Sprintf("ready=%v state=%s", env.Ready(), env.State))
	check("4.5 就绪 ⇒ 无步骤；未就绪 ⇒ 有步骤且有可执行动作",
		(env.Ready() && len(env.Steps) == 0) || (!env.Ready() && len(env.Steps) > 0 &&
			len(env.Actions) > 0),
		fmt.Sprintf("steps=%d actions=%v", len(env.Steps), env.Actions))

	fmt.Printf("      · 本机实况：docker_cli=%v docker_path=%s daemon_ok=%v ostype=%s\n",
		env.DockerCLI, env.DockerPath, env.DaemonOK, env.OSType)
	if env.Detail != "" {
		fmt.Printf("      · detail=%s\n", trim(env.Detail))
	}
	if runtime.GOOS == "windows" {
		if allowDocker {
			check("4.6 Windows：真查了一次 WSL（wsl -l -q）", env.WSLDetail != "",
				"wsl_available="+fmt.Sprint(env.WSLAvailable)+" wsl_detail="+env.WSLDetail)
		} else {
			check("4.6 Windows：默认闸门下的 WSL 结论自洽（没执行 wsl.exe）",
				env.WSLDetail == "未找到 wsl.exe（WSL 功能未安装）",
				"wsl_detail="+env.WSLDetail)
		}
		paths := deps.WindowsDesktopPaths()
		found := ""
		for _, path := range paths {
			if deps.IsFile(path) {
				found = path
				break
			}
		}
		check("4.7 Windows：真查了 Docker Desktop 安装痕迹（只看文件与注册表，不起进程）",
			env.DesktopInstalled == (found != "" || strings.Contains(env.DesktopPath, "注册表")),
			fmt.Sprintf("desktop_installed=%v desktop_path=%s 命中=%s",
				env.DesktopInstalled, env.DesktopPath, found))
		names := deps.RegistryUninstallNames()
		hasDocker := false
		for _, name := range names {
			if strings.Contains(strings.ToLower(name), "docker") {
				hasDocker = true
			}
		}
		warn("4.8 Windows：真读了卸载注册表（只读，安全）",
			fmt.Sprintf("%d 项，含 docker 字样=%v", len(names), hasDocker))
	} else {
		check("4.6 非 Windows：不查 WSL", env.WSLDetail == "" && !env.WSLAvailable,
			fmt.Sprintf("wsl_available=%v wsl_detail=%q", env.WSLAvailable, env.WSLDetail))
		check("4.7 非 Windows：卸载注册表恒空", len(deps.RegistryUninstallNames()) == 0,
			fmt.Sprintf("%d 项", len(deps.RegistryUninstallNames())))
	}

	summary := containerenv.SummaryForUI(env)
	summaryState, _ := summary.Get("state")
	summaryReady, _ := summary.Get("ready")
	check("4.9 前端摘要与探测结果一致",
		fmt.Sprint(summaryState) == env.State && fmt.Sprint(summaryReady) == fmt.Sprint(env.Ready()),
		fmt.Sprintf("state=%v ready=%v", summaryState, summaryReady))

	// TTL 缓存：真时钟下第二次必须命中（不再起子进程），force 必须重探
	containerenv.ResetCache()
	first := deps.Probe(containerenv.ProbeOptions{})
	second := deps.Probe(containerenv.ProbeOptions{})
	check("5.1 真时钟下的 TTL 缓存（第二次命中同一个结果）", first == second,
		fmt.Sprintf("same_pointer=%v", first == second))
	forced := deps.Probe(containerenv.ProbeOptions{Force: true})
	check("5.2 force 绕缓存（重新探测出新结果）", forced != first,
		fmt.Sprintf("forced=%p first=%p", forced, first))
	containerenv.ResetCache()

	// 没有确定的 exe 时**什么都不做**（v0.56.42：别名启动会让 Windows 弹「找不到应用」）
	if env.DesktopPath == "" {
		launched, message := deps.LaunchDesktop(env, deps.Run)
		check("5.3 没有确定的 exe → 不启动（绝不退回别名启动）",
			!launched && strings.Contains(message, "别名启动"), trim(message))
	} else {
		warn("5.3 本机探测到了 Docker Desktop.exe",
			"跳过『不启动』判据（避免真启动一个 GUI）："+env.DesktopPath)
	}
}

// ── 小工具 ───────────────────────────────────────────────────────────────────

// dockerAllowed 是否允许**执行** docker / wsl.exe。
//
// 默认**不执行**：本机实测跑一次 `docker info`（WSL interop → Windows 的 docker.exe）会把
// Docker Desktop 拉起来重配 WSL 网络，正在用 `wsl -d …` 的调用方（DSH 工具链）当场断链。
// 这是**本机副作用**，不是被测代码的问题 —— 要看完整探测就显式打开闸门。
func dockerAllowed() bool { return envFlag("DEPLOYFIX_ACCEPT_ALLOW_DOCKER") }

// envFlag 环境变量开关（`1` / `true` / `yes`，大小写不敏感）。
func envFlag(name string) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(name))) {
	case "1", "true", "yes":
		return true
	}
	return false
}

func runGit(args []string) (int, string) {
	result, err := proc.RunText(append([]string{"git"}, args...),
		proc.Options{Timeout: 120 * time.Second})
	if err != nil || result == nil {
		return 1, fmt.Sprint(err)
	}
	return result.ReturnCode, strings.TrimSpace(result.Stdout + result.Stderr)
}

func knownState(state string) bool {
	switch state {
	case containerenv.Ready, containerenv.DaemonDown, containerenv.WindowsContainers,
		containerenv.CLIMissing, containerenv.DesktopMissing, containerenv.WSLMissing,
		containerenv.Unknown:
		return true
	}
	return false
}

func writeFile(path, text string) {
	if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil {
		fmt.Println("FAIL  建目录失败:", err)
		os.Exit(1)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		fmt.Println("FAIL  写文件失败:", err)
		os.Exit(1)
	}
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

// warn 不计入失败（PLAYBOOK §2.3），但必须带证据。
func warn(name string, evidence any) {
	fmt.Printf("WARN  %s — %s\n", name, trim(evidence))
}

func trim(value any) string {
	joined := strings.Join(strings.Fields(strings.ReplaceAll(fmt.Sprint(value), "\n", " ")), " ")
	if len([]rune(joined)) > 200 {
		return string([]rune(joined)[:200]) + "…"
	}
	return joined
}
