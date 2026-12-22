package win

import "errors"

// 这一份是 **ARP（添加/删除程序）条目的口径常量与"注册表不存在"这一类错误的判别**。
//
// D4（**提权步骤永不代跑**）在本层的落法：**只写 `HKEY_CURRENT_USER`**。
//
//	HKCU\Software\Microsoft\Windows\CurrentVersion\Uninstall\DeployFix
//
// 理由是参考实现写死在注释里的：装到用户目录、注册到当前用户的「应用和功能」，
// 全程**免管理员**（卸载也不需要管理员）。本层因此**没有** `HKLM`、**没有** `reg add`、
// **没有** `setx`、**没有** 服务注册 —— 不是"注意到但没做"，是**代码里根本没有这条路**
// （真机验收 `acceptance/45` 用源码层断言钉住）。
const (
	// RegistryHiveCurrentUser 是**唯一**允许的注册表根。
	RegistryHiveCurrentUser = "HKEY_CURRENT_USER"
	// ARPKey 是卸载条目在 HKCU 下的路径（**逐字**照参考实现，含反斜杠）。
	//
	// **不要**把它喂给路径归一（`hostpath`）—— 它是注册表路径，不是文件系统路径。
	ARPKey = `Software\Microsoft\Windows\CurrentVersion\Uninstall\DeployFix`
	// ARPDisplayName 是「应用和功能」里显示的名字。**必须与 winget 清单里的
	// `AppsAndFeaturesEntries.DisplayName` 一致**（不一致时 winget 卸不掉自己装的包）。
	ARPDisplayName = "妙手（DeployFix）"
	// ARPPublisher 是 ARP 条目里的 Publisher 值（参考实现在 `values` 里**硬编码**这个串，
	// 与 `win_installer.PUBLISHER` 是两个常量 —— 同值但不同源，`constants` 那条用例两个都冻）。
	ARPPublisher = "DeployFix"
	// ARPSilentSwitch 是 winget 清单里那三处 `Silent` / `SilentWithProgress` / `Upgrade`
	// 的默认开关（`win_installer.winget_manifests(silent_switch=…)` 的默认值）。
	ARPSilentSwitch = "/S"
)

// ErrRegistryKeyNotFound 让生产原语把 `winreg` 的 `FileNotFoundError` 如实报出来。
//
// 为什么需要它：参考实现的 `unregister_arp` **把"键本来就不存在"当成成功**
// （`except FileNotFoundError: return True`）—— 那是"删不存在的不算失败"。
// Go 的 `error` 没有异常类，所以这一档必须有一个**能判等**的哨兵，
// 否则"本来就没有"与"删失败了"会合成同一句话。
var ErrRegistryKeyNotFound = errors.New("win: 注册表键不存在（删不存在的不算失败）")
