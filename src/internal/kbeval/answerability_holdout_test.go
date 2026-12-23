package kbeval_test

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/kbeval"
)

const (
	answerabilityHoldoutName   = "answerability-holdout-2026-12-21.jsonl"
	answerabilityHoldoutSHA    = "f7215dee804c00384eabc29360c74891bbe071d90bd1826e43508375128309a7"
	answerabilityInspectedName = "inspected-urls-before-answerability-holdout.txt"
	answerabilityInspectedSHA  = "cdecd067c8c68f84834f54a3dc3045a84994bed65918f422d4bd94c253fc633e"
)

func TestAnswerabilityHoldoutStructure(t *testing.T) {
	root := filepath.Join("..", "..", "testdata", "kb-eval")
	path := filepath.Join(root, answerabilityHoldoutName)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	gotSHA := canonicalSHA256(raw)
	if answerabilityHoldoutSHA == "" {
		t.Fatalf("freeze SHA-256 for %s: current=%s", answerabilityHoldoutName, gotSHA)
	}
	if gotSHA != answerabilityHoldoutSHA {
		t.Fatalf("fixture SHA-256 changed: got %s want %s", gotSHA, answerabilityHoldoutSHA)
	}
	queries, err := kbeval.LoadQueries(strings.NewReader(string(raw)))
	if err != nil {
		t.Fatalf("load fixture: %v", err)
	}
	if len(queries) != 32 {
		t.Fatalf("want 32 queries, got %d", len(queries))
	}
	ids := map[string]bool{}
	positiveTargets := map[string]bool{}
	positive, negative := 0, 0
	for _, query := range queries {
		if ids[query.ID] {
			t.Fatalf("duplicate query id %q", query.ID)
		}
		ids[query.ID] = true
		if query.Source != "ai_web_corpus_verified" {
			t.Fatalf("%s source = %q", query.ID, query.Source)
		}
		if query.NoAnswer {
			negative++
			if len(query.RelevantDocURLs) != 0 {
				t.Fatalf("%s no-answer query has document labels", query.ID)
			}
			continue
		}
		positive++
		if len(query.RelevantDocURLs) != 1 {
			t.Fatalf("%s want one positive target, got %d", query.ID, len(query.RelevantDocURLs))
		}
		url := query.RelevantDocURLs[0]
		if !strings.HasPrefix(url, "https://github.com/") || !strings.Contains(url, "/issues/") {
			t.Fatalf("%s target is not a canonical GitHub Issue URL: %s", query.ID, url)
		}
		if len(query.EvidenceURLs) != 1 || query.EvidenceURLs[0] != url {
			t.Fatalf("%s evidence_urls must cite its exact target", query.ID)
		}
		positiveTargets[url] = true
	}
	if positive != 16 || negative != 16 {
		t.Fatalf("want 16 positive + 16 negative, got %d + %d", positive, negative)
	}
	if len(positiveTargets) != 16 {
		t.Fatalf("want 16 unique positive targets, got %d", len(positiveTargets))
	}

	inspectedRaw, err := os.ReadFile(filepath.Join(root, answerabilityInspectedName))
	if err != nil {
		t.Fatalf("read inspected URL list: %v", err)
	}
	inspectedSHA := canonicalSHA256(inspectedRaw)
	if inspectedSHA != answerabilityInspectedSHA {
		t.Fatalf("inspected URL list SHA-256 changed: got %s want %s", inspectedSHA, answerabilityInspectedSHA)
	}
	inspected := map[string]bool{}
	for _, line := range strings.Split(string(inspectedRaw), "\n") {
		url := strings.TrimSpace(line)
		if url != "" {
			inspected[url] = true
		}
	}
	for url := range positiveTargets {
		if inspected[url] {
			t.Fatalf("positive target was already inspected: %s", url)
		}
	}
}

func canonicalSHA256(raw []byte) string {
	text := strings.ReplaceAll(string(raw), "\r\n", "\n")
	return fmt.Sprintf("%x", sha256.Sum256([]byte(text)))
}
