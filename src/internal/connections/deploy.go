package connections

// 本文件是**远程一键部署的编排线**（`src/deployfix/remote_deploy.py`，350 行的行为等价迁移）。
//
// # 为什么落在 `internal/connections` 而不是 `internal/remote`
//
// 参考实现那两份 import 是：
//
//	from deployfix.connections import RemoteEntry, make_approval_policy, resume_session
//	from deployfix.remote import RemoteError, RemoteTarget
//
// 在 Go 里**只有 connections → remote 这一个方向可行**（`internal/remote` 反过来 import
// `internal/connections` 会成环，Go 不允许包循环）。所以判据一个都不重造，全是**薄转发**：
// 通道是 `remote.Channel`、补发是 `ResumeSession`、审批策略是 `MakeApprovalPolicy`、
// 探测/计划/推包是 `remote.Probe` / `remote.PlanBootstrap` / `remote.Bootstrap`（第 198 条）。
//
// # 三条纪律（与参考实现一字不差）
//
//  1. **审批永远走本地策略**：`Decide` / `Policy` 由调用方给（CLI 交互 / Web 弹窗 / 自动策略）；
//     本层只负责"把远端请求接到本地策略上"，**不自己放行任何东西**（T3 永不自动放行由策略保证）；
//  2. **补发不许造假**：远端 `session.replay` 说"本进程没有缓冲"时 `Replayable=false` 如实上报
//     （历史退回 `GET /api/sessions/{id}/transcript` 回放）；
//  3. **结束原因要分清**：正常结束（通道 EOF + 会话已有终态）vs 通道掉线（重连也没接上）——
//     `EndReason` 必须区分，两者对用户的含义完全不同。
//
// # 副作用与闸门（§10.4 第 176 / 193 条）
//
// ⚠ **这一层会真出网 / 真 ssh**（生产 `DeployWiring.OpenChannel` 缺省 = `remote.OpenChannel`
// → 真 `ssh` 子进程；`Bootstrap` 缺省 = 真 `ssh cat > …` 推包）。按项目既有约定，闸门挂在
// **原语**上（`internal/remote` 的 `Env`：`which("ssh")` / `internal/proc` 的子进程入口，
// 与 `internal/secrets` 的 askpass 0600 临时文件），本层**不新增闸门、也不许打开任何
// `DEPLOYFIX_*_ALLOW_*`**（凭空造一道没有原语挂着的闸门 = 一条假的"已防护"证据）。
// 离线验收与金标一律注入**协议级假通道**（`DeployWiring`），于是"一次真 ssh、一次真出网"
// 都不发生；"必须真 ssh 才能验"的那部分**如实标注**（见 `_scratch/round_p3_15/evidence.log`）。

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

// TerminalStates 会话终态（与 `web.app.SessionWorker` 的 `result["state"]` 同集合）。
//
// `HARVEST` 是 **Go 引擎真正的成功终态**（`internal/agent/state.go:75` 的
// `TERMINAL_STATES = {HARVEST}`，界面也按 `state === "HARVEST"` 判成功）；
// `DONE` 保留给参考实现与旧引擎。v0.56.153 真机回环照出来的：会话明明收在 HARVEST，
// `remote deploy` 却报失败。
var TerminalStates = map[string]bool{
	"DONE": true, "HARVEST": true, "BLOCKED": true, "ERROR": true, "CANCELLED": true, "TIMEOUT": true,
}

// RemoteDeployError 远程部署失败（消息可直接展示给用户）。
//
// **与参考实现一样：`Deploy` 从不抛它** —— 失败一律折进 `RemoteDeployResult.Error` /
// `EndReason`（"跟随到结束"的调用方不该被异常打断）。它是给上层（CLI / HTTP 层）**按类型
// 判类**用的（参考实现里它也只被定义、从未被 raise；实测 `grep -rn RemoteDeployError src/`
// 只有定义处一行 —— 这条事实写进 docs，不假装它被抛过）。
type RemoteDeployError struct{ Message string }

func (e *RemoteDeployError) Error() string { return e.Message }

// RemoteDeployResult 一次远程部署的事实（给 CLI / 验收 / 测试看）。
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
	// Replayable False = 远端缓冲没了（历史要退回 transcript）。
	Replayable bool
	// Bootstrap 引导决策的载荷（`{action, reason, probe[, blocked]}`）；没引导 → 空表。
	Bootstrap map[string]any
	// EndReason channel_eof | reconnect_failed | error | cancelled |
	// bootstrap_blocked | event_limit | idle_timeout。
	EndReason string
	Error     string
	ElapsedS  float64
}

// OK 复刻 `ok`：终态成功且没有 error。
//
// 成功终态有两个：`HARVEST`（Go 引擎）与 `DONE`（参考实现 / 旧引擎）。只认 DONE 时，
// 一次真成功的远端部署会以退出码 1 收场（v0.56.153 回环实测）。
func (r RemoteDeployResult) OK() bool {
	if r.Error != "" {
		return false
	}
	return r.State == "DONE" || r.State == "HARVEST"
}

// LastSeq 复刻 `last_seq`：事件里最大的 `seq`（**只认整数，bool 也算 int** —— Python 的
// `isinstance(True, int)` 为真）；一条都没有 → 0。补发锚点用它。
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

// ToDict 复刻 `to_dict()`：键序就是参考实现那个 dict 字面量（**契约**）。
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

// SummaryLine 复刻 `summary_line()`（CLI 那一行；`:.1f` 的口径见 `formatFixed1`）。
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

// DeployChannel 是编排线要的**通道视图**（生产 = `*remote.Channel`；金标/离线验收 = 协议级假件）。
//
// 它比 `Channel` 多两件"跟随会话"必须的东西：读事件、回审批。
type DeployChannel interface {
	Channel
	// ReadEvent 读到下一个**事件**帧（审批请求原样返回 `{"approval": true, …}`）；EOF → ok=false。
	ReadEvent() (map[string]any, bool, error)
	// RespondApproval 把本地裁决送回远端（`approval.resolve` 通知）。
	RespondApproval(params map[string]any, allow bool) error
}

// DeployOptions 编排线的"这一条会话怎么跑"（对应参考实现的关键字参数）。
type DeployOptions struct {
	// Location 项目位置（远端要部署/诊断的目标）。**必填** —— 空串会被远端拒。
	Location string
	// Mission ""=诊断（排障） | "bringup"=部署托底。**缺省 "bringup"**（参考实现的数据类默认值）
	// ⇒ 用 `DeployOptions{Mission: …}` 字面量时请显式给；`NewDeployOptions()` 会填好默认值。
	Mission string
	// AutoDeploy 参考实现的 `auto_deploy=True` 是**默认真**，而 Go 零值是假 —— 所以用指针
	// 区分"没给"（nil → 真）与"显式给假"（§10.4 第 12 条：Go 零值 ≠ Python 默认值）。
	AutoDeploy *bool
	// OnEvent 每来一条事件回调一次（CLI 打印 / Web 推流）；回调里的 panic 不影响编排
	// （参考实现是 `contextlib.suppress(Exception)` —— 渲染失败不该中断部署）。
	OnEvent func(event map[string]any)
	// Decide 审批裁决（缺省 → 只自动放行 T0，且需 `AutoAllowTier0`；T3/danger 永不自动放行）。
	Decide DecideFunc
	// AutoAllowTier0 没有 `Decide` 时是否自动放行只读档。
	AutoAllowTier0 bool
	// Policy 直接给"审批策略"（`MakeApprovalPolicy` 的产物）；**优先级高于 `Decide`/`AutoAllowTier0`**。
	Policy DecideFunc
	// Bootstrap 是否先按 `remote.plan_bootstrap` 决策要不要推包（缺省假）。
	Bootstrap bool
	// Bundle 本地引擎分发包路径（`Bootstrap=true` 且非空才算）。
	Bundle string
	// ForceBootstrap 忽略"已安装/不可达"的结论，强制推（缺省假）。
	ForceBootstrap bool
	// MaxReconnects 通道断开后的重连上限；nil → 参考实现的 2。
	MaxReconnects *int
	// ReadTimeoutS **无事件**多久算超时（0 = 不超时）。注意它是**整段空闲**上限：
	// 远端 LLM 调用可能长时间不吐事件（实测本机无 key 时每次重试 ~12s）。
	ReadTimeoutS float64
	// PollS 每条事件之间 sleep 多久（0 = 不睡）。
	PollS float64
	// MaxEvents 事件条数上限；nil → 参考实现的 20000（防"远端循环输出"把内存与终端刷爆）；
	// **显式 0 = 不限**（参考实现是 `if max_events and …`）。
	MaxEvents *int
	// Say 进度句（推包/解压/自检/复用/重连…）。nil → 丢弃。
	Say func(string)
}

// NewDeployOptions 填好参考实现的数据类默认值（`mission="bringup"` / `auto_deploy=True` /
// `max_reconnects=2` / `max_events=20000`）。
func NewDeployOptions(location string) DeployOptions {
	auto := true
	reconnects := 2
	maxEvents := 20000
	return DeployOptions{Location: location, Mission: "bringup", AutoDeploy: &auto,
		MaxReconnects: &reconnects, MaxEvents: &maxEvents}
}

// DeployWiring 是编排线的**注入面**（生产全 nil = 真 ssh / 真时钟；金标与离线验收喂假件）。
type DeployWiring struct {
	// OpenChannel 开一条远端协议通道。nil → `remote.OpenChannel(target, d.RemoteEnv)`（真 ssh）。
	OpenChannel func(target remote.Target) (DeployChannel, error)
	// Resume 通道断开后的补发。nil → `ResumeSession(channel, id, sinceSeq, 3, 0.5, sleep)`。
	Resume func(channel DeployChannel, sessionID string, sinceSeq int) ResumeResult
	// Probe 远端探测（`_maybe_bootstrap` 的第一步）。nil → `remote.Probe(target, d.RemoteEnv)`（真 ssh）。
	Probe func(target remote.Target) (remote.ProbeResult, error)
	// BootstrapRemote 把分发包推过去（`remote_bootstrap(target, bundle, force=force, say=say)`）。
	// nil → `remote.Bootstrap(target, bundle, force, env)`（env 的 `Say` 已接上 `say`）。
	//
	// 返回 error = 参考实现里那句 `contextlib.suppress(Exception)` 吞掉的那一类 ——
	// `_maybe_bootstrap` 把它如实折成 `{"action": "skipped", …}`（**绝不假装推过**）。
	BootstrapRemote func(target remote.Target, bundle string, force bool, say func(string)) error
	// Now 单调时钟（秒）。nil → 进程内的 `time.Since`（单调，不受墙钟跳变影响）。
	Now func() float64
	// Sleep 轮询间隔。nil → `time.Sleep`。
	Sleep func(float64)
}

// Deploy 在远端跑一个部署会话，直到它结束（或通道彻底断掉）。
//
// `target` 是**已经解析好凭据的**目标（参考实现的 `entry.target(with_secret=True)` 那一步
// 由 `DeployEntry` 做 —— 因为凭据库的注入面在 `Deps` 上）。`name` 为空时按裸目标走
// （`name = target.label`，与参考实现的 `getattr(entry, "name", "") or target.label` 同义）。
//
// **它从不抛错**：所有失败都折进返回值（`EndReason` + `Error`），与参考实现一致。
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
				// 参考实现这里是 f-string 里的 `{read_timeout_s}` = `str(float)`，**不是** `:.1f`。
				result.Error = "远端 " + pyStr(options.ReadTimeoutS) + "s 没有新事件：已停止跟随" +
					"（会话可能仍在跑；`--idle-timeout 0` 可改为一直等）"
			}
			break
		}
		// 通道 EOF：要么会话跑完（agent 退出），要么掉线。
		//
		// D6（v0.56.182）：这条通道**已经读到 EOF** 了 —— 远端进程没了，写端也没了，
		// 这时候再发 `session.list` 必然失败（老代码就是这么白烧一次往返 + 一次重连的）。
		// 先问一句"通道死没死"：死了就直接往重连走，不去做那一发注定失败的请求。
		//
		// 判据不变：真能问到时照旧用它的结论（`channel_eof` + 会话状态）；
		// 只是**问不到时**不再多烧一次注定失败的调用 —— 对用户可见的结论一模一样。
		state, summary := "", ""
		if atEOF, ok := channel.(interface{ AtEOF() bool }); !ok || !atEOF.AtEOF() {
			// 通道还活着（或假件不报 EOF）⇒ 照老路问一次。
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

// DeployEntry 在**已登记目标**上跑一条会话（`entry.target(with_secret=True)` 那一步在这里做）。
//
// `with_secret=True`：密码目标去 OS 凭据库取真值（取不到就不带密码，让密钥/agent 继续试；
// 秘密只在每次 ssh 调用期间落成 0600 临时文件，见 `remote.Target.AskpassScope`）。
func (d Deps) DeployEntry(entry Entry, options DeployOptions, wiring DeployWiring) RemoteDeployResult {
	return d.Deploy(entry.Target(true, d.keychain()), entry.Name, options, wiring)
}

// ── 编排的内部步骤（参考实现的私有 helper，逐条对位）──────────────────────────

// outcomeEOF 是 `_pump` 的"读到 EOF"（Python 里那个 `_EOF = object()` 哨兵）。
const outcomeEOF = "eof"

// outcomeSessionDone 会话已经跑到终态：通道可能还开着（远端 agent 常驻），但这条会话讲完了。
//
// 参考实现是「读到 EOF 才算完」（`remote_deploy.py:224` 明确写了终态事件**不**直接结束）；
// 可远端 agent 只在 **stdin 断开**时才退出（`agent_stdio.py:204-227`），而客户端在收尾前不会
// 断 stdin —— 于是 `session_done` 之后双方各等各的，`remote deploy` 永远不返回。
// 2026-10-27 用真 ssh 夹具实测到的就是这个形态：打完 `#2 session_done` 就再也不动，
// 只能 Ctrl-C。所以这里把「终态事件」本身当作结束信号（不再依赖一个永远不会来的 EOF）。
const outcomeSessionDone = "session_done"

// rememberTerminal 把终态事件自带的结论记下来。
//
// `session_done` 的 `payload` 里就有 `state` 与 `summary`（远端为什么停，往往只在这里说），
// 而 `session.list` 那一行的 `summary` 常是 `null` —— 只问 `session.list` 会得到「ERROR，没有下文」。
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

// isTerminalEvent 终态事件集合：参考实现 `_is_terminal` 那一组，加上 `session_done`
// （远端引擎收尾时发的正是它，参考实现那组里反倒没有 —— 这正是那个「等不到」的根）。
func isTerminalEvent(event map[string]any) bool {
	switch asString(event["type"]) {
	case "done", "job_done", "job_error", "session_cancelled", "session_done":
		return true
	}
	return false
}

// pump 读事件直到通道 EOF（返回 `outcomeEOF`）或触到上限（返回 `"event_limit"` / `"timeout"`）。
//
// `read_timeout_s` 的语义是"**没有事件**持续多久算超时"：心跳帧同样算事件（远端确实在活着），
// 所以每次收到帧都重置计时器。注意必须先比较、**再**重置 —— v0.20.0 第一版写成了"先重置再比较"，
// 差值恒为 0，超时永不触发（实测：空闲流会把循环刷爆、测试挂死 25 分钟）。**次序照抄**。
func pump(channel DeployChannel, result *RemoteDeployResult, policy DecideFunc,
	options DeployOptions, sleep func(float64), clock func() float64,
	say func(string)) string {
	idleSince := clock()
	// D3（v0.56.180）：下面那次比较发生在 `ReadEvent()` **返回之后**，而读下面是一条阻塞的
	// `read(2)` —— 远端连上了却不说话时它永远不返回，`--idle-timeout` 一行都执行不到。
	// 所以再挂一个**墙钟兜底**：到点直接打断这次阻塞读（见 `idleWatch`）。
	watch := startIdleWatch(channel, options.ReadTimeoutS)
	defer watch.stop()
	for {
		event, ok, err := channel.ReadEvent()
		if err != nil || !ok {
			// 是"到点被我们打断的"，不是对端关的 —— 结论必须是 idle_timeout，不是正常结束。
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
		// 审批帧由 `Channel.ReadEvent` 原样返回（`approval: True`）—— **不在通道里自动应答**：
		// 本地策略必须先看到请求（v0.20.0 修的真实 bug）。
		if truthy(event["approval"]) {
			handleApproval(channel, result, event, policy, say)
		}
		// 终态事件 ⇒ 这条会话已经结束，不必再等通道 EOF（远端 agent 常驻，EOF 不会来）。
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

// idleWatch 是 `--idle-timeout` 的**墙钟兜底**（D3，v0.56.180）。
//
// 为什么非要它：`pump` 只在 **`ReadEvent() 返回之后**比一次时间，而读下面是一条阻塞的
// `read(2)`（`bufio.Reader` 没有任何读超时）。远端"连上了但不说话"时那次读永远不返回，
// 于是 `--idle-timeout 5` 可以挂到天荒地老 —— 用户看到的是"部署完了，命令却停在那儿"。
//
// 做法：到点就**关掉这条通道的输入并硬杀子进程**（`InterruptReader` = 能让阻塞读醒来的那一步）。
// 只对**真通道**（`*remote.Channel`）有效；金标/离线验收的假通道整段不参与 ——
// 它们的事件是脚本化的，本来就同步返回，超时由循环里那条比较负责（判据不变，金标也不动）。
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

// reset 收到一条事件就把表往后拨（`read_timeout_s` 量的是"多久**没有**事件"）。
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

// recordEvent 记事件（按 `seq` 去重：重连补发会与已收到的事件重叠）。
//
// 去重条件逐字照抄：`isinstance(seq, int) and not isinstance(seq, bool)` —— **bool 不参与**
// （`True` 在 Python 里是 int，但这一条显式排除它），其余任何类型都不过滤。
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

// handleApproval 审批：**本地策略**裁决后回传给远端（T3 永不自动放行由策略保证）。
//
// 字段来源有两处：协议帧的 `approval_request(...)`（`tier`/`danger`/`detail`/`request_id`
// 在**帧顶层**）与 `payload` 里的原始 worker 字段（`command`/`description` 等）——
// 两边都取一次，别让"命令内容为空"这种事让用户看不见自己在批什么。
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

// attachPolicy 把本地策略挂到通道上（假通道可能不接受赋值 → 吞掉）。
func attachPolicy(channel DeployChannel, policy DecideFunc) {
	func() {
		defer func() { _ = recover() }()
		channel.SetOnApproval(func(params map[string]any) bool { return policy(params) })
	}()
}

// openDeployChannel 开一条通道：失败时**说一句人话**（`say` 是参考实现 `_open` 的行为），
// 然后把错误交给调用方（参考实现返回 `None`；Go 用 error 表达同一件事）。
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

// closeChannel 关通道（**关不掉就吞**，别卡住 UI；参考实现 `contextlib.suppress`）。
func closeChannel(channel DeployChannel) {
	func() {
		defer func() { _ = recover() }()
		channel.Close()
	}()
}

// maybeBootstrap 按 `remote.plan_bootstrap` 决策要不要推包，然后（需要时）推。**全程失败不抛**。
//
// 逐句对位参考实现：probe → `plan_bootstrap`（**纯函数**，不需要注入）→ `say` 决策行 →
// `blocked`/`reuse` 两条短路（`force` 时都不短路）→ 真推 → `{"action": "push", …}`；
// 任何一步抛异常 → `{"action": "skipped", …}`（`contextlib.suppress(Exception)` 的等价物）。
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
	// `plan_bootstrap(target, bundle, probe_result=…)`：参考实现这一步**不给 force**
	// （force 只影响"要不要真的推"），所以第四个参数固定 false。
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

// ── 小工具（Python 语义；本包内已有的口径不重复造）────────────────────────────

// maxReconnectsOf 取重连上限（nil → 参考实现的 2）。
func maxReconnectsOf(options DeployOptions) int {
	if options.MaxReconnects == nil {
		return 2
	}
	return *options.MaxReconnects
}

// maxEventsOf 取事件上限（nil → 参考实现的 20000；显式 0 = 不限）。
func maxEventsOf(options DeployOptions) int {
	if options.MaxEvents == nil {
		return 20000
	}
	return *options.MaxEvents
}

// seqIntStrict 复刻 `isinstance(x, int) and not isinstance(x, bool)`：JSON 整数（`json.Number`
// 的整数字面量）与 Go 整数算数；`bool` / 浮点 / 字符串都**不算**。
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

// seqInt 复刻 `isinstance(x, int)`（**bool 也算** —— `isinstance(True, int)` 为真）。
func seqInt(value any) (int, bool) {
	if flag, ok := value.(bool); ok {
		if flag {
			return 1, true
		}
		return 0, true
	}
	return seqIntStrict(value)
}

// pyStr 复刻 f-string 里的 `str(x)`（`None` → `"None"`、`True` → `"True"`）。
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

// pyStrOr 复刻 `str(x or "")`（假值 → 给的值）。
func pyStrOr(value string, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

// pyOr 复刻 `a or b`（假值取右边）。
func pyOr(left any, right any) any {
	if truthy(left) {
		return left
	}
	return right
}

// errorTypeName 复刻 `type(exc).__name__`（Go 的 `%T` 去掉包路径与指针星号）。
//
// 能自己报名字的（`PyTypeName()`）优先 —— 这是**注入点把 Python 异常类名带进契约**的唯一一处
// （与 `internal/httpapi` 的 `pyTypeNamer`、`internal/folderpick` 的 `goldenOSError` 同一手法）：
// "打开通道失败：RuntimeError: ssh 连不上" 这一类文案里的 `RuntimeError` 是**参考实现的形状**，
// 靠 `%T` 永远对不上。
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

// firstRunes 复刻 `text[:n]`（**按字符**，不是按字节）。
func firstRunes(text string, limit int) string {
	return pytext.TruncateRunes(text, limit)
}

// roundHalfEven2 复刻 `round(x, 2)`（**就近取偶**）。用 `math.RoundToEven` 而不是
// `math.Round`：`round(0.125, 2) == 0.12`（Python 在二进制精确值上就是取偶），
// 而 `math.Round` 会给 0.13（§10.4 第 12 条的同族坑）。
func roundHalfEven2(value float64) float64 {
	return math.RoundToEven(value*100) / 100
}

// formatFixed1 复刻 `f"{x:.1f}"`（Python 的定点一位小数；负数也要对）。
func formatFixed1(value float64) string {
	return strconv.FormatFloat(value, 'f', 1, 64)
}

// orderedFromMap 把普通 map 折成保序对象（键**排序**：Go 的 map 无序，同 `internal/connections`
// 既有的 `asObject` 口径 —— 这不是"对平参考实现的键序"，而是给一个确定性形状，
// 参考实现那边的键序由 dict 插入序给；两者的差异登记在 docs）。
func orderedFromMap(source map[string]any) *pyjson.Object {
	return asObject(source)
}
