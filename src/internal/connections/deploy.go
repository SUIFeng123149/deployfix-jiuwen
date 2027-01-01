package connections

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"

	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
	"deployfix/src/internal/remote"
)

var TerminalStates = map[string]bool{
	"DONE": true, "HARVEST": true, "BLOCKED": true, "ERROR": true, "CANCELLED": true, "TIMEOUT": true,
}

type RemoteDeployError struct{ Message string }

func (e *RemoteDeployError) Error() string { return e.Message }

type RemoteDeployResult struct {
	Name     string
	Location string
	Mission  string
	// SessionID 远端会话 id（`session.start` 的返回；空 = 没起来）。
	SessionID string
	// Events 事件流水（按 `seq` 去重；重连补发与已收到的重叠部分不再记）。
	Events []map[string]any
	// State 远端会话终态（DONE/BLOCKED/…）；空 = 没读到。
	State string
	// Summary 终态的摘要（`session.list` 那一行给的）。
	Summary string
	// Approvals 本层裁决过的每一条审批（`{request_id, tier, allow, command}`）。
	Approvals []map[string]any
	// Reconnects 重连次数；ReplayedEvents 补发条数（含已去重的重叠帧）。
	Reconnects     int
	ReplayedEvents int
	Replayable     bool
	Bootstrap      map[string]any
	// EndReason channel_eof | reconnect_failed | error | cancelled |
	// bootstrap_blocked | event_limit | idle_timeout。
	EndReason string
	Error     string
	ElapsedS  float64
}

func (r RemoteDeployResult) OK() bool {
	if r.Error != "" {
		return false
	}
	return r.State == "DONE" || r.State == "HARVEST"
}

func (r RemoteDeployResult) LastSeq() int {
	top := 0
	found := false
	for _, event := range r.Events {
		value, ok := seqInt(event["seq"])
		if !ok {
			continue
		}
		if !found || value > top {
			top = value
		}
		found = true
	}
	if !found {
		return 0
	}
	return top
}

func (r RemoteDeployResult) ToDict() *pyjson.Object {
	approvals := make([]any, 0, len(r.Approvals))
	for _, item := range r.Approvals {
		approvals = append(approvals, orderedFromMap(item))
	}
	bootstrap := orderedFromMap(r.Bootstrap)
	return pyjson.NewObjectFrom(
		pyjson.F("name", r.Name),
		pyjson.F("session_id", r.SessionID),
		pyjson.F("location", r.Location),
		pyjson.F("mission", r.Mission),
		pyjson.F("state", r.State),
		pyjson.F("summary", r.Summary),
		pyjson.F("event_count", len(r.Events)),
		pyjson.F("last_seq", r.LastSeq()),
		pyjson.F("approvals", approvals),
		pyjson.F("reconnects", r.Reconnects),
		pyjson.F("replayed_events", r.ReplayedEvents),
		pyjson.F("replayable", r.Replayable),
		pyjson.F("bootstrap", bootstrap),
		pyjson.F("end_reason", r.EndReason),
		pyjson.F("error", r.Error),
		pyjson.F("elapsed_s", roundHalfEven2(r.ElapsedS)),
		pyjson.F("ok", r.OK()),
	)
}

func (r RemoteDeployResult) SummaryLine() string {
	mark := "✗"
	if r.OK() {
		mark = "✓"
	}
	tail := ""
	if r.Summary != "" {
		tail = "：" + r.Summary
	}
	return mark + " " + r.Name + " 会话 " + r.SessionID + " → " + pyStrOr(r.State, "未知") +
		"（" + strconv.Itoa(len(r.Events)) + " 事件、" + strconv.Itoa(r.Reconnects) +
		" 次重连、" + formatFixed1(r.ElapsedS) + "s）" + tail
}

type DeployChannel interface {
	Channel
	ReadEvent() (map[string]any, bool, error)
	// RespondApproval 把本地裁决送回远端（`approval.resolve` 通知）。
	RespondApproval(params map[string]any, allow bool) error
}

type DeployOptions struct {
	Location   string
	Mission    string
	AutoDeploy *bool
	OnEvent    func(event map[string]any)
	Decide     DecideFunc
	// AutoAllowTier0 没有 `Decide` 时是否自动放行只读档。
	AutoAllowTier0 bool
	Policy         DecideFunc
	// Bootstrap 是否先按 `remote.plan_bootstrap` 决策要不要推包（缺省假）。
	Bootstrap bool
	// Bundle 本地引擎分发包路径（`Bootstrap=true` 且非空才算）。
	Bundle string
	// ForceBootstrap 忽略"已安装/不可达"的结论，强制推（缺省假）。
	ForceBootstrap bool
	MaxReconnects  *int
	ReadTimeoutS   float64
	// PollS 每条事件之间 sleep 多久（0 = 不睡）。
	PollS     float64
	MaxEvents *int
	Say       func(string)
}

func NewDeployOptions(location string) DeployOptions {
	auto := true
	reconnects := 2
	maxEvents := 20000
	return DeployOptions{Location: location, Mission: "bringup", AutoDeploy: &auto,
		MaxReconnects: &reconnects, MaxEvents: &maxEvents}
}

type DeployWiring struct {
	OpenChannel     func(target remote.Target) (DeployChannel, error)
	Resume          func(channel DeployChannel, sessionID string, sinceSeq int) ResumeResult
	Probe           func(target remote.Target) (remote.ProbeResult, error)
	BootstrapRemote func(target remote.Target, bundle string, force bool, say func(string)) error
	Now             func() float64
	Sleep           func(float64)
}

func (d Deps) Deploy(target remote.Target, name string, options DeployOptions,
	wiring DeployWiring) RemoteDeployResult {
	say := options.Say
	if say == nil {
		say = func(string) {}
	}
	if name == "" {
		name = target.Label()
	}
	clock := wiring.Now
	if clock == nil {
		base := time.Now()
		clock = func() float64 { return time.Since(base).Seconds() }
	}
	sleep := wiring.Sleep
	if sleep == nil {
		sleep = func(seconds float64) { time.Sleep(time.Duration(seconds * float64(time.Second))) }
	}
	started := clock()
	result := RemoteDeployResult{
		Name: name, Location: options.Location, Mission: options.Mission, Replayable: true,
		Events: []map[string]any{}, Approvals: []map[string]any{}, Bootstrap: map[string]any{},
	}
	policy := options.Policy
	if policy == nil {
		policy = MakeApprovalPolicy(options.Decide, options.AutoAllowTier0)
	}

	if options.Bootstrap && options.Bundle != "" {
		result.Bootstrap = d.maybeBootstrap(wiring, target, options.Bundle, options.ForceBootstrap, say)
		if truthy(result.Bootstrap["blocked"]) {
			result.EndReason = "bootstrap_blocked"
			result.Error = pyStrOr(asString(result.Bootstrap["reason"]), "远端引导被阻断")
			result.ElapsedS = clock() - started
			return result
		}
	}

	channel, err := openDeployChannel(wiring, d, target, say)
	if err != nil {
		result.EndReason = "error"
		result.Error = "打不开远端通道（ssh 连不上？先 `deployfix remote probe`）"
		result.ElapsedS = clock() - started
		return result
	}
	attachPolicy(channel, policy)

	autoDeploy := true
	if options.AutoDeploy != nil {
		autoDeploy = *options.AutoDeploy
	}
	start, err := channel.Call("session.start", pyjson.NewObjectFrom(
		pyjson.F("location", options.Location),
		pyjson.F("mission", options.Mission),
		pyjson.F("auto_deploy", autoDeploy),
	))
	if err != nil {
		closeChannel(channel)
		result.EndReason = "error"
		result.Error = "session.start 失败：" + err.Error()
		result.ElapsedS = clock() - started
		return result
	}
	result.SessionID = asString(start["session_id"])
	where := asString(start["location"])
	if where == "" {
		where = options.Location
	}
	say("远端会话已开始：" + result.SessionID + "（" + where + "）")

	for {
		outcome := pump(channel, &result, policy, options, sleep, clock, say)
		if outcome == outcomeSessionDone {
			// 终态事件已到：再问一次最终状态（问得到就用，问不到就照实空着，不编）。
			if state, summary := sessionState(channel, result.SessionID); state != "" {
				result.State = state
				if summary != "" { // `session.list` 那一行的 summary 常是 null，别拿空串盖掉事件里的话
					result.Summary = summary
				}
			}
			result.EndReason = "session_done"
			break
		}
		if outcome != outcomeEOF {
			switch outcome {
			case "event_limit":
				result.EndReason = "event_limit"
				result.Error = "事件条数超过上限 " + strconv.Itoa(maxEventsOf(options)) +
					"：远端可能陷入循环输出，已停止跟随（会话仍在远端运行，" +
					"可 `deployfix remote probe` 查状态）"
			case "timeout":
				result.EndReason = "idle_timeout"
				result.Error = "远端 " + pyStr(options.ReadTimeoutS) + "s 没有新事件：已停止跟随" +
					"（会话可能仍在跑；`--idle-timeout 0` 可改为一直等）"
			}
			break
		}
		state, summary := "", ""
		if atEOF, ok := channel.(interface{ AtEOF() bool }); !ok || !atEOF.AtEOF() {
			state, summary = sessionState(channel, result.SessionID)
		}
		if state != "" {
			result.State, result.Summary = state, summary
			result.EndReason = "channel_eof"
			break
		}
		limit := maxReconnectsOf(options)
		if result.Reconnects >= limit {
			result.EndReason = "reconnect_failed"
			result.Error = "通道断开且重连已达上限（" + strconv.Itoa(limit) + " 次）"
			break
		}
		reconnected, err := reconnect(wiring, d, target, &result, policy, say, sleep)
		if err != nil {
			result.EndReason = "reconnect_failed"
			break
		}
		channel = reconnected
	}

	closeChannel(channel)
	result.ElapsedS = clock() - started
	return result
}

func (d Deps) DeployEntry(entry Entry, options DeployOptions, wiring DeployWiring) RemoteDeployResult {
	return d.Deploy(entry.Target(true, d.keychain()), entry.Name, options, wiring)
}

// outcomeEOF 是 `_pump` 的"读到 EOF"（Python 里那个 `_EOF = object()` 哨兵）。
const outcomeEOF = "eof"

const outcomeSessionDone = "session_done"

func rememberTerminal(result *RemoteDeployResult, event map[string]any) {
	payload := asMap(event["payload"])
	if result.State == "" {
		result.State = asString(payload["state"])
	}
	if result.Summary == "" {
		result.Summary = asString(payload["summary"])
	}
	if result.Error == "" {
		result.Error = asString(payload["error"])
	}
}

func isTerminalEvent(event map[string]any) bool {
	switch asString(event["type"]) {
	case "done", "job_done", "job_error", "session_cancelled", "session_done":
		return true
	}
	return false
}

func pump(channel DeployChannel, result *RemoteDeployResult, policy DecideFunc,
	options DeployOptions, sleep func(float64), clock func() float64,
	say func(string)) string {
	idleSince := clock()
	watch := startIdleWatch(channel, options.ReadTimeoutS)
	defer watch.stop()
	for {
		event, ok, err := channel.ReadEvent()
		if err != nil || !ok {
			if watch.tripped() {
				return "timeout"
			}
			return outcomeEOF
		}
		if watch != nil {
			watch.reset()
		}
		if options.OnEvent != nil {
			func() {
				defer func() { _ = recover() }() // 渲染失败不该中断部署
				options.OnEvent(event)
			}()
		}
		recordEvent(result, event)
		if truthy(event["approval"]) {
			handleApproval(channel, result, event, policy, say)
		}
		if isTerminalEvent(event) {
			rememberTerminal(result, event)
			return outcomeSessionDone
		}
		now := clock()
		if options.ReadTimeoutS != 0 && (now-idleSince) > options.ReadTimeoutS {
			return "timeout"
		}
		idleSince = now
		if limit := maxEventsOf(options); limit != 0 && len(result.Events) >= limit {
			return "event_limit"
		}
		if options.PollS != 0 {
			sleep(options.PollS)
		}
	}
}

type idleWatch struct {
	mu       sync.Mutex
	timer    *time.Timer
	duration time.Duration
	fired    bool
}

// startIdleWatch 起一个超时看门狗；`seconds <= 0`（不限）或不是真通道时返回 nil。
func startIdleWatch(channel DeployChannel, seconds float64) *idleWatch {
	if seconds <= 0 {
		return nil
	}
	interrupter, ok := channel.(interface{ InterruptReader() error })
	if !ok {
		return nil
	}
	duration := time.Duration(seconds * float64(time.Second))
	watch := &idleWatch{duration: duration}
	watch.timer = time.AfterFunc(duration, func() {
		watch.mu.Lock()
		watch.fired = true
		watch.mu.Unlock()
		// 关掉写端 + 硬杀：那时候阻塞的读会以 EOF/错误返回，循环据此收手。
		_ = interrupter.InterruptReader()
	})
	return watch
}

func (w *idleWatch) reset() {
	if w == nil || w.timer == nil {
		return
	}
	w.mu.Lock()
	fired := w.fired
	w.mu.Unlock()
	if fired {
		return
	}
	w.timer.Reset(w.duration)
}

// stop 收掉看门狗（`pump` 退出时必调，否则会晚一步杀掉下一条会话的通道）。
func (w *idleWatch) stop() {
	if w == nil || w.timer == nil {
		return
	}
	w.timer.Stop()
}

// tripped 这一次退出是不是"我们到点打断的"。
func (w *idleWatch) tripped() bool {
	if w == nil {
		return false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.fired
}

func recordEvent(result *RemoteDeployResult, event map[string]any) {
	seq := event["seq"]
	if value, ok := seqIntStrict(seq); ok {
		for _, item := range result.Events {
			if other, ok := seqIntStrict(item["seq"]); ok && other == value {
				return
			}
		}
	}
	result.Events = append(result.Events, copyMap(event))
}

func handleApproval(channel DeployChannel, result *RemoteDeployResult, event map[string]any,
	policy DecideFunc, say func(string)) {
	params := copyMap(asMap(event["payload"]))
	if truthy(event["request_id"]) {
		if _, present := params["request_id"]; !present {
			params["request_id"] = event["request_id"]
		}
	}
	if _, present := params["tier"]; !present {
		params["tier"] = event["tier"]
	}
	if _, present := params["danger"]; !present {
		params["danger"] = event["danger"]
	}
	if !truthy(params["command"]) {
		command := event["detail"]
		if !truthy(command) {
			command = params["description"]
		}
		params["command"] = pyOr(command, "")
	}
	requestID := params["request_id"]
	allow := bool(policy(params))
	command := pyStrOr(asString(params["command"]), "")
	result.Approvals = append(result.Approvals, map[string]any{
		"request_id": requestID,
		"tier":       params["tier"],
		"allow":      allow,
		"command":    firstRunes(command, 200),
	})
	verdict := "拒绝"
	if allow {
		verdict = "允许"
	}
	say("审批 #" + strconv.Itoa(len(result.Approvals)) + "（tier " + pyStr(params["tier"]) +
		"）→ " + verdict + "：" + firstRunes(command, 80))
	func() {
		defer func() { _ = recover() }() // 假通道可能不接受回传
		_ = channel.RespondApproval(map[string]any{
			"session_id": result.SessionID, "request_id": requestID}, allow)
	}()
}

// sessionState 通道 EOF 后问一次会话状态：有终态 = 正常跑完；查不到 = 会话不在该进程里。
func sessionState(channel DeployChannel, sessionID string) (string, string) {
	payload, err := channel.Call("session.list", pyjson.NewObjectFrom(pyjson.F("limit", 50)))
	if err != nil {
		return "", ""
	}
	for _, row := range asMapList(payload["sessions"]) {
		if asString(row["id"]) != sessionID {
			continue
		}
		state := asString(row["state"])
		if TerminalStates[state] {
			return state, asString(row["summary"])
		}
		return "", ""
	}
	return "", ""
}

// reconnect 重连 + `session.replay(since_seq)` 补发（去重保序；缓冲没了如实上报）。
func reconnect(wiring DeployWiring, d Deps, target remote.Target, result *RemoteDeployResult,
	policy DecideFunc, say func(string), sleep func(float64)) (DeployChannel, error) {
	result.Reconnects++
	say("通道断开，重连第 " + strconv.Itoa(result.Reconnects) + " 次…（已收到 " +
		strconv.Itoa(len(result.Events)) + " 事件）")
	channel, err := openDeployChannel(wiring, d, target, say)
	if err != nil {
		result.Error = "重连失败：" + errorTypeName(err) + ": " + err.Error()
		return nil, err
	}
	attachPolicy(channel, policy)
	resume := wiring.Resume
	if resume == nil {
		resume = func(channel DeployChannel, sessionID string, sinceSeq int) ResumeResult {
			return ResumeSession(channel, sessionID, sinceSeq, 3, 0.5, sleep)
		}
	}
	resumed := resume(channel, result.SessionID, result.LastSeq())
	result.Replayable = result.Replayable && resumed.Replayable
	for _, event := range resumed.Events {
		recordEvent(result, event)
	}
	result.ReplayedEvents += len(resumed.Events)
	if resumed.Replayable {
		say("已补发 " + strconv.Itoa(len(resumed.Events)) + " 条事件（至 seq " +
			strconv.Itoa(result.LastSeq()) + "）")
	} else {
		say("远端事件缓冲已失效（agent 重启过）：历史请走 transcript 回放")
	}
	return channel, nil
}

func attachPolicy(channel DeployChannel, policy DecideFunc) {
	func() {
		defer func() { _ = recover() }()
		channel.SetOnApproval(func(params map[string]any) bool { return policy(params) })
	}()
}

func openDeployChannel(wiring DeployWiring, d Deps, target remote.Target,
	say func(string)) (DeployChannel, error) {
	opener := wiring.OpenChannel
	if opener == nil {
		opener = func(target remote.Target) (DeployChannel, error) {
			// 只在这一条通道上开远端 agent 的闸门：用户敲了 `remote deploy` 就是这次部署的同意
			// （`DECISIONS` D104）。`probe` / `capabilities` 走默认选项，闸门仍关着。
			return remote.OpenChannelOpts(target, d.RemoteEnv,
				remote.ChannelOptions{OpenAgentGates: true})
		}
	}
	channel, err := opener(target)
	if err != nil {
		say("打开通道失败：" + errorTypeName(err) + ": " + err.Error())
		return nil, err
	}
	return channel, nil
}

func closeChannel(channel DeployChannel) {
	func() {
		defer func() { _ = recover() }()
		channel.Close()
	}()
}

func (d Deps) maybeBootstrap(wiring DeployWiring, target remote.Target, bundle string, force bool,
	say func(string)) map[string]any {
	skipped := map[string]any{"action": "skipped",
		"reason": "引导过程异常，已跳过（可 --no-bootstrap 明确跳过）"}
	probeFn := wiring.Probe
	if probeFn == nil {
		env := d.RemoteEnv
		probeFn = func(target remote.Target) (remote.ProbeResult, error) {
			return remote.Probe(target, env)
		}
	}
	probeResult, err := probeFn(target)
	if err != nil {
		return skipped
	}
	plan := remote.PlanBootstrap(target, bundle, probeResult, false)
	say("远端引导决策：" + plan.Action + "（" + plan.Reason + "）")
	probe := plan.Probe.OrderedDict()
	if plan.Action == "blocked" && !force {
		return map[string]any{"action": plan.Action, "reason": plan.Reason,
			"blocked": true, "probe": probe}
	}
	if plan.Action == "reuse" && !force {
		return map[string]any{"action": plan.Action, "reason": plan.Reason, "probe": probe}
	}
	push := wiring.BootstrapRemote
	if push == nil {
		env := d.RemoteEnv
		env.Say = say
		push = func(target remote.Target, bundle string, force bool, say func(string)) error {
			_, err := remote.Bootstrap(target, bundle, force, env)
			return err
		}
	}
	if err := push(target, bundle, force, say); err != nil {
		return skipped
	}
	return map[string]any{"action": "push", "reason": "已推送引擎分发包", "probe": probe}
}

func maxReconnectsOf(options DeployOptions) int {
	if options.MaxReconnects == nil {
		return 2
	}
	return *options.MaxReconnects
}

func maxEventsOf(options DeployOptions) int {
	if options.MaxEvents == nil {
		return 20000
	}
	return *options.MaxEvents
}

func seqIntStrict(value any) (int, bool) {
	switch item := value.(type) {
	case int:
		return item, true
	case int64:
		return int(item), true
	case json.Number:
		text := item.String()
		if strings.ContainsAny(text, ".eE") {
			return 0, false
		}
		parsed, err := item.Int64()
		if err != nil {
			return 0, false
		}
		return int(parsed), true
	}
	return 0, false
}

func seqInt(value any) (int, bool) {
	if flag, ok := value.(bool); ok {
		if flag {
			return 1, true
		}
		return 0, true
	}
	return seqIntStrict(value)
}

func pyStr(value any) string {
	if value == nil {
		return "None"
	}
	switch item := value.(type) {
	case string:
		return item
	case bool:
		if item {
			return "True"
		}
		return "False"
	case json.Number:
		return item.String()
	case float64:
		return pyjson.FormatFloat(item)
	case int:
		return strconv.Itoa(item)
	case int64:
		return strconv.FormatInt(item, 10)
	case *pyjson.Object, map[string]any, []any:
		return pyjson.CanonicalString(item)
	}
	return fmt.Sprint(value)
}

func pyStrOr(value string, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

func pyOr(left any, right any) any {
	if truthy(left) {
		return left
	}
	return right
}

func errorTypeName(err error) string {
	if err == nil {
		return ""
	}
	if named, ok := err.(interface{ PyTypeName() string }); ok {
		return named.PyTypeName()
	}
	name := fmt.Sprintf("%T", err)
	if index := strings.LastIndex(name, "."); index >= 0 {
		name = name[index+1:]
	}
	return strings.TrimPrefix(name, "*")
}

func firstRunes(text string, limit int) string {
	return pytext.TruncateRunes(text, limit)
}

func roundHalfEven2(value float64) float64 {
	return math.RoundToEven(value*100) / 100
}

func formatFixed1(value float64) string {
	return strconv.FormatFloat(value, 'f', 1, 64)
}

func orderedFromMap(source map[string]any) *pyjson.Object {
	return asObject(source)
}
