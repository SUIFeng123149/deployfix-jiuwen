package main

import (
	"strings"
	"testing"

	"deployfix/src/internal/agent"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/tools"
)

func TestCompareToolsRejectsSchemaDrift(t *testing.T) {
	registry := tools.DefaultRegistry()
	names := registry.Names()
	got := exposedTools(registry, names)
	got[0].schema = `{"type":"object","properties":{"drift":{"type":"string"}}}`

	err := compareTools("fixture", got, names, registry)
	if err == nil || !strings.Contains(err.Error(), "schema mismatch") {
		t.Fatalf("schema drift must fail, got %v", err)
	}
}

func TestCompareToolsRejectsDescriptionDrift(t *testing.T) {
	registry := tools.DefaultRegistry()
	names := registry.Names()
	got := exposedTools(registry, names)
	got[0].description = "stale description"

	err := compareTools("fixture", got, names, registry)
	if err == nil || !strings.Contains(err.Error(), "description mismatch") {
		t.Fatalf("description drift must fail, got %v", err)
	}
}

func TestCompareNamesRejectsOrderDrift(t *testing.T) {
	registry := tools.DefaultRegistry()
	names := registry.Names()
	got := append([]string(nil), names...)
	got[0], got[1] = got[1], got[0]

	err := compareNames("fixture", got, names)
	if err == nil || !strings.Contains(err.Error(), "name[0]") {
		t.Fatalf("order drift must fail, got %v", err)
	}
}

func TestCheckRejectsControlNamesOnEverySurface(t *testing.T) {
	registry := tools.DefaultRegistry()
	names := registry.Names()
	if err := rejectControls("--list-names", append(append([]string(nil), names...), agent.ControlToolNames[0])); err == nil {
		t.Fatal("--list-names control leak must fail")
	}
	toolsWithControl := append(exposedTools(registry, names), listedTool{name: agent.ControlToolNames[1]})
	if err := rejectControls("--dump-schemas", toolNames(toolsWithControl)); err == nil {
		t.Fatal("--dump-schemas control leak must fail")
	}
	toolsWithControl = append(exposedTools(registry, names), listedTool{name: agent.ControlToolNames[2]})
	if err := rejectControls("tools/list", toolNames(toolsWithControl)); err == nil {
		t.Fatal("tools/list control leak must fail")
	}
}

func TestControlNamesAreAbsentFromBusinessSurface(t *testing.T) {
	names := tools.DefaultRegistry().Names()
	for _, control := range agent.ControlToolNames {
		if contains(names, control) {
			t.Fatalf("control tool %s exposed in business surface", control)
		}
	}
}

func exposedTools(registry *tools.ToolRegistry, names []string) []listedTool {
	out := make([]listedTool, 0, len(names))
	for _, name := range names {
		spec, _ := registry.Get(name)
		schema, _ := pyjson.SerializeCompact(spec.Parameters)
		out = append(out, listedTool{
			name:        spec.Name,
			description: spec.Description,
			schema:      schema,
		})
	}
	return out
}
