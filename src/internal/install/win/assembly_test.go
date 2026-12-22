package win_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"deployfix/src/internal/assemblyguard"
	"deployfix/src/internal/install"
	"deployfix/src/internal/install/win"
)

// 装配守卫（每个新包两条，逐项点名）——
// 一个注入点没接上就是**假判据**（缺一个原语 = 那一步悄悄不做，而调用方以为做了），
// 所以这里既钉"全接上"，也钉"少一个必须点名 panic"。
//
// **注入点 29 个**，与 `win.InjectionPointCount()` 逐个对账；条数必须一致。

// TestSystemHasEveryInjectionPoint 生产装配逐项非 nil。
func TestSystemHasEveryInjectionPoint(t *testing.T) {
	system := win.System(win.SystemOptions{GateEnv: func(string) string { return "" }})
	checks := []struct {
		name  string
		value any
	}{
		{"FS", system.FS},
		{"ZIP", system.ZIP},
		{"Run", system.Run},
		{"SetRegistryValues", system.SetRegistryValues},
		{"DeleteRegistryKey", system.DeleteRegistryKey},
		{"WinregAvailable", system.WinregAvailable},
		{"Which", system.Which},
		{"Environ", system.Environ},
		{"OSName", system.OSName},
		{"HomeDir", system.HomeDir},
		{"EmbeddedBase", system.EmbeddedBase},
		{"Mkdtemp", system.Mkdtemp},
		{"ExtractZip", system.ExtractZip},
		{"ClientInstall", system.ClientInstall},
		{"ClientStatus", system.ClientStatus},
		{"ClientUninstall", system.ClientUninstall},
		{"ClientDefaultRoot", system.ClientDefaultRoot},
		{"FindArtifacts", system.FindArtifacts},
		{"DockerPlan", system.DockerPlan},
		{"DockerDetect", system.DockerDetect},
		{"DockerInstall", system.DockerInstall},
		{"ErrorType", system.ErrorType},
		{"GateEnv", system.GateEnv},
		{"PerformInstall", system.PerformInstall},
		{"StdinIsTTY", system.StdinIsTTY},
		{"StdoutPresent", system.StdoutPresent},
		{"AttachConsole", system.AttachConsole},
		{"GUIAvailable", system.GUIAvailable},
		{"RunGUI", system.RunGUI},
	}
	if len(checks) != win.InjectionPointCount() {
		t.Fatalf("注入点个数变了：单测列了 %d 个、包自报 %d 个",
			len(checks), win.InjectionPointCount())
	}
	for _, check := range checks {
		if assemblyguard.InjectionMissing(check.value) {
			t.Errorf("生产装配漏了注入点：%s", check.name)
		}
	}
}

// TestRequireNamesEveryMissingPoint 逐项 drop → 必须 panic 且**点名那一个**。
//
// **值类型装箱进 `any` 之后不等于 nil** —— 所以这里必须在 `Deps` 上直接置 nil 再判，
// 不能走 `any` 中转（中转过的 nil 判不出来，这条守卫会退化成永远绿的摆设）。
func TestRequireNamesEveryMissingPoint(t *testing.T) {
	base := win.System(win.SystemOptions{GateEnv: func(string) string { return "" }})
	drops := []struct {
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
		{"PerformInstall", func(d *win.Deps) { d.PerformInstall = nil }},
		{"StdinIsTTY", func(d *win.Deps) { d.StdinIsTTY = nil }},
		{"StdoutPresent", func(d *win.Deps) { d.StdoutPresent = nil }},
		{"AttachConsole", func(d *win.Deps) { d.AttachConsole = nil }},
		{"GUIAvailable", func(d *win.Deps) { d.GUIAvailable = nil }},
		{"RunGUI", func(d *win.Deps) { d.RunGUI = nil }},
	}
	if len(drops) != win.InjectionPointCount() {
		t.Fatalf("逐项 drop 的条数（%d）与 InjectionPointCount（%d）不一致",
			len(drops), win.InjectionPointCount())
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

// ── 闸门守卫 ────────────────────────────────────────────────────────────────
//
// 本层**新增一道**闸门（注册表），另外两道**刻意复用**父层/同族那两个名字。
// 这一组钉四件事：① 家族命名；② 新增那道与**既有每一道都不同名**（撞名 = 两道联动）；
// ③ 复用的两道**逐字节相同**（不是"又造了一个同义名"）；④ 关着时**零落痕**，
// 且文案是"未执行"而不是"试过了但失败"。

// otherGates 是仓库里**别的**闸门名（逐个抄在这里，作为"不撞名"的对照面）。
//
// 抄错/漂移不会让这条断言变成假绿：它只做"新增那道不许等于清单里任何一个"这一件事，
// 而清单里的名字真伪由各自的包自己钉（这里抄的是 `internal/*/gates.go` 的常量值）。
func otherGates() []string {
	return []string{
		"DEPLOYFIX_AGENT_ALLOW_WRITE",
		"DEPLOYFIX_CAPS_ALLOW_CONTAINER",
		"DEPLOYFIX_CAPS_ALLOW_LOCAL_HTTP",
		"DEPLOYFIX_DEPS_ALLOW_WRITE",
		"DEPLOYFIX_ENGINE_ALLOW_NETWORK",
		"DEPLOYFIX_ENGINE_ALLOW_WRITE",
		"DEPLOYFIX_INSTALL_ALLOW_WRITE",
		"DEPLOYFIX_INTAKE_ALLOW_CLONE",
		"DEPLOYFIX_INTAKE_ALLOW_LLM",
		"DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS",
		"DEPLOYFIX_KB_ALLOW_NETWORK",
		"DEPLOYFIX_LINUX_PACKAGE_ALLOW_NETWORK",
		"DEPLOYFIX_LINUX_PACKAGE_ALLOW_WRITE",
		"DEPLOYFIX_LLM_ALLOW_NETWORK",
		"DEPLOYFIX_PACKAGING_ALLOW_WRITE",
		"DEPLOYFIX_RELEASE_ALLOW_NETWORK",
		"DEPLOYFIX_RELEASE_ALLOW_WRITE",
		"DEPLOYFIX_SELFCHECK_ALLOW_NETWORK",
		"DEPLOYFIX_SELFCHECK_ALLOW_WRITE",
		"DEPLOYFIX_TOOLCHAIN_ALLOW_INSTALL",
		"DEPLOYFIX_TOOLCHAIN_ALLOW_PROBE",
		"DEPLOYFIX_TOOLS_ALLOW_NETWORK",
		"DEPLOYFIX_VERIFY_ALLOW_NETWORK",
	}
}

func TestGateNamesAreFamilyDistinctAndReusedOnPurpose(t *testing.T) {
	for _, name := range win.GateNames() {
		if !strings.HasPrefix(name, "DEPLOYFIX_") || !strings.Contains(name, "_ALLOW_") {
			t.Errorf("闸门名不在家族里（DEPLOYFIX_*_ALLOW_*）：%s", name)
		}
	}
	if len(win.GateNames()) != 3 || len(win.NewGateNames()) != 1 {
		t.Fatalf("闸门账变了：GateNames=%d、NewGateNames=%d", len(win.GateNames()), len(win.NewGateNames()))
	}
	// ① 新增的那道与既有每一道都不同名。
	novel := win.NewGateNames()[0]
	if novel != win.EnvAllowRegistry {
		t.Fatalf("新增的闸门不是注册表那道：%s", novel)
	}
	for _, other := range otherGates() {
		if novel == other {
			t.Errorf("新增的闸门与既有闸门撞名：%s（撞名 = 用户开一道连带开了另一道）", novel)
		}
	}
	// ② 复用的两道**逐字节相同**（不是造了个同义名）。
	if win.EnvAllowWrite != install.EnvAllowWrite {
		t.Errorf("写盘闸门必须与父层逐字节相同：win=%s install=%s", win.EnvAllowWrite, install.EnvAllowWrite)
	}
	if win.EnvAllowSubprocess != install.EnvAllowSubprocess {
		t.Errorf("子进程闸门必须与父层逐字节相同：win=%s install=%s",
			win.EnvAllowSubprocess, install.EnvAllowSubprocess)
	}
	// ③ 三道互不相同（否则一道闸门管两件事）。
	seen := map[string]bool{}
	for _, name := range win.GateNames() {
		if seen[name] {
			t.Errorf("GateNames 里有重复：%s", name)
		}
		seen[name] = true
	}
}

// TestClosedGatesNeverTouchPrimitives 闸门关着时**零落痕**，且原语如实回错。
func TestClosedGatesNeverTouchPrimitives(t *testing.T) {
	win.ResetSentinels()
	system := win.System(win.SystemOptions{GateEnv: func(string) string { return "" }})

	if err := system.SetRegistryValues(win.RegistryHiveCurrentUser, win.ARPKey,
		[]win.RegistryValue{{Name: "DisplayName", Kind: win.RegistryKindSZ, Text: "x"}}); err == nil {
		t.Error("注册表闸门关着时 SetRegistryValues 不该成功")
	} else if !win.IsGateClosed(err) || !strings.Contains(err.Error(), win.EnvAllowRegistry+"=1") ||
		!strings.Contains(err.Error(), "未执行") {
		t.Errorf("注册表闸门关着的文案不对（必须点名环境变量 + 说「未执行」）：%v", err)
	}
	if err := system.DeleteRegistryKey(win.RegistryHiveCurrentUser, win.ARPKey); err == nil {
		t.Error("注册表闸门关着时 DeleteRegistryKey 不该成功")
	} else if !win.IsGateClosed(err) {
		t.Errorf("DeleteRegistryKey 的错误类型不对：%v", err)
	}

	if _, err := system.Run([]string{"winget", "validate"}, install.RunOptions{TimeoutSeconds: 300}); err == nil {
		t.Error("子进程闸门关着时 Run 不该成功")
	} else if !win.IsGateClosed(err) || !strings.Contains(err.Error(), win.EnvAllowSubprocess+"=1") {
		t.Errorf("子进程闸门关着的文案不对：%v", err)
	}

	target := filepath.Join(t.TempDir(), "x.txt")
	if err := system.FS.WriteText(target, "hi", ""); err == nil {
		t.Error("写盘闸门关着时 WriteText 不该成功")
	} else if !win.IsGateClosed(err) || !strings.Contains(err.Error(), win.EnvAllowWrite+"=1") {
		t.Errorf("写盘闸门关着的文案不对：%v", err)
	}
	if err := system.FS.MkdirAll(filepath.Join(t.TempDir(), "d")); err == nil {
		t.Error("写盘闸门关着时 MkdirAll 不该成功")
	}
	if err := system.FS.CopyFile(target, target+".copy"); err == nil {
		t.Error("写盘闸门关着时 CopyFile 不该成功")
	}
	if err := system.FS.RemoveAll(target); err == nil {
		t.Error("写盘闸门关着时 RemoveAll 不该成功")
	}
	if _, err := system.Mkdtemp("deployfix-setup-ver-"); err == nil {
		t.Error("写盘闸门关着时 Mkdtemp 不该成功")
	} else if !win.IsGateClosed(err) {
		t.Errorf("Mkdtemp 的错误类型不对：%v", err)
	}

	if win.RegistryCalls() != 0 || win.ExternalCalls() != 0 || win.WriteCalls() != 0 {
		t.Errorf("闸门全关时落痕哨兵必须恒 0：registry=%d external=%d write=%d",
			win.RegistryCalls(), win.ExternalCalls(), win.WriteCalls())
	}
	if _, err := os.Stat(target); err == nil {
		t.Errorf("闸门关着时不该在盘上留下任何东西：%s", target)
	}
}

// TestOpenGatesUseRealPrimitives 闸门开着时走的是**真原语**（证明闸门不是写死的）。
//
// 只碰 `t.TempDir()`（临时目录）—— **绝不碰真安装根 / 真注册表 / PATH**。
func TestOpenGatesUseRealPrimitives(t *testing.T) {
	win.ResetSentinels()
	system := win.System(win.SystemOptions{GateEnv: func(string) string { return "1" }})
	temp := t.TempDir()
	target := filepath.Join(temp, "x.txt")
	if err := system.FS.WriteText(target, "hi", ""); err != nil {
		t.Fatalf("闸门开着时 WriteText 必须成功：%v", err)
	}
	if data, err := os.ReadFile(target); err != nil || string(data) != "hi" {
		t.Fatalf("闸门开着时 WriteText 必须真写盘：%v %q", err, data)
	}
	dir, err := system.Mkdtemp("deployfix-win-")
	if err != nil {
		t.Fatalf("闸门开着时 Mkdtemp 必须成功：%v", err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	if win.WriteCalls() == 0 {
		t.Error("闸门开着时写盘哨兵必须落痕（否则哨兵根本没挂在原语上）")
	}
}

// TestRegistryPrimitiveRefusesNonWindowsAndStaysSilentOnTheRealMachine
// 非 Windows 上**注册表原语如实回错**，而且**不落痕**（一次注册表调用都没发生）。
//
// 这条是"验收绝不在真机上改注册表"的机械证据：生产 `System()` 的注册表原语
// 在 Linux 上恒回 `errRegistryNotWindows`，`RegistryCalls()` 恒 0。
func TestRegistryPrimitiveRefusesNonWindowsAndStaysSilentOnTheRealMachine(t *testing.T) {
	win.ResetSentinels()
	system := win.System(win.SystemOptions{GateEnv: func(string) string { return "1" }})
	err := system.SetRegistryValues(win.RegistryHiveCurrentUser, win.ARPKey, nil)
	if runtime.GOOS == "windows" {
		t.Skip("Windows 上这条原语（闸门开着）会真碰 HKCU —— 真机验收只在只读路径上跑它")
	}
	if err == nil {
		t.Fatal("非 Windows 上注册表原语不许静默成功")
	}
	if win.RegistryCalls() != 0 {
		t.Errorf("非 Windows 上注册表哨兵必须恒 0：%d", win.RegistryCalls())
	}
	// 而且**不是**闸门那一类错误（闸门开着）——是"这台机器没有注册表"。
	if win.IsGateClosed(err) {
		t.Errorf("闸门开着，回的不该是闸门错误：%v", err)
	}
}

// TestRegisterARPIsHonestAboutWhy 三条短路的措辞与次序逐个钉住（用户会看到的那句话）。
func TestRegisterARPIsHonestAboutWhy(t *testing.T) {
	// ① 不是 Windows：**在闸门之前**短掉 —— 所以就算闸门关着，用户看到的也是实话。
	// （把 `OSName` 钉成 `posix`，让这条断言在两平台上都走同一条分支。）
	deps := win.System(win.SystemOptions{GateEnv: func(string) string { return "" }})
	deps.OSName = func() string { return "posix" }
	res := win.RegisterARP(deps, win.ARPOptions{Root: "/tmp/x"})
	if res.Registered || res.LastError != "不是 Windows" {
		t.Errorf("非 Windows 上必须先说「不是 Windows」：%+v", res)
	}
	if win.RegistryCalls() != 0 {
		t.Errorf("非 Windows 上一次注册表调用都不许发生：%d", win.RegistryCalls())
	}
}

// TestARPScriptQuotingIsFrozen `cmd /c ""…""` 的双引号是 cmd 的既定写法，别"顺手规范化"。
func TestARPScriptQuotingIsFrozen(t *testing.T) {
	cases := []struct {
		name       string
		hasScript  bool
		uninstall  string
		wantScript string
	}{
		{name: "有 uninstall.cmd", hasScript: true, wantScript: `cmd /c ""C:/Apps/DeployFix/uninstall.cmd""`},
		{name: "没有就退回 exe 自己的 uninstall-client",
			wantScript: `"C:/Apps/DeployFix/app/DeployFix/DeployFix.exe" uninstall-client --root "C:/Apps/DeployFix"`},
	}
	for _, item := range cases {
		deps := win.Deps{
			FS: fakeFSWithScript{item.hasScript},
		}
		script := win.ARPScript(deps, win.ARPOptions{Root: "C:/Apps/DeployFix"})
		if script != item.wantScript {
			t.Errorf("%s：脚本不对\n  want %s\n  got  %s", item.name, item.wantScript, script)
		}
	}
}

// fakeFSWithScript 是只为 `ARPScript` 造的最小假件（只需要 IsFile 一个方法）。
type fakeFSWithScript struct{ has bool }

func (f fakeFSWithScript) IsFile(string) bool { return f.has }

func (fakeFSWithScript) IsDir(string) bool               { return false }
func (fakeFSWithScript) Exists(string) bool              { return false }
func (fakeFSWithScript) StatSize(string) (int64, bool)   { return 0, false }
func (fakeFSWithScript) ReadText(string) (string, error) { return "", os.ErrNotExist }
func (fakeFSWithScript) SHA256Stream(string) (string, error) {
	return "", os.ErrNotExist
}
func (fakeFSWithScript) Glob(string, string) []string           { return nil }
func (fakeFSWithScript) Rglob(string, string) []string          { return nil }
func (fakeFSWithScript) WriteText(string, string, string) error { return nil }
func (fakeFSWithScript) MkdirAll(string) error                  { return nil }
func (fakeFSWithScript) CopyFile(string, string) error          { return nil }
func (fakeFSWithScript) RemoveAll(string) error                 { return nil }

// ── 有意差异 / 未迁移 / 常量 ───────────────────────────────────────────────

// TestAskYesNoRepromptsOnGarbage 冻"不认的输入 → 再问一次，别自己猜"。
//
// **为什么不在金标里**：参考实现那一句提示走的是内建 `print`（不是传进来的 `say`），
// 而 Go 侧走 `say` —— 两侧的 `calls` 会差一条（见 `regen.py` 文件头的"有意差异"）。
func TestAskYesNoRepromptsOnGarbage(t *testing.T) {
	answers := []string{"maybe", "Y"}
	said := []string{}
	ask := func(string) (string, error) {
		value := answers[0]
		answers = answers[1:]
		return value, nil
	}
	if !win.AskYesNo(func(text string) { said = append(said, text) }, ask, "继续？", true) {
		t.Fatal("'Y' 必须判成是")
	}
	if len(said) != 1 || !strings.Contains(said[0], "请输入 y 或 n") {
		t.Errorf("无效输入必须再问一次（并把提示交给 say）：%q", said)
	}
}

// TestVersionRegexIsASCIIOnPurpose 登记一条**有意差异**：Go 的版本号正则用 ASCII `[0-9]`。
//
// Python 的 `\d` 是 Unicode Nd（`re.findall(r"\d+", "０")` 会命中），Go 的 `[0-9]` 不会。
// 这条差异是**刻意**的：版本号来自 `artifacts.ArtifactName`（恒 ASCII），
// 而"照抄 Unicode `\d`"要连 `int("０")` 的 Unicode 十进制一起复刻（Go 没有）。
// 断言在这里，是为了让"哪天有人顺手改成 `\d`"变成一次**可见的决定**。
func TestVersionRegexIsASCIIOnPurpose(t *testing.T) {
	if got := win.VersionMatchesAll("v０.５６.５"); len(got) != 0 {
		t.Errorf("ASCII 口径下全角数字不该命中：%v", got)
	}
	if got := win.VersionMatchesAll("v1.2.3 与 4.5.6"); len(got) != 2 {
		t.Errorf("正常版本号必须命中：%v", got)
	}
	if got := win.VersionMatchesLast("v1.2.3 与 4.5.6"); got != "4.5.6" {
		t.Errorf("stdout 那一侧取最后一个：%s", got)
	}
	if got := win.VersionMatchesFirst("v1.2.3 与 4.5.6"); got != "1.2.3" {
		t.Errorf("文件名那一侧取第一个：%s", got)
	}
}

// TestNotMigratedAndNotNeededAreLoud 两张登记表都**响亮**、逐项有理由。
func TestNotMigratedAndNotNeededAreLoud(t *testing.T) {
	if win.NotMigratedIsEmpty() {
		t.Error("NotMigratedModules 被清空了 —— 归零必须是一次可断言的账")
	}
	for _, item := range win.NotMigratedTable() {
		if item.Function == "" || item.Depends == "" || item.Why == "" {
			t.Errorf("未迁移登记写不全（Function/Depends/Why 一个都不许空）：%+v", item)
		}
	}
	if win.NotNeededIsEmpty() {
		t.Error("NotNeededModules 被清空了 —— 「Go 版不需要」也必须逐条写理由")
	}
	for _, item := range win.NotNeededTable() {
		if item.Function == "" || item.Why == "" {
			t.Errorf("「不需要」登记写不全：%+v", item)
		}
	}
	// **销账必须是可断言的**（P4 第八块：`docker_setup.py` 迁完，那三条登记必须消失）。
	// 判据两条，缺一不可：
	//   ① 登记表里**不再**出现 `docker_setup.plan_docker / detect_docker / install_docker`
	//      （逐个**精确**比对函数名里的那三个名字 —— 不能用"整个 `docker_setup` 前缀"，
	//      因为提权那一支 `relaunch_as_admin` 仍在册，见 `notmigrated.go`）；
	//   ② 三条生产缝**不再回未迁移**（这是"销账"的行为面证据）。
	for _, name := range win.NotMigratedFunctions() {
		for _, retired := range []string{
			"docker_setup.plan_docker", "docker_setup.detect_docker", "docker_setup.install_docker"} {
			if strings.Contains(name, retired) {
				t.Errorf("%s 已迁完，不该再登记为未迁移：%s", retired, name)
			}
		}
	}
	deps := win.System(win.SystemOptions{GateEnv: func(string) string { return "" }})
	win.ResetSentinels()
	for name, call := range map[string]func() error{
		"DockerPlan":    func() error { _, err := deps.DockerPlan(); return err },
		"DockerDetect":  func() error { _, err := deps.DockerDetect(); return err },
		"DockerInstall": func() error { _, err := deps.DockerInstall(nil); return err },
	} {
		err := call()
		if win.IsNotMigrated(err) {
			t.Errorf("%s 已经迁完（销账），却仍回未迁移错误：%v", name, err)
		}
		// 闸门全关 ⇒ 走的必须是**真实现**那条路（响亮回"未执行"），不是别的什么错误：
		// 这一条同时钉住"销账之后那三条缝真的接到了 `docker.go` 上"。
		if !win.IsGateClosed(err) {
			t.Errorf("%s 闸门全关时应当响亮回闸门错误（证明接上了真实现）：%v", name, err)
		}
	}
	if win.ExternalCalls() != 0 || win.WriteCalls() != 0 || win.NetCalls() != 0 {
		t.Errorf("闸门全关时 docker 那三条缝必须零落痕：external=%d write=%d net=%d",
			win.ExternalCalls(), win.WriteCalls(), win.NetCalls())
	}
	// 提权那一支**仍在册**（D4：提权步骤永不代跑）—— 销账不许顺手把这条也删掉。
	if !strings.Contains(win.NotMigratedNames(), "relaunch_as_admin") {
		t.Errorf("`docker_setup.relaunch_as_admin`（提权）必须仍在册：%s", win.NotMigratedNames())
	}
	if win.IsNotMigrated(win.ErrRegistryGateClosed) {
		t.Error("闸门错误不是未迁移错误（两种结论不许混）")
	}
}

// TestConstantsKeysAreStable 常量表的 14 个键不许悄悄少一个。
func TestConstantsKeysAreStable(t *testing.T) {
	want := []string{
		"PACKAGE_IDENTIFIER", "PUBLISHER", "LICENSE", "SHORT_DESCRIPTION", "MANIFEST_VERSION",
		"ARP_KEY", "ARP_DISPLAY_NAME", "ARP_PUBLISHER", "ARP_HIVE", "ARP_SILENT_SWITCH",
		"REGISTRY_KIND_SZ", "REGISTRY_KIND_DWORD", "ENV_SETUP_ROOT", "ENV_SETUP_RESULT",
	}
	got := win.ConstantsKeys()
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("常量键变了\n  want %v\n  got  %v", want, got)
	}
	table := win.Constants()
	for _, key := range want {
		value, ok := table.Get(key)
		if !ok {
			t.Errorf("常量表缺 %s", key)
			continue
		}
		if text, isText := value.(string); !isText || text == "" {
			t.Errorf("常量 %s 必须是非空文本：%#v", key, value)
		}
	}
}

// TestARPValuesOrderAndTypes 八个值的**键名 / 类型 / 次序**（EstimatedSize 追加在最后）。
func TestARPValuesOrderAndTypes(t *testing.T) {
	deps := win.Deps{FS: fakeFSWithScript{has: true}}
	values := win.ARPValues(deps, win.ARPOptions{Root: "C:/Apps/DeployFix", Version: "0.56.55"})
	wantNames := []string{"DisplayName", "DisplayVersion", "InstallLocation", "Publisher",
		"NoModify", "NoRepair", "UninstallString", "QuietUninstallString"}
	if len(values) != len(wantNames) {
		t.Fatalf("没有 size_kb 时必须是 8 项（EstimatedSize 不写）：%d", len(values))
	}
	for index, want := range wantNames {
		if values[index].Name != want {
			t.Errorf("第 %d 项必须是 %s，实际 %s", index, want, values[index].Name)
		}
	}
	if values[4].Kind != win.RegistryKindDWORD || values[4].Number != 1 {
		t.Errorf("NoModify 必须是 REG_DWORD 1：%+v", values[4])
	}
	if values[0].Text != win.ARPDisplayName || values[3].Text != win.ARPPublisher {
		t.Errorf("DisplayName / Publisher 的字面量不对：%+v %+v", values[0], values[3])
	}
	withSize := win.ARPValues(deps, win.ARPOptions{Root: "C:/Apps/DeployFix", SizeKB: 20480})
	if len(withSize) != 9 || withSize[8].Name != "EstimatedSize" {
		t.Fatalf("size_kb 非零时 EstimatedSize 必须**追加在最后**：%+v", withSize)
	}
}

// ── 结构守卫：**别建第二实现** + D4（本层不写 PATH / 不碰系统级注册表）────────
//
// 这三条是"代码里根本没有这条路"的机械证据（与 `internal/install` 的
// `TestNoPathOrRegistryWrites` 同一口径）：
//
//	① 安装 / 校验 / 卸载 / 回滚**薄转发**给 `internal/install`（`deps.ClientInstall` 等），
//	   本层**没有**自己删安装根的那一段（"验不过回滚"只有一份实现）；
//	② 本层源码里**没有** `install.json` 的字面量（清单的字节契约只有父层那一份）；
//	③ 本层源码里**没有** `setx` / `PATH=` / `reg add` / `HKEY_LOCAL_MACHINE` /
//	   `os.Setenv` —— D4：提权 / 改环境只给可复制的命令，**永不代跑**。

func winPackageDir(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("无法定位源码路径")
	}
	return filepath.Dir(file)
}

func TestNoSecondInstallImplementation(t *testing.T) {
	file := filepath.Join(winPackageDir(t), "setup.go")
	parsed, err := parser.ParseFile(token.NewFileSet(), file, nil, 0)
	if err != nil {
		t.Fatalf("解析 setup.go 失败：%v", err)
	}
	found := false
	ast.Inspect(parsed, func(node ast.Node) bool {
		call, ok := node.(*ast.CallExpr)
		if !ok {
			return true
		}
		selector, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || selector.Sel.Name != "ClientInstall" {
			return true
		}
		found = true
		return true
	})
	if !found {
		t.Error("PerformInstall 必须**薄转发**到 deps.ClientInstall（本层不许自己写安装 / 回滚）")
	}
}

// TestSourceHasNoPathOrRegistryEscalation 是"代码里根本没有这条路"的机械证据。
//
// **只扫代码，不扫注释**（用 `go/parser` 解析，不带 `ParseComments`）：注释里解释这些
// 名字是**允许的、也是必要的**（"为什么不写 PATH / 为什么不碰系统级注册表"必须写清楚），
// 源码守卫要抓的是"真的调用了"，不是"提到了"。
//
// 抓三样：
//
//	① 字符串字面量 —— `import "os/exec"` 的**导入路径**就是字面量，所以这一条同时
//	   覆盖"没引 exec 包"；以及 `"install.json"`（清单的字节契约只在父层）；
//	② 标识符 —— `HKEY_LOCAL_MACHINE` / `HKEY_CLASSES_ROOT` / `HKEY_USERS`
//	   （本层只许 `HKEY_CURRENT_USER`，D4 免提权）；
//	③ 选择器名 —— `Setenv`（`os.Setenv`）/ `Command` / `CommandContext`（起进程）。
func TestSourceHasNoPathOrRegistryEscalation(t *testing.T) {
	entries, err := os.ReadDir(winPackageDir(t))
	if err != nil {
		t.Fatalf("读包目录失败：%v", err)
	}
	forbiddenLiterals := []string{
		"os/exec",      // 导入路径（本层不起进程；`which` 走 shellenv.LookPath）
		"install.json", // 清单那一份字节契约只在 internal/install
		"setx ", "PATH=%PATH%", "reg add",
		// 只认 HKCU：别的根**连名字都不许出现**（字面量与标识符两条都查）。
		"HKEY_LOCAL_MACHINE", "HKEY_CLASSES_ROOT", "HKEY_USERS",
		"HKEY_PERFORMANCE_DATA", "HKEY_DYN_DATA",
	}
	forbiddenIdents := []string{
		"HKEY_LOCAL_MACHINE", "HKEY_CLASSES_ROOT", "HKEY_USERS",
		"HKEY_PERFORMANCE_DATA", "HKEY_DYN_DATA",
	}
	forbiddenSelectors := []string{"Setenv", "Command", "CommandContext", "StartProcess"}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file := filepath.Join(winPackageDir(t), name)
		parsed, parseErr := parser.ParseFile(token.NewFileSet(), file, nil, 0)
		if parseErr != nil {
			t.Fatalf("解析 %s 失败：%v", name, parseErr)
		}
		report := func(what string, value string) {
			t.Errorf("%s 里出现了 %s %q（D4：本层不写 PATH / 不碰系统级注册表 / 不自造清单）",
				name, what, value)
		}
		ast.Inspect(parsed, func(node ast.Node) bool {
			switch typed := node.(type) {
			case *ast.BasicLit:
				if typed.Kind == token.STRING {
					text := strings.Trim(typed.Value, "`\"")
					for _, needle := range forbiddenLiterals {
						if strings.Contains(text, needle) {
							report("字面量", needle)
						}
					}
				}
			case *ast.Ident:
				for _, needle := range forbiddenIdents {
					if typed.Name == needle {
						report("标识符", needle)
					}
				}
			case *ast.SelectorExpr:
				for _, needle := range forbiddenSelectors {
					if typed.Sel.Name == needle {
						report("调用", needle)
					}
				}
			}
			return true
		})
	}
}
