package ui

import (
	"encoding/json"
	"strings"
	"testing"

	"deployfix/src/internal/pyjson"
)

// v0.56.170（`DECISIONS` D122）：报告里「退出码」那一格，-1 要说人话。
//
// 判据只钉一件事：`tools.ExitCodeUnknown` 渲染成「未拿到退出码（…）」，其余值一字不动
// —— 尤其 NULL 仍必须是 `None`（`uireport` 金标 `session_report_command_missing_exit_code`
// 冻着那一格，改它就等于跟参考实现分叉）。
func TestExitCodeTextSpeaksHumanForTheUnknownCode(t *testing.T) {
	cases := []struct {
		name  string
		value any
		want  string
	}{
		{"int -1", int(-1), ExitCodeUnknownText},
		{"int64 -1", int64(-1), ExitCodeUnknownText},
		{"float64 -1", float64(-1), ExitCodeUnknownText},
		{"json.Number -1", json.Number("-1"), ExitCodeUnknownText},
		{"正常退出码 0", int64(0), "0"},
		{"非零退出码 2", int64(2), "2"},
		{"NULL 仍是 None", nil, "None"},
		{"json.Number 0 不打成 -1", json.Number("0"), "0"},
	}
	for _, c := range cases {
		if got := exitCodeText(c.value); got != c.want {
			t.Errorf("%s：exitCodeText(%v) = %q，应当 %q", c.name, c.value, got, c.want)
		}
	}
}

func reportRecordForExitCodeTest() *pyjson.Object {
	return pyjson.NewObjectFrom(
		pyjson.F("project_root", "/srv/demo"),
		pyjson.F("deploy_method", "local"),
		pyjson.F("state", "HARVEST"),
		pyjson.F("iteration", int64(1)),
		pyjson.F("summary", "跑完了"),
	)
}

func commandRowForExitCodeTest(argv []any, exitCode any, ts string) *pyjson.Object {
	return pyjson.NewObjectFrom(
		pyjson.F("argv", argv),
		pyjson.F("tier", int64(1)),
		pyjson.F("approval", "auto"),
		pyjson.F("exit_code", exitCode),
		pyjson.F("ts", ts),
	)
}

func TestSessionReportRendersTheUnknownExitCodeAsWords(t *testing.T) {
	commands := []*pyjson.Object{
		commandRowForExitCodeTest([]any{"sh", "-c", "sleep 30"}, int(-1), "2026-01-01T00:00:00+00:00"),
		commandRowForExitCodeTest([]any{"ls"}, int64(0), "2026-01-01T00:00:01+00:00"),
		commandRowForExitCodeTest([]any{"java", "-jar", "app.jar"}, nil, "2026-01-01T00:00:02+00:00"),
	}
	markdown, err := SessionReport(SessionReportInput{
		SessionID: "s-exit-170",
		Record:    reportRecordForExitCodeTest(),
		Commands:  commands,
	})
	if err != nil {
		t.Fatalf("报告生成失败：%v", err)
	}
	if !strings.Contains(markdown, "| "+ExitCodeUnknownText+" |") {
		t.Errorf("退出码 -1 那一格应当写成「%s」，实际报告：\n%s", ExitCodeUnknownText, markdown)
	}
	if strings.Contains(markdown, "| -1 |") {
		t.Errorf("报告里不该再有光秃秃的 -1：\n%s", markdown)
	}
	if !strings.Contains(markdown, "| 0 |") {
		t.Errorf("真退出码必须照旧原样（0 不许被改写成别的话）：\n%s", markdown)
	}
	if !strings.Contains(markdown, "| None |") {
		t.Errorf("NULL 仍要渲染成 None（参考实现的既有形状）：\n%s", markdown)
	}
}
