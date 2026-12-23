package compose

import (
	"os"

	"deployfix/src/internal/pyyaml"
)

// 本文件是发现面的**生产装配**：真文件系统 + 真 `pyyaml`。
//
// 为什么放在 `compose` 包里而不是各层各写一份：`verify`（验证）与 `deployed`（界面启停）
// 都要回答同一个问题（"这个项目的 compose 工程由哪几份文件组成 / 用户选了哪些 profile"），
// 两边各接一次真实现就是又一次"两份口径"。这里只接**一次**，两层都调 `SystemDiscover`。

// systemProjectFS 是 `ProjectFS` 的真实现（`os.Stat` / `os.ReadFile`）。
//
// 读失败一律回 error（由 `Discover` 折成"表是空的"）：**发现失败不该让部署本身失败**。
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

// SystemDiscover 是发现面的**生产入口**：`primary` 是已经定位好的主 compose 文件。
//
// 一次真读盘（主文件）+ 几次 `os.Stat`（候选覆盖文件名）。**不是注入点、不挂闸门**：
// 它只读工程目录里的文件，不起子进程、不出网（与 `intake` 的 `YAMLLoader` 同族）。
func SystemDiscover(primary string) Project {
	return Discover(SystemProjectFS(), pyyaml.SafeLoad, primary)
}
