package procs_test

import (
	"strings"
	"testing"

	"deployfix/src/internal/procs"
	"deployfix/src/internal/registry"
)

// 不变量（金标之外那一半）：这里钉**安全边界** —— 这一层最危险的错误是"杀错进程"。

func TestVerdictNeverSaysOursForReusedPID(t *testing.T) {
	row := registry.NewItem(registry.Procs)
	row.Set("pid", 4321)
	row.Set("cmdline", "java -jar app.jar")
	row.Set("created", 1758180000.0)
	row.Set("registered", 1758180010.0)
	// 创建时间远晚于登记时刻 → 一定是被回收后重用的 pid
	deps := procs.Deps{
		Alive:   func(int) bool { return true },
		Command: func(int) string { return "java -jar app.jar" },
		Created: func(int) (float64, bool) { return 1758180300.0, true },
	}
	verdict, why := procs.Verdict(row, deps)
	if verdict != "reused" {
		t.Fatalf("创建时间晚 290s 应判 reused，得到 %s（%s）", verdict, why)
	}
	// 命令行读不到 → 保守跳过（也是 reused，绝不杀）
	deps.Command = func(int) string { return "" }
	verdict, _ = procs.Verdict(row, deps)
	if verdict != "reused" {
		t.Fatalf("读不到命令行应判 reused，得到 %s", verdict)
	}
}

func TestStopProjectKeepsOtherProjectsAndFailures(t *testing.T) {
	home := t.TempDir()
	rows := []*registry.Item{}
	for _, spec := range []struct {
		pid  int
		root string
	}{
		{1, "/tmp/df/a"}, {2, "/tmp/df/a"}, {3, "/tmp/df/b"},
	} {
		item := registry.NewItem(registry.Procs)
		item.Set("pid", spec.pid)
		item.Set("root", spec.root)
		item.Set("cmdline", "run.exe")
		item.Set("created", 1.0)
		item.Set("registered", 2.0)
		rows = append(rows, item)
	}
	if err := registry.Procs.Save(home, rows, "2026-09-18T00:00:00Z"); err != nil {
		t.Fatalf("造表失败：%v", err)
	}
	deps := procs.Deps{
		Alive:   func(int) bool { return true },
		Command: func(int) string { return "run.exe" },
		Created: func(int) (float64, bool) { return 1.5, true },
		Kill:    func(pid int) bool { return pid == 1 }, // 2 杀不掉
	}
	result := procs.StopProject(home, "/tmp/df/a", deps)
	if len(result.Stopped) != 1 || len(result.Failed) != 1 {
		t.Fatalf("结果不对：stopped=%d failed=%d", len(result.Stopped), len(result.Failed))
	}
	if result.OK {
		t.Fatal("有 failed 时 ok 必须是 false（界面据此报错）")
	}
	after, err := registry.Procs.Load(home)
	if err != nil {
		t.Fatalf("读回失败：%v", err)
	}
	pids := map[int]bool{}
	for _, row := range after {
		pids[row.Int("pid")] = true
	}
	if !pids[2] || !pids[3] {
		t.Fatalf("杀不掉的要留在表里、别的项目的一行必须原样保住：%v", pids)
	}
	if pids[1] {
		t.Fatal("已经杀掉的不该还在表里")
	}
}

func TestHoldersDedupesAndKeepsReason(t *testing.T) {
	home := t.TempDir()
	item := registry.NewItem(registry.Procs)
	item.Set("pid", 1)
	item.Set("root", "/tmp/df/a")
	item.Set("cmdline", "java -jar app.jar")
	item.Set("created", 1.0)
	item.Set("registered", 2.0)
	if err := registry.Procs.Save(home, []*registry.Item{item}, "2026-09-18T00:00:00Z"); err != nil {
		t.Fatalf("造表失败：%v", err)
	}
	deps := procs.Deps{
		Alive:   func(int) bool { return true },
		Command: func(int) string { return "java -jar app.jar" },
		RunCIM: func() (int, string) {
			return 0, `[{"ProcessId":1,"Name":"java.exe","CommandLine":"java -jar app.jar"},` +
				`{"ProcessId":9,"Name":"cmd.exe","CommandLine":"cd /tmp/df/a && run.bat"}]`
		},
	}
	holders := procs.Holders(home, "/tmp/df/a", deps, true)
	if len(holders) != 2 {
		t.Fatalf("应给出 2 个（登记 + 外围，且 pid=1 去重）：%v", holders)
	}
	for _, raw := range holders {
		item, _ := raw.(map[string]any)
		if item["pid"] == 9 {
			if item["tracked"] != false {
				t.Fatal("外围进程必须标 tracked=false")
			}
			if !strings.Contains(mustString(item["reason"]), "命令行里提到该目录") {
				t.Fatalf("外围进程的理由要写清：%v", item["reason"])
			}
		}
	}
}

func TestFirstTokenQuotedPath(t *testing.T) {
	got := procs.FirstToken(`"C:\Program Files\Java\jdk-21\bin\java.exe" -jar app.jar`)
	if got != `C:\Program Files\Java\jdk-21\bin\java.exe` {
		t.Fatalf("带引号的路径要整段取出：%q", got)
	}
	if procs.FirstToken("") != "" {
		t.Fatal("空命令行 → 空 token")
	}
}

func TestNormTrimsAndJoins(t *testing.T) {
	deps := procs.Deps{}
	if got := procs.Norm(deps, "/tmp/df/proj/"); got != "/tmp/df/proj" {
		t.Fatalf("结尾斜杠要归一：%q", got)
	}
	if got := procs.Norm(deps, ""); got != "" {
		t.Fatalf("空串保持空：%q", got)
	}
}
