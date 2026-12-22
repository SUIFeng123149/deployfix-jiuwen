// 命令：48 —— P3 第十四块（Agent 成功路径的两个写面接线：KB 落案例 + 项目形态刷新）
// 的**真机验收**。
//
// 金标能冻住"判据"（写了哪几条 SQL、参数是什么），但**冻不住**：
// 那几条 SQL 在**真 SQLite** 上到底建不建得出表、落不落得进去、检索得到查不到；
// 写闸门是不是真的挂在生产原语上；`RefreshFacts` 换掉 stub 之后**真的**重新探测。
// 这一层只能在真机上验。
//
// 必须在**仓库根**跑（下面的路径都是相对的：testdata/golden/kbharvest/…）。
//
//	bash /mnt/d/.new_project/_scratch/round_p3_14/build_48.sh          # Linux 同源跑
//	powershell -NoProfile -File D:\.new_project\_scratch\round_p3_14\accept_48.ps1
//
// 通过判据：最后一行 ACCEPT_RESULT=PASS 且退出码 0。
//
// 本轮验收做什么：
//
//	① 生产装配（检索面 7 项不许动 / 写面 10 项 / agent 19 项 / 逐项 drop 点名 panic）
//	② 写闸门（命名 / 不撞名 / 关着时零落痕且一个目录都不建 / 开着时真的落盘）
//	③ **真写一次 KB**：真 sqlite 临时库上落案例 + write-through 索引 + 真 FTS5 检索命中
//	④ **真形态刷新**：真 intake 在临时 compose 项目上把 unknown 识别成 compose
//	⑤ 金标在真机上的那一份：cases↔expected 自核 + 常量与 SQL 文本逐条对账
//	⑥ 掩码自查（已提交金标里没有这台机器的 home / 用户名 / 主机名）
//
// 纪律：验收程序默认只做「读 + 写**自己的临时目录**」；不出网、不起子进程、不碰用户真实的
// 知识库（配置里的 `[kb].path` 指向本程序造的临时目录，跑完删掉）。
package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"

	"deployfix/src/internal/agent"
	"deployfix/src/internal/capabilities"
	"deployfix/src/internal/intake"
	"deployfix/src/internal/kb"
	"deployfix/src/internal/models"
	"deployfix/src/internal/pyjson"

	_ "modernc.org/sqlite"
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

// gateClosed 是"所有闸门都关着"的 GateEnv（真机验收的默认姿态）。
func gateClosed(string) string { return "" }

// gateKbWriteOnly 只开 `DEPLOYFIX_KB_ALLOW_WRITE`（其余闸门保持关着）。
func gateKbWriteOnly(name string) string {
	if name == kb.EnvAllowWrite {
		return "1"
	}
	return ""
}

func main() {
	root, err := os.Getwd()
	if err != nil {
		fmt.Println("FAIL  取工作目录:", err)
		os.Exit(1)
	}
	goldenDir := filepath.Join(root, "src", "testdata", "golden", "kbharvest")
	fmt.Printf("平台：%s/%s  金标：%s\n", runtime.GOOS, runtime.GOARCH, goldenDir)

	checkAssembly()
	checkGates()
	checkRealKBWrite()
	checkRefreshFacts()
	checkGolden(goldenDir)
	checkMasking(goldenDir)

	fmt.Println()
	if len(failures) == 0 {
		fmt.Printf("PASS 项数：%d\n", checks)
		fmt.Println("ACCEPT_RESULT=PASS")
		return
	}
	fmt.Printf("ACCEPT_RESULT=FAIL（%d 项）\n", len(failures))
	os.Exit(1)
}

// ── ① 生产装配 ──────────────────────────────────────────────────────────────

func checkAssembly() {
	defer func() {
		if recovered := recover(); recovered != nil {
			check("① 装配检查不 panic", false, fmt.Sprint(recovered))
		}
	}()

	// ①.1 检索面（`acceptance/p224` ①.1 逐项对账的就是这一份，7 项**不许动**）。
	read := kb.System(kb.SystemOptions{GateEnv: gateClosed})
	readPoints := []struct {
		name  string
		value any
	}{
		{"FS", read.FS}, {"SQLite", read.SQLite}, {"ExpandUser", read.ExpandUser},
		{"HTTP", read.HTTP}, {"Env", read.Env}, {"GateEnv", read.GateEnv},
		{"NewVectorStore", read.NewVectorStore},
	}
	missing := []string{}
	for _, point := range readPoints {
		if point.value == nil {
			missing = append(missing, point.name)
		}
	}
	check("①.1 检索面 kb.System 7 项逐项非 nil（既有的那一份装配不许动）",
		len(missing) == 0 && len(readPoints) == kb.InjectionPointCount(),
		strings.Join(missing, "、")+" 个数="+strconv.Itoa(len(readPoints)))

	// ①.2 写面 10 项（检索面 7 + SQLiteWrite / UUID / NowUTCISO）。
	write := kb.HarvestSystem(kb.SystemOptions{GateEnv: gateClosed})
	writePoints := []struct {
		name  string
		value any
	}{
		{"SQLiteWrite", write.SQLiteWrite}, {"UUID", write.UUID}, {"NowUTCISO", write.NowUTCISO},
		{"FS", write.FS}, {"SQLite", write.SQLite}, {"ExpandUser", write.ExpandUser},
		{"HTTP", write.HTTP}, {"Env", write.Env}, {"GateEnv", write.GateEnv},
		{"NewVectorStore", write.NewVectorStore},
	}
	writeMissing := []string{}
	for _, point := range writePoints {
		if point.value == nil {
			writeMissing = append(writeMissing, point.name)
		}
	}
	check("①.2 写面 kb.HarvestSystem 10 项逐项非 nil",
		len(writeMissing) == 0 && len(writePoints) == kb.HarvestInjectionPointCount(),
		strings.Join(writeMissing, "、")+" 个数="+strconv.Itoa(len(writePoints)))

	// ①.3 逐项 drop → Require() 必须点名 panic（值类型装箱进 any 之后 ≠ nil 那条坑的反面）。
	drops := []struct {
		name string
		drop func(d *kb.HarvestDeps)
	}{
		{"SQLiteWrite", func(d *kb.HarvestDeps) { d.SQLiteWrite = nil }},
		{"UUID", func(d *kb.HarvestDeps) { d.UUID = nil }},
		{"NowUTCISO", func(d *kb.HarvestDeps) { d.NowUTCISO = nil }},
		{"FS", func(d *kb.HarvestDeps) { d.FS = nil }},
	}
	badDrops := []string{}
	for _, item := range drops {
		func() {
			broken := write
			item.drop(&broken)
			defer func() {
				recovered := recover()
				if recovered == nil {
					badDrops = append(badDrops, item.name+"（没 panic）")
					return
				}
				if !strings.Contains(fmt.Sprint(recovered), item.name) {
					badDrops = append(badDrops, item.name+"（panic 没点名）")
				}
			}()
			broken.Require()
		}()
	}
	check("①.3 写面逐项 drop 后 Require() 点名 panic", len(badDrops) == 0, strings.Join(badDrops, "、"))

	// ①.4/①.5 agent 的 19 项与自检（两个写面就在这 19 项里）。
	system := agent.System(agent.SystemOptions{GateEnv: gateClosed})
	agentPoints := []struct {
		name  string
		value any
	}{
		{"Chat", system.Chat}, {"Verdict", system.Verdict}, {"UUID", system.UUID},
		{"Registry", system.Registry}, {"Store", system.Store}, {"Emit", system.Emit},
		{"EmitCtx", system.EmitCtx}, {"Clock", system.Clock}, {"FS", system.FS},
		{"ComposeHint", system.ComposeHint}, {"RefreshFacts", system.RefreshFacts},
		{"HarvestCase", system.HarvestCase}, {"HarvestIndex", system.HarvestIndex},
		{"FindCompose", system.FindCompose}, {"ResolveCompose", system.ResolveCompose},
		{"WithFile", system.WithFile}, {"RunSubprocess", system.RunSubprocess},
		{"ReadText", system.ReadText}, {"GateEnv", system.GateEnv},
	}
	agentMissing := []string{}
	for _, point := range agentPoints {
		if point.value == nil {
			agentMissing = append(agentMissing, point.name)
		}
	}
	check("①.4 agent.System 19 项逐项非 nil",
		len(agentMissing) == 0 && len(agentPoints) == agent.InjectionPointCount(),
		strings.Join(agentMissing, "、")+" 个数="+strconv.Itoa(len(agentPoints)))
	check("①.5 agent.SystemSmoke()（两张装配表自检）", agent.SystemSmoke() == nil, "SystemSmoke 报错")
}

// ── ② 写闸门 ────────────────────────────────────────────────────────────────

func checkGates() {
	// ②.1 命名属于家族 + 与既有每一道写闸门都不同名（撞名 = 用户开一道连带开了另一道）。
	others := []string{
		"DEPLOYFIX_DEPS_ALLOW_WRITE", "DEPLOYFIX_SELFCHECK_ALLOW_WRITE",
		"DEPLOYFIX_PACKAGING_ALLOW_WRITE", "DEPLOYFIX_ENGINE_ALLOW_WRITE",
		"DEPLOYFIX_INSTALL_ALLOW_WRITE", "DEPLOYFIX_AGENT_ALLOW_WRITE",
		"DEPLOYFIX_WINSERVICE_ALLOW_WRITE", "DEPLOYFIX_KB_ALLOW_NETWORK",
	}
	clash := []string{}
	for _, other := range others {
		if kb.EnvAllowWrite == other {
			clash = append(clash, other)
		}
	}
	check("②.1 写闸门命名属于家族（DEPLOYFIX_*_ALLOW_WRITE）且与既有每一道都不同名",
		strings.HasPrefix(kb.EnvAllowWrite, "DEPLOYFIX_") &&
			strings.HasSuffix(kb.EnvAllowWrite, "_ALLOW_WRITE") && len(clash) == 0,
		strings.Join(clash, "、")+" 闸门名="+kb.EnvAllowWrite)
	check("②.2 闸门关着的文案是「未执行」（不是「试过了但失败」）+ 点名环境变量",
		strings.Contains(kb.ErrWriteGateClosed.Error(), "未执行") &&
			strings.Contains(kb.ErrWriteGateClosed.Error(), kb.EnvAllowWrite),
		kb.ErrWriteGateClosed.Error())

	// ②.3/②.4 关着时：两个写面都如实回错 + 零落痕 + 一个目录都不建。
	root, err := os.MkdirTemp("", "df48-closed-")
	if err != nil {
		check("②.3 造临时目录", false, err.Error())
		return
	}
	defer func() { _ = os.RemoveAll(root) }()
	closedConfig := map[string]any{"kb": map[string]any{"path": filepath.Join(root, "kb")}}
	closedWrite := kb.HarvestSystem(kb.SystemOptions{GateEnv: gateClosed})
	kb.ResetSentinels()
	_, sessionErr := kb.HarvestSession(closedWrite, closedConfig, realInput())
	_, indexErr := kb.HarvestIndexCase(closedWrite, closedConfig, realCase())
	check("②.3 闸门关着时 HarvestSession / HarvestIndexCase 都回 ErrWriteGateClosed",
		errors.Is(sessionErr, kb.ErrWriteGateClosed) && errors.Is(indexErr, kb.ErrWriteGateClosed),
		fmt.Sprintf("session=%v index=%v", sessionErr, indexErr))
	if _, statErr := os.Stat(filepath.Join(root, "kb")); statErr == nil {
		check("②.4 闸门关着时零落痕 + 一个目录都不建", false, "竟然建出了目录")
	} else {
		check("②.4 闸门关着时零落痕 + 一个目录都不建", kb.WriteCalls() == 0,
			"写落痕="+strconv.FormatInt(kb.WriteCalls(), 10))
	}
}

// ── ③ 真写一次 KB（真 sqlite 临时库）────────────────────────────────────────

func realInput() kb.HarvestInput {
	return kb.HarvestInput{
		SessionID:    "s48",
		ProjectRoot:  "/proj",
		DeployMethod: "compose",
		Stack:        "node",
		Commands: []*pyjson.Object{
			pyjson.NewObjectFrom(pyjson.F("argv", []any{"ls", "-la"}),
				pyjson.F("exit_code", 0), pyjson.F("tier", 1)),
			pyjson.NewObjectFrom(pyjson.F("argv", []any{"docker", "compose", "up", "-d"}),
				pyjson.F("exit_code", 0), pyjson.F("tier", 2)),
		},
		Patches: []*pyjson.Object{
			pyjson.NewObjectFrom(pyjson.F("path", "docker-compose.yml"),
				pyjson.F("diff", "--- a/x\n+++ b/x\n-8080:80\n+8081:80\n")),
		},
		SessionDir:    "/proj/sessions/s48",
		Summary:       "compose 起不来：端口被占，改端口后恢复",
		FailingOutput: "Error response from daemon: port is already allocated（token=abcdef123456）",
		EnvSnapshot: pyjson.NewObjectFrom(
			pyjson.F("hostname", "box"),
			pyjson.F("password", "password=hunter2secret"),
			pyjson.F("cpu_count", 8),
		),
	}
}

func realCase() *kb.FixCase {
	return &kb.FixCase{
		ID: "c48accept01", Symptom: "docker compose up 起不来：端口冲突",
		RootCause: "宿主端口 8080 被占", Steps: []string{"docker compose down", "改端口", "docker compose up -d"},
		Stack: "node", SessionID: "s48", Status: kb.HarvestStatus, CreatedAt: "2026-01-01T00:00:00+00:00",
	}
}

func checkRealKBWrite() {
	root, err := os.MkdirTemp("", "df48-write-")
	if err != nil {
		check("③.0 造临时知识库目录", false, err.Error())
		return
	}
	defer func() { _ = os.RemoveAll(root) }()
	kbRoot := filepath.Join(root, "kb")
	dbPath := filepath.Join(kbRoot, "kb.db")
	config := map[string]any{"kb": map[string]any{"path": kbRoot}}

	write := kb.HarvestSystem(kb.SystemOptions{GateEnv: gateKbWriteOnly})
	kb.ResetSentinels()
	caseRow, err := kb.HarvestSession(write, config, realInput())
	check("③.1 真写一次 KB：HarvestSession 成功并回案例（真 sqlite 临时库）",
		err == nil && caseRow != nil && strings.HasPrefix(caseRow.ID, kb.HarvestIDPrefix),
		fmt.Sprintf("err=%v case=%v", err, caseRow))

	// 只读面读回来（生产的那条检索链）。
	read := kb.System(kb.SystemOptions{GateEnv: gateClosed})
	store, storeErr := kb.NewKBStore(read, dbPath)
	if storeErr != nil {
		check("③.2 只读打开刚落库的 kb.db", false, storeErr.Error())
		return
	}
	stored, readErr := store.GetCase(caseRow.ID)
	store.Close()
	check("③.2 案例真的落进 cases 表（生产只读面逐列读回）",
		readErr == nil && stored != nil && stored.SigHash == caseRow.SigHash &&
			stored.Stack == "node" && stored.DeployMethod == "compose" &&
			stored.SessionID == "s48" && stored.Status == kb.HarvestStatus,
		fmt.Sprintf("err=%v stored=%+v", readErr, stored))
	check("③.3 返回的案例**没打码**、落库的案例**打了码**（参考实现的实际行为）",
		strings.Contains(caseRow.Symptom, "token=abcdef123456") &&
			!strings.Contains(stored.Symptom, "abcdef123456") &&
			!strings.Contains(stored.RootCause, "abcdef123456"),
		fmt.Sprintf("返回=%q 落库=%q", caseRow.Symptom, stored.Symptom))

	if count, countErr := countCases(dbPath); countErr != nil || count != 1 {
		check("③.4 知识库真的长了一条（capabilities 的计数语句）", false,
			fmt.Sprintf("count=%d err=%v", count, countErr))
	} else {
		check("③.4 知识库真的长了一条（capabilities 的计数语句）", true, "")
	}

	written, indexErr := kb.HarvestIndexCase(write, config, caseRow)
	index, indexOpenErr := kb.NewBM25Index(read, dbPath)
	if indexOpenErr != nil {
		check("③.5 write-through 索引：真 FTS5 检索命中新案例", false, indexOpenErr.Error())
	} else {
		defer index.Close()
		hits, searchErr := index.Search("docker compose 端口", 10)
		docID := ""
		if len(hits) > 0 {
			if value, present := hits[0].Get("doc_id"); present {
				docID, _ = value.(string)
			}
		}
		check("③.5 write-through 索引：真 FTS5 检索命中新案例（trigram，中文可命中）",
			indexErr == nil && written >= 1 && searchErr == nil && len(hits) > 0 &&
				docID == kb.IndexDocIDPrefix+caseRow.ID+":0",
			fmt.Sprintf("written=%d hits=%d doc_id=%q searchErr=%v indexErr=%v",
				written, len(hits), docID, searchErr, indexErr))
	}

	// 只读底线：写面真写，检索面**仍然**写不进去（mode=ro）。
	conn, connErr := read.SQLite.Open(dbPath)
	if connErr != nil {
		check("③.6 检索面仍是只读（真 SQLite 拒绝写语句）", false, connErr.Error())
	} else {
		_, writeErr := conn.Execute("INSERT INTO cases (id, sig_hash) VALUES ('x','y')")
		conn.Close()
		check("③.6 检索面仍是只读（真 SQLite 拒绝写语句）", writeErr != nil,
			"只读连接竟然写成功了")
	}
	if info, statErr := os.Stat(dbPath); statErr != nil || info.Size() == 0 {
		check("③.7 kb.db 真的落盘且非空", false, fmt.Sprintf("err=%v", statErr))
	} else {
		check("③.7 kb.db 真的落盘且非空（"+strconv.FormatInt(info.Size(), 10)+" 字节）", true, "")
	}
	if kb.WriteCalls() != 2 {
		check("③.8 两次写操作各记一次落痕哨兵", false, "落痕="+strconv.FormatInt(kb.WriteCalls(), 10))
	} else {
		check("③.8 两次写操作各记一次落痕哨兵", true, "")
	}
}

// countCases 用 capabilities 的**那一条**计数语句（单一事实来源）在真库上数案例。
func countCases(dbPath string) (int, error) {
	db, err := sql.Open("sqlite", kb.ReadOnlyDSN(dbPath))
	if err != nil {
		return 0, err
	}
	defer func() { _ = db.Close() }()
	var count int
	if err := db.QueryRow(capabilities.KBCountSQL).Scan(&count); err != nil {
		return 0, err
	}
	return count, nil
}

// ── ④ 真形态刷新（W6）──────────────────────────────────────────────────────

func checkRefreshFacts() {
	root, err := os.MkdirTemp("", "df48-refresh-")
	if err != nil {
		check("④.0 造临时项目目录", false, err.Error())
		return
	}
	defer func() { _ = os.RemoveAll(root) }()
	compose := filepath.Join(root, "docker-compose.yml")
	body := "services:\n  web:\n    ports:\n      - \"7002:80\"\n"
	if err := os.WriteFile(compose, []byte(body), 0o644); err != nil {
		check("④.0 造 compose 样例", false, err.Error())
		return
	}
	before := models.ProjectProfile{Root: root, Stack: "unknown", DeployMethod: "unknown",
		Warnings: []string{intake.WarnNoManifest, intake.WarnEmptyUnknown}}
	system := agent.System(agent.SystemOptions{GateEnv: gateClosed})
	updated, facts, refreshErr := system.RefreshFacts(before)
	check("④.1 真机形态刷新：clone 之后才看出是 compose（unknown → compose）",
		refreshErr == nil && updated.DeployMethod == "compose" &&
			updated.ComposeFile != nil && strings.HasSuffix(*updated.ComposeFile, "docker-compose.yml"),
		fmt.Sprintf("err=%v method=%q compose=%v", refreshErr, updated.DeployMethod, updated.ComposeFile))

	factsMethod := ""
	if facts != nil {
		if value, present := facts.Get("deploy_method"); present {
			factsMethod, _ = value.(string)
		}
	}
	check("④.2 facts_of 与刷新后的画像是同一份结论", facts != nil && facts.Len() > 0 &&
		factsMethod == "compose", fmt.Sprintf("facts=%v method=%q", facts, factsMethod))

	var notMigrated agent.NotMigratedError
	check("④.3 不再是 NotMigratedError（旧 stub 的形状）",
		!errors.As(refreshErr, &notMigrated), fmt.Sprintf("err=%v", refreshErr))

	stale := false
	for _, warning := range updated.Warnings {
		if warning == intake.WarnNoManifest {
			stale = true
		}
	}
	check("④.4 接入期的 stale 告警在项目就位后被撤掉", !stale, strings.Join(updated.Warnings, " | "))

	missing := filepath.Join(root, "nope")
	kept, _, keptErr := system.RefreshFacts(models.ProjectProfile{Root: missing,
		Stack: "unknown", DeployMethod: "unknown"})
	check("④.5 目录不存在 → 原样返回（判据层的保守分支，不是猜）",
		keptErr == nil && kept.DeployMethod == "unknown" && kept.Root == missing,
		fmt.Sprintf("err=%v profile=%+v", keptErr, kept))
}

// ── ⑤ 金标（真机复算）──────────────────────────────────────────────────────

func checkGolden(goldenDir string) {
	cases := loadObject(filepath.Join(goldenDir, "cases.json"))
	expected := loadObject(filepath.Join(goldenDir, "expected.json"))
	caseRows, _ := cases["cases"].([]any)
	expectedCases, _ := expected["cases"].(map[string]any)

	caseIDs := []string{}
	for _, raw := range caseRows {
		row, _ := raw.(map[string]any)
		id, _ := row["id"].(string)
		caseIDs = append(caseIDs, id)
	}
	sort.Strings(caseIDs)
	expectedIDs := []string{}
	for id := range expectedCases {
		expectedIDs = append(expectedIDs, id)
	}
	sort.Strings(expectedIDs)
	check("⑤.1 cases.json 的 id 与 expected.json 的 cases 键**逐个相等**（"+strconv.Itoa(len(caseIDs))+" 条）",
		len(caseIDs) == 25 && strings.Join(caseIDs, ",") == strings.Join(expectedIDs, ","),
		"cases="+strings.Join(caseIDs, ",")+" expected="+strings.Join(expectedIDs, ","))

	// ⑤.2 constants 组：金标里的值在真机上逐项复算（Go 常量 vs 参考实现）。
	check("⑤.2 常量表在真机复算（Go 侧 constants vs 金标）",
		constantsMatch(expectedCases), constantsDetail(expectedCases))

	// ⑤.3 每一条 harvest_session 的写语句都必须**逐字**等于生产的 UpsertCaseSQL。
	sessionBad := []string{}
	sessionCount := 0
	for _, raw := range caseRows {
		row, _ := raw.(map[string]any)
		fn, _ := row["fn"].(string)
		if fn != "harvest_session" {
			continue
		}
		sessionCount++
		id, _ := row["id"].(string)
		entry, _ := expectedCases[id].(map[string]any)
		row2 := goldenEntry(entry)
		if row2 == nil {
			sessionBad = append(sessionBad, id+"（金标缺这一条）")
			continue
		}
		if _, isError := row2["error"]; isError { // 预期报错的那几条：不许有写语句
			if calls := goldenCalls(entry); len(calls) != 0 {
				sessionBad = append(sessionBad, id+"（报错却写了库）")
			}
			continue
		}
		calls := goldenCalls(entry)
		if len(calls) != 1 {
			sessionBad = append(sessionBad, id+"（写语句 "+strconv.Itoa(len(calls))+" 条）")
			continue
		}
		if sqlText, _ := calls[0]["sql"].(string); sqlText != kb.UpsertCaseSQL {
			sessionBad = append(sessionBad, id+"（SQL 与生产常量不同）")
		}
	}
	check("⑤.3 "+strconv.Itoa(sessionCount)+" 条落案例用例的写语句逐字等于生产的 UpsertCaseSQL",
		len(sessionBad) == 0, strings.Join(sessionBad, "、"))

	// ⑤.4 索引用例：每个分块三条写语句、**次序固定**（DELETE → kb_chunks → kb_fts）。
	indexBad := []string{}
	indexCount := 0
	for _, raw := range caseRows {
		row, _ := raw.(map[string]any)
		if fn, _ := row["fn"].(string); fn != "harvest_index_case" {
			continue
		}
		indexCount++
		id, _ := row["id"].(string)
		entry, _ := expectedCases[id].(map[string]any)
		calls := goldenCalls(entry)
		if len(calls)%3 != 0 {
			indexBad = append(indexBad, id+"（写语句不是 3 的倍数）")
			continue
		}
		for offset := 0; offset < len(calls); offset += 3 {
			if indexCallOrderWrong(calls[offset : offset+3]) {
				indexBad = append(indexBad, id+"（第 "+strconv.Itoa(offset/3)+" 个分块的次序/文本不对）")
			}
		}
	}
	check("⑤.4 "+strconv.Itoa(indexCount)+" 条索引用例的写语句次序与文本逐条对账", len(indexBad) == 0,
		strings.Join(indexBad, "、"))
}

func goldenEntry(entry map[string]any) map[string]any {
	if entry == nil {
		return nil
	}
	result, _ := entry["result"].(map[string]any)
	return result
}

func goldenCalls(entry map[string]any) []map[string]any {
	out := []map[string]any{}
	if entry == nil {
		return out
	}
	items, _ := entry["calls"].([]any)
	for _, raw := range items {
		call, _ := raw.(map[string]any)
		if call != nil {
			out = append(out, call)
		}
	}
	return out
}

func indexCallOrderWrong(calls []map[string]any) bool {
	want := []string{kb.DeleteFTSDocSQL, kb.UpsertChunkSQL, kb.InsertFTSSQL}
	for index, call := range calls {
		if sqlText, _ := call["sql"].(string); sqlText != want[index] {
			return true
		}
	}
	return false
}

// constantsMatch 把金标 constants 组里每个值换成文本再与 Go 常量比（数字的形态无关紧要）。
func constantsMatch(expectedCases map[string]any) bool {
	return len(constantsDetail(expectedCases)) == 0
}

func constantsDetail(expectedCases map[string]any) string {
	entry, _ := expectedCases["constants"].(map[string]any)
	result, _ := entry["result"].(map[string]any)
	if result == nil {
		return "金标里没有 constants 组"
	}
	got := map[string]any{
		"harvest_id_prefix":     kb.HarvestIDPrefix,
		"harvest_id_chars":      kb.HarvestIDChars,
		"symptom_chars":         kb.HarvestSymptomChars,
		"root_cause_chars":      kb.HarvestRootCauseChars,
		"step_chars":            kb.HarvestStepChars,
		"diff_lines":            kb.HarvestDiffLines,
		"diff_line_chars":       kb.HarvestDiffLineChars,
		"diff_join":             kb.HarvestDiffJoin,
		"verification":          kb.HarvestVerification,
		"status":                kb.HarvestStatus,
		"patch_prefix":          kb.HarvestPatchPrefix,
		"patch_unknown_path":    kb.HarvestPatchUnknownPath,
		"index_doc_id_prefix":   kb.IndexDocIDPrefix,
		"index_url_scheme":      kb.IndexURLScheme,
		"index_title_prefix":    kb.IndexTitlePrefix,
		"index_on_harvest_key":  kb.IndexOnHarvestKey,
		"chunk_size_default":    kb.ChunkSizeDefault,
		"chunk_overlap_default": kb.ChunkOverlapDefault,
	}
	bad := []string{}
	for key, value := range got {
		want, present := result[key]
		if !present {
			bad = append(bad, key+"（金标缺）")
			continue
		}
		if fmt.Sprint(value) != numberText(want) {
			bad = append(bad, key+"="+fmt.Sprint(value)+"≠"+numberText(want))
		}
	}
	if noise, ok := result["noise_commands"].([]any); ok {
		want := []string{}
		for _, item := range noise {
			want = append(want, fmt.Sprint(item))
		}
		if strings.Join(want, ",") != strings.Join(kb.HarvestNoiseCommands, ",") {
			bad = append(bad, "noise_commands 不一致")
		}
	} else {
		bad = append(bad, "noise_commands（金标缺）")
	}
	sort.Strings(bad)
	return strings.Join(bad, "、")
}

// numberText 把 JSON 解出来的数字折成整数文本（`1` 与 `1.0` 一视同仁）。
func numberText(value any) string {
	if number, ok := value.(float64); ok {
		return strconv.FormatInt(int64(number), 10)
	}
	return fmt.Sprint(value)
}

// ── ⑥ 掩码自查 ──────────────────────────────────────────────────────────────

func checkMasking(goldenDir string) {
	raw, err := os.ReadFile(filepath.Join(goldenDir, "expected.json"))
	if err != nil {
		check("⑥.1 读 expected.json", false, err.Error())
		return
	}
	text := string(raw)
	secrets := []string{}
	if home, homeErr := os.UserHomeDir(); homeErr == nil {
		secrets = append(secrets, home)
	}
	if user := os.Getenv("USERNAME") + os.Getenv("USER"); user != "" {
		secrets = append(secrets, user)
	}
	if host, hostErr := os.Hostname(); hostErr == nil {
		secrets = append(secrets, host)
	}
	leaked := []string{}
	for _, secret := range secrets {
		if len(secret) >= 4 && strings.Contains(text, secret) {
			leaked = append(leaked, "<敏感值 "+strconv.Itoa(len(secret))+" 字符>")
		}
	}
	check("⑥.1 已提交金标里没有这台机器的 home/用户名/主机名", len(leaked) == 0,
		strings.Join(leaked, "、"))
	check("⑥.2 掩码真的生效过（金标里出现过 <HOME>）", strings.Contains(text, "<HOME>"), "")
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
