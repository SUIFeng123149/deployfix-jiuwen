package httpapi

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

var SSEHeartbeat = 10 * time.Second

const HeartbeatFrame = "data: {\"type\":\"_hb\",\"seq\":0}\n\n"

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

func (q *EventQueue) notify() {
	close(q.ch)
	q.ch = make(chan struct{})
}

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

func (q *EventQueue) Finish(result any) {
	q.Push("job_done", pyjson.NewObjectFrom(
		pyjson.F("result", result), pyjson.F("transient", true)))
	q.Close()
}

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

// GateSpec 一道闸门：环境变量名 + 这是哪一步（给用户看的）。
type GateSpec struct {
	Env  string
	What string
}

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

type ProgressJobs struct {
	mu         sync.Mutex
	jobs       map[string]*EventQueue
	finishedAt map[string]time.Time
	now        func() time.Time
	ttl        time.Duration
}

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

func (j *ProgressJobs) Start(work func(progress func(string)) (any, error)) string {
	queue := NewEventQueue()
	jobID := "j" + randomHex(10)
	j.mu.Lock()
	j.jobs[jobID] = queue
	j.pruneLocked()
	j.mu.Unlock()
	go func() {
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

func (j *ProgressJobs) Lookup(jobID string) (*EventQueue, bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	queue, ok := j.jobs[jobID]
	return queue, ok
}

func (j *ProgressJobs) Adopt(jobID string, queue *EventQueue) {
	if queue == nil {
		return
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	j.jobs[jobID] = queue
}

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
