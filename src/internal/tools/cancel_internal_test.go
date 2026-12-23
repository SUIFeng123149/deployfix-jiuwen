package tools

import (
	"errors"
	"strings"
	"testing"
	"time"

	"deployfix/src/internal/models"
	"deployfix/src/internal/pyjson"
)

// 本文件钉 v0.56.163「停止按钮真杀」在**工具层**的两件事：

//  ① 三种死法（超时 / 零输出 / 人叫停）在文案上必须分得开 —— 混成一句，模型就会去改错的东西
//     （人叫停的却让它调 timeout_s，它会把好好的命令改坏）；
//  ② 被叫停时，砍前收到的输出要照样带回来。
//
// 真子进程、真管道：`gatedRunner` 是生产原语，绕开它这条判据就证明不了「命令真的不在了」。

func TestAsCancelCutKeepsThePartialOutput(t *testing.T) {
	wrapped := &wrapErr{inner: CancelCutError{Output: "working..."}}
	cut, ok := asCancelCut(wrapped)
	if !ok {
		t.Fatalf("欠在包装里的 CancelCutError 没认出来（errors.As 就是为了取回 partial output）")
	}
	if !strings.Contains(cut.Output, "working") {
		t.Fatalf("取回的内容不对：%+v", cut)
	}
	if _, ok := asCancelCut(errors.New("别的错")); ok {
		t.Fatalf("不相干的错也被认成了「被用户中止」")
	}
	// 两种砍断不许互认：认错就会给出错的处理建议（人叫停的却让模型去调 timeout_s）。
	if _, ok := asCancelCut(IdleCutError{Seconds: 180}); ok {
		t.Fatalf("空闲砍断被认成了用户中止")
	}
	if _, ok := asIdleCut(CancelCutError{}); ok {
		t.Fatalf("用户中止被认成了空闲砍断")
	}
}

func TestExecCommandSaysTheUserStoppedIt(t *testing.T) {
	root := t.TempDir()
	cancel := make(chan struct{})
	go func() {
		time.Sleep(400 * time.Millisecond)
		close(cancel)
	}()
	deps := System(SystemOptions{GateEnv: openGate, Cancel: cancel})
	ctx := NewToolContext(models.NewProjectProfile(root), models.NewEnvFingerprint(), root)
	ctx.RequestApproval = func(ApprovalRequest) bool { return true }

	start := time.Now()
	result := ExecCommand(deps, pyjson.NewObjectFrom(
		pyjson.F("argv", []any{"/bin/sh", "-c", "echo working; sleep 30"}),
		pyjson.F("justification", "判据：停止按钮要真能杀掉在跑的命令")), ctx)
	elapsed := time.Since(start)

	if result.OK {
		t.Fatalf("按了停止还能成功，说明命令根本没被砍：%s", result.Output)
	}
	if elapsed > 5*time.Second {
		t.Fatalf("按下停止后 %v 才返回 —— 停止按钮没有真的砍掉子进程", elapsed)
	}
	for _, want := range []string{"中止", "停止", "子进程树", "中止前收到的输出", "working"} {
		if !strings.Contains(result.Output, want) {
			t.Errorf("模型看到的说明里缺「%s」：\n%s", want, result.Output)
		}
	}
	// 人叫停 ≠ 用法不对：不许把「去调参数」那套建议塞给它。
	if strings.Contains(result.Output, "background=true") || strings.Contains(result.Output, "command_idle_timeout_s") {
		t.Errorf("用户中止不该建议去改参数（那是超时 / 空闲两种的说法）：\n%s", result.Output)
	}
}
