package kbeval_test

import (
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/kbeval"
)

func TestFreshBlindSetIsDisjointAndWebVerified(t *testing.T) {
	root := filepath.Join("..", "..", "testdata", "kb-eval")
	blindPath := filepath.Join(root, "no-answer-blind-2026-12-20.jsonl")
	blind := loadNoAnswerFixture(t, blindPath)
	if len(blind) < 25 {
		t.Fatalf("盲测集至少要有 25 条，实际为 %d", len(blind))
	}

	blindIDs := map[string]bool{}
	blindQueries := map[string]bool{}
	blindURLs := map[string]bool{}
	repositories := map[string]bool{}
	for _, query := range blind {
		if query.Source != "ai_web_verified" {
			t.Fatalf("%s 必须保留 AI 联网核查来源，实际为 %q", query.ID, query.Source)
		}
		if len(query.EvidenceURLs) == 0 {
			t.Fatalf("%s 缺少 evidence_urls", query.ID)
		}
		if blindIDs[query.ID] || blindQueries[query.Query] {
			t.Fatalf("%s 在盲测集内重复", query.ID)
		}
		blindIDs[query.ID] = true
		blindQueries[query.Query] = true
		for _, raw := range query.EvidenceURLs {
			parsed, err := url.Parse(raw)
			if err != nil || parsed.Scheme == "" || parsed.Host == "" {
				t.Fatalf("%s 的 evidence_url 无效：%q", query.ID, raw)
			}
			if blindURLs[raw] {
				t.Fatalf("%s 的 evidence_url 在盲测集内重复：%s", query.ID, raw)
			}
			blindURLs[raw] = true
			pathParts := strings.Split(strings.Trim(parsed.Path, "/"), "/")
			if len(pathParts) >= 2 {
				repositories[parsed.Host+"/"+pathParts[0]+"/"+pathParts[1]] = true
			}
		}
	}

	targets := []string{
		"human-labeled.jsonl",
		"human-answerable.jsonl",
		"no-answer-calibration.jsonl",
		"no-answer-holdout.jsonl",
		"edge-cases.jsonl",
	}
	for _, name := range targets {
		file, err := os.Open(filepath.Join(root, name))
		if err != nil {
			t.Fatal(err)
		}
		queries, err := kbeval.LoadQueries(file)
		file.Close()
		if err != nil {
			t.Fatal(err)
		}
		for _, query := range queries {
			if blindQueries[query.Query] {
				t.Fatalf("盲测题面 %q 与 %s 重复", query.Query, name)
			}
			for _, raw := range append(append([]string{}, query.EvidenceURLs...), query.RelevantDocURLs...) {
				if blindURLs[raw] {
					t.Fatalf("盲测 URL %s 与 %s 重复", raw, name)
				}
			}
		}
	}
	if len(repositories) < 10 {
		t.Fatalf("盲测集至少应覆盖 10 个公开 Issue 路径，实际为 %d", len(repositories))
	}

	// 保留一眼可读的路径快照，防止未来把同一仓库误算成多仓库覆盖。
	wantPrefixes := []string{
		"https://github.com/keycloak/keycloak/",
		"https://github.com/hashicorp/vault/",
		"https://github.com/grafana/grafana/",
	}
	for _, prefix := range wantPrefixes {
		found := false
		for raw := range blindURLs {
			if strings.HasPrefix(raw, prefix) {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("盲测集缺少 %s 路径", prefix)
		}
	}
}
