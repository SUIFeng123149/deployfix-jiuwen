package kbeval_test

import (
	"os"
	"path/filepath"
	"testing"

	"deployfix/src/internal/kbeval"
)

func TestNoAnswerBoundaryKeepsExactTwoThirdsWeak(t *testing.T) {
	root := filepath.Join("..", "..", "testdata", "kb-eval")
	path := filepath.Join(root, "no-answer-holdout.jsonl")
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	queries, err := kbeval.LoadQueries(file)
	if err != nil {
		t.Fatal(err)
	}

	var boundary kbeval.Query
	for _, query := range queries {
		if query.ID == "holdout-no-11" {
			boundary = query
			break
		}
	}
	if boundary.ID == "" {
		t.Fatal("缺少 holdout-no-11：该样本固定 6/9 的精确边界")
	}

	signals := kbeval.RetrievalSignals{
		HasBM25Hit:        true,
		MatchedQueryTerms: []string{"Gogs", "repository", "migration", "Git", "LFS", "API"},
		BM25Coverage:      6.0 / 9.0,
	}
	if !kbeval.IsWeakEvidence(signals) {
		t.Fatalf("精确 2/3 的留出负样本必须弃答：%+v", boundary)
	}
}
