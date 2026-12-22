package tools

// v0.56.167（候选 ①）：命令结束了却拿不到退出码时，账本记 ExitCodeUnknown（-1），不写 NULL。
//
// 判据只钉一件事：四条错误路径落库的值必须是 -1 —— NULL 会被 deployed/lifecycle.go 读成
// 「还在跑」，点一下「启动」就把已经死掉的命令再拉一遍。

import (
	"os/exec"
	"strings"
	"testing"
)

// finishCodeOf 用假 Runner 跑一条命令，返回落库的退出码标记（没回填过就是 ok=false）。
func finishCodeOf(t *testing.T, runErr error) (int, bool, string, ToolResult) {
	t.Helper()
	store := newAuditFakeStore()
	deps := System(SystemOptions{GateEnv: openGate})
	deps.Runner = func(argv []string, cwd string, env map[string]string, timeoutSeconds int, onLine func(string)) (*RunResult, error) {
		return nil, runErr
	}
	result := ExecCommand(deps, auditArgs(), auditCtx(t, store))
	code, ok := store.finished[1]
	return code, ok, store.reasons[1], result
}

func TestErrorPathsRecordAnUnknownExitCode(t *testing.T) {
	cases := []struct {
		name   string
		err    error
		want   string
		reason string
	}{
		{"超时", ErrRunTimeout, "命令超时", EndReasonTimeout},
		{"空闲切断", IdleCutError{Seconds: 180, Output: "partial"}, "没有任何输出", EndReasonIdle},
		{"用户中止", CancelCutError{Output: "partial"}, "命令被用户中止", EndReasonCancelled},
		{"起不来", &exec.Error{Name: "nope", Err: exec.ErrNotFound}, "命令无法启动", EndReasonStartFailed},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			code, ok, reason, result := finishCodeOf(t, c.err)
			if !ok {
				t.Fatalf("%s：结束那一刻应当回填退出码，实际一个都没回填（写 NULL 会被读成还在跑）", c.name)
			}
			if code != ExitCodeUnknown {
				t.Fatalf("%s：没有退出状态的命令应当记 %d，实际 %d", c.name, ExitCodeUnknown, code)
			}
			// v0.56.171：光记 -1 还不够 —— `-1` 也是「被信号杀死」的值，四条路各自为什么
			// 拿不到退出码只有 `end_reason` 说得清（`OpenCommands` 靠它区分「还在跑」）。
			if reason != c.reason {
				t.Fatalf("%s：结束原因应当记 %q，实际 %q", c.name, c.reason, reason)
			}
			if result.OK {
				t.Fatalf("%s：这类结局不该报成功", c.name)
			}
			if !strings.Contains(result.Output, c.want) {
				t.Fatalf("%s：输出里应当有「%s」，实际：%q", c.name, c.want, result.Output)
			}
		})
	}
}

func TestSuccessStillRecordsTheRealExitCode(t *testing.T) {
	store := newAuditFakeStore()
	deps := System(SystemOptions{GateEnv: openGate})
	deps.Runner = func(argv []string, cwd string, env map[string]string, timeoutSeconds int, onLine func(string)) (*RunResult, error) {
		return &RunResult{Code: 0, Output: "hi\n"}, nil
	}
	result := ExecCommand(deps, auditArgs(), auditCtx(t, store))
	if !result.OK {
		t.Fatalf("这条命令本身是成功的，不该报失败：%q", result.Output)
	}
	code, ok := store.finished[1]
	if !ok || code != 0 {
		t.Fatalf("成功路径要回填真退出码 0，实际 ok=%v code=%d", ok, code)
	}
}
