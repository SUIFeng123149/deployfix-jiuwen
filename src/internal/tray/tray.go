// Package tray 是**通知区图标（托盘）+ 右键菜单**（客户端壳"最小化到托盘"那一档）。
//
// # 为什么现在才有（用户 2026-09-27 的第 3 条）
//
// 参考实现用 `pystray`（可选依赖 + 它自己的 GUI 事件循环）。Go 侧从来没迁过 ——
// `internal/clientshell/system.go` 的 `notMigratedTray` 一直**响亮回未迁移**，
// 于是"关窗是收进托盘还是彻底退出"这件事在 Go 客户端上**根本没法选**（用户原话：
// 「客户端和引擎没有给用户设计关闭是最小化到托盘还是彻底退出的选项」）。
//
// # 形态（零新依赖、零 cgo）
//
// 全部走 `golang.org/x/sys/windows` 的 `NewLazySystemDLL`（**已在 `go.mod` 里**）：
//
//	shell32!Shell_NotifyIconW   图标增删改（NIM_ADD / NIM_DELETE）
//	user32!CreateWindowExW      一个**只收消息**的窗口（`HWND_MESSAGE` 的父）当回调落点
//	user32!CreatePopupMenu / AppendMenuW / TrackPopupMenu / DestroyMenu   右键菜单
//	user32!LoadIconW            图标取自**我们 exe 的资源段**（`internal/winres` 的 GroupIconID）
//
// **线程纪律**（与 `internal/nativewindow` 同一族）：消息窗口必须**创建**并**跑消息循环**在
// 同一条 OS 线程上 ⇒ 这里起一条 `runtime.LockOSThread()` 钉住的 goroutine，`Start` 等它 ready
// 之后**非阻塞返回**（形状与开窗那一档一致，壳那边不用为它改流程）。
//
// # 平台无关的那一半
//
// “菜单有哪几项、点了哪一项该叫谁”是**纯逻辑**（`Menu()` / `Dispatch()`），
// 于是它能在 Linux CI 上被判；`tray_other.go` 只回 `ErrUnsupported`（这一档不存在）。
package tray

import (
	"errors"
	"sync"
)

// Icon 是一个已经挂上去的托盘图标（`Stop()` 之前一直有效）。
//
// 类型声明放在**平台无关**的这一份里（平台文件只提供行为）：非 Windows 的 stub 也就能用
// 同一个签名把"这一档不存在"说清楚。
type Icon struct {
	// DataPath 是诊断日志的落点（见 `Options.DataPath`）。
	DataPath string

	mu      sync.Mutex
	hwnd    uintptr
	thread  uintptr
	stopped bool
	actions Actions
	// done 在**消息循环结束那一刻**关上（图标没了）。
	//
	// 为什么壳需要它：`tray` 的消息窗口如果被外部关掉（或循环因任何原因退出），
	// `Icon.Stop()` 就再也送不到了 —— 那时壳正卡在"等用户点退出"上，会变成一个
	// **看不见也退不出**的进程。有了这一格，壳能如实收尾（见 `clientshell.closeToTray`）。
	done     chan struct{}
	doneMark bool
}

// Done 回"这个图标没了"那一格信号（**可能是 nil**：消息循环没起来 / 假件 ⇒ 永远不触发）。
func (i *Icon) Done() <-chan struct{} {
	if i == nil {
		return nil
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.done
}

// markDone 关上 `Done()` 那一格（重复调用安全）。
//
// 谁是发布者：`tray_windows.go` 的消息循环线程（`run` 返回时）—— 只有它知道图标没了。
func (i *Icon) markDone() {
	if i == nil {
		return
	}
	i.mu.Lock()
	done, marked := i.done, i.doneMark
	i.doneMark = true
	i.mu.Unlock()
	if done != nil && !marked {
		close(done)
	}
}

// newIcon 建一个带 `done` 那一格的图标（`Start` 用；`done` 必须在起线程**之前**建好）。
func newIcon(dataPath string, actions Actions) *Icon {
	return &Icon{DataPath: dataPath, actions: actions, done: make(chan struct{})}
}

// HWND 是承载托盘回调的那个窗口（Windows 上是"只收消息"的那一个；别的平台回 0）。
func (i *Icon) HWND() uintptr {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.hwnd
}

// ErrUnsupported 是"这一档在当前平台不存在"（非 Windows）。
var ErrUnsupported = errors.New("tray: 通知区图标这一档只有 Windows 有")

// 菜单项的 id（**从 1 起**：0 是 `TrackPopupMenu` 的"没选中"）。
//
// ⚠ id 是**与 `TrackPopupMenu` 的约定**：改号要连 `tray_menu_windows.go` 里
// `TrackPopupMenu` 的返回处理一起看（它按 id 原样交给 `Dispatch`）。
const (
	ItemOpen = 1
	ItemDiag = 2
	ItemQuit = 3
)

// Item 是一个菜单项（label 是给用户看的原话；顺序 = 菜单里的顺序）。
type Item struct {
	ID    uint32
	Label string
}

// Menu 是右键菜单（**唯一一份**：顺序与文案都在这）。
//
// 三项的顺序与参考实现逐项对齐（`python-reference/src/deployfix/client.py:543-547`
// 的 `pystray.Menu(MenuItem("打开界面", …), MenuItem("导出诊断包", …), MenuItem("退出", …))`）：
// **打开界面 / 导出诊断包 / 退出**。
//
// "导出诊断包"这一项的**菜单体**接在 `internal/clientshell/closing.go` 的
// `closeToTray`（它调 `internal/diag` 的 `Collect` + `WriteBundle`）—— 与本包无关：
// 这个包只认"哪一项、什么文案"，回调由壳注入（同 Open / Quit）。
func Menu() []Item {
	return []Item{
		{ID: ItemOpen, Label: "打开界面"},
		{ID: ItemDiag, Label: "导出诊断包"},
		{ID: ItemQuit, Label: "退出妙手（同时关闭引擎）"},
	}
}

// Options 是挂一个托盘图标要的全部输入（**没有隐式读机器**）。
type Options struct {
	// Title 是悬停提示（也是"这是谁"的那一句话）。
	Title string
	// IconID 是 exe 资源段里的图标 id（`internal/winres` 的 `GroupIconID`）。
	// 0 ⇒ 系统缺省图标（**不是**我们想要的：那会是一个白纸）。
	IconID uint
	// Actions 是菜单两项各自要做的事。
	Actions Actions
	// DataPath 是诊断日志落点（`<数据目录>/webview2/tray.log`）——
	// GUI 子系统从资源管理器双击时没有控制台，`say` 到不了人眼前（与 nativewindow 同一条理由）。
	DataPath string
}

// Actions 是菜单三项各自要做的事（都由壳注入 —— 这个包不认识引擎/窗口/诊断）。
type Actions struct {
	// Open 把界面窗口拿回来（壳里就是 `Window.Show()`）。
	Open func()
	// Diag 导出一份诊断包（壳里就是 `diag.Collect` + `diag.WriteBundle`）。
	//
	// ⚠ 参考实现在这一项里把异常**静默吞掉**（`contextlib.suppress(Exception)`）；
	// Go 侧**不吞**：失败要 `say` 出来（"诊断包没导出成"不该是一个静默的空操作）。
	Diag func()
	// Quit 走"彻底退出"那条路（壳里就是关闭动画 + 停引擎 + 等它真死 + 退进程）。
	Quit func()
}

// Dispatch 把"点了哪一项"折成一次调用（**平台无关**，Linux CI 上直接判）。
//
// 认不出的 id ⇒ **什么都不做**（不 panic、也不当成"退出"—— 误当成退出会平白杀掉用户的会话）。
func Dispatch(id uint32, actions Actions) bool {
	switch id {
	case ItemOpen:
		if actions.Open != nil {
			actions.Open()
		}
		return true
	case ItemDiag:
		if actions.Diag != nil {
			actions.Diag()
		}
		return true
	case ItemQuit:
		if actions.Quit != nil {
			actions.Quit()
		}
		return true
	}
	return false
}
