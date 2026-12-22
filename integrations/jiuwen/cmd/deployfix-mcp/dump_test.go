package main

import (
	"bytes"
	"testing"

	"deployfix/src/integrations/jiuwen/internal/mcp"
	"deployfix/src/internal/tools"
)

func TestDumpUsesRegistryBusinessSurface(t *testing.T) {
	reg := tools.DefaultRegistry()
	var out bytes.Buffer
	if err := dump(reg, &out); err != nil {
		t.Fatalf("dump failed: %v", err)
	}
	if got, want := bytes.Count(out.Bytes(), []byte("\n")), len(mcp.ToolNames(reg)); got != want {
		t.Fatalf("dump lines = %d, want %d registry business tools", got, want)
	}
}
