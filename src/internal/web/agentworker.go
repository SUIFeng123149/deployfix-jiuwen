package web

import (
	"deployfix/src/internal/pyjson"
)

type AgentWorker struct{ session *LiveSession }

// SessionID `worker.session_id`（进每一帧 `event` / `approval.request` 的 params）。
func (w *AgentWorker) SessionID() string { return w.session.ID }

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

func (w *AgentWorker) Session() *LiveSession { return w.session }

func (w *Workers) SpawnAgentWorker(sessionID, location, mission string) (*AgentWorker, error) {
	config := map[string]any{}
	if w.Config != nil {
		config = w.Config()
	}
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
