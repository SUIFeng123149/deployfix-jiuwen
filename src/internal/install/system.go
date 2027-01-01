package install

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"deployfix/src/internal/artifacts"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/shellenv"
)

// SystemOptions 是生产装配里"由调用方决定"的部分。
type SystemOptions struct {
	GateEnv func(string) string
}

func System(opts SystemOptions) Deps {
	getenv := opts.GateEnv
	if getenv == nil {
		getenv = os.Getenv
	}
	return Deps{
		FS:          systemFS{getenv: getenv},
		ZIP:         systemZIP{},
		Run:         systemRun(getenv),
		Which:       systemWhich,
		Environ:     getenv,
		HomeDir:     osUserHomeDir,
		Platform:    func() string { return runtime.GOOS },
		OSName:      func() string { return osName() },
		Executable:  osExecutable,
		Frozen:      func() bool { return false },
		TempDir:     os.TempDir,
		Mkdtemp:     gatedMkdtemp(getenv),
		GMTime:      func() time.Time { return time.Now().UTC() },
		Strftime:    StrftimeC,
		PlatformKey: func() string { return artifacts.PlatformKey("", "") },
		UnregisterARP: func() error {
			return &NotMigratedError{
				Function: "win_setup.unregister_arp",
				Depends:  "调用方装配注入（生产装配点 = `internal/install/win.System`）",
				Why: "父层**拿不到** ARP 删除面：`internal/install/win` 已经 import 本层，" +
					"反过来 import 它就是一个包环（Go 不允许）⇒ 由调用方在装配处覆盖。" +
					"自造第二份删除实现同样是错的（D29）",
			}
		},
		ErrorType:     systemErrorType,
		GateEnv:       getenv,
		DesktopDir:    systemDesktopDir(getenv, osUserHomeDir),
		ShortcutWrite: systemShortcutWrite(getenv),
		BundleForm:    systemBundleForm,
		WipeNotice: func(target string) (WipeNotice, bool) {
			return WipeNoticeFor(Deps{FS: systemFS{getenv: getenv}}, target)
		},
	}.Require()
}

func systemBundleForm(bundle string) (BundleForm, bool) {
	form := BundleForm{Platforms: map[string]string{}}
	var text string
	if info, err := os.Stat(bundle); err == nil && info.IsDir() {
		raw, readErr := os.ReadFile(filepath.Join(bundle, BundleManifest))
		if readErr != nil {
			return BundleForm{}, false
		}
		text = string(raw)
	} else {
		archive, err := zip.OpenReader(bundle)
		if err != nil {
			return BundleForm{}, false
		}
		defer func() { _ = archive.Close() }()
		found := false
		for _, entry := range archive.File {
			if entry.Name != BundleManifest {
				continue
			}
			handle, openErr := entry.Open()
			if openErr != nil {
				return BundleForm{}, false
			}
			raw, readErr := io.ReadAll(handle)
			_ = handle.Close()
			if readErr != nil {
				return BundleForm{}, false
			}
			text, found = string(raw), true
			break
		}
		if !found {
			return BundleForm{}, false
		}
	}
	obj, decodeErr := pyjson.DecodeObject([]byte(stripBOM(text)))
	if decodeErr != nil {
		return BundleForm{}, false
	}
	form.Version = pyStr(obj, "version")
	form.Runtime = pyStr(obj, "runtime")
	if entrypoints := objOf(mustGet(obj, "entrypoints")); entrypoints != nil {
		form.PosixEntry = pyStr(entrypoints, "posix")
		form.WindowsEntry = pyStr(entrypoints, "windows")
	}
	if platforms := objOf(mustGet(obj, "platforms")); platforms != nil {
		for _, field := range platforms.Fields() {
			if name := pyStrOf(field.Value); name != "" {
				form.Platforms[field.Key] = name
			}
		}
	}
	return form, true
}

// ── 平台自身信息 ────────────────────────────────────────────────────────────

func osName() string {
	if runtime.GOOS == "windows" {
		return "nt"
	}
	return "posix"
}

func osExecutable() string {
	path, err := os.Executable()
	if err != nil {
		return ""
	}
	return path
}

func osUserHomeDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return home
}

// ── 子进程原语（生产实现；挂子进程闸门）────────────────────────────────────

func systemRun(getenv func(string) string) RunFunc {
	return func(argv []string, options RunOptions) (*RunResult, error) {
		if GateClosedSubprocess(getenv) {
			return nil, ErrSubprocessGateClosed
		}
		if len(argv) == 0 {
			return nil, errors.New("install: 空 argv")
		}
		externalCalls.Add(1)
		return runText(argv, options)
	}
}

func gatedMkdtemp(getenv func(string) string) func(string) (string, error) {
	return func(prefix string) (string, error) {
		if GateClosedWrite(getenv) {
			return "", ErrWriteGateClosed
		}
		writeCalls.Add(1)
		return os.MkdirTemp("", prefix)
	}
}

// ── zip 原语（只读，不挂闸门）──────────────────────────────────────────────

type systemZIP struct{}

func (systemZIP) Infolist(archive string) ([]ZIPEntry, error) {
	reader, err := zip.OpenReader(osPath(archive))
	if err != nil {
		return nil, err
	}
	defer func() { _ = reader.Close() }()
	out := make([]ZIPEntry, 0, len(reader.File))
	for _, item := range reader.File {
		out = append(out, ZIPEntry{
			Filename:     item.Name,
			IsDir:        item.FileInfo().IsDir(),
			ExternalAttr: item.ExternalAttrs,
		})
	}
	return out, nil
}

func (systemZIP) Read(archive string, filename string) ([]byte, error) {
	reader, err := zip.OpenReader(osPath(archive))
	if err != nil {
		return nil, err
	}
	defer func() { _ = reader.Close() }()
	for _, item := range reader.File {
		if item.Name != filename {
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

type systemFS struct {
	getenv func(string) string
}

// 源码守卫要求 `os.Chmod` 的权限位是 `os.FileMode`。
func fileModeOf(mode uint32) os.FileMode { return os.FileMode(mode & 0o777) }

func osPath(path string) string {
	if filepath.Separator == '/' {
		return path
	}
	return filepath.FromSlash(path)
}

// contractPath 是反向的一半：把宿主路径换回 posix 契约形态。
func contractPath(path string) string {
	if filepath.Separator == '/' {
		return path
	}
	return filepath.ToSlash(path)
}

func (f systemFS) IsFile(path string) bool {
	info, err := os.Stat(osPath(path))
	return err == nil && info.Mode().IsRegular()
}

func (f systemFS) IsDir(path string) bool {
	info, err := os.Stat(osPath(path))
	return err == nil && info.IsDir()
}

func (f systemFS) Exists(path string) bool {
	_, err := os.Stat(osPath(path))
	return err == nil
}

func (f systemFS) StatSize(path string) (int64, bool) {
	info, err := os.Stat(osPath(path))
	if err != nil || info.IsDir() {
		return 0, false
	}
	return info.Size(), true
}

func (f systemFS) ReadBytes(path string) ([]byte, error) { return os.ReadFile(osPath(path)) }

func (f systemFS) ReadText(path string) (string, error) {
	data, err := os.ReadFile(osPath(path))
	if err != nil {
		return "", err
	}
	return strings.ToValidUTF8(string(data), "\uFFFD"), nil
}

func (f systemFS) SHA256Stream(path string) (string, error) {
	data, err := os.ReadFile(osPath(path))
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

func (f systemFS) WriteText(path string, text string) error {
	if GateClosedWrite(f.getenv) {
		return ErrWriteGateClosed
	}
	writeCalls.Add(1)
	return os.WriteFile(osPath(path), []byte(text), 0o644)
}

func (f systemFS) WriteStream(path string, data []byte) error {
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

func (f systemFS) Chmod(path string, mode uint32) error {
	if GateClosedWrite(f.getenv) {
		return ErrWriteGateClosed
	}
	writeCalls.Add(1)
	return os.Chmod(osPath(path), fileModeOf(mode))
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

func (f systemFS) RemoveAll(path string) error {
	if GateClosedWrite(f.getenv) {
		return ErrWriteGateClosed
	}
	writeCalls.Add(1)
	return os.RemoveAll(osPath(path))
}

func (f systemFS) IterDir(path string) ([]string, error) {
	entries, err := os.ReadDir(osPath(path))
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(entries))
	for _, entry := range entries {
		out = append(out, contractPath(filepath.Join(osPath(path), entry.Name())))
	}
	sort.Strings(out)
	return out, nil
}

func (f systemFS) Resolve(path string) string {
	base := path
	if !filepath.IsAbs(osPath(path)) {
		if cwd, err := os.Getwd(); err == nil {
			base = filepath.Join(cwd, osPath(path))
		}
	}
	return contractPath(filepath.Clean(base))
}

func (f systemFS) Rglob(root string, pattern string) []string {
	out := []string{}
	base := osPath(root)
	_ = filepath.WalkDir(base, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if path == base {
			return nil
		}
		matched, matchErr := filepath.Match(pattern, entry.Name())
		if matchErr != nil || !matched {
			return nil
		}
		out = append(out, contractPath(path))
		return nil
	})
	sort.Strings(out)
	return out
}

func (f systemFS) Access(path string) bool {
	info, err := os.Stat(osPath(path))
	if err != nil {
		return false
	}
	return info.Mode().Perm()&0o111 != 0
}

// ── 环境里找命令（`shutil.which`）──────────────────────────────────────────

func systemWhich(name string) string {
	if strings.TrimSpace(name) == "" {
		return ""
	}
	if strings.ContainsAny(name, `/\`) {
		if info, err := os.Stat(name); err == nil && !info.IsDir() {
			return name
		}
		return ""
	}
	path := os.Getenv("PATH")
	for _, dir := range strings.Split(path, string(os.PathListSeparator)) {
		if dir == "" {
			continue
		}
		for _, candidate := range whichCandidates(dir, name) {
			info, err := os.Stat(candidate)
			if err != nil || info.IsDir() {
				continue
			}
			if whichIsExecutable(info) {
				return candidate
			}
		}
	}
	return wellKnownPowerShell(name, os.Getenv, func(path string) bool {
		info, err := os.Stat(path)
		return err == nil && !info.IsDir()
	})
}

func wellKnownPowerShell(name string, getenv func(string) string, isFile func(string) bool) string {
	base := strings.ToLower(filepath.Base(strings.ReplaceAll(strings.TrimSpace(name), `\`, "/")))
	if base != "powershell" && base != "powershell.exe" && base != "pwsh" && base != "pwsh.exe" {
		return ""
	}
	want7 := base == "pwsh" || base == "pwsh.exe"
	for _, candidate := range shellenv.PowerShellWellKnown(getenv) {
		if want7 && !strings.HasSuffix(strings.ToLower(candidate), "pwsh.exe") {
			continue
		}
		if isFile != nil && isFile(candidate) {
			return candidate
		}
	}
	return ""
}

func pathExts() []string {
	if runtime.GOOS != "windows" {
		return []string{""}
	}
	raw := strings.TrimSpace(os.Getenv("PATHEXT"))
	if raw == "" {
		raw = ".COM;.EXE;.BAT;.CMD"
	}
	out := []string{}
	for _, item := range strings.Split(raw, ";") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		if !strings.HasPrefix(item, ".") {
			item = "." + item
		}
		out = append(out, strings.ToLower(item))
	}
	return out
}

func whichCandidates(dir string, name string) []string {
	exts := pathExts()
	if runtime.GOOS == "windows" {
		lower := strings.ToLower(name)
		for _, ext := range exts {
			if strings.HasSuffix(lower, ext) {
				return []string{filepath.Join(dir, name)}
			}
		}
	}
	out := make([]string, 0, len(exts))
	for _, ext := range exts {
		out = append(out, filepath.Join(dir, name+ext))
	}
	return out
}

// whichIsExecutable POSIX 看执行位；Windows 上"存在且不是目录"就算数
// （`os.access(f, X_OK)` 在 Windows 上对任何存在的文件都回真）。
func whichIsExecutable(info os.FileInfo) bool {
	if runtime.GOOS == "windows" {
		return true
	}
	return info.Mode().Perm()&0o111 != 0
}

// ── 异常类名 ───────────────────────────────────────────────────────────────

func systemErrorType(err error) string {
	if err == nil {
		return ""
	}
	switch {
	case IsGateClosed(err):
		return "GateClosedError"
	case errors.Is(err, os.ErrNotExist):
		return "FileNotFoundError"
	case errors.Is(err, os.ErrPermission):
		return "PermissionError"
	case errors.Is(err, os.ErrDeadlineExceeded):
		return "TimeoutExpired"
	}
	return "OSError"
}
