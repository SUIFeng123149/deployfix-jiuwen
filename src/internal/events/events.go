package events

import (
	"reflect"
	"sync"

	"deployfix/src/internal/pyjson"
)

// Event 是一条事件：`type` 决定展示方式，`payload` 是给订阅者的数据。
// 用保序对象（`*pyjson.Object`）而不是 map：payload 直接进 SSE 帧，键序是可见的。
type Event struct {
	Type    string
	Payload *pyjson.Object
}

func NewEvent(kind string, payload *pyjson.Object) Event {
	if payload == nil {
		payload = pyjson.NewObject()
	}
	return Event{Type: kind, Payload: payload}
}

// Subscriber 是订阅者函数。
type Subscriber func(Event)

type Bus struct {
	mu          sync.Mutex
	subscribers []Subscriber
	ids         []uint64
	nextID      uint64
}

// NewBus 建一条空总线。
func NewBus() *Bus { return &Bus{} }

// Subscribe 追加订阅者（重复订阅就会重复收到）。
func (b *Bus) Subscribe(fn Subscriber) {
	if fn == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.subscribers = append(b.subscribers, fn)
	b.ids = append(b.ids, 0)
}

func (b *Bus) Unsubscribe(fn Subscriber) {
	if fn == nil {
		return
	}
	target := reflect.ValueOf(fn).Pointer()
	b.mu.Lock()
	defer b.mu.Unlock()
	for i, existing := range b.subscribers {
		if reflect.ValueOf(existing).Pointer() == target {
			b.removeAt(i)
			return
		}
	}
}

// SubscribeID 返回一个可用于精确退订的 id（Go 的补充接口，Python 不需要）。
func (b *Bus) SubscribeID(fn Subscriber) uint64 {
	if fn == nil {
		return 0
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.nextID++
	b.subscribers = append(b.subscribers, fn)
	b.ids = append(b.ids, b.nextID)
	return b.nextID
}

// UnsubscribeID 按 id 退订（找不到就静默）。
func (b *Bus) UnsubscribeID(id uint64) {
	if id == 0 {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for i, existing := range b.ids {
		if existing == id {
			b.removeAt(i)
			return
		}
	}
}

func (b *Bus) removeAt(i int) {
	b.subscribers = append(b.subscribers[:i], b.subscribers[i+1:]...)
	b.ids = append(b.ids[:i], b.ids[i+1:]...)
}

func (b *Bus) Emit(event Event) {
	b.mu.Lock()
	snapshot := make([]Subscriber, len(b.subscribers))
	copy(snapshot, b.subscribers)
	b.mu.Unlock()
	for _, fn := range snapshot {
		fn(event)
	}
}

// Count 返回当前订阅者数（诊断/测试用；Python 侧没有这个方法，纯补充）。
func (b *Bus) Count() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.subscribers)
}
