package panel

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// SourceStatus describes the actual file feeding the panel.
type SourceStatus struct {
	Configured bool   `json:"configured"`
	State      string `json:"state"`
	Message    string `json:"message"`
	Path       string `json:"path,omitempty"`
	Loaded     int    `json:"loaded"`
	SHA256     string `json:"sha256,omitempty"`
}

// Snapshot is the immutable initial SSE replay plus the source that produced it.
type Snapshot struct {
	Events  []Event
	Status  SourceStatus
	Digest  string
	Size    int64
	ModTime time.Time
	path    string
	offset  int64
}

// Follow tails a reviewed JSONL source for tests and callers that need one
// connection. Server.Serve subscribes each SSE client to WatchAppends instead.
func (snapshot Snapshot) Follow(ctx context.Context) <-chan Event {
	if snapshot.path == "" {
		out := make(chan Event)
		close(out)
		return out
	}
	return snapshot.WatchAppends(ctx).Subscribe().Events()
}

// WatchAppends starts the single reader for a JSONL source. Feed its result
// into AppendWatcher.Subscribe and use one subscription per SSE client.
func (snapshot Snapshot) WatchAppends(ctx context.Context) *AppendWatcher {
	watcher := newAppendWatcher(ctx, snapshot)
	watcher.start(snapshot)
	return watcher
}

type AppendWatcher struct {
	ctx         context.Context
	done        chan struct{}
	once        sync.Once
	mu          sync.Mutex
	subscribers map[uint64]*appendSubscriber
	nextSubID   uint64
}

type appendSubscriber struct {
	events  chan Event
	mu      sync.Mutex
	pending []Event
	wake    chan struct{}
	done    chan struct{}
	close   sync.Once
}

func newAppendWatcher(ctx context.Context, snapshot Snapshot) *AppendWatcher {
	return &AppendWatcher{
		ctx:         ctx,
		done:        make(chan struct{}),
		subscribers: make(map[uint64]*appendSubscriber),
	}
}

func (watcher *AppendWatcher) start(snapshot Snapshot) {
	if snapshot.path == "" {
		watcher.closeSubscribers()
		return
	}
	known := make(map[string]bool, len(snapshot.Events))
	lastSequence := 0
	initialLastSequence := 0
	for _, event := range snapshot.Events {
		known[eventIdentity(event)] = true
		if event.Seq > lastSequence {
			lastSequence = event.Seq
		}
	}
	initialLastSequence = lastSequence
	go func() {
		defer watcher.closeSubscribers()
		ticker := time.NewTicker(150 * time.Millisecond)
		defer ticker.Stop()
		offset := snapshot.offset
		for {
			select {
			case <-watcher.ctx.Done():
				return
			case <-ticker.C:
			}
			info, err := os.Stat(snapshot.path)
			if err != nil {
				continue
			}
			if info.Size() < offset {
				// Restoring a reviewed source removes the temporary append.
				// Rewind so a later real append is not blocked forever.
				offset = info.Size()
				for identity := range known {
					delete(known, identity)
				}
				for _, event := range snapshot.Events {
					known[eventIdentity(event)] = true
				}
				lastSequence = initialLastSequence
				continue
			}
			remain := info.Size() - offset
			if remain > 8*1024*1024 {
				remain = 8 * 1024 * 1024
			}
			if remain <= 0 {
				continue
			}
			file, err := os.Open(snapshot.path)
			if err != nil {
				continue
			}
			if _, err := file.Seek(offset, io.SeekStart); err != nil {
				_ = file.Close()
				continue
			}
			lines := bufio.NewReader(io.LimitReader(file, remain))
			for {
				line, err := lines.ReadString('\n')
				if err != nil {
					// Read a partially written line only after its newline exists.
					break
				}
				offset += int64(len(line))
				trimmed := bytes.TrimSpace([]byte(line))
				if len(trimmed) == 0 {
					continue
				}
				var row map[string]any
				if err := json.Unmarshal(trimmed, &row); err != nil {
					continue
				}
				event, err := eventFromMap(row)
				if err != nil || event.Agent == "" || event.Action == "" {
					continue
				}
				if known[eventIdentity(event)] || event.Seq <= lastSequence {
					continue
				}
				known[eventIdentity(event)] = true
				lastSequence = event.Seq
				watcher.publish(event)
			}
			_ = file.Close()
		}
	}()
}

func (watcher *AppendWatcher) publish(event Event) {
	watcher.mu.Lock()
	if len(watcher.subscribers) == 0 {
		watcher.mu.Unlock()
		return
	}
	for _, subscriber := range watcher.subscribers {
		select {
		case <-subscriber.done:
			continue
		default:
		}
		subscriber.pending = append(subscriber.pending, event)
		select {
		case subscriber.wake <- struct{}{}:
		default:
		}
	}
	watcher.mu.Unlock()
}

func (subscriber *appendSubscriber) deliver(ctx context.Context) {
	var delay time.Duration
	for {
		subscriber.wakeup()
		subscriber.mu.Lock()
		pending := len(subscriber.pending)
		subscriber.mu.Unlock()
		if pending > 0 {
			delay = min(2*delay+10*time.Millisecond, 500*time.Millisecond)
		} else {
			delay = 150 * time.Millisecond
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-subscriber.done:
			timer.Stop()
			return
		case <-subscriber.wake:
			timer.Stop()
		case <-timer.C:
		}
	}
}

func (subscriber *appendSubscriber) wakeup() {
	for {
		select {
		case <-subscriber.done:
			return
		default:
		}
		subscriber.mu.Lock()
		if len(subscriber.pending) == 0 {
			subscriber.mu.Unlock()
			return
		}
		event := subscriber.pending[0]
		subscriber.pending = subscriber.pending[1:]
		subscriber.mu.Unlock()
		select {
		case subscriber.events <- event:
		case <-subscriber.done:
			return
		}
	}
}

// Subscription is a per-connection fan-out queue. Closing it must not stop the
// shared source watcher or any other open browser tab.
type Subscription struct {
	events      <-chan Event
	unsubscribe func()
}

func (subscription *Subscription) Events() <-chan Event {
	return subscription.events
}

func (watcher *AppendWatcher) Subscribe() *Subscription {
	out := &appendSubscriber{
		events: make(chan Event),
		wake:   make(chan struct{}, 1),
		done:   make(chan struct{}),
	}
	watcher.mu.Lock()
	select {
	case <-watcher.done:
		out.close.Do(func() { close(out.done) })
	default:
		watcher.nextSubID++
		id := watcher.nextSubID
		watcher.subscribers[id] = out
		watcher.mu.Unlock()
		go out.deliver(watcher.ctx)
		return &Subscription{
			events: out.events,
			unsubscribe: func() {
				removed := false
				out.close.Do(func() {
					watcher.mu.Lock()
					if _, found := watcher.subscribers[id]; found {
						delete(watcher.subscribers, id)
						removed = true
					}
					watcher.mu.Unlock()
					if removed {
						close(out.done)
					}
				})
			},
		}
	}
	watcher.mu.Unlock()
	return &Subscription{events: out.events, unsubscribe: func() {}}
}

func (subscription *Subscription) Close() {
	subscription.unsubscribe()
}

func (watcher *AppendWatcher) closeSubscribers() {
	watcher.once.Do(func() {
		watcher.mu.Lock()
		defer watcher.mu.Unlock()
		close(watcher.done)
		for id, subscriber := range watcher.subscribers {
			subscriber.close.Do(func() { close(subscriber.done) })
			delete(watcher.subscribers, id)
		}
	})
}

func eventIdentity(event Event) string {
	return fmt.Sprintf("%d\x00%d\x00%s", event.Seq, event.TS, event.Agent)
}

// ReadEvents reads a recorded event source. JSONL has one event per line;
// a JSON array holds events; eval output yields its newest recorded scenario.
func ReadEvents(path string) (Snapshot, error) {
	info, err := os.Stat(path)
	if err != nil {
		return Snapshot{}, fmt.Errorf("读取事件源 %s: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return Snapshot{}, fmt.Errorf("事件源不是普通文件: %s", path)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return Snapshot{}, fmt.Errorf("读取事件源 %s: %w", path, err)
	}
	events, err := decodeEvents(raw)
	if err != nil {
		return Snapshot{}, fmt.Errorf("事件源 %s: %w", path, err)
	}
	sum := sha256.Sum256(raw)
	digest := hex.EncodeToString(sum[:])
	absolute, err := filepath.Abs(path)
	if err != nil {
		absolute = path
	}
	return Snapshot{
		Events: events,
		Status: SourceStatus{
			Configured: true,
			State:      "ready",
			Message:    "已加载真实记录",
			Path:       absolute,
			Loaded:     len(events),
			SHA256:     digest,
		},
		Digest:  digest,
		Size:    int64(len(raw)),
		ModTime: info.ModTime(),
		path:    path,
		offset:  int64(len(raw)),
	}, nil
}

func decodeEvents(raw []byte) ([]Event, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return []Event{}, nil
	}
	if trimmed[0] == '[' {
		var events []Event
		if err := json.Unmarshal(trimmed, &events); err == nil {
			return normalizeEvents(events)
		}
		var rows []map[string]any
		if err := json.Unmarshal(trimmed, &rows); err != nil {
			return nil, fmt.Errorf("不是合法的事件数组: %w", err)
		}
		for index, row := range rows {
			event, err := eventFromMap(row)
			if err != nil {
				return nil, fmt.Errorf("第 %d 项: %w", index+1, err)
			}
			events = append(events, event)
		}
		return normalizeEvents(events)
	}
	if trimmed[0] == '{' {
		var payload map[string]any
		if err := json.Unmarshal(trimmed, &payload); err != nil {
			// A stream of JSONL lines cannot be unmarshaled as one object.
			// Let the line decoder report the exact malformed line.
			return decodeJSONLines(raw)
		}
		results, _ := payload["results"].([]any)
		if results == nil {
			results, _ = payload["runs"].([]any)
		}
		if results != nil {
			steps, scenario, err := newestRecordedSteps(results)
			if err != nil {
				return nil, err
			}
			events, err := EventsFromSteps(steps)
			if err != nil {
				return nil, err
			}
			for index := range events {
				if events[index].Scenario == "" {
					events[index].Scenario = scenario
				}
			}
			return events, nil
		}
		if steps, ok := payload["steps"].([]any); ok {
			return EventsFromSteps(steps)
		}
		event, err := eventFromMap(payload)
		if err != nil {
			return nil, err
		}
		return []Event{event}, nil
	}
	events, err := decodeJSONLines(raw)
	if err != nil {
		return nil, err
	}
	return normalizeEvents(events)
}

func decodeJSONLines(raw []byte) ([]Event, error) {
	var events []Event
	scanner := bufio.NewScanner(bytes.NewReader(raw))
	scanner.Buffer(make([]byte, 64*1024), 2*1024*1024)
	for line := 1; scanner.Scan(); line++ {
		text := strings.TrimSpace(scanner.Text())
		if text == "" {
			continue
		}
		var row map[string]any
		if err := json.Unmarshal([]byte(text), &row); err != nil {
			return nil, fmt.Errorf("第 %d 行不是合法 JSON: %w", line, err)
		}
		event, err := eventFromMap(row)
		if err != nil {
			return nil, fmt.Errorf("第 %d 行: %w", line, err)
		}
		events = append(events, event)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("读取 JSONL: %w", err)
	}
	return events, nil
}

func newestRecordedSteps(results []any) ([]any, string, error) {
	var selected map[string]any
	for _, raw := range results {
		result, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		steps, _ := result["steps"].([]any)
		if len(steps) == 0 {
			continue
		}
		selected = result
	}
	if selected == nil {
		return nil, "", errors.New("结果文件没有逐次 steps；未用 eval 汇总字段伪造面板事件")
	}
	steps, _ := selected["steps"].([]any)
	return steps, stringValue(selected["scenario"]), nil
}

// EventsFromSteps only maps concrete timestamps and sequence numbers from the
// executioner. It refuses rows lacking the required fields.
func EventsFromSteps(steps []any) ([]Event, error) {
	events := make([]Event, 0, len(steps))
	for index, raw := range steps {
		step, ok := raw.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("步骤 %d 不是对象", index+1)
		}
		event, err := eventFromMap(step)
		if err != nil {
			return nil, fmt.Errorf("步骤 %d: %w", index+1, err)
		}
		if event.Seq <= 0 || event.TS <= 0 || event.Agent == "" ||
			event.Action == "" || !HasReason("reason="+event.Reason) {
			return nil, fmt.Errorf("步骤 %d 缺少 seq/ts/agent/action/reason: %#v", index+1, event)
		}
		events = append(events, event)
	}
	return normalizeEvents(events)
}

func eventFromMap(row map[string]any) (Event, error) {
	if row == nil {
		return Event{}, errors.New("事件必须是对象")
	}
	seq, _ := intValue(row["seq"])
	ts := int64Value(row["ts"])
	if ts == 0 {
		ts = int64Value(row["started_ms"])
	}
	handoff, _ := row["handoff_to"].(string)
	if value, present := row["handoff_to"]; present && value != nil {
		if _, ok := value.(string); !ok {
			return Event{}, errors.New("handoff_to 必须是字符串或 null")
		}
	}
	return Event{
		Seq:       seq,
		TS:        ts,
		Agent:     stringValue(row["agent"]),
		Action:    stringValue(row["action"]),
		HandoffTo: handoff,
		Reason:    stringValue(row["reason"]),
		Scenario:  stringValue(row["scenario"]),
	}, nil
}

func normalizeEvents(events []Event) ([]Event, error) {
	if events == nil {
		return []Event{}, nil
	}
	sort.SliceStable(events, func(i, j int) bool {
		if events[i].Seq == events[j].Seq {
			return events[i].TS < events[j].TS
		}
		return events[i].Seq < events[j].Seq
	})
	for index, event := range events {
		if event.Agent == "" || event.Action == "" {
			return nil, fmt.Errorf("第 %d 条缺少 agent 或 action", index+1)
		}
	}
	return events, nil
}

func intValue(value any) (int, bool) {
	switch typed := value.(type) {
	case float64:
		if typed != float64(int(typed)) {
			return 0, false
		}
		return int(typed), true
	case int:
		return typed, true
	case json.Number:
		n, err := typed.Int64()
		return int(n), err == nil
	default:
		return 0, false
	}
}

func int64Value(value any) int64 {
	switch typed := value.(type) {
	case float64:
		return int64(typed)
	case int64:
		return typed
	case int:
		return int64(typed)
	case json.Number:
		n, _ := typed.Int64()
		return n
	default:
		return 0
	}
}

func stringValue(value any) string {
	text, _ := value.(string)
	return strings.TrimSpace(text)
}
