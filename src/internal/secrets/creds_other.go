//go:build !windows

package secrets

import "runtime"

// 非 Windows 平台上没有凭据管理器这一档：**如实说做不到**（绝不假装存了）。
//
// 与参考实现的对应：Python 那边在"平台名说 win 但进程不在 Windows"时给的是
// 「跨平台模拟：真后端只在原生 Windows 上可用」；而在"真 Windows 上加载 advapi32 失败"时给的是
// 「加载 advapi32 失败（…）」。Go 侧把这两条分开：前者由 `Backend()` 判（`Windows == false`），
// 后者就是这里的 `UnavailableDetail()` —— 文案保持同形，方便金标逐字对账
// （真机上 Go 用的是 `advapi32`，见 creds_windows.go）。
type unavailableCreds struct{}

func (unavailableCreds) Available() bool { return false }

func (unavailableCreds) UnavailableDetail() string {
	return "加载 advapi32 失败（本构建不含 Windows 凭据管理器的实现）"
}

func (unavailableCreds) Write(service, account, secret string) error {
	return keychainErrorf("本平台没有可用的凭据库：%s", unavailableCreds{}.UnavailableDetail())
}

func (unavailableCreds) Read(service, account string) (string, bool) { return "", false }

func (unavailableCreds) Delete(service, account string) bool { return false }

// platformCreds 非 Windows 上没有凭据管理器实现。
func platformCreds() Creds { return unavailableCreds{} }

// isNativeWindows 不是原生 Windows。
func isNativeWindows() bool { return runtime.GOOS == "windows" }

// goosToPlatform 当前平台名（linux/darwin/…；`Backend()` 只按前缀分流）。
func goosToPlatform() string { return runtime.GOOS }
