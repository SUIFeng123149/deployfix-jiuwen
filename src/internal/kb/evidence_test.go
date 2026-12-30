package kb_test

import (
	"testing"

	"deployfix/src/internal/kb"
	"deployfix/src/internal/pyjson"
)

func TestAssessEvidenceUsesFirstDistinctRawCandidate(t *testing.T) {
	result := &kb.SearchResult{
		QueryTerms: []string{"postgres", "logical", "replication", "disk"},
		KeywordHits: []*pyjson.Object{
			pyjson.NewObjectFrom(
				pyjson.F("doc_id", "github:issue:1"),
				pyjson.F("url", "https://github.com/example/issues/1"),
				pyjson.F("title", "PostgreSQL replication fails"),
				pyjson.F("text", "logical replication disconnected"),
			),
			pyjson.NewObjectFrom(
				pyjson.F("doc_id", "github:issue:1:duplicate"),
				pyjson.F("url", "https://github.com/example/issues/1"),
				pyjson.F("title", "duplicate chunk"),
				pyjson.F("text", "postgres logical replication disk"),
			),
			pyjson.NewObjectFrom(
				pyjson.F("doc_id", "github:issue:2"),
				pyjson.F("url", "https://github.com/example/issues/2"),
				pyjson.F("title", "PostgreSQL backup"),
				pyjson.F("text", "disk full"),
			),
		},
	}

	got := kb.AssessEvidence(result)
	if got.KeywordHitCount != 2 {
		t.Fatalf("同一文档的多个分块应当只算一个候选：%+v", got)
	}
	if got.BM25Coverage != 1 || len(got.MatchedQueryTerms) != 4 {
		t.Fatalf("同一首位文档的分块应合并覆盖：%+v", got)
	}
}

func TestAssessEvidenceAggregatesChunksOfFirstDocument(t *testing.T) {
	result := &kb.SearchResult{
		QueryTerms: []string{
			"Outline", "Docker", "upload", "permission", "denied",
			"requires", "storage", "ownership", "UID", "1001",
		},
		KeywordHits: []*pyjson.Object{
			pyjson.NewObjectFrom(
				pyjson.F("doc_id", "github:issue:1#c0"),
				pyjson.F("url", "https://github.com/example/issues/1"),
				pyjson.F("title", "Docker upload permission failure"),
				pyjson.F("text", "Docker upload permission denied storage UID 1001"),
			),
			pyjson.NewObjectFrom(
				pyjson.F("doc_id", "github:issue:1#c1"),
				pyjson.F("url", "https://github.com/example/issues/1"),
				pyjson.F("title", "Docker upload permission failure"),
				pyjson.F("text", "Outline requires storage ownership and UID 1001"),
			),
			pyjson.NewObjectFrom(
				pyjson.F("doc_id", "github:issue:2#c0"),
				pyjson.F("url", "https://github.com/example/issues/2"),
				pyjson.F("title", "unrelated"),
				pyjson.F("text", "Docker storage"),
			),
		},
	}

	got := kb.AssessEvidence(result)
	if got.KeywordHitCount != 2 {
		t.Fatalf("two documents should remain two ranked candidates: %+v", got)
	}
	if len(got.MatchedQueryTerms) != 10 || got.BM25Coverage != 1 {
		t.Fatalf("evidence must cover all chunks of the first document: %+v", got)
	}
}

func TestAssessEvidenceUsesAllIndexedChunksOfFirstDocument(t *testing.T) {
	result := &kb.SearchResult{
		QueryTerms: []string{"mysql", "prepared", "transaction", "rollback", "startup"},
		KeywordHits: []*pyjson.Object{pyjson.NewObjectFrom(
			pyjson.F("doc_id", "github:issue:779#c0"),
			pyjson.F("url", "https://github.com/mysql/mysql-server/issues/779"),
			pyjson.F("title", "Asynchronous rollback"),
			pyjson.F("text", "mysql prepared transaction"),
		)},
		EvidenceText: func(url string) ([]string, error) {
			if url != "https://github.com/mysql/mysql-server/issues/779" {
				t.Fatalf("unexpected evidence URL: %q", url)
			}
			return []string{"recovery", "the recovered transaction must roll back during startup"}, nil
		},
	}

	got := kb.AssessEvidence(result)
	if got.BM25Coverage != 1 || len(got.UnmatchedQueryTerms) != 0 {
		t.Fatalf("evidence must aggregate all indexed chunks of the first document: %+v", got)
	}
}

func TestAssessEvidenceProviderFailureUsesReturnedChunks(t *testing.T) {
	result := &kb.SearchResult{
		QueryTerms: []string{"mysql", "prepared", "transaction"},
		KeywordHits: []*pyjson.Object{pyjson.NewObjectFrom(
			pyjson.F("url", "https://github.com/example/issues/1"),
			pyjson.F("title", "mysql prepared transaction"),
			pyjson.F("text", ""),
		)},
		EvidenceText: func(string) ([]string, error) {
			return nil, assertAnError{}
		},
	}

	got := kb.AssessEvidence(result)
	if got.BM25Coverage != 1 {
		t.Fatalf("provider failure should preserve the returned hit: %+v", got)
	}
}

type assertAnError struct{}

func (assertAnError) Error() string { return "read failed" }

func TestShouldWithholdHitsOnlyForWeakAnyTerms(t *testing.T) {
	hit := func(text string) []*pyjson.Object {
		return []*pyjson.Object{pyjson.NewObjectFrom(
			pyjson.F("doc_id", "github:issue:1"),
			pyjson.F("url", "https://github.com/example/issues/1"),
			pyjson.F("title", "candidate"),
			pyjson.F("text", text),
		)}
	}
	tests := []struct {
		name     string
		result   *kb.SearchResult
		withhold bool
	}{
		{
			name: "weak OR candidate",
			result: &kb.SearchResult{
				QueryTerms:  []string{"jenkins", "kubernetes", "pvc", "permission", "denied"},
				KeywordHits: hit("kubernetes permission denied"),
				MatchMode:   kb.SearchMatchAnyTerms,
			},
			withhold: true,
		},
		{
			name: "strong OR candidate",
			result: &kb.SearchResult{
				QueryTerms:  []string{"docker", "compose", "service", "image"},
				KeywordHits: hit("docker compose service image"),
				MatchMode:   kb.SearchMatchAnyTerms,
			},
			withhold: false,
		},
		{
			name: "answerable OR candidate tolerates one content miss",
			result: &kb.SearchResult{
				QueryTerms: []string{
					"Outline", "Docker", "upload", "permission", "denied",
					"requires", "storage", "ownership", "UID",
				},
				KeywordHits: hit("Outline Docker upload permission denied storage ownership UID"),
				MatchMode:   kb.SearchMatchAnyTerms,
			},
			withhold: false,
		},
		{
			name: "two content misses remain weak",
			result: &kb.SearchResult{
				QueryTerms:  []string{"jellyfin", "intel", "qsv", "decode", "libva", "driver", "major", "version"},
				KeywordHits: hit("jellyfin intel qsv libva major version"),
				MatchMode:   kb.SearchMatchAnyTerms,
			},
			withhold: true,
		},
		{
			name: "strict AND candidate",
			result: &kb.SearchResult{
				QueryTerms:  []string{"docker"},
				KeywordHits: hit("docker"),
				MatchMode:   kb.SearchMatchAllTerms,
			},
			withhold: false,
		},
		{
			name: "no keyword hit",
			result: &kb.SearchResult{
				QueryTerms: []string{"docker", "compose"},
				MatchMode:  kb.SearchMatchAllTerms,
			},
			withhold: false,
		},
		{name: "nil result", result: nil, withhold: false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := kb.ShouldWithholdHits(test.result); got != test.withhold {
				t.Fatalf("ShouldWithholdHits()=%t want %t: %+v", got, test.withhold, test.result)
			}
		})
	}
}

func TestShouldWithholdHitsKeepsExactHTTPStatusEvidence(t *testing.T) {
	result := &kb.SearchResult{
		QueryTerms: []string{
			"Jenkins", "Docker", "prefix", "configuration", "returns",
			"HTTP", "ERROR", "404", "behind", "reverse", "proxy", "path",
		},
		KeywordHits: []*pyjson.Object{pyjson.NewObjectFrom(
			pyjson.F("doc_id", "github:issue:2636"),
			pyjson.F("url", "https://github.com/jenkinsci/docker/issues/2636"),
			pyjson.F("title", "Jenkins prefix doesn't work (HTTP ERROR 404)"),
			pyjson.F("text", "Jenkins Docker prefix configuration behind a reverse proxy path"),
		)},
		MatchMode: kb.SearchMatchAnyTerms,
	}
	if kb.ShouldWithholdHits(result) {
		t.Fatalf("exact HTTP status evidence should remain visible: %+v", kb.AssessEvidence(result))
	}
}

func TestExactHTTPStatusExceptionRequiresStatusAndAnotherTerm(t *testing.T) {
	result := &kb.SearchResult{
		QueryTerms: []string{"HTTP", "ERROR", "404", "Jenkins", "proxy", "prefix", "configuration", "path"},
		KeywordHits: []*pyjson.Object{pyjson.NewObjectFrom(
			pyjson.F("doc_id", "github:issue:404"),
			pyjson.F("url", "https://github.com/example/issues/404"),
			pyjson.F("title", "HTTP ERROR 404"),
			pyjson.F("text", "HTTP ERROR 404 unrelated"),
		)},
		MatchMode: kb.SearchMatchAnyTerms,
	}
	if coverage := kb.AssessEvidence(result).BM25Coverage; coverage > 0.4 {
		t.Fatalf("fixture needs a low-coverage match: %.4f", coverage)
	}
	if !kb.ShouldWithholdHits(result) {
		t.Fatal("a status alone must not bypass the evidence gate")
	}
}

func TestTokenCoveredCountsRunesNotUTF8Bytes(t *testing.T) {
	result := &kb.SearchResult{
		QueryTerms: []string{"端口"},
		KeywordHits: []*pyjson.Object{pyjson.NewObjectFrom(
			pyjson.F("doc_id", "github:issue:1"),
			pyjson.F("url", "https://github.com/example/issues/1"),
			pyjson.F("title", "端口冲突"),
			pyjson.F("text", ""),
		)},
	}
	got := kb.AssessEvidence(result)
	if len(got.MatchedQueryTerms) != 1 || got.BM25Coverage != 1 {
		t.Fatalf("两个汉字的短词应算精确覆盖：%+v", got)
	}
}

func TestMorphologicalVariantCoversInflectionsWithoutDigits(t *testing.T) {
	tests := []struct {
		term      string
		candidate string
		want      bool
	}{
		{term: "distributed", candidate: "distribution", want: true},
		{term: "denied", candidate: "denial", want: true},
		{term: "received", candidate: "receiver", want: true},
		{term: "hardware", candidate: "hardware", want: true},
		{term: "bind", candidate: "binding", want: true},
		{term: "receives", candidate: "receive", want: true},
		{term: "permissions", candidate: "permission", want: true},
		{term: "coordinates", candidate: "coordinate", want: true},
		{term: "receives", candidate: "received", want: true},
		{term: "logs", candidate: "log", want: true},
		{term: "v2.11.7", candidate: "v2.11", want: false},
	}
	for _, test := range tests {
		result := &kb.SearchResult{
			QueryTerms: []string{test.term},
			KeywordHits: []*pyjson.Object{pyjson.NewObjectFrom(
				pyjson.F("url", "https://github.com/example/issues/1"),
				pyjson.F("title", test.candidate),
				pyjson.F("text", ""),
			)},
		}
		got := kb.AssessEvidence(result)
		if (got.BM25Coverage == 1) != test.want {
			t.Fatalf("term %q vs %q: coverage=%v want covered=%t",
				test.term, test.candidate, got.BM25Coverage, test.want)
		}
	}
}

func TestEvidenceCoverageRejectsSubstringCollisions(t *testing.T) {
	tests := []struct {
		term      string
		candidate string
		want      bool
	}{
		{term: "read", candidate: "thread", want: false},
		{term: "read", candidate: "ready", want: false},
		{term: "resolved", candidate: "unresolved", want: false},
		{term: "authorized", candidate: "unauthorized", want: false},
		{term: "mounted", candidate: "unmounted", want: false},
		{term: "port", candidate: "report", want: false},
		{term: "test", candidate: "contest", want: false},
		{term: "path", candidate: "sympathy", want: false},
		{term: "database", candidate: "metadata", want: false},
		{term: "receiver", candidate: "perceiver", want: false},
		{term: "mount", candidate: "amount", want: false},
		{term: "false", candidate: "falsehood", want: false},
		{term: "read", candidate: "reader", want: false},
		{term: "flow", candidate: "flower", want: false},
		{term: "permission", candidate: "permissions", want: true},
		{term: "distribution", candidate: "redistribution", want: false},
		{term: "denial", candidate: "undenial", want: false},
		{term: "sing", candidate: "s", want: false},
	}
	for _, test := range tests {
		result := &kb.SearchResult{
			QueryTerms: []string{test.term},
			KeywordHits: []*pyjson.Object{pyjson.NewObjectFrom(
				pyjson.F("url", "https://github.com/example/issues/1"),
				pyjson.F("title", test.candidate),
				pyjson.F("text", ""),
			)},
		}
		got := kb.AssessEvidence(result)
		if (got.BM25Coverage == 1) != test.want {
			t.Fatalf("term %q vs %q: coverage=%v want covered=%t",
				test.term, test.candidate, got.BM25Coverage, test.want)
		}
	}
}

func TestEvidenceCoverageKeepsCJKSubstringMatching(t *testing.T) {
	result := &kb.SearchResult{
		QueryTerms: []string{"端口"},
		KeywordHits: []*pyjson.Object{pyjson.NewObjectFrom(
			pyjson.F("url", "https://github.com/example/issues/1"),
			pyjson.F("title", "端口冲突"),
			pyjson.F("text", ""),
		)},
	}
	got := kb.AssessEvidence(result)
	if got.BM25Coverage != 1 {
		t.Fatalf("Chinese compounds should retain substring coverage: %+v", got)
	}
}

func TestEvidenceCoverageRequiresExactIdentifiersAndVersions(t *testing.T) {
	tests := []struct {
		term      string
		candidate string
		want      bool
	}{
		{term: "sshd_session_t", candidate: "sshd_session_t", want: true},
		{term: "sshd_session_t", candidate: "x_sshd_session_t", want: false},
		{term: "v2.11.7", candidate: "v2.11.7", want: true},
		{term: "v2.11.7", candidate: "vv2.11.7", want: false},
		{term: "404", candidate: "404", want: true},
		{term: "404", candidate: "4040", want: false},
	}
	for _, test := range tests {
		result := &kb.SearchResult{
			QueryTerms: []string{test.term},
			KeywordHits: []*pyjson.Object{pyjson.NewObjectFrom(
				pyjson.F("url", "https://github.com/example/issues/1"),
				pyjson.F("title", test.candidate),
				pyjson.F("text", ""),
			)},
		}
		got := kb.AssessEvidence(result)
		if (got.BM25Coverage == 1) != test.want {
			t.Fatalf("term %q vs %q: coverage=%v want covered=%t",
				test.term, test.candidate, got.BM25Coverage, test.want)
		}
	}
}
