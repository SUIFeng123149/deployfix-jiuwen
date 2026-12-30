package sandbox_test

import (
	"testing"

	"deployfix/src/internal/sandbox"
)

func TestGitDirectoryReadOnlyCommandsStayInsideReviewedRoot(t *testing.T) {
	deps := sandbox.AnalyzerDeps{
		Platform: func() string { return "windows" },
	}
	root := `D:\deployfix-jiuwen\examples\failing-script`
	analysis, err := sandbox.AnalyzeCommandRoots(deps,
		[]string{"git", "-C", root, "status", "--porcelain"}, []string{root})
	if err != nil || analysis.Tier != 0 || analysis.Danger {
		t.Fatalf("project-local git status must stay T0: analysis=%+v err=%v", analysis, err)
	}
	outside, err := sandbox.AnalyzeCommandRoots(deps,
		[]string{"git", "-C", `D:\outside\project`, "status", "--porcelain"}, []string{root})
	if err != nil || outside.Tier < 2 {
		t.Fatalf("git in an outside directory must remain T2+: analysis=%+v err=%v", outside, err)
	}
	reset, err := sandbox.AnalyzeCommandRoots(deps,
		[]string{"git", "-C", root, "reset", "--hard"}, []string{root})
	if err != nil || reset.Tier < 2 {
		t.Fatalf("mutating git reset must not be treated as a read-only query: analysis=%+v err=%v", reset, err)
	}
	setup, err := sandbox.AnalyzeCommandRoots(deps,
		[]string{"git", "-C", root, "config", "core.quotepath", "false"}, []string{root})
	if err != nil || setup.Tier < 1 {
		t.Fatalf("mutating git config must not be treated as a read-only query: analysis=%+v err=%v", setup, err)
	}
}
