package cli

import (
	"strings"

	"deployfix/src/internal/hostpath"
	"deployfix/src/internal/install"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/release"
)

func commandUpdate(deps Deps, values map[string][]string) int {
	form := strings.ToLower(strings.TrimSpace(stringValue(values, "form", "auto")))
	if !updateFormKnown(form) {
		writeConsole(deps, "✗ 不认识的形态："+form+"（可选 auto/"+
			strings.Join(release.Formats, "/")+"）\n")
		return ExitUsage
	}
	asJSON := flagValue(values, "as_json")
	root := stringValue(values, "root", "")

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

func expectVersionOf(info *release.UpdateInfo) string {
	if info == nil {
		return ""
	}
	return info.Available
}

func printUpdateResult(deps Deps, result release.UpdateApplyResult, asJSON bool) {
	if asJSON {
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
		result := release.ApplyUpdate(releaseDeps, packagePath,
			release.ProductionApplyOptions(root, expectVersion))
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
