package mcp_test

import (
	"strings"
	"testing"

	"deployfix/src/integrations/jiuwen/internal/mcp"
	"deployfix/src/internal/tools"
)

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
