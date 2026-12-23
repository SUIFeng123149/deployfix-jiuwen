package kbeval_test

import (
	"os"
	"path/filepath"
	"testing"

	"deployfix/src/internal/kbeval"
)

func TestKnownItemFixtureLoads(t *testing.T) {
	path := filepath.Join("..", "..", "testdata", "kb-eval", "known-item.jsonl")
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	queries, err := kbeval.LoadQueries(file)
	if err != nil {
		t.Fatal(err)
	}
	if len(queries) < 7 {
		t.Fatalf("fixture 条数不足：%d", len(queries))
	}
	known := 0
	noAnswer := 0
	for _, query := range queries {
		switch query.Source {
		case "known_item_smoke":
			known++
			if query.NoAnswer || len(query.RelevantCaseIDs) == 0 {
				t.Fatalf("known item 必须有目标案例：%+v", query)
			}
		case "synthetic_no_answer":
			noAnswer++
			if !query.NoAnswer {
				t.Fatalf("synthetic_no_answer 必须显式 no_answer：%+v", query)
			}
		default:
			t.Fatalf("fixture 混入了非冒烟来源 %q", query.Source)
		}
		if query.Evidence == "" {
			t.Fatalf("fixture 缺少判定依据：%s", query.ID)
		}
	}
	if known < 5 || noAnswer < 2 {
		t.Fatalf("fixture 覆盖不足：known=%d noAnswer=%d", known, noAnswer)
	}
}
