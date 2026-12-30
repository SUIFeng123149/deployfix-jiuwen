package mcp_test

import (
	"strings"
	"testing"

	"deployfix/src/integrations/jiuwen/internal/mcp"
	"deployfix/src/internal/tools"
)

// 判据：**通知（notification）绝不许回响应**。
//
// 真机踩到（2026-11-29，openJiuwen 0.1.21 + MCP 1.30.0）：
// 客户端发 `notifications/initialized`（JSON-RPC 通知，**没有 id**），
// 我们回了一帧 `{"jsonrpc":"2.0","id":null,"error":{...}}` ——
// 对端 pydantic 的 JSONRPCMessage 当场 9 条校验错误，连接直接失败：
// "JSONRPCRequest.method Field required, input_value={'jsonrpc': '2.0', 'id': ...}"
//
// 规范说得很清楚：通知**没有 id，也不该有响应**。回一帧空 id 的错误，
// 比不回更坏 —— 它会让对端把整条连接判成损坏。
func TestNotificationGetsNoResponse(t *testing.T) {
	reg := tools.DefaultRegistry()
	handler := mcp.CallHandler{Registry: reg}

	for _, method := range []string{"notifications/initialized", "notifications/cancelled"} {
		line := []byte(`{"jsonrpc":"2.0","method":"` + method + `"}`)
		req, protoErr := mcp.ParseRequest(line)
		if protoErr != nil {
			t.Fatalf("%s 解析失败：%v", method, protoErr)
		}
		resp, ok := mcp.HandleWithCallMaybe(handler, req)
		if ok {
			t.Fatalf("%s 是通知，不该产生响应；实际回了 %+v", method, resp)
		}
	}
}

// 有 id 的未知方法**必须**回 -32601（通知与请求的分界就在这个 id 上）。
func TestUnknownMethodWithIDStillErrors(t *testing.T) {
	reg := tools.DefaultRegistry()
	handler := mcp.CallHandler{Registry: reg}
	line := []byte(`{"jsonrpc":"2.0","id":7,"method":"nope"}`)
	req, protoErr := mcp.ParseRequest(line)
	if protoErr != nil {
		t.Fatal(protoErr)
	}
	resp, ok := mcp.HandleWithCallMaybe(handler, req)
	if !ok {
		t.Fatal("有 id 的请求必须有响应")
	}
	if resp.Error == nil {
		t.Fatalf("未知方法要回错误：%+v", resp)
	}
	payload, err := resp.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(payload), "-32601") {
		t.Fatalf("错误码不对：%s", payload)
	}
}

// initialize / tools/list / tools/call 这些**有 id** 的照旧要响应。
func TestRequestsWithIDStillRespond(t *testing.T) {
	reg := tools.DefaultRegistry()
	handler := mcp.CallHandler{Registry: reg}
	for _, method := range []string{"initialize", "tools/list", "ping"} {
		line := []byte(`{"jsonrpc":"2.0","id":1,"method":"` + method + `"}`)
		req, protoErr := mcp.ParseRequest(line)
		if protoErr != nil {
			t.Fatal(protoErr)
		}
		if _, ok := mcp.HandleWithCallMaybe(handler, req); !ok {
			t.Fatalf("%s 有 id，必须回响应", method)
		}
	}
}
