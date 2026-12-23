// 命令：49 —— P4 第七块（`win_setup.py` 的**入口面**：`main` + `attach_parent_console`）
// 的**真机验收**。
//
// 金标能冻住"判据"，但**冻不住装配**（生产 `System()` 接没接上、闸门在不在真原语上、
// 真文件系统给不给同一批结果、真机上那两条平台短路怎么走）—— 那部分只能在真机上验。
//
// 必须在**仓库根**跑（下面的相对路径 `src/deployfix/win_setup.py` 与
// `internal/install/win/setup_main.go` 都是相对的：本程序按 cwd 解析源码）。
// 两平台都要跑，缺一个不算验收：
//
//	bash /mnt/d/.new_project/_scratch/round_p4_7/build_49.sh
//	powershell -NoProfile -ExecutionPolicy Bypass -File D:\.new_project\_scratch\round_p4_7\accept_49.ps1
//
// 通过判据：最后一行 ACCEPT_RESULT=PASS 且退出码 0。
//
// 纪律（§10.4 第 55 条）：**默认只做「读」**。本程序唯一会写的地方是
// `os.MkdirTemp` 出来的临时目录（③ 的 `--root` / `--json` 目标）；而生产闸门
// （`DEPLOYFIX_INSTALL_ALLOW_WRITE` / `…WININSTALL_ALLOW_REGISTRY` / `…INTAKE_ALLOW_SUBPROCESS`）
// **一律关着** —— 验收判的就是"闸门关着时一个原语都不碰"（落痕哨兵 + 盘上零落痕）。
// **绝不真装 / 真卸载 / 真写注册表 / 真动主安装**。
package main

import (
	"archive/zip"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"

	"deployfix/src/internal/install"
	"deployfix/src/internal/install/win"
	"deployfix/src/internal/pyjson"
)

var failures []string
var checks int
var skips int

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

// skip 是**响亮**的平台/形态跳过（不是静默通过）：逐条写明"为什么这一条在本平台没有意义"。
func skip(name string, reason string) {
	skips++
	fmt.Printf("SKIP  %s —— %s\n", name, reason)
}

func main() {
	cwd, err := os.Getwd()
	if err != nil {
		fmt.Println("FAIL  取工作目录:", err)
		os.Exit(1)
	}
	fmt.Printf("平台：%s/%s  cwd：%s\n", runtime.GOOS, runtime.GOARCH, cwd)

	system := win.System(win.SystemOptions{GateEnv: func(string) string { return "" }})

	checkAssembly(system)
	checkPayloadRecognition(system)
	checkEntryRealRun(system)
	checkPlatformFace(system)
	checkRegistryTables()
	checkSourceStructure(cwd)

	fmt.Println()
	if len(failures) == 0 {
		fmt.Printf("PASS 项数：%d（另有 SKIP %d 条，逐条写明理由）\n", checks, skips)
		fmt.Println("ACCEPT_RESULT=PASS")
		return
	}
	fmt.Printf("ACCEPT_RESULT=FAIL（%d 项不通过）\n", len(failures))
	os.Exit(1)
}

// ── ① 生产装配 ──────────────────────────────────────────────────────────────
func checkAssembly(system win.Deps) {
	points := []struct {
		name  string
		value any
	}{
		{"FS", system.FS}, {"ZIP", system.ZIP}, {"Run", system.Run},
		{"SetRegistryValues", system.SetRegistryValues},
		{"DeleteRegistryKey", system.DeleteRegistryKey},
		{"WinregAvailable", system.WinregAvailable}, {"Which", system.Which},
		{"Environ", system.Environ}, {"OSName", system.OSName}, {"HomeDir", system.HomeDir},
		{"EmbeddedBase", system.EmbeddedBase}, {"Mkdtemp", system.Mkdtemp},
		{"ExtractZip", system.ExtractZip}, {"ClientInstall", system.ClientInstall},
		{"ClientStatus", system.ClientStatus}, {"ClientUninstall", system.ClientUninstall},
		{"ClientDefaultRoot", system.ClientDefaultRoot}, {"FindArtifacts", system.FindArtifacts},
		{"DockerPlan", system.DockerPlan}, {"DockerDetect", system.DockerDetect},
		{"DockerInstall", system.DockerInstall}, {"ErrorType", system.ErrorType},
		{"GateEnv", system.GateEnv}, {"PerformInstall", system.PerformInstall},
		{"StdinIsTTY", system.StdinIsTTY}, {"StdoutPresent", system.StdoutPresent},
		{"AttachConsole", system.AttachConsole}, {"GUIAvailable", system.GUIAvailable},
		{"RunGUI", system.RunGUI},
	}
	check("①.1 注入点个数与 InjectionPointCount() 对账（29）",
		len(points) == win.InjectionPointCount(),
		"列了 "+strconv.Itoa(len(points))+" 个、包自报 "+strconv.Itoa(win.InjectionPointCount()))
	missing := []string{}
	for _, point := range points {
		if point.value == nil {
			missing = append(missing, point.name)
		}
	}
	check("①.2 生产装配逐项非 nil（win.System）", len(missing) == 0, strings.Join(missing, "、"))

	// `GUIAvailable` / `RunGUI`（tkinter 那一半）**没迁** ⇒ 必须**响亮**。
	available, guiErr := system.GUIAvailable()
	check("①.3 GUIAvailable 响亮回未迁移（不是「本机没有界面」）",
		guiErr != nil && win.IsNotMigrated(guiErr) && !available, fmt.Sprint(guiErr))
	_, runGUIErr := system.RunGUI("/x/payload.zip", win.GUIRunOptions{})
	check("①.4 RunGUI 响亮回未迁移", runGUIErr != nil && win.IsNotMigrated(runGUIErr),
		fmt.Sprint(runGUIErr))

	// 入口**不新增闸门**：还是那三道（新增的只有注册表那道）。
	check("①.5 入口没新增闸门（GateNames=3 / NewGateNames=1）",
		len(win.GateNames()) == 3 && len(win.NewGateNames()) == 1 &&
			win.NewGateNames()[0] == win.EnvAllowRegistry,
		fmt.Sprint(win.GateNames()))

	// `EmbeddedBase` 的**生产语义**：产物自己所在的目录（Go 版没有 `_MEIPASS`）。
	exe, err := os.Executable()
	if err != nil {
		check("①.6 EmbeddedBase = 可执行文件所在目录", false, err.Error())
		return
	}
	check("①.6 EmbeddedBase = 可执行文件所在目录",
		filepath.ToSlash(system.EmbeddedBase()) == filepath.ToSlash(filepath.Dir(exe)),
		system.EmbeddedBase()+" vs "+filepath.Dir(exe))

	// `StdinIsTTY` 如实回答：本进程的 stdin 由启动方式决定，**不许抛、不许猜**。
	_ = system.StdinIsTTY()
	check("①.7 StdinIsTTY 如实回答（不抛）", true, "")
}

// ── ② 真文件真 IO：内嵌产物的两条判据 ───────────────────────────────────────
func checkPayloadRecognition(system win.Deps) {
	dir, err := os.MkdirTemp("", "df-accept49-embed-")
	if err != nil {
		check("②.0 造临时内嵌目录", false, err.Error())
		return
	}
	defer func() { _ = os.RemoveAll(dir) }()
	deps := system
	deps.EmbeddedBase = func() string { return filepath.ToSlash(dir) }

	// 标准名 + 里面真有 `DeployFix.exe`。
	standard := filepath.Join(dir, "deployfix-client-0.56.55.zip")
	if err := writePayloadZip(standard, true); err != nil {
		check("②.0 造真 zip", false, err.Error())
		return
	}
	found, ok := win.PayloadZip(deps)
	check("②.1 标准名优先（`deployfix-client-*.zip`）",
		ok && filepath.ToSlash(found) == filepath.ToSlash(standard), found)

	// v0.37.0 那个坑：老名字 + PyInstaller 自己的 `base_library.zip` 排在前面。
	// 按 `*.zip` 排序 `base_library.zip` 在前 ⇒ 靠的是**第二条判据**（里面真有 DeployFix.exe）。
	_ = os.Remove(standard)
	if err := writePayloadZip(filepath.Join(dir, "base_library.zip"), false); err != nil {
		check("②.0 造诱饵 zip", false, err.Error())
		return
	}
	legacy := filepath.Join(dir, "deployfix-client.zip")
	if err := writePayloadZip(legacy, true); err != nil {
		check("②.0 造老名字 zip", false, err.Error())
		return
	}
	found, ok = win.PayloadZip(deps)
	check("②.2 老名字 + `base_library.zip` 诱饵 ⇒ 仍认出我们的（v0.37.0 那个坑）",
		ok && filepath.ToSlash(found) == filepath.ToSlash(legacy), found)

	// 只有诱饵 ⇒ **如实回"没有"**（调用方据此回 2，别拿标准库归档去装）。
	_ = os.Remove(legacy)
	_, ok = win.PayloadZip(deps)
	check("②.3 只有 `base_library.zip` ⇒ 如实回「没有内嵌产物」", !ok, "居然认出来了")

	// 真读盘的东西没留下（临时目录由 defer 删）。
	check("②.4 内嵌产物认法全程只读（零落痕哨兵）",
		win.WriteCalls() == 0 && win.RegistryCalls() == 0, "有原语被碰过")
}

// writePayloadZip 造一个**真 zip**：`withPayload=true` 时里面有一份 `DeployFix.exe`。
func writePayloadZip(path string, withPayload bool) error {
	handle, err := os.Create(path)
	if err != nil {
		return err
	}
	writer := zip.NewWriter(handle)
	names := []string{"base_library.zip"}
	if withPayload {
		names = append(names, "app/DeployFix/DeployFix.exe")
	}
	for _, name := range names {
		entry, createErr := writer.Create(name)
		if createErr != nil {
			_ = handle.Close()
			return createErr
		}
		if _, writeErr := entry.Write([]byte("placeholder")); writeErr != nil {
			_ = handle.Close()
			return writeErr
		}
	}
	if err := writer.Close(); err != nil {
		_ = handle.Close()
		return err
	}
	return handle.Close()
}

// ── ③ 入口真跑（生产 deps + 闸门默认关着）───────────────────────────────────
func checkEntryRealRun(system win.Deps) {
	work, err := os.MkdirTemp("", "df-accept49-entry-")
	if err != nil {
		check("③.0 造临时安装根", false, err.Error())
		return
	}
	defer func() { _ = os.RemoveAll(work) }()
	embed := filepath.Join(work, "embed")
	root := filepath.Join(work, "root")
	if err := os.MkdirAll(embed, 0o755); err != nil {
		check("③.0 造内嵌目录", false, err.Error())
		return
	}
	if err := writePayloadZip(filepath.Join(embed, "deployfix-client-0.56.55.zip"), true); err != nil {
		check("③.0 造真内嵌产物", false, err.Error())
		return
	}
	deps := system
	deps.EmbeddedBase = func() string { return filepath.ToSlash(embed) }

	// ③.1 预演：**一个字节都不落**（写闸门关着 + 分支本身不写）。
	win.ResetSentinels()
	said := []string{}
	code, runErr := win.Run(deps, []string{"--silent", "--dry-run", "--with-docker",
		"--root", root}, win.EntryOptions{Say: func(text string) { said = append(said, text) }})
	check("③.1 预演 `--dry-run --with-docker` ⇒ 退出码 0", code == 0 && runErr == nil,
		fmt.Sprintf("code=%d err=%v", code, runErr))
	// ⚠ 这里比的是**原样**（`root` 是 argv 里那一串）—— 参考实现打的就是 `plan_root` 原串，
	// 不归一成 posix。**Windows 上第一次跑抓到过**：原先写成 `filepath.ToSlash(root)`，
	// 于是 `C:\…` 与 `C:/…` 对不上 ⇒ 这一条在 Linux 绿、在 Windows 红
	// （这就是"两平台都要跑"的价值）。
	check("③.1 预演打的是**六行**（标题 + 安装根 / 快捷方式 / Docker / ARP / 数据目录）",
		len(said) == 6 && strings.Contains(said[1], root),
		strings.Join(said, " | "))
	check("③.1 预演零落痕（写盘 / 注册表 / 子进程哨兵全 0 + 目录不存在）",
		win.WriteCalls() == 0 && win.RegistryCalls() == 0 && win.ExternalCalls() == 0 &&
			!exists(root), fmt.Sprintf("write=%d registry=%d external=%d",
			win.WriteCalls(), win.RegistryCalls(), win.ExternalCalls()))

	// ③.2 没给 docker 开关 ⇒ 参考实现**实地探一次**；`docker_setup` **已迁**（第十批 A 轨），
	// 所以探到的是**真实现**那条路：闸门（子进程/出网）关着 ⇒ 响亮回「未执行」。
	// **第十批 A 轨订正**：原断言写的是"没迁 ⇒ 响亮回未迁移"，迁完后 `IsNotMigrated` 恒假 ⇒ 必红；
	// 判据换成"闸门关着 ⇒ 响亮回闸门错误"（文案也改成"未执行"，与真实现的措辞一致）。
	win.ResetSentinels()
	code, runErr = win.Run(deps, []string{"--silent", "--dry-run"}, win.EntryOptions{})
	check("③.2 预演探 Docker：闸门关着 ⇒ 响亮回「未执行」（绝不写「不用管」）",
		runErr != nil && win.IsGateClosed(runErr) && code != 0,
		fmt.Sprintf("code=%d err=%v", code, runErr))

	// ③.3 **界面那一份**：`界面诊断：` 打的是 `pyFmt` —— dict 形态回 `<dict>`（有意差异）。
	//     **只在这一条**注入三处（`StdinIsTTY`：免得在真终端上被向导拦住；`DockerPlan`：
	//     实参求值在起界面之前，没迁就响亮；`RunGUI`：界面本身就是未迁的那一半）。
	guiDeps := deps
	guiDeps.StdinIsTTY = func() bool { return false }
	guiDeps.DockerPlan = func() (*pyjson.Object, error) {
		return pyjson.NewObjectFrom(pyjson.F("kind", "ready"), pyjson.F("message", "已就绪"),
			pyjson.F("blocked", false)), nil
	}
	guiDeps.RunGUI = func(string, win.GUIRunOptions) (*pyjson.Object, error) {
		return pyjson.NewObjectFrom(pyjson.F("ok", true), pyjson.F("action", "install"),
			pyjson.F("gui", pyjson.NewObjectFrom(pyjson.F("dpi", 96)))), nil
	}
	said = nil
	code, runErr = win.Run(guiDeps, []string{"--gui", "--root", root, "--json",
		filepath.Join(work, "diag.json")}, win.EntryOptions{Say: func(text string) {
		said = append(said, text)
	}})
	check("③.3 界面成功 ⇒ 退出码 0", code == 0 && runErr == nil,
		fmt.Sprintf("code=%d err=%v", code, runErr))
	check("③.3 `界面诊断：` 对 dict 回 `<dict>`（Go 不自造 Python 的 dict repr）",
		len(said) > 0 && said[len(said)-1] == "界面诊断：<dict>", strings.Join(said, " | "))

	// ③.4 安装（真内嵌产物）：闸门关着 ⇒ **响亮**，且临时根零落痕。
	win.ResetSentinels()
	said = nil
	code, runErr = win.Run(deps, []string{"--silent", "--root", root},
		win.EntryOptions{Say: func(text string) { said = append(said, text) }})
	check("③.4 安装：闸门关着 ⇒ 响亮回错 / 非 0 退出码（绝不假装装好了）",
		runErr != nil || code != 0, fmt.Sprintf("code=%d err=%v", code, runErr))
	check("③.4 安装那一行**先**打出来（「· 安装包：… MB」）",
		len(said) > 0 && strings.HasPrefix(said[0], "· 安装包：") &&
			strings.HasSuffix(said[0], " MB）"), strings.Join(said, " | "))
	check("③.4 安装零落痕（临时安装根不存在 / 写盘哨兵 0）",
		!exists(root) && win.WriteCalls() == 0,
		fmt.Sprintf("exists=%v write=%d", exists(root), win.WriteCalls()))

	// ③.5 卸载：真跑到 `client_installer.uninstall` 那条编排 + ARP 清理（闸门关着）。
	win.ResetSentinels()
	code, runErr = win.Run(deps, []string{"--silent", "--uninstall", "--purge", "--root", root},
		win.EntryOptions{Say: func(text string) { said = append(said, text) }})
	check("③.5 卸载 ⇒ 退出码 0（未安装也算成功）", code == 0 && runErr == nil,
		fmt.Sprintf("code=%d err=%v", code, runErr))
	check("③.5 卸载零落痕：注册表哨兵 0（`DeleteRegistryKey` 闸门在真原语上）",
		win.RegistryCalls() == 0, strconv.FormatInt(win.RegistryCalls(), 10))

	// ③.6 结果 JSON：写闸门关着 ⇒ **不落盘**（`--json` 与 `DEPLOYFIX_SETUP_RESULT` 两条通道）。
	target := filepath.Join(work, "result.json")
	win.ResetSentinels()
	code, _ = win.Run(deps, []string{"--silent", "--dry-run", "--with-docker", "--root", root,
		"--json", target}, win.EntryOptions{})
	check("③.6 结果 JSON：写闸门关着 ⇒ 退出码 0 且**盘上什么都没留**",
		code == 0 && !exists(target) && win.WriteCalls() == 0,
		fmt.Sprintf("code=%d exists=%v write=%d", code, exists(target), win.WriteCalls()))
	_ = install.EnvAllowWrite // 只是把父层那一道闸门名带进编译（口径一致性：与父层同一道）
}

// ── ④ 平台面 ────────────────────────────────────────────────────────────────
func checkPlatformFace(system win.Deps) {
	// ④.1 非 Windows：`os.name != "nt"` 先短掉 ⇒ **连 `StdoutPresent` 都不问**。
	asked := 0
	posix := win.Deps{
		OSName:        func() string { return "posix" },
		StdoutPresent: func() bool { asked++; return false },
		AttachConsole: func() bool { asked++; return true },
	}
	if win.AttachParentConsole(posix) || asked != 0 {
		check("④.1 非 Windows：恒 false 且不碰平台原语", false,
			"false/asked 不符：asked="+strconv.Itoa(asked))
	} else {
		check("④.1 非 Windows：恒 false 且不碰平台原语", true, "")
	}

	if runtime.GOOS != "windows" {
		skip("④.2 Windows 真机：已经有控制台时**不许抢**",
			"被测对象是 Win32 的 `AttachConsole` / `GetStdHandle`（`console_windows.go` 只在 Windows 编进来）")
		skip("④.3 Windows 真机：**没有**输出句柄时接回父控制台",
			"要在真 cmd 里跑一个**窗口子系统**（`-H=windowsgui`）的产物；本程序是控制台程序、"+
				"从任何入口跑都有 std 句柄 ⇒ 这一档只能由将来打包面（`.syso` / 链接器清单）那一轮钉")
		return
	}

	// ④.2 Windows：本进程有 std 句柄 ⇒ 生产装配必须**不动它**（回 false），且 stdout 仍可写。
	present := system.StdoutPresent()
	before := win.ExternalCalls()
	attached := win.AttachParentConsole(system)
	check("④.2 Windows：已经有输出通道 ⇒ 不许抢（回 false）",
		!attached && present, fmt.Sprintf("attached=%v present=%v", attached, present))
	check("④.2 调用之后 stdout 仍可写（没被改道）", win.ExternalCalls() == before, "")
	skip("④.3 Windows 真机：**没有**输出句柄时接回父控制台",
		"本进程有 std 句柄（`StdoutPresent`="+strconv.FormatBool(present)+"）⇒ 走不到那一支；"+
			"要覆盖它得在真 cmd 里跑窗口子系统产物（打包面那一轮）")
}

// ── ⑤ 登记表（销账按实测订正）───────────────────────────────────────────────
func checkRegistryTables() {
	names := win.NotMigratedFunctions()
	has := func(needle string) bool {
		for _, item := range names {
			if strings.Contains(item, needle) {
				return true
			}
		}
		return false
	}
	check("⑤.1 `win_setup.main` 已销账（不再登记为未迁移）", !has("win_setup.main"),
		win.NotMigratedNames())
	check("⑤.1 `attach_parent_console` 已销账", !has("attach_parent_console"),
		win.NotMigratedNames())
	check("⑤.2 `win_setup_gui` 仍在册（本轨不做 GUI）", has("win_setup_gui"),
		win.NotMigratedNames())
	check("⑤.2 `win_installer.main` 已销账（命令体落在 `internal/install/win/main.go` 的 `RunMain`）",
		!has("win_installer.main"), win.NotMigratedNames())
	check("⑤.2 `win_installer.build_setup` 仍在册（`build` 子命令的响亮出口；Go 版没有打包器）",
		has("win_installer.build_setup"), win.NotMigratedNames())
	needed := win.NotNeededNames()
	check("⑤.3 `ui.console_safe.harden_streams` 登记在「Go 版不需要」表里（逐条有理由）",
		strings.Contains(needed, "harden_streams"), needed)

	// 常数口径没被"入口那一轮"顺手改掉（ARP 那一族是跨进程契约）。
	table := win.Constants()
	for key, want := range map[string]string{
		"ARP_KEY":           win.ARPKey,
		"ARP_DISPLAY_NAME":  win.ARPDisplayName,
		"ARP_PUBLISHER":     win.ARPPublisher,
		"ARP_SILENT_SWITCH": win.ARPSilentSwitch,
		"ENV_SETUP_ROOT":    win.EnvSetupRoot,
		"ENV_SETUP_RESULT":  win.EnvSetupResult,
	} {
		value, ok := table.Get(key)
		text, isText := value.(string)
		check("⑤.4 常量 "+key+" 口径未变", ok && isText && text == want,
			fmt.Sprintf("%#v vs %q", value, want))
	}
}

// ── ⑥ 源码结构面（`go/parser`：**只扫代码不扫注释**）────────────────────────
func checkSourceStructure(cwd string) {
	setupMain := filepath.Join(cwd, "src", "internal", "install", "win", "setup_main.go")
	required := []string{"AttachParentConsole", "ParseArgs", "InteractiveWizard", "PayloadZip",
		"WriteResult", "RunGUI", "PerformInstall", "ClientUninstall", "UnregisterARP",
		"DockerPlan", "GUIAvailable"}
	forbidden := map[string]bool{"SetRegistryValues": true, "DeleteRegistryKey": true,
		"ExtractZip": true, "ClientInstall": true, "ClientStatus": true, "Mkdtemp": true}
	seen := map[string]bool{}
	bad := []string{}
	parsed, err := parser.ParseFile(token.NewFileSet(), setupMain, nil, 0)
	if err != nil {
		check("⑥.1 解析 setup_main.go", false, err.Error())
		return
	}
	ast.Inspect(parsed, func(node ast.Node) bool {
		call, ok := node.(*ast.CallExpr)
		if !ok {
			return true
		}
		name := ""
		switch callee := call.Fun.(type) {
		case *ast.Ident:
			name = callee.Name
		case *ast.SelectorExpr:
			name = callee.Sel.Name
		}
		for _, wanted := range required {
			if name == wanted {
				seen[wanted] = true
			}
		}
		if forbidden[name] {
			bad = append(bad, name)
		}
		return true
	})
	missing := []string{}
	for _, name := range required {
		if !seen[name] {
			missing = append(missing, name)
		}
	}
	check("⑥.1 入口薄转发到 11 个落点（少一条 = 入口自己写了一份）", len(missing) == 0,
		strings.Join(missing, "、"))
	check("⑥.1 入口不直接调下层原语（注册表 / 解包 / 铺文件 / 临时目录）", len(bad) == 0,
		strings.Join(bad, "、"))

	checkWinSetupInventory(cwd)
}

// winSetupInventory 是 `win_setup.py` **顶层公开面的逐个清点**（P4 第七块：迁移前
// "哪些已迁、哪些没迁"就是按它数的）。
//
// ⚠ **这是"第二份清单"**：同步点 = `src/deployfix/win_setup.py` 的顶层 `def` / 常量，
// 以及 `docs/dev/go-architecture.md` §13.24 的那张表。参考实现增删一个顶层名 ⇒ 这里要一起改
// （改不动就是"参考实现变了而迁移账没跟着变"，正是这一条要抓的）。
func checkWinSetupInventory(cwd string) {
	path := filepath.Join(cwd, "python-reference", "src", "deployfix", "win_setup.py")
	raw, err := os.ReadFile(path)
	if err != nil {
		check("⑥.2 读参考实现（请在仓库根跑）", false, err.Error())
		return
	}
	want := []string{
		"ARP_KEY", "ARP_DISPLAY_NAME", "_LAST_ARP_ERROR",
		"payload_zip", "_looks_like_payload", "arp_last_error", "register_arp", "unregister_arp",
		"parse_args", "default_root_from_env", "_default_root_hint", "_ask_yes_no",
		"interactive_wizard", "main", "_write_result", "bundled_engine_zip",
		"perform_install", "check_prereqs", "attach_parent_console",
	}
	defPattern := regexp.MustCompile(`(?m)^(?:def|class) ([A-Za-z_][A-Za-z0-9_]*)`)
	constPattern := regexp.MustCompile(`(?m)^([A-Z_][A-Za-z0-9_]*) = `)
	got := []string{}
	for _, match := range defPattern.FindAllStringSubmatch(string(raw), -1) {
		got = append(got, match[1])
	}
	for _, match := range constPattern.FindAllStringSubmatch(string(raw), -1) {
		got = append(got, match[1])
	}
	sort.Strings(got)
	sorted := append([]string{}, want...)
	sort.Strings(sorted)
	check("⑥.2 `win_setup.py` 顶层名逐个清点（实测 = 冻结名单，共 "+
		strconv.Itoa(len(sorted))+" 个）",
		strings.Join(got, ",") == strings.Join(sorted, ","),
		"实测 "+strconv.Itoa(len(got))+" 个："+strings.Join(got, "、"))
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
