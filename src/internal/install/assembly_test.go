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

// 装配守卫（每个新包两条，逐项点名）——
// 一个注入点没接上就是**假判据**（缺 `FS` 的写面等于安装根本没落盘、缺 `ZIP` 解不开分发包、
// 缺 `Run` 探不出运行时也做不了装后自检、缺 `Executable`/`Frozen` 卸载脚本会写出
// v0.37.0 那个**假成功**的命令），所以这里既钉"全接上"，也钉"少一个必须点名 panic"
// （§10.4 第 69 条）。

// TestSystemHasEveryInjectionPoint 生产装配 20 项逐项非 nil。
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
		// 第十七条轨道：`BundleForm`（读分发包的**形态** —— 它是一条**可空缝**：金标那份
		// 装配置空 ⇒ 老路径零额外调用；生产装配必须接上，否则 Go 引擎包会被当成 Python 包去找 Python）。
		{"BundleForm", system.BundleForm},
		// v0.56.183：`WipeNotice`（覆盖安装会删掉什么 —— 同样是一条**可空缝**：金标那份
		// 装配置空 ⇒ 老路径零额外调用；生产装配必须接上，否则 --dry-run 又说不出会删什么）。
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

// TestRequireNamesEveryMissingPoint 逐项 drop → 必须 panic 且**点名那一个**。
//
// **值类型装箱进 `any` 之后不等于 nil**（§10.4 第 69 条）—— 所以这里必须在
// `Deps` 上直接置 nil 再判，不能走 `any` 中转。上面那张 `any` 表只用来钉
// "生产实现逐项非 nil"；**"少一个必须报"这条只能靠直接置 nil**。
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

// TestGateConstantsAreFamilyAndDistinct 本层的闸门命名家族与互不同名。
//
//   - 写盘那道是**本层新增**的名字（与 selfcheck / deps / release / linux_package /
//     packaging 那些**都不同名** —— 撞名 = 用户开一道连带开了另一道）；
//   - **捷径那道也是本层新增**（第十二批 V 轨：桌面/开始菜单与安装根是两种机器状态），
//     它与写盘那道、以及全仓库既有的闸门（见下面 `others` 表）**都不同名**；
//   - 子进程那道与 intake / compose / reuse / envfingerprint / sandbox / tools / verify /
//     k8senv / selfcheck / deps / release / linux_package / packaging **逐字节相同**
//     （子进程原语是共用的那一套，重写一个名字就是判据分叉）；
//   - **本层仍然没有网络闸门**：`--from-uv`（真出网）的下载发生在 `uv` 子进程里面，
//     与"起子进程"**不可分** ⇒ 它挂的是子进程那道；凭空再加一道网络闸门就是假的"已防护"
//     （§10.4 第 176 条：能分开的才分开，分不开的不许造）。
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

// TestGateClosedNeverTouchesPrimitives 闸门**关着**时两道原语都不许碰机器。
//
// **判据是落痕哨兵**：把闸门判定从生产原语上摘掉，这条立刻红；而它红的时候
// **不会真的碰到机器**（哨兵在真写盘 / 真起进程之前就 +1）。
func TestGateClosedNeverTouchesPrimitives(t *testing.T) {
	install.ResetSentinels()
	system := install.System(install.SystemOptions{GateEnv: func(string) string { return "" }})
	root := t.TempDir()

	// ① 写盘原语：一个字节都不落盘。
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

	// ② 子进程原语：一个进程都不起。
	if _, err := system.Run([]string{"python3", "-c", "x"}, install.RunOptions{}); err == nil {
		t.Error("闸门关着时 Run 没有如实回错")
	} else if !strings.Contains(err.Error(), install.EnvAllowSubprocess) {
		t.Errorf("子进程闸门关着的错误没有点名环境变量：%v", err)
	}

	// ③ 建捷径原语（第十二批 V 轨）：**跨层两道闸门**都必须点得上名。
	//
	// ③.1 两道都关着 → 先点名的是**捷径那道**（它才是这一层新守的那件事）；
	request := install.ShortcutRequest{Where: "桌面", Link: filepath.Join(root, "x.lnk"),
		Exe: "/opt/DeployFix/DeployFix", Target: "/opt/DeployFix", PowerShell: "powershell"}
	if _, err := system.ShortcutWrite(request); err == nil {
		t.Error("闸门关着时 ShortcutWrite 没有如实回错")
	} else if !strings.Contains(err.Error(), install.EnvAllowShortcut) {
		t.Errorf("捷径闸门关着的错误没有点名环境变量：%v", err)
	}
	// ③.2 **只开捷径闸门**（子进程那道仍关）→ 必须点名**另一道**，且零落点
	//     （§10.4 第 176 条："只开本层"必须点名另一道 + 零落点）。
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

// TestGateClosedBusinessLayerSaysNotExecuted 两道闸门在**业务层**的措辞：
// 进门第一步如实回"未执行（闸门未开：…=1）"，**不是**"找不到可用的 Python" /
// "安装后自检失败" 那个形状。
//
// 这一条比原语那一层更接近用户看到的东西：用户敲的是"安装"，而参考实现在
// "探不到 Python" 时的文案是**让用户去装 Python** —— 那正是闸门关着时最不该给出的结论。
func TestGateClosedBusinessLayerSaysNotExecuted(t *testing.T) {
	install.ResetSentinels()
	closed := func(string) string { return "" }
	system := install.System(install.SystemOptions{GateEnv: closed})

	// ① 探运行时：回闸门错误，不吞成"找不到可用的 Python"。
	if runtime, err := install.FindRuntime(system, ""); err == nil {
		t.Errorf("闸门关着时 FindRuntime 竟然回了运行时：%q", runtime)
	} else if !install.IsGateClosed(err) {
		t.Errorf("闸门关着时 FindRuntime 回的不是闸门错误：%v", err)
	} else if !strings.Contains(err.Error(), install.EnvAllowSubprocess) {
		t.Errorf("闸门关着时 FindRuntime 的错误没有点名环境变量：%v", err)
	}

	// ② 装后自检：文案逐字是"安装后自检未执行（闸门未开：…）"。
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

	// ③ 整条安装：`EngineInstall` 必然失败，且**不是**那几种"试过了但失败"的结论。
	// 分发包得**真的存在**（否则会先撞"分发包不存在" —— 那是另一条真判断）。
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

// TestGateOpenUsesInjectedFakes 闸门**开着**时走的是注入的原语（证明闸门不是写死的）。
//
// 注入的是**假件**：真写用户目录 / 真起子进程都是事故原型（§10.4 第 55 条），
// 所以这里只断言"假件被走到了"与"读写真的落在假件里"—— 生产哨兵仍然恒 0。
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
	// 写面也真的落在**假件**里（真盘上一个字节都没有）。
	if calls := install.WriteCalls(); calls != 0 {
		t.Errorf("假件不该动生产哨兵：%d", calls)
	}
	if calls := install.ExternalCalls(); calls != 0 {
		t.Errorf("假件不该动生产哨兵：%d", calls)
	}
}

// TestNotMigratedRegistryIsHonest 未迁移登记是**响亮**的、可断言的。
//
// **第十二批 V 轨改了两条**（这张表**变短**了，方向是销账而不是变长）：
// `_make_shortcut` 家族与 `provision_runtime_with_uv` 都已落地 ⇒ 它们**不许**再出现在
// 登记表里（还留着就是假账：下一轮接手的人会以为那两件事没人做）；
// 两条新入口的"响亮"改由**闸门**保证（闸门关着时是"未执行（闸门未开：…）"，
// 不是"未迁移"，也不是静默成功）。
func TestNotMigratedRegistryIsHonest(t *testing.T) {
	names := install.NotMigratedFunctions()
	if len(names) == 0 {
		t.Fatal("未迁移清单是空的 —— 要么真迁完了，要么登记表被静默清空了")
	}
	for _, want := range []string{
		// **订正（第六批合并轮）**：`win_setup.unregister_arp` 这一条**仍在表里**，
		// 但语义从"功能没迁"变成"**装配缺省**" —— 真实现已在 `internal/install/win/arp.go`，
		// 由调用方装配注入（`win.System` 的 `wireParentUnregisterARP`；父层直接 import 会成环）。
		// 这里断言的是**那句装配缺省仍然是响亮的**，而不是"这个功能还没写"。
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
		// **第十七批 T1/T2 轨销账**：两个 CLI 进程入口已落地
		// （`src/cmd/deployfix-installer` / `deployfix-client-installer`）⇒
		// 这一条**不许**再留在登记表里（留着就是反过来把"已经能用"说成"没接"）。
		"installer.main / client_installer.main",
	} {
		if strings.Contains(install.NotMigratedNames(), gone) {
			t.Errorf("这一条已经落地了，还留在未迁移登记里（假账）：%s", gone)
		}
	}
	if install.NotMigratedIsEmpty() {
		t.Errorf("NotMigratedIsEmpty() 说归零了，但表里还有 %d 项", len(names))
	}
	// 两条新入口的"响亮"：**闸门关着时**如实回"未执行（闸门未开：…）"。
	//
	// **必须走注入的假件**（`newInsFake`）：生产 `System(...)` 在闸门开着时会
	// **真起子进程**（探 Python 版本）—— 那是本机事故原型（§10.4 第 55 条），
	// 单测里一次都不许发生。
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
	// 非 Windows 上 `shortcut=True` 照参考实现只 say 一句（不报错、不建任何东西）。
	shortcutResult, err := install.ClientInstall(fakeDeps, "/proj/dist/DeployFix",
		install.ClientInstallOptions{Root: "/home/tester/inst", Shortcut: true,
			Verify: false, Timeout: 300})
	if err != nil {
		t.Errorf("非 Windows 上 `shortcut=True` 参考实现只 say 一句、不该报错：%v", err)
	} else if shortcutResult != nil && len(shortcutResult.Shortcuts) != 0 {
		t.Errorf("非 Windows 上不该建出快捷方式：%v", shortcutResult.Shortcuts)
	}
	// Windows 平台那一半：假件里 `which("powershell")` / `which("pwsh")` 都是空 ⇒
	// 照参考实现"找不到 PowerShell：跳过快捷方式"（**不是**未迁移、也不是假装建好了）。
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

// TestNoPathOrRegistryWrites D4 的**正面断言**：
// 本层**不写 PATH、不改注册表** —— 它只在 README 里给"你自己去做"的可复制命令。
//
// 两条证据：
//
//	① **文本层**：README 里出现的是"自己执行（示例）"这种**只给命令**的措辞，
//	   启动器 / 卸载脚本本身**不含**任何 PATH 写入动作；
//	② **源码层**：这一层没有 `os.Setenv` / `os/exec` / Windows 注册表调用
//	   （子进程只能从 `internal/proc` 起，另有全仓库守卫）。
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

// gateCase 造一份"闸门开着时走注入假件"的最小用例（与金标同形）。
//
// 同时带上**引擎分发包**与**客户端产物**两套（两条安装路径都要能用假件跑一遍）。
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

// TestClientLauncherVBSUsesShowNormal 钉住启动器 VBS 的窗口样式（v0.56.178 真机缺陷）。
//
// 用户原话：「在windows开始菜单中搜出来的deployfix双击后不打开页面，手动在托盘打开页面之后
// 也是全白完全不显示页面」。两个症状同源：`DeployFix.vbs` 用 `shell.Run(…, 0, False)`
// （`SW_HIDE`）起进程 ⇒ 本进程首个 `ShowWindow` 被 STARTUPINFO 改写 ⇒ `go-webview2` 在
// 「窗口还不可见」那一刻建了 WebView2 controller ⇒ Chromium 认定
// `document.visibilityState == "hidden"` 并**永不合成画面**（在进程内怎么补 ShowWindow 都
// 救不回来，实测过两条路）。
//
// 真机判据（2026-12-03，同一份 exe）：VBS 样式 0 ⇒ `visibilityState` 恒 `hidden`、截图全白；
// 样式 1 ⇒ `visible` 且界面完整渲染。
//
// 为什么样式 1 不会"闪黑窗"：客户端 exe 是 `-H=windowsgui`（GUI 子系统），**根本没有控制台**
// 可闪 —— 老注释里"0 = 隐藏控制台"的说法是从 pywebview/PyInstaller 那个时代抄过来的，那时
// 参数确实是为了藏控制台。
//
// 参考实现保留 0（pywebview 那条路没有 controller 建在不可见窗口上的问题），差异登记在
// `src/testdata/golden/install/allowed_differences.json`。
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
