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

// 这一份是 **client 安装器**（`client_installer.py`，967 行）的迁移：
// 把 `client_packaging` 的**可执行产物**（自带解释器：`DeployFix` + `_internal/`）
// 装进用户目录。
//
// **与 `installer.py` 的区别（两个都留，别混）**：
//
//	|              | engine 安装器        | client 安装器（本文）        |
//	| 装什么        | 引擎分发包           | 客户端可执行产物             |
//	| 目标机要 Python | **要**             | **不要**                    |
//	| 怎么跑        | `python -m deployfix` | 直接执行产物                |
//
// 五条纪律与 engine 同源（理由一致）：不越界写 / **不动用户环境（不写 PATH、不改 shell 配置、
// 不碰注册表）** / 不删用户数据（`--purge` 才动）/ 装什么记什么（逐文件 sha256）/ 装完必须验。
//
// 另外两处**只在这一层**的语义：
//
//	① `keep_root`（给更新器用）：**不清空安装根**，只铺 `app/` 与启动器/清单 ——
//	   默认的"先整根清掉再装"会连同更新器刚改名让位的 `app.old-*` 一起删掉，
//	   备份没了回滚就成了空话（真实安装路径才发现：改名换位那一步的备份活不过 install）；
//	② 卸载时"**先让位再替换**"那一半：本进程正从安装根里跑（冻结产物）时**跳过自己占用的
//	   那份载荷**，剩下的由 `uninstall.sh` / `uninstall.cmd` 在进程退出后收尾。

const (
	// ClientBundleManifest 是客户端产物清单名（`client_packaging` 产出）。
	ClientBundleManifest = "client-bundle.json"
	// AppDir 是产物被铺开的子目录名（`<root>/app/`，与 engine 安装器同形）。
	//
	// **注意与 `config.AppDir`（数据目录）不是一回事** —— v0.34.0 在 Python 侧撞过这个重名。
	AppDir = "app"
	// LogName 是安装日志的文件名（**也是"我们自己留下的"标记之一**）。
	LogName = "install.log"
	// UninstallSHName / UninstallCMDName 是卸载脚本名（`_uninstall_script_name()`）。
	UninstallSHName  = "uninstall.sh"
	UninstallCMDName = "uninstall.cmd"
)

// ClientForbiddenRoots 是 client 安装器拒绝的位置（比 engine 那份多了 Windows 四项）。
//
// **两份名单的差异是契约**（金标各有一条用例冻它）；比对时这一份还**做小写归一**。
var ClientForbiddenRoots = []string{
	"/usr", "/opt", "/etc", "/var", "/bin", "/sbin", "/lib", "/boot", "/System", "/Library",
	"c:/program files", "c:/program files (x86)", "c:/windows", "c:/programdata",
}

// ClientMarkers 复刻 `looks_like_our_install` 的那张标记表：这些文件不是用户
// 碰巧能放在同一目录里的，只认其一即可。`install.json` **不算证据** ——
// 缺清单正是"半成品"的定义。
var ClientMarkers = []string{
	"DeployFix.cmd", "DeployFix.vbs", "deployfix", "uninstall.cmd",
	"uninstall.sh", "README.txt", LogName, AppDir,
}

// ClientInstallError 复刻 `ClientInstallError`。
type ClientInstallError struct{ Msg string }

func (e *ClientInstallError) Error() string { return e.Msg }

// ── 路径（与 engine 同规则：环境变量可覆盖，便于测试与"装到别处"）──────────

// ClientDefaultRoot 复刻 `client_installer.default_root(platform_name, environ=…)`。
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

// ClientDataRoot 复刻 `client_installer.data_root()`。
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

// PlatformKeyFor 复刻 `client_installer.platform_key(system, machine)` ——
// 词表**复用 `internal/artifacts`**（与产物名同一套，v0.56.44 统一）。
func PlatformKeyFor(system string, machine string) string { return platformKeyOf(system, machine) }

// ClientPlatformKey 复刻 `platform_key()`（不带参数那条 —— `install` 里就是这么调的）。
func ClientPlatformKey(deps Deps) string { return deps.PlatformKey() }

// ClientLooksLikeOurInstall 复刻 `looks_like_our_install`：这个目录是不是**我们自己留下的**
// （哪怕是没写完的半成品）？
//
// 为什么需要它（v0.26.0 真机验收实测）：目标目录非空且没有 `install.json` 就拒装是对的护栏，
// 但"我们自己装到一半"（复制完、清单还没写时断电）留下的目录恰好长这样 —— 于是再装被挡，
// 提示还是"已存在且**不是本安装器的目录**"：既挡了正路，话也不准。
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

// ClientCheckRootAllowed 复刻 `client_installer.check_root_allowed`。
//
// **与 engine 那份的两处差异是契约**：这份的名单多了 Windows 四项，且比对**做小写归一**。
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

// ── 源（zip 或已解压目录）→ 定位产物 ──────────────────────────────────────

// FindPayload 复刻 `find_payload`：在源里找出可执行文件 → `(可执行文件, 临时解压目录或 "")`。
//
// 兼容三种形态：① zip；② 目录 = 已解压的产物根（含 `<name>` + `_internal/`）；
// ③ 目录 = **外层**目录（里面是 `dist/<name>/…`）。找不到必须报"这不是客户端产物"，
// 不能装出半成品。第二个返回值非空时，调用方用完**必须**删掉它。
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

// pathSuffix 复刻 `Path(p).suffix`（最后一段里最后一个 `.` 起）。
func pathSuffix(path string) string {
	name := baseNameOf(path)
	index := strings.LastIndex(name, ".")
	if index <= 0 {
		return ""
	}
	return name[index:]
}

// locateExe 复刻 `_locate_exe`：广度优先找可执行文件（根 → 一层 → `dist/<name>/` → rglob 兜底）。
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

// ExtractZip 复刻 `extract_zip`：解压 zip，并**手工还原权限位**
// （`extractall` 不还原 Unix 权限，v0.14.3 踩过；v0.34.0 实现更新时又踩了同一个坑）。
//
// **公开**（不带下划线）：更新流程（`release.apply_update` 摊开新包时）也要用它 ——
// 全局只留一处实现。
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

// WipeNotice 覆盖安装前「会删掉什么」的预演结果（v0.56.183）。
//
// 为什么要有它：install-client 检测到既有安装会 **先清空整个安装根** 再铺产物 ——
// 对「重装一次」是对的（不先清空，旧版 engine.zip / 旧启动器会和新版混在一起），
// 但用户放在安装根里的东西（例如自己备份的 DeployFix.exe.bak178）也跟着没了，
// 而 --dry-run 的计划里一个字都没提（2026-12-04 真机踩到）。
//
// 这一型只回答两件事：**会删掉几项**、**其中哪些不是本次安装铺设的**。
type WipeNotice struct {
	// Entries 安装根里的条目总数（= 会被一起删掉的东西）。
	Entries int
	// Foreign 不是本安装器铺设的条目名（已排序）。
	Foreign []string
	// HasManifest 根里有没有 install.json（= 确实是我们装过的那份）。
	HasManifest bool
}

// Describe 把预演结果说成一句人话（空串 = 没什么可说的）。
//
// 措辞的三条纪律：① 说**清空整个安装根**，不说"清理"（后者听起来像只删我们自己的）；
// ② 指名道姓列出会被带走的**非本次安装**条目（用户认出自己的文件才会停手）；
// ③ 给出口（换 --root 或先自己挪走），别只说"会删"。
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

// wipeLine 把"这一步会删掉什么"说成一句（v0.56.183）。
//
// 缝为空（金标那份装配）时**不读盘**、退回老文案：那条路是参考实现的口径，多读一眼就改 calls。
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

// WipeNoticeFor 生产实现：读一眼安装根，数出"会被一起删掉"的条目。
//
// 只读，不挂闸门（§10.4 第 176 条：读一眼目录不改机器）。空根 / 读不到 ⇒ worth=false。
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

// isInstallerOwnedEntry 判断安装根里的这一项是不是**本安装器铺设的**。
//
// 判据刻意收窄到"我们一定会写的那些名字"：宁可多报一项（提醒用户），不能少报一项
// （少报 = 那个文件被无声删掉，正是这条缺陷本身）。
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

// clientRemoveInstallRoot clears the root one entry at a time.
//
// A compressed Windows root can fail inside os.RemoveAll / recursive
// Directory.Delete with ELOOP. Removing the children first keeps the same
// overwrite semantics and avoids that root-attribute failure.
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

// ClientPlanInstall 复刻 `plan_install`：干跑，说清楚会装到哪、装什么、验什么。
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
	// 覆盖安装这一档（v0.56.183）：**必须在这里说清楚会删掉什么**。
	// 老计划只描述"从零装"，用户在预演里看不到"整根清空" ⇒ 放在根里的备份被无声带走。
	// 缝为空（金标那份装配）= 不预演，多一次盘都不读（老路径零额外调用）。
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

// ClientInstallResult 复刻 `ClientInstallResult`（安装事实）。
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

// ToDict 复刻 `ClientInstallResult.to_dict()`（键序 = 参考实现的字面顺序）。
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

// ClientInstall 复刻 `client_installer.install`：把客户端产物装进用户目录（免管理员）。
// **失败即回滚**。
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

	// 参考实现那一行的次序是 `target.exists() and any(target.iterdir()) and not keep_root`
	// —— `keep_root` 在**最后**，所以即使 keep_root=True，前两处读机器**照样发生**
	// （`calls` 里看得见）。这里的形状必须与它同序。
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
				// v0.56.183：**同一句话要和 --dry-run 说的一致** —— 老文案「清理」听起来像只删我们
				// 自己的东西，而实际是整根清空（用户的备份会被一起带走）。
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

	// **回滚点**：从这里往下任何一步失败，都把整个安装根删掉（参考实现的 `except: rmtree`）。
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

	// **次序也是契约**（金标逐条对账）：参考实现是一个 dict 字面量，
	// `installed_at` 的 `strftime(gmtime())` 在**字典前部**求值，而 `files: _hash_files(...)`
	// 是**最后一项** —— 所以"读时钟"必须发生在"逐文件哈希"**之前**。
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
			// RefreshRelocated：装完就顺手把"用户自己挪进桌面子目录"的那条入口改指到
			// 本次装好的 exe（在册候选 ⑦）。参考实现没有这一步，是有意新增 ——
			// 所以它不是金标重放的路（那条路走零值）。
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

// firstOr 取第一个元素（空表 → fallback）。
func firstOr(items []string, fallback string) string {
	if len(items) == 0 {
		return fallback
	}
	return items[0]
}

// copyPayload 复刻 `_copy_payload`：把产物目录（`<name>` + `_internal/`）整棵复制进
// `<root>/app/`。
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
	Say func(string)
	// Desktop 对应 `desktop=True`：要不要在**桌面**放一个。
	Desktop bool
	// StartMenu 对应 `start_menu=True`：要不要在**开始菜单**放一个。
	StartMenu bool
	// RefreshRelocated 是 Go 侧**有意新增**的一步（不在参考实现里，见 `ClientMakeShortcut`
	// 的"一处有意新增"）：把用户**挪进桌面子目录**的那条入口**就地**改指到本次装好的 exe。
	//
	// 零值是 `false` —— 参考实现那份行为逐字不变（金标重放、`acceptance/43`/`66` 都走零值）；
	// 生产那两条路（`client install --shortcut` 与更新后的 `ensureClientEntry`）显式置真。
	RefreshRelocated bool
}

// shortcutLink 一条待建捷径（`_shortcut_paths()` 的一项）。
type shortcutLink struct {
	// Where 是"桌面" / "开始菜单"（进文案）。
	Where string
	// Link 是 `.lnk` 的完整路径（**安装根之外**）。
	Link string
}

// shortcutLinkName 快捷方式的名字（参考实现写死的那个，含中文全角括号）。
const shortcutLinkName = "妙手（DeployFix）.lnk"

// shortcutRelocatedWhere 是"就地刷新了一条被挪走的入口"进文案与返回值时用的名字。
const shortcutRelocatedWhere = "桌面（原位置）"

// shortcutWhereDesktop / shortcutWhereStartMenu 是两类入口的 canonical 位置名（进文案）。
const (
	shortcutWhereDesktop   = "桌面"
	shortcutWhereStartMenu = "开始菜单"
)

// FindAnyOf 复刻"桌面上**任意位置**有没有我们那条入口"：在 `deps.DesktopDir()` 的
// **整棵树**里找名字 == shortcutLinkName 的 `.lnk`（返回**已排序**的候选路径，
// 排序口径与 `rglobSorted` 一致）。
//
// # 为什么需要它（在册候选 ⑦：用户 2026-10-15 亲手报的"挪进子目录后再也刷不到"）
//
// `shortcutPaths` 只算「桌面根 + 开始菜单根」两个**固定**路径 ⇒ 用户一旦把那条 `.lnk`
// 拖进 `Desktop\工具\` 这类子目录，产品就再也看不见它，那条入口的目标永远停在搬走那天
// （实测它还指着 `D:\DeployFix` 的残留旧装 v0.56.85）；而用户整理桌面是天经地义的用法，
// 产品不该要求他搬回去。
//
// **判据是"名字"，不是"位置"**（与 `ClientUninstall` 同一口径：它删的也是清单里那几个
// 路径）：所以它只认产品自己写死的那个名字，桌面上别的 `.lnk` 一个都不碰 —— 也就是说
// 产品**永远不会**去改我们从没建过的那条。
//
// **为什么用已有的 `Rglob` 缝而不是递归 `IterDir`**：`Rglob` 在本层已经是注入面之一
// （金标与验收都在用），"多看一眼"不该顺手多开一个注入点（§10.4 第 176 条）。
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

// shortcutPaths 复刻 `_shortcut_paths()`：**(桌面, 开始菜单)** —— 顺序即优先级。
//
// 两个路径都先算出来（参考实现也是先调 `_shortcut_paths()` 再按开关过滤），
// 所以 `desktop=False` 时**仍然会问一次桌面目录**（那是它的调用次序）。
func shortcutPaths(deps Deps) ([]shortcutLink, []string) {
	notes := []string{}
	out := []shortcutLink{}
	if desktop := strings.TrimSpace(deps.DesktopDir()); desktop == "" {
		// **保守取值（记录在案）**：桌面目录问不出来时跳过并说一句，而不是拼一个相对路径。
		notes = append(notes, "拿不到桌面目录：跳过桌面（可手动把入口拖到桌面）")
	} else {
		out = append(out, shortcutLink{Where: shortcutWhereDesktop,
			Link: joinPath(desktop, shortcutLinkName)})
	}
	appData := strings.TrimSpace(deps.Environ("APPDATA"))
	if appData == "" {
		// **保守取值（记录在案）**：参考实现是 `Path(os.environ.get("APPDATA", ""))`，
		// 缺失时得到的是**相对路径** `Microsoft/Windows/Start Menu/Programs/…`
		// —— `makedirs` 会在**当前工作目录**里把它建出来。Go 侧宁可跳过也说一句，
		// 绝不往"用户碰巧所在的那个目录"里写东西。
		notes = append(notes, "没有 APPDATA：跳过开始菜单（参考实现会在当前目录里建一条相对路径）")
	} else {
		out = append(out, shortcutLink{Where: shortcutWhereStartMenu, Link: joinPath(appData, "Microsoft",
			"Windows", "Start Menu", "Programs", shortcutLinkName)})
	}
	return out, notes
}

// ClientMakeShortcut 复刻 `client_installer._make_shortcut`：建用户级快捷方式
// （**桌面**（默认要）+ 开始菜单），并且**回读 `.lnk` 的目标路径**校验 ——
// 只有目标确实指向装好的 exe 才算成功（绝不因为"文件存在"就报成功）。
//
// 参考实现那句"为什么以前没成功"的注释也照搬在这里：老代码只写开始菜单，而安装器界面
// 写的是「在**桌面**创建」—— 用户去桌面找当然没有。所以两份都建。
//
// **一处与参考实现不同的判定**（本轨有意为之，`src/**` 冻结 D52 ⇒ 写在这里备查）：
// 闸门关着时 `deps.ShortcutWrite` 回的是 `GateClosedError` —— 那种情况下**不吞**
// （参考实现对每个条目失败都是 `continue`），而是**原样上交**。理由：把"闸门没开"
// 说成"创建失败，可手动拖一个"会把人引到错的方向（§10.4 第 75 条：未做的要响亮）。
//
// **第二处有意新增**（在册候选 ⑦，2026-10-16，`opts.RefreshRelocated` 置真时生效）：
// 先扫**桌面整棵树**找产品自己那条入口；找到就**就地**改指到本次的 exe，
// 并且**跳过桌面根那条新建**。零值 `false` ⇒ 参考实现那份行为逐字不变。
func ClientMakeShortcut(deps Deps, target string, exe string, opts ClientShortcutOptions) ([]string, error) {
	say := opts.Say
	if say == nil {
		say = func(string) {}
	}
	if !isWindowsPlatform(deps) {
		say("非 Windows：跳过快捷方式（POSIX 上请自行软链或用桌面环境菜单）")
		return []string{}, nil
	}
	// **进门第一步**（与 `FindRuntime` 同形，§10.4 第 108 条）：捷径闸门关着时直接回
	// "未执行（闸门未开：…）"。为什么业务层也要拦一道：生产装配里**写盘闸门**通常也关着，
	// 那样 `MkdirAll` 会先失败、错误被参考实现那套 `continue` 吞成
	// "桌面快捷方式创建失败（GateClosedError）" —— 用户看到的是"失败"，
	// 而真相是"这一步没做"（§10.4 第 75 条：未做的要响亮、要点名环境变量）。
	if GateClosedShortcut(deps.GateEnv) {
		return nil, GateClosedError{Env: EnvAllowShortcut, What: "在桌面 / 开始菜单建快捷方式"}
	}
	// 参考实现那句 `shutil.which("powershell") or shutil.which("pwsh")` 是**短路**的：
	// `pwsh` 只在 powershell 找不到时才查一次（金标的 `calls` 里看得见）。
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

	// **有意新增的那一步**（`RefreshRelocated`，见选项注释与函数头）：
	// 先看桌面上**任意位置**有没有已经属于我们的那条入口。
	//
	// 判据只认产品自己写死的那个名字（`FindAnyOf`）⇒ "用户把 lnk 拖进子目录"这件事
	// 从"产品看不见"变成"产品照旧认得出"，而他整理桌面的习惯不必改；
	// 桌面上别人的 `.lnk` 一个都不碰。
	var relocated []string
	skipDesktopRoot := false
	if opts.RefreshRelocated && opts.Desktop {
		relocated = FindAnyOf(deps)
		for _, path := range relocated {
			say("发现被挪走的桌面入口（位置是你自己整理的）：" + path)
		}
		if len(relocated) > 0 {
			// **一处有意的取舍**（2026-10-16 用户拍板）：桌面上已经有我们那条入口
			// （只是不在根上）时，**不再**往桌面根新建第二条 —— 否则每次更新都给用户
			// 桌面再加一个图标，而"把它挪走"这个动作本身就是在说"我不想它在那儿"。
			skipDesktopRoot = true
		}
	}

	// writeLink 是"建一条 + 回读校验"那一段（主循环与就地刷新**共用同一份判据**：
	// 退出码 / 文件在不在 / 回读目标对不对，一样都不能省）。
	//
	// 第二个返回值**只**承载"闸门没开"（`GateClosedError`）—— 调用方要把它**原样上交**
	// （见函数头注释），其余失败都已经 say 过一句、按"跳过这条"处理。
	writeLink := func(where string, link string) (bool, error) {
		if err := deps.FS.MkdirAll(parentOf(link)); err != nil {
			// 闸门关着**不吞**（同上）：那是"这一步没做"，不是"试过了但失败"。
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
			// 闸门关着**不吞**：那是一句"这一步没做"，不是"试过了但失败"。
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
			// 文件在、目标不对 —— 这种"看着成功其实打不开"的必须说出来。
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
	// 就地刷新被挪走的那条：写的是**同一个路径**（位置一个字节都不动），
	// 只是把它改指到本次装好的 exe。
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

// hasPathPart 复刻 `part in Path(p).parts`（按 `/` 切；`.` 与空段不算）。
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

// firstPathPart 复刻 `Path(p).parts[0]`。
func firstPathPart(path string) string {
	for _, item := range strings.Split(path, "/") {
		if item == "" || item == "." {
			continue
		}
		return item
	}
	return ""
}

// clientWriteLaunchers 复刻 `_write_launchers`：生成用户可见的入口
// （Windows 是 `.cmd` + `.vbs`，POSIX 是 `deployfix`）。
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

// clientWriteUninstallScript 复刻 `_write_uninstall_script`：
// **谁能执行卸载就让谁执行**（见 `texts.go` 的 `RUNNER_FROZEN` / `RUNNER_SOURCE` 说明）。
//
// v0.37.0 修的真 bug：冻结产物安装时（用户正常路径）这里以前一律写
// `"<冻结 exe>" -m deployfix.client_installer uninstall` —— 冻结产物**忽略 `-m`**，
// 于是"卸载"什么都不做、退出码还是 0（**假成功**）。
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

// ClientVerifyInstall 复刻 `client_installer.verify_install`：用**装好的产物**在干净环境里
// 跑 `version` + `templates --json`（后者证明数据文件跟着进包了）。
//
// `run` 非 nil 时整条换掉子进程原语（金标/验收注入假件用）；nil → `runClean`。
func ClientVerifyInstall(deps Deps, root string, timeout int,
	run func(exe string, args []string, timeout int) (int, string)) (bool, string) {
	// 闸门关着时**进门第一步**如实回"未执行"（不是"找不到已安装的程序" /
	// "自检失败"那个形状 —— 自检要起子进程，关着时一个进程都不起）。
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

// looksLikeTemplates 复刻 `_looks_like_templates`：输出里从第一个 `[` 起能解析成
// 长度 ≥ 2 的数组。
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

// runClean 复刻 `_run_clean`：干净环境跑产物 —— **不继承 VIRTUAL_ENV/PYTHONPATH/PYTHONHOME**
// （证明它真的自带一切）。
func runClean(deps Deps, exe string, args []string, timeout int) (int, string) {
	env := []string{
		"PATH=" + deps.Environ("PATH"),
		"HOME=" + envOr(deps.Environ("HOME"), deps.HomeDir()),
		"DEPLOYFIX_NO_UPDATE_CHECK=1",
		"PYTHONNOUSERSITE=1",
		"PYTHONDONTWRITEBYTECODE=1",
	}
	if deps.OSName() == "nt" { // Windows 上产物需要 SYSTEMROOT 才能起来
		// 参考实现里 `tempfile.gettempdir()` 是 `os.environ.get` 的**默认值**，
		// 而 Python 会**先把实参求值**再调用 —— 所以它**总是**被求值一次。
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

// findInstalledExe 复刻 `_find_installed_exe`。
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

// installedVersion 复刻 `_installed_version`：从 `DeployFix version` 的输出里取版本号。
//
// 实测（v0.18.0）：输出是 `妙手（DeployFix）v0.16.0` —— 版本号**粘在中文字符串尾部**，
// 按空格切词拿不到，所以用正则取**最后一个** `数字.数字[.数字…]` 片段。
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

// ClientReadManifest 复刻 `client_installer.read_manifest`。
//
// v0.56.43（真机踩到）：**必须容忍 UTF-8 BOM** —— 其它工具（PowerShell 的
// `Set-Content -Encoding utf8`、记事本另存）写出来的 JSON 常带 BOM，而
// `encoding="utf-8"` 下 `json.loads` 会直接抛 → 清单变 None → 更新时报
// 「没有安装记录」：用户的安装明明好好的，却更新不了。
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

// stripBOM 复刻 `encoding="utf-8-sig"`（只剥开头那一个 U+FEFF）。
func stripBOM(text string) string { return strings.TrimPrefix(text, "\uFEFF") }

// ClientStatus 复刻 `client_installer.status`：装没装、版本、文件数、被改过的文件数。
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

// filesLen 复刻 `len(files)`（`files` 可能是空对象 / null）。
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

// ClientUninstall 复刻 `client_installer.uninstall`：删安装目录（含快捷方式）；
// `purge=true` 才删数据目录。
//
// **删不干净的那部分交给 `uninstall.sh` / `uninstall.cmd` 收尾**（v0.37.0）：
// 卸载命令往往就是被装的那份 exe 在跑，它删不掉自己正在用的文件（Windows）
// 或会让 PyInstaller 的 bootloader 报"自己的目录没了"（POSIX，退出码变 1）。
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
		// 顺手清掉 ARP 条目（参考实现是 `contextlib.suppress(Exception)`：
		// 那一步本来就是尽力而为）。真实现由**调用方装配注入**（`win.System` 的
		// `wireParentUnregisterARP`；父层直接 import `internal/install/win` 会成环）；
		// 没被注入时这里收到的是**响亮**的"装配缺省"，只是被这一句吞掉 ——
		// 绝不假装做过（见 `notmigrated.go` 里 `win_setup.unregister_arp` 那条的 Why）。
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

// uninstallScriptName 复刻 `_uninstall_script_name`。
func uninstallScriptName(deps Deps) string {
	if isWindowsPlatform(deps) {
		return UninstallCMDName
	}
	return UninstallSHName
}

// heldPayloadDir 复刻 `_held_payload_dir`：本进程是不是正从 `target` 里跑？
// （是的话返回那份 `app/` 目录 —— 它就是"删不掉自己"的那一半。）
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

// clientIterFiles 复刻 `_iter_files`（生成器：`is_file` 与后续动作交错记账）。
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

// clientInstallFiles 复刻 `_install_files`：这次安装**自己的**文件
// （跳过 `app.old-*` 与 `.update/`）。
//
// **它是"先物化、再逐个处理"**（列表推导）：`is_file` 全部先记，后面的 `stat`/`open`
// 再逐文件记 —— 与 engine 那份生成器的交错次序**不同**，金标逐条对账。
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

// clientHashFiles 复刻 `_hash_files`：清单里的"装了什么"（相对路径 → sha256）。
//
// **跳过不属于这次安装的东西**（v0.34.0）：`app.old-*`（更新器改名让位的上一代，
// 马上会被清掉）与 `.update/`（更新器准备的"退出后替换"载荷）—— 它们的哈希记进清单
// 只会让 `status` 事后报一堆"被改过的文件"（其实是它们已经不在了）。
//
// **v0.56.94 起还跳过两样东西**：清单自身（`install.json`）与安装根里的引擎分发包
// （`engine.zip`）。**这两条都是与参考实现的有意分歧**（参考实现这一侧两条都没有）。
//
// ① 为什么必须跳清单自身：更新走 `keep_root=True`（见 `ClientInstallOptions.KeepRoot`
// 的注释），那条路**不清安装根** ⇒ 算哈希时**上一代的 `install.json` 还在盘上**，
// 它会被记进 `files`，随后新清单又覆盖它 ⇒ 那份哈希**永远对不上**，`status` 从此每次
// 都冤枉用户。用产品自己的命令就能复现：装 0.56.91 → `update --from <0.56.93 zip>`
// → `status` 报 `install.json` 被改过。引擎侧**早就有这一条**
// （`installer._hash_files` 的 `if item.name in (MANIFEST_NAME,): continue`，
// Go 侧对应 `engineHashFiles`）—— 客户端的这一段是漏的。
//
// ② 为什么必须跳 `engine.zip`：它**不是这次安装铺下来的文件**，而是**装机之后**才被
// 放到安装根里的**用户可维护载荷**（Windows 装机脚本 / 向导才拷它；`win_setup` 的
// 提示原话是「要远程部署就把 engine.zip 放到安装根」）。同一条 `keep_root` 机制下：
// 上一代那份 `engine.zip` 还在盘上 ⇒ 被记进 `files` ⇒ 而装机脚本紧接着用新版覆盖它
// ⇒ 用户什么都没改，`status` 却报「engine.zip 被改过」。
//
// 这两样只从 `files` 表（因而也只从由它推出来的 `file_count`）里去掉；
// **`size_bytes` 不动** —— 它走的是不跳东西的 `clientTotalSize`，引擎侧同样是
// 「`_hash_files` 跳清单、`_iter_files` 不跳」这个不对称，不在这里单方面改口径。
//
// `is_file` 这一步**仍然记**（跳过发生在读内容之前）—— 与引擎侧逐条对账的记账次序一致。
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

// clientTotalSize 复刻 `sum(p.stat().st_size for p in _install_files(root))`：
// `_install_files` 先物化（`is_file` 全记），然后逐文件 `stat`。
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

// bundleVersion 复刻 `_bundle_version`：产物清单里的版本（`client-bundle.json`，
// 铺开时一起复制过来了）。
//
// 读不出 / 解析不了就**跳到下一个**（参考实现把 `suppress` 放在循环体里）。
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
