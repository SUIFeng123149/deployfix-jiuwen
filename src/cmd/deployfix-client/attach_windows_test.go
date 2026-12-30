//go:build clientgui && windows

package main

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestNeedsConsole(t *testing.T) {
	tests := []struct {
		argv []string
		want bool
	}{
		{[]string{"version"}, true},
		{[]string{"agent"}, true},
		{[]string{`C:\Apps\DeployFix-Jiuwen\app\DeployFix\DeployFix.exe`, "version"}, true},
		{[]string{"--url-only"}, false},
		{[]string{"--port=19188"}, false},
		{[]string{"--port", "19188"}, false},
		{[]string{"--port", "0"}, true},
		{nil, false},
	}
	for _, test := range tests {
		if got := needsConsole(test.argv); got != test.want {
			t.Errorf("needsConsole(%q) = %v, want %v", test.argv, got, test.want)
		}
	}
}

func TestConsoleAttachedRespectsRelaunchMarker(t *testing.T) {
	t.Setenv("DEPLOYFIX_CLIENT_GUI_RELAUNCH", "1")
	args := []string{`C:\Apps\DeployFix-Jiuwen\app\DeployFix\DeployFix.exe`, "version"}
	if got := executableArg(args); got != args[0] {
		t.Fatalf("executableArg(%q) = %q, want %q", args, got, args[0])
	}
}

func TestExecutableArgUsesRunningExecutableForConsoleCommand(t *testing.T) {
	got := executableArg([]string{"version"})
	if !filepath.IsAbs(got) {
		t.Fatalf("executableArg(version) = %q, want absolute current executable", got)
	}
}

// PowerShell/Go may pass the installed executable as argv[0]. Forward only the
// actual command word, otherwise the relaunched client sees a path in place of
// "engine" or "version".
func TestRelaunchExeArgvDropsLeadingExecutable(t *testing.T) {
	osArgs := []string{`C:\Apps\DeployFix-Jiuwen\app\DeployFix\DeployFix.exe`,
		`C:\Apps\DeployFix-Jiuwen\app\DeployFix\DeployFix.exe`,
		"engine", "serve", "127.0.0.1", "8988"}
	if got := strings.Join(consoleCommandArgs(osArgs), " "); got != "engine serve 127.0.0.1 8988" {
		t.Fatalf("relaunched argv = %q", got)
	}
}
