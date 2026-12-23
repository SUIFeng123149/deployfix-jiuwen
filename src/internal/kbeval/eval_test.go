package kbeval_test

import (
	"reflect"
	"strings"
	"testing"

	"deployfix/src/internal/kb"
	"deployfix/src/internal/kbeval"
	"deployfix/src/internal/pyjson"
)

func TestLoadQueriesRejectsAmbiguousLabels(t *testing.T) {
	_, err := kbeval.LoadQueries(strings.NewReader(
		`{"id":"q1","query":"docker compose","relevant_case_ids":["c1"],"no_answer":true}` + "\n",
	))
	if err == nil {
		t.Fatal("relevant IDs plus no_answer must be rejected")
	}
}

func TestLoadQueriesRequiresExplicitNoAnswer(t *testing.T) {
	_, err := kbeval.LoadQueries(strings.NewReader(
		`{"id":"q1","query":"docker compose","relevant_case_ids":[]}` + "\n",
	))
	if err == nil {
		t.Fatal("empty labels need no_answer=true")
	}
}

func TestLoadQueriesParsesExplicitNoAnswer(t *testing.T) {
	queries, err := kbeval.LoadQueries(strings.NewReader(
		`{"id":"q1","query":"not a real failure","relevant_case_ids":[],"no_answer":true}` + "\n",
	))
	if err != nil {
		t.Fatal(err)
	}
	if len(queries) != 1 || !queries[0].NoAnswer {
		t.Fatalf("no-answer query did not load: %+v", queries)
	}
}

func TestLoadQueriesParsesDocumentLabels(t *testing.T) {
	queries, err := kbeval.LoadQueries(strings.NewReader(
		`{"id":"q1","query":"docker compose healthcheck","relevant_doc_urls":["https://github.com/docker/compose/issues/1"]}` + "\n",
	))
	if err != nil {
		t.Fatal(err)
	}
	if len(queries) != 1 || len(queries[0].RelevantDocURLs) != 1 {
		t.Fatalf("document labels did not load: %+v", queries)
	}
}

func hit(docID string) *pyjson.Object {
	return pyjson.NewObjectFrom(pyjson.F("doc_id", docID))
}

func docHit(docID string, url string) *pyjson.Object {
	return pyjson.NewObjectFrom(pyjson.F("doc_id", docID), pyjson.F("url", url))
}

func TestCollapseHitsKeepsFirstHitOnly(t *testing.T) {
	hits := []*pyjson.Object{
		hit("self:c1:3"),
		hit("self:c2:0"),
		hit("self:c1:1"),
		docHit("github:issue:1", "https://github.com/docker/compose/issues/1"),
		docHit("github:issue:2", "https://github.com/docker/compose/issues/1"),
	}
	got := kbeval.CollapseHits(hits)
	want := []string{
		"case:c1",
		"case:c2",
		"doc:https://github.com/docker/compose/issues/1",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
}

func TestCaseIDFromDocIDRejectsMalformedIDs(t *testing.T) {
	for _, docID := range []string{"", "self:", "self:c1", "self:c1:-1", "self:c1:x", "github:a:b"} {
		if _, ok := kbeval.CaseIDFromDocID(docID); ok {
			t.Errorf("malformed doc_id accepted: %q", docID)
		}
	}
	if caseID, ok := kbeval.CaseIDFromDocID("self:c1:12"); !ok || caseID != "c1" {
		t.Fatalf("valid doc_id not parsed: %q %v", caseID, ok)
	}
}

func TestScoreQueryUsesCaseLevelRank(t *testing.T) {
	query := kbeval.Query{ID: "q1", RelevantCaseIDs: []string{"c2"}}
	got := kbeval.ScoreQuery(query, []string{"case:c1", "case:c2", "case:c2"}, 5, kb.SearchMatchAllTerms)
	if got.ReciprocalRank != 0.5 || got.HitAtK != 1 {
		t.Fatalf("unexpected score: %+v", got)
	}
}

func TestScoreQueryUsesDocumentURL(t *testing.T) {
	query := kbeval.Query{
		ID:              "q1",
		RelevantDocURLs: []string{"https://github.com/docker/compose/issues/14426"},
	}
	got := kbeval.ScoreQuery(query, []string{
		"doc:https://github.com/docker/compose/issues/1",
		"doc:https://github.com/docker/compose/issues/14426",
	}, 5, kb.SearchMatchAllTerms)
	if got.ReciprocalRank != 0.5 || got.HitAtK != 1 || got.RecallAtK != 1 {
		t.Fatalf("unexpected document score: %+v", got)
	}
}

func TestAggregateSeparatesNoAnswerDenominator(t *testing.T) {
	scores := []kbeval.QueryScore{
		{NoAnswer: false, RecallAtK: 1, ReciprocalRank: 1, HitAtK: 1, MatchMode: kb.SearchMatchAllTerms},
		{NoAnswer: false, RecallAtK: 0, ReciprocalRank: 0, MatchMode: kb.SearchMatchAnyTerms, ReturnedCaseHits: 1, WouldAbstain: true},
		{NoAnswer: true, ReturnedCaseHits: 1, WeakResult: true, MatchMode: kb.SearchMatchAnyTerms, WouldAbstain: true},
	}
	got := kbeval.Aggregate(scores)
	if got.RecallAtK != 0.5 || got.MRR != 0.5 {
		t.Fatalf("answerable metrics wrong: %+v", got)
	}
	if got.NoAnswerFalsePositiveRate != 1 || got.WeakResultFalsePositiveRate != 1 {
		t.Fatalf("no-answer metrics wrong: %+v", got)
	}
	if got.ORFallbackRate != 2.0/3.0 {
		t.Fatalf("OR fallback rate wrong: %+v", got)
	}
	if got.CorrectAbstentionRate != 1 || got.AbstentionFalseNegativeRate != 0.5 ||
		got.AbstentionFalsePositiveRate != 0.5 {
		t.Fatalf("abstention metrics wrong: %+v", got)
	}
}

func TestAggregateReportsStrongEvidenceNoAnswerSeparately(t *testing.T) {
	scores := []kbeval.QueryScore{
		{NoAnswer: true, ReturnedCaseHits: 1, WeakResult: true, MatchMode: kb.SearchMatchAnyTerms, WouldAbstain: true},
		{NoAnswer: true, ReturnedCaseHits: 1, WeakResult: true, MatchMode: kb.SearchMatchAnyTerms, WouldAbstain: false},
	}
	got := kbeval.Aggregate(scores)
	if got.StrongEvidenceNoAnswerQueries != 1 || got.StrongEvidenceNoAnswerRate != 0.5 {
		t.Fatalf("strong-evidence no-answer metrics wrong: %+v", got)
	}
	if got.CorrectAbstentionRate != 0.5 {
		t.Fatalf("correct-abstention metric wrong: %+v", got)
	}
}

func TestAggregateReportsNearestRankLatencyPercentiles(t *testing.T) {
	scores := []kbeval.QueryScore{
		{LatencyMs: 20}, {LatencyMs: 10}, {LatencyMs: 40},
		{LatencyMs: 30}, {LatencyMs: 50},
	}
	got := kbeval.Aggregate(scores)
	if got.LatencyP50Ms != 30 {
		t.Fatalf("p50 应为 30，实际 %.3f", got.LatencyP50Ms)
	}
	if got.LatencyP95Ms != 50 {
		t.Fatalf("p95 应为 50，实际 %.3f", got.LatencyP95Ms)
	}
}

func TestExplainRetrievalUsesDeduplicatedRawBM25Hits(t *testing.T) {
	result := &kb.SearchResult{
		QueryTerms: []string{"postgres", "logical", "replication", "disk"},
		KeywordHits: []*pyjson.Object{
			pyjson.NewObjectFrom(
				pyjson.F("doc_id", "github:issue:1"),
				pyjson.F("url", "https://github.com/example/issues/1"),
				pyjson.F("title", "PostgreSQL replication fails"),
				pyjson.F("text", "logical replication disconnected"),
				pyjson.F("score", -3.5),
			),
			pyjson.NewObjectFrom(
				pyjson.F("doc_id", "github:issue:1"),
				pyjson.F("url", "https://github.com/example/issues/1"),
				pyjson.F("title", "duplicate chunk"),
				pyjson.F("text", "postgres logical replication disk"),
				pyjson.F("score", -20.0),
			),
			pyjson.NewObjectFrom(
				pyjson.F("doc_id", "github:issue:2"),
				pyjson.F("url", "https://github.com/example/issues/2"),
				pyjson.F("title", "PostgreSQL backup"),
				pyjson.F("text", "disk full"),
				pyjson.F("score", -2.0),
			),
		},
	}

	got := kbeval.ExplainRetrieval(result)
	if got.KeywordHitCount != 2 {
		t.Fatalf("duplicate document should collapse to one keyword hit: %+v", got)
	}
	if got.BM25Coverage != 1 || len(got.MatchedQueryTerms) != 4 {
		t.Fatalf("coverage should aggregate chunks of the first distinct document: %+v", got)
	}
	if got.TopBM25Score != -3.5 || got.RunnerUpBM25Score != -2 || got.BM25ScoreGap != 1.5 {
		t.Fatalf("raw BM25 score diagnostics wrong: %+v", got)
	}
}

func TestExplainRetrievalReportsNoKeywordEvidence(t *testing.T) {
	got := kbeval.ExplainRetrieval(&kb.SearchResult{
		QueryTerms: []string{"jenkins", "kubernetes", "pvc"},
	})
	if got.HasBM25Hit || got.KeywordHitCount != 0 || got.BM25Coverage != 0 {
		t.Fatalf("empty retrieval should report no BM25 evidence: %+v", got)
	}
	if !reflect.DeepEqual(got.UnmatchedQueryTerms, []string{"jenkins", "kubernetes", "pvc"}) {
		t.Fatalf("unmatched terms wrong: %+v", got)
	}
}

func TestExactHTTPStatusEvidenceSurvivesEvaluatorProjection(t *testing.T) {
	result := &kb.SearchResult{
		QueryTerms: []string{
			"Jenkins", "Docker", "prefix", "configuration", "returns",
			"HTTP", "ERROR", "behind", "reverse", "proxy", "path", "404",
		},
		KeywordHits: []*pyjson.Object{pyjson.NewObjectFrom(
			pyjson.F("doc_id", "github:issue:2636"),
			pyjson.F("url", "https://github.com/jenkinsci/docker/issues/2636"),
			pyjson.F("title", "Jenkins prefix doesn't work (HTTP ERROR 404)"),
			pyjson.F("text", "Jenkins Docker prefix configuration HTTP ERROR 404 path"),
			pyjson.F("score", -8.0),
		)},
		MatchMode: kb.SearchMatchAnyTerms,
	}

	got := kbeval.ExplainRetrieval(result)
	if got.ExactHTTPStatus != "HTTP ERROR 404" {
		t.Fatalf("exact HTTP status was lost in evaluator projection: %+v", got)
	}
	if got.BM25Coverage >= 0.85 {
		t.Fatalf("fixture must exercise the narrow exception below the general threshold: %+v", got)
	}
	if kbeval.IsWeakEvidence(got) {
		t.Fatalf("exact HTTP status evidence should pass the evaluator gate: %+v", got)
	}
}

func TestIsWeakEvidenceRequiresTwoTermsAndTwoThirdsCoverage(t *testing.T) {
	cases := []struct {
		name    string
		signals kbeval.RetrievalSignals
		weak    bool
	}{
		{"no hit", kbeval.RetrievalSignals{}, true},
		{"one term", kbeval.RetrievalSignals{
			HasBM25Hit: true, MatchedQueryTerms: []string{"docker"}, BM25Coverage: 1,
		}, true},
		{"too little coverage", kbeval.RetrievalSignals{
			HasBM25Hit: true, MatchedQueryTerms: []string{"docker", "compose"},
			BM25Coverage: 0.6,
		}, true},
		{"exact two thirds remains weak", kbeval.RetrievalSignals{
			HasBM25Hit: true,
			MatchedQueryTerms: []string{
				"gogs", "repository", "migration", "git", "lfs", "api",
			},
			BM25Coverage: 2.0 / 3.0,
		}, true},
		{"previous loose boundary remains weak", kbeval.RetrievalSignals{
			HasBM25Hit: true, MatchedQueryTerms: []string{"docker", "compose"},
			BM25Coverage: 0.7,
		}, true},
		{"highest known no-answer coverage remains weak", kbeval.RetrievalSignals{
			HasBM25Hit: true,
			QueryTerms: []string{
				"Jellyfin", "Intel", "QSV", "decode", "fails",
				"libva", "driver", "major", "version", "after",
			},
			MatchedQueryTerms: []string{
				"Jellyfin", "Intel", "QSV", "fails", "libva",
				"major", "version", "after",
			},
			UnmatchedQueryTerms: []string{"decode", "driver"},
			BM25Coverage:        8.0 / 10.0,
		}, true},
		{"first document-level answerable sample passes", kbeval.RetrievalSignals{
			HasBM25Hit: true,
			QueryTerms: []string{
				"Outline", "Docker", "upload", "permission",
				"denied", "requires", "storage", "ownership", "UID",
			},
			MatchedQueryTerms: []string{
				"Outline", "Docker", "upload", "permission",
				"denied", "storage", "ownership", "UID",
			},
			UnmatchedQueryTerms: []string{"requires"},
			BM25Coverage:        8.0 / 9.0,
		}, false},
		{"known answerable minimum", kbeval.RetrievalSignals{
			HasBM25Hit: true,
			QueryTerms: []string{
				"docker", "compose", "reports", "each", "created", "network", "volume", "twice",
			},
			MatchedQueryTerms: []string{
				"docker", "compose", "reports", "each", "created", "network", "volume",
			},
			UnmatchedQueryTerms: []string{"twice"},
			BM25Coverage:        7.0 / 8.0,
		}, false},
		{"unmatched middle content term remains weak despite high coverage", kbeval.RetrievalSignals{
			HasBM25Hit: true,
			QueryTerms: []string{
				"jellyfin", "intel", "qsv", "decode", "libva", "driver", "major", "version",
			},
			MatchedQueryTerms: []string{
				"jellyfin", "intel", "qsv", "libva", "major", "version",
			},
			UnmatchedQueryTerms: []string{"decode", "driver"},
			BM25Coverage:        6.0 / 8.0,
		}, true},
	}
	for _, item := range cases {
		t.Run(item.name, func(t *testing.T) {
			if got := kbeval.IsWeakEvidence(item.signals); got != item.weak {
				t.Fatalf("IsWeakEvidence()=%t want %t: %+v", got, item.weak, item.signals)
			}
		})
	}
}

func TestIsWeakEvidenceRequiresAllContentTerms(t *testing.T) {
	cases := []struct {
		name    string
		terms   []string
		matched []string
		weak    bool
	}{
		{
			name: "answerable query with generic tail",
			terms: []string{
				"OutLine", "Docker", "upload", "permission", "denied",
				"requires", "storage", "ownership", "UID",
			},
			matched: []string{
				"OutLine", "Docker", "upload", "permission",
				"denied", "storage", "ownership", "UID",
			},
			weak: false,
		},
		{
			name: "no-answer query missing key mechanism",
			terms: []string{
				"Nextcloud", "AppAPI", "Docker", "proxy", "resolves",
				"IPv6", "only", "and", "app", "unreachable",
			},
			matched: []string{
				"AppAPI", "Docker", "proxy", "resolves",
				"IPv6", "only", "and", "app",
			},
			weak: true,
		},
		{
			name: "no-answer query missing both error terms",
			terms: []string{
				"Jellyfin", "Intel", "QSV", "decode", "fails",
				"libva", "driver", "major", "version", "change", "after",
			},
			matched: []string{
				"Jellyfin", "Intel", "QSV", "decode", "libva",
				"driver", "major", "version", "after",
			},
			weak: true,
		},
	}
	for _, item := range cases {
		t.Run(item.name, func(t *testing.T) {
			got := kbeval.IsWeakEvidence(kbeval.RetrievalSignals{
				HasBM25Hit:        true,
				MatchedQueryTerms: item.matched,
				UnmatchedQueryTerms: unmatchedTerms(
					item.terms, item.matched,
				),
				BM25Coverage: float64(len(item.matched)) / float64(len(item.terms)),
			})
			if got != item.weak {
				t.Fatalf("IsWeakEvidence()=%t want %t", got, item.weak)
			}
		})
	}
}

func unmatchedTerms(terms []string, matched []string) []string {
	seen := map[string]bool{}
	for _, term := range matched {
		seen[strings.ToLower(term)] = true
	}
	out := []string{}
	for _, term := range terms {
		if !seen[strings.ToLower(term)] {
			out = append(out, term)
		}
	}
	return out
}
