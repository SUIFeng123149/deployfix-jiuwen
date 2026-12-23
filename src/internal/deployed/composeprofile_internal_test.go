package deployed

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"deployfix/src/internal/compose"
	"deployfix/src/internal/registry"
)

// M2 · A5（compose profiles）/ A6（多 compose 文件）在**"我的项目"启停面**的判据。
//
// 卡上那句「`deployed` 的 `ComposeCommand` 那条路同样要带（否则「启动」与「验证」用的
// compose 工程不是同一套）」在实现上落到两个纯函数上（见 `composeprofile.go`）：
//
//	composeArgvOf(entry, withFile)  ← 拼 argv（-f 的老条件原样保留，--profile 只在显式选择时加）
//	composeEnvOf(entry, withFile)   ← 多文件时给出 COMPOSE_FILE（单文件 ⇒ nil）
//
// 三条判据（与 `verify` 侧同口径）：
//  1. 没选 profile / 单文件 ⇒ argv 与今天逐字节相同；
//  2. 选了 profile ⇒ `--profile` 真的出现在每个启停命令的 argv 里；
//  3. 多文件 ⇒ 只设 env、argv 不变。
//
// 反证：把 `composeArgvOf` 里的 `invocation.Argv` 改回"直接 append -f"（丢掉 profile）⇒
// 第 2 条红；把 `composeEnvOf` 的 `EnvIsEmpty` 判据删掉（无条件设 COMPOSE_FILE）⇒ 第 1/3 条红。

// profileEnv 造一个"启停面全部换成本地假件"的 Env（不读盘、不起子进程）。
//
// entry 指向 t.TempDir() 下真实存在的文件：`composeArgv` 的 `-f` 条件是 `fileExists(entry)`，
// 文件不存在时 argv 里根本没有 `-f`，判据会以另一种方式通过（等于没测）。
func profileEnv(t *testing.T, entry string) Env {
	t.Helper()
	env := Env{Deps: Deps{Home: t.TempDir()}, AppDir: t.TempDir()}
	env.ComposeArgv = func(string) []string { return []string{"docker", "compose"} }
	return env
}

// writeCompose 在临时目录里写一份 compose 文件并返回它的路径。
func writeCompose(t *testing.T, dir string, name string, body string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestComposeArgvNoProfileIsByteIdentical 是判据 1（启停面）：
// **没选 profile ⇒ argv 与改造前逐字节相同**（`<compose> -f <entry>`）。
func TestComposeArgvNoProfileIsByteIdentical(t *testing.T) {
	dir := t.TempDir()
	entry := writeCompose(t, dir, "compose.yaml", "services:\n  web:\n    image: nginx\n")
	env := profileEnv(t, entry)

	got := env.composeArgv(entry)
	want := []string{"docker", "compose", "-f", entry}
	if strings.Join(got, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("argv 变了\n  参考: %v\n  Go  : %v", want, got)
	}
	// `-f` 的既有条件：entry 不是存在的文件时**不带** -f（老行为，不许被这次改动带跑）。
	missing := filepath.Join(dir, "nope.yaml")
	if got := env.composeArgv(missing); strings.Join(got, "\x00") != "docker\x00compose" {
		t.Fatalf("entry 不存在时不该带 -f：%v", got)
	}
}

// TestComposeArgvCarriesSelectedProfiles 是判据 2（启停面）：
// **选了 profile ⇒ `--profile` 真的进 argv**，且启停面每条命令都从这一个函数出来。
func TestComposeArgvCarriesSelectedProfiles(t *testing.T) {
	dir := t.TempDir()
	entry := writeCompose(t, dir, "compose.yaml", "services:\n  web:\n    image: nginx\n")
	env := profileEnv(t, entry)
	env.ComposeProfiles = func(string) []string { return []string{"frontend", "debug"} }

	got := env.composeArgv(entry)
	want := []string{"docker", "compose", "-f", entry,
		"--profile", "frontend", "--profile", "debug"}
	if strings.Join(got, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("argv 没带 profile\n  参考: %v\n  Go  : %v", want, got)
	}
	// 启停面的三个动作（up -d / ps / logs）都只是在它后面接子命令 —— 断言接完之后
	// profile 仍然在**子命令之前**（compose 的全局选项规矩）。
	up := append(append([]string{}, got...), "up", "-d")
	if index := indexOf(up, "--profile"); index < 0 || index > len(up)-5 {
		t.Fatalf("--profile 位置不对（必须在子命令之前）：%v", up)
	}
	ps := append(append([]string{}, got...), "ps", "--format", "{{.Service}} {{.State}}")
	if index := indexOf(ps, "--profile"); index < 0 || index > len(ps)-6 {
		t.Fatalf("--profile 位置不对（必须在子命令之前）：%v", ps)
	}
}

// indexOf 找 token 的下标（找不到 ⇒ -1）。
func indexOf(argv []string, token string) int {
	for index, item := range argv {
		if item == token {
			return index
		}
	}
	return -1
}

// TestComposeEnvSingleFileSetsNothing 是判据 3（启停面，单文件半边）：
// **单文件 ⇒ 不设 COMPOSE_FILE**（连一个键都不加）。
func TestComposeEnvSingleFileSetsNothing(t *testing.T) {
	dir := t.TempDir()
	entry := writeCompose(t, dir, "compose.yaml", "services:\n  web:\n    image: nginx\n")
	env := profileEnv(t, entry)
	env.EnvOf = func() map[string]string { return map[string]string{"PATH": "/usr/bin"} }
	// Discovery 报"只有主文件"（单文件工程）。
	env.ComposeDiscovery = func(primary string) compose.Project {
		return compose.Project{File: primary, Files: []string{primary}}
	}
	if got := env.composeEnvOf(entry, true); got != nil {
		t.Fatalf("单文件工程的 composeEnvOf 必须回 nil：%v", got)
	}
	// 没接 EnvOf（老装配）⇒ 也是 nil。
	bare := profileEnv(t, entry)
	if got := bare.composeEnvOf(entry, true); got != nil {
		t.Fatalf("没接 EnvOf 时 composeEnvOf 必须回 nil：%v", got)
	}
}

// TestComposeEnvMultiFileSetsComposeFile 是判据 3（启停面，多文件半边）：
// **多文件 ⇒ 只设 COMPOSE_FILE、argv 不变**。
func TestComposeEnvMultiFileSetsComposeFile(t *testing.T) {
	dir := t.TempDir()
	entry := writeCompose(t, dir, "compose.yaml", "services:\n  web:\n    image: nginx\n")
	override := filepath.Join(dir, "compose.override.yaml")
	env := profileEnv(t, entry)
	env.EnvOf = func() map[string]string { return map[string]string{"PATH": "/usr/bin"} }
	env.ComposeDiscovery = func(primary string) compose.Project {
		return compose.Project{File: primary, Files: []string{primary, override}}
	}
	got := env.composeEnvOf(entry, true)
	if got == nil {
		t.Fatal("多文件工程的 composeEnvOf 必须非 nil")
	}
	want := entry + compose.ComposeFileSeparator() + override
	if got[compose.ComposeEnvName] != want {
		t.Fatalf("COMPOSE_FILE = %q（要 %q）", got[compose.ComposeEnvName], want)
	}
	if got["PATH"] != "/usr/bin" {
		t.Fatalf("base 环境被抹掉了：%v", got)
	}
	if len(got) != 2 {
		t.Fatalf("多文件应只多加一个键：%v", got)
	}
	// **argv 一个字节都不许动**（Extras 只经 env 生效）。
	argvWithExtras := env.composeArgv(entry)
	wantArgv := []string{"docker", "compose", "-f", entry}
	if strings.Join(argvWithExtras, "\x00") != strings.Join(wantArgv, "\x00") {
		t.Fatalf("多文件改了 argv\n  参考: %v\n  Go  : %v", wantArgv, argvWithExtras)
	}
}

// TestRunComposeUsesEnvPrimitiveOnlyWhenNeeded 钉"启停面也是同一套回落口径"：
// env 非空且接了 RunWithEnv ⇒ 走它；否则（env 空 / 没接）⇒ 走老 runner。
func TestRunComposeUsesEnvPrimitiveOnlyWhenNeeded(t *testing.T) {
	dir := t.TempDir()
	entry := writeCompose(t, dir, "compose.yaml", "services:\n  web:\n    image: nginx\n")
	env := profileEnv(t, entry)

	runCalls, envCalls := 0, 0
	env.Run = func(argv []string, cwd string, timeout time.Duration) (int, string) {
		runCalls++
		return 0, ""
	}
	env.RunWithEnv = func(argv []string, cwd string, values map[string]string,
		timeout time.Duration) (int, string) {
		envCalls++
		return 0, ""
	}

	// env 为空 ⇒ 走老 runner。
	if _, _ = env.runCompose([]string{"docker", "compose", "ps"}, "", nil, time.Second); runCalls != 1 || envCalls != 0 {
		t.Fatalf("env 为空时不该走 RunWithEnv（run=%d env=%d）", runCalls, envCalls)
	}
	// env 非空 ⇒ 走 RunWithEnv。
	if _, _ = env.runCompose([]string{"docker", "compose", "ps"}, "",
		map[string]string{"A": "b"}, time.Second); envCalls != 1 {
		t.Fatalf("env 非空时应走 RunWithEnv（env=%d）", envCalls)
	}
}

// TestSystemEnvWiresProfileSeams 钉生产装配**真的接上了**这三条缝。
//
// 为什么必须单列一条：单测自己喂假件只能证明"收到这个输入会怎样"，证明不了"生产上会不会
// 收到"（go-lessons 第 218 条：判据自己喂假件 ⇒ 证明不了接线）。
func TestSystemEnvWiresProfileSeams(t *testing.T) {
	env := SystemEnv(t.TempDir())
	if env.RunWithEnv == nil {
		t.Fatal("SystemEnv 没接 RunWithEnv")
	}
	if env.EnvOf == nil {
		t.Fatal("SystemEnv 没接 EnvOf")
	}
	if env.ComposeDiscovery == nil {
		t.Fatal("SystemEnv 没接 ComposeDiscovery")
	}
	// EnvOf 必须给**完整**环境（不是只给要加的那几个键）：只给一个键会把 PATH 抹掉。
	base := env.EnvOf()
	if len(base) == 0 {
		t.Fatal("EnvOf 回了空表（proc.Options.Env 传表就不再继承父进程环境）")
	}
	if _, present := base["PATH"]; !present {
		t.Fatalf("EnvOf 的表里没有 PATH（子进程会起不来）：%d 个键", len(base))
	}
	// ComposeProfiles **刻意留 nil**（本卡不做产品面：不自动选 profile）。
	if env.ComposeProfiles != nil {
		t.Fatal("本卡边界是「不自动选 profile」：SystemEnv 不该接 ComposeProfiles")
	}
}

// TestStatusFaceUsesSameArgvAsComposeArgv 钉"状态/启动/日志三条路用的是同一个 argv 出口"。
//
// 判据是**假 runner 收到的 argv**（不是"调了哪个函数"）：只要有一处自己拼 argv，
// 这里就会看见一个不带 profile 的形状。
func TestStatusFaceUsesSameArgvAsComposeArgv(t *testing.T) {
	dir := t.TempDir()
	entry := writeCompose(t, dir, "compose.yaml", "services:\n  web:\n    image: nginx\n")
	env := profileEnv(t, entry)
	env.ComposeProfiles = func(string) []string { return []string{"frontend"} }
	env.EnvOf = func() map[string]string { return map[string]string{"PATH": "/usr/bin"} }
	env.ComposeDiscovery = func(primary string) compose.Project {
		return compose.Project{File: primary,
			Files: []string{primary, filepath.Join(dir, "compose.override.yaml")}}
	}

	argvSeen := []string{}
	envSeen := []map[string]string{}
	env.RunWithEnv = func(argv []string, cwd string, values map[string]string,
		timeout time.Duration) (int, string) {
		argvSeen = append(argvSeen, strings.Join(argv, " "))
		copied := map[string]string{}
		for key, value := range values {
			copied[key] = value
		}
		envSeen = append(envSeen, copied)
		return 0, "web running"
	}
	env.Run = func(argv []string, cwd string, timeout time.Duration) (int, string) {
		argvSeen = append(argvSeen, strings.Join(argv, " "))
		envSeen = append(envSeen, nil)
		return 0, "web running"
	}

	item := registry.NewItem(registry.Deployed)
	item.Set("id", "dprofile001")
	item.Set("name", "profile")
	item.Set("form", "compose")
	item.Set("root", dir)
	item.Set("entry", entry)

	status := env.Status(item, nil, nil)
	if status["state"] != "running" {
		t.Fatalf("Status 没按 compose 面跑：%v", status)
	}
	if len(argvSeen) == 0 {
		t.Fatal("Status 一次 runner 都没调")
	}
	// 每条 argv 都必须带 `--profile frontend`；且 env 里都带 COMPOSE_FILE。
	for index, argv := range argvSeen {
		if !strings.Contains(argv, "--profile frontend") {
			t.Fatalf("第 %d 条 argv 没带 profile：%s", index, argv)
		}
		if envSeen[index] == nil || envSeen[index][compose.ComposeEnvName] == "" {
			t.Fatalf("第 %d 条 argv 没带 COMPOSE_FILE：%s", index, argv)
		}
	}
}
