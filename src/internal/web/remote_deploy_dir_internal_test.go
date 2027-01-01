package web

import (
	"os"
	"path/filepath"
	"testing"
)

// A plain "deploy <gitee url>" used to leave the staging dir empty and the
// Jiuwen start failed with "项目路径不能为空". The landing dir must default to
// the same workspace/<repo> naming convention the ask confirm card prefills.
func TestDefaultRemoteDeployDirUsesWorkspaceRepoName(t *testing.T) {
	home, _ := os.UserHomeDir()
	for _, raw := range []string{
		"https://gitee.com/mirrors/Flask.git",
		"https://gitee.com/mirrors/Flask",
		"https://gitee.com/mirrors/Flask/",
		"git@gitee.com:mirrors/Flask.git",
	} {
		got := defaultRemoteDeployDir(raw)
		want := filepath.Join(home, "deployfix-workspace", "Flask")
		if got != want {
			t.Fatalf("defaultRemoteDeployDir(%q)=%q want %q", raw, got, want)
		}
	}
}
