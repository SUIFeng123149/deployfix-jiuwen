package cli_test

import (
	"errors"
	"strings"
	"testing"

	"deployfix/src/internal/cli"
	"deployfix/src/internal/kb"
)

func kbBackfillDeps(t *testing.T) cli.Deps {
	t.Helper()
	deps := kbWriteDeps(t)
	deps.KBBackfillComments = func(
		config map[string]any, req kb.IssueBackfillRequest, token string, apply bool,
	) (*kb.IssueBackfillReport, error) {
		t.Fatalf("test must replace KBBackfillComments")
		return nil, nil
	}
	return deps
}

func TestKBBackfillCommentsDefaultsToDryRun(t *testing.T) {
	deps := kbBackfillDeps(t)
	called := false
	deps.KBBackfillComments = func(
		config map[string]any, req kb.IssueBackfillRequest, token string, apply bool,
	) (*kb.IssueBackfillReport, error) {
		called = true
		if apply {
			t.Error("dry-run must not request apply")
		}
		if req.Repo != "docker/compose" || req.Limit != 7 ||
			strings.Join(req.IssueURLs, "|") !=
				"https://github.com/docker/compose/issues/2636" {
			t.Errorf("request was not mapped: %+v", req)
		}
		if token != "" {
			t.Errorf("dry-run must not read the token: %q", token)
		}
		return &kb.IssueBackfillReport{
			DryRun: true,
			Targets: []kb.IssueBackfillTarget{{
				URL:   "https://github.com/docker/compose/issues/2636",
				Title: "compose error", ChunkCount: 6,
			}},
			MaxHTTPAttempts: 2,
		}, nil
	}
	deps.KBGithubToken = func(map[string]any) string { return "github-token-sentinel" }

	code, out, errOut := runCommandForTest(t, deps,
		"kb", "backfill-comments",
		"--issue-url", "https://github.com/docker/compose/issues/2636",
		"--repo", "docker/compose", "--limit", "7", "--json")
	if code != cli.ExitOK || errOut != "" {
		t.Fatalf("dry-run failed: code=%d stderr=%q", code, errOut)
	}
	if !called {
		t.Fatal("backfill hook was not called")
	}
	for _, want := range []string{`"dry_run": true`, `"chunk_count": 6`,
		`"max_http_attempts": 2`, `"github-token-sentinel"`} {
		if strings.Contains(want, "github-token") {
			if strings.Contains(out, want) {
				t.Fatalf("JSON leaked the token: %q", out)
			}
			continue
		}
		if !strings.Contains(out, want) {
			t.Errorf("JSON output missing %s:\n%s", want, out)
		}
	}
}

func TestKBBackfillCommentsApplyPrintsPerTargetResult(t *testing.T) {
	deps := kbBackfillDeps(t)
	deps.KBGithubToken = func(map[string]any) string { return "secret-token" }
	deps.KBBackfillComments = func(
		map[string]any, kb.IssueBackfillRequest, string, bool,
	) (*kb.IssueBackfillReport, error) {
		return &kb.IssueBackfillReport{
			DryRun: false, Applied: 1, Failed: 1, MaxHTTPAttempts: 4,
			Results: []kb.IssueBackfillResult{
				{URL: "https://github.com/acme/app/issues/42", Status: "applied",
					OldChunks: 3, NewChunks: 4, HTTPAttempt: 2},
				{URL: "https://github.com/acme/app/issues/43", Status: "failed",
					OldChunks: 2, HTTPAttempt: 1,
					Details: "comments: acme/app#43 (HTTP 500)"},
			},
		}, nil
	}
	code, out, errOut := runCommandForTest(t, deps,
		"kb", "backfill-comments", "--apply")
	if code != cli.ExitBusiness || errOut != "" {
		t.Fatalf("partial failure must be visible: code=%d stderr=%q", code, errOut)
	}
	for _, want := range []string{
		"applied 1, failed 1",
		"applied https://github.com/acme/app/issues/42 (3 -> 4 chunks)",
		"failed https://github.com/acme/app/issues/43: comments: acme/app#43 (HTTP 500)",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "secret-token") {
		t.Fatalf("human output leaked the token: %q", out)
	}
}

func TestKBBackfillCommentsErrorsAndInvalidLimit(t *testing.T) {
	deps := kbBackfillDeps(t)
	deps.KBGithubToken = func(map[string]any) string { return "" }
	called := 0
	deps.KBBackfillComments = func(
		map[string]any, kb.IssueBackfillRequest, string, bool,
	) (*kb.IssueBackfillReport, error) {
		called++
		return nil, kb.ErrIssueBackfillToken
	}
	code, out, _ := runCommandForTest(t, deps, "kb", "backfill-comments", "--apply")
	if code != cli.ExitBusiness || called != 1 ||
		!strings.Contains(out, kb.ErrIssueBackfillToken.Error()) {
		t.Fatalf("apply without token: code=%d called=%d out=%q", code, called, out)
	}

	code, out, _ = runCommandForTest(t, deps, "kb", "backfill-comments", "--limit", "nope")
	if code != cli.ExitUsage || called != 1 || !strings.Contains(out, "limit") {
		t.Fatalf("invalid limit must stop before dependency calls: code=%d called=%d out=%q",
			code, called, out)
	}
	code, out, _ = runCommandForTest(t, deps, "kb", "backfill-comments", "--limit", "51")
	if code != cli.ExitUsage || called != 1 || !strings.Contains(out, "1..50") {
		t.Fatalf("limit must be bounded: code=%d called=%d out=%q", code, called, out)
	}
}

func TestKBBackfillCommentsDryRunDoesNotRequireToken(t *testing.T) {
	deps := kbBackfillDeps(t)
	deps.KBGithubToken = func(map[string]any) string { return "" }
	deps.KBBackfillComments = func(
		_ map[string]any, _ kb.IssueBackfillRequest, token string, apply bool,
	) (*kb.IssueBackfillReport, error) {
		if token != "" || apply {
			t.Errorf("dry-run must pass empty token and apply=false: token=%q apply=%v", token, apply)
		}
		return &kb.IssueBackfillReport{DryRun: true}, nil
	}
	code, out, _ := runCommandForTest(t, deps, "kb", "backfill-comments")
	if code != cli.ExitOK || !strings.Contains(out, "dry-run") ||
		strings.Contains(out, "GITHUB_TOKEN") {
		t.Fatalf("token-free dry-run failed: code=%d out=%q", code, out)
	}
}

func TestKBBackfillCommentsPreservesLoudErrors(t *testing.T) {
	deps := kbBackfillDeps(t)
	deps.KBGithubToken = func(map[string]any) string { return "secret" }
	for _, want := range []error{kb.ErrNetworkGateClosed, kb.ErrWriteGateClosed,
		kb.ErrIssueBackfillHasVectors, errors.New("malformed response")} {
		deps.KBBackfillComments = func(
			map[string]any, kb.IssueBackfillRequest, string, bool,
		) (*kb.IssueBackfillReport, error) {
			return nil, want
		}
		code, out, _ := runCommandForTest(t, deps, "kb", "backfill-comments", "--apply")
		if code != cli.ExitBusiness || !strings.Contains(out, want.Error()) {
			t.Errorf("error %q was not preserved: code=%d out=%q", want, code, out)
		}
	}
}

func TestKBBackfillCommentsAllowNewRequiresEnabledExactIssue(t *testing.T) {
	deps := kbBackfillDeps(t)
	deps.LoadConfig = func() (map[string]any, error) {
		return map[string]any{"kb": map[string]any{
			"github_repos": []any{"fedora-selinux/selinux-policy"},
		}}, nil
	}
	deps.KBGithubToken = func(map[string]any) string { return "secret" }
	deps.KBBackfillComments = func(
		_ map[string]any, req kb.IssueBackfillRequest, _ string, apply bool,
	) (*kb.IssueBackfillReport, error) {
		if !apply || !req.AllowMissing || req.Repo != "fedora-selinux/selinux-policy" ||
			len(req.IssueURLs) != 1 ||
			req.IssueURLs[0] != "https://github.com/fedora-selinux/selinux-policy/issues/3500" {
			t.Fatalf("allow-new request was not constrained: %+v apply=%t", req, apply)
		}
		return &kb.IssueBackfillReport{
			DryRun: false, Applied: 1,
			Results: []kb.IssueBackfillResult{{
				URL: req.IssueURLs[0], Status: "imported", NewChunks: 4,
			}},
		}, nil
	}
	code, out, errOut := runCommandForTest(t, deps,
		"kb", "backfill-comments", "--allow-new", "--apply",
		"--issue-url", "https://github.com/fedora-selinux/selinux-policy/issues/3500")
	if code != cli.ExitOK || errOut != "" ||
		!strings.Contains(out, "imported https://github.com/fedora-selinux/selinux-policy/issues/3500") {
		t.Fatalf("allow-new import failed: code=%d out=%q stderr=%q", code, out, errOut)
	}
}

func TestKBBackfillCommentsAllowNewRejectsUnapprovedRepository(t *testing.T) {
	deps := kbBackfillDeps(t)
	deps.LoadConfig = func() (map[string]any, error) {
		return map[string]any{"kb": map[string]any{
			"github_repos": []any{"fedora-selinux/selinux-policy"},
		}}, nil
	}
	called := false
	deps.KBBackfillComments = func(
		map[string]any, kb.IssueBackfillRequest, string, bool,
	) (*kb.IssueBackfillReport, error) {
		called = true
		return nil, nil
	}
	code, out, _ := runCommandForTest(t, deps,
		"kb", "backfill-comments", "--allow-new", "--apply",
		"--issue-url", "https://github.com/other/repo/issues/1")
	if code != cli.ExitBusiness || called ||
		!strings.Contains(out, "不在已启用来源中") {
		t.Fatalf("unapproved repository must fail before hook: code=%d called=%t out=%q",
			code, called, out)
	}
}
