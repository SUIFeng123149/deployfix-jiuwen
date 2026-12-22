// Package config 是配置系统（**行为等价**迁移自 src/deployfix/config.py）。
//
// 两块职责：
//
//  1. **数据根目录解析**：`DEPLOYFIX_HOME` > `~/.deployfix/home.txt`（指针文件）> `~/.deployfix`。
//     为什么用指针文件而不是配置项：`config.toml` 本身就在数据目录里 —— 拿它指数据目录是
//     "先有鸡还是先有蛋"（v0.56.43 用户报的"输出都落在 C 盘"就是这条链路的入口）。
//  2. **配置读写**：默认值以 `DEFAULT_CONFIG_TOML` 为唯一事实来源；用户配置与默认值**深合并**；
//     写配置**按行改**（保留用户注释/顺序），不做"解析→序列化"整文件重写。
package config

import (
	"os"
	"path/filepath"
	"strings"
)

// HomePointer 是数据目录的**指针文件**（固定位置，可手改）。
var HomePointer = expandUser("~/.deployfix/home.txt")

// DefaultHome 是没有任何覆盖时的数据目录。
var DefaultHome = expandUser("~/.deployfix")

// AppDir / ConfigFile 是**导入期**算的路径常量（对应 Python 的模块级 APP_DIR/CONFIG_FILE）。
// 谁在启动后改了数据目录，必须调 BootstrapHome 让它们跟上；新代码请优先用 AppDirOf/ConfigPathOf。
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

// AppDirOf 解析数据根目录（**调用时**解析 `DEPLOYFIX_HOME`）。
//
// 为什么必须有它：模块级 `AppDir`/`ConfigFile` 是导入期算的 —— 谁在导入之后改了
// `DEPLOYFIX_HOME`（测试隔离、多 HOME 场景）就会指错地方（Python 侧 v0.31.0 实测踩到：
// 界面填 key 的接口用了导入期路径，把测试 key 写进了开发机真实的 `~/.deployfix/config.toml`）。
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

// DataHome 解析数据根目录：`DEPLOYFIX_HOME` > `~/.deployfix/home.txt` > `~/.deployfix`。
//
// 环境变量优先（测试/多实例隔离仍按老路子走）；指针文件坏了就当没有（回默认，**绝不抛**）。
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

// BootstrapHome 把解析出来的数据目录**落到进程里**（包级常量 + 环境变量），供启动早期调用。
// 返回最终数据目录。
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

// SetHomePointer 把数据目录指向 target（**只写指针文件，不搬数据** —— 搬是 storage.Migrate 的事）。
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
