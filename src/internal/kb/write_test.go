package kb_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/kb"
)

// writeConfig 是一个只落在临时目录里的知识库配置。
func writeConfig(t *testing.T) (map[string]any, string) {
	t.Helper()
	root := filepath.Join(t.TempDir(), "kb")
	return map[string]any{"kb": map[string]any{"path": root}},
		filepath.Join(root, kb.DBFileName)
}

func openAllGates(name string) string {
	if name == kb.EnvAllowWrite || name == kb.EnvAllowNetwork {
		return "1"
	}
	return ""
}

// closeAllGates 是"两道闸门都关着"。
func closeAllGates(string) string { return "" }

func TestWriteFaceOnRealSQLite(t *testing.T) {
	config, dbPath := writeConfig(t)
	deps := kb.HarvestSystem(kb.SystemOptions{GateEnv: openAllGates})

	secret := "sk-live-abcdefghijklmnopqrstuvwxyz"
	c := &kb.FixCase{
		ID: "c1", SigHash: "sig1", Kind: "text", Stack: "compose",
		Symptom:   "启动失败 token=" + secret,
		RootCause: "端口冲突", Steps: []string{"docker compose up -d"},
		Verification: "verify ok", SessionID: "s1", Status: "candidate",
		CreatedAt: "2026-09-22T00:00:00+00:00",
	}
	if err := kb.UpsertCase(deps, config, c); err != nil {
		t.Fatalf("落案例失败：%v", err)
	}
	if !strings.Contains(c.Symptom, secret) {
		t.Fatalf("返回的那一份被改了（参考实现改的是局部变量）：%q", c.Symptom)
	}
	readOnly := kb.System(kb.SystemOptions{GateEnv: closeAllGates})
	store, err := kb.NewKBStore(readOnly, dbPath)
	if err != nil {
		t.Fatalf("只读打开刚落下的库失败：%v", err)
	}
	defer store.Close()
	row, err := store.GetCase("c1")
	if err != nil || row == nil {
		t.Fatalf("读回落下的案例失败：%v / %v", err, row)
	}
	if strings.Contains(row.Symptom, secret) {
		t.Errorf("落库那一份**没有打码**：%q", row.Symptom)
	}
	if row.Symptom == c.Symptom {
		t.Errorf("落库那一份与返回那一份一模一样（打码没生效？）：%q", row.Symptom)
	}

	if ok, err := kb.SetCaseStatus(deps, config, "c1", "confirmed"); err != nil || !ok {
		t.Fatalf("改状态没命中：%v / %v", ok, err)
	}
	if ok, err := kb.SetCaseStatus(deps, config, "nope", "confirmed"); err != nil || ok {
		t.Fatalf("不存在的案例竟然改成功：%v / %v", ok, err)
	}
	after, err := store.GetCase("c1")
	if err != nil || after == nil || after.Status != "confirmed" {
		t.Fatalf("状态没真的写进去：%v / %+v", err, after)
	}

	if votes, found, err := kb.AddVote(deps, config, "c1", 2); err != nil || !found || votes != 2 {
		t.Fatalf("第一次投票：votes=%d found=%v err=%v", votes, found, err)
	}
	if votes, found, err := kb.AddVote(deps, config, "c1", 1); err != nil || !found || votes != 3 {
		t.Fatalf("第二次投票没有累加：votes=%d found=%v err=%v", votes, found, err)
	}
	if votes, found, err := kb.AddVote(deps, config, "nope", 1); err != nil || found || votes != 0 {
		t.Fatalf("给不存在的案例投票应当回 found=false：votes=%d found=%v err=%v", votes, found, err)
	}
	if votes, found, err := kb.AddVote(deps, config, "c1", -1); err != nil || !found || votes != 2 {
		t.Fatalf("负票没有生效：votes=%d found=%v err=%v", votes, found, err)
	}

	if count, hasRow, err := kb.CountCases(deps, config); err != nil || !hasRow || count != 1 {
		t.Fatalf("计数不对：count=%d hasRow=%v err=%v", count, hasRow, err)
	}

	docs := kb.CaseDocs(&kb.FixCase{ID: "c1", SessionID: "s1", Stack: "compose",
		Symptom: "端口冲突", RootCause: "8080 被占", Steps: []string{"换个端口"}})
	if n, err := kb.IndexDocs(deps, config, docs); err != nil || n != len(docs) {
		t.Fatalf("建索引失败：n=%d err=%v", n, err)
	}
	if n, err := kb.IndexDocs(deps, config, docs); err != nil || n != len(docs) {
		t.Fatalf("重复建索引应当幂等（DELETE + INSERT）：n=%d err=%v", n, err)
	}
	removed, err := kb.DropDocs(deps, config, "session://%")
	if err != nil || removed != len(docs) {
		t.Fatalf("按来源删块：removed=%d（期望 %d）err=%v", removed, len(docs), err)
	}
	if removed, err := kb.DropDocs(deps, config, "session://%"); err != nil || removed != 0 {
		t.Fatalf("再删一次应当回 0（没有匹配）：removed=%d err=%v", removed, err)
	}
}

func TestKBWriteFaceGateClosedNeverTouchesPrimitives(t *testing.T) {
	config, dbPath := writeConfig(t)
	root := filepath.Dir(dbPath)
	closed := kb.HarvestSystem(kb.SystemOptions{GateEnv: closeAllGates})

	kb.ResetSentinels()
	if err := kb.UpsertCase(closed, config, &kb.FixCase{ID: "c1"}); !errors.Is(err, kb.ErrWriteGateClosed) {
		t.Fatalf("写闸门关着时 UpsertCase 必须回 ErrWriteGateClosed：%v", err)
	}
	if _, err := kb.SetCaseStatus(closed, config, "c1", "confirmed"); !errors.Is(err, kb.ErrWriteGateClosed) {
		t.Fatalf("写闸门关着时 SetCaseStatus 必须回 ErrWriteGateClosed：%v", err)
	}
	if _, _, err := kb.AddVote(closed, config, "c1", 1); !errors.Is(err, kb.ErrWriteGateClosed) {
		t.Fatalf("写闸门关着时 AddVote 必须回 ErrWriteGateClosed：%v", err)
	}
	if _, err := kb.DropDocs(closed, config, "x%"); !errors.Is(err, kb.ErrWriteGateClosed) {
		t.Fatalf("写闸门关着时 DropDocs 必须回 ErrWriteGateClosed：%v", err)
	}
	if _, err := kb.IndexDocs(closed, config, []kb.KBDoc{{DocID: "d1"}}); !errors.Is(err, kb.ErrWriteGateClosed) {
		t.Fatalf("写闸门关着时 IndexDocs 必须回 ErrWriteGateClosed：%v", err)
	}
	if calls := kb.WriteCalls(); calls != 0 {
		t.Errorf("写闸门关着却记到了 %d 次写落痕", calls)
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Errorf("写闸门关着却建了目录 %s（err=%v）", root, err)
	}
	if !strings.Contains(kb.ErrWriteGateClosed.Error(), "未执行") {
		t.Errorf("闸门文案必须说「未执行」：%q", kb.ErrWriteGateClosed.Error())
	}

	kb.ResetSentinels()
	opened := kb.HarvestSystem(kb.SystemOptions{GateEnv: openAllGates})
	if err := kb.UpsertCase(opened, config, &kb.FixCase{ID: "c9", Status: "candidate",
		CreatedAt: "2026-09-22T00:00:00+00:00"}); err != nil {
		t.Fatalf("写闸门开着时 UpsertCase 不该报错：%v", err)
	}
	if calls := kb.WriteCalls(); calls != 1 {
		t.Errorf("一次写操作应当记一次落痕：%d", calls)
	}
	if _, err := os.Stat(dbPath); err != nil {
		t.Errorf("闸门开着却没有落下 %s：%v", kb.DBFileName, err)
	}
}

func TestWriteStorePinsOneConnection(t *testing.T) {
	config, _ := writeConfig(t)
	deps := kb.HarvestSystem(kb.SystemOptions{GateEnv: openAllGates})
	for index := 0; index < 12; index++ {
		id := "c" + string(rune('a'+index))
		if err := kb.UpsertCase(deps, config, &kb.FixCase{ID: id, Status: "candidate",
			CreatedAt: "2026-09-22T00:00:00+00:00"}); err != nil {
			t.Fatalf("第 %d 轮落案例失败：%v", index, err)
		}
		if ok, err := kb.SetCaseStatus(deps, config, id, "confirmed"); err != nil || !ok {
			t.Fatalf("第 %d 轮改状态没命中（`changes()` 掉到了另一条连接上？）：%v / %v", index, ok, err)
		}
		if votes, found, err := kb.AddVote(deps, config, id, 1); err != nil || !found || votes != 1 {
			t.Fatalf("第 %d 轮投票没命中：votes=%d found=%v err=%v", index, votes, found, err)
		}
		if count, _, err := kb.CountCases(deps, config); err != nil || count != index+1 {
			t.Fatalf("第 %d 轮计数不对：count=%d err=%v", index, count, err)
		}
	}
}
