package win_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/install/win"
)

// openWinDeps 是"闸门全开"的装配（写盘 / 子进程都放行）—— 与 `acceptance/45` 的 ③ 段同形。
func openWinDeps() win.Deps {
	return win.System(win.SystemOptions{GateEnv: func(string) string { return "1" }})
}

// closedWinDeps 是"闸门全关"的装配（默认值就是关着）。
func closedWinDeps() win.Deps {
	return win.System(win.SystemOptions{GateEnv: func(string) string { return "" }})
}

// TestNotMigratedForMatchesBareNames 登记表里的 `Function` 是**给人看的**（名字后面挂着
// `（…）` 说明），而调用点写的是**裸函数名** ⇒ 查找必须按裸名匹配。
//
// 这条判据是**实测抓出来的**：2026-10-11 之前是 `==` 逐字比，于是
// `NotMigratedFor("docker_setup.relaunch_as_admin")`（`docker.go` 的提权出口）与
// `NotMigratedFor("win_installer.build_setup")`（本包 `build` 子命令的出口）
// **一条都匹配不上**，用户看到的是「这个函数没有进 NotMigratedModules —— 先登记再回错」
// —— 一条**假的欠账**，正好把登记表的意义抹掉。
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
	// 真没登记的仍要回兜底（别把兜底也修掉了）。
	fallback := win.NotMigratedFor("这个函数不存在")
	if fallback.Depends != "（未登记）" {
		t.Errorf("没登记的必须回兜底，实际 %q", fallback.Depends)
	}
}

// TestRunMainUsageIsLoud 空参数 / 未知子命令都回 **2** 且说了要什么（argparse 也是 2）。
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

// TestRunMainBuildStaysLoudAndDistinguishesUsage `build` 那条路**响亮回未迁移**，
// 而"参数敲错"仍回 2 —— 两个码不许混（自动化要分得出"我敲错了"和"这版还没做"）。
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

// TestRunMainManifestIsGateHonest 闸门关着时**三份 YAML 一份都不落**，且回 1 + 说了为什么。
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

// TestRunMainManifestPrintsThreeKindsInOrder 三件套**逐条两空格缩进**、顺序 version→installer→locale
// （参考实现的 `for kind, path in files.items(): safe_print(f"  {kind}: {path}")`）。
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

// TestRunMainManifestSilentSwitchIsInnoAware（v0.56.185）：正式交付的 Windows 安装器是
// **Inno Setup 的向导壳**，它只认 `/VERYSILENT`（不认内层自研 exe 的 `/S`）。
// 渠道脚本因此必须能把这个开关传下来 —— 不给时生成出来的清单必须**逐字节仍是 `/S`**。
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
	// 五处 = 顶层 Silent / SilentWithProgress / Upgrade 三行 + `Installers[]` 里的两行
	// （与 `packaging.go` 那两段拼装逐处对应）。
	// ① 缺省：五处仍是 `/S`（内层自研 exe 那条路的行为一个字节没变）。
	byDefault := read()
	if strings.Count(byDefault, ": /S") != 5 || strings.Contains(byDefault, "/VERYSILENT") {
		t.Errorf("缺省应当是五处 `/S`、不许出现 VERYSILENT：\n%s", byDefault)
	}
	// ② 显式给 Inno 的开关：五处都换成它（winget 的 `--silent` 才真的静默）。
	inno := read("--silent-switch", "/VERYSILENT")
	if strings.Count(inno, ": /VERYSILENT") != 5 {
		t.Errorf("`--silent-switch /VERYSILENT` 应当落在五处（三行顶层 + 两行 Installers）：\n%s", inno)
	}
	if strings.Contains(inno, "  Silent: /S") {
		t.Errorf("给了 Inno 开关之后不该还留 `/S`（Inno 不认它，会弹向导）：\n%s", inno)
	}
}

// TestRunMainManifestValidateStaysHonest `--validate` 在没有 winget 的机器上
// **回 1 且说清"没法校验"**（如实记录，不假装验过）。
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
