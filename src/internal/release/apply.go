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

// 这一份是**更新包的"应用"**（`release.py` 的 `_deferred_script_text` /
// `_prepare_deferred_apply` / `_is_deferred_package` / `_cleanup_pending` /
// `_cleanup_backups` / `apply_update` / `apply_appimage_update` / `apply_deb_update`）。
//
// 三种形态的"应用"**根本不是同一件事**（参考实现自己写在注释里），所以各自实现、各自如实回报：
//
//	zip      → 改名换位，原地替换（全自动；`ApplyUpdate`）
//	appimage → **换掉那个文件**（先验后换 + 原子替换 + 失败回滚；`ApplyAppImageUpdate`）
//	deb      → 下载校验后**把提权命令交给用户**（ADR-7：提权步骤永不代跑；`ApplyDebUpdate`）
//
// # 闸门（**先数原语再定闸门数**）
//
// 本层**不新增任何闸门**：这一路要碰的机器全都已经被既有的三道原语闸门罩着 ——
//
//	写盘（改名换位 / 铺 .update / 写 apply.cmd / 换 AppImage 文件） DEPLOYFIX_RELEASE_ALLOW_WRITE
//	子进程（跑新产物的 `version` 自检）                             DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS
//	出网（下载更新包）                                             DEPLOYFIX_RELEASE_ALLOW_NETWORK
//
// 关着时**进门第一步**就响亮回「未执行（闸门未开：…=1）」，**一个字节都不落**
// （`WriteCalls()` 恒 0）；绝不返回参考实现里"试过了但失败"那个形状。
//
// # 两处**有意差异（诚实登记）**
//
//  1. `installer=None` → 参考实现回落 `ci.install`（**真装一遍**）。Go 侧没有猴子补丁，
//     而"装进用户的安装根"是本层最不可逆的一步 ⇒ `ApplyOptions.Installer` 为 nil 时
//     **响亮回「未接线」**，绝不回落到一条没被注入面覆盖的真装路径。生产装配点由调用方
//     显式注入 `ClientInstallBridge`（导出）。
//  2. `linux_package.inspect_deb` 读不出元数据时参考实现 `contextlib.suppress(Exception)`
//     后继续"给用户提权命令"。Go 侧 `ApplyDebOptions.Inspector` 为 nil 时走的就是
//     **同一个分支**（版本记空、照样给命令），不是造一条新判据。

// ── 延时替换（Windows 专属的"退出后自动完成"）──────────────────────────────

// DeferredScriptText 复刻 `_deferred_script_text(exe_rel)`：`apply.cmd` 的**逐字节正文**。
//
// 为什么必须是**纯 ASCII**（参考实现的原话）：`.cmd` 是 cmd.exe 按**当前代码页**逐字节读的
// （中文机器上是 GBK），写 UTF-8 中文会变成乱码 —— 这类"脚本自身编码"坑本项目已经在
// PowerShell 上踩过一次（PS 5.1 把无 BOM 的 UTF-8 `.ps1` 当 ANSI 读）。所以这里只用英文，
// 中文提示由外层 CLI / 界面负责。**换行必须是 `\r\n`**（cmd.exe 对 LF-only 的批处理会跳行）。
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

// DeferredSupported 复刻 `_deferred_supported()`：能不能用"退出后自动替换"这条兜底
// （**Windows 专属**）。
//
// Windows 上运行中的客户端会**锁住安装目录**（真机实测：目录级改名抛 `WinError 5`，
// `_internal/base_library.zip` 连改文件级名字都被拒）—— 那时唯一的干净路子是等它退出。
// POSIX 上不存在这个问题（改名换位本来就成立），所以不走这条兜底。
//
// 参考实现读的是 `os.name == "nt"`（一个模块级事实），Go 侧的对位就是 `runtime.GOOS`。
func DeferredSupported() bool { return runtime.GOOS == "windows" }

// PrepareDeferredApply 复刻 `_prepare_deferred_apply(root, staging)`：
// 把**已摊开并自检过**的新包搬进 `<root>/.update/`，并写一个等进程退出的 `apply.cmd`。
// 返回脚本路径（`""` = 没做成，调用方照参考实现"现有安装原样未动"继续处理）。
//
// 为什么让脚本来跑"最后一步"：要用一个**不在被替换目录里**的可执行文件去换 ——
// 新包自己的产物正好符合（它在 `.update/payload` 下，而 `app/` 才是被锁的那个）。
// 脚本先等 `DeployFix.exe` 全部退出（运行中的客户端与它拉起的引擎都叫这个名字），
// 再让新产物对自己执行 `update --from <payload> --root <root>`：那时没人占着，改名换位成立。
func PrepareDeferredApply(deps Deps, root string, staging string) string {
	exe := FindArtifactExe(deps, staging)
	if exe == "" {
		return ""
	}
	// `str(exe.relative_to(staging))`：**不是子路径就放弃**（不是回本名）。
	exeRel := relativeOrEmpty(exe, staging)
	if exeRel == "" {
		return ""
	}
	// `.cmd` 里写的是 **Windows 路径形态**（参考实现在 Windows 上给的就是反斜杠）；
	// 在 POSIX 上 `filepath.FromSlash` 是恒等变换 ⇒ 金标（Linux 生成）逐字节一致。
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

// IsDeferredPackage 复刻 `_is_deferred_package(root, package)`：这次应用的包是不是来自
// `<root>/.update/`（即"退出后替换"脚本自己发起的）。
//
// 是的话**不能**顺手清 `.update`：`apply.cmd` 正躺在那个目录里被 cmd.exe 读着
// （Windows 上删掉正在执行的批处理所在目录，轻则报错重则半途而废）。
func IsDeferredPackage(root string, packagePath string) bool {
	if packagePath == "" {
		return false
	}
	return isRelativeToPath(absPath(packagePath), absPath(joinPath(root, PendingDir)))
}

// CleanupPending 复刻 `_cleanup_pending(root)`：清掉 `<root>/.update/`
// （上次准备过、这次已经不需要了）。返回"真的清掉了"。
func CleanupPending(deps Deps, root string) bool {
	updir := joinPath(root, PendingDir)
	if !deps.FS.Exists(updir) {
		return false
	}
	return deps.FS.RemoveAll(updir) == nil
}

// CleanupBackups 复刻 `_cleanup_backups(root, *, keep="")`：清理上次更新留下的 `app.old-*`
// （**运行中的实例还占着旧目录时删不掉 → 下次再清**）。
//
// 注意：这里的 `app` 是**客户端安装目录下的子目录名**（`AppSubDir`），与数据目录
// `config.AppDir` **不是一回事** —— v0.34.0 在 Python 侧撞过这个重名，Go 侧用两个不同
// 名字把它分开。
func CleanupBackups(deps Deps, root string, keep string) []string {
	removed := []string{}
	// 参考实现是 `sorted(root.glob(...))` —— **排序在参考实现这一层**，
	// 不能指望文件系统实现（那是 §10.4 第 137 条：复刻 `sorted()` 的那一层不能是假件）。
	found := append([]string{}, deps.FS.Glob(root, AppSubDir+".old-*")...)
	sortStrings(found)
	for _, item := range found {
		name := baseNameOf(item)
		if keep != "" && name == keep {
			continue
		}
		// `except OSError: pass`（还占着）—— 留给下次启动。
		if err := deps.FS.RemoveAll(item); err != nil {
			continue
		}
		removed = append(removed, name)
	}
	return removed
}

// ── 应用 zip 形态的更新包（改名换位）────────────────────────────────────────

// InstallOutcome 是"装了一遍"之后本层关心的事实（对应 `ClientInstallResult` 的**最小面**）。
type InstallOutcome struct {
	Version   string
	FileCount int
	SizeBytes int64
	Shortcuts []string
}

// InstallFunc 复刻 `client_installer.install(source, root=…, force=…, keep_root=…)`
// —— 参考实现里它是 `apply_update(..., installer=None)` 那条**缝**（默认 `ci.install`）。
type InstallFunc func(deps Deps, source string, root string, force bool, keepRoot bool) (InstallOutcome, error)

// ApplyOptions 是 `apply_update(package, *, root=…, expect_version=…, runner=…, installer=…)`
// 的入参（默认值就是参考实现的默认值）。
type ApplyOptions struct {
	// Root 是安装根（空 = 先看"自己是从哪装出来的"，再看平台默认位置）。
	Root string
	// ExpectVersion 非空时，包里的版本 / 装出来的版本必须等于它，否则放弃（并回滚）。
	ExpectVersion string
	// Runner 复刻 `runner(spec)`（假件用；nil → 走 `deps.Run` 的子进程原语 + 子进程闸门）。
	Runner func(argv []string) string
	// Installer 复刻 `installer`（nil → **响亮回未接线**，见文件头"有意差异 ①"）。
	Installer InstallFunc
	// Timeout 是"跑一遍新产物"的超时（0 → 参考实现的默认 180 秒）。
	Timeout int
}

// ClientInstallBridge 是 `Installer` 的**生产实现**：把这一步交给已经迁好的安装器
// （`internal/install`），而不是在本层重写一份"铺文件 + 写清单 + 自检"（D29）。
//
// **两层闸门都生效**：本层先看 `DEPLOYFIX_RELEASE_ALLOW_WRITE`（rename / 让位 / 清单是本层
// 的原语），安装器那一层再看它自己的 `DEPLOYFIX_INSTALL_ALLOW_WRITE`（铺文件是它的原语）——
// 谁的原语谁挂闸门（§10.4 第 108 条）。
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

// ProductionApplyOptions 是**生产装配**那一份 `ApplyOptions`：把"真装一遍"那一步接上
// `ClientInstallBridge`（本包唯一的那个生产实现）。
//
// # 为什么要有这个函数（第十六条轨道一手实测，2026-09-23）
//
// `ApplyUpdate` 在 `Installer == nil` 时**响亮回「安装动作未接线」**（见文件头"有意差异 ①"：
// 绝不回落到一条没被注入面覆盖的真装路径）。而 `internal/cli` 的 `update` 装配**从来没有
// 注入过它** ⇒ Go 版的 `update --from` 只能判"已经是最新（同一版本）"，
// **真要换一个版本时回一句「安装动作未接线」**（Python 版那条路是能真装的 —— 这是一处
// 迁移缺口，不是参考实现的行为）。
//
// 收成一个函数的目的：让"生产装配点"只有一处，而且**有判据**（本包的单测钉住
// `Installer != nil`，并钉住它就是 `ClientInstallBridge`）——散在调用方手写
// `ApplyOptions{…}` 就会再漏一次，而漏了的症状只有"真换版本"那一步才现形。
func ProductionApplyOptions(root string, expectVersion string) ApplyOptions {
	return ApplyOptions{
		Root:          root,
		ExpectVersion: expectVersion,
		Installer:     ClientInstallBridge,
	}
}

// ApplyUpdate 复刻 `apply_update`：**应用**一个已下载的更新包。
//
// 为什么用"改名换位"而不是"先删再装"：客户端**正在运行时也要能更新**。
// POSIX 上删掉正在运行的文件不会立刻要命（inode 还在），但 onedir 产物是**惰性读文件**的，
// 删一半再写一半会踩到"运行中的实例读不到自己的数据"；Windows 上更直接 —— 运行中的 exe 与
// `_internal/*.pyd` **是锁死的**，根本删不掉。改名换位则两边都成立：旧目录整体挪走
// （句柄跟着走，运行中的实例照常跑），新版本装进空出来的位置；**验证不过就把旧目录改回来**。
//
// 顺序（每一步失败都能退回上一步）：
//
//  1. 摊开新包 → **先跑一遍**它自己的 `version`（版本不符 / 跑不起来 → 直接放弃，没碰过现有安装）；
//  2. 现有 `app/` → `app.old-<旧版本>`；
//  3. 把新包装进 `root`（复用安装器的 `keep_root=True`：铺文件 + 写清单 + 装后自检；
//     **不清根目录**，否则刚让位的备份会被一起删掉）；
//  4. 版本对不上 → 删新装的、把 `app.old-*` 与清单都改回来（**回滚**），并如实返回失败原因；
//  5. 成功 → 试着删旧目录（运行中的实例还占着就留着，**下次启动自动清理**）；
//  6. 挪不动旧目录（Windows 上客户端正开着）→ **不许硬来**：现有安装原样不动，
//     改为准备 `<root>/.update/apply.cmd`（见 `PrepareDeferredApply`）。
func ApplyUpdate(deps Deps, packagePath string, opts ApplyOptions) UpdateApplyResult {
	result := UpdateApplyResult{Package: packagePath}
	if GateClosedWrite(deps.GateEnv) {
		result.Error = "未执行（闸门未开：" + EnvAllowWrite + "=1）"
		return result
	}
	// `--root` 没给：先看**自己是从哪装出来的**，再看平台默认位置 ——
	// 用户可能把客户端装到了自定义目录（v0.36.0 真机验收撞到的场景）。
	targetRoot := ""
	if opts.Root != "" {
		targetRoot = configExpandUser(opts.Root)
	} else if running := RunningInstallRoot(deps); running != "" {
		targetRoot = running
	} else {
		targetRoot = deps.DefaultInstallRoot()
	}
	result.Root = targetRoot
	// 参考实现这里调的是 `ci.read_manifest(target_root)` —— **一次调用、一次记账**
	// （所以走 `FS.InstallManifest` 这条命名原语，而不是内联 `IsFile` + `ReadText`）。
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
				// Windows 真机事实：客户端开着时目录级改名会被拒（WinError 5），
				// 且 `_internal/base_library.zip` 连文件级改名都被拒 —— 只能等它退出。
				// 与其让用户自己想办法，不如把"退出后自动完成"这一步准备好。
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
	// 参考实现是 `manifest_file.read_text(...) if manifest_file.exists() else ""`
	// ⇒ 两条原语、**顺序也是契约**（先 `exists` 再 `read_text`）。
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
		// 见文件头"有意差异 ①"：绝不回落到"真装一遍"。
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

// ApplyAppImageUpdate 复刻 `apply_appimage_update`：AppImage 形态的自我更新：**换文件**
// （不是"安装"）。
//
// 顺序与 zip 那条路同一个纪律 —— **先验后换**：
//
//  1. 新文件拷到同目录的 `<名字>.new`（**同一文件系统**，`os.replace` 才是原子的）；
//  2. 结构检查：ELF 开头（AppImage 的 runtime 头）；
//  3. **真跑一次** `<new> version`（AppImage 是自包含的：能跑起来就说明这个文件是好的），
//     版本与期望不符 → 删掉 `.new`，**现在用的那份一动不动**；
//  4. 原子换位：`current → <名字>.old`、`<new> → current`；第二步失败就把旧的换回来；
//  5. 成功后删掉 `.old`（**至多留一份**，之前那份先清）。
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
		// 回滚：把旧的换回来（只在"当前位子空着"时 —— 与参考实现同一判据）。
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

// DebInspector 复刻 `linux_package.inspect_deb(path)`（nil → 走参考实现
// `contextlib.suppress(Exception)` 那条分支：版本记空、照样给命令）。
type DebInspector func(path string) (*pyjson.Object, error)

// ApplyDebOptions 是 `apply_deb_update(package, *, expect_version="")` 的入参。
type ApplyDebOptions struct {
	ExpectVersion string
	// Inspector 是 `lp.inspect_deb` 那条**缝**（生产实现 = `linux_package` 的迁移）。
	Inspector DebInspector
}

// ApplyDebUpdate 复刻 `apply_deb_update`：`.deb` 形态的"更新"：下载校验之后
// **把提权命令交给用户**（ADR-7 不许代跑提权）。
//
// 我们做得到的部分全做掉（下载 + sha256 + 结构检查 + 读出包里的版本），
// 做不到的那一步（`dpkg -i`，需要 root）**明明白白地给出来**，而不是偷偷 `sudo`。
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

// ProductionDebInspector 是 `DebInspector` 的**生产实现**：
// `linux_package.inspect_deb` 的迁移在 `internal/install/linux`（走 `dpkg-deb` 子进程，
// 受子进程闸门罩着）；本层只做**一次转发**，不在 `release` 里再造第二份 .deb 解析（D29）。
func ProductionDebInspector(deps Deps) DebInspector {
	return func(path string) (*pyjson.Object, error) {
		linuxDeps := linuxinstall.System(linuxinstall.SystemOptions{GateEnv: deps.GateEnv})
		return linuxDeps.InspectDeb(path)
	}
}

// debVersionFrom 复刻 `re.search(r"^Version:\s*(\S+)", info.get("control") or "", re.MULTILINE)`。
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

// relativeOrEmpty 复刻 `Path(p).relative_to(root)`：**不是子路径时回空串**
// （`hostpath.RelativeTo` 在不相对时会把整个路径回给你，那是它的宽松口径）。
func relativeOrEmpty(path string, root string) string {
	if !isRelativeToPath(path, root) {
		return ""
	}
	return relativeTo(path, root)
}

// isRelativeToPath 复刻 `Path(p).relative_to(root)` **不抛异常**的那半边判定
// （词法收口到 `internal/hostpath`）。
func isRelativeToPath(path string, root string) bool { return hostpath.IsRelativeTo(path, root) }

// readFirstBytes 复刻 `with path.open("rb") as fh: fh.read(n)`。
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

// runVersionFor 复刻那两处"真跑一次 `<exe> version`，把 stdout+stderr 合起来"。
//
// **子进程只能从 `internal/proc` 起**（源码守卫扫描全树）—— 所以这里只走 `deps.Run`。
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

// lastVersionIn 复刻 `re.findall(r"\d+\.\d+(?:\.\d+)*", output)[-1]`（没有就回空串）。
func lastVersionIn(output string) string {
	matches := versionPattern.FindAllString(output, -1)
	if len(matches) == 0 {
		return ""
	}
	return matches[len(matches)-1]
}

// formatMB 复刻 `f"{size / 1048576:.1f}"`。
func formatMB(size int64) string {
	return strconv.FormatFloat(float64(size)/1048576.0, 'f', 1, 64)
}
