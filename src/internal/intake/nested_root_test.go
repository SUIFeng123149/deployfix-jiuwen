package intake_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/intake"
	"deployfix/src/internal/models"
)

// writeFile 真写一个文件（自动建父目录）。
func writeFile(t *testing.T, path string, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("建目录失败：%v", err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("写文件失败：%v", err)
	}
}

// packageJSONNode 是一个最小可识别的 node 服务工程（有 start 脚本，不会被判成纯库）。
const packageJSONNode = `{"name":"ruoyi-vue3","version":"3.8.0","scripts":{"dev":"vite","start":"vite"}}`

func TestBuildProfileDescendsIntoTheOnlyWrapperDir(t *testing.T) {
	root := t.TempDir()
	repo := filepath.Join(root, "RuoYi-Vue3")
	writeFile(t, filepath.Join(repo, "package.json"), packageJSONNode)

	deps := intake.System(intake.SystemOptions{})
	profile, err := deps.BuildProfile(root, nil, nil)
	if err != nil {
		t.Fatalf("BuildProfile 不该报错：%v", err)
	}
	if profile.Root != repo {
		t.Fatalf("项目根应当下移到 %q，实际 %q（形态=%q stacks=%v）",
			repo, profile.Root, profile.DeployMethod, profile.Stacks)
	}
	if profile.DeployMethod != "local" {
		t.Errorf("下移后形态应当是 local，实际 %q", profile.DeployMethod)
	}
	if profile.Stack != "node" {
		t.Errorf("下移后技术栈应当是 node，实际 %q（%v）", profile.Stack, profile.Stacks)
	}
	found := false
	for _, item := range profile.Warnings {
		if strings.Contains(item, "RuoYi-Vue3") && strings.Contains(item, "作为项目根") {
			found = true
		}
	}
	if !found {
		t.Errorf("应当有一条说明「根下移」的告警，实际：%v", profile.Warnings)
	}
	for _, item := range profile.Warnings {
		if item == intake.WarnEmptyDir || item == intake.WarnEmptyUnknown {
			t.Errorf("下移之后不该还挂着「%s」：%v", item, profile.Warnings)
		}
	}
}

func TestBuildProfileKeepsRootWhenTheRootItselfIsAProject(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "package.json"), packageJSONNode)
	// 同时也放一个子目录，确保"只看恰好一个条目"不是唯一拦路的原因。
	if err := os.MkdirAll(filepath.Join(root, "notes"), 0o755); err != nil {
		t.Fatalf("建目录失败：%v", err)
	}
	deps := intake.System(intake.SystemOptions{})
	profile, err := deps.BuildProfile(root, nil, nil)
	if err != nil {
		t.Fatalf("BuildProfile 不该报错：%v", err)
	}
	if profile.Root != root {
		t.Fatalf("根上已经是项目，不该下移：got %q want %q", profile.Root, root)
	}
}

func TestBuildProfileDoesNotDescendIntoAnEmptyWrapper(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "RuoYi-Vue3"), 0o755); err != nil {
		t.Fatalf("建目录失败：%v", err)
	}
	deps := intake.System(intake.SystemOptions{})
	profile, err := deps.BuildProfile(root, nil, nil)
	if err != nil {
		t.Fatalf("BuildProfile 不该报错：%v", err)
	}
	if profile.Root != root {
		t.Fatalf("空子目录不该被当成项目根：got %q want %q", profile.Root, root)
	}
	for _, item := range profile.Warnings {
		if strings.Contains(item, "作为项目根") {
			t.Errorf("没下移就不该说下移了：%v", profile.Warnings)
		}
	}
}

func TestBuildProfileDoesNotDescendWhenThereAreTwoEntries(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "RuoYi-Vue3", "package.json"), packageJSONNode)
	writeFile(t, filepath.Join(root, "Notes", "readme.txt"), "hello")
	deps := intake.System(intake.SystemOptions{})
	profile, err := deps.BuildProfile(root, nil, nil)
	if err != nil {
		t.Fatalf("BuildProfile 不该报错：%v", err)
	}
	if profile.Root != root {
		t.Fatalf("根下有两个条目时不许猜：got %q want %q", profile.Root, root)
	}
}

// TestBuildProfileDoesNotDescendIntoAReservedDir 保留名子目录是探测器自己认得的路，不许抢。
func TestBuildProfileDoesNotDescendIntoAReservedDir(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "backend", "package.json"), packageJSONNode)
	deps := intake.System(intake.SystemOptions{})
	profile, err := deps.BuildProfile(root, nil, nil)
	if err != nil {
		t.Fatalf("BuildProfile 不该报错：%v", err)
	}
	if profile.Root != root {
		t.Fatalf("保留名子目录不该被下移：got %q want %q", profile.Root, root)
	}
}

func TestRefreshFactsCarriesTheDescendedRoot(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "RuoYi-Vue3", "package.json"), packageJSONNode)

	before := models.NewProjectProfile(root)
	before.Warnings = []string{intake.WarnEmptyDir, intake.WarnEmptyUnknown}

	deps := intake.System(intake.SystemOptions{})
	after, err := deps.RefreshFacts(&before)
	if err != nil {
		t.Fatalf("RefreshFacts 不该报错：%v", err)
	}
	want := filepath.Join(root, "RuoYi-Vue3")
	if after.Root != want {
		t.Fatalf("刷新后的根应当下移到 %q，实际 %q", want, after.Root)
	}
	if after.DeployMethod != "local" {
		t.Errorf("刷新后的形态应当是 local，实际 %q", after.DeployMethod)
	}
	for _, item := range after.Warnings {
		if item == intake.WarnEmptyUnknown || item == intake.WarnEmptyDir {
			t.Errorf("项目就位后不该还挂着「%s」：%v", item, after.Warnings)
		}
	}
}

// TestDetectDeployMethodDeepSeesIntoTheWrapperDir 「现读形态」的接缝要能看穿 wrapper 目录。
func TestDetectDeployMethodDeepSeesIntoTheWrapperDir(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "RuoYi-Vue3", "package.json"), packageJSONNode)
	deps := intake.System(intake.SystemOptions{})

	if shallow, _, _ := deps.DetectDeployMethod(root, ""); shallow != "unknown" {
		t.Fatalf("浅那一版在真机形状上本来就该是 unknown（这是本条的背景），实际 %q", shallow)
	}
	if deep, _, _ := deps.DetectDeployMethodDeep(root); deep != "local" {
		t.Fatalf("深那一版应当认出 local，实际 %q", deep)
	}
}
