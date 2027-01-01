//go:build windows

package win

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
	procs, ok := listRunningNative(filepath.Base(exe), filepath.Join(filepath.Dir(exe), "not-this-root"))
	if !ok {
		t.Fatal("原生枚举必须可用")
	}
	if len(procs) != 0 {
		t.Fatalf("路径前缀不匹配的进程被算进来了：%v", procs)
	}
}
