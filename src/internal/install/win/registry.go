package win

import "errors"

const (
	RegistryHiveCurrentUser = "HKEY_CURRENT_USER"
	ARPKey                  = `Software\Microsoft\Windows\CurrentVersion\Uninstall\DeployFix`
	ARPDisplayName          = "妙手（DeployFix）"
	ARPPublisher            = "DeployFix"
	// ARPSilentSwitch 是 winget 清单里那三处 `Silent` / `SilentWithProgress` / `Upgrade`
	// 的默认开关（`win_installer.winget_manifests(silent_switch=…)` 的默认值）。
	ARPSilentSwitch = "/S"
)

var ErrRegistryKeyNotFound = errors.New("win: 注册表键不存在（删不存在的不算失败）")
