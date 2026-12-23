package tools

import (
	"errors"
	"strings"
	"testing"
	"time"

	"deployfix/src/internal/models"
	"deployfix/src/internal/pyjson"
)

// 本文件钉 v0.56.161 的空闲看门狗在**工具层**的两件事：
//
//  ① `agent.command_idle_timeout_s` 的读取口径（默认 180s、0 = 关、与 `command_timeout_s` 同一个上限）；
//  ② 被砍之后模型看到的**是一段话**，不是"失败了"三个字 —— 它得知道卡在哪、怎么绕。
//
// 真子进程、真管道：`gatedRunner` 是生产原语，不经过它这条判据就没有意义。

func openGate(string) string { return "1" }

func TestCommandIdleTimeoutReadsTheConfig(t *testing.T) {
	cases := []struct {
		name   string
		config map[string]any
		want   time.Duration
	}{
		{"没配就是 180s", nil, 180 * time.Second},
		{"显式 0 表示关掉", map[string]any{"agent": map[string]any{"command_idle_timeout_s": 0}}, 0},
		{"负数也当关掉（配置写坏了不该变成「立刻砍」）", map[string]any{"agent": map[string]any{"command_idle_timeout_s": -5}}, 0},
		{"照配置来", map[string]any{"agent": map[string]any{"command_idle_timeout_s": 30}}, 30 * time.Second},
		{"上限与 command_timeout_s 同口径（7200s）", map[string]any{"agent": map[string]any{"command_idle_timeout_s": 99999}}, 7200 * time.Second},
	}
	for _, c := range cases {
		if got := commandIdleTimeout(c.config); got != c.want {
			t.Errorf("%s：得到 %v，期望 %v", c.name, got, c.want)
		}
	}
}

func TestAsIdleCutKeepsThePartialOutput(t *testing.T) {
	wrapped := &wrapErr{inner: IdleCutError{Seconds: 180, Output: "building..."}}
	cut, ok := asIdleCut(wrapped)
	if !ok {
		t.Fatalf("欠在包装里的 IdleCutError 没认出来（errors.As 就是为了取回 partial output）")
	}
	if cut.Seconds != 180 || !strings.Contains(cut.Output, "building") {
		t.Fatalf("取回的内容不对：%+v", cut)
	}
	if _, ok := asIdleCut(errors.New("别的错")); ok {
		t.Fatalf("不相干的错也被认成了空闲砍断")
	}
}

type wrapErr struct{ inner error }

func (w *wrapErr) Error() string { return "wrapped: " + w.inner.Error() }
func (w *wrapErr) Unwrap() error { return w.inner }

func TestExecCommandSaysHowLongAndHowToEscape(t *testing.T) {
	root := t.TempDir()
	config := map[string]any{"agent": map[string]any{"command_idle_timeout_s": 1}}
	deps := System(SystemOptions{GateEnv: openGate, Config: config})
	ctx := NewToolContext(models.NewProjectProfile(root), models.NewEnvFingerprint(), root)
	ctx.RequestApproval = func(ApprovalRequest) bool { return true }

	result := ExecCommand(deps, pyjson.NewObjectFrom(
		pyjson.F("argv", []any{"/bin/sh", "-c", "echo working; sleep 30"}),
		pyjson.F("justification", "判据：零输出看门狗")), ctx)
	if result.OK {
		t.Fatalf("零输出命令应当被砍，实际成功了：%s", result.Output)
	}
	for _, want := range []string{"没有任何输出", "background=true", "agent.command_idle_timeout_s", "终止前收到的输出", "working"} {
		if !strings.Contains(result.Output, want) {
			t.Errorf("模型看到的说明里缺「%s」：\n%s", want, result.Output)
		}
	}
}
