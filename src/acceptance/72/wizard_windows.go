//go:build windows

package main

import (
	"strconv"
	"strings"
	"time"

	"deployfix/src/internal/proc"
	"deployfix/src/internal/winhost"
)

// hostIsWindows 本程序只在原生 Windows 上有意义（WSL 里跑的是 linux 那份，自报 SKIP）。
func hostIsWindows() bool { return proc.NativeWindows }

// windowTitleOf 抓「这个进程的顶层窗口标题」（一次枚举里取第一个含特征的可见窗口）。
//
// 为什么要单独判「框在不在」：v0.56.116 之前模态框会卡住自退，v0.56.116 之后是后台弹 ——
// 但**如果那一档根本没弹**（比如 pops() 判成有控制台），进程同样会很快退出，
// 只看「退出得快」会把它当成通过（脚本时代就踩过这个假绿）。
func windowTitleOf(pid int) string {
	if pid <= 0 {
		return ""
	}
	host := winhost.System()
	if host.Gui == nil || host.Gui.EnumerateWindows == nil {
		return ""
	}
	for _, row := range host.Gui.EnumerateWindows() {
		if row.PID != pid || !row.Visible {
			continue
		}
		if strings.Contains(row.Title, windowGrep) {
			return row.Title
		}
	}
	return ""
}

// forceKill 只用于「超预算还没退」的收尾（判据本身照样判红，这里只是不留下僵尸向导）。
func forceKill(pid int) {
	if pid <= 0 {
		return
	}
	_, _ = proc.RunText([]string{"taskkill", "/F", "/PID", strconv.Itoa(pid)},
		proc.Options{Timeout: 10 * time.Second})
}
