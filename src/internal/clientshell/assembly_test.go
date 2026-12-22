package clientshell_test

import (
	"strings"
	"testing"

	"deployfix/src/internal/assemblyguard"
	"deployfix/src/internal/clientshell"
	"deployfix/src/internal/deps"
	"deployfix/src/internal/engine"
	"deployfix/src/internal/install"
	linux "deployfix/src/internal/install/linux"
	"deployfix/src/internal/k8senv"
	"deployfix/src/internal/packaging"
	"deployfix/src/internal/release"
	"deployfix/src/internal/selfcheck"
	"deployfix/src/internal/verify"
)

// 装配守卫（金标冻不住装配：金标里的注入点永远是注入的，见 docs §10.4 第 33/43 条）——
// 一个注入点没接上就是**假判据**（缺一个原语 = 那一步悄悄不做，而调用方以为做了），
// 所以这里既钉"全接上"，也钉"少一个必须点名 panic"。

// closedGates 是"闸门全关"的读环境（生产默认值）。
func closedGates(string) string { return "" }

// openGates 是"闸门全开"（只在"证明闸门不是写死的"那类用例里用）。
func openGates(string) string { return "1" }

// TestSystemHasEveryInjectionPoint 生产装配逐项非 nil。
func TestSystemHasEveryInjectionPoint(t *testing.T) {
	system := clientshell.System(clientshell.SystemOptions{GateEnv: closedGates})
	checks := []struct {
		name  string
		value any
	}{
		{"Threads", system.Threads},
		{"Webview", system.Webview},
		{"Winhost", system.Winhost},
		{"Browser", system.Browser},
		{"Foreground", system.Foreground},
		{"Clock", system.Clock},
		{"HTTPProbe", system.HTTPProbe},
		{"EngineStart", system.EngineStart},
		{"EngineStop", system.EngineStop},
		{"Capabilities", system.Capabilities},
		{"UpdateCheck", system.UpdateCheck},
		{"Tray", system.Tray},
		{"ConfigLoader", system.ConfigLoader},
		{"OSName", system.OSName},
		{"GateEnv", system.GateEnv},
	}
	if len(checks) != clientshell.InjectionPointCount() {
		t.Fatalf("注入点个数变了：单测列了 %d 个、包自报 %d 个",
			len(checks), clientshell.InjectionPointCount())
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
	base := clientshell.System(clientshell.SystemOptions{GateEnv: closedGates})
	drops := []struct {
		name string
		drop func(d *clientshell.Deps)
	}{
		{"Threads", func(d *clientshell.Deps) { d.Threads = nil }},
		{"Webview", func(d *clientshell.Deps) { d.Webview = nil }},
		{"Winhost", func(d *clientshell.Deps) { d.Winhost = nil }},
		{"Browser", func(d *clientshell.Deps) { d.Browser = nil }},
		{"Foreground", func(d *clientshell.Deps) { d.Foreground = nil }},
		{"Clock", func(d *clientshell.Deps) { d.Clock = nil }},
		{"HTTPProbe", func(d *clientshell.Deps) { d.HTTPProbe = nil }},
		{"EngineStart", func(d *clientshell.Deps) { d.EngineStart = nil }},
		{"EngineStop", func(d *clientshell.Deps) { d.EngineStop = nil }},
		{"Capabilities", func(d *clientshell.Deps) { d.Capabilities = nil }},
		{"UpdateCheck", func(d *clientshell.Deps) { d.UpdateCheck = nil }},
		{"Tray", func(d *clientshell.Deps) { d.Tray = nil }},
		{"ConfigLoader", func(d *clientshell.Deps) { d.ConfigLoader = nil }},
		{"OSName", func(d *clientshell.Deps) { d.OSName = nil }},
		{"GateEnv", func(d *clientshell.Deps) { d.GateEnv = nil }},
	}
	if len(drops) != clientshell.InjectionPointCount() {
		t.Fatalf("逐项 drop 的条数（%d）与 InjectionPointCount（%d）不一致",
			len(drops), clientshell.InjectionPointCount())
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
				message, _ := recovered.(string)
				if !strings.Contains(message, drop.name) {
					t.Errorf("drop %s 的 panic 没有点名它：%v", drop.name, recovered)
				}
			}()
			broken.Require()
		}()
	}
}

// TestClientSystemHasEveryInjectionPoint 客户端产物面的生产装配逐项非 nil。
func TestClientSystemHasEveryInjectionPoint(t *testing.T) {
	system := packaging.SystemClient(packaging.ClientSystemOptions{GateEnv: closedGates})
	checks := []struct {
		name  string
		value any
	}{
		{"FS", system.FS},
		{"Shutil", system.Shutil},
		{"Run", system.Run},
		{"EnvironAll", system.EnvironAll},
		{"Executable", system.Executable},
		{"ModuleFile", system.ModuleFile},
		{"Cwd", system.Cwd},
		{"Clock", system.Clock},
		{"Version", system.Version},
		{"Platform", system.Platform},
		{"OSName", system.OSName},
		{"ZipBundle", system.ZipBundle},
		{"GateEnv", system.GateEnv},
	}
	if len(checks) != packaging.ClientInjectionPointCount() {
		t.Fatalf("注入点个数变了：单测列了 %d 个、包自报 %d 个",
			len(checks), packaging.ClientInjectionPointCount())
	}
	for _, check := range checks {
		if assemblyguard.InjectionMissing(check.value) {
			t.Errorf("生产装配漏了注入点：%s", check.name)
		}
	}
}

// TestClientRequireNamesEveryMissingPoint 客户端产物面逐项 drop → 点名 panic。
func TestClientRequireNamesEveryMissingPoint(t *testing.T) {
	base := packaging.SystemClient(packaging.ClientSystemOptions{GateEnv: closedGates})
	drops := []struct {
		name string
		drop func(d *packaging.ClientDeps)
	}{
		{"FS", func(d *packaging.ClientDeps) { d.FS = nil }},
		{"Shutil", func(d *packaging.ClientDeps) { d.Shutil = nil }},
		{"Run", func(d *packaging.ClientDeps) { d.Run = nil }},
		{"EnvironAll", func(d *packaging.ClientDeps) { d.EnvironAll = nil }},
		{"Executable", func(d *packaging.ClientDeps) { d.Executable = nil }},
		{"ModuleFile", func(d *packaging.ClientDeps) { d.ModuleFile = nil }},
		{"Cwd", func(d *packaging.ClientDeps) { d.Cwd = nil }},
		{"Clock", func(d *packaging.ClientDeps) { d.Clock = nil }},
		{"Version", func(d *packaging.ClientDeps) { d.Version = nil }},
		{"Platform", func(d *packaging.ClientDeps) { d.Platform = nil }},
		{"OSName", func(d *packaging.ClientDeps) { d.OSName = nil }},
		{"ZipBundle", func(d *packaging.ClientDeps) { d.ZipBundle = nil }},
		{"GateEnv", func(d *packaging.ClientDeps) { d.GateEnv = nil }},
	}
	if len(drops) != packaging.ClientInjectionPointCount() {
		t.Fatalf("逐项 drop 的条数（%d）与 ClientInjectionPointCount（%d）不一致",
			len(drops), packaging.ClientInjectionPointCount())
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
				message, _ := recovered.(string)
				if !strings.Contains(message, drop.name) {
					t.Errorf("drop %s 的 panic 没有点名它：%v", drop.name, recovered)
				}
			}()
			broken.Require()
		}()
	}
}

// ── 闸门守卫 ────────────────────────────────────────────────────────────────

// TestGateConstantsAreByteIdentical 两道闸门都**复用**既有的那一道（逐字节相同）。
//
// 撞名 = 两道闸门联动（用户开一道连带开了另一道）；本层**确实没有第三道**
// （没有写盘原语 ⇒ 不新增写闸门，§10.4 第 176 条）。
func TestGateConstantsAreByteIdentical(t *testing.T) {
	if clientshell.EnvAllowSubprocess != engine.EnvAllowSubprocess {
		t.Errorf("子进程闸门不是共享的那一个：%q vs %q",
			clientshell.EnvAllowSubprocess, engine.EnvAllowSubprocess)
	}
	if clientshell.EnvAllowNetwork != engine.EnvAllowNetwork {
		t.Errorf("出网闸门不是引擎那一个：%q vs %q",
			clientshell.EnvAllowNetwork, engine.EnvAllowNetwork)
	}
	if clientshell.EnvAllowNetwork == clientshell.EnvAllowSubprocess {
		t.Fatal("两道闸门撞名了")
	}
	// 与全仓库其余每一道都不同名（避免"开一道连带开了另一道"）。
	others := map[string]string{
		"deps写":       deps.EnvAllowWrite,
		"selfcheck网络": selfcheck.EnvAllowNetwork,
		"selfcheck写":  selfcheck.EnvAllowWrite,
		"verify网络":    verify.EnvAllowNetwork,
		"k8senv":      k8senv.EnvAllowSubprocess,
		"install写":    install.EnvAllowWrite,
		"release网络":   release.EnvAllowNetwork,
		"release写":    release.EnvAllowWrite,
		"linux网络":     linux.EnvAllowNetwork,
		"linux写":      linux.EnvAllowWrite,
		"packaging写":  packaging.EnvAllowWrite,
	}
	for name, env := range others {
		if clientshell.EnvAllowNetwork == env {
			t.Errorf("出网闸门与 %s 撞名：%s", name, env)
		}
	}
}

// TestGateClosedNeverTouchesPrimitives 闸门关着时**一次连接都不发、一个进程都不起**，
// 而且措辞是"这一步没做"（**不是**"试过了但失败"）。
func TestGateClosedNeverTouchesPrimitives(t *testing.T) {
	clientshell.ResetSentinels()
	packaging.ResetSentinels()
	system := clientshell.System(clientshell.SystemOptions{GateEnv: closedGates})

	status, body, err := system.HTTPProbe("http://127.0.0.1:8988/api/v1/health", 1)
	if err == nil {
		t.Fatal("闸门关着时探活不该成功")
	}
	if !strings.Contains(err.Error(), clientshell.EnvAllowNetwork) {
		t.Errorf("探活的报错没点名环境变量：%v", err)
	}
	if !strings.Contains(err.Error(), "未执行") {
		t.Errorf("探活的措辞不是「未执行」：%v", err)
	}
	if status != 0 || body != nil {
		t.Errorf("闸门关着时不该有响应：%d %q", status, body)
	}
	if clientshell.NetworkCalls() != 0 {
		t.Errorf("闸门关着时出网哨兵该恒 0，实际 %d", clientshell.NetworkCalls())
	}

	ok, browserErr := system.Browser("http://127.0.0.1:8988/")
	if browserErr == nil || ok {
		t.Fatal("闸门关着时打开浏览器不该成功")
	}
	if !strings.Contains(browserErr.Error(), clientshell.EnvAllowSubprocess) {
		t.Errorf("浏览器的报错没点名环境变量：%v", browserErr)
	}
	if !strings.Contains(browserErr.Error(), "未执行") {
		t.Errorf("浏览器的措辞不是「未执行」：%v", browserErr)
	}
	if clientshell.ExternalCalls() != 0 {
		t.Errorf("闸门关着时子进程哨兵该恒 0，实际 %d", clientshell.ExternalCalls())
	}

	// 客户端产物面：两道闸门都关着 ⇒ 写盘哨兵与子进程哨兵都恒 0。
	client := packaging.SystemClient(packaging.ClientSystemOptions{GateEnv: closedGates})
	if _, err := client.BuildClient(packaging.ClientBuildOptions{OutDir: "/nope/out",
		SrcDir: "/nope/src"}); err == nil {
		t.Fatal("闸门关着时构建不该成功")
	} else if !strings.Contains(err.Error(), packaging.EnvAllowSubprocess) &&
		!strings.Contains(err.Error(), packaging.EnvAllowWrite) {
		t.Errorf("构建的报错没点名环境变量：%v", err)
	}
	if _, err := client.ZipClient(packaging.ZipClientOptions{OutDir: "/nope/out",
		ZipPath: "/nope/x.zip"}); err == nil {
		t.Fatal("闸门关着时打包不该成功")
	} else if !strings.Contains(err.Error(), packaging.EnvAllowWrite) {
		t.Errorf("打包的报错没点名写闸门：%v", err)
	}
	if packaging.WriteCalls() != 0 || packaging.ExternalCalls() != 0 {
		t.Errorf("闸门关着时哨兵该恒 0：write=%d external=%d",
			packaging.WriteCalls(), packaging.ExternalCalls())
	}
}

// TestGatesOpenWalkInjectedPrimitives 闸门**开着**时走的是注入的真原语
// （证明闸门不是写死的、也不吃注入面）。
func TestGatesOpenWalkInjectedPrimitives(t *testing.T) {
	clientshell.ResetSentinels()
	probed := 0
	launched := 0
	system := clientshell.System(clientshell.SystemOptions{GateEnv: openGates})
	system.HTTPProbe = func(url string, timeout float64) (int, []byte, error) {
		probed++
		return 200, []byte("{}"), nil
	}
	system.Browser = func(url string) (bool, error) {
		launched++
		return true, nil
	}
	if !system.EngineHealthOK("http://127.0.0.1:8988", 1) {
		t.Fatal("注入的探活该被判成就绪")
	}
	if _, err := system.Browser("http://127.0.0.1:8988/"); err != nil {
		t.Fatalf("注入的浏览器原语不该报错：%v", err)
	}
	if probed != 1 || launched != 1 {
		t.Errorf("闸门开着时该走注入的原语：probed=%d launched=%d", probed, launched)
	}
	if clientshell.NetworkCalls() != 0 || clientshell.ExternalCalls() != 0 {
		t.Error("注入原语不该动生产哨兵（哨兵只属于生产装配）")
	}
}

// TestGateClosedDegradesToPrintedURL 闸门关着时降级链**照样走完三档**，
// 最后那档把 URL 打出来（用户能自己点），而浏览器那一步如实说"未执行"。
func TestGateClosedDegradesToPrintedURL(t *testing.T) {
	system := clientshell.System(clientshell.SystemOptions{GateEnv: closedGates})
	said := []string{}
	shell := clientshell.NewShell(system, clientshell.ShellOptions{
		Config: map[string]any{}, ConfigGiven: true,
		Say: func(message string) { said = append(said, message) },
	})
	session := clientshell.NewSession("http://127.0.0.1:8988", "tok")
	backend := shell.OpenUI(session, clientshell.WindowTitle)
	if backend != clientshell.WindowNone || session.Window != clientshell.WindowNone {
		t.Fatalf("生产（没有 Go 侧 webview 绑定 + 闸门关着）该降到打印 URL 那一档：%q", backend)
	}
	joined := strings.Join(said, "\n")
	if !strings.Contains(joined, clientshell.EnvAllowSubprocess) {
		t.Errorf("浏览器那一步该如实点名闸门环境变量：%s", joined)
	}
	if !strings.Contains(joined, "请手动打开：http://127.0.0.1:8988/?token=tok") {
		t.Errorf("第三档该把界面地址打出来：%s", joined)
	}
	if clientshell.ExternalCalls() != 0 {
		t.Error("闸门关着时一个浏览器进程都不许起")
	}
}

// TestWebviewUnavailableIsHonest 生产 `Webview` **如实回 false**（Go 没有 pywebview 绑定），
// 而不是假装有一个原生窗。
func TestWebviewUnavailableIsHonest(t *testing.T) {
	system := clientshell.System(clientshell.SystemOptions{GateEnv: closedGates})
	if system.Webview.Available() {
		t.Fatal("Go 侧没有 webview 绑定，`Available()` 必须如实回 false")
	}
	if _, err := system.Webview.CreateWindow("妙手（DeployFix）", 1, 1, 1, 1); err == nil {
		t.Fatal("没有 webview 时建窗必须是响亮的错误，不是静默成功")
	} else if !strings.Contains(err.Error(), "未迁移") {
		t.Errorf("建窗的报错该是「未迁移」：%v", err)
	}
}

// TestUpperHooksAreLoud 五个"上层钩子"的缺省实现必须**响亮**（未迁移），
// **不是**静默返回成功值 —— 这是"不许有桩"那条纪律的可断言形态。
func TestUpperHooksAreLoud(t *testing.T) {
	system := clientshell.System(clientshell.SystemOptions{GateEnv: closedGates})
	cases := []struct {
		name string
		run  func() error
	}{
		{"EngineStart", func() error { _, err := system.EngineStart(map[string]any{}); return err }},
		{"EngineStop", func() error { _, err := system.EngineStop(map[string]any{}); return err }},
		{"Capabilities", func() error { _, err := system.Capabilities(map[string]any{}); return err }},
		{"UpdateCheck", func() error { _, err := system.UpdateCheck(map[string]any{}); return err }},
		{"ConfigLoader", func() error { _, err := system.ConfigLoader(); return err }},
		{"Tray", func() error {
			_, err := system.Tray(clientshell.NewSession("http://127.0.0.1:8988", ""), nil, false)
			return err
		}},
	}
	for _, item := range cases {
		err := item.run()
		if err == nil {
			t.Errorf("%s 静默成功了（桩！）：缺省实现必须回「未迁移」", item.name)
			continue
		}
		if !strings.Contains(err.Error(), "未迁移") {
			t.Errorf("%s 的报错不含「未迁移」：%v", item.name, err)
		}
	}
	if len(clientshell.NotMigratedFunctions()) != 2 || clientshell.NotMigratedIsEmpty() {
		t.Errorf("未迁移登记与实现不一致：%v", clientshell.NotMigratedFunctions())
	}
}

// TestClientZipTargetIsStandardLayout 交付物落点只有一处定义（DECISIONS **D18**）。
func TestClientZipTargetIsStandardLayout(t *testing.T) {
	target, err := packaging.ClientZipTarget("0.56.55", "windows-x86_64", "/repo")
	if err != nil {
		t.Fatalf("算落点失败：%v", err)
	}
	if !strings.HasSuffix(target, "dist/artifacts/deployfix-client-windows-x86_64-0.56.55.zip") {
		t.Errorf("落点不是标准交付物路径：%s", target)
	}
	build := packaging.ClientBuildDir("windows-x86_64", "/repo")
	if !strings.HasSuffix(build, "dist/build/client-windows-x86_64") {
		t.Errorf("中间产物落点不对：%s", build)
	}
}
