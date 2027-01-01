//go:build windows

package tray

import (
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	hwndMessage = ^uintptr(2) // (HWND)-3：只收消息的窗口的父
	wmClose     = 0x0010
	wmDestroy   = 0x0002
	wmNull      = 0x0000
	wmCommand   = 0x0111

	mfString = 0x00000000

	idiApplication = 32512
)

type point struct{ X, Y int32 }

type wndClassExW struct {
	Size       uint32
	Style      uint32
	WndProc    uintptr
	ClsExtra   int32
	WndExtra   int32
	Instance   uintptr
	Icon       uintptr
	Cursor     uintptr
	Background uintptr
	MenuName   *uint16
	ClassName  *uint16
	IconSm     uintptr
}

var (
	classNameUTF16 = windows.StringToUTF16("DeployFixTrayMessageWindow")
	classNamePtr   = &classNameUTF16[0]

	trayWndProcCallback = windows.NewCallback(trayWndProc)

	procRegisterClassExW = windows.NewLazySystemDLL("user32.dll").NewProc("RegisterClassExW")
	procCreateWindowExW  = windows.NewLazySystemDLL("user32.dll").NewProc("CreateWindowExW")
	procDefWindowProcW   = windows.NewLazySystemDLL("user32.dll").NewProc("DefWindowProcW")
	procDestroyWindow    = windows.NewLazySystemDLL("user32.dll").NewProc("DestroyWindow")
	procPostQuitMessage  = windows.NewLazySystemDLL("user32.dll").NewProc("PostQuitMessage")
	postMessage          = windows.NewLazySystemDLL("user32.dll").NewProc("PostMessageW")
	procGetModuleHandle  = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetModuleHandleW")
	procLoadIconW        = windows.NewLazySystemDLL("user32.dll").NewProc("LoadIconW")
	procCreatePopupMenu  = windows.NewLazySystemDLL("user32.dll").NewProc("CreatePopupMenu")
	procAppendMenuW      = windows.NewLazySystemDLL("user32.dll").NewProc("AppendMenuW")
	procDestroyMenu      = windows.NewLazySystemDLL("user32.dll").NewProc("DestroyMenu")
	procTrackPopupMenu   = windows.NewLazySystemDLL("user32.dll").NewProc("TrackPopupMenu")
	procGetCursorPos     = windows.NewLazySystemDLL("user32.dll").NewProc("GetCursorPos")
	procSetForeground    = windows.NewLazySystemDLL("user32.dll").NewProc("SetForegroundWindow")
	procGetCurrentThread = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetCurrentThreadId")
)

func currentThreadID() uintptr {
	id, _, _ := procGetCurrentThread.Call()
	return id
}

func createMessageWindow() (uintptr, error) {
	instance, _, _ := procGetModuleHandle.Call(0)
	class := wndClassExW{
		Size:      uint32(unsafe.Sizeof(wndClassExW{})),
		WndProc:   trayWndProcCallback,
		Instance:  instance,
		ClassName: classNamePtr,
	}
	if ok, _, callErr := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&class))); ok == 0 {
		const classAlreadyExists = 1410
		if errno, isErrno := callErr.(windows.Errno); !isErrno || uintptr(errno) != classAlreadyExists {
			return 0, fmt.Errorf("tray: RegisterClassExW 失败：%v", callErr)
		}
	}
	hwnd, _, callErr := procCreateWindowExW.Call(0, uintptr(unsafe.Pointer(classNamePtr)), 0, 0,
		0, 0, 0, 0, hwndMessage, 0, instance, 0)
	if hwnd == 0 {
		return 0, fmt.Errorf("tray: CreateWindowExW 失败：%v", callErr)
	}
	return hwnd, nil
}

func loadIcon(id uint) uintptr {
	instance, _, _ := procGetModuleHandle.Call(0)
	if id != 0 {
		if handle, _, _ := procLoadIconW.Call(instance, uintptr(id)); handle != 0 {
			return handle
		}
	}
	handle, _, _ := procLoadIconW.Call(0, idiApplication)
	return handle
}

func trayWndProc(hwnd uintptr, msg uint32, wparam, lparam uintptr) uintptr {
	switch msg {
	case wmTrayIcon:
		return handleTrayMessage(hwnd, lparam)
	case wmClose:
		_, _, _ = procDestroyWindow.Call(hwnd)
		_, _, _ = procPostQuitMessage.Call(0)
		return 0
	}
	ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wparam, lparam)
	return ret
}

func handleTrayMessage(hwnd uintptr, lparam uintptr) uintptr {
	icon := iconFor(hwnd)
	switch uint32(lparam & 0xFFFF) {
	case wmRButtonUp, wmContextMenu:
		if icon != nil {
			icon.log("tray-right-click：弹菜单")
		}
		showMenu(hwnd, icon)
	case wmLButtonUp, wmLButtonDBL:
		if icon != nil {
			icon.log("tray-left-click：打开界面")
		}
		Dispatch(ItemOpen, actionsOf(icon))
	}
	return 0
}

func iconFor(hwnd uintptr) *Icon {
	if value, ok := windowProcOf.Load(hwnd); ok {
		if icon, isIcon := value.(*Icon); isIcon {
			return icon
		}
	}
	return nil
}

// actionsOf 从 `*Icon` 里取菜单动作。动作存在 `Icon` 上（`Start` 时给的那一份）。
func actionsOf(icon *Icon) Actions {
	if icon == nil {
		return Actions{}
	}
	icon.mu.Lock()
	defer icon.mu.Unlock()
	return icon.actions
}

// showMenu 在鼠标位置弹菜单并派发选中的那一项。
func showMenu(hwnd uintptr, icon *Icon) {
	menu, _, _ := procCreatePopupMenu.Call()
	if menu == 0 {
		return
	}
	defer func() { _, _, _ = procDestroyMenu.Call(menu) }()
	for _, item := range Menu() {
		label := windows.StringToUTF16(item.Label)
		_, _, _ = procAppendMenuW.Call(menu, mfString, uintptr(item.ID), uintptr(unsafe.Pointer(&label[0])))
	}
	var cursor point
	_, _, _ = procGetCursorPos.Call(uintptr(unsafe.Pointer(&cursor)))
	// MSDN：弹之前 `SetForegroundWindow`，弹之后补一条 `WM_NULL`，否则菜单可能不消失。
	_, _, _ = procSetForeground.Call(hwnd)
	cmd, _, _ := procTrackPopupMenu.Call(menu, tpmRightButton|tpmReturnCmd|tpmLeftAlign,
		uintptr(cursor.X), uintptr(cursor.Y), 0, hwnd, 0)
	_, _, _ = postMessage.Call(hwnd, wmNull, 0, 0)
	if cmd == 0 {
		return
	}
	if icon != nil {
		icon.log("tray-menu-command id=%d", cmd)
	}
	if !Dispatch(uint32(cmd), actionsOf(icon)) {
		if icon != nil {
			icon.log("认不出的菜单项 id=%d（什么都不做）", cmd)
		}
	}
}

// wmCommand 只是为了让 `Menu`/`Dispatch` 的 id 语义在源码里有个出处（菜单走 TrackPopupMenu，
// 命令直接由返回值给，不经过 WM_COMMAND）。
var _ = wmCommand

var _ = wmDestroy
