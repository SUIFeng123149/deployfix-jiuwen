package install

import (
	"path/filepath"
	"strings"
	"time"

	"deployfix/src/internal/artifacts"
	"deployfix/src/internal/hostpath"
	"deployfix/src/internal/proc"
)

// RunResult 是一次子进程的结局（对应 `subprocess.CompletedProcess` 的 stdout / stderr 文本）。
type RunResult struct {
	Code   int
	Stdout string
	Stderr string
}

type RunOptions struct {
	// TimeoutSeconds 是超时（秒；0 = 不超时，对应 Python 的 `None`）。
	TimeoutSeconds int
	Env            []string
	HiddenConsole  bool
}

type RunFunc func(argv []string, options RunOptions) (*RunResult, error)

type ZIPEntry struct {
	// Filename 是包里的路径（`ZipInfo.filename`）。
	Filename string
	// IsDir 是 `ZipInfo.is_dir()`。
	IsDir        bool
	ExternalAttr uint32
}

type ZIPArchive interface {
	Infolist(archive string) ([]ZIPEntry, error)
	Read(archive string, filename string) ([]byte, error)
}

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
	ReadText(path string) (string, error)
	SHA256Stream(path string) (string, error)
	WriteText(path string, text string) error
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
	IterDir(path string) ([]string, error)
	Resolve(path string) string
	Rglob(root string, pattern string) []string
	Access(path string) bool
}

// ShortcutRequest 是"写一条 `.lnk`"的输入（对应 `_make_shortcut` 里那次
// `subprocess.run([powershell, "-NoProfile", "-NonInteractive", "-Command", script], …)`）。
type ShortcutRequest struct {
	Where string
	Link  string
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
	Code     int
	Resolved string
}

type ShortcutWriteFunc func(request ShortcutRequest) (ShortcutResult, error)

type Deps struct {
	FS FileSystem
	// ZIP 解 zip（`zipfile.ZipFile`）。
	ZIP ZIPArchive
	Run RunFunc
	// Which `shutil.which(name)`（找 `python3.12` / `uv` / `powershell`）。
	Which         func(name string) string
	Environ       func(name string) string
	HomeDir       func() string
	Platform      func() string
	OSName        func() string
	Executable    func() string
	Frozen        func() bool
	TempDir       func() string
	Mkdtemp       func(prefix string) (string, error)
	GMTime        func() time.Time
	Strftime      func(format string, moment time.Time) string
	PlatformKey   func() string
	UnregisterARP func() error
	ErrorType     func(err error) string
	GateEnv       func(string) string
	DesktopDir    func() string
	ShortcutWrite ShortcutWriteFunc
	BundleForm    func(bundle string) (BundleForm, bool)
	WipeNotice    func(target string) (WipeNotice, bool)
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

func InjectionPointCount() int { return 22 }

func joinPath(base string, names ...string) string {
	out := base
	for _, name := range names {
		out = hostpath.Concat(out, name)
	}
	return hostpath.AsPosix(out)
}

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

func posix(path string) string { return hostpath.AsPosix(path) }

func relativeTo(path string, root string) string {
	return hostpath.AsPosix(hostpath.RelativeTo(path, root))
}

func isRelativeToPath(path string, root string) bool { return hostpath.IsRelativeTo(path, root) }

func rglobSorted(deps Deps, root string, pattern string) []string {
	out := append([]string{}, deps.FS.Rglob(root, pattern)...)
	sortStrings(out)
	return out
}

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

func platformCandidates(key string) []string { return artifacts.PlatformCandidates(key) }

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

func isWindowsPlatform(deps Deps) bool {
	return strings.HasPrefix(strings.ToLower(deps.Platform()), "win") || deps.OSName() == "nt"
}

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

func StrftimeC(format string, moment time.Time) string {
	utc := moment.UTC()
	switch format {
	case "%Y-%m-%dT%H:%M:%SZ":
		return utc.Format("2006-01-02T15:04:05") + "Z"
	}
	return moment.Format(format)
}

func osPathSep(osName string) string {
	if osName == "nt" {
		return ";"
	}
	return ":"
}

func normcasePath(path string) string {
	if filepath.Separator == '\\' {
		return strings.ToLower(strings.ReplaceAll(path, "/", `\`))
	}
	return path
}
