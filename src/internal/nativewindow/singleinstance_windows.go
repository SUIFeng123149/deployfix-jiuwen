package nativewindow

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

const instancePidName = "instance.pid"

func AcquireInstance(name string, dataPath string) *Instance {
	instance := &Instance{first: true, name: name, dataPath: dataPath}
	if strings.TrimSpace(name) == "" {
		return instance
	}
	ptr, err := windows.UTF16PtrFromString(name)
	if err != nil {
		logf(dataPath, "single-instance：名字用不了（%v）⇒ 不拦（当作第一个）", err)
		return instance
	}
	handle, _, callErr := procOf("kernel32.dll", "CreateMutexW").Call(0, 0, uintptr(unsafe.Pointer(ptr)))
	if handle == 0 {
		logf(dataPath, "single-instance：CreateMutexW 失败 ⇒ 不拦（当作第一个）name=%s err=%v", name, callErr)
		return instance
	}
	instance.handle = handle
	instance.first = !errors.Is(callErr, windows.ERROR_ALREADY_EXISTS)
	if instance.first {
		instance.pid = os.Getpid()
		writeInstancePid(dataPath, instance.pid)
	} else {
		instance.pid = readInstancePid(dataPath)
	}
	logf(dataPath, "single-instance：mutex=%s first=%v pid=%d", name, instance.first, instance.pid)
	return instance
}

func (i *Instance) ActivateExisting(title string) bool {
	if i == nil || i.pid == 0 {
		return false
	}
	hwnd := findTopLevelWindowFor(uint32(i.pid), []string{title, DefaultTitle})
	if hwnd == 0 {
		return false
	}
	if iconic, _, _ := procOf("user32.dll", "IsIconic").Call(hwnd); iconic != 0 {
		procOf("user32.dll", "ShowWindow").Call(hwnd, swRestore)
	}
	procOf("user32.dll", "ShowWindow").Call(hwnd, swShow)
	procOf("user32.dll", "SetForegroundWindow").Call(hwnd)
	return true
}

func findTopLevelWindowFor(pid uint32, titles []string) uintptr {
	wanted := make([]string, 0, len(titles))
	for _, candidate := range titles {
		if strings.TrimSpace(candidate) != "" {
			wanted = append(wanted, candidate)
		}
	}
	var fallback uintptr
	previous := uintptr(0)
	for {
		hwnd, _, _ := procOf("user32.dll", "FindWindowExW").Call(0, previous, 0, 0)
		if hwnd == 0 {
			break
		}
		previous = hwnd
		var owner uint32
		procOf("user32.dll", "GetWindowThreadProcessId").Call(hwnd, uintptr(unsafe.Pointer(&owner)))
		if owner != pid {
			continue
		}
		title := windowTitle(hwnd)
		for _, want := range wanted {
			if title == want {
				return hwnd
			}
		}
		if title != "" && fallback == 0 {
			fallback = hwnd
		}
	}
	return fallback
}

// windowTitle 读一个窗口的标题（读不到回空串）。
func windowTitle(hwnd uintptr) string {
	length, _, _ := procOf("user32.dll", "GetWindowTextLengthW").Call(hwnd)
	if length == 0 {
		return ""
	}
	buffer := make([]uint16, length+1)
	copied, _, _ := procOf("user32.dll", "GetWindowTextW").Call(
		hwnd, uintptr(unsafe.Pointer(&buffer[0])), uintptr(len(buffer)))
	if copied == 0 {
		return ""
	}
	return windows.UTF16ToString(buffer[:copied])
}

func (i *Instance) Release() {
	if i == nil {
		return
	}
	if i.handle == 0 {
		return
	}
	handle := i.handle
	first := i.first
	i.handle = 0
	procOf("kernel32.dll", "ReleaseMutex").Call(handle)
	procOf("kernel32.dll", "CloseHandle").Call(handle)
	if first {
		_ = os.Remove(instancePidPath(i.dataPath))
	}
}

func instancePidPath(dataPath string) string {
	if strings.TrimSpace(dataPath) == "" {
		return ""
	}
	return filepath.Join(dataPath, instancePidName)
}

// writeInstancePid 记下"那一个实例"的 pid（失败只记一行日志：单实例判定不受影响）。
func writeInstancePid(dataPath string, pid int) {
	path := instancePidPath(dataPath)
	if path == "" {
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		logf(dataPath, "single-instance：pid 目录建不出来（%v）", err)
		return
	}
	if err := os.WriteFile(path, []byte(fmt.Sprintf("%d\n", pid)), 0o644); err != nil {
		logf(dataPath, "single-instance：pid 写不进去（%v）", err)
	}
}

func readInstancePid(dataPath string) int {
	path := instancePidPath(dataPath)
	if path == "" {
		return 0
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || pid <= 0 {
		return 0
	}
	return pid
}
