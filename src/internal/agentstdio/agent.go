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

var errOversize = errors.New("帧超长")

type ioReadError struct{ err error }

func (e ioReadError) Error() string { return e.err.Error() }
func (e ioReadError) Unwrap() error { return e.err }

// protocolError 是"这一帧本身解析不了"（坏 JSON / 顶层不是对象 / 超长 / 半帧）。
type protocolError struct{ Message string }

func (e protocolError) Error() string { return e.Message }

func oversizeMessage(size int) string {
	return fmt.Sprintf("%s（读到 %d 字节，上限 %d）：NDJSON 要求每帧单行且以 \\n 结束，已拒绝",
		protocol.ErrOversize.Error(), size, protocol.MaxLineBytes)
}

// ── agent ───────────────────────────────────────────────────────────────────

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

type replayBuffer struct{ items []*pyjson.Object }

func (b *replayBuffer) append(item *pyjson.Object) {
	if len(b.items) >= ReplayBuffer {
		copy(b.items, b.items[1:])
		b.items = b.items[:len(b.items)-1]
	}
	b.items = append(b.items, item)
}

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
			continue
		}
		decoded, loadErr := protocol.Loads([]byte(text))
		if loadErr != nil {
			return nil, loadErr
		}
		return objectFromMap(decoded), nil
	}
}

func readLine(r *bufio.Reader, limit int) ([]byte, error) {
	buf := make([]byte, 0, 256)
	for {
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

func (a *Agent) methodHello(params *pyjson.Object) (*pyjson.Object, error) {
	if value, supplied := params.Get("protocol"); supplied {
		if err := protocol.CheckProtocol(value); err != nil {
			return nil, err
		}
	}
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

func (a *Agent) relay(worker Worker) {
	sessionID := worker.SessionID()
	lastSeq := 0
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

func (a *Agent) emit(sessionID string, item *pyjson.Object) bool {
	seq := itemSeq(item)
	eventType := "event"
	if value, found := item.Get("type"); found && !isFalsy(value) {
		eventType = pyStr(value)
	}
	payload := objectAt(payloadOf(item))

	var frame *protocol.Frame
	if eventType == "approval_request" {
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

func (a *Agent) writeFrame(frame *protocol.Frame) error {
	a.writeMu.Lock()
	defer a.writeMu.Unlock()
	return protocol.WriteMessage(a.deps.Stdout, frame)
}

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

func payloadOf(item *pyjson.Object) any {
	value, _ := item.Get("payload")
	return value
}

func payloadGet(payload *pyjson.Object, key string) any {
	if payload == nil {
		return nil
	}
	value, _ := payload.Get(key)
	return value
}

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

func firstRunes(text string, count int) string {
	runes := []rune(text)
	if len(runes) <= count {
		return text
	}
	return string(runes[:count])
}
