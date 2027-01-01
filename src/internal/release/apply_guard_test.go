package release_test

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/release"
)

func applyGuardFake(t *testing.T, root string, scriptVersion string) (*applyFake, string) {
	t.Helper()
	home := t.TempDir()
	// staging 落点与生产一致：`stagingDirFor` = 包所在目录 + `/deployfix-update-stage`。
	stage := filepath.ToSlash(filepath.Join(home, "deployfix-update-stage"))
	pkg := filepath.ToSlash(filepath.Join(home, "pkg.zip"))
	caseObj := pyjson.NewObjectFrom(
		pyjson.F("fn", "apply_update"),
		pyjson.F("root", filepath.ToSlash(root)),
		pyjson.F("package", pkg),
		pyjson.F("runner", true),
		pyjson.F("output", "DeployFix "+scriptVersion+"\n"),
		pyjson.F("fs", pyjson.NewObjectFrom(
			pyjson.F("dirs", []any{
				filepath.ToSlash(root),
				filepath.ToSlash(filepath.Join(root, "app")),
				filepath.ToSlash(filepath.Join(root, "app", "DeployFix")),
			}),
			pyjson.F("files", pyjson.NewObjectFrom(
				pyjson.F(filepath.ToSlash(filepath.Join(root, "install.json")),
					`{"schema": 1, "version": "0.1.0"}`),
				pyjson.F(filepath.ToSlash(filepath.Join(root, "app", "DeployFix", "DeployFix.exe")),
					"old"))),
		)),
		pyjson.F("extracts", pyjson.NewObjectFrom(
			pyjson.F(pkg, pyjson.NewObjectFrom(
				pyjson.F("DeployFix/DeployFix", "new"))),
		)),
	)
	fake := newApplyFake(caseObj)
	fake.installs[stage] = scriptVersion
	return fake, pkg
}

func TestApplyUpdateRequiresExplicitInstaller(t *testing.T) {
	root := "/fake/root"
	fake, pkg := applyGuardFake(t, root, "0.99.0")
	deps := fake.deps()

	result := release.ApplyUpdate(deps, pkg, release.ApplyOptions{
		Root:          root,
		ExpectVersion: "0.99.0",
		Runner:        func([]string) string { return "DeployFix 0.99.0\n" },
	})
	if result.Applied {
		t.Fatalf("没注入安装动作却报 applied=true：%v", result.Steps)
	}
	if !strings.Contains(result.Error, "安装动作未接线") {
		t.Errorf("措辞不是「未接线」：%q", result.Error)
	}
	if strings.Contains(result.Error, "失败，已回滚") {
		t.Errorf("落进了「试过了但失败」的形状（那会让人以为真装过）：%q", result.Error)
	}
	if !fake.dirs[root+"/app"] {
		t.Errorf("旧目录没有回滚回来：dirs=%v steps=%v", sortedRelTrue(fake.dirs), result.Steps)
	}
	for _, call := range fake.calls {
		if _, present := call.Get("install"); present {
			t.Errorf("nil Installer 竟然调到了 installer 假件：%v", call)
		}
	}
}

func TestApplyChainGatesClosedNeverTouchesPrimitives(t *testing.T) {
	release.ResetSentinels()
	closed := func(string) string { return "" }
	system := release.System(release.SystemOptions{GateEnv: closed})

	applied := release.ApplyUpdate(system, "/tmp/apply-guard-none.zip", release.ApplyOptions{})
	appImage := release.ApplyAppImageUpdate(system, "/tmp/apply-guard-a", "/tmp/apply-guard-b",
		release.AppImageApplyOptions{})
	want := "未执行（闸门未开：" + release.EnvAllowWrite + "=1）"
	if applied.Error != want {
		t.Errorf("apply_update 的措辞不对：%q", applied.Error)
	}
	if appImage.Error != want {
		t.Errorf("apply_appimage 的措辞不对：%q", appImage.Error)
	}
	if applied.Steps != nil || appImage.Steps != nil {
		t.Errorf("关着闸门却有 steps（= 走过了某一步）：%v / %v", applied.Steps, appImage.Steps)
	}
	if calls := release.NetworkCalls(); calls != 0 {
		t.Errorf("关着闸门还出网了：%d", calls)
	}
	if calls := release.WriteCalls(); calls != 0 {
		t.Errorf("关着闸门还写盘了：%d", calls)
	}
	if calls := release.ExternalCalls(); calls != 0 {
		t.Errorf("关着闸门还起了子进程：%d", calls)
	}
	for name, err := range map[string]error{
		"Move":       system.FS.Move("/tmp/a", "/tmp/b"),
		"Chmod":      system.FS.Chmod("/tmp/a", 0o755),
		"ExtractZip": system.FS.ExtractZip("/tmp/a.zip", "/tmp/a"),
	} {
		if err == nil || !strings.Contains(err.Error(), release.EnvAllowWrite) {
			t.Errorf("%s 没在写闸门上跳闸：%v", name, err)
		}
	}
	if calls := release.WriteCalls(); calls != 0 {
		t.Errorf("写闸门关着时三个写原语居然加了哨兵：%d", calls)
	}
	if system.FS.InstallManifest(t.TempDir()) != nil {
		t.Error("空目录竟然读出了安装清单")
	}
}

func TestDeferredSupportedMatchesGoos(t *testing.T) {
	if got, want := release.DeferredSupported(), runtime.GOOS == "windows"; got != want {
		t.Errorf("DeferredSupported()=%v，但 GOOS=%s", got, runtime.GOOS)
	}
}

func TestDeferredScriptTextIsCmdSafe(t *testing.T) {
	text := release.DeferredScriptText("DeployFix/DeployFix.exe")
	for _, r := range text {
		if r > 127 {
			t.Fatalf("正文里有非 ASCII 字符：%q", r)
		}
	}
	if strings.Contains(strings.ReplaceAll(text, "\r\n", ""), "\n") {
		t.Error("有 LF-only 的换行（cmd.exe 对 LF-only 的批处理会跳行）")
	}
	if !strings.HasSuffix(text, "pause\r\n") {
		t.Error("末尾不是 pause（双击后用户看不到结局就闪退了）")
	}
	if !strings.Contains(text, `set "EXE=%PAYLOAD%\DeployFix/DeployFix.exe"`) {
		t.Error("EXE 那一行没把 exe 相对路径插进去")
	}
	if _, err := os.Stat(filepath.Join(t.TempDir(), "never")); err == nil {
		t.Error("空的临时目录竟然存在文件")
	}
}

func TestProductionApplyOptionsWiresTheRealInstaller(t *testing.T) {
	opts := release.ProductionApplyOptions("D:/some/root", "1.2.3")
	if opts.Installer == nil {
		t.Fatal("ProductionApplyOptions 没注入 Installer —— update 真要换版本时会回「安装动作未接线」")
	}
	// 钉"就是那一个"：Go 里函数值不可比较，只能比反射指针。
	want := reflect.ValueOf(release.ClientInstallBridge).Pointer()
	got := reflect.ValueOf(opts.Installer).Pointer()
	if got != want {
		t.Errorf("Installer 不是 ClientInstallBridge（got=%#x want=%#x）："+
			"生产桥只有一处（`release.ClientInstallBridge`），换成别的就是判据分叉", got, want)
	}
	if opts.Root != "D:/some/root" || opts.ExpectVersion != "1.2.3" {
		t.Errorf("Root/ExpectVersion 没原样带过去：%q / %q", opts.Root, opts.ExpectVersion)
	}
}
