package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// ConfigError 是配置读取/解析/写入错误（对应 Python 的 `ConfigError`）。
type ConfigError struct{ Msg string }

func (e *ConfigError) Error() string { return e.Msg }

// NewConfigError 造一个配置错误（供其它包复用同一类型）。
func NewConfigError(format string, args ...any) *ConfigError {
	return &ConfigError{Msg: fmt.Sprintf(format, args...)}
}

// ErrConfigExists：`WriteDefaultConfig` 在文件已存在且未 force 时返回（对应 Python FileExistsError）。
var ErrConfigExists = errors.New("配置文件已存在")

func LoadConfig(path string) (map[string]any, error) {
	if path == "" {
		resolved, err := EnsureUserConfig("")
		if err != nil {
			return nil, err
		}
		path = resolved
	}
	if _, err := os.Stat(path); err != nil {
		if os.IsNotExist(err) {
			return DeepMerge(Defaults(), map[string]any{}), nil
		}
		return nil, &ConfigError{Msg: fmt.Sprintf("读取配置失败: %s — %v", path, err)}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, &ConfigError{Msg: fmt.Sprintf("读取配置失败: %s — %v", path, err)}
	}
	user, err := ParseTOML(string(data), path)
	if err != nil {
		return nil, err
	}
	return DeepMerge(Defaults(), user), nil
}

// WriteDefaultConfig 写入默认配置；已存在且未 force 时返回 `ErrConfigExists`
// （消息与 Python 一致：`<path> 已存在，使用 --force 覆盖`）。
func WriteDefaultConfig(path string, force bool) (string, error) {
	if path == "" {
		path = ConfigPathOf(nil)
	}
	if _, err := os.Stat(path); err == nil && !force {
		return "", fmt.Errorf("%w: %s 已存在，使用 --force 覆盖", ErrConfigExists, path)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	if err := os.WriteFile(path, []byte(DefaultConfigTOML()), 0o644); err != nil {
		return "", err
	}
	return path, nil
}

func EnsureUserConfig(path string) (string, error) {
	if path == "" {
		path = ConfigPathOf(nil)
	}
	if _, err := os.Stat(path); err == nil {
		return path, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	if err := os.WriteFile(path, []byte(DefaultConfigTOML()), 0o644); err != nil {
		return "", err
	}
	return path, nil
}
