package deployed

// v0.56.83：**中间件的「发现」层**（不依赖会话收尾那次采集）—— 判据与反证。
//
// # 这一批判据要钉住的那句话
//
// "用户现在这条记录（建于采集机制之前、永远不会有 `middleware.json`）点**停止**要真的
// 把中间件停掉、点**启动**要真的把它们起回来，而且**幂等**；同时同一个项目的容器要稳定地
// 落在**同一个显式 compose 项目名**下。"
//
// 一手现场（`~/.deployfix`）：
//
//	登记 d9ad6b63e12 / de752afbaea  form=local  root=D:\yudao  name=yudao
//	容器 yudao-mysql(mysql:8) / yudao-redis(redis:6-alpine)：`docker inspect .Config.Labels`
//	     = `map[]`（**一个 compose 标签都没有**）—— 它们是两条 `docker run` 起的
//	     （`sessions/s01f46761e7/transcript.jsonl` 第 7/9、8/10 条；`sessions.db` commands 544/545）。
//	`D:\yudao\.deployfix\` 与 `~/.deployfix/sessions/*/middleware.json`：**都不存在**。
//	项目自带的 `D:\yudao\script\docker\docker-compose.yml` 第 3 行：`name: yudao-system`
//	     （历史分组名 —— **不是**目录名 `docker`）。
//
// ⚠ 全部用 `go test -count=1` 直跑（`inner.sh` 吃缓存 ⇒ 改红后会回上一次的 `ok (cached)`）。

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// ── 判据 ①：**旧记录**（没有 middleware.json）照样停得掉、起得来 ─────────────────

// TestOldRecordWithoutSidecarStopsAndStartsMiddleware 是这一批的**主判据**。
//
// 现场那条记录没有 sidecar，`middlewaresOf` 返回空 —— v0.56.82 在这一档上是**一步都不做**
// （所以用户报"停止后中间件不会一起停掉"）。这一条要求：没有 sidecar 也照样按
// **运行时发现**到的容器停 / 起。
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

// TestMiddlewareStartIsIdempotent 是**判据 ②** 的"幂等"那半边：
// 重复点「启动」不许报错、也不许换一条命令（用户报的"启动会失败"里有一半是重复点出来的）。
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
	// `docker start` 那一档同样幂等（真机实测：对已在跑的容器再 start ⇒ rc=0）。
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

// ── 判据 ③：compose 项目名**显式且稳定**（Stop 与 Start 用同一个）────────────────

// TestMiddlewareProjectNameIsExplicitAndStable 钉住"分组"的唯一来源：
// 每条 compose 命令里都必须出现 `-p <名>`，且 Stop 与 Start 用的是**同一个**名字；
// 名字来自 compose 文件声明的 `name:`（历史那个 `yudao-system`），**不是目录名**。
func TestMiddlewareProjectNameIsExplicitAndStable(t *testing.T) {
	c := newMiddlewareCase(t, yudaoSidecar(), nil)
	// sidecar 里的 `-f script/docker/docker-compose.yml` 是相对路径 ⇒ 在项目根下造出它，
	// 于是"项目名"应当来自**这份文件声明的 `name:`**。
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
	// Stop 与 Start **同一个名字** —— 换名字就是"静默另起一套"。
	if strings.Contains(stopArgv, "-p ") && strings.Contains(startArgv, "-p ") &&
		stopArgv[strings.Index(stopArgv, "-p "):strings.Index(stopArgv, "-p ")+20] !=
			startArgv[strings.Index(startArgv, "-p "):strings.Index(startArgv, "-p ")+20] {
		t.Errorf("停止与启动必须用同一个项目名：\n  停止 %q\n  启动 %q", stopArgv, startArgv)
	}
	// 兜底名必须**显式带前缀**、且从**登记行里的 root** 推（不是进程当前目录）。
	if name := MiddlewareProjectName("yudao", `D:\yudao`, nil, nil); name != "deployfix-yudao" {
		t.Errorf("认不出项目名时的兜底必须是稳定的 `deployfix-<项目目录名>`，实际 %q", name)
	}
	if name := MiddlewareProjectName("yudao", "", nil, nil); name != "deployfix-yudao" {
		t.Errorf("没有 root 时退回收登记名，实际 %q", name)
	}
}

// TestMiddlewareProjectNameAdoptsExistingGroup 是"**不许静默另起一套**"那一条：
// 既有容器已经落在某个 compose 项目名下 ⇒ **沿用那个名字**（换成新的就是在 Docker Desktop
// 里凭空多出一个组、旧组还在）。
func TestMiddlewareProjectNameAdoptsExistingGroup(t *testing.T) {
	c := newMiddlewareCase(t, "", nil) // 没有 sidecar ⇒ 一定要走"发现"那条路
	yudaoComposeFile(t, c.root)        // 声明 yudao-system
	c.withScan([]MiddlewareContainer{{
		Name: "legacy-mysql-1", Project: "some-old-group", Service: "mysql",
		ConfigFiles: []string{"D:/legacy/docker-compose.yml"}, Running: false,
	}}, nil)

	if got := c.env.MiddlewareProjectForTest(c.item); got != "some-old-group" {
		t.Fatalf("既有分组必须沿用（不许静默另起一套），实际 %q", got)
	}
	// 发现到的 compose 项目整组 stop：`-p <既有名>` + 标签里的 **绝对** `-f` + 服务名。
	c.env.Stop(c.item)
	joined := strings.Join(c.runCalls[0], " ")
	if !strings.Contains(joined, "-p some-old-group") ||
		!strings.Contains(joined, "-f D:/legacy/docker-compose.yml") ||
		!strings.Contains(joined, "stop mysql") {
		t.Errorf("发现到的 compose 项目要整组 stop（显式项目名 + 绝对 -f + 服务名），实际 %q", joined)
	}
	assertNoDown(t, c.runCalls)

	// 启动那侧用**同一个**名字 + `up -d`。
	c.runCalls = nil
	c.env.Start(c.item)
	upJoined := strings.Join(c.runCalls[0], " ")
	if !strings.Contains(upJoined, "-p some-old-group") || !strings.Contains(upJoined, "up -d mysql") {
		t.Errorf("整组启动必须是同一个项目名 `-p some-old-group … up -d mysql`，实际 %q", upJoined)
	}
	// ⚠ 同一项目里的**应用**服务不许被中间件面带走（`server` 会去抢 48080）。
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

// ── 判据 ④：**如实说**（绝不假装停/起干净了）────────────────────────────────────

// TestMiddlewareSaysSoWhenDockerUnreachable 是"发现不到就要说"那一条：
// 问不到 Docker 时**必须**写出来，而不是静默当成"没有中间件"。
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

// errDockerUnreachable 是"docker 守护进程没起"那种错误（真机原文）。
type errDockerUnreachable struct{}

func (errDockerUnreachable) Error() string {
	return "`docker ps -a` 退出码 1：Cannot connect to the Docker daemon at npipe:////./pipe/docker_engine"
}

// TestMiddlewareSaysSoWhenNothingFoundButComposeDeclaresInfra：项目里明明声明了中间件，
// 却一个容器都没找到 ⇒ 必须说出来（这正是"停止看着像干净了、其实容器还在"的那种洞）。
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

// TestMiddlewareAbsentStaysSilent 是上面那条的**反面**（防止"到处刷屏"）：
// 一个真没有中间件的部署（没有 compose 声明、也没有容器）⇒ 一个字都不多说。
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

// ── 判据 ⑤：发现层的**纯函数**判据（归属、解析、项目名）────────────────────────

// TestSelectMiddlewareContainersIsNarrow 是归属判据的**反证面**：
// 真机上那些不相干的容器（Dify 的 12 个 `docker` 项目容器、kube-prometheus、别的
// `yudao-test` 目录下的东西）**一个都不许**被选中 —— 误伤就是去停别人的容器。
func TestSelectMiddlewareContainersIsNarrow(t *testing.T) {
	rows := []MiddlewareContainer{
		// 要选的：现场那两条松容器（名字前缀 + 基础设施镜像）。
		{Name: "yudao-mysql", Image: "mysql:8", Running: true},
		{Name: "yudao-redis", Image: "redis:6-alpine", Running: true},
		// 不选的：Dify 那套（compose 项目 `docker`，工作目录在 E:\Dify —— 不在本部署根下）。
		{Name: "docker-nginx-1", Project: "docker", WorkingDir: `E:\Dify\dify-main\docker`,
			ConfigFiles: []string{`E:\Dify\dify-main\docker\docker-compose.yaml`}, Service: "nginx"},
		// 不选的：kube-prometheus（没有 compose 项目，名字里带 prometheus 但前缀不对）。
		{Name: "kube-prometheus-control-plane", Image: "kindest/node:v1.31.0"},
		// 不选的：**别的目录**（`D:\yudao-test` ≠ `D:\yudao`）下的同类容器 —— 前缀陷阱。
		{Name: "yudao-test-mysql", Image: "mysql:8"},
		// 不选的：前缀对、但**不是基础设施**（别人的业务容器）。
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
	// 挂载源在项目目录里 = 硬证据（名字前缀不对也认）。
	byMount := SelectMiddlewareContainers([]MiddlewareContainer{{
		Name: "db", Image: "postgres:15",
		Mounts: []string{`D:\yudao\sql\tools\mysql\ruoyi-vue-pro.sql`},
	}}, root, "yudao", "")
	if len(byMount) != 1 || byMount[0].Name != "db" {
		t.Fatalf("挂载源在项目目录下就该认（硬证据），实际 %v", byMount)
	}
}

// TestMiddlewarePathUnderAvoidsPrefixTrap 钉住路径判据的边界：
// `D:\yudao-test` **不是** `D:\yudao` 下的东西（真机上这两个目录同时存在）。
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

// TestParseMiddlewarePSKeepsDirtyLinesOut：`docker ps` 的解析必须**整行丢掉**脏数据，
// 而不是把错位的字段当成"发现"（错位的后果是拿别人的容器名去 stop）。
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

// TestReadComposeHeaderReadsNameAndContainerNames：项目名/服务名/`container_name:` 都要读出来
// （`container_name` 是"这份 compose 文件就是这套容器的出处"的硬证据）。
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
	// 读不到 ⇒ `ok=false`（调用方走兜底，不许崩、也不许猜）。
	if _, ok := ReadComposeHeader(filepath.Join(root, "nope.yml")); ok {
		t.Error("读不到的文件必须回 ok=false")
	}
}

// TestWithComposeProjectIsAdditiveOnly 钉住 `-p` 注入的三条边界：
// 已有显式名字**一个字都不动**；没有就插在命令本体后面；空名字 ⇒ 原样。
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
	// 已有**别的**显式名字 ⇒ 一个字都不动（尊重现场那条命令）。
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
	// 空名字 ⇒ 原样（"没有项目名"不许编一个出来）。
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

// ── 判据 ⑥：启动命令的 cwd（B 的第二半）────────────────────────────────────────

// TestStartUsesSessionCommandCwd 钉住"重放不能跑在错的目录里"：
// 现场那条 `cmd /c pnpm dev` 记在 `D:\yudao`，真跑过的是
// `D:\yudao\yudao-ui\yudao-ui-admin-vue3`（`transcript.jsonl` 里出现 10 次）——
// 重放时必须用后者，否则就是 `ERR_PNPM_NO_IMPORTER_MANIFEST_FOUND`。
func TestStartUsesSessionCommandCwd(t *testing.T) {
	c := newMiddlewareCase(t, "", nil)
	uiDir := filepath.Join(c.root, "yudao-ui", "yudao-ui-admin-vue3")
	if err := os.MkdirAll(uiDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// 会话记录：同一条 argv 只在一个目录里跑过（唯一 ⇒ 敢用）。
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

	// **反面**：同一条 argv 在两个目录里都跑过 ⇒ 不猜（保持登记里的 start_cwd）。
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

// TestCommandCwdForIsConservative：目录不在、没记录、同值 ⇒ 都保持原样。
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

// TestMiddlewareStopNeverUsesDownInScanSource：发现层与计划层同样一个 `down` 字面量都不许有
// （`down` 删容器/网络、`-v` 还删卷 ⇒ 现场那套 mysql 里是用户导入过的数据）。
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

// TestSystemWiresMiddlewareDiscovery 是**接线守卫**（判据 ③ 的"真机上到底接没接"）：
// 生产装配 `System()` 必须把"发现"与"会话命令 cwd"两条缝接上 —— 少接一条，真机上就回到
// "一步都不多做"（判据全绿、用户照旧报同一个问题）。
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

// assertNoDown 断言这批 argv 里没有 `down` 子命令（数据安全的硬红线）。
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

// TestMiddlewareDiscoveryFeedsComposeProjectHint：发现那一步要拿到"项目名线索"
// （sidecar 里显式写的，或它引用的 compose 文件声明的）—— 空串不影响归属判定，但有更准。
func TestMiddlewareDiscoveryFeedsComposeProjectHint(t *testing.T) {
	// sidecar 里的 `-f` 是**相对路径** ⇒ cwd 要指到判据机上的真目录，那条 compose 文件才读得到
	// （真机上 cwd 就是 `D:\yudao`，文件也在）。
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
