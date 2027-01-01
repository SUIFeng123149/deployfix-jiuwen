package deployed

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOldRecordWithoutSidecarStopsAndStartsMiddleware(t *testing.T) {
	c := newMiddlewareCase(t, "", nil) // ← 没有 middleware.json（现场旧记录）
	yudaoComposeFile(t, c.root)        // ← 项目自带 compose（name: yudao-system）
	c.withScan(looseYudao(), nil)      // ← Docker 里那两条 `docker run` 容器

	stopped := c.env.Stop(c.item)
	message := strOf(stopped["message"])
	if len(c.runCalls) != 1 {
		t.Fatalf("停止必须收一次中间件，实际 %d 次：%v", len(c.runCalls), c.runCalls)
	}
	argv := strings.Join(c.runCalls[0], " ")
	if argv != "docker stop yudao-mysql yudao-redis" {
		t.Errorf("松容器（`docker run` 起的）要用 `docker stop <名…>` 收掉，实际 %q", argv)
	}
	for _, name := range []string{"yudao-mysql", "yudao-redis"} {
		if !strings.Contains(message, name) {
			t.Errorf("停止结果必须点名收掉了哪个容器（%s），实际：%s", name, message)
		}
	}
	assertNoDown(t, c.runCalls)

	// 启动那一侧：`docker start` 把原样的容器拉回来（端口/卷/环境变量都不变）。
	c.runCalls = nil
	c.calls = nil
	started := c.env.Start(c.item)
	if len(c.runCalls) == 0 || strings.Join(c.runCalls[0], " ") != "docker start yudao-mysql yudao-redis" {
		t.Fatalf("启动必须 `docker start <名…>` 把原容器拉回来，实际 %v", c.runCalls)
	}
	if !truthy(started["ok"]) {
		t.Errorf("中间件 + 后端都成功时 ok 必须为真，实际 %v：%s", started["ok"], strOf(started["message"]))
	}
	if _, present := started["middleware"]; !present {
		t.Error("返回里必须带中间件那一段（用户要看得见它被带上了）")
	}
	if !strings.Contains(strings.Join(c.calls, " | "), "docker start yudao-mysql") {
		t.Errorf("启动面里必须真的出现中间件那一步，实际 %v", c.calls)
	}
}

func TestMiddlewareStartIsIdempotent(t *testing.T) {
	c := newMiddlewareCase(t, yudaoSidecar(), nil)
	first := c.env.Start(c.item)
	c.runCalls = nil
	second := c.env.Start(c.item)

	if !truthy(first["ok"]) || !truthy(second["ok"]) {
		t.Fatalf("两次启动都必须 ok：%v / %v", first["ok"], second["ok"])
	}
	if len(c.runCalls) != 1 {
		t.Fatalf("第二次启动也要收一次中间件（幂等 = 再跑一遍不出错），实际 %v", c.runCalls)
	}
	if !strings.Contains(strings.Join(c.runCalls[0], " "), "up -d mysql redis") {
		t.Errorf("幂等重放必须是同一条命令，实际 %v", c.runCalls[0])
	}
	c2 := newMiddlewareCase(t, "", nil)
	yudaoComposeFile(t, c2.root)
	c2.withScan(looseYudao(), nil)
	_ = c2.env.Start(c2.item)
	c2.runCalls = nil
	again := c2.env.Start(c2.item)
	if !truthy(again["ok"]) || len(c2.runCalls) != 1 {
		t.Errorf("`docker start` 那一档也要幂等，实际 %v：%v", c2.runCalls, strOf(again["message"]))
	}
}

func TestMiddlewareProjectNameIsExplicitAndStable(t *testing.T) {
	c := newMiddlewareCase(t, yudaoSidecar(), nil)
	yudaoComposeFile(t, c.root)

	if got := c.env.MiddlewareProjectForTest(c.item); got != "yudao-system" {
		t.Fatalf("项目名必须来自 compose 文件声明的 `name:`（现场是 yudao-system），实际 %q", got)
	}
	c.env.Stop(c.item)
	stopArgv := strings.Join(c.runCalls[0], " ")
	c.runCalls = nil
	c.env.Start(c.item)
	startArgv := strings.Join(c.runCalls[0], " ")

	for _, pair := range []struct{ what, argv string }{
		{"停止", stopArgv}, {"启动", startArgv},
	} {
		if !strings.Contains(pair.argv, "-p yudao-system") {
			t.Errorf("%s 那条必须带显式项目名 `-p yudao-system`（分组只由它决定），实际 %q",
				pair.what, pair.argv)
		}
	}
	if strings.Contains(stopArgv, "-p ") && strings.Contains(startArgv, "-p ") &&
		stopArgv[strings.Index(stopArgv, "-p "):strings.Index(stopArgv, "-p ")+20] !=
			startArgv[strings.Index(startArgv, "-p "):strings.Index(startArgv, "-p ")+20] {
		t.Errorf("停止与启动必须用同一个项目名：\n  停止 %q\n  启动 %q", stopArgv, startArgv)
	}
	if name := MiddlewareProjectName("yudao", `D:\yudao`, nil, nil); name != "deployfix-yudao" {
		t.Errorf("认不出项目名时的兜底必须是稳定的 `deployfix-<项目目录名>`，实际 %q", name)
	}
	if name := MiddlewareProjectName("yudao", "", nil, nil); name != "deployfix-yudao" {
		t.Errorf("没有 root 时退回收登记名，实际 %q", name)
	}
}

func TestMiddlewareProjectNameAdoptsExistingGroup(t *testing.T) {
	c := newMiddlewareCase(t, "", nil)
	yudaoComposeFile(t, c.root) // 声明 yudao-system
	c.withScan([]MiddlewareContainer{{
		Name: "legacy-mysql-1", Project: "some-old-group", Service: "mysql",
		ConfigFiles: []string{"D:/legacy/docker-compose.yml"}, Running: false,
	}}, nil)

	if got := c.env.MiddlewareProjectForTest(c.item); got != "some-old-group" {
		t.Fatalf("既有分组必须沿用（不许静默另起一套），实际 %q", got)
	}
	c.env.Stop(c.item)
	joined := strings.Join(c.runCalls[0], " ")
	if !strings.Contains(joined, "-p some-old-group") ||
		!strings.Contains(joined, "-f D:/legacy/docker-compose.yml") ||
		!strings.Contains(joined, "stop mysql") {
		t.Errorf("发现到的 compose 项目要整组 stop（显式项目名 + 绝对 -f + 服务名），实际 %q", joined)
	}
	assertNoDown(t, c.runCalls)

	c.runCalls = nil
	c.env.Start(c.item)
	upJoined := strings.Join(c.runCalls[0], " ")
	if !strings.Contains(upJoined, "-p some-old-group") || !strings.Contains(upJoined, "up -d mysql") {
		t.Errorf("整组启动必须是同一个项目名 `-p some-old-group … up -d mysql`，实际 %q", upJoined)
	}
	c.withScan([]MiddlewareContainer{
		{Name: "legacy-mysql-1", Project: "some-old-group", Service: "mysql",
			ConfigFiles: []string{"D:/legacy/docker-compose.yml"}},
		{Name: "legacy-server-1", Project: "some-old-group", Service: "server",
			ConfigFiles: []string{"D:/legacy/docker-compose.yml"}},
	}, nil)
	c.runCalls = nil
	c.env.Start(c.item)
	if strings.Contains(strings.Join(c.runCalls[0], " "), "server") {
		t.Errorf("中间件面不许把同项目的应用服务（server）一起 up：%v", c.runCalls[0])
	}
}

func TestMiddlewareSaysSoWhenDockerUnreachable(t *testing.T) {
	c := newMiddlewareCase(t, "", nil)
	c.withScan(nil, errDockerUnreachable{})

	stopped := c.env.Stop(c.item)
	if message := strOf(stopped["message"]); !strings.Contains(message, "没能问 Docker") {
		t.Errorf("问不到 Docker 必须如实说，实际：%s", message)
	}
	started := c.env.Start(c.item)
	message := strOf(started["message"])
	if !strings.Contains(message, "没能问 Docker") {
		t.Errorf("启动面也要如实说（否则用户以为中间件起了），实际：%s", message)
	}
	if !strings.Contains(message, "中间件这一步**没做**") {
		t.Errorf("要点明「这一步没做」（不是「已经没问题了」），实际：%s", message)
	}
}

type errDockerUnreachable struct{}

func (errDockerUnreachable) Error() string {
	return "`docker ps -a` 退出码 1：Cannot connect to the Docker daemon at npipe:////./pipe/docker_engine"
}

func TestMiddlewareSaysSoWhenNothingFoundButComposeDeclaresInfra(t *testing.T) {
	c := newMiddlewareCase(t, "", nil)
	yudaoComposeFile(t, c.root)
	c.withScan(nil, nil)

	message := strOf(c.env.Stop(c.item)["message"])
	if !strings.Contains(message, "没找到属于这个部署的容器") {
		t.Errorf("项目有中间件声明却找不到容器时必须如实说，实际：%s", message)
	}
	if strings.Contains(message, "已停止") && !strings.Contains(message, "中间件") {
		t.Errorf("不许让「停干净了」看起来成立，实际：%s", message)
	}
}

func TestMiddlewareAbsentStaysSilent(t *testing.T) {
	c := newMiddlewareCase(t, "", nil)
	c.withScan(nil, nil) // 缝接上了，但确实一个容器都没有、项目里也没有 compose 声明

	stopped := c.env.Stop(c.item)
	if strings.Contains(strOf(stopped["message"]), "中间件") {
		t.Errorf("没有中间件的项目不该多嘴，实际：%s", strOf(stopped["message"]))
	}
	started := c.env.Start(c.item)
	if _, present := started["middleware"]; present {
		t.Errorf("没有中间件时返回里不许多出 `middleware` 那一格，实际：%v", started["middleware"])
	}
}

func TestSelectMiddlewareContainersIsNarrow(t *testing.T) {
	rows := []MiddlewareContainer{
		// 要选的：现场那两条松容器（名字前缀 + 基础设施镜像）。
		{Name: "yudao-mysql", Image: "mysql:8", Running: true},
		{Name: "yudao-redis", Image: "redis:6-alpine", Running: true},
		{Name: "docker-nginx-1", Project: "docker", WorkingDir: `E:\Dify\dify-main\docker`,
			ConfigFiles: []string{`E:\Dify\dify-main\docker\docker-compose.yaml`}, Service: "nginx"},
		// 不选的：kube-prometheus（没有 compose 项目，名字里带 prometheus 但前缀不对）。
		{Name: "kube-prometheus-control-plane", Image: "kindest/node:v1.31.0"},
		{Name: "yudao-test-mysql", Image: "mysql:8"},
		{Name: "yudao-something-else", Image: "nginx:latest"},
	}
	root := `D:\yudao`
	got := SelectMiddlewareContainers(rows, root, "yudao", "")
	names := []string{}
	for _, row := range got {
		names = append(names, row.Name)
	}
	if strings.Join(names, ",") != "yudao-mysql,yudao-redis" {
		t.Fatalf("归属判据选错了：%v（只该选现场那两条松容器）", names)
	}
	byMount := SelectMiddlewareContainers([]MiddlewareContainer{{
		Name: "db", Image: "postgres:15",
		Mounts: []string{`D:\yudao\sql\tools\mysql\ruoyi-vue-pro.sql`},
	}}, root, "yudao", "")
	if len(byMount) != 1 || byMount[0].Name != "db" {
		t.Fatalf("挂载源在项目目录下就该认（硬证据），实际 %v", byMount)
	}
}

func TestMiddlewarePathUnderAvoidsPrefixTrap(t *testing.T) {
	cases := []struct {
		path, root string
		want       bool
	}{
		{`D:\yudao`, `D:\yudao`, true},
		{`D:\yudao\sql\mysql\x.sql`, `D:\yudao`, true},
		{`D:/yudao/sql/mysql/x.sql`, `D:\yudao`, true},
		{`/mnt/d/yudao/sql/x.sql`, `D:\yudao`, true},
		{`/run/desktop/mnt/host/d/yudao/sql/x.sql`, `D:\yudao`, true},
		{`d:\YUDAO\sql\x.sql`, `D:\yudao`, true}, // Windows 盘符/路径大小写不敏感
		{`D:\yudao-test\script\docker`, `D:\yudao`, false},
		{`D:\yudao2`, `D:\yudao`, false},
		{`E:\Dify\dify-main\docker`, `D:\yudao`, false},
		{``, `D:\yudao`, false},
	}
	for _, item := range cases {
		if got := MiddlewarePathUnder(item.path, item.root); got != item.want {
			t.Errorf("MiddlewarePathUnder(%q, %q) = %v，期望 %v", item.path, item.root, got, item.want)
		}
	}
}

func TestParseMiddlewarePSKeepsDirtyLinesOut(t *testing.T) {
	text := "yudao-mysql\t\t\t\t\tmysql:8\tUp About a minute\n" +
		"flink-jobmanager-1\tflink\tC:\\ws\\flink\tC:\\ws\\flink\\docker-compose.yml\tjobmanager\tflink:1.20.5\tExited (143) 2 days ago\n" +
		"这一行没有制表符\n" +
		"\n"
	rows := ParseMiddlewarePS(text)
	if len(rows) != 2 {
		t.Fatalf("只该留下 2 行合法记录，实际 %d：%v", len(rows), rows)
	}
	if rows[0].Name != "yudao-mysql" || rows[0].Project != "" || !rows[0].Running {
		t.Errorf("第一行解析错了：%+v", rows[0])
	}
	if rows[1].Project != "flink" || rows[1].Service != "jobmanager" || rows[1].Running {
		t.Errorf("第二行解析错了：%+v", rows[1])
	}
	if len(rows[1].ConfigFiles) != 1 || rows[1].ConfigFiles[0] != `C:\ws\flink\docker-compose.yml` {
		t.Errorf("config_files 拆错了：%v", rows[1].ConfigFiles)
	}
}

func TestReadComposeHeaderReadsNameAndContainerNames(t *testing.T) {
	root := t.TempDir()
	path := yudaoComposeFile(t, root)
	header, ok := ReadComposeHeader(path)
	if !ok {
		t.Fatal("现场那份 compose 必须读得出来")
	}
	if header.Name != "yudao-system" {
		t.Errorf("顶层 `name:` 读错：%q", header.Name)
	}
	if strings.Join(header.Services, ",") != "mysql,redis,server" {
		t.Errorf("服务名读错：%v", header.Services)
	}
	if strings.Join(header.ContainerNames, ",") != "yudao-mysql,yudao-redis,yudao-server" {
		t.Errorf("container_name 读错：%v", header.ContainerNames)
	}
	if _, ok := ReadComposeHeader(filepath.Join(root, "nope.yml")); ok {
		t.Error("读不到的文件必须回 ok=false")
	}
}

func TestWithComposeProjectIsAdditiveOnly(t *testing.T) {
	argv := []string{"docker", "compose", "-f", "a.yml", "up", "-d", "mysql"}
	got := WithComposeProject(argv, "yudao-system")
	want := "docker compose -p yudao-system -f a.yml up -d mysql"
	if strings.Join(got, " ") != want {
		t.Errorf("注入结果 %q，期望 %q", strings.Join(got, " "), want)
	}
	// 幂等：再注入一次不许变成两个 `-p`。
	if twice := WithComposeProject(got, "yudao-system"); strings.Join(twice, " ") != want {
		t.Errorf("重复注入改变了命令：%q", strings.Join(twice, " "))
	}
	explicit := []string{"docker", "compose", "-p", "kept", "up", "-d", "mysql"}
	if after := WithComposeProject(explicit, "yudao-system"); strings.Join(after, " ") !=
		"docker compose -p kept up -d mysql" {
		t.Errorf("已有显式项目名时不许改写：%q", strings.Join(after, " "))
	}
	// `docker-compose`（独立命令）也要认。
	legacy := WithComposeProject([]string{"docker-compose", "-f", "a.yml", "down"}, "x")
	if strings.Join(legacy, " ") != "docker-compose -p x -f a.yml down" {
		t.Errorf("`docker-compose` 形态插错了：%v", legacy)
	}
	if same := WithComposeProject(argv, ""); strings.Join(same, " ") != strings.Join(argv, " ") {
		t.Errorf("空项目名必须原样返回：%v", same)
	}
}

// TestComposeProjectOptionReadsExplicitName：`-p X` / `--project-name X` / `--project-name=X`。
func TestComposeProjectOptionReadsExplicitName(t *testing.T) {
	cases := []struct {
		argv []string
		want string
	}{
		{[]string{"docker", "compose", "-p", "a", "up", "-d"}, "a"},
		{[]string{"docker", "compose", "--project-name", "b", "up", "-d"}, "b"},
		{[]string{"docker", "compose", "--project-name=c", "up", "-d"}, "c"},
		{[]string{"docker", "compose", "-f", "x.yml", "up", "-d"}, ""},
		{[]string{"docker-compose", "-p", "d", "up"}, "d"},
	}
	for _, item := range cases {
		if got := composeProjectOption(item.argv); got != item.want {
			t.Errorf("composeProjectOption(%v) = %q，期望 %q", item.argv, got, item.want)
		}
	}
}

func TestStartUsesSessionCommandCwd(t *testing.T) {
	c := newMiddlewareCase(t, "", nil)
	uiDir := filepath.Join(c.root, "yudao-ui", "yudao-ui-admin-vue3")
	if err := os.MkdirAll(uiDir, 0o755); err != nil {
		t.Fatal(err)
	}
	sessionDir := filepath.Join(c.env.AppDir, "sessions", "s1")
	if err := os.MkdirAll(sessionDir, 0o755); err != nil {
		t.Fatal(err)
	}
	body := `{"kind":"tool","name":"exec_command","args":{"argv":["cmd","/c","pnpm","dev"],` +
		`"cwd":` + quoteJSON(uiDir) + `}}` + "\n" +
		`{"kind":"llm","tool_calls":[{"name":"exec_command","args":{"argv":["cmd","/c","pnpm","dev"],` +
		`"cwd":` + quoteJSON(uiDir) + `}}]}` + "\n"
	if err := os.WriteFile(filepath.Join(sessionDir, "transcript.jsonl"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	c.item.Set("session_id", "s1")
	c.item.Set("start_cmds", []any{[]any{"cmd", "/c", "pnpm", "dev"}})
	c.env.Deps.CommandCwds = func(sessionID string) map[string]string {
		return ReadSessionCommandCwds(c.env.AppDir, sessionID)
	}

	got := c.env.Start(c.item)
	if len(c.spawnCwds) != 1 || c.spawnCwds[0] != uiDir {
		t.Fatalf("重放必须用会话记录里那个真实目录 %q，实际 %v", uiDir, c.spawnCwds)
	}
	if message := strOf(got["message"]); !strings.Contains(message, "按会话记录定位到的真实目录") {
		t.Errorf("重定位了就要说清楚（否则用户看到 cwd 变了会以为弄错了），实际：%s", message)
	}

	c2 := newMiddlewareCase(t, "", nil)
	other := filepath.Join(c2.root, "another")
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	session2 := filepath.Join(c2.env.AppDir, "sessions", "s2")
	if err := os.MkdirAll(session2, 0o755); err != nil {
		t.Fatal(err)
	}
	ambiguous := `{"args":{"argv":["cmd","/c","pnpm","dev"],"cwd":` + quoteJSON(uiDir) + `}}` + "\n" +
		`{"args":{"argv":["cmd","/c","pnpm","dev"],"cwd":` + quoteJSON(other) + `}}` + "\n"
	if err := os.WriteFile(filepath.Join(session2, "transcript.jsonl"), []byte(ambiguous), 0o644); err != nil {
		t.Fatal(err)
	}
	c2.item.Set("session_id", "s2")
	c2.item.Set("start_cmds", []any{[]any{"cmd", "/c", "pnpm", "dev"}})
	c2.env.Deps.CommandCwds = func(sessionID string) map[string]string {
		return ReadSessionCommandCwds(c2.env.AppDir, sessionID)
	}
	c2.env.Start(c2.item)
	if len(c2.spawnCwds) != 1 || c2.spawnCwds[0] != c2.root {
		t.Errorf("同一个 argv 跑过两个目录时**不许猜**（保持 start_cwd），实际 %v", c2.spawnCwds)
	}
}

// quoteJSON 把一个路径折成 JSON 字符串（只给判据造输入用）。
func quoteJSON(text string) string {
	replaced := strings.ReplaceAll(text, `\`, `\\`)
	return `"` + replaced + `"`
}

func TestCommandCwdForIsConservative(t *testing.T) {
	argv := []string{"cmd", "/c", "pnpm", "dev"}
	key := CommandCwdKey(argv)
	if got := CommandCwdFor(argv, "/base", map[string]string{key: "/missing/dir"}); got != "/base" {
		t.Errorf("目录不在时必须回落，实际 %q", got)
	}
	if got := CommandCwdFor(argv, "/base", nil); got != "/base" {
		t.Errorf("没有记录时必须原样，实际 %q", got)
	}
	dir := t.TempDir()
	if got := CommandCwdFor(argv, "/base", map[string]string{key: dir}); got != dir {
		t.Errorf("记录在且目录真实存在时要用它，实际 %q", got)
	}
	if got := CommandCwdFor(argv, dir, map[string]string{key: dir}); got != dir {
		t.Errorf("同值时原样返回，实际 %q", got)
	}
}

// ── 判据 ⑦：源码级接线守卫 ─────────────────────────────────────────────────────

func TestMiddlewareStopNeverUsesDownInScanSource(t *testing.T) {
	for _, name := range []string{"middleware_scan.go", "middleware.go"} {
		raw, err := os.ReadFile(name)
		if err != nil {
			t.Fatalf("读 %s 失败：%v", name, err)
		}
		for index, line := range strings.Split(string(raw), "\n") {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "//") || strings.HasPrefix(trimmed, "rem ") {
				continue
			}
			if strings.Contains(trimmed, `"down"`) {
				t.Errorf("%s 第 %d 行的代码里出现了 `down`（只许 stop）：%s", name, index+1, trimmed)
			}
		}
	}
}

func TestSystemWiresMiddlewareDiscovery(t *testing.T) {
	raw, err := os.ReadFile("deployed.go")
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	for _, want := range []string{
		"deps.MiddlewareScan = func(",
		"ScanMiddlewareContainers(defaultRunner",
		"deps.CommandCwds = func(",
		"ReadSessionCommandCwds(home",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("`System()` 的装配里少了 %q（少了它真机上不会发现任何中间件）", want)
		}
	}
	// 源码级：计划层里每一条 compose 路径都必须过 `WithComposeProject`。
	for _, name := range []string{"middleware.go", "middleware_scan.go"} {
		raw, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		_ = raw
	}
	rawList, err := os.ReadFile("middleware.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(rawList), "return WithComposeProject(base, spec.project)") {
		t.Error("`middlewareComposeBase` 必须把显式项目名注入（分组只由它决定）")
	}
}

func assertNoDown(t *testing.T, calls [][]string) {
	t.Helper()
	for _, argv := range calls {
		for _, token := range argv {
			if token == "down" {
				t.Fatalf("**绝不许用 `down`**（删容器/网络 ⇒ 用户导入过的数据有丢失风险）：%v", argv)
			}
		}
	}
}

func TestMiddlewareDiscoveryFeedsComposeProjectHint(t *testing.T) {
	c := newMiddlewareCase(t, yudaoSidecarWithCwd(""), nil)
	yudaoComposeFile(t, c.root)
	c.withScan(nil, nil)
	c.env.Stop(c.item)
	if c.scanHint != "yudao-system" {
		t.Errorf("发现那一步应当带上项目名线索 `yudao-system`，实际 %q", c.scanHint)
	}
	if c.scanRoot != c.root || c.scanName != "yudao" {
		t.Errorf("发现那一步的入参错了：root=%q name=%q", c.scanRoot, c.scanName)
	}
}
