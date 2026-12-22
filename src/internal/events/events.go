// Package events 是**与 UI 无关的事件总线**（行为等价迁移自 src/deployfix/core/events.py）。
//
// CLI 与 Web 薄层作为订阅者挂载；核心只 `Emit`，不感知展示层。语义上有三点是**契约**：
//
//  1. **派发用快照**：`Emit` 遍历的是订阅者列表的**副本**（对应 Python 的 `list(self._subscribers)`）——
//     订阅者在回调里退订自己或别人，**不影响本轮**已经开始的派发；
//  2. **顺序 = 订阅顺序**，重复订阅就重复收到；
//  3. 订阅者抛错**向上传播**（Python 侧没有 try/except）——调用方自己决定要不要吞。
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

// NewEvent 构造事件（payload 为 nil 时给空对象 —— 对应 Python 的 `field(default_factory=dict)`）。
func NewEvent(kind string, payload *pyjson.Object) Event {
	if payload == nil {
		payload = pyjson.NewObject()
	}
	return Event{Type: kind, Payload: payload}
}

// Subscriber 是订阅者函数。
type Subscriber func(Event)

// Bus 是事件总线（并发安全：订阅/退订/派发都在同一把锁下取快照）。
//
// Python 侧没有锁 —— 但因为 Python 的 agent 循环是单线程的，加锁是**实现细节**，不改语义。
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
	b.ids = append(b.ids, 0) // 与 subscribers 保持**同下标**：匿名订阅者的 id 记 0（永不匹配）
}

// Unsubscribe 退订**第一个**匹配的订阅者（对应 Python 的 `list.remove`：没有则静默）。
//
// 匹配按函数**代码指针**（Go 的 func 不能比相等）：同一处闭包多次订阅时，
// 建议改用 `SubscribeID`/`UnsubscribeID`，避免退掉"另一个同源闭包"。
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

// removeAt 从两条平行切片里删同一个下标（**必须同时删**，否则 id 与订阅者会错位：
// 混用 Subscribe 与 SubscribeID 时，退订会退掉别人）。
func (b *Bus) removeAt(i int) {
	b.subscribers = append(b.subscribers[:i], b.subscribers[i+1:]...)
	b.ids = append(b.ids[:i], b.ids[i+1:]...)
}

// Emit 派发事件：对订阅者列表的**快照**逐个调用（顺序 = 订阅顺序）。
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
