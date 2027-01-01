package config

import (
	"os"
	"path/filepath"
	"strings"
)

var HomePointer = expandUser("~/.deployfix/home.txt")

// DefaultHome 是没有任何覆盖时的数据目录。
var DefaultHome = expandUser("~/.deployfix")

var (
	AppDir     = ExpandUser(envOr(os.Getenv, "DEPLOYFIX_HOME", "~/.deployfix"))
	ConfigFile = filepath.Join(AppDir, "config.toml")
)

func envOr(get func(string) string, key, fallback string) string {
	if v := strings.TrimSpace(get(key)); v != "" {
		return v
	}
	return fallback
}

// ExpandUser 展开开头的 `~`（Python `Path.expanduser()` 的常用子集）。
func ExpandUser(path string) string { return expandUser(path) }

func expandUser(path string) string {
	path = strings.TrimSpace(path)
	if path == "~" {
		if home, err := os.UserHomeDir(); err == nil {
			return home
		}
		return path
	}
	if strings.HasPrefix(path, "~/") || strings.HasPrefix(path, `~\`) {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, path[2:])
		}
	}
	return path
}

func AppDirOf(environ map[string]string) string {
	if environ != nil {
		if v, ok := environ["DEPLOYFIX_HOME"]; ok && strings.TrimSpace(v) != "" {
			return expandUser(v)
		}
		return expandUser("~/.deployfix")
	}
	return ExpandUser(envOr(os.Getenv, "DEPLOYFIX_HOME", "~/.deployfix"))
}

// ConfigPathOf 返回当前生效的配置文件路径（写配置一律用它）。
func ConfigPathOf(environ map[string]string) string {
	return filepath.Join(AppDirOf(environ), "config.toml")
}

func DataHome(environ map[string]string) string {
	override := ""
	if environ != nil {
		override = strings.TrimSpace(environ["DEPLOYFIX_HOME"])
	} else {
		override = strings.TrimSpace(os.Getenv("DEPLOYFIX_HOME"))
	}
	if override != "" {
		return expandUser(override)
	}
	if data, err := os.ReadFile(HomePointer); err == nil {
		text := strings.TrimSpace(string(data))
		if text != "" && !strings.HasPrefix(text, "#") {
			return expandUser(text)
		}
	}
	return DefaultHome
}

func BootstrapHome(environ map[string]string) string {
	home := DataHome(environ)
	_ = os.MkdirAll(home, 0o755)
	AppDir = home
	ConfigFile = filepath.Join(home, "config.toml")
	if strings.TrimSpace(os.Getenv("DEPLOYFIX_HOME")) == "" {
		_ = os.Setenv("DEPLOYFIX_HOME", home)
	}
	return home
}

func SetHomePointer(target string) (string, error) {
	path := expandUser(target)
	if err := os.MkdirAll(filepath.Dir(HomePointer), 0o755); err != nil {
		return "", err
	}
	if err := os.WriteFile(HomePointer, []byte(path+"\n"), 0o644); err != nil {
		return "", err
	}
	return path, nil
}

// ClearHomePointer 删掉指针（回到默认目录）；文件不存在不算错。
func ClearHomePointer() {
	if err := os.Remove(HomePointer); err != nil && !os.IsNotExist(err) {
		// 与 Python 一致：清指针失败不阻断（此时数据目录仍在原处可用）
		_ = err
	}
}
