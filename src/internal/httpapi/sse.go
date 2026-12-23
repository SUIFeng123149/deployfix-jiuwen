package httpapi

// ── SSE 活流（P3 第一块）────────────────────────────────────────────────────────
//
// `web/app.py` 有三条 `StreamingResponse(media_type="text/event-stream")` 的活流：
//
//	GET /api/sessions/{session_id}/events        ← `_WORKERS[id].event_stream(Last-Event-ID)`
//	GET /api/selfcheck/{job_id}/events           ← `_JOBS[id].stream(Last-Event-ID)`
//	GET /api/v1/remote/sessions/{bridge_id}/events ← `_REMOTE_BRIDGES[id].sse(?after=)`
//
// **帧格式是冻结契约**（§10.4 第 21 条，P0 实测 + 本轮 http 金标把有限帧序列逐条冻住）：
//
//   - 一帧 = `id: <seq>\n` + `data: <JSON>\n` + **空行**；
//   - 事件类型在 JSON 的 **`type` 字段**里，**不在 `event:` 行**（按 `event:` 找一条都读不到）；
//   - 心跳 = `data: {"type":"_hb","seq":0}\n\n`（**没有 `id:` 行**）；
//   - `seq` 自增从 1 起；远端桥的事件 `seq` 由生产者给（**可能是 0**，且 `seq=0` 永远不补发过滤）；
//   - `data:` 行的 JSON 用 Python `json.dumps(ensure_ascii=False)` 的**默认分隔符**（`, ` / `: `）
//     —— 也就是 `pyjson.Serialize`，**不是** HTTP 响应体用的紧凑版（§10.4 第 77 条的姊妹条）。
//
// ⚠ **活流不许绕过闸门**：这三条流对应的底层动作不是纯读（自检那条会探容器 / 拉镜像 /
// 起 Docker Desktop，远端那条会真连远端）。所以这一层**只做帧**：谁产生事件由生产者决定，
// 而生产者的第一件事必须是 `GateAudit`（闸门关着 → 推"未执行（闸门未开：…）"那一帧，
// **绝不去执行**）。`GateAudit` 是这条纪律的唯一落点，见下面的注释。
//
// ⚠ **活流必须能被关掉**：客户端断开 / context 取消 → 立刻退出（`waitChange` 认 ctx），
// 绝不写出会挂死测试的死循环。

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"deployfix/src/internal/gateenv"
	"deployfix/src/internal/pyjson"
)

// SSEHeartbeat 是空闲等待的心跳间隔（参考实现写死 `timeout=10`）。Go 侧留成可注入的变量
// **只为单测**（心跳的文案与位置照抄；单测不能真等 10 秒）。
var SSEHeartbeat = 10 * time.Second

// HeartbeatFrame 是心跳帧（`data:` 行 + 空行，**没有 `id:` 行**）。
const HeartbeatFrame = "data: {\"type\":\"_hb\",\"seq\":0}\n\n"

// EventQueue 是**会话 / 自检**两种活流的事件队列（参考实现的 `SessionWorker.queue` 与
// `ProgressJob.queue` —— 两者的 `event_stream` / `stream` 生成器逐行同形）。
//
// 事件对象的键序是契约：`{"type": …, "payload": …, "seq": N}`（`seq` 是 push 时追加的）。
type EventQueue struct {
	mu    sync.Mutex
	queue []*pyjson.Object
	seq   int
	done  bool
	// ch 是"有变化"的通知通道：每次 push / 关闭都 close 掉换一条新的（这样等待方能带超时）。
	ch chan struct{}
}

// NewEventQueue 造一条空队列。
func NewEventQueue() *EventQueue {
	return &EventQueue{queue: []*pyjson.Object{}, ch: make(chan struct{})}
}

// notify 通知等待方（**调用方必须已持锁**）。
func (q *EventQueue) notify() {
	close(q.ch)
	q.ch = make(chan struct{})
}

// Push 推一条事件（`type` + `payload`，`seq` 自增追加 —— 与参考实现的 `_push` 同序）。
func (q *EventQueue) Push(kind string, payload *pyjson.Object) *pyjson.Object {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.seq++
	if payload == nil {
		payload = pyjson.NewObject()
	}
	item := pyjson.NewObjectFrom(
		pyjson.F("type", kind), pyjson.F("payload", payload), pyjson.F("seq", q.seq))
	q.queue = append(q.queue, item)
	q.notify()
	return item
}

// Progress 推一条 `progress` 事件（自检/长操作的状态句）。
func (q *EventQueue) Progress(message string) {
	q.Push("progress", pyjson.NewObjectFrom(pyjson.F("message", message)))
}

// Finish 推 `job_done` 并收尾（参考实现 `ProgressJob.start` 的 finally 那两行）。
func (q *EventQueue) Finish(result any) {
	q.Push("job_done", pyjson.NewObjectFrom(
		pyjson.F("result", result), pyjson.F("transient", true)))
	q.Close()
}

// Fail 推 `job_error` 并收尾（参考实现的异常分支：`f"{type(exc).__name__}: {exc}"`）。
func (q *EventQueue) Fail(err error) {
	q.Push("job_error", pyjson.NewObjectFrom(pyjson.F("error", errorTypeName(err))))
	q.Close()
}

// Close 标记"流已结束"并唤醒等待方（`done=True` + `notify_all`）。
func (q *EventQueue) Close() {
	q.mu.Lock()
	defer q.mu.Unlock()
	if !q.done {
		q.done = true
		q.notify()
	}
}

// Done 流是否已结束。
func (q *EventQueue) Done() bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.done
}

// Snapshot 当前已产生的事件（副本；诊断/测试用）。
func (q *EventQueue) Snapshot() []*pyjson.Object {
	q.mu.Lock()
	defer q.mu.Unlock()
	return append([]*pyjson.Object{}, q.queue...)
}

// waitChange 等"有新事件 / 已结束 / ctx 取消"，最多 timeout。
// 返回 false = **超时**（调用方据此发心跳）；ctx 取消由调用方紧跟一次 `ctx.Err()` 检查。
func (q *EventQueue) waitChange(ctx context.Context, timeout time.Duration) bool {
	q.mu.Lock()
	ch := q.ch
	q.mu.Unlock()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-ch:
		return true
	case <-ctx.Done():
		return true
	case <-timer.C:
		return false
	}
}

// RemoteStream 是**远端会话桥**的事件缓冲（参考实现的 `_RemoteBridge.events` + `sse()`）。
//
// 与 `EventQueue` 的三处差别**都是契约**：
//  1. 事件是生产者给的**原样对象**（键序、有没有 `seq`、`seq` 是不是 0 全由生产者决定）；
//  2. 补发游标来自**查询参数 `?after=`**（不是 `Last-Event-ID` 头）；
//  3. 排空后**恒**追加一条**没有 `id:` 行**的 `_remote_done` 收尾帧。
type RemoteStream struct {
	mu        sync.Mutex
	events    []*pyjson.Object
	done      bool
	result    any
	errText   string
	approvals []any
	ch        chan struct{}
}

// NewRemoteStream 造一条空缓冲。
func NewRemoteStream() *RemoteStream {
	return &RemoteStream{events: []*pyjson.Object{}, approvals: []any{}, ch: make(chan struct{})}
}

// Push 推一条远端事件（原样对象；`seq` 由生产者写在对象里）。
func (s *RemoteStream) Push(event *pyjson.Object) {
	if event == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append(s.events, event)
	s.notify()
}

// PushTrimmed 推一条远端事件，并**只保留尾部 `limit` 条**（`limit` ≤ 0 = 不限）。
//
// 为什么要有它：参考实现的 `_RemoteBridge.BUFFER_MAX = 2000` 是**环形缓冲**（长会话不能吃满内存），
// 而会话/自检那两条流（`EventQueue`）没有这个上限 —— 两者语义不同，所以不合并进 `Push`
// （`Push` 的语义已被 P3 第一块的 http 金标冻住，改它就会动契约）。
func (s *RemoteStream) PushTrimmed(event *pyjson.Object, limit int) {
	if event == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append(s.events, event)
	if limit > 0 && len(s.events) > limit {
		s.events = append([]*pyjson.Object{}, s.events[len(s.events)-limit:]...)
	}
	s.notify()
}

// Len 当前缓冲条数（诊断/验收用）。
func (s *RemoteStream) Len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.events)
}

// Close 收尾：记下 `_remote_done` 帧要带的三个值并唤醒等待方。
func (s *RemoteStream) Close(result any, errText string, approvals []any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.result, s.errText = result, errText
	if approvals != nil {
		s.approvals = approvals
	}
	if !s.done {
		s.done = true
		s.notify()
	}
}

// Done 流是否已结束。
func (s *RemoteStream) Done() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.done
}

func (s *RemoteStream) notify() {
	close(s.ch)
	s.ch = make(chan struct{})
}

func (s *RemoteStream) waitChange(ctx context.Context, timeout time.Duration) bool {
	s.mu.Lock()
	ch := s.ch
	s.mu.Unlock()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-ch:
		return true
	case <-ctx.Done():
		return true
	case <-timer.C:
		return false
	}
}

// ── 帧的写出 ───────────────────────────────────────────────────────────────────

// sseWriter 是一条活流的写出口（帧 + 心跳 + Flush）。
type sseWriter struct {
	w       http.ResponseWriter
	flusher http.Flusher
}

// newSSEWriter 写响应头并交出写出口。**流式的响应头只有 Content-Type**
// （Starlette 对 `text/*` 的 media_type 会补 `; charset=utf-8`，金标记的就是这一串）。
func newSSEWriter(w http.ResponseWriter) *sseWriter {
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)
	out := &sseWriter{w: w, flusher: flusher}
	out.flush()
	return out
}

func (s *sseWriter) flush() {
	if s.flusher != nil {
		s.flusher.Flush()
	}
}

// frame 写一帧：有 seq 就写 `id:` 行，然后 `data:` 行 + 空行（参考实现的 f-string 逐字对齐）。
func (s *sseWriter) frame(seq *int, payload *pyjson.Object) {
	text, err := pyjson.Serialize(payload)
	if err != nil {
		text = "{}"
	}
	var builder strings.Builder
	if seq != nil {
		builder.WriteString("id: ")
		builder.WriteString(itoa(*seq))
		builder.WriteString("\n")
	}
	builder.WriteString("data: ")
	builder.WriteString(text)
	builder.WriteString("\n\n")
	_, _ = s.w.Write([]byte(builder.String()))
	s.flush()
}

func (s *sseWriter) heartbeat() {
	_, _ = s.w.Write([]byte(HeartbeatFrame))
	s.flush()
}

// writeEventStream 服务 `EventQueue`（会话 / 自检两条流：`Last-Event-ID` 补发）。
func writeEventStream(ctx context.Context, w http.ResponseWriter, q *EventQueue, lastEventID string) {
	out := newSSEWriter(w)
	after := parseLastEventID(lastEventID)
	q.mu.Lock()
	index := len(q.queue)
	for i, item := range q.queue {
		if number, ok := item.Get("seq"); ok && asIntValue(number) > after {
			index = i
			break
		}
	}
	total := len(q.queue)
	q.mu.Unlock()
	_ = total
	for {
		if ctx.Err() != nil {
			return
		}
		q.mu.Lock()
		if index >= len(q.queue) {
			if q.done {
				q.mu.Unlock()
				return
			}
			q.mu.Unlock()
			if !q.waitChange(ctx, SSEHeartbeat) {
				q.mu.Lock()
				still := index >= len(q.queue) && !q.done
				q.mu.Unlock()
				if still {
					out.heartbeat()
				}
			}
			continue
		}
		item := q.queue[index]
		index++
		q.mu.Unlock()
		seq := asIntValue(mustGet(item, "seq"))
		out.frame(&seq, item)
	}
}

// writeRemoteStream 服务 `RemoteStream`（远端桥：`?after=` 补发 + `_remote_done` 收尾）。
func writeRemoteStream(ctx context.Context, w http.ResponseWriter, s *RemoteStream, after int) {
	out := newSSEWriter(w)
	index := 0
	for {
		if ctx.Err() != nil {
			return
		}
		s.mu.Lock()
		if index >= len(s.events) {
			if s.done {
				s.mu.Unlock()
				break
			}
			s.mu.Unlock()
			if !s.waitChange(ctx, SSEHeartbeat) {
				s.mu.Lock()
				still := index >= len(s.events) && !s.done
				s.mu.Unlock()
				if still {
					out.heartbeat()
				}
			}
			continue
		}
		item := s.events[index]
		index++
		s.mu.Unlock()
		// `seq = int(item.get("seq") or 0)`：**假值一律当 0**（`seq=0` 的事件永不因补发被跳过）。
		seq := asIntValue(mustGet(item, "seq"))
		if seq != 0 && seq <= after {
			continue
		}
		out.frame(&seq, item)
	}
	s.mu.Lock()
	result, errText, approvals := s.result, s.errText, append([]any{}, s.approvals...)
	s.mu.Unlock()
	finale := pyjson.NewObjectFrom(
		pyjson.F("type", "_remote_done"),
		pyjson.F("seq", 0),
		pyjson.F("payload", pyjson.NewObjectFrom(
			pyjson.F("result", result),
			pyjson.F("error", errText),
			pyjson.F("approvals", approvals))))
	out.frame(nil, finale)
}

// parseLastEventID 复刻 `int(last_event_id)` 的两种口径：
// 会话/自检两条流写的是 `try: int(...) except ValueError: 0`（自检那条先判 `.isdigit()`），
// 两者对"非数字/负数"的结果一致 —— 非数字 → 0。
func parseLastEventID(raw string) int {
	text := strings.TrimSpace(raw)
	if text == "" {
		return 0
	}
	value, ok := parseIntText(text)
	if !ok {
		return 0
	}
	return value
}

// ── 闸门 → 事件帧（**这一层唯一允许的"闸门转译点"**）────────────────────────────

// GateSpec 一道闸门：环境变量名 + 这是哪一步（给用户看的）。
type GateSpec struct {
	Env  string
	What string
}

// GateAudit 把闸门结论**如实**转成事件帧：关着的闸门逐个推一帧
// `"<What>未执行（闸门未开：<Env>=1）"`（与 `selfcheck.GateClosedError.Error()` 同一措辞），
// 返回关着的那些环境变量名。
//
// 为什么必须是**第一件事**：这三条活流对应的底层动作会探容器 / 拉镜像 / 起 Docker Desktop /
// 真连远端（本机事故原型，§10.4 第 55 条）。闸门关着时活流里必须出现"未执行"那一帧，
// **而不是真的去执行**；反过来，如果生产者绕开它去跑，测试里的落痕哨兵
// （`selfcheck.ExternalCalls()` / `NetworkCalls()` / `WriteCalls()`）会红。
//
// 闸门"开着"的取值口径与全仓库一致（`1`/`true`/`yes`/`on`，大小写不敏感）。
func GateAudit(getenv func(string) string, progress func(string), gates ...GateSpec) []string {
	if getenv == nil {
		getenv = defaultGetenv
	}
	closed := []string{}
	for _, gate := range gates {
		if gateenv.On(getenv, gate.Env) {
			continue
		}
		closed = append(closed, gate.Env)
		if progress != nil {
			progress(gate.What + "未执行（闸门未开：" + gate.Env + "=1）")
		}
	}
	return closed
}

// ── 自检任务表（`_JOBS` + `ProgressJob`）───────────────────────────────────────

// ProgressJobs 是 `/api/selfcheck/start` 与 `/api/selfcheck/{job_id}/events` 背后的任务表
// （参考实现的 `_JOBS` / `_JOB_TTL_S`）。自检是**临时会话**：不写 sessions.db、不进历史，
// 完成后按 TTL 销毁。
type ProgressJobs struct {
	mu         sync.Mutex
	jobs       map[string]*EventQueue
	finishedAt map[string]time.Time
	now        func() time.Time
	ttl        time.Duration
}

// NewProgressJobs 造一张任务表（`ttl` ≤ 0 用参考实现的 600s；`now` 为 nil → `time.Now`）。
func NewProgressJobs(now func() time.Time, ttl time.Duration) *ProgressJobs {
	if now == nil {
		now = time.Now
	}
	if ttl <= 0 {
		ttl = 600 * time.Second
	}
	return &ProgressJobs{jobs: map[string]*EventQueue{}, finishedAt: map[string]time.Time{},
		now: now, ttl: ttl}
}

// Start 起一个后台任务：`work` 在 goroutine 里跑，结束后推 `job_done` / `job_error`。
// 返回 `job_id`（`j` + 10 位十六进制 —— 与参考实现的 `j{uuid4().hex[:10]}` 同形）。
//
// **调用方负责把闸门结论先推成帧**（`GateAudit`）：`work` 只有在闸门开着时才该做真动作。
func (j *ProgressJobs) Start(work func(progress func(string)) (any, error)) string {
	queue := NewEventQueue()
	jobID := "j" + randomHex(10)
	j.mu.Lock()
	j.jobs[jobID] = queue
	j.pruneLocked()
	j.mu.Unlock()
	go func() {
		// 兜住 panic：`work` 是调用方给的（生产是 `web.SelfcheckWork` → `selfcheck.RunSelfCheck`），
		// 而 `selfcheck` 的装配守卫在缺注入点时**故意 panic**。没有这一层，一次装配错误
		// 会把整个引擎进程带走 —— 正在跑的其它会话、SSE 流全断（`runSessionSafely` 兜的
		// 是会话那条路，兜不到这里）。兜住之后最坏是这一个任务回 `job_error`。
		defer func() {
			if recovered := recover(); recovered != nil {
				queue.Fail(fmt.Errorf("自检任务内部错误终止：%v", recovered))
				j.mu.Lock()
				j.finishedAt[jobID] = j.now()
				j.mu.Unlock()
			}
		}()
		result, err := work(queue.Progress)
		if err != nil {
			queue.Fail(err)
		} else {
			queue.Finish(result)
		}
		j.mu.Lock()
		j.finishedAt[jobID] = j.now()
		j.mu.Unlock()
	}()
	return jobID
}

// Lookup 取一个任务的事件流（没有 → `(nil, false)` → 404「自检任务不存在」）。
func (j *ProgressJobs) Lookup(jobID string) (*EventQueue, bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	queue, ok := j.jobs[jobID]
	return queue, ok
}

// Adopt 把一个**已经存在的**队列挂到指定 id 下（不跑 `work`）。
//
// 用途有两处，都是真实需求：① 装配方要把"别处已经在跑的队列"接进任务表；
// ② 单测/验收要预置**确定性的帧序列**（先填队列 + `Close()`，再打请求 —— 这样帧、
// 补发、心跳都是确定的，不会和后台 goroutine 抢）。生产的正常路径是 `Start`。
func (j *ProgressJobs) Adopt(jobID string, queue *EventQueue) {
	if queue == nil {
		return
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	j.jobs[jobID] = queue
}

// pruneLocked 回收"完成且超过 TTL"的临时会话（对应参考实现的 `_prune_jobs()`）。
func (j *ProgressJobs) pruneLocked() {
	for jobID, queue := range j.jobs {
		if !queue.Done() {
			continue
		}
		if finished, ok := j.finishedAt[jobID]; ok && j.now().Sub(finished) > j.ttl {
			delete(j.jobs, jobID)
			delete(j.finishedAt, jobID)
		}
	}
}

// ── 小工具 ─────────────────────────────────────────────────────────────────────

func randomHex(count int) string {
	buffer := make([]byte, (count+1)/2)
	if _, err := rand.Read(buffer); err != nil {
		return strings.Repeat("0", count)
	}
	return hex.EncodeToString(buffer)[:count]
}

func mustGet(obj *pyjson.Object, key string) any {
	if obj == nil {
		return nil
	}
	value, _ := obj.Get(key)
	return value
}
