package compose

import (
	"os"

	"deployfix/src/internal/pyyaml"
)

type systemProjectFS struct{}

// IsFile = `Path(p).is_file()`。
func (systemProjectFS) IsFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

// ReadText = `Path(p).read_text(encoding="utf-8", errors="ignore")`。
func (systemProjectFS) ReadText(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

// SystemProjectFS 返回生产用的只读文件系统面（`os.Stat` + `os.ReadFile`）。
func SystemProjectFS() ProjectFS { return systemProjectFS{} }

func SystemDiscover(primary string) Project {
	return Discover(SystemProjectFS(), pyyaml.SafeLoad, primary)
}
