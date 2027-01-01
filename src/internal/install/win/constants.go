package win

import "deployfix/src/internal/pyjson"

const (
	// RegistryKindSZ 是字符串值。
	RegistryKindSZ = "REG_SZ"
	// RegistryKindDWORD 是双字值。
	RegistryKindDWORD = "REG_DWORD"
)

// 两个环境变量名（安装器的输入 / 输出通道；winget 场景下没法传命令行参数）。
const (
	EnvSetupRoot   = "DEPLOYFIX_SETUP_ROOT"
	EnvSetupResult = "DEPLOYFIX_SETUP_RESULT"
)

func Constants() *pyjson.Object {
	return pyjson.NewObjectFrom(
		// win_installer.py（winget 清单那一族）
		pyjson.F("PACKAGE_IDENTIFIER", PackageIdentifier),
		pyjson.F("PUBLISHER", Publisher),
		pyjson.F("LICENSE", License),
		pyjson.F("SHORT_DESCRIPTION", ShortDescription),
		pyjson.F("MANIFEST_VERSION", ManifestVersion),
		// win_setup.py（ARP 那一族）
		pyjson.F("ARP_KEY", ARPKey),
		pyjson.F("ARP_DISPLAY_NAME", ARPDisplayName),
		pyjson.F("ARP_PUBLISHER", ARPPublisher),
		pyjson.F("ARP_HIVE", RegistryHiveCurrentUser),
		pyjson.F("ARP_SILENT_SWITCH", ARPSilentSwitch),
		pyjson.F("REGISTRY_KIND_SZ", RegistryKindSZ),
		pyjson.F("REGISTRY_KIND_DWORD", RegistryKindDWORD),
		// 两个环境变量通道
		pyjson.F("ENV_SETUP_ROOT", EnvSetupRoot),
		pyjson.F("ENV_SETUP_RESULT", EnvSetupResult),
	)
}

func ConstantsKeys() []string {
	out := []string{}
	for _, field := range Constants().Fields() {
		out = append(out, field.Key)
	}
	return out
}
