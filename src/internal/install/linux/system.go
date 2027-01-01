package linux

import (
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"deployfix/src/internal/hostpath"
	"deployfix/src/internal/proc"
)

// SystemOptions 生产装配里"由调用方决定"的部分。
type SystemOptions struct {
	GateEnv func(string) string
}

func System(opts SystemOptions) Deps {
	getenv := opts.GateEnv
	if getenv == nil {
		getenv = os.Getenv
	}
	deps := Deps{
		FS:       systemFS{getenv: getenv},
		Shutil:   systemShutil{getenv: getenv},
		Run:      gatedRun(getenv),
		TempDir:  systemTempDir(getenv),
		Platform: systemPlatform{},
		Environ: func(name string) (string, bool) {
			value, ok := os.LookupEnv(name)
			return value, ok
		},
		HTTPGet: gatedHTTPGet(getenv),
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
			return nil, errors.New("linux: 空 argv")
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

func gatedHTTPGet(getenv func(string) string) Fetcher {
	return func(url string, timeoutSeconds float64) ([]byte, error) {
		if GateClosedNetwork(getenv) {
			return nil, ErrNetworkGateClosed
		}
		networkCalls.Add(1)
		client := &http.Client{Transport: &http.Transport{Proxy: nil}}
		if timeoutSeconds > 0 {
			client.Timeout = time.Duration(timeoutSeconds * float64(time.Second))
		}
		request, err := http.NewRequest(http.MethodGet, url, nil)
		if err != nil {
			return nil, err
		}
		request.Header.Set("User-Agent", "DeployFix-packager")
		response, err := client.Do(request)
		if err != nil {
			return nil, err
		}
		defer func() { _ = response.Body.Close() }()
		return io.ReadAll(response.Body)
	}
}

func systemTempDir(getenv func(string) string) func(string) string {
	return func(prefix string) string {
		if GateClosedWrite(getenv) {
			return filepath.Join(os.TempDir(), prefix+"denied")
		}
		writeCalls.Add(1)
		dir, err := os.MkdirTemp("", prefix)
		if err != nil {
			return filepath.Join(os.TempDir(), prefix+"tmp")
		}
		return dir
	}
}

type systemFS struct {
	getenv func(string) string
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
	_, err := os.Lstat(path)
	return err == nil
}

func (f systemFS) IsSymlink(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.Mode()&os.ModeSymlink != 0
}

func (f systemFS) Stat(path string) (FileStat, error) {
	info, err := os.Stat(path)
	if err != nil {
		return FileStat{}, err
	}
	return FileStat{Size: info.Size(), Mode: posixMode(info),
		Mtime: float64(info.ModTime().UnixNano()) / 1e9}, nil
}

func (f systemFS) ReadText(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

func (f systemFS) ReadBytes(path string) ([]byte, error) { return os.ReadFile(path) }

// OpenRead 对应 `Path(p).open("rb")`（读面，不挂闸门）。
func (f systemFS) OpenRead(path string) (FileHandle, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	return &systemHandle{file: file, path: path}, nil
}

func (f systemFS) OpenWrite(path string) (FileHandle, error) {
	if GateClosedWrite(f.getenv) {
		return nil, ErrWriteGateClosed
	}
	writeCalls.Add(1)
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return nil, err
	}
	return &systemHandle{file: file, path: path}, nil
}

func (f systemFS) Rglob(root string, pattern string) []string {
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

func (f systemFS) Glob(base string, pattern string) []string {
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

func (f systemFS) Resolve(path string) string { return hostpath.Resolve(path) }

func (f systemFS) Cwd() string {
	dir, err := os.Getwd()
	if err != nil {
		return "."
	}
	return hostpath.Str(dir)
}

func (f systemFS) Home() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return hostpath.Str(home)
}

func (f systemFS) ExpandUser(path string) string { return hostpath.ExpandUser(path, f.Home()) }

func (f systemFS) MkdirAll(path string) error {
	if path == "" {
		return nil
	}
	if GateClosedWrite(f.getenv) {
		return ErrWriteGateClosed
	}
	writeCalls.Add(1)
	return os.MkdirAll(path, 0o755)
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
	return os.WriteFile(path, []byte(converted), 0o644)
}

func (f systemFS) WriteBytes(path string, data []byte) error {
	if GateClosedWrite(f.getenv) {
		return ErrWriteGateClosed
	}
	writeCalls.Add(1)
	return os.WriteFile(path, data, 0o644)
}

func (f systemFS) Chmod(path string, mode int) error {
	if GateClosedWrite(f.getenv) {
		return ErrWriteGateClosed
	}
	writeCalls.Add(1)
	return os.Chmod(path, os.FileMode(mode))
}

func (f systemFS) RemoveAll(path string) error {
	if GateClosedWrite(f.getenv) {
		return ErrWriteGateClosed
	}
	writeCalls.Add(1)
	return os.RemoveAll(path)
}

func (f systemFS) Copy2(src string, dst string) error {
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
	if info, statErr := os.Stat(src); statErr == nil {
		if err := os.WriteFile(dst, data, info.Mode().Perm()); err != nil {
			return err
		}
		return os.Chtimes(dst, time.Now(), info.ModTime())
	}
	return os.WriteFile(dst, data, 0o644)
}

func (f systemFS) CopyFileObj(src FileHandle, dst FileHandle) (int, error) {
	if GateClosedWrite(f.getenv) {
		return 0, ErrWriteGateClosed
	}
	total := 0
	for {
		block, err := src.Read(1 << 16)
		if err != nil {
			return total, err
		}
		if len(block) == 0 {
			break
		}
		written, err := dst.Write(block)
		if err != nil {
			return total, err
		}
		total += written
	}
	return total, nil
}

// systemHandle 生产句柄（`*os.File` 的薄包装；`Read(size<0)` 读到底）。
type systemHandle struct {
	file *os.File
	path string
}

func (h *systemHandle) Path() string { return h.path }

func (h *systemHandle) Read(size int) ([]byte, error) {
	if size < 0 {
		return io.ReadAll(h.file)
	}
	buffer := make([]byte, size)
	count, err := h.file.Read(buffer)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	return buffer[:count], nil
}

func (h *systemHandle) Write(data []byte) (int, error) { return h.file.Write(data) }

func (h *systemHandle) Close() error { return h.file.Close() }

// systemShutil 生产 `shutil` 这一层用到的四个名字（写面挂闸门）。
type systemShutil struct {
	getenv func(string) string
}

func (s systemShutil) Which(name string) string {
	found, err := execLookPath(name)
	if err != nil {
		return ""
	}
	return found
}

func (s systemShutil) Copy2(src string, dst string) error {
	return systemFS{getenv: s.getenv}.Copy2(src, dst)
}

func (s systemShutil) Rmtree(path string, ignoreErrors bool) error {
	if GateClosedWrite(s.getenv) {
		if ignoreErrors {
			return nil
		}
		return ErrWriteGateClosed
	}
	writeCalls.Add(1)
	err := os.RemoveAll(path)
	if ignoreErrors {
		return nil
	}
	return err
}

type systemPlatform struct{}

func (systemPlatform) Machine() string { return hostMachine() }
func (systemPlatform) System() string  { return hostSystem() }

// execLookPath 是 `shutil.which` 的对位（单独抽出来是为了让源码守卫看清"这里没有别的子进程"）。
func execLookPath(name string) (string, error) { return lookPath(name) }
