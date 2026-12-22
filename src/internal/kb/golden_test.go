package kb_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"deployfix/src/internal/golden"
	"deployfix/src/internal/kb"
	"deployfix/src/internal/pyjson"
)

// `kb/*` + `rag/*` 的**本地面**金标重放（P2 第二十四块）。
//
// 冻的是 KB 检索面的四类判据：
//
//  1. **签名 fast-path**：报错文本 → `errs.ExtractSignature` → **先查自建案例**；
//  2. **BM25 打分/排序口径**：`_escape` 的查询串、**读的那条 SQL + 参数**、
//     `round(bm25(), 4)`、`text[:400]`；
//  3. **只读 SQLite 的查询面**：五条 SQL 的文本与参数、行 → `FixCase` 的还原；
//  4. **降级与融合**：RRF（K=60 / 0.6 / 0.4 / 稳定排序）、500/50 分块、
//     **缺向量依赖 → 降级 BM25 并记 `vector_error`（不许崩）**、
//     GitHub Search API 的 URL/请求头/12s 超时与结果裁剪。
//
// **注入面**（与 regen 侧一一对应）：假 sqlite3（DSN 进 `opens`，SQL+参数+fetch/fetchall
// 进 `calls`；写面**不进契约**）/ 假 vector 后端（只回答装没装，绝不 import）/
// 假出网原语（URL+请求头+超时逐字进 `calls`）/ 假 environ / 假 expanduser。
// `GateEnv` 一律"全开" —— 金标重放走的是**注入的假件**，生产闸门由 `assembly_test.go`
// 的哨兵单测单独钉。
func TestGoldenKB(t *testing.T) {
	cases, expected, err := golden.Load("kb")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
	cases = liveHomeReplace(cases)
	allowed, err := golden.LoadAllowed("kb")
	if err != nil {
		t.Fatalf("装载允许差异清单失败：%v", err)
	}
	bucket := golden.Obj(golden.Value(expected, "cases"))
	if bucket == nil {
		t.Fatal("金标里没有 cases")
	}
	seen := 0
	for _, raw := range golden.Arr(cases, "cases") {
		c := golden.Obj(raw)
		id := golden.Str(c, "id")
		want := golden.Obj(golden.Value(bucket, id))
		if want == nil {
			t.Fatalf("用例 %s 在金标里没有期望值", id)
		}
		seen++
		got := runKBCase(t, c)
		if reason, overridden := allowed[id]; overridden {
			if reason.GoResult == "error" && got != nil {
				t.Errorf("%s 已批准差异（%s），但 Go 没有报错", id, reason.Reason)
			}
			continue
		}
		gotCanon, wantCanon := pyjson.CanonicalString(got), pyjson.CanonicalString(want)
		if gotCanon != wantCanon {
			t.Errorf("%s 不一致\n  参考: %s\n  Go  : %s", id, shortenKB(wantCanon, 1600),
				shortenKB(gotCanon, 1600))
		}
	}
	if seen != 88 {
		t.Errorf("金标里共有 88 条用例，实际遍历到 %d 条", seen)
	}
}

func shortenKB(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "…（共 " + strconv.Itoa(len(runes)) + " 字）"
}

// ── `<LIVE_HOME>` / `<REAL_HOME>` 的 Go 侧对位 ──────────────────────────────
//
// regen 侧：两个占位符都展开成**真 home**，掩码之后双双变成 `<HOME>`。
// Go 侧把两个占位符都换成 `<HOME>`（**键与值都要换** —— `db` 字段就是路径），
// 于是两侧比的是**掩码之后**的文本（docs §10.4 第 124 条）。
func liveHomeReplace(cases *pyjson.Object) *pyjson.Object {
	return replaceKBObject(cases, 0)
}

func replaceKBPlaceholders(text string) string {
	return strings.NewReplacer("<LIVE_HOME>", "<HOME>", "<REAL_HOME>", "<HOME>").Replace(text)
}

func replaceKBObject(value any, depth int) *pyjson.Object {
	if depth > 12 {
		return nil
	}
	obj, ok := value.(*pyjson.Object)
	if !ok {
		return nil
	}
	out := pyjson.NewObject()
	for _, field := range obj.Fields() {
		out.Set(replaceKBPlaceholders(field.Key), replaceKBAny(field.Value, depth+1))
	}
	return out
}

func replaceKBAny(value any, depth int) any {
	switch typed := value.(type) {
	case string:
		return replaceKBPlaceholders(typed)
	case *pyjson.Object:
		return replaceKBObject(typed, depth+1)
	case []any:
		out := make([]any, 0, len(typed))
		for _, item := range typed {
			out = append(out, replaceKBAny(item, depth+1))
		}
		return out
	}
	return value
}

// ── 假件（与 regen 的假件一一对应）──────────────────────────────────────────

type kbFake struct {
	caseRows      [][]any
	ftsRows       [][]any
	raiseName     string
	connectRaise  bool
	vectorBackend string
	denseRows     []*pyjson.Object
	issues        *pyjson.Object
	bodyText      string
	urlopenRaise  bool
	env           map[string]string

	calls []*pyjson.Object
	opens []any
}

func (f *kbFake) record(fields ...pyjson.Field) {
	f.calls = append(f.calls, pyjson.NewObjectFrom(fields...))
}

// ── SQLite 原语 ────────────────────────────────────────────────────────────

func (f *kbFake) Open(dsn string) (kb.SQLiteConn, error) {
	f.opens = append(f.opens, pyjson.NewObjectFrom(
		pyjson.F("sqlite", "connect"), pyjson.F("dsn", dsn)))
	if f.connectRaise {
		return nil, errors.New("connect boom")
	}
	return &kbFakeConn{owner: f}, nil
}

type kbFakeConn struct{ owner *kbFake }

var kbDDLPrefixes = []string{"create", "drop", "insert", "update", "delete", "pragma", "begin", "commit"}

func (c *kbFakeConn) Execute(sql string, args ...any) (kb.SQLiteCursor, error) {
	owner := c.owner
	lowered := strings.ToLower(strings.TrimLeft(sql, " \t\n\r"))
	// `_migrate_legacy_fts` 的探测与建表**都是写面**（Go 侧只读，一条都不执行）→ 不进契约。
	if strings.Contains(lowered, "sqlite_master") {
		return &kbFakeCursor{owner: owner, record: false}, nil
	}
	for _, prefix := range kbDDLPrefixes {
		if strings.HasPrefix(lowered, prefix) {
			return &kbFakeCursor{owner: owner, record: false}, nil
		}
	}
	params := make([]any, 0, len(args))
	params = append(params, args...)
	owner.record(pyjson.F("sqlite", "execute"), pyjson.F("sql", sql), pyjson.F("params", params))
	if owner.raiseName != "" {
		return nil, errors.New(owner.raiseName)
	}
	rows := owner.caseRows
	if strings.Contains(lowered, "kb_fts") {
		rows = owner.ftsRows
	}
	return &kbFakeCursor{owner: owner, rows: rows, record: true}, nil
}

func (c *kbFakeConn) Close() {} // **刻意不进 calls**（参考实现从不 close，见 regen 文件头）

type kbFakeCursor struct {
	owner  *kbFake
	rows   [][]any
	record bool
	read   bool
}

func (c *kbFakeCursor) FetchOne() (kb.Row, bool, error) {
	if !c.record {
		return nil, false, nil
	}
	c.owner.record(pyjson.F("sqlite", "fetchone"))
	if c.read || len(c.rows) == 0 {
		return nil, false, nil
	}
	c.read = true
	return kb.Row(c.rows[0]), true, nil
}

func (c *kbFakeCursor) FetchAll() ([]kb.Row, error) {
	if !c.record {
		return []kb.Row{}, nil
	}
	c.owner.record(pyjson.F("sqlite", "fetchall"))
	out := []kb.Row{}
	if c.read {
		return out, nil
	}
	c.read = true
	for _, row := range c.rows {
		out = append(out, kb.Row(row))
	}
	return out, nil
}

// ── 向量后端 / 出网 / environ / expanduser ─────────────────────────────────

type kbFakeVector struct{ owner *kbFake }

func (v *kbFakeVector) Search(query string, topK int) ([]*pyjson.Object, error) {
	v.owner.record(pyjson.F("vector_search", []any{query, topK}))
	return v.owner.denseRows, nil
}

func (f *kbFake) newVectorStore(root string, embedder *kb.Embedder) (kb.VectorStore, error) {
	f.record(pyjson.F("vector_store", []any{root, embedder.ModelName}))
	switch f.vectorBackend {
	case "missing":
		return nil, kb.VectorDepsMissing{Missing: "chromadb"}
	case "mismatch":
		return nil, errors.New("向量库由 embedding 模型 old-model 构建，当前配置为 " +
			embedder.ModelName + "——请运行 deployfix kb reindex 重建索引后再检索")
	}
	return &kbFakeVector{owner: f}, nil
}

func (f *kbFake) http(req kb.HTTPGet) ([]byte, error) {
	headers := []any{}
	for _, header := range req.Headers {
		headers = append(headers, []any{header[0], header[1]})
	}
	f.record(pyjson.F("urlopen", []any{req.URL, headers, req.TimeoutSeconds}))
	if f.urlopenRaise {
		return nil, errors.New("urlopen boom")
	}
	if f.bodyText != "" {
		return []byte(f.bodyText), nil
	}
	body := f.issues
	if body == nil {
		body = pyjson.NewObject()
	}
	text, err := pyjson.SerializeCompact(body)
	if err != nil {
		return nil, err
	}
	return []byte(text), nil
}

func (f *kbFake) envLookup(name string) string { return f.env[name] }

// expandUser：recgen 侧 `~` 展开成**真 home** 再掩码；Go 侧展开成金标里的那个 `<HOME>`。
func (f *kbFake) expandUser(path string) string {
	if strings.HasPrefix(path, "~") {
		return "<HOME>" + path[1:]
	}
	return path
}

// deps 组装注入面（`GateEnv` 全开 —— 金标重放走假件，闸门由装配守卫单独钉）。
func (f *kbFake) deps() kb.Deps {
	return kb.Deps{
		FS:             f,
		SQLite:         f,
		ExpandUser:     f.expandUser,
		HTTP:           f.http,
		Env:            f.envLookup,
		GateEnv:        func(string) string { return "1" },
		NewVectorStore: f.newVectorStore,
	}
}

func (f *kbFake) IsFile(string) bool { return false }
func (f *kbFake) IsDir(string) bool  { return false }

func newKBFake(c *pyjson.Object) *kbFake {
	f := &kbFake{
		caseRows:     kbRowsOf(golden.Value(c, "rows")),
		ftsRows:      kbRowsOf(golden.Value(c, "bm25_rows")),
		raiseName:    golden.Str(c, "sqlite_raise"),
		env:          map[string]string{},
		denseRows:    kbObjectsOf(golden.Value(c, "dense_rows")),
		bodyText:     golden.Str(c, "body_text"),
		urlopenRaise: golden.Has(c, "urlopen_raise") && golden.Str(c, "urlopen_raise") != "",
	}
	if !golden.Has(c, "bm25_rows") {
		f.ftsRows = f.caseRows
	}
	if golden.Has(c, "connect_raise") {
		f.connectRaise = true
	}
	if golden.Has(c, "vector_backend") {
		f.vectorBackend = golden.Str(c, "vector_backend")
	}
	if payload := golden.Obj(golden.Value(c, "issues")); payload != nil {
		f.issues = payload
	}
	if table := golden.Obj(golden.Value(c, "environ")); table != nil {
		for _, field := range table.Fields() {
			f.env[field.Key] = kbAsString(field.Value)
		}
	}
	return f
}

// kbRowsOf 把 `[[…], …]` 折成 `[][]any`。
func kbRowsOf(value any) [][]any {
	rows, ok := value.([]any)
	if !ok {
		return [][]any{}
	}
	out := make([][]any, 0, len(rows))
	for _, raw := range rows {
		items, ok := raw.([]any)
		if !ok {
			continue
		}
		out = append(out, append([]any{}, items...))
	}
	return out
}

// kbObjectsOf 把 `[{…}, …]` 折成保序对象表（稀疏输入宽容处理）。
func kbObjectsOf(value any) []*pyjson.Object {
	rows, ok := value.([]any)
	if !ok {
		return nil
	}
	out := make([]*pyjson.Object, 0, len(rows))
	for _, raw := range rows {
		row := asKBObject(raw)
		if row == nil {
			continue
		}
		out = append(out, row)
	}
	return out
}

func asKBObject(value any) *pyjson.Object {
	if value == nil {
		return nil
	}
	if object, ok := value.(*pyjson.Object); ok {
		return object
	}
	text, err := pyjson.SerializeCompact(value)
	if err != nil {
		return nil
	}
	parsed, err := pyjson.Decode([]byte(text))
	if err != nil {
		return nil
	}
	object, _ := parsed.(*pyjson.Object)
	return object
}

func kbAsString(value any) string {
	if text, ok := value.(string); ok {
		return text
	}
	return ""
}

func kbFloatOr(c *pyjson.Object, key string, fallback float64) float64 {
	value := golden.Value(c, key)
	switch typed := value.(type) {
	case json.Number:
		if parsed, err := typed.Float64(); err == nil {
			return parsed
		}
	case float64:
		return typed
	}
	return fallback
}

func kbIntOr(c *pyjson.Object, key string, fallback int) int {
	value := golden.Value(c, key)
	switch typed := value.(type) {
	case json.Number:
		if parsed, err := typed.Int64(); err == nil {
			return int(parsed)
		}
	case float64:
		return int(typed)
	}
	return fallback
}

// ── 逐条用例 ────────────────────────────────────────────────────────────────

func runKBCase(t *testing.T, c *pyjson.Object) any {
	t.Helper()
	fake := newKBFake(c)
	deps := fake.deps()
	switch fn := golden.Str(c, "fn"); fn {
	case "chunk_text":
		size := kbIntOr(c, "size", kb.ChunkSizeDefault)
		overlap := kbIntOr(c, "overlap", kb.ChunkOverlapDefault)
		chunks := kb.ChunkText(golden.Str(c, "text"), size, overlap)
		items := []any{}
		for _, chunk := range chunks {
			items = append(items, chunk)
		}
		return kbCase(fake, pyjson.NewObjectFrom(pyjson.F("chunks", items)))

	case "merge_scores":
		hits := kb.MergeScores(kbObjectsOf(golden.Value(c, "dense")),
			kbObjectsOf(golden.Value(c, "bm25")),
			kbFloatOr(c, "weight_dense", kb.WeightDense),
			kbFloatOr(c, "weight_bm25", kb.WeightBM25),
			kbIntOr(c, "top_k", 5))
		return kbCase(fake, pyjson.NewObjectFrom(pyjson.F("hits", kbObjectList(hits))))

	case "doc_id_for":
		return kbCase(fake, pyjson.NewObjectFrom(pyjson.F("doc_id",
			kb.DocIDFor(golden.Str(c, "source"), golden.Str(c, "url"), kbIntOr(c, "chunk_index", 0)))))

	case "bm25_escape":
		return kbCase(fake, pyjson.NewObjectFrom(
			pyjson.F("escaped", kb.EscapeQuery(golden.Str(c, "query")))))

	case "bm25_search":
		index, err := kb.NewBM25Index(deps, golden.Str(c, "db"))
		if err != nil {
			return kbCase(fake, nil)
		}
		hits, err := index.Search(golden.Str(c, "query"), kbIntOr(c, "top_k", 10))
		index.Close()
		if err != nil {
			return kbCase(fake, nil)
		}
		return kbCase(fake, pyjson.NewObjectFrom(pyjson.F("hits", kbObjectList(hits))))

	case "store_case_by_signature":
		store, err := kb.NewKBStore(deps, golden.Str(c, "db"))
		if err != nil {
			return kbCase(fake, nil)
		}
		row, err := store.GetCaseBySignature(golden.Str(c, "sig_hash"))
		store.Close()
		if err != nil {
			return kbCase(fake, nil)
		}
		return kbCase(fake, pyjson.NewObjectFrom(pyjson.F("case", kbCaseValue(row))))

	case "store_get_case":
		store, err := kb.NewKBStore(deps, golden.Str(c, "db"))
		if err != nil {
			return kbCase(fake, nil)
		}
		row, err := store.GetCase(golden.Str(c, "case_id"))
		store.Close()
		if err != nil {
			return kbCase(fake, nil)
		}
		return kbCase(fake, pyjson.NewObjectFrom(pyjson.F("case", kbCaseValue(row))))

	case "store_list_cases":
		store, err := kb.NewKBStore(deps, golden.Str(c, "db"))
		if err != nil {
			return kbCase(fake, nil)
		}
		var status *string
		if golden.Has(c, "status") && golden.Value(c, "status") != nil {
			value := golden.Str(c, "status")
			status = &value
		}
		rows, err := store.ListCases(kbIntOr(c, "limit", 20), status)
		store.Close()
		if err != nil {
			return kbCase(fake, nil)
		}
		items := []any{}
		for _, row := range rows {
			items = append(items, kbCaseValue(row))
		}
		return kbCase(fake, pyjson.NewObjectFrom(pyjson.F("cases", items)))

	case "store_signature_hits":
		store, err := kb.NewKBStore(deps, golden.Str(c, "db"))
		if err != nil {
			return kbCase(fake, nil)
		}
		hits, err := store.SignatureHits(golden.Str(c, "sig_hash"))
		store.Close()
		if err != nil {
			return kbCase(fake, nil)
		}
		return kbCase(fake, pyjson.NewObjectFrom(pyjson.F("hits", hits)))

	case "parse_github_repo":
		repo := kb.ParseGitHubRepo(golden.Str(c, "git_url"))
		var value any
		if repo != nil {
			value = *repo
		}
		return kbCase(fake, pyjson.NewObjectFrom(pyjson.F("repo", value)))

	case "issue_search":
		var token *string
		if golden.Has(c, "token") && golden.Str(c, "token") != "" {
			value := golden.Str(c, "token")
			token = &value
		}
		issues, err := kb.SearchProjectIssues(deps, golden.Str(c, "repo"),
			golden.Str(c, "raw_error"), kbIntOr(c, "top_k", 3), token)
		if err != nil {
			return kbCase(fake, nil)
		}
		items := []any{}
		for _, issue := range issues {
			items = append(items, issue.Object())
		}
		return kbCase(fake, pyjson.NewObjectFrom(pyjson.F("issues", items)))

	case "vector_init":
		engine, err := kb.NewKnowledgeBase(deps, kbConfigOf(c))
		if err != nil {
			return kbCase(fake, nil)
		}
		modelName := any(nil)
		if engine.Embedder != nil {
			modelName = engine.Embedder.ModelName
		}
		out := pyjson.NewObjectFrom(
			pyjson.F("mode", engine.Mode()),
			pyjson.F("vector_error", engine.VectorError),
			pyjson.F("vector_enabled", engine.VectorEnabled),
			pyjson.F("embedder_model", modelName),
			pyjson.F("root", engine.Root),
		)
		engine.Close()
		return kbCase(fake, out)

	case "kb_search":
		engine, err := kb.NewKnowledgeBase(deps, kbConfigOf(c))
		if err != nil {
			return kbCase(fake, nil)
		}
		result, err := engine.Search(golden.Str(c, "raw_error"), kbIntOr(c, "top_k", 5))
		if err != nil {
			engine.Close()
			return kbCase(fake, nil)
		}
		hits := []any{}
		for _, hit := range result.Hits {
			hits = append(hits, hit)
		}
		out := pyjson.NewObjectFrom(
			pyjson.F("signature", result.Signature.Object()),
			pyjson.F("case", kbCaseValue(result.Case)),
			pyjson.F("hits", hits),
			pyjson.F("mode", result.Mode),
			pyjson.F("vector_error", engine.VectorError),
		)
		engine.Close()
		return kbCase(fake, out)

	case "constants":
		return kbCase(fake, kbConstants())

	default:
		t.Fatalf("未知 fn：%s", fn)
		return nil
	}
}

// kbCaseValue 把 `*kb.FixCase` 折成保序对象（nil → null）。
func kbCaseValue(row *kb.FixCase) any {
	if row == nil {
		return nil
	}
	return row.Object()
}

func kbObjectList(items []*pyjson.Object) []any {
	out := make([]any, 0, len(items))
	for _, item := range items {
		out = append(out, item)
	}
	return out
}

// kbConfigOf 把用例里的 `config` 折成 `map[string]any`（Go 侧接的是 CLI 那种口径）。
func kbConfigOf(c *pyjson.Object) map[string]any {
	out := map[string]any{}
	table := golden.Obj(golden.Value(c, "config"))
	if table == nil {
		return out
	}
	for _, field := range table.Fields() {
		if nested := asKBObject(field.Value); nested != nil {
			out[field.Key] = nested
			continue
		}
		out[field.Key] = field.Value
	}
	return out
}

// kbCase 把结果与 `calls` / `opens` 折成一条金标行（`result == nil` 表示"这一条必须报错"）。
func kbCase(fake *kbFake, result *pyjson.Object) *pyjson.Object {
	callsAny := make([]any, 0, len(fake.calls))
	for _, item := range fake.calls {
		callsAny = append(callsAny, item)
	}
	if result == nil {
		result = pyjson.NewObjectFrom(pyjson.F("error", "<EXC>"))
	}
	return pyjson.NewObjectFrom(
		pyjson.F("result", result),
		pyjson.F("opens", fake.opens),
		pyjson.F("calls", callsAny),
	)
}

// kbConstants 走**生产的那一份**常量/常量表（§10.4 第 133 条：测试要重放生产那一份）。
func kbConstants() *pyjson.Object {
	columns := []any{}
	for _, column := range kb.CaseColumns {
		columns = append(columns, column)
	}
	return pyjson.NewObjectFrom(
		pyjson.F("DEFAULT_CHUNK_SIZE", kb.ChunkSizeDefault),
		pyjson.F("DEFAULT_OVERLAP", kb.ChunkOverlapDefault),
		pyjson.F("RRF_K", kb.RRFK),
		pyjson.F("weight_dense", kb.WeightDense),
		pyjson.F("weight_bm25", kb.WeightBM25),
		pyjson.F("kb_path_default", kb.PathDefault),
		pyjson.F("db_file_name", kb.DBFileName),
		pyjson.F("chroma_dir_name", kb.ChromaDirName),
		pyjson.F("collection_name", kb.CollectionName),
		pyjson.F("hnsw_space", kb.HNSWSpace),
		pyjson.F("default_embedding_model", kb.EmbeddingModelDefault),
		pyjson.F("bm25_min_word_len", kb.BM25MinWordLen),
		pyjson.F("bm25_max_words", kb.BM25MaxWords),
		pyjson.F("bm25_no_match_query", kb.BM25NoMatchQuery),
		pyjson.F("bm25_text_chars", kb.BM25TextChars),
		pyjson.F("bm25_score_digits", kb.BM25ScoreDigits),
		pyjson.F("hybrid_score_digits", kb.HybridScoreDigits),
		pyjson.F("search_top_k_default", kb.SearchTopKDefault),
		pyjson.F("search_top_k_multiplier", kb.SearchTopKMultiplier),
		pyjson.F("search_words_limit", kb.SearchWordsLimit),
		pyjson.F("signature_normalized_chars", kb.SignatureNormalizedChars),
		pyjson.F("raw_error_fallback_chars", kb.RawErrorFallbackChars),
		pyjson.F("issue_words_limit", kb.IssueWordsLimit),
		pyjson.F("issue_word_min", kb.IssueWordMin),
		pyjson.F("issue_word_max", kb.IssueWordMax),
		pyjson.F("issue_url_prefix", kb.IssueURLPrefix),
		pyjson.F("issue_per_page_multiplier", kb.SearchTopKMultiplier),
		pyjson.F("issue_sort", "updated"),
		pyjson.F("issue_timeout_s", kb.IssueTimeoutSeconds),
		pyjson.F("issue_title_chars", kb.IssueTitleChars),
		pyjson.F("issue_body_chars", kb.IssueBodyChars),
		pyjson.F("issue_accept", kb.IssueAccept),
		pyjson.F("issue_user_agent", kb.IssueUserAgent),
		pyjson.F("issue_auth_scheme", "Bearer "),
		pyjson.F("token_env", kb.TokenEnv),
		pyjson.F("case_columns", columns),
		pyjson.F("count_sql", kb.CountCasesSQL),
	)
}

// TestKBCasesCountMatchesCasesJSON 用例条数与 `cases.json` 对账（防"金标少了整组"）。
func TestKBCasesCountMatchesCasesJSON(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(golden.Dir("kb"), "cases.json"))
	if err != nil {
		t.Fatalf("读 cases.json 失败：%v", err)
	}
	parsed, err := pyjson.Decode(raw)
	if err != nil {
		t.Fatalf("解析 cases.json 失败：%v", err)
	}
	document, _ := parsed.(*pyjson.Object)
	if document == nil {
		t.Fatal("cases.json 不是对象")
	}
	if count := len(golden.Arr(document, "cases")); count != 88 {
		t.Errorf("cases.json 里有 %d 条用例，测试期望 88 条", count)
	}
}
