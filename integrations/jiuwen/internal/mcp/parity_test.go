package mcp_test

import (
	"bytes"
	"path/filepath"
	"testing"

	"deployfix/src/integrations/jiuwen/internal/mcp"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/tools"
)

// 判据 N2-b：**进程内 / MCP 两条路径输出逐字节一致**。
//
// 为什么这条判据是结构性的而不是靠人工对齐：两条路径都汇到同一个
// `ToolRegistry.Execute`。这里钉的是「MCP 那一层没有偷偷改结果」——
//
//	· `content[0].text` == `ToolResult.Output`（一字不差）
//	· `structuredContent` == `ToolResult.Data`（键序也一致，走 pyjson 保序）
//	· `isError` == !`ToolResult.OK`
func TestInProcessAndMCPPathsAreByteIdentical(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "app.conf"), "port=8080\n")
	reg := tools.DefaultRegistry()
	ctx := testCtx(t, root)

	cases := []struct {
		name string
		args *pyjson.Object
	}{
		{"read_file", pyjson.NewObjectFrom(pyjson.F("path", "app.conf"))},
		{"list_dir", pyjson.NewObjectFrom()},
	}

	for _, c := range cases {
		inProc := mcp.CallTool(reg, false, ctx, noGateDeps(), c.name, c.args)
		payload, err := pyjson.SerializeCompact(pyjson.NewObjectFrom(
			pyjson.F("jsonrpc", "2.0"),
			pyjson.F("id", 1),
			pyjson.F("method", "tools/call"),
			pyjson.F("params", pyjson.NewObjectFrom(
				pyjson.F("name", c.name),
				pyjson.F("arguments", c.args),
			)),
		))
		if err != nil {
			t.Fatal(err)
		}
		req, protoErr := mcp.ParseRequest([]byte(payload))
		if protoErr != nil {
			t.Fatalf("%s: parse error %+v", c.name, protoErr)
		}
		resp := mcp.HandleWithCall(mcp.CallHandler{Registry: reg, Context: ctx}, req)
		if resp.Error != nil {
			t.Fatalf("%s: protocol error %+v", c.name, resp.Error)
		}
		if got := textOf(t, resp); got != inProc.Output {
			t.Fatalf("%s: MCP text 与进程内 Output 不一致\n got %q\nwant %q", c.name, got, inProc.Output)
		}
		if isErr, _ := resp.Result.Get("isError"); isErr != !inProc.OK {
			t.Fatalf("%s: isError = %v, want %v", c.name, isErr, !inProc.OK)
		}
		gotData, _ := resp.Result.Get("structuredContent")
		gotJSON, err := pyjson.SerializeCompact(gotData)
		if err != nil {
			t.Fatal(err)
		}
		wantJSON, err := pyjson.SerializeCompact(inProc.Data)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal([]byte(gotJSON), []byte(wantJSON)) {
			t.Fatalf("%s: structuredContent 与 Data 不一致\n got %s\nwant %s", c.name, gotJSON, wantJSON)
		}
	}
}

func textOf(t *testing.T, resp mcp.Response) string {
	t.Helper()
	content, _ := resp.Result.Get("content")
	items := pyjson.AsList(content)
	if len(items) == 0 {
		t.Fatal("content 为空")
	}
	obj, ok := items[0].(*pyjson.Object)
	if !ok {
		t.Fatal("content[0] 不是对象")
	}
	text, _ := obj.Get("text")
	s, _ := text.(string)
	return s
}
