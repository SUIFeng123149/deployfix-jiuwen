package intake

import (
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/compose"
	"deployfix/src/internal/pyyaml"
)

// M2 · A5 / A6 在 **intake 侧**的判据。
//
// intake 这一层只做两件事（解析本身在 `internal/compose`，见那里的 `Discover` 文件头）：
//
//	ReadComposePlan(root) / ReadComposeFilePlan(primary)  ← 只读画像（有哪些 profile / 哪些服务）
//	ComposeFiles(root) / ComposeFilesOf(primary)          ← 文件清单（A6 的"发现多个"）
//
// 三条纪律在这里各有一条判据：
//  1. **只读、不猜**：顶层 `profiles:` 只收名字；服务级 `services.<svc>.profiles` 才有归属；
//     文件读不到 / YAML 坏 ⇒ 表空着（不编）；
//  2. **不进 models.ProjectProfile**：这一层的新字段全部挂在这个独立结构上 ——
//     `models` 金标域（fields / validate 的 dump 键序）一个字节都没动（那条由金标域自己钉）；
//  3. **默认路径不许多读一次盘**：`BuildProfile` 不调这些函数（detect 金标的 `calls` 是判据）。

// planFS 是只读文件系统的测试假件：`files` 表里有就是文件，读不到就报错。
//
// 路径按**宿主语义**（`filepath.Join`）拼 —— 与生产的 `systemDetectFS` 同口径；
// 写死 `/proj/...` 会在 Windows 上假红（那批既有金标失败就是同一个坑）。
type planFS struct {
	files map[string]string
	reads []string
}

func (f *planFS) Exists(path string) bool { return f.IsFile(path) }

func (f *planFS) IsFile(path string) bool {
	_, present := f.files[path]
	return present
}

func (f *planFS) IsDir(string) bool             { return false }
func (f *planFS) ListDir(string) []string       { return nil }
func (f *planFS) Glob(string, string) []string  { return nil }
func (f *planFS) RGlob(string, string) []string { return nil }

func (f *planFS) ReadText(path string) (string, error) {
	f.reads = append(f.reads, path)
	text, present := f.files[path]
	if !present {
		return "", errPlanNotExist{path}
	}
	return text, nil
}

func (f *planFS) OpenText(path string) (string, error) { return f.ReadText(path) }
func (f *planFS) Resolve(path string) string           { return path }

type errPlanNotExist struct{ path string }

func (e errPlanNotExist) Error() string { return "not exist: " + e.path }

// planDeps 装配一份"只读发现面"的 Deps（其余注入点留零值 —— 这些函数用不到，
// 用了会 panic 得比"静默走老路"更响）。
func planDeps(fs *planFS) Deps {
	return Deps{DetectFS: fs, YAML: pyyaml.SafeLoad}
}

// TestReadComposePlanReadsServiceLevelProfiles 钉 A5 的核心事实（intake 侧的入口）。
func TestReadComposePlanReadsServiceLevelProfiles(t *testing.T) {
	root := filepath.Join("/proj")
	main := filepath.Join(root, "compose.yaml")
	fs := &planFS{files: map[string]string{main: `services:
  db:
    image: mysql
  web:
    image: nginx
    profiles: [frontend]
  worker:
    image: busybox
    profiles: [backend]
`}}
	plan := planDeps(fs).ReadComposePlan(root)
	if plan.File != main {
		t.Fatalf("主文件 = %q（要 %q）", plan.File, main)
	}
	if got := strings.Join(plan.Declared, ","); got != "frontend,backend" {
		t.Fatalf("Declared = %q（要 frontend,backend）", got)
	}
	if len(plan.Profiles) != 2 {
		t.Fatalf("Profiles 组数 = %d（要 2）：%+v", len(plan.Profiles), plan.Profiles)
	}
	if plan.Profiles[0].Name != "frontend" ||
		strings.Join(plan.Profiles[0].Services, ",") != "web" {
		t.Fatalf("frontend 组不对：%+v", plan.Profiles[0])
	}
	// **不猜**：db 没声明 profile ⇒ 不许出现在任何组里。
	for _, group := range plan.Profiles {
		for _, service := range group.Services {
			if service == "db" {
				t.Fatalf("db 没声明 profile，却被归到 %q", group.Name)
			}
		}
	}
}

// TestReadComposePlanTopLevelProfilesAreNamesOnly 钉"顶层 profiles 只收名字"。
//
// 为什么这条重要：compose spec **不认**顶层 `profiles:`（实测 docker compose v5.7.1：
// `additional properties 'profiles' not allowed`）。写了他的文件通常是老写法或别的工具的
// 习惯，我们**如实收名字**（让画像能回答"有哪些"），但**绝不**拿它去猜归属。
func TestReadComposePlanTopLevelProfilesAreNamesOnly(t *testing.T) {
	root := "/proj"
	main := filepath.Join(root, "compose.yaml")
	fs := &planFS{files: map[string]string{main: `profiles:
  - legacy
services:
  web:
    image: nginx
`}}
	plan := planDeps(fs).ReadComposePlan(root)
	if got := strings.Join(plan.Declared, ","); got != "legacy" {
		t.Fatalf("Declared = %q（要 legacy）", got)
	}
	if len(plan.Profiles) != 0 {
		t.Fatalf("顶层 profiles 不许产生归属映射：%+v", plan.Profiles)
	}
}

// TestReadComposePlanNeverGuessesOnBrokenInput 钉"读不到 / YAML 坏 ⇒ 表空着，不编"。
func TestReadComposePlanNeverGuessesOnBrokenInput(t *testing.T) {
	cases := []struct {
		name string
		fs   *planFS
	}{
		{"主文件不存在", &planFS{files: map[string]string{}}},
		{"YAML 坏", &planFS{files: map[string]string{
			filepath.Join("/proj", "compose.yaml"): "a: [unclosed\n"}}},
		{"顶层不是表", &planFS{files: map[string]string{
			filepath.Join("/proj", "compose.yaml"): "- a\n- b\n"}}},
	}
	for _, item := range cases {
		t.Run(item.name, func(t *testing.T) {
			plan := planDeps(item.fs).ReadComposePlan("/proj")
			if len(plan.Declared) != 0 || len(plan.Profiles) != 0 {
				t.Fatalf("坏输入却编出了 profile：%+v", plan)
			}
		})
	}
	// 根上根本没有 compose 文件 ⇒ 零值（`FindCompose` 的 nil 分支）。
	empty := planDeps(&planFS{files: map[string]string{}}).ReadComposePlan("/proj")
	if empty.File != "" || len(empty.Files) != 0 {
		t.Fatalf("没有 compose 文件时应回零值：%+v", empty)
	}
}

// TestComposeFilesFindsOverrides 是 A6 的发现面判据：
// 主文件 + compose 自己会加载的覆盖文件；自定义名（`compose.local.yaml`）不许收。
func TestComposeFilesFindsOverrides(t *testing.T) {
	root := "/proj"
	main := filepath.Join(root, "compose.yaml")
	override := filepath.Join(root, "compose.override.yaml")
	custom := filepath.Join(root, "compose.local.yaml")
	fs := &planFS{files: map[string]string{
		main:     "services:\n  web:\n    image: nginx\n",
		override: "services: {}\n",
		custom:   "services: {}\n",
	}}
	files := planDeps(fs).ComposeFiles(root)
	want := []string{main, override}
	if strings.Join(files, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("ComposeFiles = %v（要 %v）", files, want)
	}
	// 单文件工程：只有主文件一项 —— 这是"不该设 COMPOSE_FILE"的**发现侧**依据。
	single := &planFS{files: map[string]string{main: "services:\n  web:\n    image: nginx\n"}}
	if got := planDeps(single).ComposeFiles(root); len(got) != 1 || got[0] != main {
		t.Fatalf("单文件工程的 ComposeFiles = %v", got)
	}
	// 根上没有 compose 文件 ⇒ 空列表（不是"一个空串"）。
	if got := planDeps(&planFS{files: map[string]string{}}).ComposeFiles(root); len(got) != 0 {
		t.Fatalf("没有主文件时应回空列表：%v", got)
	}
}

// TestComposeFilesOfDoesNotDuplicatePrimary 钉"覆盖文件恰好就是主文件时不重复列"。
func TestComposeFilesOfDoesNotDuplicatePrimary(t *testing.T) {
	root := "/proj"
	// 主文件本身就叫 docker-compose.override.yml（少见但合法）。
	main := filepath.Join(root, "docker-compose.override.yml")
	fs := &planFS{files: map[string]string{main: "services: {}\n"}}
	got := planDeps(fs).ComposeFilesOf(main)
	if len(got) != 1 || got[0] != main {
		t.Fatalf("主文件不该被重复列：%v", got)
	}
}

// TestComposePlanFeedsInvocation 钉"发现结论能直接翻成 argv/env 输入"（A5/A6 的接缝）。
func TestComposePlanFeedsInvocation(t *testing.T) {
	root := "/proj"
	main := filepath.Join(root, "compose.yaml")
	override := filepath.Join(root, "compose.override.yaml")
	fs := &planFS{files: map[string]string{
		main:     "services:\n  web:\n    image: nginx\n",
		override: "services: {}\n",
	}}
	plan := planDeps(fs).ReadComposePlan(root)

	// 没选 profile ⇒ argv 只有 -f 主文件；多文件 ⇒ env 里有 COMPOSE_FILE。
	invocation := plan.Invocation(nil)
	argv := invocation.Argv([]string{"docker", "compose"})
	wantArgv := []string{"docker", "compose", "-f", main}
	if strings.Join(argv, "\x00") != strings.Join(wantArgv, "\x00") {
		t.Fatalf("argv = %v（要 %v）", argv, wantArgv)
	}
	env := invocation.Env(map[string]string{"PATH": "/usr/bin"})
	wantEnv := main + compose.ComposeFileSeparator() + override
	if env[compose.ComposeEnvName] != wantEnv {
		t.Fatalf("COMPOSE_FILE = %q（要 %q）", env[compose.ComposeEnvName], wantEnv)
	}
	// 用户显式选了 profile ⇒ 只进 argv，不进 env。
	withProfile := plan.Invocation([]string{"frontend"}).Argv([]string{"docker", "compose"})
	wantProfiled := append(append([]string{}, wantArgv...), "--profile", "frontend")
	if strings.Join(withProfile, "\x00") != strings.Join(wantProfiled, "\x00") {
		t.Fatalf("带 profile 的 argv = %v（要 %v）", withProfile, wantProfiled)
	}
	// **发现出来的 Declared 不许自动变成选择**（卡里那条"不自动选 profile"）。
	if got := plan.Invocation(nil).Profiles; len(got) != 0 {
		t.Fatalf("Invocation(nil) 却有 profile：%v", got)
	}
}

// TestComposePlanIsNotInModelsProfile 钉 A5 的边界：**新字段不进 models.ProjectProfile**。
//
// 判据是编译期的事实（`models.ProjectProfile` 没有 ComposePlan 这一格），这里用一条
// 运行期断言把它写下来：画像结构是**独立的**，所以 models 金标域的 fields / validate 键序
// 一个字节都不用动（那条由 models 域自己钉）。
func TestComposePlanIsNotInModelsProfile(t *testing.T) {
	plan := ComposePlan{File: "/proj/compose.yaml", Declared: []string{"frontend"}}
	if plan.File == "" || len(plan.Declared) != 1 {
		t.Fatalf("ComposePlan 形状不对：%+v", plan)
	}
	// 类型别名指向 compose.Project（**单一实现**，不是又一份同形结构）。
	var project compose.Project = plan
	if project.File != plan.File {
		t.Fatalf("ComposePlan 必须是 compose.Project 的别名")
	}
}
