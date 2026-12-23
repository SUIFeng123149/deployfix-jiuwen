package agent_test

import (
	"testing"

	"deployfix/src/internal/agent"
	"deployfix/src/internal/pyjson"
)

// 回归：真机会话 `s492ac7e53a` 的现场 —— `verify_probe` 连续失败到第 3 次
// （`fix_attempts_limit` 的 warn 档）时，`onToolCall` 曾经把一条 `role=user` 的
// 系统提醒插在 tool 结果**之前**，于是消息序列变成
//
//	assistant(tool_calls=[verify_probe]) → user（系统提醒）→ tool(verify_probe 结果)
//
// DeepSeek 服务端对这份序列回 `HTTP 400: An assistant message with 'tool_calls'
// must be followed by tool messages`，而重试分支只睡眠重发、消息数组一字不改 ⇒
// 同一个 400 连发 4 次，会话永久卡死。
//
// 判据：**每一次** chat 发出的消息序列都必须过 `agent.MessagesValid`。
func TestRunKeepsToolMessagesPairedWithToolCalls(t *testing.T) {
	c := pyjson.NewObjectFrom(
		pyjson.F("session_id", "s0123456789"),
		pyjson.F("project", pyjson.NewObjectFrom(
			pyjson.F("root", "/proj/app"),
			pyjson.F("deploy_method", "local"),
		)),
		pyjson.F("chat", []any{
			toolCallTurn("exec_command", pyjson.NewObjectFrom(
				pyjson.F("argv", []any{"npm", "install"}),
			)),
			toolCallTurn("verify_probe", nil),
			toolCallTurn("verify_probe", nil),
			toolCallTurn("verify_probe", nil),
			toolCallTurn("mark_stuck", pyjson.NewObjectFrom(pyjson.F("reason", "probe"))),
		}),
		pyjson.F("tools", []any{
			pyjson.NewObjectFrom(
				pyjson.F("ok", true),
				pyjson.F("output", "installed"),
				pyjson.F("data", pyjson.NewObjectFrom(pyjson.F("tier", 1))),
			),
			pyjson.NewObjectFrom(pyjson.F("ok", false), pyjson.F("output", "probe failed #1")),
			pyjson.NewObjectFrom(pyjson.F("ok", false), pyjson.F("output", "probe failed #2")),
			pyjson.NewObjectFrom(pyjson.F("ok", false), pyjson.F("output", "probe failed #3")),
		}),
		pyjson.F("stream_llm", false),
	)
	fake := newAgentFake(t, c)
	ctx := agentContext(t, c, fake)
	if _, err := agent.New(fake.deps(), ctx, agent.Options{}).Run("s0123456789"); err != nil {
		t.Fatalf("Run 出错：%v", err)
	}
	calls := fake.recorded()
	total := countChatCalls(calls)
	// 至少 4 轮才走得到 warn 档（T1 写入 1 次 + verify_probe 失败 3 次）。
	if total < 4 {
		t.Fatalf("chat 次数不够（%d）：用例没走到 warn 档，断言等于没验", total)
	}
	for i := 0; i < total; i++ {
		msgs := chatMessages(t, calls, i)
		if !agent.MessagesValid(msgs) {
			t.Fatalf("第 %d 次 chat 的消息序列不合法（assistant(tool_calls) 后未紧跟 tool）"+
				"—— 这正是真机 HTTP 400 的形状：\n%s", i, shapeText(msgs))
		}
	}
}

// 回归：一条 assistant 带**多个** tool_calls 时，中间任何一处插 `user` 提醒都
// 不能让后面的 tool 响应排到 user 之后（`onSubmitPlan` 就是这种形状）。
// 金标用例 `run_compress_abandoned` 覆盖了这条真实组合（submit_plan + exec_command），
// 这里再钉一条**只看形状**的窄断言，避免那处只能靠金标兜着。
func TestRunKeepsMultiToolTurnContiguous(t *testing.T) {
	c := pyjson.NewObjectFrom(
		pyjson.F("session_id", "sfedcba9876"),
		pyjson.F("project", pyjson.NewObjectFrom(
			pyjson.F("root", "/proj/app"),
			pyjson.F("deploy_method", "local"),
		)),
		pyjson.F("chat", []any{
			pyjson.NewObjectFrom(
				pyjson.F("content", ""),
				pyjson.F("tool_calls", []any{
					pyjson.NewObjectFrom(
						pyjson.F("name", "submit_plan"),
						pyjson.F("args", pyjson.NewObjectFrom(pyjson.F("steps", []any{"修复"}))),
					),
					pyjson.NewObjectFrom(
						pyjson.F("name", "exec_command"),
						pyjson.F("args", pyjson.NewObjectFrom(pyjson.F("argv", []any{"git", "status"}))),
					),
				}),
			),
			toolCallTurn("mark_stuck", pyjson.NewObjectFrom(pyjson.F("reason", "done"))),
		}),
		pyjson.F("tools", []any{
			pyjson.NewObjectFrom(pyjson.F("ok", true), pyjson.F("output", "clean")),
		}),
		pyjson.F("approvals", []any{true}),
		pyjson.F("stream_llm", false),
	)
	fake := newAgentFake(t, c)
	ctx := agentContext(t, c, fake)
	if _, err := agent.New(fake.deps(), ctx, agent.Options{}).Run("sfedcba9876"); err != nil {
		t.Fatalf("Run 出错：%v", err)
	}
	calls := fake.recorded()
	total := countChatCalls(calls)
	if total < 2 {
		t.Fatalf("chat 次数不够（%d）", total)
	}
	for i := 0; i < total; i++ {
		msgs := chatMessages(t, calls, i)
		if !agent.MessagesValid(msgs) {
			t.Fatalf("第 %d 次 chat 的消息序列不合法：\n%s", i, shapeText(msgs))
		}
	}
}

func toolCallTurn(name string, args *pyjson.Object) *pyjson.Object {
	call := pyjson.NewObjectFrom(pyjson.F("name", name))
	if args != nil {
		call.Set("args", args)
	}
	return pyjson.NewObjectFrom(
		pyjson.F("content", ""),
		pyjson.F("tool_calls", []any{call}),
	)
}

func shapeText(msgs []any) string {
	out := ""
	for i, raw := range msgs {
		item, ok := raw.(*pyjson.Object)
		if !ok {
			continue
		}
		role := ""
		if value, ok := item.Get("role"); ok {
			role, _ = value.(string)
		}
		mark := ""
		if _, has := item.Get("tool_calls"); has {
			mark = " tool_calls"
		}
		content := ""
		if value, ok := item.Get("content"); ok {
			content, _ = value.(string)
		}
		if len(content) > 30 {
			content = content[:30]
		}
		out += "  [" + itoaTest(i) + "] " + role + mark + " | " + content + "\n"
	}
	return out
}

func itoaTest(n int) string {
	if n == 0 {
		return "0"
	}
	digits := ""
	for n > 0 {
		digits = string(rune('0'+n%10)) + digits
		n /= 10
	}
	return digits
}
