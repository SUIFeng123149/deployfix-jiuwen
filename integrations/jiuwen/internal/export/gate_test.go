package export_test

import (
	"testing"

	"deployfix/src/integrations/jiuwen/internal/export"
)

func TestGatesDefaultOnForAgentsAndMCP(t *testing.T) {
	g := export.GatesFrom(func(string) string { return "" })
	if !g.MCP || !g.Agents || g.Sandbox || g.Memory {
		t.Fatalf("Agents 与 MCP 默认应开，Sandbox/Memory 默认应关: %+v", g)
	}
	if g := export.GatesFrom(nil); !g.MCP || !g.Agents || g.Sandbox || g.Memory {
		t.Fatalf("nil getenv 时 MCP/Agents 仍为默认开，Sandbox/Memory 默认关: %+v", g)
	}
}

func TestMCPDefaultsOnAndExplicitDisableWins(t *testing.T) {
	if !export.GatesFrom(func(string) string { return "" }).MCP {
		t.Fatal("DEPLOYFIX_JIUWEN_MCP 未设置时应默认启用")
	}
	for _, raw := range []string{"0", "false", "FALSE", "no", "off", " off "} {
		if export.GatesFrom(func(string) string { return raw }).MCP {
			t.Fatalf("DEPLOYFIX_JIUWEN_MCP=%q 应关闭 MCP", raw)
		}
	}
	if !export.GatesFrom(func(string) string { return "1" }).MCP {
		t.Fatal("DEPLOYFIX_JIUWEN_MCP=1 应启用 MCP")
	}
}
func TestGatesOnlyAcceptExplicitTruthy(t *testing.T) {
	cases := map[string]bool{
		"1": true, "true": true, "TRUE": true, "yes": true, "Yes": true,
		"0": false, "false": false, "off": false, "": true, "2": true, "y": true, "true ": true,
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
	if !g.Sandbox || !g.MCP || !g.Agents || g.Memory {
		t.Fatalf("开关互相串了: %+v", g)
	}
}
