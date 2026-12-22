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

// LoadConfig 读取配置：文件不存在 → 纯默认值；否则与默认值**深合并**。
//
// `path` 为空 = **真实用户配置**（先 `EnsureUserConfig` 保证文件存在 —— 新机器/解压包第一次跑
// 任何命令就会生成 `config.toml`，而不是让用户撞"文件不存在"）。显式传 path 的调用方
// （测试、只读快照）不产生副作用。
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

// EnsureUserConfig **幂等**确保配置文件存在（缺就按默认模板生成，已存在则一字不动）。
//
// 为什么需要它（v0.56.16，用户报的）：客户端 zip 解压到新机器后 `config.toml` 并不存在，
// 而"改设置"这条路要求文件先存在 —— 于是新机器上什么都改不了，报的却是「先运行 deployfix init」。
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
