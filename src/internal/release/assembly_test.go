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

func TestGateClosedNeverTouchesPrimitives(t *testing.T) {
	release.ResetSentinels()
	system := release.System(release.SystemOptions{GateEnv: func(string) string { return "" }})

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

func TestGateClosedBusinessLayerSaysNotExecuted(t *testing.T) {
	release.ResetSentinels()
	closed := func(string) string { return "" }
	system := release.System(release.SystemOptions{GateEnv: closed})
	config := updateConfig()

	if info, err := release.CheckUpdate(system, config, release.DefaultCheckOptions()); err == nil {
		t.Errorf("闸门关着时 CheckUpdate 把结果吞成了 (nil, nil)（= 界面上显示「已是最新」）：info=%v", info)
	} else if !release.IsGateClosed(err) {
		t.Errorf("闸门关着时 CheckUpdate 回的不是闸门错误：%v", err)
	} else if !strings.Contains(err.Error(), release.EnvAllowNetwork) {
		t.Errorf("闸门关着时 CheckUpdate 的错误没有点名环境变量：%v", err)
	}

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

	manifestPath := filepath.Join(t.TempDir(), "out", release.ManifestName)
	if _, err := release.WriteManifest(system, release.NewManifest(), manifestPath); err == nil {
		t.Error("写闸门关着时 WriteManifest 没有如实回错")
	} else if !strings.Contains(err.Error(), release.EnvAllowWrite) {
		t.Errorf("写闸门关着的 WriteManifest 错误没有点名环境变量：%v", err)
	}
	if _, err := os.Stat(manifestPath); err == nil {
		t.Error("写闸门关着却真的写出了清单")
	}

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
