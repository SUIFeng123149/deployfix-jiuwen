package web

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

func argsOf(pairs ...any) *pyjson.Object {
	object := pyjson.NewObject()
	for index := 0; index+1 < len(pairs); index += 2 {
		object.Set(pairs[index].(string), pairs[index+1])
	}
	return object
}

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

	other := NewLiveSession("s2", "/proj", "bringup", pyjson.NewObject(), nil, fastTimeoutConfig())
	otherRegistry := observingRegistry(t, other, handler)
	if result := otherRegistry.Execute("wait_service_ready", argsOf("port", 48080), ctx); !result.OK {
		t.Fatalf("包装层不许改返回值，实际 ok=false：%s", result.Output)
	}
	if points := other.accessPointsOrNil(); len(points) != 1 {
		t.Errorf("收端口的是被观察的那条会话，实际 %v", points)
	}
	untouched := NewLiveSession("s3", "/proj", "bringup", pyjson.NewObject(), nil, fastTimeoutConfig())
	if points := untouched.accessPointsOrNil(); points != nil {
		t.Errorf("没接过任何工具调用的会话不许有访问点，实际 %v", points)
	}
}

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

func TestPortObserverTakesOnlySuccessfulAndHostReachable(t *testing.T) {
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

	registry.Execute("http_probe", argsOf("url", "http://127.0.0.1:8080/"), ctx)
	registry.Execute("http_probe", argsOf("url", "http://localhost:8080/"), ctx)
	registry.Execute("http_probe", argsOf("url", "http://127.0.0.1:9000/"), ctx)
	registry.Execute("http_probe", argsOf("url", "http://server:48080/"), ctx)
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
	first, _ := points[0].(*pyjson.Object)
	if got := pyStrOr(objectField(first, "url")); got != "http://localhost:8080" {
		t.Errorf("访问地址必须是前端 8080（不是后端 API），实际 %q", got)
	}
}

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

func TestProjectReadyPayloadOmitsEmptyAccessPoints(t *testing.T) {
	k8s := &models.ProjectProfile{
		Root:          "D:/proj",
		Stack:         "unknown",
		DeployMethod:  "k8s",
		HealthTargets: []models.HealthTarget{{ComposeService: strPtr("k8s:app")}},
	}
	ctx := tools.NewToolContext(*k8s, models.EnvFingerprint{}, "")

	plain := NewLiveSession("s1", "/proj", "bringup", pyjson.NewObject(), nil, fastTimeoutConfig())
	if _, present := projectReadyPayload(plain, k8s, ctx, nil).Get("access_points"); present {
		t.Error("没启用采集器时 `access_points` 不该出现")
	}
	empty := NewLiveSession("s2", "/proj", "bringup", pyjson.NewObject(), nil, fastTimeoutConfig())
	empty.seedAccessPoints(k8s, "", nil)
	if points := empty.accessPointsOrNil(); points != nil {
		t.Fatalf("k8s 形态不该有宿主访问点，实际 %v", points)
	}
	if _, present := projectReadyPayload(empty, k8s, ctx, nil).Get("access_points"); present {
		t.Error("空集合时 `access_points` 不该出现（既有 project_ready 逐字节不变）")
	}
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
	if _, present := payload.Get("endpoints"); !present {
		t.Error("`endpoints` 必须照旧在（新键只是加法）")
	}
}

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

	emptyDir := t.TempDir()
	empty := NewLiveSession("s2", "/proj", "bringup", pyjson.NewObject(), nil, fastTimeoutConfig())
	empty.seedAccessPoints(&models.ProjectProfile{DeployMethod: "k8s"}, emptyDir, nil)
	empty.publishAccessPointsSidecar(emptyDir, nil)
	if _, err := os.Stat(filepath.Join(emptyDir, AccessPointsFile)); !os.IsNotExist(err) {
		t.Errorf("一个端口都没有时不该写 sidecar（实际 err=%v）", err)
	}
}

func TestAccessPointsSidecarCapturesObservedPorts(t *testing.T) {
	// 起手空目录：`PrepareProject` 只会给出一个"什么都没有"的 profile。
	empty := &models.ProjectProfile{DeployMethod: "local", Root: "D:/yudao"}
	dir := t.TempDir()
	session := NewLiveSession("s1", "D:/yudao", "bringup", pyjson.NewObject(), nil, fastTimeoutConfig())
	session.seedAccessPoints(empty, dir, nil)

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

func TestAccessPointsEndpointsForDeployedRow(t *testing.T) {
	home := t.TempDir()
	row := map[string]any{"session_id": "s778e941daf"}

	if points := deployedRowEndpoints(home, row); points != nil {
		t.Fatalf("没有 sidecar 时必须回 nil（否则空键会破坏既有 deployed 金标），实际 %v", points)
	}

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

	hintRow := map[string]any{"log_hint": dir + "/logs"}
	if got := deployedRowEndpoints(home, hintRow); got == nil {
		t.Error("只有 log_hint（绝对路径）的登记也要能读回访问点")
	}
	if got := deployedRowEndpoints(home, map[string]any{}); got != nil {
		t.Errorf("没有任何会话线索时必须回 nil，实际 %v", got)
	}
	if got := deployedRowEndpoints(home, map[string]any{"log_hint": "~/别的地方/logs"}); got != nil {
		t.Errorf("认不出的 log_hint 必须回 nil，实际 %v", got)
	}
}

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
	if !strings.Contains(runSource, "session.publishAccessPointsSidecar(sessionDir, local.WriteFile)") {
		t.Error("run.go 收尾必须落 `access_points` sidecar（起跑那刻还没有可探到的端口）")
	}
	if !strings.Contains(runSource, "session.publishMiddlewareSidecar(sessionDir, local.WriteFile)") {
		t.Error("run.go 收尾必须落中间件面（起跑那刻中间件命令还没跑过）")
	}
	if strings.Contains(runSource, "seedAccessPoints(profile, sessionDir, opts.WriteFile)") == false {
		t.Error("起跑仍然要种一次初始访问点（种子 + 观察两条路都要有）")
	}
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
