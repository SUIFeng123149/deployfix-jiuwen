package install

import (
	"path/filepath"
	"strings"
	"time"

	"deployfix/src/internal/artifacts"
	"deployfix/src/internal/hostpath"
	"deployfix/src/internal/proc"
)

// 这一份是**注入面 + 装配入口**（`Deps` 的 18 个注入点）与**复用点的薄封装**。
//
// 为什么这一层需要这么多缝（§10.4 第 138 条：参考实现把什么当参数传进来 / 模块级原语
// 是哪些，那就是几条缝并成一条就是判据分叉）：
//
//	installer.py / client_installer.py 是**唯一一层直接操纵用户机器**的代码 ——
//	它读环境、读平台、读时钟、起子进程、解 zip、写用户目录、删目录。金标要把这一层
//	冻住，就必须让"读机器 / 写机器 / 起子进程"这三类动作**全都可替换**，
//	否则跑一次 regen 就会在这台机器上真装一遍东西。

// ── 注入面用到的值类型 ──────────────────────────────────────────────────────

// RunResult 是一次子进程的结局（对应 `subprocess.CompletedProcess` 的 stdout / stderr 文本）。
type RunResult struct {
	Code   int
	Stdout string
	Stderr string
}

// RunOptions 是调用子进程时**参考实现真的传了**的那几个选项。
//
// 为什么显式列出来（§10.4 第 136 条）：`subprocess.run` 可传的选项很多，而参考实现只传了
// `timeout` / `env` / 以及 `hidden_kwargs()`（Windows 的"别分配控制台"）。把它们摆出来
// 能让"我们没多传也没少传"一眼可查。
type RunOptions struct {
	// TimeoutSeconds 是超时（秒；0 = 不超时，对应 Python 的 `None`）。
	TimeoutSeconds int
	// Env 是**完整环境**（nil = 继承）。参考实现在自检那两处传了它
	// （"干净环境"是自检判据的一部分）。
	Env []string
	// HiddenConsole 复刻 `proc.hidden_kwargs()`（Windows 上不弹控制台窗口）。
	HiddenConsole bool
}

// RunFunc 是子进程原语（对应 `subprocess.run(argv, capture_output=True, text=True,
// errors="replace", timeout=…, env=…, check=False, **hidden_kwargs())`）。
// **生产实现挂子进程闸门**。
type RunFunc func(argv []string, options RunOptions) (*RunResult, error)

// ZIPEntry 是 zip 里的一个条目（只取参考实现用到的那三项）。
type ZIPEntry struct {
	// Filename 是包里的路径（`ZipInfo.filename`）。
	Filename string
	// IsDir 是 `ZipInfo.is_dir()`。
	IsDir bool
	// ExternalAttr 是 `ZipInfo.external_attr` —— **权限位就在它的高 16 位**
	// （`(external_attr >> 16) & 0o777`）。`zipfile.extractall` 不还原权限位，
	// 所以参考实现自己 chmod（v0.14.3 踩过：Linux 上摊出来的可执行文件没有 +x）。
	ExternalAttr uint32
}

// ZIPArchive 是 zip 读取原语（对应 `zipfile.ZipFile`）。
//
// **两次记账**（与 regen 侧逐条对齐）：
//
//	Infolist → `{"zip": <包路径>}`（= Python 侧构造 `ZipFile` 那一次）；
//	Read     → `{"zip_open": <条目名>}`（= `zf.open(info)` 那一次）。
type ZIPArchive interface {
	// Infolist 复刻 `zipfile.ZipFile(path).infolist()`。
	Infolist(archive string) ([]ZIPEntry, error)
	// Read 复刻 `zf.open(info)` 之后把这一条读出来。
	Read(archive string, filename string) ([]byte, error)
}

// FileSystem 是这一层用到的"读机器 / 写机器"原语。
//
// **读面**：`IsFile` / `IsDir` / `Exists` / `StatSize` / `ReadBytes` / `ReadText` /
// `IterDir` / `Rglob` / `Resolve` / `Access` / `SHA256Stream`；
// **写面**：`WriteText` / `WriteStream` / `MkdirAll` / `Chmod` / `CopyFile` /
// `Remove` / `RemoveAll`（生产实现**写面全部挂写闸门**）。
type FileSystem interface {
	// IsFile `Path(p).is_file()`。
	IsFile(path string) bool
	// IsDir `Path(p).is_dir()`。
	IsDir(path string) bool
	// Exists `Path(p).exists()`。
	Exists(path string) bool
	// StatSize `Path(p).stat().st_size`。
	StatSize(path string) (int64, bool)
	// ReadBytes `Path(p).read_bytes()`（engine installer 的 `_hash_files` 用它）。
	ReadBytes(path string) ([]byte, error)
	// ReadText `Path(p).read_text(encoding=…)` —— **BOM 由调用方按需剥**
	// （engine installer 用 `utf-8`、client installer 用 `utf-8-sig`，是两种判据）。
	ReadText(path string) (string, error)
	// SHA256Stream 复刻 `_sha256(path)`：`path.open("rb")` + 分块读。
	// **两次记账**（`open` + `read`），与 client installer 的 `_sha256` 对齐。
	SHA256Stream(path string) (string, error)
	// WriteText `Path(p).write_text(text, encoding="utf-8", newline=…)`。
	//
	// 换行翻译由**调用方**做完（`\r\n` 那条由文本构造器直接给）——
	// 参考实现用 `newline=` 参数，`write_text` 的**参数不进契约**（Go 没有它），
	// 只有最终字节进契约（`calls` 里记的是翻译之后的文本）。
	WriteText(path string, text string) error
	// WriteStream 复刻 zip 解包那一步：`dest.open("wb")` + `shutil.copyfileobj(src, out)`。
	// **两次记账**（`open(path,"wb")` 然后 `copyfileobj`）。
	WriteStream(path string, data []byte) error
	// MkdirAll `Path(p).mkdir(parents=True, exist_ok=True)`（写面）。
	MkdirAll(path string) error
	// Chmod `Path(p).chmod(mode)`（写面）。
	Chmod(path string, mode uint32) error
	// CopyFile `shutil.copy2(src, dst)`（写面）。
	CopyFile(source string, target string) error
	// Remove `Path(p).unlink(missing_ok=True)`（写面）。
	Remove(path string) error
	// RemoveAll `shutil.rmtree(p, ignore_errors=…)`（写面）。
	RemoveAll(path string) error
	// IterDir 复刻 `target.iterdir()`（**已排序**：Go 侧归一到字典序，
	// 参考实现的 `any(...)` / `sorted(...)` 两种用法在"非空"这个判据上等价）。
	IterDir(path string) ([]string, error)
	// Resolve `Path(p).resolve()`（词法：消 `.` / `..`；**不解析符号链接**）。
	Resolve(path string) string
	// Rglob 复刻 `sorted(root.rglob(pattern))`（返回**已排序**的候选路径）。
	Rglob(root string, pattern string) []string
	// Access 复刻 `os.access(p, os.X_OK)`。
	Access(path string) bool
}

// ShortcutRequest 是"写一条 `.lnk`"的输入（对应 `_make_shortcut` 里那次
// `subprocess.run([powershell, "-NoProfile", "-NonInteractive", "-Command", script], …)`）。
type ShortcutRequest struct {
	// Where 是"桌面" / "开始菜单"（**只进文案**：参考实现那句 `f"✓ {where}快捷方式：{link}"`）。
	Where string
	// Link 是要写的 `.lnk` 路径（**安装根之外**）。
	Link string
	// Exe 是快捷方式的目标（`$sc.TargetPath`，也是回读校验要对比的那个值）。
	Exe string
	// Target 是工作目录（`$sc.WorkingDirectory` = 安装根）。
	Target string
	// PowerShell 是 `which` 找到的解释器（`powershell` 优先、`pwsh` 兜底）。
	PowerShell string
}

// ShortcutResult 是一次写捷径的结局。
type ShortcutResult struct {
	// Code 是那次 powershell 的退出码（`proc.returncode`）。
	Code int
	// Resolved 是**回读**到的目标路径（`(proc.stdout or "").strip().splitlines()[-1].strip()`；
	// 空输出 → 空串）—— "文件在不在"与"目标对不对"是两件事，后者只能靠回读。
	Resolved string
}

// ShortcutWriteFunc 是**建捷径原语**（本层唯一一处"写到安装根之外"的动作）。
//
// **生产实现挂两道闸门**（详见 `shortcut.go` 与 `gates.go` 的文件头）：
//
//	① `DEPLOYFIX_INSTALL_ALLOW_SHORTCUT` —— 桌面/开始菜单与安装根是**两种机器状态**；
//	② `DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS` —— 写动作发生在 powershell 子进程里面。
type ShortcutWriteFunc func(request ShortcutRequest) (ShortcutResult, error)

// Deps 是这一层的注入面（**20 个注入点**）。
//
// 每一条都对应参考实现里一个"读机器 / 写机器 / 起子进程 / 读时钟"的
// 模块级名字或函数参数。**Require() 逐项点名**（§10.4 第 69 条）。
type Deps struct {
	// FS 读 / 写这台机器（写面**生产实现挂写闸门**）。
	FS FileSystem
	// ZIP 解 zip（`zipfile.ZipFile`）。
	ZIP ZIPArchive
	// Run 子进程原语（`subprocess.run`；**生产实现挂子进程闸门**）。
	Run RunFunc
	// Which `shutil.which(name)`（找 `python3.12` / `uv` / `powershell`）。
	Which func(name string) string
	// Environ 读环境（`os.environ.get`：`HOME` / `LOCALAPPDATA` / `XDG_DATA_HOME` /
	// `DEPLOYFIX_INSTALL_ROOT` / `DEPLOYFIX_HOME` / `DEPLOYFIX_PYTHON` / `PATH` /
	// `SYSTEMROOT` / `USERPROFILE` / `TEMP` / `APPDATA`）。
	Environ func(name string) string
	// HomeDir 复刻 `Path.home()`（`HOME` 缺失时的兜底 —— 单独一条缝，
	// 否则金标会跟着"跑 regen 那台机器"变）。
	HomeDir func() string
	// Platform 复刻 `sys.platform`（`win32` / `darwin` / `linux`）。
	Platform func() string
	// OSName 复刻 `os.name`（`nt` / `posix`）—— 与 `sys.platform` **不是同一条缝**
	// （参考实现的判定是 `platform.startswith("win") or os.name == "nt"`）。
	OSName func() string
	// Executable 复刻 `sys.executable`（卸载脚本里写"用谁来执行卸载"）。
	Executable func() string
	// Frozen 复刻 `getattr(sys, "frozen", False)`（冻结产物**忽略 `-m`**，
	// 所以"谁来执行卸载"要分两条路 —— v0.37.0 修的那个假成功 bug）。
	Frozen func() bool
	// TempDir 复刻 `tempfile.gettempdir()`（`_run_clean` 给 Windows 产物传 TEMP/TMP）。
	TempDir func() string
	// Mkdtemp 复刻 `tempfile.mkdtemp(prefix=…)`（zip 源先摊到临时目录）。
	Mkdtemp func(prefix string) (string, error)
	// GMTime / Strftime 复刻 `time.gmtime()` + `time.strftime(fmt, …)`
	// （`installed_at` 的 `"%Y-%m-%dT%H:%M:%SZ"`）。
	// **两个分开的注入点**（§10.4 第 138 条：参考实现里是两处调用）。
	GMTime   func() time.Time
	Strftime func(format string, moment time.Time) string
	// PlatformKey 复刻 `artifacts.platform_key()`（复用 `internal/artifacts` 那一份词表）。
	PlatformKey func() string
	// UnregisterARP 复刻 `win_setup.unregister_arp()`（Windows 卸载时顺手清 ARP 条目）。
	//
	// **它不是注册表写入**：`unregister_arp` 删的是 HKCU 下**我们自己**写过的卸载条目
	// （D4：优先免提权路径）；不迁移那半边（`win_setup`）时，这条缝的生产实现
	// **如实回 `NotMigratedError`**，调用点照参考实现 `contextlib.suppress(Exception)`
	// 的口径吞掉它（那一步本来就是尽力而为）—— 绝不假装做过（见 `notmigrated.go`）。
	UnregisterARP func() error
	// ErrorType 复刻 `type(exc).__name__`（**只用在会展示给用户的文案里**）。
	// 生产实现给 Go 侧最接近的归类名；金标注入参考实现真正会给出的那个类名。
	ErrorType func(err error) string
	// GateEnv 读闸门环境（生产 = `os.Getenv`；单测/验收传"全空"以**只跑闸门关着的那条路**）。
	GateEnv func(string) string
	// DesktopDir 复刻 `client_installer.desktop_dir()`：用户桌面目录。
	//
	// **为什么要 API 而不是拼 `%USERPROFILE%\Desktop`**：中文 Windows、OneDrive 备份、
	// 组策略重定向都会让桌面目录换位置，拼字符串必然在那些机器上写错地方
	// （参考实现用的是 Windows 已知文件夹 API `SHGetKnownFolderPath`）。
	//
	// **它是一条只读原语 ⇒ 不挂闸门**（§10.4 第 176 条：先数原语再定闸门数；
	// 读一个"桌面在哪"与"往桌面上写东西"是两件事，后者才是那道 `…_ALLOW_SHORTCUT`）。
	// 也正因为它是注入点，真机判据才可以用**临时目录当桌面**跑（不碰用户的真桌面）。
	DesktopDir func() string
	// ShortcutWrite 建一条 `.lnk`（**本层唯一一处越界写**，生产实现挂两道闸门）。
	ShortcutWrite ShortcutWriteFunc
	// BundleForm 读分发包的**形态**（第十七条轨道：`bundle.json` 的 runtime / platforms /
	// entrypoints）。第二个返回值 = "这个装配认不认形态"。
	//
	// **为什么它是一条可空缝**：参考实现里没有"形态"这回事（引擎包只有 Python 一种），
	// 而金标重放的就是参考实现那一份、逐条对账 `calls` —— 在业务代码里"提前读一眼清单"
	// 会凭空多出调用，金标当场红（第一版就是这么红的）。**缝为空 = 不认形态 ⇒ 老路径
	// 一个调用都不多做**；生产装配（`System`）永远接上它。
	BundleForm func(bundle string) (BundleForm, bool)
	// WipeNotice 预演**覆盖安装会删掉什么**（v0.56.183，用户 2026-12-04 报的缺陷）：
	// 查「开始菜单和工具文件夹中的妙手还指向 .178」时发现，install-client 检测到既有安装会
	// **先清空整个安装根** —— 用户放在根里的备份（DeployFix.exe.bak178）被一并删掉，
	// 而 --dry-run 的计划里一个字都没提。
	//
	// 第二个返回值 = "有没有值得提醒的东西"（false ⇒ 调用方不要多打一行）。
	//
	// **为什么它也是一条可空缝**（与 BundleForm 同族）：金标重放的是 Python 参考实现那一份、
	// 逐条对账 calls，而参考实现没有这个预演 —— 业务代码里"多读一眼目标目录"会凭空多出
	// exists/iterdir 调用，金标当场红。**缝为空 = 不预演 ⇒ 老路径一个调用都不多做**；
	// 生产装配（System）永远接上它。
	WipeNotice func(target string) (WipeNotice, bool)
}

// Require 断言每一个注入点都接上了 —— 缺哪个就点哪个的名。
//
// **必须逐项写 `== nil`**，不能装进 `any` 再判空（§10.4 第 69 条：
// 值类型装箱进 `any` 之后永远不等于 nil）。
func (d Deps) Require() Deps {
	missing := []string{}
	add := func(absent bool, name string) {
		if absent {
			missing = append(missing, name)
		}
	}
	add(d.FS == nil, "FS")
	add(d.ZIP == nil, "ZIP")
	add(d.Run == nil, "Run")
	add(d.Which == nil, "Which")
	add(d.Environ == nil, "Environ")
	add(d.HomeDir == nil, "HomeDir")
	add(d.Platform == nil, "Platform")
	add(d.OSName == nil, "OSName")
	add(d.Executable == nil, "Executable")
	add(d.Frozen == nil, "Frozen")
	add(d.TempDir == nil, "TempDir")
	add(d.Mkdtemp == nil, "Mkdtemp")
	add(d.GMTime == nil, "GMTime")
	add(d.Strftime == nil, "Strftime")
	add(d.PlatformKey == nil, "PlatformKey")
	add(d.UnregisterARP == nil, "UnregisterARP")
	add(d.ErrorType == nil, "ErrorType")
	add(d.GateEnv == nil, "GateEnv")
	add(d.DesktopDir == nil, "DesktopDir")
	add(d.ShortcutWrite == nil, "ShortcutWrite")
	add(d.BundleForm == nil, "BundleForm")
	add(d.WipeNotice == nil, "WipeNotice")
	if len(missing) > 0 {
		panic("install: Deps 装配不全，缺：" + strings.Join(missing, "、") +
			"（缺 FS 装不进去也卸不干净、缺 ZIP 解不开分发包、缺 Run 探不出运行时也做不了装后自检、" +
			"缺 Which 找不到 Python 会直接报「没有可用解释器」、" +
			"缺 Environ 认不出装到哪 / 找不到 HOME、" +
			"缺 HomeDir 会在 HOME 缺失时算出错误位置、" +
			"缺 Platform/OSName 会在错误的平台分支上装、" +
			"缺 Executable/Frozen 卸载脚本会写出「假成功」的那条命令（v0.37.0 真 bug）、" +
			"缺 TempDir/Mkdtemp 摊不开 zip 源、缺 GMTime/Strftime 清单时间戳会错、" +
			"缺 PlatformKey 会拿一个空平台键写进清单、" +
			"缺 UnregisterARP 会在 Windows 上留下我们自己的卸载条目、" +
			"缺 ErrorType 用户看到的失败原因会变成 Go 的 error 文本、" +
			"缺 GateEnv 闸门判定失效、" +
			"缺 DesktopDir 会把快捷方式写到拼出来的错目录（OneDrive / 中文 Windows / 组策略重定向）、" +
			"缺 ShortcutWrite 会把「建捷径」这一步静默变成什么都没做 —— 全是假结论）")
	}
	return d
}

// InjectionPointCount 是 `Deps` 的注入点个数（装配守卫用它钉"别悄悄少一个"）。
//
// 18 → **20**（第十二批 V 轨）：`DesktopDir`（读"桌面在哪"）+ `ShortcutWrite`
// （本层唯一一处越界写）。**没有第二条**：uv 自举复用已有的 `Run`/`Which`
// （起子进程那一步已经在注入面里了，为它加一条缝就是造第二条判据）。
//
// 20 → **21**（第十七条轨道）：`BundleForm`（读分发包的**形态**）。它为**一条明确纪律**而存在 ——
// "提前读一眼清单"给参考实现那条路凭空加调用，而金标逐条对账 `calls` ⇒ 形态判定只能走缝
// （空缝 = 不认形态 = 老路径零额外调用）。
//
// 21 → **22**（v0.56.183）：WipeNotice（覆盖安装会删掉什么 —— 它必须能在 --dry-run 里说清，
// 而参考实现没有这一步；同一条纪律：业务代码里多读一眼就会改 calls，所以只能走缝）。
func InjectionPointCount() int { return 22 }

// ── 复用点的薄封装（**判据只有那一份**）────────────────────────────────────

// joinPath 复刻 `Path(base) / name / …`（先按宿主编、再归一成 posix）。
//
// **为什么归一成 posix**：这一层的路径会**进契约**（`calls` 里的每一次读写、
// `install.json` 的 `root`/`exe`/`files` 键），金标在 Linux 上生成、也要能在 Windows 上重放
// —— 所以边界上统一用 `/`（§10.4 第 123 条）。
func joinPath(base string, names ...string) string {
	out := base
	for _, name := range names {
		out = hostpath.Concat(out, name)
	}
	return hostpath.AsPosix(out)
}

// expandUserFor 复刻 `Path(p).expanduser()`。
//
// **`~` 用注入的 home 展开**（`Environ("HOME")` > `HomeDir()`），不是 `config.ExpandUser`
// 那份"读本机真 HOME"的实现 —— 因为这条缝会被金标/验收整体替换，
// 而 `~` 展开的结果会**进契约**（安装根路径）。词法仍收口在 `internal/hostpath`。
func expandUserFor(deps Deps, path string) string {
	home := deps.Environ("HOME")
	if home == "" {
		home = deps.HomeDir()
	}
	return hostpath.AsPosix(hostpath.ExpandUser(strings.TrimSpace(path), home))
}

// baseNameOf 取最后一段（`Path(p).name`）。
func baseNameOf(path string) string { return hostpath.Name(path) }

// parentOf 取父目录（`Path(p).parent`）。
func parentOf(path string) string { return hostpath.AsPosix(hostpath.Parent(path)) }

// posix 是宿主路径的**契约形态**（`Path.as_posix()`）。
func posix(path string) string { return hostpath.AsPosix(path) }

// relativeTo 复刻 `Path(p).relative_to(root)`（**纯词法**，不记任何账）。
func relativeTo(path string, root string) string {
	return hostpath.AsPosix(hostpath.RelativeTo(path, root))
}

// isRelativeToPath 复刻 `Path(p).relative_to(root)` **不抛异常**的那半边判定
// （词法收口到 `internal/hostpath`）。
func isRelativeToPath(path string, root string) bool { return hostpath.IsRelativeTo(path, root) }

// rglobSorted 复刻 `sorted(root.rglob(pattern))`。
//
// **为什么业务层还要排一次**（文件头口径 ④）：假文件系统的 `rglob` 返回的是用例
// 声明的顺序（真 `pathlib.Path.rglob` 是 OS 顺序，不可控），而参考实现在
// `_iter_files` / `_copy_payload` / `_extract_bundle` / `_find_installed_exe`
// 这几处**自己带了 `sorted`** —— 所以"排序"这件事必须落在业务层，
// 不能指望文件系统实现（那是 §10.4 第 137 条：复刻 `sorted()` 的那一层不能是假件）。
func rglobSorted(deps Deps, root string, pattern string) []string {
	out := append([]string{}, deps.FS.Rglob(root, pattern)...)
	sortStrings(out)
	return out
}

// pathPartCount 复刻 `len(Path(p).parts)`（判定"安装根过浅"用它）。
// 与 Python 对齐的两处：`/a/b` → 3（`('/', 'a', 'b')`）、`C:/a/b` → 3（`('C:\\', 'a', 'b')`）
// —— 也就是"根 / drive 算一段，其余每级一段"。
func pathPartCount(path string) int {
	normalized := hostpath.Str(path)
	if normalized == "" || normalized == "." {
		return 0
	}
	volume := ""
	rest := normalized
	if len(normalized) >= 2 && normalized[1] == ':' {
		volume = normalized[:2]
		rest = normalized[2:]
	}
	count := 0
	if volume != "" {
		count++
	}
	rooted := strings.HasPrefix(rest, "/") || strings.HasPrefix(rest, `\`)
	if rooted {
		count++
	}
	for _, part := range strings.FieldsFunc(rest, func(r rune) bool {
		return r == '/' || r == '\\'
	}) {
		if part == "" || part == "." {
			continue
		}
		count++
	}
	return count
}

// platformCandidates 复用 `internal/artifacts` 的平台词表（**只有那一份**）。
func platformCandidates(key string) []string { return artifacts.PlatformCandidates(key) }

// platformKeyOf 复用 `internal/artifacts.PlatformKey`（**只有那一份**词表）。
func platformKeyOf(system string, machine string) string {
	return artifacts.PlatformKey(system, machine)
}

// pyPlatformName 把 Go 的系统名折算成 Python `sys.platform` 会给的那个串。
func pyPlatformName(systemName string) string {
	switch strings.ToLower(strings.TrimSpace(systemName)) {
	case "windows", "win32", "win":
		return "win32"
	case "darwin", "macos", "mac":
		return "darwin"
	case "linux":
		return "linux"
	}
	return systemName
}

// isWindowsPlatform 复刻参考实现里那句
// `(sys.platform or "").lower().startswith("win") or os.name == "nt"`。
func isWindowsPlatform(deps Deps) bool {
	return strings.HasPrefix(strings.ToLower(deps.Platform()), "win") || deps.OSName() == "nt"
}

// runText 复刻 `subprocess.run(argv, capture_output=True, text=True, errors="replace", …)`
// 的返回形状（**子进程唯一入口**在 `internal/proc`）。
func runText(argv []string, options RunOptions) (*RunResult, error) {
	opts := proc.Options{
		Env:        options.Env,
		Check:      false,
		ShowWindow: !options.HiddenConsole,
	}
	if options.TimeoutSeconds > 0 {
		opts.Timeout = time.Duration(options.TimeoutSeconds) * time.Second
	}
	result, err := proc.RunText(argv, opts)
	if err != nil {
		return nil, err
	}
	return &RunResult{Code: result.ReturnCode, Stdout: result.Stdout, Stderr: result.Stderr}, nil
}

// StrftimeC 是 Go 版的 `strftime`：只支持参考实现用到的那一个格式串
// （`"%Y-%m-%dT%H:%M:%SZ"` —— `install.json` 的 `installed_at`，**跨进程契约**）。
func StrftimeC(format string, moment time.Time) string {
	utc := moment.UTC()
	switch format {
	case "%Y-%m-%dT%H:%M:%SZ":
		return utc.Format("2006-01-02T15:04:05") + "Z"
	}
	return moment.Format(format)
}

// osPathSep 复刻 `os.pathsep`（由 `os.name` 派生，**不是**一条独立的读机器缝）。
func osPathSep(osName string) string {
	if osName == "nt" {
		return ";"
	}
	return ":"
}

// normcasePath 复刻 `os.path.normcase`：Windows 上折小写 + 把 `/` 换成 `\`；
// POSIX 上原样返回（`posixpath.normcase` 就是恒等）。
//
// 用在快捷方式的**回读校验**上（`⚠ 目标不对`那一句）：大小写与分隔符的差异不该被
// 报成"目标错了"，而真正的差异（另一个路径）必须报出来。
func normcasePath(path string) string {
	if filepath.Separator == '\\' {
		return strings.ToLower(strings.ReplaceAll(path, "/", `\`))
	}
	return path
}
