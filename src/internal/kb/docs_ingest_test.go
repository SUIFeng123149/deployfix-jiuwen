package kb_test

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"deployfix/src/internal/kb"
)

// 文档语料摄取（v0.56.155）的判据。
//
// 这一层**没有金标**：参考实现根本没有文档摄取这条路，金标无从冻起（D73：新功能只写 Go 测试）。
// 所以下面每一条都在钉"真机语义"——闸门、404 跌落、断点续抓、码点长度。

// docsHTTP 是按 URL 回放响应的假出网原语（`urls[url]` 是状态到 body 的映射）。
type docsHTTP struct {
	status  map[string]int
	body    map[string]string
	calls   []string
	headers [][][2]string
}

func (h *docsHTTP) get(req kb.HTTPGet) ([]byte, error) {
	h.calls = append(h.calls, req.URL)
	h.headers = append(h.headers, req.Headers)
	status, ok := h.status[req.URL]
	if !ok {
		return nil, &kb.PyHTTPError{Status: 404}
	}
	if status != 200 {
		return nil, &kb.PyHTTPError{Status: status}
	}
	return []byte(h.body[req.URL]), nil
}

// docsConn 是**只记语句**的假连接（`kb_seen` 读写都在它上面）。
type docsConn struct {
	seen    []any
	inserts []any
}

type docsCursor struct{ rows []kb.Row }

func (c *docsCursor) FetchOne() (kb.Row, bool, error) {
	if len(c.rows) == 0 {
		return nil, false, nil
	}
	return c.rows[0], true, nil
}

func (c *docsCursor) FetchAll() ([]kb.Row, error) { return c.rows, nil }

func (d *docsConn) Execute(sql string, args ...any) (kb.SQLiteCursor, error) {
	switch {
	case strings.Contains(sql, "kb_seen") && strings.HasPrefix(strings.ToUpper(strings.TrimSpace(sql)), "SELECT"):
		rows := make([]kb.Row, 0, len(d.seen))
		for _, url := range d.seen {
			rows = append(rows, kb.Row{url})
		}
		return &docsCursor{rows: rows}, nil
	case strings.HasPrefix(strings.ToUpper(strings.TrimSpace(sql)), "INSERT"):
		if len(args) > 0 {
			d.inserts = append(d.inserts, args[0])
		}
		return &docsCursor{}, nil
	}
	return &docsCursor{}, nil
}

func (d *docsConn) Close() {}

type docsDB struct{ conn *docsConn }

func (d *docsDB) Open(string) (kb.SQLiteConn, error) { return d.conn, nil }

// docsIngestDeps 组装一份最小可用的摄取面（7 + 3 项注入点全部到位）。
func docsIngestDeps(http *docsHTTP, conn *docsConn, gate func(string) string) kb.IngestDeps {
	return kb.IngestDeps{
		Deps: kb.Deps{
			FS:         docsFS{},
			SQLite:     &docsDB{conn: conn},
			ExpandUser: func(path string) string { return path },
			HTTP:       http.get,
			Env:        func(string) string { return "" },
			GateEnv:    gate,
			NewVectorStore: func(string, *kb.Embedder) (kb.VectorStore, error) {
				return nil, kb.VectorDepsMissing{Missing: "chromadb"}
			},
		},
		SQLiteWrite: &docsDB{conn: conn},
		NowUTCISO:   func() string { return "2026-10-27T00:00:00+00:00" },
		Sleep:       func(float64) {},
	}
}

type docsFS struct{}

func (docsFS) IsFile(string) bool { return false }
func (docsFS) IsDir(string) bool  { return false }

func openGate(string) string { return "1" }

func TestFetchRepoDocsUsesTokenForGitHub(t *testing.T) {
	url := "https://api.github.com/repos/acme/app/readme"
	http := &docsHTTP{
		status: map[string]int{url: 200},
		body: map[string]string{url: `{"path":"README.md","html_url":"https://github.com/acme/app/blob/main/README.md","encoding":"base64","content":"` +
			base64.StdEncoding.EncodeToString([]byte(strings.Repeat("x", 240))) + `"}`},
	}
	deps := docsIngestDeps(http, &docsConn{}, openGate)
	deps.Env = func(name string) string {
		if name == kb.TokenEnv {
			return "token-for-test"
		}
		return ""
	}
	if _, _, err := kb.FetchRepoDocs(deps, []string{"acme/app"}); err != nil {
		t.Fatal(err)
	}
	if len(http.headers) != 1 {
		t.Fatalf("expected one request, got %d", len(http.headers))
	}
	got := ""
	for _, header := range http.headers[0] {
		if header[0] == "Authorization" {
			got = header[1]
		}
	}
	if got != "Bearer token-for-test" {
		t.Fatalf("README request lost auth header: %q", got)
	}
}

// TestFetchRepoDocsReadsTheGitHubReadmeAPI 钉「404 不算失败 + base64 正文能解开」。
//
// 2026-10-27 本机实测：raw.githubusercontent.com 连不上（curl rc=7），api.github.com 通；
// 所以这条路走 `/repos/{repo}/readme`，正文是 60 列换行包着的 base64（不去换行解不开）。
func TestFetchRepoDocsReadsTheGitHubReadmeAPI(t *testing.T) {
	// 404 那条：没 README 的仓库是常态，既不出文档也不进失败清单。
	http := &docsHTTP{status: map[string]int{"https://api.github.com/repos/acme/app/readme": 404}}
	deps := docsIngestDeps(http, &docsConn{}, openGate)
	docs, failed, err := kb.FetchRepoDocs(deps, []string{"acme/app"})
	if err != nil {
		t.Fatalf("404 不该上抛：%v", err)
	}
	if len(docs) != 0 || len(failed) != 0 {
		t.Fatalf("没有 README 既不算文档也不算失败：docs=%+v failed=%v", docs, failed)
	}

	// base64 解码那条：GitHub 的正文是 60 列换行包着的 base64，不去换行就解不开。
	raw := strings.Repeat("文档正文 ", 40)
	encoded := base64.StdEncoding.EncodeToString([]byte(raw))
	var wrapped strings.Builder
	for i := 0; i < len(encoded); i += 60 {
		end := i + 60
		if end > len(encoded) {
			end = len(encoded)
		}
		wrapped.WriteString(encoded[i:end])
		wrapped.WriteString("\n")
	}
	payload, err := json.Marshal(map[string]string{
		"path":     "README.md",
		"html_url": "https://github.com/acme/app/blob/main/README.md",
		"content":  wrapped.String(),
		"encoding": "base64",
	})
	if err != nil {
		t.Fatalf("造响应失败：%v", err)
	}
	http = &docsHTTP{
		status: map[string]int{"https://api.github.com/repos/acme/app/readme": 200},
		body:   map[string]string{"https://api.github.com/repos/acme/app/readme": string(payload)},
	}
	deps = docsIngestDeps(http, &docsConn{}, openGate)
	docs, failed, err = kb.FetchRepoDocs(deps, []string{"acme/app"})
	if err != nil || len(failed) != 0 {
		t.Fatalf("正常响应不该失败：err=%v failed=%v", err, failed)
	}
	if len(docs) != 1 {
		t.Fatalf("应当抓到一份：%+v", docs)
	}
	if docs[0].Text != raw {
		t.Fatalf("正文没解对（前 40 字）：%q", docs[0].Text[:40])
	}
	if docs[0].Path != "README.md" || docs[0].URL != "https://github.com/acme/app/blob/main/README.md" {
		t.Fatalf("路径/地址要照抄响应：%+v", docs[0])
	}
}

// TestFetchRepoDocsStopsAtTheFirstRealError 钉「403 记一条、不咽下去」。
//
// 403 是配额/权限问题：既不能当成「这个仓库没文档」悄悄跳过（用户会以为加错仓库），
// 也不能上抛把整批同步打断 —— 记进失败清单，人自己看。
func TestFetchRepoDocsStopsAtTheFirstRealError(t *testing.T) {
	http := &docsHTTP{status: map[string]int{"https://api.github.com/repos/acme/app/readme": 403}}
	deps := docsIngestDeps(http, &docsConn{}, openGate)
	docs, failed, err := kb.FetchRepoDocs(deps, []string{"acme/app"})
	if err != nil {
		t.Fatalf("403 不该上抛（记一条继续）：%v", err)
	}
	if len(docs) != 0 {
		t.Fatalf("403 不该产出文档：%+v", docs)
	}
	if len(failed) != 1 || !strings.Contains(failed[0], "HTTP 403") {
		t.Fatalf("失败原因里要有 HTTP 403：%v", failed)
	}
	if len(http.calls) != 1 {
		t.Fatalf("一个仓库只该问一次接口，实际 %d 次", len(http.calls))
	}
}

// TestFetchRepoDocsRefusesWhenTheGateIsClosed 钉「闸门关着 = 一次请求都不发」。
func TestFetchRepoDocsRefusesWhenTheGateIsClosed(t *testing.T) {
	http := &docsHTTP{}
	deps := docsIngestDeps(http, &docsConn{}, func(string) string { return "" })
	_, _, err := kb.FetchRepoDocs(deps, []string{"acme/app"})
	if !errors.Is(err, kb.ErrNetworkGateClosed) {
		t.Fatalf("闸门关着要回 ErrNetworkGateClosed，实际：%v", err)
	}
	if len(http.calls) != 0 {
		t.Fatalf("闸门关着却发了 %d 次请求：%v", len(http.calls), http.calls)
	}
}

// TestDocsQualityGateCountsCodepoints 钉长度判据按**码点**算。
//
// 200 个汉字 = 600 字节：按字节算会把所有中文 README 放进库，按码点算才叫「够长」。
func TestDocsQualityGateCountsCodepoints(t *testing.T) {
	if kb.DocsQualityGate(strings.Repeat("x", kb.DocsMinRunes-1)) {
		t.Error("比门槛少一个码点不该过")
	}
	if !kb.DocsQualityGate(strings.Repeat("x", kb.DocsMinRunes)) {
		t.Error("正好够长应当过")
	}
	chinese := strings.Repeat("失", kb.DocsMinRunes)
	if len(chinese) == kb.DocsMinRunes {
		t.Fatal("这条用例的前提变了")
	}
	if !kb.DocsQualityGate(chinese) {
		t.Error("中文按码点算应当过 —— 判据退回字节了")
	}
}

// TestIngestDocsSkipsSeenAndChunks 钉「抓过的 URL 不再重复入块」与块形状。
func TestIngestDocsSkipsSeenAndChunks(t *testing.T) {
	conn := &docsConn{seen: []any{"https://raw.githubusercontent.com/acme/app/HEAD/README.md"}}
	deps := docsIngestDeps(&docsHTTP{}, conn, openGate)
	fetched := []kb.RepoDoc{
		{Repo: "acme/app", Path: "README.md", URL: "https://raw.githubusercontent.com/acme/app/HEAD/README.md", Text: strings.Repeat("x", 600)},
		{Repo: "acme/lib", Path: "README.md", URL: "https://raw.githubusercontent.com/acme/lib/HEAD/README.md", Text: strings.Repeat("y", 400)},
	}
	docs, _, err := kb.IngestDocs(deps, "/tmp/fetch_state.db", fetched, "2026-10-27T00:00:00+00:00")
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if len(docs) == 0 {
		t.Fatal("新文档应当切块进库")
	}
	for _, doc := range docs {
		if doc.Source != kb.DocsSource {
			t.Errorf("来源必须标成 docs：%q", doc.Source)
		}
		if strings.Contains(doc.URL, "acme/app") {
			t.Errorf("已经抓过的 URL 不该再入块：%s", doc.URL)
		}
		if doc.Stack != "lib" {
			t.Errorf("stack 该是仓库最后一段：%q", doc.Stack)
		}
	}
	if len(conn.inserts) != 1 {
		t.Fatalf("只该把新抓到的那条记进 kb_seen，实际 %d 条：%v", len(conn.inserts), conn.inserts)
	}
}

// TestIngestDocsReturnsWithTheRealWriter 用**真的 SQLite 写面**跑一遍 `IngestDocs`，
// 并钉住「它会返回」。
//
// 抓到的真 bug（2026-10-27，真机 `kb sync` 取证）：写 `kb_seen` 那一步原来是
// `conn.Execute(...)` 之后把游标丢掉 —— 那条 `*sql.Rows` 一直开着，占住写面**钉住的**那条连接
// （`systemSQLiteWrite` 为了单连接语义只钉一条），于是 `defer conn.Close()` 卡在 `pin.Close()`
// 的 RWMutex 上：不报错、不退出，整条 `kb sync` 就这么挂住。
//
// 所以判据不是「返回了块」，而是「**在限定时间内**返回了块」—— 只断言前者的话，
// 这条 bug 照样绿（测试进程会被超时杀掉，看起来像慢）。
func TestIngestDocsReturnsWithTheRealWriter(t *testing.T) {
	deps := kb.IngestSystem(kb.SystemOptions{GateEnv: func(string) string { return "1" }})
	statePath := filepath.Join(t.TempDir(), "fetch_state.db")
	fetched := []kb.RepoDoc{{
		Repo: "acme/app", Path: "README.md",
		URL:  "https://github.com/acme/app/blob/main/README.md",
		Text: strings.Repeat("用法说明。", 100),
	}}
	type outcome struct {
		docs []kb.KBDoc
		err  error
	}
	done := make(chan outcome, 1)
	go func() {
		docs, _, err := kb.IngestDocs(deps, statePath, fetched, "2026-10-27T00:00:00+00:00")
		done <- outcome{docs: docs, err: err}
	}()
	select {
	case got := <-done:
		if got.err != nil {
			t.Fatalf("真写面不该报错：%v", got.err)
		}
		if len(got.docs) == 0 {
			t.Fatal("600 字的 README 该切出块来")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("IngestDocs 十秒没返回 —— 写面游标没关，钉住的那条连接被占着，conn.Close() 会一直等")
	}
}
