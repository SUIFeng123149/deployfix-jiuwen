package kb_test

import (
	"database/sql"
	"path/filepath"
	"testing"

	"deployfix/src/internal/kb"
)

func TestProductionSearchWithholdsLowCoverageORFallback(t *testing.T) {
	root := t.TempDir()
	dbPath := filepath.Join(root, "kb.db")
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
	docs := []struct {
		id    string
		title string
		text  string
		url   string
	}{
		{
			id:    "github:issue:partial",
			title: "Docker Compose restart note",
			text:  "compose restart is documented here",
			url:   "https://github.com/example/issues/1",
		},
	}
	for _, doc := range docs {
		if _, err := db.Exec(
			"INSERT INTO kb_fts(text,title,url,doc_id) VALUES(?,?,?,?)",
			doc.text, doc.title, doc.url, doc.id,
		); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	config := map[string]any{"kb": map[string]any{"path": root}}
	engine, err := kb.NewKnowledgeBase(kb.System(kb.SystemOptions{
		GateEnv: func(string) string { return "" },
	}), config)
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()

	weak, err := engine.Search("docker compose healthcheck dependency restart", 5)
	if err != nil {
		t.Fatal(err)
	}
	if weak.MatchMode != kb.SearchMatchAnyTerms || len(weak.KeywordHits) == 0 {
		t.Fatalf("测试前提不成立，需要一次有候选的 OR 兜底：%+v", weak)
	}
	if !kb.ShouldWithholdHits(weak) {
		assessment := kb.AssessEvidence(weak)
		t.Fatalf("低覆盖 OR 候选必须被撤下：%+v", assessment)
	}
}
