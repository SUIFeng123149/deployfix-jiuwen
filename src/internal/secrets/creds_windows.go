//go:build windows

package secrets

import (
	"fmt"
	"syscall"
	"unicode/utf16"
	"unsafe"
)

// Windows 凭据管理器（`advapi32` 的 `CredWriteW`/`CredReadW`/`CredDeleteW`）。
//
// 与 Python 侧的对应关系：那边是 `ctypes.WinDLL("advapi32")` + `CREDENTIAL` 结构体，
// 这边用标准库的 `syscall.NewLazyDLL` —— **不引新依赖**，语义逐字对应：
//   - 类型 `CRED_TYPE_GENERIC`(1)、持久化 `CRED_PERSIST_LOCAL_MACHINE`(2)；
//   - 目标名 `service/account`（同 `_win_target`）；
//   - 秘密按 **UTF-16LE** 写进 `CredentialBlob`（`CredWriteW` 的宽字符约定）。
type winCreds struct{}

const (
	credTypeGeneric         = 1
	credPersistLocalMachine = 2
)

// CREDENTIAL 是 `advapi32` 的结构体（字段顺序与 Windows SDK 一致，**不能改**）。
type winCredential struct {
	Flags              uint32
	Type               uint32
	TargetName         *uint16
	Comment            *uint16
	LastWritten        syscall.Filetime
	CredentialBlobSize uint32
	CredentialBlob     *byte
	Persist            uint32
	AttributeCount     uint32
	Attributes         uintptr
	TargetAlias        *uint16
	UserName           *uint16
}

var (
	advapi32    = syscall.NewLazyDLL("advapi32.dll")
	credWriteW  = advapi32.NewProc("CredWriteW")
	credReadW   = advapi32.NewProc("CredReadW")
	credDeleteW = advapi32.NewProc("CredDeleteW")
	credFree    = advapi32.NewProc("CredFree")
)

// Available 能不能用（等价于 Python 那边"加载 advapi32 成功"）。
func (winCreds) Available() bool { return advapi32.Load() == nil }

// UnavailableDetail 不可用时给人看的原因（文案与参考实现同形，便于金标对账）。
func (winCreds) UnavailableDetail() string {
	if err := advapi32.Load(); err != nil {
		return fmt.Sprintf("加载 advapi32 失败（%v）", err)
	}
	return ""
}

// Write 写一条 Generic 凭据（`CredWriteW`）。
func (winCreds) Write(service, account, secret string) error {
	if !(winCreds{}).Available() {
		return fmt.Errorf("%s", (winCreds{}).UnavailableDetail())
	}
	target, err := syscall.UTF16PtrFromString(winTarget(service, account))
	if err != nil {
		return fmt.Errorf("目标名转 UTF-16 失败：%w", err)
	}
	user, err := syscall.UTF16PtrFromString(account)
	if err != nil {
		return fmt.Errorf("用户名转 UTF-16 失败：%w", err)
	}
	comment, _ := syscall.UTF16PtrFromString("DeployFix remote password")
	blob := utf16.Encode([]rune(secret))
	raw := make([]byte, len(blob)*2)
	for index, unit := range blob {
		raw[index*2] = byte(unit)
		raw[index*2+1] = byte(unit >> 8)
	}
	cred := winCredential{
		Type:               credTypeGeneric,
		TargetName:         target,
		Comment:            comment,
		CredentialBlobSize: uint32(len(raw)),
		Persist:            credPersistLocalMachine,
		UserName:           user,
	}
	if len(raw) > 0 {
		cred.CredentialBlob = &raw[0]
	}
	ret, _, callErr := credWriteW.Call(uintptr(unsafe.Pointer(&cred)), 0)
	if ret == 0 {
		return fmt.Errorf("CredWriteW 失败（%v）", callErr)
	}
	return nil
}

// Read 读一条 Generic 凭据（没有 → `("", false)`）。
func (winCreds) Read(service, account string) (string, bool) {
	if !(winCreds{}).Available() {
		return "", false
	}
	target, err := syscall.UTF16PtrFromString(winTarget(service, account))
	if err != nil {
		return "", false
	}
	var cred *winCredential
	ret, _, _ := credReadW.Call(uintptr(unsafe.Pointer(target)), credTypeGeneric, 0,
		uintptr(unsafe.Pointer(&cred)))
	if ret == 0 || cred == nil {
		return "", false
	}
	defer credFree.Call(uintptr(unsafe.Pointer(cred))) // 读完必须还（否则凭据内存泄漏）
	if cred.CredentialBlob == nil || cred.CredentialBlobSize == 0 {
		return "", true
	}
	raw := unsafe.Slice(cred.CredentialBlob, cred.CredentialBlobSize)
	units := make([]uint16, 0, len(raw)/2)
	for index := 0; index+1 < len(raw); index += 2 {
		units = append(units, uint16(raw[index])|uint16(raw[index+1])<<8)
	}
	return string(utf16.Decode(units)), true
}

// Delete 删一条 Generic 凭据（删掉了 → true）。
func (winCreds) Delete(service, account string) bool {
	if !(winCreds{}).Available() {
		return false
	}
	target, err := syscall.UTF16PtrFromString(winTarget(service, account))
	if err != nil {
		return false
	}
	ret, _, _ := credDeleteW.Call(uintptr(unsafe.Pointer(target)), credTypeGeneric, 0)
	return ret != 0
}

// platformCreds 生产实现（Windows 上就是凭据管理器）。
func platformCreds() Creds { return winCreds{} }

// isNativeWindows 真的在 Windows 上跑（金标里可注入）。
func isNativeWindows() bool { return true }

// goosToPlatform 当前平台名（对应 Python 的 `sys.platform`）。
func goosToPlatform() string { return "win32" }
