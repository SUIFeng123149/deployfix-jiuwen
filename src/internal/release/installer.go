package release

import (
	"path/filepath"
	"runtime"
	"strings"

	"deployfix/src/internal/config"
	"deployfix/src/internal/pyjson"
)

const (
	// InstallManifestName 与 `client_installer.MANIFEST_NAME` 一致（读它才知道是哪一版）。
	InstallManifestName = "install.json"
	AppSubDir           = "app"
	// ClientBundleManifest 是产物清单名（`client_installer.BUNDLE_MANIFEST`）。
	ClientBundleManifest = "client-bundle.json"
)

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

func stripBOM(text string) string { return strings.TrimPrefix(text, "\uFEFF") }

// EnvironOnly 是"只要读环境"那一半（`DefaultInstallRoot` 与别处共用的最小接口）。
type EnvironOnly interface {
	// Environ 读环境（`os.environ.get`）。
	Environ(name string) string
}

func DefaultInstallRoot(deps EnvironOnly) string {
	return DefaultInstallRootFor(deps, runtime.GOOS)
}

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

func PackageVersion() string { return "" }
