package agentstdio

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"deployfix/src/internal/protocol"
	"deployfix/src/internal/pyjson"
)

// errOversize 是"读满单帧上限仍未遇到 `\n`"（= 超长帧）。
//
// 与"读到一半就断了"合流：两种情况下 `readFrame` 都交给 `oversizeMessage` 报同一句话
// ——参考实现的 `_oversize_message` 注释里写明这两件事**不能分开静默处理**：
// 截断后的片段可能仍是合法 JSON，会被当成一帧完整请求（静默丢数据）。
var errOversize = errors.New("帧超长")

// ioReadError 是**底层读通道坏了**（不是帧的问题）。
//
// 为什么要单独一个类型：`readFrame` 的交回值有三类，Run 对它们的行为**完全不同**
// （§10.4 第 72 条：闸门关着 / 未实现 / 试过了但失败必须挑一个能表达它的形状）：
//
//	io.EOF        → 正常收尾（退出码 0）
//	ioReadError   → 读通道坏了 → 记一条 stderr 后收尾（参考实现捕非 ValueError 后 break）
//	其余（含 protocolError）→ 这一帧无法解析 → 回 `-32700` + `kind=protocol` 并**继续服务**
type ioReadError struct{ err error }

func (e ioReadError) Error() string { return e.err.Error() }
func (e ioReadError) Unwrap() error { return e.err }

// protocolError 是"这一帧本身解析不了"（坏 JSON / 顶层不是对象 / 超长 / 半帧）。
type protocolError struct{ Message string }

func (e protocolError) Error() string { return e.Message }

// oversizeMessage 复刻参考实现的 `_oversize_message`（**逐字节**）。
//
// 文案的常量部分取 `protocol.ErrOversize` 与 `protocol.MaxLineBytes`（协议包是这两件事的
// 单一事实来源），格式串在本包 —— 由 `TestOversizeTextAgreesWithProtocolReadMessage`
// 拿真 `protocol.ReadMessage` 的超长报错逐字节对账（少一个空格就红）。
func oversizeMessage(size int) string {
	return fmt.Sprintf("%s（读到 %d 字节，上限 %d）：NDJSON 要求每帧单行且以 \\n 结束，已拒绝",
		protocol.ErrOversize.Error(), size, protocol.MaxLineBytes)
}

// ── agent ───────────────────────────────────────────────────────────────────

// Agent 是 stdio 协议处理器：`Handle` 纯函数式（不碰真实 IO，只写队列/表），`Run` 跑主循环。
//
// 会话/事件/审批三张表**保序**（参考实现是 Python dict，插入序是契约的一部分：
// `_prune_sessions` 的"保留最近 N 个"与 `_shutdown_relays` 的取消顺序都按插入序走）。
type Agent struct {
	deps   Deps
	reader *bufio.Reader

	stateMu  sync.Mutex
	sessions sessionTable
	relays   relayTable
	replay   map[string]*replayBuffer
	killed   map[string]bool

	writeMu sync.Mutex
	closed  atomic.Bool
}

// New 建一个 agent；**缺注入点当场 panic 点名**（`Deps.Require`）。
func New(deps Deps) *Agent {
	deps = deps.Require()
	return &Agent{
		deps:     deps,
		sessions: sessionTable{items: map[string]Worker{}},
		relays:   relayTable{items: map[string]*relayHandle{}},
		replay:   map[string]*replayBuffer{},
		killed:   map[string]bool{},
	}
}

// ── 保序表（Python dict 的插入序）──────────────────────────────────────────

type sessionTable struct {
	order []string
	items map[string]Worker
}

func (t *sessionTable) get(id string) (Worker, bool) {
	worker, ok := t.items[id]
	return worker, ok
}

func (t *sessionTable) set(id string, worker Worker) {
	if _, exists := t.items[id]; !exists {
		t.order = append(t.order, id)
	}
	t.items[id] = worker
}

func (t *sessionTable) pop(id string) {
	if _, exists := t.items[id]; !exists {
		return
	}
	delete(t.items, id)
	for index, name := range t.order {
		if name == id {
			t.order = append(t.order[:index], t.order[index+1:]...)
			return
		}
	}
}

func (t *sessionTable) values() []Worker {
	out := make([]Worker, 0, len(t.order))
	for _, id := range t.order {
		if worker, ok := t.items[id]; ok {
			out = append(out, worker)
		}
	}
	return out
}

type relayTable struct {
	order []string
	items map[string]*relayHandle
}

func (t *relayTable) set(id string, handle *relayHandle) {
	if _, exists := t.items[id]; !exists {
		t.order = append(t.order, id)
	}
	t.items[id] = handle
}

func (t *relayTable) get(id string) *relayHandle { return t.items[id] }

func (t *relayTable) pop(id string) {
	if _, exists := t.items[id]; !exists {
		return
	}
	delete(t.items, id)
	for index, name := range t.order {
		if name == id {
			t.order = append(t.order[:index], t.order[index+1:]...)
			return
		}
	}
}

func (t *relayTable) values() []*relayHandle {
	out := make([]*relayHandle, 0, len(t.order))
	for _, id := range t.order {
		if handle, ok := t.items[id]; ok {
			out = append(out, handle)
		}
	}
	return out
}

// replayBuffer 是 `collections.deque(maxlen=_REPLAY_BUFFER)` 的等价物：
// 超出上限时**丢头部**（只保留尾部 N 条）。
type replayBuffer struct{ items []*pyjson.Object }

func (b *replayBuffer) append(item *pyjson.Object) {
	if len(b.items) >= ReplayBuffer {
		copy(b.items, b.items[1:])
		b.items = b.items[:len(b.items)-1]
	}
	b.items = append(b.items, item)
}

// relayHandle 是事件泵的句柄（参考实现里那个 `threading.Thread`）。
type relayHandle struct {
	worker Worker
	done   chan struct{}
}

func (h *relayHandle) wait(timeout time.Duration) {
	if h == nil {
		return
	}
	select {
	case <-h.done:
	case <-time.After(timeout):
	}
}

// ── 主循环 ──────────────────────────────────────────────────────────────────

// Run 跑主循环：读一帧 → 处理 → 写响应；EOF 收尾返回 0（**永不因异常退出非 0**）。
func (a *Agent) Run() int {
	a.reader = bufio.NewReaderSize(a.deps.Stdin, readChunk)
	for {
		message, err := a.readFrame()
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			var readErr ioReadError
			if errors.As(err, &readErr) {
				a.log("读输入失败，agent 退出: " + readErr.Error())
				break
			}
			a.writeOrLog(protocol.Fail(nil, protocol.CodeParse, "帧无法解析: "+err.Error()))
			continue
		}
		reply := a.handleSafely(message)
		if reply != nil {
			a.writeOrLog(reply)
		}
	}
	a.shutdownRelays()
	return 0
}

// readFrame 读一帧：跳过空行（含纯空白行），EOF → io.EOF，非法/超长 → error。
//
// **为什么不用 `protocol.ReadMessage`**（见包 docstring）：参考实现把"没有 `\n` 结尾"
// 判成 `ValueError`（→ 回一帧 `-32700` 并继续服务），而协议包把同一输入折成 `io.EOF`
// （→ 静默少回一帧然后退出）。这里按参考实现的口径自己读行，超长/半帧的文案仍与协议包
// **逐字节一致**（`TestOversizeTextAgreesWithProtocolReadMessage` 钉住）。
func (a *Agent) readFrame() (*pyjson.Object, error) {
	for {
		chunk, err := readLine(a.reader, protocol.MaxLineBytes+1)
		if len(chunk) == 0 {
			if err == nil {
				continue
			}
			if errors.Is(err, io.EOF) {
				return nil, io.EOF
			}
			return nil, err
		}
		if errors.Is(err, errOversize) || !bytes.HasSuffix(chunk, []byte("\n")) {
			if err != nil && !errors.Is(err, errOversize) && !errors.Is(err, io.EOF) {
				return nil, err
			}
			return nil, protocolError{Message: oversizeMessage(len(chunk))}
		}
		text := strings.TrimSpace(string(chunk))
		if text == "" {
			continue // 空行（含纯空白行）是合法填充 → 继续读下一行
		}
		decoded, loadErr := protocol.Loads([]byte(text))
		if loadErr != nil {
			return nil, loadErr
		}
		return objectFromMap(decoded), nil
	}
}

// readLine 读一行（含 `\n`）；读过 `limit` 字节仍未遇 `\n` → `(buf, errOversize)`。
//
// 实现要点：用 `Peek` + `Discard` 而不是 `ReadSlice` 累积 —— 这样可以**精确**把一次读
// 限制在 `limit - len(buf)` 字节内，于是"超长帧报出来的字节数"与参考实现的
// `readline(limit)` **完全一致**（`ReadSlice` 会按 bufio 的缓冲区粒度多读，报出来的数字
// 对不上；金标里那一条 8 MiB 超长帧用例就是冲着它来的）。
func readLine(r *bufio.Reader, limit int) ([]byte, error) {
	buf := make([]byte, 0, 256)
	for {
		// 关键：只在缓冲区**空**的时候阻塞等一个字节；只要里面已经有东西，就按已有的量去
		// 找换行。`Peek(n)` 的语义是「凑够 n 个字节才返回」，而 stdio 通道是长连接 ——
		// 对端发完一帧就等回帧，不会再送第二批字节，于是两边各等各的，永远等不到
		// （v0.56.150 用真 sshd 走 `remote deploy` 抓到的：hello 发出去石沉大海）。
		if r.Buffered() == 0 {
			if _, err := r.Peek(1); err != nil {
				if len(buf) > 0 {
					return buf, io.EOF
				}
				if errors.Is(err, io.EOF) {
					return buf, io.EOF
				}
				return buf, ioReadError{err: err}
			}
		}
		remaining := limit - len(buf)
		if remaining <= 0 {
			return buf, errOversize
		}
		want := r.Buffered()
		if want > remaining {
			want = remaining
		}
		chunk, _ := r.Peek(want)
		if index := bytes.IndexByte(chunk, '\n'); index >= 0 {
			buf = append(buf, chunk[:index+1]...)
			_, _ = r.Discard(index + 1)
			return buf, nil
		}
		buf = append(buf, chunk...)
		_, _ = r.Discard(len(chunk))
		if len(buf) >= limit {
			return buf, errOversize
		}
	}
}

// handleSafely 兜底：异常绝不冒到进程外（参考实现 `run()` 里那个 `except Exception`）。
func (a *Agent) handleSafely(message *pyjson.Object) (reply *protocol.Frame) {
	defer func() {
		if recovered := recover(); recovered != nil {
			detail := fmt.Sprint(recovered)
			a.log("handle 未捕获异常: " + detail)
			reply = protocol.Fail(messageID(message), protocol.CodeInternal,
				"未捕获的内部错误: "+detail)
		}
	}()
	return a.Handle(message)
}

// ── 消息分发（纯函数式：不读 IO，只写队列/表）────────────────────────────────

// Handle 处理一帧：请求 → 响应帧，通知（无 `id`）→ nil；**绝不抛异常给调用方**
// （`Run` 还会再兜一层 recover）。
func (a *Agent) Handle(message *pyjson.Object) *protocol.Frame {
	if message == nil {
		return protocol.Fail(nil, protocol.CodeInvalidRequest, "帧必须是 JSON 对象")
	}
	msgID := messageID(message)

	methodValue, _ := message.Get("method")
	method, isText := methodValue.(string)
	if !isText || method == "" {
		return protocol.Fail(msgID, protocol.CodeInvalidRequest, "缺少 method 字段")
	}

	paramsValue, present := message.Get("params")
	if !present || paramsValue == nil {
		paramsValue = pyjson.NewObject()
	}
	params, isObject := paramsValue.(*pyjson.Object)
	if !isObject || params == nil {
		return protocol.Fail(msgID, protocol.CodeInvalidParams, "params 必须是对象",
			protocol.F("kind", "invalid_params"))
	}

	var handler func(*pyjson.Object) (*pyjson.Object, error)
	switch method {
	case "hello":
		handler = a.methodHello
	case "capabilities":
		handler = a.methodCapabilities
	case "ping":
		handler = a.methodPing
	case "session.start":
		handler = a.methodSessionStart
	case "session.stop":
		handler = a.methodSessionStop
	case "session.list":
		handler = a.methodSessionList
	case "session.replay":
		handler = a.methodSessionReplay
	case "approval.resolve":
		handler = a.methodApprovalResolve
	case "selfcheck":
		handler = a.methodSelfcheck
	}

	var reply *protocol.Frame
	if handler == nil {
		reply = protocol.Fail(msgID, protocol.CodeMethodNotFound,
			"未知方法: "+method+"（v1 支持: "+strings.Join(KnownMethods, ", ")+"）")
	} else if result, err := handler(params); err != nil {
		reply = a.failureFrame(msgID, method, err)
	} else {
		built, buildErr := protocol.Ok(msgID, result)
		if buildErr != nil {
			reply = protocol.Fail(msgID, protocol.CodeInternal,
				method+" 处理失败: "+buildErr.Error())
		} else {
			reply = built
		}
	}
	// 通知（无 id）：副作用照做，但**一帧都不回**（JSON-RPC 2.0 语义）—— 否则
	// `id:null` 的错误帧会被客户端误认成"自己某个请求的响应"。
	if msgID == nil {
		return nil
	}
	return reply
}

// failureFrame 把 handler 的 error 折成一帧（三种语义各自一个形状）。
func (a *Agent) failureFrame(msgID any, method string, err error) *protocol.Frame {
	var paramsErr ParamsError
	if errors.As(err, &paramsErr) {
		return protocol.Fail(msgID, protocol.CodeInvalidParams, paramsErr.Message,
			protocol.F("kind", "invalid_params"))
	}
	var unsupported *protocol.UnsupportedProtocol
	if errors.As(err, &unsupported) {
		// message **在这里重建**而不是直接用 `unsupported.Error()`：协议包那个方法的文本是
		// Go 惯例（`%v`），而帧里的这句话是**客户端可见的契约** —— 参考实现用 `{required!r}`
		// （Python repr），于是 `protocol=true` / `"1"` / `null` 三种入径的文本必须是
		// `True` / `'1'` / `None`，否则客户端把人话展示出来时前后端不一致。
		// 整数与浮点两种入径上两者**逐字节相同**，由
		// `TestUnsupportedProtocolMessageMatchesProtocolError` 钉住（防格式漂移）。
		message := fmt.Sprintf("协议版本不兼容：对端 protocol=%s，本机支持 %d（请升级或降级到 protocol %d）",
			pyRepr(unsupported.Required), unsupported.Supported, unsupported.Supported)
		return protocol.Fail(msgID, unsupported.Code, message,
			protocol.F("required", unsupported.Required),
			protocol.F("supported", unsupported.Supported),
			protocol.F("hint", "请升级或降级客户端后重连"))
	}
	a.log(method + " 处理失败: " + err.Error())
	return protocol.Fail(msgID, protocol.CodeInternal, method+" 处理失败: "+err.Error())
}

// ── 方法实现 ────────────────────────────────────────────────────────────────

// methodHello 握手：校验版本 → 返回 `{protocol, agent, capabilities}`。
//
// `capabilities` 用 `env_report` 的 result 形状。客户端 id 只记进能力表的 `client` 字段
// （便于排查），**不参与判定** —— 服务端不因客户端自称什么而改变行为。
func (a *Agent) methodHello(params *pyjson.Object) (*pyjson.Object, error) {
	if value, supplied := params.Get("protocol"); supplied {
		if err := protocol.CheckProtocol(value); err != nil {
			return nil, err
		}
	}
	// 不带 protocol = "只问能力"（等价 capabilities），但 result 里**必须**回 protocol，
	// 客户端才能自行比对 —— `env_report` 已经保证了这一点。
	capabilities := a.capabilities()
	if value, found := params.Get("client"); found {
		if client, ok := value.(string); ok && strings.TrimSpace(client) != "" {
			merged := cloneObject(capabilities)
			merged.Set("client", strings.TrimSpace(client))
			capabilities = merged
		}
	}
	return protocol.EnvReport(a.agentInfo(), capabilities), nil
}

// methodCapabilities 能力表（同 `GET /api/v1/capabilities` 的引擎侧数据）。
func (a *Agent) methodCapabilities(*pyjson.Object) (*pyjson.Object, error) {
	return a.capabilities(), nil
}

// methodPing 存活探测（客户端守护/健康检查用；无副作用、不碰磁盘）。
func (a *Agent) methodPing(*pyjson.Object) (*pyjson.Object, error) {
	return pyjson.NewObjectFrom(
		pyjson.F("pong", true),
		pyjson.F("ts", a.deps.Clock.Now()),
	), nil
}

// methodSessionStart 开一个会话：由 `WorkerFactory` 造执行器，随后由事件泵推 `event` 通知。
//
// `template` / `params` 属于 scaffold 语义，**本层不实现**（越界写工程属 Web/CLI 入口职责）——
// 显式返回参数错误提醒调用方走 `/api/ask`，而不是静默吞掉。
func (a *Agent) methodSessionStart(params *pyjson.Object) (*pyjson.Object, error) {
	_, hasTemplate := params.Get("template")
	_, hasParams := params.Get("params")
	if hasTemplate || hasParams {
		return nil, ParamsError{Message: "session.start 的 template/params（工程脚手架）" +
			"由 Web/CLI 入口负责；agent 只接受 location/text/mission/auto_deploy"}
	}

	location, err := optStr(params, "location")
	if err != nil {
		return nil, err
	}
	if location != "" {
		location = a.deps.NormalizeLocation(location)
	}
	text, err := optStr(params, "text")
	if err != nil {
		return nil, err
	}
	mission, err := optStr(params, "mission")
	if err != nil {
		return nil, err
	}
	autoDeploy := false
	if value, found := params.Get("auto_deploy"); found && value != nil {
		flag, isBool := value.(bool)
		if !isBool {
			return nil, ParamsError{Message: "auto_deploy 必须是布尔值"}
		}
		autoDeploy = flag
	}

	intent := ""
	if text != "" && location == "" {
		cfg := a.deps.Config()
		if isFalsy(cfg) {
			cfg = a.deps.LoadConfig()
		}
		gotIntent, gotLocation, classifyErr := a.deps.Classify(text, cfg)
		if classifyErr != nil {
			return nil, classifyErr
		}
		intent = gotIntent
		if gotLocation != nil {
			location = *gotLocation
		} else {
			location = ""
		}
	}
	if location == "" {
		return nil, ParamsError{Message: "需要 location（项目路径或 git URL）：" +
			"显式传入 location，或给一段能判定出路径的 text"}
	}
	if mission != "" && mission != "bringup" {
		return nil, ParamsError{Message: fmt.Sprintf(
			"mission 只支持 \"\"（诊断）或 \"bringup\"（部署托底），收到 %s", pyRepr(mission))}
	}
	if mission == "" && autoDeploy {
		mission = "bringup" // 与 web.app.ask 的 want_deploy 折算一致
	}

	a.pruneSessions() // 先回收已结束会话，避免它们占满配额
	active := 0
	for _, worker := range a.sessionValues() {
		if !worker.Done() {
			active++
		}
	}
	if active >= MaxSessions {
		return nil, ParamsError{Message: fmt.Sprintf(
			"运行中的会话已达上限 %d，请先 session.stop", MaxSessions)}
	}

	sessionID := "s" + firstRunes(a.deps.UUID(), 10)
	worker, err := a.deps.WorkerFactory(sessionID, location, mission, autoDeploy)
	if err != nil {
		return nil, err
	}
	a.stateMu.Lock()
	a.sessions.set(sessionID, worker)
	a.replay[sessionID] = &replayBuffer{}
	delete(a.killed, sessionID)
	a.stateMu.Unlock()

	worker.Start() // SessionWorker.start() 起后台线程
	a.startRelay(worker)
	a.deps.Clock.Sleep(0.02) // 让事件泵先就位：早期事件不会漏推
	return pyjson.NewObjectFrom(
		pyjson.F("session_id", sessionID),
		pyjson.F("intent", intent),
		pyjson.F("location", location),
		pyjson.F("mission", mission),
	), nil
}

// methodSessionStop 取消会话（worker 的 cancel：置标志 + 释放挂起审批 + 推 session_cancelled）。
func (a *Agent) methodSessionStop(params *pyjson.Object) (*pyjson.Object, error) {
	sessionID, err := requireStr(params, "session_id")
	if err != nil {
		return nil, err
	}
	a.stateMu.Lock()
	worker, found := a.sessions.get(sessionID)
	if !found {
		a.stateMu.Unlock()
		return pyjson.NewObjectFrom(
			pyjson.F("stopped", false),
			pyjson.F("note", "会话不在本进程内存中（可能已结束）"),
		), nil
	}
	a.killed[sessionID] = true
	handle := a.relays.get(sessionID)
	a.stateMu.Unlock()

	func() {
		defer func() {
			if handle != nil {
				handle.wait(time.Second) // 让取消事件推完再回响应（顺序更可预期）
			}
			a.stateMu.Lock()
			a.sessions.pop(sessionID)
			a.stateMu.Unlock()
		}()
		worker.Cancel()
	}()
	return pyjson.NewObjectFrom(pyjson.F("stopped", true)), nil
}

// methodSessionList 会话清单（精简字段）：`SessionStore.list(limit)` 投影。
func (a *Agent) methodSessionList(params *pyjson.Object) (*pyjson.Object, error) {
	limit := 20
	if value, present := params.Get("limit"); present {
		parsed, ok := asPyInt(value)
		if !ok {
			return nil, ParamsError{Message: "limit 必须是整数"}
		}
		limit = parsed
	}
	limit = max(1, min(limit, 200))

	rows, err := a.deps.Store.List(limit)
	if err != nil {
		return nil, err
	}
	keys := []string{"id", "state", "created_at", "summary", "project_root"}
	sessions := make([]any, 0, len(rows))
	for _, row := range rows {
		// `{k: row.get(k) for k in keys}` —— 五个键**恒在**（缺的给 None，不是"键消失"）。
		item := pyjson.NewObject()
		for _, key := range keys {
			var value any
			if row != nil {
				if found, ok := row.Get(key); ok {
					value = found
				}
			}
			item.Set(key, value)
		}
		sessions = append(sessions, item)
	}
	return pyjson.NewObjectFrom(
		pyjson.F("sessions", sessions),
		pyjson.F("limit", limit),
		pyjson.F("count", len(sessions)),
	), nil
}

// methodSessionReplay 补发已发出的事件（断线重连用）：按会话内 `seq > since_seq` 过滤。
//
// 缓冲只存在于**本进程内存**（agent 重启即空）：那时返回空列表 + `note`
// （不报错 —— 客户端拿到 note 就知道该退回 HTTP 侧 transcript 回放，而不是把"没有补发"
// 误判成"会话没跑过"）。
func (a *Agent) methodSessionReplay(params *pyjson.Object) (*pyjson.Object, error) {
	sessionID, err := requireStr(params, "session_id")
	if err != nil {
		return nil, err
	}
	since := 0
	if value, present := params.Get("since_seq"); present && value != nil {
		parsed, ok := asPyInt(value)
		if !ok {
			return nil, ParamsError{Message: "since_seq 必须是整数"}
		}
		since = parsed
	}

	items, found := a.replayItems(sessionID)
	if !found {
		return pyjson.NewObjectFrom(
			pyjson.F("events", []any{}),
			pyjson.F("since_seq", since),
			pyjson.F("note", "本进程无该会话的事件缓冲（agent 重启或会话由其它进程/HTTP 侧创建）；"+
				"历史回放请用 GET /api/sessions/{id}/transcript"),
		), nil
	}
	events := []any{}
	for _, item := range items {
		if itemSeq(item) > since {
			events = append(events, item)
		}
	}
	return pyjson.NewObjectFrom(
		pyjson.F("events", events),
		pyjson.F("since_seq", since),
		pyjson.F("buffered", len(items)),
	), nil
}

// methodApprovalResolve 审批回传（与 Web 的 `resolve_approval` 同一套语义）。
//
// 未知 `request_id` → `{"resolved": false}`（**不报错**）：审批有超时/取消两条竞态路径，
// "请求已过期"是正常结果，客户端据此丢弃弹窗即可。
//
// **审批不在通道里自动应答**（v0.20.0 的真实 bug，D10）：本层只把客户端的应答**原样转给**
// worker，从不替客户端点头；审批请求本身是一条无 `id` 的 `approval.request` 通知
// （请求/响应语义），由客户端决定何时回 `approval.resolve`。
func (a *Agent) methodApprovalResolve(params *pyjson.Object) (*pyjson.Object, error) {
	sessionID, err := requireStr(params, "session_id")
	if err != nil {
		return nil, err
	}
	requestID, err := requireStr(params, "request_id")
	if err != nil {
		return nil, err
	}
	value, _ := params.Get("allow")
	allow, isBool := value.(bool)
	if !isBool {
		return nil, ParamsError{Message: "allow 必须是布尔值"}
	}
	a.stateMu.Lock()
	worker, found := a.sessions.get(sessionID)
	a.stateMu.Unlock()
	if !found {
		return pyjson.NewObjectFrom(
			pyjson.F("resolved", false),
			pyjson.F("note", "会话不在本进程内存中"),
		), nil
	}
	return pyjson.NewObjectFrom(pyjson.F("resolved", worker.ResolveApproval(requestID, allow))), nil
}

// methodSelfcheck 部署前自检。
func (a *Agent) methodSelfcheck(params *pyjson.Object) (*pyjson.Object, error) {
	location, err := optStr(params, "location")
	if err != nil {
		return nil, err
	}
	fix := true
	if value, present := params.Get("fix"); present {
		flag, isBool := value.(bool)
		if !isBool {
			return nil, ParamsError{Message: "fix 必须是布尔值"}
		}
		fix = flag
	}
	payload, err := a.deps.Selfcheck(location, fix)
	if err != nil {
		return nil, err
	}
	if payload == nil {
		return pyjson.NewObject(), nil
	}
	return payload, nil
}

// ── 能力表 ──────────────────────────────────────────────────────────────────

// capabilities 取能力表：注入的 provider 优先，异常/非对象一律降级为最小能力表（绝不抛）。
func (a *Agent) capabilities() *pyjson.Object {
	data, failure := a.callCapabilities()
	if failure != "" {
		return a.minimalCapabilities(failure)
	}
	if obj, ok := data.(*pyjson.Object); ok && obj != nil {
		return obj
	}
	return a.minimalCapabilities("能力表不是对象；本进程按最小能力表运行")
}

// callCapabilities 调一次 provider，把 panic 折成一句 note（对应参考实现的 `except Exception`）。
func (a *Agent) callCapabilities() (data any, failure string) {
	defer func() {
		if recovered := recover(); recovered != nil {
			data = nil
			failure = "能力表生成失败（" + fmt.Sprint(recovered) + "）；本进程按最小能力表运行"
		}
	}()
	return a.deps.Capabilities(), ""
}

// agentInfo 是 `agent` 那一格（`_agent_info`）。
func (a *Agent) agentInfo() *pyjson.Object {
	return pyjson.NewObjectFrom(
		pyjson.F("name", "agent"),
		pyjson.F("version", a.deps.Version),
		pyjson.F("pid", a.deps.PID()),
	)
}

// minimalCapabilities 是能力表兜底（provider 缺失/抛错/返回非对象时用）。
//
// 对齐 v1 契约形状：**字段一个不少**，只是值取"能力未知/不可用"。客户端拿到的永远是完整
// 骨架 —— 否则 UI 到处 KeyError，比"少一项能力"难查得多。
func (a *Agent) minimalCapabilities(note string) *pyjson.Object {
	return pyjson.NewObjectFrom(
		pyjson.F("protocol", protocol.ProtocolVersion),
		pyjson.F("engine", pyjson.NewObjectFrom(
			pyjson.F("version", a.deps.Version),
			pyjson.F("pid", a.deps.PID()),
			pyjson.F("api", "v1"),
			pyjson.F("degraded", true),
		)),
		pyjson.F("host", pyjson.NewObjectFrom(pyjson.F("python", a.deps.RuntimeVersion()))),
		pyjson.F("container", pyjson.NewObjectFrom(
			pyjson.F("backend", "none"),
			pyjson.F("daemon", false),
			pyjson.F("candidates", []any{}),
		)),
		pyjson.F("forms", pyjson.NewObjectFrom(
			pyjson.F("compose", false), pyjson.F("dockerfile", false), pyjson.F("local", false),
			pyjson.F("script", false), pyjson.F("systemd", false), pyjson.F("helm", false),
			pyjson.F("k8s", false),
		)),
		pyjson.F("services", pyjson.NewObjectFrom(
			pyjson.F("systemd", false), pyjson.F("launchd", false), pyjson.F("windows_scm", false),
		)),
		pyjson.F("toolchains", pyjson.NewObject()),
		pyjson.F("llm", pyjson.NewObjectFrom(
			pyjson.F("providers", []any{}),
			pyjson.F("local_ollama", false),
			pyjson.F("key_env", false),
		)),
		pyjson.F("kb", pyjson.NewObjectFrom(
			pyjson.F("mode", "unknown"), pyjson.F("vector", false), pyjson.F("cases", 0),
		)),
		pyjson.F("capabilities_missing", []any{pyjson.NewObjectFrom(
			pyjson.F("key", "capabilities"),
			pyjson.F("severity", "warn"),
			pyjson.F("message", note),
			pyjson.F("actions", []any{"upgrade:engine", "continue:unsupported"}),
		)}),
		pyjson.F("note", note),
	)
}

// ── 会话表 / 回放缓冲 ───────────────────────────────────────────────────────

// pruneSessions 回收**已结束**会话的内存占用（worker 队列 + 事件缓冲），保留最近若干。
//
// 未结束的会话一律不动（还在跑，客户端随时可能 `session.replay` 补齐）；已结束的按启动
// 顺序保留最后 `KeepFinished` 个，其余连同缓冲一起释放。
func (a *Agent) pruneSessions() {
	a.stateMu.Lock()
	defer a.stateMu.Unlock()
	finished := []string{}
	for _, sessionID := range a.sessions.order {
		if worker, ok := a.sessions.items[sessionID]; ok && worker.Done() {
			finished = append(finished, sessionID)
		}
	}
	if len(finished) <= KeepFinished {
		return
	}
	for _, sessionID := range finished[:len(finished)-KeepFinished] {
		a.sessions.pop(sessionID)
		delete(a.replay, sessionID)
		delete(a.killed, sessionID)
	}
}

func (a *Agent) sessionValues() []Worker {
	a.stateMu.Lock()
	defer a.stateMu.Unlock()
	return a.sessions.values()
}

// replayItems 取一份**浅拷贝**的缓冲（参考实现是 `[dict(item) for item in buffer]`：
// 调用方拿到的不是内部那一份，否则后面的 append 会把已发出的补发内容改掉）。
func (a *Agent) replayItems(sessionID string) ([]*pyjson.Object, bool) {
	a.stateMu.Lock()
	defer a.stateMu.Unlock()
	buffer, found := a.replay[sessionID]
	if !found || buffer == nil {
		return nil, false
	}
	out := make([]*pyjson.Object, 0, len(buffer.items))
	for _, item := range buffer.items {
		out = append(out, cloneObject(item))
	}
	return out, true
}

// ── 事件泵 ──────────────────────────────────────────────────────────────────

// startRelay 起事件泵：把 worker 队列里的事件逐条转成 `event` / `approval.request` 通知。
func (a *Agent) startRelay(worker Worker) {
	sessionID := worker.SessionID()
	handle := &relayHandle{worker: worker, done: make(chan struct{})}
	a.stateMu.Lock()
	a.relays.set(sessionID, handle)
	a.stateMu.Unlock()
	a.deps.Spawn(func() {
		defer close(handle.done)
		a.relay(worker)
	})
}

// relay 是事件泵本体：按 worker 自己的 `seq` 顺序推帧。
//
// 实现要点（与参考实现逐条对位）：
//   - **不重排、不丢事件**：只按 `queue` 里的 `seq` 顺序消费，已发过的 seq 续接；
//   - **审批单独成帧**：`type == "approval_request"` 转 `approval.request` 通知
//     （stdio 用请求/响应语义），其余转 `event` 通知；
//   - **不能挂死**：队列只在事件到来时被唤醒，故这里用短 `Sleep` 轮询（0.05s）而不是
//     条件变量等待 —— 后者在 worker 线程异常退出时会永久挂住；
//   - **写失败即停**：stdout 断了（父进程死了）就没必要继续泵，线程自行退出。
func (a *Agent) relay(worker Worker) {
	sessionID := worker.SessionID()
	lastSeq := 0
	// 先注册 → 后执行（LIFO）：对应参考实现里 `except` 先发 internal_error、
	// `finally` 再摘掉 relay 的次序。
	defer a.removeRelay(sessionID)
	defer func() {
		if recovered := recover(); recovered != nil {
			detail := fmt.Sprint(recovered)
			a.log("事件推送线程异常退出(" + sessionID + "): " + detail)
			a.emit(sessionID, pyjson.NewObjectFrom(
				pyjson.F("seq", lastSeq+1),
				pyjson.F("type", "internal_error"),
				pyjson.F("payload", pyjson.NewObjectFrom(pyjson.F("detail", detail))),
			))
		}
	}()
	for {
		items, done := drain(worker, lastSeq)
		for _, item := range items {
			lastSeq = itemSeq(item)
			if !a.emit(sessionID, item) {
				return
			}
		}
		if done && len(items) == 0 {
			return
		}
		if a.isKilled(sessionID) {
			return
		}
		if len(items) == 0 {
			a.deps.Clock.Sleep(0.05)
		}
	}
}

// emit 一条内部事件 → 一帧通知：入补发缓冲 + 写出（同一把锁，顺序一致）。
func (a *Agent) emit(sessionID string, item *pyjson.Object) bool {
	seq := itemSeq(item)
	eventType := "event"
	if value, found := item.Get("type"); found && !isFalsy(value) {
		eventType = pyStr(value)
	}
	payload := objectAt(payloadOf(item))

	var frame *protocol.Frame
	if eventType == "approval_request" {
		// 审批请求是**无 id 的通知**（请求/响应语义：客户端自己决定何时回
		// `approval.resolve`）。本层绝不替客户端应答（D10 / v0.20.0 的真实 bug）。
		frame = protocol.ApprovalRequest(sessionID,
			pyOr(payloadGet(payload, "request_id"), payloadGet(payload, "req_id")),
			pyjson.F("tier", payloadGet(payload, "tier")),
			pyjson.F("kind", payloadGet(payload, "kind")),
			pyjson.F("danger", payloadGet(payload, "danger")),
			pyjson.F("detail", pyOr(payloadGet(payload, "description"), payloadGet(payload, "command"))),
			pyjson.F("payload", payload),
		)
	} else {
		built, err := protocol.Event(sessionID, seq, eventType, payload)
		if err != nil {
			a.log("构造事件帧失败: " + err.Error())
			return false
		}
		frame = built
	}
	if a.closed.Load() {
		return false
	}
	a.stateMu.Lock()
	if buffer, found := a.replay[sessionID]; found && buffer != nil {
		buffer.append(pyjson.NewObjectFrom(
			pyjson.F("seq", seq),
			pyjson.F("type", eventType),
			pyjson.F("payload", payload),
		))
	}
	a.stateMu.Unlock()
	if err := a.writeFrame(frame); err != nil {
		a.log("写事件失败（对端可能已断开）: " + err.Error())
		return false
	}
	return true
}

// shutdownRelays EOF 收尾：停事件泵、取消未结束的会话（不留后台线程给父进程添乱）。
func (a *Agent) shutdownRelays() {
	a.closed.Store(true)
	a.stateMu.Lock()
	workers := a.sessions.values()
	handles := a.relays.values()
	a.stateMu.Unlock()
	for _, worker := range workers {
		func() {
			defer func() {
				if recovered := recover(); recovered != nil {
					a.log("收尾取消失败: " + worker.SessionID())
				}
			}()
			worker.Cancel()
		}()
	}
	for _, handle := range handles {
		handle.wait(time.Second)
	}
}

func (a *Agent) removeRelay(sessionID string) {
	a.stateMu.Lock()
	a.relays.pop(sessionID)
	a.stateMu.Unlock()
}

func (a *Agent) isKilled(sessionID string) bool {
	a.stateMu.Lock()
	defer a.stateMu.Unlock()
	return a.killed[sessionID]
}

// ── IO ──────────────────────────────────────────────────────────────────────

// writeFrame 线程安全写帧：整帧在同一把锁内写出（**一行一帧不变量**：多线程交错会撕帧）。
func (a *Agent) writeFrame(frame *protocol.Frame) error {
	a.writeMu.Lock()
	defer a.writeMu.Unlock()
	return protocol.WriteMessage(a.deps.Stdout, frame)
}

// writeOrLog 写一帧，失败只记一条 stderr。
//
// 有意差异（登记在 §13.9 ④）：参考实现的 `run()` 里 `self._write(reply)` **没有**兜底，
// 序列化失败（比如回复里出现裸 U+2028）会抛到进程外；Go 侧只把"这一帧没写出去"记下来
// 并收尾退出—— 一个已经破坏单行不变量的服务端继续说话只会把流搅得更乱。
func (a *Agent) writeOrLog(frame *protocol.Frame) {
	if frame == nil {
		return
	}
	if err := a.writeFrame(frame); err != nil {
		a.log("写帧失败: " + err.Error())
	}
}

// log 诊断信息走 stderr（stdout 是协议通道，绝不能混入非帧内容）；连 stderr 都不可写就丢弃。
func (a *Agent) log(text string) {
	if a.deps.Stderr == nil {
		return
	}
	_, _ = io.WriteString(a.deps.Stderr, "[agent] "+text+"\n")
}

// ── 小工具 ──────────────────────────────────────────────────────────────────

// payloadOf 取 `item["payload"]`（缺失 → nil；由 `objectAt` 折成空对象）。
func payloadOf(item *pyjson.Object) any {
	value, _ := item.Get("payload")
	return value
}

// payloadGet 在保序对象里取一个键（缺失 → nil）。
func payloadGet(payload *pyjson.Object, key string) any {
	if payload == nil {
		return nil
	}
	value, _ := payload.Get(key)
	return value
}

// pyStr 复刻 Python `str()` 的标量子集（事件类型/会话 id 这类标量走它）。
func pyStr(value any) string {
	switch typed := value.(type) {
	case nil:
		return "None"
	case bool:
		if typed {
			return "True"
		}
		return "False"
	case string:
		return typed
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

// firstRunes 复刻 Python 的 `text[:n]`（按**字符**切，不是按字节）。
func firstRunes(text string, count int) string {
	runes := []rune(text)
	if len(runes) <= count {
		return text
	}
	return string(runes[:count])
}
