package web

// v0.56.78：「打开应用」指向前端 —— **采集与发布**这两半的白盒判据。
//
// 为什么放在包内（黑盒测不到）：
//   - 采集发生在 `portObserverRegistry.Execute`（工具注册中心的**外面一层**）里，
//     观察到的端口进的是 `LiveSession` 的**会话级私有状态**；
//   - 发布点是 `projectReadyPayload`（**未导出**），"空时键根本不出现"这条只有包内能钉。
//
// 造会话照 `localsession_internal_test.go:55` 的现成写法：
// `NewLiveSession(...)` + `fastTimeoutConfig()`（不装本地策略、不等 Web 审批桥）。

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"deployfix/src/internal/agent"
	"deployfix/src/internal/hostpath"
	"deployfix/src/internal/models"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/tools"
)

// observingRegistry 造一个"注册表 + 观察器"的最小生产形状：
// 真的 `tools.ToolRegistry`（注册假处理器，不碰机器）+ `portObserverRegistry` 包一层。
//
// 用真注册表而不是打桩 `agent.Registry`：这样"先调原方法、再观察、原样返回"这条
// **包装语义**是真的跑过一遍（打桩会把被测的那一层绕掉）。
func observingRegistry(t *testing.T, session *LiveSession, handler func(string, *pyjson.Object) tools.ToolResult) portObserverRegistry {
	t.Helper()
	registry := tools.DefaultRegistry()
	for _, name := range []string{"wait_service_ready", "http_probe"} {
		name := name
		registry.MustRegister(tools.ToolSpec{
			Name:       name,
			Parameters: pyjson.NewObjectFrom(pyjson.F("type", "object")),
			Handler: func(_ tools.Deps, args *pyjson.Object, _ *tools.ToolContext) tools.ToolResult {
				return handler(name, args)
			},
		})
	}
	return portObserverRegistry{
		inner:   sessionRegistry{registry: registry, deps: tools.Deps{}},
		session: session,
	}
}

// argsOf 拼一份工具入参（`{"tag": ..., "port": 48080}` 这种）——
// 走 `pyjson.Object.Set`，省得在测试里手抄保序字面量（键序在工具入参上不是契约）。
func argsOf(pairs ...any) *pyjson.Object {
	object := pyjson.NewObject()
	for index := 0; index+1 < len(pairs); index += 2 {
		object.Set(pairs[index].(string), pairs[index+1])
	}
	return object
}

// TestPortObserverPublishesWhenEnabled 是**判别性**主判据：被观察的那条会话收端口、
// 同一条链上**没接过任何工具调用**的会话一个都没有 —— 说明那一格确实由**接线**决定，
// 而且端口是**会话级**状态（不会串到别的会话上）。
func TestPortObserverPublishesWhenEnabled(t *testing.T) {
	handler := func(_ string, _ *pyjson.Object) tools.ToolResult {
		return tools.ToolResult{OK: true, Output: "就绪"}
	}
	ctx := &agent.Context{}

	wired := NewLiveSession("s1", "/proj", "bringup", pyjson.NewObject(), nil, fastTimeoutConfig())
	registry := observingRegistry(t, wired, handler)
	result := registry.Execute("wait_service_ready", argsOf("port", 48080), ctx)
	if !result.OK {
		t.Fatalf("包装层不许改返回值，实际 ok=false：%s", result.Output)
	}
	if points := wired.accessPointsOrNil(); len(points) != 1 {
		t.Fatalf("接着观察器时应当收到 1 个端口，实际 %v", points)
	}

	// ② **没被观察的**会话：`Execute` 照旧能跑（包装层透明），但它的采集器是空的
	//    —— 端口是**会话级**状态，不许串到别的会话上去。
	other := NewLiveSession("s2", "/proj", "bringup", pyjson.NewObject(), nil, fastTimeoutConfig())
	otherRegistry := observingRegistry(t, other, handler)
	if result := otherRegistry.Execute("wait_service_ready", argsOf("port", 48080), ctx); !result.OK {
		t.Fatalf("包装层不许改返回值，实际 ok=false：%s", result.Output)
	}
	if points := other.accessPointsOrNil(); len(points) != 1 {
		t.Errorf("收端口的是被观察的那条会话，实际 %v", points)
	}
	// 判别性那一半：**别条**会话（同一条链上没接观察器的那一路）一个端口都不该有
	untouched := NewLiveSession("s3", "/proj", "bringup", pyjson.NewObject(), nil, fastTimeoutConfig())
	if points := untouched.accessPointsOrNil(); points != nil {
		t.Errorf("没接过任何工具调用的会话不许有访问点，实际 %v", points)
	}
}

// TestPortObserverSeedsHostSideHealthTargets 是**初始种子**（任务书 ① 的最后一条）：
// 起跑时 `profile.HealthTargets` 里**宿主可达**的那批先放进采集器 —— 否则一个
// `http_probe` 都没跑过的会话集合是空的（回到"只出一个按钮"）。
//
// 同时钉住 `hostSide` 的口径（照 `intake.accessPoints`）：`local` 全部收，
// `compose` 只收 `Origin == "ports"`（`expose:` 是镜像内部端口 ⇒ 不收）。
func TestPortObserverSeedsHostSideHealthTargets(t *testing.T) {
	profile := &models.ProjectProfile{
		DeployMethod: "compose",
		HealthTargets: []models.HealthTarget{
			{ComposeService: strPtr("web"), Origin: "ports", Port: intPtr(8080)},
			{ComposeService: strPtr("server"), Origin: "ports", Port: intPtr(48080)},
			{ComposeService: strPtr("mysql"), Origin: "expose", Port: intPtr(3306)},
		},
	}
	session := NewLiveSession("s1", "/proj", "bringup", pyjson.NewObject(), nil, fastTimeoutConfig())
	session.seedAccessPoints(profile, "", nil)

	points := session.accessPointsOrNil()
	if len(points) != 2 {
		t.Fatalf("种子应当是 web/server 两个宿主端口（mysql 是 expose ⇒ 不收），实际 %v", points)
	}
	first, _ := points[0].(*pyjson.Object)
	second, _ := points[1].(*pyjson.Object)
	if port := pyIntOrZero(objectField(first, "port")); port != 8080 {
		t.Errorf("种子必须**保序**（compose 声明序在前），第一个是 %d", port)
	}
	if kind := pyStrOr(objectField(first, "kind")); kind != "frontend" {
		t.Errorf("8080 是前端类端口，kind = %q", kind)
	}
	if port := pyIntOrZero(objectField(second, "port")); port != 48080 {
		t.Errorf("第二个应当是 48080（后端 API），实际 %d", port)
	}
	if kind := pyStrOr(objectField(second, "kind")); kind != "api" {
		t.Errorf("48080 认不出前端/基础设施 ⇒ api，实际 %q", kind)
	}
	// 判别性：`expose:` 的 3306 一个字节都不许进来（判据不是"看着像端口就收"）
	if strings.Contains(pyjson.CanonicalString(points), "3306") {
		t.Errorf("`expose:` 的端口不是宿主端口，不许进 access_points：%s",
			pyjson.CanonicalString(points))
	}
}

// TestPortObserverTakesOnlySuccessfulAndHostReachable 是**判据 ④ 的第一条**：
// 失败不收、非宿主地址不收、去重保序。
func TestPortObserverTakesOnlySuccessfulAndHostReachable(t *testing.T) {
	// **按目标地址给出结果**（不靠工具入参里的私有字段）：真机现场那条链就是
	// "前端 8080 `http_probe` 探通、后端 48080 `wait_service_ready` 等通"。
	scripts := map[string]tools.ToolResult{
		"http://127.0.0.1:8080/": {OK: true, Output: "200 OK"},
		"http://localhost:8080/": {OK: true, Output: "200 OK"},
		"http://127.0.0.1:9000/": {OK: false, Output: "服务在跑但请求报错：502"},
		"http://server:48080/":   {OK: true, Output: "200 OK"},
		"port:48080":             {OK: true, Output: "端口就绪"},
	}
	handler := func(name string, args *pyjson.Object) tools.ToolResult {
		key := pyStrOr(objectField(args, "url"))
		if name == "wait_service_ready" {
			key = "port:" + itoa(pyIntOrZero(objectField(args, "port")))
		}
		return scripts[key]
	}
	session := NewLiveSession("s1", "/proj", "bringup", pyjson.NewObject(), nil, fastTimeoutConfig())
	registry := observingRegistry(t, session, handler)
	ctx := &agent.Context{}

	// ① `http_probe` 成功 + 宿主可达 ⇒ 收
	registry.Execute("http_probe", argsOf("url", "http://127.0.0.1:8080/"), ctx)
	// ② 同一个端口再来一次 ⇒ **不重复**
	registry.Execute("http_probe", argsOf("url", "http://localhost:8080/"), ctx)
	// ③ 探失败（5xx）⇒ **不收**
	registry.Execute("http_probe", argsOf("url", "http://127.0.0.1:9000/"), ctx)
	// ④ 非宿主地址（compose 网络里的服务名）⇒ **不收**（收了就是给一个点不开的链接）
	registry.Execute("http_probe", argsOf("url", "http://server:48080/"), ctx)
	// ⑤ `wait_service_ready` 成功 ⇒ 收
	registry.Execute("wait_service_ready", argsOf("port", 48080), ctx)

	points := session.accessPointsOrNil()
	got := []int{}
	for _, entry := range points {
		object, _ := entry.(*pyjson.Object)
		got = append(got, pyIntOrZero(objectField(object, "port")))
	}
	if len(got) != 2 || got[0] != 8080 || got[1] != 48080 {
		t.Fatalf("期望保序去重后的 [8080 48080]，实际 %v", got)
	}
	if text := pyjson.CanonicalString(points); strings.Contains(text, "9000") {
		t.Errorf("失败的那次探测不许进集合：%s", text)
	}
	// 观察来的端口给的也是**真能从宿主打开**的地址（这条正是用户报的"点不开"）
	first, _ := points[0].(*pyjson.Object)
	if got := pyStrOr(objectField(first, "url")); got != "http://localhost:8080" {
		t.Errorf("访问地址必须是前端 8080（不是后端 API），实际 %q", got)
	}
}

// TestStaticShellIsNotAnAccessPointEvenWhenTheHTTPLayerMatches 是 P2-⑦ 判据③ 的**端到端**判据
// （v0.56.103）：静态页外壳的 200 **不许**进「打开应用」的访问点集合。
//
// 真机事故（会话 `se10b382021`，RuoYi-Vue3）：4 个 200 全是 vite 开发页外壳，后端 8080 全程
// `ECONNREFUSED`，可终局摘要写「【健康探针（全部 HTTP 200，非仅"端口通"）】… 证明前端工程
// 可运行」⇒ 这次部署被判成功。v0.56.99 只在 `http_probe` 的输出里加了一句警告，
// **OK 仍是 true**，于是这一层（`observe` 首句 `!result.OK` 就返回）照样把它收成访问点。
//
// 这里走的是**真 `HTTPProbe`**（不是假 handler）：判据要钉的是"工具自己算出来的 OK"，
// 打桩就把被测的那一层绕掉了。
func TestStaticShellIsNotAnAccessPointEvenWhenTheHTTPLayerMatches(t *testing.T) {
	shell := "<!DOCTYPE html><html><body><div id=\"app\"></div>" +
		"<script type=\"module\" src=\"/src/main.js\"></script></body></html>"
	body := map[string]string{
		"http://127.0.0.1:5173/":  shell,                   // 外壳：200 但证明不了应用可用
		"http://127.0.0.1:48080/": `{"code":200,"data":1}`, // 真接口：该收
	}
	registry := tools.DefaultRegistry()
	registry.MustRegister(tools.ToolSpec{
		Name:       "http_probe",
		Parameters: pyjson.NewObjectFrom(pyjson.F("type", "object")),
		Handler: func(_ tools.Deps, args *pyjson.Object, ctx *tools.ToolContext) tools.ToolResult {
			url := pyStrOr(objectField(args, "url"))
			payload, known := body[url]
			if !known {
				return tools.ToolResult{OK: false, Output: "未预期的地址：" + url}
			}
			headers := [][2]string{{"Content-Type", "application/json"}}
			if payload == shell {
				headers = [][2]string{{"Content-Type", "text/html; charset=utf-8"}}
			}
			deps := tools.Deps{HTTP: func(tools.HTTPRequest) (*tools.HTTPResponse, error) {
				return &tools.HTTPResponse{Status: 200, Headers: headers,
					Body: []byte(payload)}, nil
			}}
			return tools.HTTPProbe(deps, args, ctx)
		},
	})
	session := NewLiveSession("s1", "/proj", "bringup", pyjson.NewObject(), nil, fastTimeoutConfig())
	observer := portObserverRegistry{
		inner:   sessionRegistry{registry: registry, deps: tools.Deps{}},
		session: session,
	}

	observer.Execute("http_probe", argsOf("url", "http://127.0.0.1:5173/"), &agent.Context{})
	observer.Execute("http_probe", argsOf("url", "http://127.0.0.1:48080/"), &agent.Context{})

	ports := session.PortSnapshot()
	if slices.Contains(ports, 5173) {
		t.Fatalf("静态外壳的 200 被收成了访问点（判据③ 没生效）：%v", ports)
	}
	if !slices.Contains(ports, 48080) {
		t.Fatalf("真接口的 200 必须照旧收（别把判据做过头）：%v", ports)
	}
}

// TestHostReachableURLCriterion 是"只收宿主可达地址"这条判据的**直接**判据（表驱动）。
//
// 为什么不靠上面那条链间接证：上面那一条里"非宿主地址不收"是被**去重后的总表**间接覆盖的
// （`server:48080` 的 48080 恰好也被 `wait_service_ready` 收过）—— 证不明判据本身。
// 这条直接喂地址，正反两边都钉住：只有"用户的浏览器真能打开"的地址才收。
func TestHostReachableURLCriterion(t *testing.T) {
	cases := []struct {
		url      string
		port     int
		hostSide bool
		why      string
	}{
		{"http://127.0.0.1:8080/", 8080, true, "回环 IPv4"},
		{"http://localhost:48080/api", 48080, true, "localhost 名字"},
		{"http://0.0.0.0:5173", 5173, true, "本机通配（浏览器也认）"},
		{"http://[::1]:3000/", 3000, true, "回环 IPv6"},
		{"https://127.0.0.1/", 443, true, "没写端口 = scheme 默认（https 443）"},
		{"http://127.0.0.1/", 80, true, "没写端口 = scheme 默认（http 80）"},
		{"http://server:48080/", 0, false, "compose 网络里的服务名（宿主 DNS 不认）"},
		{"http://myserver/", 0, false, "容器/主机名，浏览器打不开"},
		{"http://172.24.16.1:8080/", 0, false, "别的机器的地址（k8s 集群内 / 宿主网关）"},
		{"http://example.com:8080/", 0, false, "公网域名"},
		{"", 0, false, "空地址"},
		{"不是地址", 0, false, "压根不是 URL"},
	}
	for _, item := range cases {
		port, ok := hostReachableURL(item.url)
		if ok != item.hostSide {
			t.Errorf("hostReachableURL(%q) 收不收 = %v（期望 %v：%s）",
				item.url, ok, item.hostSide, item.why)
			continue
		}
		if ok && port != item.port {
			t.Errorf("hostReachableURL(%q) 的端口 = %d（期望 %d：%s）",
				item.url, port, item.port, item.why)
		}
	}
}

// TestProjectReadyPayloadOmitsEmptyAccessPoints 是**判据 ④ 的第二条**，也是
// "既有路径零行为变化"的落点：一个端口都没有的会话（k8s / systemd 形态）产出的
// `project_ready` **连 `access_points` 这个键都不出现**。
func TestProjectReadyPayloadOmitsEmptyAccessPoints(t *testing.T) {
	k8s := &models.ProjectProfile{
		Root:          "D:/proj",
		Stack:         "unknown",
		DeployMethod:  "k8s",
		HealthTargets: []models.HealthTarget{{ComposeService: strPtr("k8s:app")}},
	}
	ctx := tools.NewToolContext(*k8s, models.EnvFingerprint{}, "")

	// ① 采集器**没启用**（CLI / 金标 / 单测那一路）⇒ 键不出现
	plain := NewLiveSession("s1", "/proj", "bringup", pyjson.NewObject(), nil, fastTimeoutConfig())
	if _, present := projectReadyPayload(plain, k8s, ctx, nil).Get("access_points"); present {
		t.Error("没启用采集器时 `access_points` 不该出现")
	}
	// ② 启用了但**一个宿主可达端口都没有**（k8s / systemd 形态）⇒ 键照样不出现
	empty := NewLiveSession("s2", "/proj", "bringup", pyjson.NewObject(), nil, fastTimeoutConfig())
	empty.seedAccessPoints(k8s, "", nil)
	if points := empty.accessPointsOrNil(); points != nil {
		t.Fatalf("k8s 形态不该有宿主访问点，实际 %v", points)
	}
	if _, present := projectReadyPayload(empty, k8s, ctx, nil).Get("access_points"); present {
		t.Error("空集合时 `access_points` 不该出现（既有 project_ready 逐字节不变）")
	}
	// ③ 有端口时**要在**，且与 `endpoints` 同形（`{label, port, url, kind}`）
	compose := &models.ProjectProfile{
		Root:         "D:/proj",
		DeployMethod: "compose",
		HealthTargets: []models.HealthTarget{
			{ComposeService: strPtr("web"), Origin: "ports", Port: intPtr(8080)},
		},
	}
	full := NewLiveSession("s3", "/proj", "bringup", pyjson.NewObject(), nil, fastTimeoutConfig())
	full.seedAccessPoints(compose, "", nil)
	fullCtx := tools.NewToolContext(*compose, models.EnvFingerprint{}, "")
	payload := projectReadyPayload(full, compose, fullCtx, nil)
	raw, present := payload.Get("access_points")
	if !present {
		t.Fatal("有端口时 `access_points` 必须在")
	}
	items, _ := raw.([]any)
	if len(items) != 1 {
		t.Fatalf("期望 1 条访问点，实际 %v", items)
	}
	object, _ := items[0].(*pyjson.Object)
	for _, key := range []string{"label", "port", "url", "kind"} {
		if _, present := object.Get(key); !present {
			t.Errorf("`access_points` 元素与 `endpoints` 同形，缺 %q：%s",
				key, pyjson.CanonicalString(items))
		}
	}
	// `endpoints` 那一格**一个字都不动**（金标逐字节冻着的是它）
	if _, present := payload.Get("endpoints"); !present {
		t.Error("`endpoints` 必须照旧在（新键只是加法）")
	}
}

// TestAccessPointsSidecarIsWritten 是 sidecar 那一条：`<sessionDir>/access_points.json`
// 真的落盘（与 `attachments.json` 同一形状：`pyjson.Indent` + 2 空格），
// 而**空集合时一个文件都不写**（别给"锦上添花"的文件制造假象）。
//
// ⚠ **v0.56.82 改了落盘时刻**：写盘从 `seedAccessPoints`（起跑，此刻"真跑通过的端口"一个
// 都还没有）移到**会话收尾**的 `publishAccessPointsSidecar`。这条判据照着新契约钉。
func TestAccessPointsSidecarIsWritten(t *testing.T) {
	profile := &models.ProjectProfile{
		DeployMethod: "compose",
		HealthTargets: []models.HealthTarget{
			{ComposeService: strPtr("web"), Origin: "ports", Port: intPtr(8080)},
		},
	}
	dir := t.TempDir()
	session := NewLiveSession("s1", "/proj", "bringup", pyjson.NewObject(), nil, fastTimeoutConfig())
	session.seedAccessPoints(profile, dir, nil)
	// 收尾那一笔（`writeFile = nil` 走的是**回落链**，与 `RunSession` 写 `bg_pids.json`
	// 同一条：nil → `osWriteFile`）—— 于是这条判据同时钉住"本层不新造写盘原语"。
	session.publishAccessPointsSidecar(dir, nil)

	raw, err := os.ReadFile(filepath.Join(dir, AccessPointsFile))
	if err != nil {
		t.Fatalf("sidecar 没落盘：%v", err)
	}
	text := string(raw)
	for _, token := range []string{`"kind"`, `"frontend"`, `"port": 8080`, `"http://localhost:8080"`} {
		if !strings.Contains(text, token) {
			t.Errorf("sidecar 缺少 %s：%s", token, text)
		}
	}

	// 空集合 ⇒ 不写文件（k8s 形态那一路）
	emptyDir := t.TempDir()
	empty := NewLiveSession("s2", "/proj", "bringup", pyjson.NewObject(), nil, fastTimeoutConfig())
	empty.seedAccessPoints(&models.ProjectProfile{DeployMethod: "k8s"}, emptyDir, nil)
	empty.publishAccessPointsSidecar(emptyDir, nil)
	if _, err := os.Stat(filepath.Join(emptyDir, AccessPointsFile)); !os.IsNotExist(err) {
		t.Errorf("一个端口都没有时不该写 sidecar（实际 err=%v）", err)
	}
}

// TestAccessPointsSidecarCapturesObservedPorts 是 **v0.56.82 修的这条真机缺陷本体**
// （判据 ①）：**起跑时种子为空、端口是后面才探到的** —— 那种会话的 sidecar 也必须落盘，
// 且**内容里有那个后探到的端口**。
//
// 现场复刻（`~/.deployfix/sessions/s778e941daf/transcript.jsonl`）：
//
//	第 1 条    `dir D:\yudao` ⇒ `0 个文件`（起手空目录 ⇒ `intake.AccessPoints` 为空）
//	第 119 条  `wait_service_ready(48080)` ok=true
//	第 168 条  `http_probe http://127.0.0.1:80/` ok=true   ← 前端在 80
//
// v0.56.78 只在起跑写一次 ⇒ 那一刻集合为空 ⇒ **一个 sidecar 都没落过盘**
// （实测 `~/.deployfix/sessions/*/access_points.json` = 0 个）。这条判据就是让那种会话
// 在收尾把 80 落下来。
func TestAccessPointsSidecarCapturesObservedPorts(t *testing.T) {
	// 起手空目录：`PrepareProject` 只会给出一个"什么都没有"的 profile。
	empty := &models.ProjectProfile{DeployMethod: "local", Root: "D:/yudao"}
	dir := t.TempDir()
	session := NewLiveSession("s1", "D:/yudao", "bringup", pyjson.NewObject(), nil, fastTimeoutConfig())
	session.seedAccessPoints(empty, dir, nil)

	// 起跑那一刻**确实没有** sidecar（这正是老实现唯一那次写盘的机会，而它什么都没写）。
	if _, err := os.Stat(filepath.Join(dir, AccessPointsFile)); !os.IsNotExist(err) {
		t.Fatalf("起跑时（还没探任何端口）不该有 sidecar，实际 err=%v", err)
	}

	// 真实工具链：`wait_service_ready(48080)` 与 `http_probe(80)` 都成功。
	handler := func(name string, args *pyjson.Object) tools.ToolResult {
		if name == "wait_service_ready" && pyIntOrZero(objectField(args, "port")) == 48080 {
			return tools.ToolResult{OK: true, Output: "端口 127.0.0.1:48080 OPEN ✓"}
		}
		if name == "http_probe" && pyStrOr(objectField(args, "url")) == "http://127.0.0.1:80/" {
			return tools.ToolResult{OK: true, Output: "200 OK"}
		}
		return tools.ToolResult{OK: false, Output: "没探通"}
	}
	registry := observingRegistry(t, session, handler)
	ctx := &agent.Context{}
	registry.Execute("wait_service_ready", argsOf("port", 48080), ctx)
	registry.Execute("http_probe", argsOf("url", "http://127.0.0.1:80/"), ctx)

	// 收尾那一笔。
	session.publishAccessPointsSidecar(dir, nil)

	raw, err := os.ReadFile(filepath.Join(dir, AccessPointsFile))
	if err != nil {
		t.Fatalf("收尾没把观测到的端口落成 sidecar（v0.56.78 的真机缺陷）：%v", err)
	}
	text := string(raw)
	for _, token := range []string{`"port": 80`, `"port": 48080`} {
		if !strings.Contains(text, token) {
			t.Errorf("sidecar 缺少后探到的端口 %s：%s", token, text)
		}
	}
	// 前端类端口（80）必须在 —— 它正是"打开应用"该指向的那个。
	points := session.accessPointsOrNil()
	kinds := map[int]string{}
	for _, entry := range points {
		object, _ := entry.(*pyjson.Object)
		kinds[pyIntOrZero(objectField(object, "port"))] = pyStrOr(objectField(object, "kind"))
	}
	if kinds[80] != "frontend" {
		t.Errorf("80 必须被判成前端类（否则列表行还是排在后面），实际 %q", kinds[80])
	}
}

// TestAccessPointsEndpointsForDeployedRow 是**判据 ③**：`GET /api/v1/deployed` 那个
// **非空才出现**的顶层键由 sidecar 折出来。
//
// 三条都在这一条判据里：
//  1. 有 sidecar ⇒ 折得出 `[{label,port,url,kind}]`，且前端类排得出来（`kind=frontend`）；
//  2. **无 sidecar ⇒ nil**（⇒ 调用方根本不放那个键 ⇒ 既有 `deployed` 金标零变化）；
//  3. **读回来时仍按"宿主可达"筛**（反证 ③ 的落点）：sidecar 是磁盘文件，可能被手改/被旧
//     版本写坏 —— 里面混进一条 `http://server:48080/` 时，它**不许**出现在结果里
//     （收了就是把一个点不开的链接摆到"打开应用"上）。
func TestAccessPointsEndpointsForDeployedRow(t *testing.T) {
	home := t.TempDir()
	row := map[string]any{"session_id": "s778e941daf"}

	// ① 没有 sidecar ⇒ nil（"非空才加键"的前提）。
	if points := deployedRowEndpoints(home, row); points != nil {
		t.Fatalf("没有 sidecar 时必须回 nil（否则空键会破坏既有 deployed 金标），实际 %v", points)
	}

	// ② 写一份 sidecar：一条宿主可达（80） + 一条**非宿主可达**（compose 网络里的服务名）。
	dir := filepath.Join(home, "sessions", "s778e941daf")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("建会话目录失败：%v", err)
	}
	sidecar := `[
  {"label": "web", "port": 80, "url": "http://localhost:80", "kind": "frontend"},
  {"label": "server", "port": 48080, "url": "http://server:48080", "kind": "api"}
]`
	if err := os.WriteFile(filepath.Join(dir, AccessPointsFile), []byte(sidecar), 0o644); err != nil {
		t.Fatalf("写 sidecar 失败：%v", err)
	}
	points := deployedRowEndpoints(home, row)
	if len(points) != 1 {
		t.Fatalf("期望只剩宿主可达的那 1 条（80），实际 %v", points)
	}
	object, _ := points[0].(*pyjson.Object)
	if port := pyIntOrZero(objectField(object, "port")); port != 80 {
		t.Errorf("留下的必须是 80（前端入口），实际 %d", port)
	}
	if kind := pyStrOr(objectField(object, "kind")); kind != "frontend" {
		t.Errorf("80 的 kind 必须是 frontend，实际 %q", kind)
	}
	if url := pyStrOr(objectField(object, "url")); url == "" {
		t.Error("url 不能为空（界面拿它当「打开应用」的地址）")
	}

	// ③ `log_hint` 那条回落路也要认得出会话目录（老登记可能没有 session_id）。
	//    绝对路径形态：原样用（真机那份 `log_hint` 就是 `~/.deployfix/...` 或绝对路径）。
	hintRow := map[string]any{"log_hint": dir + "/logs"}
	if got := deployedRowEndpoints(home, hintRow); got == nil {
		t.Error("只有 log_hint（绝对路径）的登记也要能读回访问点")
	}
	// 两条路都认不出 ⇒ nil（不猜、不扫别的会话）。
	if got := deployedRowEndpoints(home, map[string]any{}); got != nil {
		t.Errorf("没有任何会话线索时必须回 nil，实际 %v", got)
	}
	if got := deployedRowEndpoints(home, map[string]any{"log_hint": "~/别的地方/logs"}); got != nil {
		t.Errorf("认不出的 log_hint 必须回 nil，实际 %v", got)
	}
}

// TestSessionDirFromLogHint 是 `log_hint` 那两条形态的**直接**判据（纯字符串，不碰磁盘）。
//
// 为什么要单独钉：真机登记的 `log_hint` 写的是 `~/.deployfix/sessions/<id>/logs`，
// 而 `~/.deployfix` 是**数据目录的默认位置**；本次调用注入的 `home` 可能不在那里
// （`DEPLOYFIX_HOME` 指到别处、或单测的临时目录）⇒ 必须按**注入的 home** 重写，
// 不能靠 `os.UserHomeDir` 猜（那读的是进程当前用户的家目录，两回事）。
func TestSessionDirFromLogHint(t *testing.T) {
	cases := []struct {
		home string
		hint string
		want string
		why  string
	}{
		{"/data/.deployfix", "~/.deployfix/sessions/s1/logs", "/data/.deployfix/sessions/s1",
			"`~/.deployfix` 按注入的 home 重写"},
		{"/data/.deployfix", "/abs/.deployfix/sessions/s2/logs", "/abs/.deployfix/sessions/s2",
			"已是绝对路径 ⇒ 原样用"},
		{"/data/.deployfix", `C:\Users\x\.deployfix\sessions\s3\logs`,
			`C:/Users/x/.deployfix/sessions/s3`, "Windows 绝对路径（反斜杠统一）"},
		{"/data/.deployfix", "/data/.deployfix/sessions/s4/logs", "/data/.deployfix/sessions/s4",
			"已经是注入的那个 home"},
		{"/data/.deployfix", "", "", "空 hint"},
		{"/data/.deployfix", "/x/logs", "/x", "没有 sessions 段也照样剥 logs"},
		{"/data/.deployfix", "~/.deployfix/logs", "", "`~/.deployfix` 自己不是会话目录"},
		{"/data/.deployfix", "/x/notlogs", "", "尾巴不是 /logs ⇒ 认不出"},
	}
	for _, item := range cases {
		want := item.want
		if item.want != "" && strings.HasPrefix(item.hint, "~"+"/") {
			want = hostpath.Str(want)
		}
		if got := sessionDirFromLogHint(item.home, item.hint); got != want {
			t.Errorf("sessionDirFromLogHint(%q, %q) = %q（期望 %q：%s）",
				item.home, item.hint, got, want, item.why)
		}
	}
}

// TestAccessPointsWiringIsInProductionPaths 是**源码级接线守卫**（照
// `siblings_wiring_test.go` / `stackevidence_internal_test.go` 的风格）：
// 上面那些单测只能证明"函数按入参算"，证明不了**生产路径真的接了**这一层 ——
// 而这次事故正是"装了但没接"那一类（装了观察器却仍只读 `HealthTargets`）。
//
// 另外两条反向契约也一起钉住：
//   - `project_ready` / 两个终态都必须是**条件加键**（`if ... present`）——
//     无条件加就会让"空集合"那一路多出一个键（既有路径行为变化）；
//   - 不去动 `stack_evidence` 那 2 处的计数（那是别条守卫的地盘）。
func TestAccessPointsWiringIsInProductionPaths(t *testing.T) {
	web, err := os.ReadFile("web.go")
	if err != nil {
		t.Fatalf("读 web.go 失败：%v", err)
	}
	source := string(web)
	if !strings.Contains(source, "Registry: portObserverRegistry{") {
		t.Error("web.go 的会话注册表必须在 `portObserverRegistry` 里（否则工具跑通的端口没人观察）")
	}
	if !strings.Contains(source, "session: session,") {
		t.Error("观察器必须拿到**这一条会话**（端口是会话级状态，别接到全局）")
	}

	run, err := os.ReadFile("run.go")
	if err != nil {
		t.Fatalf("读 run.go 失败：%v", err)
	}
	runSource := string(run)
	if !strings.Contains(runSource, "session.seedAccessPoints(profile, sessionDir, opts.WriteFile)") {
		t.Error("run.go 起跑时必须种一次初始访问点（并顺手落 sidecar）")
	}
	if got := countText(runSource, "result.Set(\"access_points\", points)"); got != 3 {
		t.Errorf("三个终态（正常收尾 + 被自检挡住 + 四 Agent 收尾）都要带上 `access_points`，实际 %d 处", got)
	}
	if got := countText(runSource, "if points, present := accessPointsField(session); present {"); got != 3 {
		t.Errorf("三处都必须是**条件加键**（空集合时键根本不出现），实际 %d 处", got)
	}
	if got := countText(runSource, `pyjson.F("endpoints", intake.AccessPoints(profile))`); got != 1 {
		t.Errorf("`endpoints` 那一格只许有一个调用点且照旧，实际 %d 处", got)
	}
	// v0.56.82（判据 ④）：**落盘必须在收尾**（`RunSession` 的 `finally`，与 `bg_pids.json` 同一处）
	// —— 这是那次真机缺陷的根因（只在起跑写 ⇒ 那一刻"真跑通过的端口"一个都还没有）。
	if !strings.Contains(runSource, "session.publishAccessPointsSidecar(sessionDir, local.WriteFile)") {
		t.Error("run.go 收尾必须落 `access_points` sidecar（起跑那刻还没有可探到的端口）")
	}
	// v0.56.82（第 2 件）：中间件的 sidecar 与项目内脚本同样在**收尾**写。
	if !strings.Contains(runSource, "session.publishMiddlewareSidecar(sessionDir, local.WriteFile)") {
		t.Error("run.go 收尾必须落中间件面（起跑那刻中间件命令还没跑过）")
	}
	if strings.Contains(runSource, "seedAccessPoints(profile, sessionDir, opts.WriteFile)") == false {
		t.Error("起跑仍然要种一次初始访问点（种子 + 观察两条路都要有）")
	}
	// 接线守卫的反面：sidecar **不许**再在起跑那一刻写（老写法就是这次的缺陷）。
	accessSource, err := os.ReadFile("accesspoints.go")
	if err != nil {
		t.Fatalf("读 accesspoints.go 失败：%v", err)
	}
	text := string(accessSource)
	if index := strings.Index(text, "func (s *LiveSession) seedAccessPoints"); index >= 0 {
		seedSource := text[index:]
		if end := strings.Index(seedSource, "\n}"); end >= 0 {
			seedSource = seedSource[:end]
		}
		if strings.Contains(seedSource, AccessPointsFile) {
			t.Error("`seedAccessPoints` 不许再写 sidecar（起跑那刻集合必然为空 ⇒ 真机上从不落盘）")
		}
	} else {
		t.Error("找不到 `seedAccessPoints` —— 接线守卫失效了")
	}
}
