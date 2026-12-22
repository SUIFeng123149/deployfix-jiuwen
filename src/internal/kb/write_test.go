package kb_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/kb"
)

// G1 写面的**真 sqlite** 单测（P2 第二十五块）。
//
// 金标 `kbingest` 冻的是"发了哪条 SQL、参数是什么、次序与返回值"；它用的是**记账假件**，
// 冻不住"这些语句在同一条真连接上跑得通、`SELECT changes()` 真的对得上 `cursor.rowcount`"。
// 那个面只能这样钉：开一个**临时库**、真写、再读回来。
//
// `TestReadOnlyDSNAndWritesRejected`（只读底线）是它的对偶：检索面那条连接写不动，
// 写面这条连接写得动、而且**只在闸门开着时**才存在。

// writeConfig 是一个只落在临时目录里的知识库配置。
func writeConfig(t *testing.T) (map[string]any, string) {
	t.Helper()
	root := filepath.Join(t.TempDir(), "kb")
	return map[string]any{"kb": map[string]any{"path": root}},
		filepath.Join(root, kb.DBFileName)
}

// openAllGates 是"两道闸门都开着"的假环境（单测按需逐项开，见下面几条）。
func openAllGates(name string) string {
	if name == kb.EnvAllowWrite || name == kb.EnvAllowNetwork {
		return "1"
	}
	return ""
}

// closeAllGates 是"两道闸门都关着"。
func closeAllGates(string) string { return "" }

// TestWriteFaceOnRealSQLite 逐条走一遍写面：落案例（打码）→ 改状态 → 投票 → 计数 →
// 建索引 → 按来源删块。**每一条都读回来对账**（只看返回值 = 自证）。
func TestWriteFaceOnRealSQLite(t *testing.T) {
	config, dbPath := writeConfig(t)
	deps := kb.HarvestSystem(kb.SystemOptions{GateEnv: openAllGates})

	// ① 落案例：**落库那一份打码、返回那一份不打码**。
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

	// ② 改状态：命中 → true；不存在的 id → false（`rowcount > 0`）。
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

	// ③ 投票：`votes=votes+?` 累加；不存在的案例回 found=false（参考实现的 None）。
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

	// ④ 计数（`SELECT count(*) FROM cases`）。
	if count, hasRow, err := kb.CountCases(deps, config); err != nil || !hasRow || count != 1 {
		t.Fatalf("计数不对：count=%d hasRow=%v err=%v", count, hasRow, err)
	}

	// ⑤ write-through 索引 + ⑥ 按来源删块。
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

// TestKBWriteFaceGateClosedNeverTouchesPrimitives 写闸门关着时（**G 轨新加的那几条写面**）：
// 一个目录都不建、一个文件都不开，落痕哨兵恒 0，措辞是"未执行"（不是"试过了但失败"）。
//
// （`assembly_test.go` 的 `TestWriteGateClosedNeverTouchesPrimitives` 钉的是 P3 第十四块
// 落案例那条链；这一条钉的是本轮新加的五条入口 —— 两者判据不同，不合并。）
//
// 判别性：同一条调用在**闸门开着**时哨兵 +1、文件真的出现 —— 证明这道闸门不是"写死的永远关"。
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

	// 判别性：闸门开着 → 哨兵 +1、库文件真的出现。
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

// TestWriteStorePinsOneConnection `SELECT changes()` 必须与刚才那条 DML **同一条连接**。
//
// 这是 Go 侧**唯一**的驱动形态差异（`sqlite3.connect` 是单连接，`database/sql` 是连接池），
// 也是"案例明明改到了却回'不存在'"那个假结论的入口。
//
// ⚠ **实测订正（第十一批合并轮的反证，2026-09-22；见 `_scratch/probe_batch11_negative.log` ⑥）**：
// 这条判据**对「单独把 `systemSQLiteWrite.Open` 里那次 `db.Conn(ctx)` 去掉」不敏感** ——
// 探针真把那一步删掉，它**照样 PASS**（12 轮"写→数→读"全绿；那条注释原本自称"去掉会红"，
// 已被实测证伪，登记为教训 **233**）。原因**不是**判据写错，而是**修法①已经把修法②
// 变成不可观测**：生产游标"读完一行即收尾"（教训 219 的修法①）会把连接**立刻还回池子**，
// 于是同一个 `*sql.DB` 上的下一条查询照旧落到**同一条**连接、池子始终只有一条
// ⇒ 钉住与不钉住，在这个用法下行为**逐字节相同**。
// ⇒ 所以本判据钉住的是**行为面**（"12 轮写→数→读在真库上对得上"，它能抓住一切"收回的值
// 对不上"的形态），而 `pin` 那一层是**形状保险**（参考实现是单连接语义、Go 侧显式同形）——
// **单缺陷探针原理上打不到它**。想让"去掉 pin"可观测，得先造出**第二条连接**的场景
// （并发写 / 未收尾的行集）；那是另一条判据的事，本轮**如实登记，不硬造**。
//
// 判据是**多轮**：单轮在池子只有一条空闲连接时照样绿（那正是假绿），
// 所以这里交替做"写 → 数 → 读"，只要读数与写结果对不上就红。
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
