package win

import (
	"strings"

	"deployfix/src/internal/install"
	"deployfix/src/internal/pyjson"
)

// 这一份是**注入面 + 装配入口**（`Deps` 的 29 个注入点）。
//
// 为什么这一层需要这么多缝（§10.4 第 138 条：参考实现把什么当参数传进来 / 模块级原语
// 是哪些，那就是几条缝并成一条就是判据分叉）：
//
//	`win_installer.py`（478 行）与 `win_setup.py`（628 行）是**唯一一段会被当成
//	「用户机器上的安装程序」**的代码 —— 它读环境、读 `_MEIPASS`、读注册表、起 `winget`、
//	解 zip、写结果 JSON、删临时目录。要让金标把它冻住，这三类动作（读机器 / 写机器 /
//	起子进程）就必须**全都可替换**，否则跑一次 regen 就会在这台机器上真装一遍东西。

// ── 复用父层的类型（**不另立一套**）────────────────────────────────────────
//
// `RunFunc` / `RunOptions` / `RunResult` **直接别名到 `internal/install` 那三个**：
// 子进程原语是共用的那一套（`internal/proc`），重写一个类型就是判据分叉。
type (
	// RunResult 是一次子进程的结局（`subprocess.CompletedProcess` 的 stdout / stderr 文本）。
	RunResult = install.RunResult
	// RunOptions 是调用子进程时**参考实现真的传了**的那几个选项。
	RunOptions = install.RunOptions
	// RunFunc 是子进程原语（**生产实现挂子进程闸门**）。
	RunFunc = install.RunFunc
)

// ── 注入面用到的值类型 ──────────────────────────────────────────────────────

// RegistryValue 是 ARP 条目里的**一个值**（`winreg.SetValueEx(key, name, 0, type, value)`）。
//
// `Kind` 只有两种（参考实现里 `REG_SZ if isinstance(value, str) else REG_DWORD`）：
// `REG_SZ` 走 `Text`、`REG_DWORD` 走 `Number`。**顺序是契约**（Python dict 保插入序，
// 写进注册表的次序就是那条 dict 的次序）—— 所以寄存器原语收的是**切片**，不是 map。
type RegistryValue struct {
	// Name 是值名（`DisplayName` / `DisplayVersion` / …）。
	Name string
	// Kind 是 `REG_SZ` 或 `REG_DWORD`。
	Kind string
	// Text 是 `REG_SZ` 的正文。
	Text string
	// Number 是 `REG_DWORD` 的数值。
	Number int64
}

// RegistrySink 是**写注册表**的生产原语（`winreg.CreateKeyEx` + 逐条 `SetValueEx`）。
// **生产实现挂注册表闸门**。
type RegistrySink func(hive string, key string, values []RegistryValue) error

// RegistryDelete 是**删注册表键**的生产原语（`winreg.OpenKey` + `winreg.DeleteKeyEx`）。
// **生产实现挂注册表闸门**。
type RegistryDelete func(hive string, key string) error

// ZIPReader 是 zip 读取原语（对应 `zipfile.ZipFile`）。
//
// 参考实现在本层用到三种读法，**逐条对应**：
//
//	Names     → `zf.namelist()`（`_looks_like_payload` / `_version_from_zip`）
//	Read      → `zf.open(name).read()`（`_version_from_zip` 读 `client-bundle.json`）
//	（解包那一档**不在这里**：`zf.extractall(work)` 走 `install.ExtractZip`，
//	 见 `Deps.ExtractZip` —— 那是父层已有的**唯一一份** zip 解包实现）
type ZIPReader interface {
	// Names 复刻 `zipfile.ZipFile(path).namelist()`。
	Names(archive string) ([]string, error)
	// Read 复刻 `zf.open(name)` 之后把这一条读出来。
	Read(archive string, name string) ([]byte, error)
}

// FileSystem 是这一层用到的"读机器 / 写机器"原语（**比父层窄**：只列本层真的用到的）。
//
// **读面**：`IsFile` / `IsDir` / `Exists` / `StatSize` / `ReadText` / `Glob` / `Rglob` / `SHA256Stream`；
// **写面**：`WriteText` / `MkdirAll` / `CopyFile` / `RemoveAll`（生产实现**写面全部挂写闸门**）。
type FileSystem interface {
	// IsFile `Path(p).is_file()`。
	IsFile(path string) bool
	// IsDir `Path(p).is_dir()`。
	IsDir(path string) bool
	// Exists `Path(p).exists()`。
	Exists(path string) bool
	// StatSize `Path(p).stat().st_size`（`SetupResult` 的两个 MB 数用它）。
	StatSize(path string) (int64, bool)
	// ReadText `Path(p).read_text(encoding="utf-8")`（`check_prereqs` 读 `config.toml`）。
	ReadText(path string) (string, error)
	// SHA256Stream 复刻 `win_installer.file_sha256`：`path.open("rb")` + 分块读
	// （chunk = `1 << 20`，与 `client_installer._sha256` **同一份口径**）。
	SHA256Stream(path string) (string, error)
	// Glob 复刻 `sorted(base.glob(pattern))`（**一层**，返回**已排序**的候选路径）。
	//
	// 参考实现在 `payload_zip` / `bundled_engine_zip` 两处**自己带了 `sorted`**
	// （`[p for p in sorted(base.glob(pattern)) if p.is_file()]`）—— 所以"排序"落在
	// 业务层，原语给有序表即可（口径 ④）。
	Glob(base string, pattern string) []string
	// Rglob 复刻 `Path(root).rglob(pattern)`（**递归**，返回**声明顺序**）。
	//
	// **与 `Glob` 不同：这一处参考实现没有 `sorted`**（`_version_from_zip` 的
	// `next((p for p in work.rglob("DeployFix.exe") if p.is_file()), None)` 取第一个）——
	// 所以这一条按**声明顺序**（金标里显式声明；真机上是 `filepath.WalkDir` 的词法序）。
	Rglob(root string, pattern string) []string
	// WriteText `Path(p).write_text(text, encoding="utf-8", newline=…)`（**写面**）。
	// 换行翻译由调用方做完（`newline` 那一档）：`write_text` 的参数不进契约。
	WriteText(path string, text string, newline string) error
	// MkdirAll `Path(p).mkdir(parents=True, exist_ok=True)`（**写面**）。
	MkdirAll(path string) error
	// CopyFile `shutil.copy2(src, dst)`（**写面**）。
	CopyFile(source string, target string) error
	// RemoveAll `shutil.rmtree(p, ignore_errors=True)` / `Path(p).unlink(missing_ok=True)`（**写面**）。
	RemoveAll(path string) error
}

// Deps 是这一层的注入面（**29 个注入点**）。
//
// 每一条都对应参考实现里一个"读机器 / 写机器 / 起子进程 / 读注册表 / 读时钟"的
// 模块级名字或函数参数。**Require() 逐项点名**（§10.4 第 69 条）。
type Deps struct {
	// FS 读 / 写这台机器（写面**生产实现挂写闸门**）。
	FS FileSystem
	// ZIP 读 zip 的条目名与单条内容（`zipfile.ZipFile`）。
	ZIP ZIPReader
	// Run 子进程原语（`subprocess.run`；**生产实现挂子进程闸门**）。
	Run RunFunc
	// SetRegistryValues 写 ARP 条目（`winreg.CreateKeyEx` + `SetValueEx`；**挂注册表闸门**）。
	SetRegistryValues RegistrySink
	// DeleteRegistryKey 删 ARP 条目（`winreg.DeleteKeyEx`；**挂注册表闸门**）。
	DeleteRegistryKey RegistryDelete
	// WinregAvailable 复刻 `import winreg` 成功与否（非 Windows 上它必然失败）。
	//
	// **回 error 而不是 bool**：参考实现把 `str(exc)` 拼进了给用户看的文案
	// （`f"winreg 不可用：{exc}"`），bool 会把那句话的来源丢掉。
	WinregAvailable func() error
	// Which `shutil.which(name)`（找 `git` / `winget`）。
	Which func(name string) string
	// Environ 读环境（`DEPLOYFIX_SETUP_ROOT` / `DEPLOYFIX_SETUP_RESULT` / `USERPROFILE`）。
	// **不进契约**（取值原语是输入）—— 契约由结果证明。
	Environ func(name string) string
	// OSName 复刻 `os.name`（`nt` / `posix`）—— ARP 那两处 `os.name != "nt"` 用它。
	OSName func() string
	// HomeDir 复刻 `Path.home()`（`USERPROFILE` 缺失时的兜底 —— 单独一条缝，
	// 否则金标会跟着"跑 regen 那台机器"变）。
	HomeDir func() string
	// EmbeddedBase 复刻 `Path(getattr(sys, "_MEIPASS", Path(__file__).resolve().parent))`
	// —— 打进 exe 里的东西摊在哪。
	//
	// **注意这条缝在 Go 版里的地位**：`_MEIPASS` 是 PyInstaller onefile 的解包目录，
	// **Go 版没有这个概念**（原生 exe 用 `go:embed` / 同目录资源）。这里保留它是因为
	// `payload_zip` / `bundled_engine_zip` 的**判据**（先按我们的命名找、再按内容确认；
	// 引擎包按版本倒序取最新）与"摊在哪"无关 —— 换成"产物旁边"照样成立。
	EmbeddedBase func() string
	// Mkdtemp 复刻 `tempfile.mkdtemp(prefix=…)`（`_version_from_zip` 摊开产物问版本）。
	Mkdtemp func(prefix string) (string, error)
	// ExtractZip 解包原语。**薄转发到 `install.ExtractZip`**（父层已有的唯一一份实现）——
	// 本层**不重写**解压（重写一份就是"权限位还原"那条坑再来一遍）。
	ExtractZip func(archive string, target string) error
	// ClientInstall 薄转发到 `install.ClientInstall`（铺文件 + 写清单 + 装后自检 +
	// **失败回滚**）。**本层不重写安装**（D29：参考实现里这里就是调 `client_installer`）。
	ClientInstall func(source string, opts install.ClientInstallOptions) (*install.ClientInstallResult, error)
	// ClientStatus 薄转发到 `install.ClientStatus`（读清单 + 逐文件复核）。
	ClientStatus func(root string) *pyjson.Object
	// ClientUninstall 薄转发到 `install.ClientUninstall`（含 `--purge`）。
	ClientUninstall func(opts install.ClientUninstallOptions) (*pyjson.Object, error)
	// ClientDefaultRoot 薄转发到 `install.ClientDefaultRoot`（`%LOCALAPPDATA%\DeployFix`）。
	ClientDefaultRoot func(platformName string) string
	// FindArtifacts 薄转发到 `artifacts.FindArtifacts`（引擎分发包的标准名与版本倒序
	// **只有那一份**实现）。本层只负责"两个根 + 老布局兜底"那层选择。
	FindArtifacts func(kind string, root string, version string) ([]string, error)
	// DockerPlan 复刻 `docker_setup.plan_docker()`（向导第 3 问的输入）。
	// **未迁移**（见 `notmigrated.go`）：生产实现**响亮回 `*NotMigratedError`**。
	DockerPlan func() (*pyjson.Object, error)
	// DockerDetect 复刻 `docker_setup.detect_docker()`（装完前置检查第 ② 项）。
	// **未迁移**：生产实现**响亮回 `*NotMigratedError`**。
	DockerDetect func() (*pyjson.Object, error)
	// DockerInstall 复刻 `docker_setup.install_docker()`（装/启动并等就绪）。
	// **未迁移**：生产实现**响亮回 `*NotMigratedError`**，**绝不假装修好了**。
	DockerInstall func(say func(string)) (*pyjson.Object, error)
	// ErrorType 复刻 `type(exc).__name__`（**只用在会展示给用户的文案里**：
	// `arp_last_error` 的 `f"{type(exc).__name__}: {exc}"`）。
	ErrorType func(err error) string
	// GateEnv 读闸门环境（生产 = `os.Getenv`；单测/验收传"全空"以**只跑闸门关着的那条路**）。
	GateEnv func(string) string

	// ── 入口面（P4 第七块：`win_setup.main` 的六个注入点）──────────────────────
	//
	// 六条都对应 `main` 里一次"读机器 / 走界面 / 调下层"的动作。判它们该不该单独成缝的
	// 口径与全仓一致（§10.4 第 138 条）：**参考实现在那里取的是进程现场或另一个模块，
	// 那就是一条缝** —— 少一条，"入口到底调了谁、按什么次序"就只能靠读代码。

	// PerformInstall 是 `perform_install` 这一层调用（生产实现 = **本包真实现**，
	// 见 `setup.go`）。金标域 `winsetup` 冻的是**入口怎么调它**；它内部的行为在
	// 金标域 `wininstall` 的 91 例里（判据只有一份，见 `PerformInstallFunc` 的注释）。
	PerformInstall PerformInstallFunc
	// StdinIsTTY 复刻 `sys.stdin and sys.stdin.isatty()`（**合成一条**：Go 里没有
	// "stdin 是 None"这一档，两者问的是同一件事 —— 这次调用该不该进向导）。
	StdinIsTTY func() bool
	// StdoutPresent 是 `sys.stdout is not None` 的 Go 对位（`attach_parent_console`
	// 的第二条短路）。为什么不能照抄字形见 `console.go` 与 `console_windows.go`。
	StdoutPresent func() bool
	// AttachConsole 是 `AttachConsole(ATTACH_PARENT_PROCESS)` + 重开 `CONOUT$`
	// 这**一条平台原语**（Windows 真实现 / 其它平台如实回 false；见 `console_*.go`）。
	AttachConsole func() bool
	// GUIAvailable 复刻 `win_setup_gui.gui_available()`。
	//
	// **未迁移**：生产实现**响亮回 `*NotMigratedError`** —— 而 `Run` 照参考实现
	// `except Exception: use_gui = False` 的口径把它折成"没有界面，走控制台"
	// （`win_setup_gui` 与 tkinter 的关系就是"有就有、没有就退回控制台"）。
	GUIAvailable func() (bool, error)
	// RunGUI 复刻 `win_setup_gui.run_gui(...)`。
	//
	// **未迁移**：生产实现**响亮回 `*NotMigratedError`**，`Run` **原样交回**
	// （绝不落成"退到控制台"的假成功 —— 显式 `--gui` 时更是如此）。
	RunGUI func(payload string, opts GUIRunOptions) (*pyjson.Object, error)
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
	add(d.SetRegistryValues == nil, "SetRegistryValues")
	add(d.DeleteRegistryKey == nil, "DeleteRegistryKey")
	add(d.WinregAvailable == nil, "WinregAvailable")
	add(d.Which == nil, "Which")
	add(d.Environ == nil, "Environ")
	add(d.OSName == nil, "OSName")
	add(d.HomeDir == nil, "HomeDir")
	add(d.EmbeddedBase == nil, "EmbeddedBase")
	add(d.Mkdtemp == nil, "Mkdtemp")
	add(d.ExtractZip == nil, "ExtractZip")
	add(d.ClientInstall == nil, "ClientInstall")
	add(d.ClientStatus == nil, "ClientStatus")
	add(d.ClientUninstall == nil, "ClientUninstall")
	add(d.ClientDefaultRoot == nil, "ClientDefaultRoot")
	add(d.FindArtifacts == nil, "FindArtifacts")
	add(d.DockerPlan == nil, "DockerPlan")
	add(d.DockerDetect == nil, "DockerDetect")
	add(d.DockerInstall == nil, "DockerInstall")
	add(d.ErrorType == nil, "ErrorType")
	add(d.GateEnv == nil, "GateEnv")
	add(d.PerformInstall == nil, "PerformInstall")
	add(d.StdinIsTTY == nil, "StdinIsTTY")
	add(d.StdoutPresent == nil, "StdoutPresent")
	add(d.AttachConsole == nil, "AttachConsole")
	add(d.GUIAvailable == nil, "GUIAvailable")
	add(d.RunGUI == nil, "RunGUI")
	if len(missing) > 0 {
		panic("win: Deps 装配不全，缺：" + strings.Join(missing, "、") +
			"（缺 FS 连内嵌产物都找不到、也写不出结果 JSON；" +
			"缺 ZIP 认不出 `DeployFix.exe` 也读不出内嵌版本；" +
			"缺 Run 问不出产物版本、也叫不动 winget；" +
			"缺 SetRegistryValues/DeleteRegistryKey 就登记不进「应用和功能」、卸载也清不掉；" +
			"缺 WinregAvailable 会把「不是 Windows」与「打包漏了 winreg」混成一句话；" +
			"缺 Which 找不到 winget/git 却报成「本机没有」；" +
			"缺 Environ 认不出 DEPLOYFIX_SETUP_ROOT/RESULT；" +
			"缺 OSName 会在 Linux 上去碰注册表；" +
			"缺 HomeDir 会在 USERPROFILE 缺失时算出错误位置；" +
			"缺 EmbeddedBase 找不到内嵌产物、也找不到内嵌引擎包；" +
			"缺 Mkdtemp 摊不开产物问版本；" +
			"缺 ExtractZip 会自造一份解压（权限位那条坑再来一遍）；" +
			"缺 ClientInstall/Status/Uninstall/DefaultRoot 会在本层重写一份安装器（D29 判据分叉）；" +
			"缺 FindArtifacts 会自造一份产物索引（D18 命名与落点分叉）；" +
			"缺 DockerPlan/Detect/Install 会把没迁的 docker_setup 静默当成「不用管」；" +
			"缺 ErrorType 用户看到的失败原因会变成 Go 的 error 文本；" +
			"缺 GateEnv 闸门判定失效 —— 全是假结论；" +
			"缺 PerformInstall 入口会自己写第二份安装编排（D29 判据分叉）；" +
			"缺 StdinIsTTY 会在没有终端的地方（CI/管道）进向导、把非交互调用挂住；" +
			"缺 StdoutPresent 会在已经有输出通道时抢接父控制台、把重定向的输出弄丢；" +
			"缺 AttachConsole 窗口版 exe 从命令行调用时什么都打不出来（看起来像没输出）；" +
			"缺 GUIAvailable 会把没迁的图形向导静默当成「本机没有界面」的假结论；" +
			"缺 RunGUI 显式 --gui 时会静默退到控制台（用户要界面，结果没人告诉他没做）")
	}
	return d
}

// InjectionPointCount 是 `Deps` 的注入点个数（装配守卫用它钉"别悄悄少一个"）。
func InjectionPointCount() int { return 29 }

// ── 复用点的薄封装（**判据只有那一份**）────────────────────────────────────
//
// 路径一律归一成 posix（与 `internal/install` 同口径，§10.4 第 123 条）：
// `calls` 里的每一次读写、`install.json` 的键都是**路径文本**，金标在 Linux 上生成、
// 也要能在 Windows 上重放。

// globSorted 复刻 `[p for p in sorted(base.glob(pattern)) if p.is_file()]`。
//
// **`is_file()` 那一道过滤必须在业务层**（参考实现写着 `if p.is_file()`）——
// 假原语只管"有哪些候选"，"是不是文件"是它自己的 `calls`（金标里看得见）。
func globSorted(deps Deps, base string, pattern string) []string {
	out := []string{}
	for _, path := range deps.FS.Glob(base, pattern) {
		if deps.FS.IsFile(path) {
			out = append(out, path)
		}
	}
	return out
}

// rglobFirst 复刻 `next((p for p in root.rglob(pattern) if p.is_file()), None)`（**不排序**）。
func rglobFirst(deps Deps, root string, pattern string) string {
	for _, path := range deps.FS.Rglob(root, pattern) {
		if deps.FS.IsFile(path) {
			return path
		}
	}
	return ""
}

// joinPath 复刻 `Path(base) / name / …`（归一成 posix）。
func joinPath(base string, names ...string) string {
	out := base
	for _, name := range names {
		out = posix(concatPath(out, name))
	}
	return out
}

// posix 是宿主路径的**契约形态**（`Path.as_posix()`）。
func posix(path string) string { return hostpathAsPosix(path) }

// parentOf 取父目录（`Path(p).parent`）。
func parentOf(path string) string { return posix(hostpathParent(path)) }

// baseNameOf 取最后一段（`Path(p).name`）。
func baseNameOf(path string) string { return hostpathName(path) }

// stemOf 复刻 `Path(p).stem`（去掉**最后一个**后缀）。
func stemOf(path string) string {
	name := baseNameOf(path)
	index := strings.LastIndex(name, ".")
	if index <= 0 {
		return name
	}
	return name[:index]
}
