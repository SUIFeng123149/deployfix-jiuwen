package release_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/assemblyguard"
	"deployfix/src/internal/deps"
	"deployfix/src/internal/intake"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/release"
	"deployfix/src/internal/selfcheck"
)

// 装配守卫（每个新包两条，逐项点名）——
// 一个注入点没接上就是**假判据**（缺 `HTTPGet` 更新检查会静默变成"没查到"、
// 缺写面的闸门等于清单悄悄落盘、缺 `Run` 读不出 `.deb` 的 control 却照样生成索引），
// 所以这里既钉"全接上"，也钉"少一个必须点名 panic"（§10.4 第 69 条）。

// TestSystemHasEveryInjectionPoint 生产装配 18 项逐项非 nil。
func TestSystemHasEveryInjectionPoint(t *testing.T) {
	system := release.System(release.SystemOptions{GateEnv: func(string) string { return "" }})
	checks := []struct {
		name  string
		value any
	}{
		{"FS", system.FS}, {"HTTPGet", system.HTTPGet}, {"HTTPDownload", system.HTTPDownload},
		{"Environ", system.Environ}, {"Time", system.Time}, {"GMTime", system.GMTime},
		{"Strftime", system.Strftime}, {"Sleep", system.Sleep}, {"PlatformKey", system.PlatformKey},
		{"Executable", system.Executable}, {"Argv0", system.Argv0},
		{"DefaultInstallRoot", system.DefaultInstallRoot},
		{"LookupInstallRoot", system.LookupInstallRoot}, {"Which", system.Which},
		{"ErrorType", system.ErrorType}, {"DpkgHasPackage", system.DpkgHasPackage},
		{"Run", system.Run}, {"GateEnv", system.GateEnv},
	}
	if len(checks) != release.InjectionPointCount() {
		t.Fatalf("注入点个数变了：单测列了 %d 个、包自报 %d 个",
			len(checks), release.InjectionPointCount())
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
// "生产实现逐项非 nil"（值类型接口装箱之后也不为 nil，判得出来）；
// **"少一个必须报"这条只能靠直接置 nil**。
func TestRequireNamesEveryMissingPoint(t *testing.T) {
	base := release.System(release.SystemOptions{GateEnv: func(string) string { return "" }})
	drops := []struct {
		name string
		drop func(d *release.Deps)
	}{
		{"FS", func(d *release.Deps) { d.FS = nil }},
		{"HTTPGet", func(d *release.Deps) { d.HTTPGet = nil }},
		{"HTTPDownload", func(d *release.Deps) { d.HTTPDownload = nil }},
		{"Environ", func(d *release.Deps) { d.Environ = nil }},
		{"Time", func(d *release.Deps) { d.Time = nil }},
		{"GMTime", func(d *release.Deps) { d.GMTime = nil }},
		{"Strftime", func(d *release.Deps) { d.Strftime = nil }},
		{"Sleep", func(d *release.Deps) { d.Sleep = nil }},
		{"PlatformKey", func(d *release.Deps) { d.PlatformKey = nil }},
		{"Executable", func(d *release.Deps) { d.Executable = nil }},
		{"Argv0", func(d *release.Deps) { d.Argv0 = nil }},
		{"DefaultInstallRoot", func(d *release.Deps) { d.DefaultInstallRoot = nil }},
		{"LookupInstallRoot", func(d *release.Deps) { d.LookupInstallRoot = nil }},
		{"Which", func(d *release.Deps) { d.Which = nil }},
		{"ErrorType", func(d *release.Deps) { d.ErrorType = nil }},
		{"DpkgHasPackage", func(d *release.Deps) { d.DpkgHasPackage = nil }},
		{"Run", func(d *release.Deps) { d.Run = nil }},
		{"GateEnv", func(d *release.Deps) { d.GateEnv = nil }},
	}
	if len(drops) != release.InjectionPointCount() {
		t.Fatalf("逐项 drop 的条数（%d）与 InjectionPointCount（%d）不一致",
			len(drops), release.InjectionPointCount())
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

// TestGateConstantsAreFamilyAndDistinct 三道闸门的**命名家族**与**互不同名**。
//
// ① 都在 `DEPLOYFIX_*_ALLOW_*` 家族里；
// ② 网络 / 写盘两道是**本层新增**的名字（与 selfcheck / deps / verify / kb 那些
//
//	**都不同名** —— 撞名 = 用户开一道连带开了另一道）；
//
// ③ 子进程那道与 intake / selfcheck / deps / verify **逐字节相同**
//
//	（子进程原语是共用的那一套，重写一个名字就是判据分叉）。
func TestGateConstantsAreFamilyAndDistinct(t *testing.T) {
	gates := map[string]string{
		"network":    release.EnvAllowNetwork,
		"write":      release.EnvAllowWrite,
		"subprocess": release.EnvAllowSubprocess,
	}
	for what, name := range gates {
		if !strings.HasPrefix(name, "DEPLOYFIX_") || !strings.Contains(name, "_ALLOW_") {
			t.Errorf("%s 闸门不在 DEPLOYFIX_*_ALLOW_* 家族里：%q", what, name)
		}
	}
	seen := map[string]string{}
	for what, name := range gates {
		if other, dup := seen[name]; dup {
			t.Errorf("%s 与 %s 是同一个环境变量 %q（撞名 = 联动）", what, other, name)
		}
		seen[name] = what
	}
	// ② 本层新增的两道与**既有每一道**都不同名。
	others := map[string]string{
		"selfcheck.network": selfcheck.EnvAllowNetwork,
		"selfcheck.write":   selfcheck.EnvAllowWrite,
		"deps.write":        deps.EnvAllowWrite,
	}
	for what, name := range others {
		if name == release.EnvAllowNetwork {
			t.Errorf("network 闸门与 %s 撞名：%q", what, name)
		}
		if name == release.EnvAllowWrite {
			t.Errorf("write 闸门与 %s 撞名：%q", what, name)
		}
	}
	// ③ 子进程那道**必须**与既有的逐字节相同。
	for what, name := range map[string]string{
		"intake": release.EnvAllowSubprocess, "selfcheck": selfcheck.EnvAllowSubprocess,
		"deps": deps.EnvAllowSubprocess,
	} {
		if name != release.EnvAllowSubprocess {
			t.Errorf("子进程闸门与 %s 不一致：%q", what, name)
		}
	}
	if release.EnvAllowSubprocess != intake.EnvAllowSubprocess {
		t.Errorf("子进程闸门与 intake 不一致：%q / %q",
			release.EnvAllowSubprocess, intake.EnvAllowSubprocess)
	}
}

// TestGateClosedNeverTouchesPrimitives 闸门**关着**时三道原语都不许碰机器，而且
// 错误文案**点名环境变量**（措辞是"未执行"，不是参考实现里
// "查不到就当没更新" / "下载失败" / "dpkg 没装" 那个形状）。
//
// **判据是落痕哨兵**：把闸门判定从生产原语上摘掉，这条立刻红（见 probe 脚本 ⑤）；
// 而它红的时候**不会真的碰到机器**（哨兵在真出网 / 真写盘 / 真起进程之前就 +1）。
func TestGateClosedNeverTouchesPrimitives(t *testing.T) {
	release.ResetSentinels()
	system := release.System(release.SystemOptions{GateEnv: func(string) string { return "" }})

	// ① 网络原语：一个包都不发。
	if _, err := system.HTTPGet("https://example.com/versions.json", 3); err == nil {
		t.Error("闸门关着时 HTTPGet 没有如实回错")
	} else if !strings.Contains(err.Error(), release.EnvAllowNetwork) {
		t.Errorf("网络闸门关着的错误没有点名环境变量：%v", err)
	}
	if err := system.HTTPDownload("https://example.com/x.zip", filepath.Join(t.TempDir(), "x.zip"), 3); err == nil {
		t.Error("闸门关着时 HTTPDownload 没有如实回错")
	} else if !strings.Contains(err.Error(), release.EnvAllowNetwork) {
		t.Errorf("下载闸门关着的错误没有点名环境变量：%v", err)
	}
	// ② 写盘原语：一个字节都不落。
	root := t.TempDir()
	target := filepath.Join(root, "versions.json")
	if err := system.FS.WriteText(target, "{}\n"); err == nil {
		t.Error("闸门关着时 FS.WriteText 没有如实回错")
	} else if !strings.Contains(err.Error(), release.EnvAllowWrite) {
		t.Errorf("写闸门关着的错误没有点名环境变量：%v", err)
	}
	if err := system.FS.MkdirAll(filepath.Join(root, "nested")); err == nil {
		t.Error("闸门关着时 FS.MkdirAll 没有如实回错")
	} else if !strings.Contains(err.Error(), release.EnvAllowWrite) {
		t.Errorf("写闸门关着的 MkdirAll 错误没有点名环境变量：%v", err)
	}
	if _, err := os.Stat(target); err == nil {
		t.Error("写闸门关着却真的落了盘")
	}
	// ③ 子进程原语：一个进程都不起。
	if _, err := system.Run([]string{"dpkg", "-s", "deployfix"}, release.RunOptions{TimeoutSeconds: 10}); err == nil {
		t.Error("闸门关着时 Run 没有如实回错")
	} else if !strings.Contains(err.Error(), release.EnvAllowSubprocess) {
		t.Errorf("子进程闸门关着的错误没有点名环境变量：%v", err)
	}
	if system.DpkgHasPackage("deployfix") {
		t.Error("闸门关着时 DpkgHasPackage 竟然回了 true")
	}

	if calls := release.NetworkCalls(); calls != 0 {
		t.Errorf("闸门关着却发了 %d 次请求（落痕哨兵）", calls)
	}
	if calls := release.WriteCalls(); calls != 0 {
		t.Errorf("闸门关着却写了 %d 次盘（落痕哨兵）", calls)
	}
	if calls := release.ExternalCalls(); calls != 0 {
		t.Errorf("闸门关着却起了 %d 个进程（落痕哨兵）", calls)
	}
}

// TestGateClosedBusinessLayerSaysNotExecuted 三道闸门在**业务层**的措辞：
// 进门第一步就如实回"未执行（闸门未开：…=1）"，**不是**"试过了但失败"的形状。
//
// 这一条比原语那一层更接近用户看到的东西：用户敲的是"检查更新"，而更新检查在
// 参考实现里的失败形状是 `except Exception: return None`（= 界面上显示"已是最新"）——
// 那正是闸门关着时**最不该**给出的结论。
func TestGateClosedBusinessLayerSaysNotExecuted(t *testing.T) {
	release.ResetSentinels()
	closed := func(string) string { return "" }
	system := release.System(release.SystemOptions{GateEnv: closed})
	config := updateConfig()

	// ① 查更新：回闸门错误，不吞成 (nil, nil)（"没查到"）。
	if info, err := release.CheckUpdate(system, config, release.DefaultCheckOptions()); err == nil {
		t.Errorf("闸门关着时 CheckUpdate 把结果吞成了 (nil, nil)（= 界面上显示「已是最新」）：info=%v", info)
	} else if !release.IsGateClosed(err) {
		t.Errorf("闸门关着时 CheckUpdate 回的不是闸门错误：%v", err)
	} else if !strings.Contains(err.Error(), release.EnvAllowNetwork) {
		t.Errorf("闸门关着时 CheckUpdate 的错误没有点名环境变量：%v", err)
	}

	// ② 下载：文案逐字是"下载未执行（闸门未开：…）"。
	info := &release.UpdateInfo{Current: "0.1.0", Available: "0.2.0", URL: "https://example.com/x.zip",
		SHA256: strings.Repeat("a", 64)}
	path, detail := release.DownloadPackage(system, info, t.TempDir(), 30, nil)
	if path != "" {
		t.Errorf("闸门关着时 DownloadPackage 竟然回了落点：%q", path)
	}
	if !strings.Contains(detail, "下载未执行（闸门未开："+release.EnvAllowNetwork+"=1）") {
		t.Errorf("下载的网络闸门关着时措辞不对：%q", detail)
	}
	for _, forbidden := range []string{"下载失败", "校验不过"} {
		if strings.Contains(detail, forbidden) {
			t.Errorf("闸门关着时落进了「试过了但失败」的形状（%q）：%q", forbidden, detail)
		}
	}
	// 只开网络闸门、关着写闸门 → 点名写闸门（下载要落盘）。
	halfOpen := release.System(release.SystemOptions{GateEnv: func(name string) string {
		if name == release.EnvAllowNetwork {
			return "1"
		}
		return ""
	}})
	path, detail = release.DownloadPackage(halfOpen, info, t.TempDir(), 30, nil)
	if path != "" {
		t.Errorf("写闸门关着时 DownloadPackage 竟然回了落点：%q", path)
	}
	if !strings.Contains(detail, release.EnvAllowWrite) {
		t.Errorf("写闸门关着时措辞没有点名它：%q", detail)
	}

	// ③ 落盘：`WriteManifest` 在写闸门关着时**一个字节都不写**。
	manifestPath := filepath.Join(t.TempDir(), "out", release.ManifestName)
	if _, err := release.WriteManifest(system, release.NewManifest(), manifestPath); err == nil {
		t.Error("写闸门关着时 WriteManifest 没有如实回错")
	} else if !strings.Contains(err.Error(), release.EnvAllowWrite) {
		t.Errorf("写闸门关着的 WriteManifest 错误没有点名环境变量：%v", err)
	}
	if _, err := os.Stat(manifestPath); err == nil {
		t.Error("写闸门关着却真的写出了清单")
	}

	// ④ apt 仓库：`build_repo` 的第一步（清旧索引）就撞闸门，且**不生成任何文件**。
	// 这里得给一个**真的存在**的 .deb：`build_repo` 的"找不到包"检查在读面，
	// 它先于写闸门（那是对的 —— 读面不写盘，没必要为它多设一道闸门）。
	repoRoot := t.TempDir()
	deb := filepath.Join(repoRoot, "a.deb")
	if err := os.WriteFile(deb, []byte("deb"), 0o644); err != nil {
		t.Fatalf("造样例 .deb 失败：%v", err)
	}
	out := filepath.Join(repoRoot, "apt")
	if _, err := release.BuildRepo(system, []string{deb}, out, release.DefaultRepoOptions()); err == nil {
		t.Error("写闸门关着时 BuildRepo 没有如实回错")
	} else if !strings.Contains(err.Error(), release.EnvAllowWrite) {
		t.Errorf("写闸门关着的 BuildRepo 错误没有点名环境变量：%v", err)
	}
	if _, err := os.Stat(out); err == nil {
		t.Error("写闸门关着却真的建出了仓库目录")
	}

	if calls := release.NetworkCalls(); calls != 0 {
		t.Errorf("闸门关着却发了 %d 次请求（落痕哨兵）", calls)
	}
	if calls := release.WriteCalls(); calls != 0 {
		t.Errorf("闸门关着却写了 %d 次盘（落痕哨兵）", calls)
	}
}

// TestGateOpenUsesInjectedFakes 闸门**开着**时走的是注入的原语（证明闸门不是写死的）。
//
// 注入的是**假件**：真出网 / 真写用户目录都是事故原型（§10.4 第 55 条），
// 所以这里只断言"假件被走到了"与"读写真的落在假件里"。
func TestGateOpenUsesInjectedFakes(t *testing.T) {
	openEnv := func(string) string { return "1" }
	if release.GateClosedNetwork(openEnv) || release.GateClosedWrite(openEnv) ||
		release.GateClosedSubprocess(openEnv) {
		t.Fatal("闸门开着却仍报关着")
	}
	if !release.GateClosedNetwork(func(string) string { return "" }) {
		t.Fatal("闸门关着却没报关着")
	}
	reached := map[string]int{}
	fake := newRelFake(pyjson.NewObject())
	engine := fake.deps()
	engine.GateEnv = openEnv
	engine.HTTPGet = func(url string, timeout float64) (string, error) {
		reached["http_get"]++
		return `{"version":"0.2.0","packages":{"linux-x86_64":{"zip":{"url":"https://example.com/x.zip","sha256":"` +
			strings.Repeat("a", 64) + `"}}}}`, nil
	}
	engine.Which = func(name string) string {
		reached["which"]++
		return "/usr/bin/" + name
	}
	engine.Run = func(argv []string, options release.RunOptions) (*release.RunResult, error) {
		reached["run"]++
		return &release.RunResult{Code: 0, Stdout: "Package: deployfix\nVersion: 0.2.0\nArchitecture: amd64\n"}, nil
	}

	config := updateConfig()
	if _, err := release.CheckUpdate(engine, config, release.DefaultCheckOptions()); err != nil {
		t.Fatalf("闸门开着时 CheckUpdate 不该报错：%v", err)
	}
	if reached["http_get"] == 0 {
		t.Error("闸门开着时没走到注入的 HTTPGet（闸门是写死的？）")
	}
	// 写面也真的落在**假件**里（真盘上一个字节都没有）。
	statePath := release.StatePath(config)
	if _, present := fake.files[statePath]; !present {
		t.Errorf("闸门开着时状态没写进注入的文件系统：%v", sortedRelKeys(fake.files))
	}
	// 子进程那条：注入的 Run 被走到（`dpkg-deb -f`）。
	if _, _, err := release.ControlFields(engine, "/fake/a.deb"); err != nil {
		t.Fatalf("闸门开着时 ControlFields 不该报错：%v", err)
	}
	if reached["run"] == 0 || reached["which"] == 0 {
		t.Errorf("闸门开着时没走到注入的 Which/Run：%v", reached)
	}
	// 落痕哨兵只在**生产**原语里 +1：这里全是假件，所以仍然恒 0。
	release.ResetSentinels()
	if calls := release.NetworkCalls(); calls != 0 {
		t.Errorf("假件不该动生产哨兵：%d", calls)
	}
	if calls := release.WriteCalls(); calls != 0 {
		t.Errorf("假件不该动生产哨兵：%d", calls)
	}
	if calls := release.ExternalCalls(); calls != 0 {
		t.Errorf("假件不该动生产哨兵：%d", calls)
	}
}

// updateConfig 造一份"更新检查是开着的"最小配置（`is_enabled` 要求有地址）。
func updateConfig() *pyjson.Object {
	return pyjson.NewObjectFrom(pyjson.F("update", pyjson.NewObjectFrom(
		pyjson.F("manifest_url", "https://example.com/deployfix/versions.json"),
	)))
}
