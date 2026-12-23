package sandbox_test

import (
	"os"
	"strings"
	"testing"
	"time"

	"deployfix/src/internal/compose"
	"deployfix/src/internal/envfingerprint"
	"deployfix/src/internal/intake"
	"deployfix/src/internal/reuse"
	"deployfix/src/internal/sandbox"
)

// 生产装配守卫（金标冻不住装配：金标里的注入点永远是注入的，见 docs §10.4 第 33/43 条）。
func TestProductionDepsHasEveryInjectionPoint(t *testing.T) {
	deps := sandbox.SnapshotSystem(sandbox.SystemOptions{
		GateEnv: func(string) string { return "" },
	})
	points := []struct {
		name    string
		present bool
	}{
		{"FS", deps.FS != nil},
		{"Run", deps.Run != nil},
		{"Now", deps.Now != nil},
	}
	if len(points) != 3 {
		t.Fatalf("注入点清单是 3 项，实际 %d 项", len(points))
	}
	for _, point := range points {
		if !point.present {
			t.Errorf("生产装配漏了注入点 %s（缺 FS 会静默不备份、缺 Run 会静默没 git 事实）", point.name)
		}
	}
	// 分析面那一个注入点也要接上（否则"按平台切词"会退化成写死 POSIX）。
	analyzer := sandbox.AnalyzerSystem()
	analyzer.Require()
	if analyzer.Platform == nil {
		t.Error("AnalyzerSystem 没接 Platform（Windows 上会把 C:\\a\\b 的反斜杠吃掉）")
	}
	if analyzer.Platform() == "" {
		t.Error("AnalyzerSystem 的 Platform 给了空串（切词会走错分支）")
	}
}

// TestRequirePanicsNamingEveryMissingPoint 逐项 drop → panic 并**点名那一项**。
func TestRequirePanicsNamingEveryMissingPoint(t *testing.T) {
	base := sandbox.SnapshotDeps{
		FS:  noopFS{},
		Run: func([]string, int) (*sandbox.RunResult, error) { return nil, nil },
		Now: func() string { return "" },
	}
	base.Require() // 底座自身必须能过

	drops := []struct {
		name string
		drop func(*sandbox.SnapshotDeps)
	}{
		{"FS", func(d *sandbox.SnapshotDeps) { d.FS = nil }},
		{"Run", func(d *sandbox.SnapshotDeps) { d.Run = nil }},
		{"Now", func(d *sandbox.SnapshotDeps) { d.Now = nil }},
	}
	for _, item := range drops {
		deps := base
		item.drop(&deps)
		func() {
			defer func() {
				recovered := recover()
				if recovered == nil {
					t.Errorf("缺 %s 时 Require() 没有 panic", item.name)
					return
				}
				text, _ := recovered.(string)
				if !strings.Contains(text, item.name) {
					t.Errorf("缺 %s 时 panic 的信息没有点名它：%v", item.name, recovered)
				}
			}()
			deps.Require()
		}()
	}
}

// TestGateClosedNeverStartsProcess 闸门关着时：一个子进程都不起，且快照**照常写**。
//
// 写盘是这一层的功能本身（不是危险原语），所以闸门只挡 `git` 子进程 —— 这一条同时证明
// "闸门没有顺手把备份也挡掉"（那会让回滚变成空操作，是最坏的一种"安全加固"）。
func TestGateClosedNeverStartsProcess(t *testing.T) {
	sandbox.ResetExternalCalls()
	deps := sandbox.SnapshotSystem(sandbox.SystemOptions{
		GateEnv: func(string) string { return "" },
	})
	root := t.TempDir()
	manager, err := sandbox.NewSnapshotManager(deps, root, root)
	if err != nil {
		t.Fatalf("建 SnapshotManager 失败：%v", err)
	}
	entry := manager.RecordExecPre([]string{"npm", "install"})
	if entry == nil {
		t.Fatal("闸门关着时 RecordExecPre 该照常给出快照条目")
	}
	if entry.Payload == nil {
		t.Fatal("快照条目的 payload 不该为空")
	}
	if _, present := entry.Payload.Get("git_head"); present {
		t.Error("闸门关着时不该有 git_head（未探测 → 如实为空）")
	}
	if calls := sandbox.ExternalCalls(); calls != 0 {
		t.Errorf("闸门关着时生产原语起了 %d 次子进程（该恒为 0）", calls)
	}
	if !sandbox.GateClosed(func(string) string { return "" }) {
		t.Error("GateClosed 该如实回答「关着」")
	}
	if sandbox.GateClosed(func(string) string { return "on" }) {
		t.Error("闸门开着（on）时 GateClosed 该回 false")
	}
	// 落痕：真的写下了 snapshots.jsonl（写盘不被闸门挡）。
	statePath := manager.StateFile
	if _, statErr := os.Stat(statePath); statErr != nil {
		t.Errorf("快照状态文件该被写出来：%v", statErr)
	}
}

// TestGateOpenUsesInjectedPrimitives 闸门开着时走**真原语**（这里换成看得见的假件）。
func TestGateOpenUsesInjectedPrimitives(t *testing.T) {
	seen := 0
	deps := sandbox.SnapshotDeps{
		FS: noopFS{},
		Run: func(argv []string, timeoutSeconds int) (*sandbox.RunResult, error) {
			seen++
			if timeoutSeconds != 15 {
				t.Errorf("两条 git 命令的 timeout 该是 15，实际 %d", timeoutSeconds)
			}
			return &sandbox.RunResult{Code: 0, Stdout: "abc\n"}, nil
		},
		Now: func() string { return "2026-01-02T03:04:05+00:00" },
	}
	deps.Require()
	manager, err := sandbox.NewSnapshotManager(deps, "/sess", "/proj")
	if err != nil {
		t.Fatalf("建 SnapshotManager 失败：%v", err)
	}
	entry := manager.RecordExecPre([]string{"make"})
	if seen != 2 {
		t.Errorf("该跑两条 git 命令，实际 %d 条", seen)
	}
	head, _ := entry.Payload.Get("git_head")
	if head != "abc" {
		t.Errorf("git_head 该是 strip 后的 abc，实际 %v", head)
	}
}

// TestSystemFSWritesAndRollsBack 真文件系统那一半（写/读/回滚三步都真跑，**只用临时目录**）。
func TestSystemFSWritesAndRollsBack(t *testing.T) {
	deps := sandbox.SnapshotSystem(sandbox.SystemOptions{
		GateEnv: func(string) string { return "" },
		Now:     func() string { return "2026-01-02T03:04:05+00:00" },
	})
	root := t.TempDir()
	target := root + string(os.PathSeparator) + "app.txt"
	if err := os.WriteFile(target, []byte("v1"), 0o644); err != nil {
		t.Fatalf("准备样本失败：%v", err)
	}
	manager, err := sandbox.NewSnapshotManager(deps, root, root)
	if err != nil {
		t.Fatalf("建 SnapshotManager 失败：%v", err)
	}
	if _, err := manager.BackupFile(target); err != nil {
		t.Fatalf("备份失败：%v", err)
	}
	if err := os.WriteFile(target, []byte("v2"), 0o644); err != nil {
		t.Fatalf("改样本失败：%v", err)
	}
	restored, err := manager.RollbackFiles()
	if err != nil {
		t.Fatalf("回滚失败：%v", err)
	}
	if len(restored) != 1 {
		t.Fatalf("该恢复一个文件，实际 %v", restored)
	}
	data, err := os.ReadFile(target)
	if err != nil || string(data) != "v1" {
		t.Errorf("回滚后内容该是 v1，实际 %q（%v）", string(data), err)
	}
}

// TestFormatISOUTC 复刻 `datetime.now(timezone.utc).isoformat()` 的两档（微秒为 0 时无小数）。
func TestFormatISOUTC(t *testing.T) {
	withMicros := time.Date(2026, 1, 2, 3, 4, 5, 123456000, time.UTC)
	if got := sandbox.FormatISOUTC(withMicros); got != "2026-01-02T03:04:05.123456+00:00" {
		t.Errorf("带微秒的 isoformat 不对：%s", got)
	}
	withoutMicros := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	if got := sandbox.FormatISOUTC(withoutMicros); got != "2026-01-02T03:04:05+00:00" {
		t.Errorf("不带微秒的 isoformat 不对：%s", got)
	}
}

// TestGateConstantIsShared 同一道闸门现在挂**五处**：常量名必须逐字节相等（§10.4 第 119 条）。
func TestGateConstantIsShared(t *testing.T) {
	names := map[string]string{
		"intake":         intake.EnvAllowSubprocess,
		"compose":        compose.EnvAllowSubprocess,
		"reuse":          reuse.EnvAllowSubprocess,
		"envfingerprint": envfingerprint.EnvAllowSubprocess,
		"sandbox":        sandbox.EnvAllowSubprocess,
	}
	want := sandbox.EnvAllowSubprocess
	for name, got := range names {
		if got != want {
			t.Errorf("%s 的子进程闸门名（%s）与 sandbox（%s）不一致", name, got, want)
		}
	}
	if len(names) != 5 {
		t.Errorf("闸门常量清单是 5 处，实际 %d 处（新增一层时这条守卫要一起改）", len(names))
	}
}

// noopFS 装配守卫用的空文件系统（不碰真盘）。
type noopFS struct{}

func (noopFS) Mkdir(string, bool, bool) error  { return nil }
func (noopFS) Exists(string) bool              { return false }
func (noopFS) IsFile(string) bool              { return false }
func (noopFS) ReadText(string) (string, error) { return "", nil }
func (noopFS) AppendText(string, string) error { return nil }
func (noopFS) Copy2(string, string) error      { return nil }
func (noopFS) Unlink(string) error             { return nil }
