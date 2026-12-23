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

// instancePidName 是"那一个实例的 pid"落在数据目录里的文件名。
//
// 为什么需要它（v0.56.65 真机探针抓到）：光按**窗口标题**找"已有窗口"是不安全的 ——
// 本机上完全可能同时跑着**另一份**妙手客户端（例如用户装在 `D:\DeployFix` 的那份，
// 窗口标题一模一样）⇒ `FindWindowW` 会随 Z 序挑到**别人家**的窗口：既叫不回我们这一份，
// 又平白动了别人的窗口。探针实测就是这样（E4 当场红）。
//
// 所以：**第一份**把自己的 pid 写进 `<数据目录>/webview2/instance.pid`，
// **第二份**只认"这个 pid 的顶层窗口"；pid 读不到 ⇒ 如实回 false（**不猜**）。
const instancePidName = "instance.pid"

// AcquireInstance 试着拿到"这一份客户端"的那个**命名互斥体**（`CreateMutexW`）。
//
// 四条口径（都对得上 `singleinstance.go` 的注释）：
//
//	拿到 且 `GetLastError() != ERROR_ALREADY_EXISTS` ⇒ `IsFirst() == true`（我们就是那一个）
//	    —— 顺手把自己的 pid 写进 `<dataPath>/instance.pid`；
//	拿到 且 `ERROR_ALREADY_EXISTS`                 ⇒ `IsFirst() == false`（已经有一个在跑）
//	    —— 顺手读出**那一个**的 pid（给 `ActivateExisting` 用；读不到就留 0 ⇒ 不猜窗口）；
//	**建不出来**（名列非法 / 句柄为 0）            ⇒ `IsFirst() == true` + 如实记一行日志。
//
// 最后那条是**故意的**：判定拿不到时"当作第一个"只是"少拦一次"（多开一个窗口），
// 反过来会让用户**双击没反应** —— 那种 bug 比多一个窗口坏得多。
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
		// 句柄为 0 才是**真的失败**（`Call` 的 err 在成功时也可能带着上一次的残留 ⇒ 不看它）。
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

// ActivateExisting 把**已经在跑**的那一个窗口叫到前面来（"再双击一次"该有的反应）。
//
// 找法（顺序即优先级）：
//
//	① **只认那一个实例的 pid**（`instance.pid` 里记的）—— 同一台机器上跑着第二份妙手、
//	   或者用户自己开着同名的窗口，都不会被误当成"我们的窗口"（探针实测过这个坑）；
//	② 先按窗口标题精确匹配（`title`，退到 `DefaultTitle`），匹配不到再取"这个进程里唯一
//	   有标题的顶层窗口"兜底；
//	③ 找到先 `ShowWindow(SW_SHOW)`（**收进托盘时窗口是藏着的**，不先显示的话
//	   `SetForegroundWindow` 只对着一扇看不见的窗使劲），最小化过就先 `SW_RESTORE`，
//	   最后拉到最前。
//
// 回 false = 没找到 / 不知道对方 pid（可能窗口还没建好）—— 调用方**如实说一句**，
// 绝不假装已经叫出来了、也绝不去动别人家的窗口。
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

// findTopLevelWindowFor 在**指定 pid 的顶层窗口**里找一个：先要标题精确匹配，
// 退而求其次要"唯一有标题的那个"（客户端进程里只有界面窗口是有标题的顶层窗口）。
//
// 为什么不用 `FindWindowW`（标题匹配那一条老路）：它**看 pid**，而标题全机器唯一是做不到的。
// 这里用 `FindWindowExW(NULL, prev, NULL, NULL)` 按 Z 序枚举顶层窗口（不需要回调、也不需要
// `EnumWindows` 的 `NewCallback`，于是没有"回调只能建有限个"的顾虑）。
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

// Release 放掉那个互斥体 + 清掉 pid 文件（进程退出也会放，这里是为了"自测里当场验第二份"）。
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
		// 只有"那一个"才写/清这个文件（第二份碰都不碰 —— 它清掉就是给别人挖坑）。
		_ = os.Remove(instancePidPath(i.dataPath))
	}
}

// instancePidPath 是 `<dataPath>/instance.pid`（`dataPath` 为空 ⇒ 空串 = 这一档不做）。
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

// readInstancePid 读"那一个实例"的 pid（读不到 / 内容不是数字 ⇒ 0 = 不知道）。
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

// swRestore 的定义在 `nativewindow_windows.go` 的常量块里（`Show()` 与这里共用同一个值，
// 两处各写一遍迟早漂移 —— v0.56.178 修 `Show()` 时正好撞上）。
