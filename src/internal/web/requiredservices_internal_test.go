package web

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"deployfix/src/internal/deps"
	"deployfix/src/internal/intake"
	"deployfix/src/internal/pyjson"
)

func requiredServicesTestRoot(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for rel, text := range files {
		path := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatalf("建目录失败：%v", err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatalf("写文件失败：%v", err)
		}
	}
	return root
}

func requiredServicesOps() (intake.Deps, deps.Deps) {
	closed := func(string) string { return "" }
	return intake.System(intake.SystemOptions{GateEnv: closed}),
		deps.System(deps.SystemOptions{GateEnv: closed})
}

func ruoyiLikeTree(t *testing.T) string {
	return requiredServicesTestRoot(t, map[string]string{
		".git/config": "[remote \"origin\"]\n\turl = https://gitcode.com/yangzongzhuan/RuoYi-Vue3.git\n",
		"package.json": "{\n  \"name\": \"ruoyi\",\n  \"version\": \"3.9.2\",\n" +
			"  \"dependencies\": {\"axios\": \"1.6.8\"}\n}\n",
		"README.md": "# RuoYi-Vue3\n\n" +
			"* 本仓库为前端技术栈 Vue3 + Element Plus + Vite 版本。\n" +
			"* 配套后端代码仓库地址[RuoYi-Vue](https://gitee.com/y_project/RuoYi-Vue) 或 [RuoYi-Vue-fast](https://gitcode.com/yangzongzhuan/RuoYi-Vue-fast) 版本。\n" +
			"\n## 功能\n\n16. 缓存监控：对系统的缓存信息查询，命令统计等。\n" +
			"18. 连接池监视：监视当前系统数据库连接池状态，可进行分析 SQL 找出系统性能瓶颈。\n",
		"vite.config.js": "import { defineConfig } from 'vite'\n" +
			"const baseUrl = 'http://localhost:8080' // 后端接口\n" +
			"export default defineConfig({\n  server: {\n    proxy: {\n" +
			"      '/dev-api': { target: baseUrl, changeOrigin: true },\n" +
			"    },\n  },\n})\n",
	})
}

func TestCollectRequiredServicesNamesMiddlewareAndBackend(t *testing.T) {
	intakeOps, depsOps := requiredServicesOps()
	items := CollectRequiredServices(ruoyiLikeTree(t), intakeOps, depsOps)
	if len(items) == 0 {
		t.Fatal("事故现场那一棵树必须探出东西来 —— 探出 0 条正是这一轮要修的那个缺陷")
	}
	kinds := map[string]*pyjson.Object{}
	for _, item := range items {
		entry, ok := item.(*pyjson.Object)
		if !ok {
			t.Fatalf("台账条目形状不对：%#v", item)
		}
		kind, _ := entry.Get("kind")
		name, _ := kind.(string)
		kinds[name] = entry
		for _, key := range []string{"source", "evidence"} {
			value, present := entry.Get(key)
			if !present || pyStrOr(value) == "" {
				t.Errorf("%s 那一条缺 %s（没有证据的一条都不许进台账）：%s", name, key, dumpRequiredEntry(entry))
			}
		}
	}
	for _, want := range []string{"mysql", "redis", "backend"} {
		if _, present := kinds[want]; !present {
			t.Errorf("台账里必须点名 %q（这正是用户说的「mysql 和 redis 都没给我配置」）：%s",
				want, dumpRequiredList(items))
		}
	}
	// 后端那一条要把地址说出来（`localhost:8080` 来自 `vite.config.js` 的 proxy target）。
	if backend := kinds["backend"]; backend != nil {
		if port, present := backend.Get("port"); !present || pyStrOr(port) != "8080" {
			t.Errorf("backend 那一条必须说出端口 8080（来自 vite proxy target），实际 %s",
				dumpRequiredEntry(backend))
		}
	}
	for _, kind := range []string{"mysql", "redis"} {
		entry := kinds[kind]
		if entry == nil {
			continue
		}
		if note, present := entry.Get("note"); !present || pyStrOr(note) == "" {
			t.Errorf("%s 是界面证据（最弱的一路），必须带 note 说明凭什么：%s", kind, dumpRequiredEntry(entry))
		}
	}
}

func TestCollectRequiredServicesSilentOnEvidenceFreeTree(t *testing.T) {
	intakeOps, depsOps := requiredServicesOps()
	root := requiredServicesTestRoot(t, map[string]string{
		"index.html":     "<html><body>hello</body></html>\n",
		"package.json":   "{\"name\": \"static\", \"dependencies\": {\"axios\": \"1.6.8\"}}\n",
		"vite.config.js": "export default {}\n",
		".env":           "VITE_APP_BASE_API = '/api'\n",
	})
	items := CollectRequiredServices(root, intakeOps, depsOps)
	if len(items) != 0 {
		t.Errorf("零证据的树必须回空台账（不许硬猜），实际 %d 条：%s", len(items), dumpRequiredList(items))
	}
}

func TestRequiredServicesLandedFollowsTheSourcesOnDisk(t *testing.T) {
	intakeOps, _ := requiredServicesOps()
	empty := t.TempDir()
	if requiredServicesLanded(intakeOps.DetectFS, empty) {
		t.Error("空目录不许判成「源码已落地」")
	}
	if requiredServicesLanded(nil, empty) {
		t.Error("没挂只读文件系统问法时必须回 false（如实说判不出来）")
	}
	root := requiredServicesTestRoot(t, map[string]string{"package.json": "{}\n"})
	if !requiredServicesLanded(intakeOps.DetectFS, root) {
		t.Error("`package.json` 一出现就必须判成「已落地」")
	}
	// 常见子目录那一层也算（`backend/` / `frontend/` 里放清单的多仓库形状）。
	sub := requiredServicesTestRoot(t, map[string]string{"backend/pom.xml": "<project/>\n"})
	if !requiredServicesLanded(intakeOps.DetectFS, sub) {
		t.Error("`backend/pom.xml` 也必须判成「已落地」（与依赖探测扫的同一层）")
	}
}

func requiredWatcherSession(t *testing.T, root string, required func() []*pyjson.Object) (*LiveSession, *scopeWatcher) {
	t.Helper()
	session := newScopeSession()
	watcher := StartScopeWatcher(session, func() []*pyjson.Object { return nil }, required)
	if watcher == nil {
		t.Fatal("Web 形态应当起观察者（返回 nil 说明判据的前提就不成立）")
	}
	return session, watcher
}

func TestScopeWatcherPushesRequiredServicesOnceSourcesLand(t *testing.T) {
	intakeOps, depsOps := requiredServicesOps()
	root := t.TempDir()
	session := newScopeSession()
	watcher := StartScopeWatcher(session,
		func() []*pyjson.Object {
			return []*pyjson.Object{newScopeUnit("RuoYi-Vue", "https://gitee.com/y_project/RuoYi-Vue")}
		},
		func() []*pyjson.Object {
			if !requiredServicesLanded(intakeOps.DetectFS, root) {
				return nil
			}
			return requiredServicesObjects(CollectRequiredServices(root, intakeOps, depsOps))
		})
	if watcher == nil {
		t.Fatal("Web 形态应当起观察者（返回 nil 说明判据的前提就不成立）")
	}
	defer watcher.Stop()

	loopUntil(t, "主探针推出它那两条", func() bool { return pushUserMessageCount(session) >= 2 })
	time.Sleep(50 * time.Millisecond)
	if count := pushUserMessageCount(session); count != 2 {
		t.Fatalf("源码还没落地时那条路一条都不该推，实际 %d 条：%#v", count, session.TakeUserMessages())
	}

	for rel, text := range map[string]string{
		".git/config":  "[remote \"origin\"]\n\turl = https://gitcode.com/yangzongzhuan/RuoYi-Vue3.git\n",
		"package.json": "{\"name\": \"ruoyi\", \"dependencies\": {\"axios\": \"1.6.8\"}}\n",
		"README.md": "* 配套后端代码仓库地址[RuoYi-Vue](https://gitee.com/y_project/RuoYi-Vue) 版本。\n" +
			"16. 缓存监控：对系统的缓存信息查询，命令统计等。\n" +
			"18. 连接池监视：监视当前系统数据库连接池状态。\n",
		"vite.config.js": "const baseUrl = 'http://localhost:8080'\n" +
			"export default { server: { proxy: { '/dev-api': { target: baseUrl } } } }\n",
	} {
		path := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatalf("建目录失败：%v", err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatalf("写文件失败：%v", err)
		}
	}

	loopUntil(t, "源码落地后推出那条待交付服务的消息", func() bool {
		return pushUserMessageCount(session) > 2
	})
	time.Sleep(80 * time.Millisecond)

	msgs := session.TakeUserMessages()
	if len(msgs) != 3 {
		t.Fatalf("主探针 2 条 + 源码落地那一路**恰好 1 条**，实际 %d 条：%#v", len(msgs), msgs)
	}
	sent := msgs[2]
	for _, want := range []string{"mysql", "redis", "backend", "不算部署完成"} {
		if !strings.Contains(sent, want) {
			t.Errorf("消息里缺少 %q：\n%s", want, sent)
		}
	}
}

func TestScopeWatcherStaysSilentWhileSourcesNeverLand(t *testing.T) {
	intakeOps, depsOps := requiredServicesOps()
	root := t.TempDir()
	session, watcher := requiredWatcherSession(t, root, func() []*pyjson.Object {
		if !requiredServicesLanded(intakeOps.DetectFS, root) {
			return nil
		}
		return requiredServicesObjects(CollectRequiredServices(root, intakeOps, depsOps))
	})
	defer watcher.Stop()

	time.Sleep(120 * time.Millisecond)
	if msgs := session.TakeUserMessages(); len(msgs) != 0 {
		t.Errorf("源码一直没落地 ⇒ 那一路一个字都不许推，实际 %#v", msgs)
	}
}

func TestScopeWatcherWithoutRequiredProbeKeepsOldBehaviour(t *testing.T) {
	session := newScopeSession()
	units := []*pyjson.Object{newScopeUnit("yudao-ui-admin-vue3", "https://gitee.com/yudaocode/yudao-ui-admin-vue3")}

	var mu sync.Mutex
	calls := 0
	watcher := StartScopeWatcher(session, func() []*pyjson.Object {
		mu.Lock()
		calls++
		mu.Unlock()
		return units
	})
	if watcher == nil {
		t.Fatal("Web 形态应当起观察者")
	}
	watcher.Wait()

	mu.Lock()
	got := calls
	mu.Unlock()
	if got != 1 {
		t.Errorf("主探针必须**只跑一次**，实际 %d 次", got)
	}
	time.Sleep(60 * time.Millisecond)
	if now := pushUserMessageCount(session); now != 2 {
		t.Errorf("不装第二条探针 ⇒ 消息**只许两条**（探测通知 + 结局），实际 %d 条", now)
	}
}

func TestCheckRequiredPushesOnlyOnce(t *testing.T) {
	intakeOps, depsOps := requiredServicesOps()
	root := ruoyiLikeTree(t)
	session := newScopeSession()
	watcher := StartScopeWatcher(session, func() []*pyjson.Object { return nil },
		func() []*pyjson.Object {
			if !requiredServicesLanded(intakeOps.DetectFS, root) {
				return nil
			}
			return requiredServicesObjects(CollectRequiredServices(root, intakeOps, depsOps))
		})
	if watcher == nil {
		t.Fatal("Web 形态应当起观察者")
	}
	defer watcher.Stop()

	if !watcher.checkRequired() {
		t.Fatal("源码在盘 ⇒ 这一路必须回 true（收工）")
	}
	if count := pushUserMessageCount(session); count != 1 {
		t.Fatalf("第一次必须恰好推 1 条，实际 %d 条", count)
	}
	// 再直接调两次：`requiredFired` 必须拦住它们。
	for round := 0; round < 2; round++ {
		if !watcher.checkRequired() {
			t.Errorf("第 %d 次重复调用也必须回 true（这一路已收工）", round+2)
		}
	}
	time.Sleep(50 * time.Millisecond)
	if count := pushUserMessageCount(session); count != 1 {
		t.Errorf("`requiredFired` 失守，重复推了：实际 %d 条：%#v", count, session.TakeUserMessages())
	}
}

// dumpRequiredEntry / dumpRequiredList 把台账条目渲染成人看的样子（判据失败时用）。
func dumpRequiredEntry(entry *pyjson.Object) string {
	return pyjson.CanonicalString(entry)
}

func dumpRequiredList(items []any) string {
	parts := make([]string, 0, len(items))
	for _, item := range items {
		if entry, ok := item.(*pyjson.Object); ok {
			parts = append(parts, dumpRequiredEntry(entry))
		}
	}
	return "[" + strings.Join(parts, ", ") + "]"
}
