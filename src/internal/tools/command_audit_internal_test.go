package tools

import (
	"strings"
	"testing"

	"deployfix/src/internal/models"
	"deployfix/src/internal/pyjson"
)

// 本文件钉 v0.56.164（`CURRENT.md` 下一轮候选 ⑪）的三条口径：
//
//  1. 命令**开跑那一刻**先落一行（`exit_code` 为 NULL ⇒ "还在跑"），结束时回填真退出码；
//  2. 命令**根本没起来**（闸门关着）⇒ 把预落的那行撤掉 —— 留一条 NULL 就是凭空说"它还在跑"；
//  3. 没实现 `CommandAudit` 的装配**一个字节都不变**：还是结束时一次性 `AddCommand`。

// auditFakeStore 同时实现 `AuditStore` 与 `CommandAudit`，记录两条路各自被怎么走。
type auditFakeStore struct {
	started   []string // 每次 StartCommand 的 argv 拼串
	approvals []string // StartCommand / AddCommand 收到的 approval
	finished  map[int64]int
	reasons   map[int64]string // 没回填退出码时记的 end_reason（v0.56.171）
	dropped   []int64
	added     int // 走老路（结束时一次性落库）的次数
	nextID    int64
}

func newAuditFakeStore() *auditFakeStore {
	return &auditFakeStore{finished: map[int64]int{}, reasons: map[int64]string{}}
}

func (s *auditFakeStore) AddCommand(sessionID string, argv []string, tier int, approval string, exitCode *int) {
	s.added++
	s.approvals = append(s.approvals, approval)
}

func (s *auditFakeStore) AddPatch(sessionID string, path string, approved bool, diff string) {}

func (s *auditFakeStore) StartCommand(sessionID string, argv []string, tier int, approval string) (int64, error) {
	s.nextID++
	s.started = append(s.started, strings.Join(argv, " "))
	s.approvals = append(s.approvals, approval)
	return s.nextID, nil
}

func (s *auditFakeStore) FinishCommand(id int64, exitCode *int, endReason string) error {
	if exitCode != nil {
		s.finished[id] = *exitCode
	}
	if endReason != "" {
		s.reasons[id] = endReason
	}
	return nil
}

func (s *auditFakeStore) DiscardCommand(id int64) error {
	s.dropped = append(s.dropped, id)
	return nil
}

func auditCtx(t *testing.T, store AuditStore) *ToolContext {
	t.Helper()
	root := t.TempDir()
	ctx := NewToolContext(models.NewProjectProfile(root), models.NewEnvFingerprint(), root)
	ctx.Store = store
	ctx.SessionID = "s0123456789" // 没有会话 id 时审计整条跳过（`beginCommandAudit` 的第一道门）
	ctx.RequestApproval = func(ApprovalRequest) bool { return true }
	return ctx
}

func auditArgs() *pyjson.Object {
	return pyjson.NewObjectFrom(
		pyjson.F("argv", []any{"/bin/sh", "-c", "echo hi"}),
		pyjson.F("justification", "确认命令能跑通"),
	)
}

// TestExecCommandWritesTheAuditRowBeforeItRuns：真跑一条命令 ⇒ 先插 NULL 行、结束回填 0，
// 而且**不许**再走一次 `AddCommand`（否则一条命令两条账）。
func TestExecCommandWritesTheAuditRowBeforeItRuns(t *testing.T) {
	store := newAuditFakeStore()
	deps := System(SystemOptions{GateEnv: openGate})
	result := ExecCommand(deps, auditArgs(), auditCtx(t, store))
	if !result.OK {
		t.Fatalf("命令应当跑成功：%q", result.Output)
	}
	if len(store.started) != 1 {
		t.Fatalf("开跑前应当恰好插一行，实际 %v", store.started)
	}
	if !strings.Contains(store.started[0], "echo hi") {
		t.Errorf("预落的那行没写清是什么命令：%q", store.started[0])
	}
	code, done := store.finished[1]
	if !done {
		t.Fatalf("结束时没回填退出码：finished=%v dropped=%v", store.finished, store.dropped)
	}
	if code != 0 {
		t.Errorf("退出码应当回填 0，实际 %d", code)
	}
	if store.added != 0 {
		t.Errorf("实现了 CommandAudit 还走 AddCommand ⇒ 一条命令两条账（走老路 %d 次）", store.added)
	}
}

// TestExecCommandDropsTheAuditRowWhenTheCommandNeverStarted：闸门关着时命令一个进程都没起，
// 预落的那行必须撤掉 —— NULL 在 `deployed/lifecycle.go` 里的意思是"会话结束时还在跑"。
func TestExecCommandDropsTheAuditRowWhenTheCommandNeverStarted(t *testing.T) {
	store := newAuditFakeStore()
	deps := System(SystemOptions{GateEnv: func(string) string { return "" }})
	result := ExecCommand(deps, auditArgs(), auditCtx(t, store))
	if result.OK {
		t.Fatalf("闸门关着不该成功：%q", result.Output)
	}
	if !strings.Contains(result.Output, "闸门未开") {
		t.Errorf("文案要说清是闸门，不是命令失败：%q", result.Output)
	}
	if len(store.dropped) != 1 {
		t.Fatalf("命令没起来就该撤掉那行，实际 dropped=%v finished=%v", store.dropped, store.finished)
	}
	if len(store.finished) != 0 {
		t.Errorf("没跑成的命令不该回填退出码：%v", store.finished)
	}
	if store.added != 0 {
		t.Errorf("这条路径不该再走 AddCommand（撤掉即可），实际 %d 次", store.added)
	}
}

// TestExecCommandFallsBackWhenTheStoreHasNoStartRow：只实现 `AuditStore` 的装配（金标假件、
// 老实现）保持逐字老行为 —— 结束时一次性落库。
func TestExecCommandFallsBackWhenTheStoreHasNoStartRow(t *testing.T) {
	store := &plainAuditStore{}
	deps := System(SystemOptions{GateEnv: openGate})
	result := ExecCommand(deps, auditArgs(), auditCtx(t, store))
	if !result.OK {
		t.Fatalf("命令应当跑成功：%q", result.Output)
	}
	if store.added != 1 {
		t.Fatalf("没有 CommandAudit 时应走老路恰好一次，实际 %d 次", store.added)
	}
	if store.lastExit == nil || *store.lastExit != 0 {
		t.Errorf("老路也要带上真退出码：%v", store.lastExit)
	}
}

type plainAuditStore struct {
	added    int
	lastExit *int
}

func (s *plainAuditStore) AddCommand(sessionID string, argv []string, tier int, approval string, exitCode *int) {
	s.added++
	s.lastExit = exitCode
}

func (s *plainAuditStore) AddPatch(sessionID string, path string, approved bool, diff string) {}
