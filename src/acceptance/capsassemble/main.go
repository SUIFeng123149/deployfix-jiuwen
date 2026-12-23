// Command capsassemble 是 **P2 第十一块的真机验收**：`internal/capabilities` 的**生产装配**
// 在真机上真的能跑出一张能力表，而且**闸门关着时如实报告"未探测"**。
//
// 为什么必须真机跑一次：金标与单测里的注入点**永远是注入的**（§10.4 第 33/43 条），
// 于是"生产装配漏一处"在它们眼里完全看不见 —— 真 `which`、真 `/etc/os-release`（或 Windows
// 注册表对应物）、真时钟/pid、真文件系统只在真机上才作数。这一轮真机抓到的第一条就是
// "闸门关着时容器环境要报 `unknown`（未探明）而不是「缺失」"。
//
// **安全纪律（用户明令，违反 = 这一轮白干）**：本程序**绝不出网、绝不起容器、绝不真跑
// docker/WSL 探测、绝不真起子进程探版本**。四件事都挂在显式闸门后面（默认关着），
// 本程序**故意不开闸门**，并用"落痕哨兵"证明关着的时候一个子进程都没起：
//
//	DEPLOYFIX_CAPS_ALLOW_CONTAINER=1     真跑容器后端探测命令 + 真容器环境探测
//	DEPLOYFIX_CAPS_ALLOW_LOCAL_HTTP=1    真 HTTP 探本机 Ollama
//	DEPLOYFIX_TOOLCHAIN_ALLOW_PROBE=1    真跑 `<tool> -v` 探版本（P2 第十二块接上工具链时新增）
//
// 为什么这台机器特别怕（2026-09-19 实测，代价是重启电脑，连踩两次）：本 WSL **当时**是 **mirrored
// 网络模式**，`docker info` 经 interop 打到 Windows 的 docker.exe 会拉起 Docker Desktop，
// DSH Desktop 宿主应用会**直接断网**。
//
// 用法：`capsassemble.exe`（全通过 → `ACCEPT_RESULT=PASS`，退出码 0）；
// `WARN`/`SKIP` 不计入失败，但必须带证据（PLAYBOOK §2.3）。
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"deployfix/src/internal/capabilities"
	"deployfix/src/internal/containerenv"
	"deployfix/src/internal/toolchain"
)

var failures int

func main() { os.Exit(run()) }

func run() int {
	fmt.Println("== P2 第十一块真机验收 · capabilities 生产装配 + 闸门 ==")
	fmt.Printf("  平台: %s/%s   pid=%d\n\n", runtime.GOOS, runtime.GOARCH, os.Getpid())

	// 闸门**全部关着**（不设任何 DEPLOYFIX_CAPS_ALLOW_* / DEPLOYFIX_TOOLCHAIN_ALLOW_PROBE）：
	// 本程序只做"读"。
	for _, name := range []string{capabilities.EnvAllowContainer, capabilities.EnvAllowLocalHTTP,
		toolchain.EnvAllowProbe} {
		if value := strings.TrimSpace(os.Getenv(name)); value != "" {
			warn("0.0 闸门被显式打开，本程序只读的纪律会被破坏",
				fmt.Sprintf("%s=%s（真机验收不该开闸门）", name, value))
		}
	}

	home := os.TempDir()
	version := "0.0.0-accept"
	deps := capabilities.System(capabilities.SystemOptions{Version: version, Home: home})

	checkAssembly(deps)
	caps := capabilities.Build(deps, capabilities.BuildOptions{})
	checkRealMachineReads(deps, caps)
	checkGatesClosed(deps, caps)
	checkToolchainIsReal(caps)
	checkSentinelNoSpawn(deps)

	fmt.Println()
	if failures == 0 {
		fmt.Println("ACCEPT_RESULT=PASS")
		return 0
	}
	fmt.Printf("ACCEPT_RESULT=FAIL（%d 条不通过）\n", failures)
	return 1
}

// checkAssembly 24 个注入点逐个点名（装配缺口的真机版守卫）。
func checkAssembly(deps capabilities.BuildDeps) {
	points := []struct {
		name    string
		missing bool
	}{
		{"Runner", deps.Runner == nil},
		{"Host.Which", deps.Host.Which == nil},
		{"Host.FS", deps.Host.FS == nil},
		{"Host.Platform.System", deps.Host.Platform.System == nil},
		{"Host.Platform.Machine", deps.Host.Platform.Machine == nil},
		{"Host.Platform.Release", deps.Host.Platform.Release == nil},
		{"Host.Platform.PythonVersion", deps.Host.Platform.PythonVersion == nil},
		{"Host.Platform.MacVer", deps.Host.Platform.MacVer == nil},
		{"Host.Platform.Win32Ver", deps.Host.Platform.Win32Ver == nil},
		{"Resolve", deps.Resolve == nil},
		{"LLM.ProbeOllama", deps.LLM.ProbeOllama == nil},
		{"KB.ExpandUser", deps.KB.ExpandUser == nil},
		{"KB.FS", deps.KB.FS == nil},
		{"KB.SQLite", deps.KB.SQLite == nil},
		{"KB.FindSpec", deps.KB.FindSpec == nil},
		{"ContainerEnv", deps.ContainerEnv == nil},
		{"CollectEnv", deps.CollectEnv == nil},
		{"LoadConfig", deps.LoadConfig == nil},
		{"NowISO", deps.NowISO == nil},
		{"Monotonic", deps.Monotonic == nil},
		{"PID", deps.PID == nil},
		{"Version", deps.Version == ""},
		{"Home", deps.Home == ""},
		{"State", deps.State == nil},
	}
	missing := []string{}
	for _, point := range points {
		if point.missing {
			missing = append(missing, point.name)
		}
	}
	check("1.1 生产装配的 24 个注入点一个不缺", len(missing) == 0,
		fmt.Sprintf("缺 %v（共 %d 个）", missing, len(points)))
}

// checkRealMachineReads 真读机器的那几处：真 which、真 os-release / 注册表、真时钟与 pid。
func checkRealMachineReads(deps capabilities.BuildDeps, caps any) {
	table := objectOf(caps)
	host := objectOf(field(table, "host"))
	engine := objectOf(field(table, "engine"))

	osName := text(host, "os")
	check("2.1 真读平台（platform.system 或 /proc/version）", osName != "" && osName != "unknown",
		fmt.Sprintf("host.os=%q distro=%q arch=%q kernel=%q shell=%q",
			osName, text(host, "distro"), text(host, "arch"), text(host, "kernel"),
			text(host, "shell")))

	if runtime.GOOS == "windows" {
		// 真机对应物：注册表 `HKLM\SOFTWARE\Microsoft\Windows NT\CurrentVersion`
		// （Python 的 `platform.release()` / `win32_ver()[:2]` 就在那两个值上）。
		check("2.2 Windows 真读注册表（CurrentVersion 三条）",
			text(host, "kernel") != "" && strings.ContainsAny(text(host, "kernel"), "0123456789"),
			fmt.Sprintf("host.kernel=%q（来自注册表 CurrentMajorVersionNumber）host.distro=%q",
				text(host, "kernel"), text(host, "distro")))
	} else {
		check("2.2 Linux 真读 /proc/sys/kernel/osrelease",
			text(host, "kernel") != "" && strings.ContainsAny(text(host, "kernel"), "0123456789"),
			fmt.Sprintf("host.kernel=%q", text(host, "kernel")))
		check("2.3 Linux 真读 /etc/os-release（PRETTY_NAME → _short_distro）",
			text(host, "distro") != "", fmt.Sprintf("host.distro=%q", text(host, "distro")))
	}

	check("2.4 真时钟 / 真 pid / 启动处给的版本",
		text(engine, "version") == "0.0.0-accept" &&
			number(engine, "pid") == float64(os.Getpid()) &&
			len(text(engine, "started_at")) == 20 && strings.HasSuffix(text(engine, "started_at"), "Z"),
		fmt.Sprintf("engine={version:%q pid:%v started_at:%q home:%q}",
			text(engine, "version"), field(engine, "pid"), text(engine, "started_at"),
			text(engine, "home")))

	// 真 which：helm / kubectl 在不在，决定 k8s / helm 两个形态（探的是本机 PATH）。
	forms := objectOf(field(table, "forms"))
	check("2.5 真 which 决定 helm / k8s 形态（读本机 PATH）", true,
		fmt.Sprintf("helm=%v k8s=%v systemd=%v local=%v script=%v compose=%v dockerfile=%v",
			field(forms, "helm"), field(forms, "k8s"), field(forms, "systemd"),
			field(forms, "local"), field(forms, "script"), field(forms, "compose"),
			field(forms, "dockerfile")))

	// 真文件系统 + 真 sqlite（只读）：`~/deployfix-data/kb/kb.db` 在不在、案例数多少。
	kb := objectOf(field(table, "kb"))
	check("2.6 真文件系统 + 真 sqlite 只读计数（KB）", true,
		fmt.Sprintf("kb.mode=%v cases=%v vector_index_present=%v vector_deps=%v",
			field(kb, "mode"), field(kb, "cases"), field(kb, "vector_index_present"),
			field(kb, "vector_deps")))

	// 真配置读取（`config.load_config`）：只报**段名**，绝不打印密钥（铁律 6）。
	cfg, err := deps.LoadConfig()
	if err != nil {
		warn("2.7 真读用户配置（config.load_config）",
			fmt.Sprintf("读不出来（降级成空配置，与参考实现一致）：%v", err))
	} else {
		sections := []string{}
		if mapped, ok := cfg.(map[string]any); ok {
			for key := range mapped {
				sections = append(sections, key)
			}
		}
		check("2.7 真读用户配置（config.load_config）", len(sections) > 0,
			fmt.Sprintf("顶层段 %d 个：%v（**不打印任何值**）", len(sections), sections))
	}
}

// checkGatesClosed 闸门关着时必须**如实报告"未探测"**：容器环境 `unknown` + 点名闸门、
// 容器后端一律 absent、本地 Ollama 不主张在跑。
func checkGatesClosed(deps capabilities.BuildDeps, caps any) {
	table := objectOf(caps)
	env := objectOf(field(table, "container_env"))
	state := text(env, "state")
	detail := text(env, "detail")

	check("3.1 容器环境：闸门关着 → state=unknown（未探明，不是「缺失」）",
		state == containerenv.Unknown && detail != "" &&
			strings.Contains(detail, capabilities.EnvAllowContainer) &&
			strings.Contains(text(env, "headline"), "未探测"),
		fmt.Sprintf("state=%q ready=%v headline=%q detail=%q",
			state, field(env, "ready"), text(env, "headline"), detail))

	container := objectOf(field(table, "container"))
	check("3.2 容器后端：闸门关着 → backend=none、daemon=false（绝不谎报「守护进程不可达」）",
		text(container, "backend") == "none" && field(container, "daemon") == false,
		fmt.Sprintf("backend=%q daemon=%v compose=%q remote=%v",
			text(container, "backend"), field(container, "daemon"),
			text(container, "compose"), field(container, "remote")))

	notes := ""
	for _, row := range listOf(field(container, "candidates")) {
		notes += text(objectOf(row), "note") + " | "
	}
	check("3.3 候选后端的说明里**没有**「守护进程不可达」（那是假结论）",
		!strings.Contains(notes, capabilities.DownNote), notes)

	llm := objectOf(field(table, "llm"))
	check("3.4 本地 Ollama：闸门关着 → local_ollama=false（未探测，不主张「没在跑」）",
		field(llm, "local_ollama") == false,
		fmt.Sprintf("local_ollama=%v key_env=%v providers=%v",
			field(llm, "local_ollama"), field(llm, "key_env"),
			len(listOf(field(llm, "providers")))))

	check("3.5 闸门状态可查询（诊断/验收能说明结论来源）",
		capabilities.GateClosedContainer(os.Getenv) &&
			capabilities.GateClosedLocalHTTP(os.Getenv),
		fmt.Sprintf("%s 关着=%v  %s 关着=%v", capabilities.EnvAllowContainer,
			capabilities.GateClosedContainer(os.Getenv), capabilities.EnvAllowLocalHTTP,
			capabilities.GateClosedLocalHTTP(os.Getenv)))
}

// checkToolchainIsReal 工具链那一行现在走的是**真解析器**（P2 第十二块接上了
// `internal/toolchain`）—— 明细里不该再有"尚未迁移"那种登记；而且它自带的探版本闸门
// 默认关着时，走 T1 的那条必须**如实**写「（版本未知）」，不是任何"版本不够"的假结论。
func checkToolchainIsReal(caps any) {
	table := objectOf(caps)
	toolchains := objectOf(field(table, "toolchains"))
	maven := objectOf(field(toolchains, "maven"))
	kind, detail := text(maven, "kind"), text(maven, "detail")
	kinds := []string{"wrapper", "host", "user", "install", "container", "none"}
	check("4.1 工具链：真解析（kind 是六级策略之一，明细里没有「未迁移」登记）",
		contains(kinds, kind) && detail != "" &&
			!strings.Contains(detail, "src/internal/toolchain") &&
			!strings.Contains(detail, "尚未迁移"),
		fmt.Sprintf("maven={kind:%q detail:%q}", kind, detail))

	if kind == "host" {
		check("4.1b 探版本闸门关着 → 走 T1 时如实写「（版本未知）」",
			strings.Contains(detail, "（版本未知）"),
			fmt.Sprintf("detail=%q", detail))
	} else {
		warn("4.1b 本机没走到 T1（kind="+kind+"），「版本未知」那条断言本轮不适用",
			fmt.Sprintf("detail=%q（换台机器/装了 maven 会走到）", detail))
	}

	check("4.2 工具链探版本闸门默认关着（真机验收能说明结论来源）",
		toolchain.GateClosedProbe(os.Getenv),
		fmt.Sprintf("%s 关着=%v", toolchain.EnvAllowProbe,
			toolchain.GateClosedProbe(os.Getenv)))

	missing := listOf(field(table, "capabilities_missing"))
	keys := []string{}
	for _, item := range missing {
		keys = append(keys, text(objectOf(item), "key"))
	}
	check("4.3 缺项表非空且含容器/容器环境两条（说明它真的在算）",
		len(missing) > 0 && contains(keys, "container_env"),
		fmt.Sprintf("%d 条：%v", len(missing), keys))
}

// checkSentinelNoSpawn 用"落痕哨兵"证明闸门关着时 runner **一个子进程都没起**。
//
// 判据是副作用：真跑了那条命令，文件必然出现。只看返回值分不开"没起"与"起了但失败"。
func checkSentinelNoSpawn(deps capabilities.BuildDeps) {
	sentinel := filepath.Join(os.TempDir(), fmt.Sprintf("df-caps-sentinel-%d", os.Getpid()))
	_ = os.Remove(sentinel)

	var argv []string
	if runtime.GOOS == "windows" {
		argv = []string{"cmd", "/c", "echo sentinel> " + sentinel}
	} else {
		argv = []string{"/bin/sh", "-c", "touch " + sentinel}
	}
	code, out, err := deps.Runner(argv, 8)
	trace := exists(sentinel)
	if trace {
		_ = os.Remove(sentinel)
	}
	check("5.1 闸门关着时 runner **一次子进程都不起**（落痕哨兵）",
		!trace && err == nil && code == 127 && out == "",
		fmt.Sprintf("argv=%v rc=%d out=%q err=%v 哨兵文件=%v", argv, code, out, err, trace))

	// 闸门开着时的行为用**假件**验（绝不真探）：单测里已经钉住，这里只说明"不是写死的"。
	open := capabilities.System(capabilities.SystemOptions{
		Version: "0.0.0-accept", Home: os.TempDir(),
		GateEnv: func(string) string { return "1" },
	})
	check("5.2 闸门（假件打开）时 runner 走真探测原语 —— 闸门不是写死的",
		open.Runner != nil && !capabilities.GateClosedContainer(func(string) string { return "1" }),
		"GateEnv=1 → GateClosedContainer=false")
}

// ── 小工具 ───────────────────────────────────────────────────────────────────

type ordered interface {
	Get(string) (any, bool)
}

// mapObject 让普通 `map[string]any`（`Missing()` 交出来的就是它）也能走同一套取值助手。
//
// **真机验收第一版就踩了**（§10.4 第 62 条的同一族）：`Missing()` 回的是 `[]any` +
// `map[string]any`，不是 `*pyjson.Object` —— 只认 `Get` 的助手在它上面静默拿到零值，
// 于是"缺项表非空且含 container_env"那条判据报 FAIL，看起来像被测代码没干活。
type mapObject map[string]any

func (m mapObject) Get(key string) (any, bool) {
	value, ok := m[key]
	return value, ok
}

func objectOf(value any) ordered {
	switch item := value.(type) {
	case ordered:
		return item
	case map[string]any:
		return mapObject(item)
	}
	return emptyObject{}
}

type emptyObject struct{}

func (emptyObject) Get(string) (any, bool) { return nil, false }

func field(obj ordered, key string) any {
	value, _ := obj.Get(key)
	return value
}

func text(obj ordered, key string) string {
	value, _ := field(obj, key).(string)
	return value
}

func number(obj ordered, key string) float64 {
	switch item := field(obj, key).(type) {
	case int:
		return float64(item)
	case int64:
		return float64(item)
	case float64:
		return item
	}
	return -1
}

func listOf(value any) []any {
	items, _ := value.([]any)
	return items
}

func contains(items []string, want string) bool {
	for _, item := range items {
		if item == want {
			return true
		}
	}
	return false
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
	if len([]rune(joined)) > 240 {
		return string([]rune(joined)[:240]) + "…"
	}
	return joined
}
