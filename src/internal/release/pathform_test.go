package release_test

import (
	"os"
	"path/filepath"
	"testing"

	"deployfix/src/internal/release"
)

// Windows 真机验收抓出来的那两处缺陷的**回归判据**（P4 第十一块 · E 轨）。
//
// 它们为什么在 Linux 上也能钉住：
//
//	① 「算相对路径」那一处旧实现做的是**原始字符串前缀匹配**。Windows 上
//	   `FindArtifactExe` 回 posix 形态、调用方给宿主形态 ⇒ 必然算不出来（那是真机红的病因）；
//	   Linux 上没有形态差，但**同一族的缺陷**是"两个等价写法必须都认"——
//	   用 `./` / `//` 这类等价写法就能在 Linux 上钉住同一条判据（`hostpath.Str` 归一它们）。
//	② `Move` 的退化支（`os.Rename` 失败时）旧实现是 `os.ReadFile(source)` ——
//	   对**目录**必然失败。Linux 上可以用"目标已存在且非空"让 `os.Rename` 真的失败
//	   （`ENOTEMPTY`），从而真跑到退化支。
//
// 两条都是**本轮新写/新碰**的代码路径 ⇒ 属于"这一处缺陷如果漏了，是这次改动引入的吗？"
// 那个判据问句的"是"。

// ① 等价路径形态：`PrepareDeferredApply` 的 `staging` / `exe` 写法不同（`./`、`//`）
// 也必须走通，并且写出来的 `.cmd` 正文**逐字节**等于 `DeferredScriptText(<宿主相对路径>)`。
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

	// **病形态**：staging 写成 `<home>/./stage//` 这种等价但**字面不同**的写法
	// （Windows 上对应的就是 posix vs 宿主分隔符）。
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

// ② `Move` 的退化支必须能搬**目录**（`os.Rename` 因"目标非空"失败时）。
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
	// 目标**已存在且非空** ⇒ `os.Rename` 在两侧都失败（POSIX `ENOTEMPTY` / Windows 直接拒）
	// ⇒ 真的走到"复制 + 删源"那一支。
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
