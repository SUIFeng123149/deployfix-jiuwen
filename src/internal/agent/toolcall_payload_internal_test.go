package agent

import (
	"testing"

	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/tools"
)

// tool_call 事件的负载契约（v0.56.174）。
//
// 背景（`CURRENT.md` 下一轮候选 ②、D131 的后续）：远端会话详情页的工具卡片以前只能说
// 「没拿到退出码」，说不出是超时 / 空闲切断 / 用户中止 / 起不来 —— 因为事件里没有原因。
// 这里钉两件事：
//
//  1. 老四键（name / ok / output_tail / log_index）**顺序与内容逐字未变**
//     （`src/testdata/golden/agent` 冻着，全仓 90 条会话）；
//  2. `exit_code` / `end_reason` 只在工具**真的**报了的时候才出现 ——
//     缺一个都不许编（前端不许猜死因）。
func TestToolCallPayloadCarriesExitFacts(t *testing.T) {
	cases := []struct {
		id     string
		tool   string
		result tools.ToolResult
		want   string // 序列化后的整份负载（键序也是契约）
	}{
		{
			// 老形状：没有 Data、没有审批 —— 一个键都不许多。
			id: "plain", tool: "fs_read",
			result: tools.ToolResult{OK: true, Output: "hello"},
			want:   `{"name":"fs_read","ok":true,"output_tail":"hello","log_index":0}`,
		},
		{
			// v0.56.110 那一格：只在真的消耗了审批时出现。
			id: "approval_used", tool: "exec_command",
			result: tools.ToolResult{OK: true, Output: "ok", ApprovalUsed: true,
				Data: pyjson.NewObjectFrom(pyjson.F("log_index", 5))},
			want: `{"name":"exec_command","ok":true,"output_tail":"ok","log_index":5,"approval_used":true}`,
		},
		{
			// 真非零退出码：只带 exit_code，不编 end_reason。
			id: "non_zero_exit", tool: "exec_command",
			result: tools.ToolResult{OK: false, Output: "[exit=3] bad",
				Data: pyjson.NewObjectFrom(pyjson.F("exit_code", 3))},
			want: `{"name":"exec_command","ok":false,"output_tail":"[exit=3] bad","log_index":0,"exit_code":3}`,
		},
		{
			// 四条死因：-1 + 原因一起走，顺序固定。
			id: "timeout", tool: "exec_command",
			result: tools.ToolResult{OK: false, Output: "命令超时（600s）: sleep 99",
				Data: pyjson.NewObjectFrom(
					pyjson.F("exit_code", tools.ExitCodeUnknown),
					pyjson.F("end_reason", tools.EndReasonTimeout))},
			want: `{"name":"exec_command","ok":false,"output_tail":"命令超时（600s）: sleep 99","log_index":0,"exit_code":-1,"end_reason":"timeout"}`,
		},
		{
			// 只有原因、没有码（老库 / 上游只给一半）：给什么抄什么。
			id: "reason_only", tool: "exec_command",
			result: tools.ToolResult{OK: false, Output: "x",
				Data: pyjson.NewObjectFrom(pyjson.F("end_reason", tools.EndReasonIdle))},
			want: `{"name":"exec_command","ok":false,"output_tail":"x","log_index":0,"end_reason":"idle"}`,
		},
		{
			// 空原因是"没原因"，不是"原因是空串"。
			id: "empty_reason", tool: "exec_command",
			result: tools.ToolResult{OK: true, Output: "x",
				Data: pyjson.NewObjectFrom(pyjson.F("end_reason", ""))},
			want: `{"name":"exec_command","ok":true,"output_tail":"x","log_index":0}`,
		},
		{
			// 显式 nil 的 exit_code 也不许写进事件（JSON null 与"没有"是两回事）。
			id: "nil_exit_code", tool: "exec_command",
			result: tools.ToolResult{OK: false, Output: "x",
				Data: pyjson.NewObjectFrom(pyjson.F("exit_code", nil))},
			want: `{"name":"exec_command","ok":false,"output_tail":"x","log_index":0}`,
		},
	}
	for _, c := range cases {
		got, err := pyjson.SerializeCompact(toolCallEventPayload(c.tool, c.result))
		if err != nil {
			t.Fatalf("%s: 序列化失败：%v", c.id, err)
		}
		if got != c.want {
			t.Errorf("%s:\n got %s\nwant %s", c.id, got, c.want)
		}
	}
}
