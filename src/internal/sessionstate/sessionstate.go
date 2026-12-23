// Package sessionstate 是**本地会话状态**的唯一词表（`sessions.state` 那一列）。
//
// 为什么需要它（v0.56.126，架构审查 R4）：这一列被三拨人写过 ——
//
//	· agent 的 11 态状态机（`internal/agent/state.go`）；
//	· web 的 worker 结局：`CANCELLED`（用户叫停，`web/run.go::recordCancelled`）、
//	  `BLOCKED`（部署前自检挡住，`recordBlocked`）、`ERROR`（准备阶段失败 / panic 兜底）；
//	· 以及历史遗留的远端投影。
//
// 而"哪些值算终态"以前散在三处：`gc.RecyclableStates`（6 个）、`agent.TerminalStates`（1 个）、
// `connections.TerminalStates`（5 个）。**漏一个的后果是那类会话永远不被回收** ——
// v0.42.0 就漏过 `BLOCKED`，于是"部署前被挡住"的会话永远堆在盘上。
//
// 三个词表**不该合并**，边界是：
//
//	· 本包 = **本地库列**的词表：agent 的 11 态 + 三个 worker 结局（CANCELLED / BLOCKED / ERROR）；
//	· `agent.TerminalStates` = **状态机**自己的终态（只有 HARVEST），回答的是"这台状态机还能不能走"；
//	· `connections.TerminalStates` = **远端线**上的会话状态（DONE / TIMEOUT …），是另一套传输契约，
//	  与本地库列不同源 —— 别拿本包的判据去判远端帧。
//
// 读这一列的判据（GC / 历史列表 / 续诊）以后一律走本包，不许再各写一份 set。
package sessionstate

// 声明序：agent 的 11 态（与 `agent.States()` 逐字对齐，守卫测试会比对）在前，
// worker 结局在后。顺序稳定，便于测试与大范围枚举。
var states = []string{
	"INTAKE", "FINGERPRINT", "DIAGNOSE", "PLAN", "APPROVE",
	"EXECUTE", "OBSERVE", "VERIFY", "SUCCESS", "HARVEST", "ESCALATE",
	// worker 结局（不是状态机的状态，是"这次会话怎么结束的"）
	"CANCELLED", "BLOCKED", "ERROR",
}

// terminal 是**终态集合**：这些值意味着"这台引擎里已经没有 worker 在跑它了"，
// 因此目录可以回收、`bg_pids.json` 里的残留可以清理。
//
// 注意 `SUCCESS` 也在内：它只是 HARVEST 前的一格，会话真的停在那儿时同样是终态。
var terminal = map[string]bool{
	"SUCCESS": true, "HARVEST": true, "ESCALATE": true,
	"CANCELLED": true, "BLOCKED": true, "ERROR": true,
}

// States 返回全部合法值（声明序的副本 —— 调用方改不动内部表）。
func States() []string {
	out := make([]string, len(states))
	copy(out, states)
	return out
}

// Valid 判断某个值是否在这张词表里。
//
// 用途：**写库前**的守卫（例如把终局结果回写 `sessions.state` 时）。
// 不做运行期强制 —— `sessions.state` 的 DDL 是冻结契约（`store.baseDDL` 与 Python 侧逐字对齐，
// 金标比 token 序列），加 CHECK 会让"新库"与"老库"行为分叉，而老库里本来就有历史值。
func Valid(state string) bool {
	for _, item := range states {
		if item == state {
			return true
		}
	}
	return false
}

// Terminal 判断某个值是否终态（"没有 worker 在跑它了"）。
//
// 未知值一律返回 false：宁可少回收一条，也不许把还在跑的会话当终态回收
// （`internal/gc` 的注释把这条写成了硬纪律）。
func Terminal(state string) bool { return terminal[state] }
