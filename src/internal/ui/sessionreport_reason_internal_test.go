package ui

import (
	"encoding/json"
	"strings"
	"testing"

	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/tools"
)

// v0.56.172（`CURRENT.md` 下一轮候选 ③）：四条「结束了但拿不到退出码」的路下一步完全不同，
// 报告那一格得按 `end_reason` 说清楚；没有原因时退回笼统那句（宁缺勿编）。
func TestExitCodeTextWithReasonSpeaksByCause(t *testing.T) {
	cases := []struct {
		name   string
		exit   any
		reason any
		want   string
	}{
		{"超时", int(-1), tools.EndReasonTimeout, "超时（未拿到退出码）"},
		{"空闲切断", int(-1), tools.EndReasonIdle, "无输出被终止（未拿到退出码）"},
		{"用户中止", int(-1), tools.EndReasonCancelled, "用户中止（未拿到退出码）"},
		{"起不来", int(-1), tools.EndReasonStartFailed, "没能启动"},
		{"没有原因（老库/信号杀死）", int(-1), nil, ExitCodeUnknownText},
		{"认不出的原因", int(-1), "whatever", ExitCodeUnknownText},
		{"正常退出码不受原因影响", int64(0), tools.EndReasonTimeout, "0"},
		{"NULL 仍打 None", nil, tools.EndReasonTimeout, "None"},
		{"json.Number -1 也认", json.Number("-1"), tools.EndReasonCancelled, "用户中止（未拿到退出码）"},
	}
	for _, c := range cases {
		if got := exitCodeTextWithReason(c.exit, c.reason); got != c.want {
			t.Errorf("%s：应当渲染成 %q，实际 %q", c.name, c.want, got)
		}
	}
}

func reasonCommandRow(exitCode any, reason any) *pyjson.Object {
	return pyjson.NewObjectFrom(
		pyjson.F("argv", []any{"sh", "-c", "sleep 30"}),
		pyjson.F("tier", int64(1)),
		pyjson.F("approval", "auto"),
		pyjson.F("exit_code", exitCode),
		pyjson.F("ts", "2026-10-28T12:00:00+00:00"),
		pyjson.F("end_reason", reason),
	)
}

func TestSessionReportSaysWhyThereIsNoExitCode(t *testing.T) {
	in := SessionReportInput{
		SessionID: "s1",
		Record:    reportRecordForExitCodeTest(),
		Commands: []*pyjson.Object{
			reasonCommandRow(int(-1), tools.EndReasonTimeout),
			reasonCommandRow(int(-1), nil),
		},
	}
	out, err := SessionReport(in)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "超时（未拿到退出码）") {
		t.Errorf("有 end_reason 的那条要按原因说清楚：%s", out)
	}
	if !strings.Contains(out, ExitCodeUnknownText) {
		t.Errorf("没有原因的那条仍要说笼统那句：%s", out)
	}
	if strings.Contains(out, "| -1 |") {
		t.Errorf("报告里不该再出现光秃秃的 -1：%s", out)
	}
}
