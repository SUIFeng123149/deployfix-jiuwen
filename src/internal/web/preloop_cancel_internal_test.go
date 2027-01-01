package web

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
	if got := strings.Count(source, "recordCancelled(db, session, profile)"); got < 3 {
		t.Errorf("准备阶段每处取消检查都要把会话写进历史，实际只有 %d 处", got)
	}
	if !strings.Contains(source, "func recordCancelled(db *store.Store, session *LiveSession, profile *models.ProjectProfile) {") {
		t.Error("缺 recordCancelled 的实现")
	}
}
