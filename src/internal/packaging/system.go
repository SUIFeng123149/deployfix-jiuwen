package packaging

import (
	"archive/zip"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

func System() Deps {
	deps := Deps{
		FS:         systemFS{},
		ReadZip:    systemReadZip,
		Environ:    func(name string) (string, bool) { return os.LookupEnv(name) },
		Executable: executablePath,
		ModuleFile: executablePath,
		Cwd:        func() string { return currentDir() },
	}
	deps.Require()
	return deps
}

func executablePath() string {
	path, err := os.Executable()
	if err != nil {
		return ""
	}
	return path
}

func currentDir() string {
	dir, err := os.Getwd()
	if err != nil {
		return ""
	}
	return dir
}

// systemFS 是"读这台机器"的真实现。
type systemFS struct{}

// Resolve 对应 `Path(p).resolve()`（`filepath.Abs` + 尽量消掉符号链接错误：解析不了就回原样）。
func (systemFS) Resolve(path string) string {
	if path == "" {
		return ""
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return filepath.Clean(path)
	}
	resolved, err := filepath.EvalSymlinks(absolute)
	if err != nil {
		return absolute
	}
	return resolved
}

// IsDir 对应 `Path(p).is_dir()`。
func (systemFS) IsDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// IsFile 对应 `Path(p).is_file()`。
func (systemFS) IsFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

// Exists 对应 `Path(p).exists()`。
func (systemFS) Exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// StatSize 对应 `Path(p).stat().st_size`。
func (systemFS) StatSize(path string) (int64, bool) {
	info, err := os.Stat(path)
	if err != nil {
		return 0, false
	}
	return info.Size(), true
}

// ReadText 对应 `Path(p).read_text(encoding="utf-8")`。
func (systemFS) ReadText(path string) (string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return strings.ToValidUTF8(string(raw), ""), nil
}

func (systemFS) Glob(base string, pattern string) []string {
	entries, err := os.ReadDir(base)
	if err != nil {
		return []string{}
	}
	out := []string{}
	for _, entry := range entries {
		matched, err := filepath.Match(pattern, entry.Name())
		if err == nil && matched {
			out = append(out, filepath.Join(base, entry.Name()))
		}
	}
	sort.Strings(out)
	return out
}

func (systemFS) RGlob(base string, pattern string) []string {
	out := []string{}
	_ = filepath.Walk(base, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return nil // 读不动的子树跳过（pathlib 的 `_ignore_error` 同款）
		}
		if path == base {
			return nil
		}
		matched, matchErr := filepath.Match(pattern, info.Name())
		if matchErr == nil && matched {
			out = append(out, path)
		}
		return nil
	})
	sort.Strings(out)
	return out
}

// systemReadZip 对应 `zipfile.ZipFile(path).open(name).read()`。
func systemReadZip(zipPath string, name string) ([]byte, error) {
	reader, err := zip.OpenReader(zipPath)
	if err != nil {
		return nil, err
	}
	defer func() { _ = reader.Close() }()
	for _, entry := range reader.File {
		if entry.Name != name {
			continue
		}
		handle, err := entry.Open()
		if err != nil {
			return nil, err
		}
		defer func() { _ = handle.Close() }()
		data, err := io.ReadAll(handle)
		if err != nil {
			return nil, err
		}
		return data, nil
	}
	return nil, os.ErrNotExist
}
