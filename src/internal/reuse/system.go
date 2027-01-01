package reuse

import (
	"os"
	"path/filepath"
	"strings"
	"time"

	"deployfix/src/internal/gateenv"
	"deployfix/src/internal/proc"
)

// SystemOptions 生产装配里"由调用方决定"的部分。
type SystemOptions struct {
	FS      FS
	Runner  RunFunc
	GateEnv func(string) string
}

func System(opts SystemOptions) Deps {
	filesystem := opts.FS
	if filesystem == nil {
		filesystem = SystemFS{}
	}
	runner := opts.Runner
	if runner == nil {
		runner = systemRunner(envOrOS(opts.GateEnv))
	}
	gateEnv := opts.GateEnv
	if gateEnv == nil {
		gateEnv = os.Getenv
	}
	return Deps{FS: filesystem, Runner: runner, GateEnv: gateEnv}.Require()
}

func envOrOS(getenv func(string) string) func(string) string {
	if getenv == nil {
		return os.Getenv
	}
	return getenv
}

func systemRunner(getenv func(string) string) RunFunc {
	return func(argv []string, cwd string, timeout time.Duration) (int, string, error) {
		if !gateenv.On(getenv, EnvAllowSubprocess) {
			return -1, "", ErrSubprocessGateClosed
		}
		externalCalls.Add(1)
		result, err := proc.RunText(argv, proc.Options{Dir: cwd, Timeout: timeout})
		if err != nil {
			return -1, "", err
		}
		return result.ReturnCode, result.Stdout, nil
	}
}

type SystemFS struct{}

// ExpandUser = `Path(p).expanduser()`（真 HOME）。
func (SystemFS) ExpandUser(path string) string { return expandUser(path) }

// IsDir = `Path(p).is_dir()`。
func (SystemFS) IsDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// IsFile = `Path(p).is_file()`。
func (SystemFS) IsFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

// ListDir = `Path(p).iterdir()`（返回完整路径；顺序 = 文件系统顺序）。
func (SystemFS) ListDir(path string) ([]string, error) {
	entries, err := os.ReadDir(path)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(entries))
	for _, entry := range entries {
		out = append(out, filepath.Join(path, entry.Name()))
	}
	return out, nil
}

func (SystemFS) Glob(base string, pattern string) []string {
	entries, err := os.ReadDir(base)
	if err != nil {
		return nil
	}
	out := []string{}
	for _, entry := range entries {
		if matched, err := filepath.Match(pattern, entry.Name()); err == nil && matched {
			out = append(out, filepath.Join(base, entry.Name()))
		}
	}
	return out
}

func (SystemFS) ScanDir(path string) ([]DirEntry, error) {
	entries, err := os.ReadDir(path)
	if err != nil {
		return nil, err
	}
	out := make([]DirEntry, 0, len(entries))
	for _, entry := range entries {
		kind := entry.Type()
		isDir := kind.IsDir()
		isFile := kind.IsRegular()
		if kind == 0 { // DT_UNKNOWN：退一步问一次 stat（不跟随符号链接）
			if info, err := os.Lstat(filepath.Join(path, entry.Name())); err == nil {
				isDir, isFile = info.IsDir(), info.Mode().IsRegular()
			}
		}
		out = append(out, DirEntry{Name: entry.Name(),
			Path: filepath.Join(path, entry.Name()), IsDir: isDir, IsFile: isFile})
	}
	return out, nil
}

func (SystemFS) ReadText(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return strings.ToValidUTF8(string(data), "\uFFFD"), nil
}

// Stat = `Path(p).stat()`。
func (SystemFS) Stat(path string) (Stat, error) {
	info, err := os.Stat(path)
	if err != nil {
		return Stat{}, err
	}
	return Stat{MTime: float64(info.ModTime().UnixNano()) / 1e9, Size: info.Size()}, nil
}

func expandUser(path string) string {
	if path == "~" {
		return homeDir()
	}
	if strings.HasPrefix(path, "~/") || strings.HasPrefix(path, `~\`) {
		return filepath.Join(homeDir(), path[2:])
	}
	return path
}

// homeDir 取本机 HOME（Windows 上 USERPROFILE）。
func homeDir() string {
	if home := os.Getenv("HOME"); home != "" {
		return home
	}
	return os.Getenv("USERPROFILE")
}
