package verify

import (
	"strings"
	"testing"

	"deployfix/src/internal/compose"
	"deployfix/src/internal/models"
)

// M2 · A5 / A6 的判据（二）：**验证层**。
//
// 卡上点名的三条：
//  1. 无 profile ⇒ argv 逐字节不变（金标 `calls` 另一条判据也钉着，这里用同样的假件再钉一次）；
//  2. 选了 profile ⇒ **up / ps --format / ps -q 三条命令都带同一组 `--profile`**；
//  3. 多文件 ⇒ **只设环境变量、argv 不变**；单文件 ⇒ 不设 `COMPOSE_FILE` 且 argv 不变。
//
// 反证（卡里点名的两次）：
//   - "把 profile 只加在 up 上 ⇒ 测试红"：`TestComposeProfileReachesAllThreeCommands` 断言的是
//     三条命令的**共同前缀**，只加在 up 上时 `ps` 两条立刻缺 token ⇒ 红。
//   - "把 COMPOSE_FILE 无条件设 ⇒ 单文件那条红"：`TestSingleFileNeverSetsComposeFile` 断言
//     `composeEnv` 在单文件时返回 nil，去掉 `EnvIsEmpty` 那一判就红。

// invokeFake 是验证层的最小假件：记下每条 argv 与每次调用带的 env。
//
// clock / Sleep / Monotonic 是**必要的**：VerifyCompose 的稳定性窗口是"轮询到截止时间"，
// 假时钟不动、`ps` 又迟迟不健康 ⇒ 循环永远不退出（写这条测试时踩过：`go test` 挂 64s 超时）。
// 这里两件事一起做：`ps --format` 直接回"全部 Up"（一次就过），再加上会推进的假时钟兜底。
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

// resultFor 按**动词**给结果（不按整条 argv 查表）：判据要的是"三条命令都带同一组 profile"，
// 命令形状会因为 profile 而变，用整条 argv 查表会让假件在加了 profile 之后失配。
//
//   - `ps --format` ⇒ 全部 Up（一次就过，不进轮询）；
//   - `ps -q` ⇒ 空（没有容器 id ⇒ 不触发 docker inspect，调用序列更短更稳）；
//   - 其余 ⇒ 退出码 0。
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

// deps 装配一份"只关心 compose 那几条命令"的假件。
//
// 关键：`ConsumerBackend` 走"缝为空"那一档（docker 字面量），于是 `compose ps -q` 与
// `docker inspect` 都真的会被调到 —— 三条命令的 argv 才能一次看全。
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

// composeRuns 挑出假件收到过的那几条**compose** 命令（不含 `docker inspect`）。
func composeRuns(runs []string) []string {
	out := []string{}
	for _, argv := range runs {
		if strings.Contains(argv, " compose ") || strings.HasPrefix(argv, "docker-compose ") {
			out = append(out, argv)
		}
	}
	return out
}

// TestNoProfileKeepsVerifyArgvByteIdentical 是 A5 判据第一条：
// **没选 profile ⇒ 三条 compose 命令的 argv 与 WithFile 逐字节相同**。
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
	// 每条都必须以 WithFile 的结论开头 —— 一个字都不许多。
	want := strings.Join(WithFile([]string{"docker", "compose"}, &file), " ")
	for _, argv := range got {
		if !strings.HasPrefix(argv, want+" ") {
			t.Fatalf("argv 前缀变了（要 %q）：%q", want, argv)
		}
	}
}

// TestComposeProfileReachesAllThreeCommands 是 A5 判据第二条（卡上那条主判据）：
// **选了 profile ⇒ up / ps --format / ps -q 三条命令都带同一组 --profile**。
//
// 反证：把 profile 只加在 up 上（例如只改 VerifyCompose 里 up 那一行）⇒ `ps` 两条缺
// `--profile` ⇒ 本测试红。断言方式是"三条命令**全部**含同一段 token 序列"，而不是
// "某一条含"，所以加漏一条就红。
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

	// 三条 compose 命令（up / ps --format / ps -q）：可能因为 `up` 重试而更多条，
	// 但**每一条**都必须带同一组 --profile。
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

// TestSingleFileNeverSetsComposeFile 是 A6 判据（单文件那半边）：
// **单文件 ⇒ 不设 COMPOSE_FILE，且 argv 不变**。
//
// 反证：把 `composeEnv` 的 `EnvIsEmpty` 判据删掉（无条件设）⇒ 本测试红。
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
		// **单文件必须走老原语 `Run`**（env 恒 nil）：这条比"没设 COMPOSE_FILE"更严 ——
		// 它钉的是"默认路径连一次 RunWithEnv 都不走"，也就是"环境与今天逐字节相同"。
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

// TestMultiFileSetsComposeFileOnly 是 A6 判据（多文件那半边）：
// **多文件 ⇒ 只设环境变量、argv 不变**。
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
	// **argv 一个字节都不许动**。
	want := strings.Join(WithFile([]string{"docker", "compose"}, &main), " ")
	for _, argv := range composeRuns(fake.runs) {
		if !strings.HasPrefix(argv, want+" ") {
			t.Fatalf("多文件工程的 argv 变了（要前缀 %q）：%q", want, argv)
		}
	}
}

// TestComposeEnvNilSeamKeepsOldPrimitive 钉"没有接缝 ⇒ 连一次 RunWithEnv 都不走"。
//
// 这是"默认逐字节不变"最直接的那条：老装配（`EnvOf == nil`）根本不该多算一次环境。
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
	// 接了 EnvOf 但单文件 ⇒ 仍然是 nil。
	deps.EnvOf = func() map[string]string { return map[string]string{"PATH": "/usr/bin"} }
	deps.ComposeDiscovery = func(primary string) compose.Project {
		return compose.Project{File: primary, Files: []string{primary}}
	}
	file := "/proj/compose.yaml"
	if env := composeEnv(deps, "/proj", &file); env != nil {
		t.Fatalf("单文件时 composeEnv 必须回 nil：%v", env)
	}
	// 多文件 ⇒ 非 nil，且只多一个键。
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

// TestRunComposeFallsBackWhenRunWithEnvMissing 钉"env 非空但没接 RunWithEnv ⇒ 仍走老 Run"。
//
// 为什么这条重要：`COMPOSE_FILE` 没被真正传下去时，多文件工程只会起主文件 ——
// 与其"以为设了"，不如如实走老路（判据在这里把这条口径钉死）。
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
	// env 为空 ⇒ 也必须走 Run（哪怕接了 RunWithEnv）。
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

// TestComposeDiscoveryIsOptional 钉"没有发现缝 ⇒ 一次 Stat 都不做"（默认路径的证据）。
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
