package events_test

import (
	"strings"
	"testing"

	"deployfix/src/internal/events"
	"deployfix/src/internal/pyjson"
)

// 金标覆盖行为；这里补**并发**与 id 退订（Go 侧补充接口，Python 没有）。

func TestEmitIsConcurrencySafe(t *testing.T) {
	bus := events.NewBus()
	var mu chan struct{} = make(chan struct{}, 1)
	mu <- struct{}{}
	counter := 0
	for i := 0; i < 4; i++ {
		bus.Subscribe(func(events.Event) {
			<-mu
			counter++
			mu <- struct{}{}
		})
	}
	done := make(chan struct{})
	for i := 0; i < 8; i++ {
		go func() {
			bus.Emit(events.NewEvent("ping", nil))
			done <- struct{}{}
		}()
	}
	for i := 0; i < 8; i++ {
		<-done
	}
	if counter != 32 {
		t.Fatalf("并发派发丢了事件：拿到 %d，期望 32", counter)
	}
}

func TestSubscribeDuringEmitIsRaceFree(t *testing.T) {
	bus := events.NewBus()
	bus.Subscribe(func(events.Event) {
		bus.Subscribe(func(events.Event) {})
		bus.Unsubscribe(nil)
	})
	for i := 0; i < 20; i++ {
		bus.Emit(events.NewEvent("grow", nil))
	}
	if got := bus.Count(); got != 1+20 {
		t.Fatalf("订阅数不对：%d（期望 21）", got)
	}
}

func TestSubscribeIDAndUnsubscribeID(t *testing.T) {
	bus := events.NewBus()
	calls := 0
	id1 := bus.SubscribeID(func(events.Event) { calls++ })
	id2 := bus.SubscribeID(func(events.Event) { calls += 10 })
	bus.UnsubscribeID(id1)
	bus.Emit(events.NewEvent("x", nil))
	if calls != 10 {
		t.Fatalf("按 id 退订没生效：calls=%d（期望 10）", calls)
	}
	bus.UnsubscribeID(id2)
	bus.Emit(events.NewEvent("x", nil))
	if calls != 10 {
		t.Fatalf("退订后不该再收到：calls=%d", calls)
	}
	bus.UnsubscribeID(99999) // 不存在 → 静默
}

// 混用两个接口时，id 与订阅者必须始终同下标 —— 否则按 id 退订会退掉**别人**
// （这是初版实现的真错：`Unsubscribe`/`Subscribe` 只动了一条切片，`ids` 与 `subscribers` 错位）。
func TestMixedSubscribeAndIDStaysAligned(t *testing.T) {
	bus := events.NewBus()
	var log []string
	bus.Subscribe(func(events.Event) { log = append(log, "anon1") })
	id := bus.SubscribeID(func(events.Event) { log = append(log, "target") })
	bus.Subscribe(func(events.Event) { log = append(log, "anon2") })

	bus.Emit(events.NewEvent("x", nil))
	if strings.Join(log, ",") != "anon1,target,anon2" {
		t.Fatalf("订阅顺序不对：%v", log)
	}

	bus.UnsubscribeID(id)
	log = nil
	bus.Emit(events.NewEvent("x", nil))
	if strings.Join(log, ",") != "anon1,anon2" {
		t.Fatalf("按 id 退订退错了人：%v（期望 anon1,anon2）", log)
	}
	if got := bus.Count(); got != 2 {
		t.Fatalf("退订后订阅数不对：%d（期望 2）", got)
	}

	// 反向也要同下标：先按 id 退订**中间**那个，再按代码指针退订后面那个。
	bus2 := events.NewBus()
	var log2 []string
	first := func(events.Event) { log2 = append(log2, "fn") }
	id2 := bus2.SubscribeID(func(events.Event) { log2 = append(log2, "doomed") })
	bus2.Subscribe(first)
	bus2.UnsubscribeID(id2)
	bus2.Emit(events.NewEvent("x", nil))
	if strings.Join(log2, ",") != "fn" {
		t.Fatalf("退订中间那个之后派发不对：%v", log2)
	}
	bus2.Unsubscribe(first)
	if bus2.Count() != 0 {
		t.Fatalf("两条接口混用后 Count 不对：%d", bus2.Count())
	}
}

func TestNewEventDefaultsToEmptyPayload(t *testing.T) {
	event := events.NewEvent("state_changed", nil)
	if event.Payload == nil || event.Payload.Len() != 0 {
		t.Fatalf("payload 应当是空对象（不是 nil）：%+v", event.Payload)
	}
	event = events.NewEvent("log", pyjson.NewObjectFrom(pyjson.F("msg", "hi")))
	if event.Payload.Len() != 1 {
		t.Fatalf("payload 没带上：%+v", event.Payload)
	}
}

func TestNilSubscriberIsIgnored(t *testing.T) {
	bus := events.NewBus()
	bus.Subscribe(nil)
	bus.Unsubscribe(nil)
	if bus.Count() != 0 {
		t.Fatalf("nil 订阅者不该被登记：%d", bus.Count())
	}
	bus.Emit(events.NewEvent("x", nil)) // 不该 panic
}
