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

// 这一份是**注入面 + 装配**（`Deps` 的 13 个注入点）与**复用点的薄封装**。

// ── 注入面用到的值类型 ──────────────────────────────────────────────────────

// RunResult 是一次子进程的结局（对应 `subprocess.CompletedProcess` 的 stdout / stderr 文本）。
type RunResult struct {
	Code   int
	Stdout string
	Stderr string
}

// RunOptions 是调用子进程时**参考实现真的传了**的那两个选项。
//
// 为什么要显式列出来：`subprocess.run` 可传的选项有很多，但参考实现只传了 `timeout`
// 与（`dpkg-scanpackages` 那一处的）`cwd` —— 把它们摆出来能让"我们没多传也没少传"
// 一眼可查（§10.4 第 136 条：没有对应物的调用选项照参考实现写死）。
type RunOptions struct {
	// TimeoutSeconds 是超时（秒；0 = 不超时）。
	TimeoutSeconds int
	// Dir 是工作目录（**只有 `dpkg-scanpackages` 那一处非空**：它写出来的
	// `Filename` 是相对当前目录的路径）。
	Dir string
}

// RunFunc 是子进程原语（对应 `subprocess.run(argv, capture_output=True, text=True,
// errors="replace", timeout=…, cwd=…, check=False)`）。生产实现挂子进程闸门。
type RunFunc func(argv []string, options RunOptions) (*RunResult, error)

// FileSystem 是这一层用到的"读机器 / 写机器"原语。
//
// 读面：`IsFile` / `IsDir` / `Exists` / `StatSize` / `ReadBytes` / `ReadText` / `Glob`；
// 写面：`WriteText` / `WriteBytes` / `MkdirAll` / `CopyFile` / `Remove` / `RemoveAll` /
// `Rename`（生产实现**全部挂写闸门**）。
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
	// HasInstallManifest 复刻 `client_installer.read_manifest(root) is not None`：
	// `<root>/install.json` 是一份**能解析的**安装清单。
	// 单独一条原语：参考实现那两处调的就是 `ci.read_manifest`（一次调用、一次记账）。
	HasInstallManifest(root string) bool
	// ReadZIP 读一个 zip（`client_installer.extract_zip` 里那次打开）——
	// 金标里它只回答"这个包打得开吗"（字节内容不进契约）。
	ReadZIP(path string) ([]byte, error)
	// ReadText `Path(p).read_text(encoding="utf-8")`。
	ReadText(path string) (string, error)
	// WriteText `Path(p).write_text(text, encoding="utf-8")`（挂写闸门）。
	WriteText(path string, text string) error
	// WriteBytes 对应参考实现的 `Path(p).open("wb")` + 写入 + 关闭
	// （**两次记账**：先 `open` 后 `write_bytes` —— 与 regen 侧逐条对齐）。
	WriteBytes(path string, data []byte) error
	// MkdirAll `Path(p).mkdir(parents=True, exist_ok=True)`（挂写闸门）。
	MkdirAll(path string) error
	// MkdirTemp 造临时目录（参考实现的 `tempfile.mkdtemp`）——**不记账**。
	MkdirTemp(path string) error
	// RemoveTemp 删临时目录（`shutil.rmtree(staging, ignore_errors=True)`）——**不记账**。
	RemoveTemp(path string) error
	// Compress 复刻参考实现那一步 `gzip.GzipFile(...)`：**只为记一次账**
	// （`systemFS` 里它原样返回字节 —— gzip 由 `gzipBytes` 在业务层做，
	// 但"参考实现在这里开过一个 gzip 句柄"这件事要在 `calls` 里看得见）。
	Compress(path string, data []byte) ([]byte, error)
	// DirExists 与 `IsDir` 判据相同，但**不记账**：给"已经记过那一次、这里只是复读"的
	// 调用点用（参考实现那两处调的是同一个参数，记账只有一次）。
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
	// IsInstallRoot 复刻 `client_installer.read_manifest(root) is not None` 的**存在性那一半**：
	// `<root>/install.json` 是一份能解析的安装清单。
	//
	// 为什么把它提成一条命名原语而不是"内联 IsFile + ReadText"：参考实现那两处调的是
	// `ci.read_manifest(root)` **一次**，而"清单在不在"进契约（金标 `read_install_manifest`）。
	// 内联两处会把同一条判据摊成两个调用点，从两种清单文件系统实现上读出**不同**的 calls。
	IsInstallRoot(root string) bool
	// InstallManifest 复刻 `client_installer.read_manifest(root)` 的**完整形态**
	// （返回清单对象；读不到 / 解析不了回 nil）。
	//
	// 与 `HasInstallManifest` / `IsInstallRoot` 的分工：三个名字对应参考实现里**三种不同强度**
	// 的判据（"能在不在" / "是不是我们的安装根" / "清单内容是什么"），**别合并** ——
	// `apply_update` 要的是第三档（它读 `version` 来算 `app.old-<旧版本>` 的让位名）。
	InstallManifest(root string) *pyjson.Object
	// Move 复刻 `shutil.move(src, dst)`（**改名换位优先，垮卷退化成复制**）——
	// `apply_update` 的"旧版本让位"与"把摊开的包搬进 `.update/payload`"都走它。
	//
	// **为什么是命名原语而不是内联 Rename**：`Path.rename` 与 `shutil.move` 在
	// **目标已存在 / 垮文件系统**这两档上语义不同（改名换位是原子的、move 会退化成复制），
	// 而"退出后替换"的 payload 正好可能跨卷（`tempfile.gettempdir()` 与安装根不总在同一个盘）。
	// 把这一档收在**一条原语**里，两种实现（生产 / 假件）才读出同形的 `calls`。
	Move(source string, target string) error
	// Chmod 复刻 `Path.chmod(mode)`（AppImage 换文件那一步要 `0o755` —— 少了它新文件不可执行）。
	Chmod(path string, mode uint32) error
	// ExtractZip 复刻 `client_installer.extract_zip(archive, target)` —— `.zip` 形态更新包
	// 那一步的**唯一事实来源**（`extractall` 不还原 Unix 权限位，摊出来的可执行文件没有 +x，
	// Linux 上直接 PermissionError；v0.34.0 实现更新时踩过）。
	//
	// **为什么不新加一个 `Deps` 字段**：① 它与 `HasInstallManifest`（同样是
	// `client_installer` 的模块级函数被提成命名原语）同形；② `Deps` 的注入点个数是
	// **跨包契约**（`acceptance/41` ①.1 逐项对账 18），加字段会改那个数，而"多一条缝"
	// 与"`FS` 多一条命名原语"在判据上等价。生产实现转发给安装器那一份（D29：不重写第二份）。
	ExtractZip(archive string, target string) error
}

// Deps 是这一层的注入面（**18 个注入点**）。
//
// 每一条都对应参考实现里一个"读机器 / 写机器 / 起子进程 / 出网 / 读时钟"的
// 模块级名字或函数参数。**Require() 逐项点名**（§10.4 第 69 条）。
type Deps struct {
	// FS 读 / 写这台机器（写面**生产实现挂写闸门**）。
	FS FileSystem
	// HTTPGet 查清单（`_http_get(url, timeout)` → 真连一次 httpx）。
	// **生产实现挂网络闸门**。
	HTTPGet func(url string, timeoutSeconds float64) (string, error)
	// HTTPDownload 下载更新包到落点（`_http_download(url, target, timeout)`）。
	// **生产实现挂网络闸门**（写盘由它自己 open("wb") —— 见 `download_package` 的写闸门）。
	HTTPDownload func(url string, target string, timeoutSeconds float64) error
	// Environ 读环境（`os.environ.get`：`APPIMAGE` / `DEPLOYFIX_ROOT`）。
	Environ func(string) string
	// Time 读墙上时钟（`time.time`，节流窗口的判据）。
	Time func() float64
	// GMTime / Strftime 复刻 `time.gmtime()` + `time.strftime(fmt, ...)`
	// （`publish` 的 `released_at` 与 apt 的 `Release: Date`）。
	// **两个分开的注入点**：参考实现里的调用点是两处（§10.4 第 138 条：
	// 参考实现把什么当参数传进来，那就是一条缝）。
	GMTime   func() time.Time
	Strftime func(format string, moment time.Time) string
	// Sleep `time.sleep`（节流的等待窗口；假时钟要能把它变成"推进虚拟时间"）。
	Sleep func(seconds float64)
	// PlatformKey `client_packaging.platform_key()`（复用 `internal/artifacts` 那一份词表）。
	PlatformKey func() string
	// Executable / Argv0 `sys.executable` 与 `sys.argv[0]`（找"自己是从哪装出来的"）。
	Executable func() string
	Argv0      func() string
	// DefaultInstallRoot 复刻 `client_installer.default_root()`（免管理员安装位置）。
	// 单独一条缝：金标要能钉死它（否则那个平台默认位置会跟着跑 regen 那台机器变）。
	DefaultInstallRoot func() string
	// LookupInstallRoot 复刻 `running_install_root()` 里那三处"读机器"：
	// `sys.executable` / `sys.argv[0]` / `os.environ["DEPLOYFIX_ROOT"]` →
	// 三个候选路径（已过 `Path(...).resolve()`）。
	//
	// 为什么单独一条缝：参考实现里那次 `import sys`（**函数内**）没法用模块属性顶掉，
	// 而金标必须能控制这三个输入（否则金标会跟着"跑 regen 那台机器"变）。
	LookupInstallRoot func(inputs []string, environ func(string) string) []string
	// Which `shutil.which(name)`（找 `dpkg` / `dpkg-deb` / `dpkg-scanpackages`）。
	Which func(name string) string
	// ErrorType 复刻 `type(exc).__name__`（**只用在会展示给用户的文案里**）。
	// 生产实现给 Go 侧最接近的归类名；金标/验收注入参考实现真正会给出的那个类名
	// （见 `util.go` 的 `systemErrorType` 注释：在本层硬猜就是造一条参考实现里不存在的判据）。
	ErrorType func(err error) string
	// DpkgHasPackage 复刻 `_dpkg_has_package(name)`：dpkg 数据库里有没有这个包。
	//
	// 为什么单独一条缝：它是**参考实现自己的模块级函数**（不是"读机器"的原语），
	// 而它里面又走 `shutil.which` + `subprocess.run`。把它整条提出来当缝，
	// 机内那两处就都收在生产实现里（金标注入假件时一次进程都不起）。
	DpkgHasPackage func(name string) bool
	// Run 子进程原语（`subprocess.run`；**生产实现挂子进程闸门**）。
	Run RunFunc
	// GateEnv 读闸门环境（生产 = `os.Getenv`；单测/验收传"全空"以**只跑闸门关着的那条路**）。
	GateEnv func(string) string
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

// ── 复用点的薄封装（**判据只有那一份**）────────────────────────────────────

// platformCandidates 复用 `internal/artifacts.PlatformCandidates`（**平台词表只有那一份**）。
func platformCandidates(key string) []string { return artifacts.PlatformCandidates(key) }

// joinPath 宿主路径拼接（词法收口到 `internal/hostpath`）。
//
// **归一成 posix 分隔符**：这一层的路径会**进契约**（`Filename:` / `sources_line` /
// 状态文件的键），金标在 Linux 上生成、也要能在 Windows 上重放 —— 所以边界上统一用 `/`
// （§10.4 第 123 条：路径进过输入、也进过期望值，两侧必须同形）。
func joinPath(base string, names ...string) string {
	return hostpath.AsPosix(hostpath.Join(base, names...))
}

// parentOf 取父目录（`Path(p).parent`）。
func parentOf(path string) string { return hostpath.Parent(path) }

// baseNameOf 取最后一段（`Path(p).name`）。
func baseNameOf(path string) string { return hostpath.Name(path) }

// hostPathOf 是宿主路径的**展示形态**（`str(Path(p))`）。
func hostPathOf(path string) string { return hostpath.Str(path) }

// asPosix 是把宿主路径拼进 URL / `Release` 的索引名时用的形态。
//
// **为什么必须显式转**（§10.4 第 123 条的新形态）：Python 的 `Path` 在 Windows 上
// `str()` 也会给反斜杠，但**拼 URL 与写 `Packages` 的 `Filename` 时用的是 `/`**；
// 而 `str(Path)` 在两侧都做了一次规范化。为了让"金标在 Linux 上生成、在 Windows 上重放"
// 一模一样，这里在**边界**上显式转一次 posix（词法仍来自 `internal/hostpath`）。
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

// pyjsonIndent2 复刻 `json.dumps(v, ensure_ascii=False, indent=2)`（**保序**，末尾无换行）。
func pyjsonIndent2(value any) (string, error) { return pyjson.Indent(value, "  ") }

// runText 复刻 `subprocess.run(argv, capture_output=True, text=True, errors="replace",
// timeout=N, cwd=…, check=False)` 的返回形状（**子进程唯一入口**在 `internal/proc`）。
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

// absPath 复刻 `Path(p).resolve()`（词法归一；**不解析符号链接**）。
//
// 返回值**归一成 posix**：它会被拼进 `Filename:` / `Release` 的相对名 / 状态文件，
// 而那些都是跨平台的契约（§10.4 第 123 条）。
func absPath(path string) string {
	absolute, err := filepath.Abs(path)
	if err != nil {
		absolute = filepath.Clean(path)
	}
	return hostpath.AsPosix(filepath.Clean(absolute))
}

// ReadManifestFile 复刻 `read_manifest(path)`：读本地清单文件（**不联网**）。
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

// WriteManifest 复刻 `write_manifest(manifest, path)`：`mkdir -p` + `json.dumps(indent=2)`。
//
// **落盘字节是契约**（更新器按它读）：`indent=2` + `ensure_ascii=False`
// + **末尾没有换行**（`write_text` 不加换行）—— 这一条由金标逐字节钉住。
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

// StrftimeC 是 Go 版的 `strftime`：只支持参考实现用到的两个格式串
// （`"%Y-%m-%dT%H:%M:%SZ"` 与 `"%a, %d %b %Y %H:%M:%S +0000"`）。
//
// 为什么不引第三方：这两个格式串是**契约的一部分**（`released_at` 与 apt 的 `Date`
// 都会被工具与 apt 自己解析），所以这里手写并**在金标里逐字冻住**。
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
