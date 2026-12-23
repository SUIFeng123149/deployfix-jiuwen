// 命令：p224 —— P2 第二十四块（`internal/kb` 的检索面 + `kb_search` 工具接真实现）的**真机验收**。
//
// 金标能冻住"判据"，但**冻不住装配**（闸门在不在生产原语上、只读 DSN 在 Windows 上认不认、
// 真 SQLite 的 FTS5 trigram 在真机上给不给同一批命中、工具输出在真机上是不是同一段字）——
// 那部分只能在真机上验。
//
// 这个程序做八件事（**全程零出网、零子进程、零写用户目录**；只用 `os.MkdirTemp` 造的临时目录，
// 而**空库**（用生产建表常量现造的那份）只读打开，跑完还要核 sha256 没变）：
//
//	① 新包的生产装配真的接上了（`kb.System()` 7 项 + `tools.System()` 18 项，逐项与
//	   `InjectionPointCount()` 对账，`System()` 不 panic）；
//	② 本层新增的出网闸门常量：命名符合家族、与既有四道**都不同名**、`GateNote` 点名环境变量；
//	③ **闸门关着时零出网**：用**真生产装配**（GateEnv 全空）跑 `SearchProjectIssues` →
//	   如实回 `ErrNetworkGateClosed`、落痕哨兵恒 0；再走**工具层真链路**（`tools.KBSearch` +
//	   真 `ProjectIssues`）→ 输出里那句是"**未执行（闸门未开：…=1）**"，
//	   **不是**参考实现里"静默跳过"那个形状；
//	④ **只读底线（生产 schema 现造的空库）**：跑前跑后 sha256 不变、schema 读得出来、
//	   写语句被真 SQLite 拒绝；
//	⑤ **BM25 真机对账**：把**已提交金标**里每条 `bm25_search` 用例的 SQL 与参数逐条对账
//	   （真机上执行的就是那一条），并在"空库"上把 `result.hits == []` 的用例逐条对平；
//	   另造一个真 FTS5 trigram 临时库，验真机的**打分/排序/截断**语义（升序 = 最相关在前）；
//	⑥ **签名 fast-path 的输入判据**：报错文本 → `errs.ExtractSignature` 的 `sig_hash` 与金标
//	   逐条对账（fast-path 就是拿它去查案例的），并在仓库空库上验"查不到 = nil"；
//	⑦ `kb_search` 的工具输出形状（真机）+ **未迁移清单归零**（`tools.NotMigratedTools()` 空）；
//	⑧ 掩码自查（已提交的 kb 金标里没有这台机器的 home/用户名/主机名，而且 `<HOME>` 真的出现过）
//	   + 常量表与金标逐条一致。
package main

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"

	"deployfix/src/internal/errs"
	"deployfix/src/internal/golden"
	"deployfix/src/internal/kb"
	"deployfix/src/internal/models"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/tools"
)

var failures []string

func check(name string, ok bool, detail string) {
	if ok {
		fmt.Printf("PASS  %s\n", name)
		return
	}
	failures = append(failures, name)
	fmt.Printf("FAIL  %s —— %s\n", name, detail)
}

func main() {
	root, err := os.Getwd()
	if err != nil {
		fmt.Println("FAIL  取工作目录:", err)
		os.Exit(1)
	}
	kbDir := filepath.Join(root, "src", "testdata", "golden", "kb")
	cases := loadObject(filepath.Join(kbDir, "cases.json"))
	expected := loadObject(filepath.Join(kbDir, "expected.json"))
	// 空库（有 schema、零数据）：**用生产建表常量现造**，不再依赖仓库自带的 `kb/kb.db`。
	// 那一份运行期数据在 v0.56.75 已被当死重量删掉（提交 8da3643），可验收 224 还在按老路径找它 ⇒
	// ④/⑤/⑥ 一直红。换成现造的库之后，断言从「别人提交的文件」变成「生产 schema 能不能被生产只读
	// 原语打开并查询」，而「空库上 SQL 文本与金标逐字一致」这条判据一个字没变（它本来就与数据无关）。
	repoDB, cleanupDB, err := makeEmptyKBDatabase()
	if err != nil {
		fmt.Println("FAIL  造空库:", err)
		os.Exit(1)
	}
	defer cleanupDB()

	fmt.Printf("平台：%s/%s  空库：%s\n", runtime.GOOS, runtime.GOARCH, repoDB)
	checkAssembly()
	checkGateConstants()
	checkGateClosedZeroTouch()
	checkRepoDBReadOnly(repoDB)
	checkBM25AgainstGolden(cases, expected, repoDB)
	checkSignatureFastPath(cases, expected, repoDB)
	checkToolShapeAndNotMigrated()
	checkMasking(kbDir, expected)
	checkConstantsAgainstGolden(cases, expected)

	fmt.Println()
	if len(failures) == 0 {
		fmt.Println("ACCEPT_RESULT=PASS")
		return
	}
	fmt.Printf("ACCEPT_RESULT=FAIL（%d 项）\n", len(failures))
	os.Exit(1)
}

// makeEmptyKBDatabase 造一份「有 schema、零数据」的 kb.db，并返回它的清理函数。
//
// 建表语句**全部取自生产代码**（`kb.CaseSchemaScript` / `kb.FTSCreateSQL` / `kb.ChunksCreateSQL`）——
// 验收要验的是"生产 schema 能不能被生产的只读原语打开并查询"，不是"仓库里恰好带着一个能开的文件"。
func makeEmptyKBDatabase() (string, func(), error) {
	dir, err := os.MkdirTemp("", "p224-kb")
	if err != nil {
		return "", nil, err
	}
	cleanup := func() { _ = os.RemoveAll(dir) }
	path := filepath.Join(dir, "kb.db")
	writer, err := sql.Open("sqlite", path)
	if err != nil {
		cleanup()
		return "", nil, err
	}
	defer writer.Close()
	// `CaseSchemaScript` 是三条语句（cases / 索引 / error_sigs），按 `;` 分开逐条执行 ——
	// 多语句一条 Exec 在不同 sqlite 驱动上行为不一致，分着跑最稳。
	statements := []string{kb.FTSCreateSQL, kb.ChunksCreateSQL}
	for _, piece := range strings.Split(kb.CaseSchemaScript, ";") {
		if trimmed := strings.TrimSpace(piece); trimmed != "" {
			statements = append(statements, trimmed)
		}
	}
	for _, statement := range statements {
		if _, execErr := writer.Exec(statement); execErr != nil {
			cleanup()
			return "", nil, fmt.Errorf("%s → %w", statement, execErr)
		}
	}
	if err := writer.Close(); err != nil {
		cleanup()
		return "", nil, err
	}
	return path, cleanup, nil
}

func loadObject(path string) *pyjson.Object {
	raw, err := os.ReadFile(path)
	if err != nil {
		fmt.Println("FAIL  读金标（请在仓库根跑：acceptance/p224 认相对路径）:", err)
		os.Exit(1)
	}
	obj, err := pyjson.DecodeObject(raw)
	if err != nil {
		fmt.Println("FAIL  解析金标:", err)
		os.Exit(1)
	}
	return obj
}

func sha256File(path string) string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "ERR:" + err.Error()
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// ── ① 生产装配 ──────────────────────────────────────────────────────────────

func checkAssembly() {
	defer func() {
		if recovered := recover(); recovered != nil {
			check("① 生产装配 System() 不 panic", false, fmt.Sprint(recovered))
		}
	}()
	kbSystem := kb.System(kb.SystemOptions{GateEnv: func(string) string { return "" }})
	kbPoints := []struct {
		name  string
		value any
	}{
		{"FS", kbSystem.FS}, {"SQLite", kbSystem.SQLite}, {"ExpandUser", kbSystem.ExpandUser},
		{"HTTP", kbSystem.HTTP}, {"Env", kbSystem.Env}, {"GateEnv", kbSystem.GateEnv},
		{"NewVectorStore", kbSystem.NewVectorStore},
	}
	missing := []string{}
	for _, point := range kbPoints {
		if point.value == nil {
			missing = append(missing, point.name)
		}
	}
	check("①.1 kb.System 7 项注入点逐项非 nil", len(missing) == 0 && len(kbPoints) == kb.InjectionPointCount(),
		strings.Join(missing, "、")+" 个数="+strconv.Itoa(len(kbPoints)))

	toolsSystem := tools.System(tools.SystemOptions{GateEnv: func(string) string { return "" }})
	toolsMissing := []string{}
	for _, point := range []struct {
		name  string
		value any
	}{
		{"FS", toolsSystem.FS}, {"ExpandUser", toolsSystem.ExpandUser},
		{"Platform", toolsSystem.Platform}, {"Runner", toolsSystem.Runner},
		{"RunText", toolsSystem.RunText}, {"BgLauncher", toolsSystem.BgLauncher},
		{"HTTP", toolsSystem.HTTP}, {"Env", toolsSystem.Env}, {"Compose", toolsSystem.Compose},
		{"Toolchain", toolsSystem.Toolchain}, {"Now", toolsSystem.Now}, {"UUID", toolsSystem.UUID},
		{"GateEnv", toolsSystem.GateEnv}, {"Verify", toolsSystem.Verify},
		{"ClusterPlan", toolsSystem.ClusterPlan}, {"ResolveTool", toolsSystem.ResolveTool},
		{"GetKB", toolsSystem.GetKB}, {"ProjectIssues", toolsSystem.ProjectIssues},
	} {
		if point.value == nil {
			toolsMissing = append(toolsMissing, point.name)
		}
	}
	check("①.2 tools.System 18 项注入点逐项非 nil（含 kb 的两条缝）",
		len(toolsMissing) == 0 && tools.InjectionPointCount() == 18,
		strings.Join(toolsMissing, "、")+" 个数="+strconv.Itoa(tools.InjectionPointCount()))

	// 逐项 drop → `Require()` 必须点名 panic（值类型装箱进 any 后 ≠ nil 那条坑的反面）。
	dropPanicked := true
	func() {
		defer func() {
			recovered := recover()
			if recovered == nil {
				dropPanicked = false
				return
			}
			dropPanicked = strings.Contains(fmt.Sprint(recovered), "NewVectorStore")
		}()
		broken := kbSystem
		broken.NewVectorStore = nil
		broken.Require()
	}()
	check("①.3 缺 NewVectorStore 时 Require() 点名 panic", dropPanicked, "没有 panic 或没点名")
}

// ── ② 闸门常量 ──────────────────────────────────────────────────────────────

func checkGateConstants() {
	ok := strings.HasPrefix(kb.EnvAllowNetwork, "DEPLOYFIX_") &&
		strings.HasSuffix(kb.EnvAllowNetwork, "_ALLOW_NETWORK")
	check("②.1 出网闸门命名符合家族（DEPLOYFIX_*_ALLOW_NETWORK）", ok, kb.EnvAllowNetwork)

	others := []string{
		"DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS",
		"DEPLOYFIX_TOOLS_ALLOW_NETWORK",
		"DEPLOYFIX_VERIFY_ALLOW_NETWORK",
		"DEPLOYFIX_SELFCHECK_ALLOW_NETWORK",
		"DEPLOYFIX_DEPS_ALLOW_WRITE",
	}
	clash := ""
	for _, other := range others {
		if kb.EnvAllowNetwork == other {
			clash = other
		}
	}
	check("②.2 与既有五道闸门都不同名（探测目标不同）", clash == "", "撞名："+clash)
	check("②.3 GateNote 点名环境变量", strings.Contains(kb.GateNote(kb.EnvAllowNetwork), kb.EnvAllowNetwork),
		kb.GateNote(kb.EnvAllowNetwork))
}

// ── ③ 闸门关着 → 零出网 ────────────────────────────────────────────────────

func checkGateClosedZeroTouch() {
	kb.ResetSentinels()
	tools.ResetSentinels()
	closed := func(string) string { return "" }
	system := kb.System(kb.SystemOptions{GateEnv: closed})

	_, err := kb.SearchProjectIssues(system, "owner/repo", "docker compose 启动失败", 3, nil)
	check("③.1 闸门关着时 SearchProjectIssues 如实回 ErrNetworkGateClosed",
		err != nil && strings.Contains(err.Error(), kb.EnvAllowNetwork), fmt.Sprint(err))
	check("③.2 闸门关着时零出网（kb 哨兵）", kb.NetworkCalls() == 0,
		"NetworkCalls="+strconv.FormatInt(kb.NetworkCalls(), 10))

	// 工具层真链路：真 `tools.System`（出网闸门关着）+ 假知识库入口（本地面照常）。
	toolDeps := tools.System(tools.SystemOptions{GateEnv: closed})
	toolDeps.GetKB = func(config map[string]any) (tools.KBSearcher, error) {
		return acceptKB{}, nil
	}
	repo := "https://github.com/owner/repo.git"
	project := newProject(repo)
	ctx := tools.NewToolContext(project, newEnv(), os.TempDir())
	result := tools.KBSearch(toolDeps, pyjson.NewObjectFrom(
		pyjson.F("query", "docker compose 启动失败")), ctx)
	loud := "未执行（闸门未开：" + kb.EnvAllowNetwork + "=1）"
	check("③.3 工具输出里那段是「未执行（闸门未开：…=1）」",
		result.OK && strings.Contains(result.Output, loud), result.Output)
	check("③.4 本地面照常（签名行 + 自建案例 + 参考来源都在）",
		strings.Contains(result.Output, "错误签名: aaaabbbbcc（text）") &&
			strings.Contains(result.Output, "[自建案例 c1] 根因:") &&
			strings.Contains(result.Output, "参考来源:"), result.Output)
	check("③.5 工具层出网哨兵恒 0",
		tools.NetworkCalls() == 0 && kb.NetworkCalls() == 0,
		"tools="+strconv.FormatInt(tools.NetworkCalls(), 10))

	// 生产向量后端：**永远**走参考实现既有的降级分支（不是我们的妥协）。
	store, missingErr := system.NewVectorStore("/x/chroma", kb.NewEmbedder(nil))
	var depsMissing kb.VectorDepsMissing
	check("③.6 生产向量后端永远回 VectorDepsMissing（缺依赖降级 BM25 是契约的一部分）",
		store == nil && asVectorDepsMissing(missingErr, &depsMissing) && depsMissing.Missing == "chromadb",
		fmt.Sprint(missingErr))
	check("③.7 降级文案逐字（用户可见）",
		strings.Contains(depsMissing.Error(), "pip install 'deployfix[vector]'") &&
			strings.Contains(depsMissing.Error(), "默认纯 BM25 关键词检索"), depsMissing.Error())
}

// ── ④ 仓库自带的 kb.db：只读底线 ───────────────────────────────────────────

func checkRepoDBReadOnly(repoDB string) {
	before := sha256File(repoDB)
	system := kb.System(kb.SystemOptions{GateEnv: func(string) string { return "" }})
	conn, err := system.SQLite.Open(repoDB)
	if err != nil {
		check("④.1 空库（生产 schema）只读打开", false, fmt.Sprint(err))
		return
	}
	defer conn.Close()
	check("④.1 空库（生产 schema）只读打开（生产原语 + 真 SQLite）", true, "")

	tables := map[string]bool{}
	cursor, err := conn.Execute("SELECT type, name FROM sqlite_master")
	if err != nil {
		check("④.2 读 sqlite_master", false, fmt.Sprint(err))
		return
	}
	rows, err := cursor.FetchAll()
	if err != nil {
		check("④.2 读 sqlite_master（fetchall）", false, fmt.Sprint(err))
		return
	}
	names := []string{}
	for _, row := range rows {
		if len(row) >= 2 {
			name := fmt.Sprint(row[1])
			names = append(names, name)
			tables[name] = true
		}
	}
	sort.Strings(names)
	required := []string{"cases", "error_sigs", "kb_chunks", "kb_fts"}
	missing := []string{}
	for _, name := range required {
		if !tables[name] {
			missing = append(missing, name)
		}
	}
	check("④.2 四张契约表都在（cases / error_sigs / kb_fts / kb_chunks）", len(missing) == 0,
		"缺 "+strings.Join(missing, "、")+"；实际="+strings.Join(names, ","))

	writesRejected := true
	for _, statement := range []string{
		"CREATE TABLE p224_probe (x TEXT)",
		"INSERT INTO cases (id) VALUES ('p224')",
		"DELETE FROM cases",
	} {
		if _, writeErr := conn.Execute(statement); writeErr == nil {
			writesRejected = false
			fmt.Printf("      ⚠ 只读连接执行成功：%s\n", statement)
		}
	}
	check("④.3 写语句被真 SQLite 拒绝（mode=ro）", writesRejected, "有写语句成功 = DSN 被改成可写")
	check("④.4 只读 DSN 形状（file:<db>?mode=ro）",
		strings.HasSuffix(kb.ReadOnlyDSN(repoDB), "?mode=ro"), kb.ReadOnlyDSN(repoDB))
	check("④.5 跑完 sha256 未变（这份库一个字节都没动）", before == sha256File(repoDB),
		before+" → "+sha256File(repoDB))
}

// ── ⑤ BM25 真机对账 ────────────────────────────────────────────────────────

// recordingDB 把"真机上执行了哪条 SQL"记下来（与金标 `calls` 里的 SQL 逐条对账）。
type recordingDB struct {
	inner  kb.SQLiteDB
	record *[]string
}

func (r recordingDB) Open(dsn string) (kb.SQLiteConn, error) {
	conn, err := r.inner.Open(dsn)
	if err != nil {
		return nil, err
	}
	return recordingConn{inner: conn, record: r.record}, nil
}

type recordingConn struct {
	inner  kb.SQLiteConn
	record *[]string
}

func (r recordingConn) Execute(query string, args ...any) (kb.SQLiteCursor, error) {
	*r.record = append(*r.record, query)
	return r.inner.Execute(query, args...)
}

func (r recordingConn) Close() { r.inner.Close() }

func casesByFn(cases *pyjson.Object, fn string) []*pyjson.Object {
	out := []*pyjson.Object{}
	for _, raw := range golden.Arr(cases, "cases") {
		row := golden.Obj(raw)
		if row != nil && golden.Str(row, "fn") == fn {
			out = append(out, row)
		}
	}
	return out
}

func checkBM25AgainstGolden(cases *pyjson.Object, expected *pyjson.Object, repoDB string) {
	bucket := golden.Obj(golden.Value(expected, "cases"))
	if bucket == nil {
		check("⑤.0 金标 cases", false, "expected.json 里没有 cases")
		return
	}
	base := kb.System(kb.SystemOptions{GateEnv: func(string) string { return "" }})
	executed := []string{}
	deps := base
	deps.SQLite = recordingDB{inner: base.SQLite, record: &executed}

	// 空库（仓库自带）上逐条对账：SQL 文本 + 参数 + "空结果"那一档的结果。
	checkedSQL, checkedEmpty, checkedExc, mismatch := 0, 0, 0, []string{}
	allBM25 := casesByFn(cases, "bm25_search")
	for _, row := range allBM25 {
		id := golden.Str(row, "id")
		want := golden.Obj(golden.Value(bucket, id))
		if want == nil {
			mismatch = append(mismatch, id+":金标缺期望")
			continue
		}
		wantSQL := wantSQLOf(bucket, id)
		if wantSQL == "" {
			// 金标这一条的 `calls` 里没有 SQL（参考实现**构造期就炸了**：连接失败 /
			// 行数与列数对不上）→ 真机上不该有可对账的 SQL；金标冻结的是 `<EXC>`。
			if golden.Str(golden.Obj(golden.Value(want, "result")), "error") != "<EXC>" {
				mismatch = append(mismatch, id+":金标没有 SQL 但也没冻异常")
				continue
			}
			checkedExc++
			continue
		}
		executed = executed[:0]
		index, err := kb.NewBM25Index(deps, repoDB)
		if err != nil {
			mismatch = append(mismatch, id+":打开失败 "+err.Error())
			continue
		}
		hits, err := index.Search(golden.Str(row, "query"), int(golden.Int(row, "top_k")))
		index.Close()
		if err != nil {
			mismatch = append(mismatch, id+":检索报错 "+err.Error())
			continue
		}
		if len(executed) == 0 {
			mismatch = append(mismatch, id+":真机上一条 SQL 都没执行")
			continue
		}
		if executed[0] != wantSQL {
			mismatch = append(mismatch, id+":SQL 与金标不一致")
			continue
		}
		checkedSQL++
		wantHits := golden.Arr(golden.Obj(golden.Value(want, "result")), "hits")
		if len(wantHits) == 0 {
			if len(hits) != 0 {
				mismatch = append(mismatch, id+":金标空结果，真机给了 "+strconv.Itoa(len(hits))+" 条")
			} else {
				checkedEmpty++
			}
		}
	}
	check("⑤.1 每条 bm25_search 用例在真机上执行的 SQL 与已提交金标逐字一致",
		len(mismatch) == 0, strings.Join(mismatch, "；"))
	check("⑤.2 空库上'金标 hits==[]'的用例逐条对平（异常分支另计）",
		checkedEmpty > 0 && checkedSQL+checkedExc == len(allBM25),
		"SQL 对账 "+strconv.Itoa(checkedSQL)+" 条，异常分支 "+strconv.Itoa(checkedExc)+
			" 条，空结果对账 "+strconv.Itoa(checkedEmpty)+" 条，共 "+strconv.Itoa(len(allBM25)))

	// 真 FTS5 trigram 临时库：验真机的打分/排序/截断（金标冻的是假件返回的行，
	// 这一条证明"同一批 SQL 交给真 SQLite 时，语义与 Go 侧的期望一致"）。
	dir, err := os.MkdirTemp("", "p224-fts5")
	if err != nil {
		check("⑤.3 造临时 FTS5 库", false, fmt.Sprint(err))
		return
	}
	defer os.RemoveAll(dir)
	tempPath := filepath.Join(dir, "kb.db")
	writer, err := sql.Open("sqlite", tempPath)
	if err != nil {
		check("⑤.3 造临时 FTS5 库", false, fmt.Sprint(err))
		return
	}
	ddl := []string{
		"CREATE VIRTUAL TABLE kb_fts USING fts5(text, title, url, doc_id, tokenize='trigram')",
		"CREATE TABLE kb_chunks (doc_id TEXT PRIMARY KEY, text TEXT)",
		"INSERT INTO kb_fts (text, title, url, doc_id) VALUES ('端口冲突：8080 已被占用', '端口冲突', 'https://x/1', 'd1')",
		"INSERT INTO kb_fts (text, title, url, doc_id) VALUES ('docker compose up 失败：端口冲突', 'compose 端口冲突', 'https://x/2', 'd2')",
		"INSERT INTO kb_fts (text, title, url, doc_id) VALUES ('" + strings.Repeat("长", 800) + "', '长文本', 'https://x/3', 'd3')",
	}
	for _, statement := range ddl {
		if _, err := writer.Exec(statement); err != nil {
			_ = writer.Close()
			check("⑤.3 造临时 FTS5 库", false, statement+" → "+err.Error())
			return
		}
	}
	_ = writer.Close()

	executed = executed[:0]
	index, err := kb.NewBM25Index(deps, tempPath)
	if err != nil {
		check("⑤.3 用生产只读原语打开临时库", false, fmt.Sprint(err))
		return
	}
	hits, err := index.Search("端口冲突", 10)
	index.Close()
	if err != nil {
		check("⑤.3 真机 BM25 检索", false, fmt.Sprint(err))
		return
	}
	check("⑤.3 用生产只读原语打开临时库并检索到命中（真 FTS5 trigram）", len(hits) >= 2,
		"命中 "+strconv.Itoa(len(hits))+" 条")
	check("⑤.4 执行的 SQL 就是金标那一条（真机路径与契约同一条）",
		len(executed) > 0 && executed[0] == wantSQLOf(bucket, "bm25_found_two_rows"),
		strings.Join(executed, " | "))

	if len(hits) >= 2 {
		ordered := true
		previous := 0.0
		for index, hit := range hits {
			score, _ := hit.Get("score")
			value, _ := score.(float64)
			if index > 0 && value < previous {
				ordered = false
			}
			previous = value
		}
		check("⑤.5 命中按 score 升序（SQLite 的 bm25() 是负数，越小越相关）", ordered,
			pyjson.CanonicalString(hits[0]))
		truncated := true
		ids := []string{}
		for _, hit := range hits {
			text, _ := hit.Get("text")
			docID, _ := hit.Get("doc_id")
			ids = append(ids, fmt.Sprint(docID))
			if len([]rune(fmt.Sprint(text))) > kb.BM25TextChars {
				truncated = false
			}
		}
		check("⑤.6 text 截到 400 字（长文本那条 d3 也被截）", truncated, strings.Join(ids, ","))
		check("⑤.7 三条语料里 d1/d2 命中（trigram 子串匹配）",
			containsString(ids, "d1") && containsString(ids, "d2"), strings.Join(ids, ","))
	}
}

func wantSQLOf(bucket *pyjson.Object, id string) string {
	want := golden.Obj(golden.Value(bucket, id))
	if want == nil {
		return ""
	}
	for _, item := range golden.Arr(want, "calls") {
		call := golden.Obj(item)
		if call != nil && golden.Str(call, "sql") != "" {
			return golden.Str(call, "sql")
		}
	}
	return ""
}

func containsString(items []string, want string) bool {
	for _, item := range items {
		if item == want {
			return true
		}
	}
	return false
}

// ── ⑥ 签名 fast-path 的输入判据 ────────────────────────────────────────────

func checkSignatureFastPath(cases *pyjson.Object, expected *pyjson.Object, repoDB string) {
	bucket := golden.Obj(golden.Value(expected, "cases"))
	mismatch := []string{}
	checked := 0
	for _, row := range casesByFn(cases, "kb_search") {
		id := golden.Str(row, "id")
		want := golden.Obj(golden.Value(bucket, id))
		if want == nil {
			continue
		}
		signature := golden.Obj(golden.Value(golden.Obj(golden.Value(want, "result")), "signature"))
		if signature == nil {
			continue
		}
		rawError := golden.Str(row, "raw_error")
		got := errs.ExtractSignature(rawError)
		checked++
		if got.SigHash != golden.Str(signature, "sig_hash") || got.Kind != golden.Str(signature, "kind") {
			mismatch = append(mismatch, id+":"+got.SigHash+"/"+got.Kind+
				" ≠ "+golden.Str(signature, "sig_hash")+"/"+golden.Str(signature, "kind"))
		}
	}
	check("⑥.1 报错文本 → sig_hash/kind 与金标逐条一致（fast-path 的输入判据）",
		len(mismatch) == 0 && checked > 0, strings.Join(mismatch, "；"))

	// 仓库空库：fast-path 查不到 = nil（**不是**给一个空壳案例）。
	system := kb.System(kb.SystemOptions{GateEnv: func(string) string { return "" }})
	store, err := kb.NewKBStore(system, repoDB)
	if err != nil {
		check("⑥.2 空库上 fast-path 查不到 = nil", false, fmt.Sprint(err))
		return
	}
	defer store.Close()
	row, err := store.GetCaseBySignature("deadbeef00")
	check("⑥.2 空库上 fast-path 查不到 = nil（不假造案例）", err == nil && row == nil, fmt.Sprint(row))
	hits, hitsErr := store.SignatureHits("deadbeef00")
	check("⑥.3 空库上 signature_hits = 0", hitsErr == nil && hits == 0, fmt.Sprint(hits))
	list, listErr := store.ListCases(20, nil)
	check("⑥.4 空库上 list_cases = 空表（不是 None）", listErr == nil && list != nil && len(list) == 0,
		fmt.Sprint(listErr))
}

// ── ⑦ 工具输出形状 + 未迁移清单归零 ────────────────────────────────────────

func checkToolShapeAndNotMigrated() {
	check("⑦.1 internal/tools 的未迁移清单**归零**",
		len(tools.NotMigratedTools()) == 0, strings.Join(tools.NotMigratedTools(), "、"))
	registry := tools.DefaultRegistry()
	names := registry.Names()
	check("⑦.2 默认工具集 14 个（kb_search / list_dir 的名字是给 LLM 的契约）",
		len(names) == 14 && containsString(names, "kb_search") &&
			containsString(names, "list_dir"), strings.Join(names, ","))
	spec, present := registry.Get("kb_search")
	check("⑦.3 kb_search 的 schema 还在", present && spec.Parameters != nil, "")
	check("⑦.4 kb_search 不再是「未迁移」回执", !tools.IsNotMigrated("kb_search"), "")

	// 真链路（闸门关着）：形状四段 + 闸门行。
	closed := func(string) string { return "" }
	deps := tools.System(tools.SystemOptions{GateEnv: closed})
	deps.GetKB = func(config map[string]any) (tools.KBSearcher, error) { return acceptKB{}, nil }
	project := newProject("https://github.com/owner/repo.git")
	ctx := tools.NewToolContext(project, newEnv(), os.TempDir())
	result := tools.KBSearch(deps, pyjson.NewObjectFrom(pyjson.F("query", "端口冲突")), ctx)
	for _, needle := range []string{"错误签名:", "[自建案例 c1] 根因:", "  修复步骤: ", "参考来源:",
		"score=0.006557", "项目自身 Issue（owner/repo，实时检索）: 未执行"} {
		check("⑦.5 工具输出含 "+strconv.Quote(needle), strings.Contains(result.Output, needle),
			result.Output)
	}

	// 空 query 与"知识库未就绪"两条形状。
	empty := tools.KBSearch(deps, pyjson.NewObjectFrom(), ctx)
	check("⑦.6 空 query → 「query 不能为空」（与参考实现同形）",
		!empty.OK && strings.Contains(empty.Output, "query 不能为空"), empty.Output)
	deps.GetKB = func(config map[string]any) (tools.KBSearcher, error) {
		return nil, tools.PyError{Name: "OperationalError", Msg: "no such table: kb_fts"}
	}
	broken := tools.KBSearch(deps, pyjson.NewObjectFrom(pyjson.F("query", "x")), ctx)
	check("⑦.7 知识库未就绪 → 「知识库未就绪: OperationalError: …（请先运行 deployfix kb sync）」",
		!broken.OK && strings.Contains(broken.Output, "知识库未就绪: OperationalError: no such table: kb_fts") &&
			strings.Contains(broken.Output, "deployfix kb sync"), broken.Output)
}

// acceptKB 是验收用的假知识库入口（形状与 `kb.KnowledgeBase` 一致）。
type acceptKB struct{}

func (acceptKB) Search(rawError string, topK int) (*kb.SearchResult, error) {
	return &kb.SearchResult{
		Signature: &kb.SignatureView{SigHash: "aaaabbbbcc", Kind: "text", Normalized: rawError},
		Case: &kb.FixCase{ID: "c1", RootCause: "端口被占", Steps: []string{"改端口", "重启"},
			Status: "candidate", SessionID: "s-1"},
		Hits: []*pyjson.Object{pyjson.NewObjectFrom(
			pyjson.F("doc_id", "d1"), pyjson.F("title", "标题"),
			pyjson.F("url", "https://x/1"), pyjson.F("text", "正文"),
			pyjson.F("score", 0.006557))},
		Mode: "bm25",
	}, nil
}

func (acceptKB) Close() {}

// ── ⑧ 掩码自查 + 常量表 ────────────────────────────────────────────────────

func checkMasking(kbDir string, expected *pyjson.Object) {
	raw, err := os.ReadFile(filepath.Join(kbDir, "expected.json"))
	if err != nil {
		check("⑧.1 读金标做掩码自查", false, fmt.Sprint(err))
		return
	}
	// 这台机器的 home / 用户名 / 主机名都不许出现在**已提交**的金标里。
	secrets := []string{os.Getenv("HOME"), os.Getenv("USERPROFILE")}
	if name, nameErr := os.Hostname(); nameErr == nil {
		secrets = append(secrets, name)
	}
	if home, homeErr := os.UserHomeDir(); homeErr == nil {
		secrets = append(secrets, home)
	}
	leaked := []string{}
	text := string(raw)
	for _, secret := range secrets {
		if len(secret) >= 4 && strings.Contains(text, secret) {
			leaked = append(leaked, "<敏感值 "+strconv.Itoa(len(secret))+" 字符>")
		}
	}
	check("⑧.1 已提交的 kb 金标里没有这台机器的 home/主机名", len(leaked) == 0, strings.Join(leaked, "、"))
	check("⑧.2 掩码真的生效过（金标里出现过 <HOME>）", strings.Contains(text, "<HOME>"), "")

	// 常量表与金标 `constants` 逐条对账（金标冻的是参考实现的常量）。
	want := golden.Obj(golden.Value(golden.Obj(golden.Value(golden.Obj(golden.Value(
		expected, "cases")), "constants")), "result"))
	if want == nil {
		check("⑧.3 金标里有 constants", false, "")
		return
	}
	pairs := [][2]any{
		{"DEFAULT_CHUNK_SIZE", kb.ChunkSizeDefault},
		{"DEFAULT_OVERLAP", kb.ChunkOverlapDefault},
		{"RRF_K", kb.RRFK},
		{"bm25_min_word_len", kb.BM25MinWordLen},
		{"bm25_max_words", kb.BM25MaxWords},
		{"bm25_no_match_query", kb.BM25NoMatchQuery},
		{"bm25_text_chars", kb.BM25TextChars},
		{"bm25_score_digits", kb.BM25ScoreDigits},
		{"hybrid_score_digits", kb.HybridScoreDigits},
		{"search_top_k_default", kb.SearchTopKDefault},
		{"search_words_limit", kb.SearchWordsLimit},
		{"issue_timeout_s", kb.IssueTimeoutSeconds},
		{"issue_url_prefix", kb.IssueURLPrefix},
		{"token_env", kb.TokenEnv},
		{"kb_path_default", kb.PathDefault},
		{"db_file_name", kb.DBFileName},
		{"chroma_dir_name", kb.ChromaDirName},
		{"count_sql", kb.CountCasesSQL},
	}
	bad := []string{}
	for _, pair := range pairs {
		got := pyjson.CanonicalString(pair[1])
		expect := pyjson.CanonicalString(golden.Value(want, pair[0].(string)))
		if got != expect {
			bad = append(bad, pair[0].(string)+": Go="+got+" 金标="+expect)
		}
	}
	check("⑧.3 常量表与已提交金标逐条一致", len(bad) == 0, strings.Join(bad, "；"))
}

func checkConstantsAgainstGolden(cases *pyjson.Object, expected *pyjson.Object) {
	// 分块与 RRF 的**行为**也看一眼（真机上的纯函数，无 IO）。
	chunks := kb.ChunkText("0123456789", 4, 2)
	check("⑧.4 分块窗口按码点滑（size=4/overlap=2 → 步长 2 → 5 段）",
		strings.Join(chunks, ",") == "0123,2345,4567,6789,89", fmt.Sprint(chunks))
	merged := kb.MergeScores(
		[]*pyjson.Object{pyjson.NewObjectFrom(pyjson.F("doc_id", "a"), pyjson.F("title", "t"))},
		nil, kb.WeightDense, kb.WeightBM25, 5)
	score, _ := merged[0].Get("score")
	check("⑧.5 RRF 融合给出 6 位小数的名次分（0.6/(60+1)）",
		fmt.Sprint(score) == "0.009836", fmt.Sprint(score))
	check("⑧.6 用例条数（kb 域 88 条）", len(golden.Arr(cases, "cases")) == 88,
		strconv.Itoa(len(golden.Arr(cases, "cases"))))
}

// ── 小工具（避免验收程序依赖生产装配之外的包）──────────────────────────────

func newProject(gitURL string) models.ProjectProfile {
	project := models.NewProjectProfile(os.TempDir())
	if gitURL != "" {
		value := gitURL
		project.GitURL = &value
	}
	return project
}

func newEnv() models.EnvFingerprint { return models.NewEnvFingerprint() }

func asVectorDepsMissing(err error, target *kb.VectorDepsMissing) bool {
	if err == nil {
		return false
	}
	value, ok := err.(kb.VectorDepsMissing)
	if !ok {
		return false
	}
	*target = value
	return true
}
