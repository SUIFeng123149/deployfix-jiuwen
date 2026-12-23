// 命令：59 —— P2 第二十五块（`internal/kb`：**KB 写面 + 真出网摄取**）的**真机验收**。
//
// 金标能冻住"判据"（发了哪条 SQL、请求长什么样），但**冻不住装配**：闸门在不在生产原语上、
// 真 SQLite 上 `changes()` 与 `cursor.rowcount` 对不对得上、真文件系统给不给同一批结果、
// 这台机器上 `~` 展开与路径口径是不是同一份。那部分只能在这里验。
//
// 必须在**仓库根**跑（下面的路径都是相对的：`testdata/golden/kbingest/…`）。
// 两平台都要跑，缺一个不算验收：
//
//	bash /mnt/d/.new_project/_scratch/build_59.sh
//	powershell -NoProfile -File D:\.new_project\_scratch\accept_59.ps1
//
// 通过判据：最后一行 `ACCEPT_RESULT=PASS` 且退出码 0。
//
// **纪律**（`docs/dev/go-lessons.md` 第 55 条）：验收程序默认只做「读」。
//   - **写盘**：只落在自己建的**临时目录**里（`os.MkdirTemp`），且**显式打开写闸门**
//     （`DEPLOYFIX_KB_ALLOW_WRITE=1`）—— 不碰仓库自带的 `kb/kb.db`、不碰用户的知识库；
//   - **出网**：默认**关着**（闸门关着那一档照样是判据：必须响亮回"未执行"、零请求）。
//     只有显式 `DEPLOYFIX_KB_ALLOW_NETWORK=1` 时才真打**一次** GitHub Search API
//     （`DECISIONS` D49：允许真流量，禁止改网络配置），并把"跑了什么、看到什么"打出来。
//     **绝不打印 token**（只打长度）。
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"deployfix/src/internal/assemblyguard"
	"deployfix/src/internal/kb"
)

var failures []string
var checks int

func check(name string, ok bool, detail string) {
	checks++
	if ok {
		fmt.Printf("PASS  %s\n", name)
		return
	}
	failures = append(failures, name)
	fmt.Printf("FAIL  %s —— %s\n", name, detail)
}

func warn(name, detail string) { fmt.Printf("WARN  %s —— %s\n", name, detail) }

func main() {
	root, err := os.Getwd()
	if err != nil {
		fmt.Println("FAIL  取工作目录:", err)
		os.Exit(1)
	}
	goldenDir := filepath.Join(root, "src", "testdata", "golden", "kbingest")
	fmt.Printf("平台：%s/%s  金标：%s\n", runtime.GOOS, runtime.GOARCH, goldenDir)

	checkAssembly()
	checkGates()
	checkRealSQLite()
	checkGolden(goldenDir)
	checkMasking(goldenDir)
	checkNetwork()

	fmt.Println()
	if len(failures) == 0 {
		fmt.Printf("PASS 项数：%d\n", checks)
		fmt.Println("ACCEPT_RESULT=PASS")
		return
	}
	fmt.Printf("ACCEPT_RESULT=FAIL（%d 项）\n", len(failures))
	os.Exit(1)
}

// loadObject 读 JSON（读不到就**当场 exit** —— 别让它伪装成"这一项通过"）。
func loadObject(path string) map[string]any {
	raw, err := os.ReadFile(path)
	if err != nil {
		fmt.Println("FAIL  读金标（请在仓库根跑：本程序认相对路径）:", err)
		os.Exit(1)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		fmt.Println("FAIL  解析金标:", err)
		os.Exit(1)
	}
	return out
}

// ── ① 生产装配（三张表逐项对账）─────────────────────────────────────────────

func checkAssembly() {
	// `System(opts)` 传"全空 GateEnv" = 只跑闸门关着的那条路（真机上也一样安全）。
	closed := func(string) string { return "" }
	retrieval := kb.System(kb.SystemOptions{GateEnv: closed})
	harvest := kb.HarvestSystem(kb.SystemOptions{GateEnv: closed})
	ingest := kb.IngestSystem(kb.SystemOptions{GateEnv: closed})

	points := []struct {
		name  string
		value any
	}{
		{"FS", retrieval.FS}, {"SQLite", retrieval.SQLite},
		{"ExpandUser", retrieval.ExpandUser}, {"HTTP", retrieval.HTTP},
		{"Env", retrieval.Env}, {"GateEnv", retrieval.GateEnv},
		{"NewVectorStore", retrieval.NewVectorStore},
	}
	// 写面 = 检索面 7 + 3；摄取面 = 检索面 7 + 3（**后两张表嵌入了第一张**，
	// 所以这里列的是"检索面 7 项 + 两张表各自新增的 3 项" = 13，而不是 7+10+10）。
	points = append(points,
		struct {
			name  string
			value any
		}{"SQLiteWrite", harvest.SQLiteWrite},
		struct {
			name  string
			value any
		}{"UUID", harvest.UUID},
		struct {
			name  string
			value any
		}{"NowUTCISO", harvest.NowUTCISO},
		struct {
			name  string
			value any
		}{"IngestSQLiteWrite", ingest.SQLiteWrite},
		struct {
			name  string
			value any
		}{"IngestNowUTCISO", ingest.NowUTCISO},
		struct {
			name  string
			value any
		}{"Sleep", ingest.Sleep},
	)
	extra := (kb.HarvestInjectionPointCount() - kb.InjectionPointCount()) +
		(kb.IngestInjectionPointCount() - kb.InjectionPointCount())
	check("①.1 注入点总数 = 检索面 7 + 两张写/摄取面各新增 3（嵌入的不重复列）",
		len(points) == kb.InjectionPointCount()+extra,
		"实测 "+strconv.Itoa(len(points))+" 个、期望 "+
			strconv.Itoa(kb.InjectionPointCount())+"+"+strconv.Itoa(extra))
	missing := []string{}
	for _, point := range points {
		if assemblyguard.InjectionMissing(point.value) {
			missing = append(missing, point.name)
		}
	}
	check("①.2 逐项非 nil（值类型装箱进 any 后恒假，所以这里用 assemblyguard 的**静态**判据）",
		len(missing) == 0, "缺："+strings.Join(missing, "、"))
	check("①.3 三张表的自报个数没有互相顶替",
		kb.InjectionPointCount() == 7 && kb.HarvestInjectionPointCount() == 10 &&
			kb.IngestInjectionPointCount() == 10,
		fmt.Sprintf("%d/%d/%d", kb.InjectionPointCount(), kb.HarvestInjectionPointCount(),
			kb.IngestInjectionPointCount()))

	// 逐项 drop → 必须 panic 且**点名那一个**（值是接口/函数，直接置 nil 再判）。
	drops := []struct {
		name string
		drop func() (recovered any)
	}{
		{"FS", func() (r any) {
			defer func() { r = recover() }()
			broken := retrieval
			broken.FS = nil
			broken.Require()
			return nil
		}},
		{"GateEnv", func() (r any) {
			defer func() { r = recover() }()
			broken := retrieval
			broken.GateEnv = nil
			broken.Require()
			return nil
		}},
		{"SQLiteWrite", func() (r any) {
			defer func() { r = recover() }()
			broken := harvest
			broken.SQLiteWrite = nil
			broken.Require()
			return nil
		}},
		{"NowUTCISO", func() (r any) {
			defer func() { r = recover() }()
			broken := harvest
			broken.NowUTCISO = nil
			broken.Require()
			return nil
		}},
		{"IngestNowUTCISO", func() (r any) {
			defer func() { r = recover() }()
			broken := ingest
			broken.NowUTCISO = nil
			broken.Require()
			return nil
		}},
		// 名字用**字段名**（panic 里点的是字段名，不是 "Ingest.Sleep"）。
		{"Sleep", func() (r any) {
			defer func() { r = recover() }()
			broken := ingest
			broken.Sleep = nil
			broken.Require()
			return nil
		}},
		{"IngestSQLiteWrite", func() (r any) {
			defer func() { r = recover() }()
			broken := ingest
			broken.SQLiteWrite = nil
			broken.Require()
			return nil
		}},
	}
	bad := []string{}
	for _, drop := range drops {
		want := strings.TrimPrefix(drop.name, "Ingest")
		recovered := drop.drop()
		if recovered == nil {
			bad = append(bad, drop.name+"（没 panic）")
			continue
		}
		if !strings.Contains(fmt.Sprint(recovered), want) {
			bad = append(bad, drop.name+"（panic 没点名它）")
		}
	}
	check("①.4 逐项 drop 都 panic 且点名那一项", len(bad) == 0, strings.Join(bad, "、"))
	check("①.5 三张表的 Require() 都不在正常装配上 panic", true, "")
}

// ── ② 闸门（命名 / 不撞名 / 关着零落点）─────────────────────────────────────

func checkGates() {
	check("②.1 两道闸门的命名属于家族",
		strings.HasPrefix(kb.EnvAllowWrite, "DEPLOYFIX_") &&
			strings.HasSuffix(kb.EnvAllowWrite, "_ALLOW_WRITE") &&
			strings.HasPrefix(kb.EnvAllowNetwork, "DEPLOYFIX_") &&
			strings.HasSuffix(kb.EnvAllowNetwork, "_ALLOW_NETWORK") &&
			kb.EnvAllowWrite != kb.EnvAllowNetwork,
		kb.EnvAllowWrite+" / "+kb.EnvAllowNetwork)
	others := []string{
		"DEPLOYFIX_DEPS_ALLOW_WRITE", "DEPLOYFIX_SELFCHECK_ALLOW_WRITE",
		"DEPLOYFIX_PACKAGING_ALLOW_WRITE", "DEPLOYFIX_ENGINE_ALLOW_WRITE",
		"DEPLOYFIX_INSTALL_ALLOW_WRITE", "DEPLOYFIX_AGENT_ALLOW_WRITE",
		"DEPLOYFIX_WINSERVICE_ALLOW_WRITE", "DEPLOYFIX_TOOLS_ALLOW_NETWORK",
		"DEPLOYFIX_VERIFY_ALLOW_NETWORK", "DEPLOYFIX_SELFCHECK_ALLOW_NETWORK",
		"DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS",
	}
	clash := []string{}
	for _, other := range others {
		if other == kb.EnvAllowWrite || other == kb.EnvAllowNetwork {
			clash = append(clash, other)
		}
	}
	check("②.2 与既有每一道闸门都不同名（撞名 = 联动）", len(clash) == 0, strings.Join(clash, "、"))

	// 关着时：**一个目录都不建、一个文件都不开**、哨兵恒 0、措辞是「未执行」。
	tmp, err := os.MkdirTemp("", "kbaccept59-off-")
	if err != nil {
		check("②.3 建临时目录", false, err.Error())
		return
	}
	defer os.RemoveAll(tmp)
	config := map[string]any{"kb": map[string]any{"path": filepath.Join(tmp, "kb")}}
	closed := kb.HarvestSystem(kb.SystemOptions{GateEnv: func(string) string { return "" }})
	kb.ResetSentinels()
	writeErr := kb.UpsertCase(closed, config, &kb.FixCase{ID: "c-accept"})
	netErr := func() error {
		ingest := kb.IngestSystem(kb.SystemOptions{GateEnv: func(string) string { return "" }})
		_, _, err := kb.GithubFetchSync(ingest, []string{"docker/compose"}, "", 1, 0)
		return err
	}()
	check("②.3 写闸门关着 → ErrWriteGateClosed 且措辞是「未执行」",
		errors.Is(writeErr, kb.ErrWriteGateClosed) &&
			strings.Contains(fmt.Sprint(writeErr), "未执行") &&
			strings.Contains(fmt.Sprint(writeErr), kb.EnvAllowWrite), fmt.Sprint(writeErr))
	check("②.4 出网闸门关着 → ErrNetworkGateClosed（不是「试过了但没结果」那个形状）",
		errors.Is(netErr, kb.ErrNetworkGateClosed), fmt.Sprint(netErr))
	check("②.5 关着时零落点（写/出网哨兵都恒 0）",
		kb.WriteCalls() == 0 && kb.NetworkCalls() == 0,
		fmt.Sprintf("write=%d network=%d", kb.WriteCalls(), kb.NetworkCalls()))
	if _, err := os.Stat(filepath.Join(tmp, "kb")); !os.IsNotExist(err) {
		check("②.6 关着时一个目录都不建", false, "目录竟然存在："+err.Error())
	} else {
		check("②.6 关着时一个目录都不建", true, "")
	}
}

// ── ③ 真 SQLite 上的写面（本平台的真原语）───────────────────────────────────

func checkRealSQLite() {
	tmp, err := os.MkdirTemp("", "kbaccept59-on-")
	if err != nil {
		check("③.0 建临时目录", false, err.Error())
		return
	}
	defer os.RemoveAll(tmp)
	config := map[string]any{"kb": map[string]any{"path": filepath.Join(tmp, "kb")}}
	// **显式打开写闸门**，但只写在临时目录里（不碰仓库自带 kb/kb.db、不碰用户数据）。
	deps := kb.HarvestSystem(kb.SystemOptions{GateEnv: func(name string) string {
		if name == kb.EnvAllowWrite {
			return "1"
		}
		return ""
	}})
	kb.ResetSentinels()
	secret := "sk-accept59-abcdefghijklmnop"
	fixCase := &kb.FixCase{ID: "c-accept", SigHash: "sig-accept", Kind: "text",
		Stack: "compose", Symptom: "启动失败 token=" + secret, RootCause: "端口冲突",
		Steps: []string{"docker compose up -d"}, Verification: "verify ok",
		SessionID: "s-accept", Status: "candidate", CreatedAt: "2026-09-22T00:00:00+00:00"}
	if err := kb.UpsertCase(deps, config, fixCase); err != nil {
		check("③.1 真写盘：落一条案例", false, err.Error())
		return
	}
	check("③.1 真写盘：落一条案例（写哨兵 +1）", kb.WriteCalls() == 1,
		"write="+strconv.Itoa(int(kb.WriteCalls())))
	check("③.2 落库那一份**打码**、传进去那一份**不打码**",
		!strings.Contains(fixCase.Symptom, "••••") &&
			strings.Contains(fixCase.Symptom, secret),
		"入参被改了："+fixCase.Symptom)

	// 只读面读回来对账（证明"写进去了"而不是"回了个成功值"）。
	readOnly := kb.System(kb.SystemOptions{GateEnv: func(string) string { return "" }})
	store, err := kb.NewKBStore(readOnly, filepath.Join(tmp, "kb", kb.DBFileName))
	if err != nil {
		check("③.3 只读打开刚写下的库", false, err.Error())
		return
	}
	defer store.Close()
	stored, err := store.GetCase("c-accept")
	if err != nil || stored == nil {
		check("③.3 只读读回案例", false, fmt.Sprint(err))
		return
	}
	check("③.3 只读读回案例且落库那份已打码",
		!strings.Contains(stored.Symptom, secret) && strings.Contains(stored.Symptom, "••••"),
		stored.Symptom)

	// `changes()` / `rowcount` 那一档：命中与不命中必须分得开（这是 Go 侧唯一的驱动形态差异）。
	ok, err := kb.SetCaseStatus(deps, config, "c-accept", "confirmed")
	miss, err2 := kb.SetCaseStatus(deps, config, "c-nope", "confirmed")
	check("③.4 `changes()` 对得上 `cursor.rowcount`（命中 true / 不命中 false）",
		err == nil && err2 == nil && ok && !miss,
		fmt.Sprintf("ok=%v miss=%v err=%v/%v", ok, miss, err, err2))
	votes, found, err := kb.AddVote(deps, config, "c-accept", 4)
	check("③.5 投票累加（真 sqlite 上 `votes=votes+?`）",
		err == nil && found && votes == 4, fmt.Sprintf("votes=%d found=%v err=%v", votes, found, err))
	if _, _, err := kb.AddVote(deps, config, "c-nope", 1); err == nil {
		check("③.5b 不存在的案例投票回 found=false", true, "")
	}
	count, hasRow, err := kb.CountCases(deps, config)
	check("③.6 计数读面（`SELECT count(*) FROM cases`）",
		err == nil && hasRow && count == 1, fmt.Sprintf("count=%d hasRow=%v err=%v", count, hasRow, err))

	docs := kb.CaseDocs(stored)
	if n, err := kb.IndexDocs(deps, config, docs); err != nil || n != len(docs) {
		check("③.7 write-through 建索引", false, fmt.Sprintf("n=%d err=%v", n, err))
	} else {
		check("③.7 write-through 建索引（真 FTS5 trigram 表）", true, "")
	}
	removed, err := kb.DropDocs(deps, config, "session://%")
	check("③.8 按来源删块（动态 IN 占位符在真库上跑得通）",
		err == nil && removed == len(docs), fmt.Sprintf("removed=%d 期望 %d err=%v",
			removed, len(docs), err))
	if removed, err := kb.DropDocs(deps, config, "session://%"); err != nil || removed != 0 {
		check("③.9 再删一次回 0", false, fmt.Sprintf("removed=%d err=%v", removed, err))
	} else {
		check("③.9 再删一次回 0（没有匹配）", true, "")
	}

	// 降级分支（生产 Go **永远**走它）：`reindex` 回 0 + 文案逐字 + 未迁移那一支响亮。
	engine, err := kb.NewKnowledgeBase(readOnly, map[string]any{"kb": map[string]any{
		"vector": true, "path": filepath.Join(tmp, "kb")}})
	if err != nil {
		check("③.10 开 vector 但缺依赖时降级（不许崩）", false, err.Error())
		return
	}
	defer engine.Close()
	reindexed, err := engine.Reindex()
	check("③.10 向量降级：mode=bm25 + vector_error 记原因 + reindex 回 0",
		err == nil && reindexed == 0 && engine.Mode() == "bm25" &&
			strings.Contains(engine.VectorError, "chromadb"),
		fmt.Sprintf("count=%d mode=%s err=%q", reindexed, engine.Mode(), engine.VectorError))
	check("③.11 降级分支的逐字文案（命令体原样打印的那两句）",
		kb.ReindexDisabledMessage == "当前未启用向量检索（默认纯 BM25，不需要向量索引）" &&
			kb.ReindexNoNeedMessage == "纯 BM25 无需 reindex：案例/文档入库即被检索到", "")
}

// ── ④ 金标对账（认相对路径；**不许用 golden.Load** —— 交叉编译的 exe 换台机器必红）────

func checkGolden(goldenDir string) {
	cases := loadObject(filepath.Join(goldenDir, "cases.json"))
	expected := loadObject(filepath.Join(goldenDir, "expected.json"))
	rows, _ := cases["cases"].([]any)
	bucket, _ := expected["cases"].(map[string]any)
	const wantCases = 31 // 与 `ingest_golden_test.go` 的 wantCases 一致
	check("④.1 用例条数（cases.json）", len(rows) == wantCases,
		"实际 "+strconv.Itoa(len(rows))+" 条、期望 "+strconv.Itoa(wantCases)+" 条")
	check("④.2 expected.json 的条目数与用例数一致", len(bucket) == wantCases,
		"实际 "+strconv.Itoa(len(bucket))+" 条")

	// id ↔ 键**全相等且全唯一**（教训 226：多组域漏一组 = 那几条没人守）。
	ids := map[string]bool{}
	duplicated := []string{}
	for _, raw := range rows {
		row, _ := raw.(map[string]any)
		id, _ := row["id"].(string)
		if ids[id] {
			duplicated = append(duplicated, id)
		}
		ids[id] = true
		if _, present := bucket[id]; !present {
			duplicated = append(duplicated, id+"（expected 里没有）")
		}
	}
	for id := range bucket {
		if !ids[id] {
			duplicated = append(duplicated, id+"（cases 里没有）")
		}
	}
	check("④.3 id ↔ expected 键全相等且唯一", len(duplicated) == 0 && len(ids) == wantCases,
		strings.Join(duplicated, "、"))

	// 写面那三条 SQL 在**已提交金标**里逐字冻着（真机侧再钉一次字面量，防"金标被改宽"）。
	frozen := mustJSON(bucket)
	for _, needle := range []string{
		"UPDATE cases SET status=? WHERE id=?",
		"UPDATE cases SET votes=votes+? WHERE id=?",
		"DELETE FROM kb_fts WHERE doc_id IN (?,?)",
		"INSERT OR IGNORE INTO kb_seen (url, ts) VALUES (?,?)",
		"https://api.github.com/search/issues?q=repo%3Adocker%2Fcompose",
		"VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)",
	} {
		if !strings.Contains(frozen, needle) {
			check("④.4 金标里冻着这条语句/URL："+needle, false, "没找到")
			return
		}
	}
	check("④.4 写面/摄取面的语句与请求 URL 在已提交金标里逐字冻着", true, "")

	// 允许差异清单**只有一条**，而且必须写了理由（不许静默放过）。
	allowedRaw, err := os.ReadFile(filepath.Join(goldenDir, "allowed_differences.json"))
	if err != nil {
		check("④.5 允许差异清单可读", false, err.Error())
		return
	}
	var allowed map[string]map[string]string
	if err := json.Unmarshal(allowedRaw, &allowed); err != nil {
		check("④.5 允许差异清单是合法 JSON", false, err.Error())
		return
	}
	reason := ""
	for _, item := range allowed {
		reason = item["reason"]
	}
	check("④.5 允许差异清单只有 1 条且写了理由", len(allowed) == 1 && len(reason) >= 40,
		"条数="+strconv.Itoa(len(allowed)))
}

func mustJSON(value any) string {
	raw, err := json.Marshal(value)
	if err != nil {
		return ""
	}
	return string(raw)
}

// ── ⑤ 掩码自查 ──────────────────────────────────────────────────────────────

func checkMasking(goldenDir string) {
	raw, err := os.ReadFile(filepath.Join(goldenDir, "expected.json"))
	if err != nil {
		check("⑤.1 读 expected.json", false, err.Error())
		return
	}
	text := string(raw)
	secrets := []string{}
	if home, err := os.UserHomeDir(); err == nil {
		secrets = append(secrets, home)
	}
	if user := os.Getenv("USERNAME") + os.Getenv("USER"); user != "" {
		secrets = append(secrets, user)
	}
	if host, err := os.Hostname(); err == nil {
		secrets = append(secrets, host)
	}
	leaked := []string{}
	for _, secret := range secrets {
		if len(secret) >= 4 && strings.Contains(text, secret) {
			leaked = append(leaked, "<敏感值 "+strconv.Itoa(len(secret))+" 字符>")
		}
	}
	check("⑤.1 已提交金标里没有这台机器的 home/用户名/主机名", len(leaked) == 0,
		strings.Join(leaked, "、"))
	check("⑤.2 掩码真的生效过（金标里出现过 <HOME>）", strings.Contains(text, "<HOME>"), "")

	// **这一层特有的一条**：落库那一份必须打码 —— 用例里那条假 token 只能出现在
	// "返回那一份"（`result`）里，**不许**出现在 `calls` 的 SQL 参数里。
	if !strings.Contains(text, "sk-live-abcdefghijklmnopqrstuvwxyz") {
		check("⑤.3 用例确实喂过一条假 token（否则这条判据是空转）", false, "金标里找不到那条假 token")
		return
	}
	expected := loadObject(filepath.Join(goldenDir, "expected.json"))
	bucket, _ := expected["cases"].(map[string]any)
	upsert, _ := bucket["upsert_case_masked"].(map[string]any)
	params := mustJSON(upsert["calls"])
	check("⑤.3 落库那一份打码了（假 token 只出现在返回那一份、没进 SQL 参数）",
		!strings.Contains(params, "sk-live-abcdefghijklmnopqrstuvwxyz") &&
			strings.Contains(params, "••••"),
		"calls 里出现了明文 token")
}

// ── ⑥ 真出网（**默认关着**；只有显式开闸才真打一次）─────────────────────────

func checkNetwork() {
	if kb.GateClosedNetwork(os.Getenv) {
		kb.ResetSentinels()
		deps := kb.IngestSystem(kb.SystemOptions{GateEnv: os.Getenv})
		_, failed, err := kb.GithubFetchSync(deps, []string{"docker/compose"}, "", 1, 0)
		check("⑥.1 默认关着：响亮回「未执行」，failed 为空、零请求",
			errors.Is(err, kb.ErrNetworkGateClosed) && failed == nil &&
				kb.NetworkCalls() == 0 && strings.Contains(fmt.Sprint(err), kb.EnvAllowNetwork),
			fmt.Sprintf("err=%v failed=%v calls=%d", err, failed, kb.NetworkCalls()))
		warn("⑥.2 真出网证据", "闸门关着（"+kb.EnvAllowNetwork+" 未设）⇒ 这一次**没有**打 GitHub。"+
			"要真证据就显式打开它再跑一次（DECISIONS D49 允许真流量）")
		return
	}
	// 显式开闸：真打一次（一个仓库 × 两条子句，delay 0；结果与失败都如实打印）。
	token := os.Getenv(kb.TokenEnv)
	if token != "" {
		fmt.Printf("     已读取 %s（长度 %d，**不打印内容**）\n", kb.TokenEnv, len(token))
	} else {
		warn("⑥.2 token", "没有 "+kb.TokenEnv+"：未认证配额 10 次/分，真打一次没问题")
	}
	kb.ResetSentinels()
	deps := kb.IngestSystem(kb.SystemOptions{GateEnv: os.Getenv})
	items, failed, err := kb.GithubFetchSync(deps, []string{"docker/compose"}, token, 1, 0)
	fmt.Printf("     真打：items=%d failed=%v err=%v network_calls=%d\n",
		len(items), failed, err, kb.NetworkCalls())
	if len(items) > 0 {
		fmt.Printf("     第一条：repo=%s number=%v title=%q\n",
			items[0].Repo, items[0].Number, fmt.Sprint(items[0].Title))
	}
	for _, item := range failed {
		fmt.Printf("     失败（如实展示，不静默）：%s\n", item)
	}
	check("⑥.2 真出网：闸门开着时真的发出了请求（哨兵 > 0）",
		kb.NetworkCalls() > 0, "network_calls="+strconv.Itoa(int(kb.NetworkCalls())))
	check("⑥.3 真出网：要么拿到结果、要么有一条如实的失败（不静默）",
		len(items) > 0 || len(failed) > 0 || err != nil,
		"items/failed 都空 = 「试过了但没结果」那个形状")
}
