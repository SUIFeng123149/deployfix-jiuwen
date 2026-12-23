package kbeval_test

import (
	"os"
	"path/filepath"
	"testing"

	"deployfix/src/internal/kbeval"
)

func TestHumanLabeledSetHasTenAnswerableAndFiveNoAnswerQueries(t *testing.T) {
	path := filepath.Join("..", "..", "testdata", "kb-eval", "human-labeled.jsonl")
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	queries, err := kbeval.LoadQueries(file)
	if err != nil {
		t.Fatal(err)
	}
	if len(queries) != 15 {
		t.Fatalf("应有 15 条人工标注查询，实际为 %d", len(queries))
	}
	answerable := 0
	noAnswer := 0
	for _, query := range queries {
		if query.Source != "human" {
			t.Fatalf("%s 应标记为人工确认，实际为 %q", query.ID, query.Source)
		}
		if query.NoAnswer {
			noAnswer++
			if len(query.RelevantCaseIDs) != 0 || len(query.RelevantDocURLs) != 0 {
				t.Fatalf("%s 同时包含无答案与相关标签", query.ID)
			}
			continue
		}
		answerable++
		if len(query.RelevantDocURLs) != 1 || len(query.RelevantCaseIDs) != 0 {
			t.Fatalf("%s 必须且只能标注一个 GitHub 文档：%+v", query.ID, query)
		}
	}
	if answerable != 10 || noAnswer != 5 {
		t.Fatalf("应有 10 条可答和 5 条无答案，实际为 %d + %d", answerable, noAnswer)
	}
}
