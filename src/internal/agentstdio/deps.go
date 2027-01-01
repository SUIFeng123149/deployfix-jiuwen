package agentstdio

import (
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"

	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
)

type Worker interface {
	// SessionID `worker.session_id`（进每一帧 `event` / `approval.request` 的 params）。
	SessionID() string
	Queue() []*pyjson.Object
	// Done 事件泵是否已退出（`worker.done`）。
	Done() bool
	// Start 起后台执行（`SessionWorker.start()`）。
	Start()
	// Cancel 取消会话（置标志 + 释放挂起审批；返回是否真的取消了）。
	Cancel() bool
	// ResolveApproval 审批回传（`worker.resolve_approval(req_id, approved)`）。
	ResolveApproval(requestID string, allow bool) bool
}

type Store interface {
	List(limit int) ([]*pyjson.Object, error)
}

type Clock struct {
	Now   func() float64
	Sleep func(seconds float64)
}

// WorkerFactory 造一个会话执行器：`_worker_factory(session_id, location, mission, auto_deploy)`。
type WorkerFactory func(sessionID, location, mission string, autoDeploy bool) (Worker, error)

type ClassifyFunc func(text string, cfg any) (intent string, location *string, err error)

type SelfcheckFunc func(location string, fix bool) (*pyjson.Object, error)

// ── 注入面 ──────────────────────────────────────────────────────────────────

type Deps struct {
	Stdin          io.Reader
	Stdout         io.Writer
	Stderr         io.Writer
	Version        string
	PID            func() int
	RuntimeVersion func() string
	// Clock 时钟两件事。
	Clock         *Clock
	UUID          func() string
	Spawn         func(func())
	WorkerFactory WorkerFactory
	// Store 会话清单（生产 = `internal/store`，只读）。
	Store             Store
	Capabilities      func() any
	NormalizeLocation func(string) string
	Classify          ClassifyFunc
	Selfcheck         SelfcheckFunc
	GateEnv           func(string) string
	Config            func() any
	LoadConfig        func() map[string]any
}

func (d Deps) Require() Deps {
	missing := []string{}
	add := func(absent bool, name string) {
		if absent {
			missing = append(missing, name)
		}
	}
	add(d.Stdin == nil, "Stdin")
	add(d.Stdout == nil, "Stdout")
	add(d.Stderr == nil, "Stderr")
	add(d.PID == nil, "PID")
	add(d.RuntimeVersion == nil, "RuntimeVersion")
	add(d.Clock == nil, "Clock")
	add(d.UUID == nil, "UUID")
	add(d.Spawn == nil, "Spawn")
	add(d.WorkerFactory == nil, "WorkerFactory")
	add(d.Store == nil, "Store")
	add(d.Capabilities == nil, "Capabilities")
	add(d.NormalizeLocation == nil, "NormalizeLocation")
	add(d.Classify == nil, "Classify")
	add(d.Selfcheck == nil, "Selfcheck")
	add(d.GateEnv == nil, "GateEnv")
	add(d.Config == nil, "Config")
	add(d.LoadConfig == nil, "LoadConfig")
	if len(missing) > 0 {
		panic("agentstdio: Deps 装配不全，缺：" + strings.Join(missing, "、") +
			"（缺 Stdin/Stdout 一行协议都读不出来、缺 Clock 假时钟失效且事件泵会真空转、" +
			"缺 UUID 会话 id 不可复现、缺 Spawn 事件泵根本不跑（静默丢事件）、" +
			"缺 WorkerFactory/Store/Classify/Selfcheck 是四个上游缝（未迁移的要如实回错）、" +
			"缺 Config/LoadConfig 文本意图判定拿到空配置、缺 GateEnv 能力层的闸门判定失效 —— 全是假结论）")
	}
	return d
}

func InjectionPointCount() int { return 17 }

// ── 错误类型 ────────────────────────────────────────────────────────────────

type ParamsError struct{ Message string }

func (e ParamsError) Error() string { return e.Message }

type NotMigratedError struct {
	// Module 是还没迁的模块（点名字符串，用户可见）。
	Module string
	// Detail 是给用户看的一句话。
	Detail string
}

func (e NotMigratedError) Error() string {
	text := e.Module + " 未迁移"
	if e.Detail != "" {
		text += "：" + e.Detail
	}
	return text
}

func isFalsy(value any) bool {
	switch typed := value.(type) {
	case nil:
		return true
	case bool:
		return !typed
	case string:
		return typed == ""
	case int:
		return typed == 0
	case int64:
		return typed == 0
	case float64:
		return typed == 0
	case []any:
		return len(typed) == 0
	case *pyjson.Object:
		return typed == nil || typed.Len() == 0
	case map[string]any:
		return len(typed) == 0
	case json.Number:
		return typed.String() == "0" || typed.String() == "0.0" || typed.String() == "-0"
	}
	return false
}

func pyOr(left any, right any) any {
	if isFalsy(left) {
		return right
	}
	return left
}

func asPyInt(value any) (int, bool) {
	switch typed := value.(type) {
	case int:
		return typed, true
	case int64:
		return int(typed), true
	case json.Number:
		text := typed.String()
		if strings.ContainsAny(text, ".eE") {
			return 0, false
		}
		var out int
		if _, err := fmt.Sscanf(text, "%d", &out); err != nil {
			return 0, false
		}
		return out, true
	}
	return 0, false
}

func objectAt(value any) *pyjson.Object {
	if obj, ok := value.(*pyjson.Object); ok && obj != nil {
		return obj
	}
	return pyjson.NewObject()
}

func objectFromMap(source map[string]any) *pyjson.Object {
	out := pyjson.NewObject()
	keys := make([]string, 0, len(source))
	for key := range source {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		out.Set(key, valueFromAny(source[key]))
	}
	return out
}

// valueFromAny 递归把嵌套的 `map[string]any` 折成保序对象（数组与标量原样带过）。
func valueFromAny(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		return objectFromMap(typed)
	case []any:
		out := make([]any, 0, len(typed))
		for _, item := range typed {
			out = append(out, valueFromAny(item))
		}
		return out
	}
	return value
}

func cloneObject(obj *pyjson.Object) *pyjson.Object {
	out := pyjson.NewObject()
	if obj == nil {
		return out
	}
	for _, field := range obj.Fields() {
		out.Set(field.Key, field.Value)
	}
	return out
}

func itemSeq(item *pyjson.Object) int {
	if item == nil {
		return 0
	}
	value, _ := item.Get("seq")
	if seq, ok := asPyInt(value); ok {
		return seq
	}
	return 0
}

func drain(worker Worker, lastSeq int) ([]*pyjson.Object, bool) {
	queue := worker.Queue()
	out := make([]*pyjson.Object, 0, len(queue))
	for _, item := range queue {
		if item == nil {
			continue
		}
		if itemSeq(item) > lastSeq {
			out = append(out, item)
		}
	}
	return out, worker.Done()
}

func requireStr(params *pyjson.Object, key string) (string, error) {
	value, _ := params.Get(key)
	text, ok := value.(string)
	if !ok || strings.TrimSpace(text) == "" {
		return "", ParamsError{Message: "缺少参数 " + key + "（非空字符串）"}
	}
	return strings.TrimSpace(text), nil
}

func optStr(params *pyjson.Object, key string) (string, error) {
	value, _ := params.Get(key)
	if value == nil {
		return "", nil
	}
	text, ok := value.(string)
	if !ok {
		return "", ParamsError{Message: "参数 " + key + " 必须是字符串"}
	}
	return strings.TrimSpace(text), nil
}

func messageID(message *pyjson.Object) any {
	value, present := message.Get("id")
	if !present || value == nil {
		return nil
	}
	switch value.(type) {
	case *pyjson.Object, []any:
		return nil
	}
	return value
}

func pyRepr(value any) string {
	switch typed := value.(type) {
	case nil:
		return "None"
	case bool:
		if typed {
			return "True"
		}
		return "False"
	case string:
		return pytext.Repr(typed)
	case int:
		return fmt.Sprintf("%d", typed)
	case int64:
		return fmt.Sprintf("%d", typed)
	case float64:
		return pyjson.FormatFloat(typed)
	case json.Number:
		return typed.String()
	}
	return pyjson.CanonicalString(value)
}
