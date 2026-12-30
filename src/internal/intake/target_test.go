package intake_test

import (
	"testing"

	"deployfix/src/internal/intake"
)

func TestExtractCloneTargetUsesExplicitDirectoryOnly(t *testing.T) {
	cases := []struct {
		text string
		want string
	}{
		{"仓库地址：https://github.com/a/b\n目标目录：D:\\fresh\\Hello-World", `D:\fresh\Hello-World`},
		{"clone into /opt/apps/fresh", "/opt/apps/fresh"},
		{"deploy this repository", ""},
		{"联系我：D:\\notes\\todo.txt", ""},
	}
	for _, tc := range cases {
		if got := intake.ExtractCloneTarget(tc.text); got != tc.want {
			t.Errorf("ExtractCloneTarget(%q) = %q，期望 %q", tc.text, got, tc.want)
		}
	}
}
