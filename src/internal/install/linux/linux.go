// Package linux 是 `linux_package.py`（877 行）的 Go 实现（P4 第二块）：
// **Linux 发行形态** —— 把客户端 onedir 产物打成 `.deb`（系统级）或 `.AppImage`（单文件），
// 外加 zip 那一件的落点/命名（由 `internal/artifacts` 与 `internal/packaging` 提供）。
//
// 参考实现的三条纪律照抄（用户可见行为，不是内部整洁问题）：
//
//  1. **不静默装别人的东西**：`.deb` 的 `Depends` **留空**（产物自带解释器）；GUI 窗口要的
//     GTK 栈放 `Suggests`（**不自动拉**）；容器后端（docker/podman）**绝不**写进依赖
//     （ADR-3；`DECISIONS.md` D5 把这条钉成判据）。两种包都不能破例。
//  2. **不改用户数据**：包里只有程序，`~/.deployfix` 由程序自己建，卸载/删文件**不动**它。
//  3. **能验才算做完**：`.deb` 用 `dpkg-deb --info/-c` 看元数据；AppImage 用
//     `unsquashfs -o <offset> -ll` 看清单（`-o` 不能省：镜像头部是 runtime）。
//
// # 注入面（这一层会读机器 / 写机器 / 起子进程 / 出网）
//
//	FS         `pathlib.Path` 的**读+写**两面（含 open/read/write/chmod/mkdir/rglob/cwd/home）
//	Shutil     `shutil` 的 which / copy2 / rmtree / copyfileobj
//	Run        `subprocess.run`（`dpkg-deb` / `mksquashfs` / `unsquashfs`）—— **只能从
//	           `internal/proc` 起**（源码守卫盯着）
//	TempDir    `tempfile.mkdtemp`
//	Platform   `platform.machine()` / `platform.system()`
//	Environ    `os.environ.get`
//	HTTPGet    `_http_get_bytes`（AppImage runtime 的下载；`fetch_runtime` 的 `fetcher`
//	           参数是**另一条缝** —— 参考实现把它当参数传进来，照抄）
//	GateEnv    读三道闸门
//
// # 闸门（默认全关，挂在**生产原语**上）
//
//	Run            → `DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS`（与 intake / compose / reuse /
//	                 envfp / sandbox / tools / verify / k8senv / selfcheck / deps **逐字节相同**）
//	HTTPGet        → `DEPLOYFIX_LINUX_PACKAGE_ALLOW_NETWORK`（本层新增）
//	FS 的**写面**   → `DEPLOYFIX_LINUX_PACKAGE_ALLOW_WRITE`（本层新增）
//
// 关着时原语自己如实回错（点名环境变量 + "未执行"），**不是**参考实现里
// "找不到 dpkg-deb" / "mksquashfs 失败" 那个形状。落痕哨兵 `ExternalCalls()` /
// `NetworkCalls()` / `WriteCalls()` 关着时恒 0。
package linux

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"math/big"
	"sort"
	"strings"
	"sync/atomic"

	"deployfix/src/internal/gateenv"
	"deployfix/src/internal/pyjson"
)

// ── 常量表（**逐字节照抄**参考实现；常量表也是契约）──────────────────────────

const (
	// PackageName 包名（`Package:` 字段与产物名共用）。
	PackageName = "deployfix"
	// PayloadDir 产物落在哪（系统级）。
	PayloadDir = "/opt/deployfix"
	// BinDir 启动器落在哪。
	BinDir = "/usr/bin"
	// DesktopDir 桌面入口落在哪。
	DesktopDir = "/usr/share/applications"
	// DocDir 包内 README 落在哪。
	DocDir = "/usr/share/doc/deployfix"
	// LauncherName 启动器名。
	LauncherName = "deployfix"
	// LauncherMode 启动器落盘后的权限位。
	//
	// 启动器是**纯文本条目**（不是拷过来的文件），`WriteText` 只给 0644 ⇒ 不打这一下，
	// 用户装完敲 `deployfix` 就是 `Permission denied`（v0.56.87 修；桌面入口的
	// `Exec=deployfix` 同一条链）。参考实现当年也没打，所以是真装机才暴露的缺陷。
	LauncherMode = 0o755
	// ExeName 主程序名（产物里的可执行文件名）。
	ExeName = "DeployFix"
	// AppDirPayload AppDir 里的落点（与 `.deb` 的 `/opt/deployfix` 对齐）。
	AppDirPayload = "opt/deployfix"
	// AppImageRuntimeBase runtime 的下载地址模板。
	//
	// ⚠ **钉在版本 tag 上，不许改回 `continuous`**（v0.56.87 修）：`continuous` 是上游
	// **可变标签** —— 2026-09-28 它被原地重新发布过（`runtime-x86_64` 换成另一个二进制），
	// 于是"URL 指向可变标签 + 哈希钉死"这一对**必然漂移**：真出 AppImage 100% 报
	// `runtime 的 sha256 不匹配（拒绝使用未校验的 runtime）`，读起来还像被投毒。
	// 改成不可变的 `20251108` 之后，URL 与 `AppImageRuntimeSHA256` 一起冻住。
	AppImageRuntimeTag = "20251108"
	// AppImageRuntimeBase 由 AppImageRuntimeTag 拼出（见上）。
	AppImageRuntimeBase = "https://github.com/AppImage/type2-runtime/releases/download/" +
		AppImageRuntimeTag + "/runtime-{arch}"
	// AppImageMagic 拼出来的文件必须以 ELF 开头（runtime 在前）。
	AppImageMagic = "\x7fELF"
	// Suggests GTK 栈（**只提示可选件**，绝不写进 Depends）。
	Suggests = "gir1.2-webkit2-4.0, python3-gi"
	// DefaultMaintainer `Maintainer:` 字段的缺省值。
	DefaultMaintainer = "DeployFix <noreply@example.com>"
	// DefaultDescription `Description:` 的缺省值（用户可见文案，逐字）。
	DefaultDescription = "妙手（DeployFix）：开源项目部署排障与部署托底。" +
		"自带运行时，装完即用；数据在 ~/.deployfix，卸载不会动它。"
)

// AppImageRuntimeSHA256 runtime 的哈希（**钉死在代码里**：这是从网上取的、会被执行的
// 二进制，属于最敏感的一类下载，不做"下了就用"）。换 runtime 时必须**手动**更新这两个值。
//
// ⚠ 这两个值对应的是 `AppImageRuntimeTag`（**不可变版本 tag** `20251108`）的产物，
// 不是 `continuous`。上游一重新发布 `continuous`，那边的哈希就会变（v0.56.87 实测：
// `continuous` 的 x86_64 已漂到 `156f4bdbde9c52d0…`，而这里的旧值属于更早的某次发布）。
var AppImageRuntimeSHA256 = map[string]string{
	"x86_64":  "2fca8b443c92510f1483a883f60061ad09b46b978b2631c807cd873a47ec260d",
	"aarch64": "00cbdfcf917cc6c0ff6d3347d59e0ca1f7f45a6df1a428a0d6d8a78664d87444",
}

var debArchAliases = map[string]string{
	"x86_64": "amd64", "amd64": "amd64", "aarch64": "arm64", "arm64": "arm64",
}

var appImageArchAliases = map[string]string{
	"amd64": "x86_64", "x64": "x86_64", "arm64": "aarch64",
}

// ── 错误 ─────────────────────────────────────────────────────────────────────

// PackageError 打包失败（消息可直接展示：缺工具 / 产物不对 / runtime 校验不过）。
type PackageError struct{ Msg string }

func (e *PackageError) Error() string { return e.Msg }

func packageErrorf(format string, args ...any) error {
	return &PackageError{Msg: fmt.Sprintf(format, args...)}
}

// ── 闸门（默认全关；命名沿用既有家族）───────────────────────────────────────

const (
	// EnvAllowSubprocess 闸门：真起子进程（`dpkg-deb` / `mksquashfs` / `unsquashfs`）。
	// 与 intake / compose / reuse / envfingerprint / sandbox / tools / verify / k8senv /
	// selfcheck / deps **逐字节相同**（装配守卫里有相等断言）。
	EnvAllowSubprocess = "DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS"
	// EnvAllowNetwork 闸门：真出网（取 AppImage runtime）。
	EnvAllowNetwork = "DEPLOYFIX_LINUX_PACKAGE_ALLOW_NETWORK"
	// EnvAllowWrite 闸门：真写盘（staging 树 / AppDir / 缓存目录）。
	EnvAllowWrite = "DEPLOYFIX_LINUX_PACKAGE_ALLOW_WRITE"
)

// GateNote 是"这一步没做，因为闸门关着"的如实措辞（**点名环境变量**）。
func GateNote(env string) string { return "（未执行：闸门未开：" + env + "=1）" }

// GateClosedError 生产原语在闸门关着时交回的 error。
type GateClosedError struct {
	Env  string
	What string
}

func (e GateClosedError) Error() string {
	return e.What + "未执行（闸门未开：" + e.Env + "=1）"
}

// Is 让 `errors.Is(err, ErrSubprocessGateClosed)` 按**闸门名**判等（值类型）。
func (e GateClosedError) Is(target error) bool {
	switch other := target.(type) {
	case GateClosedError:
		return other.Env == e.Env
	case *GateClosedError:
		return other != nil && other.Env == e.Env
	}
	return false
}

// 三个单例（生产原语用）。
var (
	ErrSubprocessGateClosed = GateClosedError{Env: EnvAllowSubprocess, What: "命令"}
	ErrNetworkGateClosed    = GateClosedError{Env: EnvAllowNetwork, What: "runtime 下载"}
	ErrWriteGateClosed      = GateClosedError{Env: EnvAllowWrite, What: "写盘"}
)

// GateClosedSubprocess 如实回答"子进程闸门是不是关着"。
func GateClosedSubprocess(getenv func(string) string) bool {
	return !gateenv.On(getenv, EnvAllowSubprocess)
}

// GateClosedNetwork 如实回答"出网闸门是不是关着"。
func GateClosedNetwork(getenv func(string) string) bool {
	return !gateenv.On(getenv, EnvAllowNetwork)
}

// GateClosedWrite 如实回答"写盘闸门是不是关着"。
func GateClosedWrite(getenv func(string) string) bool {
	return !gateenv.On(getenv, EnvAllowWrite)
}

// ── 落痕哨兵（闸门关着时恒 0；只在**生产**原语里 +1）────────────────────────

var (
	externalCalls atomic.Int64
	networkCalls  atomic.Int64
	writeCalls    atomic.Int64
)

// ExternalCalls 生产子进程原语真的起了几次进程。
func ExternalCalls() int64 { return externalCalls.Load() }

// NetworkCalls 生产出网原语真的取了几次 runtime。
func NetworkCalls() int64 { return networkCalls.Load() }

// WriteCalls 生产写盘原语真的写了几次（staging / AppDir / 缓存）。
func WriteCalls() int64 { return writeCalls.Load() }

// ResetSentinels 把三个落痕哨兵清零（单测 / 验收分段测量用；生产代码不调）。
func ResetSentinels() {
	externalCalls.Store(0)
	networkCalls.Store(0)
	writeCalls.Store(0)
}

// ── 原语接口 ─────────────────────────────────────────────────────────────────

// FileStat 是 `Path.stat()` 的那三个被用到的字段。
type FileStat struct {
	Size  int64
	Mode  int
	Mtime float64
}

// FileHandle 是 `Path.open(...)` 的句柄（读 / 写）。
type FileHandle interface {
	// Path 这个句柄打开的是哪个路径（`copyfileobj` 要记它）。
	Path() string
	// Read 读至多 size 字节（`size < 0` 读到底）；读完给空切片。
	Read(size int) ([]byte, error)
	// Write 写一段字节。
	Write(data []byte) (int, error)
	// Close 关掉（**不进契约**：参考实现从不显式 close，只是 `with` 退出）。
	Close() error
}

// PathFS 是这一层的文件系统原语（**读+写两面**）。
type PathFS interface {
	IsFile(path string) bool
	IsDir(path string) bool
	Exists(path string) bool
	IsSymlink(path string) bool
	Stat(path string) (FileStat, error)
	ReadText(path string) (string, error)
	ReadBytes(path string) ([]byte, error)
	// OpenRead 对应 `Path(p).open("rb")`。
	OpenRead(path string) (FileHandle, error)
	// OpenWrite 对应 `Path(p).open("wb")`（截断）。
	OpenWrite(path string) (FileHandle, error)
	// Rglob 对应 `Path(root).rglob(pattern)`（递归；返回**完整路径**）。
	Rglob(root string, pattern string) []string
	// Glob 对应 `Path(base).glob(pattern)`（**一层**；结果已排序 —— 参考实现在调用点
	// `sorted()` 过，本层把它收进原语，口径一致）。
	Glob(base string, pattern string) []string
	// Resolve 对应 `Path(p).resolve()`。
	Resolve(path string) string
	// Cwd 对应 `Path.cwd()`。
	Cwd() string
	// Home 对应 `Path.home()`（`os.path.expanduser("~")`）。
	Home() string
	// ExpandUser 对应 `Path(p).expanduser()`（纯字符串操作）。
	ExpandUser(path string) string

	MkdirAll(path string) error
	WriteText(path string, text string, newline string) error
	WriteBytes(path string, data []byte) error
	Chmod(path string, mode int) error
	RemoveAll(path string) error
	Copy2(src string, dst string) error
	// CopyFileObj 对应 `shutil.copyfileobj(src, dst)`（返回拷贝的字节数）。
	CopyFileObj(src FileHandle, dst FileHandle) (int, error)
}

// ShutilOps 是 `shutil` 这一层用到的四个名字。
type ShutilOps interface {
	// Which 对应 `shutil.which(name)`（找不到 → 空串）。
	Which(name string) string
	// Copy2 对应 `shutil.copy2(src, dst)`。
	Copy2(src string, dst string) error
	// Rmtree 对应 `shutil.rmtree(path, ignore_errors=…)`。
	Rmtree(path string, ignoreErrors bool) error
}

// RunOptions 复刻参考实现真正传进去的两个关键字参数（**cwd 从不传** —— 照抄）。
type RunOptions struct {
	TimeoutSeconds *int
	Env            map[string]string
}

// RunResult 是 `subprocess.run(...)` 的三个被用到的字段。
type RunResult struct {
	Code   int
	Stdout string
	Stderr string
}

// RunFunc 是子进程唯一入口（生产实现只能走 `internal/proc`）。
type RunFunc func(argv []string, opts RunOptions) (*RunResult, error)

// PlatformFacts 对应 `platform.machine()` / `platform.system()`。
type PlatformFacts interface {
	Machine() string
	System() string
}

// Fetcher 是 `fetch_runtime(fetcher=…)` 那条缝（**函数参数也是注入点**，§10.4 第 138 条）。
type Fetcher func(url string, timeoutSeconds float64) ([]byte, error)

// ── 注入面 ───────────────────────────────────────────────────────────────────

// Deps 这一层的注入点（**逐个点名**，`Require()` 缺哪个 panic 哪个）。
type Deps struct {
	FS       PathFS
	Shutil   ShutilOps
	Run      RunFunc
	TempDir  func(prefix string) string
	Platform PlatformFacts
	Environ  func(name string) (string, bool)
	HTTPGet  Fetcher
	GateEnv  func(string) string
}

// Require 逐个点名缺的注入点。缺一个都会给出"看着像成功"的假结论：
// 缺 `FS` 会静默什么都不铺、缺 `Run` 会产出一个没打过包的"成品"、
// 缺 `HTTPGet` 会把"没下到 runtime"伪装成"哈希不符"。
func (d Deps) Require() {
	missing := []string{}
	check := func(name string, present bool) {
		if !present {
			missing = append(missing, name)
		}
	}
	check("FS", d.FS != nil)
	check("Shutil", d.Shutil != nil)
	check("Run", d.Run != nil)
	check("TempDir", d.TempDir != nil)
	check("Platform", d.Platform != nil)
	check("Environ", d.Environ != nil)
	check("HTTPGet", d.HTTPGet != nil)
	check("GateEnv", d.GateEnv != nil)
	if len(missing) > 0 {
		panic("linux: 打包层缺少注入点 " + strings.Join(missing, "、") +
			"（缺一个都会给出「看着像成功」的假结论，见 docs/go-architecture.md §10.4 第 33/43 条）")
	}
}

// InjectionPointCount 是 `Deps` 的注入点个数（装配守卫用它钉"别悄悄少一个"）。
func InjectionPointCount() int { return 8 }

// ── 小工具 ───────────────────────────────────────────────────────────────────

// pyRound 复刻 Python 的 `round(x, ndigits)`（**半值取偶**，按 double 的**精确二进制值**舍入）。
//
// 不能直接用 `math.Round`（半值远离零）、不能先格式化再解析（0.15 的最短表示是 "0.15"，
// 而它的精确值是 0.1499999…，两者在边界上给出不同答案），也不能用 `big.Float.Int`
// （它**截断**：0.9536…×10 → 9，而 Python 给 10）。所以走 `big.Rat`（精确有理数）+
// 显式的"半值取偶"。
func pyRound(value float64, digits int) float64 {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return value
	}
	ratio := new(big.Rat).SetFloat64(value)
	if ratio == nil {
		return value
	}
	factor := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(digits)), nil)
	scaled := new(big.Rat).Mul(ratio, new(big.Rat).SetInt(factor))
	sign := scaled.Sign()
	absolute := new(big.Rat).Abs(scaled)
	numerator, denominator := absolute.Num(), absolute.Denom()
	quotient, remainder := new(big.Int).QuoRem(numerator, denominator, new(big.Int))
	twice := new(big.Int).Mul(remainder, big.NewInt(2))
	switch compared := twice.Cmp(denominator); {
	case compared > 0:
		quotient.Add(quotient, big.NewInt(1))
	case compared == 0 && quotient.Bit(0) == 1:
		quotient.Add(quotient, big.NewInt(1))
	}
	if sign < 0 {
		quotient.Neg(quotient)
	}
	result := new(big.Rat).SetFrac(quotient, factor)
	out, _ := result.Float64()
	return out
}

// IterFiles 复刻 `_iter_files(root)`：`sorted(root.rglob("*"))` 里的**文件**（保序）。
//
// **排序在调用点做**（参考实现的 `sorted()` 就在那里）：`Rglob` 原语给的是枚举顺序。
func (d Deps) IterFiles(root string) ([]string, error) {
	items := d.FS.Rglob(root, "*")
	sort.Strings(items)
	out := []string{}
	for _, item := range items {
		if d.FS.IsFile(item) {
			out = append(out, item)
		}
	}
	return out, nil
}

// Sha256Of 对应 `sha256_of(path)`：按 1 MiB 块读（**读几次也是契约**），返回十六进制。
func (d Deps) Sha256Of(path string) (string, error) {
	handle, err := d.FS.OpenRead(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = handle.Close() }()
	digest := sha256.New()
	for {
		block, err := handle.Read(1 << 20)
		if err != nil {
			return "", err
		}
		if len(block) == 0 {
			break
		}
		digest.Write(block)
	}
	return hex.EncodeToString(digest.Sum(nil)), nil
}

// ── 打包层的常量表（金标 `constants` 那一段用）───────────────────────────────

// Constants 把这一层所有会被用户看见的口径常量交给金标对账。
func Constants() *pyjson.Object {
	sha := pyjson.NewObject()
	for _, key := range []string{"x86_64", "aarch64"} {
		sha.Set(key, AppImageRuntimeSHA256[key])
	}
	deb := pyjson.NewObject()
	for _, key := range []string{"x86_64", "amd64", "aarch64", "arm64"} {
		deb.Set(key, debArchAliases[key])
	}
	appimg := pyjson.NewObject()
	for _, key := range []string{"amd64", "x64", "arm64"} {
		appimg.Set(key, appImageArchAliases[key])
	}
	return pyjson.NewObjectFrom(
		pyjson.F("PACKAGE_NAME", PackageName),
		pyjson.F("PAYLOAD_DIR", PayloadDir),
		pyjson.F("BIN_DIR", BinDir),
		pyjson.F("DESKTOP_DIR", DesktopDir),
		pyjson.F("DOC_DIR", DocDir),
		pyjson.F("LAUNCHER_NAME", LauncherName),
		pyjson.F("EXE_NAME", ExeName),
		pyjson.F("APPDIR_PAYLOAD", AppDirPayload),
		pyjson.F("APPIMAGE_RUNTIME_BASE", AppImageRuntimeBase),
		pyjson.F("APPIMAGE_RUNTIME_SHA256", sha),
		pyjson.F("APPIMAGE_MAGIC", AppImageMagic),
		pyjson.F("SUGGESTS", Suggests),
		pyjson.F("DEB_ARCH_ALIASES", deb),
		pyjson.F("APPIMAGE_ARCH_ALIASES", appimg),
	)
}
