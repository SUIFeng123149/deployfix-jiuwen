package packaging

import (
	"archive/zip"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// 生产装配 —— 把 `Deps` 的六个注入点接上**真实现**（`packaging.py` 的模块级依赖：
// `pathlib.Path` 的读面 / `zipfile.ZipFile` / `os.environ` / `sys.executable` /
// `packaging.__file__` / `Path.cwd()`）。
//
// **这一层只读**：不写盘、不起子进程、不出网（`prompt.md` §10 的 DoD 里"安全"那一条的底子）
// —— 所以**没有闸门**（§10.4 第 105 条：闸门是"危险原语"的属性，不是"模块名"的属性）。
// 取代闸门的是"只读"这件事本身 + 装配守卫单测（缺 `FS` 会静默"什么都没找到"）。
//
// # 有意差异（登记在 docs §12.18）
//
//   - `sys.executable`：Go 二进制没有解释器 —— 用**当前进程自己的可执行文件**
//     （`os.Executable()`），语义是"我在哪、安装根就在哪"，与冻结客户端的意图一致；
//   - `__file__`：用 `os.Executable()` 所在目录（Go 没有"这个模块在哪个文件里"这个事实）——
//     源码仓库那一档在**开发机**上仍然指得对（可执行文件就在仓库里跑）；
//   - `ZipReader` 用 `archive/zip`（Go 标准库，纯 Go，交叉编译无碍）。

// System 是**生产用**的 `Deps`。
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

// executablePath 取当前进程的可执行文件路径（对应 `sys.executable` / `__file__`；
// 取不到 → 空串，两条路径上的候选各自跳过）。
func executablePath() string {
	path, err := os.Executable()
	if err != nil {
		return ""
	}
	return path
}

// currentDir 对应 `Path.cwd()`（取不到 → 空串；`filepath.Clean(".")` 仍然是 "."，
// 不会把候选路径拼坏）。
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

// Glob 对应 `Path(base).glob(pattern)`（一层；目录不存在 → 空表，实测 pathlib 就是这样）。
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

// RGlob 对应 `Path(base).rglob("*")`（递归；目录不存在 → 空表）。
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
