//go:build !windows

package secrets

import "runtime"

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
