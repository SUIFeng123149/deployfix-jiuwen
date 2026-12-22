package deployed

// v0.56.105：`form.go`（一个部署的**三个面**：容器 / 本地 / 中间件）与
// `startwrap.go`（折掉 `cmd /c start ""` 那层窗口包装）的判据。
//
// 这两条都是"用户报的那两句话"的直接落点，**判据本身**要能被单独钉住 ——
// 金标域那几条用例只覆盖"纯容器 / 纯本地"，混合形态在参考实现里不存在。

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"deployfix/src/internal/registry"
)

func layoutItem(t *testing.T, form, root string, cmds ...[]string) *registry.Item {
	t.Helper()
	item := registry.NewItem(registry.Deployed)
	item.Set("id", "dlayout0001")
	item.Set("name", "mixed")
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

// TestLayoutOfThreeFaces 钉住 `layoutOf` 的四条形态。
//
// 现场（`D:\LabSystem`）就是第二行那种：`form=compose`（compose 里只有 mysql/redis），
// 前后端是两条本地命令 ⇒ 三个面**同时**在。v0.56.104 及以前把它当"纯容器"，
// `Start` 直接 `return e.composeAction(item, "up -d")`，后端那条 `java -jar` 一次都没跑过。
func TestLayoutOfThreeFaces(t *testing.T) {
	env := Env{}
	cases := []struct {
		name       string
		form       string
		cmds       [][]string
		containers bool
		local      bool
		pure       bool
	}{
		{"纯容器（compose 里装着应用）", "compose", nil, true, false, true},
		{"混合（compose 装着中间件 + 本地两条命令）", "compose",
			[][]string{{"cmd", "/c", "start", "", "java", "-jar", "ruoyi-admin.jar"},
				{"cmd", "/c", "npm", "run", "dev"}}, true, true, false},
		{"纯本地", "local", [][]string{{"cmd", "/c", "start-server.cmd"}}, false, true, false},
		// 只有容器命令 ⇒ **不许**把 `docker compose up -d` 当本地面记进 procs.json。
		{"compose 形态但启动命令就是 compose 本身", "compose",
			[][]string{{"docker", "compose", "up", "-d"}}, true, false, true},
	}
	for _, item := range cases {
		t.Run(item.name, func(t *testing.T) {
			root := t.TempDir()
			lay := env.layoutOf(layoutItem(t, item.form, root, item.cmds...))
			if lay.containers != item.containers || lay.local != item.local {
				t.Fatalf("面判错了：containers=%v local=%v（要 %v/%v）",
					lay.containers, lay.local, item.containers, item.local)
			}
			if lay.pure() != item.pure {
				t.Fatalf("pure()=%v（要 %v）—— 判错会让 `Start` 整条短路", lay.pure(), item.pure)
			}
		})
	}
}

// TestLayoutCountsMiddlewareFile 中间件面来自项目内的 `.deployfix/middleware.json`。
func TestLayoutCountsMiddlewareFile(t *testing.T) {
	root := t.TempDir()
	item := layoutItem(t, "local", root, []string{"cmd", "/c", "start-server.cmd"})
	if lay := (Env{}).layoutOf(item); lay.mixed() {
		t.Fatalf("没有 middleware.json 时不该算混合：%+v", lay)
	}
	if err := os.MkdirAll(filepath.Join(root, middlewareDirName), 0o755); err != nil {
		t.Fatalf("建目录失败：%v", err)
	}
	text := `[{"argv":["docker","compose","up","-d","mysql"],"services":["mysql"],"tool":"docker"}]`
	if err := os.WriteFile(MiddlewareJSONPath(root), []byte(text), 0o644); err != nil {
		t.Fatalf("写 middleware.json 失败：%v", err)
	}
	lay := (Env{}).layoutOf(item)
	if len(lay.middleware) != 1 {
		t.Fatalf("中间件面必须读到 1 条，实际 %d：%+v", len(lay.middleware), lay)
	}
	if !lay.mixed() {
		t.Fatal("本地面 + 中间件面同时在 ⇒ 必须是混合")
	}
}

// TestStripStartWrapper 钉住折窗口包装的判据。
//
// 现场那条是 `["cmd","/c","start","","java","-jar","ruoyi-admin.jar"]`（空串是窗口标题）：
// 折掉之后 java 的 stdout/stderr 才归妙手（折之前它在一扇新窗口里，`deploy-logs/*.log`
// 是 0 字节，用户看到"启动了"却什么都没有）。
func TestStripStartWrapper(t *testing.T) {
	cases := []struct {
		name string
		in   []string
		want []string
		cut  bool
	}{
		{"带空窗口标题", []string{"cmd", "/c", "start", "", "java", "-jar", "ruoyi-admin.jar"},
			[]string{"java", "-jar", "ruoyi-admin.jar"}, true},
		{"没有窗口标题", []string{"cmd", "/c", "start", "npm", "run", "dev"},
			[]string{"npm", "run", "dev"}, true},
		{"大写也认", []string{"CMD", "/C", "START", "", "node", "server.js"},
			[]string{"node", "server.js"}, true},
		{"带路径的 cmd", []string{`C:\Windows\System32\cmd.exe`, "/c", "start", "", "java", "-jar", "a.jar"},
			[]string{"java", "-jar", "a.jar"}, true},
		// `start` 自己的开关：`/b`（不建新窗口）、`/min`、`/wait`。折不准就不折 ——
		// 折错会把开关当成程序名去 spawn。
		{"带开关不折", []string{"cmd", "/c", "start", "/b", "java", "-jar", "a.jar"},
			[]string{"cmd", "/c", "start", "/b", "java", "-jar", "a.jar"}, false},
		{"没有 start", []string{"cmd", "/c", "npm", "run", "dev"},
			[]string{"cmd", "/c", "npm", "run", "dev"}, false},
		{"不是 cmd", []string{"powershell.exe", "-File", "start.ps1"},
			[]string{"powershell.exe", "-File", "start.ps1"}, false},
		{"只有 start 没有程序", []string{"cmd", "/c", "start", ""},
			[]string{"cmd", "/c", "start", ""}, false},
	}
	for _, item := range cases {
		t.Run(item.name, func(t *testing.T) {
			got, cut := StripStartWrapper(item.in)
			if cut != item.cut {
				t.Fatalf("cut=%v（要 %v）", cut, item.cut)
			}
			if !reflect.DeepEqual(got, item.want) {
				t.Fatalf("折出来是 %v，要 %v", got, item.want)
			}
			if !cut && !reflect.DeepEqual(got, item.in) {
				t.Fatalf("不折的时候必须**原样**返回，实际 %v", got)
			}
		})
	}
}

// TestStripStartWrapperKeepsOriginalArgvOutOfSpawn 确认折出来的 argv 里不含 `start`。
func TestStripStartWrapperKeepsOriginalArgvOutOfSpawn(t *testing.T) {
	argv, cut := StripStartWrapper([]string{"cmd", "/c", "start", "", "java", "-jar", "x.jar"})
	if !cut {
		t.Fatal("这条必须折")
	}
	if joined := strings.Join(argv, " "); strings.Contains(joined, "start") {
		t.Fatalf("折完还剩 start：%q", joined)
	}
}

// TestMergeStatusFacesPartial 一面在跑一面不在 ⇒ `partial`（界面上是黄灯）。
//
// 为什么不能报 running：报"在跑"会让用户去点「打开」，打开的是一个后端全死的壳
// （现场 `index.html:3557` 那段注释就是这个口径）。
func TestMergeStatusFacesPartial(t *testing.T) {
	cases := []struct {
		name      string
		container string
		local     string
		want      string
	}{
		{"都在跑", "running", "running", "running"},
		{"都停了", "stopped", "stopped", "stopped"},
		{"容器在跑、本地没起", "running", "stopped", "partial"},
		{"本地在跑、容器没起", "stopped", "running", "partial"},
		{"容器在跑、本地未知", "running", "unknown", "partial"},
		{"认不清", "unknown", "unknown", "unknown"},
	}
	for _, item := range cases {
		t.Run(item.name, func(t *testing.T) {
			out := mergeStatusFaces(map[string]any{"state": item.container},
				map[string]any{"state": item.local})
			if got := strOf(out["state"]); got != item.want {
				t.Fatalf("state=%q（要 %q）", got, item.want)
			}
			if detail := strOf(out["detail"]); !strings.Contains(detail, "容器面") ||
				!strings.Contains(detail, "本地面") {
				t.Fatalf("detail 要把两个面都说出来，实际 %q", detail)
			}
		})
	}
}
