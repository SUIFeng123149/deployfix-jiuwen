package kb

import (
	"encoding/json"
	"math"
	"reflect"
	"testing"

	"deployfix/src/internal/pyjson"
)

func resolutionHit(docID string, score any, text string) *pyjson.Object {
	return pyjson.NewObjectFrom(
		pyjson.F("doc_id", docID),
		pyjson.F("title", docID),
		pyjson.F("url", "https://example.invalid/"+docID),
		pyjson.F("text", text),
		pyjson.F("score", score),
	)
}

func retrievalHitIDs(hits []*pyjson.Object) []string {
	out := make([]string, 0, len(hits))
	for _, hit := range hits {
		if hit == nil {
			out = append(out, "<nil>")
			continue
		}
		value, _ := hit.Get("doc_id")
		docID, _ := value.(string)
		out = append(out, docID)
	}
	return out
}

func TestResolutionMarkerRequiresExplicitLanguageInComments(t *testing.T) {
	tests := []struct {
		name string
		text string
		want bool
	}{
		{
			name: "generic comments",
			text: "compose fails\n\n[GitHub Issue comments]\nI have the same problem",
			want: false,
		},
		{
			name: "body resolution only",
			text: "fixed by restarting the daemon\n\n[GitHub Issue comments]\nstill observing",
			want: false,
		},
		{
			name: "suffix false positive",
			text: "error\n\n[GitHub Issue comments]\nunfixed and unresolved",
			want: false,
		},
		{
			name: "not fixed",
			text: "error\n\n[GitHub Issue comments]\nnot fixed after restarting",
			want: false,
		},
		{
			name: "not resolved",
			text: "error\n\n[GitHub Issue comments]\nnot resolved by the latest patch",
			want: false,
		},
		{
			name: "Chinese not repaired",
			text: "error\n\n[GitHub Issue comments]\n重启后未修复",
			want: false,
		},
		{
			name: "Chinese not resolved",
			text: "error\n\n[GitHub Issue comments]\n升级后未解决",
			want: false,
		},
		{
			name: "fixed phrase",
			text: "error\n\n[GitHub Issue comments]\nFixed by settings ports to stable values.",
			want: true,
		},
		{
			name: "resolved word",
			text: "error\n\n[GitHub Issue comments]\nResolved after restarting the service.",
			want: true,
		},
		{
			name: "workaround",
			text: "error\n\n[GitHub Issue comments]\nWorkaround: pin the older image tag.",
			want: true,
		},
		{
			name: "upgrade to",
			text: "error\n\n[GitHub Issue comments]\nUpgrade to 2.5.1 or newer.",
			want: true,
		},
		{
			name: "negation followed by another resolution marker",
			text: "error\n\n[GitHub Issue comments]\nnot fixed; upgrade to 2.5.1",
			want: true,
		},
		{
			name: "Chinese repaired",
			text: "error\n\n[GitHub Issue comments]\n修复方式是清理旧的挂载目录。",
			want: true,
		},
		{
			name: "Chinese resolved",
			text: "error\n\n[GitHub Issue comments]\n重启后已解决。",
			want: true,
		},
		{
			name: "Chinese bypass",
			text: "error\n\n[GitHub Issue comments]\n可以绕过这个问题，改用本地缓存。",
			want: true,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := containsResolutionMarker(test.text); got != test.want {
				t.Fatalf("containsResolutionMarker()=%t want %t for %q", got, test.want, test.text)
			}
		})
	}
}

func TestResolutionPreferResolvedTiesEqualScoreMovesResolvedFirstStably(t *testing.T) {
	unresolvedA := resolutionHit("unresolved-a", 0.01, "failure\n\n[GitHub Issue comments]\nsame failure")
	resolved := resolutionHit("resolved", 0.01, "failure\n\n[GitHub Issue comments]\nfixed by changing the port")
	unresolvedB := resolutionHit("unresolved-b", 0.01, "failure\n\n[GitHub Issue comments]\nstill broken")
	input := []*pyjson.Object{unresolvedA, resolved, unresolvedB}

	got := preferResolvedTies(input)
	if want := []string{"resolved", "unresolved-a", "unresolved-b"}; !reflect.DeepEqual(retrievalHitIDs(got), want) {
		t.Fatalf("equal-score order = %v want %v", retrievalHitIDs(got), want)
	}
	if want := []string{"unresolved-a", "resolved", "unresolved-b"}; !reflect.DeepEqual(retrievalHitIDs(input), want) {
		t.Fatalf("helper mutated input order: got %v want %v", retrievalHitIDs(input), want)
	}
	if input[1] != resolved || got[0] != resolved {
		t.Fatal("helper must retain object identity, not clone corpus objects")
	}
}

func TestResolutionPreferResolvedTiesNearlyEqualMovesResolvedFirst(t *testing.T) {
	stronger := resolutionHit("stronger", 0.051, "failure\n\n[GitHub Issue comments]\nstill broken")
	resolved := resolutionHit("resolved", 0.050, "failure\n\n[GitHub Issue comments]\nfixed by changing the port")

	got := preferResolvedTies([]*pyjson.Object{stronger, resolved})
	if want := []string{"resolved", "stronger"}; !reflect.DeepEqual(retrievalHitIDs(got), want) {
		t.Fatalf("nearly equal order = %v want %v", retrievalHitIDs(got), want)
	}
}

func TestResolutionPreferResolvedTiesKeepsMateriallyStrongerHitFirst(t *testing.T) {
	stronger := resolutionHit("stronger", 0.120, "exact body match\n\n[GitHub Issue comments]\nstill broken")
	resolved := resolutionHit("resolved", 0.010, "loose match\n\n[GitHub Issue comments]\nfixed by changing the port")

	got := preferResolvedTies([]*pyjson.Object{stronger, resolved})
	if want := []string{"stronger", "resolved"}; !reflect.DeepEqual(retrievalHitIDs(got), want) {
		t.Fatalf("material score gap must keep original order: got %v want %v", retrievalHitIDs(got), want)
	}
}

func TestResolutionPreferResolvedTiesOnlyMovesAcrossOneAdjacentNearTie(t *testing.T) {
	higherUnresolvedA := resolutionHit("higher-unresolved-a", 0.0500,
		"[GitHub Issue comments]\nstill broken")
	higherUnresolvedB := resolutionHit("higher-unresolved-b", 0.0495,
		"[GitHub Issue comments]\nno resolution yet")
	resolved := resolutionHit("resolved", 0.0491,
		"[GitHub Issue comments]\nfixed by changing the port")
	lowerUnresolved := resolutionHit("lower-unresolved", 0.0487,
		"[GitHub Issue comments]\nsame error remains")

	got := preferResolvedTies([]*pyjson.Object{
		higherUnresolvedA,
		higherUnresolvedB,
		resolved,
		lowerUnresolved,
	})
	if want := []string{
		"higher-unresolved-a",
		"resolved",
		"higher-unresolved-b",
		"lower-unresolved",
	}; !reflect.DeepEqual(retrievalHitIDs(got), want) {
		t.Fatalf("adjacent near-tie order = %v want %v; resolved must not leapfrog multiple hits",
			retrievalHitIDs(got), want)
	}
}

func TestResolutionTieToleranceBoundaryUsesRelativeScoreMagnitude(t *testing.T) {
	tests := []struct {
		name     string
		stronger float64
		resolved float64
		want     []string
	}{
		{
			name: "inside two percent", stronger: 0.051, resolved: 0.050,
			want: []string{"resolved", "stronger"},
		},
		{
			name: "outside two percent", stronger: 0.0515, resolved: 0.050,
			want: []string{"stronger", "resolved"},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			stronger := resolutionHit("stronger", test.stronger,
				"[GitHub Issue comments]\nstill broken")
			resolved := resolutionHit("resolved", test.resolved,
				"[GitHub Issue comments]\nfixed")
			got := preferResolvedTies([]*pyjson.Object{stronger, resolved})
			if !reflect.DeepEqual(retrievalHitIDs(got), test.want) {
				t.Fatalf("boundary order = %v want %v", retrievalHitIDs(got), test.want)
			}
		})
	}
}

func TestResolutionPreferResolvedTiesZeroScoresRemainStable(t *testing.T) {
	plain := resolutionHit("plain", 0.0, "ordinary")
	resolved := resolutionHit("resolved", 0.0, "[GitHub Issue comments]\nfixed")
	got := preferResolvedTies([]*pyjson.Object{plain, resolved})
	if want := []string{"plain", "resolved"}; !reflect.DeepEqual(retrievalHitIDs(got), want) {
		t.Fatalf("zero-score order = %v want %v", retrievalHitIDs(got), want)
	}
}

func TestResolutionPreferResolvedTiesGenericCommentsDoNotRise(t *testing.T) {
	plain := resolutionHit("plain", 0.01, "failure without comments")
	commented := resolutionHit("commented", 0.01, "failure\n\n[GitHub Issue comments]\nsame problem here")

	got := preferResolvedTies([]*pyjson.Object{plain, commented})
	if want := []string{"plain", "commented"}; !reflect.DeepEqual(retrievalHitIDs(got), want) {
		t.Fatalf("generic comment changed order: got %v want %v", retrievalHitIDs(got), want)
	}
}

func TestResolutionPreferResolvedTiesStableWhenBothOrNeitherResolved(t *testing.T) {
	tests := []struct {
		name string
		hits []*pyjson.Object
	}{
		{
			name: "both resolved",
			hits: []*pyjson.Object{
				resolutionHit("resolved-a", 0.01, "[GitHub Issue comments]\nfixed"),
				resolutionHit("resolved-b", 0.01, "[GitHub Issue comments]\nresolved"),
			},
		},
		{
			name: "neither resolved",
			hits: []*pyjson.Object{
				resolutionHit("plain-a", 0.01, "ordinary evidence"),
				resolutionHit("plain-b", 0.01, "ordinary evidence too"),
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			want := retrievalHitIDs(test.hits)
			if got := retrievalHitIDs(preferResolvedTies(test.hits)); !reflect.DeepEqual(got, want) {
				t.Fatalf("stable tie order changed: got %v want %v", got, want)
			}
		})
	}
}

func TestResolutionPreferResolvedTiesHandlesMalformedMetadataSafely(t *testing.T) {
	nilHit := (*pyjson.Object)(nil)
	missingDoc := pyjson.NewObjectFrom(pyjson.F("score", 0.07), pyjson.F("text", "ordinary"))
	badDocID := resolutionHit("bad-doc", 0.06, "[GitHub Issue comments]\nfixed")
	badDocID.Set("doc_id", int64(7))
	missingScore := resolutionHit("missing-score", 0.03, "[GitHub Issue comments]\nresolved")
	missingScore.Delete("score")
	badScoreType := resolutionHit("bad-score-type", true, "[GitHub Issue comments]\nworkaround")
	badText := resolutionHit("bad-text", 0.04, "[GitHub Issue comments]\nfixed")
	badText.Set("text", int64(7))
	valid := resolutionHit("valid", 0.02, "[GitHub Issue comments]\nfixed")

	input := []*pyjson.Object{
		nilHit,
		missingDoc,
		badDocID,
		missingScore,
		badScoreType,
		badText,
		valid,
	}
	copyBefore := append([]*pyjson.Object(nil), input...)

	got := preferResolvedTies(input)
	if len(got) != len(input) {
		t.Fatalf("all hits must be preserved: got %d want %d", len(got), len(input))
	}
	for index := range copyBefore {
		if got[index] != copyBefore[index] {
			t.Fatalf("malformed metadata must not change stable input order at %d", index)
		}
	}
	if !reflect.DeepEqual(input, copyBefore) {
		t.Fatal("helper mutated its input")
	}
}

func TestResolutionPreferResolvedTiesAcceptsFiniteNumericScoreForms(t *testing.T) {
	tests := []struct {
		name  string
		score any
	}{
		{name: "float32", score: float32(0.05)},
		{name: "int", score: int(1)},
		{name: "int64", score: int64(1)},
		{name: "json number", score: json.Number("0.05")},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			plain := resolutionHit("plain", test.score, "ordinary")
			resolved := resolutionHit("resolved", test.score, "[GitHub Issue comments]\nfixed")
			got := preferResolvedTies([]*pyjson.Object{plain, resolved})
			if want := []string{"resolved", "plain"}; !reflect.DeepEqual(retrievalHitIDs(got), want) {
				t.Fatalf("numeric score form order = %v want %v", retrievalHitIDs(got), want)
			}
		})
	}
}

func TestResolutionPreferResolvedTiesRejectsNonFiniteAndInvalidNumericScores(t *testing.T) {
	tests := []struct {
		name  string
		score any
	}{
		{name: "NaN", score: math.NaN()},
		{name: "positive infinity", score: math.Inf(1)},
		{name: "negative infinity", score: math.Inf(-1)},
		{name: "invalid json number", score: json.Number("not-a-number")},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			plain := resolutionHit("plain", test.score, "ordinary")
			resolved := resolutionHit("resolved", test.score, "[GitHub Issue comments]\nfixed")
			got := preferResolvedTies([]*pyjson.Object{plain, resolved})
			if want := []string{"plain", "resolved"}; !reflect.DeepEqual(retrievalHitIDs(got), want) {
				t.Fatalf("invalid score order = %v want %v", retrievalHitIDs(got), want)
			}
		})
	}
}
