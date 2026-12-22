//go:build !windows

package main

// hostIsWindows 非 Windows 一律 false ⇒ 主程序自报 SKIP（不假绿）。
func hostIsWindows() bool { return false }

// windowTitleOf 非 Windows 拿不到窗口表（这条判据只在真机上有意义）。
func windowTitleOf(int) string { return "" }

// forceKill 非 Windows 走不到（SKIP 在前），留空实现只为两平台同形。
func forceKill(int) {}
