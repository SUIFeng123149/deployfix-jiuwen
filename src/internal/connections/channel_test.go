package connections_test

import (
	"encoding/json"
	"sort"
	"strings"

	"deployfix/src/internal/connections"
	"deployfix/src/internal/golden"
	"deployfix/src/internal/pyjson"
)

// fakeAgentChannel 协议通道的替身：按 `responses` 脚本应答，记录 `call`，可换审批策略。
//
// 与 regen 的 `FakeAgentChannel` 一一对应（`capabilities` 来自 case 的 `capabilities`）。
type fakeAgentChannel struct {
	spec         *pyjson.Object
	calls        *[]any
	responses    []map[string]any
	capabilities map[string]any
	onApproval   func(map[string]any) bool
}

func newFakeChannel(c *pyjson.Object, calls *[]any) *fakeAgentChannel {
	return newFakeChannelSpec(c, calls, nil)
}

// newFakeChannelSpec 允许覆盖能力表（`collect` 组的每台目标各有自己的能力表）。
func newFakeChannelSpec(c *pyjson.Object, calls *[]any, spec *pyjson.Object) *fakeAgentChannel {
	channel := &fakeAgentChannel{spec: c, calls: calls}
	for _, item := range golden.Arr(c, "responses") {
		channel.responses = append(channel.responses, asMap(golden.Obj(item)))
	}
	source := c
	if spec != nil {
		source = spec
	}
	channel.capabilities = asMap(golden.Obj(golden.Value(source, "capabilities")))
	channel.onApproval = func(map[string]any) bool { return false }
	return channel
}

func (f *fakeAgentChannel) Call(method string, params *pyjson.Object) (map[string]any, error) {
	*f.calls = append(*f.calls, map[string]any{"method": method, "params": asMap(params)})
	if len(f.responses) == 0 {
		return nil, &plainError{Message: "远端通道已关闭（金标：应答脚本用完了）"}
	}
	entry := f.responses[0]
	f.responses = f.responses[1:]
	if text := golden.Str(objOf(entry), "error"); text != "" {
		return nil, &plainError{Message: text}
	}
	return asMap(golden.Obj(golden.Value(objOf(entry), "result"))), nil
}

// objOf 把 `map[string]any` 折成保序对象（金标读取用）。
func objOf(frame map[string]any) *pyjson.Object {
	keys := make([]string, 0, len(frame))
	for key := range frame {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	fields := make([]pyjson.Field, 0, len(keys))
	for _, key := range keys {
		fields = append(fields, pyjson.F(key, frame[key]))
	}
	return pyjson.NewObjectFrom(fields...)
}

func (f *fakeAgentChannel) CapabilitiesMap() map[string]any { return f.capabilities }

func (f *fakeAgentChannel) SetOnApproval(policy func(map[string]any) bool) {
	if policy != nil {
		f.onApproval = policy
	}
}

func (f *fakeAgentChannel) Close() int { return int(golden.Int(f.spec, "exit_code")) }

// channelApproval 问一次当前挂在通道上的审批策略（`on_approval` 的返回值）。
func channelApproval(channel connections.Channel, c *pyjson.Object) bool {
	fake, ok := channel.(*fakeAgentChannel)
	if !ok {
		return false
	}
	return fake.onApproval(asMap(golden.Obj(golden.Value(c, "approval_params"))))
}

// attemptsOf 读 `attempts`（缺省由调用方给）。
func attemptsOf(c *pyjson.Object, fallback int) int {
	if !golden.Has(c, "attempts") {
		return fallback
	}
	return int(golden.Int(c, "attempts"))
}

// backoffOf 读 `backoff`（浮点；金标装载给的是 `json.Number`）。
func backoffOf(c *pyjson.Object, fallback float64) float64 {
	value, ok := c.Get("backoff")
	if !ok {
		return fallback
	}
	switch item := value.(type) {
	case float64:
		return item
	case int64:
		return float64(item)
	case json.Number:
		parsed, err := item.Float64()
		if err != nil {
			return fallback
		}
		return parsed
	case string:
		parsed := 0.0
		if _, err := fmtSscan(item, &parsed); err != nil {
			return fallback
		}
		return parsed
	}
	return fallback
}

// remoteNames 读 `remote_names`（缺省 → nil = 不过滤）。
func remoteNames(c *pyjson.Object) []string {
	if !golden.Has(c, "remote_names") {
		return nil
	}
	return golden.StrList(c, "remote_names")
}

// fmtSscan 把字符串转成浮点（`backoff` 在金标里可能是 JSON 数字或字符串）。
func fmtSscan(text string, out *float64) (int, error) {
	trimmed := strings.TrimSpace(text)
	value := 0.0
	scale := 0.0
	seen := false
	for index := 0; index < len(trimmed); index++ {
		char := trimmed[index]
		if char >= '0' && char <= '9' {
			if scale > 0 {
				scale *= 10
				value += float64(char-'0') / scale
			} else {
				value = value*10 + float64(char-'0')
			}
			seen = true
			continue
		}
		if char == '.' && scale == 0 {
			scale = 1
			continue
		}
		return 0, &plainError{Message: "不是数字"}
	}
	if !seen {
		return 0, &plainError{Message: "不是数字"}
	}
	*out = value
	return 1, nil
}
