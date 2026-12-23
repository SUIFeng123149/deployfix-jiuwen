// 命令：46 —— P4 第六块（internal/winservice）的**真机验收**。
//
// 金标能冻住"判据"，但**冻不住装配**（闸门在不在生产原语上、平台原语接没接上、
// 真文件系统给不给同一批结果、token 检查在真 Windows 上到底查不查得到）——
// 那部分只能在真机上验。
//
// 必须在**仓库根**跑（下面的路径都是相对的：testdata/golden/winservice/…）。
// 两平台都要跑，缺一个不算验收：
//
//	bash /mnt/d/.new_project/_scratch/build_46.sh
//	powershell -NoProfile -File D:\.new_project\_scratch\accept_46.ps1
//
// 通过判据：最后一行 ACCEPT_RESULT=PASS 且退出码 0。
//
// 纪律（§10.4 第 55 条）：验收程序**默认只做「读」**。本程序唯一会"写机器"的两处
// （⑤.1 / ⑤.5）都**只碰 `os.MkdirTemp` 出来的临时目录**，而且 ⑤.1 走的是显式开着的
// 写盘闸门；**绝不真装服务、真写启动文件夹 / 开始菜单 / 桌面、真改注册表**。
// 提权路径只做"列出来"的那一半（D4）。
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/winservice"
)

var failures []string
var checks int

func check(name string, ok bool, detail string) {
	checks++
	if ok {
		fmt.Printf("PASS  %s\n", name)
		return
	}
	failures = append(failures, name)
	fmt.Printf("FAIL  %s —— %s\n", name, detail)
}

func warn(name string, detail string) {
	fmt.Printf("WARN  %s —— %s\n", name, detail)
}

func main() {
	root, err := os.Getwd()
	if err != nil {
		fmt.Println("FAIL  取工作目录:", err)
		os.Exit(1)
	}
	goldenDir := filepath.Join(root, "src", "testdata", "golden", "winservice")
	fmt.Printf("平台：%s/%s  金标：%s\n", runtime.GOOS, runtime.GOARCH, goldenDir)

	checkAssembly()
	checkGates()
	checkGolden(goldenDir)
	checkMasking(goldenDir)
	checkWinserviceOwn(goldenDir)

	fmt.Println()
	if len(failures) == 0 {
		fmt.Printf("PASS 项数：%d\n", checks)
		fmt.Println("ACCEPT_RESULT=PASS")
		return
	}
	fmt.Printf("ACCEPT_RESULT=FAIL（%d 项）\n", len(failures))
	os.Exit(1)
}

// loadObject 读 JSON（读不到就**当场 exit** —— 别让它伪装成"这一项通过"）。
func loadObject(path string) map[string]any {
	raw, err := os.ReadFile(path)
	if err != nil {
		fmt.Println("FAIL  读金标（请在仓库根跑：本程序认相对路径）:", err)
		os.Exit(1)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		fmt.Println("FAIL  解析金标:", err)
		os.Exit(1)
	}
	return out
}

func loadOrdered(path string) *pyjson.Object {
	raw, err := os.ReadFile(path)
	if err != nil {
		fmt.Println("FAIL  读金标:", err)
		os.Exit(1)
	}
	obj, err := pyjson.DecodeObject(raw)
	if err != nil {
		fmt.Println("FAIL  解析金标:", err)
		os.Exit(1)
	}
	return obj
}

// ── ① 生产装配 ──────────────────────────────────────────────────────────────
func checkAssembly() {
	defer func() {
		if recovered := recover(); recovered != nil {
			check("①.1 System() 不 panic", false, fmt.Sprint(recovered))
		}
	}()
	system := winservice.System(winservice.SystemOptions{GateEnv: func(string) string { return "" }})
	points := []struct {
		name  string
		value any
	}{
		{"Platform", system.Platform}, {"Which", system.Which}, {"Environ", system.Environ},
		{"Getcwd", system.Getcwd}, {"HomeDir", system.HomeDir}, {"FS", system.FS},
		{"Run", system.Run}, {"ServiceState", system.ServiceState},
		{"TokenElevation", system.TokenElevation}, {"GateEnv", system.GateEnv},
	}
	if len(points) != winservice.InjectionPointCount() {
		check("①.1 注入点个数与 InjectionPointCount() 对账", false,
			"列了 "+strconv.Itoa(len(points))+" 个、包自报 "+
				strconv.Itoa(winservice.InjectionPointCount()))
	} else {
		check("①.1 注入点个数与 InjectionPointCount() 对账", true, "")
	}
	missing := []string{}
	for _, point := range points {
		if point.value == nil {
			missing = append(missing, point.name)
		}
	}
	check("①.2 生产装配逐项非 nil（winservice.System）", len(missing) == 0,
		strings.Join(missing, "、"))

	// 逐项 drop → 必须点名 panic（值类型装箱进 any 之后不等于 nil ⇒ 直接改 Deps 再判）。
	drops := []struct {
		name string
		drop func(d *winservice.Deps)
	}{
		{"Platform", func(d *winservice.Deps) { d.Platform = nil }},
		{"Which", func(d *winservice.Deps) { d.Which = nil }},
		{"Environ", func(d *winservice.Deps) { d.Environ = nil }},
		{"Getcwd", func(d *winservice.Deps) { d.Getcwd = nil }},
		{"HomeDir", func(d *winservice.Deps) { d.HomeDir = nil }},
		{"FS", func(d *winservice.Deps) { d.FS = nil }},
		{"Run", func(d *winservice.Deps) { d.Run = nil }},
		{"ServiceState", func(d *winservice.Deps) { d.ServiceState = nil }},
		{"TokenElevation", func(d *winservice.Deps) { d.TokenElevation = nil }},
		{"GateEnv", func(d *winservice.Deps) { d.GateEnv = nil }},
	}
	bad := []string{}
	for _, drop := range drops {
		func() {
			broken := system
			drop.drop(&broken)
			defer func() {
				recovered := recover()
				message := fmt.Sprint(recovered)
				if recovered == nil || !strings.Contains(message, drop.name) {
					bad = append(bad, drop.name)
				}
			}()
			broken.Require()
		}()
	}
	check("①.3 逐项 drop → Require() 点名 panic", len(bad) == 0, strings.Join(bad, "、"))
}

// ── ② 闸门 ──────────────────────────────────────────────────────────────────
func checkGates() {
	existing := []string{
		"DEPLOYFIX_AGENT_ALLOW_WRITE", "DEPLOYFIX_DEPS_ALLOW_WRITE",
		"DEPLOYFIX_ENGINE_ALLOW_WRITE", "DEPLOYFIX_INSTALL_ALLOW_WRITE",
		"DEPLOYFIX_LINUX_PACKAGE_ALLOW_WRITE", "DEPLOYFIX_PACKAGING_ALLOW_WRITE",
		"DEPLOYFIX_RELEASE_ALLOW_WRITE", "DEPLOYFIX_SELFCHECK_ALLOW_WRITE",
	}
	ok := winservice.EnvAllowWrite == "DEPLOYFIX_WINSERVICE_ALLOW_WRITE" &&
		winservice.EnvAllowSubprocess == "DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS"
	for _, gate := range existing {
		if winservice.EnvAllowWrite == gate {
			ok = false
		}
	}
	check("②.1 闸门命名属于家族 + 与既有每一道都不同名（子进程那道刻意同名）", ok,
		winservice.EnvAllowWrite+" / "+winservice.EnvAllowSubprocess)

	// 关着时零落点 + 文案是"未执行"（点名环境变量）。
	deps := winservice.System(winservice.SystemOptions{GateEnv: func(string) string { return "" }})
	files := pyjson.NewObject()
	files.Set(filepath.Join(os.TempDir(), "d46-never.cmd"), "@echo off\r\n")
	plan := winservice.ServicePlan{Name: "web", Mechanism: winservice.MechanismStartup,
		Reason: "验收", Files: files}
	winservice.ResetSentinels()
	result := winservice.ApplyPlan(deps, plan, nil, nil, false)
	message := ""
	if len(result.Failed) == 1 {
		message = result.Failed[0].Output
	}
	check("②.2 写盘闸门关着 ⇒ 零落痕 + 文案点名环境变量且说「未执行」",
		winservice.WriteCalls() == 0 && strings.Contains(message, winservice.EnvAllowWrite) &&
			strings.Contains(message, "未执行"),
		"WriteCalls="+strconv.FormatInt(winservice.WriteCalls(), 10)+" msg="+message)

	steps := winservice.ServicePlan{Name: "web", Mechanism: winservice.MechanismSystemdUser,
		Reason: "验收", Steps: [][]string{{"systemctl", "--user", "daemon-reload"}}}
	winservice.ResetSentinels()
	_ = winservice.ApplyPlan(deps, steps, nil, nil, false)
	check("②.3 子进程闸门关着 ⇒ 零落痕（一个进程都不起）", winservice.ExternalCalls() == 0,
		"ExternalCalls="+strconv.FormatInt(winservice.ExternalCalls(), 10))
}

// ── ③ 金标在真机上的那一份（真生产装配 + 用例给定的输入）──────────────────────
//
// 本项的边界写清楚：**`Deps` 上的 `Platform` / `FS` / `Run` / `ServiceState` 都是
// `winservice.System()` 的真原语**；只有"输入类"的那几格（`Environ` / `Which` /
// `HomeDir` / `Getcwd` / `TokenElevation`）按用例声明注入 —— 那是契约里写明的"取值原语是输入"。
// `calls` 那一半（假件记了什么）由单测 `TestGoldenWinservice` 逐条对，不在这里重复。
func checkGolden(goldenDir string) {
	expected := loadOrdered(filepath.Join(goldenDir, "expected.json"))
	bucket := sessionObj(expected, "cases")
	if bucket == nil {
		check("③.1 expected.json 里有 cases", false, "")
		return
	}
	// 与机器无关的判据 + 计划形状（`which`/`token` 按用例给，避免跟着这台机器变）。
	ids := []string{
		"constants_table",
		"name_helpers_plain", "name_helpers_slashes_stripped", "name_helpers_empty",
		"name_helpers_unit_prefix_removed", "name_helpers_dotted",
		"texts_plain", "texts_with_workdir", "texts_with_description",
		"texts_empty_name_and_command",
		"join_sc_create", "join_already_quoted", "join_single_part",
		"split_first_plain", "split_first_double_quoted", "split_first_single_quoted",
		"split_first_unmatched_quote", "split_first_empty", "split_first_only_spaces",
		"split_first_backslash_is_literal",
		"choose_prefer_scm", "choose_prefer_nssm", "choose_prefer_startup",
		"choose_prefer_scheduled", "choose_prefer_systemd_user", "choose_prefer_xdg",
		"choose_prefer_unknown", "choose_windows_elevated", "choose_windows_unknown_elevated",
		"choose_posix", "choose_posix_sys_platform_only",
		"plan_install_scm_elevated", "plan_install_scm_prefer_with_description",
		"plan_install_scheduled_prefer", "plan_install_nssm_prefer",
		"plan_install_nssm_prefer_workdir", "plan_install_nssm_quoted_command",
		"plan_install_systemd_user_prefer", "plan_install_systemd_user_workdir",
		"plan_install_xdg_prefer", "plan_install_posix_default", "plan_install_unknown_prefer",
		"plan_install_empty_name", "plan_install_empty_command", "plan_install_name_stripped",
		"plan_uninstall_windows", "plan_uninstall_windows_mechanism", "plan_uninstall_posix",
		"plan_uninstall_empty_name",
	}
	bad := []string{}
	for _, id := range ids {
		want := sessionObj(sessionObj(bucket, id), "result")
		got := replayOnRealMachine(goldenDir, id)
		if got == nil || want == nil {
			bad = append(bad, id+"（金标里没有这条 / 复算失败）")
			continue
		}
		if pyjson.CanonicalString(got) != pyjson.CanonicalString(want) {
			bad = append(bad, id+"（真机复算 ≠ 已提交金标）")
			if len(bad) <= 2 {
				fmt.Printf("      %s\n        金标: %s\n        真机: %s\n", id,
					pyjson.CanonicalString(want), pyjson.CanonicalString(got))
			}
		}
	}
	check("③.1 与机器无关的判据 + 计划形状在真机上逐条对平（"+strconv.Itoa(len(ids))+" 条）",
		len(bad) == 0, strings.Join(bad, "；"))
	warn("③.2 假件 `calls`（读了哪些机器）不在本项复算", "那一半由 TestGoldenWinservice 逐条对"+
		"（本项只保证「真生产装配 + 用例给定的输入」下结论一致）")
}

// replayOnRealMachine 用**真生产装配**重算一条用例的 `result`。
func replayOnRealMachine(goldenDir string, id string) *pyjson.Object {
	cases := loadOrdered(filepath.Join(goldenDir, "cases.json"))
	entry := findCase(cases, id)
	if entry == nil {
		return nil
	}
	env := map[string]string{}
	if obj := sessionObj(entry, "environ"); obj != nil {
		for _, field := range obj.Fields() {
			env[field.Key] = replaceHome(sessionString(field.Value))
		}
	}
	system := winservice.System(winservice.SystemOptions{
		Environ: func(key string) string { return env[key] },
		GateEnv: func(string) string { return "" },
	})
	// `sys_platform` 也是**用例声明出来的输入**（假 `sys.platform`）：不注入它，
	// 这条"平台只由 sys.platform 决定"的用例在这台机器上会跟着真 GOOS 走 ——
	// Windows 原生那一趟正是靠这条抓住的（真机验收的价值）。
	sysPlatform := sessionString(sessionValue(entry, "sys_platform"))
	if sysPlatform == "" {
		sysPlatform = "linux"
	}
	system.Platform = func() string { return sysPlatform }
	if obj := sessionObj(entry, "which"); obj != nil {
		table := map[string]string{}
		for _, field := range obj.Fields() {
			table[field.Key] = sessionString(field.Value)
		}
		system.Which = func(name string) string { return table[name] }
	} else {
		system.Which = func(string) string { return "" }
	}
	home := sessionString(sessionValue(entry, "path_home"))
	if home == "" {
		home = "/home/tester"
	}
	system.HomeDir = func() string { return replaceHome(home) }
	cwd := sessionString(sessionValue(entry, "cwd"))
	if cwd == "" {
		cwd = "/work"
	}
	system.Getcwd = func() string { return cwd }
	token := sessionObj(entry, "token")
	system.TokenElevation = func() (bool, bool) {
		if token == nil {
			return false, true
		}
		known := !sessionBool(token, "open_fails") && !sessionBool(token, "info_fails")
		return sessionBool(token, "elevated"), known
	}

	platform := sessionString(sessionValue(entry, "platform"))
	prefer := sessionString(sessionValue(entry, "prefer"))
	elevated := func() *bool {
		if !hasKey(entry, "elevated") {
			return nil
		}
		value := sessionBool(entry, "elevated")
		return &value
	}()
	name := sessionString(sessionValue(entry, "name"))
	command := sessionString(sessionValue(entry, "command"))
	workdir := sessionString(sessionValue(entry, "workdir"))
	description := sessionString(sessionValue(entry, "description"))

	switch sessionString(sessionValue(entry, "fn")) {
	case "constants":
		// `_c_constants` 直接回那张常量表（外面才是 `{result, calls}` 的壳）。
		return winservice.Constants()
	case "name_helpers":
		return pyjson.NewObjectFrom(
			pyjson.F("task", winservice.TaskName(name)),
			pyjson.F("unit", winservice.UnitName(name)))
	case "texts":
		return pyjson.NewObjectFrom(
			pyjson.F("script", winservice.StartupEntryScript(name, command, workdir)),
			pyjson.F("desktop", winservice.DesktopEntry(name, command, workdir, description)),
			pyjson.F("unit", winservice.SystemdUserUnit(name, command, workdir, description)))
	case "join":
		argv := []string{}
		for _, item := range arrOf(sessionValue(entry, "argv")) {
			argv = append(argv, sessionString(item))
		}
		return pyjson.NewObjectFrom(pyjson.F("result", winservice.Join(argv)))
	case "split_first":
		return pyjson.NewObjectFrom(pyjson.F("result",
			toAnyList(winservice.SplitFirst(command))))
	case "choose_mechanism":
		mechanism, reason := winservice.ChooseMechanism(system, platform, elevated, prefer)
		return pyjson.NewObjectFrom(
			pyjson.F("mechanism", mechanism), pyjson.F("reason", reason))
	case "plan_install":
		plan := winservice.PlanInstall(system, name, command, winservice.PlanInstallOptions{
			Workdir: workdir, PlatformName: platform, Elevated: elevated,
			Prefer: prefer, Description: description,
		})
		return planResult(plan)
	case "plan_uninstall":
		plan := winservice.PlanUninstall(system, name, winservice.PlanUninstallOptions{
			PlatformName: platform,
			Mechanism:    sessionString(sessionValue(entry, "mechanism")),
		})
		return planResult(plan)
	}
	return nil
}

func planResult(plan winservice.ServicePlan) *pyjson.Object {
	return pyjson.NewObjectFrom(
		pyjson.F("plan", plan.ToDict()),
		pyjson.F("display", plan.Display()),
		pyjson.F("ok", plan.OK()),
		pyjson.F("requires_elevation", plan.RequiresElevation()))
}

// ── ④ 掩码自查 ──────────────────────────────────────────────────────────────
func checkMasking(goldenDir string) {
	raw, err := os.ReadFile(filepath.Join(goldenDir, "expected.json"))
	if err != nil {
		check("④.1 读 expected.json", false, err.Error())
		return
	}
	text := string(raw)
	secrets := []string{}
	if home, err := os.UserHomeDir(); err == nil {
		secrets = append(secrets, home)
	}
	if user := os.Getenv("USERNAME") + os.Getenv("USER"); user != "" {
		secrets = append(secrets, user)
	}
	if host, err := os.Hostname(); err == nil {
		secrets = append(secrets, host)
	}
	leaked := []string{}
	for _, secret := range secrets {
		if len(secret) >= 4 && strings.Contains(text, secret) {
			leaked = append(leaked, "<敏感值 "+strconv.Itoa(len(secret))+" 字符>")
		}
	}
	check("④.1 已提交金标里没有这台机器的 home/用户名/主机名", len(leaked) == 0,
		strings.Join(leaked, "、"))
	check("④.2 掩码真的生效过（金标里出现过 <HOME>）", strings.Contains(text, "<HOME>"), "")
}

// ── ⑤ 本轮自己的验收项 ──────────────────────────────────────────────────────
func checkWinserviceOwn(goldenDir string) {
	open := func(string) string { return "1" }

	// ⑤.1 真写盘：**只碰临时目录**（闸门显式开着），写完逐字节读回，再删掉。
	dir, err := os.MkdirTemp("", "deployfix46-")
	if err != nil {
		check("⑤.1 真写盘（临时目录，闸门开着）", false, err.Error())
	} else {
		defer func() { _ = os.RemoveAll(dir) }()
		target := filepath.Join(dir, "Startup", "deployfix-web.cmd")
		content := "@echo off\r\necho 46 真机验收\r\n"
		files := pyjson.NewObject()
		files.Set(target, content)
		plan := winservice.ServicePlan{Name: "web", Mechanism: winservice.MechanismStartup,
			Reason: "验收", Files: files}
		deps := winservice.System(winservice.SystemOptions{GateEnv: open})
		winservice.ResetSentinels()
		result := winservice.ApplyPlan(deps, plan, nil, nil, false)
		readBack, readErr := os.ReadFile(target)
		ok := len(result.Failed) == 0 && winservice.WriteCalls() == 2 &&
			readErr == nil && string(readBack) == content
		detail := fmt.Sprintf("failed=%v WriteCalls=%d readErr=%v",
			result.Failed, winservice.WriteCalls(), readErr)
		check("⑤.1 真写盘（临时目录，闸门开着）+ 逐字节读回", ok, detail)
	}

	// ⑤.2 token 检查（**本轮订正的那一处登记**）。
	system := winservice.System(winservice.SystemOptions{GateEnv: open})
	if winservice.IsWindows(system, "") {
		value, known := winservice.IsElevated(system)
		check("⑤.2 Windows 上 token 三态真的查得到（TokenElevation 可用）", known,
			fmt.Sprintf("known=%v value=%v", known, value))
		fmt.Printf("        （本进程管理员 = %v —— 三态之一，不是猜的）\n", value)
	} else {
		value, known := winservice.IsElevated(system)
		check("⑤.2 非 Windows 上如实回「不知道」（连 token 原语都不碰）", !known && !value,
			fmt.Sprintf("known=%v value=%v", known, value))
	}

	// ⑤.3 子进程原语**没有 error 通道**：起不来的命令折成 (≠0, 文本)，不 panic、不静默成功。
	code, output := system.Run([]string{"deployfix-46-no-such-command"}, 15)
	check("⑤.3 起不来的命令 → 非 0 退出码 + 非空文本（allowed_differences 的断言点）",
		code != 0 && strings.TrimSpace(output) != "",
		fmt.Sprintf("code=%d out=%q", code, output))

	// ⑤.4 D4 行为面：**真计划**（SCM）走 ApplyPlan —— 提权步骤只进 blocked。
	yes := true
	plan := winservice.PlanInstall(system, "DeployFix46", "cmd /c run.cmd",
		winservice.PlanInstallOptions{PlatformName: "win32", Elevated: &yes})
	runnerCalled := 0
	runner := func(argv []string) (int, string) {
		runnerCalled++
		return 0, ""
	}
	result := winservice.ApplyPlan(system, plan, runner, nil, false)
	manual := strings.Join(result.Notes, "\n")
	check("⑤.4 D4：提权步骤只进 blocked（runner 一次都没被叫到）+ manual 可复制",
		plan.Mechanism == winservice.MechanismSCM && len(plan.ElevatedSteps) == 3 &&
			runnerCalled == 0 && len(result.Ran) == 0 && len(result.Blocked) == 3 &&
			plan.Manual != "" && strings.Contains(manual, plan.Manual),
		fmt.Sprintf("mechanism=%s elevated=%d runnerCalls=%d ran=%d blocked=%d",
			plan.Mechanism, len(plan.ElevatedSteps), runnerCalled, len(result.Ran),
			len(result.Blocked)))

	// ⑤.5 闸门关着 ⇒ 一个字节都不落盘（同一份计划，换成关着的闸门）。
	dir2, err := os.MkdirTemp("", "deployfix46b-")
	if err != nil {
		check("⑤.5 闸门关着时零落盘", false, err.Error())
		return
	}
	defer func() { _ = os.RemoveAll(dir2) }()
	target2 := filepath.Join(dir2, "Startup", "deployfix-web.cmd")
	files2 := pyjson.NewObject()
	files2.Set(target2, "@echo off\r\n")
	closedDeps := winservice.System(winservice.SystemOptions{GateEnv: func(string) string { return "" }})
	winservice.ResetSentinels()
	closedResult := winservice.ApplyPlan(closedDeps, winservice.ServicePlan{
		Name: "web", Mechanism: winservice.MechanismStartup, Reason: "验收", Files: files2},
		nil, nil, false)
	_, statErr := os.Stat(target2)
	check("⑤.5 闸门关着 ⇒ 零落盘 + 零落痕 + 文案说「未执行」",
		statErr != nil && winservice.WriteCalls() == 0 && len(closedResult.Failed) == 1 &&
			strings.Contains(closedResult.Failed[0].Output, "未执行"),
		fmt.Sprintf("statErr=%v WriteCalls=%d", statErr, winservice.WriteCalls()))

	// ⑤.6 如实登记的差异（不是失败）。
	if runtime.GOOS == "windows" {
		warn("⑤.6 路径口径 posix", "Go 侧把落点归一成 `C:/…`（Python 在 Windows 上给 `C:\\…`）"+
			"—— 已登记的有意差异（§13.6 ⑤ / §13.16 ⑥ 第 3 条同一口径）")
	}
	_ = goldenDir
}

// ── pyjson 取值助手（nil 安全）───────────────────────────────────────────────
func sessionObj(obj *pyjson.Object, key string) *pyjson.Object {
	if obj == nil {
		return nil
	}
	value, _ := obj.Get(key)
	inner, _ := value.(*pyjson.Object)
	return inner
}

func sessionValue(obj *pyjson.Object, key string) any {
	if obj == nil {
		return nil
	}
	value, _ := obj.Get(key)
	return value
}

func sessionString(value any) string {
	text, _ := value.(string)
	return text
}

func sessionBool(obj *pyjson.Object, key string) bool {
	value, _ := obj.Get(key)
	flag, _ := value.(bool)
	return flag
}

func hasKey(obj *pyjson.Object, key string) bool {
	if obj == nil {
		return false
	}
	_, ok := obj.Get(key)
	return ok
}

func arrOf(value any) []any {
	items, _ := value.([]any)
	return items
}

func toAnyList(items []string) []any {
	out := make([]any, 0, len(items))
	for _, item := range items {
		out = append(out, item)
	}
	return out
}

func findCase(cases *pyjson.Object, id string) *pyjson.Object {
	if cases == nil {
		return nil
	}
	value, _ := cases.Get("cases")
	items, _ := value.([]any)
	for _, item := range items {
		entry, _ := item.(*pyjson.Object)
		if entry != nil && sessionString(sessionValue(entry, "id")) == id {
			return entry
		}
	}
	return nil
}

// replaceHome 把用例占位符换成掩码后的形态（与单测同一口径：两侧比的是**掩码之后**的文本）。
func replaceHome(text string) string {
	return strings.NewReplacer("<LIVE_HOME>", "<HOME>", "<REAL_HOME>", "<HOME>").Replace(text)
}
