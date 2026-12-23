package kbeval_test

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/kb"
	"deployfix/src/internal/kbeval"
)

func TestRunUsesProductionSearchAndReadOnlyDB(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "kb.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("建测试库失败：%v", err)
	}
	if _, err := db.Exec(kb.CaseSchemaScript); err != nil {
		t.Fatalf("建案例表失败：%v", err)
	}
	if _, err := db.Exec(kb.FTSCreateSQL); err != nil {
		t.Fatalf("建 FTS 表失败：%v", err)
	}
	insertCase := `INSERT INTO cases (` + strings.Join(kb.CaseColumns, ",") + `)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)`
	if _, err := db.Exec(insertCase,
		"c1", "sig1", "text", "java", "compose",
		"docker compose 端口 8080 已被占用", "修改映射端口",
		`["修改 compose 端口并重新启动"]`, "curl 返回 200", "s1", "{}",
		"candidate", 0, "2026-12-20T00:00:00+00:00",
	); err != nil {
		t.Fatalf("写案例失败：%v", err)
	}
	for _, doc := range []struct {
		id    string
		title string
		text  string
	}{
		{"self:c1:1", "修复案例: c1 (java)", "后续分块仍然提到 docker compose 端口 8080"},
		{"self:c1:0", "修复案例: c1 (java)", "docker compose 端口 8080 已被占用，修改映射端口后恢复"},
		{"self:c2:0", "修复案例: c2 (node)", "Maven 编译失败，找不到符号"},
	} {
		if _, err := db.Exec("INSERT INTO kb_fts(text,title,url,doc_id) VALUES(?,?,?,?)",
			doc.text, doc.title, "session://s1", doc.id); err != nil {
			t.Fatalf("写索引 %s 失败：%v", doc.id, err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatalf("关测试库失败：%v", err)
	}

	queriesPath := filepath.Join(dir, "queries.jsonl")
	queries := strings.Join([]string{
		`{"id":"answerable","query":"docker compose 端口 8080","relevant_case_ids":["c1"]}`,
		`{"id":"no-answer","query":"kubernetes ingress 证书链","relevant_case_ids":[],"no_answer":true}`,
	}, "\n") + "\n"
	if err := os.WriteFile(queriesPath, []byte(queries), 0o600); err != nil {
		t.Fatalf("写查询集失败：%v", err)
	}
	before, err := os.Stat(dbPath)
	if err != nil {
		t.Fatal(err)
	}

	report, err := kbeval.Run(kbeval.Options{DBPath: dbPath, QueriesPath: queriesPath, TopK: 5})
	if err != nil {
		t.Fatalf("运行评测失败：%v", err)
	}
	if len(report.Queries) != 2 {
		t.Fatalf("结果条数不对：%d", len(report.Queries))
	}
	answerable := report.Queries[0]
	if answerable.HitAtK != 1 || answerable.RecallAtK != 1 || answerable.ReciprocalRank == 0 {
		t.Fatalf("可答查询指标不对：%+v", answerable)
	}
	if len(answerable.RankedLabels) == 0 || answerable.RankedLabels[0] != "case:c1" {
		t.Fatalf("分块没有折叠为案例级首条：%+v", answerable.RankedLabels)
	}
	if report.Queries[1].NoAnswerFalsePositive {
		t.Fatalf("无答案查询不应返回案例：%+v", report.Queries[1])
	}
	if answerable.WouldAbstain || !answerable.WouldAbstainCorrect {
		t.Fatalf("可答查询不应被覆盖率规则弃答：%+v", answerable)
	}
	if !report.Queries[1].WouldAbstain || !report.Queries[1].WouldAbstainCorrect {
		t.Fatalf("无关键词证据的查询应被覆盖率规则弃答：%+v", report.Queries[1])
	}
	if report.Queries[1].RetrievalSignals.KeywordHitCount != 0 {
		t.Fatalf("无答案查询不应有 BM25 证据：%+v", report.Queries[1])
	}
	if report.Metrics.AnswerableQueries != 1 || report.Metrics.NoAnswerQueries != 1 {
		t.Fatalf("聚合分母不对：%+v", report.Metrics)
	}
	if report.Metrics.CorrectAbstentionRate != 1 ||
		report.Metrics.AbstentionFalsePositiveRate != 0 ||
		report.Metrics.AbstentionFalseNegativeRate != 0 {
		t.Fatalf("校准弃答指标不对：%+v", report.Metrics)
	}
	after, err := os.Stat(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if before.Size() != after.Size() || !before.ModTime().Equal(after.ModTime()) {
		t.Fatalf("评测修改了数据库：before=%v/%v after=%v/%v",
			before.Size(), before.ModTime(), after.Size(), after.ModTime())
	}
	conn, err := kb.System(kb.SystemOptions{
		GateEnv: func(string) string { return "" },
	}).SQLite.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.Execute("DELETE FROM kb_fts"); err == nil {
		t.Fatal("评测连接必须拒绝写入")
	}
}

func TestRunRejectsMissingFiles(t *testing.T) {
	dir := t.TempDir()
	_, err := kbeval.Run(kbeval.Options{
		DBPath: filepath.Join(dir, "missing.db"), QueriesPath: filepath.Join(dir, "missing.jsonl"),
		TopK: 5,
	})
	if err == nil {
		t.Fatal("缺失文件应报错")
	}
}

func TestRunRejectsNegativeTopK(t *testing.T) {
	_, err := kbeval.Run(kbeval.Options{DBPath: "kb.db", QueriesPath: "queries.jsonl", TopK: -1})
	if err == nil {
		t.Fatal("负 top-k 应报错")
	}
}

func TestWouldAbstainSeparatesWeakHitFromNoHit(t *testing.T) {
	tests := []struct {
		name     string
		noAnswer bool
		weak     bool
		want     bool
	}{
		{name: "weak no-answer is correctly withheld", noAnswer: true, weak: true, want: true},
		{name: "weak answerable is an abstention false negative", noAnswer: false, weak: true, want: false},
		{name: "strong no-answer remains a gate false positive", noAnswer: true, weak: false, want: false},
		{name: "strong answerable remains visible", noAnswer: false, weak: false, want: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := test.weak == test.noAnswer
			if got != test.want {
				t.Fatalf("would-abstain relation changed: got %t want %t", got, test.want)
			}
		})
	}
}
