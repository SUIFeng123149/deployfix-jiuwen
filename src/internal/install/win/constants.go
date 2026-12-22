package win

import "deployfix/src/internal/pyjson"

// 注册表值类型（`winreg.REG_SZ` / `winreg.REG_DWORD` 的对位）。
//
// **只有这两种**：参考实现在 `register_arp` 里写的是
// `winreg.REG_SZ if isinstance(value, str) else winreg.REG_DWORD` ——
// 少一档会静默写成 REG_SZ（把 `NoModify=1` 写成字符串 "1"，winget 就认不出来了）。
const (
	// RegistryKindSZ 是字符串值。
	RegistryKindSZ = "REG_SZ"
	// RegistryKindDWORD 是双字值。
	RegistryKindDWORD = "REG_DWORD"
)

// 两个环境变量名（安装器的输入 / 输出通道；winget 场景下没法传命令行参数）。
const (
	// EnvSetupRoot 复刻 `win_setup.default_root_from_env` 读的那个变量。
	EnvSetupRoot = "DEPLOYFIX_SETUP_ROOT"
	// EnvSetupResult 复刻 `_write_result` 读的那个变量。
	EnvSetupResult = "DEPLOYFIX_SETUP_RESULT"
)

// Constants 是这一层**会被用户看见 / 会被别的工具读到**的口径常量表。
//
// 为什么要一张显式的表：`win_installer.py` / `win_setup.py` 的模块级常量是**跨进程契约**
// （winget 清单、微软校验器、Windows「应用和功能」、以及用户手里的卸载命令都按它们读），
// 散在代码里的字面量改一个字就是一个静默漂移入口（ARP 的 DisplayName 与 winget 清单里的
// `AppsAndFeaturesEntries.DisplayName` 不一致 ⇒ winget 卸不掉自己装的包）。
// 金标 `constants` 那条用例**逐项对账**这张表（§10.4 第 133 条：测试要走**生产那一份**表）。
//
// **不在这张表里的三个**（故意）：`SETUP_NAME` / `ENTRY_MODULE` / `MANIFEST_XML` ——
// 它们是 PyInstaller 的入参，**Go 版不需要**（见 `notmigrated.go` 的 `NotNeededModules`）。
// 把它们搬进来就是"照抄一个空壳步骤"。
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

// **为什么不在这张表里**（两处，都是刻意的）：
//
//   - `SETUP_NAME` / `ENTRY_MODULE` / `MANIFEST_XML` —— PyInstaller 的入参，
//     **Go 版不需要**（见 `notmigrated.go` 的 `NotNeededModules`）；
//   - 三张"内嵌产物的认法"名单（`payload_zip` 的四个 glob、引擎包的标准名与两个老名字）
//     与三道闸门名 —— 它们**由行为金标与装配守卫逐条冻住**（`payload_zip_*` /
//     `bundled_engine_zip_*` 用例把每一次 `glob` 的 pattern 逐字记进 `calls`；
//     `assembly_test.go` 的闸门守卫钉三道闸门的名字），
//     再往这张表里抄一份就是**第二个真源**（§10.4 第 133 条的反面：测试要走生产那一份表，
//     而生产那一份表本身也不该有副本）。
func ConstantsKeys() []string {
	out := []string{}
	for _, field := range Constants().Fields() {
		out = append(out, field.Key)
	}
	return out
}
