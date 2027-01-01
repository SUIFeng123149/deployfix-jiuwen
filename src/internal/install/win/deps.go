package win

import (
	"strings"

	"deployfix/src/internal/install"
	"deployfix/src/internal/pyjson"
)

type (
	// RunResult 是一次子进程的结局（`subprocess.CompletedProcess` 的 stdout / stderr 文本）。
	RunResult  = install.RunResult
	RunOptions = install.RunOptions
	RunFunc    = install.RunFunc
)

// ── 注入面用到的值类型 ──────────────────────────────────────────────────────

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

type RegistrySink func(hive string, key string, values []RegistryValue) error

type RegistryDelete func(hive string, key string) error

type ZIPReader interface {
	Names(archive string) ([]string, error)
	Read(archive string, name string) ([]byte, error)
}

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
	SHA256Stream(path string) (string, error)
	Glob(base string, pattern string) []string
	Rglob(root string, pattern string) []string
	WriteText(path string, text string, newline string) error
	MkdirAll(path string) error
	CopyFile(source string, target string) error
	RemoveAll(path string) error
}

type Deps struct {
	FS FileSystem
	// ZIP 读 zip 的条目名与单条内容（`zipfile.ZipFile`）。
	ZIP               ZIPReader
	Run               RunFunc
	SetRegistryValues RegistrySink
	DeleteRegistryKey RegistryDelete
	WinregAvailable   func() error
	// Which `shutil.which(name)`（找 `git` / `winget`）。
	Which         func(name string) string
	Environ       func(name string) string
	OSName        func() string
	HomeDir       func() string
	EmbeddedBase  func() string
	Mkdtemp       func(prefix string) (string, error)
	ExtractZip    func(archive string, target string) error
	ClientInstall func(source string, opts install.ClientInstallOptions) (*install.ClientInstallResult, error)
	// ClientStatus 薄转发到 `install.ClientStatus`（读清单 + 逐文件复核）。
	ClientStatus func(root string) *pyjson.Object
	// ClientUninstall 薄转发到 `install.ClientUninstall`（含 `--purge`）。
	ClientUninstall func(opts install.ClientUninstallOptions) (*pyjson.Object, error)
	// ClientDefaultRoot 薄转发到 `install.ClientDefaultRoot`（`%LOCALAPPDATA%\DeployFix`）。
	ClientDefaultRoot func(platformName string) string
	FindArtifacts     func(kind string, root string, version string) ([]string, error)
	DockerPlan        func() (*pyjson.Object, error)
	DockerDetect      func() (*pyjson.Object, error)
	DockerInstall     func(say func(string)) (*pyjson.Object, error)
	ErrorType         func(err error) string
	GateEnv           func(string) string

	PerformInstall PerformInstallFunc
	StdinIsTTY     func() bool
	StdoutPresent  func() bool
	AttachConsole  func() bool
	GUIAvailable   func() (bool, error)
	RunGUI         func(payload string, opts GUIRunOptions) (*pyjson.Object, error)
}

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

func globSorted(deps Deps, base string, pattern string) []string {
	out := []string{}
	for _, path := range deps.FS.Glob(base, pattern) {
		if deps.FS.IsFile(path) {
			out = append(out, path)
		}
	}
	return out
}

func rglobFirst(deps Deps, root string, pattern string) string {
	for _, path := range deps.FS.Rglob(root, pattern) {
		if deps.FS.IsFile(path) {
			return path
		}
	}
	return ""
}

func joinPath(base string, names ...string) string {
	out := base
	for _, name := range names {
		out = posix(concatPath(out, name))
	}
	return out
}

func posix(path string) string { return hostpathAsPosix(path) }

// parentOf 取父目录（`Path(p).parent`）。
func parentOf(path string) string { return posix(hostpathParent(path)) }

// baseNameOf 取最后一段（`Path(p).name`）。
func baseNameOf(path string) string { return hostpathName(path) }

func stemOf(path string) string {
	name := baseNameOf(path)
	index := strings.LastIndex(name, ".")
	if index <= 0 {
		return name
	}
	return name[:index]
}
