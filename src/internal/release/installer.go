package release

import (
	"path/filepath"
	"runtime"
	"strings"

	"deployfix/src/internal/config"
	"deployfix/src/internal/pyjson"
)

// 这一份是**安装形态判定用的那几处外部事实**——参考实现从
// `client_installer` 取它们（`MANIFEST_NAME` / `read_manifest` / `default_root`）。
//
// **为什么不直接把 `internal/release` 接到整个安装器上**（`prompt.md` 的 D29 判据）：
// `release.py` 只 import 了 `client_installer` 的**三个**名字（`read_manifest` /
// `default_root` / `APP_DIR`），其余（装/卸/自检）与更新检查**没有调用关系**。
// 这里把这四个事实按**参考实现里那三个函数的语义**落成最小实现，
// 并把 `internal/clientinstaller` 列为"未迁移登记"（下一块做）。

const (
	// InstallManifestName 与 `client_installer.MANIFEST_NAME` 一致（读它才知道是哪一版）。
	InstallManifestName = "install.json"
	// AppSubDir 是客户端安装目录下的子目录名（`client_installer.APP_DIR`）。
	//
	// **注意与 `config.AppDir`（数据目录）不是一回事** —— v0.34.0 在 Python 侧撞过这个重名，
	// Go 侧用两个不同名字把它分开（`config.AppDir` 是数据根、本常量是安装子目录）。
	AppSubDir = "app"
	// ClientBundleManifest 是产物清单名（`client_installer.BUNDLE_MANIFEST`）。
	ClientBundleManifest = "client-bundle.json"
)

// ReadInstallManifest 复刻 `client_installer.read_manifest(root)`：
// 读 `<root>/install.json`，**读不到 / 解析不了都返回 nil**。
//
// v0.56.43（真机踩到）：**必须容忍 UTF-8 BOM** —— 其它工具写出来的 JSON 常带 BOM，
// 读成 `utf-8` 会直接抛 → 清单变 None → 更新时报「没有安装记录」：
// 用户的安装明明好好的，却更新不了。Python 侧用 `utf-8-sig` 解决，这里剥掉 BOM 前缀。
func ReadInstallManifest(deps Deps, root string) *pyjson.Object {
	path := filepath.Join(config.ExpandUser(root), InstallManifestName)
	if !deps.FS.IsFile(path) {
		return nil
	}
	text, err := deps.FS.ReadText(path)
	if err != nil {
		return nil
	}
	obj, err := pyjson.DecodeObject([]byte(stripBOM(text)))
	if err != nil {
		return nil
	}
	return obj
}

// stripBOM 复刻 `encoding="utf-8-sig"`（只剥开头那一个 U+FEFF）。
func stripBOM(text string) string { return strings.TrimPrefix(text, "\uFEFF") }

// EnvironOnly 是"只要读环境"那一半（`DefaultInstallRoot` 与别处共用的最小接口）。
type EnvironOnly interface {
	// Environ 读环境（`os.environ.get`）。
	Environ(name string) string
}

// DefaultInstallRoot 复刻 `client_installer.default_root(platform_name, environ=...)`：
// 安装根目录（免管理员位置）。`DEPLOYFIX_INSTALL_ROOT` 可覆盖。
//
// **一处如实差异**：`sys.platform` 在 Go 里没有对应物 —— 这里用 `runtime.GOOS`
// 折算成 Python 会给出的那个串（`win32` / `darwin` / `linux`），**归一之后同值**。
func DefaultInstallRoot(deps EnvironOnly) string {
	return DefaultInstallRootFor(deps, runtime.GOOS)
}

// DefaultInstallRootFor 允许显式指定系统名（金标与验收按平台造样例时用它；
// 生产走 `DefaultInstallRoot`）。
func DefaultInstallRootFor(deps EnvironOnly, systemName string) string {
	if override := strings.TrimSpace(deps.Environ("DEPLOYFIX_INSTALL_ROOT")); override != "" {
		return config.ExpandUser(override)
	}
	system := strings.ToLower(pyPlatformName(systemName))
	home := deps.Environ("HOME")
	if home == "" {
		home = osUserHomeDir()
	}
	if strings.HasPrefix(system, "win") {
		base := deps.Environ("LOCALAPPDATA")
		if base == "" {
			base = filepath.Join(home, "AppData", "Local")
		}
		return filepath.Join(base, "DeployFix")
	}
	if strings.HasPrefix(system, "darwin") {
		return filepath.Join(home, "Library", "Application Support", "DeployFix")
	}
	base := deps.Environ("XDG_DATA_HOME")
	if base == "" {
		base = filepath.Join(home, ".local", "share")
	}
	return filepath.Join(base, "deployfix")
}

// pyPlatformName 把 Go 的系统名折算成 Python `sys.platform` 会给的那个串。
func pyPlatformName(systemName string) string {
	switch strings.ToLower(strings.TrimSpace(systemName)) {
	case "windows", "win32", "win":
		return "win32"
	case "darwin", "macos", "mac":
		return "darwin"
	case "linux":
		return "linux"
	}
	return systemName
}

// configExpandUser 是 `Path(x).expanduser()`（词法收口到 `internal/config`）。
func configExpandUser(path string) string { return config.ExpandUser(path) }

// parseFloatOr0 复刻 `float(x or 0)` 的常用子集。
func parseFloatOr0(text string) float64 {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return 0
	}
	value := 0.0
	if _, err := fmtSscan(trimmed, &value); err != nil {
		return 0
	}
	return value
}

// PackageVersion 是 Go 侧的包版本。
//
// **一处硬边界（诚实登记）**：参考实现在 `current` / `version` 为空时取
// `deployfix.__version__` —— 那是 Python 包元数据，Go 侧没有这个事实源
// （`internal/remote.ClientVersion` 是**握手用的可变全局**，把它当包版本会造出一条
// 参考实现里不存在的依赖）。所以这里回**空串**，并把"当前版本"作为**显式入参**
// 要求调用方给：`CheckUpdateOptions.Current` / `PublishOptions.Version`。
// 金标里那两条路都走"显式给版本"的分支（`current=""` 的回落分支**不进契约**）。
func PackageVersion() string { return "" }
