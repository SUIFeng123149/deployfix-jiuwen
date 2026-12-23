package protocol

import (
	"errors"
	"fmt"
	"strings"

	"deployfix/src/internal/pyjson"
)

// Frame 是协议帧（保序对象 —— 字段顺序是契约，与 Python dict 的插入序一致）。
type Frame = pyjson.Object

// Field 是帧里的一个键值对。
type Field = pyjson.Field

// F 是 Field 的简写。
func F(key string, value any) Field { return pyjson.F(key, value) }

// 裸控制字符：单行帧里出现即视为协议破坏（与 Python `_FORBIDDEN_RAW` 同一张表）。
// 注意 `\r`：Python 的 `json.dumps` 会把它转义成 `\\r`，所以这里检查的是**序列化之后**的文本。
var forbiddenRaw = []string{"\n", "\r", "\u2028", "\u2029", "\x00"}

// AssertSingleLine 校验序列化结果里没有裸控制字符（U+2028/U+2029 在 Python 侧是原样输出的，
// 所以这条检查真的会被触发；Go 的 encoding/json 会转义它们，因此必须自己实现序列化）。
func assertSingleLine(text string) error {
	for _, bad := range forbiddenRaw {
		if strings.Contains(text, bad) {
			return fmt.Errorf("帧内含裸控制字符 %q，会破坏 NDJSON 单行约定", bad)
		}
	}
	return nil
}

// Dumps 序列化一帧：**与 Python `protocol.dumps` 逐字节一致**（含 `", "` / `": "` 分隔符、
// 不转义非 ASCII、不转义 `<>&`、字段顺序保持），返回带末尾 `\n` 的文本。
//
// 非对象（例如数字）→ error（Python 侧同）；含裸控制字符 → error。
func Dumps(v any) (string, error) {
	switch v.(type) {
	case *Frame, map[string]any:
	default:
		return "", fmt.Errorf("帧必须是 JSON 对象，收到 %T", v)
	}
	text, err := pyjson.Serialize(v)
	if err != nil {
		return "", err
	}
	if err := assertSingleLine(text); err != nil {
		return "", err
	}
	return text + "\n", nil
}

// DumpsCompact 返回不带末尾换行的序列化文本（日志/自检用）。
func DumpsCompact(v any) (string, error) {
	text, err := Dumps(v)
	if err != nil {
		return "", err
	}
	return strings.TrimSuffix(text, "\n"), nil
}

// ── 构造（字段顺序与 Python 侧逐一对位） ──────────────────────────────────

// Ok 成功响应：`{"jsonrpc","id","result"}`。`result` 必须是对象（Python 用 `dict(result or {})`，
// 非对象会 TypeError —— 这里返回 error 而不是 panic）。
func Ok(id any, result any) (*Frame, error) {
	obj, err := asObjectOrEmpty(result)
	if err != nil {
		return nil, err
	}
	return pyjson.NewObjectFrom(
		F("jsonrpc", JSONRPC), F("id", id), F("result", obj)), nil
}

// Fail 错误响应：`{"jsonrpc","id","error":{code,message,data}}`，`data.kind` 由错误码派生；
// 显式传入 `kind` 覆盖时**保持首位**（Python dict.update 的语义）；值为 nil 的字段被丢弃。
func Fail(id any, code int, message string, data ...Field) *Frame {
	payload := pyjson.NewObjectFrom(F("kind", KindOf(code)))
	for _, f := range data {
		if pyjson.IsNil(f.Value) {
			continue
		}
		payload.Set(f.Key, f.Value)
	}
	errObj := pyjson.NewObjectFrom(
		F("code", code), F("message", message), F("data", payload))
	return pyjson.NewObjectFrom(
		F("jsonrpc", JSONRPC), F("id", id), F("error", errObj))
}

// Event 会话事件通知（无 id）：`{"jsonrpc","method":"event","params":{session_id,seq,type,payload}}`。
func Event(sessionID string, seq int, typ string, payload any) (*Frame, error) {
	obj, err := asObjectOrEmpty(payload)
	if err != nil {
		return nil, err
	}
	params := pyjson.NewObjectFrom(
		F("session_id", sessionID), F("seq", seq), F("type", typ), F("payload", obj))
	return pyjson.NewObjectFrom(F("jsonrpc", JSONRPC), F("method", "event"), F("params", params)), nil
}

// ApprovalRequest 审批请求通知：`fields`（丢 nil）在前，`session_id` / `request_id` 恒在末尾。
func ApprovalRequest(sessionID string, requestID any, fields ...Field) *Frame {
	params := pyjson.NewObject()
	for _, f := range fields {
		if pyjson.IsNil(f.Value) {
			continue
		}
		params.Set(f.Key, f.Value)
	}
	params.Set("session_id", sessionID)
	params.Set("request_id", requestID)
	return pyjson.NewObjectFrom(
		F("jsonrpc", JSONRPC), F("method", "approval.request"), F("params", params))
}

// EnvReport 握手结果：`{"protocol","agent","capabilities"}`；capabilities 非对象 → `{}`
// （握手不能因为能力表缺字段而失败）。
func EnvReport(agent any, capabilities any) *Frame {
	agentObj, _ := asObjectOrEmpty(agent)
	capsObj, err := asObjectOrEmpty(capabilities)
	if err != nil {
		capsObj = pyjson.NewObject()
	}
	return pyjson.NewObjectFrom(
		F("protocol", ProtocolVersion), F("agent", agentObj), F("capabilities", capsObj))
}

// asObjectOrEmpty 把"对象或空"归一成对象：nil / 空 → 空对象；非对象 → error
// （Python 的 `dict(x or {})` 语义）。
func asObjectOrEmpty(v any) (*pyjson.Object, error) {
	switch x := v.(type) {
	case nil:
		return pyjson.NewObject(), nil
	case *pyjson.Object:
		if x == nil {
			return pyjson.NewObject(), nil
		}
		return x, nil
	case map[string]any:
		if len(x) == 0 {
			return pyjson.NewObject(), nil
		}
		obj := pyjson.NewObject()
		for k, val := range x {
			obj.Set(k, val)
		}
		return obj, nil
	default:
		return nil, fmt.Errorf("这里要 JSON 对象，收到 %T", v)
	}
}

// ErrNotObject 供调用方 errors.Is 判断"非对象"这一类错误。
var ErrNotObject = errors.New("不是 JSON 对象")
