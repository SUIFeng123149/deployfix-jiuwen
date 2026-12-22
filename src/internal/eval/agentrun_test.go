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

// 这一层原本是空的：`eval.System` 不注入 `RunAgent` 时每个场景都返回
// `ErrRunAgentNotWired` —— 评测跑了一遍，其实什么都没跑。本文件的判据是
// 「真的把生产装配 `agent.System` 跑起来了」，所以它必须走真 Agent 循环、
// 真工具注册表、真会话库，只在**模型**这一格换成假件。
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
	// `mark_stuck` 是控制类工具：它在 dispatch 里就地 escalate 并直接返回，
	// 不走 onToolCall，所以迭代数与工具轨迹都还是 0 / 空 —— 这不是缺陷，
	// 而是「模型一句话就喊停」的真实形状。判据只钉终态与理由。
	if report.Iterations != 0 {
		t.Fatalf("mark_stuck 就地收尾，迭代数应当是 0，实际 %d", report.Iterations)
	}
	if len(report.ToolCalls) != 0 {
		t.Fatalf("mark_stuck 没有经过工具执行面，轨迹应当为空：%v", report.ToolCalls)
	}
}

// 假件不齐时必须**响亮**报错，不许悄悄跑一个没有工具的会话（那会让评测
// 把「模型没工具可用」记成模型的问题）。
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
