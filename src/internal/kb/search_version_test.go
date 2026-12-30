package kb_test

import (
	"database/sql"
	"testing"

	"deployfix/src/internal/kb"
)

func TestSearchPreservesRawVersionAndPortForBM25(t *testing.T) {
	dir := t.TempDir()
	dbPath := dir + "/kb.db"
	createVersionFixture(t, dbPath)

	system := kb.System(kb.SystemOptions{
		GateEnv: func(string) string { return "" },
	})
	engine, err := kb.NewKnowledgeBase(system, map[string]any{
		"kb": map[string]any{"path": dir, "vector": false},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()

	cases := []struct {
		query string
		want  string
	}{
		{"compose v1.2.3 failed on port 8080", "version"},
		{"compose upgrade 1.25.4 failed", "version"},
		{"compose v1.2.3 failed with VERSION=1.2.3", "version"},
	}
	for _, test := range cases {
		result, err := engine.Search(test.query, 5)
		if err != nil {
			t.Fatalf("query %q: %v", test.query, err)
		}
		if len(result.KeywordHits) == 0 {
			t.Fatalf("version fragment was lost before retrieval: %q", test.query)
		}
		docID, _ := result.KeywordHits[0].Get("doc_id")
		if docID != test.want {
			t.Fatalf("query %q hit %v, want %s", test.query, docID, test.want)
		}
		for _, term := range result.QueryTerms {
			if term == "VER" || term == "vVER" {
				t.Fatalf("normalized placeholder must not reach retrieval terms: %v", result.QueryTerms)
			}
		}
	}
}

func TestSearchPreservesIdentifiersContainingVersionPlaceholderLetters(t *testing.T) {
	dir := t.TempDir()
	dbPath := dir + "/kb.db"
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(kb.CaseSchemaScript); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(kb.FTSCreateSQL); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(
		"INSERT INTO kb_fts(text,title,url,doc_id) VALUES(?,?,?,?)",
		"binlog_error_action ABORT_SERVER fills the binlog disk",
		"MySQL ABORT_SERVER rollback",
		"https://github.com/mysql/mysql-server/issues/779",
		"mysql-abort"); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	engine, err := kb.NewKnowledgeBase(kb.System(kb.SystemOptions{
		GateEnv: func(string) string { return "" },
	}), map[string]any{
		"kb": map[string]any{"path": dir, "vector": false},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()

	result, err := engine.Search(
		"MySQL with binlog_error_action=ABORT_SERVER fills the binlog disk", 5)
	if err != nil {
		t.Fatal(err)
	}
	if !queryTermsContain(result.QueryTerms, "ABORT_SERVER") {
		t.Fatalf("ABORT_SERVER must remain one exact identifier: %v normalized=%q",
			result.QueryTerms, result.Signature.Normalized)
	}
}

func TestSearchPreservesWordsBeginningWithVersionPlaceholderLetters(t *testing.T) {
	dir := t.TempDir()
	dbPath := dir + "/kb.db"
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(kb.CaseSchemaScript); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(kb.FTSCreateSQL); err != nil {
		t.Fatal(err)
	}
	for id, title := range map[string]string{
		"version":   "VERSION output is unavailable",
		"versions":  "VERSIONS differ between hosts",
		"uppercase": "VERIFY remains unchanged",
	} {
		if _, err := db.Exec(
			"INSERT INTO kb_fts(text,title,url,doc_id) VALUES(?,?,?,?)",
			title, title, "https://example.invalid/"+id, id); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	engine, err := kb.NewKnowledgeBase(kb.System(kb.SystemOptions{
		GateEnv: func(string) string { return "" },
	}), map[string]any{
		"kb": map[string]any{"path": dir, "vector": false},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()

	for _, term := range []string{"VERSION", "VERSIONS", "VERIFY"} {
		result, err := engine.Search(term+" exact token", 5)
		if err != nil {
			t.Fatalf("query %q: %v", term, err)
		}
		if !queryTermsContain(result.QueryTerms, term) {
			t.Fatalf("%s must remain in query terms: %v", term, result.QueryTerms)
		}
	}
}

func createVersionFixture(t *testing.T, dbPath string) {
	t.Helper()
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(kb.CaseSchemaScript); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE VIRTUAL TABLE kb_fts USING fts5(
		text, title, url, doc_id, tokenize='trigram')`); err != nil {
		t.Fatal(err)
	}
	for id, text := range map[string]string{
		"version": "compose v1.2.3 failed on port 8080",
		"other":   "compose v2.0.0 works on another host",
	} {
		if _, err := db.Exec("INSERT INTO kb_fts(text,title,url,doc_id) VALUES(?,?,?,?)",
			text, id, "https://example.invalid/"+id, id); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
}
