package deployed

// M3 · D3 判据：**dockerfile 登记不再跑 compose，而是走 `docker ps --filter label=…`**。
//
// 这是本卡唯一的核心断言，也是 M0 · P3 留下的那格缺口的收口：
// 变更前 `form=dockerfile` ⇒ `unsupportedFace` ⇒ 状态永远是「不支持在界面管理」；
// 变更后 ⇒ 真的去问 docker（按既有项目标签筛），**一条 compose 命令都不跑**。
//
// 反证（挖空必红）：
//   - 把 `Status` 里 `dockerfileFaceStatus` 那个分支删掉 ⇒
//     TestDockerfileStatusNeverRunsCompose 红（form=dockerfile 又回到「不支持」）；
//   - 把 `dockerfileFaceStatus` 里的 `docker ps --filter label=…` 换成 compose argv ⇒
//     TestDockerfileStatusNeverRunsCompose 红（calls 里出现 compose）；
//   - 把「算不出项目名 ⇒ 确认不了」这档删掉（改成用空标签去筛）⇒
//     TestDockerfileStatusWithoutProjectRefusesToGuess 红。
//
// 判据只喂假 runner（argv 逐字进 calls）+ 临时目录，不起真子进程。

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

// dockerfileItem 造一条 dockerfile 登记（root 必须**真存在**，否则会走「目录不在了」那档）。
func dockerfileItem(root string) *registry.Item {
	item := registry.NewItem(registry.Deployed)
	item.Set("id", "ddockerfile01")
	item.Set("name", "webimg")
	item.Set("form", "dockerfile")
	item.Set("root", root)
	return item
}

// 主判据：dockerfile 登记 ⇒ 状态查询走 `docker ps --filter label=…`，**不跑 compose**。
func TestDockerfileStatusNeverRunsCompose(t *testing.T) {
	root := t.TempDir()
	// 项目名来自 MiddlewareProjectName（这个目录没有任何 compose 事实）⇒ 兜底 deployfix-<目录名>，
	// 非空 ⇒ 会真的去问 docker。输出给一个在跑的容器，状态应当是 running。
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
	// **最硬的一条**：一次 compose 都不许跑（这正是 M0 之前的病灶）。
	// ⚠ 判据看的是 **argv 元素**，不是整串：项目标签 `com.docker.compose.project` 里也有
	// "compose" 这几个字，按整串匹配会把正确的调用误判成违规（第一版就是这么红的）。
	for _, call := range *calls {
		for _, token := range call {
			if token == "compose" {
				t.Fatalf("dockerfile 形态**绝不跑 compose**，实际调了：%v", call)
			}
		}
	}
}

// 容器都在、但都停了 ⇒ stopped（不是 running，也不是 unknown）。
func TestDockerfileStatusReportsStoppedContainers(t *testing.T) {
	env, _ := dockerfileEnv(t, "webimg-1|exited\nwebimg-2|exited", 0)
	status := env.Status(dockerfileItem(t.TempDir()), nil, nil)
	if state := strOf(status["state"]); state != "stopped" {
		t.Fatalf("容器都在但都停了应当是 stopped，实际 %q：%v", state, status)
	}
}

// 一个容器都没有 ⇒ stopped，且文案要说清是「按项目标签没找到」。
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

// 算不出项目名 ⇒ **不瞎筛**，如实回「确认不了」（空标签会把这台机器所有容器都列出来）。
//
// 直接喂 `dockerfileFaceStatusWithProject(item, "")`（算名字那一步依赖 intake 与磁盘，
// 而这条断言要的恰恰是「压根没去问 docker」）。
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

// 工程目录不在了 ⇒ 同样回「确认不了」且**一次 docker 都不问**（没有目录就没有可筛的范围）。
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

// 工具缺失（runner 返回 -1）⇒ 确认不了，**绝不**回「已停止 / 没在跑」。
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

// 老数据行为不变：form=compose 仍然只走 compose ps（**一次 docker ps 都不许出现**）。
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
