package connections

import (
	"sort"

	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/remote"
)

// Channel 一条远端协议通道（生产 = `*remote.Channel`）。
type Channel interface {
	// Call 发一个请求并读回它的响应。
	Call(method string, params *pyjson.Object) (map[string]any, error)
	// CapabilitiesMap 握手拿到的能力表。
	CapabilitiesMap() map[string]any
	// SetOnApproval 换掉审批策略。
	SetOnApproval(policy func(params map[string]any) bool)
	// Close 关通道，返回退出码。
	Close() int
}

func ResumeSession(channel Channel, sessionID string, sinceSeq, attempts int,
	backoffSeconds float64, sleep func(float64)) ResumeResult {
	sleeper := sleep
	if sleeper == nil {
		sleeper = func(float64) {}
	}
	requested := attempts
	if attempts < 1 {
		attempts = 1
	}
	lastNote := ""
	for attempt := 1; attempt <= attempts; attempt++ {
		result, err := channel.Call("session.replay", pyjson.NewObjectFrom(
			pyjson.F("session_id", sessionID),
			pyjson.F("since_seq", sinceSeq),
		))
		if err != nil {
			lastNote = err.Error()
			if attempt < attempts {
				sleeper(backoffSeconds * float64(attempt))
			}
			continue
		}
		events := asEventMaps(result["events"])
		note := asString(result["note"])
		ordered := DedupeEvents(events, sinceSeq)
		lastSeq := sinceSeq
		if len(ordered) > 0 {
			lastSeq = maxSeq(ordered)
		}
		return ResumeResult{SessionID: sessionID, Events: ordered, LastSeq: lastSeq,
			Replayable: replayable(result), Note: note, Attempts: attempt}
	}
	if lastNote == "" {
		lastNote = "未知原因"
	}
	return ResumeResult{SessionID: sessionID, Replayable: false, Attempts: requested,
		Note: "重连补发失败：" + lastNote}
}

func replayable(result map[string]any) bool {
	if _, ok := result["buffered"]; ok {
		return true
	}
	return asString(result["note"]) == ""
}

type ReconnectOptions struct {
	SinceSeq    int
	OpenChannel func(target remote.Target) (Channel, error)
	Attempts    int
	Backoff     float64
	Sleep       func(float64)
	OnApproval  func(params map[string]any) bool
}

// Reconnect 重新建通道并补发事件：返回 `(channel, ResumeResult)`。
//
// `OpenChannel` 可注入（测试用假通道）；默认走 `remote.OpenChannel`。
func (d Deps) Reconnect(target remote.Target, sessionID string, opts ReconnectOptions) (Channel, ResumeResult, error) {
	sleeper := opts.Sleep
	if sleeper == nil {
		sleeper = func(float64) {}
	}
	opener := opts.OpenChannel
	if opener == nil {
		opener = func(item remote.Target) (Channel, error) {
			return remote.OpenChannel(item, d.RemoteEnv)
		}
	}
	attempts := opts.Attempts
	if attempts < 1 {
		attempts = 1
	}
	lastError := ""
	for attempt := 1; attempt <= attempts; attempt++ {
		channel, err := opener(target)
		if err != nil {
			lastError = errorKind(err) + ": " + err.Error()
			if attempt < attempts {
				sleeper(opts.Backoff * float64(attempt))
			}
			continue
		}
		channel.SetOnApproval(opts.OnApproval)
		result := ResumeSession(channel, sessionID, opts.SinceSeq, 3, 0.5, opts.Sleep)
		result.Attempts = attempt
		return channel, result, nil
	}
	if lastError == "" {
		lastError = "未知原因"
	}
	return nil, ResumeResult{}, errorf("重连失败（试了 %d 次）：%s", attempts, lastError)
}

func (d Deps) ReconnectEntry(entry Entry, sessionID string, opts ReconnectOptions) (Channel, ResumeResult, error) {
	return d.Reconnect(entry.Target(true, d.keychain()), sessionID, opts)
}

func (d Deps) LocalCapabilitiesOf(config map[string]any) map[string]any {
	if d.LocalCapabilities != nil {
		caps, err := d.LocalCapabilities(config)
		if err == nil {
			return caps
		}
	}
	return nil
}

func (d Deps) RemoteCapabilities(entry Entry, timeoutSeconds int) map[string]any {
	opener := d.OpenChannel
	if opener == nil {
		env := d.RemoteEnv
		if timeoutSeconds > 0 {
			env.ProbeTimeout = timeoutSeconds
		}
		opener = func(target remote.Target) (Channel, error) {
			return remote.OpenChannel(target, env)
		}
	}
	channel, err := opener(entry.Target(true, d.keychain()))
	if err != nil {
		return nil
	}
	defer func() {
		defer func() { _ = recover() }() // 关通道失败不该炸掉整个视图
		channel.Close()
	}()
	caps := channel.CapabilitiesMap()
	if len(caps) == 0 {
		return map[string]any{}
	}
	return copyMap(caps)
}

// CollectOptions `CollectCapabilities` 的可选参数。
type CollectOptions struct {
	IncludeLocal bool
	Timeout      int
	OpenChannel  func(target remote.Target) (Channel, error)
	RemoteNames  []string
}

func (d Deps) CollectCapabilities(opts Options, collect CollectOptions) (MergedCapabilities, error) {
	sources := map[string]map[string]any{}
	if collect.IncludeLocal {
		if caps := d.LocalCapabilitiesOf(opts.Config); caps != nil {
			sources[LocalName] = caps
		}
	}
	entries, err := d.LoadRegistry(opts)
	if err != nil {
		return MergedCapabilities{}, err
	}
	names := make([]string, 0, len(entries))
	for name := range entries {
		names = append(names, name)
	}
	sort.Strings(names)
	allowed := map[string]bool{}
	for _, name := range collect.RemoteNames {
		allowed[name] = true
	}
	for _, name := range names {
		entry := entries[name]
		if collect.RemoteNames != nil && !allowed[name] {
			continue
		}
		if !entry.Enabled {
			continue
		}
		if collect.OpenChannel != nil {
			sources[name] = d.remoteCapabilitiesWith(entry, collect)
			continue
		}
		sources[name] = d.RemoteCapabilities(entry, collect.Timeout)
	}
	return MergeCapabilities(sources), nil
}

func (d Deps) remoteCapabilitiesWith(entry Entry, collect CollectOptions) map[string]any {
	channel, err := collect.OpenChannel(entry.Target(true, d.keychain()))
	if err != nil {
		return nil
	}
	defer func() {
		defer func() { _ = recover() }()
		channel.Close()
	}()
	caps := channel.CapabilitiesMap()
	if len(caps) == 0 {
		return map[string]any{}
	}
	return copyMap(caps)
}

// asEventMaps 把 `result["events"]` 折成 `[]map[string]any`（非映射项丢掉）。
func asEventMaps(value any) []map[string]any {
	items, ok := value.([]any)
	if !ok {
		return []map[string]any{}
	}
	out := make([]map[string]any, 0, len(items))
	for _, item := range items {
		if mapped, ok := item.(map[string]any); ok {
			out = append(out, mapped)
			continue
		}
		if object, ok := item.(*pyjson.Object); ok {
			out = append(out, asMap(object))
		}
	}
	return out
}

func maxSeq(events []map[string]any) int {
	top := 0
	for _, event := range events {
		if value, ok := intSeq(event["seq"]); ok && value > top {
			top = value
		}
	}
	return top
}
