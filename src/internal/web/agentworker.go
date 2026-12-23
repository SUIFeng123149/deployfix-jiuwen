package web

// W7：`agent_stdio` 的会话执行器 —— 把 `LiveSession` 折成协议层要的那六件事。
//
// 参考实现 `agent_stdio.py:146 _default_worker_factory`：
//
//	from deployfix.web.app import SessionWorker
//	return SessionWorker(location, _load_config(), session_id, mission=mission)
//
// 也就是"**同一份** Web 会话执行器"（线程 + 事件队列 + 阻塞审批桥 + 取消）。这一层照抄那个装配，
// 判据一个都不重造：会话本体是 `LiveSession`（`live.go`）、跑一遍是 `RunSession`（`run.go`，
// 生产 Runner）、部署方式落定是 `sessionDeployMode`（`deploymode.go`）。
//
// 两条与参考实现逐字对齐的口径：
//
//  1. **`autoDeploy` 不额外传递**：worker 的语义只有 `mission="bringup"`（部署托底）与
//     `mission=""`（诊断），是否部署由调用方（`session.start`）按 `auto_deploy`/意图折算成
//     `mission` —— 这也是 `agent_stdio.py` docstring 里写明的既有行为；
//  2. **不登记进 `_WORKERS`**：参考实现的 `_default_worker_factory` 只是 `SessionWorker(...)`
//     的构造（`__init__` 里 `_subscribe_bus()`），**没有**把它塞进 Web 的会话表；协议层自己
//     持有 `_sessions`。Go 侧一样：这条链的会话 id 由 agent 进程生成，不属于 Web 的 id 空间。

import (
	"deployfix/src/internal/pyjson"
)

// AgentWorker 是 `LiveSession` 的协议层视图（逐条对位 `agent_stdio.WorkerLike`）。
type AgentWorker struct{ session *LiveSession }

// SessionID `worker.session_id`（进每一帧 `event` / `approval.request` 的 params）。
func (w *AgentWorker) SessionID() string { return w.session.ID }

// Queue 事件队列（**保序**：relay 只按 `seq` 顺序消费，不重排、不丢）。
//
// 交出去的是**快照**（`EventQueue.Snapshot` 的副本）—— relay 会在自己的 goroutine 里遍历它，
// 直接交出内部切片就是数据竞争（与 `sessions.go` 里各处的口径一致）。
func (w *AgentWorker) Queue() []*pyjson.Object { return w.session.Queue().Snapshot() }

// Done 事件泵是否已退出（`worker.done`）。
func (w *AgentWorker) Done() bool { return w.session.Done() }

// Start 起后台执行（`SessionWorker.start()`）。
func (w *AgentWorker) Start() { w.session.Start() }

// Cancel 取消会话（置标志 + 释放挂起审批；返回是否真的取消了）。
func (w *AgentWorker) Cancel() bool { return w.session.Cancel() }

// ResolveApproval 审批回传（`worker.resolve_approval(req_id, approved)`）。
func (w *AgentWorker) ResolveApproval(requestID string, allow bool) bool {
	return w.session.ResolveApproval(requestID, allow)
}

// Session 取回会话本体（验收要读 `result` / `Pending` / 总线）。
func (w *AgentWorker) Session() *LiveSession { return w.session }

// SpawnAgentWorker 造一条**由协议层（`agent_stdio`）驱动**的会话（参考实现的
// `_default_worker_factory` 本体），**不** `Start()`（起跑由协议层在 `session.start` 里做）。
//
// `session_id` 由调用方给：参考实现就是从 `session.start` 那个 id 传进来的。
func (w *Workers) SpawnAgentWorker(sessionID, location, mission string) (*AgentWorker, error) {
	config := map[string]any{}
	if w.Config != nil {
		config = w.Config()
	}
	// `SessionWorker.__init__` 的部署方式落定（"空 = 用配置里的 mode"）—— 走**同一份判据**
	// （`sessionDeployMode`，`deploymode.go`），不在这条链上重造第二份。
	deployMode, err := sessionDeployMode("", config)
	if err != nil {
		return nil, err
	}
	session := NewLiveSession(sessionID, location, mission, nil, nil, config)
	session.DeployMode = deployMode
	session.NewRequestID = w.NewRequestID
	if w.Runner == nil {
		return nil, &HTTPError{Status: 500,
			Message: "活会话没有装 Runner（引擎装配不全）"}
	}
	session.SetRunner(w.Runner)
	session.SubscribeBus()
	return &AgentWorker{session: session}, nil
}
