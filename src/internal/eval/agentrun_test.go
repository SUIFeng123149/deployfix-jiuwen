package eval_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/eval"
	"deployfix/src/internal/llm"
	"deployfix/src/internal/models"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/store"
	"deployfix/src/internal/tools"
)

func TestNewAgentRunnerDrivesTheRealAgentLoop(t *testing.T) {
	root := t.TempDir()
	sessionDir := filepath.Join(root, ".eval-session")
	if err := os.MkdirAll(sessionDir, 0o755); err != nil {
		t.Fatalf("建会话目录失败：%v", err)
	}
	db, err := store.Open(filepath.Join(sessionDir, eval.SessionDBName))
	if err != nil {
		t.Fatalf("开会话库失败：%v", err)
	}
	defer func() { _ = db.Close() }()

	chatCalls := 0
	chat := func(messages []any, schemas []any, stream bool, onDelta func(string)) (llm.Result, error) {
		chatCalls++
		text := ""
		return llm.Result{
			Content: &text,
			ToolCalls: []llm.ToolCall{{
				ID:              "call-1",
				Name:            "mark_stuck",
				Arguments:       "{}",
				ParsedArguments: pyjson.NewObjectFrom(pyjson.F("reason", "证据不足：日志被截断")),
			}},
		}, nil
	}

	profile := models.NewProjectProfile(root)
	// 闸门由环境变量决定（`eval` 与 `service` / `kb sync` 同类：产品入口不代它开）。
	// 这里给假件全开，好让判据走到真 Agent 循环；模型那一格已经是假件，不出网。
	runner := eval.NewAgentRunner(eval.AgentRunnerOptions{
		GateEnv: func(string) string { return "1" },
		Chat:    chat,
	})
	report, err := runner(eval.AgentInput{
		Gateway:  nil,
		Registry: tools.DefaultRegistry(),
		// ToolContext.Store 留空：这条判据走的是 mark_stuck（控制类工具，不落命令审计）。
		ToolContext: &tools.ToolContext{Project: profile, SessionDir: sessionDir, Config: map[string]any{}},
		Store:       db,
		Project:     profile,
		Env:         pyjson.NewObjectFrom(),
		Config:      map[string]any{},
		SessionDir:  sessionDir,
		Approver:    eval.EvalApproverFn,
	})
	if err != nil {
		t.Fatalf("跑会话失败：%v", err)
	}
	if chatCalls == 0 {
		t.Fatal("模型一次都没被调用 —— 装配没接上")
	}
	if !strings.HasPrefix(report.SessionID, "s") || len(report.SessionID) != 11 {
		t.Fatalf("会话 id 形状不对：%q", report.SessionID)
	}
	if report.FinalState != "ESCALATE" {
		t.Fatalf("终态应当是被 mark_stuck 抬到 ESCALATE，实际 %q", report.FinalState)
	}
	if !strings.Contains(report.Summary, "证据不足") {
		t.Fatalf("结论没带上模型给的理由：%q", report.Summary)
	}
	if report.Iterations != 0 {
		t.Fatalf("mark_stuck 就地收尾，迭代数应当是 0，实际 %d", report.Iterations)
	}
	if len(report.ToolCalls) != 0 {
		t.Fatalf("mark_stuck 没有经过工具执行面，轨迹应当为空：%v", report.ToolCalls)
	}
}

func TestAgentRunnerRefusesAnEmptyRegistry(t *testing.T) {
	runner := eval.NewAgentRunner(eval.AgentRunnerOptions{
		GateEnv: func(string) string { return "" },
		Chat: func([]any, []any, bool, func(string)) (llm.Result, error) {
			return llm.Result{}, nil
		},
	})
	_, err := runner(eval.AgentInput{
		ToolContext: &tools.ToolContext{},
		SessionDir:  t.TempDir(),
	})
	if err == nil || !strings.Contains(err.Error(), "Registry") {
		t.Fatalf("应当点名 Registry，实际：%v", err)
	}
}
