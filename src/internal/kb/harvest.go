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
	HarvestStatus       = "candidate"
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

var HarvestNoiseCommands = []string{
	"ls", "cat", "head", "tail", "wc", "grep", "which", "pwd", "ps",
	"ss", "free", "uptime", "env", "whoami", "curl", "wget", "echo",
}

const (
	// UpsertCaseSQL `kb/db.py::upsert_case` 的 INSERT（14 列）。
	UpsertCaseSQL = "INSERT OR REPLACE INTO cases (id, sig_hash, kind, stack, deploy_method, symptom," +
		" root_cause, steps, verification, session_id, env_snapshot, status, votes, created_at)" +
		" VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)"
	DeleteFTSDocSQL = "DELETE FROM kb_fts WHERE doc_id=?"
	UpsertChunkSQL  = "INSERT OR REPLACE INTO kb_chunks (doc_id, text) VALUES (?,?)"
	InsertFTSSQL    = "INSERT INTO kb_fts (text, title, url, doc_id) VALUES (?,?,?,?)"
)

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
	FTSMasterProbeSQL  = "SELECT sql FROM sqlite_master WHERE type='table' AND name='kb_fts'"
	FTSDropSQL         = "DROP TABLE kb_fts"
	FTSRowsSQL         = "SELECT doc_id, text, title, url FROM kb_fts"
	InsertFTSLegacySQL = "INSERT INTO kb_fts (doc_id, text, title, url) VALUES (?,?,?,?)"
)

// ── 写面注入点 ──────────────────────────────────────────────────────────────

type HarvestDeps struct {
	Deps
	SQLiteWrite SQLiteDB
	// UUID `uuid.uuid4().hex`（32 hex；案例 id 取前 10 位）。
	UUID      func() string
	NowUTCISO func() string
}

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

func HarvestInjectionPointCount() int { return 10 }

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

func HarvestSteps(commands []*pyjson.Object, patches []*pyjson.Object) ([]string, error) {
	steps := []string{}
	for _, record := range commands {
		if record == nil {
			continue
		}
		argv, _ := record.Get("argv")
		if !truthy(argv) {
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

func indexOnHarvest(config map[string]any) bool {
	kbConfig := asTable(config["kb"])
	value, present := kbConfig[IndexOnHarvestKey]
	if !present {
		return true
	}
	return truthy(value)
}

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

func addDoc(conn SQLiteConn, doc KBDoc) error {
	if err := execStatement(conn, DeleteFTSDocSQL, doc.DocID); err != nil {
		return err
	}
	if err := execStatement(conn, UpsertChunkSQL, doc.DocID, doc.Text); err != nil {
		return err
	}
	return execStatement(conn, InsertFTSSQL, doc.Text, doc.Title, doc.URL, doc.DocID)
}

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

var ErrHarvestShape = errors.New("kb: 案例沉淀的入参形状与参考实现不符")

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
