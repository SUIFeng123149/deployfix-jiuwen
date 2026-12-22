package web

// v0.56.72（用户报的「点了停止也停不下来」）：**准备阶段也要能停** —— 这一条钉它的落点。
//
// 背景（实测 `_scratch/round_p3/probe_switchback.ps1`）：`run.go` 以前**只在 agent 跑完那一刻**
// 查一次取消（`session.Cancelled()` → 把 state 标成 CANCELLED）。从 `PrepareProject`（clone）到
// `EnsureDeps`（依赖编排）这一整段既不推事件、也不理会 cancel ⇒ 用户点了停止只能干等，界面看着像坏了。
//
// 反证：把这几处 `if session.Cancelled()` 删掉 ⇒ 本文件必红。

import (
	"os"
	"strings"
	"testing"
)

func TestPreparePhaseHonoursCancel(t *testing.T) {
	raw, err := os.ReadFile("run.go")
	if err != nil {
		t.Fatalf("读 run.go 失败：%v", err)
	}
	source := string(raw)
	if got := strings.Count(source, "return nil, cancelledResult()"); got < 3 {
		t.Errorf("准备阶段至少要 3 处取消检查（clone 后 / 环境采集后 / 依赖编排后 / 自检前），实际 %d 处", got)
	}
	if !strings.Contains(source, "func cancelledResult() *pyjson.Object {") {
		t.Error("缺 cancelledResult：被叫停时也要给一个**同形状**的终局回报（state=CANCELLED）")
	}
	if !strings.Contains(source, `pyjson.F("state", "CANCELLED")`) {
		t.Error("准备阶段被叫停的终局状态必须是 CANCELLED")
	}
	// 被叫停的会话**也要进历史**：库行本来是 `agent.Run` 第一句写的，而准备阶段全在它前面
	// ⇒ 不补这一笔，会话会"凭空消失"（既不在进行中、也不在历史 —— 与用户第 1 条同类）。
	if got := strings.Count(source, "recordCancelled(db, session, profile)"); got < 3 {
		t.Errorf("准备阶段每处取消检查都要把会话写进历史，实际只有 %d 处", got)
	}
	if !strings.Contains(source, "func recordCancelled(db *store.Store, session *LiveSession, profile *models.ProjectProfile) {") {
		t.Error("缺 recordCancelled 的实现")
	}
}
