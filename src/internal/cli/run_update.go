package cli

import (
	"strings"

	"deployfix/src/internal/hostpath"
	"deployfix/src/internal/install"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/release"
)

// ── `update`（第十二批 · S2 轨）───────────────────────────────────────────────
//
// `cli/main.py::update`（1623–1708）+ `_update_baseline`（1602–1620）+
// `_apply_downloaded`（1711–1725）+ `_print_update_result`（1728–1736）。
// 判据层整份在 `internal/release`（`check_update` / `download_package` / 三形态 apply）。
//
// 三种安装形态的"应用"**不是同一件事**，命令按 `installation_form()` 自动分派：
//
//	zip（一键安装）：改名换位原地替换，全自动；
//	appimage（单文件）：换掉那个文件（先验后换 + 原子替换 + 失败回滚）；
//	deb（系统级）：下载校验之后**把 `sudo dpkg -i` 交给你**（ADR-7：提权步骤永不代跑）。
//
// ⚠ **闸门**（都在 `internal/release` 的生产原语上，本层一个都不新增）：
// 查更新挂 `DEPLOYFIX_RELEASE_ALLOW_NETWORK`、下载/应用挂网络 + `DEPLOYFIX_RELEASE_ALLOW_WRITE`、
// 应用里的版本自检挂 `DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS`。关着时那一层回
// `… 未执行（闸门未开：<ENV>=1）` ⇒ 命令体**原样打印 + 非 0**（绝不折成"已是最新"）。
//
// 纯函数（`FormatOf` / `IsEnabled` / `Formats` / 三个 `Format*` 常量）本层**直接调** ——
// 它们是判据层导出的纯函数，不进注入面（与 `run_report.go` 调 `ui.SessionReport` 同一档）。

// commandUpdate `cli/main.py::update`：查新版本 → 下载校验 →（可选）应用。
func commandUpdate(deps Deps, values map[string][]string) int {
	form := strings.ToLower(strings.TrimSpace(stringValue(values, "form", "auto")))
	if !updateFormKnown(form) {
		// `except`：`✗ 不认识的形态：{form}（可选 auto/zip/deb/appimage）` + **退出码 2**（用法错误）。
		writeConsole(deps, "✗ 不认识的形态："+form+"（可选 auto/"+
			strings.Join(release.Formats, "/")+"）\n")
		return ExitUsage
	}
	asJSON := flagValue(values, "as_json")
	root := stringValue(values, "root", "")

	// ① 离线 / 内网：直接用本地包（**不联网**）。
	if fromPackage := stringValue(values, "from_package", ""); fromPackage != "" {
		want := form
		if want == "auto" {
			want = release.FormatOf(fromPackage)
		}
		currentAppImage := deps.EnvValue("APPIMAGE")
		var result release.UpdateApplyResult
		switch {
		case want == release.FormatAppImage && currentAppImage != "":
			result = deps.UpdateApplyAppImage(currentAppImage, fromPackage, "")
		case want == release.FormatDeb:
			result = deps.UpdateApplyDeb(fromPackage, "")
		default:
			result = deps.UpdateApply(fromPackage, root, "")
		}
		printUpdateResult(deps, result, asJSON)
		if result.Ok() {
			return ExitOK
		}
		return ExitBusiness
	}

	appConfig, err := deps.LoadConfig()
	if err != nil {
		writeConsole(deps, "配置有问题（更新检查会跳过）："+err.Error()+"\n")
		appConfig = map[string]any{}
	}
	_ = appConfig

	if !deps.UpdateEnabled() {
		writeConsole(deps, "未配置更新源：在 config.toml 里设 [update].manifest_url"+
			"（或 `--no-check` 明确跳过）\n")
		return ExitOK
	}
	// `--check/--no-check` 是**默认 True** 的开关（`typer.Option(True, "--check/--no-check")`）。
	if !flagValueDefault(values, "check", true) {
		writeConsole(deps, "已跳过检查（--no-check）\n")
		return ExitOK
	}

	localForm := form
	if form == "auto" {
		localForm = deps.UpdateInstallationForm(root)
	}
	if localForm != "" {
		writeConsole(deps, "本机形态："+localForm+"（按它取包；`--form` 可强制）\n")
	}
	current := updateBaseline(deps, root)
	info, err := deps.UpdateCheck(flagValue(values, "force"), current, localForm)
	if err != nil {
		writeConsole(deps, err.Error()+"\n")
		return ExitBusiness
	}
	if asJSON {
		// `console.print_json(json.dumps(info.to_dict() if info else None))` —— **键序是契约**
		//（`UpdateInfo.ToDict` 的字段顺序就是它）。
		var payload any
		if info != nil {
			payload = info.ToDict()
		}
		text, encodeErr := pyjson.Indent(payload, "  ")
		if encodeErr != nil {
			writeConsole(deps, encodeErr.Error()+"\n")
			return ExitBusiness
		}
		writeText(deps.Stdout, text+"\n")
	} else if info != nil {
		writeConsole(deps, "✓ "+info.Summary()+"\n")
	} else {
		writeConsole(deps, "✓ 已是最新（或本次未查到更新）\n")
	}
	if info == nil {
		return ExitOK
	}
	if info.Notes != "" {
		writeConsole(deps, "更新说明："+info.Notes+"\n")
	}
	if !flagValue(values, "download") && !flagValue(values, "apply") {
		return ExitOK
	}
	path, detail := deps.UpdateDownload(info, stringValue(values, "out", ""))
	if path == "" {
		writeConsole(deps, "✗ 下载失败："+detail+"\n")
		return ExitBusiness
	}
	writeConsole(deps, "✓ 已下载并校验："+path+"\n")
	if !flagValue(values, "apply") {
		writeConsole(deps, "要应用：`deployfix update --download --apply`"+
			"（或 `--from <包>` 离线应用）\n")
		return ExitOK
	}
	result := applyDownloaded(deps, path, info, root, form)
	printUpdateResult(deps, result, asJSON)
	if result.Ok() {
		return ExitOK
	}
	return ExitBusiness
}

// updateFormKnown 复刻 `form not in ("auto", *rel.FORMATS)`。
func updateFormKnown(form string) bool {
	if form == "auto" {
		return true
	}
	for _, known := range release.Formats {
		if form == known {
			return true
		}
	}
	return false
}

// updateBaseline 复刻 `cli/main.py::_update_baseline`（1602–1620）。
//
// `--root` 时"当前版本"该拿**目标安装的**，不是跑命令的这个二进制的：拿新客户端去升级一个
// 旧安装时，按"我自己是几版"去比会把清单里的新版本判成"我已是最新"，
// **一条命令什么都不做还退出 0** —— 假成功。
func updateBaseline(deps Deps, root string) string {
	if root == "" {
		return ""
	}
	manifest := deps.UpdateReadInstallManifest(root)
	version := ""
	if manifest != nil {
		version = pyStr(rowGet(manifest, "version"))
	}
	if version != "" {
		writeConsole(deps, "目标安装："+root+"（当前 "+version+"）\n")
	}
	return version
}

// applyDownloaded 复刻 `cli/main.py::_apply_downloaded`（1711–1725）。
func applyDownloaded(deps Deps, path string, info *release.UpdateInfo, root string,
	form string) release.UpdateApplyResult {
	want := form
	if want == "auto" {
		want = ""
		if info != nil {
			want = info.Format
		}
		if want == "" {
			want = release.FormatOf(path)
		}
	}
	switch {
	case want == release.FormatAppImage:
		current := deps.EnvValue("APPIMAGE")
		if current == "" {
			writeConsole(deps, "这次拿到的是 AppImage 形态，但当前不是 AppImage 在跑："+
				"把新文件放好即完成更新（数据目录不受影响）\n")
			return release.UpdateApplyResult{
				Package:  path,
				Applied:  false,
				Delegate: "用新文件替换你正在用的那份（新文件：" + path + "）",
			}
		}
		return deps.UpdateApplyAppImage(current, path, expectVersionOf(info))
	case want == release.FormatDeb:
		return deps.UpdateApplyDeb(path, expectVersionOf(info))
	}
	return deps.UpdateApply(path, root, expectVersionOf(info))
}

// expectVersionOf 复刻 `expect_version=info.available`（`info` 为 nil 时是 None → ""）。
func expectVersionOf(info *release.UpdateInfo) string {
	if info == nil {
		return ""
	}
	return info.Available
}

// printUpdateResult 复刻 `cli/main.py::_print_update_result`（1728–1736）。
func printUpdateResult(deps Deps, result release.UpdateApplyResult, asJSON bool) {
	if asJSON {
		// `console.print_json(json.dumps(result.to_dict()))` —— 键序是契约（`ToDict` 的顺序）。
		text, err := pyjson.Indent(result.ToDict(), "  ")
		if err != nil {
			writeText(deps.Stderr, err.Error()+"\n")
			return
		}
		writeText(deps.Stdout, text+"\n")
		return
	}
	writeConsole(deps, result.Summary()+"\n")
	for _, step := range result.Steps {
		writeConsole(deps, "  · "+step+"\n")
	}
	if result.Delegate != "" {
		writeConsole(deps, "请执行："+result.Delegate+"\n")
	}
}

// updateDownloadTimeoutS 是 `download_package(..., timeout=300)` 的默认值
// （与 `internal/release.main` 那条路同一个数）。
const updateDownloadTimeoutS = 300

// systemUpdate 装配 `update` 的 8 条钩子（判据层 `internal/release`）。
//
// 口径：**配置一律现读**（`ctx.loadConfig()`）—— `is_enabled` / `check_update` /
// `data_root` 三处必须看**同一份**配置，否则会出现"命令说没配更新源、下载却写到别处"。
func systemUpdate(depsOut *Deps, ctx systemFacts) {
	releaseDeps := release.System(release.SystemOptions{GateEnv: ctx.Environ})

	depsOut.UpdateEnabled = func() bool {
		return release.IsEnabled(objectOfMap(ctx.loadConfig()))
	}
	depsOut.UpdateInstallationForm = func(root string) string {
		return release.InstallationForm(releaseDeps, root)
	}
	depsOut.UpdateReadInstallManifest = func(root string) *pyjson.Object {
		return release.ReadInstallManifest(releaseDeps, root)
	}
	depsOut.UpdateCheck = func(force bool, current string, form string) (*release.UpdateInfo, error) {
		options := release.DefaultCheckOptions()
		options.Force = force
		options.Current = current
		options.Format = form
		return release.CheckUpdate(releaseDeps, objectOfMap(ctx.loadConfig()), options)
	}
	depsOut.UpdateDownload = func(info *release.UpdateInfo, outDir string) (string, string) {
		target := outDir
		if target == "" {
			// `rel.data_root(app_cfg) / "updates"`。
			target = hostpath.Concat(release.DataRoot(objectOfMap(ctx.loadConfig())), "updates")
		}
		return release.DownloadPackage(releaseDeps, info, target, updateDownloadTimeoutS, nil)
	}
	depsOut.UpdateApply = func(packagePath string, root string,
		expectVersion string) release.UpdateApplyResult {
		// **生产装配只有一处**（`release.ProductionApplyOptions`）：它把"真装一遍"那一步接上
		// `ClientInstallBridge`。第十六条轨道一手实测：这里以前是手写的 `ApplyOptions{…}`、
		// **漏了 Installer** ⇒ Go 版 `update --from` 真要换版本时回「安装动作未接线」。
		result := release.ApplyUpdate(releaseDeps, packagePath,
			release.ProductionApplyOptions(root, expectVersion))
		// **装完确保入口存在**（第十六条轨道 G-B）：这一步放在**命令体这一侧**，
		// 不去动 `release.InstallFunc` 的签名 —— 那是参考实现 `apply_update(..., installer=…)`
		// 那条缝的逐字对位，加参数就是判据分叉（D29）。见 `ensureClientEntry`。
		if step, ok := ensureClientEntry(releaseDeps, result); ok {
			result.Steps = append(result.Steps, step)
		}
		return result
	}
	depsOut.UpdateApplyAppImage = func(current string, packagePath string,
		expectVersion string) release.UpdateApplyResult {
		return release.ApplyAppImageUpdate(releaseDeps, current, packagePath,
			release.AppImageApplyOptions{ExpectVersion: expectVersion})
	}
	depsOut.UpdateApplyDeb = func(packagePath string,
		expectVersion string) release.UpdateApplyResult {
		return release.ApplyDebUpdate(releaseDeps, packagePath,
			release.ApplyDebOptions{ExpectVersion: expectVersion})
	}
}

// ensureClientEntry 是"装完就有入口"那一步（第十六条轨道 G-B）—— 返回**给人看的一行**
// 与"要不要加进 Steps"。
//
// # 为什么需要它（用户 2026-09-23 亲手报的缺口：装完没有入口）
//
// 用户机器上 `%LOCALAPPDATA%\DeployFix\install.json` 的 `"shortcuts": []` ——
// 而机器上原有的三条快捷方式**没有一条**指向妙手本体（两条指安装器、一条是死链），
// 于是"双击桌面那个图标"只会再弹一次安装向导。根因有两处，这是**第二处**：
//
//	更新链（`release.ClientInstallBridge`）调 `install.ClientInstall` 时**签名里没有 shortcut**
//	（`InstallFunc = func(deps, source, root, force, keepRoot)`），而**用户真正用的装机路**
//	正是 `update --from <zip> --root <root>`（`_scratch/install_vX.ps1`）⇒ 装完 `shortcuts == []`。
//	（第一处是向导那四道闸门默认关着，见 `cmd/deployfix-setup` 的 G-A。）
//
// # 三条口径
//
//   - **只在这一步真的装成了之后**做（`result.Ok()`）：失败/回滚/已排队等退出（`Pending`）
//     那些路一个字节都不碰 —— 更新没成，谈"入口"是空的；
//   - **不去动 `release.InstallFunc` 的签名**：那是参考实现那条缝的逐字对位（加参数 = 判据分叉，D29）；
//   - **闸门照旧生效、如实说话**：捷径闸门关着时 `install.ClientMakeShortcut` 回
//     `GateClosedError`，这里把它**写成一行"这一步没做"**（不是"试过了但失败"），
//     并且**不算更新失败**（文件已经装好了）—— 产品入口 `cmd/deployfix-client` 会在用户那条路上
//     把它补开（`productGateNames`），自动化那条路仍然关得掉。
func ensureClientEntry(releaseDeps release.Deps,
	result release.UpdateApplyResult) (string, bool) {
	if !result.Ok() || result.Root == "" {
		return "", false
	}
	manifest := release.ReadInstallManifest(releaseDeps, result.Root)
	exe := pyStr(rowGet(manifest, "exe"))
	if exe == "" {
		return "入口：清单里没有 exe（跳过建入口；可用 " + result.Root + " 下的启动器）", true
	}
	installDeps := install.System(install.SystemOptions{GateEnv: releaseDeps.GateEnv})
	// RefreshRelocated（在册候选 ⑦，2026-10-16）：用户把桌面那条入口挪进子目录后，
	// 产品原本再也看不见它（`shortcutPaths` 只算桌面根 + 开始菜单根两个**固定**路径），
	// 那条入口就永远停在搬走那天的版本 —— 而"更新完给我一个能双击的最新入口"
	// 正是这一步存在的意义。置真后：先看桌面**整棵树**有没有我们那条 lnk，
	// 有就**就地改指**（位置一个字节都不动），并且**不再**往桌面根新建第二条。
	made, err := install.ClientMakeShortcut(installDeps, result.Root, exe,
		install.ClientShortcutOptions{Desktop: true, StartMenu: true, RefreshRelocated: true})
	if err != nil {
		if install.IsGateClosed(err) {
			return "入口未建（" + err.Error() + "）：可手动把 " + exe + " 拖到桌面", true
		}
		return "入口创建失败（" + err.Error() + "）：可手动把 " + exe + " 拖到桌面", true
	}
	if len(made) == 0 {
		return "入口：一条快捷方式都没建成（可手动把 " + exe + " 拖到桌面）", true
	}
	return "入口已就位：" + strings.Join(made, "、"), true
}
