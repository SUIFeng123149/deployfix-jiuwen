package eval

import (
	"io"
	"os"
	gopath "path"
	"path/filepath"
	"strings"
)

type FS interface {
	Join(elem ...string) string
	// Exists `Path.exists()`。
	Exists(path string) bool
	// IsDir `Path.is_dir()`。
	IsDir(path string) bool
	ListDir(path string) ([]string, error)
	// ReadText `Path.read_text(encoding="utf-8")`。
	ReadText(path string) (string, error)
	// RemoveAll `shutil.rmtree(path, ignore_errors=…)`。
	RemoveAll(path string, ignoreErrors bool) error
	CopyTree(src string, dst string, ignore []string) error
	// MkdirAll `Path.mkdir(parents=True, exist_ok=True)`。
	MkdirAll(path string) error
}

// OSFS 是生产用的 `FS`（真文件系统 + 写盘闸门）。
type OSFS struct {
	Getenv func(string) string
}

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

func (f OSFS) RemoveAll(path string, ignoreErrors bool) error {
	if GateClosedWrite(f.Getenv) {
		if ignoreErrors {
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

func (f OSFS) CopyTree(src string, dst string, ignore []string) error {
	if GateClosedWrite(f.Getenv) {
		return ErrWriteGateClosed
	}
	writeCalls.Add(1)
	return copyTree(src, dst, ignore)
}

func (f OSFS) MkdirAll(path string) error {
	if GateClosedWrite(f.Getenv) {
		return ErrWriteGateClosed
	}
	writeCalls.Add(1)
	return os.MkdirAll(path, 0o755)
}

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
