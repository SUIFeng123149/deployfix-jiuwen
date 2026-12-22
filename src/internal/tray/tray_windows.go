//go:build windows

package tray

// Windows 上的真实现（见 `tray.go` 文件头的形态与线程纪律）。
//
// ⚠ 这一份是"**自己拼 `NOTIFYICONDATAW`**"的那条路：`golang.org/x/sys/windows` 里**没有**
// 托盘那一族 API，所以这里只用它的 `NewLazySystemDLL` 拿过程地址、自己声明结构体。
// 结构体布局必须与 C 侧**逐字段同序**（`cbSize` 用 `unsafe.Sizeof` 现算 —— 手写常数会在
// 32/64 位或字段增删时静默错位，而错位的表现是"图标根本不出来"）。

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

	// 窗口消息：`WM_APP` 之后的第一个（托盘回调都发到这个窗口上）。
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

// logf 把一行诊断写进 `<dataPath>/tray.log`（`dataPath` 是**目录**，与
// `internal/nativewindow.logf` 同一口径、也与 `Options.DataPath` 的注释一致）。
//
// ⚠ v0.56.65 真机探针抓到过一处**不一致**：这里原先写的是 `filepath.Dir(dataPath)` ⇒
// 壳把 `<数据目录>/webview2` 传进来时，日志落到了 `<数据目录>/tray.log`（少一层），
// 于是"托盘挂上了吗"在真机上根本查不到（探针 D1/D2 当场红）。现在两者同一口径。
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

// Start 挂一个托盘图标（**非阻塞**：消息循环在它自己的 OS 线程上跑）。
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
		// 拿不到 exe 图标 ⇒ 至少把提示挂上（图标会是缺省的那个，但功能可用）。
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
	// ★ 这一格是给客户端壳的（`clientshell.closeToTray`）：图标没了 ⇒ 壳必须能收尾，
	// 否则它会卡在"等用户点退出"上，变成一个**看不见也退不出**的进程。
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
	windowProcOf sync.Map // hwnd → *Icon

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
