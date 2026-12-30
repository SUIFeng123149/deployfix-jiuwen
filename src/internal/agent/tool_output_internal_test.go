package agent

import (
	"testing"

	"deployfix/src/internal/pyjson"
)

// TestToolOutputCharsRejectsNonPositive pins "configured as 0 or negative
// means unset" after the old defaults test file was retired.
func TestToolOutputCharsRejectsNonPositive(t *testing.T) {
	cases := []struct {
		name    string
		value   any
		mission string
		want    int
	}{
		{"negative troubleshoot", -5, "troubleshoot", 12000},
		{"negative bringup", -5, "bringup", 4000},
		{"zero troubleshoot", 0, "troubleshoot", 12000},
		{"zero bringup", 0, "bringup", 4000},
		{"positive preserved", 777, "troubleshoot", 777},
	}
	for _, item := range cases {
		t.Run(item.name, func(t *testing.T) {
			ctx := &Context{
				SessionID: "s-guard",
				Mission:   item.mission,
				Config:    map[string]any{"agent": map[string]any{"tool_output_chars": item.value}},
				Events:    func(string, *pyjson.Object) {},
			}
			deps := System(SystemOptions{GateEnv: func(string) string { return "" }})
			instance := New(deps, ctx, Options{})
			if instance.toolOutputChars != item.want {
				t.Fatalf("tool_output_chars=%v (%s) -> %d, want %d",
					item.value, item.mission, instance.toolOutputChars, item.want)
			}
			if ctx.ToolOutputChars != item.want {
				t.Fatalf("ctx.ToolOutputChars=%d, want %d", ctx.ToolOutputChars, item.want)
			}
		})
	}
}
