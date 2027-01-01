package verify

import (
	"strings"
	"testing"

	"deployfix/src/internal/compose"
	"deployfix/src/internal/models"
)

type invokeFake struct {
	runs    []string
	envs    []map[string]string
	results map[string]RunResult
	compose []string
	clock   float64
}

func (f *invokeFake) run(argv []string, cwd string, timeoutSeconds int) (*RunResult, error) {
	f.runs = append(f.runs, strings.Join(argv, " "))
	f.envs = append(f.envs, nil)
	return f.resultFor(argv), nil
}

func (f *invokeFake) resultFor(argv []string) *RunResult {
	joined := strings.Join(argv, " ")
	switch {
	case strings.Contains(joined, " ps ") && strings.Contains(joined, "--format"):
		return &RunResult{Code: 0, Stdout: "web Up 4 seconds\n"}
	case strings.Contains(joined, " ps ") && strings.HasSuffix(joined, " -q"):
		return &RunResult{Code: 0, Stdout: ""}
	default:
		return &RunResult{Code: 0}
	}
}

func (f *invokeFake) runWithEnv(argv []string, cwd string, env map[string]string,
	timeoutSeconds int) (*RunResult, error) {
	f.runs = append(f.runs, strings.Join(argv, " "))
	copied := map[string]string{}
	for key, value := range env {
		copied[key] = value
	}
	f.envs = append(f.envs, copied)
	return f.resultFor(argv), nil
}

func (f *invokeFake) deps() Deps {
	return Deps{
		Run:        f.run,
		RunWithEnv: f.runWithEnv,
		ResolveCompose: func() []string {
			return append([]string{}, f.compose...)
		},
		Monotonic: func() float64 { return f.clock },
		Sleep:     func(seconds float64) { f.clock += seconds },
	}
}

// healthyPS 让 `compose ps --format` 直接回"全部 Up"（一次就过，不进轮询）。
func (f *invokeFake) healthyPS() *invokeFake {
	if f.results == nil {
		f.results = map[string]RunResult{}
	}
	for _, base := range [][]string{f.compose, {"docker", "compose"}, {"docker-compose"}} {
		key := strings.Join(append(append([]string{}, base...),
			"-f", "/proj/compose.yaml", "ps", "--format", "{{.Service}} {{.Status}}"), " ")
		f.results[key] = RunResult{Code: 0, Stdout: "web Up 4 seconds\n"}
	}
	return f
}

func composeRuns(runs []string) []string {
	out := []string{}
	for _, argv := range runs {
		if strings.Contains(argv, " compose ") || strings.HasPrefix(argv, "docker-compose ") {
			out = append(out, argv)
		}
	}
	return out
}

func TestNoProfileKeepsVerifyArgvByteIdentical(t *testing.T) {
	fake := &invokeFake{compose: []string{"docker", "compose"}}
	file := "/proj/compose.yaml"
	if _, _, err := VerifyCompose(fake.deps(), "/proj", nil, nil, &file, false); err != nil {
		t.Fatalf("VerifyCompose 报错：%v", err)
	}
	got := composeRuns(fake.runs)
	if len(got) == 0 {
		t.Fatal("一次 compose 都没跑（假件的 results 表空着也不该少调用）")
	}
	want := strings.Join(WithFile([]string{"docker", "compose"}, &file), " ")
	for _, argv := range got {
		if !strings.HasPrefix(argv, want+" ") {
			t.Fatalf("argv 前缀变了（要 %q）：%q", want, argv)
		}
	}
}

func TestComposeProfileReachesAllThreeCommands(t *testing.T) {
	original := composeSelectedProfiles
	defer func() { composeSelectedProfiles = original }()
	// 模拟"用户显式选了 frontend + debug"（本卡不接产品面，这里直接替换选择函数）。
	composeSelectedProfiles = func(root string, composeFile *string) []string {
		return []string{"frontend", "debug"}
	}

	fake := &invokeFake{compose: []string{"docker", "compose"}}
	file := "/proj/compose.yaml"
	if _, _, err := VerifyCompose(fake.deps(), "/proj", nil, nil, &file, true); err != nil {
		t.Fatalf("VerifyCompose 报错：%v", err)
	}
	got := composeRuns(fake.runs)

	flag := "--profile frontend --profile debug"
	seen := map[string]bool{}
	for _, argv := range got {
		if !strings.Contains(argv, flag) {
			t.Fatalf("这条 compose 命令没带完整的 profile 组（%q）：%q", flag, argv)
		}
		for _, verb := range []string{" up ", " ps "} {
			if strings.Contains(argv, verb) {
				seen[strings.TrimSpace(verb)] = true
			}
		}
	}
	// 三条都要真的出现过（否则"都带了"是空话）。
	upSeen, psSeen := 0, 0
	for _, argv := range got {
		switch {
		case strings.Contains(argv, " up "):
			upSeen++
		case strings.Contains(argv, " ps "):
			psSeen++
		}
	}
	if upSeen == 0 {
		t.Fatalf("没有 up 命令：%v", got)
	}
	// ps 至少两条（ps -q 与 ps --format）。
	if psSeen < 2 {
		t.Fatalf("ps 命令不足两条（ps -q 与 ps --format 都要有）：%v", got)
	}
	if !seen["up"] && !seen["ps"] {
		t.Fatalf("动词解析失败：%v", got)
	}
}

func TestSingleFileNeverSetsComposeFile(t *testing.T) {
	fake := &invokeFake{compose: []string{"docker", "compose"}}
	deps := fake.deps()
	deps.EnvOf = func() map[string]string { return map[string]string{"PATH": "/usr/bin"} }
	// Discovery 报"只有主文件"（单文件工程）。
	deps.ComposeDiscovery = func(primary string) compose.Project {
		return compose.Project{File: primary, Files: []string{primary}}
	}
	file := "/proj/compose.yaml"
	if _, _, err := VerifyCompose(deps, "/proj", nil, nil, &file, false); err != nil {
		t.Fatalf("VerifyCompose 报错：%v", err)
	}
	if len(fake.envs) == 0 {
		t.Fatal("一次都没跑")
	}
	for index, env := range fake.envs {
		if env != nil {
			t.Fatalf("单文件工程第 %d 条命令走了带 env 的原语（env=%v，命令 %q）",
				index, env, fake.runs[index])
		}
	}
	// argv 也要与 WithFile 逐字节相同。
	want := strings.Join(WithFile([]string{"docker", "compose"}, &file), " ")
	for _, argv := range composeRuns(fake.runs) {
		if !strings.HasPrefix(argv, want+" ") {
			t.Fatalf("单文件工程的 argv 变了（要前缀 %q）：%q", want, argv)
		}
	}
}

func TestMultiFileSetsComposeFileOnly(t *testing.T) {
	fake := &invokeFake{compose: []string{"docker", "compose"}}
	deps := fake.deps()
	deps.EnvOf = func() map[string]string { return map[string]string{"PATH": "/usr/bin"} }
	main := "/proj/compose.yaml"
	override := "/proj/compose.override.yaml"
	deps.ComposeDiscovery = func(primary string) compose.Project {
		return compose.Project{File: primary, Files: []string{primary, override}}
	}
	if _, _, err := VerifyCompose(deps, "/proj", nil, nil, &main, false); err != nil {
		t.Fatalf("VerifyCompose 报错：%v", err)
	}
	wantEnv := main + compose.ComposeFileSeparator() + override
	sawEnv := false
	for index, stamp := range fake.envs {
		if stamp == nil {
			continue
		}
		if stamp[compose.ComposeEnvName] != wantEnv {
			t.Fatalf("第 %d 条命令的 %s = %q（要 %q，命令 %q）", index,
				compose.ComposeEnvName, stamp[compose.ComposeEnvName], wantEnv, fake.runs[index])
		}
		sawEnv = true
	}
	if !sawEnv {
		t.Fatalf("多文件工程一条 env 都没带：%v", fake.runs)
	}
	want := strings.Join(WithFile([]string{"docker", "compose"}, &main), " ")
	for _, argv := range composeRuns(fake.runs) {
		if !strings.HasPrefix(argv, want+" ") {
			t.Fatalf("多文件工程的 argv 变了（要前缀 %q）：%q", want, argv)
		}
	}
}

func TestComposeEnvNilSeamKeepsOldPrimitive(t *testing.T) {
	original := composeSelectedProfiles
	defer func() { composeSelectedProfiles = original }()
	composeSelectedProfiles = func(root string, composeFile *string) []string { return nil }

	deps := Deps{Run: func(argv []string, cwd string, timeoutSeconds int) (*RunResult, error) {
		return &RunResult{Code: 0}, nil
	}}
	if env := composeEnv(deps, "/proj", nil); env != nil {
		t.Fatalf("EnvOf 为 nil 时 composeEnv 必须回 nil：%v", env)
	}
	deps.EnvOf = func() map[string]string { return map[string]string{"PATH": "/usr/bin"} }
	deps.ComposeDiscovery = func(primary string) compose.Project {
		return compose.Project{File: primary, Files: []string{primary}}
	}
	file := "/proj/compose.yaml"
	if env := composeEnv(deps, "/proj", &file); env != nil {
		t.Fatalf("单文件时 composeEnv 必须回 nil：%v", env)
	}
	deps.ComposeDiscovery = func(primary string) compose.Project {
		return compose.Project{File: primary, Files: []string{primary, "/proj/compose.override.yaml"}}
	}
	env := composeEnv(deps, "/proj", &file)
	if env == nil {
		t.Fatal("多文件时 composeEnv 必须非 nil")
	}
	if len(env) != 2 || env["PATH"] != "/usr/bin" {
		t.Fatalf("多文件 env 形状不对：%v", env)
	}
}

func TestRunComposeFallsBackWhenRunWithEnvMissing(t *testing.T) {
	calls := 0
	deps := Deps{Run: func(argv []string, cwd string, timeoutSeconds int) (*RunResult, error) {
		calls++
		return &RunResult{Code: 0}, nil
	}}
	if _, err := runCompose(deps, "", []string{"docker", "compose", "ps"}, map[string]string{"A": "b"}, 5); err != nil {
		t.Fatalf("runCompose 报错：%v", err)
	}
	if calls != 1 {
		t.Fatalf("没接 RunWithEnv 时应回落到 Run（调用次数 %d）", calls)
	}
	withEnvCalls := 0
	deps.RunWithEnv = func(argv []string, cwd string, env map[string]string,
		timeoutSeconds int) (*RunResult, error) {
		withEnvCalls++
		return &RunResult{Code: 0}, nil
	}
	if _, err := runCompose(deps, "", []string{"docker", "compose", "ps"}, nil, 5); err != nil {
		t.Fatalf("runCompose 报错：%v", err)
	}
	if withEnvCalls != 0 {
		t.Fatalf("env 为空时不许走 RunWithEnv（走了一次）")
	}
	if calls != 2 {
		t.Fatalf("env 为空时应走 Run（调用次数 %d）", calls)
	}
}

func TestComposeDiscoveryIsOptional(t *testing.T) {
	deps := Deps{ResolveCompose: func() []string { return []string{"docker", "compose"} }}
	file := "/proj/compose.yaml"
	argv := composeArgv(deps, "/proj", &file)
	want := []string{"docker", "compose", "-f", "/proj/compose.yaml"}
	if strings.Join(argv, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("argv 变了\n  参考: %v\n  Go  : %v", want, argv)
	}
}

// 让 models 的 import 有实际用途：VerifyCompose 的 targets 参数（空表也是最常用的一档）。
var _ = models.HealthTarget{}
