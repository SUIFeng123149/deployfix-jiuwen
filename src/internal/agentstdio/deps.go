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

// ── 会话执行器（参考实现里 `web.app.SessionWorker` 的**本层视图**）──────────────
//
// 参考实现直接复用 Web 的 `SessionWorker`（线程 + 事件队列 + 阻塞审批桥 + 取消）。
// 那一份代码在 `src/deployfix/web/app.py` 里，属于**另一条轨道**（`internal/web` /
// `internal/httpapi`）⇒ 本包用一个最小接口把它挡在外面，生产装配**如实登记未迁移**。
//
// 契约逐条对位参考实现用到的五样东西：
//
//	session_id / queue（保序事件队列）/ done / start() / cancel() /
//	resolve_approval(request_id, approved) -> bool
type Worker interface {
	// SessionID `worker.session_id`（进每一帧 `event` / `approval.request` 的 params）。
	SessionID() string
	// Queue 事件队列（**保序**：relay 只按 seq 顺序消费，不重排、不丢）。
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

// Store 是会话清单（`core/session.py::SessionStore.list(limit)` 的本层视图）。
//
// `List` 返回 error 是 Go 侧的选择：参考实现里 `store.list()` 抛异常会一路冒到
// `handle` 的兜底分支（→ `-32603`）。这里把"库坏了"如实上报，由调用方折成一帧错误 ——
// **绝不**返回"空清单"（那会把"读不到"伪装成"没有会话"）。
type Store interface {
	List(limit int) ([]*pyjson.Object, error)
}

// Clock 是这一层的两件"读时钟"的事（假时钟让金标可复现，且让 `seq` / 超时进契约）。
type Clock struct {
	// Now `time.time()` —— `ping` 的 `ts`。
	Now func() float64
	// Sleep `time.sleep(seconds)` —— `session.start` 的 0.02s 与事件泵的 50ms 轮询。
	//
	// 为什么事件泵用轮询而不是条件变量：参考实现的理由逐字是"worker 线程异常退出时
	// 条件变量会**永久挂住**"。
	Sleep func(seconds float64)
}

// WorkerFactory 造一个会话执行器：`_worker_factory(session_id, location, mission, auto_deploy)`。
type WorkerFactory func(sessionID, location, mission string, autoDeploy bool) (Worker, error)

// ClassifyFunc 是自然语言 → `(intent, location)`（参考实现 `_classify` 的逐项对位）。
//
// `location` 为 nil = "判定不出路径"（参考实现里的 `None`；`_classify` 会在"路径不像工程"
// 时把它丢弃）。
type ClassifyFunc func(text string, cfg any) (intent string, location *string, err error)

// SelfcheckFunc 是部署前自检报告（参考实现 `_selfcheck_payload` 的逐项对位）。
type SelfcheckFunc func(location string, fix bool) (*pyjson.Object, error)

// ── 注入面 ──────────────────────────────────────────────────────────────────

// Deps 是这一层的注入面（**17 个注入点**）。
//
// 规矩（与 `internal/deps` / `internal/agent` / `internal/engine` / `internal/install` 一致）：
// **`Require()` 逐项写 `== nil`**（不许装箱进 `any` 再判空，§10.4 第 69 条）；
// **没填 → 那条判据变成假的 → 当场 panic 点名**。
//
// **闸门**：本层**没有**危险原语可挂（读 stdin / 写 stdout / 写 stderr 都不是"碰机器"的动作，
// 不出网、不起进程、不写用户目录）⇒ 按 §10.4 第 176 / 193 条**不新增闸门、不加落痕哨兵**：
// 凭空造一道没有原语挂着的闸门 = 一条假的"已防护"证据。`GateEnv` 只是**转发**给能力层
// （`DEPLOYFIX_CAPS_ALLOW_CONTAINER` / `DEPLOYFIX_CAPS_ALLOW_LOCAL_HTTP` /
// `DEPLOYFIX_TOOLCHAIN_ALLOW_PROBE` / `DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS` 全在各自的生产原语上）。
type Deps struct {
	// Stdin 协议输入（生产 = `os.Stdin`；金标 = 内存里的字节序列）。
	//
	// **它不是"文件描述符"**：本层只把它当 `io.Reader` 读，从不 stat / seek / 关它 ——
	// 于是金标里"喂字节序列"与真机"喂管道"走的是同一条读路径。
	Stdin io.Reader
	// Stdout 协议输出（生产 = `os.Stdout`；金标 = 内存缓冲，逐字节断言）。
	Stdout io.Writer
	// Stderr 诊断输出（**stdout 是协议通道**，任何杂音都会破坏 NDJSON 流）。
	Stderr io.Writer
	// Version 引擎版本（`deployfix.__version__`）—— **必须注入**（钉死一个常量会让每次
	// bump 都漏一处，且金标会跟着 bump 变红）。进 `agent.version` 与最小能力表。
	Version string
	// PID `os.getpid()` —— 进 `agent.pid` 与最小能力表（金标用固定值，否则不可复现）。
	PID func() int
	// RuntimeVersion 引擎运行时的版本串。
	//
	// 参考实现这一格是 `sys.version.split()[0]`（python 版本）且**只出现在降级能力表里**
	// （`host.python`）。Go 引擎没有 python：这一格放**本进程的语言运行时版本**
	// （`runtime.Version()`）。字段名是 v1 冻结的（客户端按它显示"引擎运行时"），
	// 这是**有意差异**，登记在 §13.9 ④。
	RuntimeVersion func() string
	// Clock 时钟两件事。
	Clock *Clock
	// UUID `uuid.uuid4().hex`（会话 id 的随机源；金标用假件让它可复现）。
	UUID func() string
	// Spawn 把事件泵放到后台跑（参考实现的 `threading.Thread(...).start()`）。
	//
	// 为什么它必须是一个注入点：事件泵的调度方式决定了**帧的相对次序**，而金标要逐字节
	// 断言输出帧序列 —— 真 goroutine 与主循环的竞态在参考实现里本来就存在（模块 docstring
	// 写明"客户端必须用自己的 id 匹配响应，只把无 id 的帧当通知"）。金标把 Spawn 换成
	// "就地跑"，于是整条链单线程、确定性；生产用真 goroutine。这是**金标侧的调度差异**，
	// 登记在 §13.9 ④。
	Spawn func(func())
	// WorkerFactory 会话执行器工厂（**未迁移** → 生产如实回错，见 `system.go`）。
	WorkerFactory WorkerFactory
	// Store 会话清单（生产 = `internal/store`，只读）。
	Store Store
	// Capabilities 能力表来源（生产 = `internal/capabilities` 的真表）。
	//
	// 返回非对象 = 参考实现里的"provider 返回了非对象" → 降级成最小能力表。
	Capabilities func() any
	// NormalizeLocation `intake/discover.py::normalize_location` 的等价物
	// （生产 = `internal/intake.NormalizeLocation`）。
	NormalizeLocation func(string) string
	// Classify 自然语言 → (intent, location)（P3 第十块**已接上真实现**：
	// `intake.ClassifyIntent` + `intake.LooksLikeProject`，与 `web.app.ask` 同逻辑）。
	Classify ClassifyFunc
	// Selfcheck 部署前自检报告（**未迁移** → 生产如实回错）。
	Selfcheck SelfcheckFunc
	// GateEnv 读闸门环境（生产 = `os.Getenv`）—— **只转发**给能力层，本层不新增闸门。
	GateEnv func(string) string
	// Config 引擎配置（`run_stdio_agent(config=load_config())` 的那个值）。
	//
	// 为什么是函数而不是值：参考实现的 `self.config or _load_config()` 里**空表是假值**
	// ⇒ 会回落去读配置。做成值会踩"Go 零值 ≠ Python 默认值"（§10.4 第 12 条）——
	// nil map 与"显式传了空表"必须分得开。
	Config func() any
	// LoadConfig 回落读配置（`_load_config`：异常 → 空配置，绝不让会话起不来）。
	LoadConfig func() map[string]any
}

// Require 断言每一个注入点都接上了 —— 缺哪个就点哪个的名。
//
// **必须逐项写 `== nil`**，不能装进 `any` 再判空（§10.4 第 69 / 80 / 182 条：
// 值类型装箱进 `any` 之后永远不等于 nil）。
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

// InjectionPointCount 是 `Deps` 的注入点个数（装配守卫用它钉"别悄悄少一个"；
// 改一个要同步改四处：`Require()`、`assembly_test.go` 的两张表、真机验收 `acceptance/35`）。
//
// 另有一个**值输入** `Version`（不是"缝"而是机器事实，由 `System()` 显式拒空 + 装配守卫单独断言）。
func InjectionPointCount() int { return 17 }

// ── 错误类型 ────────────────────────────────────────────────────────────────

// ParamsError 是参数缺失/类型不对（参考实现的 `_ParamsError`）→ `-32602` + `kind=invalid_params`。
//
// **它不跨进程**：消息是给客户端看的短句，本身就是契约（金标逐字对账）。
type ParamsError struct{ Message string }

func (e ParamsError) Error() string { return e.Message }

// NotMigratedError 是"上游模块还没迁"这一类错误的**响亮登记**（与 `internal/agent` 同形状）。
//
// 它不是"静默返回成功值的桩"：帧里会出现点名模块的错误（`-32603` + 模块名），
// 客户端与用户都能看见"这一步没做"。§10.4 第 75 / 162 条。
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

// ── 假值 / 取值口径（`or` 那一族必须有 `json.Number` 档，§10.4 第 158 条）────────

// isFalsy 复刻 Python 的真值判定（`0` / `0.0` / `""` / `False` / `None` / `[]` / `{}`）。
//
// **`json.Number` 那一档必须有**：真解码器（`protocol.Loads` 用 `UseNumber`）给的就是它 ——
// 漏了它 `0` 会被当成"有个值"，而参考实现走的是 `or` 的假值分支
// （§10.4 第 64 / 135 / 148 / 158 / 173 / 178 条同族）。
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

// pyOr 复刻 `a or b`（假值取右边）。
func pyOr(left any, right any) any {
	if isFalsy(left) {
		return right
	}
	return left
}

// asPyInt 复刻"这个值在 Python 里是不是 int"（`isinstance(x, int) and not isinstance(x, bool)`）。
//
// 认 `json.Number`（真解码器给的）与各整数；**不认** `float64` / 带小数点或指数的
// `json.Number`（Python 里 `1.0` 是 float，`limit=1.0` 会被参考实现拒掉）。
//
// **`json.Number` 那一档必须有**（同上，§10.4 第 158 条）。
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

// objectAt 安全取一个"对象或空"（nil / 非对象 → 空对象，绝不 panic）。
func objectAt(value any) *pyjson.Object {
	if obj, ok := value.(*pyjson.Object); ok && obj != nil {
		return obj
	}
	return pyjson.NewObject()
}

// objectFromMap 把 `map[string]any`（`protocol.Loads` 的产物）折成保序对象。
//
// 为什么可以按键排序：入站帧的 `params` 键序**不进任何契约**（参考实现只按 key 取值，
// 从不遍历它），而 Go 的 map 迭代序不稳定 ⇒ 排序是为了**确定性**，不是为了对平。
// 值的类型逐档保留（`json.Number` 原样带着 —— §10.4 第 158 条：漏了这一档，
// `0` / `1.0` 会被当成"有个值"，`limit` / `since_seq` 的类型判定当场走错分支）。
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

// cloneObject 浅拷贝（参考实现里 `{**capabilities, "client": …}` 造的是新 dict；
// 直接改缓存那一份会把 client 串泄漏给下一个客户端）。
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

// itemSeq 复刻 `int(item.get("seq") or 0)`。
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

// drain 复刻 `_drain(worker, last_seq)`：取队列里 `seq > last_seq` 的事件。
//
// 只按 worker 自己的 `seq` 顺序消费（**不重排、不丢**），并做一次浅拷贝，
// 尽快释放 worker 的锁。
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

// requireStr 复刻 `_require_str`：非空字符串才算给了（strip 之后）。
func requireStr(params *pyjson.Object, key string) (string, error) {
	value, _ := params.Get(key)
	text, ok := value.(string)
	if !ok || strings.TrimSpace(text) == "" {
		return "", ParamsError{Message: "缺少参数 " + key + "（非空字符串）"}
	}
	return strings.TrimSpace(text), nil
}

// optStr 复刻 `_opt_str`：缺省/None → ""，非字符串 → 参数错误，字符串 strip。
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

// messageID 复刻 `_msg_id`：缺失 / 不可序列化（dict / list）→ nil（**通知语义**）。
//
// 这条是 JSON-RPC 2.0 的硬要求：无 `id` 的帧**一个字节都别回**，否则 `id:null` 的错误帧
// 会被客户端误认成"自己某个请求的响应"。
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

// pyRepr 复刻 Python `repr()` 的**标量子集**。
//
// 唯一用到它的地方是协议不兼容那一帧的 message（`f"…protocol={required!r}…"`）。
// 字符串用 `pytext.Repr`（Python repr 的**唯一一份**实现，§10.4 第 173 / 178 条：
// 值 → 文本别开第二处口径）；容器给一个确定形状（`pyjson.CanonicalString`），
// 并由单测钉住 —— 它不进金标（参考实现的容器 repr 是另一套词法）。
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
