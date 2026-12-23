package reuse_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"deployfix/src/internal/reuse"
)

// 生产装配的守卫 + **闸门哨兵**（金标冻不住装配）。
//
// 这一层会真起 git 子进程（`git -C <root> rev-parse …`），所以生产的 `Runner` 挂显式闸门
// （用户明令 + docs §10.4 第 55 条）：
//
//	DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS=1   真起 git 子进程
//
// 闸门挂在**生产原语**上（`System` 装配出来的 `Runner`），不是挂在业务分支上（§10.4 第 108 条）。

// TestProductionDepsHasEveryInjectionPoint 生产装配逐项非 nil（含"值类型装箱进 any 后 ≠ nil"的坑）。
func TestProductionDepsHasEveryInjectionPoint(t *testing.T) {
	deps := reuse.System(reuse.SystemOptions{})
	checks := []struct {
		name  string
		value any
		bad   bool
	}{
		{"FS", deps.FS, deps.FS == nil},
		{"Runner", deps.Runner, deps.Runner == nil},
		{"GateEnv", deps.GateEnv, deps.GateEnv == nil},
	}
	for _, check := range checks {
		if check.bad {
			t.Errorf("生产装配缺 %s（%T）", check.name, check.value)
		}
	}
}

// TestSystemRequiresEveryInjectionPoint 逐项 drop：缺哪个必须 panic 并且**点名**哪个。
func TestSystemRequiresEveryInjectionPoint(t *testing.T) {
	drops := []struct {
		name string
		drop func(deps *reuse.Deps)
	}{
		{"FS", func(d *reuse.Deps) { d.FS = nil }},
		{"Runner", func(d *reuse.Deps) { d.Runner = nil }},
		{"GateEnv", func(d *reuse.Deps) { d.GateEnv = nil }},
	}
	for _, item := range drops {
		t.Run(item.name, func(t *testing.T) {
			deps := reuse.System(reuse.SystemOptions{})
			item.drop(&deps)
			defer func() {
				recovered := recover()
				if recovered == nil {
					t.Fatalf("缺 %s 时 Require() 应当 panic（装配缺口不许静默降级）", item.name)
				}
				text, ok := recovered.(string)
				if !ok || !strings.Contains(text, item.name) {
					t.Fatalf("panic 文案必须点名 %s，实际：%v", item.name, recovered)
				}
			}()
			deps.Require()
		})
	}
}

// TestGateClosedNeverStartsGit 闸门关着时：**一个 git 子进程都不起**（落痕哨兵恒 0），
// 而且结论落在参考实现那条**既有**分支上（"不是 git 仓库（或 git 不可用）" → 复用结论为空）。
func TestGateClosedNeverStartsGit(t *testing.T) {
	deps := reuse.System(reuse.SystemOptions{GateEnv: func(string) string { return "" }})
	reuse.ResetExternalCalls()
	// 原语自己也不许被绕过。
	if _, _, err := deps.Runner([]string{"git", "--version"}, "", time.Second); !errors.Is(err, reuse.ErrSubprocessGateClosed) {
		t.Fatalf("闸门关着时生产 Runner 应当回 ErrSubprocessGateClosed，实际 %v", err)
	}
	if text := reuse.ErrSubprocessGateClosed.Error(); !strings.Contains(text, reuse.EnvAllowSubprocess) {
		t.Errorf("错误文案必须点名闸门（%s），实际：%s", reuse.EnvAllowSubprocess, text)
	}
	// 真文件系统上的一个临时目录：git_facts 只该看到"不是仓库"（一个进程都没起）。
	facts := deps.GitFacts(t.TempDir())
	if present, _ := facts.Get("present"); present != false {
		t.Errorf("闸门关着时 present 必须是 false，实际 %v", facts.Fields())
	}
	if problem, _ := facts.Get("problem"); problem != "不是 git 仓库（或 git 不可用）" {
		t.Errorf("闸门关着时应当落进参考实现那条既有文案，实际 %v", problem)
	}
	if calls := reuse.ExternalCalls(); calls != 0 {
		t.Errorf("闸门关着时起了 %d 次 git 子进程（落痕哨兵响了）", calls)
	}
	if !reuse.GateClosedProbe(func(string) string { return "" }) {
		t.Error("GateClosedProbe 应当如实回答「关着」")
	}
	if reuse.GateClosedProbe(func(name string) string {
		if name == reuse.EnvAllowSubprocess {
			return "1"
		}
		return ""
	}) {
		t.Error("GateClosedProbe 应当认得 `1` 这个开关")
	}
	if !strings.Contains(reuse.ErrReuseGateClosed.Error(), reuse.EnvAllowSubprocess) {
		t.Error("ErrReuseGateClosed 必须点名闸门（`PrepareProject` 那条路要靠它如实说「判定不了」）")
	}
}

// TestGateOpenUsesInjectedPrimitives 闸门**开着**时走注入的原语（假件，零真子进程）——
// 证明那道闸门不是"写死关着"，而且生产原语**真的会**去调它们。
func TestGateOpenUsesInjectedPrimitives(t *testing.T) {
	openGate := func(name string) string {
		if name == reuse.EnvAllowSubprocess {
			return "1"
		}
		return ""
	}
	ran := []string{}
	deps := reuse.System(reuse.SystemOptions{
		GateEnv: openGate,
		Runner: func(argv []string, cwd string, timeout time.Duration) (int, string, error) {
			ran = append(ran, strings.Join(argv, " "))
			return 0, "true\n", nil
		},
	})
	reuse.ResetExternalCalls()
	// 用**真文件系统上存在的**临时目录（`git_facts` 第一条问法就是 `is_dir`）。
	root := t.TempDir()
	facts := deps.GitFacts(root)
	if present, _ := facts.Get("present"); present != true {
		t.Errorf("闸门开着时（假 runner 说 true）present 应当是 true：%v", facts.Fields())
	}
	if len(ran) == 0 {
		t.Error("闸门开着时应当真的去调注入的 runner")
	}
	if calls := reuse.ExternalCalls(); calls != 0 {
		t.Errorf("走的是**注入的**原语，落痕哨兵不该涨（真原语才 +1），实际 %d", calls)
	}
}
