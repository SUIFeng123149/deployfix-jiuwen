package packaging

import (
	"archive/zip"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"deployfix/src/internal/hostpath"
	"deployfix/src/internal/proc"
)

// BuildOptions 是构建面生产装配里"由调用方决定"的部分。
type BuildOptions struct {
	GateEnv func(string) string
	Version func() string
}

func SystemBuild(opts BuildOptions) BuildDeps {
	getenv := opts.GateEnv
	if getenv == nil {
		getenv = os.Getenv
	}
	version := opts.Version
	if version == nil {
		version = func() string { return "" }
	}
	deps := BuildDeps{
		FS:      buildSystemFS{getenv: getenv},
		Zip:     systemZip{getenv: getenv},
		Run:     gatedRun(getenv),
		Environ: func(name string) (string, bool) { value, ok := os.LookupEnv(name); return value, ok },
		Which: func(name string) string {
			found, err := execLookPath(name)
			if err != nil {
				return ""
			}
			return found
		},
		Clock: systemClock{},
		Executable: func() string {
			path, err := os.Executable()
			if err != nil {
				return ""
			}
			return path
		},
		Version: version,
		GateEnv: getenv,
	}
	deps.Require()
	return deps
}

// ── 生产原语 ────────────────────────────────────────────────────────────────

func gatedRun(getenv func(string) string) RunFunc {
	return func(argv []string, opts RunOptions) (*RunResult, error) {
		if GateClosedSubprocess(getenv) {
			return nil, ErrSubprocessGateClosed
		}
		if len(argv) == 0 {
			return nil, errors.New("packaging: 空 argv")
		}
		externalCalls.Add(1)
		options := proc.Options{}
		if opts.TimeoutSeconds != nil && *opts.TimeoutSeconds > 0 {
			options.Timeout = time.Duration(*opts.TimeoutSeconds) * time.Second
		}
		if len(opts.Env) > 0 {
			options.Env = proc.EnvironWith(opts.Env)
		}
		result, err := proc.RunText(argv, options)
		if err != nil {
			return nil, err
		}
		return &RunResult{Code: result.ReturnCode, Stdout: result.Stdout, Stderr: result.Stderr}, nil
	}
}

type buildSystemFS struct {
	getenv func(string) string
}

func (f buildSystemFS) IsFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

func (f buildSystemFS) IsDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func (f buildSystemFS) Exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

func (f buildSystemFS) Stat(path string) (FileStat, error) {
	info, err := os.Stat(path)
	if err != nil {
		return FileStat{}, err
	}
	return FileStat{Size: info.Size(), Mode: posixMode(info),
		Mtime: float64(info.ModTime().UnixNano()) / 1e9}, nil
}

func (f buildSystemFS) ReadText(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

func (f buildSystemFS) ReadBytes(path string) ([]byte, error) { return os.ReadFile(path) }

func (f buildSystemFS) Rglob(root string, pattern string) []string {
	out := []string{}
	_ = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if entry.IsDir() {
			return nil
		}
		matched, matchErr := filepath.Match(pattern, entry.Name())
		if matchErr == nil && matched {
			out = append(out, hostpath.Str(path))
		}
		return nil
	})
	return out
}

func (f buildSystemFS) Glob(base string, pattern string) []string {
	out := []string{}
	entries, err := os.ReadDir(base)
	if err != nil {
		return out
	}
	for _, entry := range entries {
		matched, matchErr := filepath.Match(pattern, entry.Name())
		if matchErr == nil && matched {
			out = append(out, hostpath.Str(filepath.Join(base, entry.Name())))
		}
	}
	sort.Strings(out)
	return out
}

func (f buildSystemFS) Resolve(path string) string { return hostpath.Resolve(path) }

func (f buildSystemFS) MkdirAll(path string) error {
	if path == "" {
		return nil
	}
	if GateClosedWrite(f.getenv) {
		return ErrWriteGateClosed
	}
	writeCalls.Add(1)
	return os.MkdirAll(path, 0o755)
}

func (f buildSystemFS) WriteText(path string, text string, newline string) error {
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
	return os.WriteFile(path, []byte(converted), 0o644)
}

func (f buildSystemFS) WriteBytes(path string, data []byte) error {
	if GateClosedWrite(f.getenv) {
		return ErrWriteGateClosed
	}
	writeCalls.Add(1)
	return os.WriteFile(path, data, 0o644)
}

func (f buildSystemFS) Chmod(path string, mode int) error {
	if GateClosedWrite(f.getenv) {
		return ErrWriteGateClosed
	}
	writeCalls.Add(1)
	return os.Chmod(path, os.FileMode(mode))
}

func (f buildSystemFS) RemoveAll(path string) error {
	if GateClosedWrite(f.getenv) {
		return ErrWriteGateClosed
	}
	writeCalls.Add(1)
	return os.RemoveAll(path)
}

func (f buildSystemFS) Copy2(src string, dst string) error {
	if GateClosedWrite(f.getenv) {
		return ErrWriteGateClosed
	}
	writeCalls.Add(1)
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	info, statErr := os.Stat(src)
	if statErr != nil {
		return os.WriteFile(dst, data, 0o644)
	}
	if err := os.WriteFile(dst, data, info.Mode().Perm()); err != nil {
		return err
	}
	return os.Chtimes(dst, time.Now(), info.ModTime())
}

type systemZip struct {
	getenv func(string) string
}

func (z systemZip) Create(path string, compression int) (ZipWriter, error) {
	if GateClosedWrite(z.getenv) {
		return nil, ErrWriteGateClosed
	}
	writeCalls.Add(1)
	file, err := os.Create(path)
	if err != nil {
		return nil, err
	}
	method := uint16(zip.Deflate)
	if compression != ZipDeflated {
		method = zip.Store
	}
	return &systemZipWriter{writer: zip.NewWriter(file), file: file, method: method}, nil
}

// systemZipWriter 生产 zip 写入器。
type systemZipWriter struct {
	writer *zip.Writer
	file   *os.File
	method uint16
}

func (w *systemZipWriter) Write(info ZipInfo, data []byte) error {
	header := &zip.FileHeader{
		Name:   info.Name,
		Method: w.method,
	}
	header.CreatorVersion = 3 << 8
	header.SetModTime(time.Date(info.DateTime[0], time.Month(info.DateTime[1]),
		info.DateTime[2], info.DateTime[3], info.DateTime[4], info.DateTime[5],
		0, time.UTC))
	header.ExternalAttrs = info.ExternalAttr
	entry, err := w.writer.CreateHeader(header)
	if err != nil {
		return err
	}
	_, err = entry.Write(data)
	return err
}

func (w *systemZipWriter) Close() error {
	if err := w.writer.Close(); err != nil {
		_ = w.file.Close()
		return err
	}
	return w.file.Close()
}

// systemClock 生产时钟。
type systemClock struct{}

func (systemClock) Now() float64 { return float64(time.Now().UnixNano()) / 1e9 }

func (systemClock) Gmtime(seconds float64) TimeParts {
	return fromGoTime(time.Unix(int64(seconds), 0).UTC())
}

func (systemClock) Localtime(seconds float64) TimeParts {
	return fromGoTime(time.Unix(int64(seconds), 0).Local())
}

func (systemClock) Strftime(format string, parts TimeParts) string {
	replacements := []struct {
		token string
		value string
	}{
		{"%Y", pad4(parts.Year)},
		{"%m", pad2(parts.Month)},
		{"%d", pad2(parts.Day)},
		{"%H", pad2(parts.Hour)},
		{"%M", pad2(parts.Min)},
		{"%S", pad2(parts.Sec)},
		{"%j", pad2(0)},
	}
	out := format
	for _, item := range replacements {
		out = strings.ReplaceAll(out, item.token, item.value)
	}
	return out
}

func fromGoTime(value time.Time) TimeParts {
	return TimeParts{Year: value.Year(), Month: int(value.Month()), Day: value.Day(),
		Hour: value.Hour(), Min: value.Minute(), Sec: value.Second()}
}

func pad2(value int) string {
	if value < 10 {
		return "0" + itoa(value)
	}
	return itoa(value)
}

func pad4(value int) string {
	text := itoa(value)
	for len(text) < 4 {
		text = "0" + text
	}
	return text
}

func itoa(value int) string {
	if value == 0 {
		return "0"
	}
	negative := value < 0
	if negative {
		value = -value
	}
	digits := []byte{}
	for value > 0 {
		digits = append([]byte{byte('0' + value%10)}, digits...)
		value /= 10
	}
	if negative {
		return "-" + string(digits)
	}
	return string(digits)
}

func posixMode(info os.FileInfo) int {
	mode := int(info.Mode().Perm())
	switch {
	case info.Mode()&os.ModeSymlink != 0:
		mode |= 0o120000
	case info.IsDir():
		mode |= 0o040000
	default:
		mode |= 0o100000
	}
	return mode
}

func execLookPath(name string) (string, error) { return lookPath(name) }

// lookPath 只查 PATH（不 spawn）。
func lookPath(name string) (string, error) { return exec.LookPath(name) }
