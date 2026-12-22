package deployed_test

import (
	"strings"
	"testing"

	"deployfix/src/internal/deployed"
	"deployfix/src/internal/procs"
	"deployfix/src/internal/registry"
)

// 不变量（金标之外那一半）：这一层最危险的错误是"把别人的端口当成本项目的"（会去杀别人的服务）
// 与"把别的项目说成可以随便杀"。金标把逐条场景钉住了，这里再钉两条纪律。

func TestAttributionNeverClaimsOtherProjectsPort(t *testing.T) {
	home := t.TempDir()
	// test 的活进程登记了 8080
	saveProcs(t, home, []*registry.Item{procItem(4321, "/tmp/df/test", 8080, "java -jar app.jar")})
	item := item(registry.Deployed, map[string]any{
		"id": "test2", "name": "test2", "root": "/tmp/df/test2", "port": 8080, "ports": []any{8080},
	})
	deployed.InvalidateTrackedCache()
	deployed.InvalidateListenerCache()
	deps := deployed.Deps{
		Home:     home,
		ProcDeps: procs.Deps{Alive: func(int) bool { return true }},
		PortOpen: func(int) bool { return true },
		Listeners: func() []deployed.Listener {
			return []deployed.Listener{{Proto: "tcp", Local: "0.0.0.0:8080", Port: 8080, PID: 4321}}
		},
	}
	result := deployed.PortAttribution(item, deps, nil, nil, nil)
	if len(result.Mine) != 0 {
		t.Fatalf("别的项目占着的端口不能算 mine：%v", result.Mine)
	}
	if len(result.Others) != 1 || result.Others[0]["project"] != "test" {
		t.Fatalf("应认出占用者是 test：%v", result.Others)
	}
}

func TestConflictReportTellsUserNotToKillRegisteredProject(t *testing.T) {
	home := t.TempDir()
	saveProcs(t, home, []*registry.Item{procItem(4321, "/tmp/df/test", 8080, "cmd /c run.bat")})
	items := []*registry.Item{item(registry.Deployed, map[string]any{
		"id": "test", "name": "test", "root": "/tmp/df/test", "port": 8080, "ports": []any{8080},
	})}
	if err := registry.Deployed.Save(home, items, "2026-09-19T00:00:00Z"); err != nil {
		t.Fatalf("写失败：%v", err)
	}
	deps := deployed.Deps{
		Home:     home,
		ProcDeps: procs.Deps{Alive: func(int) bool { return true }},
		Cmdline:  func(int) string { return "cmd /c run.bat" },
	}
	listeners := []deployed.Listener{{Proto: "tcp", Local: "0.0.0.0:8080", Port: 8080, PID: 4321}}
	report := deployed.PortConflictReport(8080, deps, listeners, nil)
	if report["registered"] != true {
		t.Fatalf("占用者是已登记项目 → registered=true：%v", report)
	}
	message, _ := report["message"].(string)
	for _, want := range []string{"不要直接 taskkill", "① 停掉", "② 换一个端口", "③ 取消"} {
		if !strings.Contains(message, want) {
			t.Errorf("话术里少了 %q：%s", want, message)
		}
	}
	// 未登记进程 → 也要说"不要直接杀"，但没有三个选择那套
	other := deployed.PortConflictReport(8080, deployed.Deps{
		Home: home, ProcDeps: procs.Deps{Alive: func(int) bool { return false }},
		Cmdline: func(int) string { return "random.exe" },
	}, []deployed.Listener{{Proto: "tcp", Port: 8080, PID: 9999}}, nil)
	if other["registered"] != false || !strings.Contains(mustString(other["message"]), "不要直接杀") {
		t.Fatalf("未登记进程的报告不对：%v", other)
	}
}

func TestDeclaredConflictsIgnoresRemoteAndSingletons(t *testing.T) {
	rows := []*registry.Item{
		item(registry.Deployed, map[string]any{"id": "a", "name": "a", "root": "/tmp/a", "port": 8080}),
		item(registry.Deployed, map[string]any{"id": "b", "name": "b", "root": "/tmp/b", "port": 8080}),
		item(registry.Deployed, map[string]any{"id": "c", "name": "c", "root": "/tmp/c", "port": 3000}),
		item(registry.Deployed, map[string]any{"id": "d", "name": "d", "root": "/srv/d", "port": 8080,
			"target": "prod"}),
	}
	got := deployed.DeclaredConflicts(rows)
	if len(got) != 1 || len(got[8080]) != 2 {
		t.Fatalf("只该报 a/b 的 8080 重叠（远程目标不参与）：%v", got)
	}
}

func TestParseSSKeepsLinesWithoutPID(t *testing.T) {
	rows := deployed.ParseSSListeners("LISTEN 0 100 *:5173 *:*\n")
	if len(rows) != 1 || rows[0].Port != 5173 || rows[0].PID != 0 {
		t.Fatalf("拿不到 pid 的行要保留（pid=0）：%v", rows)
	}
}

// TestDetailMatchesIdOrNameAndReportsMiss：详情抽屉的两条判据（P3 第一块接线）。
//
//   - `id` 与 `name` **都认**（参考实现的 `dp.get` 就是这么比的）；
//   - 找不到 → `(nil, false)`（HTTP 层翻成 404「没有这个项目：…」，**不是**空对象）。
func TestDetailMatchesIdOrNameAndReportsMiss(t *testing.T) {
	home := t.TempDir()
	items := []*registry.Item{item(registry.Deployed, map[string]any{
		"id": "dep-1", "name": "demo", "root": "/tmp/df/demo", "form": "local",
	})}
	if err := registry.Deployed.Save(home, items, "2026-09-19T00:00:00Z"); err != nil {
		t.Fatalf("写 deployed.json 失败：%v", err)
	}
	env := deployed.Env{Deps: deployed.Deps{Home: home,
		ProcDeps:  procs.Deps{Alive: func(int) bool { return false }},
		PortOpen:  func(int) bool { return false },
		Listeners: func() []deployed.Listener { return nil }}}
	for _, key := range []string{"dep-1", "demo"} {
		payload, found := env.Detail(key)
		if !found {
			t.Fatalf("%s 应当能查到（id 与 name 都认）", key)
		}
		for _, want := range []string{"item", "status", "conflicts"} {
			if _, ok := payload[want]; !ok {
				t.Errorf("%s 的载荷里少了 %s：%v", key, want, payload)
			}
		}
	}
	if _, found := env.Detail("nope"); found {
		t.Error("不存在的 id 必须回 (nil, false)（HTTP 层要据此回 404）")
	}
}

// ⑧（v0.56.99，真机 se10b382021 / LabSystem）：登记里写 `port=80`，服务实际被 vite 一路退让到 8083。
// 改前 `PortAttribution` 只遍历「登记里声明过的端口」⇒ 8083 既不算 mine（一键启动判断"没在跑"，
// 会**再起一个实例**去抢端口），也报不出冲突 —— 闸门两侧同时看不见那个真实端口。
func TestAttributionSeesThePortTheServiceActuallyListensOn(t *testing.T) {
	home := t.TempDir()
	// 真机形状：procs.json 记的是 cmd 层（PID 29512），端口记的是声明值 80
	saveProcs(t, home, []*registry.Item{procItem(29512, "/tmp/df/LabSystem", 80, "cmd /c npm run dev")})
	lab := item(registry.Deployed, map[string]any{
		"id": "db2a181066c", "name": "LabSystem", "root": "/tmp/df/LabSystem", "port": 80, "ports": []any{80},
	})
	deployed.InvalidateTrackedCache()
	deployed.InvalidateListenerCache()
	deps := deployed.Deps{
		Home:     home,
		ProcDeps: procs.Deps{Alive: func(int) bool { return true }},
		// 80 上什么都没有（声明端口是空的），真正在监听的是 8083
		PortOpen: func(port int) bool { return port == 8083 },
	}
	listeners := []deployed.Listener{{Proto: "tcp", Local: "0.0.0.0:8083", Port: 8083, PID: 32624}}
	got := deployed.PortAttribution(lab, deps, listeners, map[int]int{32624: 29512}, nil)
	if len(got.Mine) != 1 || got.Mine[0] != 8083 {
		t.Fatalf("实际监听着的 8083 必须算 mine（否则会再起一个实例去抢端口）：%v", got.Mine)
	}
	// 反证：同一个监听 pid，但**不认识它的父链** ⇒ 不许认领。
	// 宁缺勿滥：把别人的端口认成自己的会去杀别人的服务（v0.56.47 真机事故）。
	orphan := deployed.PortAttribution(lab, deps, listeners, nil, nil)
	for _, port := range orphan.Mine {
		if port == 8083 {
			t.Fatalf("认不出父子关系时不能把 8083 算成自己的：%v", orphan.Mine)
		}
	}
}

// ⑧ 的另一半：**记在本项目名下的端口**（`procs.json` 的 `port` 就是个真实监听端口）也要进 mine，
// 哪怕登记里声明的是另一个值。
func TestAttributionSeesThePortRecordedForOurOwnProcess(t *testing.T) {
	home := t.TempDir()
	saveProcs(t, home, []*registry.Item{procItem(29512, "/tmp/df/LabSystem", 8083, "node vite.js")})
	lab := item(registry.Deployed, map[string]any{
		"id": "db2a181066c", "name": "LabSystem", "root": "/tmp/df/LabSystem", "port": 80, "ports": []any{80},
	})
	deployed.InvalidateTrackedCache()
	deployed.InvalidateListenerCache()
	deps := deployed.Deps{
		Home:     home,
		ProcDeps: procs.Deps{Alive: func(int) bool { return true }},
		PortOpen: func(port int) bool { return port == 8083 },
	}
	got := deployed.PortAttribution(lab, deps,
		[]deployed.Listener{{Proto: "tcp", Port: 8083, PID: 29512}}, nil, nil)
	if len(got.Mine) != 1 || got.Mine[0] != 8083 {
		t.Fatalf("procs.json 记在本项目名下的 8083 要算 mine：%v", got.Mine)
	}
}

func procItem(pid int, root string, port int, cmdline string) *registry.Item {
	return item(registry.Procs, map[string]any{
		"pid": pid, "root": root, "port": port, "cmdline": cmdline,
		"created": 1.0, "registered": 2.0,
	})
}

func item(kind registry.Kind, values map[string]any) *registry.Item {
	out := registry.NewItem(kind)
	for key, value := range values {
		out.Set(key, value)
	}
	return out
}

func saveProcs(t *testing.T, home string, items []*registry.Item) {
	t.Helper()
	if err := registry.Procs.Save(home, items, "2026-09-19T00:00:00Z"); err != nil {
		t.Fatalf("写 procs.json 失败：%v", err)
	}
}
