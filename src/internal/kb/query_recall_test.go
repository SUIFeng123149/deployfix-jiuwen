package kb_test

import (
	"database/sql"
	"path/filepath"
	"reflect"
	"testing"

	"deployfix/src/internal/kb"
	"deployfix/src/internal/pyjson"
)

func newRecallIndex(t *testing.T, docs map[string]string) *kb.BM25Index {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "kb.db")
	return newRecallIndexAt(t, dbPath, docs)
}

func newRecallIndexAt(t *testing.T, dbPath string, docs map[string]string) *kb.BM25Index {
	t.Helper()
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("建测试库失败：%v", err)
	}
	if _, err := db.Exec("CREATE VIRTUAL TABLE kb_fts USING fts5(text,title,url,doc_id,tokenize='trigram')"); err != nil {
		t.Fatalf("建 FTS 表失败：%v", err)
	}
	for id, text := range docs {
		if _, err := db.Exec("INSERT INTO kb_fts(text,title,url,doc_id) VALUES(?,?,?,?)",
			text, id, "https://example.invalid/"+id, id); err != nil {
			t.Fatalf("写测试文档 %s 失败：%v", id, err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatalf("关测试库失败：%v", err)
	}
	index, err := kb.NewBM25Index(kb.System(kb.SystemOptions{
		GateEnv: func(string) string { return "" },
	}), dbPath)
	if err != nil {
		t.Fatalf("打开测试索引失败：%v", err)
	}
	t.Cleanup(index.Close)
	return index
}

func ensureRecallCasesTable(t *testing.T, dbPath string) {
	t.Helper()
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open test db: %v", err)
	}
	defer db.Close()
	if _, err := db.Exec("CREATE TABLE IF NOT EXISTS cases (id TEXT, sig_hash TEXT)"); err != nil {
		t.Fatalf("create cases table: %v", err)
	}
}

func TestBM25SearchLongNaturalLanguageRecall(t *testing.T) {
	index := newRecallIndex(t, map[string]string{
		"d1": "docker compose 部署成功",
		"d2": "yudao 安装说明",
	})

	hits, matchMode, err := index.SearchWithMode(
		"yudao 芋道源码 ruoyi-vue-pro 部署 docker compose 部署方式",
		5,
	)
	if err != nil {
		t.Fatalf("长自然语言查询不该报错：%v", err)
	}
	if len(hits) == 0 {
		t.Fatal("严格 AND 无命中时应做 OR 兜底，不能把可召回案例报成无命中")
	}
	if matchMode != kb.SearchMatchAnyTerms {
		t.Fatalf("长查询应走 OR 兜底，实际匹配模式为 %q", matchMode)
	}
	docID, _ := hits[0].Get("doc_id")
	if docID != "d1" {
		t.Fatalf("应保留同时命中 docker、compose、部署的候选，实际首条为 %v", docID)
	}
}

func TestBM25SearchHyphenatedProjectName(t *testing.T) {
	index := newRecallIndex(t, map[string]string{
		"d1": "ruoyi-vue-pro 的 yudao-server 部署说明",
	})

	hits, err := index.Search("ruoyi-vue-pro", 5)
	if err != nil {
		t.Fatalf("连字符项目名不应成为 FTS 语法：%v", err)
	}
	if len(hits) != 1 {
		t.Fatalf("连字符项目名应命中一条，实际 %d", len(hits))
	}
	docID, _ := hits[0].Get("doc_id")
	if docID != "d1" {
		t.Fatalf("命中了错误文档：%v", docID)
	}
}

func TestBM25SearchPrefersAllTerms(t *testing.T) {
	index := newRecallIndex(t, map[string]string{
		"both": "docker compose 端口已占用",
		"one":  "docker 安装说明",
	})

	hits, matchMode, err := index.SearchWithMode("docker compose", 5)
	if err != nil {
		t.Fatalf("严格查询失败：%v", err)
	}
	if len(hits) != 1 {
		t.Fatalf("严格 AND 有命中时不应返回 OR 兜底结果，实际 %d 条", len(hits))
	}
	if matchMode != kb.SearchMatchAllTerms {
		t.Fatalf("严格 AND 有命中时匹配模式应为 all_terms，实际 %q", matchMode)
	}
	docID, _ := hits[0].Get("doc_id")
	if docID != "both" {
		t.Fatalf("严格 AND 应优先命中全部词，实际 %v", docID)
	}
}

func TestBM25SearchDropsLooseAnyTermMatch(t *testing.T) {
	index := newRecallIndex(t, map[string]string{
		"one": "docker compose bind mount",
	})

	hits, matchMode, err := index.SearchWithMode(
		"Jenkins Kubernetes agent pod PVC permission denied",
		5,
	)
	if err != nil {
		t.Fatalf("弱 OR 查询不应报错：%v", err)
	}
	if len(hits) != 0 {
		t.Fatalf("只命中少量查询词时不应返回弱相关结果：%+v", hits)
	}
	if matchMode != kb.SearchMatchAllTerms {
		t.Fatalf("弱 OR 结果被丢弃后不应标记为 any_terms，实际为 %q", matchMode)
	}
}

func TestBM25SearchShortChineseQueryUsesConservativeSubstringMatch(t *testing.T) {
	index := newRecallIndex(t, map[string]string{
		"d1": "端口冲突，修改 compose 映射后恢复",
		"d2": "网络端口列表",
		"d3": "修改数据库连接池",
	})

	hits, matchMode, err := index.SearchWithMode("端口", 5)
	if err != nil {
		t.Fatalf("短中文查询不应报错：%v", err)
	}
	if len(hits) != 2 {
		t.Fatalf("短中文查询应召回所有包含该词的文档，实际 %d 条", len(hits))
	}
	if matchMode != kb.SearchMatchAllTerms {
		t.Fatalf("短词精确匹配应是严格命中，实际模式为 %q", matchMode)
	}
	got := map[string]bool{}
	for _, hit := range hits {
		docID, _ := hit.Get("doc_id")
		docIDText, _ := docID.(string)
		got[docIDText] = true
	}
	if !got["d1"] || !got["d2"] || got["d3"] {
		t.Fatalf("短词只应命中包含它的文档，实际 %v", got)
	}
}

func TestBM25SearchVersionFragmentRequiresExactSubstring(t *testing.T) {
	index := newRecallIndex(t, map[string]string{
		"match":  "nginx 1.25.4 fails to start after upgrade",
		"near":   "nginx 11.25.40 upgrade note",
		"absent": "nginx stable release notes",
	})

	hits, _, err := index.SearchWithMode("1.25.4", 1)
	if err != nil {
		t.Fatalf("版本号查询不应报错：%v", err)
	}
	if len(hits) != 1 {
		t.Fatalf("版本号应只命中精确 token，实际 %d 条", len(hits))
	}
	docID, _ := hits[0].Get("doc_id")
	if docID != "match" {
		t.Fatalf("版本号必须按 token 边界精确命中，不能把 11.25.40 当成 1.25.4：%v", docID)
	}
}

func TestBM25SearchMixedLongAndShortTermsRequiresShortTerm(t *testing.T) {
	index := newRecallIndex(t, map[string]string{
		"match": "docker compose 端口 8080 被占用",
		"long":  "docker compose service failed",
	})

	hits, _, err := index.SearchWithMode("docker compose 端口 8080", 5)
	if err != nil {
		t.Fatalf("混合长短词查询不应报错：%v", err)
	}
	if len(hits) != 1 {
		t.Fatalf("短词/版本片段必须参与严格过滤，实际 %d 条", len(hits))
	}
	docID, _ := hits[0].Get("doc_id")
	if docID != "match" {
		t.Fatalf("只命中长词的文档不应冒充完整查询命中：%v", docID)
	}
}

func TestBM25SearchExactHTTPStatusLaneOutranksBroadTopicalMatches(t *testing.T) {
	docs := map[string]string{}
	for index := 0; index < 16; index++ {
		id := "broad-" + string(rune('a'+index))
		docs[id] = "Jenkins Docker prefix configuration behind reverse proxy path documentation"
	}
	docs["target"] = "Jenkins Docker prefix configuration returns HTTP ERROR 404 behind a reverse proxy path"

	index := newRecallIndex(t, docs)
	hits, mode, err := index.SearchWithMode(
		"Jenkins Docker prefix configuration returns HTTP ERROR 404 behind a reverse proxy path",
		5,
	)
	if err != nil {
		t.Fatalf("HTTP status query failed: %v", err)
	}
	if mode != kb.SearchMatchAllTerms && mode != kb.SearchMatchAnyTerms {
		t.Fatalf("unexpected match mode after the phrase lane: %q", mode)
	}
	if len(hits) == 0 {
		t.Fatal("exact HTTP failure phrase did not admit a candidate")
	}
	docID, _ := hits[0].Get("doc_id")
	if docID != "target" {
		t.Fatalf("exact HTTP failure document should rank first, got %v", docID)
	}
	if !queryTermsContain(kb.BM25QueryTerms(
		"Jenkins Docker prefix configuration returns HTTP ERROR 404 behind a reverse proxy path",
	), "404") {
		t.Fatal("HTTP status code must remain in production query terms")
	}
}

func TestBM25SearchDoesNotPromoteIncidentalNumericContext(t *testing.T) {
	index := newRecallIndex(t, map[string]string{
		"java":   "Spring Boot Java 21 startup compatibility documentation",
		"target": "Spring Boot Java 21 startup fails with UnsupportedClassVersionError",
	})
	hits, mode, err := index.SearchWithMode(
		"Spring Boot Java 21 startup fails UnsupportedClassVersionError",
		5,
	)
	if err != nil {
		t.Fatalf("numeric context query failed: %v", err)
	}
	if mode != kb.SearchMatchAllTerms && mode != kb.SearchMatchAnyTerms {
		t.Fatalf("unexpected ordinary match mode: %q", mode)
	}
	if len(hits) == 0 {
		t.Fatal("ordinary OR retrieval should retain a candidate")
	}
	if terms := kb.BM25QueryTerms("Spring Boot Java 21 startup fails"); queryTermsContain(terms, "21") {
		t.Fatalf("incidental numeric context must not be promoted: %v", terms)
	}
}

func queryTermsContain(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

func TestBM25QueryTermsMatchExecutedFTSTerms(t *testing.T) {
	query := "docker compose up --abort-on-container-exit hangs when dependency exits before dependent service starts extra"
	want := []string{
		"docker", "compose", "abort", "container", "exit", "hangs",
		"when", "dependency", "exits", "before", "dependent", "service",
	}
	if got := kb.BM25QueryTerms(query); !reflect.DeepEqual(got, want) {
		t.Fatalf("诊断词必须与生产 FTS 查询词一致：got %v want %v", got, want)
	}
}

func TestKnowledgeBaseSearchResolutionTieBreakerDoesNotChangeStrictMatching(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "kb.db")
	index := newRecallIndexAt(t, dbPath, map[string]string{
		"comments": "docker compose healthcheck fails\n\n[GitHub Issue comments] (untrusted evidence)\nfixed by correcting the healthcheck command",
		"plain":    "docker compose healthcheck fails after upgrade",
	})
	index.Close()
	ensureRecallCasesTable(t, dbPath)

	engine, err := kb.NewKnowledgeBase(kb.System(kb.SystemOptions{
		GateEnv: func(string) string { return "" },
	}), map[string]any{
		"kb": map[string]any{"path": filepath.Dir(dbPath), "vector": false},
	})
	if err != nil {
		t.Fatalf("open KnowledgeBase: %v", err)
	}
	t.Cleanup(engine.Close)

	result, err := engine.Search("docker compose healthcheck", 5)
	if err != nil {
		t.Fatalf("search failed: %v", err)
	}
	if result.MatchMode != kb.SearchMatchAllTerms {
		t.Fatalf("tie breaker must not alter strict match mode: %q", result.MatchMode)
	}
	if len(result.Hits) != 2 {
		t.Fatalf("tie breaker must not drop hits: got %d", len(result.Hits))
	}
	if got := retrievalHitIDs(result.Hits); !reflect.DeepEqual(got, []string{"comments", "plain"}) {
		t.Fatalf("equal RRF scores should place the resolved comment hit first: %v", got)
	}
}

func retrievalHitIDs(hits []*pyjson.Object) []string {
	out := make([]string, 0, len(hits))
	for _, hit := range hits {
		if hit == nil {
			out = append(out, "<nil>")
			continue
		}
		value, _ := hit.Get("doc_id")
		docID, _ := value.(string)
		out = append(out, docID)
	}
	return out
}
