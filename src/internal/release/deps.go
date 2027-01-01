package release

import (
	"path/filepath"
	"strings"
	"time"

	"deployfix/src/internal/artifacts"
	"deployfix/src/internal/hostpath"
	"deployfix/src/internal/proc"
	"deployfix/src/internal/pyjson"
)

// RunResult 是一次子进程的结局（对应 `subprocess.CompletedProcess` 的 stdout / stderr 文本）。
type RunResult struct {
	Code   int
	Stdout string
	Stderr string
}

type RunOptions struct {
	// TimeoutSeconds 是超时（秒；0 = 不超时）。
	TimeoutSeconds int
	Dir            string
}

// RunFunc 是子进程原语（对应 `subprocess.run(argv, capture_output=True, text=True,
// errors="replace", timeout=…, cwd=…, check=False)`）。生产实现挂子进程闸门。
type RunFunc func(argv []string, options RunOptions) (*RunResult, error)

type FileSystem interface {
	// IsFile `Path(p).is_file()`。
	IsFile(path string) bool
	// IsDir `Path(p).is_dir()`。
	IsDir(path string) bool
	// Exists `Path(p).exists()`。
	Exists(path string) bool
	// StatSize `Path(p).stat().st_size`。
	StatSize(path string) (int64, bool)
	// ReadBytes `Path(p).open("rb").read()`。
	ReadBytes(path string) ([]byte, error)
	HasInstallManifest(root string) bool
	ReadZIP(path string) ([]byte, error)
	// ReadText `Path(p).read_text(encoding="utf-8")`。
	ReadText(path string) (string, error)
	// WriteText `Path(p).write_text(text, encoding="utf-8")`（挂写闸门）。
	WriteText(path string, text string) error
	WriteBytes(path string, data []byte) error
	// MkdirAll `Path(p).mkdir(parents=True, exist_ok=True)`（挂写闸门）。
	MkdirAll(path string) error
	MkdirTemp(path string) error
	RemoveTemp(path string) error
	Compress(path string, data []byte) ([]byte, error)
	DirExists(path string) bool
	// CopyFile `shutil.copy2`（挂写闸门）。
	CopyFile(source string, target string) error
	// Remove `Path(p).unlink(missing_ok=True)`（挂写闸门）。
	Remove(path string) error
	// RemoveAll `shutil.rmtree(p, ignore_errors=True)`（挂写闸门）。
	RemoveAll(path string) error
	// Rename `Path(a).rename(b)`（挂写闸门）。
	Rename(source string, target string) error
	// Glob `sorted(Path(root).glob(pattern))`。
	Glob(root string, pattern string) []string
	IsInstallRoot(root string) bool
	InstallManifest(root string) *pyjson.Object
	Move(source string, target string) error
	Chmod(path string, mode uint32) error
	ExtractZip(archive string, target string) error
}

type Deps struct {
	FS           FileSystem
	HTTPGet      func(url string, timeoutSeconds float64) (string, error)
	HTTPDownload func(url string, target string, timeoutSeconds float64) error
	// Environ 读环境（`os.environ.get`：`APPIMAGE` / `DEPLOYFIX_ROOT`）。
	Environ func(string) string
	// Time 读墙上时钟（`time.time`，节流窗口的判据）。
	Time     func() float64
	GMTime   func() time.Time
	Strftime func(format string, moment time.Time) string
	// Sleep `time.sleep`（节流的等待窗口；假时钟要能把它变成"推进虚拟时间"）。
	Sleep func(seconds float64)
	// PlatformKey `client_packaging.platform_key()`（复用 `internal/artifacts` 那一份词表）。
	PlatformKey func() string
	// Executable / Argv0 `sys.executable` 与 `sys.argv[0]`（找"自己是从哪装出来的"）。
	Executable         func() string
	Argv0              func() string
	DefaultInstallRoot func() string
	LookupInstallRoot  func(inputs []string, environ func(string) string) []string
	// Which `shutil.which(name)`（找 `dpkg` / `dpkg-deb` / `dpkg-scanpackages`）。
	Which          func(name string) string
	ErrorType      func(err error) string
	DpkgHasPackage func(name string) bool
	Run            RunFunc
	GateEnv        func(string) string
}

func (d Deps) Require() Deps {
	missing := []string{}
	add := func(absent bool, name string) {
		if absent {
			missing = append(missing, name)
		}
	}
	add(d.FS == nil, "FS")
	add(d.HTTPGet == nil, "HTTPGet")
	add(d.HTTPDownload == nil, "HTTPDownload")
	add(d.Environ == nil, "Environ")
	add(d.Time == nil, "Time")
	add(d.GMTime == nil, "GMTime")
	add(d.Strftime == nil, "Strftime")
	add(d.Sleep == nil, "Sleep")
	add(d.PlatformKey == nil, "PlatformKey")
	add(d.Executable == nil, "Executable")
	add(d.Argv0 == nil, "Argv0")
	add(d.DefaultInstallRoot == nil, "DefaultInstallRoot")
	add(d.LookupInstallRoot == nil, "LookupInstallRoot")
	add(d.Which == nil, "Which")
	add(d.ErrorType == nil, "ErrorType")
	add(d.DpkgHasPackage == nil, "DpkgHasPackage")
	add(d.Run == nil, "Run")
	add(d.GateEnv == nil, "GateEnv")
	if len(missing) > 0 {
		panic("release: Deps 装配不全，缺：" + strings.Join(missing, "、") +
			"（缺 FS 连清单都读不出来、缺 HTTPGet/HTTPDownload 更新检查会静默变成「没查到」、" +
			"缺 Environ 认不出正在跑的形态、缺 Time/GMTime/Strftime 节流窗口与发布时间会错、" +
			"缺 Sleep 节流窗口退化成忙等、缺 PlatformKey 会拿一个空平台键去查包、" +
			"缺 Executable/Argv0 认不出自定义安装目录、缺 Which 找不到 dpkg 就静默少校验一层、" +
			"缺 ErrorType 用户看到的失败原因会变成 Go 的 error 文本、" +
			"缺 DpkgHasPackage 会把「系统级装过」判成没装、" +
			"缺 Run 读不出 .deb 的 control、缺 GateEnv 闸门判定失效 —— 全是假结论）")
	}
	return d
}

// InjectionPointCount 是 `Deps` 的注入点个数（装配守卫用它钉"别悄悄少一个"）。
func InjectionPointCount() int { return 18 }

func platformCandidates(key string) []string { return artifacts.PlatformCandidates(key) }

func joinPath(base string, names ...string) string {
	return hostpath.AsPosix(hostpath.Join(base, names...))
}

// parentOf 取父目录（`Path(p).parent`）。
func parentOf(path string) string { return hostpath.Parent(path) }

// baseNameOf 取最后一段（`Path(p).name`）。
func baseNameOf(path string) string { return hostpath.Name(path) }

func hostPathOf(path string) string { return hostpath.Str(path) }

func asPosix(path string) string { return hostpath.AsPosix(path) }

// variantsTable 取（必要时新建）某平台的形态表。
func variantsTable(manifest *ReleaseManifest, platformKey string) *pyjson.Object {
	table := objOf(mustGet(manifest.Variants, platformKey))
	if table == nil {
		table = pyjson.NewObject()
		manifest.Variants.Set(platformKey, table)
	}
	return table
}

func pyjsonIndent2(value any) (string, error) { return pyjson.Indent(value, "  ") }

func runText(argv []string, options RunOptions) (*RunResult, error) {
	opts := proc.Options{Dir: options.Dir}
	if options.TimeoutSeconds > 0 {
		opts.Timeout = time.Duration(options.TimeoutSeconds) * time.Second
	}
	result, err := proc.RunText(argv, opts)
	if err != nil {
		return nil, err
	}
	return &RunResult{Code: result.ReturnCode, Stdout: result.Stdout, Stderr: result.Stderr}, nil
}

func absPath(path string) string {
	absolute, err := filepath.Abs(path)
	if err != nil {
		absolute = filepath.Clean(path)
	}
	return hostpath.AsPosix(filepath.Clean(absolute))
}

func ReadManifestFile(deps Deps, path string) (*ReleaseManifest, error) {
	return readManifest(deps, path)
}

// readManifest 是 `ReadManifestFile` 的内部形态（包内直接调）。
func readManifest(deps Deps, path string) (*ReleaseManifest, error) {
	text, err := deps.FS.ReadText(path)
	if err != nil {
		return nil, err
	}
	obj, err := pyjson.DecodeObject([]byte(text))
	if err != nil {
		return nil, err
	}
	return ManifestFromDict(obj), nil
}

func WriteManifest(deps Deps, manifest *ReleaseManifest, path string) (string, error) {
	if err := deps.FS.MkdirAll(parentOf(path)); err != nil {
		return "", err
	}
	text, err := pyjsonIndent2(manifest.ToDict())
	if err != nil {
		return "", err
	}
	if err := deps.FS.WriteText(path, text); err != nil {
		return "", err
	}
	return path, nil
}

// ── 时钟 / 时间文本 ─────────────────────────────────────────────────────────

func StrftimeC(format string, moment time.Time) string {
	utc := moment.UTC()
	switch format {
	case "%Y-%m-%dT%H:%M:%SZ":
		return utc.Format("2006-01-02T15:04:05") + "Z"
	case "%a, %d %b %Y %H:%M:%S +0000":
		return utc.Format("Mon, 02 Jan 2006 15:04:05") + " +0000"
	}
	return moment.Format(format)
}
