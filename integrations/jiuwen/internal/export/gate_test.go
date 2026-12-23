package export_test

import (
	"testing"

	"deployfix.integrations.jiuwen/internal/export"
)

func TestGatesDefaults(t *testing.T) {
	g := export.GatesFrom(func(string) string { return "" })
	if !g.Agents || g.MCP || g.Sandbox || g.Memory {
		t.Fatalf("多 Agent 默认启用，其余功能默认关闭: %+v", g)
	}
	if g := export.GatesFrom(nil); !g.Agents || g.MCP || g.Sandbox || g.Memory {
		t.Fatalf("nil getenv 也应使用相同默认值: %+v", g)
	}
}

func TestGatesOnlyAcceptExplicitTruthy(t *testing.T) {
	cases := map[string]bool{
		"1": true, "true": true, "TRUE": true, "yes": true, "Yes": true,
		"0": false, "false": false, "off": false, "": false, "2": false, "y": false, "true ": false,
	}
	for raw, want := range cases {
		env := map[string]string{"DEPLOYFIX_JIUWEN_MCP": raw}
		got := export.GatesFrom(func(k string) string { return env[k] }).MCP
		if got != want {
			t.Fatalf("%q => %v, want %v", raw, got, want)
		}
	}
}

func TestEachSwitchIsIndependent(t *testing.T) {
	env := map[string]string{"DEPLOYFIX_JIUWEN_SANDBOX": "1"}
	g := export.GatesFrom(func(k string) string { return env[k] })
	if !g.Sandbox || g.MCP || !g.Agents || g.Memory {
		t.Fatalf("开关互相串了: %+v", g)
	}
}

func TestAgentsCanBeExplicitlyDisabled(t *testing.T) {
	for _, raw := range []string{"0", "false", "FALSE", "no", "off"} {
		env := map[string]string{"DEPLOYFIX_JIUWEN_AGENTS": raw}
		if export.GatesFrom(func(k string) string { return env[k] }).Agents {
			t.Fatalf("%q should disable agents", raw)
		}
	}
}
