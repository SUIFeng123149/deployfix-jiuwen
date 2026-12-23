package deployed

// M0 · P3（登记形态）的判据：**「界面管不了」的形态明说不支持，且一次 runner 都不调**。
//
// 对应的施工卡：docs/dev/deploy-coverage-plan.md 的 P3。
// 变更前 backfill 把 k8s / helm / dockerfile 都登记成 form=compose ⇒「我的项目」一按状态就
// 去 `docker compose ps`（工程里根本没有 compose 文件），用户看到的是「compose ps 失败」。
//
// 反证：把 manage.go 的 ManageFaces 挖空成恒返回 FaceLocal，本文件四条用例全红
// （Start/Stop/Logs 会去跑 runner 或本地路径、Status 会走本地面）。
//
// 判据只喂登记的 form + 假 runner / 假 spawner，不读盘、不起子进程。

import (
	"strings"
	"testing"
	"time"

	"deployfix/src/internal/registry"
)

// manageItem 造一条登记（只填判据用得上的格）。
func manageItem(form, root string, cmds ...[]string) *registry.Item {
	item := registry.NewItem(registry.Deployed)
	item.Set("id", "dmanage0001")
	item.Set("name", "manage")
	item.Set("form", form)
	item.Set("root", root)
	item.Set("start_cwd", root)
	if len(cmds) > 0 {
		rows := make([]any, 0, len(cmds))
		for _, argv := range cmds {
			row := make([]any, 0, len(argv))
			for _, token := range argv {
				row = append(row, token)
			}
			rows = append(rows, row)
		}
		item.Set("start_cmds", rows)
	}
	return item
}

// manageEnv 造一个「把所有执行面都换成本地假件」的 Env —— run/spawn 各自数调用次数。
func manageEnv(t *testing.T) (Env, *int, *int) {
	t.Helper()
	runCalls := 0
	spawnCalls := 0
	env := Env{Deps: Deps{Home: t.TempDir()}, AppDir: t.TempDir()}
	env.ComposeArgv = func(entry string) []string {
		return []string{"docker", "compose"}
	}
	env.Run = func(argv []string, cwd string, timeout time.Duration) (int, string) {
		runCalls++
		return 0, "web running"
	}
	env.Spawn = func(argv []string, cwd string, item *registry.Item) (bool, string, int) {
		spawnCalls++
		return true, "spawned", 4242
	}
	return env, &runCalls, &spawnCalls
}

// TestManageFacesMapping 钉住 form → 界面面的映射（纯函数）。
func TestManageFacesMapping(t *testing.T) {
	cases := []struct {
		form string
		want string
	}{
		// 老数据的主体：容器面，行为必须与今天逐字节相同。
		{"compose", FaceContainers},
		// 本地面（外加老登记里那些认不出的取值 —— 今天也是按本地面管的）。
		{"local", FaceLocal},
		{"", FaceLocal},
		{"script", FaceLocal},
		{"unknown", FaceLocal},
		// M0 起按 deploy_method 写真实值的那几档：界面不管，明说不支持。
		//
		// ⚠ M3 · D3 之后 dockerfile **仍然映射成 FaceNone**：ManageFaces 回答的是
		// 「有没有 compose 那个面可跑」，而 dockerfile 的只读容器面是**另一条**分流
		// （dockerfileFaceStatus，接在 unsupportedFace **之前**）。映射本身一个字节未改，
		// 所以 web 侧 backfill_form_internal_test.go 的 「写入值 → 面」对账仍然成立。
		{"dockerfile", FaceNone},
		{"helm", FaceNone},
		{"k8s", FaceNone},
		{"systemd", FaceNone},
	}
	for _, item := range cases {
		t.Run(item.form, func(t *testing.T) {
			if got := ManageFaces(item.form); got != item.want {
				t.Fatalf("ManageFaces(%q)=%q（要 %q）", item.form, got, item.want)
			}
		})
	}
}

// TestUnsupportedFormsNeverRunCompose 是这张卡的主判据：
// k8s / helm / systemd 登记 ⇒ Start / Stop / Logs / Status **四个动作**
// 都回「不支持在界面管理，请用 CLI」，而且 **runner 与 spawner 的调用次数都是 0**。
//
// ⚠ M3 · D3 起 **dockerfile 不在这一条里**：它有了自己的只读容器面
// （`docker ps --filter label=com.docker.compose.project=…`），判据搬到
// `dockerfileface_internal_test.go`（那条用例同时钉住「一次 compose 都不跑」）。
func TestUnsupportedFormsNeverRunCompose(t *testing.T) {
	for _, form := range []string{"k8s", "helm", "systemd"} {
		form := form
		t.Run(form, func(t *testing.T) {
			env, runCalls, spawnCalls := manageEnv(t)
			// root 指向一个**存在**的目录：否则「工程目录不在了」会掩盖判据
			// （容器面那条分支要求 isDir(root)）。用 t.TempDir() 保证存在。
			item := manageItem(form, t.TempDir(), [][]string{{"npm", "run", "dev"}}...)

			start := env.Start(item)
			if start["ok"] != false {
				t.Fatalf("Start 必须回不支持（ok=false），实际 %v", start)
			}
			if message := strOf(start["message"]); !strings.Contains(message, "不支持在界面") ||
				!strings.Contains(message, "CLI") {
				t.Fatalf("Start 的文案要说清「不支持在界面 + 请用 CLI」，实际 %q", message)
			}

			stop := env.Stop(item)
			if stop["ok"] != false {
				t.Fatalf("Stop 必须回不支持（ok=false），实际 %v", stop)
			}
			logs := env.Logs(item, 40)
			if logs["ok"] != false {
				t.Fatalf("Logs 必须回不支持（ok=false），实际 %v", logs)
			}
			status := env.Status(item, nil, nil)
			if state := strOf(status["state"]); state != "unknown" {
				t.Fatalf("Status 的状态必须是 unknown（认不出并不代表在跑），实际 %q", state)
			}
			if detail := strOf(status["detail"]); !strings.Contains(detail, "请用 CLI") {
				t.Fatalf("Status 的 detail 要说清请用 CLI，实际 %q", detail)
			}
			// **最硬的一条**：一次 runner / spawner 都不许调 —— 这正是「折叠成 compose」的病灶。
			if *runCalls != 0 {
				t.Fatalf("这一档不许跑任何命令（runner 被调了 %d 次）", *runCalls)
			}
			if *spawnCalls != 0 {
				t.Fatalf("这一档不许起任何进程（spawner 被调了 %d 次）", *spawnCalls)
			}
		})
	}
}

// TestComposeFormStillRunsComposePs 钉住「老数据行为不变」：form=compose 仍然只走容器面。
func TestComposeFormStillRunsComposePs(t *testing.T) {
	env, runCalls, spawnCalls := manageEnv(t)
	item := manageItem("compose", t.TempDir())
	status := env.Status(item, nil, nil)
	if state := strOf(status["state"]); state != "running" {
		t.Fatalf("compose 面应当按 compose ps 判 running，实际 %q（%v）", state, status)
	}
	if *runCalls != 1 {
		t.Fatalf("compose 形态应当只跑一次 compose ps，实际 %d 次", *runCalls)
	}
	if *spawnCalls != 0 {
		t.Fatalf("compose 形态不该起本地进程（spawner 被调了 %d 次）", *spawnCalls)
	}
	// 启动：compose 面走 compose up -d（一次 runner）。
	start := env.Start(item)
	if start["ok"] != true {
		t.Fatalf("compose 形态的 Start 应当成功，实际 %v", start)
	}
	if *runCalls != 2 {
		t.Fatalf("Start 之后应当共 2 次 runner（ps + up -d），实际 %d 次", *runCalls)
	}
}

// TestLocalFormStillGoesLocal 钉住本地面：form=local 不跑 compose，也不被当成不支持。
func TestLocalFormStillGoesLocal(t *testing.T) {
	env, runCalls, _ := manageEnv(t)
	item := manageItem("local", t.TempDir(), []string{"npm", "run", "dev"})
	status := env.Status(item, nil, nil)
	if state := strOf(status["state"]); state == "running" {
		t.Fatalf("本地面没有监听端口时不该报 running：%v", status)
	}
	if *runCalls != 0 {
		t.Fatalf("本地面不许跑 compose 命令（runner 被调了 %d 次）", *runCalls)
	}
	// 认不出的老取值（例如空串）也按本地面管 —— 不许突然变成「不支持」。
	legacy := manageItem("", t.TempDir(), []string{"npm", "run", "dev"})
	if message, unsupported := unsupportedFace(legacy, "启动"); unsupported {
		t.Fatalf("空 form 的老登记不该被当成不支持，实际 %q", message)
	}
}
