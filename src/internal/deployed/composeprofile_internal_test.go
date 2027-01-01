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

func TestComposeArgvNoProfileIsByteIdentical(t *testing.T) {
	dir := t.TempDir()
	entry := writeCompose(t, dir, "compose.yaml", "services:\n  web:\n    image: nginx\n")
	env := profileEnv(t, entry)

	got := env.composeArgv(entry)
	want := []string{"docker", "compose", "-f", entry}
	if strings.Join(got, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("argv 变了\n  参考: %v\n  Go  : %v", want, got)
	}
	missing := filepath.Join(dir, "nope.yaml")
	if got := env.composeArgv(missing); strings.Join(got, "\x00") != "docker\x00compose" {
		t.Fatalf("entry 不存在时不该带 -f：%v", got)
	}
}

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
	up := append(append([]string{}, got...), "up", "-d")
	if index := indexOf(up, "--profile"); index < 0 || index > len(up)-5 {
		t.Fatalf("--profile 位置不对（必须在子命令之前）：%v", up)
	}
	ps := append(append([]string{}, got...), "ps", "--format", "{{.Service}} {{.State}}")
	if index := indexOf(ps, "--profile"); index < 0 || index > len(ps)-6 {
		t.Fatalf("--profile 位置不对（必须在子命令之前）：%v", ps)
	}
}

func indexOf(argv []string, token string) int {
	for index, item := range argv {
		if item == token {
			return index
		}
	}
	return -1
}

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
	bare := profileEnv(t, entry)
	if got := bare.composeEnvOf(entry, true); got != nil {
		t.Fatalf("没接 EnvOf 时 composeEnvOf 必须回 nil：%v", got)
	}
}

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
	argvWithExtras := env.composeArgv(entry)
	wantArgv := []string{"docker", "compose", "-f", entry}
	if strings.Join(argvWithExtras, "\x00") != strings.Join(wantArgv, "\x00") {
		t.Fatalf("多文件改了 argv\n  参考: %v\n  Go  : %v", wantArgv, argvWithExtras)
	}
}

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

	if _, _ = env.runCompose([]string{"docker", "compose", "ps"}, "", nil, time.Second); runCalls != 1 || envCalls != 0 {
		t.Fatalf("env 为空时不该走 RunWithEnv（run=%d env=%d）", runCalls, envCalls)
	}
	if _, _ = env.runCompose([]string{"docker", "compose", "ps"}, "",
		map[string]string{"A": "b"}, time.Second); envCalls != 1 {
		t.Fatalf("env 非空时应走 RunWithEnv（env=%d）", envCalls)
	}
}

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
	base := env.EnvOf()
	if len(base) == 0 {
		t.Fatal("EnvOf 回了空表（proc.Options.Env 传表就不再继承父进程环境）")
	}
	if _, present := base["PATH"]; !present {
		t.Fatalf("EnvOf 的表里没有 PATH（子进程会起不来）：%d 个键", len(base))
	}
	if env.ComposeProfiles != nil {
		t.Fatal("本卡边界是「不自动选 profile」：SystemEnv 不该接 ComposeProfiles")
	}
}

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
