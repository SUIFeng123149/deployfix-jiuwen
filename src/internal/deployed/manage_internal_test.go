package deployed

import (
	"strings"
	"testing"
	"time"

	"deployfix/src/internal/registry"
)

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

func TestManageFacesMapping(t *testing.T) {
	cases := []struct {
		form string
		want string
	}{
		// 老数据的主体：容器面，行为必须与今天逐字节相同。
		{"compose", FaceContainers},
		{"local", FaceLocal},
		{"", FaceLocal},
		{"script", FaceLocal},
		{"unknown", FaceLocal},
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

func TestUnsupportedFormsNeverRunCompose(t *testing.T) {
	for _, form := range []string{"k8s", "helm", "systemd"} {
		form := form
		t.Run(form, func(t *testing.T) {
			env, runCalls, spawnCalls := manageEnv(t)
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
	legacy := manageItem("", t.TempDir(), []string{"npm", "run", "dev"})
	if message, unsupported := unsupportedFace(legacy, "启动"); unsupported {
		t.Fatalf("空 form 的老登记不该被当成不支持，实际 %q", message)
	}
}
