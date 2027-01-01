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

const (
	EnvAllowNetwork    = "DEPLOYFIX_RELEASE_ALLOW_NETWORK"
	EnvAllowWrite      = "DEPLOYFIX_RELEASE_ALLOW_WRITE"
	EnvAllowSubprocess = "DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS"
)

func GateNote(env string) string {
	return "（未执行：闸门未开：" + env + "=1）"
}

type GateClosedError struct {
	Env  string
	What string
}

func (e GateClosedError) Error() string {
	return e.What + "未执行（闸门未开：" + e.Env + "=1）"
}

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

func ResetSentinels() {
	externalCalls.Store(0)
	networkCalls.Store(0)
	writeCalls.Store(0)
}

func SHA256Of(deps Deps, path string) (string, error) {
	data, err := deps.FS.ReadBytes(path)
	if err != nil {
		return "", err
	}
	return sha256Hex(data), nil
}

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

func DataRoot(cfg *pyjson.Object) string {
	if home := pyStr(cfg, "home"); home != "" {
		return config.ExpandUser(home)
	}
	return config.AppDir
}

func StatePath(cfg *pyjson.Object) string {
	return filepath.Join(DataRoot(cfg), StateName)
}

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

type systemFS struct {
	getenv func(string) string
}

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

func (f systemFS) MkdirTemp(path string) error {
	if GateClosedWrite(f.getenv) {
		return ErrWriteGateClosed
	}
	return os.MkdirAll(osPath(path), 0o700)
}

func (f systemFS) RemoveTemp(path string) error {
	if GateClosedWrite(f.getenv) {
		return ErrWriteGateClosed
	}
	return os.RemoveAll(osPath(path))
}

func (f systemFS) Compress(path string, data []byte) ([]byte, error) { return data, nil }

func (f systemFS) DirExists(path string) bool {
	info, err := os.Stat(osPath(path))
	return err == nil && info.IsDir()
}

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

func (f systemFS) RemoveAll(path string) error {
	if GateClosedWrite(f.getenv) {
		return ErrWriteGateClosed
	}
	writeCalls.Add(1)
	return os.RemoveAll(osPath(path))
}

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

func (f systemFS) Glob(root, pattern string) []string {
	matches, err := filepath.Glob(filepath.Join(osPath(root), pattern))
	if err != nil {
		return nil
	}
	sortStrings(matches)
	return matches
}

func (f systemFS) Rename(source, target string) error {
	if GateClosedWrite(f.getenv) {
		return ErrWriteGateClosed
	}
	writeCalls.Add(1)
	return os.Rename(osPath(source), osPath(target))
}

// ── 子进程原语（生产实现；挂子进程闸门）────────────────────────────────────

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
