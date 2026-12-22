package win

import (
	"archive/zip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"deployfix/src/internal/artifacts"
	"deployfix/src/internal/containerenv"
	"deployfix/src/internal/hostpath"
	"deployfix/src/internal/install"
	"deployfix/src/internal/proc"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/shellenv"
)

// 生产装配 —— 把 `Deps` 的 23 个注入点接上**真实现**（照 `internal/install` /
// `internal/install/linux` 的模式：装配集中在一处 + `Require()` 逐项点名 + 守卫单测）。
//
// **闸门挂在生产原语上**：
//
//	SetRegistryValues / DeleteRegistryKey   DEPLOYFIX_WININSTALL_ALLOW_REGISTRY（**本层新增**）
//	FS 的写面 / Mkdtemp                      DEPLOYFIX_INSTALL_ALLOW_WRITE（与父层同一道）
//	Run                                      DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS（逐字节同族）
//
// 关着时原语自己也不许被绕过（第二道保险）。落痕哨兵 `RegistryCalls()` / `WriteCalls()` /
// `ExternalCalls()` 关着时恒 0。

// SystemOptions 是生产装配里"由调用方决定"的部分。
type SystemOptions struct {
	// GateEnv 读闸门环境（nil → `os.Getenv`）。单测/验收传"全空"以**只跑闸门关着的那条路**。
	GateEnv func(string) string
}

// System 是**生产用**的 `Deps`（23 个注入点全部接上真实现）。
func System(opts SystemOptions) Deps {
	getenv := opts.GateEnv
	if getenv == nil {
		getenv = os.Getenv
	}
	// 父层的生产装配：本层对它的用法只有四件（装 / 查 / 卸 / 默认根）+ 解包，
	// 全部**薄转发**，绝不在这里重写安装器（D29）。
	base := install.System(install.SystemOptions{GateEnv: getenv})
	deps := Deps{
		FS:                systemFS{getenv: getenv, installFS: base.FS},
		ZIP:               systemZIP{},
		Run:               gatedRun(getenv),
		SetRegistryValues: systemSetRegistryValues(getenv),
		DeleteRegistryKey: systemDeleteRegistryKey(getenv),
		WinregAvailable:   systemWinregAvailable,
		Which:             shellenv.LookPath,
		Environ:           getenv,
		OSName:            osName,
		HomeDir:           osUserHomeDir,
		EmbeddedBase:      systemEmbeddedBase,
		Mkdtemp:           gatedMkdtemp(getenv),
		ExtractZip:        func(archive string, target string) error { return install.ExtractZip(base, archive, target) },
		ClientInstall: func(source string, o install.ClientInstallOptions) (*install.ClientInstallResult, error) {
			return install.ClientInstall(base, source, o)
		},
		ClientStatus: func(root string) *pyjson.Object { return install.ClientStatus(base, root) },
		ClientUninstall: func(o install.ClientUninstallOptions) (*pyjson.Object, error) {
			return install.ClientUninstall(base, o)
		},
		ClientDefaultRoot: func(platformName string) string { return install.ClientDefaultRoot(base, platformName) },
		FindArtifacts:     artifacts.FindArtifacts,
		// 三条 Docker 缝**已经是真实现**（P4 第八块把 `docker_setup.py` 迁完了）——
		// 怎么接见下面那三行：它们的第一个参数就是**装好的 deps 自己**，
		// 所以要在 `deps` 这个变量存在之后用闭包捕获（Go 捕获变量、不是值 ⇒ `Require()` 之后照样对）。
		DockerPlan:    nil,
		DockerDetect:  nil,
		DockerInstall: nil,
		ErrorType:     systemErrorType,
		GateEnv:       getenv,

		// ── 入口面（P4 第七块）──────────────────────────────────────────────
		// `perform_install` 是**本包真实现**（薄转发父层的安装器）—— 这里把它接到
		// `main` 的入口上，于是"控制台安装"与"GUI 向导里的安装"走的是**同一段**。
		//
		// **不能直接写 `PerformInstall`**：它的第一个参数就是**装好的 deps 自己**
		// （签名是 `func(deps Deps, payload string, …)`），所以下面用一句闭包把
		// **同一个变量**捕获进来（Go 的闭包捕获变量、不是值 ⇒ `Require()` 之后照样对）。
		PerformInstall: nil,
		StdinIsTTY:     systemStdinIsTTY,
		// 控制台两条平台原语：Windows 真实现 / 其它平台如实回"没有"（`console_*.go`）。
		StdoutPresent: systemStdoutPresent,
		AttachConsole: systemAttachConsole,
		// `win_setup_gui`（tkinter）**未迁移**：两条缝都响亮回 `*NotMigratedError`。
		GUIAvailable: func() (bool, error) { return false, notMigratedGUI("win_setup_gui.gui_available") },
		RunGUI: func(string, GUIRunOptions) (*pyjson.Object, error) {
			return nil, notMigratedGUI("win_setup_gui.run_gui")
		},
	}
	deps.PerformInstall = func(payload string, o PerformInstallOptions) (*pyjson.Object, error) {
		return PerformInstall(deps, payload, o)
	}
	// ── 三条 Docker 缝（P4 第八块：`docker_setup.py` 迁完之后接真实现）─────────
	//
	// 判据（销账要**可断言**）：这三行接上之后，`notmigrated.go` 里那条
	// "`docker_setup.plan_docker / detect_docker / install_docker` 未迁移"**必须消失** ——
	// 断言在 `docker_assembly_test.go` 与 `acceptance/53` 里（不是靠注释里说没了）。
	//
	// 闸门：三条都**只**经由它们内部的生产原语（`Deps.Run` / 出网原语 / 写盘原语）——
	// 业务层不拦，于是"闸门关着时零落痕"落在原语上而不是分支上（§10.4 第 108 条）。
	deps.DockerPlan = func() (*pyjson.Object, error) {
		return PlanDocker(deps, DockerOptions{DesktopCandidates: dockerDesktopCandidates(deps)})
	}
	deps.DockerDetect = func() (*pyjson.Object, error) {
		return DetectDocker(deps, DockerOptions{DesktopCandidates: dockerDesktopCandidates(deps)})
	}
	deps.DockerInstall = func(say func(string)) (*pyjson.Object, error) {
		return InstallDocker(deps, DockerOptions{Say: say, DesktopCandidates: dockerDesktopCandidates(deps)})
	}
	deps = deps.Require()
	// 父层那一缝**在调用方装配处注入**（父层 import 本层会成环）—— 见下面的
	// `wireParentUnregisterARP`。
	wireParentUnregisterARP(&base, deps)
	return deps
}

// dockerDesktopCandidates 是"去哪找 `Docker Desktop.exe`"的**候选表**
// （v0.56.63，用户第 1 条「安装时选择启动docker并不能成功拉起docker」）。
//
// 单一来源是 `internal/containerenv` 那套探测（ProgramFiles / ProgramW6432 / ProgramFiles(x86)
// / `%LOCALAPPDATA%\Docker` / 常量），再补一条"**从 PATH 里的 docker.exe 反推**" —— 后者覆盖
// "装在别处、但 PATH 指到了它"。参考实现只有一个硬编码常量路径 ⇒ **per-user 安装**
// （`%LOCALAPPDATA%\Docker`）的机器上永远找不到 exe、于是不启动却白等满等待窗口。
//
// 只在**生产装配**里填（`DockerOptions.DesktopCandidates` 空 ⇒ 逐字节等于参考实现，
// `dockersetup` 金标 29 例继续逐条对账）。
func dockerDesktopCandidates(deps Deps) []string {
	candidates := containerenv.System().WindowsDesktopPaths()
	if deps.FS != nil && deps.Which != nil {
		if derived := containerenv.DesktopFromDockerPath(deps.Which("docker"), deps.FS.Exists); derived != "" {
			candidates = append([]string{derived}, candidates...)
		}
	}
	return candidates
}

// wireParentUnregisterARP 把本层的 ARP 删除面注入**父层**装配好的 `install.Deps`。
//
// **为什么在调用方做**（`DECISIONS.md` D29 族）：`internal/install/win` 已经 import
// `internal/install`（四个客户端动作 + `ExtractZip` 薄转发），父层反过来 import 本层就是一个
// **包环**（Go 不允许）。所以正解**不是**"父层直接调本层"，也不是"父层再造一份 ARP 删除"
// （那是第二实现），而是"**谁装配谁注入**"：
//
//   - 生产装配点就是这里 —— 本层拿到的 `base` 正是 `install.ClientUninstall` 真正会用的那一份
//     `Deps`（下面那些闭包捕获的是**同一个变量** `base`，而这次赋值发生在任何调用之前）；
//   - 父层 `install.System()` 自己留的那份是**装配缺省**：没注入时照旧回**响亮**的"这一步没做"
//     （`install/system.go`），**绝不**留一个成功的空壳（§10.4 第 75 条）。
//
// 判据在 `system_internal_test.go`：结构面（`System()` 必须调本函数）+ 行为面
// （注入后父层那一个字段不再是"未迁移"）。
func wireParentUnregisterARP(base *install.Deps, deps Deps) {
	base.UnregisterARP = func() error {
		// 参考实现里调用点是 `contextlib.suppress(Exception)`（那一步本来就是尽力而为）；
		// 这里把**原因**交回调用方，由它决定吞不吞（本层多一个 `error` 返回的由来）。
		_, err := UnregisterARP(deps)
		return err
	}
}

// notMigratedGUI 是图形向导那两条缝的**响亮**答复（它们共用一条登记）。
//
// 为什么两条都指向同一条登记：参考实现里 `win_setup_gui` 是一个模块，两条函数分别是
// 「有没有界面」与「跑界面」。**本轨（P4 第七块）不做它** —— 它是 tkinter 的移植，
// 而 Go 侧的界面是客户端壳那一条链（`internal/clientshell` / web 界面），形态要先定。
// 这里**绝不**自造一个"看起来打开了窗口"的替身。
func notMigratedGUI(function string) error {
	return NotMigratedFor(function)
}

// systemStdinIsTTY 复刻 `sys.stdin.isatty()`。
//
// 为什么不用 `golang.org/x/term` / `github.com/mattn/go-isatty`：前者不在 `go.mod`，
// 后者是 **indirect 依赖**（直接 import 会改 `go.mod`，那是共享资源）。
// 标准库的等价写法就是这一行：标准输入指向**字符设备**即终端。
func systemStdinIsTTY() bool {
	info, err := os.Stdin.Stat()
	if err != nil {
		return false
	}
	return info.Mode()&os.ModeCharDevice != 0
}

// ── 平台自身信息 ────────────────────────────────────────────────────────────

// osName 复刻 `os.name`（`nt` / `posix`）。
func osName() string {
	if runtime.GOOS == "windows" {
		return "nt"
	}
	return "posix"
}

// osUserHomeDir 复刻 `Path.home()`（`os.UserHomeDir` 的薄封装）。
func osUserHomeDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return home
}

// systemEmbeddedBase 是 **Go 版对位**的内嵌基目录：产物自己所在的目录。
//
// `_MEIPASS`（PyInstaller onefile 的解包目录）在 Go 版**不存在**（见 `NotNeededModules`）；
// 原生 exe 的"肚子里带的东西"摊在**可执行文件旁边**或由 `go:embed` 提供。
// 这条缝保留的意义是让 `payload_zip` / `bundled_engine_zip` 的两条判据可注入、可冻。
func systemEmbeddedBase() string {
	exe, err := os.Executable()
	if err != nil {
		return hostpath.Str(".")
	}
	return hostpath.Str(filepath.Dir(exe))
}

// lookPath 已收敛到 `internal/shellenv.LookPath`（**只查 PATH，不起进程** ——
// `shutil.which` 的对位）。这里刻意**不自己 import `os/exec`**：本包的源码守卫
// （`assembly_test.go` 的 `TestSourceHasNoPathOrRegistryEscalation`）把 `os/exec`
// 列为禁区，为的是让"这一层没有第二个起进程的地方"一眼可查。

// systemErrorType 复刻 `type(exc).__name__`（**只用在会展示给用户的文案里**）。
//
// 这是一条**缝**（与父层同一条口径）：Go 的 `error` 没有"类名"这个概念，这里给最接近的
// 归类名；金标那一侧注入**参考实现真正会给出的**类名（所以它冻的是**模板**）。
func systemErrorType(err error) string {
	if err == nil {
		return ""
	}
	var pathErr *fs.PathError
	if errors.As(err, &pathErr) {
		return "OSError"
	}
	var sysErr *os.SyscallError
	if errors.As(err, &sysErr) {
		return "OSError"
	}
	if IsNotMigrated(err) {
		return "NotMigratedError"
	}
	if IsGateClosed(err) {
		return "GateClosedError"
	}
	name := fmt.Sprintf("%T", err)
	if index := strings.LastIndex(name, "."); index >= 0 {
		name = name[index+1:]
	}
	return name
}

// ── 子进程原语（生产实现；挂子进程闸门）────────────────────────────────────

// gatedRun 生产子进程原语（**闸门挂在它身上**：关着时一个进程都不起）。
//
// **子进程只能从 `internal/proc` 起**（源码守卫 `TestNoBareExecOutsideProcPackage`）——
// 容错解码 + 隐藏控制台 + 超时 + 杀子进程只有那一处实现。
func gatedRun(getenv func(string) string) RunFunc {
	return func(argv []string, options RunOptions) (*RunResult, error) {
		if GateClosedSubprocess(getenv) {
			return nil, ErrSubprocessGateClosed
		}
		if len(argv) == 0 {
			return nil, errors.New("win: 空 argv")
		}
		externalCalls.Add(1)
		opts := proc.Options{
			Check:      false,
			ShowWindow: !options.HiddenConsole,
			Env:        options.Env,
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
}

// gatedMkdtemp 造临时目录（`tempfile.mkdtemp(prefix=…)`）—— **也是写盘**，同样挂闸门。
func gatedMkdtemp(getenv func(string) string) func(string) (string, error) {
	return func(prefix string) (string, error) {
		if GateClosedWrite(getenv) {
			return "", ErrWriteGateClosed
		}
		writeCalls.Add(1)
		dir, err := os.MkdirTemp("", prefix)
		if err != nil {
			return "", err
		}
		return hostpath.Str(dir), nil
	}
}

// ── zip 原语（只读，不挂闸门）──────────────────────────────────────────────

// systemZIP 是 `zipfile.ZipFile` 的生产对位（本层只用 `namelist()` 与单条 `read()`）。
//
// **登记在案（为什么这里可以有一份自己的只读原语）**：zip 的**判据**（`external_attr`
// 的权限位还原、非法路径拒收）在 `install.ExtractZip` 那一份实现里，本层 `ExtractZip`
// **薄转发**过去。这里这两个方法只是"列出条目名 / 读一条"的十行 stdlib 包装，
// 不含任何判据 —— 父层的对应原语（`systemZIP`）没有导出，所以拿不到；
// 而"为了复用去改父层既有文件"越过了本轮的边界（已在报告里点名）。
type systemZIP struct{}

func (systemZIP) Names(archive string) ([]string, error) {
	reader, err := zip.OpenReader(toHostPath(archive))
	if err != nil {
		return nil, err
	}
	defer func() { _ = reader.Close() }()
	out := make([]string, 0, len(reader.File))
	for _, item := range reader.File {
		out = append(out, item.Name)
	}
	return out, nil
}

func (systemZIP) Read(archive string, name string) ([]byte, error) {
	reader, err := zip.OpenReader(toHostPath(archive))
	if err != nil {
		return nil, err
	}
	defer func() { _ = reader.Close() }()
	for _, item := range reader.File {
		if item.Name != name {
			continue
		}
		handle, err := item.Open()
		if err != nil {
			return nil, err
		}
		defer func() { _ = handle.Close() }()
		return io.ReadAll(handle)
	}
	return nil, os.ErrNotExist
}

// ── 文件系统原语（生产实现；写面挂写闸门）──────────────────────────────────

// systemFS 是这一层的生产文件系统原语：读面不挂闸门；**写面挂写闸门**
// （`DEPLOYFIX_INSTALL_ALLOW_WRITE`，与父层同一道），关着时一个字节都不落盘。
//
// `SHA256Stream` **薄转发到父层那一份**（`client_installer._sha256` 与
// `win_installer.file_sha256` 的分块口径逐字节相同：`1 << 20`）。
type systemFS struct {
	getenv    func(string) string
	installFS install.FileSystem
}

// toHostPath 把这一层的 **posix 契约形态**换回宿主形态（Windows 需要反斜杠）。
//
// 业务变量一律 posix（路径会进契约：`calls` 里的每一次读写、"安装器不存在：<路径>"
// 的文案、winget 清单的落点），只有真正碰机器的那一刻才换回来。
func toHostPath(path string) string {
	if filepath.Separator == '/' {
		return path
	}
	return filepath.FromSlash(path)
}

func (f systemFS) IsFile(path string) bool {
	info, err := os.Stat(toHostPath(path))
	return err == nil && info.Mode().IsRegular()
}

func (f systemFS) IsDir(path string) bool {
	info, err := os.Stat(toHostPath(path))
	return err == nil && info.IsDir()
}

func (f systemFS) Exists(path string) bool {
	_, err := os.Stat(toHostPath(path))
	return err == nil
}

func (f systemFS) StatSize(path string) (int64, bool) {
	info, err := os.Stat(toHostPath(path))
	if err != nil || info.IsDir() {
		return 0, false
	}
	return info.Size(), true
}

func (f systemFS) ReadText(path string) (string, error) {
	data, err := os.ReadFile(toHostPath(path))
	if err != nil {
		return "", err
	}
	return strings.ToValidUTF8(string(data), "\uFFFD"), nil
}

// SHA256Stream 薄转发到父层的 `FileSystem.SHA256Stream`（**判据只有那一份**）。
func (f systemFS) SHA256Stream(path string) (string, error) {
	return f.installFS.SHA256Stream(path)
}

// Glob 复刻 `sorted(base.glob(pattern))`（**一层**；`filepath.Glob` 本来就返回有序表）。
func (f systemFS) Glob(base string, pattern string) []string {
	matches, err := filepath.Glob(filepath.Join(toHostPath(base), filepath.FromSlash(pattern)))
	if err != nil {
		return nil
	}
	out := make([]string, 0, len(matches))
	for _, item := range matches {
		out = append(out, hostpath.AsPosix(item))
	}
	return out
}

// Rglob 复刻 `Path(root).rglob(pattern)`（**递归**；这一处参考实现**没有** `sorted`）。
//
// 返回 `filepath.WalkDir` 的词法序 —— 真机上一个产物 zip 里只有一份 `DeployFix.exe`，
// 所以"取第一个"这条判据在真机上与 OS 顺序无关；金标里由用例**显式声明**顺序。
func (f systemFS) Rglob(root string, pattern string) []string {
	out := []string{}
	_ = filepath.WalkDir(toHostPath(root), func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return nil
		}
		matched, matchErr := filepath.Match(pattern, entry.Name())
		if matchErr == nil && matched {
			out = append(out, hostpath.AsPosix(path))
		}
		return nil
	})
	return out
}

func (f systemFS) WriteText(path string, text string, newline string) error {
	if GateClosedWrite(f.getenv) {
		return ErrWriteGateClosed
	}
	converted := text
	switch newline {
	case "\r\n":
		converted = strings.ReplaceAll(text, "\n", "\r\n")
	case "\r":
		converted = strings.ReplaceAll(text, "\n", "\r")
	}
	writeCalls.Add(1)
	return os.WriteFile(toHostPath(path), []byte(converted), 0o644)
}

func (f systemFS) MkdirAll(path string) error {
	if path == "" {
		return nil
	}
	if GateClosedWrite(f.getenv) {
		return ErrWriteGateClosed
	}
	writeCalls.Add(1)
	return os.MkdirAll(toHostPath(path), 0o755)
}

func (f systemFS) CopyFile(source string, target string) error {
	if GateClosedWrite(f.getenv) {
		return ErrWriteGateClosed
	}
	writeCalls.Add(1)
	data, err := os.ReadFile(toHostPath(source))
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(toHostPath(target)), 0o755); err != nil {
		return err
	}
	return os.WriteFile(toHostPath(target), data, 0o644)
}

func (f systemFS) RemoveAll(path string) error {
	if GateClosedWrite(f.getenv) {
		return ErrWriteGateClosed
	}
	writeCalls.Add(1)
	return os.RemoveAll(toHostPath(path))
}
