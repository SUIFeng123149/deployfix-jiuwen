package connections

import (
	"sort"

	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/remote"
)

// 本文件是"连接层"的另一半：**协议通道的补发/重连/远端能力表**。
//
// 三条纪律（与参考实现一字不差）：
//   - **补发不许造假**：远端说"本进程没有缓冲"（agent 重启过）时 `Replayable=false`，
//     让调用方退回 `GET /api/sessions/{id}/transcript` 回放历史，而不是假装补齐了；
//   - **重连要有限次退避**，失败后把人话（试了几次 + 最后一次原因）抛出去；
//   - **跨连接审批桥**：重连之后 `OnApproval` 要重新挂上，本地策略说了算。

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

// ResumeSession 在既有通道上补发事件（`session.replay`）。
//
// `Replayable=false` 表示远端说"本进程没有缓冲"（agent 重启过）—— 这时**不要**假装补齐，
// 让调用方退回 `GET /api/sessions/{id}/transcript` 回放历史。
func ResumeSession(channel Channel, sessionID string, sinceSeq, attempts int,
	backoffSeconds float64, sleep func(float64)) ResumeResult {
	sleeper := sleep
	if sleeper == nil {
		sleeper = func(float64) {}
	}
	// 失败时 `Attempts` 报的是**调用方给的值**（Python 的兜底分支用的是参数而不是循环变量：
	// `ResumeResult(..., attempts=attempts)` —— 传 0 就报 0，金标用例 `attempts_zero_means_one_try` 钉住）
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

// replayable 这一次补发能不能当真（D7，v0.56.182）。
//
// 老口径是 `note == ""` —— **任何提示性 note 都会把可重放判成不可重放**。真实语义是
// 远端那句 note 想说"我这儿的缓冲不完整"，而提示性 note（例如"补发了 3 条"）并不否定缓冲。
//
// 新口径按**证据强弱**分三档：
//
//  1. 远端回了 `buffered` 字段 ⇒ 它明确报了"本进程缓冲了几条" ⇒ 缓冲**存在**，可重放。
//     （`session.replay` 的响应里本来就有这个字段，只是以前没人读。）
//  2. 没有 `buffered` 但有 note ⇒ 老对端，保持老口径（`note == ""`）——
//     **不猜**：协议没给的证据不许自己补（这正是 D7 的病根，不能换个方向再犯一次）。
//  3. 既没有 `buffered` 也没有 note ⇒ 可重放。
//
// 判据不变的那一半：真的"本进程没有缓冲"时，引擎**只回 note、不回 buffered**
// （见 `agentstdio.methodSessionReplay` 的两条 return），所以第 2 档照样判 false。
func replayable(result map[string]any) bool {
	if _, ok := result["buffered"]; ok {
		return true
	}
	return asString(result["note"]) == ""
}

// ReconnectOptions `Reconnect` 的可选参数（对应参考实现的关键字参数）。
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

// ReconnectEntry 按登记条目重连（`entry.target(with_secret=True)` 之后再 `Reconnect`）。
func (d Deps) ReconnectEntry(entry Entry, sessionID string, opts ReconnectOptions) (Channel, ResumeResult, error) {
	return d.Reconnect(entry.Target(true, d.keychain()), sessionID, opts)
}

// LocalCapabilitiesOf 本机能力表（`Deps.LocalCapabilities` 是注入点；没接 → 空表）。
func (d Deps) LocalCapabilitiesOf(config map[string]any) map[string]any {
	if d.LocalCapabilities != nil {
		caps, err := d.LocalCapabilities(config)
		if err == nil {
			return caps
		}
	}
	return nil
}

// RemoteCapabilities 开一条远端通道 → 握手拿能力表 → 关掉。任何失败 → nil
// （由合并视图记为 unknown，而不是"没有这台"）。
func (d Deps) RemoteCapabilities(entry Entry, timeoutSeconds int) map[string]any {
	opener := d.OpenChannel
	if opener == nil {
		// `timeoutSeconds` 以前被静默丢弃（D8，v0.56.177）：远处一台慢目标拿能力表时
		// `--timeout 90` 完全不起作用。这里把它折成 `RemoteEnv.ProbeTimeout`（探测口径），
		// 通道本身的读超时仍是 `NewChannel(..., 30)` 那条老口径（改它会动金标）。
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

// CollectCapabilities 取本机 + 各远端的能力表并合并（远端只走已登记目标；失败记 `errors`，不中断）。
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

// remoteCapabilitiesWith 用**注入的** opener 取远端能力表（金标/测试用）。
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

// maxSeq `last_seq` = 事件里最大的 `seq`（空表 → 由调用方兜 `since_seq`）。
func maxSeq(events []map[string]any) int {
	top := 0
	for _, event := range events {
		if value, ok := intSeq(event["seq"]); ok && value > top {
			top = value
		}
	}
	return top
}
