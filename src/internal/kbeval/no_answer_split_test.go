package kbeval_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/kbeval"
)

func TestNoAnswerCalibrationAndHoldoutAreIndependent(t *testing.T) {
	root := filepath.Join("..", "..", "testdata", "kb-eval")
	calibration := loadNoAnswerFixture(t, filepath.Join(root, "no-answer-calibration.jsonl"))
	holdout := loadNoAnswerFixture(t, filepath.Join(root, "no-answer-holdout.jsonl"))
	if len(calibration) != 25 || len(holdout) != 25 {
		t.Fatalf("校准集和留出集应各有 25 条，实际为 %d + %d", len(calibration), len(holdout))
	}
	seen := map[string]bool{}
	for _, query := range append(calibration, holdout...) {
		if seen[query.ID] {
			t.Fatalf("校准集与留出集 id 重复：%s", query.ID)
		}
		seen[query.ID] = true
		if query.Source != "ai_web_verified" {
			t.Fatalf("%s 应标为联网核查来源，实际为 %q", query.ID, query.Source)
		}
		if !strings.Contains(query.Evidence, "kb.db") ||
			(!strings.Contains(query.Evidence, "https://") && len(query.EvidenceURLs) == 0) {
			t.Fatalf("%s 的判定依据必须同时包含 kb.db 核对与公开证据 URL：%q", query.ID, query.Evidence)
		}
	}
}

func loadNoAnswerFixture(t *testing.T, path string) []kbeval.Query {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	queries, err := kbeval.LoadQueries(file)
	if err != nil {
		t.Fatal(err)
	}
	for _, query := range queries {
		if !query.NoAnswer || len(query.RelevantCaseIDs) != 0 || len(query.RelevantDocURLs) != 0 {
			t.Fatalf("%s 必须是纯无答案标签：%+v", query.ID, query)
		}
	}
	return queries
}
