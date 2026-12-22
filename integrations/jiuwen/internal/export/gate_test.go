package export_test

import (
	"testing"

	"deployfix/src/integrations/jiuwen/internal/export"
)

func TestGatesDefaultOff(t *testing.T) {
	g := export.GatesFrom(func(string) string { return "" })
	if g.MCP || g.Agents || g.Sandbox || g.Memory {
		t.Fatalf("默认必须全关: %+v", g)
	}
	if g := export.GatesFrom(nil); g.MCP || g.Agents || g.Sandbox || g.Memory {
		t.Fatalf("nil getenv 也必须全关: %+v", g)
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
	if !g.Sandbox || g.MCP || g.Agents || g.Memory {
		t.Fatalf("开关互相串了: %+v", g)
	}
}
