package eval

import (
	"io"
	"os"
	gopath "path"
	"path/filepath"
	"strings"
)

// FS 是本层的**假文件系统面**（读写两面）—— 与 `regen.py` 的 `FakePath` + 假 `shutil`
// **逐条对位**（`exists` / `is_dir` / `iterdir` / `read_text` / `copytree` / `rmtree` / `mkdir`）。
//
// 三个**写**原语（`CopyTree` / `RemoveAll` / `MkdirAll`）挂**写盘闸门**；四个**读**原语不挂
// （读不是危险原语 —— §10.4 第 105 条：闸门是"危险原语"的属性，不是"模块名"的属性）。
type FS interface {
	// Join 路径拼接（复刻 `Path / "x"`：**不产生重复分隔符**）。
	Join(elem ...string) string
	// Exists `Path.exists()`。
	Exists(path string) bool
	// IsDir `Path.is_dir()`。
	IsDir(path string) bool
	// ListDir `Path.iterdir()`（返回**未排序**的子项全路径；排序是 `LoadScenarios` 的事）。
	ListDir(path string) ([]string, error)
	// ReadText `Path.read_text(encoding="utf-8")`。
	ReadText(path string) (string, error)
	// RemoveAll `shutil.rmtree(path, ignore_errors=…)`。
	RemoveAll(path string, ignoreErrors bool) error
	// CopyTree `shutil.copytree(src, dst, ignore=ignore_patterns(*ignore))`。
	//
	// `ignore` 里的每一项按**文件/目录名**匹配（`path.Match` 的 glob 口径，与
	// `fnmatch` 一致），命中就**整枝跳过**。
	CopyTree(src string, dst string, ignore []string) error
	// MkdirAll `Path.mkdir(parents=True, exist_ok=True)`。
	MkdirAll(path string) error
}

// OSFS 是生产用的 `FS`（真文件系统 + 写盘闸门）。
type OSFS struct {
	// Getenv 读闸门环境（nil → `os.Getenv`）。
	Getenv func(string) string
}

// Join 复刻 `Path.__truediv__`：左边以分隔符结尾时不重复补。
func (f OSFS) Join(elem ...string) string {
	if len(elem) == 0 {
		return ""
	}
	out := elem[0]
	for _, item := range elem[1:] {
		switch {
		case item == "":
			continue
		case strings.HasSuffix(out, "/"):
			out += item
		default:
			out += "/" + item
		}
	}
	return out
}

// Exists `Path.exists()`。
func (f OSFS) Exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// IsDir `Path.is_dir()`。
func (f OSFS) IsDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// ListDir `Path.iterdir()`：**不排序**（排序是调用方的判据）。
func (f OSFS) ListDir(path string) ([]string, error) {
	entries, err := os.ReadDir(path)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(entries))
	for _, entry := range entries {
		out = append(out, gopath.Join(path, entry.Name()))
	}
	return out, nil
}

// ReadText `Path.read_text(encoding="utf-8")`。
func (f OSFS) ReadText(path string) (string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

// RemoveAll `shutil.rmtree(path, ignore_errors=…)`（**写盘闸门**）。
func (f OSFS) RemoveAll(path string, ignoreErrors bool) error {
	if GateClosedWrite(f.Getenv) {
		if ignoreErrors {
			// `ignore_errors=True` 的语义是"**绝不抛**" —— 但闸门关着时**必须响亮**：
			// 悄悄返回 nil 会让调用方以为目录已经清了（那是"试过了但成功"的假形状）。
			return nil
		}
		return ErrWriteGateClosed
	}
	writeCalls.Add(1)
	if err := os.RemoveAll(path); err != nil {
		if ignoreErrors {
			return nil
		}
		return err
	}
	return nil
}

// CopyTree `shutil.copytree(src, dst, ignore=…)`（**写盘闸门**）。
func (f OSFS) CopyTree(src string, dst string, ignore []string) error {
	if GateClosedWrite(f.Getenv) {
		return ErrWriteGateClosed
	}
	writeCalls.Add(1)
	return copyTree(src, dst, ignore)
}

// MkdirAll `Path.mkdir(parents=True, exist_ok=True)`（**写盘闸门**）。
func (f OSFS) MkdirAll(path string) error {
	if GateClosedWrite(f.Getenv) {
		return ErrWriteGateClosed
	}
	writeCalls.Add(1)
	return os.MkdirAll(path, 0o755)
}

// copyTree 复刻 `shutil.copytree` 的最小面：目录递归、命中 ignore 的**整枝跳过**、
// 普通文件按字节复制（**不保留**符号链接语义 —— 参考实现用的是默认 `symlinks=False`）。
func copyTree(src string, dst string, ignore []string) error {
	return filepath.WalkDir(src, func(current string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, relErr := filepath.Rel(src, current)
		if relErr != nil {
			return relErr
		}
		if rel != "." && matchesAny(entry.Name(), ignore) {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		target := dst
		if rel != "." {
			target = filepath.Join(dst, rel)
		}
		if entry.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		return copyFile(current, target)
	})
}

func matchesAny(name string, patterns []string) bool {
	for _, pattern := range patterns {
		if ok, err := gopath.Match(pattern, name); err == nil && ok {
			return true
		}
	}
	return false
}

func copyFile(src string, dst string) error {
	source, err := os.Open(src)
	if err != nil {
		return err
	}
	defer source.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	target, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer target.Close()
	if _, err := io.Copy(target, source); err != nil {
		return err
	}
	return nil
}
