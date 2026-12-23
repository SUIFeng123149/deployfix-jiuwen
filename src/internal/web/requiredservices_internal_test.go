package web

// P0-④（v0.56.103）：**会话进行中，源码一落地就再探一次"还需要哪些外部服务"** 的判据。
//
// 被钉的那个真实事故（2026-10-16 会话 `s9a53d4386f` / `s4ceaa7e356`，用户原话
// 「我告诉它让他前后端全都部署完成，结果 mysql 和 redis 都没给我配置」）：用户给的是
// 一个**待 clone 的空目录** ⇒ 起跑那一刻 `deps.ProbeServices` 一路都探不到
// （`package.json` 还没被 clone 进来），而"再探一次"这件事**以前从来没有人做** ⇒
// 「这个工程要 MySQL / Redis」这句话**永远没有机会进到模型眼前**。
//
// 判据分两半（**成对**，这是本轮的硬要求）：
//
//	① 正样本：源码就位（root 有 `package.json`、README 里有"配套后端"与"缓存监控"）
//	   ⇒ **恰好一条**用户消息，且**逐条点名** mysql / redis / 后端仓库；
//	② 反证：源码一直没到位（目录始终是空的）⇒ **一条都不推**。
//
// ⚠ 既有契约不许破：`TestScopeWatcherFiresExactlyOnceWithOneNotification` 钉着
// "主探针只跑一次 + 恰好 2 条消息 + 1 张 scope 卡"。这里第二条探针是**独立的一路**
// （`requiredProbe` / `requiredFired`），主探针那一路的计数一个字都不该变。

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

// requiredServicesTestRoot 造一棵**真的**项目树（真文件、真 io）。
//
// 用真文件而不是打桩的理由与 `intake/siblings_test.go` 同一条：这条链上真正会出错的地方
// 恰恰是"`DetectFS` 到底读到了什么"（路径拼接、Glob 的一层/递归之别、`.git/config` 的
// 解析）—— 打桩会把这一类问题全部掩盖掉。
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

// requiredServicesOps 造一对**真**探测面（只读；闸门全关也照样工作 —— 这一路不起子进程、
// 不出网、不落盘）。
func requiredServicesOps() (intake.Deps, deps.Deps) {
	closed := func(string) string { return "" }
	return intake.System(intake.SystemOptions{GateEnv: closed}),
		deps.System(deps.SystemOptions{GateEnv: closed})
}

// ruoyiLikeTree 是事故现场的**最小复刻**（`D:\LabSystem` ← RuoYi-Vue3 的关键几行）。
//
// 三条证据各自对应一个真实文件：
//
//	README.md:15      「配套后端代码仓库地址[RuoYi-Vue](https://gitee.com/y_project/RuoYi-Vue)」
//	                  ⇒ 后端仓库第二路证据（root 文档 + 关系词 + 末段不是自己）
//	README.md:70-72   「缓存监控」「连接池监视」⇒ mysql / redis 这条界面证据
//	vite.config.js    `const baseUrl = 'http://localhost:8080'` + `target: baseUrl`
//	                  ⇒ "后端在 localhost:8080"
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

// TestCollectRequiredServicesNamesMiddlewareAndBackend ① 正样本：事故现场那一棵树
// ⇒ 台账里**必须**同时出现 mysql、redis 与后端仓库，且每条都有可回溯的证据。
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
		// 每一条都必须有可回溯的证据（`source` + `evidence`），与 `agent.RequiredServices` 同口径。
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
	// 中间件那两条是**界面证据**（最弱的一路），必须各自带 `note` 说明置信度。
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

// TestCollectRequiredServicesSilentOnEvidenceFreeTree 反证：一棵**零证据**的树
// ⇒ 台账必须是**空**的（不许硬猜）。纯静态站就长这样。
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

// TestRequiredServicesLandedFollowsTheSourcesOnDisk 「源码落地」那个**便宜判据**本身：
// 空目录 ⇒ false；`package.json` 一出现 ⇒ true；`DetectFS` 没挂 ⇒ false（判不出来就说判不出来）。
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

// ── 观察者那一路：源码落地 ⇒ 恰好推一条；始终空目录 ⇒ 一条都不推 ─────────────

// requiredWatcherSession 造一条 Web 形态的活会话 + 一个**主探针空**的观察者
// （主探针空 = 这一轮新增的那一路是唯一会说话的人，计数不会跟主探针那条撞车）。
func requiredWatcherSession(t *testing.T, root string, required func() []*pyjson.Object) (*LiveSession, *scopeWatcher) {
	t.Helper()
	session := newScopeSession()
	watcher := StartScopeWatcher(session, func() []*pyjson.Object { return nil }, required)
	if watcher == nil {
		t.Fatal("Web 形态应当起观察者（返回 nil 说明判据的前提就不成立）")
	}
	return session, watcher
}

// TestScopeWatcherPushesRequiredServicesOnceSourcesLand ① 正样本（真跑观察者）：
// 目录**起先是空的**，源码随后落地 ⇒ 观察者必须**恰好推一条**消息，且消息里逐条点名
// mysql / redis / 后端仓库。推完这一路就收工（不再重复推）。
//
// ⚠ 主探针**第一拍就有货** —— 这不是凑数，而是**生产里最常见的那一拍**（后端仓库的指针
// 就写在 README 里，会话起跑就读得到），也正是这一条判据的**锐利之处**：
// `run()` 的退出条件是"两条探针**各自**收工"，所以主探针收工那一刻，只有
// `checkRequired` 在"源码还没落地"时如实回 **false**，观察者才会留下来等源码。
// 如果它当时错回 true（第一版放过的那一格），`run()` 当场退出 ⇒ 源码随后落地也**永远
// 没人再探**。放水反证实测：把那一格改成 `return true`，本判据**立刻红**
// （旧稿把主探针写成恒空，`run()` 两条都不收工，这一格怎么改都绿 —— 判据是假绿的）。
func TestScopeWatcherPushesRequiredServicesOnceSourcesLand(t *testing.T) {
	intakeOps, depsOps := requiredServicesOps()
	root := t.TempDir() // 起手是空的（真实事故的形状：用户给的是待 clone 的空目录）
	session := newScopeSession()
	// 主探针：第一拍就给一条（README 里的后端仓库指针）。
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

	// 主探针那一拍：它自己推 2 条（探测通知 + 结局），而**源码落地那一路一条都不许推**。
	loopUntil(t, "主探针推出它那两条", func() bool { return pushUserMessageCount(session) >= 2 })
	time.Sleep(50 * time.Millisecond)
	if count := pushUserMessageCount(session); count != 2 {
		t.Fatalf("源码还没落地时那条路一条都不该推，实际 %d 条：%#v", count, session.TakeUserMessages())
	}

	// "agent 把源码 clone 进来了" —— 直接铺文件（真 io）。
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
	// 等到之后再稳一拍：这一路**只许推一次**。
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

// TestScopeWatcherStaysSilentWhileSourcesNeverLand ② 反证（真跑观察者）：
// 目录**始终是空的** ⇒ 那一路**一条都不推**。
//
// 这一条是"别把探针挂上就算完"的回归网：真实事故里目录空着，正是这一格必须**安静**。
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

// TestScopeWatcherWithoutRequiredProbeKeepsOldBehaviour 「不装第二条探针 ⇒ 既有行为零变化」：
// 单测 / CLI / 金标走这条，主探针那条链的计数必须与从前一模一样。
//
// 这一条同时钉住"第二条探针在**构造参数**里"这件事：它是可选变参，缺省与旧调用逐字等价。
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

// TestCheckRequiredPushesOnlyOnce 把 `requiredFired` 那一格**单独钉住**。
//
// 与 `TestScopeWatcherFiresExactlyOnceWithOneNotification` 里钉 `fired` 那一格同一条理由：
// 只跑 `run()` 那一圈**测不到**它 —— `checkRequired()` 一旦回 true，而主探针也已收工，
// `run()` 立刻就 `return` 了 ⇒ "只推一次"有一半是"循环退出"白送的。可 `checkRequired()`
// 是个**可被直接调用**的方法，那时 `requiredFired` 就是**唯一**那道闸。
//
// 放水反证实测：把 `already` 那个早退条件与锁内那道兜底**同时**去掉，本判据红（3 条）。
func TestCheckRequiredPushesOnlyOnce(t *testing.T) {
	intakeOps, depsOps := requiredServicesOps()
	root := ruoyiLikeTree(t) // 源码**已经在盘上**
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
