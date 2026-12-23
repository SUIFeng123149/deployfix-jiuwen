package compose_test

import (
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/compose"
	"deployfix/src/internal/pyyaml"
)

// M2 · A5 / A6 的判据（一）：**纯函数层**。
//
// 这一组钉的是「compose 命令 + 文件清单 + profile 选择 → argv / env」这条链本身，
// 不碰任何包外的装配（`verify` / `deployed` 的判据各在自己包里，见 `composeprofile` 相关测试）。
//
// 反证（卡里点名的那一次）：把 `WithProfiles` 挖空成恒返回 `base` ⇒ 下面所有
// "选了 profile ⇒ 带 --profile" 的断言当场红；把 `Invocation.Env` 的
// `HasMultipleFiles` 判据删掉（无条件设 COMPOSE_FILE）⇒ 单文件那几条红。

// argv 逐字节比较（**不用 reflect.DeepEqual 打差异噪音**：这里要的就是"一个字不差"）。
func sameArgv(got []string, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for index := range got {
		if got[index] != want[index] {
			return false
		}
	}
	return true
}

func renderArgv(argv []string) string { return strings.Join(argv, "\x00") }

// TestWithProfilesKeepsOldArgvByteIdentical 是 A5 的**第一条判据**：
// 没有 profile ⇒ argv 与 `WithFile` 逐字节不变。
func TestWithProfilesKeepsOldArgvByteIdentical(t *testing.T) {
	bases := [][]string{
		{"docker", "compose"},
		{"docker-compose"},
		{"podman", "compose"},
		nil,
	}
	for _, base := range bases {
		for _, file := range []string{"", "/proj/compose.yaml"} {
			withFile := compose.WithFile(base, file)
			got := compose.WithProfiles(withFile, nil)
			if !sameArgv(got, withFile) {
				t.Fatalf("空 profile 改了 argv：base=%q file=%q 参考=%s Go=%s",
					base, file, renderArgv(withFile), renderArgv(got))
			}
			// 空切片也必须一模一样（"没选" 的两种写法不许分叉）。
			if empty := compose.WithProfiles(withFile, []string{}); !sameArgv(empty, withFile) {
				t.Fatalf("空切片 profile 改了 argv：参考=%s Go=%s",
					renderArgv(withFile), renderArgv(empty))
			}
		}
	}
}

// TestWithProfilesAppendsOneFlagPerProfile 钉「每个 profile 一组 --profile <名字>」。
func TestWithProfilesAppendsOneFlagPerProfile(t *testing.T) {
	base := compose.WithFile([]string{"docker", "compose"}, "/proj/compose.yaml")
	got := compose.WithProfiles(base, []string{"frontend", "debug"})
	want := []string{"docker", "compose", "-f", "/proj/compose.yaml",
		"--profile", "frontend", "--profile", "debug"}
	if !sameArgv(got, want) {
		t.Fatalf("argv 不对\n  参考: %s\n  Go  : %s", renderArgv(want), renderArgv(got))
	}
	// base 不许被改（纯函数）。
	if !sameArgv(base, []string{"docker", "compose", "-f", "/proj/compose.yaml"}) {
		t.Fatalf("WithProfiles 改了入参 base：%s", renderArgv(base))
	}
}

// TestWithProfilesCleansOnlyExplicitNames 钉"只做机械清洗、不猜名字"：
// 空串与重复项被丢掉，其余一字不动（大小写与空白内部都不改）。
func TestWithProfilesCleansOnlyExplicitNames(t *testing.T) {
	got := compose.WithProfiles([]string{"docker", "compose"},
		[]string{"  frontend  ", "", "frontend", "Debug"})
	want := []string{"docker", "compose", "--profile", "frontend", "--profile", "Debug"}
	if !sameArgv(got, want) {
		t.Fatalf("清洗规则不对\n  参考: %s\n  Go  : %s", renderArgv(want), renderArgv(got))
	}
}

// TestInvocationArgvDefaultsToWithFile 钉"零值 Invocation = 今天的行为"。
func TestInvocationArgvDefaultsToWithFile(t *testing.T) {
	base := []string{"docker", "compose"}
	cases := []struct {
		name string
		inv  compose.Invocation
		want []string
	}{
		{"零值", compose.Invocation{}, []string{"docker", "compose"}},
		{"只有主文件", compose.Invocation{File: "/proj/compose.yaml"},
			[]string{"docker", "compose", "-f", "/proj/compose.yaml"}},
		{"主文件 + 用户没选 profile", compose.Invocation{File: "/proj/compose.yaml", Extras: []string{"/proj/x.yml"}},
			[]string{"docker", "compose", "-f", "/proj/compose.yaml"}},
	}
	for _, item := range cases {
		t.Run(item.name, func(t *testing.T) {
			if got := item.inv.Argv(base); !sameArgv(got, item.want) {
				t.Fatalf("argv 不对\n  参考: %s\n  Go  : %s", renderArgv(item.want), renderArgv(got))
			}
		})
	}
}

// TestInvocationExtrasNeverEnterArgv 是 A6 的核心判据：
// **多文件只经环境变量生效，argv 一个字节都不动**。
func TestInvocationExtrasNeverEnterArgv(t *testing.T) {
	base := []string{"docker", "compose"}
	single := compose.Invocation{File: "/proj/compose.yaml"}
	multi := compose.Invocation{File: "/proj/compose.yaml",
		Extras: []string{"/proj/compose.override.yaml", "/proj/compose.extra.yaml"}}

	// argv 必须完全相同（有没有 Extras 都一样）。
	if !sameArgv(multi.Argv(base), single.Argv(base)) {
		t.Fatalf("多文件改了 argv：单=%s 多=%s",
			renderArgv(single.Argv(base)), renderArgv(multi.Argv(base)))
	}
	// 而且不许出现任何 `-f`（除了主文件那一个）。
	want := []string{"docker", "compose", "-f", "/proj/compose.yaml"}
	if !sameArgv(multi.Argv(base), want) {
		t.Fatalf("多文件的 argv 形状不对\n  参考: %s\n  Go  : %s",
			renderArgv(want), renderArgv(multi.Argv(base)))
	}
}

// TestInvocationEnvSingleFileSetsNothing 是 A6 的第二条判据：
// **单文件 ⇒ 不设 COMPOSE_FILE**（连一个键都不加）。
func TestInvocationEnvSingleFileSetsNothing(t *testing.T) {
	base := map[string]string{"PATH": "/usr/bin", "HOME": "/home/tester"}
	for _, inv := range []compose.Invocation{
		{},
		{File: "/proj/compose.yaml"},
		// 只有主文件 + 一份与主文件相同的 "extra" ⇒ 仍然算单文件。
		{File: "/proj/compose.yaml", Extras: []string{"/proj/compose.yaml"}},
	} {
		got := inv.Env(base)
		if len(got) != len(base) {
			t.Fatalf("单文件多加了键：%v", got)
		}
		for key, value := range base {
			if got[key] != value {
				t.Fatalf("单文件改了 base 的键 %s：%q", key, got[key])
			}
		}
		if _, present := got[compose.ComposeEnvName]; present {
			t.Fatalf("单文件设了 %s", compose.ComposeEnvName)
		}
		if !inv.EnvIsEmpty() {
			t.Fatalf("单文件的 EnvIsEmpty 应为 true：%+v", inv)
		}
	}
}

// TestInvocationEnvMultiFileSetsComposeFile 是 A6 的第三条判据：
// **多文件 ⇒ 只加 COMPOSE_FILE，且值按平台分隔符拼、保序**。
func TestInvocationEnvMultiFileSetsComposeFile(t *testing.T) {
	base := map[string]string{"PATH": "/usr/bin"}
	inv := compose.Invocation{File: "/proj/compose.yaml",
		Extras: []string{"/proj/compose.override.yaml", "/proj/compose.extra.yaml"}}
	got := inv.Env(base)
	if len(got) != 2 {
		t.Fatalf("多文件应只多加一个键，实际 %v", got)
	}
	want := "/proj/compose.yaml" + compose.ComposeFileSeparator() +
		"/proj/compose.override.yaml" + compose.ComposeFileSeparator() + "/proj/compose.extra.yaml"
	if got[compose.ComposeEnvName] != want {
		t.Fatalf("COMPOSE_FILE 值不对\n  参考: %q\n  Go  : %q", want, got[compose.ComposeEnvName])
	}
	// base 不许被改。
	if len(base) != 1 || base["PATH"] != "/usr/bin" {
		t.Fatalf("Env 改了入参 base：%v", base)
	}
	if inv.EnvIsEmpty() {
		t.Fatalf("多文件的 EnvIsEmpty 应为 false")
	}
}

// TestComposeFileSeparatorFollowsPlatform 钉分隔符"按运行平台"这条规矩。
//
// Windows 是 `;`、其余是 `:` —— 这条不是猜的：它是 compose 自己的规矩。
func TestComposeFileSeparatorFollowsPlatform(t *testing.T) {
	got := compose.ComposeFileSeparator()
	want := ":"
	if composeFileSeparatorOnWindows() {
		want = ";"
	}
	if got != want {
		t.Fatalf("分隔符 = %q（要 %q）", got, want)
	}
}

// ── 发现面（Discover / FilesOf）────────────────────────────────────────────

// fakeFS 是发现面的最小假件（只记录"问了哪些路径 + 读了哪些文件"）。
type fakeFS struct {
	files   map[string]string
	statLog []string
	readLog []string
}

func (f *fakeFS) IsFile(path string) bool {
	f.statLog = append(f.statLog, path)
	_, present := f.files[path]
	return present
}

func (f *fakeFS) ReadText(path string) (string, error) {
	f.readLog = append(f.readLog, path)
	text, present := f.files[path]
	if !present {
		return "", errNotExist{path}
	}
	return text, nil
}

type errNotExist struct{ path string }

func (e errNotExist) Error() string { return "not exist: " + e.path }

// TestDiscoverReadsServiceLevelProfiles 钉 A5 的核心事实：
// profile 的归属来自 **`services.<svc>.profiles`**（compose spec 的正式位置）。
//
// 反证：把 `Project.parse` 里服务级那段删掉（只留顶层）⇒ 这条红。
func TestDiscoverReadsServiceLevelProfiles(t *testing.T) {
	text := `services:
  db:
    image: mysql
  web:
    image: nginx
    profiles: [frontend]
  worker:
    image: busybox
    profiles:
      - backend
      - frontend
`
	fs := &fakeFS{files: map[string]string{"/proj/compose.yaml": text}}
	project := compose.Discover(fs, pyyaml.SafeLoad, "/proj/compose.yaml")

	if got := strings.Join(project.Declared, ","); got != "frontend,backend" {
		t.Fatalf("Declared = %q（要 frontend,backend）", got)
	}
	if len(project.Profiles) != 2 {
		t.Fatalf("Profiles 组数 = %d（要 2）：%+v", len(project.Profiles), project.Profiles)
	}
	if project.Profiles[0].Name != "frontend" ||
		strings.Join(project.Profiles[0].Services, ",") != "web,worker" {
		t.Fatalf("frontend 组不对：%+v", project.Profiles[0])
	}
	if project.Profiles[1].Name != "backend" ||
		strings.Join(project.Profiles[1].Services, ",") != "worker" {
		t.Fatalf("backend 组不对：%+v", project.Profiles[1])
	}
	// **不猜**：没写 profiles 的 db 不许被归到任何 profile。
	for _, group := range project.Profiles {
		for _, service := range group.Services {
			if service == "db" {
				t.Fatalf("db 没声明 profile，却被归到了 %q", group.Name)
			}
		}
	}
}

// TestDiscoverTopLevelProfilesAreNamesOnly 钉"顶层 profiles 只收名字、不猜归属"。
func TestDiscoverTopLevelProfilesAreNamesOnly(t *testing.T) {
	text := `profiles:
  - legacy
services:
  web:
    image: nginx
`
	fs := &fakeFS{files: map[string]string{"/proj/compose.yaml": text}}
	project := compose.Discover(fs, pyyaml.SafeLoad, "/proj/compose.yaml")
	if got := strings.Join(project.Declared, ","); got != "legacy" {
		t.Fatalf("Declared = %q（要 legacy）", got)
	}
	if len(project.Profiles) != 0 {
		t.Fatalf("顶层 profiles 不许产生归属映射：%+v", project.Profiles)
	}
}

// TestDiscoverFindsOverrideFiles 钉 A6 的发现面：主文件 + 同目录下确实存在的覆盖文件。
func TestDiscoverFindsOverrideFiles(t *testing.T) {
	// 覆盖文件的路径是**宿主语义**（`filepath.Join`）：Windows 上是反斜杠。断言按同一口径拼，
	// 否则这条判据在 Windows 上会假红（与一批既有金标同族的那个坑）。
	main := filepath.Join("/proj", "compose.yaml")
	override := filepath.Join("/proj", "compose.override.yaml")
	local := filepath.Join("/proj", "compose.local.yaml")
	fs := &fakeFS{files: map[string]string{
		main:     "services:\n  web:\n    image: nginx\n",
		override: "services: {}\n",
		// 这一份存在但**不是** compose 自动加载的名字 ⇒ 不许收。
		local: "services: {}\n",
	}}
	project := compose.Discover(fs, pyyaml.SafeLoad, main)
	want := []string{main, override}
	if !sameArgv(project.Files, want) {
		t.Fatalf("Files = %v（要 %v）", project.Files, want)
	}
}

// TestDiscoverSingleFileHasNoExtras 钉"单文件工程 = Files 只有一项"。
func TestDiscoverSingleFileHasNoExtras(t *testing.T) {
	main := filepath.Join("/proj", "compose.yaml")
	fs := &fakeFS{files: map[string]string{
		main: "services:\n  web:\n    image: nginx\n",
	}}
	project := compose.Discover(fs, pyyaml.SafeLoad, main)
	if len(project.Files) != 1 {
		t.Fatalf("单文件工程的 Files 必须只有主文件：%v", project.Files)
	}
	if inv := project.Invocation(nil); !inv.EnvIsEmpty() {
		t.Fatalf("单文件工程的 Invocation 不该设 COMPOSE_FILE：%+v", inv)
	}
}

// TestDiscoverNeverGuessesOnBrokenInput 钉"读不到 / YAML 坏 ⇒ 表是空的，不编"。
func TestDiscoverNeverGuessesOnBrokenInput(t *testing.T) {
	cases := []struct {
		name string
		fs   *fakeFS
		yaml compose.YAMLLoader
	}{
		{"文件不存在", &fakeFS{files: map[string]string{}}, pyyaml.SafeLoad},
		{"YAML 坏", &fakeFS{files: map[string]string{"/proj/compose.yaml": "a: [unclosed\n"}}, pyyaml.SafeLoad},
		{"顶层不是表", &fakeFS{files: map[string]string{"/proj/compose.yaml": "- a\n- b\n"}}, pyyaml.SafeLoad},
		{"loader 报错", &fakeFS{files: map[string]string{"/proj/compose.yaml": "services: {}\n"}},
			func(string) (any, error) { return nil, errNotExist{"boom"} }},
	}
	for _, item := range cases {
		t.Run(item.name, func(t *testing.T) {
			project := compose.Discover(item.fs, item.yaml, "/proj/compose.yaml")
			if len(project.Declared) != 0 || len(project.Profiles) != 0 {
				t.Fatalf("坏输入却编出了 profile：%+v", project)
			}
			if len(project.Files) != 1 {
				t.Fatalf("坏输入时文件清单仍应只有主文件：%v", project.Files)
			}
		})
	}
}

// TestDiscoverNilInputsAreZeroValue 钉"没有 fs / 没有 loader / 没有主文件 ⇒ 零值"。
func TestDiscoverNilInputsAreZeroValue(t *testing.T) {
	for _, project := range []compose.Project{
		compose.Discover(nil, pyyaml.SafeLoad, "/proj/compose.yaml"),
		compose.Discover(&fakeFS{}, nil, "/proj/compose.yaml"),
		compose.Discover(&fakeFS{}, pyyaml.SafeLoad, ""),
	} {
		if project.File != "" || len(project.Files) != 0 ||
			len(project.Declared) != 0 || len(project.Profiles) != 0 {
			t.Fatalf("nil 入参应回零值：%+v", project)
		}
	}
}
