package kb_test

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/kb"
	"deployfix/src/internal/pyjson"

	_ "modernc.org/sqlite"
)

// 写面（P3 第十四块）的**真原语**单测：真 sqlite 临时库、真 FTS5（trigram）、真只读读回。
//
// 为什么不打桩：金标 `kbharvest` 冻的是"写了哪几条 SQL + 参数"（假连接）；
// "这些 SQL 在真库上真的建出表、真的落进去、真的能被检索到"只有真 sqlite 能回答
// （docs §10.4 第 12 条：全树级/驱动级的东西不属于金标那一层）。

// harvestFixture 造一个"写闸门开着"的生产装配 + 一个临时知识库目录。
func harvestFixture(t *testing.T) (kb.HarvestDeps, map[string]any, string) {
	t.Helper()
	root := filepath.Join(t.TempDir(), "kb")
	config := map[string]any{"kb": map[string]any{"path": root}}
	getenv := func(name string) string {
		if name == kb.EnvAllowWrite {
			return "1"
		}
		return ""
	}
	return kb.HarvestSystem(kb.SystemOptions{GateEnv: getenv}), config, filepath.Join(root, kb.DBFileName)
}

// readFixture 是只读那一份（检索面），闸门全关（只读不需要闸门）。
func readFixture() kb.Deps {
	return kb.System(kb.SystemOptions{GateEnv: func(string) string { return "" }})
}

func harvestInput() kb.HarvestInput {
	return kb.HarvestInput{
		SessionID:    "s1",
		ProjectRoot:  "/proj",
		DeployMethod: "compose",
		Stack:        "node",
		Commands: []*pyjson.Object{
			// 噪声（ls）→ 跳过
			pyjson.NewObjectFrom(pyjson.F("argv", []any{"ls", "-la"}),
				pyjson.F("exit_code", 0), pyjson.F("tier", 1)),
			// 写级命令（argv 是**数组**：单测口径）→ 沉淀
			pyjson.NewObjectFrom(pyjson.F("argv", []any{"docker", "compose", "up", "-d"}),
				pyjson.F("exit_code", 0), pyjson.F("tier", 2)),
			// 失败命令（exit_code != 0）→ 跳过
			pyjson.NewObjectFrom(pyjson.F("argv", []any{"npm", "run", "build"}),
				pyjson.F("exit_code", 1), pyjson.F("tier", 1)),
			// 只读级（tier 0）→ 跳过
			pyjson.NewObjectFrom(pyjson.F("argv", []any{"docker", "ps"}),
				pyjson.F("exit_code", 0), pyjson.F("tier", 0)),
		},
		Patches: []*pyjson.Object{
			pyjson.NewObjectFrom(pyjson.F("path", "docker-compose.yml"),
				pyjson.F("diff", "--- a/x\n+++ b/x\n-old\n+new\n+second\n")),
			pyjson.NewObjectFrom(pyjson.F("path", nil), pyjson.F("diff", "")),
		},
		Summary:       "compose 起不来：端口被占，改端口后恢复",
		FailingOutput: "Error response from daemon: driver failed programming external connectivity",
		EnvSnapshot: pyjson.NewObjectFrom(
			pyjson.F("hostname", "box"),
			// 打码是**按特征**匹配的（键名不进匹配面）：值本身得带 `key=value` 那种形状。
			pyjson.F("password", "password=hunter2secret"),
			pyjson.F("cpu_count", 8),
		),
	}
}

// TestHarvestSessionWritesRealCase 真 sqlite：案例真的落进 `cases` 表（14 列齐全），
// 落库那一份**打了码**、返回那一份**没打码**（参考实现的实际行为，见 harvest.go 文件头）。
func TestHarvestSessionWritesRealCase(t *testing.T) {
	deps, config, dbPath := harvestFixture(t)
	input := harvestInput()
	input.Summary = "compose 起不来：token=abcdef123456 失效"
	input.FailingOutput = "Error response from daemon: token=abcdef123456 连接被拒"

	caseRow, err := kb.HarvestSession(deps, config, input)
	if err != nil {
		t.Fatalf("HarvestSession 失败：%v", err)
	}
	if caseRow == nil {
		t.Fatal("HarvestSession 没有回案例")
	}
	if !strings.HasPrefix(caseRow.ID, kb.HarvestIDPrefix) || len(caseRow.ID) != 11 {
		t.Errorf("案例 id 形状不对（`c` + 10 hex）：%q", caseRow.ID)
	}
	if caseRow.Status != kb.HarvestStatus || caseRow.Verification != kb.HarvestVerification {
		t.Errorf("status / verification 不对：%q / %q", caseRow.Status, caseRow.Verification)
	}
	if caseRow.Votes != 0 {
		t.Errorf("votes 默认 0：%d", caseRow.Votes)
	}
	if caseRow.CreatedAt == "" || !strings.HasSuffix(caseRow.CreatedAt, "+00:00") {
		t.Errorf("created_at 必须是 UTC ISO（+00:00）：%q", caseRow.CreatedAt)
	}
	// 步骤：写级命令 + 两条 patch（噪声/失败/只读命令都不在里面）。
	wantSteps := []string{
		"docker compose up -d",
		"修改 docker-compose.yml: -old ... +new ... +second",
		"修改 ?",
	}
	if strings.Join(caseRow.Steps, "|") != strings.Join(wantSteps, "|") {
		t.Errorf("步骤不对：%v", caseRow.Steps)
	}
	// 返回那一份**没打码**（参考实现 `model_copy` 只改局部变量）。
	if !strings.Contains(caseRow.Symptom, "token=abcdef123456") {
		t.Errorf("返回的案例不该被打码（照抄参考实现）：%q", caseRow.Symptom)
	}
	if !strings.Contains(caseRow.RootCause, "token=abcdef123456") {
		t.Errorf("root_cause 同样不该被打码：%q", caseRow.RootCause)
	}
	if value, _ := caseRow.EnvSnapshot.Get("password"); value != "password=hunter2secret" {
		t.Errorf("返回的 env_snapshot 不该被打码：%v", value)
	}

	// 真库那一份：用**只读**读面读回来（这条链就是"知识库长了一条"）。
	store, err := kb.NewKBStore(readFixture(), dbPath)
	if err != nil {
		t.Fatalf("只读打开真库失败：%v", err)
	}
	defer store.Close()
	stored, err := store.GetCase(caseRow.ID)
	if err != nil {
		t.Fatalf("读回案例失败：%v", err)
	}
	if stored == nil {
		t.Fatal("案例没有落进 cases 表")
	}
	if stored.SigHash != caseRow.SigHash || stored.Kind != caseRow.Kind ||
		stored.Stack != "node" || stored.DeployMethod != "compose" || stored.SessionID != "s1" {
		t.Errorf("落库字段不对：%+v", stored)
	}
	if stored.Status != kb.HarvestStatus || stored.Votes != 0 {
		t.Errorf("落库的 status/votes 不对：%q / %d", stored.Status, stored.Votes)
	}
	// 打码：symptom / root_cause / steps 里的密钥与 password 值必须已经变成 ••••。
	for _, text := range []string{stored.Symptom, stored.RootCause, strings.Join(stored.Steps, " ")} {
		if strings.Contains(text, "abcdef123456") {
			t.Errorf("落库文本没有打码：%q", text)
		}
	}
	if value, _ := stored.EnvSnapshot.Get("password"); value == "password=hunter2secret" {
		t.Errorf("落库的 env_snapshot 没有打码：%v", value)
	}
	if value, _ := stored.EnvSnapshot.Get("cpu_count"); value == nil {
		t.Error("env_snapshot 的非字符串值应当原样保留")
	}
	// 签名：只读面按 sig_hash 也能查到（签名 fast-path 的闭环）。
	bySig, err := store.GetCaseBySignature(caseRow.SigHash)
	if err != nil || bySig == nil || bySig.ID != caseRow.ID {
		t.Errorf("按签名查不到刚落的那条：%v / %+v", err, bySig)
	}
}

// TestHarvestIndexCaseMakesCaseSearchable 真 FTS5：写完索引之后，真检索（trigram BM25）
// 能命中新案例（write-through 索引的**用户可见后果**）。
func TestHarvestIndexCaseMakesCaseSearchable(t *testing.T) {
	deps, config, dbPath := harvestFixture(t)
	caseRow, err := kb.HarvestSession(deps, config, harvestInput())
	if err != nil {
		t.Fatalf("HarvestSession 失败：%v", err)
	}
	count, err := kb.HarvestIndexCase(deps, config, caseRow)
	if err != nil {
		t.Fatalf("HarvestIndexCase 失败：%v", err)
	}
	if count < 1 {
		t.Fatalf("至少应当有一个分块，实际 %d", count)
	}
	index, err := kb.NewBM25Index(readFixture(), dbPath)
	if err != nil {
		t.Fatalf("只读打开索引失败：%v", err)
	}
	defer index.Close()
	hits, err := index.Search("docker compose 端口", 10)
	if err != nil {
		t.Fatalf("检索失败：%v", err)
	}
	if len(hits) == 0 {
		t.Fatal("新案例没有进入检索索引（write-through 断了）")
	}
	docID, _ := hits[0].Get("doc_id")
	want := kb.IndexDocIDPrefix + caseRow.ID + ":0"
	if docID != want {
		t.Errorf("命中的 doc_id 不对：%v（期望 %s）", docID, want)
	}
	title, _ := hits[0].Get("title")
	if title != kb.IndexTitlePrefix+caseRow.ID+" (node)" {
		t.Errorf("索引标题不对：%v", title)
	}
	url, _ := hits[0].Get("url")
	if url != kb.IndexURLScheme+"s1" {
		t.Errorf("索引 url 不对：%v", url)
	}
}

// TestHarvestIndexCaseConfigGate `[kb].index_on_harvest` 的假值回落（缺省 True）。
func TestHarvestIndexCaseConfigGate(t *testing.T) {
	deps, config, _ := harvestFixture(t)
	caseRow, err := kb.HarvestSession(deps, config, harvestInput())
	if err != nil {
		t.Fatalf("HarvestSession 失败：%v", err)
	}
	for _, value := range []any{false, 0, "", nil} {
		blocked := map[string]any{"kb": map[string]any{"path": config["kb"].(map[string]any)["path"],
			kb.IndexOnHarvestKey: value}}
		count, err := kb.HarvestIndexCase(deps, blocked, caseRow)
		if err != nil || count != 0 {
			t.Errorf("index_on_harvest=%v 应当短路成 0（实际 %d / %v）", value, count, err)
		}
	}
	allowed := map[string]any{"kb": map[string]any{"path": config["kb"].(map[string]any)["path"],
		kb.IndexOnHarvestKey: 1}}
	if count, err := kb.HarvestIndexCase(deps, allowed, caseRow); err != nil || count == 0 {
		t.Errorf("index_on_harvest=1 应当照写（实际 %d / %v）", count, err)
	}
}

// TestHarvestSessionIdempotent 同一个 id 落两次 → 仍然只有一行（INSERT OR REPLACE）。
func TestHarvestSessionIdempotent(t *testing.T) {
	deps, config, dbPath := harvestFixture(t)
	// 把 UUID 钉死，两次就落到同一个 id 上（生产是随机源；这里要的是"重复落不涨行数"）。
	deps.UUID = func() string { return "0123456789abcdef0123456789abcdef" }
	if _, err := kb.HarvestSession(deps, config, harvestInput()); err != nil {
		t.Fatalf("第一次落案例失败：%v", err)
	}
	if _, err := kb.HarvestSession(deps, config, harvestInput()); err != nil {
		t.Fatalf("第二次落案例失败：%v", err)
	}
	conn, err := sql.Open("sqlite", kb.ReadOnlyDSN(dbPath))
	if err != nil {
		t.Fatalf("打开真库失败：%v", err)
	}
	defer func() { _ = conn.Close() }()
	var count int
	if err := conn.QueryRow("SELECT COUNT(*) FROM cases").Scan(&count); err != nil {
		t.Fatalf("计数失败：%v", err)
	}
	if count != 1 {
		t.Errorf("同一个 id 落两次应当只有一行（INSERT OR REPLACE），实际 %d 行", count)
	}
}

// TestHarvestStepsPythonSemantics 逐档钉 Python 语义（本节最容易"顺手改好"的地方）。
func TestHarvestStepsPythonSemantics(t *testing.T) {
	cases := []struct {
		name     string
		commands []*pyjson.Object
		want     []string
		wantErr  bool
	}{
		{
			// 生产链上 argv 是**JSON 文本**（SessionStore.commands 不解析）⇒ Python 逐字符连接。
			name: "argv 是 JSON 文本（生产真实形状）",
			commands: []*pyjson.Object{pyjson.NewObjectFrom(
				pyjson.F("argv", `["docker","up"]`), pyjson.F("exit_code", 0), pyjson.F("tier", 1))},
			want: []string{`[ " d o c k e r " , " u p " ]`},
		},
		{
			name: "argv 是数组",
			commands: []*pyjson.Object{pyjson.NewObjectFrom(
				pyjson.F("argv", []any{"npm", "install"}), pyjson.F("exit_code", 0), pyjson.F("tier", 1))},
			want: []string{"npm install"},
		},
		{
			name: "exit_code 是字符串 0 → 不等于 0（跳过）",
			commands: []*pyjson.Object{pyjson.NewObjectFrom(
				pyjson.F("argv", []any{"npm", "install"}), pyjson.F("exit_code", "0"), pyjson.F("tier", 1))},
			want: []string{},
		},
		{
			name: "exit_code 缺失 → 跳过",
			commands: []*pyjson.Object{pyjson.NewObjectFrom(
				pyjson.F("argv", []any{"npm", "install"}), pyjson.F("tier", 1))},
			want: []string{},
		},
		{
			name: "tier 是字符串 2 / 浮点 2.9 / 布尔 True 都算 ≥1",
			commands: []*pyjson.Object{
				pyjson.NewObjectFrom(pyjson.F("argv", []any{"a"}), pyjson.F("exit_code", 0), pyjson.F("tier", "2")),
				pyjson.NewObjectFrom(pyjson.F("argv", []any{"b"}), pyjson.F("exit_code", 0), pyjson.F("tier", 2.9)),
				pyjson.NewObjectFrom(pyjson.F("argv", []any{"c"}), pyjson.F("exit_code", 0), pyjson.F("tier", true)),
			},
			want: []string{"a", "b", "c"},
		},
		{
			name: "tier 是 ['abc'] / 非法字符串 → 响亮报错（参考实现抛 ValueError）",
			commands: []*pyjson.Object{pyjson.NewObjectFrom(
				pyjson.F("argv", []any{"npm", "install"}), pyjson.F("exit_code", 0), pyjson.F("tier", "abc"))},
			wantErr: true,
		},
		{
			name: "argv 列表里有非字符串 → 响亮报错（参考实现 join 抛 TypeError）",
			commands: []*pyjson.Object{pyjson.NewObjectFrom(
				pyjson.F("argv", []any{1, 2}), pyjson.F("exit_code", 0), pyjson.F("tier", 1))},
			wantErr: true,
		},
		{
			name: "argv 是数字 → 响亮报错（参考实现下标访问抛 TypeError）",
			commands: []*pyjson.Object{pyjson.NewObjectFrom(
				pyjson.F("argv", 5), pyjson.F("exit_code", 0), pyjson.F("tier", 1))},
			wantErr: true,
		},
		{
			name: "argv 空/None → 跳过",
			commands: []*pyjson.Object{
				pyjson.NewObjectFrom(pyjson.F("argv", []any{}), pyjson.F("exit_code", 0), pyjson.F("tier", 1)),
				pyjson.NewObjectFrom(pyjson.F("argv", nil), pyjson.F("exit_code", 0), pyjson.F("tier", 1)),
				pyjson.NewObjectFrom(pyjson.F("exit_code", 0), pyjson.F("tier", 1)),
			},
			want: []string{},
		},
	}
	for _, item := range cases {
		t.Run(item.name, func(t *testing.T) {
			steps, err := kb.HarvestSteps(item.commands, nil)
			if item.wantErr {
				if err == nil {
					t.Fatalf("这一档必须响亮报错（不然就是静默假成功）：%v", steps)
				}
				return
			}
			if err != nil {
				t.Fatalf("不该报错：%v", err)
			}
			if strings.Join(steps, "|") != strings.Join(item.want, "|") {
				t.Errorf("步骤不对：%v（期望 %v）", steps, item.want)
			}
		})
	}
}

// TestHarvestPatchSteps 补丁那一段：`+++`/`---` 不算增删行、最多 4 行、每行 120 码点、
// 三行之间用 `" ... "` 连接（`str.splitlines` 的换行口径也在这里）。
func TestHarvestPatchSteps(t *testing.T) {
	diff := "--- a/f\r\n+++ b/f\n context\n-旧的一行" + strings.Repeat("长", 200) + "\n+新的一行\n"
	steps, err := kb.HarvestSteps(nil, []*pyjson.Object{
		pyjson.NewObjectFrom(pyjson.F("path", "f"), pyjson.F("diff", diff)),
	})
	if err != nil {
		t.Fatalf("补丁解析失败：%v", err)
	}
	if len(steps) != 1 {
		t.Fatalf("应当一条步骤：%v", steps)
	}
	if !strings.HasPrefix(steps[0], "修改 f: -旧的一行") {
		t.Errorf("增删行摘要不对：%q", steps[0])
	}
	if !strings.Contains(steps[0], " ... +新的一行") {
		t.Errorf("两行之间应当用 ' ... ' 连接：%q", steps[0])
	}
	if runes := len([]rune(steps[0])); runes > len("修改 f: ")+121+len(" ... ")+6 {
		t.Errorf("每行应当截到 120 码点：%d 字", runes)
	}
}

// TestCaseFromObjectRoundTrip `FixCase.Object()` → `CaseFromObject` 往返无损（agent 两个注入点之间）。
func TestCaseFromObjectRoundTrip(t *testing.T) {
	original := &kb.FixCase{
		ID: "c1", SigHash: "h", Kind: "structured", Stack: "node", DeployMethod: "compose",
		Symptom: "s", RootCause: "r", Steps: []string{"a", "b"}, Verification: "v",
		SessionID: "s1", EnvSnapshot: pyjson.NewObjectFrom(pyjson.F("k", "v")),
		Status: "candidate", Votes: 3, CreatedAt: "2026-01-01T00:00:00+00:00",
	}
	back, err := kb.CaseFromObject(original.Object())
	if err != nil {
		t.Fatalf("往返失败：%v", err)
	}
	if pyjson.CanonicalString(back.Object()) != pyjson.CanonicalString(original.Object()) {
		t.Errorf("往返之后不一样：\n  %s\n  %s",
			pyjson.CanonicalString(original.Object()), pyjson.CanonicalString(back.Object()))
	}
	// 缺列 → 响亮报错（不给半份案例）。
	if _, err := kb.CaseFromObject(pyjson.NewObjectFrom(pyjson.F("id", "c1"))); err == nil {
		t.Error("缺列必须响亮报错")
	}
	if _, err := kb.CaseFromObject(nil); err == nil {
		t.Error("nil 必须响亮报错")
	}
}

// TestLegacyFTSMigratedToTrigram 真库上的老索引搬迁：unicode61 的 `kb_fts` 会重建成 trigram，
// 且老行**不丢**（参考实现 `_migrate_legacy_fts`）。
func TestLegacyFTSMigratedToTrigram(t *testing.T) {
	root := filepath.Join(t.TempDir(), "kb")
	dbPath := filepath.Join(root, kb.DBFileName)
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o777); err != nil {
		t.Fatalf("建目录失败：%v", err)
	}
	conn, err := sql.Open("sqlite", kb.WriteDSN(dbPath))
	if err != nil {
		t.Fatalf("打开真库失败：%v", err)
	}
	if _, err := conn.Exec("CREATE VIRTUAL TABLE kb_fts USING fts5(text, title, url, doc_id, tokenize='unicode61')"); err != nil {
		t.Fatalf("造老表失败：%v", err)
	}
	if _, err := conn.Exec("INSERT INTO kb_fts (text, title, url, doc_id) VALUES (?,?,?,?)",
		"端口冲突的老语料", "老标题", "https://old", "old1"); err != nil {
		t.Fatalf("填老表失败：%v", err)
	}
	if err := conn.Close(); err != nil {
		t.Fatalf("关库失败：%v", err)
	}

	deps, config, _ := harvestFixture(t)
	config["kb"] = map[string]any{"path": root}
	caseRow := &kb.FixCase{ID: "c9", Symptom: "新的报错", RootCause: "新根因",
		Steps: []string{"docker compose up -d"}, Stack: "node", SessionID: "s9"}
	if _, err := kb.HarvestIndexCase(deps, config, caseRow); err != nil {
		t.Fatalf("HarvestIndexCase 失败：%v", err)
	}

	check, err := sql.Open("sqlite", kb.ReadOnlyDSN(dbPath))
	if err != nil {
		t.Fatalf("只读打开失败：%v", err)
	}
	defer func() { _ = check.Close() }()
	var ddl string
	if err := check.QueryRow(kb.FTSMasterProbeSQL).Scan(&ddl); err != nil {
		t.Fatalf("读回 DDL 失败：%v", err)
	}
	if !strings.Contains(ddl, "trigram") {
		t.Errorf("老表没有搬迁到 trigram：%s", ddl)
	}
	var oldRows int
	if err := check.QueryRow("SELECT COUNT(*) FROM kb_fts WHERE doc_id='old1'").Scan(&oldRows); err != nil {
		t.Fatalf("数老行失败：%v", err)
	}
	if oldRows != 1 {
		t.Errorf("搬迁必须保住老行，实际 %d 行", oldRows)
	}
}

// TestWriteDSNShape 可写 DSN 的形状（`?mode=rwc&_pragma=busy_timeout(5000)`，已是 DSN 的原样透传）
// + **真连接上**核对那个 pragma 真的生效（照 Python `sqlite3.connect(timeout=5.0)`）。
func TestWriteDSNShape(t *testing.T) {
	if got := kb.WriteDSN("/srv/kb/kb.db"); got != "file:/srv/kb/kb.db?mode=rwc&_pragma=busy_timeout(5000)" {
		t.Errorf("可写 DSN 形状变了：%q", got)
	}
	if got := kb.WriteDSN("file:/x?mode=rwc"); got != "file:/x?mode=rwc" {
		t.Errorf("已是 DSN 的入参应当原样透传：%q", got)
	}
	if kb.ReadOnlyDSN("/x") == kb.WriteDSN("/x") {
		t.Error("读写 DSN 必须不同（写面用错只读 DSN 会静默写不进去）")
	}

	deps, config, dbPath := harvestFixture(t)
	if _, err := kb.HarvestSession(deps, config, harvestInput()); err != nil {
		t.Fatalf("落案例失败：%v", err)
	}
	conn, err := sql.Open("sqlite", kb.WriteDSN(dbPath))
	if err != nil {
		t.Fatalf("打开写连接失败：%v", err)
	}
	defer func() { _ = conn.Close() }()
	var timeout int
	if err := conn.QueryRow("PRAGMA busy_timeout").Scan(&timeout); err != nil {
		t.Fatalf("读 busy_timeout 失败：%v", err)
	}
	if timeout != 5000 {
		t.Errorf("busy_timeout 应当是 5000（Python 的 timeout=5.0），实际 %d", timeout)
	}
}
