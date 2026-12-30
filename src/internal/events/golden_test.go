package events_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"deployfix/src/internal/events"
	"deployfix/src/internal/golden"
	"deployfix/src/internal/pyjson"
)

// 事件总线金标对账（阶段二）：脚本化场景 → 同一份日志。
// 钉住的是三条语义：**顺序 = 订阅顺序**（重复订阅收两次）、**派发用快照**（回调里退订/订阅不影响本轮）、
// **订阅者错误向上传播**（后面的 handler 不再被调用）。
func TestGoldenEvents(t *testing.T) {
	cases, expected, err := golden.Load("events")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}

	for _, item := range golden.Arr(cases, "scenarios") {
		c := golden.Obj(item)
		id := golden.Str(c, "id")
		want := mustRecord(t, expected, "scenario", id)
		t.Run(id, func(t *testing.T) {
			scenario := newScenario()
			ops := golden.Arr(c, "ops")
			var emitErr error
			for _, raw := range ops {
				op := golden.Obj(raw)
				switch golden.Str(op, "op") {
				case "subscribe":
					scenario.subscribe(golden.Str(op, "handler"),
						golden.Str(op, "on_event"), golden.Str(op, "record"))
				case "unsubscribe":
					scenario.unsubscribe(golden.Str(op, "handler"))
				case "emit":
					event := events.NewEvent(golden.Str(op, "type"), objectOrNil(golden.Value(op, "payload")))
					if err := scenario.emit(event); err != nil {
						emitErr = err
					}
				default:
					t.Fatalf("未知 op：%s", golden.Str(op, "op"))
				}
			}

			wantLog := golden.StrList(want, "log")
			if strings.Join(scenario.log, "|") != strings.Join(wantLog, "|") {
				t.Errorf("日志不一致\n  参考: %v\n  Go  : %v", wantLog, scenario.log)
			}
			hasWantErr := golden.Value(want, "error") != nil
			if hasWantErr && emitErr == nil {
				t.Error("参考实现这条场景里抛错了，Go 没有")
			}
			if !hasWantErr && emitErr != nil {
				t.Errorf("参考实现这条场景没抛错，Go 抛了：%v", emitErr)
			}
		})
	}
}

// scenario 是金标场景的"剧本执行器"（与 regen.py 的 Scenario 一一对应）。
type scenario struct {
	bus      *events.Bus
	log      []string
	handlers map[string]events.Subscriber
	ids      map[string][]uint64
}

func newScenario() *scenario {
	return &scenario{bus: events.NewBus(), handlers: map[string]events.Subscriber{},
		ids: map[string][]uint64{}}
}

func (s *scenario) makeHandler(name, onEvent, record string) events.Subscriber {
	return func(event events.Event) {
		if name == "boom" {
			s.log = append(s.log, name+":"+event.Type)
			panic(errors.New("handler boom")) // 对应 Python 的 RuntimeError
		}
		if record == "payload_keys" {
			s.log = append(s.log, fmt.Sprintf("%s:%s:%s", name, event.Type,
				strings.Join(objectKeys(event.Payload), ",")))
			return
		}
		s.log = append(s.log, name+":"+event.Type)
		if onEvent == "" {
			return
		}
		action, target, _ := strings.Cut(onEvent, ":")
		switch action {
		case "unsubscribe":
			s.unsubscribe(target)
		case "subscribe":
			if _, ok := s.handlers[target]; !ok {
				s.handlers[target] = s.makeHandler(target, "", "")
			}
			s.bus.Subscribe(s.handlers[target])
		}
	}
}

func (s *scenario) handlerFor(name string) events.Subscriber {
	if fn, ok := s.handlers[name]; ok {
		return fn
	}
	fn := s.makeHandler(name, "", "")
	s.handlers[name] = fn
	return fn
}

func (s *scenario) subscribe(name, onEvent, record string) {
	fn := s.makeHandler(name, onEvent, record)
	s.handlers[name] = fn
	s.ids[name] = append(s.ids[name], s.bus.SubscribeID(fn))
}

func (s *scenario) unsubscribe(name string) {
	ids := s.ids[name]
	if len(ids) == 0 {
		// The reference removes by handler identity; Go funcs from the same
		// closure body share a code pointer, so this harness uses the exact
		// subscription ids to preserve the same unsubscribe semantics.
		return
	}
	s.bus.UnsubscribeID(ids[0])
	s.ids[name] = ids[1:]
}

// emit 调用总线，并把 panic 转成普通错误（Python 侧是异常；这里只关心"有没有抛"）。
func (s *scenario) emit(event events.Event) (err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			switch value := recovered.(type) {
			case error:
				err = value
			default:
				err = fmt.Errorf("%v", value)
			}
		}
	}()
	s.bus.Emit(event)
	return nil
}

func objectKeys(obj *pyjson.Object) []string {
	if obj == nil {
		return nil
	}
	keys := make([]string, 0, obj.Len())
	for _, f := range obj.Fields() {
		keys = append(keys, f.Key)
	}
	return keys
}

func objectOrNil(value any) *pyjson.Object {
	obj, _ := value.(*pyjson.Object)
	return obj
}

func mustRecord(t *testing.T, expected *pyjson.Object, group, id string) *pyjson.Object {
	t.Helper()
	groupObj := golden.Obj(golden.Value(expected, group))
	if groupObj == nil {
		t.Fatalf("expected.json 里没有分组 %q", group)
	}
	record := golden.Obj(golden.Value(groupObj, id))
	if record == nil {
		t.Fatalf("expected.json 的 %s 里没有用例 %q", group, id)
	}
	return record
}
