package cli_test

// 第十二批 · S2 轨（C 组四条）：`client` / `update` / `install-client` /
// `uninstall-client` 的接线判据。
//
// 这一组三条会**真写安装目录**（闸门族在 `internal/install` / `internal/release` 的
// 生产原语上）—— 单测里全部走注入的假件，**一次真写盘都不发生**；
// 真机验收（`acceptance/61`）**一律用临时 `--root`**（D52：绝不许碰用户的真安装目录）。

import (
	"errors"
	"strings"
	"testing"

	"deployfix/src/internal/cli"
	"deployfix/src/internal/clientshell"
	"deployfix/src/internal/install"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/release"
	"deployfix/src/internal/setupwizard"
)

// ── `client` ────────────────────────────────────────────────────────────────

func TestClientPrintsAddressHintsAndUpdate(t *testing.T) {
	deps := systemForTest(t)
	shells := []clientshell.ShellOptions{}
	runs := []clientshell.RunOptions{}
	deps.ClientShellRun = func(shell clientshell.ShellOptions,
		run clientshell.RunOptions) (*clientshell.Session, error) {
		shells = append(shells, shell)
		runs = append(runs, run)
		session := clientshell.NewSession("http://127.0.0.1:8988", "tok")
		session.Window = "browser"
		session.Hints = []string{"容器后端不可用", "建议装 Docker"}
		session.Update = pyjson.NewObjectFrom(
			pyjson.F("available", "1.2.3"), pyjson.F("current", "1.2.2"),
			pyjson.F("url", "https://example.invalid/dl"))
		return session, nil
	}
	code, out, errText := runCommandForTest(t, deps, "client", "--tray", "--stop-on-exit",
		"--check-update")
	if code != cli.ExitOK {
		t.Fatalf("退出码 %d：%q / %q", code, out, errText)
	}
	for _, want := range []string{
		"✓ 界面地址 http://127.0.0.1:8988（窗口后端：browser）",
		"提示：容器后端不可用；建议装 Docker",
		"新版本可用：1.2.3（当前 1.2.2）　https://example.invalid/dl",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("缺少 %q：%q", want, out)
		}
	}
	if len(runs) != 1 {
		t.Fatalf("Shell.Run 调用次数 %d", len(runs))
	}
	// `window=not (no_window or url_only)`、`block=True`（CLI 是前台命令）。
	// v0.56.64（用户第 4 条）：`--stop-on-exit` **不再**走挂在 `Shell.Run` defer 上的老路
	// （那条会在用户关窗之前就杀引擎）；生产改传 `StopEngineAfterWindow`（关窗之后再停 + 等它真死）。
	if !runs[0].Window || !runs[0].Block || !runs[0].Tray || runs[0].StopOnExit ||
		!runs[0].StopEngineAfterWindow || !runs[0].CheckUpdate || runs[0].URLOnly {
		t.Errorf("RunOptions 不对：%+v", runs[0])
	}
	if len(shells) != 1 || !shells[0].ConfigGiven || shells[0].Say == nil {
		t.Errorf("ShellOptions 不对：%+v", shells[0])
	}
}

// v0.56.65（用户第 3 条）：关窗动作的**取值链**（`--close-action` > `[client] close_action` > 默认
// `tray`），以及"关窗那一刻现场重读"的那一格（设置改完不必重启客户端）。
//
// 为什么这条判据必需：这条链有三处来源，最容易出的错就是"三处各说各话"（设置页写了 exit、
// 命令行没给，结果关窗还是收进托盘）。
func TestClientCloseActionComesFromTheFlagThenTheConfig(t *testing.T) {
	cases := []struct {
		name     string
		args     []string
		config   map[string]any
		want     string
		wantKnow bool
	}{
		{
			name:   "命令行给 exit ⇒ 赢过配置",
			args:   []string{"client", "--close-action", "exit"},
			config: map[string]any{"client": map[string]any{"close_action": "tray"}},
			want:   clientshell.CloseActionExit, wantKnow: true,
		},
		{
			name:   "命令行没给 ⇒ 读配置里的 exit",
			args:   []string{"client"},
			config: map[string]any{"client": map[string]any{"close_action": "exit"}},
			want:   clientshell.CloseActionExit, wantKnow: true,
		},
		{
			name:   "配置里没有这一项 ⇒ 默认 tray（docker 同款）",
			args:   []string{"client"},
			config: map[string]any{},
			want:   clientshell.CloseActionTray, wantKnow: true,
		},
		{
			name:   "配置里写了个认不出的值 ⇒ 回默认 tray 但 known=false（壳要如实说一句）",
			args:   []string{"client"},
			config: map[string]any{"client": map[string]any{"close_action": "minimize"}},
			want:   clientshell.CloseActionTray, wantKnow: false,
		},
	}
	for _, testCase := range cases {
		deps := systemForTest(t)
		config := testCase.config
		deps.LoadConfig = func() (map[string]any, error) { return config, nil }
		shells := []clientshell.ShellOptions{}
		runs := []clientshell.RunOptions{}
		deps.ClientShellRun = func(shell clientshell.ShellOptions,
			run clientshell.RunOptions) (*clientshell.Session, error) {
			shells = append(shells, shell)
			runs = append(runs, run)
			session := clientshell.NewSession("http://127.0.0.1:8988", "tok")
			session.Window = "browser"
			return session, nil
		}
		code, out, errText := runCommandForTest(t, deps, testCase.args...)
		if code != cli.ExitOK {
			t.Fatalf("%s：退出码 %d：%q / %q", testCase.name, code, out, errText)
		}
		if len(runs) != 1 || len(shells) != 1 {
			t.Fatalf("%s：Shell.Run 调用次数 runs=%d shells=%d", testCase.name, len(runs), len(shells))
		}
		if runs[0].CloseAction != testCase.want {
			t.Errorf("%s：`RunOptions.CloseAction` = %q，期望 %q",
				testCase.name, runs[0].CloseAction, testCase.want)
		}
		if shells[0].CloseActionReader == nil {
			t.Fatalf("%s：没有交上 `CloseActionReader`（关窗那一刻就没法重读配置了）", testCase.name)
		}
		action, known := shells[0].CloseActionReader()
		if action != testCase.want || known != testCase.wantKnow {
			t.Errorf("%s：Reader 回 (%q, %v)，期望 (%q, %v)",
				testCase.name, action, known, testCase.want, testCase.wantKnow)
		}
	}
}

func TestClientURLOnlyPrintsBareAddressLine(t *testing.T) {
	deps := systemForTest(t)
	deps.ClientShellRun = func(_ clientshell.ShellOptions,
		run clientshell.RunOptions) (*clientshell.Session, error) {
		if run.Window {
			t.Error("`--url-only` **不许**开窗（`window=not (no_window or url_only)`）")
		}
		session := clientshell.NewSession("http://127.0.0.1:8988", "tok")
		session.Window = "none"
		return session, nil
	}
	code, out, _ := runCommandForTest(t, deps, "client", "--url-only")
	if code != cli.ExitOK {
		t.Fatalf("退出码 %d：%q", code, out)
	}
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if len(lines) < 1 || lines[0] != "http://127.0.0.1:8988" {
		t.Fatalf("`--url-only` 的第一行必须是**地址本身、不带任何后缀**：%q", out)
	}
	if !strings.Contains(out, "窗口后端：none") {
		t.Errorf("缺少窗口后端那一行：%q", out)
	}
}

func TestClientConfigErrorStillStartsAndSetupRuns(t *testing.T) {
	deps := systemForTest(t)
	deps.LoadConfig = func() (map[string]any, error) {
		return nil, errors.New("配置坏了")
	}
	setupCalls := []setupwizard.RunSetupOptions{}
	deps.SetupRun = func(opts setupwizard.RunSetupOptions) (*setupwizard.SetupResult, error) {
		setupCalls = append(setupCalls, opts)
		return &setupwizard.SetupResult{Steps: []setupwizard.StepResult{
			{Title: "容器后端", Status: "block", Detail: "没有 Docker"},
		}}, nil
	}
	deps.ClientShellRun = func(clientshell.ShellOptions,
		clientshell.RunOptions) (*clientshell.Session, error) {
		session := clientshell.NewSession("http://127.0.0.1:8988", "tok")
		session.Window = "none"
		return session, nil
	}
	code, out, _ := runCommandForTest(t, deps, "client", "--setup")
	if code != cli.ExitOK {
		t.Fatalf("退出码 %d：%q", code, out)
	}
	if !strings.Contains(out, "配置有问题（仍会尝试启动）：配置坏了") {
		t.Errorf("配置坏掉时必须如实说、而且**仍要启动**：%q", out)
	}
	if !strings.Contains(out, "向导里有阻断项：界面仍会打开，可在里面继续处理") {
		t.Errorf("向导阻断项那一句不对：%q", out)
	}
	if len(setupCalls) != 1 || !setupCalls[0].Interactive || !setupCalls[0].WithSelfcheck {
		t.Errorf("`--setup` 的向导入参不对：%+v", setupCalls)
	}
}

func TestClientShellErrorIsNonZero(t *testing.T) {
	deps := systemForTest(t)
	deps.ClientShellRun = func(clientshell.ShellOptions,
		clientshell.RunOptions) (*clientshell.Session, error) {
		return nil, errors.New("引擎起不来")
	}
	code, out, _ := runCommandForTest(t, deps, "client")
	if code != cli.ExitBusiness || !strings.Contains(out, "引擎起不来") {
		t.Fatalf("壳报错要非 0 且原样打：code=%d out=%q", code, out)
	}
}

// ── `install-client` / `uninstall-client` ──────────────────────────────────

func TestInstallClientDryRunPrintsPlanAndTouchesNothing(t *testing.T) {
	deps := systemForTest(t)
	deps.ClientPlanInstall = func(source string, root string) (*pyjson.Object, error) {
		if source != "/tmp/pkg.zip" || root != "/tmp/root" {
			t.Errorf("入参转发不对：%q %q", source, root)
		}
		return pyjson.NewObjectFrom(
			pyjson.F("root", "/tmp/root"), pyjson.F("exe", "/tmp/root/app/df.exe"),
			pyjson.F("steps", []any{"安装源：/tmp/pkg.zip", "安装到：/tmp/root"})), nil
	}
	deps.ClientInstall = func(string, install.ClientInstallOptions) (*install.ClientInstallResult, error) {
		t.Error("`--dry-run` **不许**真装")
		return nil, nil
	}
	code, out, _ := runCommandForTest(t, deps, "install-client", "/tmp/pkg.zip",
		"--root", "/tmp/root", "--dry-run")
	if code != cli.ExitOK {
		t.Fatalf("退出码 %d：%q", code, out)
	}
	if !strings.Contains(out, "安装计划（未做任何改动）：") ||
		!strings.Contains(out, "  · 安装源：/tmp/pkg.zip") ||
		!strings.Contains(out, "  · 安装到：/tmp/root") {
		t.Errorf("计划没逐行打出来：%q", out)
	}
}

func TestInstallClientPrintsSixLinesAndForwardsOptions(t *testing.T) {
	deps := systemForTest(t)
	seen := []install.ClientInstallOptions{}
	deps.ClientInstall = func(source string, opts install.ClientInstallOptions) (
		*install.ClientInstallResult, error) {
		if source != "/tmp/pkg.zip" {
			t.Errorf("安装源转发不对：%q", source)
		}
		seen = append(seen, opts)
		return &install.ClientInstallResult{
			Root: "/tmp/root", Exe: "/tmp/root/app/df.exe", Version: "1.0.0",
			DataDir: "/home/u/.deployfix", Launchers: []string{"df", "df.cmd"},
			Shortcuts: []string{"开始菜单/妙手"}, Verified: true,
		}, nil
	}
	code, out, _ := runCommandForTest(t, deps, "install-client", "/tmp/pkg.zip",
		"--root", "/tmp/root", "--force", "--shortcut")
	if code != cli.ExitOK {
		t.Fatalf("退出码 %d：%q", code, out)
	}
	for _, want := range []string{
		"✓ 安装完成：/tmp/root", "  程序：/tmp/root/app/df.exe（1.0.0）",
		"  入口：df、df.cmd", "  快捷方式：开始菜单/妙手",
		"  数据目录（不动）：/home/u/.deployfix", "  自检：通过",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("缺少 %q：%q", want, out)
		}
	}
	if len(seen) != 1 {
		t.Fatalf("ClientInstall 调用次数 %d", len(seen))
	}
	// `verify=not no_verify`（默认自检）+ 参考实现的 `timeout=300`。
	if !seen[0].Force || !seen[0].Shortcut || !seen[0].Verify ||
		seen[0].Timeout != 300 || seen[0].Root != "/tmp/root" || seen[0].Say == nil {
		t.Errorf("安装入参不对：%+v", seen[0])
	}
}

func TestInstallClientGateClosedIsPrintedVerbatim(t *testing.T) {
	deps := systemForTest(t)
	deps.ClientInstall = func(string, install.ClientInstallOptions) (
		*install.ClientInstallResult, error) {
		return nil, install.ErrWriteGateClosed
	}
	code, out, _ := runCommandForTest(t, deps, "install-client", "/tmp/pkg.zip",
		"--root", "/tmp/root")
	if code != cli.ExitBusiness {
		t.Fatalf("退出码 %d（期望 1）", code)
	}
	if !strings.Contains(out, "写盘未执行（闸门未开：DEPLOYFIX_INSTALL_ALLOW_WRITE=1）") {
		t.Errorf("闸门原文必须原样打出来：%q", out)
	}
}

func TestInstallClientNoVerifySkipsSelfcheck(t *testing.T) {
	deps := systemForTest(t)
	seen := install.ClientInstallOptions{}
	deps.ClientInstall = func(_ string, opts install.ClientInstallOptions) (
		*install.ClientInstallResult, error) {
		seen = opts
		return &install.ClientInstallResult{Root: "/r", Exe: "/r/df", DataDir: "/d",
			VerifyOutput: "（跳过了自检）"}, nil
	}
	code, out, _ := runCommandForTest(t, deps, "install-client", "src", "--no-verify")
	if code != cli.ExitOK {
		t.Fatalf("退出码 %d：%q", code, out)
	}
	if seen.Verify {
		t.Error("`--no-verify` 必须折成 verify=false")
	}
	if !strings.Contains(out, "  程序：/r/df（版本未知）") ||
		!strings.Contains(out, "  自检：（跳过了自检）") {
		t.Errorf("未自检那一档的文案不对：%q", out)
	}
}

func TestUninstallClientNotInstalledIsNonZero(t *testing.T) {
	deps := systemForTest(t)
	deps.ClientUninstall = func(install.ClientUninstallOptions) (*pyjson.Object, error) {
		return pyjson.NewObjectFrom(pyjson.F("root", "/tmp/root"),
			pyjson.F("removed", false), pyjson.F("reason", "未安装")), nil
	}
	code, out, _ := runCommandForTest(t, deps, "uninstall-client", "--root", "/tmp/root")
	if code != cli.ExitBusiness || !strings.Contains(out, "未安装（检查位置：/tmp/root）") {
		t.Fatalf("未安装那一档：code=%d out=%q", code, out)
	}
}

func TestUninstallClientPurgeForwardsAndPrints(t *testing.T) {
	deps := systemForTest(t)
	seen := install.ClientUninstallOptions{}
	deps.ClientUninstall = func(opts install.ClientUninstallOptions) (*pyjson.Object, error) {
		seen = opts
		return pyjson.NewObjectFrom(pyjson.F("root", "/tmp/root"), pyjson.F("removed", true),
			pyjson.F("purged", "/tmp/root/data")), nil
	}
	code, out, _ := runCommandForTest(t, deps, "uninstall-client", "--root", "/tmp/root", "--purge")
	if code != cli.ExitOK {
		t.Fatalf("退出码 %d：%q", code, out)
	}
	if !strings.Contains(out, "✓ 已卸载：/tmp/root") ||
		!strings.Contains(out, "  数据目录已一并删除：/tmp/root/data") {
		t.Errorf("卸载成功那两行不对：%q", out)
	}
	if !seen.Purge || seen.Root != "/tmp/root" || seen.Say == nil {
		t.Errorf("卸载入参不对：%+v", seen)
	}
}

// ── `update` ────────────────────────────────────────────────────────────────

func updateDeps(t *testing.T) cli.Deps {
	t.Helper()
	deps := systemForTest(t)
	deps.LoadConfig = func() (map[string]any, error) {
		return map[string]any{"update": map[string]any{"manifest_url": "https://x/versions.json"}}, nil
	}
	deps.UpdateEnabled = func() bool { return true }
	deps.UpdateInstallationForm = func(string) string { return "zip" }
	deps.UpdateReadInstallManifest = func(string) *pyjson.Object {
		return pyjson.NewObjectFrom(pyjson.F("version", "1.0.0"))
	}
	return deps
}

func TestUpdateUnknownFormIsUsageError(t *testing.T) {
	deps := updateDeps(t)
	code, out, _ := runCommandForTest(t, deps, "update", "--form", "rpm")
	if code != cli.ExitUsage {
		t.Fatalf("退出码 %d（期望 2 = 用法错误）", code)
	}
	if !strings.Contains(out, "✗ 不认识的形态：rpm（可选 auto/zip/deb/appimage）") {
		t.Errorf("形态白名单那一句不对：%q", out)
	}
}

func TestUpdateFromPackageDispatchesByForm(t *testing.T) {
	// ① `--from x.deb` → 走 deb 那一支（**不联网**、不查更新）。
	deps := updateDeps(t)
	applied := []string{}
	deps.UpdateApplyDeb = func(path string, expect string) release.UpdateApplyResult {
		applied = append(applied, "deb:"+path+":"+expect)
		return release.UpdateApplyResult{Package: path, Applied: true}
	}
	deps.UpdateCheck = func(bool, string, string) (*release.UpdateInfo, error) {
		t.Error("`--from` 那一档**不许**联网查更新")
		return nil, nil
	}
	code, out, _ := runCommandForTest(t, deps, "update", "--from", "/tmp/x.deb")
	if code != cli.ExitOK || len(applied) != 1 || applied[0] != "deb:/tmp/x.deb:" {
		t.Fatalf("deb 分派不对：code=%d applied=%v out=%q", code, applied, out)
	}
	// ② `--from x.zip` + `--apply` → 走 apply_update（带 `--root`）。
	deps = updateDeps(t)
	applied = nil
	deps.UpdateApply = func(path string, root string, expect string) release.UpdateApplyResult {
		applied = append(applied, "zip:"+path+":"+root)
		return release.UpdateApplyResult{Package: path, Applied: true, Root: root,
			Steps: []string{"改名换位", "铺 app/"}}
	}
	code, out, _ = runCommandForTest(t, deps, "update", "--from", "/tmp/x.zip",
		"--apply", "--root", "/tmp/inst")
	if code != cli.ExitOK || len(applied) != 1 || applied[0] != "zip:/tmp/x.zip:/tmp/inst" {
		t.Fatalf("zip 分派不对：code=%d applied=%v out=%q", code, applied, out)
	}
	if !strings.Contains(out, "  · 改名换位") {
		t.Errorf("应用结果没打 steps：%q", out)
	}
	// ③ AppImage 包 + 当前**正是** AppImage 在跑 → 走 appimage 那一支（换掉那个文件）。
	deps = updateDeps(t)
	applied = nil
	deps.EnvValue = func(name string) string {
		if name == "APPIMAGE" {
			return "/opt/df.AppImage"
		}
		return ""
	}
	deps.UpdateApplyAppImage = func(current string, path string,
		expect string) release.UpdateApplyResult {
		applied = append(applied, "appimage:"+current+":"+path)
		return release.UpdateApplyResult{Package: path, Applied: true}
	}
	deps.UpdateApply = func(string, string, string) release.UpdateApplyResult {
		t.Error("AppImage 包不该走通用的 apply_update")
		return release.UpdateApplyResult{}
	}
	code, out, _ = runCommandForTest(t, deps, "update", "--from", "/tmp/x.AppImage")
	if code != cli.ExitOK || len(applied) != 1 ||
		applied[0] != "appimage:/opt/df.AppImage:/tmp/x.AppImage" {
		t.Fatalf("appimage 分派不对：code=%d applied=%v out=%q", code, applied, out)
	}

	// ④ `--download --apply` + AppImage 形态但**当前不是 AppImage 在跑** → 不假装应用了，
	//    给出代跑步骤，**退出码 1**（参考实现 `0 if result.ok else 1`，而 `applied=False`）。
	deps = updateDeps(t)
	applied = nil
	deps.EnvValue = func(string) string { return "" }
	deps.UpdateCheck = func(bool, string, string) (*release.UpdateInfo, error) {
		return &release.UpdateInfo{Available: "1.1.0", Format: "appimage"}, nil
	}
	deps.UpdateDownload = func(*release.UpdateInfo, string) (string, string) {
		return "/tmp/out/df.AppImage", ""
	}
	code, out, _ = runCommandForTest(t, deps, "update", "--download", "--apply")
	if code != cli.ExitBusiness {
		t.Fatalf("非自更新的 AppImage 应用必须是**非 0**（applied=False）：code=%d out=%q", code, out)
	}
	if !strings.Contains(out, "但当前不是 AppImage") ||
		!strings.Contains(out, "请执行：") || !strings.Contains(out, "df.AppImage") {
		// ⚠ **标签与值分开断**：`console.print` 在 80 格处折行（rich 的 fold 口径），
		// 那条长路径会被切成两行 —— 整串 `Contains` 会假红（教训 235 族）。
		t.Errorf("AppImage 非自更新那一档的文案不对：%q", out)
	}
}

func TestUpdateNotEnabledAndNoCheckAreZero(t *testing.T) {
	deps := updateDeps(t)
	deps.UpdateEnabled = func() bool { return false }
	deps.UpdateCheck = func(bool, string, string) (*release.UpdateInfo, error) {
		t.Error("没配更新源时**不许**去查")
		return nil, nil
	}
	code, out, _ := runCommandForTest(t, deps, "update")
	if code != cli.ExitOK || !strings.Contains(out, "未配置更新源") ||
		!strings.Contains(out, "[update].manifest_url") {
		t.Fatalf("未配置更新源那一档：code=%d out=%q", code, out)
	}
	// `--no-check`：跳过检查（退出码 0）。
	deps = updateDeps(t)
	deps.UpdateCheck = func(bool, string, string) (*release.UpdateInfo, error) {
		t.Error("`--no-check` 时**不许**去查")
		return nil, nil
	}
	code, out, _ = runCommandForTest(t, deps, "update", "--no-check")
	if code != cli.ExitOK || !strings.Contains(out, "已跳过检查（--no-check）") {
		t.Fatalf("--no-check 那一档：code=%d out=%q", code, out)
	}
}

func TestUpdateBaselineUsesRootInstallAndCheckJSON(t *testing.T) {
	deps := updateDeps(t)
	seen := []string{}
	deps.UpdateCheck = func(force bool, current string, form string) (*release.UpdateInfo, error) {
		if !force || form != "zip" {
			t.Errorf("force/form 转发不对：%v/%q", force, form)
		}
		seen = append(seen, current)
		return &release.UpdateInfo{Current: "1.0.0", Available: "1.1.0", URL: "https://x/z.zip",
			Format: "zip", Notes: "修了一堆"}, nil
	}
	code, out, _ := runCommandForTest(t, deps, "update", "--root", "/tmp/inst", "--force")
	if code != cli.ExitOK {
		t.Fatalf("退出码 %d：%q", code, out)
	}
	if !strings.Contains(out, "目标安装：/tmp/inst（当前 1.0.0）") {
		t.Errorf("`_update_baseline` 那一行不对：%q", out)
	}
	if len(seen) != 1 || seen[0] != "1.0.0" {
		t.Errorf("`--root` 时 current 必须取**目标安装**的版本：%v", seen)
	}
	if !strings.Contains(out, "更新说明：修了一堆") {
		t.Errorf("更新说明没打：%q", out)
	}

	// `--json`：`UpdateInfo.ToDict()` 的**键序**是契约。
	deps = updateDeps(t)
	deps.UpdateCheck = func(bool, string, string) (*release.UpdateInfo, error) {
		return &release.UpdateInfo{Current: "1.0.0", Available: "1.1.0", Format: "zip"}, nil
	}
	code, out, _ = runCommandForTest(t, deps, "update", "--json")
	if code != cli.ExitOK {
		t.Fatalf("退出码 %d：%q", code, out)
	}
	wantOrder := []string{"\"current\": \"1.0.0\"", "\"available\": \"1.1.0\"", "\"format\": \"zip\""}
	last := -1
	for _, want := range wantOrder {
		index := strings.Index(out, want)
		if index < 0 {
			t.Fatalf("JSON 里缺少 %q：%q", want, out)
		}
		if index < last {
			t.Errorf("JSON 键序不对（%q 出现在前一项之前）：%q", want, out)
		}
		last = index
	}
}

func TestUpdateNoInfoJSONIsNull(t *testing.T) {
	deps := updateDeps(t)
	deps.UpdateCheck = func(bool, string, string) (*release.UpdateInfo, error) { return nil, nil }
	code, out, _ := runCommandForTest(t, deps, "update", "--json")
	if code != cli.ExitOK {
		t.Fatalf("退出码 %d：%q", code, out)
	}
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if len(lines) == 0 || lines[len(lines)-1] != "null" {
		t.Errorf("没有更新时 `--json` 的**最后一行**要打 `null`"+
			"（参考实现的 `info.to_dict() if info else None`；「本机形态」那句在它之前）：%q", out)
	}
}

func TestUpdateDownloadFailureAndSuccess(t *testing.T) {
	deps := updateDeps(t)
	deps.UpdateCheck = func(bool, string, string) (*release.UpdateInfo, error) {
		return &release.UpdateInfo{Available: "1.1.0", Format: "zip"}, nil
	}
	deps.UpdateDownload = func(*release.UpdateInfo, string) (string, string) {
		return "", "校验不过（sha256 不一致）"
	}
	code, out, _ := runCommandForTest(t, deps, "update", "--download")
	if code != cli.ExitBusiness || !strings.Contains(out, "✗ 下载失败：校验不过") {
		t.Fatalf("下载失败那一档：code=%d out=%q", code, out)
	}

	deps = updateDeps(t)
	outDirs := []string{}
	deps.UpdateCheck = func(bool, string, string) (*release.UpdateInfo, error) {
		return &release.UpdateInfo{Available: "1.1.0", Format: "zip"}, nil
	}
	deps.UpdateDownload = func(_ *release.UpdateInfo, outDir string) (string, string) {
		outDirs = append(outDirs, outDir)
		return "/tmp/out/z.zip", ""
	}
	code, out, _ = runCommandForTest(t, deps, "update", "--download", "--out", "/tmp/out")
	if code != cli.ExitOK {
		t.Fatalf("退出码 %d：%q", code, out)
	}
	if !strings.Contains(out, "✓ 已下载并校验：/tmp/out/z.zip") ||
		!strings.Contains(out, "要应用：`deployfix update --download --apply`") {
		t.Errorf("下载成功那一档的文案不对：%q", out)
	}
	if len(outDirs) != 1 || outDirs[0] != "/tmp/out" {
		t.Errorf("`--out` 没转发对：%v", outDirs)
	}
}

func TestUpdateCheckGateClosedIsPrintedVerbatim(t *testing.T) {
	deps := updateDeps(t)
	deps.UpdateCheck = func(bool, string, string) (*release.UpdateInfo, error) {
		return nil, release.ErrNetworkGateClosed
	}
	code, out, _ := runCommandForTest(t, deps, "update")
	if code != cli.ExitBusiness {
		t.Fatalf("退出码 %d（期望 1）", code)
	}
	if !strings.Contains(out, "更新检查未执行（闸门未开：DEPLOYFIX_RELEASE_ALLOW_NETWORK=1）") {
		t.Errorf("闸门原文必须原样打出来（不许折成「已是最新」）：%q", out)
	}
}
