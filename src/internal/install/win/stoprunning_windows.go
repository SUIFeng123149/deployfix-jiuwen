//go:build windows

package win

// 「没有 PowerShell 也要看得见进程」的第三档（用户 2026-10-21 真机现场）。
//
// 那台机器上 `powershell.exe` 既不在 PATH 里、固定落点也没有（精简过的系统 / 被裁剪的环境），
// 而安装器的**第一步**就是"先确认安装根里有没有在跑的妙手" ⇒ 拿不到 PowerShell 就整个装不了。
// 原生枚举不依赖任何外部命令：`CreateToolhelp32Snapshot` 拿进程表、
// `QueryFullProcessImageName` 拿可执行文件路径 —— 判据与 PowerShell 那条**逐条相同**
// （镜像名 == `DeployFix.exe` 且路径前缀 == 安装根，大小写不敏感）。
//
// 走 `golang.org/x/sys/windows`（`go.mod` 里本就是直接依赖 ⇒ 不引新模块，与
// `internal/install/desktop_windows.go` / `internal/winservice/elevated_windows.go` 同一先例）。
//
// **只读**：开句柄只为读路径，拿到就关；不写任何东西。读不到的进程（别人的 / 已退出的）
// 一律**跳过**——与 PowerShell 那条对 `ExecutablePath` 为空的处理同一份口径（"看不见"不等于
// "没有在跑"，所以"列不出来"由调用方按 `ErrCannotTell` 处理）。

import (
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// listRunningNative 列出"镜像名与安装根都对得上"的进程。
//
// 返回 `ok=false` 表示"这一档没法用"（快照建不起来）—— 调用方据此退回"说不清就回错"，
// 绝不把"枚举失败"当成"一个都没在跑"。
func listRunningNative(imageName string, prefix string) ([]RunningProcess, bool) {
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, false
	}
	defer windows.CloseHandle(snapshot)

	want := strings.ToLower(strings.TrimSpace(imageName))
	root := strings.ToLower(prefix)
	entry := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	if err = windows.Process32First(snapshot, &entry); err != nil {
		// 拿不到第一项 = 这张快照读不动（不是"没有进程"）⇒ 老实说"这一档不可用"。
		return nil, false
	}
	out := []RunningProcess{}
	for {
		if strings.EqualFold(windows.UTF16ToString(entry.ExeFile[:]), want) {
			if path, ok := processImagePath(entry.ProcessID); ok &&
				strings.HasPrefix(strings.ToLower(path), root) {
				out = append(out, RunningProcess{PID: int(entry.ProcessID), Path: path})
			}
		}
		if err = windows.Process32Next(snapshot, &entry); err != nil {
			break
		}
	}
	return out, true
}

// processImagePath 取一个进程的可执行文件路径（`PROCESS_QUERY_LIMITED_INFORMATION`：
// 同用户进程不需要提权，别人的进程读不到就跳）。
func processImagePath(pid uint32) (string, bool) {
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return "", false
	}
	defer windows.CloseHandle(handle)
	buffer := make([]uint16, windows.MAX_LONG_PATH)
	size := uint32(len(buffer))
	if err := windows.QueryFullProcessImageName(handle, 0, &buffer[0], &size); err != nil {
		return "", false
	}
	if size == 0 || size > uint32(len(buffer)) {
		return "", false
	}
	return windows.UTF16ToString(buffer[:size]), true
}
