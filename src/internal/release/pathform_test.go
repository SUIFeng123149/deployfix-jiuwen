package release_test

import (
	"os"
	"path/filepath"
	"testing"

	"deployfix/src/internal/release"
)

func TestPrepareDeferredApplyAcceptsEquivalentPathForms(t *testing.T) {
	home := t.TempDir()
	system := release.System(release.SystemOptions{
		GateEnv: func(name string) string {
			if name == release.EnvAllowWrite {
				return "1"
			}
			return ""
		},
	})
	root := filepath.Join(home, "root")
	stage := filepath.Join(home, "stage")
	if err := os.MkdirAll(filepath.Join(stage, "DeployFix"), 0o755); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(stage, "DeployFix", "DeployFix")
	if err := os.WriteFile(exe, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	sickStage := filepath.Join(home, ".", "stage") + string(filepath.Separator)
	script := release.PrepareDeferredApply(system, root, sickStage)
	if script == "" {
		t.Fatalf("等价写法算不出相对路径 ⇒ _prepare_deferred_apply 静默返回 None"+
			"（staging=%q exe=%q）", sickStage, exe)
	}
	body, err := os.ReadFile(script)
	if err != nil {
		t.Fatal(err)
	}
	rel, relErr := filepath.Rel(filepath.Clean(sickStage), exe)
	if relErr != nil {
		t.Fatal(relErr)
	}
	want := release.DeferredScriptText(rel)
	if string(body) != want {
		t.Errorf("`.cmd` 正文不是逐字节相同：\n got=%q\nwant=%q", string(body), want)
	}
	// 包真的搬进去了（独立复核）。
	if _, statErr := os.Stat(filepath.Join(root, ".update", "payload", "DeployFix", "DeployFix")); statErr != nil {
		t.Errorf(".update/payload 里没有搬过去的包：%v", statErr)
	}
}

func TestMoveFallsBackToDirectoryCopy(t *testing.T) {
	home := t.TempDir()
	system := release.System(release.SystemOptions{
		GateEnv: func(name string) string {
			if name == release.EnvAllowWrite {
				return "1"
			}
			return ""
		},
	})
	source := filepath.Join(home, "src")
	if err := os.MkdirAll(filepath.Join(source, "inner", "deep"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"DeployFix":                         "exe",
		"inner/note.txt":                    "note",
		filepath.Join("inner", "deep", "x"): "deep",
	} {
		if err := os.WriteFile(filepath.Join(source, filepath.FromSlash(name)),
			[]byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	target := filepath.Join(home, "dst")
	if err := os.MkdirAll(filepath.Join(target, "occupied"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target, "occupied", "keep.txt"), []byte("k"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := system.FS.Move(source, target); err != nil {
		t.Fatalf("Move 的退化支搬不动目录：%v", err)
	}
	_, sourceGone := os.Stat(source)
	if sourceGone == nil {
		t.Error("源目录还在（没删源）")
	}
	for name, body := range map[string]string{
		"DeployFix":                         "exe",
		"inner/note.txt":                    "note",
		filepath.Join("inner", "deep", "x"): "deep",
	} {
		data, err := os.ReadFile(filepath.Join(target, filepath.FromSlash(name)))
		if err != nil {
			t.Errorf("退化支没搬过去 %s：%v", name, err)
			continue
		}
		if string(data) != body {
			t.Errorf("%s 的内容不对：%q", name, string(data))
		}
	}
}
