package procs_test

import (
	"os"
	"testing"

	"deployfix/src/internal/procs"
	"deployfix/src/internal/registry"
	"deployfix/src/internal/winhost"
)

// `System()` 是**生产装配点**：金标里四个平台原语全是注入的，所以"忘了接"这件事
// 金标一点都看不出来 —— 真机验收（acceptance/winlocal）第一轮就撞上了它：
// 零值 `Deps{}` 在 `Verdict` 里等价于"进程已退出"，于是**每一个**登记进程都被当成死人，
// 「停止服务」报"0 个已停止 / N 个本就已退出"、`TrackedProcesses` 返回空表 →「端口归属」全变 unknown。
// 这条测试就是钉住"生产装配必须把每个原语都接上"。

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
	// 反证：缺口长什么样（这条断言是"为什么必须有 System()"的可执行说明）。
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
		// WSL interop：`IsWindows` 为真 → 走 Windows 分支，而 pid 是 Linux 的 → 一律看不见。
		// **这与参考实现完全一致**（实测 Python：`is_windows()=True`、`pid_alive(自己的子进程)=False`），
		// 所以这里只记录，不断言 —— 本地启停那类判据必须在**原生 Windows** 上验收。
		t.Logf("WSL interop：进程原语按 Windows 行事，看不到 Linux 子进程（与参考实现一致，#12）")
	}
}
