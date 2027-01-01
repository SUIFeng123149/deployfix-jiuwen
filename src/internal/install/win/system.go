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

// SystemOptions 是生产装配里"由调用方决定"的部分。
type SystemOptions struct {
	GateEnv func(string) string
}

func System(opts SystemOptions) Deps {
	getenv := opts.GateEnv
	if getenv == nil {
		getenv = os.Getenv
	}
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
		DockerPlan:        nil,
		DockerDetect:      nil,
		DockerInstall:     nil,
		ErrorType:         systemErrorType,
		GateEnv:           getenv,

		PerformInstall: nil,
		StdinIsTTY:     systemStdinIsTTY,
		// 控制台两条平台原语：Windows 真实现 / 其它平台如实回"没有"（`console_*.go`）。
		StdoutPresent: systemStdoutPresent,
		AttachConsole: systemAttachConsole,
		GUIAvailable:  func() (bool, error) { return false, notMigratedGUI("win_setup_gui.gui_available") },
		RunGUI: func(string, GUIRunOptions) (*pyjson.Object, error) {
			return nil, notMigratedGUI("win_setup_gui.run_gui")
		},
	}
	deps.PerformInstall = func(payload string, o PerformInstallOptions) (*pyjson.Object, error) {
		return PerformInstall(deps, payload, o)
	}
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
	wireParentUnregisterARP(&base, deps)
	return deps
}

func dockerDesktopCandidates(deps Deps) []string {
	candidates := containerenv.System().WindowsDesktopPaths()
	if deps.FS != nil && deps.Which != nil {
		if derived := containerenv.DesktopFromDockerPath(deps.Which("docker"), deps.FS.Exists); derived != "" {
			candidates = append([]string{derived}, candidates...)
		}
	}
	return candidates
}

func wireParentUnregisterARP(base *install.Deps, deps Deps) {
	base.UnregisterARP = func() error {
		_, err := UnregisterARP(deps)
		return err
	}
}

func notMigratedGUI(function string) error {
	return NotMigratedFor(function)
}

func systemStdinIsTTY() bool {
	info, err := os.Stdin.Stat()
	if err != nil {
		return false
	}
	return info.Mode()&os.ModeCharDevice != 0
}

// ── 平台自身信息 ────────────────────────────────────────────────────────────

func osName() string {
	if runtime.GOOS == "windows" {
		return "nt"
	}
	return "posix"
}

func osUserHomeDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return home
}

func systemEmbeddedBase() string {
	exe, err := os.Executable()
	if err != nil {
		return hostpath.Str(".")
	}
	return hostpath.Str(filepath.Dir(exe))
}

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

type systemFS struct {
	getenv    func(string) string
	installFS install.FileSystem
}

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

func (f systemFS) SHA256Stream(path string) (string, error) {
	return f.installFS.SHA256Stream(path)
}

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
