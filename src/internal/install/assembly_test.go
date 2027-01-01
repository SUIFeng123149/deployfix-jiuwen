package install_test

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"deployfix/src/internal/assemblyguard"
	"deployfix/src/internal/compose"
	"deployfix/src/internal/deps"
	"deployfix/src/internal/envfingerprint"
	"deployfix/src/internal/install"
	"deployfix/src/internal/install/linux"
	"deployfix/src/internal/intake"
	"deployfix/src/internal/k8senv"
	"deployfix/src/internal/packaging"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/release"
	"deployfix/src/internal/reuse"
	"deployfix/src/internal/sandbox"
	"deployfix/src/internal/selfcheck"
	"deployfix/src/internal/tools"
	"deployfix/src/internal/verify"
)

func TestSystemHasEveryInjectionPoint(t *testing.T) {
	system := install.System(install.SystemOptions{GateEnv: func(string) string { return "" }})
	checks := []struct {
		name  string
		value any
	}{
		{"FS", system.FS}, {"ZIP", system.ZIP}, {"Run", system.Run}, {"Which", system.Which},
		{"Environ", system.Environ}, {"HomeDir", system.HomeDir}, {"Platform", system.Platform},
		{"OSName", system.OSName}, {"Executable", system.Executable}, {"Frozen", system.Frozen},
		{"TempDir", system.TempDir}, {"Mkdtemp", system.Mkdtemp}, {"GMTime", system.GMTime},
		{"Strftime", system.Strftime}, {"PlatformKey", system.PlatformKey},
		{"UnregisterARP", system.UnregisterARP}, {"ErrorType", system.ErrorType},
		{"GateEnv", system.GateEnv},
		// 第十二批 V 轨：`DesktopDir`（读"桌面在哪"）+ `ShortcutWrite`（本层唯一一处越界写）。
		{"DesktopDir", system.DesktopDir}, {"ShortcutWrite", system.ShortcutWrite},
		{"BundleForm", system.BundleForm},
		{"WipeNotice", system.WipeNotice},
	}
	if len(checks) != install.InjectionPointCount() {
		t.Fatalf("注入点个数变了：单测列了 %d 个、包自报 %d 个",
			len(checks), install.InjectionPointCount())
	}
	for _, check := range checks {
		if assemblyguard.InjectionMissing(check.value) {
			t.Errorf("生产装配漏了注入点：%s", check.name)
		}
	}
}

func TestRequireNamesEveryMissingPoint(t *testing.T) {
	base := install.System(install.SystemOptions{GateEnv: func(string) string { return "" }})
	drops := []struct {
		name string
		drop func(d *install.Deps)
	}{
		{"FS", func(d *install.Deps) { d.FS = nil }},
		{"ZIP", func(d *install.Deps) { d.ZIP = nil }},
		{"Run", func(d *install.Deps) { d.Run = nil }},
		{"Which", func(d *install.Deps) { d.Which = nil }},
		{"Environ", func(d *install.Deps) { d.Environ = nil }},
		{"HomeDir", func(d *install.Deps) { d.HomeDir = nil }},
		{"Platform", func(d *install.Deps) { d.Platform = nil }},
		{"OSName", func(d *install.Deps) { d.OSName = nil }},
		{"Executable", func(d *install.Deps) { d.Executable = nil }},
		{"Frozen", func(d *install.Deps) { d.Frozen = nil }},
		{"TempDir", func(d *install.Deps) { d.TempDir = nil }},
		{"Mkdtemp", func(d *install.Deps) { d.Mkdtemp = nil }},
		{"GMTime", func(d *install.Deps) { d.GMTime = nil }},
		{"Strftime", func(d *install.Deps) { d.Strftime = nil }},
		{"PlatformKey", func(d *install.Deps) { d.PlatformKey = nil }},
		{"UnregisterARP", func(d *install.Deps) { d.UnregisterARP = nil }},
		{"ErrorType", func(d *install.Deps) { d.ErrorType = nil }},
		{"GateEnv", func(d *install.Deps) { d.GateEnv = nil }},
		{"DesktopDir", func(d *install.Deps) { d.DesktopDir = nil }},
		{"ShortcutWrite", func(d *install.Deps) { d.ShortcutWrite = nil }},
		{"BundleForm", func(d *install.Deps) { d.BundleForm = nil }},
		{"WipeNotice", func(d *install.Deps) { d.WipeNotice = nil }},
	}
	if len(drops) != install.InjectionPointCount() {
		t.Fatalf("逐项 drop 的条数（%d）与 InjectionPointCount（%d）不一致",
			len(drops), install.InjectionPointCount())
	}
	for _, drop := range drops {
		func() {
			broken := base
			drop.drop(&broken)
			defer func() {
				recovered := recover()
				if recovered == nil {
					t.Errorf("drop %s 之后 Require() 没有 panic（= 假判据的入口）", drop.name)
					return
				}
				message := ""
				if err, ok := recovered.(error); ok {
					message = err.Error()
				} else {
					message, _ = recovered.(string)
				}
				if !strings.Contains(message, drop.name) {
					t.Errorf("drop %s 的 panic 没有点名它：%s", drop.name, message)
				}
			}()
			broken.Require()
		}()
	}
}

func TestGateConstantsAreFamilyAndDistinct(t *testing.T) {
	for what, name := range map[string]string{
		"write": install.EnvAllowWrite, "subprocess": install.EnvAllowSubprocess,
		"shortcut": install.EnvAllowShortcut,
	} {
		if !strings.HasPrefix(name, "DEPLOYFIX_") || !strings.Contains(name, "_ALLOW_") {
			t.Errorf("%s 闸门不在 DEPLOYFIX_*_ALLOW_* 家族里：%q", what, name)
		}
	}
	if install.EnvAllowWrite == install.EnvAllowSubprocess {
		t.Errorf("写盘与子进程两道闸门撞名：%q", install.EnvAllowWrite)
	}
	if install.EnvAllowShortcut == install.EnvAllowWrite ||
		install.EnvAllowShortcut == install.EnvAllowSubprocess {
		t.Errorf("捷径闸门与既有两道撞名：%q", install.EnvAllowShortcut)
	}
	if install.EnvAllowWrite == "" || install.EnvAllowSubprocess == "" ||
		install.EnvAllowShortcut == "" {
		t.Error("闸门常量是空的")
	}
	others := map[string]string{
		"selfcheck.write":    selfcheck.EnvAllowWrite,
		"deps.write":         deps.EnvAllowWrite,
		"release.write":      release.EnvAllowWrite,
		"linuxpackage.write": linux.EnvAllowWrite,
		"packaging.write":    packaging.EnvAllowWrite,
		"selfcheck.network":  selfcheck.EnvAllowNetwork,
		"deps.network":       deps.EnvAllowNetwork,
		"release.network":    release.EnvAllowNetwork,
		"linuxpackage.net":   linux.EnvAllowNetwork,
	}
	seen := map[string]string{}
	for what, name := range others {
		if name == install.EnvAllowWrite || name == install.EnvAllowShortcut {
			t.Errorf("本层的闸门与 %s 撞名：%q", what, name)
		}
		if previous, clash := seen[name]; clash && previous != what {
			t.Errorf("%s 与 %s 撞名（%q）", what, previous, name)
		}
		seen[name] = what
	}
	for _, pair := range []struct {
		what string
		got  string
	}{
		{"intake", intake.EnvAllowSubprocess}, {"compose", compose.EnvAllowSubprocess},
		{"reuse", reuse.EnvAllowSubprocess}, {"envfp", envfingerprint.EnvAllowSubprocess},
		{"sandbox", sandbox.EnvAllowSubprocess}, {"tools", tools.EnvAllowSubprocess},
		{"verify", verify.EnvAllowSubprocess}, {"k8senv", k8senv.EnvAllowSubprocess},
		{"selfcheck", selfcheck.EnvAllowSubprocess}, {"deps", deps.EnvAllowSubprocess},
		{"release", release.EnvAllowSubprocess}, {"linuxpackage", linux.EnvAllowSubprocess},
	} {
		if pair.got != install.EnvAllowSubprocess {
			t.Errorf("子进程闸门与 %s 不一致：%q / %q",
				pair.what, pair.got, install.EnvAllowSubprocess)
		}
	}
}

func TestGateClosedNeverTouchesPrimitives(t *testing.T) {
	install.ResetSentinels()
	system := install.System(install.SystemOptions{GateEnv: func(string) string { return "" }})
	root := t.TempDir()

	target := filepath.Join(root, "install.json")
	if err := system.FS.WriteText(target, "{}"); err == nil {
		t.Error("闸门关着时 FS.WriteText 没有如实回错")
	} else if !strings.Contains(err.Error(), install.EnvAllowWrite) {
		t.Errorf("写闸门关着的错误没有点名环境变量：%v", err)
	}
	if err := system.FS.MkdirAll(filepath.Join(root, "root")); err == nil {
		t.Error("闸门关着时 FS.MkdirAll 没有如实回错")
	} else if !strings.Contains(err.Error(), install.EnvAllowWrite) {
		t.Errorf("写闸门关着的 MkdirAll 错误没有点名环境变量：%v", err)
	}
	if err := system.FS.RemoveAll(filepath.Join(root, "root")); err == nil {
		t.Error("闸门关着时 FS.RemoveAll 没有如实回错")
	} else if !strings.Contains(err.Error(), install.EnvAllowWrite) {
		t.Errorf("写闸门关着的 RemoveAll 错误没有点名环境变量：%v", err)
	}
	if _, err := system.Mkdtemp("deployfix-stage-"); err == nil {
		t.Error("闸门关着时 Mkdtemp 没有如实回错")
	} else if !strings.Contains(err.Error(), install.EnvAllowWrite) {
		t.Errorf("写闸门关着的 Mkdtemp 错误没有点名环境变量：%v", err)
	}
	if _, statErr := os.Stat(target); statErr == nil {
		t.Error("写闸门关着却真的落了盘")
	}

	if _, err := system.Run([]string{"python3", "-c", "x"}, install.RunOptions{}); err == nil {
		t.Error("闸门关着时 Run 没有如实回错")
	} else if !strings.Contains(err.Error(), install.EnvAllowSubprocess) {
		t.Errorf("子进程闸门关着的错误没有点名环境变量：%v", err)
	}

	request := install.ShortcutRequest{Where: "桌面", Link: filepath.Join(root, "x.lnk"),
		Exe: "/opt/DeployFix/DeployFix", Target: "/opt/DeployFix", PowerShell: "powershell"}
	if _, err := system.ShortcutWrite(request); err == nil {
		t.Error("闸门关着时 ShortcutWrite 没有如实回错")
	} else if !strings.Contains(err.Error(), install.EnvAllowShortcut) {
		t.Errorf("捷径闸门关着的错误没有点名环境变量：%v", err)
	}
	half := install.System(install.SystemOptions{GateEnv: func(name string) string {
		if name == install.EnvAllowShortcut {
			return "1"
		}
		return ""
	}})
	if _, err := half.ShortcutWrite(request); err == nil {
		t.Error("只开捷径闸门时 ShortcutWrite 竟然不报错（= 会真起 powershell）")
	} else if !strings.Contains(err.Error(), install.EnvAllowSubprocess) {
		t.Errorf("只开捷径闸门时没有点名子进程那道：%v", err)
	}
	if _, statErr := os.Stat(request.Link); statErr == nil {
		t.Error("闸门没开全却真的落了 .lnk 文件")
	}

	if calls := install.WriteCalls(); calls != 0 {
		t.Errorf("闸门关着却写了 %d 次盘（落痕哨兵）", calls)
	}
	if calls := install.ExternalCalls(); calls != 0 {
		t.Errorf("闸门关着却起了 %d 个进程（落痕哨兵）", calls)
	}
	if calls := install.ShortcutCalls(); calls != 0 {
		t.Errorf("闸门关着却建了 %d 条捷径（落痕哨兵）", calls)
	}
}

func TestGateClosedBusinessLayerSaysNotExecuted(t *testing.T) {
	install.ResetSentinels()
	closed := func(string) string { return "" }
	system := install.System(install.SystemOptions{GateEnv: closed})

	if runtime, err := install.FindRuntime(system, ""); err == nil {
		t.Errorf("闸门关着时 FindRuntime 竟然回了运行时：%q", runtime)
	} else if !install.IsGateClosed(err) {
		t.Errorf("闸门关着时 FindRuntime 回的不是闸门错误：%v", err)
	} else if !strings.Contains(err.Error(), install.EnvAllowSubprocess) {
		t.Errorf("闸门关着时 FindRuntime 的错误没有点名环境变量：%v", err)
	}

	if ok, output := install.EngineVerifyInstall(system, t.TempDir(), 120); ok {
		t.Error("闸门关着时 EngineVerifyInstall 竟然回了 true")
	} else if !strings.Contains(output, "安装后自检未执行（闸门未开："+install.EnvAllowSubprocess+"=1）") {
		t.Errorf("自检的子进程闸门关着时措辞不对：%q", output)
	}
	if ok, output := install.ClientVerifyInstall(system, t.TempDir(), 300, nil); ok {
		t.Error("闸门关着时 ClientVerifyInstall 竟然回了 true")
	} else if !strings.Contains(output, install.EnvAllowSubprocess) {
		t.Errorf("自检的子进程闸门关着时措辞没有点名它：%q", output)
	}

	// deployfix-jiuwen 的品牌行也必须能通过装后自检。
	root := t.TempDir()
	exe := filepath.Join(root, "app", "DeployFix", "DeployFix.exe")
	if err := os.MkdirAll(filepath.Dir(exe), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exe, []byte("fixture"), 0o755); err != nil {
		t.Fatal(err)
	}
	manifestText, err := pyjson.Serialize(pyjson.NewObjectFrom(pyjson.F("exe", exe)))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "install.json"), []byte(manifestText), 0o644); err != nil {
		t.Fatal(err)
	}
	runner := func(_ string, args []string, _ int) (int, string) {
		if len(args) == 1 && args[0] == "version" {
			return 0, "deployfix-jiuwen v1.0.0"
		}
		return 0, `[{"name":"nginx"},{"name":"redis"}]`
	}
	opened := install.System(install.SystemOptions{GateEnv: func(string) string { return "1" }})
	if ok, output := install.ClientVerifyInstall(opened, root, 60, runner); !ok {
		t.Fatalf("新品牌的装后自检没有通过：%s", output)
	}

	bundle := filepath.Join(t.TempDir(), "engine")
	if mkErr := os.MkdirAll(bundle, 0o755); mkErr != nil {
		t.Fatalf("造样例分发包失败：%v", mkErr)
	}
	_, err = install.EngineInstall(system, bundle, install.EngineInstallOptions{
		Root: filepath.Join(t.TempDir(), "inst"), Runtime: "/usr/bin/python3", Verify: true})
	if err == nil {
		t.Fatal("闸门关着时 EngineInstall 竟然没报错")
	}
	for _, forbidden := range []string{"分发包不存在", "已存在且不是本安装器的目录", "安装后自检失败"} {
		if strings.Contains(err.Error(), forbidden) {
			t.Errorf("闸门关着时落进了「试过了但失败」的形状（%q）：%v", forbidden, err)
		}
	}
	// 客户端那一半：源目录里真放一个 `DeployFix`（否则会先撞"找不到安装源"）。
	source := filepath.Join(t.TempDir(), "payload")
	if mkErr := os.MkdirAll(source, 0o755); mkErr != nil {
		t.Fatalf("造样例产物目录失败：%v", mkErr)
	}
	if writeErr := os.WriteFile(filepath.Join(source, "DeployFix"), []byte("\x7fELF"), 0o755); writeErr != nil {
		t.Fatalf("造样例产物失败：%v", writeErr)
	}
	_, clientErr := install.ClientInstall(system, source, install.ClientInstallOptions{
		Root: filepath.Join(t.TempDir(), "inst"), Verify: true, Timeout: 300})
	if clientErr == nil {
		t.Fatal("闸门关着时 ClientInstall 竟然没报错")
	}
	if !strings.Contains(clientErr.Error(), install.EnvAllowWrite) {
		t.Errorf("闸门关着时 ClientInstall 的错误没有点名写闸门：%v", clientErr)
	}
	for _, forbidden := range []string{"找不到安装源", "已存在且不是本安装器的目录", "安装后自检失败"} {
		if strings.Contains(clientErr.Error(), forbidden) {
			t.Errorf("闸门关着时落进了「试过了但失败」的形状（%q）：%v", forbidden, clientErr)
		}
	}

	if calls := install.WriteCalls(); calls != 0 {
		t.Errorf("闸门关着却写了 %d 次盘（落痕哨兵）", calls)
	}
}

func TestGateOpenUsesInjectedFakes(t *testing.T) {
	openEnv := func(string) string { return "1" }
	if install.GateClosedWrite(openEnv) || install.GateClosedSubprocess(openEnv) {
		t.Fatal("闸门开着却仍报关着")
	}
	if !install.GateClosedWrite(func(string) string { return "" }) {
		t.Fatal("闸门关着却没报关着")
	}
	install.ResetSentinels()
	fake := newInsFake(gateCase())
	engine := fake.deps()
	manifest, err := install.EngineInstall(engine, "/proj/dist/engine", install.EngineInstallOptions{
		Root: "/home/tester/inst", Runtime: "/usr/bin/python3", Verify: true})
	if err != nil {
		t.Fatalf("闸门开着时 EngineInstall 不该报错：%v", err)
	}
	if fake.modes["/home/tester/inst/deployfix"] != 0o755 {
		t.Errorf("启动器没有被 chmod 0755：%v", fake.modes)
	}
	if fake.files["/home/tester/inst/install.json"] == "" {
		t.Errorf("闸门开着时清单没写进注入的文件系统：%v", len(fake.files))
	}
	if pyStrOfInstall(manifest, "root") != "/home/tester/inst" {
		t.Errorf("清单里的 root 不对：%v", manifest)
	}
	if calls := install.WriteCalls(); calls != 0 {
		t.Errorf("假件不该动生产哨兵：%d", calls)
	}
	if calls := install.ExternalCalls(); calls != 0 {
		t.Errorf("假件不该动生产哨兵：%d", calls)
	}
}

func TestNotMigratedRegistryIsHonest(t *testing.T) {
	names := install.NotMigratedFunctions()
	if len(names) == 0 {
		t.Fatal("未迁移清单是空的 —— 要么真迁完了，要么登记表被静默清空了")
	}
	for _, want := range []string{
		"win_setup.unregister_arp（`client_installer.uninstall` 在 Windows 上调它）",
	} {
		if !strings.Contains(install.NotMigratedNames(), want) {
			t.Errorf("未迁移登记少了这一条：%s", want)
		}
	}
	for _, gone := range []string{
		"client_installer._make_shortcut / _shortcut_paths / desktop_dir",
		"installer.provision_runtime_with_uv",
		"client_installer.install 的 `shortcut=True` 分支（`result.shortcuts`）",
		"installer.main / client_installer.main",
	} {
		if strings.Contains(install.NotMigratedNames(), gone) {
			t.Errorf("这一条已经落地了，还留在未迁移登记里（假账）：%s", gone)
		}
	}
	if install.NotMigratedIsEmpty() {
		t.Errorf("NotMigratedIsEmpty() 说归零了，但表里还有 %d 项", len(names))
	}
	fakeDeps := newInsFake(gateCase()).deps()
	_, err := install.EngineInstall(fakeDeps, "/proj/dist/engine", install.EngineInstallOptions{
		Root: "/home/tester/inst", Runtime: "/usr/bin/python3", FromUV: true, Verify: false})
	if err == nil {
		t.Error("`--from-uv` 在假件里竟然回了成功（= 静默假成功）")
	} else if install.IsNotMigrated(err) {
		t.Errorf("`--from-uv` 已经落地了，不该再报未迁移：%v", err)
	} else if !strings.Contains(err.Error(), "uv") {
		t.Errorf("`--from-uv` 的失败没有说清是 uv 那条路：%v", err)
	}
	shortcutResult, err := install.ClientInstall(fakeDeps, "/proj/dist/DeployFix",
		install.ClientInstallOptions{Root: "/home/tester/inst", Shortcut: true,
			Verify: false, Timeout: 300})
	if err != nil {
		t.Errorf("非 Windows 上 `shortcut=True` 参考实现只 say 一句、不该报错：%v", err)
	} else if shortcutResult != nil && len(shortcutResult.Shortcuts) != 0 {
		t.Errorf("非 Windows 上不该建出快捷方式：%v", shortcutResult.Shortcuts)
	}
	winCase := gateCase()
	winMachine := pyjson.NewObjectFrom(
		pyjson.F("platform", "win32"), pyjson.F("osname", "nt"),
		pyjson.F("home", "/home/tester"))
	winCase.Set("machine", winMachine)
	winDeps := newInsFake(winCase).deps()
	winResult, err := install.ClientInstall(winDeps, "/proj/dist/DeployFix",
		install.ClientInstallOptions{Root: "/home/tester/inst", Shortcut: true,
			Verify: false, Timeout: 300})
	if err != nil {
		t.Errorf("Windows 上找不到 PowerShell 时参考实现只是跳过：%v", err)
	} else if winResult != nil && len(winResult.Shortcuts) != 0 {
		t.Errorf("没有 PowerShell 却建出了快捷方式：%v", winResult.Shortcuts)
	}
	nested := &install.NotMigratedError{Function: "x", Depends: "y", Why: "z"}
	wrapped := wrappedInstallError{nested}
	if !install.IsNotMigrated(wrapped) {
		t.Error("IsNotMigrated 认不出被包起来的未迁移错误")
	}
}

type wrappedInstallError struct{ inner error }

func (e wrappedInstallError) Error() string { return e.inner.Error() }
func (e wrappedInstallError) Unwrap() error { return e.inner }

func TestNoPathOrRegistryWrites(t *testing.T) {
	engineReadme := install.EngineReadme("/home/tester/inst", "/usr/bin/python3")
	if !strings.Contains(engineReadme, "没有写进 PATH（有意为之") {
		t.Error("engine README 没有那句「不写 PATH」的说明")
	}
	if !strings.Contains(engineReadme, "想全局可用，自己执行（示例）") {
		t.Error("engine README 不是「只给命令」的措辞")
	}
	clientReadme := install.ClientReadme("/home/tester/inst",
		"/home/tester/inst/app/DeployFix/DeployFix", "/home/tester/.deployfix", false)
	if !strings.Contains(clientReadme, "本程序**不写注册表、不改 PATH、不装服务、不开机自启**") {
		t.Error("client README 没有「不写注册表 / 不改 PATH」的说明")
	}
	_, clientUninstallSH := install.ClientUninstallScript(false, false,
		"/x/DeployFix", "/usr/bin/python3", "/x")
	_, clientUninstallCMD := install.ClientUninstallScript(true, false,
		`C:\x\DeployFix`, `C:\Python\python.exe`, `C:\x`)
	for name, text := range map[string]string{
		"engine launcher sh":   install.EngineLauncherSH("/usr/bin/python3"),
		"engine launcher cmd":  install.EngineLauncherCMD("/usr/bin/python3"),
		"engine uninstall":     install.EngineUninstallScript("/usr/bin/python3"),
		"client launcher sh":   install.ClientLauncherSH("DeployFix", "DeployFix"),
		"client launcher cmd":  install.ClientLauncherCMD("DeployFix", "DeployFix"),
		"client uninstall sh":  clientUninstallSH,
		"client uninstall cmd": clientUninstallCMD,
	} {
		for _, forbidden := range []string{"setx ", "PATH=%PATH%", "reg add", "HKEY_"} {
			if strings.Contains(text, forbidden) {
				t.Errorf("%s 里有 PATH / 注册表写入动作（违反 D4）：%q", name, forbidden)
			}
		}
	}
	for _, field := range install.Constants().Fields() {
		upper := strings.ToUpper(field.Key)
		if strings.Contains(upper, "REGISTRY") || strings.Contains(upper, "SETX") {
			t.Errorf("常量表里出现了 PATH / 注册表相关的项：%s", field.Key)
		}
	}
	// 源码层：本层不许有环境写入 / 直接起进程 / 注册表调用。
	dir := installPackageDir(t)
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("读包目录失败：%v", err)
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") ||
			strings.HasSuffix(entry.Name(), "_test.go") {
			continue
		}
		data, readErr := os.ReadFile(filepath.Join(dir, entry.Name()))
		if readErr != nil {
			t.Fatalf("读 %s 失败：%v", entry.Name(), readErr)
		}
		text := string(data)
		for _, forbidden := range []string{"os.Setenv(", "os/exec", "golang.org/x/sys/windows/registry",
			"HKEY_", "winreg"} {
			if strings.Contains(text, forbidden) {
				t.Errorf("%s 里出现了 %q（本层不写 PATH / 不碰注册表 / 不起进程）", entry.Name(), forbidden)
			}
		}
	}
}

// installPackageDir 按本测试文件的位置推包目录（`internal/install`）。
func installPackageDir(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("无法定位源码路径")
	}
	return filepath.Dir(file)
}

func gateCase() *pyjson.Object {
	files := pyjson.NewObjectFrom(
		pyjson.F("/proj/dist/engine/bundle.json", `{"version": "9.9.9"}`),
		pyjson.F("/usr/bin/python3", ""),
		pyjson.F("/proj/dist/DeployFix/DeployFix", "\x7fELF"),
		pyjson.F("/proj/dist/DeployFix/client-bundle.json", `{"version": "9.9.9"}`),
	)
	clientTarget := []any{
		"/home/tester/inst/README.txt", "/home/tester/inst/app",
		"/home/tester/inst/app/DeployFix", "/home/tester/inst/app/DeployFix/DeployFix",
		"/home/tester/inst/app/DeployFix/client-bundle.json",
		"/home/tester/inst/deployfix", "/home/tester/inst/install.json",
		"/home/tester/inst/install.log", "/home/tester/inst/uninstall.sh",
	}
	fs := pyjson.NewObjectFrom(
		pyjson.F("dirs", []any{"/proj/dist/engine", "/proj/dist/DeployFix"}),
		pyjson.F("files", files),
		pyjson.F("glob", []any{
			[]any{"/proj/dist/engine", "*", []any{"/proj/dist/engine/bundle.json"}},
			[]any{"/proj/dist/DeployFix", "*", []any{
				"/proj/dist/DeployFix/DeployFix", "/proj/dist/DeployFix/client-bundle.json"}},
			[]any{"/home/tester/inst", "*", clientTarget},
			[]any{"/home/tester/inst/app", "client-bundle.json",
				[]any{"/home/tester/inst/app/DeployFix/client-bundle.json"}},
		}),
	)
	runs := pyjson.NewObjectFrom(
		pyjson.F("/usr/bin/python3 -c import sys;print('%d.%d' % sys.version_info[:2])",
			pyjson.NewObjectFrom(pyjson.F("rc", 0), pyjson.F("stdout", "3.12"))),
		pyjson.F("/usr/bin/python3 -m deployfix version",
			pyjson.NewObjectFrom(pyjson.F("rc", 0),
				pyjson.F("stdout", "妙手（DeployFix）v9.9.9\n"))),
	)
	return pyjson.NewObjectFrom(
		pyjson.F("env", pyjson.NewObjectFrom(pyjson.F("HOME", "/home/tester"))),
		pyjson.F("machine", pyjson.NewObjectFrom(
			pyjson.F("platform", "linux"), pyjson.F("osname", "posix"),
			pyjson.F("executable", "/usr/bin/python3"),
			pyjson.F("home", "/home/tester"))),
		pyjson.F("fs", fs),
		pyjson.F("runs", runs),
	)
}

// pyStrOfInstall 取保序对象里的文本字段（测试小助手）。
func pyStrOfInstall(obj *pyjson.Object, key string) string {
	if obj == nil {
		return ""
	}
	value, _ := obj.Get(key)
	text, _ := value.(string)
	return text
}

func TestClientLauncherVBSUsesShowNormal(t *testing.T) {
	text := install.ClientLauncherVBS("DeployFix", "DeployFix.exe")
	if !strings.Contains(text, "shell.Run q & target & q, 1, False") {
		t.Fatalf("启动器 VBS 必须用 SW_SHOWNORMAL(1)：0=SW_HIDE 会让 WebView2 的 controller "+
			"建在不可见窗口上、页面永不合成（真机症状：双击没反应 / 托盘叫回来全白）。实际：%q", text)
	}
	if strings.Contains(text, "q, 0, False") {
		t.Fatalf("启动器里不许再有 SW_HIDE 样式（v0.56.178 的根因）：%q", text)
	}
}
