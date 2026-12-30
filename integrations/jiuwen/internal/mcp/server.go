package mcp

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"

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
	Confirm            func(tools.ApprovalRequest) bool
	Introspection      bool
	ProjectRoot        string
	ScriptReceiptRoot  string
	ScriptReceiptNonce string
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
	if handler.RuntimeEnv != nil &&
		handler.RuntimeEnv(MultiStepServerEnv) == "1" &&
		!MultiStepCallAllowed(name, handler.RuntimeEnv) {
		content := pyjson.NewObjectFrom(
			pyjson.F("type", "text"),
			pyjson.F("text", name+" is not authorized for this turn"),
		)
		return Response{JSONRPC: "2.0", ID: req.ID, Result: pyjson.NewObjectFrom(
			pyjson.F("content", []any{content}),
			pyjson.F("isError", true),
			pyjson.F("structuredContent", pyjson.NewObjectFrom(
				pyjson.F("tier", 0), pyjson.F("suspect_success", false),
				pyjson.F("log_index", 0),
			)),
		)}
	}
	// openJiuwen can issue several tools/call frames concurrently. The stdio
	// server keeps a shared base context, but approvals, cancellation, and
	// per-command state belong to one call. Without a copy, two exec_command
	// calls race while deciding approval and the batch can stop responding.
	handler.Context = isolatedCallContext(handler.Context)
	if handler.Context != nil && strings.TrimSpace(handler.ProjectRoot) != "" {
		root := strings.Trim(strings.TrimSpace(handler.ProjectRoot), `"`)
		handler.Context.Project.Root = root
		handler.Context.RootSet = tools.NewRootSet(root)
	}
	if handler.Confirm != nil && name == "verify_probe" {
		handler.Context = scriptVerificationProxy(handler.Context, name, args,
			handler.ProjectRoot, handler.ScriptReceiptRoot,
			handler.ScriptReceiptNonce)
	}
	result := tools.ToolResult{OK: false, Output: "工具没有返回结果"}
	if handler.Confirm != nil {
		toolCtx := handler.Context
		result = callTool(handler.Registry, handler.WriteGate, toolCtx,
			handler.Deps, handler.RuntimeEnv, name, args, handler.Confirm)
		handler.Context = toolCtx
		if name == "exec_command" {
			if evidence := executedScriptEvidence(handler.Context); evidence != nil {
				boundRoot := strings.TrimSpace(handler.ProjectRoot)
				if boundRoot != "" &&
					canonicalProjectRoot(handler.Context.Project.Root) ==
						canonicalProjectRoot(boundRoot) {
					if _, err := rememberExecutionReceipt(
						handler.Context.Project.Root, handler.ScriptReceiptRoot,
						handler.ScriptReceiptNonce, evidence); err != nil {
						detail := "unknown error"
						if !errors.Is(err, os.ErrNotExist) {
							detail = err.Error()
						}
						root := handler.Context.Project.Root
						storage := handler.ScriptReceiptRoot
						nonce := handler.ScriptReceiptNonce != ""
						var storageErr *scriptReceiptStorageError
						if errors.As(err, &storageErr) {
							root = storageErr.Root
							storage = storageErr.Storage
							nonce = storageErr.Nonce
						}
						result = tools.ToolResult{OK: false,
							Output: "无法保存部署脚本执行回执：" + detail +
								"（root=" + root + ", storage=" + storage +
								", nonce=" + strconv.FormatBool(nonce) + "）"}
					}
				}
			}
		}
	} else {
		result = CallToolWithEnv(handler.Registry, handler.WriteGate,
			handler.Context, handler.Deps, handler.RuntimeEnv, name, args)
	}
	content := pyjson.NewObjectFrom(pyjson.F("type", "text"), pyjson.F("text", result.Output))
	legacy := pyjson.NewObjectFrom(
		pyjson.F("ok", result.OK),
		pyjson.F("output", result.Output),
		pyjson.F("data", result.Data),
	)
	legacyText, err := pyjson.SerializeCompact(legacy)
	if err == nil {
		content = pyjson.NewObjectFrom(
			pyjson.F("type", "text"),
			pyjson.F("text", string(legacyText)),
		)
	}
	obj := pyjson.NewObjectFrom(
		pyjson.F("content", []any{content}),
		pyjson.F("isError", !result.OK),
	)
	if result.Data != nil {
		obj.Set("structuredContent", result.Data)
		obj.Set("structuredResult", result.Data)
	} else {
		obj.Set("structuredResult", legacy)
	}
	return Response{JSONRPC: "2.0", ID: req.ID, Result: obj}
}

func isolatedCallContext(base *tools.ToolContext) *tools.ToolContext {
	if base == nil {
		return nil
	}
	copied := *base
	copied.Config = cloneMap(base.Config)
	copied.ApprovedT1 = cloneBoolMap(base.ApprovedT1)
	copied.ApprovedFamilies = cloneBoolMap(base.ApprovedFamilies)
	copied.BgPids = append([]int(nil), base.BgPids...)
	copied.RootSet = base.RootSet.Clone()
	if base.ScriptEvidence != nil {
		evidence := *base.ScriptEvidence
		copied.ScriptEvidence = &evidence
	}
	if base.Snapshot != nil {
		copied.Snapshot = &isolatedSnapshot{inner: base.Snapshot}
	}
	return &copied
}

// scriptVerificationProxy carries a one-call deployment receipt to the
// dedicated verifier process. The receipt is selected only by the private
// workflow nonce; its project, path, freshness, and actual exit data are
// validated before VerifyProbe can claim success.
func scriptVerificationProxy(base *tools.ToolContext, name string,
	args *pyjson.Object, root, storage, workflowNonce string) *tools.ToolContext {
	if base == nil || base.Project.DeployMethod != "script" || name != "verify_probe" {
		return base
	}
	evidence := readScriptReceipt(root, storage, workflowNonce)
	if evidence == nil {
		return base
	}
	copied := *base
	copied.ScriptEvidence = evidence
	return &copied
}

// ParseProbeURL parses an explicit local HTTP verification target.
func ParseProbeURL(raw string) (int, string, bool) {
	text := strings.TrimSpace(raw)
	if index := strings.Index(text, "://"); index >= 0 {
		text = text[index+3:]
	}
	path := "/"
	if index := strings.IndexAny(text, "/?#"); index >= 0 {
		path = text[index:]
		text = text[:index]
	}
	if index := strings.LastIndex(text, ":"); index >= 0 {
		text = text[index+1:]
	}
	port, err := strconv.Atoi(text)
	if err != nil || port < 1 || port > 65535 {
		return 0, "", false
	}
	if index := strings.IndexAny(path, "?#"); index >= 0 {
		path = path[:index]
	}
	if path == "" {
		path = "/"
	}
	return port, path, true
}

func cloneMap(source map[string]any) map[string]any {
	if source == nil {
		return nil
	}
	target := make(map[string]any, len(source))
	for key, value := range source {
		target[key] = value
	}
	return target
}

func cloneBoolMap(source map[string]bool) map[string]bool {
	if source == nil {
		return nil
	}
	target := make(map[string]bool, len(source))
	for key, value := range source {
		target[key] = value
	}
	return target
}

// The MCP server can have multiple tool calls waiting at the same time. Give
// each call its own rollback evidence instead of appending to the shared base.
type isolatedSnapshot struct {
	inner tools.Snapshot
	mu    sync.Mutex
	items []any
}

func (s *isolatedSnapshot) Entries() []any {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return append(append([]any(nil), s.innerEntries()...), s.items...)
}

func (s *isolatedSnapshot) innerEntries() []any {
	if s.inner == nil {
		return nil
	}
	return s.inner.Entries()
}

func (s *isolatedSnapshot) RecordExecPre(argv []string) any {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	item := append([]string(nil), argv...)
	s.items = append(s.items, item)
	return item
}

func (s *isolatedSnapshot) BackupFile(path string) (any, error) {
	if s.inner == nil {
		return nil, fmt.Errorf("快照管理器为空")
	}
	return s.inner.BackupFile(path)
}
