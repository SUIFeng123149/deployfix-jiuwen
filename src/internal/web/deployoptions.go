package web

import (
	"errors"

	"deployfix/src/internal/hostpath"
	"deployfix/src/internal/intake"
	"deployfix/src/internal/pyjson"
)

// 端口范围（`PORT_MIN, PORT_MAX = 1, 65535`）。
const (
	PortMin = intake.PortMin
	PortMax = intake.PortMax
)

type OptionsError = intake.OptionsError

// StatFunc 是 `normalize_dir` 唯一要碰的文件系统原语（`path.exists()` / `path.is_dir()`）。
type StatFunc = intake.StatFunc

func ParsePort(value any) (*int, error) { return intake.ParsePort(value) }

func NormalizeDir(value any, baseDir string, home string, stat StatFunc) (string, error) {
	return intake.NormalizeDir(value, baseDir, expandWith(home), stat)
}

func NormalizeOptions(raw *pyjson.Object, baseDir string, home string,
	stat StatFunc) (*pyjson.Object, error) {
	return intake.NormalizeOptions(raw, baseDir, expandWith(home), stat)
}

// expandWith 把"家目录字符串"折成 `Path.expanduser()` 那个形状（`internal/hostpath`
// 是全仓库唯一一份 `~` 展开）。
func expandWith(home string) func(string) string {
	return func(path string) string { return hostpath.ExpandUser(path, home) }
}

func optionsStatusError(err error) error {
	var optionsErr *OptionsError
	if errors.As(err, &optionsErr) {
		return &HTTPError{Status: 400, Message: optionsErr.Message}
	}
	return err
}
