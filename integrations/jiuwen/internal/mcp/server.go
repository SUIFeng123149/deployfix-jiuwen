package mcp

import (
	"encoding/json"
	"fmt"

	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/tools"
)

// ProtocolVersion 是 MCP 协议版本（与 openJiuwen 侧客户端协商用）。
const ProtocolVersion = "2025-06-18"

// ServerName 是 serverInfo.name（出现在 initialize 响应里）。
const ServerName = "deployfix-mcp"

// Request 是一帧请求（MCP 只用 JSON-RPC 的 method/id/params 三件）。
type Request struct {
	JSONRPC string
	ID      any
	Method  string
	Params  *pyjson.Object
	// HasID 记录这一帧**有没有** id —— 这是「请求」与「通知」的唯一分界。
	//
	// JSON-RPC：没有 id 的就是**通知**，服务端不许回响应（回一帧空 id 的错误会让对端
	// 判成连接损坏，真机踩到过，见 notify_test.go 的说明）。
	// 不能用 `ID == nil` 判：显式写 `"id": null` 也是一个 id（虽然少见）。
	HasID bool
}

// Response 是一帧响应（result 与 error 二选一）。
type Response struct {
	JSONRPC string
	ID      any
	Result  *pyjson.Object
	Error   *pyjson.Object
}

// ParseRequest 解析一帧请求；非对象 / 缺 method ⇒ 协议错误（-32600）。
func ParseRequest(line []byte) (Request, *Response) {
	obj, err := pyjson.DecodeObject(line)
	if err != nil {
		return Request{}, errorResponse(nil, -32700, "解析失败："+err.Error())
	}
	req := Request{JSONRPC: "2.0"}
	if v, ok := obj.Get("jsonrpc"); ok {
		req.JSONRPC = fmt.Sprint(v)
	}
	if id, hasID := obj.Get("id"); hasID {
		req.ID = id
		req.HasID = true
	}
	method, ok := obj.Get("method")
	if !ok {
		return Request{}, errorResponse(req.ID, -32600, "缺少 method")
	}
	req.Method, _ = method.(string)
	if params, ok := obj.Get("params"); ok {
		if asObj, ok := params.(*pyjson.Object); ok {
			req.Params = asObj
		}
	}
	return req, nil
}

// Handle 处理一帧请求。**这是纯函数**（除了只读的注册表），便于单测与回放。
func Handle(reg *tools.ToolRegistry, req Request) Response {
	if experimental := experimentalToolsCapability(reg); experimental != nil &&
		req.Method == "tools/list" {
		return Response{JSONRPC: "2.0", ID: req.ID, Result: pyjson.NewObjectFrom(
			pyjson.F("tools", toolList(reg, experimental)),
			pyjson.F("_meta", pyjson.NewObjectFrom(
				pyjson.F("experimental", experimental),
			)),
		)}
	}
	switch req.Method {
	case "initialize":
		return Response{JSONRPC: "2.0", ID: req.ID, Result: pyjson.NewObjectFrom(
			pyjson.F("protocolVersion", ProtocolVersion),
			pyjson.F("serverInfo", pyjson.NewObjectFrom(
				pyjson.F("name", ServerName),
				pyjson.F("version", ServerVersion),
			)),
			pyjson.F("capabilities", pyjson.NewObjectFrom(
				pyjson.F("tools", pyjson.NewObjectFrom()),
			)),
		)}
	case "tools/list":
		return Response{JSONRPC: "2.0", ID: req.ID, Result: pyjson.NewObjectFrom(
			pyjson.F("tools", toolList(reg, nil)))}
	case "ping":
		return Response{JSONRPC: "2.0", ID: req.ID, Result: pyjson.NewObjectFrom()}
	default:
		return *errorResponse(req.ID, -32601, "未知方法："+req.Method)
	}
}

// toolList 按**注册顺序**导出全部工具；schema 直接用注册表里的那一段（不重写）。
// experimentalToolsCapability is an MCP 2025-06-18 compatibility extension
// requested by the Python SDK used by openJiuwen 0.1.21. It removes only UI
// metadata; tool names, schemas, and invocation are unchanged.
func experimentalToolsCapability(reg *tools.ToolRegistry) *pyjson.Object {
	payload, err := pyjson.SerializeCompact(pyjson.NewObjectFrom(
		pyjson.F("tools", toolList(reg, nil))))
	if err != nil {
		return nil
	}
	var envelope map[string]any
	if err := json.Unmarshal([]byte(payload), &envelope); err != nil {
		return nil
	}
	tools, present := envelope["tools"]
	if !present || tools == nil {
		return nil
	}
	return pyjson.NewObjectFrom(pyjson.F("tools", tools))
}

func toolList(reg *tools.ToolRegistry, _ *pyjson.Object) []any {
	names := reg.Names()
	out := make([]any, 0, len(names))
	for _, name := range names {
		spec, ok := reg.Get(name)
		if !ok {
			continue
		}
		out = append(out, pyjson.NewObjectFrom(
			pyjson.F("name", spec.Name),
			pyjson.F("description", spec.Description),
			pyjson.F("inputSchema", spec.Parameters),
		))
	}
	return out
}

// ToolNames 是注册表里的工具名清单（判据脚本与 Python 侧对账用）。
func ToolNames(reg *tools.ToolRegistry) []string { return reg.Names() }

// ServerVersion 由 main 注入（`--version` 与 initialize 共用）。
var ServerVersion = "0.0.0-dev"

// IsNotification 判断这一帧是不是**通知**（JSON-RPC：没有 id 就是通知）。
func (r Request) IsNotification() bool { return !r.HasID }

// HandleWithCallMaybe 是 HandleWithCall 的**带"有没有响应"**版本。
//
// 为什么要有这一层：通知必须**静默丢弃**。改前 serve 对每一帧都写一帧响应，
// 于是 `notifications/initialized` 换回 `{"id":null,"error":{...}}` ——
// 对端 pydantic 直接 9 条校验错误、连接判死（真机复现，2026-11-29）。
//
// 返回 ok=false 表示「这一帧不该有响应，什么都别写」。
func HandleWithCallMaybe(handler CallHandler, req Request) (Response, bool) {
	if req.IsNotification() {
		return Response{}, false
	}
	return HandleWithCall(handler, req), true
}

func errorResponse(id any, code int, message string) *Response {
	return &Response{JSONRPC: "2.0", ID: id, Error: pyjson.NewObjectFrom(
		pyjson.F("code", code), pyjson.F("message", message))}
}

// Encode 把响应折成一帧字节（紧凑序列化；键序由 pyjson 保序）。
func (r Response) Encode() ([]byte, error) {
	obj := pyjson.NewObjectFrom(pyjson.F("jsonrpc", "2.0"), pyjson.F("id", r.ID))
	if r.Error != nil {
		obj.Set("error", r.Error)
	} else {
		obj.Set("result", r.Result)
	}
	text, err := pyjson.SerializeCompact(obj)
	if err != nil {
		return nil, err
	}
	return []byte(text), nil
}

// CallHandler 是一次 `tools/call` 的执行上下文（判据脚本与 server 循环共用）。
//
// `Root` 是**项目根**（工具参数里的相对路径以它为准）；`WriteGate` 由开关决定，默认关。
type CallHandler struct {
	Registry   *tools.ToolRegistry
	Context    *tools.ToolContext
	WriteGate  bool
	Deps       tools.Deps
	RuntimeEnv func(string) string
	SandboxEnv func(string) string
	// Confirm executes a previously approved request. The MCP transport
	// cannot prompt a user on stdin, so a write gate alone never approves.
	Confirm       func(tools.ApprovalRequest) bool
	Introspection bool
}

// HandleWithCall 在 Handle 的基础上支持 `tools/call`。
//
// 单独一个函数而不是改 `Handle`：`Handle` 保持纯函数（无副作用、便于回放），
// 需要真的执行工具时才走这一条。
func HandleWithCall(handler CallHandler, req Request) Response {
	if req.Method != "tools/call" {
		return Handle(handler.Registry, req)
	}
	var name string
	var args *pyjson.Object
	if req.Params != nil {
		if v, ok := req.Params.Get("name"); ok {
			name, _ = v.(string)
		}
		if v, ok := req.Params.Get("arguments"); ok {
			args, _ = v.(*pyjson.Object)
		}
	}
	if name == "" {
		return *errorResponse(req.ID, -32602, "tools/call 缺少 name")
	}
	var result tools.ToolResult
	if handler.Confirm != nil {
		result = callTool(handler.Registry, handler.WriteGate, handler.Context,
			handler.Deps, handler.RuntimeEnv, name, args, handler.Confirm)
	} else {
		result = CallToolWithEnv(handler.Registry, handler.WriteGate,
			handler.Context, handler.Deps, handler.RuntimeEnv, name, args)
	}
	content := pyjson.NewObjectFrom(pyjson.F("type", "text"), pyjson.F("text", result.Output))
	obj := pyjson.NewObjectFrom(
		pyjson.F("content", []any{content}),
		pyjson.F("isError", !result.OK),
	)
	if result.Data != nil {
		obj.Set("structuredContent", result.Data)
	}
	return Response{JSONRPC: "2.0", ID: req.ID, Result: obj}
}
