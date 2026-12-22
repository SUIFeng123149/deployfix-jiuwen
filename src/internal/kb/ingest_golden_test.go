package kb_test

import (
	"errors"
	"regexp"
	"strings"
	"testing"

	"deployfix/src/internal/golden"
	"deployfix/src/internal/kb"
	"deployfix/src/internal/pyjson"
)

// 金标域 `kbingest` 的 Go 侧重放（P2 第二十五块）：**KB 写面 + 真出网摄取**。
//
// 冻的是（详见 `testdata/golden/kbingest/regen.py` 文件头的判据表）：
//  1. 写面四条语句（`set_case_status` / `add_vote` / `upsert_case` / `drop_docs` / `index_docs`）的
//     **SQL + 参数 + 次序**，`rowcount > 0` 那一档，`drop_docs` 的**动态占位符**；
//  2. `kb/ingest.py` 的请求形状（URL 逐字 / 两个请求头 / `per_page` / **每条子句后 sleep 一次** /
//     非 200 记账后继续 / 仓库内 `html_url` 去重）、质量闸门（**码点**长度）、摄取入库链
//     （状态库 `SELECT` → 逐条 `INSERT OR IGNORE`、500/50 分块、`KBDoc` 的 8 个字段）；
//  3. `reindex` 的**降级那一支**（`vector is None` → 0 + 逐字文案）。
//
// **假件与 regen 侧一一对应**：假**可写**连接（`connect` 的 DSN 进 `opens`、DML 的 SQL+参数进
// `calls`；建表 / `SELECT changes()` / `commit` **不进**契约 —— 那是驱动形态）、假 HTTP
// （URL / 请求头 / 超时进 `calls`）、假 sleep、假 fetcher。`GateEnv` 一律"全开"——
// 金标重放走的是注入的假件，生产两道闸门由 `ingest_assembly_test.go` 的哨兵单测单独钉。
//
// 一处**逐用例登记**的有意差异：传输层失败的类名（参考实现记 httpx 的 `ConnectError`，
// Go 侧统一记 `NetworkError`）—— 见 `allowed_differences.json`。
func TestGoldenKBIngest(t *testing.T) {
	const wantCases = 31 // 与 cases.json 对账（少一条 = 用例被静默丢掉）

	cases, expected, err := golden.Load("kbingest")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
	cases = liveHomeReplace(cases) // `<LIVE_HOME>` / `<REAL_HOME>` → `<HOME>`（与 regen 的掩码口径一致）
	allowed, err := golden.LoadAllowed("kbingest")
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
		got := runKBIngestCase(t, c)
		if diff, approved := allowed[id]; approved {
			if diff.Reason == "" {
				t.Errorf("%s 的允许差异没写理由（不许静默放过）", id)
			}
			if !kiDiffersOnlyInFailureKind(got, want, diff.GoResult) {
				t.Errorf("%s 的差异**超出了**已批准的那一处（只允许 `failed` 里那个类名不同）\n"+
					"  参考: %s\n  Go  : %s", id,
					shortenKB(pyjson.CanonicalString(want), 1600),
					shortenKB(pyjson.CanonicalString(got), 1600))
			}
			t.Logf("%s 已批准差异（go_result=%s）：%s", id, diff.GoResult, diff.Reason)
			continue
		}
		gotCanon, wantCanon := pyjson.CanonicalString(got), pyjson.CanonicalString(want)
		if gotCanon != wantCanon {
			t.Errorf("%s 不一致\n  参考: %s\n  Go  : %s", id,
				shortenKB(wantCanon, 1600), shortenKB(gotCanon, 1600))
		}
	}
	if seen != wantCases {
		t.Errorf("金标里共有 %d 条用例，实际遍历到 %d 条", wantCases, seen)
	}
}

// ── 假件（与 `testdata/golden/kbingest/regen.py` 的 `_WriteConn` / `_FakeClient` 一一对应）──

// kiDiffersOnlyInFailureKind 是**允许差异**的判据：批准的那一处必须是
// "`failed` 里 `(类名)` 那一段" —— 把参考侧那个类名换成 Go 的 `NetworkFailureKind`
// 之后，两侧必须**逐字节相等**（`calls` / `opens` / `items` / 条数一个都不许跟着漂）。
//
// 为什么不能直接 `continue` 跳过比对：那会让这条用例变成**没有判据**的摆设
// （docs §10.4 第 213 条：守卫自身也有强度上限）。
func kiDiffersOnlyInFailureKind(got *pyjson.Object, want *pyjson.Object, goResult string) bool {
	if goResult != "ok" {
		return false
	}
	wantResult := golden.Obj(golden.Value(want, "result"))
	gotResult := golden.Obj(golden.Value(got, "result"))
	if wantResult == nil || gotResult == nil {
		return false
	}
	if _, failed := gotResult.Get("error"); failed {
		return false
	}
	wantFailed := kiStrList(wantResult, "failed")
	if len(wantFailed) != 1 {
		return false
	}
	label := wantFailed[0]
	open := strings.LastIndex(label, "(")
	if open < 0 || !strings.HasSuffix(label, ")") {
		return false
	}
	kind := label[open+1 : len(label)-1]
	if kind == "" || kind == kb.NetworkFailureKind {
		return false // 参考侧那个类名没取到 / 两侧本来就同名 ⇒ 这条差异没被验证
	}
	gotFailed := kiStrList(gotResult, "failed")
	if len(gotFailed) != 1 || !strings.Contains(gotFailed[0], "("+kb.NetworkFailureKind+")") {
		return false
	}
	normalized := strings.Replace(pyjson.CanonicalString(want), "("+kind+")",
		"("+kb.NetworkFailureKind+")", 1)
	return normalized == pyjson.CanonicalString(got)
}

type kiFake struct {
	calls     []*pyjson.Object
	opens     []any
	model     *kiModel
	httpQueue []any
	httpIndex int
}

// kiModel 是假连接的**迷你内存模型**（`cases` / `fts` / `seen` 三张表 + 上一次 DML 的影响行数）。
type kiModel struct {
	votes   map[string]int
	fts     []kiFtsRow
	seen    []string
	changes int
}

type kiFtsRow struct {
	docID string
	url   string
}

// kiDDLPrefixes 与 regen 的 `_DDL_PREFIXES` 逐字一致：
// 建表 / pragma / 事务控制**不进契约**（Go 侧只有 Execute 一个原语，参考实现是
// `executescript` + `commit` —— 驱动形态不同，见 regen 文件头第 1 条）。
var kiDDLPrefixes = []string{"create", "drop", "pragma", "begin", "commit"}

func (f *kiFake) Open(dsn string) (kb.SQLiteConn, error) {
	f.opens = append(f.opens, pyjson.NewObjectFrom(
		pyjson.F("sqlite", "connect"), pyjson.F("dsn", dsn)))
	return &kiConn{owner: f}, nil
}

type kiConn struct{ owner *kiFake }

func (c *kiConn) Execute(sql string, args ...any) (kb.SQLiteCursor, error) {
	lowered := strings.ToLower(strings.TrimLeft(sql, " \t\n\r"))
	switch {
	case strings.HasPrefix(lowered, "select changes()"):
		// 驱动形态（Go 侧的 `cursor.rowcount` 对位，见 regen 文件头第 2 条）：**不记 calls**。
		return kiCursor{rows: []kb.Row{{c.owner.model.changes}}}, nil
	case strings.Contains(lowered, "sqlite_master"):
		return kiCursor{}, nil // `_migrate_legacy_fts` 的探测
	}
	for _, prefix := range kiDDLPrefixes {
		if strings.HasPrefix(lowered, prefix) {
			return kiCursor{}, nil
		}
	}
	params := make([]any, 0, len(args))
	params = append(params, args...)
	c.owner.calls = append(c.owner.calls, pyjson.NewObjectFrom(
		pyjson.F("sqlite", "execute"), pyjson.F("sql", sql), pyjson.F("params", params)))
	rows, err := c.owner.model.apply(sql, params)
	if err != nil {
		return nil, err
	}
	return kiCursor{rows: rows}, nil
}

// Close **刻意不进 calls**：参考实现从不 close（Go 侧必须 close，关闭时机不是判据）。
func (c *kiConn) Close() {}

type kiCursor struct{ rows []kb.Row }

func (c kiCursor) FetchOne() (kb.Row, bool, error) {
	if len(c.rows) == 0 {
		return nil, false, nil
	}
	return c.rows[0], true, nil
}

func (c kiCursor) FetchAll() ([]kb.Row, error) {
	if c.rows == nil {
		return []kb.Row{}, nil
	}
	return c.rows, nil
}

// apply 是迷你模型（与 regen 的 `_WriteConn._rows` 逐条对应）。
func (m *kiModel) apply(sql string, params []any) ([]kb.Row, error) {
	low := strings.ToLower(sql)
	switch {
	case strings.HasPrefix(low, "update cases set status=?"):
		id := kiText(params[1])
		if _, present := m.votes[id]; present {
			m.changes = 1
		} else {
			m.changes = 0
		}
	case strings.HasPrefix(low, "update cases set votes=votes+"):
		id := kiText(params[1])
		if _, present := m.votes[id]; present {
			m.votes[id] += kiInt(params[0])
			m.changes = 1
		} else {
			m.changes = 0
		}
	case strings.HasPrefix(low, "select votes from cases"):
		id := kiText(params[0])
		value, present := m.votes[id]
		if !present {
			return []kb.Row{}, nil
		}
		return []kb.Row{{value}}, nil
	case strings.HasPrefix(low, "insert or replace into cases"):
		m.votes[kiText(params[0])] = kiInt(params[12])
		m.changes = 1
	case strings.HasPrefix(low, "select doc_id from kb_fts where url like"):
		rx := kiLikeRegex(kiText(params[0]))
		out := []kb.Row{}
		for _, row := range m.fts {
			if rx.MatchString(row.url) {
				out = append(out, kb.Row{row.docID})
			}
		}
		return out, nil
	case strings.HasPrefix(low, "delete from kb_fts where doc_id in"):
		wanted := map[string]bool{}
		for _, item := range params {
			wanted[kiText(item)] = true
		}
		keep := []kiFtsRow{}
		hit := 0
		for _, row := range m.fts {
			if wanted[row.docID] {
				hit++
				continue
			}
			keep = append(keep, row)
		}
		m.fts = keep
		m.changes = hit
	case strings.HasPrefix(low, "delete from kb_chunks"):
		m.changes = len(params)
	case strings.HasPrefix(low, "delete from kb_fts where doc_id=?"):
		m.changes = 1
	case strings.HasPrefix(low, "insert or replace into kb_chunks"):
		m.changes = 1
	case strings.HasPrefix(low, "insert into kb_fts"):
		m.changes = 1
	case strings.HasPrefix(low, "select url from kb_seen"):
		out := make([]kb.Row, 0, len(m.seen))
		for _, url := range m.seen {
			out = append(out, kb.Row{url})
		}
		return out, nil
	case strings.HasPrefix(low, "insert or ignore into kb_seen"):
		url := kiText(params[0])
		found := false
		for _, item := range m.seen {
			if item == url {
				found = true
			}
		}
		if !found {
			m.seen = append(m.seen, url)
		}
		m.changes = 1
	default:
		return nil, errors.New("kbingest 的假连接不认识这条语句（补 kiModel.apply）：" + sql)
	}
	return []kb.Row{}, nil
}

// kiLikeRegex 复刻 SQL 的 `LIKE`（`%` → `.*`、`_` → `.`，其余转义）。
func kiLikeRegex(pattern string) *regexp.Regexp {
	builder := strings.Builder{}
	for _, char := range pattern {
		switch char {
		case '%':
			builder.WriteString(".*")
		case '_':
			builder.WriteString(".")
		default:
			builder.WriteString(regexp.QuoteMeta(string(char)))
		}
	}
	builder.WriteString(`\z`)
	return regexp.MustCompile(builder.String())
}

func kiText(value any) string {
	switch typed := value.(type) {
	case string:
		return typed
	case nil:
		return "None"
	}
	return pyjson.CanonicalString(value)
}

func kiInt(value any) int {
	switch typed := value.(type) {
	case int:
		return typed
	case int64:
		return int(typed)
	case float64:
		return int(typed)
	}
	if text, ok := value.(interface{ String() string }); ok {
		parsed := 0
		negative := false
		for index, char := range text.String() {
			if index == 0 && char == '-' {
				negative = true
				continue
			}
			if char < '0' || char > '9' {
				break
			}
			parsed = parsed*10 + int(char-'0')
		}
		if negative {
			return -parsed
		}
		return parsed
	}
	return 0
}

// kiHTTP 是假 HTTP 原语（`kb.Deps.HTTP`）：URL / 请求头 / 超时进 `calls`，
// 响应按用例给定的序列逐条消费（与 regen 的 `_FakeClient.get` 同构）。
func (f *kiFake) kiHTTP(req kb.HTTPGet) ([]byte, error) {
	pairs := make([]any, 0, len(req.Headers))
	for _, header := range req.Headers {
		pairs = append(pairs, []any{header[0], header[1]})
	}
	f.calls = append(f.calls, pyjson.NewObjectFrom(
		pyjson.F("get", []any{req.URL, pairs, req.TimeoutSeconds})))
	spec := f.nextSpec()
	if golden.Has(spec, "raise") {
		return nil, errors.New("connect: network is unreachable")
	}
	if raw := golden.Value(spec, "raw"); raw != nil {
		return []byte(kiText(raw)), nil
	}
	if status := golden.Int(spec, "status"); status >= 400 {
		return nil, &kb.PyHTTPError{Status: int(status)}
	}
	body := golden.Value(spec, "json")
	text, err := pyjson.SerializeCompact(body)
	if err != nil {
		return nil, err
	}
	return []byte(text), nil
}

func (f *kiFake) nextSpec() *pyjson.Object {
	index := f.httpIndex
	f.httpIndex++
	if index < len(f.httpQueue) {
		if spec := golden.Obj(f.httpQueue[index]); spec != nil {
			return spec
		}
	}
	return pyjson.NewObject()
}

// kiSleep 是假限流 sleep：`delay_s` 逐次进 `calls`（真 sleep 会把金标跑成分钟级）。
func (f *kiFake) kiSleep(seconds float64) {
	f.calls = append(f.calls, pyjson.NewObjectFrom(pyjson.F("sleep", seconds)))
}

// kiExpandUser 与 regen 的假 home 同形（`~` 展开成金标里的 `<HOME>`）。
func kiExpandUser(path string) string {
	if strings.HasPrefix(path, "~") {
		return "<HOME>" + path[1:]
	}
	return path
}

// baseDeps 组装检索面 7 项（只有 `ExpandUser` / `HTTP` 真的被用到）。
func (f *kiFake) baseDeps() kb.Deps {
	return kb.Deps{
		FS:         f,
		SQLite:     f,
		ExpandUser: kiExpandUser,
		HTTP:       f.kiHTTP,
		Env:        func(string) string { return "" },
		GateEnv:    func(string) string { return "1" }, // 金标不测闸门（那由哨兵单测钉）
		NewVectorStore: func(string, *kb.Embedder) (kb.VectorStore, error) {
			return nil, kb.VectorDepsMissing{Missing: "chromadb"}
		},
	}
}

func (f *kiFake) harvestDeps() kb.HarvestDeps {
	return kb.HarvestDeps{
		Deps:        f.baseDeps(),
		SQLiteWrite: f,
		UUID:        func() string { return "0123456789abcdef0123456789abcdef" },
		NowUTCISO:   func() string { return "2026-09-22T00:00:00+00:00" },
	}
}

func (f *kiFake) ingestDeps() kb.IngestDeps {
	return kb.IngestDeps{
		Deps:        f.baseDeps(),
		SQLiteWrite: f,
		NowUTCISO:   func() string { return "2026-09-22T00:00:00+00:00" },
		Sleep:       f.kiSleep,
	}
}

func (f *kiFake) IsFile(string) bool { return false }
func (f *kiFake) IsDir(string) bool  { return false }

// kiModelOf 从用例的 `db` 段建迷你模型。
func kiModelOf(c *pyjson.Object) *kiModel {
	model := &kiModel{votes: map[string]int{}}
	spec := golden.Obj(golden.Value(c, "db"))
	if spec == nil {
		return model
	}
	for _, raw := range golden.Arr(spec, "cases") {
		row := golden.Obj(raw)
		model.votes[golden.Str(row, "id")] = int(golden.Int(row, "votes"))
	}
	for _, raw := range golden.Arr(spec, "fts") {
		row := golden.Obj(raw)
		model.fts = append(model.fts, kiFtsRow{docID: golden.Str(row, "doc_id"),
			url: golden.Str(row, "url")})
	}
	for _, raw := range golden.Arr(spec, "seen") {
		model.seen = append(model.seen, kiText(raw))
	}
	return model
}

// ── 逐条用例 ────────────────────────────────────────────────────────────────

func runKBIngestCase(t *testing.T, c *pyjson.Object) *pyjson.Object {
	t.Helper()
	fake := &kiFake{model: kiModelOf(c), httpQueue: golden.Arr(c, "http")}
	config := kbConfigOf(c)
	deps := fake.harvestDeps()
	ingest := fake.ingestDeps()

	var result *pyjson.Object
	var err error
	switch fn := golden.Str(c, "fn"); fn {
	case "set_case_status":
		ok, callErr := kb.SetCaseStatus(deps, config, golden.Str(c, "case_id"), golden.Str(c, "status"))
		err, result = callErr, pyjson.NewObjectFrom(pyjson.F("ok", ok))

	case "add_vote":
		votes, found, callErr := kb.AddVote(deps, config, golden.Str(c, "case_id"),
			int(golden.Int(c, "delta")))
		var value any
		if found {
			value = votes
		}
		err, result = callErr, pyjson.NewObjectFrom(
			pyjson.F("found", found), pyjson.F("votes", value))

	case "upsert_case":
		fixCase := hbFixCaseOf(c)
		err = kb.UpsertCase(deps, config, fixCase)
		result = fixCase.Object()

	case "drop_docs":
		removed, callErr := kb.DropDocs(deps, config, golden.Str(c, "url_pattern"))
		err, result = callErr, pyjson.NewObjectFrom(pyjson.F("removed", removed))

	case "index_docs":
		docs := kiDocsOf(c)
		count, callErr := kb.IndexDocs(deps, config, docs)
		err, result = callErr, pyjson.NewObjectFrom(pyjson.F("count", count))

	case "build_search_queries":
		queries := []any{}
		for _, item := range kb.BuildSearchQueries(golden.Str(c, "repo")) {
			queries = append(queries, item)
		}
		result = pyjson.NewObjectFrom(pyjson.F("queries", queries))

	case "fetch":
		items, failed, callErr := kb.GithubFetchSync(ingest, kiStrList(c, "whitelist"),
			golden.Str(c, "token"), int(golden.Int(c, "max_issues")), kiFloatOr(c, "delay_s", 6.0))
		if callErr != nil {
			err = callErr
			break
		}
		result = pyjson.NewObjectFrom(
			pyjson.F("items", kiItemsAny(items)), pyjson.F("failed", kiStrAny(failed)))

	case "quality_gate":
		item := &kb.IngestItem{Title: golden.Str(c, "title"), Body: golden.Str(c, "body")}
		result = pyjson.NewObjectFrom(pyjson.F("pass", kb.QualityGate(item)))

	case "ingest":
		docs, failed, callErr := kb.IngestGithub(ingest, kiStrList(c, "whitelist"),
			kiRawString(golden.Value(c, "raw_dir")), kiRawString(golden.Value(c, "state_path")),
			golden.Str(c, "token"), int(golden.Int(c, "max_issues")),
			fake.fetcher(golden.Obj(golden.Value(c, "fetch"))), golden.Str(c, "now"))
		if callErr != nil {
			err = callErr
			break
		}
		result = pyjson.NewObjectFrom(
			pyjson.F("docs", kiDocsAny(docs)), pyjson.F("failed", kiStrAny(failed)))

	case "reindex":
		engine := &kb.KnowledgeBase{
			VectorEnabled: true,
			VectorError:   kb.VectorDepsMissing{Missing: golden.Str(c, "vector_missing")}.Error(),
		}
		count, callErr := engine.Reindex()
		if callErr != nil {
			err = callErr
			break
		}
		result = pyjson.NewObjectFrom(
			pyjson.F("count", count), pyjson.F("mode", engine.Mode()),
			pyjson.F("vector_error", engine.VectorError))

	case "constants":
		result = kiConstants()

	default:
		t.Fatalf("未知 fn：%s", fn)
		return nil
	}
	if err != nil {
		return kiCase(fake, pyjson.NewObjectFrom(pyjson.F("error", "<EXC>")))
	}
	return kiCase(fake, result)
}

// kiCase 把结果与 `calls` / `opens` 折成一条金标行。
func kiCase(fake *kiFake, result *pyjson.Object) *pyjson.Object {
	callsAny := make([]any, 0, len(fake.calls))
	for _, item := range fake.calls {
		callsAny = append(callsAny, item)
	}
	return pyjson.NewObjectFrom(
		pyjson.F("result", result),
		pyjson.F("opens", fake.opens),
		pyjson.F("calls", callsAny),
	)
}

// fetcher 是 `ingest` 用例注入的假 fetcher —— **必须与 regen 的 `fake_fetch` 做同样的事**：
// 先记一条 `fetch`（把交给 fetcher 的三个参数冻住），再交回用例给定的 items / failed。
func (f *kiFake) fetcher(spec *pyjson.Object) kb.IngestFetcher {
	items := golden.Arr(spec, "items")
	return func(whitelist []string, token string, maxIssues int) ([]*kb.IngestItem, []string, error) {
		names := []any{}
		for _, item := range whitelist {
			names = append(names, item)
		}
		f.calls = append(f.calls, pyjson.NewObjectFrom(pyjson.F("fetch", pyjson.NewObjectFrom(
			pyjson.F("whitelist", names), pyjson.F("token", token),
			pyjson.F("max_issues", maxIssues)))))
		out := make([]*kb.IngestItem, 0, len(items))
		for _, raw := range items {
			row := golden.Obj(raw)
			if row == nil {
				continue
			}
			out = append(out, &kb.IngestItem{
				Repo:    golden.Str(row, "repo"),
				Number:  golden.Value(row, "number"),
				Title:   golden.Value(row, "title"),
				Body:    golden.Str(row, "body"),
				HTMLURL: golden.Value(row, "html_url"),
			})
		}
		return out, kiStrList(spec, "failed"), nil
	}
}

// kiDocsOf / kiDocsAny 把用例里的文档块对象与 `[]kb.KBDoc` 互相折算。
func kiDocsOf(c *pyjson.Object) []kb.KBDoc {
	out := []kb.KBDoc{}
	for _, raw := range golden.Arr(c, "docs") {
		row := golden.Obj(raw)
		if row == nil {
			continue
		}
		out = append(out, kiDocOf(row))
	}
	return out
}

func kiDocOf(row *pyjson.Object) kb.KBDoc {
	return kb.KBDoc{
		DocID:      golden.Str(row, "doc_id"),
		Source:     golden.Str(row, "source"),
		URL:        golden.Str(row, "url"),
		Title:      golden.Str(row, "title"),
		Stack:      golden.Str(row, "stack"),
		Text:       golden.Str(row, "text"),
		ChunkIndex: int(golden.Int(row, "chunk_index")),
		CreatedAt:  golden.Str(row, "created_at"),
	}
}

func kiDocsAny(docs []kb.KBDoc) []any {
	out := make([]any, 0, len(docs))
	for index := range docs {
		out = append(out, docs[index].Object())
	}
	return out
}

// kiItemsAny / kiStrAny 把摄取结果折成 JSON 数组。
func kiItemsAny(items []*kb.IngestItem) []any {
	out := make([]any, 0, len(items))
	for _, item := range items {
		out = append(out, item.Object())
	}
	return out
}

func kiStrAny(values []string) []any {
	out := make([]any, 0, len(values))
	for _, item := range values {
		out = append(out, item)
	}
	return out
}

func kiStrList(obj *pyjson.Object, key string) []string {
	items := golden.Arr(obj, key)
	out := make([]string, 0, len(items))
	for _, item := range items {
		out = append(out, kiText(item))
	}
	return out
}

func kiRawString(value any) string { return kiText(value) }

// kiFloatOr 取浮点字段（`json.Number` / float64 都认）。
func kiFloatOr(c *pyjson.Object, key string, fallback float64) float64 {
	return kbFloatOr(c, key, fallback)
}

// kiConstants 走**生产的那一份**常量（§10.4 第 133 条：测试要重放生产那一份）。
func kiConstants() *pyjson.Object {
	queries := []any{}
	for _, item := range kb.IngestSearchQueries {
		queries = append(queries, item)
	}
	return pyjson.NewObjectFrom(
		pyjson.F("search_api_url", kb.IngestSearchAPIURL),
		pyjson.F("search_queries", queries),
		pyjson.F("error_keyword_pattern", kb.IngestErrorKeywordPattern),
		pyjson.F("accept_header", kb.IngestAccept),
		pyjson.F("timeout_seconds", kb.IngestTimeoutSeconds),
		pyjson.F("delay_seconds", kb.IngestDelaySeconds),
		pyjson.F("max_issues_default", kb.IngestMaxIssuesDefault),
		pyjson.F("sort", kb.IngestSort),
		pyjson.F("order", kb.IngestOrder),
		pyjson.F("quality_min_body", kb.IngestQualityMinBody),
		pyjson.F("doc_title_chars", kb.IngestDocTitleChars),
		pyjson.F("doc_id_separator", kb.IngestDocIDSeparator),
		pyjson.F("vector_deps_missing_message", kb.VectorDepsMissing{Missing: "chromadb"}.Error()),
	)
}
