package intake_test

// ② 的回归（v0.56.106）：**项目根不随 clone 下移** —— 真机事故 `s492ac7e53a`。
//
// 现场的目录形状（用户在接入时给的是**空目录**）：
//
//	D:\LabSystem\              ← profile.Root，接入时是空的
//	└── RuoYi-Vue3\           ← agent 后来 clone 进来的仓库（不在任何白名单子目录表里）
//	    ├── package.json
//	    └── ...
//
// 老行为：探测面全是"根 + 固定白名单子目录"⇒ 形态恒 `unknown`、技术栈恒空、健康目标恒空
// ⇒ 每一次 `verify_probe` 都落到 `VerifyScript` 的「无端口观测目标」⇒ 会话卡死。
//
// 新行为：**只在这一层认不出形态时**才看、**根下恰好一个条目**、条目是**非保留名的目录**、
// 且下移之后真的认出了什么 ⇒ 按子目录重做画像（`Root` 一起下移）。
//
// 三条反证必须能"第一遍就红"（docs §10.4 第 208 条）：
//  1. 根上认得出形态（`root/package.json` 存在）⇒ **不下移**；
//  2. 子目录里什么都没有 ⇒ **不下移**（连告警都不加）；
//  3. 根下有两个条目 ⇒ **不下移**。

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

// TestBuildProfileDescendsIntoTheOnlyWrapperDir 真机形状：根下只有一个 `RuoYi-Vue3/`。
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
	// 告警必须**说清做了什么**（用户看到的是"你给的那个目录没有项目文件，我按子目录识别了"）。
	found := false
	for _, item := range profile.Warnings {
		if strings.Contains(item, "RuoYi-Vue3") && strings.Contains(item, "作为项目根") {
			found = true
		}
	}
	if !found {
		t.Errorf("应当有一条说明「根下移」的告警，实际：%v", profile.Warnings)
	}
	// 「目录为空」那类接入期告警**不该**再出现（根下明明有东西）。
	for _, item := range profile.Warnings {
		if item == intake.WarnEmptyDir || item == intake.WarnEmptyUnknown {
			t.Errorf("下移之后不该还挂着「%s」：%v", item, profile.Warnings)
		}
	}
}

// TestBuildProfileKeepsRootWhenTheRootItselfIsAProject 反证①：根上认得出 ⇒ 不动根。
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

// TestBuildProfileDoesNotDescendIntoAnEmptyWrapper 反证②：子目录里什么都没有 ⇒ 保持原结论。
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

// TestBuildProfileDoesNotDescendWhenThereAreTwoEntries 反证③：根下两个条目 ⇒ 不猜。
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
	// `backend/` 在 `DockerfileDirs`/`ComposeDirs`/`StackSubdirs` 三张表里 ——
	// 探测器本来就会主动进去看，下移只会把 `backend` 当成项目根、把 `backend/backend` 当子目录。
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

// TestRefreshFactsCarriesTheDescendedRoot 刷新必须把下移后的根一起带回来（② 的落地条件）。
//
// 真机里接入时目录是空的（`root` 在那一刻就是对的），仓库是 agent 后来 clone 进去的；
// 只有 `RefreshFacts` 把 `Root` 一起改掉，后面 `verify_probe` 的现读形态才会走到子目录。
func TestRefreshFactsCarriesTheDescendedRoot(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "RuoYi-Vue3", "package.json"), packageJSONNode)

	// 接入那一刻：目录是空的（真机就是这一档）。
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
	// 「目录还是空的」这句必须真的被撤掉 —— 老实现里它排在早退之后，永远撤不掉。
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
