package tray

import (
	"errors"
	"sync"
)

type Icon struct {
	DataPath string

	mu       sync.Mutex
	hwnd     uintptr
	thread   uintptr
	stopped  bool
	actions  Actions
	done     chan struct{}
	doneMark bool
}

func (i *Icon) Done() <-chan struct{} {
	if i == nil {
		return nil
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.done
}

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

func Menu() []Item {
	return []Item{
		{ID: ItemOpen, Label: "打开界面"},
		{ID: ItemDiag, Label: "导出诊断包"},
		{ID: ItemQuit, Label: "退出妙手（同时关闭引擎）"},
	}
}

type Options struct {
	// Title 是悬停提示（也是"这是谁"的那一句话）。
	Title  string
	IconID uint
	// Actions 是菜单两项各自要做的事。
	Actions  Actions
	DataPath string
}

type Actions struct {
	// Open 把界面窗口拿回来（壳里就是 `Window.Show()`）。
	Open func()
	Diag func()
	// Quit 走"彻底退出"那条路（壳里就是关闭动画 + 停引擎 + 等它真死 + 退进程）。
	Quit func()
}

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
