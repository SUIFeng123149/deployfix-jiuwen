package kbeval_test

import (
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/kbeval"
)

func TestMySQLSELinuxFixturesHaveFivePositiveAndFiveNegativeQueries(t *testing.T) {
	root := filepath.Join("..", "..", "testdata", "kb-eval")
	fixtures := []string{
		"mysql-selinux-prospective-2026-12-21.jsonl",
		"mysql-selinux-fresh-holdout-2026-12-21.jsonl",
	}
	for _, name := range fixtures {
		t.Run(name, func(t *testing.T) {
			queries := loadFixture(t, filepath.Join(root, name))
			if len(queries) != 10 {
				t.Fatalf("fixture must contain 10 queries, got %d", len(queries))
			}
			positiveTargets := map[string]bool{}
			repositoryCounts := map[string]int{}
			positive, negative := 0, 0
			for _, query := range queries {
				if query.NoAnswer {
					negative++
					if len(query.RelevantCaseIDs) != 0 || len(query.RelevantDocURLs) != 0 ||
						len(query.EvidenceURLs) != 0 {
						t.Fatalf("%s is no-answer but still has relevance or evidence labels", query.ID)
					}
					if strings.TrimSpace(query.Evidence) == "" {
						t.Fatalf("%s must explain why the corpus cannot answer it", query.ID)
					}
					tag := fixtureCategory(query)
					if !strings.HasPrefix(tag, "no_answer_") {
						t.Fatalf("%s category %q is not a no-answer category", query.ID, tag)
					}
					continue
				}
				positive++
				if len(query.RelevantCaseIDs) != 0 || len(query.RelevantDocURLs) != 1 {
					t.Fatalf("%s must have exactly one document label: %+v", query.ID, query)
				}
				target := query.RelevantDocURLs[0]
				if _, ok := githubIssueRepository(target); !ok {
					t.Fatalf("%s target is not a canonical GitHub Issue URL: %s", query.ID, target)
				}
				if len(query.EvidenceURLs) != 1 || query.EvidenceURLs[0] != target {
					t.Fatalf("%s evidence URL must match its target: %+v", query.ID, query.EvidenceURLs)
				}
				if positiveTargets[target] {
					t.Fatalf("%s repeats positive target %s", query.ID, target)
				}
				positiveTargets[target] = true
				repo, _ := githubIssueRepository(target)
				repositoryCounts[repo]++
			}
			if positive != 5 || negative != 5 {
				t.Fatalf("fixture must contain 5 positive + 5 negative, got %d + %d",
					positive, negative)
			}
			if repositoryCounts["mysql/mysql-server"] < 1 ||
				repositoryCounts["fedora-selinux/selinux-policy"] < 1 {
				t.Fatalf("fixture must cover MySQL and SELinux: %v", repositoryCounts)
			}
		})
	}
}

func fixtureCategory(query kbeval.Query) string {
	return strings.TrimSpace(query.Category)
}
