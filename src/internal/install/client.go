package install

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
)

const (
	// ClientBundleManifest 是客户端产物清单名（`client_packaging` 产出）。
	ClientBundleManifest = "client-bundle.json"
	AppDir               = "app"
	LogName              = "install.log"
	// UninstallSHName / UninstallCMDName 是卸载脚本名（`_uninstall_script_name()`）。
	UninstallSHName  = "uninstall.sh"
	UninstallCMDName = "uninstall.cmd"
)

var ClientForbiddenRoots = []string{
	"/usr", "/opt", "/etc", "/var", "/bin", "/sbin", "/lib", "/boot", "/System", "/Library",
	"c:/program files", "c:/program files (x86)", "c:/windows", "c:/programdata",
}

var ClientMarkers = []string{
	"DeployFix.cmd", "DeployFix.vbs", "deployfix", "uninstall.cmd",
	"uninstall.sh", "README.txt", LogName, AppDir,
}

type ClientInstallError struct{ Msg string }

func (e *ClientInstallError) Error() string { return e.Msg }

// ── 路径（与 engine 同规则：环境变量可覆盖，便于测试与"装到别处"）──────────

func ClientDefaultRoot(deps Deps, platformName string) string {
	if override := strings.TrimSpace(deps.Environ("DEPLOYFIX_INSTALL_ROOT")); override != "" {
		return expandUserFor(deps, override)
	}
	system := strings.ToLower(platformOr(deps, platformName))
	home := deps.Environ("HOME")
	if home == "" {
		home = deps.HomeDir()
	}
	home = posix(home)
	if strings.HasPrefix(system, "win") {
		base := deps.Environ("LOCALAPPDATA")
		if base == "" {
			base = joinPath(home, "AppData", "Local")
		}
		return joinPath(base, "DeployFix")
	}
	if strings.HasPrefix(system, "darwin") {
		return joinPath(home, "Library", "Application Support", "DeployFix")
	}
	base := deps.Environ("XDG_DATA_HOME")
	if base == "" {
		base = joinPath(home, ".local", "share")
	}
	return joinPath(base, "deployfix")
}

func ClientDataRoot(deps Deps) string {
	if override := deps.Environ("DEPLOYFIX_HOME"); override != "" {
		return posix(override)
	}
	home := deps.Environ("HOME")
	if home == "" {
		home = deps.HomeDir()
	}
	return joinPath(posix(home), ".deployfix")
}

func PlatformKeyFor(system string, machine string) string { return platformKeyOf(system, machine) }

func ClientPlatformKey(deps Deps) string { return deps.PlatformKey() }

func ClientLooksLikeOurInstall(deps Deps, target string) bool {
	if !deps.FS.IsDir(target) {
		return false
	}
	for _, name := range ClientMarkers {
		if deps.FS.Exists(joinPath(target, name)) {
			return true
		}
	}
	for _, name := range []string{
		fmt.Sprintf("%s-Jiuwen.cmd", "DeployFix"),
		fmt.Sprintf("%s-Jiuwen.vbs", "DeployFix"),
	} {
		if deps.FS.Exists(joinPath(target, name)) {
			return true
		}
	}
	return false
}

func ClientCheckRootAllowed(deps Deps, root string) error {
	resolved := deps.FS.Resolve(expandUserFor(deps, root))
	text := strings.ToLower(strings.TrimRight(strings.ReplaceAll(resolved, "\\", "/"), "/"))
	for _, forbidden := range ClientForbiddenRoots {
		mark := strings.TrimRight(forbidden, "/")
		if text == mark || strings.HasPrefix(text, mark+"/") {
			return &ClientInstallError{Msg: "拒绝安装到系统目录 " + resolved +
				"（那需要管理员权限，与「免管理员一键安装」冲突）；不传 --root 用默认用户目录即可"}
		}
	}
	if resolved == "/" || pathPartCount(resolved) <= 2 {
		return &ClientInstallError{Msg: "安装根目录过浅（" + resolved + "）：请给一个专属目录，避免误删"}
	}
	return nil
}

func FindPayload(deps Deps, source string, name string) (string, string, error) {
	path := expandUserFor(deps, source)
	if !deps.FS.Exists(path) {
		return "", "", &ClientInstallError{Msg: "找不到安装源：" + path}
	}
	if deps.FS.IsFile(path) {
		if strings.ToLower(pathSuffix(path)) != ".zip" {
			return "", "", &ClientInstallError{Msg: "安装源必须是 .zip 或已解压目录：" + path}
		}
		staged, err := deps.Mkdtemp("deployfix-client-stage-")
		if err != nil {
			return "", "", err
		}
		staged = posix(staged)
		if err := ExtractZip(deps, path, staged); err != nil {
			_ = deps.FS.RemoveAll(staged)
			return "", "", err
		}
		found := locateExe(deps, staged, name)
		if found == "" {
			_ = deps.FS.RemoveAll(staged)
			return "", "", &ClientInstallError{Msg: baseNameOf(path) + " 里没找到 " + name +
				"（不是 client_packaging 的产物？）"}
		}
		return found, staged, nil
	}
	found := locateExe(deps, path, name)
	if found == "" {
		return "", "", &ClientInstallError{Msg: path + " 里没找到 " + name +
			"（不是 client_packaging 的产物？应当含 " + name + " + _internal/ 目录）"}
	}
	return found, "", nil
}

func pathSuffix(path string) string {
	name := baseNameOf(path)
	index := strings.LastIndex(name, ".")
	if index <= 0 {
		return ""
	}
	return name[index:]
}

func locateExe(deps Deps, root string, name string) string {
	candidates := []string{
		joinPath(root, name+".exe"),
		joinPath(root, name),
		joinPath(root, name, name+".exe"),
		joinPath(root, "dist", name, name+".exe"),
		joinPath(root, "dist", name, name),
	}
	for _, candidate := range candidates {
		if deps.FS.IsFile(candidate) {
			return candidate
		}
	}
	// 兜底：zip 里多包了一层目录。
	for _, item := range deps.FS.Rglob(root, name+".exe") {
		if deps.FS.IsFile(item) {
			return item
		}
	}
	for _, item := range deps.FS.Rglob(root, name) {
		if deps.FS.IsFile(item) && deps.FS.Access(item) {
			return item
		}
	}
	return ""
}

func ExtractZip(deps Deps, archive string, target string) error {
	entries, err := deps.ZIP.Infolist(archive)
	if err != nil {
		return err
	}
	for _, info := range entries {
		if info.IsDir {
			continue
		}
		if zipPathIllegal(info.Filename) {
			return &ClientInstallError{Msg: "包里含非法路径：" + info.Filename}
		}
		rel := posix(info.Filename)
		dest := joinPath(target, rel)
		if err := deps.FS.MkdirAll(parentOf(dest)); err != nil {
			return err
		}
		data, readErr := deps.ZIP.Read(archive, info.Filename)
		if readErr != nil {
			return readErr
		}
		if err := deps.FS.WriteStream(dest, data); err != nil {
			return err
		}
		mode := (info.ExternalAttr >> 16) & 0o777
		if mode != 0 {
			if err := deps.FS.Chmod(dest, mode); err != nil {
				return err
			}
		}
	}
	return nil
}

// ── 计划 ───────────────────────────────────────────────────────────────────

type WipeNotice struct {
	// Entries 安装根里的条目总数（= 会被一起删掉的东西）。
	Entries int
	// Foreign 不是本安装器铺设的条目名（已排序）。
	Foreign []string
	// HasManifest 根里有没有 install.json（= 确实是我们装过的那份）。
	HasManifest bool
}

func (n WipeNotice) Describe(target string) string {
	if n.Entries == 0 {
		return ""
	}
	text := "会先**清空整个安装根** " + target + "（" + strconv.Itoa(n.Entries) + " 项）再铺产物"
	if len(n.Foreign) > 0 {
		text += "；其中 " + strconv.Itoa(len(n.Foreign)) + " 项不是本次安装铺设的：" +
			strings.Join(n.Foreign, "、") + " —— 要留着请先挪走，或换 --root"
	}
	return text
}

func wipeLine(deps Deps, target string) string {
	if deps.WipeNotice == nil {
		return "先清理 " + target
	}
	notice, worth := deps.WipeNotice(target)
	if !worth {
		return "先清理 " + target
	}
	return notice.Describe(target)
}

func WipeNoticeFor(deps Deps, target string) (WipeNotice, bool) {
	if !deps.FS.Exists(target) {
		return WipeNotice{}, false
	}
	entries, err := deps.FS.IterDir(target)
	if err != nil || len(entries) == 0 {
		return WipeNotice{}, false
	}
	notice := WipeNotice{Entries: len(entries),
		HasManifest: deps.FS.Exists(joinPath(target, ManifestName))}
	for _, entry := range entries {
		if !isInstallerOwnedEntry(deps, entry) {
			notice.Foreign = append(notice.Foreign, baseNameOf(entry))
		}
	}
	slices.Sort(notice.Foreign)
	return notice, true
}

func isInstallerOwnedEntry(deps Deps, path string) bool {
	name := baseNameOf(path)
	for _, owned := range append([]string{AppDir, ManifestName, LogName, EngineBundleName,
		"DeployFix.cmd", "DeployFix.vbs", "deployfix", UninstallCMDName, "uninstall.sh", "README.txt",
		"DeployFix-Jiuwen.cmd", "DeployFix-Jiuwen.vbs"},
		"app.old-1", ".update") {
		if name == owned {
			return true
		}
	}
	return false
}

func clientRemoveInstallRoot(deps Deps, target string) error {
	entries, err := deps.FS.IterDir(target)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if err := deps.FS.RemoveAll(entry); err != nil {
			return err
		}
	}
	if deps.FS.Exists(target) {
		return deps.FS.RemoveAll(target)
	}
	return nil
}

func ClientPlanInstall(deps Deps, source string, root string, platformName string) (*pyjson.Object, error) {
	target := ""
	if root != "" {
		target = expandUserFor(deps, root)
	} else {
		target = ClientDefaultRoot(deps, platformName)
	}
	exe, staging, err := FindPayload(deps, source, "DeployFix")
	if err != nil {
		return nil, err
	}
	steps := []string{
		"安装源：" + expandUserFor(deps, source),
		"产物：" + baseNameOf(exe) + "（" + parentOf(exe) + "）",
		"安装到：" + target,
	}
	if deps.WipeNotice != nil {
		if notice, worth := deps.WipeNotice(target); worth {
			steps = append(steps, notice.Describe(target))
		}
	}
	steps = append(steps,
		"数据目录（不动）："+ClientDataRoot(deps),
		"写入产物 → 生成启动器/卸载脚本 → 记 install.json → 跑 version + templates 自检",
		"不动 PATH、不写注册表、不建快捷方式（除非 --shortcut：桌面 + 开始菜单）",
	)
	if staging != "" {
		// 干跑不留临时目录。
		if err := deps.FS.RemoveAll(staging); err != nil {
			return nil, err
		}
	}
	if err := ClientCheckRootAllowed(deps, target); err != nil {
		return nil, err
	}
	return pyjson.NewObjectFrom(
		pyjson.F("root", target),
		pyjson.F("exe", exe),
		pyjson.F("steps", pyjson.AsList(steps)),
	), nil
}

// ── 安装 ───────────────────────────────────────────────────────────────────

type ClientInstallResult struct {
	Root         string
	Exe          string
	Version      string
	Platform     string
	FileCount    int
	SizeBytes    int64
	DataDir      string
	Launchers    []string
	Shortcuts    []string
	Verified     bool
	VerifyOutput string
	Steps        []string
}

func (r *ClientInstallResult) ToDict() *pyjson.Object {
	return pyjson.NewObjectFrom(
		pyjson.F("schema", InstallSchema),
		pyjson.F("version", r.Version),
		pyjson.F("platform", r.Platform),
		pyjson.F("root", r.Root),
		pyjson.F("exe", r.Exe),
		pyjson.F("file_count", r.FileCount),
		pyjson.F("size_bytes", r.SizeBytes),
		pyjson.F("data_dir", r.DataDir),
		pyjson.F("launchers", pyjson.AsList(r.Launchers)),
		pyjson.F("shortcuts", pyjson.AsList(r.Shortcuts)),
		pyjson.F("verified", r.Verified),
	)
}

// ClientInstallOptions 是 `client_installer.install(...)` 的几个入参。
type ClientInstallOptions struct {
	Root        string
	Force       bool
	Shortcut    bool
	Verify      bool
	Timeout     int
	Platform    string
	KeepRoot    bool
	ShortcutSay func(string)
	Say         func(string)
}

func ClientInstall(deps Deps, source string, opts ClientInstallOptions) (*ClientInstallResult, error) {
	say := opts.Say
	if say == nil {
		say = func(string) {}
	}
	target := ""
	if opts.Root != "" {
		target = expandUserFor(deps, opts.Root)
	} else {
		target = ClientDefaultRoot(deps, opts.Platform)
	}
	if err := ClientCheckRootAllowed(deps, target); err != nil {
		return nil, err
	}
	exe, staging, err := FindPayload(deps, source, "DeployFix")
	if err != nil {
		return nil, err
	}
	dropStaging := func() {
		if staging != "" {
			_ = deps.FS.RemoveAll(staging)
		}
	}

	if opts.KeepRoot && deps.FS.Exists(joinPath(target, AppDir)) {
		dropStaging()
		return nil, &ClientInstallError{Msg: joinPath(target, AppDir) +
			" 还在：keep_root 安装前必须先把旧 app/ 挪走（更新器的改名换位）"}
	}

	if deps.FS.Exists(target) {
		entries, iterErr := deps.FS.IterDir(target)
		if iterErr != nil {
			dropStaging()
			return nil, iterErr
		}
		if len(entries) > 0 && !opts.KeepRoot {
			if !deps.FS.Exists(joinPath(target, ManifestName)) && !opts.Force {
				if !ClientLooksLikeOurInstall(deps, target) {
					dropStaging()
					return nil, &ClientInstallError{Msg: target + " 已存在且不是本安装器的目录（没有 " +
						ManifestName + "）：为避免误删，请换 --root，或加 --force 明确覆盖"}
				}
				say("检测到**未完成的安装**（没有 " + ManifestName + "，但有本安装器的文件）：" + wipeLine(deps, target))
			} else {
				say("检测到既有安装：" + wipeLine(deps, target))
			}
			if err := clientRemoveInstallRoot(deps, target); err != nil {
				dropStaging()
				return nil, err
			}
		}
	}
	result := &ClientInstallResult{
		Root: target,
		Exe:  joinPath(target, AppDir, baseNameOf(parentOf(exe)), baseNameOf(exe)),
	}
	result.Steps = []string{"源：" + source, "产物：" + exe, "装到：" + target}

	fail := func(cause error) (*ClientInstallResult, error) {
		_ = deps.FS.RemoveAll(target)
		dropStaging()
		return nil, cause
	}

	if err := deps.FS.MkdirAll(target); err != nil {
		return fail(err)
	}
	if err := copyPayload(deps, parentOf(exe), joinPath(target, AppDir), say); err != nil {
		return fail(err)
	}
	installedExe := joinPath(target, AppDir, baseNameOf(parentOf(exe)), baseNameOf(exe))

	launchers, err := clientWriteLaunchers(deps, target, installedExe)
	if err != nil {
		return fail(err)
	}
	result.Launchers = append(result.Launchers, launchers...)
	uninstallScript, err := clientWriteUninstallScript(deps, target, installedExe)
	if err != nil {
		return fail(err)
	}
	result.Launchers = append(result.Launchers, uninstallScript)
	if err := deps.FS.WriteText(joinPath(target, "README.txt"),
		ClientReadme(target, installedExe, ClientDataRoot(deps), readmeIsWindows(deps))); err != nil {
		return fail(err)
	}
	if err := deps.FS.WriteText(joinPath(target, LogName),
		strings.Join(result.Steps, "\n")+"\n"); err != nil {
		return fail(err)
	}

	installedAt := deps.Strftime("%Y-%m-%dT%H:%M:%SZ", deps.GMTime())
	files, err := clientHashFiles(deps, target)
	if err != nil {
		return fail(err)
	}
	shortcuts := []string{}
	manifest := pyjson.NewObjectFrom(
		pyjson.F("schema", InstallSchema),
		pyjson.F("kind", "client"),
		pyjson.F("version", ""),
		pyjson.F("platform", ClientPlatformKey(deps)),
		pyjson.F("installed_at", installedAt),
		pyjson.F("root", target),
		pyjson.F("exe", installedExe),
		pyjson.F("app_dir", joinPath(target, AppDir)),
		pyjson.F("data_dir", ClientDataRoot(deps)),
		pyjson.F("launcher", firstOr(launchers, "")),
		pyjson.F("shortcuts", pyjson.AsList(shortcuts)),
		pyjson.F("from_archive", staging != ""),
		pyjson.F("files", files),
	)
	fileCount := files.Len()
	manifest.Set("file_count", fileCount)
	sizeBytes, err := clientTotalSize(deps, target)
	if err != nil {
		return fail(err)
	}
	manifest.Set("size_bytes", sizeBytes)

	result.Exe = installedExe
	result.DataDir = ClientDataRoot(deps)
	result.FileCount = fileCount
	result.SizeBytes = sizeBytes

	if opts.Verify {
		ok, output := ClientVerifyInstall(deps, target, opts.Timeout, nil)
		result.Verified, result.VerifyOutput = ok, output
		mark := "✓ 自检通过："
		if !ok {
			mark = "✗ 自检失败："
		}
		say(mark + output)
		if !ok {
			return fail(&ClientInstallError{Msg: "安装后自检失败，已回滚：" + output})
		}
	} else {
		result.Verified = false
		result.VerifyOutput = "（跳过）"
	}
	result.Version = installedVersion(deps, installedExe)
	if result.Version == "" {
		result.Version = bundleVersion(deps, target)
	}
	// 先探测再写清单（否则清单里是空版本）。
	manifest.Set("version", result.Version)

	if opts.Shortcut {
		made, shortcutErr := ClientMakeShortcut(deps, target, installedExe,
			ClientShortcutOptions{Say: say, Desktop: true, StartMenu: true, RefreshRelocated: true})
		if shortcutErr != nil {
			return fail(shortcutErr)
		}
		result.Shortcuts = made
		manifest.Set("shortcuts", pyjson.AsList(made))
	}

	manifestText, err := pyjson.Indent(manifest, "  ")
	if err != nil {
		return fail(err)
	}
	if err := deps.FS.WriteText(joinPath(target, ManifestName), manifestText); err != nil {
		return fail(err)
	}
	say(fmt.Sprintf("✓ 已安装到 %s（%d 个文件，%.1f MB）", target, result.FileCount,
		float64(result.SizeBytes)/1048576))
	dropStaging()
	return result, nil
}

func firstOr(items []string, fallback string) string {
	if len(items) == 0 {
		return fallback
	}
	return items[0]
}

func copyPayload(deps Deps, sourceDir string, appTarget string, say func(string)) error {
	if err := deps.FS.MkdirAll(appTarget); err != nil {
		return err
	}
	destination := joinPath(appTarget, baseNameOf(sourceDir))
	if err := deps.FS.MkdirAll(destination); err != nil {
		return err
	}
	copied := 0
	for _, item := range rglobSorted(deps, sourceDir, "*") {
		if deps.FS.IsDir(item) {
			continue
		}
		rel := relativeTo(item, sourceDir)
		if hasPathPart(rel, "__pycache__") {
			continue
		}
		dest := joinPath(destination, rel)
		if err := deps.FS.MkdirAll(parentOf(dest)); err != nil {
			return err
		}
		if err := deps.FS.CopyFile(item, dest); err != nil {
			return err
		}
		copied++
	}
	say(fmt.Sprintf("铺开产物：%d 个文件 → %s", copied, destination))
	return nil
}

// ClientShortcutOptions 是 `_make_shortcut` 的几个入参（对应 Python 的关键字参数）。
type ClientShortcutOptions struct {
	// Say 是进度回调（对应 `say=`；默认不打印）。
	Say              func(string)
	Desktop          bool
	StartMenu        bool
	RefreshRelocated bool
}

// shortcutLink 一条待建捷径（`_shortcut_paths()` 的一项）。
type shortcutLink struct {
	// Where 是"桌面" / "开始菜单"（进文案）。
	Where string
	Link  string
}

const shortcutLinkName = "妙手（DeployFix）.lnk"

// shortcutRelocatedWhere 是"就地刷新了一条被挪走的入口"进文案与返回值时用的名字。
const shortcutRelocatedWhere = "桌面（原位置）"

// shortcutWhereDesktop / shortcutWhereStartMenu 是两类入口的 canonical 位置名（进文案）。
const (
	shortcutWhereDesktop   = "桌面"
	shortcutWhereStartMenu = "开始菜单"
)

func FindAnyOf(deps Deps) []string {
	desktop := strings.TrimSpace(deps.DesktopDir())
	if desktop == "" {
		return []string{}
	}
	out := []string{}
	for _, path := range rglobSorted(deps, desktop, "*") {
		if baseNameOf(path) == shortcutLinkName {
			out = append(out, path)
		}
	}
	return out
}

func shortcutPaths(deps Deps) ([]shortcutLink, []string) {
	notes := []string{}
	out := []shortcutLink{}
	if desktop := strings.TrimSpace(deps.DesktopDir()); desktop == "" {
		notes = append(notes, "拿不到桌面目录：跳过桌面（可手动把入口拖到桌面）")
	} else {
		out = append(out, shortcutLink{Where: shortcutWhereDesktop,
			Link: joinPath(desktop, shortcutLinkName)})
	}
	appData := strings.TrimSpace(deps.Environ("APPDATA"))
	if appData == "" {
		notes = append(notes, "没有 APPDATA：跳过开始菜单（参考实现会在当前目录里建一条相对路径）")
	} else {
		out = append(out, shortcutLink{Where: shortcutWhereStartMenu, Link: joinPath(appData, "Microsoft",
			"Windows", "Start Menu", "Programs", shortcutLinkName)})
	}
	return out, notes
}

func ClientMakeShortcut(deps Deps, target string, exe string, opts ClientShortcutOptions) ([]string, error) {
	say := opts.Say
	if say == nil {
		say = func(string) {}
	}
	if !isWindowsPlatform(deps) {
		say("非 Windows：跳过快捷方式（POSIX 上请自行软链或用桌面环境菜单）")
		return []string{}, nil
	}
	if GateClosedShortcut(deps.GateEnv) {
		return nil, GateClosedError{Env: EnvAllowShortcut, What: "在桌面 / 开始菜单建快捷方式"}
	}
	powershell := deps.Which("powershell")
	if powershell == "" {
		powershell = deps.Which("pwsh")
	}
	if powershell == "" {
		say("找不到 PowerShell：跳过快捷方式（可手动把入口拖到桌面）")
		return []string{}, nil
	}

	links, notes := shortcutPaths(deps)
	for _, note := range notes {
		say(note)
	}

	var relocated []string
	skipDesktopRoot := false
	if opts.RefreshRelocated && opts.Desktop {
		relocated = FindAnyOf(deps)
		for _, path := range relocated {
			say("发现被挪走的桌面入口（位置是你自己整理的）：" + path)
		}
		if len(relocated) > 0 {
			skipDesktopRoot = true
		}
	}

	writeLink := func(where string, link string) (bool, error) {
		if err := deps.FS.MkdirAll(parentOf(link)); err != nil {
			if IsGateClosed(err) {
				return false, err
			}
			say(where + "快捷方式创建失败（" + deps.ErrorType(err) + "）：可手动把 " +
				exe + " 拖到" + where)
			return false, nil
		}
		result, err := deps.ShortcutWrite(ShortcutRequest{Where: where, Link: link,
			Exe: exe, Target: target, PowerShell: powershell})
		if err != nil {
			if IsGateClosed(err) {
				return false, err
			}
			say(where + "快捷方式创建失败（" + deps.ErrorType(err) + "）：可手动把 " +
				exe + " 拖到" + where)
			return false, nil
		}
		if result.Code != 0 || !deps.FS.Exists(link) {
			say(fmt.Sprintf("%s快捷方式创建失败（退出码 %d）：可手动把 %s 拖到%s",
				where, result.Code, exe, where))
			return false, nil
		}
		if result.Resolved != "" && normcasePath(result.Resolved) != normcasePath(exe) {
			say(fmt.Sprintf("⚠ %s快捷方式的目标不对（指向 %s，应为 %s）",
				where, result.Resolved, exe))
			return false, nil
		}
		say("✓ " + where + "快捷方式：" + link)
		return true, nil
	}

	made := []string{}
	for _, link := range links {
		if link.Where == shortcutWhereDesktop && (!opts.Desktop || skipDesktopRoot) {
			continue
		}
		if link.Where == shortcutWhereStartMenu && !opts.StartMenu {
			continue
		}
		ok, err := writeLink(link.Where, link.Link)
		if err != nil {
			return nil, err
		}
		if ok {
			made = append(made, link.Link)
		}
	}
	for _, path := range relocated {
		if slices.Contains(made, path) {
			continue
		}
		if !deps.FS.Exists(path) {
			// 探测与写入之间它被别人删了：如实说一句，别静默。
			say("⚠ 那条被挪走的入口刚刚不在了，跳过刷新：" + path)
			continue
		}
		ok, err := writeLink(shortcutRelocatedWhere, path)
		if err != nil {
			return nil, err
		}
		if ok {
			made = append(made, path)
		}
	}
	if len(made) == 0 {
		say("⚠ 没建成任何快捷方式：可手动把入口拖到桌面，或用开始菜单里的入口")
	}
	return made, nil
}

func hasPathPart(path string, part string) bool {
	for _, item := range strings.Split(path, "/") {
		if item == "" || item == "." {
			continue
		}
		if item == part {
			return true
		}
	}
	return false
}

func firstPathPart(path string) string {
	for _, item := range strings.Split(path, "/") {
		if item == "" || item == "." {
			continue
		}
		return item
	}
	return ""
}

func clientWriteLaunchers(deps Deps, target string, exe string) ([]string, error) {
	appSub := baseNameOf(parentOf(exe))
	exeName := baseNameOf(exe)
	created := []string{}
	if isWindowsPlatform(deps) {
		shim := joinPath(target, "DeployFix.cmd")
		if err := deps.FS.WriteText(shim, crlf(ClientLauncherCMD(appSub, exeName))); err != nil {
			return nil, err
		}
		created = append(created, shim)
		gui := joinPath(target, "DeployFix.vbs")
		if err := deps.FS.WriteText(gui, crlf(ClientLauncherVBS(appSub, exeName))); err != nil {
			return nil, err
		}
		created = append(created, gui)
		return created, nil
	}
	shim := joinPath(target, "deployfix")
	if err := deps.FS.WriteText(shim, ClientLauncherSH(appSub, exeName)); err != nil {
		return nil, err
	}
	if err := deps.FS.Chmod(shim, 0o755); err != nil {
		return nil, err
	}
	return append(created, shim), nil
}

func clientWriteUninstallScript(deps Deps, target string, exe string) (string, error) {
	windows := isWindowsPlatform(deps)
	name, text := ClientUninstallScript(windows, deps.Frozen(), exe,
		envOr(deps.Executable(), "python3"), target)
	path := joinPath(target, name)
	if windows {
		if err := deps.FS.WriteText(path, crlf(text)); err != nil {
			return "", err
		}
		return path, nil
	}
	if err := deps.FS.WriteText(path, text); err != nil {
		return "", err
	}
	if err := deps.FS.Chmod(path, 0o755); err != nil {
		return "", err
	}
	return path, nil
}

// ── 校验 / 清单 / 卸载 ────────────────────────────────────────────────────

func ClientVerifyInstall(deps Deps, root string, timeout int,
	run func(exe string, args []string, timeout int) (int, string)) (bool, string) {
	if GateClosedSubprocess(deps.GateEnv) {
		return false, GateClosedError{Env: EnvAllowSubprocess, What: "安装后自检"}.Error()
	}
	target := expandUserFor(deps, root)
	manifest := ClientReadManifest(deps, target)
	exe := pyStr(manifest, "exe")
	exePath := ""
	if exe != "" {
		exePath = exe
	} else {
		exePath = findInstalledExe(deps, target, "DeployFix")
	}
	if exePath == "" {
		return false, "找不到已安装的程序：" + target
	}
	if !deps.FS.IsFile(exePath) {
		return false, "找不到已安装的程序：" + exePath
	}
	runner := run
	if runner == nil {
		runner = func(exePath string, args []string, timeout int) (int, string) {
			return runClean(deps, exePath, args, timeout)
		}
	}
	outputs := []string{}
	steps := []struct {
		args  []string
		check func(string, int) bool
	}{
		{[]string{"version"}, func(output string, code int) bool {
			// The branded Jiuwen edition identifies itself as deployfix-jiuwen.
			return code == 0 && (strings.Contains(output, "DeployFix") ||
				strings.Contains(output, "deployfix-jiuwen"))
		}},
		{[]string{"templates", "--json"}, looksLikeTemplates},
	}
	for _, step := range steps {
		code, output := runner(exePath, step.args, timeout)
		outputs = append(outputs, fmt.Sprintf("$ %s %s → %d: %s", baseNameOf(exePath),
			strings.Join(step.args, " "), code, pytext.TailRunes(strings.TrimSpace(output), 160)))
		if !step.check(output, code) {
			return false, strings.Join(outputs, "\n")
		}
	}
	return true, outputs[len(outputs)-1]
}

func looksLikeTemplates(output string, code int) bool {
	if code != 0 {
		return false
	}
	index := strings.Index(output, "[")
	if index < 0 {
		return false
	}
	value, err := pyjson.Decode([]byte(output[index:]))
	if err != nil {
		return false
	}
	items, ok := value.([]any)
	return ok && len(items) >= 2
}

func runClean(deps Deps, exe string, args []string, timeout int) (int, string) {
	env := []string{
		"PATH=" + deps.Environ("PATH"),
		"HOME=" + envOr(deps.Environ("HOME"), deps.HomeDir()),
		"DEPLOYFIX_NO_UPDATE_CHECK=1",
		"PYTHONNOUSERSITE=1",
		"PYTHONDONTWRITEBYTECODE=1",
	}
	if deps.OSName() == "nt" { // Windows 上产物需要 SYSTEMROOT 才能起来
		temp := deps.TempDir()
		env = append(env,
			"SYSTEMROOT="+envOr(deps.Environ("SYSTEMROOT"), `C:\Windows`),
			"USERPROFILE="+envOr(deps.Environ("USERPROFILE"), envOr(deps.Environ("HOME"), deps.HomeDir())),
			"TEMP="+envOr(deps.Environ("TEMP"), temp),
			"TMP="+envOr(deps.Environ("TEMP"), temp),
		)
	}
	argv := append([]string{exe}, args...)
	proc, err := deps.Run(argv, RunOptions{TimeoutSeconds: timeout, Env: env, HiddenConsole: true})
	if err != nil {
		return 1, deps.ErrorType(err) + ": " + err.Error()
	}
	if proc == nil {
		return 1, "OSError: 空结果"
	}
	return proc.Code, proc.Stdout + proc.Stderr
}

func findInstalledExe(deps Deps, root string, name string) string {
	app := joinPath(root, AppDir)
	if !deps.FS.IsDir(app) {
		return ""
	}
	candidates := append([]string{}, rglobSorted(deps, app, name+".exe")...)
	candidates = append(candidates, rglobSorted(deps, app, name)...)
	for _, candidate := range candidates {
		if deps.FS.IsFile(candidate) {
			return candidate
		}
	}
	return ""
}

func installedVersion(deps Deps, exe string) string {
	code, output := runClean(deps, exe, []string{"version"}, 120)
	if code != 0 {
		return ""
	}
	matches := regexp.MustCompile(installedVersionPattern).FindAllString(output, -1)
	if len(matches) == 0 {
		return ""
	}
	return matches[len(matches)-1]
}

func ClientReadManifest(deps Deps, root string) *pyjson.Object {
	path := joinPath(expandUserFor(deps, root), ManifestName)
	if !deps.FS.IsFile(path) {
		return nil
	}
	text, err := deps.FS.ReadText(path)
	if err != nil {
		return nil
	}
	obj, decodeErr := pyjson.DecodeObject([]byte(stripBOM(text)))
	if decodeErr != nil {
		return nil
	}
	return obj
}

func stripBOM(text string) string { return strings.TrimPrefix(text, "\uFEFF") }

func ClientStatus(deps Deps, root string) *pyjson.Object {
	target := ""
	if root != "" {
		target = expandUserFor(deps, root)
	} else {
		target = ClientDefaultRoot(deps, "")
	}
	payload := pyjson.NewObjectFrom(
		pyjson.F("root", target),
		pyjson.F("installed", false),
	)
	manifest := ClientReadManifest(deps, target)
	if manifest == nil {
		return payload
	}
	files := objOf(mustGet(manifest, "files"))
	changed := []string{}
	if files != nil {
		for _, field := range files.Fields() {
			item := joinPath(target, field.Key)
			if !deps.FS.IsFile(item) {
				changed = append(changed, field.Key)
				continue
			}
			digest, err := deps.FS.SHA256Stream(item)
			if err != nil || digest != pyStrOf(field.Value) {
				changed = append(changed, field.Key)
			}
		}
	}
	sortedChanged := append([]string{}, changed...)
	sortStrings(sortedChanged)
	fileCount := pyOr(mustGet(manifest, "file_count"), filesLen(files))
	sizeBytes := pyOr(mustGet(manifest, "size_bytes"), 0)
	shorts := pyOr(mustGet(manifest, "shortcuts"), []any{})
	payload.Set("installed", true)
	payload.Set("version", pyOr(mustGet(manifest, "version"), ""))
	payload.Set("platform", pyOr(mustGet(manifest, "platform"), ""))
	payload.Set("installed_at", pyOr(mustGet(manifest, "installed_at"), ""))
	payload.Set("exe", pyOr(mustGet(manifest, "exe"), ""))
	payload.Set("launcher", pyOr(mustGet(manifest, "launcher"), ""))
	payload.Set("data_dir", pyOr(mustGet(manifest, "data_dir"), ""))
	payload.Set("file_count", fileCount)
	payload.Set("size_bytes", sizeBytes)
	payload.Set("changed", pyjson.AsList(headStrings(sortedChanged, 20)))
	payload.Set("changed_count", len(changed))
	payload.Set("shortcuts", shorts)
	return payload
}

func filesLen(files *pyjson.Object) int {
	if files == nil {
		return 0
	}
	return files.Len()
}

// ClientUninstallOptions 是 `client_installer.uninstall(...)` 的入参。
type ClientUninstallOptions struct {
	Root  string
	Purge bool
	Say   func(string)
}

func ClientUninstall(deps Deps, opts ClientUninstallOptions) (*pyjson.Object, error) {
	say := opts.Say
	if say == nil {
		say = func(string) {}
	}
	target := ""
	if opts.Root != "" {
		target = deps.FS.Resolve(expandUserFor(deps, opts.Root))
	} else {
		target = deps.FS.Resolve(ClientDefaultRoot(deps, ""))
	}
	manifest := ClientReadManifest(deps, target)
	if manifest == nil {
		manifest = pyjson.NewObject()
	}
	removedShortcuts := []string{}
	shorts, _ := mustGet(manifest, "shortcuts").([]any)
	for _, item := range shorts {
		path, ok := item.(string)
		if !ok {
			continue
		}
		if deps.FS.Exists(path) {
			if err := deps.FS.Remove(path); err != nil {
				return nil, err
			}
			removedShortcuts = append(removedShortcuts, path)
		}
	}
	if !deps.FS.Exists(target) {
		return pyjson.NewObjectFrom(
			pyjson.F("root", target),
			pyjson.F("removed", false),
			pyjson.F("reason", "未安装"),
		), nil
	}
	if deps.OSName() == "nt" {
		_ = deps.UnregisterARP()
	}
	held := heldPayloadDir(deps, target)
	if held == "" {
		if err := deps.FS.RemoveAll(target); err != nil {
			return nil, err
		}
		say("✓ 已删除安装目录：" + target)
	} else {
		entries, err := deps.FS.IterDir(target)
		if err != nil {
			return nil, err
		}
		sortStrings(entries)
		for _, item := range entries {
			resolvedItem := deps.FS.Resolve(item)
			if resolvedItem == deps.FS.Resolve(held) {
				continue
			}
			if deps.FS.IsDir(item) {
				if err := deps.FS.RemoveAll(item); err != nil {
					return nil, err
				}
				continue
			}
			_ = deps.FS.Remove(item)
		}
		say("✓ 已清空安装目录（" + baseNameOf(held) + "/ 正被本进程使用）：" + target)
		say("  剩下那点由 " + uninstallScriptName(deps) + " 在本进程退出后删掉" +
			"（直接调本命令时，请手动删除该目录）")
	}
	purged := ""
	if opts.Purge {
		data := pyStr(manifest, "data_dir")
		if data == "" {
			data = ClientDataRoot(deps)
		}
		if deps.FS.Exists(data) {
			if err := deps.FS.RemoveAll(data); err != nil {
				return nil, err
			}
			purged = data
			say("✓ 已删除数据目录（--purge）：" + data)
		}
	} else {
		data := pyStr(manifest, "data_dir")
		if data == "" {
			data = ClientDataRoot(deps)
		}
		say("数据目录保留：" + data + "（要一起删加 --purge）")
	}
	leftover := deps.FS.Exists(target)
	finishWith := ""
	if leftover {
		finishWith = uninstallScriptName(deps)
	}
	return pyjson.NewObjectFrom(
		pyjson.F("root", target),
		pyjson.F("removed", true),
		pyjson.F("purged", purged),
		pyjson.F("shortcuts_removed", pyjson.AsList(removedShortcuts)),
		pyjson.F("leftover", leftover),
		pyjson.F("finish_with", finishWith),
	), nil
}

func uninstallScriptName(deps Deps) string {
	if isWindowsPlatform(deps) {
		return UninstallCMDName
	}
	return UninstallSHName
}

func heldPayloadDir(deps Deps, target string) string {
	if !deps.Frozen() {
		return ""
	}
	exe := deps.FS.Resolve(deps.Executable())
	resolvedTarget := deps.FS.Resolve(target)
	if !isRelativeToPath(exe, resolvedTarget) {
		return ""
	}
	payload := joinPath(target, AppDir)
	if deps.FS.IsDir(payload) {
		return payload
	}
	return ""
}

func clientIterFiles(deps Deps, root string, each func(path string) error) error {
	for _, item := range rglobSorted(deps, root, "*") {
		if !deps.FS.IsFile(item) {
			continue
		}
		if err := each(item); err != nil {
			return err
		}
	}
	return nil
}

func clientInstallFiles(deps Deps, root string) []string {
	out := []string{}
	_ = clientIterFiles(deps, root, func(item string) error {
		first := firstPathPart(relativeTo(item, root))
		if first == ".update" {
			return nil
		}
		if strings.HasPrefix(first, AppDir+".old-") {
			return nil
		}
		out = append(out, item)
		return nil
	})
	return out
}

func clientHashFiles(deps Deps, root string) (*pyjson.Object, error) {
	out := pyjson.NewObject()
	for _, item := range clientInstallFiles(deps, root) {
		name := baseNameOf(item)
		if name == ManifestName || name == EngineBundleName {
			continue
		}
		digest, err := deps.FS.SHA256Stream(item)
		if err != nil {
			return nil, err
		}
		out.Set(relativeTo(item, root), digest)
	}
	return out, nil
}

func clientTotalSize(deps Deps, root string) (int64, error) {
	total := int64(0)
	for _, item := range clientInstallFiles(deps, root) {
		size, ok := deps.FS.StatSize(item)
		if !ok {
			continue
		}
		total += size
	}
	return total, nil
}

func bundleVersion(deps Deps, root string) string {
	for _, path := range deps.FS.Rglob(joinPath(root, AppDir), ClientBundleManifest) {
		text, err := deps.FS.ReadText(path)
		if err != nil {
			continue
		}
		obj, decodeErr := pyjson.DecodeObject([]byte(text))
		if decodeErr != nil {
			continue
		}
		return pyStr(obj, "version")
	}
	return ""
}
