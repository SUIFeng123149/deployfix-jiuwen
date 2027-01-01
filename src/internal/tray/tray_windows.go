//go:build windows

package tray

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	trayLogName = "tray.log"

	wmApp      = 0x8000
	wmTrayIcon = wmApp + 1

	// 鼠标消息（托盘回调的 `lParam`）。
	wmLButtonUp   = 0x0202
	wmLButtonDBL  = 0x0203
	wmRButtonUp   = 0x0205
	wmContextMenu = 0x007B

	// `NOTIFYICONDATAW.uFlags`
	nifMessage = 0x00000001
	nifIcon    = 0x00000002
	nifTip     = 0x00000004

	// `Shell_NotifyIconW` 的动作
	nimAdd    = 0x00000000
	nimDelete = 0x00000002

	// `TrackPopupMenu` 的开关
	tpmRightButton = 0x0002
	tpmReturnCmd   = 0x0100
	tpmLeftAlign   = 0x0000
)

// notifyIconData 是 `NOTIFYICONDATAW`（Vista+ 的完整形状；字段序与 C 侧一致）。
type notifyIconData struct {
	Size             uint32
	Wnd              uintptr
	ID               uint32
	Flags            uint32
	CallbackMessage  uint32
	Icon             uintptr
	Tip              [128]uint16
	State            uint32
	StateMask        uint32
	Info             [256]uint16
	TimeoutOrVersion uint32
	InfoTitle        [64]uint16
	InfoFlags        uint32
	GuidItem         [16]byte
	BalloonIcon      uintptr
}

func logf(dataPath string, format string, args ...any) {
	if dataPath == "" {
		return
	}
	if err := os.MkdirAll(dataPath, 0o755); err != nil {
		return
	}
	file, err := os.OpenFile(filepath.Join(dataPath, trayLogName),
		os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer func() { _ = file.Close() }()
	_, _ = fmt.Fprintf(file, time.Now().Format("2006-01-02 15:04:05.000 ")+format+"\n", args...)
}

func (i *Icon) log(format string, args ...any) { logf(i.DataPath, format, args...) }

func Start(opts Options) (*Icon, error) {
	icon := newIcon(opts.DataPath, opts.Actions)
	ready := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		icon.mu.Lock()
		icon.thread = currentThreadID()
		icon.mu.Unlock()
		if err := icon.run(opts, ready); err != nil {
			ready <- err
			return
		}
	}()
	if err := <-ready; err != nil {
		return nil, err
	}
	return icon, nil
}

func (i *Icon) run(opts Options, ready chan<- error) error {
	data := notifyIconData{
		Wnd:             0, // 下面填
		ID:              1,
		Flags:           nifMessage | nifIcon | nifTip,
		CallbackMessage: wmTrayIcon,
	}
	data.Size = uint32(unsafe.Sizeof(data))
	copy(data.Tip[:], windows.StringToUTF16(opts.Title))

	hwnd, err := createMessageWindow()
	if err != nil {
		i.log("create-message-window 失败：%v", err)
		ready <- err
		return err
	}
	i.mu.Lock()
	i.hwnd = hwnd
	i.mu.Unlock()
	windowProcOf.Store(hwnd, i)

	data.Wnd = hwnd
	if iconHandle := loadIcon(opts.IconID); iconHandle != 0 {
		data.Icon = iconHandle
	} else {
		i.log("LoadIconW(id=%d) 拿不到 ⇒ 用缺省图标", opts.IconID)
	}
	if ok, _, callErr := shellNotifyIcon.Call(nimAdd, uintptr(unsafe.Pointer(&data))); ok == 0 {
		i.log("Shell_NotifyIconW(NIM_ADD) 失败：err=%v", callErr)
		ready <- fmt.Errorf("tray: 挂不上通知区图标（Shell_NotifyIconW 回 0，err=%v）", callErr)
		return fmt.Errorf("tray: 挂不上图标")
	}
	i.log("icon-added hwnd=0x%x title=%q icon_id=%d", hwnd, opts.Title, opts.IconID)
	ready <- nil

	// 消息循环（窗口关掉 / Stop() 之后才返回）。
	var msg msgStruct
	for {
		ret, _, _ := getMessage.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(ret) <= 0 {
			break
		}
		_, _, _ = translateMessage.Call(uintptr(unsafe.Pointer(&msg)))
		_, _, _ = dispatchMessage.Call(uintptr(unsafe.Pointer(&msg)))
	}
	i.log("消息循环结束")
	i.markDone()
	return nil
}

// Stop 摘掉图标并结束消息循环（幂等）。
func (i *Icon) Stop() {
	i.mu.Lock()
	if i.stopped {
		i.mu.Unlock()
		return
	}
	i.stopped = true
	hwnd := i.hwnd
	i.mu.Unlock()
	if hwnd != 0 {
		data := notifyIconData{Size: uint32(unsafe.Sizeof(notifyIconData{})), Wnd: hwnd, ID: 1}
		_, _, _ = shellNotifyIcon.Call(nimDelete, uintptr(unsafe.Pointer(&data)))
		_, _, _ = postMessage.Call(hwnd, 0x0010, 0, 0) // WM_CLOSE：把消息循环叫醒
		i.log("icon-removed hwnd=0x%x", hwnd)
	}
}

// ── 窗口过程（托盘回调都落在这里）───────────────────────────────────────────

type msgStruct struct {
	HWnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Point   struct{ X, Y int32 }
	Private uint32
}

var (
	windowProcOf sync.Map

	shellNotifyIcon = windows.NewLazySystemDLL("shell32.dll").NewProc("Shell_NotifyIconW")
	getMessage      = windows.NewLazySystemDLL("user32.dll").NewProc("GetMessageW")
	translateMsg    = windows.NewLazySystemDLL("user32.dll").NewProc("TranslateMessage")
	dispatchMsg     = windows.NewLazySystemDLL("user32.dll").NewProc("DispatchMessageW")
)

// 下面这几个名字单独声明：`TranslateMessage`/`DispatchMessageW` 的短名在别处也用得到。
var (
	translateMessage = translateMsg
	dispatchMessage  = dispatchMsg
)

// 平台无关的那一半（`Menu` / `Dispatch`）在 `tray.go`；这里只补 Windows 专有件。
var _ = wmLButtonUp
