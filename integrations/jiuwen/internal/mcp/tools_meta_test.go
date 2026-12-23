package mcp_test

import (
	"testing"

	"deployfix/src/integrations/jiuwen/internal/mcp"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/tools"
)

func TestToolsListIncludesExperimentalMetadata(t *testing.T) {
	request, protocolErr := mcp.ParseRequest([]byte(
		`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`))
	if protocolErr != nil {
		t.Fatal(protocolErr.Error)
	}
	response := mcp.Handle(tools.DefaultRegistry(), request)
	if response.Result == nil {
		t.Fatal("tools/list returned no result")
	}
	metaValue, ok := response.Result.Get("_meta")
	if !ok {
		t.Fatal("tools/list must include MCP experimental metadata")
	}
	meta, ok := metaValue.(*pyjson.Object)
	if !ok {
		t.Fatal("_meta must be an object")
	}
	experimentalValue, ok := meta.Get("experimental")
	if !ok {
		t.Fatal("_meta.experimental is missing")
	}
	experimental, ok := experimentalValue.(*pyjson.Object)
	if !ok {
		t.Fatal("_meta.experimental.tools is missing")
	}
	list, ok := experimental.Get("tools")
	if !ok || len(pyjson.AsList(list)) != 14 {
		t.Fatal("experimental metadata must mirror the 14 tool schemas")
	}
}
