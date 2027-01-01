package deployed

import (
	"strings"
	"testing"
	"time"

	"deployfix/src/internal/registry"
)

// dockerfileEnv 造一个只记账的 Env（`docker ps` 的输出由注入给定）。
func dockerfileEnv(t *testing.T, output string, code int) (Env, *[][]string) {
	t.Helper()
	calls := [][]string{}
	env := Env{Deps: Deps{Home: t.TempDir()}, AppDir: t.TempDir()}
	env.ComposeArgv = func(string) []string { return []string{"docker", "compose"} }
	env.Run = func(argv []string, cwd string, timeout time.Duration) (int, string) {
		calls = append(calls, append([]string{}, argv...))
		return code, output
	}
	return env, &calls
}

func dockerfileItem(root string) *registry.Item {
	item := registry.NewItem(registry.Deployed)
	item.Set("id", "ddockerfile01")
	item.Set("name", "webimg")
	item.Set("form", "dockerfile")
	item.Set("root", root)
	return item
}

func TestDockerfileStatusNeverRunsCompose(t *testing.T) {
	root := t.TempDir()
	env, calls := dockerfileEnv(t, "webimg-1|running", 0)
	item := dockerfileItem(root)

	status := env.Status(item, nil, nil)
	if state := strOf(status["state"]); state != "running" {
		t.Fatalf("dockerfile 登记应当有真的状态面（running），实际 %q：%v", state, status)
	}
	if len(*calls) != 1 {
		t.Fatalf("应当只问一次 docker（docker ps），实际 %d 次：%v", len(*calls), *calls)
	}
	argv := (*calls)[0]
	if len(argv) < 2 || argv[0] != "docker" || argv[1] != "ps" {
		t.Fatalf("dockerfile 形态必须走 docker ps，实际 %v", argv)
	}
	joined := strings.Join(argv, " ")
	if !strings.Contains(joined, "--filter label="+"com.docker.compose.project"+"=") {
		t.Fatalf("必须按既有项目标签筛（label=com.docker.compose.project=<名字>），实际 %q", joined)
	}
	for _, call := range *calls {
		for _, token := range call {
			if token == "compose" {
				t.Fatalf("dockerfile 形态**绝不跑 compose**，实际调了：%v", call)
			}
		}
	}
}

func TestDockerfileStatusReportsStoppedContainers(t *testing.T) {
	env, _ := dockerfileEnv(t, "webimg-1|exited\nwebimg-2|exited", 0)
	status := env.Status(dockerfileItem(t.TempDir()), nil, nil)
	if state := strOf(status["state"]); state != "stopped" {
		t.Fatalf("容器都在但都停了应当是 stopped，实际 %q：%v", state, status)
	}
}

func TestDockerfileStatusWithNoContainers(t *testing.T) {
	env, _ := dockerfileEnv(t, "", 0)
	status := env.Status(dockerfileItem(t.TempDir()), nil, nil)
	if state := strOf(status["state"]); state != "stopped" {
		t.Fatalf("没有容器应当回 stopped，实际 %q：%v", state, status)
	}
	detail := strOf(status["detail"])
	if !strings.Contains(detail, "com.docker.compose.project") {
		t.Errorf("文案要点名按哪个标签筛的（用户才知道为什么没找到）：%q", detail)
	}
}

func TestDockerfileStatusWithoutProjectRefusesToGuess(t *testing.T) {
	env, calls := dockerfileEnv(t, "some-other-container|running", 0)
	item := dockerfileItem(t.TempDir())
	status, handled := env.dockerfileFaceStatusWithProject(item, "")
	if !handled {
		t.Fatal("这一档必须被 dockerfile 面接住（handled=true）")
	}
	if state := strOf(status["state"]); state != "unknown" {
		t.Fatalf("算不出项目名必须回 unknown（确认不了），实际 %q：%v", state, status)
	}
	detail := strOf(status["detail"])
	if !strings.Contains(detail, "确认不了") {
		t.Errorf("文案必须说「确认不了」（三态纪律），实际 %q", detail)
	}
	if len(*calls) != 0 {
		t.Fatalf("算不出项目名时**一次 docker 都不许问**（否则就是瞎筛），实际 %d 次：%v",
			len(*calls), *calls)
	}
}

func TestDockerfileStatusWithoutRootRefusesToGuess(t *testing.T) {
	env, calls := dockerfileEnv(t, "some-other-container|running", 0)
	status := env.Status(dockerfileItem(""), nil, nil)
	if state := strOf(status["state"]); state != "unknown" {
		t.Fatalf("没有工程目录必须回 unknown，实际 %q：%v", state, status)
	}
	if len(*calls) != 0 {
		t.Fatalf("没有工程目录时**一次 docker 都不许问**，实际 %d 次：%v", len(*calls), *calls)
	}
}

func TestDockerfileStatusToolMissingSaysUnknown(t *testing.T) {
	env, _ := dockerfileEnv(t, "", -1)
	status := env.Status(dockerfileItem(t.TempDir()), nil, nil)
	if state := strOf(status["state"]); state != "unknown" {
		t.Fatalf("docker 不在 PATH 时必须回 unknown，实际 %q：%v", state, status)
	}
	detail := strOf(status["detail"])
	if strings.Contains(detail, "已停止") || strings.Contains(detail, "没在跑") {
		t.Errorf("工具缺失不许折成「已停止 / 没在跑」：%q", detail)
	}
	if !strings.Contains(detail, "确认不了") {
		t.Errorf("必须如实说「确认不了」：%q", detail)
	}
}

func TestComposeFormNeverTakesTheDockerfileFace(t *testing.T) {
	env, calls := dockerfileEnv(t, "web-1|running", 0)
	item := registry.NewItem(registry.Deployed)
	item.Set("id", "dcompose0001")
	item.Set("name", "legacy")
	item.Set("form", "compose")
	item.Set("root", t.TempDir())
	status := env.Status(item, nil, nil)
	if state := strOf(status["state"]); state != "running" {
		t.Fatalf("compose 面应当按 compose ps 判 running，实际 %q：%v", state, status)
	}
	if len(*calls) != 1 {
		t.Fatalf("compose 形态应当只跑一次 compose ps，实际 %d 次：%v", len(*calls), *calls)
	}
	for _, call := range *calls {
		hasComposeToken := false
		for _, token := range call {
			if token == "compose" {
				hasComposeToken = true
				break
			}
		}
		if !hasComposeToken {
			t.Fatalf("compose 形态必须跑 compose（不许被 dockerfile 面抢走）：%v", call)
		}
	}
}
