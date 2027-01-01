package win_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/install/win"
)

func openWinDeps() win.Deps {
	return win.System(win.SystemOptions{GateEnv: func(string) string { return "1" }})
}

// closedWinDeps 是"闸门全关"的装配（默认值就是关着）。
func closedWinDeps() win.Deps {
	return win.System(win.SystemOptions{GateEnv: func(string) string { return "" }})
}

func TestNotMigratedForMatchesBareNames(t *testing.T) {
	for _, name := range []string{
		"docker_setup.relaunch_as_admin",
		"win_installer.build_setup",
		"win_setup_gui.gui_available",
	} {
		got := win.NotMigratedFor(name)
		if got.Depends == "（未登记）" {
			t.Errorf("%s 明明登记着，却被当成「未登记」：%q", name, got.Why)
		}
		if !strings.HasPrefix(got.Function, name) {
			t.Errorf("%s 取回来的登记名对不上：%q", name, got.Function)
		}
	}
	fallback := win.NotMigratedFor("这个函数不存在")
	if fallback.Depends != "（未登记）" {
		t.Errorf("没登记的必须回兜底，实际 %q", fallback.Depends)
	}
}

func TestRunMainUsageIsLoud(t *testing.T) {
	for _, args := range [][]string{{}, {"frobnicate"}} {
		var buffer bytes.Buffer
		code := win.RunMain(openWinDeps(), args, &buffer)
		if code != 2 {
			t.Errorf("%v 的退出码 = %d，期望 2（参数错）", args, code)
		}
		if !strings.Contains(buffer.String(), "用法错误（win_installer）：") {
			t.Errorf("%v 的文案没有用法错误前缀：%q", args, buffer.String())
		}
	}
}

func TestRunMainBuildStaysLoudAndDistinguishesUsage(t *testing.T) {
	var usage bytes.Buffer
	if code := win.RunMain(openWinDeps(), []string{"build"}, &usage); code != 2 {
		t.Errorf("`build`（缺位置参数）的退出码 = %d，期望 2", code)
	}
	if !strings.Contains(usage.String(), "需要一个位置参数：产物 zip") {
		t.Errorf("缺位置参数的文案不对：%q", usage.String())
	}

	var loud bytes.Buffer
	code := win.RunMain(openWinDeps(), []string{"build", "client.zip", "--version", "1.2.3"}, &loud)
	if code != 1 {
		t.Errorf("`build` 的退出码 = %d，期望 1（这一步没做）", code)
	}
	text := loud.String()
	if !strings.Contains(text, "✗ ") || !strings.Contains(text, "未迁移：") {
		t.Errorf("`build` 没有响亮回未迁移（= 静默假成功）：%q", text)
	}
	if !strings.Contains(text, "win_installer.build_setup") {
		t.Errorf("`build` 的未迁移文案没点名 `win_installer.build_setup`：%q", text)
	}
}

// TestRunMainManifestRequiresVersionAndURL 两个 `required=True` 的参数缺一不可（argparse 同）。
func TestRunMainManifestRequiresVersionAndURL(t *testing.T) {
	var version bytes.Buffer
	code := win.RunMain(openWinDeps(),
		[]string{"manifest", "setup.exe", "--url", "https://example.com/x.exe"}, &version)
	if code != 2 || !strings.Contains(version.String(), "缺少必填参数 --version") {
		t.Errorf("缺 --version 应当是 2 + 点名：%d %q", code, version.String())
	}

	var url bytes.Buffer
	code = win.RunMain(openWinDeps(),
		[]string{"manifest", "setup.exe", "--version", "1.2.3"}, &url)
	if code != 2 || !strings.Contains(url.String(), "缺少必填参数 --url") {
		t.Errorf("缺 --url 应当是 2 + 点名：%d %q", code, url.String())
	}
}

func TestRunMainManifestIsGateHonest(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "deployfix-setup-windows-x86_64-1.2.3.exe")
	if err := os.WriteFile(exe, []byte("MZ"), 0o644); err != nil {
		t.Fatal(err)
	}
	var buffer bytes.Buffer
	code := win.RunMain(closedWinDeps(), []string{"manifest", exe,
		"--version", "1.2.3", "--url", "https://example.com/x.exe",
		"--out", filepath.Join(dir, "winget")}, &buffer)
	if code != 1 {
		t.Errorf("闸门关着时退出码 = %d，期望 1（没有静默成功）", code)
	}
	if !strings.Contains(buffer.String(), "✗ ") {
		t.Errorf("闸门关着时没有响亮报错：%q", buffer.String())
	}
	entries, err := os.ReadDir(filepath.Join(dir, "winget"))
	if err == nil && len(entries) != 0 {
		t.Errorf("闸门关着时竟然落了 %d 个文件", len(entries))
	}
}

func TestRunMainManifestPrintsThreeKindsInOrder(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "deployfix-setup-windows-x86_64-1.2.3.exe")
	if err := os.WriteFile(exe, []byte("MZ"), 0o644); err != nil {
		t.Fatal(err)
	}
	outDir := filepath.Join(dir, "winget")
	var buffer bytes.Buffer
	code := win.RunMain(openWinDeps(), []string{"manifest", exe,
		"--version", "1.2.3", "--url", "https://example.com/x.exe",
		"--out", outDir}, &buffer)
	if code != 0 {
		t.Fatalf("退出码 = %d，期望 0：%q", code, buffer.String())
	}
	lines := strings.Split(strings.TrimRight(buffer.String(), "\n"), "\n")
	if len(lines) != 3 {
		t.Fatalf("应当恰好印三行：%q", buffer.String())
	}
	for index, kind := range []string{"version", "installer", "locale"} {
		if !strings.HasPrefix(lines[index], "  "+kind+": ") {
			t.Errorf("第 %d 行应当是 `  %s: …`，实际 %q", index+1, kind, lines[index])
		}
		path := strings.TrimPrefix(lines[index], "  "+kind+": ")
		if !strings.HasPrefix(path, outDir) {
			t.Errorf("第 %d 行的落点不在 --out 里：%q", index+1, path)
		}
		if _, err := os.Stat(path); err != nil {
			t.Errorf("第 %d 行点名的文件不在盘上：%v", index+1, err)
		}
	}
}

func TestRunMainManifestSilentSwitchIsInnoAware(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "deployfix-setup-windows-x86_64-1.2.3.exe")
	if err := os.WriteFile(exe, []byte("MZ"), 0o644); err != nil {
		t.Fatal(err)
	}
	read := func(switches ...string) string {
		t.Helper()
		outDir := filepath.Join(t.TempDir(), "winget")
		args := append([]string{"manifest", exe, "--version", "1.2.3",
			"--url", "https://example.com/x.exe", "--out", outDir}, switches...)
		var buffer bytes.Buffer
		if code := win.RunMain(openWinDeps(), args, &buffer); code != 0 {
			t.Fatalf("退出码 = %d：%q", code, buffer.String())
		}
		raw, err := os.ReadFile(filepath.Join(outDir, "DeployFix.DeployFix.installer.yaml"))
		if err != nil {
			t.Fatalf("读清单失败：%v", err)
		}
		return string(raw)
	}
	byDefault := read()
	if strings.Count(byDefault, ": /S") != 5 || strings.Contains(byDefault, "/VERYSILENT") {
		t.Errorf("缺省应当是五处 `/S`、不许出现 VERYSILENT：\n%s", byDefault)
	}
	inno := read("--silent-switch", "/VERYSILENT")
	if strings.Count(inno, ": /VERYSILENT") != 5 {
		t.Errorf("`--silent-switch /VERYSILENT` 应当落在五处（三行顶层 + 两行 Installers）：\n%s", inno)
	}
	if strings.Contains(inno, "  Silent: /S") {
		t.Errorf("给了 Inno 开关之后不该还留 `/S`（Inno 不认它，会弹向导）：\n%s", inno)
	}
}

func TestRunMainManifestValidateStaysHonest(t *testing.T) {
	deps := openWinDeps()
	if deps.Which("winget") != "" {
		t.Skip("本机居然有 winget —— 这条判据的「没有 winget」那一支就测不到了")
	}
	dir := t.TempDir()
	exe := filepath.Join(dir, "deployfix-setup-windows-x86_64-1.2.3.exe")
	if err := os.WriteFile(exe, []byte("MZ"), 0o644); err != nil {
		t.Fatal(err)
	}
	var buffer bytes.Buffer
	code := win.RunMain(deps, []string{"manifest", exe,
		"--version", "1.2.3", "--url", "https://example.com/x.exe",
		"--out", filepath.Join(dir, "winget"), "--validate"}, &buffer)
	if code != 1 {
		t.Errorf("--validate 在没有 winget 时退出码 = %d，期望 1", code)
	}
	if !strings.Contains(buffer.String(), "✗ ") || !strings.Contains(buffer.String(), "没法校验") {
		t.Errorf("--validate 没有如实说「没法校验」：%q", buffer.String())
	}
	// 三件套仍要印（校验归校验，清单该落的已经落了）。
	if !strings.Contains(buffer.String(), "  version: ") {
		t.Errorf("--validate 时三件套清单没有印出来：%q", buffer.String())
	}
}
