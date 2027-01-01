package procs_test

import (
	"os"
	"testing"

	"deployfix/src/internal/procs"
	"deployfix/src/internal/registry"
	"deployfix/src/internal/winhost"
)

func TestSystemWiresEveryPlatformPrimitive(t *testing.T) {
	deps := procs.System()
	if deps.Alive == nil {
		t.Error("System().Alive 是 nil —— 零值会让 Verdict 把每个活进程判成 gone")
	}
	if deps.Command == nil {
		t.Error("System().Command 是 nil —— pid 复用防护的第一把锁会退化成『读不到命令行』")
	}
	if deps.Created == nil {
		t.Error("System().Created 是 nil —— pid 复用防护的第二把锁永不触发")
	}
	if deps.Kill == nil {
		t.Error("System().Kill 是 nil —— StopProject 永远杀不掉任何东西")
	}
	if deps.RunCIM == nil {
		t.Error("System().RunCIM 是 nil —— Holders/ParentMap 永远拿不到进程清单")
	}
}

func TestZeroValueDepsLooksLikeGone(t *testing.T) {
	row := registry.NewItem(registry.Procs)
	row.Set("pid", os.Getpid())
	if verdict, why := procs.Verdict(row, procs.Deps{}); verdict != "gone" {
		t.Fatalf("零值 Deps 应当把进程判成 gone（缺口的形状变了？）：%s %s", verdict, why)
	}
}

func TestSystemRecognisesOwnProcessOnNativePlatforms(t *testing.T) {
	deps := procs.System()
	wh := winhost.System()
	pid := os.Getpid()

	switch {
	case winhost.NativeWindows(wh):
		if !deps.Alive(pid) {
			t.Fatal("原生 Windows 上 System().Alive 认不出自己（tasklist 分支坏了？）")
		}
		if procs.FirstToken(deps.Command(pid)) == "" {
			t.Fatal("原生 Windows 上 System().Command 读不到自己的命令行（CIM 分支坏了？）")
		}
	case !winhost.IsWindows(wh):
		if !deps.Alive(pid) {
			t.Fatal("POSIX 上 System().Alive 认不出自己（/proc 分支坏了？）")
		}
		if procs.FirstToken(deps.Command(pid)) == "" {
			t.Fatal("POSIX 上 System().Command 读不到自己的命令行（/proc/<pid>/cmdline 分支坏了？）")
		}
	default:
		t.Logf("WSL interop：进程原语按 Windows 行事，看不到 Linux 子进程（与参考实现一致，#12）")
	}
}
