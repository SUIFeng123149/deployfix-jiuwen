package sandbox

import (
	"os"
	"path/filepath"
	"testing"
)

func TestProjectDeployScriptIsRecognizedWithoutBroadeningT2(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "deploy.sh"),
		[]byte("exit 0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	analysis, err := AnalyzeCommandRoots(
		AnalyzerDeps{Platform: func() string { return "windows" }},
		[]string{"sh", "deploy.sh"}, []string{root})
	if err != nil {
		t.Fatal(err)
	}
	if analysis.Tier != 0 || analysis.Danger {
		t.Fatalf("project deploy script must be classified for narrow approval: %+v", analysis)
	}
	for _, text := range []string{"sh deploy.sh", "sh 'deploy.sh'"} {
		analysis, err = AnalyzeCommandRoots(
			AnalyzerDeps{Platform: func() string { return "windows" }},
			text, []string{root})
		if err != nil {
			t.Fatal(err)
		}
		if analysis.Tier != 0 || analysis.Danger {
			t.Errorf("quoted project script must stay project-local: %q %+v",
				text, analysis)
		}
	}
	analysis, err = AnalyzeCommandRoots(
		AnalyzerDeps{Platform: func() string { return "windows" }},
		[]string{"sh", "deploy.sh"}, []string{root})
	if err != nil {
		t.Fatal(err)
	}
	resolved := RebindResolvedArgv(analysis, []string{
		`C:\Program Files\Git\usr\bin\sh.exe`, "deploy.sh"})
	if resolved.Tier != 0 || resolved.Danger ||
		resolved.Reason != "项目内 deploy.sh 脚本执行" {
		t.Fatalf("Windows shell resolution widened the project deploy script: %+v", resolved)
	}
	for _, command := range [][]string{
		{"sh", "deploy.sh", "extra"},
		{"bash", "-c", "sh deploy.sh"},
		{"sh", "../deploy.sh"},
	} {
		analysis, err = AnalyzeCommandRoots(
			AnalyzerDeps{Platform: func() string { return "windows" }},
			command, []string{root})
		if err != nil {
			t.Fatal(err)
		}
		if analysis.Tier == 0 {
			t.Errorf("unreviewed form became T0: %v", command)
			continue
		}
		resolved = RebindResolvedArgv(analysis, append(
			[]string{`C:\Program Files\Git\usr\bin\sh.exe`}, command[1:]...))
		if resolved.Tier == 0 {
			t.Errorf("resolved unreviewed form became T0: %v", command)
		}
	}
}

