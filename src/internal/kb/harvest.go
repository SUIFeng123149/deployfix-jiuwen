package kb

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"deployfix/src/internal/errs"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
	"deployfix/src/internal/secrets"
)

// 案例沉淀的**写面**（P3 第十四块）：参考实现 `kb/harvest.py::harvest_session`（78 行）
// + `kb/search.py::harvest_index_case`（10 行）+ 那两个函数背后真正写库的三段
// （`kb/db.py::KBStore.__init__ / upsert_case`、`rag/bm25.py::BM25Index.__init__ /
// _migrate_legacy_fts / add`）。
//
// # 为什么这一层以前是"未迁移"
//
// 检索面的 `Deps`（7 个注入点）打开的是**只读** DSN（`file:…?mode=ro`），而落案例要**写**
// `kb.db`。本文件给它配了**另一条**注入面 `HarvestDeps`（在 `Deps` 之上再加 3 项：
// `SQLiteWrite` / `UUID` / `NowUTCISO`）—— 而不是往 `Deps` 里塞写面：
// `kb.InjectionPointCount()==7` 有真机验收（`acceptance/p224` ①.1）逐项对账，
// 动它等于悄悄改一条**已经冻住的**装配契约（照 `agent.RollbackDeps` 的先例：写面自己一张表）。
//
// # 三条照抄（都不是"顺手改好"）
//
//  1. **返回的案例是"没打码"的那一份**：参考实现 `upsert_case` 里
//     `case = case.model_copy(update={...mask_patterns...})` 改的是**局部变量**，
//     调用方拿到（并发 `case_harvested` 事件、再喂给 `harvest_index_case`）的仍是原文。
//     落库那一份打码、返回/索引那一份不打码 —— 这是参考实现的实际行为，逐条冻在金标里。
//  2. **`steps` 的两段拼法**：命令那一段是 `" ".join(argv)[:200]`。而生产链上
//     `SessionStore.commands()` 返回的 `argv` 是**JSON 文本**（`json.dumps(argv)` 存在
//     TEXT 列里，读出来不解析）⇒ Python 迭代字符串 = **逐字符**连接。照抄，
//     不"顺手解析成列表"（`internal/store` 的文件头写着同一条：argv 是 JSON 文本）。
//  3. **`symptom` / `root_cause` 的 `or` 与切片**：`(failing_output or summary)[:400]`、
//     `summary[:300] or failing_output[:300]` —— 假值回落 + **码点**切片。
//
// # 写语句与 DDL
//
// 写语句（`UpsertCaseSQL` / `DeleteFTSDocSQL` / `UpsertChunkSQL` / `InsertFTSSQL`）
// **逐字**是参考实现里那几条，进金标 `calls`（SQL + 参数 + 顺序）。
// 建表那几条（`CaseSchemaScript` / `FTSCreateSQL` / `ChunksCreateSQL` /
// `_migrate_legacy_fts` 的三条）**不进**金标契约：参考实现走 `executescript` /
// `executemany`，而 Go 侧只有 `SQLiteConn.Execute` 一个原语（同一条 SQL 一次调用）——
// 那是**驱动形态**不是行为。它们的真伪由**真 sqlite 临时库**的单测
// （`harvest_test.go`）与真机验收 `acceptance/48` 钉住。
//
// # 与参考实现的一处显式差异（登记在案）
//
// `harvest_index_case` 里那次 `get_kb(config)`（进程内缓存 + 顺带构造 `KBStore` 的
// 只读连接）**没有迁**：`internal/kb/search.go` 的文件头早就写明"缓存只是性能优化、
// 对返回体没有影响"，而 `index_case` 只用到 `bm25`。这里只开**一条**写连接（bm25 的那条）。

// ── 常量（进金标 `constants` 用例）───────────────────────────────────────────

const (
	// HarvestIDPrefix 案例 id 的前缀（`f"c{uuid.uuid4().hex[:10]}"`）。
	HarvestIDPrefix = "c"
	// HarvestIDChars `uuid4().hex[:10]` 取几位。
	HarvestIDChars = 10
	// HarvestSymptomChars `(failing_output or summary)[:400]`。
	HarvestSymptomChars = 400
	// HarvestRootCauseChars `summary[:300] or failing_output[:300]`。
	HarvestRootCauseChars = 300
	// HarvestStepChars 命令步骤 `" ".join(argv)[:200]`。
	HarvestStepChars = 200
	// HarvestDiffLines / HarvestDiffLineChars patch 摘要：`delta_lines[:4]`、每行 `[:120]`。
	HarvestDiffLines     = 4
	HarvestDiffLineChars = 120
	// HarvestDiffJoin 多行 digest 的连接串（`" ... ".join(...)`）。
	HarvestDiffJoin = " ... "
	// HarvestVerification 落库的 `verification` 文案（逐字）。
	HarvestVerification = "会话验证通过（verify_probe OK）"
	// HarvestStatus 落库的 `status`（参考实现的 `status="candidate"`）。
	HarvestStatus = "candidate"
	// HarvestPatchPrefix 补丁步骤的前缀（`f"修改 {path}"`）。
	HarvestPatchPrefix = "修改 "
	// HarvestPatchUnknownPath `rec.get("path") or "?"` 的兜底。
	HarvestPatchUnknownPath = "?"
	// IndexOnHarvestKey `[kb].index_on_harvest`（缺省 True）。
	IndexOnHarvestKey = "index_on_harvest"
	// IndexDocIDPrefix / IndexURLScheme 索引块的 doc_id / url 形状。
	IndexDocIDPrefix = "self:"
	IndexURLScheme   = "session://"
	// IndexTitlePrefix 索引块标题的固定前缀（`f"修复案例: {id} ({stack})"`）。
	IndexTitlePrefix = "修复案例: "
)

// HarvestNoiseCommands 是"只读/噪声"命令（参考实现 `_NOISE_CMDS`）——
// **顺序与内容都是契约**：命中它（或 `argv` 为空）的记录直接跳过，不沉淀成修复步骤。
var HarvestNoiseCommands = []string{
	"ls", "cat", "head", "tail", "wc", "grep", "which", "pwd", "ps",
	"ss", "free", "uptime", "env", "whoami", "curl", "wget", "echo",
}

// ── 写语句（逐字照抄；进金标 `calls`）───────────────────────────────────────

const (
	// UpsertCaseSQL `kb/db.py::upsert_case` 的 INSERT（14 列）。
	UpsertCaseSQL = "INSERT OR REPLACE INTO cases (id, sig_hash, kind, stack, deploy_method, symptom," +
		" root_cause, steps, verification, session_id, env_snapshot, status, votes, created_at)" +
		" VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)"
	// DeleteFTSDocSQL / UpsertChunkSQL / InsertFTSSQL `rag/bm25.py::add` 的三条（**次序是契约**）。
	DeleteFTSDocSQL = "DELETE FROM kb_fts WHERE doc_id=?"
	UpsertChunkSQL  = "INSERT OR REPLACE INTO kb_chunks (doc_id, text) VALUES (?,?)"
	InsertFTSSQL    = "INSERT INTO kb_fts (text, title, url, doc_id) VALUES (?,?,?,?)"
)

// ── 建表语句（**不进金标契约**；由真 sqlite 单测与真机验收钉）────────────────

// CaseSchemaScript 是 `KBStore.__init__` 那句 `executescript` 的三条语句
// （cases 表 / sig 索引 / error_sigs 表）。**语句内容逐字照抄**；空白与缩进按 Go 排版，
// 因为"建表脚本的字节形状"不是契约（`executescript` 是驱动形态）。
const CaseSchemaScript = `CREATE TABLE IF NOT EXISTS cases (
    id TEXT PRIMARY KEY,
    sig_hash TEXT, kind TEXT, stack TEXT, deploy_method TEXT,
    symptom TEXT, root_cause TEXT, steps TEXT, verification TEXT,
    session_id TEXT, env_snapshot TEXT, status TEXT, votes INTEGER,
    created_at TEXT
);
CREATE INDEX IF NOT EXISTS idx_cases_sig ON cases (sig_hash);
CREATE TABLE IF NOT EXISTS error_sigs (
    sig_hash TEXT PRIMARY KEY,
    kind TEXT, structured TEXT, normalized_text TEXT,
    first_seen TEXT, hit_count INTEGER DEFAULT 0
);`

const (
	// FTSCreateSQL / ChunksCreateSQL `BM25Index.__init__` 的两条建表（trigram 分词器）。
	FTSCreateSQL    = "CREATE VIRTUAL TABLE IF NOT EXISTS kb_fts USING fts5(text, title, url, doc_id, tokenize='trigram')"
	ChunksCreateSQL = "CREATE TABLE IF NOT EXISTS kb_chunks (doc_id TEXT PRIMARY KEY, text TEXT)"
	// FTSMasterProbeSQL / FTSDropSQL `_migrate_legacy_fts` 的探测与重建。
	FTSMasterProbeSQL = "SELECT sql FROM sqlite_master WHERE type='table' AND name='kb_fts'"
	FTSDropSQL        = "DROP TABLE kb_fts"
	// FTSRowsSQL / InsertFTSLegacySQL 老表搬迁时读的四列与回填语句（列序与 `add` **不同**，都照抄）。
	FTSRowsSQL         = "SELECT doc_id, text, title, url FROM kb_fts"
	InsertFTSLegacySQL = "INSERT INTO kb_fts (doc_id, text, title, url) VALUES (?,?,?,?)"
)

// ── 写面注入点 ──────────────────────────────────────────────────────────────

// HarvestDeps 是**写面**的注入面：检索面 `Deps`（7 项）**嵌入** + 写面自己的 3 项。
//
// 为什么嵌入而不是另起一套：`RootOf` / `Env` / `FS` / `ExpandUser` 的口径必须与检索面
// **逐字相同**（同一个 kb.db、同一个 `~` 展开）；分开写就会漂出第二份口径。
type HarvestDeps struct {
	Deps
	// SQLiteWrite `sqlite3.connect(db_path)` 的**写面**那一份：
	// 生产实现打开 `file:<db>?mode=rwc`（并建父目录），且**闸门挂在它身上**
	// （`DEPLOYFIX_KB_ALLOW_WRITE`，关着时一个目录都不建、一个文件都不开）。
	SQLiteWrite SQLiteDB
	// UUID `uuid.uuid4().hex`（32 hex；案例 id 取前 10 位）。
	UUID func() string
	// NowUTCISO `datetime.now(timezone.utc).isoformat(timespec="seconds")` —— 形如
	// `2026-09-21T21:33:00+00:00`（**不是** `Z` 结尾那条口径，别拿 agent 的
	// `Clock.NowUTCISO` 顶）。
	NowUTCISO func() string
}

// Require 断言每一项都接上了 —— 先让检索面那张表点名，再点写面这三项。
func (d HarvestDeps) Require() HarvestDeps {
	d.Deps = d.Deps.Require()
	missing := []string{}
	if d.SQLiteWrite == nil {
		missing = append(missing, "SQLiteWrite")
	}
	if d.UUID == nil {
		missing = append(missing, "UUID")
	}
	if d.NowUTCISO == nil {
		missing = append(missing, "NowUTCISO")
	}
	if len(missing) > 0 {
		panic("kb: HarvestDeps 装配不全，缺：" + strings.Join(missing, "、") +
			"（缺 SQLiteWrite 案例永远写不进库、缺 UUID/NowUTCISO 案例 id 与时间不可复现 —— 全是假结论）")
	}
	return d
}

// HarvestInjectionPointCount 是写面注入面的个数（检索面 7 + 写面 3）。
//
// 改一个要同步改三处：`HarvestDeps.Require()`、`harvest_test.go` 的两张表、
// 真机验收 `acceptance/48` ①。
func HarvestInjectionPointCount() int { return 10 }

// HarvestInput 是 `harvest_session(...)` 的入参（字段名与参考实现的关键字参数逐一对位）。
//
// `ProjectRoot` / `SessionDir` 只对位、**不参与计算**（参考实现收了这两个参数，
// 函数体里一个都没用）—— 留着是为了"注入点两边同形"，别当它们是判据。
type HarvestInput struct {
	SessionID     string
	ProjectRoot   string
	DeployMethod  string
	Stack         string
	Commands      []*pyjson.Object
	Patches       []*pyjson.Object
	SessionDir    string
	Summary       string
	FailingOutput string
	EnvSnapshot   *pyjson.Object
}

// ── harvest_session ─────────────────────────────────────────────────────────

// HarvestSession 复刻 `kb/harvest.py::harvest_session`：从已成功的会话里提炼案例并**入库**。
//
// 数据库路径由 `config["kb"]["path"]` 推（与检索面同一份口径，见 `RootOf`），
// 写连接经 `HarvestDeps.SQLiteWrite` 打开（生产：闸门 + 可写 DSN + 建父目录），
// 建表语句先跑一遍（参考实现是调用方 `KBStore(db_path)` 干的）。
//
// 返回的是**没打码**的那一份案例（照抄参考实现；落库的那一份在 `upsertCase` 里打码）。
func HarvestSession(deps HarvestDeps, config map[string]any, input HarvestInput) (*FixCase, error) {
	deps = deps.Require()
	dbPath := pytext.PosixPathJoin(RootOf(deps.Deps, config), DBFileName)
	conn, err := deps.SQLiteWrite.Open(dbPath)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	if err := ensureCaseSchema(conn); err != nil {
		return nil, err
	}
	steps, err := HarvestSteps(input.Commands, input.Patches)
	if err != nil {
		return nil, err
	}
	caseRow, err := buildHarvestCase(deps, input, steps)
	if err != nil {
		return nil, err
	}
	if err := upsertCase(conn, caseRow); err != nil {
		return nil, err
	}
	return caseRow, nil
}

// buildHarvestCase 复刻 `harvest_session` 里那次 `FixCase(...)` 构造（签名 / 切片 / 兜底）。
func buildHarvestCase(deps HarvestDeps, input HarvestInput, steps []string) (*FixCase, error) {
	symptomSource := input.Summary
	if input.FailingOutput != "" {
		symptomSource = input.FailingOutput
	}
	sigSource := input.Summary
	if input.FailingOutput != "" {
		sigSource = input.FailingOutput
	}
	sig := errs.ExtractSignature(sigSource)
	if sig == nil {
		return nil, ErrHarvestShape
	}
	rootCause := pytext.TruncateRunes(input.Summary, HarvestRootCauseChars)
	if rootCause == "" {
		rootCause = pytext.TruncateRunes(input.FailingOutput, HarvestRootCauseChars)
	}
	snapshot := input.EnvSnapshot
	if snapshot == nil || snapshot.Len() == 0 {
		snapshot = pyjson.NewObject()
	}
	return &FixCase{
		ID:           HarvestIDPrefix + pytext.TruncateRunes(deps.UUID(), HarvestIDChars),
		SigHash:      sig.SigHash,
		Kind:         sig.Kind,
		Stack:        input.Stack,
		DeployMethod: input.DeployMethod,
		Symptom:      pytext.TruncateRunes(symptomSource, HarvestSymptomChars),
		RootCause:    rootCause,
		Steps:        steps,
		Verification: HarvestVerification,
		SessionID:    input.SessionID,
		EnvSnapshot:  snapshot,
		Status:       HarvestStatus,
		CreatedAt:    deps.NowUTCISO(),
	}, nil
}

// HarvestSteps 复刻 `harvest_session` 里"写级命令 + patch 记录 → 步骤"那两段循环。
//
// 两层**次序**：先全部命令（保持审计读出来的次序），再全部补丁。
func HarvestSteps(commands []*pyjson.Object, patches []*pyjson.Object) ([]string, error) {
	steps := []string{}
	for _, record := range commands {
		if record == nil {
			continue
		}
		argv, _ := record.Get("argv")
		if !truthy(argv) { // `rec.get("argv") or []` → 空/None/"" 一律跳过
			continue
		}
		head, err := argvHead(argv)
		if err != nil {
			return nil, err
		}
		if isNoiseCommand(head) {
			continue
		}
		exitCode, _ := record.Get("exit_code")
		if !equalsZero(exitCode) { // `rec.get("exit_code") == 0`（"0" 不等于 0）
			continue
		}
		tier, _ := record.Get("tier")
		level, err := intOrZero(tier)
		if err != nil {
			return nil, err
		}
		if level < 1 { // `int(rec.get("tier", 0) or 0) >= 1`
			continue
		}
		joined, err := joinArgv(argv)
		if err != nil {
			return nil, err
		}
		steps = append(steps, pytext.TruncateRunes(joined, HarvestStepChars))
	}
	for _, record := range patches {
		if record == nil {
			continue
		}
		pathValue, _ := record.Get("path")
		path := HarvestPatchUnknownPath
		if truthy(pathValue) {
			path = pyStr(pathValue)
		}
		diffValue, _ := record.Get("diff")
		diff := ""
		if truthy(diffValue) {
			text, ok := diffValue.(string)
			if !ok {
				return nil, ErrHarvestShape // `diff.splitlines()` 对非 str 是 AttributeError
			}
			diff = text
		}
		steps = append(steps, patchStep(path, diff))
	}
	return steps, nil
}

// patchStep 复刻补丁记录那一段：把 diff 里的增删行拼成一行摘要（无增删行就只写路径）。
func patchStep(path string, diff string) string {
	deltaLines := []string{}
	for _, line := range pytext.SplitLines(diff) {
		if !strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "-") {
			continue
		}
		if strings.HasPrefix(line, "+++") || strings.HasPrefix(line, "---") {
			continue
		}
		deltaLines = append(deltaLines, pytext.TruncateRunes(line, HarvestDiffLineChars))
	}
	if len(deltaLines) == 0 {
		return HarvestPatchPrefix + path
	}
	if len(deltaLines) > HarvestDiffLines {
		deltaLines = deltaLines[:HarvestDiffLines]
	}
	return HarvestPatchPrefix + path + ": " + strings.Join(deltaLines, HarvestDiffJoin)
}

// upsertCase 复刻 `kb/db.py::upsert_case`：**先打码**再 INSERT OR REPLACE。
//
// 打码用的是 `internal/secrets.MaskPatterns`（`secrets_store.mask_patterns` 的唯一一份实现，
// `secrets` 域已经逐字冻过）—— 这里**不**另抄一套正则。
func upsertCase(conn SQLiteConn, c *FixCase) error {
	masked := maskCase(c)
	steps := make([]any, 0, len(masked.Steps))
	for _, item := range masked.Steps {
		steps = append(steps, item)
	}
	stepsText, err := pyjson.Serialize(steps)
	if err != nil {
		return err
	}
	snapshot := masked.EnvSnapshot
	if snapshot == nil {
		snapshot = pyjson.NewObject()
	}
	snapshotText, err := pyjson.Serialize(snapshot)
	if err != nil {
		return err
	}
	return execStatement(conn, UpsertCaseSQL, masked.ID, masked.SigHash, masked.Kind, masked.Stack,
		masked.DeployMethod, masked.Symptom, masked.RootCause, stepsText, masked.Verification,
		masked.SessionID, snapshotText, masked.Status, masked.Votes, masked.CreatedAt)
}

// maskCase 复刻 `case.model_copy(update={...})` 的那四个打码字段（返回新对象，不动入参）。
func maskCase(c *FixCase) *FixCase {
	out := *c
	out.Symptom = secrets.MaskPatterns(c.Symptom)
	out.RootCause = secrets.MaskPatterns(c.RootCause)
	out.Verification = secrets.MaskPatterns(c.Verification)
	out.Steps = make([]string, 0, len(c.Steps))
	for _, item := range c.Steps {
		out.Steps = append(out.Steps, secrets.MaskPatterns(item))
	}
	snapshot := pyjson.NewObject()
	if c.EnvSnapshot != nil {
		for _, field := range c.EnvSnapshot.Fields() {
			if text, ok := field.Value.(string); ok {
				snapshot.Set(field.Key, secrets.MaskPatterns(text))
				continue
			}
			snapshot.Set(field.Key, field.Value)
		}
	}
	out.EnvSnapshot = snapshot
	return &out
}

// ── harvest_index_case ──────────────────────────────────────────────────────

// HarvestIndexCase 复刻 `kb/search.py::harvest_index_case`（write-through 索引）+
// `KnowledgeBase.index_case` / `index_docs` 的 bm25 那一半。
//
// 三道判据（进金标）：① `[kb].index_on_harvest` 的**假值回落**（缺省 True）；
// ② 案例正文的拼法与 **500/50 分块**（`ChunkText` 的唯一一份实现）；③ 每个分块
// 三条写语句（`DELETE` → `kb_chunks` → `kb_fts`）的 **SQL + 参数 + 次序**。
//
// 启用 API embedding 时向量那一半也会写入；未配置或缺 key 时保持 BM25-only。
func HarvestIndexCase(deps HarvestDeps, config map[string]any, c *FixCase) (int, error) {
	deps = deps.Require()
	if !indexOnHarvest(config) {
		return 0, nil
	}
	if c == nil {
		return 0, ErrHarvestShape
	}
	docs := CaseDocs(c)
	dbPath := pytext.PosixPathJoin(RootOf(deps.Deps, config), DBFileName)
	conn, err := deps.SQLiteWrite.Open(dbPath)
	if err != nil {
		return 0, err
	}
	defer conn.Close()
	if err := ensureFTSSchema(conn); err != nil {
		return 0, err
	}
	for _, doc := range docs {
		if err := addDoc(conn, doc); err != nil {
			return 0, err
		}
	}
	if !truthy(asTable(config["kb"])["vector"]) {
		return len(docs), nil
	}
	vector, err := NewVectorStore(pytext.PosixPathJoin(RootOf(deps.Deps, config), ChromaDirName),
		NewEmbedder(asTable(config["embedding"])))
	if err != nil {
		var missing VectorDepsMissing
		if !errors.As(err, &missing) {
			return 0, err
		}
		return len(docs), nil
	}
	vectorStore, ok := vector.(*SQLiteVectorStore)
	if !ok {
		return 0, ErrVectorReindexNotMigrated
	}
	execer, ok := conn.(SQLiteExecer)
	if !ok {
		return 0, errors.New("kb: 写连接不支持同连接向量写入")
	}
	if _, err := execer.Exec(VectorTableScript); err != nil {
		return 0, err
	}
	if err := UpsertVectors(execer, vectorStore.Embed, vectorStore.Model, docs); err != nil {
		return 0, err
	}
	return len(docs), nil
}

// indexOnHarvest 复刻 `kb_cfg.get("index_on_harvest", True)` 后的那次否定：
// **缺键 = True**、给了假值（False/0/""/None/{}）才短路。
func indexOnHarvest(config map[string]any) bool {
	kbConfig := asTable(config["kb"])
	value, present := kbConfig[IndexOnHarvestKey]
	if !present {
		return true
	}
	return truthy(value)
}

// CaseDocs 复刻 `KnowledgeBase.index_case` 里"正文 → 分块 → KBDoc 表"那一段。
//
// 正文拼法逐字：`f"{symptom}\n根因: {root_cause}\n修复步骤: " + "\n".join(f"{i+1}. {s}")`。
// 分块走 `ChunkText`（500/50 默认值 = 参考实现 `chunk_text(text)` 的默认参数）。
func CaseDocs(c *FixCase) []KBDoc {
	lines := make([]string, 0, len(c.Steps))
	for index, step := range c.Steps {
		lines = append(lines, strconv.Itoa(index+1)+". "+step)
	}
	text := c.Symptom + "\n根因: " + c.RootCause + "\n修复步骤: " + strings.Join(lines, "\n")
	chunks := ChunkText(text, ChunkSizeDefault, ChunkOverlapDefault)
	docs := make([]KBDoc, 0, len(chunks))
	for index, chunk := range chunks {
		docs = append(docs, KBDoc{
			DocID:      IndexDocIDPrefix + c.ID + ":" + strconv.Itoa(index),
			Source:     "self",
			URL:        IndexURLScheme + c.SessionID,
			Title:      IndexTitlePrefix + c.ID + " (" + c.Stack + ")",
			Stack:      c.Stack,
			Text:       chunk,
			ChunkIndex: index,
		})
	}
	return docs
}

// addDoc 复刻 `rag/bm25.py::add` 的三条语句（次序是契约；`commit()` 由 Go 的 autocommit 承担）。
func addDoc(conn SQLiteConn, doc KBDoc) error {
	if err := execStatement(conn, DeleteFTSDocSQL, doc.DocID); err != nil {
		return err
	}
	if err := execStatement(conn, UpsertChunkSQL, doc.DocID, doc.Text); err != nil {
		return err
	}
	return execStatement(conn, InsertFTSSQL, doc.Text, doc.Title, doc.URL, doc.DocID)
}

// ── 建表（真 sqlite 单测 / 真机验收钉；不进金标契约）────────────────────────

// ensureCaseSchema 跑 `KBStore.__init__` 的三条建表语句。
func ensureCaseSchema(conn SQLiteConn) error {
	return execStatement(conn, CaseSchemaScript)
}

// ensureFTSSchema 跑 `BM25Index.__init__`：建 FTS5 虚表 + kb_chunks，然后做一次老表搬迁。
func ensureFTSSchema(conn SQLiteConn) error {
	if err := execStatement(conn, FTSCreateSQL); err != nil {
		return err
	}
	if err := execStatement(conn, ChunksCreateSQL); err != nil {
		return err
	}
	return migrateLegacyFTS(conn)
}

// migrateLegacyFTS 复刻 `_migrate_legacy_fts`：老库（unicode61）读出全部行 → 重建 trigram → 回填。
//
// 参考实现的 `executemany` 在这里折成逐条 `Execute`（同一批语句、同一个次序）；
// "失败时保留旧表不损坏"照抄：探测失败（表不存在）直接返回。
//
// 探测那一次读之后必须**释放连接**：`SQLiteCursor` 没有 `Close`，而连接被结果集占着时，
// 紧接着那条 `DELETE` 会被 `database/sql` 分配到第二条池化连接上，在同一个 `kb.db` 上撞出
// `SQLITE_BUSY`（写面第一次真跑实测踩到）。收尾在**生产游标**里做
// （`systemCursor.FetchOne` 读完一行即收尾，见 `system.go`），所以这里照常 `FetchOne`。
func migrateLegacyFTS(conn SQLiteConn) error {
	cursor, err := conn.Execute(FTSMasterProbeSQL)
	if err != nil {
		return err
	}
	row, hasRow, err := cursor.FetchOne()
	if err != nil {
		return err
	}
	if !hasRow || len(row) == 0 {
		return nil
	}
	if strings.Contains(rowText(row[0]), "trigram") {
		return nil
	}
	rowsCursor, err := conn.Execute(FTSRowsSQL)
	if err != nil {
		return err
	}
	rows, err := rowsCursor.FetchAll()
	if err != nil {
		return err
	}
	if err := execStatement(conn, FTSDropSQL); err != nil {
		return err
	}
	if err := execStatement(conn, FTSCreateSQL); err != nil {
		return err
	}
	for _, item := range rows {
		if len(item) != 4 {
			return ErrRowShape
		}
		if err := execStatement(conn, InsertFTSLegacySQL, item[0], item[1], item[2], item[3]); err != nil {
			return err
		}
	}
	return nil
}

// execStatement 跑一条**写**语句，并把游标读干净。
//
// 为什么必须读干净：`SQLiteConn.Execute` 底下是 `database/sql` —— 结果集不关就会一直占着
// 那条连接（下一个语句可能拿不到连接）。参考实现不读（`conn.execute` 的返回值直接丢掉），
// 所以金标里的假件**不把这次 `fetchall` 记进 `calls`**（驱动形态，不是判据）。
func execStatement(conn SQLiteConn, sql string, args ...any) error {
	cursor, err := conn.Execute(sql, args...)
	if err != nil {
		return err
	}
	if cursor == nil {
		return nil
	}
	_, err = cursor.FetchAll()
	return err
}

// ── 形状工具（Python 语义：`or` / `==0` / `int(...)` / `" ".join`）────────────

// ErrHarvestShape 是"命令/补丁记录的形状不是参考实现能处理的那几种"
// （对位参考实现里会一路冒出去的那些 `TypeError` / `ValueError` / `AttributeError`）。
var ErrHarvestShape = errors.New("kb: 案例沉淀的入参形状与参考实现不符")

// argvHead 复刻 `argv[0]`：字符串取**第一个码点**（Python 迭代 str 是逐字符）、
// 列表取首个元素；其它类型是 `TypeError: not subscriptable`。
func argvHead(argv any) (any, error) {
	switch typed := argv.(type) {
	case string:
		for _, char := range typed {
			return string(char), nil
		}
		return nil, nil
	case []any:
		if len(typed) == 0 {
			return nil, nil
		}
		return typed[0], nil
	}
	return nil, ErrHarvestShape
}

// isNoiseCommand 复刻 `head in _NOISE_CMDS`（非字符串一律不命中）。
func isNoiseCommand(head any) bool {
	text, ok := head.(string)
	if !ok {
		return false
	}
	for _, item := range HarvestNoiseCommands {
		if item == text {
			return true
		}
	}
	return false
}

// joinArgv 复刻 `" ".join(argv)`：
//   - 字符串 → **逐码点**用空格连接（参考实现拿到的是 JSON 文本，见文件头第 2 条）；
//   - 列表 → 每个元素都必须是 `str`（Python 对非 str 抛 TypeError）；
//   - 其它 → 报错。
func joinArgv(argv any) (string, error) {
	switch typed := argv.(type) {
	case string:
		chars := make([]string, 0, len(typed))
		for _, char := range typed {
			chars = append(chars, string(char))
		}
		return strings.Join(chars, " "), nil
	case []any:
		items := make([]string, 0, len(typed))
		for _, item := range typed {
			text, ok := item.(string)
			if !ok {
				return "", ErrHarvestShape
			}
			items = append(items, text)
		}
		return strings.Join(items, " "), nil
	}
	return "", ErrHarvestShape
}

// equalsZero 复刻 Python 的 `value == 0`：**`"0"` 不等于 `0`**、`False` / `0.0` / `-0.0` 等于 0、
// 容器一律不等；`json.Number` 那一档必须有（真解码器给的就是它，§10.4 第 158 条）。
func equalsZero(value any) bool {
	switch typed := value.(type) {
	case nil:
		return false
	case bool:
		return !typed
	case int:
		return typed == 0
	case int64:
		return typed == 0
	case float64:
		return typed == 0
	case json.Number:
		parsed, err := strconv.ParseFloat(typed.String(), 64)
		return err == nil && parsed == 0
	}
	return false
}

// intOrZero 复刻 `int(value or 0)`：假值先回落成 0，其余按 Python 的 `int()` 逐档折算。
//
// 与 `agent.pyIntOr` 同一口径（那边已经冻过同样的坑）：`json.Number` / `bool` 两档都要有。
func intOrZero(value any) (int, error) {
	if !truthy(value) {
		return 0, nil
	}
	switch typed := value.(type) {
	case bool:
		if typed {
			return 1, nil
		}
		return 0, nil
	case int:
		return typed, nil
	case int64:
		return int(typed), nil
	case float64:
		return int(typed), nil
	case json.Number:
		text := typed.String()
		if strings.ContainsAny(text, ".eE") {
			parsed, err := typed.Float64()
			if err != nil {
				return 0, ErrHarvestShape
			}
			return int(parsed), nil
		}
		parsed, err := typed.Int64()
		if err != nil {
			return 0, ErrHarvestShape
		}
		return int(parsed), nil
	case string:
		return parseIntLiteral(typed)
	}
	return 0, ErrHarvestShape
}

// parseIntLiteral 复刻 `int("…")`：允许两侧空白、正负号、数字间的下划线；其余响亮报错。
func parseIntLiteral(text string) (int, error) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return 0, ErrHarvestShape
	}
	negative := false
	switch trimmed[0] {
	case '+':
		trimmed = trimmed[1:]
	case '-':
		negative = true
		trimmed = trimmed[1:]
	}
	if trimmed == "" {
		return 0, ErrHarvestShape
	}
	digits := strings.Builder{}
	previousDigit := false
	for index, char := range trimmed {
		if char == '_' {
			// Python：下划线只能夹在数字之间（首位/末位/连续都非法）。
			if !previousDigit || index == len(trimmed)-1 {
				return 0, ErrHarvestShape
			}
			previousDigit = false
			continue
		}
		if char < '0' || char > '9' {
			return 0, ErrHarvestShape
		}
		digits.WriteRune(char)
		previousDigit = true
	}
	if digits.Len() == 0 {
		return 0, ErrHarvestShape
	}
	value, err := strconv.Atoi(digits.String())
	if err != nil {
		return 0, ErrHarvestShape
	}
	if negative {
		value = -value
	}
	return value, nil
}

// ── 对象 → FixCase（agent 的两个注入点之间传的是保序对象）────────────────────

// CaseFromObject 是 `FixCase.Object()` 的逆（键名取自 `CaseColumns`）。
//
// 为什么需要它：`agent.Deps.HarvestCase` 交回的是**保序对象**（它同时进 `case_harvested`
// 事件），而 `HarvestIndexCase` 要的是 `*FixCase`。两侧字段名同一份（`CaseColumns`），
// 缺列照 `RowToCase` 的口径**响亮报错**（不给半份案例）。
//
// 两处形状差异按**对象**那一侧走（与数据库行不同）：`steps` 是 `["…"]` 而不是 JSON 文本、
// `env_snapshot` 已经是一个保序对象。
func CaseFromObject(object *pyjson.Object) (*FixCase, error) {
	if object == nil {
		return nil, ErrRowShape
	}
	out := &FixCase{}
	for _, key := range CaseColumns {
		value, present := object.Get(key)
		if !present {
			return nil, ErrRowShape
		}
		if err := assignCaseObjectField(out, key, value); err != nil {
			return nil, err
		}
	}
	if out.Kind == "" {
		out.Kind = "text"
	}
	if out.Status == "" {
		out.Status = "candidate"
	}
	return out, nil
}

// assignCaseObjectField 把对象里的一个键塞进 `FixCase`（`steps` / `env_snapshot` 是**对象形状**，
// 不是 `_row_to_case` 那种 JSON 文本列）。
func assignCaseObjectField(out *FixCase, key string, value any) error {
	switch key {
	case "steps":
		items, ok := value.([]any)
		if !ok {
			return ErrRowShape
		}
		steps := make([]string, 0, len(items))
		for _, item := range items {
			text, ok := item.(string)
			if !ok {
				return ErrRowShape
			}
			steps = append(steps, text)
		}
		out.Steps = steps
		return nil
	case "env_snapshot":
		snapshot, ok := value.(*pyjson.Object)
		if !ok {
			return ErrRowShape
		}
		out.EnvSnapshot = snapshot
		return nil
	}
	return assignCaseField(out, key, value)
}
