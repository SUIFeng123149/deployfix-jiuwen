// 命令：45 —— P4 第五块（internal/install/win）的**真机验收**。
//
// 金标能冻住"判据"，但**冻不住装配**（闸门在不在生产原语上、平台原语接没接上、
// 登记表有没有真的写进进程、真 zip / 真文件系统给不给同一批结果）—— 那部分只能在真机上验。
//
// 必须在**仓库根**跑（下面的路径都是相对的：testdata/golden/wininstall/…）。
// 两平台都要跑，缺一个不算验收：
//
//	bash /mnt/d/.new_project/_scratch/round_p4_5/build_45.sh
//	powershell -NoProfile -File D:\.new_project\_scratch\round_p4_5\accept_45.ps1
//
// 通过判据：最后一行 ACCEPT_RESULT=PASS 且退出码 0。
//
// **安全铁律**（本轮验收的全部真写盘只发生在 `os.MkdirTemp` 造的临时根里）：
//
//   - **零出网、零真子进程、零 docker、零 GUI**：三道闸门全程**关着**，
//     需要真原语的那几段用 `GateEnv` 只开**写盘**那道，且落点一律在临时根；
//   - **绝不碰真安装根 / 真注册表 / 真 PATH**：`%LOCALAPPDATA%` / 桌面 / 开始菜单
//     / `HKCU` 一个字节都不动（路径账逐条断言所有出现过的路径都以临时根为前缀）；
//   - **不跑 `winget validate`**（那会出网）：只验"没有 winget 时的措辞"与清单字节；
//   - 缺能力**如实 WARN 带理由**，绝不伪装 PASS。
package main

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"deployfix/src/internal/golden"
	"deployfix/src/internal/install"
	"deployfix/src/internal/install/win"
	"deployfix/src/internal/pyjson"
)

var failures []string
var checks int
var warns int

func check(name string, ok bool, detail string) {
	checks++
	if ok {
		fmt.Printf("PASS  %s\n", name)
		return
	}
	failures = append(failures, name)
	fmt.Printf("FAIL  %s —— %s\n", name, detail)
}

// warn 是"这一条本机验不了"的**如实**标注（带理由，绝不算 PASS）。
func warn(name string, reason string) {
	warns++
	fmt.Printf("WARN  %s —— %s\n", name, reason)
}

func main() {
	root, err := os.Getwd()
	if err != nil {
		fmt.Println("FAIL  取工作目录:", err)
		os.Exit(1)
	}
	goldenDir := filepath.Join(root, "src", "testdata", "golden", "wininstall")
	temp, err := os.MkdirTemp("", "deployfix-acc45-")
	if err != nil {
		fmt.Println("FAIL  造临时根:", err)
		os.Exit(1)
	}
	defer func() { _ = os.RemoveAll(temp) }()
	temp, _ = filepath.Abs(temp)

	fmt.Printf("平台：%s/%s\n", runtime.GOOS, runtime.GOARCH)
	fmt.Printf("临时根：%s（**本轮全部真写盘只在这里**）\n", temp)
	fmt.Printf("金标：%s\n\n", goldenDir)

	checkAssembly()
	checkCaseCount(goldenDir)
	checkPureGolden(goldenDir)
	checkWingetBytes(goldenDir, temp)
	checkPayloadDrill(temp)
	checkARPBytes(temp)
	checkExtractVerifyRollbackUninstall(temp)
	checkNotMigrated()
	checkMasking(goldenDir)
	checkCapabilityHonesty(temp)

	fmt.Println()
	if len(failures) == 0 {
		fmt.Printf("PASS 项数：%d（WARN %d 条）\n", checks, warns)
		fmt.Println("ACCEPT_RESULT=PASS")
		return
	}
	fmt.Printf("ACCEPT_RESULT=FAIL（%d 项）\n", len(failures))
	os.Exit(1)
}

// ── ① 生产装配 ──────────────────────────────────────────────────────────────

func checkAssembly() {
	system := win.System(win.SystemOptions{GateEnv: func(string) string { return "" }})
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
		{"ClientDefaultRoot", system.ClientDefaultRoot},
		{"FindArtifacts", system.FindArtifacts},
		{"DockerPlan", system.DockerPlan}, {"DockerDetect", system.DockerDetect},
		{"DockerInstall", system.DockerInstall},
		{"ErrorType", system.ErrorType}, {"GateEnv", system.GateEnv},
		// P4 第七块（`win_setup.main` 的入口面）新增的六个注入点。
		// ⚠ **这是"第二份清单"**：同步点 = `internal/install/win/deps.go` 的 `Deps`
		// 与 `InjectionPointCount()`（本轮 23 → 29）。**判据没放宽**：下面 ①.2 仍然是
		// "本表条数 == 包自报数"（少一个就红），只是这份表要跟着那张表一起改。
		{"PerformInstall", system.PerformInstall},
		{"StdinIsTTY", system.StdinIsTTY},
		{"StdoutPresent", system.StdoutPresent},
		{"AttachConsole", system.AttachConsole},
		{"GUIAvailable", system.GUIAvailable},
		{"RunGUI", system.RunGUI},
	}
	missing := []string{}
	for _, point := range points {
		if point.value == nil {
			missing = append(missing, point.name)
		}
	}
	check("①.1 生产装配逐项非 nil（win.System）", len(missing) == 0,
		"缺："+strings.Join(missing, "、"))
	check("①.2 注入点个数与包自报一致",
		len(points) == win.InjectionPointCount(),
		"单测列了 "+strconv.Itoa(len(points))+" 个、包自报 "+strconv.Itoa(win.InjectionPointCount()))
	// 逐项 drop 必须**点名** panic（值类型装箱进 any 判不出 nil，所以直接置 nil）。
	named := 0
	dropList := []struct {
		name string
		drop func(d *win.Deps)
	}{
		{"FS", func(d *win.Deps) { d.FS = nil }},
		{"ZIP", func(d *win.Deps) { d.ZIP = nil }},
		{"Run", func(d *win.Deps) { d.Run = nil }},
		{"SetRegistryValues", func(d *win.Deps) { d.SetRegistryValues = nil }},
		{"DeleteRegistryKey", func(d *win.Deps) { d.DeleteRegistryKey = nil }},
		{"WinregAvailable", func(d *win.Deps) { d.WinregAvailable = nil }},
		{"Which", func(d *win.Deps) { d.Which = nil }},
		{"Environ", func(d *win.Deps) { d.Environ = nil }},
		{"OSName", func(d *win.Deps) { d.OSName = nil }},
		{"HomeDir", func(d *win.Deps) { d.HomeDir = nil }},
		{"EmbeddedBase", func(d *win.Deps) { d.EmbeddedBase = nil }},
		{"Mkdtemp", func(d *win.Deps) { d.Mkdtemp = nil }},
		{"ExtractZip", func(d *win.Deps) { d.ExtractZip = nil }},
		{"ClientInstall", func(d *win.Deps) { d.ClientInstall = nil }},
		{"ClientStatus", func(d *win.Deps) { d.ClientStatus = nil }},
		{"ClientUninstall", func(d *win.Deps) { d.ClientUninstall = nil }},
		{"ClientDefaultRoot", func(d *win.Deps) { d.ClientDefaultRoot = nil }},
		{"FindArtifacts", func(d *win.Deps) { d.FindArtifacts = nil }},
		{"DockerPlan", func(d *win.Deps) { d.DockerPlan = nil }},
		{"DockerDetect", func(d *win.Deps) { d.DockerDetect = nil }},
		{"DockerInstall", func(d *win.Deps) { d.DockerInstall = nil }},
		{"ErrorType", func(d *win.Deps) { d.ErrorType = nil }},
		{"GateEnv", func(d *win.Deps) { d.GateEnv = nil }},
		// 同上：P4 第七块那六个（逐项 drop 必须**点名** panic）。
		{"PerformInstall", func(d *win.Deps) { d.PerformInstall = nil }},
		{"StdinIsTTY", func(d *win.Deps) { d.StdinIsTTY = nil }},
		{"StdoutPresent", func(d *win.Deps) { d.StdoutPresent = nil }},
		{"AttachConsole", func(d *win.Deps) { d.AttachConsole = nil }},
		{"GUIAvailable", func(d *win.Deps) { d.GUIAvailable = nil }},
		{"RunGUI", func(d *win.Deps) { d.RunGUI = nil }},
	}
	for _, item := range dropList {
		func() {
			broken := system
			item.drop(&broken)
			defer func() {
				recovered := recover()
				if recovered == nil {
					return
				}
				message := fmt.Sprint(recovered)
				if strings.Contains(message, item.name) {
					named++
				}
			}()
			broken.Require()
		}()
	}
	check("①.3 逐项 drop 必须点名 panic", named == len(dropList),
		"点名 "+strconv.Itoa(named)+"/"+strconv.Itoa(len(dropList)))

	// ② 闸门：家族命名 + 新增那道不撞名 + 复用的两道逐字节相同 + 关着时零落点。
	novel := win.NewGateNames()
	check("②.1 闸门三道、新增的那道是注册表",
		len(win.GateNames()) == 3 && len(novel) == 1 && novel[0] == win.EnvAllowRegistry,
		fmt.Sprintf("GateNames=%v NewGateNames=%v", win.GateNames(), novel))
	check("②.2 写盘 / 子进程闸门与父层逐字节相同（**复用**不是重造）",
		win.EnvAllowWrite == install.EnvAllowWrite &&
			win.EnvAllowSubprocess == install.EnvAllowSubprocess,
		"win="+win.EnvAllowWrite+"/"+win.EnvAllowSubprocess)
	notFamily := []string{}
	seen := map[string]bool{}
	for _, name := range win.GateNames() {
		if !strings.HasPrefix(name, "DEPLOYFIX_") || !strings.Contains(name, "_ALLOW_") {
			notFamily = append(notFamily, name)
		}
		if seen[name] {
			notFamily = append(notFamily, name+"（重复）")
		}
		seen[name] = true
	}
	check("②.3 三道闸门都在家族里且互不相同", len(notFamily) == 0, strings.Join(notFamily, "、"))

	win.ResetSentinels()
	closed := win.System(win.SystemOptions{GateEnv: func(string) string { return "" }})
	registryErr := closed.SetRegistryValues(win.RegistryHiveCurrentUser, win.ARPKey, nil)
	_, runErr := closed.Run([]string{"winget", "validate"}, install.RunOptions{TimeoutSeconds: 300})
	writeErr := closed.FS.WriteText(filepath.Join(tempUnused()), "x", "")
	check("②.4 闸门关着时三道原语如实回错且点名环境变量",
		registryErr != nil && strings.Contains(registryErr.Error(), win.EnvAllowRegistry+"=1") &&
			strings.Contains(registryErr.Error(), "未执行") &&
			runErr != nil && strings.Contains(runErr.Error(), win.EnvAllowSubprocess+"=1") &&
			writeErr != nil && strings.Contains(writeErr.Error(), win.EnvAllowWrite+"=1"),
		fmt.Sprintf("registry=%v run=%v write=%v", registryErr, runErr, writeErr))
	check("②.5 闸门关着时三个落痕哨兵恒 0",
		win.RegistryCalls() == 0 && win.ExternalCalls() == 0 && win.WriteCalls() == 0,
		fmt.Sprintf("registry=%d external=%d write=%d",
			win.RegistryCalls(), win.ExternalCalls(), win.WriteCalls()))
}

// tempUnused 造一个"永远不会被写"的路径（闸门关着，写盘原语在碰盘**之前**就回错了）。
func tempUnused() string { return filepath.Join(os.TempDir(), "deployfix-acc45-must-not-exist") }

// ── ③ 金标（真机重放 / 对账）────────────────────────────────────────────────

func checkCaseCount(goldenDir string) {
	cases := loadObject(goldenDir, "cases.json")
	expected := loadObject(goldenDir, "expected.json")
	rows := golden.Arr(cases, "cases")
	bucket := golden.Obj(golden.Value(expected, "cases"))
	check("③.1 用例条数（cases.json = expected.json = 91）",
		len(rows) == 91 && bucket != nil && len(bucket.Fields()) == 91,
		fmt.Sprintf("cases=%d expected=%d", len(rows), len(objectFields(bucket))))
}

// checkPureGolden 把**不碰机器**的那几维在真机上重放一遍，与已提交金标逐字对账。
func checkPureGolden(goldenDir string) {
	cases := loadObject(goldenDir, "cases.json")
	expected := loadObject(goldenDir, "expected.json")
	bucket := golden.Obj(golden.Value(expected, "cases"))
	parseOK, parseSeen := 0, 0
	for _, raw := range golden.Arr(cases, "cases") {
		c := golden.Obj(raw)
		fn := golden.Str(c, "fn")
		if fn != "parse_args" && fn != "constants" {
			continue
		}
		parseSeen++
		id := golden.Str(c, "id")
		want := golden.Obj(golden.Value(bucket, id))
		var got any
		switch fn {
		case "parse_args":
			got = win.ParseArgs(golden.StrList(c, "argv"))
		case "constants":
			got = win.Constants()
		}
		mine := pyjson.NewObjectFrom(pyjson.F("result", got), pyjson.F("calls", []any{}))
		if pyjson.CanonicalString(mine) == pyjson.CanonicalString(want) {
			parseOK++
		} else {
			check("③.2 "+id, false, "真机结果与金标不一致")
		}
	}
	check("③.2 纯判据真机重放（parse_args 9 条 + constants 1 条）",
		parseSeen == 10 && parseOK == parseSeen,
		strconv.Itoa(parseOK)+"/"+strconv.Itoa(parseSeen))
}

// checkWingetBytes 真写盘产三件套 YAML，与金标里记的 `write_text` **逐字节**对账。
//
// 落点是临时根；`InstallerUrl` 用 https 的假地址（**不下载、不校验、不出网**）。
func checkWingetBytes(goldenDir string, temp string) {
	expected := loadObject(goldenDir, "expected.json")
	bucket := golden.Obj(golden.Value(expected, "cases"))
	row := golden.Obj(golden.Value(bucket, "wm_ok"))
	var wantTexts []string
	for _, item := range golden.Arr(row, "calls") {
		call := golden.Obj(item)
		value, ok := call.Get("write_text")
		if !ok {
			continue
		}
		parts, _ := value.([]any)
		if len(parts) == 2 {
			wantTexts = append(wantTexts, fmt.Sprint(parts[1]))
		}
	}
	// 用例里那三个路径是 `/proj/dist/artifacts/winget`；这里只对**正文**（正文里没有路径）。
	dir := filepath.Join(temp, "winget")
	exe := filepath.Join(temp, "deployfix-setup-windows-x86_64-0.56.55.exe")
	if err := os.WriteFile(exe, []byte("MZ"), 0o644); err != nil {
		check("③.3 造一键安装器小样", false, err.Error())
		return
	}
	deps := win.System(win.SystemOptions{GateEnv: func(string) string { return "1" }})
	files, err := win.WingetManifests(deps, win.WingetOptions{
		SetupExe: exe,
		Version:  "0.56.55",
		URL:      "https://example.com/deployfix-setup-windows-x86_64-0.56.55.exe",
		OutDir:   dir,
		SHA256:   "abc123",
	})
	if err != nil {
		check("③.3 生成 winget 三件套（真写盘到临时根）", false, err.Error())
		return
	}
	order := []string{"version", "installer", "locale"}
	matched := 0
	for index, kind := range order {
		path := golden.Str(files, kind)
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			continue
		}
		if index < len(wantTexts) && string(data) == wantTexts[index] {
			matched++
		}
	}
	check("③.3 winget 三件套与金标逐字节一致（真写盘）", matched == 3 && len(wantTexts) == 3,
		fmt.Sprintf("对上 %d/3（金标里 write_text %d 条）", matched, len(wantTexts)))

	// 没有 winget 时的措辞（**不代跑 winget validate**：那会出网）。
	ok, output := win.ValidateManifest(deps, dir, "definitely-not-a-real-tool-45")
	check("③.4 没有 winget 时如实回「没法校验」（不是伪装通过）",
		!ok && strings.Contains(output, "没法校验"), output)
	if win.LookPath("winget") == "" {
		warn("③.4b winget validate 真跑一遍",
			"本机没有 winget（只有 Windows 才有）—— 且真跑会出网，本轮**故意不做**")
	} else {
		warn("③.4b winget validate 真跑一遍",
			"本机有 winget，但真跑 `winget validate` 会出网（安全铁律）—— 只验了没有 winget 那一支")
	}
}

// ── ④ 临时根里的真小样 ─────────────────────────────────────────────────────

// checkPayloadDrill 在临时根里造**真 zip**，验四条认法（不碰任何真实用户目录）。
func checkPayloadDrill(temp string) {
	base := slash(filepath.Join(temp, "meipass"))
	_ = os.MkdirAll(base, 0o755)
	payload := slash(filepath.Join(base, "deployfix-client-0.56.55.zip"))
	notPayload := slash(filepath.Join(base, "base_library.zip"))
	engineNew := slash(filepath.Join(base, "deployfix-engine-2.0.0.zip"))
	engineOld := slash(filepath.Join(base, "deployfix-engine-0.1.0.zip"))
	// 真 zip：`DeployFix/DeployFix.exe` + `app/client-bundle.json`（版本 9.9.9）。
	// **就放在约定的标准名下** —— 这样 `PayloadZip` 那条判据（命名优先 + 里面有 exe）
	// 走的是真 glob + 真开包。
	if err := writeZip(payload, map[string]string{
		"DeployFix/DeployFix.exe":  "MZ",
		"app/client-bundle.json":   `{"version": "9.9.9"}`,
		"app/DeployFix/README.txt": "hi",
	}); err != nil {
		check("④.1 造真 zip", false, err.Error())
		return
	}
	for path, body := range map[string]string{
		notPayload: "not-a-zip", engineNew: "PK-new", engineOld: "PK-old",
	} {
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			check("④.1 造内嵌产物小样", false, err.Error())
			return
		}
	}
	deps := win.System(win.SystemOptions{GateEnv: func(string) string { return "1" }})
	deps.EmbeddedBase = func() string { return base }

	check("④.2 认得出内嵌产物（命名优先 + 里面有 DeployFix.exe）",
		win.LooksLikePayload(deps, payload) && !win.LooksLikePayload(deps, notPayload),
		"真 zip 里应当有 DeployFix.exe；那个非 zip 的同名候选不该被认成产物")
	found, ok := win.PayloadZip(deps)
	check("④.3 PayloadZip 在真 glob 下选中 deployfix-client-*.zip",
		ok && found == payload, "选中："+found)
	engine, ok := win.BundledEngineZip(deps)
	check("④.4 BundledEngineZip 按版本倒序取最新（真 glob）",
		ok && engine == engineNew, "选中："+engine)
	version, err := win.VersionFromZip(deps, payload)
	check("④.5 VersionFromZip 从包里的 client-bundle.json 读出 9.9.9",
		err == nil && version == "9.9.9", fmt.Sprintf("version=%q err=%v", version, err))

	digest, err := win.FileSHA256(deps, payload)
	data, _ := os.ReadFile(payload)
	sum := sha256.Sum256(data)
	check("④.6 FileSHA256 与真哈希一致",
		err == nil && digest == hex.EncodeToString(sum[:]), "digest="+digest)

	// **路径账**：上面碰过的每一个路径都必须在临时根里。
	paths := []string{base, payload, notPayload, engineNew, engineOld}
	outside := []string{}
	for _, path := range paths {
		if !strings.HasPrefix(path, slash(temp)) {
			outside = append(outside, path)
		}
	}
	check("④.7 路径账：所有小样都在临时根里", len(outside) == 0, strings.Join(outside, "、"))
}

// checkARPBytes 冻 ARP 那八个值与两条脚本（真临时文件决定走哪一条）。
func checkARPBytes(temp string) {
	root := slash(filepath.Join(temp, "arp-root"))
	_ = os.MkdirAll(root, 0o755)
	deps := win.System(win.SystemOptions{GateEnv: func(string) string { return "1" }})

	withoutScript := win.ARPScript(deps, win.ARPOptions{Root: root})
	wantWithout := `"` + root + `/app/DeployFix/DeployFix.exe" uninstall-client --root "` + root + `"`
	scriptPath := slash(filepath.Join(root, "uninstall.cmd"))
	if err := os.WriteFile(scriptPath, []byte("@echo off"), 0o644); err != nil {
		check("④.8 造 uninstall.cmd 小样", false, err.Error())
		return
	}
	withScript := win.ARPScript(deps, win.ARPOptions{Root: root})
	wantWith := `cmd /c ""` + scriptPath + `""`
	check("④.8 卸载命令二选一（有 uninstall.cmd 用它，没有退回 exe）",
		withoutScript == wantWithout && withScript == wantWith,
		fmt.Sprintf("\n  无脚本: %s\n  有脚本: %s", withoutScript, withScript))

	values := win.ARPValues(deps, win.ARPOptions{Root: root, Version: "0.56.55", SizeKB: 20480})
	names := []string{}
	for _, item := range values {
		names = append(names, item.Name)
	}
	want := "DisplayName,DisplayVersion,InstallLocation,Publisher,NoModify,NoRepair,UninstallString,QuietUninstallString,EstimatedSize"
	check("④.9 ARP 八个值 + EstimatedSize 追加在最后（次序即写入次序）",
		strings.Join(names, ",") == want, strings.Join(names, ","))
	check("④.10 ARP 只写 HKCU（D4 免提权）",
		win.RegistryHiveCurrentUser == "HKEY_CURRENT_USER" &&
			win.ARPKey == `Software\Microsoft\Windows\CurrentVersion\Uninstall\DeployFix`,
		win.RegistryHiveCurrentUser+" / "+win.ARPKey)
	check("④.11 三条短路**同序**：非 Windows → winreg 不可用 → 闸门（且零注册表落痕）",
		func() bool {
			win.ResetSentinels()
			// ① 参考实现的第一条短路是 `os.name != "nt"` —— 在闸门**之前**。
			//    （把 OSName 钉成 `posix`，让这条断言在两个平台都走同一支。）
			onPosixDeps := win.System(win.SystemOptions{GateEnv: func(string) string { return "" }})
			onPosixDeps.OSName = func() string { return "posix" }
			onPosix := win.RegisterARP(onPosixDeps, win.ARPOptions{Root: root})
			// ② 把 OSName 钉成 `nt`、winreg **强制不可用**（两个平台都走同一支）。
			onNT := win.System(win.SystemOptions{GateEnv: func(string) string { return "" }})
			onNT.OSName = func() string { return "nt" }
			onNT.WinregAvailable = func() error {
				return errors.New("import of winreg halted; None in sys.modules")
			}
			noWinreg := win.RegisterARP(onNT, win.ARPOptions{Root: root})
			// ③ 再把 winreg 也接上，才轮到闸门那一支。
			onNT.WinregAvailable = func() error { return nil }
			gated := win.RegisterARP(onNT, win.ARPOptions{Root: root})
			return !onPosix.Registered && onPosix.LastError == "不是 Windows" &&
				!noWinreg.Registered && strings.HasPrefix(noWinreg.LastError, "winreg 不可用：") &&
				!gated.Registered &&
				strings.Contains(gated.LastError, win.EnvAllowRegistry+"=1") &&
				strings.Contains(gated.LastError, "未执行") &&
				win.RegistryCalls() == 0
		}(), "三条短路都要如实说原因，且**一次注册表都没碰**（落痕哨兵恒 0）")
}

// checkExtractVerifyRollbackUninstall 是**这一轮的真机主戏**：
// 解包 → 校验 → **回滚** → 卸载。全部在临时根里，碰不到真安装根 / 注册表 / PATH。
func checkExtractVerifyRollbackUninstall(temp string) {
	// 产物目录：`FindPayload` 认 `<source>/DeployFix/DeployFix.exe`。
	source := filepath.Join(temp, "dist")
	appDir := filepath.Join(source, "DeployFix")
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		check("④.12 造产物目录", false, err.Error())
		return
	}
	exeBytes := []byte("MZ-fake-native-exe")
	if err := os.WriteFile(filepath.Join(appDir, "DeployFix.exe"), exeBytes, 0o755); err != nil {
		check("④.12 造产物目录", false, err.Error())
		return
	}
	_ = os.WriteFile(filepath.Join(appDir, "client-bundle.json"),
		[]byte(`{"version": "0.56.55"}`), 0o644)

	// ① 解包：真 zip → 真 `install.ExtractZip`（**薄转发**，本层没有第二份解压）。
	zipPath := filepath.Join(temp, "bundle.zip")
	if err := writeZip(zipPath, map[string]string{
		"DeployFix/DeployFix.exe": "MZ",
		"DeployFix/notes.txt":     "hello",
	}); err != nil {
		check("④.12 造解包用 zip", false, err.Error())
		return
	}
	unpacked := filepath.Join(temp, "unpacked")
	envOn := func(string) string { return "1" }
	deps := win.System(win.SystemOptions{GateEnv: envOn})
	// **把父层的"用户目录"收紧到临时根**：`--purge` 会删 `data_dir`，而 `data_dir`
	// 默认是 `~/.deployfix`（**真用户数据**）。验收绝不许碰它 —— 所以这一段的
	// `DEPLOYFIX_HOME` 指到临时根里，并把本层那几条薄转发指向这份收紧过的父层
	// （这正是真实装配里调用方该做的事）。
	parent := install.System(install.SystemOptions{GateEnv: envOn})
	parent.Environ = func(name string) string {
		switch name {
		case "DEPLOYFIX_HOME":
			return filepath.Join(temp, "data")
		case "USERPROFILE", "HOME":
			return temp
		}
		return os.Getenv(name)
	}
	deps.ExtractZip = func(archive string, target string) error {
		return install.ExtractZip(parent, archive, target)
	}
	deps.ClientInstall = func(source string, options install.ClientInstallOptions) (*install.ClientInstallResult, error) {
		return install.ClientInstall(parent, source, options)
	}
	deps.ClientStatus = func(root string) *pyjson.Object { return install.ClientStatus(parent, root) }
	deps.ClientUninstall = func(options install.ClientUninstallOptions) (*pyjson.Object, error) {
		return install.ClientUninstall(parent, options)
	}

	if err := deps.ExtractZip(zipPath, unpacked); err != nil {
		check("④.12 解包（薄转发 install.ExtractZip）", false, err.Error())
		return
	}
	_, statErr := os.Stat(filepath.Join(unpacked, "DeployFix", "DeployFix.exe"))
	check("④.12 解包落盘（薄转发 install.ExtractZip）", statErr == nil, fmt.Sprint(statErr))

	// ② 安装（`Verify=false`：装后自检要起子进程，本轮**子进程闸门关着** —— 见 WARN）。
	target := filepath.Join(temp, "install-root")
	installed, err := deps.ClientInstall(source, install.ClientInstallOptions{
		Root: target, Force: true, Verify: false, Say: func(string) {},
	})
	if err != nil || installed == nil {
		check("④.13 安装到临时根（薄转发 install.ClientInstall）", false, fmt.Sprint(err))
		return
	}
	// **登记在案**：本层的路径契约是 **posix**（`install.json` 的 `root`/`exe`/`files`、
	// `calls` 里的每一次读写都由 `internal/install` 归一），所以 Windows 上
	// `installed.Root` 是 `C:/…` 而不是 `C:\…`（父层既有口径；acceptance/43 也这么标的）。
	check("④.13 安装到临时根（薄转发 install.ClientInstall）",
		installed.Root == slash(target), "root="+installed.Root)

	// ③ 校验：清单逐文件 sha256 在真盘上复核。
	manifest := install.ClientReadManifest(parent, target)
	fileCount := 0
	badFiles := []string{}
	if manifest != nil {
		files := golden.Obj(golden.Value(manifest, "files"))
		for _, field := range objectFields(files) {
			fileCount++
			path := filepath.Join(target, filepath.FromSlash(field.Key))
			data, readErr := os.ReadFile(path)
			if readErr != nil {
				badFiles = append(badFiles, field.Key+":读不到")
				continue
			}
			sum := sha256.Sum256(data)
			if hex.EncodeToString(sum[:]) != fmt.Sprint(field.Value) {
				badFiles = append(badFiles, field.Key+":哈希不符")
			}
		}
	}
	check("④.14 校验：install.json 的逐文件 sha256 在真盘上逐条复核",
		manifest != nil && fileCount > 0 && len(badFiles) == 0,
		fmt.Sprintf("文件 %d 个，问题 %v", fileCount, badFiles))

	// ④ **回滚**：再来一次安装，这次把写闸门/子进程闸门留成"装后自检必然失败"的形状。
	//    自检要起子进程 ⇒ 子进程闸门关着 ⇒ 校验这一步如实回"未执行" ⇒ 安装必须**回滚**
	//    到"根目录都不存在"。**代价为零**：一个进程都没起，落盘只有临时根里那一份。
	rolled, rollbackErr := deps.ClientInstall(source, install.ClientInstallOptions{
		Root: target, Force: true, Verify: true, Say: func(string) {},
	})
	_, remainErr := os.Stat(target)
	check("④.15 装后自检失败必须回滚（根目录被删干净）",
		rolled == nil && rollbackErr != nil && os.IsNotExist(remainErr),
		fmt.Sprintf("err=%v 残留=%v", rollbackErr, remainErr))
	if rollbackErr != nil && install.IsGateClosed(rollbackErr) {
		warn("④.15b 装后自检真跑一次",
			"自检要起子进程（`<exe> version` / `templates --json`），本轮子进程闸门**关着** —— "+
				"回滚这条路因此走的是「未执行 ⇒ 校验不通过 ⇒ 回滚」，没有真起进程")
	}

	// ⑤ 卸载（`--purge`）：重新装一份（Verify=false），再连根删掉。
	if _, err := deps.ClientInstall(source, install.ClientInstallOptions{
		Root: target, Force: true, Verify: false, Say: func(string) {},
	}); err != nil {
		check("④.16 卸载（--purge）", false, "重装失败："+err.Error())
		return
	}
	removed, err := deps.ClientUninstall(install.ClientUninstallOptions{
		Root: target, Purge: true, Say: func(string) {},
	})
	_, afterErr := os.Stat(target)
	check("④.16 卸载（--purge）把安装根删干净",
		err == nil && removed != nil && os.IsNotExist(afterErr),
		fmt.Sprintf("err=%v 残留=%v", err, afterErr))

	// **路径账**：这一段碰过的路径全部在临时根里。
	for _, path := range []string{source, appDir, zipPath, unpacked, target} {
		if !strings.HasPrefix(path, temp) {
			check("④.17 路径账：安装/回滚/卸载只在临时根里", false, path)
			return
		}
	}
	check("④.17 路径账：安装/回滚/卸载只在临时根里", true, "")
}

// ── ⑤ 登记 / 掩码 / 诚实 ────────────────────────────────────────────────────

func checkNotMigrated() {
	empty := []string{}
	for _, item := range win.NotMigratedTable() {
		if item.Function == "" || item.Depends == "" || item.Why == "" {
			empty = append(empty, item.Function)
		}
	}
	check("⑤.1 未迁移登记响亮且逐项有理由", !win.NotMigratedIsEmpty() && len(empty) == 0,
		"写不全："+strings.Join(empty, "、"))
	check("⑤.2 「Go 版不需要」登记响亮（PyInstaller 那几步）",
		!win.NotNeededIsEmpty() &&
			strings.Contains(win.NotNeededNames(), "find_pyinstaller") &&
			strings.Contains(win.NotNeededNames(), "render_setup_spec"),
		win.NotNeededNames())
	deps := win.System(win.SystemOptions{GateEnv: func(string) string { return "1" }})
	// ⑤.3（**第十批 A 轨订正 + v0.56.128 二次订正**）：三条 Docker 缝**已销账**。
	//
	// 判据 = ①三条缝在**生产装配**里都接上了（非 nil）；②`NotMigratedNames()` 里不再有它们；
	// ③两条能纯算的（`PlanDocker` / `DetectDocker`）**跑真实现**并给出真结果。
	//
	// ⚠ 为什么不再直接调 `deps.DockerPlan/Detect/Install`（它们绑的是生产 runner）：
	// 那等于**真跑 docker** —— 本文件头一条铁律就是"零真子进程、零 docker"，而且机器上
	// Docker 没起时每次 `docker version` 都要等满 30s 超时，三次叠起来把本程序推到 150s 之外
	// （全量扫描里 45 一直 TIMEOUT）。判据要的是"这三条**已迁**"，不是"这台机器装着 docker"。
	// ⇒ 用 `DockerOptions.Runner` 注入**假 runner**，验的是真实现的分支与回执，不是真 docker。
	// `DockerInstall` **不调用**：它会走 winget / 下载 / 等就绪（真机动作），装配与非未迁移由 ①② 判。
	fakeRun := func(argv []string, options install.RunOptions) (*install.RunResult, error) {
		switch {
		case len(argv) >= 2 && argv[1] == "version":
			return &install.RunResult{Code: 0, Stdout: "27.0.1\n"}, nil
		case len(argv) >= 2 && argv[1] == "compose":
			return &install.RunResult{Code: 0, Stdout: "Docker Compose version v2.29.1\n"}, nil
		case len(argv) >= 1 && argv[0] == "sc":
			return &install.RunResult{Code: 1}, nil
		}
		return &install.RunResult{Code: 0}, nil
	}
	noWait := 0
	fakeOpts := win.DockerOptions{
		Runner:     fakeRun,
		Which:      func(name string) string { return "/usr/bin/" + name },
		Exists:     func(string) bool { return false },
		Environ:    func(string) string { return "" },
		OSName:     func() string { return "nt" },
		Sleep:      func(time.Duration) {},
		Say:        func(string) {},
		WaitS:      &noWait,
		Downloader: func(url string, target string) error { return nil },
		Launcher:   func(exe string) error { return nil },
	}
	plan, planErr := win.PlanDocker(deps, fakeOpts)
	detected, detectErr := win.DetectDocker(deps, fakeOpts)
	seams := []struct {
		name     string
		result   *pyjson.Object
		err      error
		nilWired bool
	}{
		{"DockerPlan", plan, planErr, deps.DockerPlan != nil},
		{"DockerDetect", detected, detectErr, deps.DockerDetect != nil},
	}
	sold, notes := deps.DockerInstall != nil, []string{"DockerInstall=装配在（不调用：真机会走 winget/下载）"}
	for _, seam := range seams {
		state := "ok"
		switch {
		case !seam.nilWired:
			state, sold = "**生产装配里没接**", false
		case win.IsNotMigrated(seam.err):
			state, sold = "**仍在回未迁移**", false
		case seam.err != nil:
			state = "err=" + seam.err.Error()
		case seam.result == nil:
			state, sold = "**nil 结果（没有实现）**", false
		}
		notes = append(notes, seam.name+"="+state)
	}
	names := win.NotMigratedNames()
	retired := []string{"docker_setup.plan_docker", "docker_setup.detect_docker",
		"docker_setup.install_docker"}
	still := []string{}
	for _, want := range retired {
		if strings.Contains(names, want) {
			still = append(still, want)
		}
	}
	check("⑤.3 三条 Docker 缝**已销账**（装配都在、不再回「未迁移」、Plan/Detect 给真结果）",
		sold && len(still) == 0,
		strings.Join(notes, " | ")+" || 仍在册="+strings.Join(still, "、"))
	// 产物命名与落点（D18）：两处都薄转发 `internal/artifacts`。
	artifact, err := win.SetupArtifactPath("0.56.55", "windows-x86_64", "/repo")
	check("⑤.4 交付物命名与落点（D18：deployfix-setup-windows-x86_64-0.56.55.exe）",
		err == nil &&
			artifact == filepath.Join("/repo", "dist", "artifacts",
				"deployfix-setup-windows-x86_64-0.56.55.exe"),
		artifact)
	check("⑤.5 中间产物目录（D18：dist/build/setup-windows-x86_64）",
		win.SetupBuildDir("windows-x86_64", "/repo") ==
			filepath.Join("/repo", "dist", "build", "setup-windows-x86_64"),
		win.SetupBuildDir("windows-x86_64", "/repo"))
}

func checkMasking(goldenDir string) {
	raw, err := os.ReadFile(filepath.Join(goldenDir, "expected.json"))
	if err != nil {
		check("⑥.1 读 expected.json", false, err.Error())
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
	check("⑥.1 已提交金标里没有这台机器的 home/用户名/主机名", len(leaked) == 0,
		strings.Join(leaked, "、"))
	check("⑥.2 掩码真的生效过（金标里出现过 <HOME>）", strings.Contains(text, "<HOME>"), "")
}

// checkCapabilityHonesty 把"本机验不了的那几条"如实写成 WARN（绝不伪装 PASS）。
func checkCapabilityHonesty(temp string) {
	if runtime.GOOS == "windows" {
		warn("⑦.1 注册表写入的真机验证",
			"本机是 Windows，但**真写 HKCU 会改用户环境**（安全铁律）—— "+
				"只验了「闸门关着 ⇒ 零落点 + 措辞是未执行」与源码层「只认 HKCU」两条")
	} else {
		warn("⑦.1 注册表写入的真机验证",
			"本机不是 Windows（"+runtime.GOOS+"）—— 生产注册表原语恒回「这台机器不是 Windows」，"+
				"真写入只在源码层与假件上证过")
	}
	if win.LookPath("winget") == "" {
		warn("⑦.2 winget 校验 / winget 安装", "本机没有 winget，且真跑会出网")
	}
	// ⑦.3（**第十批 A 轨删除**）：原来这条 warn 说"Docker 那三条缝未迁移 —— 只断言了响亮回未迁移"。
	// `docker_setup` 迁完 + 销账之后那句话**不再成立**，留着会误导（"warn 也是一种断言"）；
	// 三条缝的装配与闸门行为已由 `acceptance/53` ①.1–①.3 与 ⑤.3 覆盖。
	// ⑦.4（**第十二批 V 轨订正**）：原来这条 warn 说"`_make_shortcut` 未迁移 ——
	// `--shortcut` 一路响亮报未迁移"。它**已经落地**了（`internal/install/shortcut.go` +
	// `ClientMakeShortcut`），那句话不再成立；留着会误导（"warn 也是一种断言"）。
	// 真机回读 `.lnk` 的判据在 `acceptance/64`（**注入临时目录当桌面**、显式开两道闸门），
	// 本程序的 ⑦.1 那套"闸门关着 ⇒ 零落点"的口径对它同样成立。
	warn("⑦.4 桌面 / 开始菜单快捷方式",
		"`_make_shortcut` 已迁（V 轨）：判据 = `acceptance/64` 的真机回读（桌面目录**注入**成临时"+
			"目录，绝不动用户的真桌面）+ 本层新闸门 `DEPLOYFIX_INSTALL_ALLOW_SHORTCUT` 关着时的零落点")
	if runtime.GOOS == "windows" {
		warn("⑦.5 路径形态（Windows 真机）",
			"本层的路径契约是 **posix**（`internal/install` 的既有口径：`install.json` 的 "+
				"root/exe/files、注册表 InstallLocation、两条卸载命令都由本层归一）—— "+
				"Python 参考实现在 Windows 上给的是反斜杠（`str(Path)`），Go 侧一律正斜杠："+
				"**这是父层早已登记的同一条有意差异**，acceptance/43 也这么标的")
	}
	_ = temp
}

// ── 小工具 ─────────────────────────────────────────────────────────────────

func loadObject(dir string, name string) *pyjson.Object {
	raw, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		fmt.Printf("FAIL  读金标（请在仓库根跑：本程序认相对路径）%s: %v\n", name, err)
		os.Exit(1)
	}
	obj, err := pyjson.DecodeObject(raw)
	if err != nil {
		fmt.Printf("FAIL  解析金标 %s: %v\n", name, err)
		os.Exit(1)
	}
	return obj
}

func objectFields(obj *pyjson.Object) []pyjson.Field {
	if obj == nil {
		return nil
	}
	return obj.Fields()
}

// slash 把宿主路径折成**契约形态**（posix）。本层的路径一律 posix
// （与 `internal/install` 同一条口径）：Windows 真机上 `C:\…` 在契约里是 `C:/…`。
func slash(path string) string { return filepath.ToSlash(path) }

// writeZip 造一个**真 zip**（只用标准库；落点在临时根）。
func writeZip(path string, entries map[string]string) error {
	handle, err := os.Create(path)
	if err != nil {
		return err
	}
	defer func() { _ = handle.Close() }()
	writer := zip.NewWriter(handle)
	names := make([]string, 0, len(entries))
	for name := range entries {
		names = append(names, name)
	}
	// 排序让两次跑出来的包字节一致（排查时可比）。
	for i := 0; i < len(names); i++ {
		for j := i + 1; j < len(names); j++ {
			if names[j] < names[i] {
				names[i], names[j] = names[j], names[i]
			}
		}
	}
	for _, name := range names {
		entry, err := writer.Create(name)
		if err != nil {
			_ = writer.Close()
			return err
		}
		if _, err := entry.Write([]byte(entries[name])); err != nil {
			_ = writer.Close()
			return err
		}
	}
	return writer.Close()
}
