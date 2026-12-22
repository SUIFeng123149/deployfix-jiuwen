//go:build windows

package win

// 原生枚举那一档（`stoprunning_windows.go`）**只能在 Windows 上真跑**。
//
// 为什么这条判据不能只靠假件：它要回答的是"这台机器上到底有没有在跑某个 exe"，
// 而 Linux 沙盒里那套 `Deps` 全是假件（真正的 `CreateToolhelp32Snapshot` 在那边根本不编译）。
// 所以这里用**本进程自己**当被测对象：拿自己的镜像名 + 所在目录去枚举，必须能把自己列出来
// （`go test` 的 exe 名就是它自己的文件名，路径就是它自己的路径 —— 不依赖任何别人的进程）。
//
// 跑法（本机真机证据）：
//
//	cd src && GOOS=windows GOARCH=amd64 go test -c -o /tmp/win.test.exe ./internal/install/win
//	（在 Windows 上执行那个 exe：`win.test.exe -test.run TestListRunningNative`）

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestListRunningNativeFindsItself(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("拿不到自己的 exe 路径：%v", err)
	}
	procs, ok := listRunningNative(filepath.Base(exe), filepath.Dir(exe))
	if !ok {
		t.Fatal("Windows 上原生枚举必须可用（否则没有 PowerShell 的那台机器仍然装不了）")
	}
	for _, item := range procs {
		if item.PID == os.Getpid() && strings.EqualFold(item.Path, exe) {
			return
		}
	}
	t.Fatalf("没枚举到自己（pid=%d exe=%s）：%v", os.Getpid(), exe, procs)
}

func TestListRunningNativeIgnoresOtherRoots(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("拿不到自己的 exe 路径：%v", err)
	}
	// 镜像名对、但安装根不是它所在的那棵 ⇒ 一个都不许回（"别人的安装"不归这次装）。
	procs, ok := listRunningNative(filepath.Base(exe), filepath.Join(filepath.Dir(exe), "not-this-root"))
	if !ok {
		t.Fatal("原生枚举必须可用")
	}
	if len(procs) != 0 {
		t.Fatalf("路径前缀不匹配的进程被算进来了：%v", procs)
	}
}
