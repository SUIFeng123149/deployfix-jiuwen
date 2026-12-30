package web

import (
	"testing"
	"time"

	"deployfix/src/internal/jiuwenbridge"
)

func TestJiuwenApprovalWaitsForTheOwningSessionsBrowserCard(t *testing.T) {
	session := NewLiveSession("jiuwen-approval", "project", "diagnose",
		nil, nil, map[string]any{"approval": map[string]any{
			"timeout_s": 2, "heartbeat_s": 0.05,
		}})
	done := make(chan bool, 1)
	go func() {
		done <- session.JiuwenApproval(jiuwenbridge.RequestApproval{
			ID: "approval-1", Kind: "patch", Tier: 1,
			Description: "T1 项目内文件修改", Diff: "+config",
		})
	}()

	var reqID string
	deadline := make(chan struct{})
	go func() {
		for i := 0; i < 100; i++ {
			session.mu.Lock()
			order := append([]string{}, session.approvalOrder...)
			session.mu.Unlock()
			if len(order) > 0 {
				reqID = order[0]
				close(deadline)
				return
			}
			<-time.After(time.Millisecond)
		}
		close(deadline)
	}()
	<-deadline
	if reqID == "" || !session.ResolveApproval(reqID, true) {
		t.Fatal("Web session did not own a pending Jiuwen approval card")
	}
	if approved := <-done; !approved {
		t.Fatal("resolved browser approval was not returned to MCP")
	}
	kinds := queueKinds(session)
	if !containsKind(kinds, "approval_request") ||
		!containsKind(kinds, "approval_result") {
		t.Fatalf("approval bridge missed a card event: %v", kinds)
	}
}
