package mcp_test

import (
	"reflect"
	"strings"
	"testing"

	"deployfix/src/integrations/jiuwen/internal/mcp"
	"deployfix/src/internal/agent"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/tools"
)

// 判据 N2-a：MCP 只暴露注册表里的 14 个业务工具；Agent 控制工具永不导出或执行。
func TestMCPExposesOnlyRegistryBusinessToolsAndBlocksAgentControls(t *testing.T) {
	reg := tools.DefaultRegistry()
	businessNames := reg.Names()
	if len(businessNames) != 14 {
		t.Fatalf("业务工具 = %d, want 14（以 src/internal/tools 的注册表为准）：%v",
			len(businessNames), businessNames)
	}
	wantControls := []string{"submit_plan", "mark_done", "mark_stuck", "ask_user"}
	if !reflect.DeepEqual(agent.ControlToolNames, wantControls) {
		t.Fatalf("控制工具 = %v, want %v", agent.ControlToolNames, wantControls)
	}
	for _, name := range agent.ControlToolNames {
		if mcp.AllowedByDefault(name) {
			t.Fatalf("控制工具 %s 不得进入默认安全导出", name)
		}
	}

	req, errResp := mcp.ParseRequest([]byte("{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"tools/list\"}"))
	if errResp != nil {
		t.Fatalf("parse error: %+v", errResp)
	}
	resp := mcp.Handle(reg, req)
	if resp.Error != nil {
		t.Fatalf("unexpected error: %+v", resp.Error)
	}
	list, ok := resp.Result.Get("tools")
	if !ok {
		t.Fatal("missing tools")
	}
	items := pyjson.AsList(list)
	if len(items) != len(businessNames) {
		t.Fatalf("tools = %d, want %d 个业务工具（控制工具不得暴露）", len(items), len(businessNames))
	}
	for i, item := range items {
		obj, ok := item.(*pyjson.Object)
		if !ok {
			t.Fatalf("item %d 不是对象", i)
		}
		name, _ := obj.Get("name")
		if name != businessNames[i] {
			t.Fatalf("顺序漂移: got %v, want %s", name, businessNames[i])
		}
		for _, control := range agent.ControlToolNames {
			if name == control {
				t.Fatalf("控制工具 %s 不得出现在 tools/list", control)
			}
		}
		spec, _ := reg.Get(businessNames[i])
		schema, _ := obj.Get("inputSchema")
		gotSchema, err := pyjson.SerializeCompact(schema)
		if err != nil {
			t.Fatal(err)
		}
		wantSchema, err := pyjson.SerializeCompact(spec.Parameters)
		if err != nil {
			t.Fatal(err)
		}
		if gotSchema != wantSchema {
			t.Fatalf("%s schema 漂移:\n got %s\nwant %s", businessNames[i], gotSchema, wantSchema)
		}
	}

	ctx := testCtx(t, t.TempDir())
	for _, name := range agent.ControlToolNames {
		payload, err := pyjson.SerializeCompact(pyjson.NewObjectFrom(
			pyjson.F("jsonrpc", "2.0"),
			pyjson.F("id", 2),
			pyjson.F("method", "tools/call"),
			pyjson.F("params", pyjson.NewObjectFrom(
				pyjson.F("name", name),
				pyjson.F("arguments", pyjson.NewObjectFrom()),
			)),
		))
		if err != nil {
			t.Fatal(err)
		}
		req, protoErr := mcp.ParseRequest([]byte(payload))
		if protoErr != nil {
			t.Fatalf("%s parse error: %+v", name, protoErr)
		}
		resp := mcp.HandleWithCall(mcp.CallHandler{
			Registry:  reg,
			Context:   ctx,
			WriteGate: true,
		}, req)
		if resp.Error != nil {
			t.Fatalf("控制工具 %s 应是工具错误而不是协议错误: %+v", name, resp.Error)
		}
		if resp.Result == nil {
			t.Fatalf("控制工具 %s 缺少 result", name)
		}
		isError, _ := resp.Result.Get("isError")
		if isError != true {
			t.Fatalf("控制工具 %s 的 isError = %v, want true", name, isError)
		}
		output := textOf(t, resp)
		if !strings.Contains(output, "控制工具 "+name) || !strings.Contains(output, "状态机") {
			t.Fatalf("控制工具 %s 拒绝理由不清楚: %q", name, output)
		}
	}
}

func TestUnknownMethodIsProtocolError(t *testing.T) {
	req, _ := mcp.ParseRequest([]byte("{\"jsonrpc\":\"2.0\",\"id\":3,\"method\":\"nope\"}"))
	resp := mcp.Handle(tools.DefaultRegistry(), req)
	if resp.Error == nil {
		t.Fatal("unknown method must be a protocol error")
	}
	if code, _ := resp.Error.Get("code"); code != -32601 {
		t.Fatalf("code = %v, want -32601", code)
	}
}

func TestInitializeAdvertisesToolsCapability(t *testing.T) {
	req, _ := mcp.ParseRequest([]byte("{\"jsonrpc\":\"2.0\",\"id\":0,\"method\":\"initialize\"}"))
	resp := mcp.Handle(tools.DefaultRegistry(), req)
	version, _ := resp.Result.Get("protocolVersion")
	if version != mcp.ProtocolVersion {
		t.Fatalf("protocolVersion = %v", version)
	}
	info, _ := resp.Result.Get("serverInfo")
	obj, _ := info.(*pyjson.Object)
	name, _ := obj.Get("name")
	if name != mcp.ServerName {
		t.Fatalf("serverInfo.name = %v", name)
	}
}
