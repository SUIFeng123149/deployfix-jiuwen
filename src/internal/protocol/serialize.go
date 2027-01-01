package protocol

import (
	"errors"
	"fmt"
	"strings"

	"deployfix/src/internal/pyjson"
)

type Frame = pyjson.Object

// Field 是帧里的一个键值对。
type Field = pyjson.Field

// F 是 Field 的简写。
func F(key string, value any) Field { return pyjson.F(key, value) }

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

func Ok(id any, result any) (*Frame, error) {
	obj, err := asObjectOrEmpty(result)
	if err != nil {
		return nil, err
	}
	return pyjson.NewObjectFrom(
		F("jsonrpc", JSONRPC), F("id", id), F("result", obj)), nil
}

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

func EnvReport(agent any, capabilities any) *Frame {
	agentObj, _ := asObjectOrEmpty(agent)
	capsObj, err := asObjectOrEmpty(capabilities)
	if err != nil {
		capsObj = pyjson.NewObject()
	}
	return pyjson.NewObjectFrom(
		F("protocol", ProtocolVersion), F("agent", agentObj), F("capabilities", capsObj))
}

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
