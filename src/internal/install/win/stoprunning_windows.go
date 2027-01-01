//go:build windows

package win

import (
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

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
