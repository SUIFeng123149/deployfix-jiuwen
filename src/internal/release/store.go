package release

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"

	"deployfix/src/internal/config"
	"deployfix/src/internal/gateenv"
	"deployfix/src/internal/install"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
)

// 这一份是**闸门 / 落痕哨兵 / 清单读写 / 状态文件 / sha256 / 文件系统原语**。

// ── 闸门（默认全关）─────────────────────────────────────────────────────────

const (
	// EnvAllowNetwork 闸门：真出网（查 `versions.json` + 下载更新包）。
	// **本层新增的同类命名**（与 llm / verify / selfcheck / kb 的 network 闸门**都不同名**
	// —— 撞名 = 用户开一道连带开了另一道）。
	EnvAllowNetwork = "DEPLOYFIX_RELEASE_ALLOW_NETWORK"
	// EnvAllowWrite 闸门：真写盘（发行目录 / `versions.json` / `update.json` / apt 仓库）。
	// **本层新增的同类命名**（与 selfcheck / deps 的写闸门**都不同名**）。
	EnvAllowWrite = "DEPLOYFIX_RELEASE_ALLOW_WRITE"
	// EnvAllowSubprocess 闸门：真起子进程（`dpkg -s` / `dpkg-deb -f` / `dpkg-scanpackages`）。
	// 与 intake / compose / reuse / envfingerprint / sandbox / tools / verify / k8senv /
	// selfcheck / deps **逐字节相同**（装配守卫里有相等断言）。
	EnvAllowSubprocess = "DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS"
)

// GateNote 是"这一步没做，因为闸门关着"的如实措辞（**点名环境变量**）。
func GateNote(env string) string {
	return "（未执行：闸门未开：" + env + "=1）"
}

// GateClosedError 是闸门关着时交回的 error（**点名环境变量**，措辞是"未执行"——
// **不是**"试过了但失败"那个形状）。
type GateClosedError struct {
	Env  string
	What string
}

func (e GateClosedError) Error() string {
	return e.What + "未执行（闸门未开：" + e.Env + "=1）"
}

// Is 让 `errors.Is` 按**闸门名**判等（值类型）。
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
	// ErrNetworkGateClosed 查清单 / 下载的闸门关着。
	ErrNetworkGateClosed = GateClosedError{Env: EnvAllowNetwork, What: "更新检查"}
	// ErrWriteGateClosed 写盘的闸门关着。
	ErrWriteGateClosed = GateClosedError{Env: EnvAllowWrite, What: "写盘"}
	// ErrSubprocessGateClosed 子进程的闸门关着。
	ErrSubprocessGateClosed = GateClosedError{Env: EnvAllowSubprocess, What: "命令"}
)

// GateClosedNetwork 如实回答"网络闸门是不是关着"。
func GateClosedNetwork(getenv func(string) string) bool {
	return !gateenv.On(getenv, EnvAllowNetwork)
}

// GateClosedWrite 如实回答"写盘闸门是不是关着"。
func GateClosedWrite(getenv func(string) string) bool {
	return !gateenv.On(getenv, EnvAllowWrite)
}

// GateClosedSubprocess 如实回答"子进程闸门是不是关着"。
func GateClosedSubprocess(getenv func(string) string) bool {
	return !gateenv.On(getenv, EnvAllowSubprocess)
}

// IsGateClosed 认出"闸门关着"这一类错误。
func IsGateClosed(err error) bool {
	if err == nil {
		return false
	}
	var typed GateClosedError
	return errors.As(err, &typed)
}

// ── 落痕哨兵 ────────────────────────────────────────────────────────────────
//
// 三个哨兵在**真出网 / 真写盘 / 真起子进程之前** +1。关着闸门时它们恒 0 ——
// 这是"闸门挂在生产原语上、而不是挂在业务层"的机械证据（§10.4 第 108 条）。

var (
	externalCalls atomic.Int64
	networkCalls  atomic.Int64
	writeCalls    atomic.Int64
)

// ExternalCalls 生产子进程原语真的起了几次进程（`dpkg -s` / `dpkg-deb -f` / `dpkg-scanpackages`）。
func ExternalCalls() int64 { return externalCalls.Load() }

// NetworkCalls 生产网络原语真的发了几次请求（查清单 + 下载包）。
func NetworkCalls() int64 { return networkCalls.Load() }

// WriteCalls 生产写盘原语真的写了几次（`write_manifest` / apt 仓库的每个产物 / 状态文件）。
func WriteCalls() int64 { return writeCalls.Load() }

// ResetSentinels 把三个落痕哨兵清零（单测 / 验收分段测量用；生产代码不调）。
func ResetSentinels() {
	externalCalls.Store(0)
	networkCalls.Store(0)
	writeCalls.Store(0)
}

// ── sha256（**必校**）──────────────────────────────────────────────────────

// SHA256Of 算文件的 sha256 —— **读面走注入的文件系统**。
//
// 为什么必须走注入面（而不是 `os.Open`）：金标里的"文件"在虚拟文件表里，
// 生产里在真盘上。判据（分块读 + 内容是哈希的输入）两侧一模一样，
// 但**读的那个动作**必须能替换 —— 否则金标会去读真盘（一次真读盘，而且必然失败）。
func SHA256Of(deps Deps, path string) (string, error) {
	data, err := deps.FS.ReadBytes(path)
	if err != nil {
		return "", err
	}
	return sha256Hex(data), nil
}

// SHA256File 是"直接读真盘"的那一份（给不走 `Deps` 的调用方用；**不挂闸门** ——
// 读自己的安装目录不是外部副作用）。判据与 `SHA256Of` 完全一致（同一个哈希实现）。
func SHA256File(path string) (string, error) {
	handle, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = handle.Close() }()
	hasher := sha256.New()
	buffer := make([]byte, 1<<20)
	for {
		n, readErr := handle.Read(buffer)
		if n > 0 {
			_, _ = hasher.Write(buffer[:n])
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return "", readErr
		}
	}
	return hex.EncodeToString(hasher.Sum(nil)), nil
}

// sha256Hex 算字节的 sha256（apt 的 `SHA256` 字段用它）。
func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// VerifyPackage 校验下载包：**hash 对得上才算成功**（空期望值 = 拒绝，宁可失败也不放行）。
//
// 四条说明文案**逐字照抄**（它会展示给用户）：
//
//	文件不存在：<path>
//	清单里没有 sha256：拒绝安装未校验的包
//	sha256 不匹配：期望 <前16>… 实际 <前16>…
//	sha256 校验通过（<前16>…）
func VerifyPackage(deps Deps, path, expectedSHA256 string) (bool, string) {
	if !deps.FS.IsFile(path) {
		return false, "文件不存在：" + hostPathOf(path)
	}
	if expectedSHA256 == "" {
		return false, "清单里没有 sha256：拒绝安装未校验的包"
	}
	actual, err := SHA256Of(deps, path)
	if err != nil {
		return false, "文件不存在：" + hostPathOf(path)
	}
	if actual != expectedSHA256 {
		return false, "sha256 不匹配：期望 " + pytext.TruncateRunes(expectedSHA256, 16) + "… 实际 " +
			pytext.TruncateRunes(actual, 16) + "…"
	}
	return true, "sha256 校验通过（" + pytext.TruncateRunes(actual, 16) + "…）"
}

// ── 数据根目录 / 状态文件 ───────────────────────────────────────────────────

// DataRoot 复刻 `data_root(config)`：`config["home"]` > `APP_DIR`。
//
// `config` 为空或没有 `home` → 回落到 `internal/config` 的 `AppDir`
// （**数据目录的口径只有那一份**，本层不重算一遍 `~/.deployfix`）。
func DataRoot(cfg *pyjson.Object) string {
	if home := pyStr(cfg, "home"); home != "" {
		return config.ExpandUser(home)
	}
	return config.AppDir
}

// StatePath 复刻 `state_path(config)` = `data_root(config) / "update.json"`。
func StatePath(cfg *pyjson.Object) string {
	return filepath.Join(DataRoot(cfg), StateName)
}

// LastCheck 复刻 `last_check(config)`：上次检查结果（给 UI/CLI 看，**不联网**）。
//
// 读不出来就当没有（空对象），**绝不抛** —— 参考实现是
// `except (OSError, json.JSONDecodeError): return {}`。
//
// 读盘走**注入的文件系统**（金标里是假件 —— 这一条一次真读盘也不发生）。
func LastCheck(deps Deps, cfg *pyjson.Object) *pyjson.Object {
	raw, err := deps.FS.ReadText(StatePath(cfg))
	if err != nil {
		return pyjson.NewObject()
	}
	obj, err := pyjson.DecodeObject([]byte(raw))
	if err != nil {
		return pyjson.NewObject()
	}
	return obj
}

// ── 文件系统原语（生产实现；写面挂写闸门）──────────────────────────────────

// systemFS 是这一层的生产文件系统原语：读面不挂闸门；**写面挂写闸门**，
// 关着时一个字节都不落盘（`ErrWriteGateClosed`，点名环境变量）。
type systemFS struct {
	getenv func(string) string
}

// osPath 把这一层的 posix 归一形态换回宿主形态（Windows 需要反斜杠）。
//
// 这一层的**业务变量一律 posix**（路径会进契约：`Filename:` / `sources_line` /
// 状态文件的键），只有真正碰机器的那一刻才换回来 —— 边界越少越不容易漏。
func osPath(path string) string {
	if filepath.Separator == '/' {
		return path
	}
	return filepath.FromSlash(path)
}

func (f systemFS) IsFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

func (f systemFS) IsDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func (f systemFS) Exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func (f systemFS) StatSize(path string) (int64, bool) {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return 0, false
	}
	return info.Size(), true
}

// ReadBytes 对应 `Path(p).open("rb").read()`（sha256 与结构检查都走它）。
func (f systemFS) ReadBytes(path string) ([]byte, error) { return os.ReadFile(path) }

// HasInstallManifest 生产实现：`<root>/install.json` 是一份能解析的 JSON 对象。
//
// **必须容忍 UTF-8 BOM**（v0.56.43 真机踩到）：PowerShell 的
// `Set-Content -Encoding utf8` / 记事本另存写出来的 JSON 常带 BOM，读成 `utf-8`
// 会直接抛 → 清单变"没有" → 更新时报「没有安装记录」：用户的安装明明好好的，却更新不了。
func (f systemFS) HasInstallManifest(root string) bool {
	path := filepath.Join(osPath(root), InstallManifestName)
	if !f.IsFile(path) {
		return false
	}
	text, err := f.ReadText(path)
	if err != nil {
		return false
	}
	_, decodeErr := pyjson.DecodeObject([]byte(strings.TrimPrefix(text, "\uFEFF")))
	return decodeErr == nil
}

// ReadZIP 生产实现：把包整个读出来（真解压走 `ExtractZip`）。
func (f systemFS) ReadZIP(path string) ([]byte, error) { return os.ReadFile(osPath(path)) }

// InstallManifest 生产实现：`ci.read_manifest(root)` 的完整形态（读 + 解析，失败回 nil）。
//
// 与 `HasInstallManifest` 同一份判据的实现（**必须容忍 UTF-8 BOM**），只是返回体不同。
func (f systemFS) InstallManifest(root string) *pyjson.Object {
	path := filepath.Join(osPath(root), InstallManifestName)
	if !f.IsFile(path) {
		return nil
	}
	text, err := f.ReadText(path)
	if err != nil {
		return nil
	}
	obj, decodeErr := pyjson.DecodeObject([]byte(strings.TrimPrefix(text, "\uFEFF")))
	if decodeErr != nil {
		return nil
	}
	return obj
}

// Move 生产实现：`shutil.move` —— **改名换位优先**（同卷时原子、且运行中的实例句柄跟着走），
// 垮卷 / 目标已存在（`EXDEV` / Windows 上 `os.Rename` 对已存在的目标会拒）才退化成
// "复制 + 删源"。
//
// **退化那一支必须能搬目录**（P4 第十一块的 Windows 真机验收抓出来的第二处）：
// 参考实现的 `shutil.move` 对目录是 `copytree` + `rmtree`，而 `.update/payload` 这一步
// 正好是**搬一个目录**、并且**可能垮卷**（staging 在 `tempfile.gettempdir()` 与安装根不
// 总在同一个盘 —— 参考实现自己的注释就写着"跨卷时自动退化成拷贝"）。
// 原来的退化支是 `os.ReadFile(source)`：对目录**必然失败**（Windows 上是
// "The system cannot find the path specified"）⇒ `_prepare_deferred_apply` 静默返回 None，
// 用户只看到"挪不动旧安装"、拿不到 `.update\apply.cmd`。现在按目录递归复制。
func (f systemFS) Move(source, target string) error {
	if GateClosedWrite(f.getenv) {
		return ErrWriteGateClosed
	}
	writeCalls.Add(1)
	if err := os.Rename(osPath(source), osPath(target)); err == nil {
		return nil
	}
	info, err := os.Stat(osPath(source))
	if err != nil {
		return err
	}
	if info.IsDir() {
		if err := copyTreeDeep(osPath(source), osPath(target)); err != nil {
			return err
		}
		return os.RemoveAll(osPath(source))
	}
	data, err := os.ReadFile(osPath(source))
	if err != nil {
		return err
	}
	mode := os.FileMode(0o644)
	mode = info.Mode().Perm()
	if err := os.MkdirAll(osPath(parentOf(target)), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(osPath(target), data, mode); err != nil {
		return err
	}
	return os.RemoveAll(osPath(source))
}

// copyTreeDeep 是"垮卷时把一整个目录搬到另一处"（`shutil.copytree(src, dst, symlinks=True)`
// 的最小实现：目录递归 + 文件按原权限位写；符号链接当普通文件读 —— 与 `update.go` 里
// `copyTree` 的口径一致，但**不限深度**）。
func copyTreeDeep(source string, target string) error {
	if err := os.MkdirAll(target, 0o755); err != nil {
		return err
	}
	entries, err := os.ReadDir(source)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		from := filepath.Join(source, entry.Name())
		to := filepath.Join(target, entry.Name())
		if entry.IsDir() {
			if err := copyTreeDeep(from, to); err != nil {
				return err
			}
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			// 符号链接按**普通文件**读（与 `copyTree` 同一口径；不复制链接本身）。
			if data, readErr := os.ReadFile(from); readErr == nil {
				if err := os.WriteFile(to, data, 0o644); err != nil {
					return err
				}
				continue
			}
			continue
		}
		data, err := os.ReadFile(from)
		if err != nil {
			return err
		}
		if err := os.WriteFile(to, data, info.Mode().Perm()); err != nil {
			return err
		}
	}
	return nil
}

// Chmod 生产实现：`Path.chmod(mode)`（AppImage 那一步的 `0o755`）。
func (f systemFS) Chmod(path string, mode uint32) error {
	if GateClosedWrite(f.getenv) {
		return ErrWriteGateClosed
	}
	writeCalls.Add(1)
	return os.Chmod(osPath(path), os.FileMode(mode&0o777))
}

// ExtractZip 生产实现：**转发给安装器那一份**（`internal/install.ExtractZip`）——
// "不还原权限位"那条坑的实现只有一处（D29：自造第二份解压就是判据分叉）。
//
// 本层先看自己的写闸门（这一步真写盘），安装器那一层再看它自己的（谁的原语谁挂闸门）。
func (f systemFS) ExtractZip(archive string, target string) error {
	if GateClosedWrite(f.getenv) {
		return ErrWriteGateClosed
	}
	writeCalls.Add(1)
	installDeps := install.System(install.SystemOptions{GateEnv: f.getenv})
	return install.ExtractZip(installDeps, archive, target)
}

// ReadText 对应 `read_text(encoding="utf-8")`（坏字节用 U+FFFD 顶替）。
func (f systemFS) ReadText(path string) (string, error) {
	data, err := os.ReadFile(osPath(path))
	if err != nil {
		return "", err
	}
	return strings.ToValidUTF8(string(data), "\uFFFD"), nil
}

func (f systemFS) WriteText(path string, text string) error {
	if GateClosedWrite(f.getenv) {
		return ErrWriteGateClosed
	}
	writeCalls.Add(1)
	return os.WriteFile(osPath(path), []byte(text), 0o644)
}

func (f systemFS) WriteBytes(path string, data []byte) error {
	if GateClosedWrite(f.getenv) {
		return ErrWriteGateClosed
	}
	writeCalls.Add(1)
	return os.WriteFile(osPath(path), data, 0o644)
}

func (f systemFS) MkdirAll(path string) error {
	if path == "" {
		return nil
	}
	if GateClosedWrite(f.getenv) {
		return ErrWriteGateClosed
	}
	writeCalls.Add(1)
	return os.MkdirAll(osPath(path), 0o755)
}

// MkdirTemp 造临时目录（`tempfile.mkdtemp`）：**不进 `calls`**，但**仍挂写闸门** ——
// 真写盘这件事没有变，只是"这一步是临时目录"不该进契约。
func (f systemFS) MkdirTemp(path string) error {
	if GateClosedWrite(f.getenv) {
		return ErrWriteGateClosed
	}
	return os.MkdirAll(osPath(path), 0o700)
}

// RemoveTemp 删临时目录（`shutil.rmtree(..., ignore_errors=True)`）：**不进 `calls`**。
func (f systemFS) RemoveTemp(path string) error {
	if GateClosedWrite(f.getenv) {
		return ErrWriteGateClosed
	}
	return os.RemoveAll(osPath(path))
}

// Compress 是"gzip 那一步"的记账缝：**字节由业务层的 `gzipBytes` 产出**
// （`mtime=0` 的字节确定性在那一处），这里只把"记了一次账"这件事暴露出来。
func (f systemFS) Compress(path string, data []byte) ([]byte, error) { return data, nil }

// DirExists 与 `IsDir` 一样判，但**不记账**。
func (f systemFS) DirExists(path string) bool {
	info, err := os.Stat(osPath(path))
	return err == nil && info.IsDir()
}

// CopyFile 复刻 `shutil.copy2`（内容 + 权限位；**时间戳不承诺**，登记在有意差异里）。
func (f systemFS) CopyFile(source, target string) error {
	if GateClosedWrite(f.getenv) {
		return ErrWriteGateClosed
	}
	writeCalls.Add(1)
	data, err := os.ReadFile(osPath(source))
	if err != nil {
		return err
	}
	mode := os.FileMode(0o644)
	if info, statErr := os.Stat(osPath(source)); statErr == nil {
		mode = info.Mode().Perm()
	}
	return os.WriteFile(osPath(target), data, mode)
}

// RemoveAll 复刻 `shutil.rmtree`（写面；不存在不算错 —— 与 `ignore_errors=True` 同形）。
func (f systemFS) RemoveAll(path string) error {
	if GateClosedWrite(f.getenv) {
		return ErrWriteGateClosed
	}
	writeCalls.Add(1)
	return os.RemoveAll(osPath(path))
}

// Remove 复刻 `Path.unlink(missing_ok=True)`（写面）。
func (f systemFS) Remove(path string) error {
	if GateClosedWrite(f.getenv) {
		return ErrWriteGateClosed
	}
	writeCalls.Add(1)
	if err := os.Remove(osPath(path)); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// IsInstallRoot 生产实现：`<root>/install.json` 是一份**能解析的** JSON 对象。
//
// **必须容忍 UTF-8 BOM**（v0.56.43 真机踩到）：PowerShell 的
// `Set-Content -Encoding utf8` / 记事本另存写出来的 JSON 常带 BOM，读成 `utf-8`
// 会直接抛 → 清单变"没有" → 更新时报「没有安装记录」：用户的安装明明好好的，却更新不了。
func (f systemFS) IsInstallRoot(root string) bool {
	path := filepath.Join(osPath(root), InstallManifestName)
	if !f.IsFile(path) {
		return false
	}
	text, err := f.ReadText(path)
	if err != nil {
		return false
	}
	_, decodeErr := pyjson.DecodeObject([]byte(strings.TrimPrefix(text, "\uFEFF")))
	return decodeErr == nil
}

// Glob 复刻 `sorted(root.glob(pattern))`（**参考实现就带了 `sorted`** → 字典序是契约）。
func (f systemFS) Glob(root, pattern string) []string {
	matches, err := filepath.Glob(filepath.Join(osPath(root), pattern))
	if err != nil {
		return nil
	}
	sortStrings(matches)
	return matches
}

// Rename 复刻 `Path.rename`（写面）。
func (f systemFS) Rename(source, target string) error {
	if GateClosedWrite(f.getenv) {
		return ErrWriteGateClosed
	}
	writeCalls.Add(1)
	return os.Rename(osPath(source), osPath(target))
}

// ── 子进程原语（生产实现；挂子进程闸门）────────────────────────────────────

// systemRun 生产子进程原语（**闸门挂在它身上**：关着时一个进程都不起）。
//
// **子进程只能从 `internal/proc` 起**（源码守卫 `TestNoBareExecOutsideProcPackage`）——
// 容错解码 + 隐藏控制台 + 超时 + 杀子进程只有那一处实现。
func systemRun(getenv func(string) string) RunFunc {
	return func(argv []string, options RunOptions) (*RunResult, error) {
		if GateClosedSubprocess(getenv) {
			return nil, ErrSubprocessGateClosed
		}
		if len(argv) == 0 {
			return nil, errors.New("release: 空 argv")
		}
		externalCalls.Add(1)
		result, err := runText(argv, options)
		if err != nil {
			return nil, err
		}
		return result, nil
	}
}
