package release

import (
	"errors"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"deployfix/src/internal/hostpath"
	"deployfix/src/internal/install"
	linuxinstall "deployfix/src/internal/install/linux"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
)

func DeferredScriptText(exeRel string) string {
	return "@echo off\r\n" +
		"REM DeployFix: finish an update after the client exits.\r\n" +
		"REM Generated automatically; safe to delete once the update is applied.\r\n" +
		"setlocal\r\n" +
		"set \"UPD=%~dp0\"\r\n" +
		"set \"ROOT=%UPD%..\"\r\n" +
		"set \"PAYLOAD=%UPD%payload\"\r\n" +
		"set \"EXE=%PAYLOAD%\\" + exeRel + "\"\r\n" +
		"echo Waiting for DeployFix to exit (close the client window if it is open)...\r\n" +
		":wait\r\n" +
		"tasklist /FI \"IMAGENAME eq DeployFix.exe\" /NH 2>NUL | find /I \"DeployFix.exe\" >NUL\r\n" +
		"if not errorlevel 1 (\r\n" +
		"  timeout /t 2 /nobreak >NUL\r\n" +
		"  goto wait\r\n" +
		")\r\n" +
		"echo Applying update...\r\n" +
		"\"%EXE%\" update --from \"%PAYLOAD%\" --root \"%ROOT%\"\r\n" +
		"set RC=%ERRORLEVEL%\r\n" +
		"if \"%RC%\"==\"0\" (echo Update applied. You may delete this .update folder.) " +
		"else (echo Update FAILED with code %RC%.)\r\n" +
		"pause\r\n"
}

func DeferredSupported() bool { return runtime.GOOS == "windows" }

func PrepareDeferredApply(deps Deps, root string, staging string) string {
	exe := FindArtifactExe(deps, staging)
	if exe == "" {
		return ""
	}
	exeRel := relativeOrEmpty(exe, staging)
	if exeRel == "" {
		return ""
	}
	exeRel = filepath.FromSlash(exeRel)
	updir := joinPath(root, PendingDir)
	if deps.FS.Exists(updir) {
		if err := deps.FS.RemoveAll(updir); err != nil {
			return ""
		}
	}
	if err := deps.FS.MkdirAll(updir); err != nil {
		return ""
	}
	payload := joinPath(updir, "payload")
	if err := deps.FS.Move(staging, payload); err != nil {
		return ""
	}
	script := joinPath(updir, "apply.cmd")
	if err := deps.FS.WriteText(script, DeferredScriptText(exeRel)); err != nil {
		return ""
	}
	return script
}

func IsDeferredPackage(root string, packagePath string) bool {
	if packagePath == "" {
		return false
	}
	return isRelativeToPath(absPath(packagePath), absPath(joinPath(root, PendingDir)))
}

func CleanupPending(deps Deps, root string) bool {
	updir := joinPath(root, PendingDir)
	if !deps.FS.Exists(updir) {
		return false
	}
	return deps.FS.RemoveAll(updir) == nil
}

func CleanupBackups(deps Deps, root string, keep string) []string {
	removed := []string{}
	found := append([]string{}, deps.FS.Glob(root, AppSubDir+".old-*")...)
	sortStrings(found)
	for _, item := range found {
		name := baseNameOf(item)
		if keep != "" && name == keep {
			continue
		}
		if err := deps.FS.RemoveAll(item); err != nil {
			continue
		}
		removed = append(removed, name)
	}
	return removed
}

// ── 应用 zip 形态的更新包（改名换位）────────────────────────────────────────

type InstallOutcome struct {
	Version   string
	FileCount int
	SizeBytes int64
	Shortcuts []string
}

type InstallFunc func(deps Deps, source string, root string, force bool, keepRoot bool) (InstallOutcome, error)

type ApplyOptions struct {
	// Root 是安装根（空 = 先看"自己是从哪装出来的"，再看平台默认位置）。
	Root string
	// ExpectVersion 非空时，包里的版本 / 装出来的版本必须等于它，否则放弃（并回滚）。
	ExpectVersion string
	Runner        func(argv []string) string
	Installer     InstallFunc
	Timeout       int
}

func ClientInstallBridge(deps Deps, source string, root string, force bool, keepRoot bool) (InstallOutcome, error) {
	if GateClosedWrite(deps.GateEnv) {
		return InstallOutcome{}, ErrWriteGateClosed
	}
	installDeps := install.System(install.SystemOptions{GateEnv: deps.GateEnv})
	result, err := install.ClientInstall(installDeps, source, install.ClientInstallOptions{
		Root:     root,
		Force:    force,
		Verify:   true,
		Timeout:  300,
		KeepRoot: keepRoot,
	})
	if err != nil {
		return InstallOutcome{}, err
	}
	return InstallOutcome{
		Version:   result.Version,
		FileCount: result.FileCount,
		SizeBytes: result.SizeBytes,
		Shortcuts: result.Shortcuts,
	}, nil
}

func ProductionApplyOptions(root string, expectVersion string) ApplyOptions {
	return ApplyOptions{
		Root:          root,
		ExpectVersion: expectVersion,
		Installer:     ClientInstallBridge,
	}
}

func ApplyUpdate(deps Deps, packagePath string, opts ApplyOptions) UpdateApplyResult {
	result := UpdateApplyResult{Package: packagePath}
	if GateClosedWrite(deps.GateEnv) {
		result.Error = "未执行（闸门未开：" + EnvAllowWrite + "=1）"
		return result
	}
	targetRoot := ""
	if opts.Root != "" {
		targetRoot = configExpandUser(opts.Root)
	} else if running := RunningInstallRoot(deps); running != "" {
		targetRoot = running
	} else {
		targetRoot = deps.DefaultInstallRoot()
	}
	result.Root = targetRoot
	manifest := deps.FS.InstallManifest(targetRoot)
	if manifest == nil {
		if appImage := deps.Environ("APPIMAGE"); appImage != "" {
			// 跑在 AppImage 里：它压根不是"安装"。
			result.Error = targetRoot + " 里没有安装记录 —— 你现在跑的是 **AppImage 单文件**" +
				"（" + appImage + "）。它是「下载即用、不安装」的形态：" +
				"更新就是**换掉那个文件**（数据在 ~/.deployfix，不受影响）；" +
				"想要自动替换请先用 `client-installer install` 装一份。"
			return result
		}
		result.Error = targetRoot + " 里没有安装记录（先 `deployfix install-client <包>`）"
		return result
	}
	result.VersionBefore = pyStr(manifest, "version")

	staging, stagedVersion, note := StageAndProbe(deps, packagePath, opts.Runner, opts.Timeout)
	if staging == "" {
		result.Error = note
		return result
	}
	result.VersionAfter = stagedVersion
	shownVersion := stagedVersion
	if shownVersion == "" {
		shownVersion = "未知"
	}
	result.Steps = append(result.Steps, "新包已摊开并自检："+staging+"（版本 "+shownVersion+"）")
	if opts.ExpectVersion != "" && stagedVersion != "" && stagedVersion != opts.ExpectVersion {
		_ = deps.FS.RemoveAll(staging)
		result.Error = "包里的版本（" + stagedVersion + "）与期望（" + opts.ExpectVersion + "）不一致，已放弃"
		return result
	}
	if stagedVersion != "" && result.VersionBefore == stagedVersion {
		_ = deps.FS.RemoveAll(staging)
		result.Applied = true
		result.Steps = append(result.Steps, "已经是最新（"+stagedVersion+"），无需替换")
		if !IsDeferredPackage(targetRoot, packagePath) && CleanupPending(deps, targetRoot) {
			result.Steps = append(result.Steps, "顺手清掉了上次准备的 .update 目录")
		}
		result.Cleaned = CleanupBackups(deps, targetRoot, "")
		return result
	}

	appDir := joinPath(targetRoot, AppSubDir)
	oldVersion := result.VersionBefore
	if oldVersion == "" {
		oldVersion = "unknown"
	}
	backup := joinPath(targetRoot, AppSubDir+".old-"+oldVersion)
	if deps.FS.Exists(backup) {
		_ = deps.FS.RemoveAll(backup)
	}
	moved := false
	if deps.FS.Exists(appDir) {
		if err := deps.FS.Rename(appDir, backup); err != nil {
			result.Error = "挪不动旧安装（" + deps.ErrorType(err) + ": " + err.Error() + "）：" +
				"通常是权限或被占用 —— 关掉客户端后重试"
			if DeferredSupported() {
				if script := PrepareDeferredApply(deps, targetRoot, staging); script != "" {
					result.Pending = script
					result.Steps = append(result.Steps, "已准备好「退出后自动替换」脚本："+script)
					result.Error = "客户端正在运行，Windows 上换不动正在用的安装目录 —— " +
						"已准备好 " + script + "：关掉妙手后双击它（它会等进程全部退出" +
						"再完成替换），或关掉妙手后重跑这条命令。现有安装**原样未动**。"
					return result
				}
			}
			_ = deps.FS.RemoveAll(staging)
			return result
		}
		moved = true
		result.Steps = append(result.Steps, "旧版本挪到 "+baseNameOf(backup))
	}

	manifestFile := joinPath(targetRoot, InstallManifestName)
	beforeManifest := ""
	if deps.FS.Exists(manifestFile) {
		if text, err := deps.FS.ReadText(manifestFile); err == nil {
			beforeManifest = text
		}
	}
	// 把旧目录改回来，并把清单也改回去（清单是"现在装的是哪版"的唯一事实来源）。
	rollback := func(reason string) {
		_ = deps.FS.RemoveAll(appDir)
		if moved {
			if err := deps.FS.Rename(backup, appDir); err != nil {
				result.Steps = append(result.Steps,
					"回滚没能把旧目录改回来（"+deps.ErrorType(err)+": "+err.Error()+"）")
			} else {
				result.Steps = append(result.Steps, "已回滚（旧目录改回来）")
			}
		}
		if beforeManifest != "" {
			_ = deps.FS.WriteText(manifestFile, beforeManifest)
		}
		result.Error = reason
	}

	if opts.Installer == nil {
		_ = deps.FS.RemoveAll(staging)
		rollback("安装动作未接线（`ApplyOptions.Installer` 未注入）：" +
			"生产装配点传 `release.ClientInstallBridge`，金标/验收传假件 —— " +
			"本层**不代跑**真装（那会把用户的安装根交给一条没被注入面覆盖的路）")
		return result
	}
	installed, err := opts.Installer(deps, staging, targetRoot, true, true)
	if err != nil {
		_ = deps.FS.RemoveAll(staging)
		rollback("安装新版本失败，已回滚：" + deps.ErrorType(err) + ": " + err.Error())
		return result
	}
	_ = deps.FS.RemoveAll(staging)

	result.VersionAfter = installed.Version
	if result.VersionAfter == "" {
		result.VersionAfter = stagedVersion
	}
	if opts.ExpectVersion != "" && result.VersionAfter != "" && result.VersionAfter != opts.ExpectVersion {
		rollback("装出来的版本是 " + result.VersionAfter + "，期望 " + opts.ExpectVersion + "，已回滚")
		return result
	}

	result.Applied = true
	result.Steps = append(result.Steps, "已更新到 "+result.VersionAfter)
	if IsDeferredPackage(targetRoot, packagePath) {
		result.Steps = append(result.Steps, "本次是从 .update\\payload 发起的替换 —— 那个目录留给你自己删"+
			"（脚本正在里面跑）")
	} else if CleanupPending(deps, targetRoot) {
		result.Steps = append(result.Steps, "顺手清掉了上次准备的 .update 目录")
	}
	result.Cleaned = CleanupBackups(deps, targetRoot, "")
	if moved && deps.FS.Exists(backup) {
		result.Steps = append(result.Steps,
			"旧目录暂留（运行中的实例还占着）："+baseNameOf(backup)+"，下次启动自动清理")
	}
	return result
}

// ── 应用 AppImage 形态的更新（换掉那个文件）─────────────────────────────────

// AppImageApplyOptions 是 `apply_appimage_update(current, package, *, expect_version=…,
// runner=…, timeout=300)` 的入参。
type AppImageApplyOptions struct {
	ExpectVersion string
	Runner        func(argv []string) string
	Timeout       int
}

func ApplyAppImageUpdate(deps Deps, current string, packagePath string,
	opts AppImageApplyOptions) UpdateApplyResult {
	timeout := opts.Timeout
	if timeout == 0 {
		timeout = 300
	}
	cur := configExpandUser(current)
	pkg := configExpandUser(packagePath)
	result := UpdateApplyResult{Package: pkg, Root: parentOf(cur)}
	if GateClosedWrite(deps.GateEnv) {
		result.Error = "未执行（闸门未开：" + EnvAllowWrite + "=1）"
		return result
	}
	if !deps.FS.IsFile(cur) {
		result.Error = "找不到当前正在用的 AppImage：" + cur
		return result
	}
	if !deps.FS.IsFile(pkg) {
		result.Error = "更新包不存在：" + pkg
		return result
	}

	staged := cur + ".new"
	backup := cur + ".old"
	if deps.FS.Exists(staged) {
		_ = deps.FS.Remove(staged)
	}
	if err := deps.FS.CopyFile(pkg, staged); err != nil {
		_ = deps.FS.Remove(staged)
		result.Error = "写不下新文件（" + deps.ErrorType(err) + ": " + err.Error() +
			"）：确认目录可写、空间够"
		return result
	}
	if err := deps.FS.Chmod(staged, 0o755); err != nil {
		_ = deps.FS.Remove(staged)
		result.Error = "写不下新文件（" + deps.ErrorType(err) + ": " + err.Error() +
			"）：确认目录可写、空间够"
		return result
	}

	magic, err := readFirstBytes(deps, staged, 4)
	if err != nil || string(magic) != "\x7fELF" {
		_ = deps.FS.Remove(staged)
		result.Error = "这不是一个 AppImage（没有 ELF 头）—— 拒绝替换"
		return result
	}
	size, _ := deps.FS.StatSize(staged)
	result.Steps = append(result.Steps, "新文件已就位："+baseNameOf(staged)+
		"（"+formatMB(size)+" MB）")

	output, runErr := runVersionFor(deps, staged, opts.Runner, timeout)
	if runErr != nil {
		_ = deps.FS.Remove(staged)
		result.Error = "新 AppImage 跑不起来，已放弃（" + deps.ErrorType(runErr) + ": " +
			runErr.Error() + "）"
		return result
	}
	stagedVersion := lastVersionIn(output)
	result.VersionAfter = stagedVersion
	if stagedVersion == "" {
		_ = deps.FS.Remove(staged)
		result.Error = "新 AppImage 跑起来但报不出自己的版本，已放弃：" + pytext.TruncateRunes(strings.TrimSpace(output), 120)
		return result
	}
	if opts.ExpectVersion != "" && stagedVersion != opts.ExpectVersion {
		_ = deps.FS.Remove(staged)
		result.Error = "新文件里的版本（" + stagedVersion + "）与清单说的（" + opts.ExpectVersion +
			"）不一致，已放弃；当前这份没动"
		return result
	}
	result.Steps = append(result.Steps, "新文件自检通过：v"+stagedVersion)

	if deps.FS.Exists(backup) {
		_ = deps.FS.Remove(backup)
	}
	if err := deps.FS.Rename(cur, backup); err != nil {
		_ = deps.FS.Remove(staged)
		result.Error = "换文件失败（" + deps.ErrorType(err) + ": " + err.Error() +
			"）：旧文件已保留/已回滚"
		return result
	}
	if err := deps.FS.Rename(staged, cur); err != nil {
		if !deps.FS.Exists(cur) && deps.FS.Exists(backup) {
			if rollbackErr := deps.FS.Rename(backup, cur); rollbackErr == nil {
				result.Steps = append(result.Steps, "换位失败，已把旧文件换回来")
			}
		}
		_ = deps.FS.Remove(staged)
		result.Error = "换文件失败（" + deps.ErrorType(err) + ": " + err.Error() +
			"）：旧文件已保留/已回滚"
		return result
	}

	result.Steps = append(result.Steps, "已替换："+baseNameOf(cur)+"（旧文件暂存 "+
		baseNameOf(backup)+"）")
	_ = deps.FS.Remove(backup) // 换成功了就把上一份删掉（只留一份）
	result.Applied = true
	result.Steps = append(result.Steps, "已更新到 "+stagedVersion)
	return result
}

// ── 应用 deb 形态的更新（把提权命令交给用户）────────────────────────────────

type DebInspector func(path string) (*pyjson.Object, error)

// ApplyDebOptions 是 `apply_deb_update(package, *, expect_version="")` 的入参。
type ApplyDebOptions struct {
	ExpectVersion string
	Inspector     DebInspector
}

func ApplyDebUpdate(deps Deps, packagePath string, opts ApplyDebOptions) UpdateApplyResult {
	pkg := configExpandUser(packagePath)
	result := UpdateApplyResult{Package: pkg}
	if !deps.FS.IsFile(pkg) {
		result.Error = "更新包不存在：" + pkg
		return result
	}
	magic, err := readFirstBytes(deps, pkg, 8)
	if err != nil || len(magic) < 7 || string(magic[:7]) != "!<arch>" {
		result.Error = "这不是一个 .deb（没有 ar 归档头）—— 拒绝"
		return result
	}
	version := ""
	if opts.Inspector != nil {
		// 读不出元数据也不该挡住"给命令"（`contextlib.suppress(Exception)`）。
		if info, inspectErr := opts.Inspector(pkg); inspectErr == nil && info != nil {
			version = debVersionFrom(pyStr(info, "control"))
		}
	}
	result.VersionAfter = version
	if result.VersionAfter == "" {
		result.VersionAfter = opts.ExpectVersion
	}
	if opts.ExpectVersion != "" && version != "" && version != opts.ExpectVersion {
		result.Error = "包里的版本（" + version + "）与清单说的（" + opts.ExpectVersion +
			"）不一致，已放弃"
		return result
	}
	result.Delegate = "sudo dpkg -i " + pkg
	size, _ := deps.FS.StatSize(pkg)
	result.Steps = append(result.Steps, "已下载并校验："+pkg+"（"+formatMB(size)+" MB）")
	if version != "" {
		result.Steps = append(result.Steps, "包内版本："+version)
	}
	result.Steps = append(result.Steps, "系统级安装需要管理员权限 —— 按 ADR-7 我们不代跑提权命令")
	return result
}

func ProductionDebInspector(deps Deps) DebInspector {
	return func(path string) (*pyjson.Object, error) {
		linuxDeps := linuxinstall.System(linuxinstall.SystemOptions{GateEnv: deps.GateEnv})
		return linuxDeps.InspectDeb(path)
	}
}

func debVersionFrom(control string) string {
	for _, line := range strings.Split(control, "\n") {
		line = strings.TrimRight(line, "\r")
		if !strings.HasPrefix(line, "Version:") {
			continue
		}
		rest := strings.TrimPrefix(line, "Version:")
		if rest == "" || (rest[0] != ' ' && rest[0] != '\t') {
			continue
		}
		fields := strings.Fields(rest)
		if len(fields) == 0 {
			continue
		}
		return fields[0]
	}
	return ""
}

// ── 小工具 ──────────────────────────────────────────────────────────────────

func relativeOrEmpty(path string, root string) string {
	if !isRelativeToPath(path, root) {
		return ""
	}
	return relativeTo(path, root)
}

func isRelativeToPath(path string, root string) bool { return hostpath.IsRelativeTo(path, root) }

func readFirstBytes(deps Deps, path string, count int) ([]byte, error) {
	data, err := deps.FS.ReadBytes(path)
	if err != nil {
		return nil, err
	}
	if len(data) > count {
		return data[:count], nil
	}
	return data, nil
}

func runVersionFor(deps Deps, exe string, runner func([]string) string,
	timeoutSeconds int) (string, error) {
	argv := []string{exe, "version"}
	if runner != nil {
		return runner(argv), nil
	}
	result, err := deps.Run(argv, RunOptions{TimeoutSeconds: timeoutSeconds})
	if err != nil {
		return "", err
	}
	if result == nil {
		return "", errors.New("release: 子进程原语没回结果")
	}
	return result.Stdout + result.Stderr, nil
}

func lastVersionIn(output string) string {
	matches := versionPattern.FindAllString(output, -1)
	if len(matches) == 0 {
		return ""
	}
	return matches[len(matches)-1]
}

func formatMB(size int64) string {
	return strconv.FormatFloat(float64(size)/1048576.0, 'f', 1, 64)
}
