package deployed

// v0.56.82：**中间件并进"停止/启动"的生命周期** —— 判据与反证。
//
// 现场复刻（`~/.deployfix/sessions/s778e941daf/`，用户原话「部署过程中使用了 docker 中的
// 中间件，但是停止和启动的时侯并不会带上这些中间件」）：
//
//	登记行   form=local, root=D:\yudao, session_id=s778e941daf
//	start_cmds 只有 4 条（pnpm install / start-server.cmd / pnpm install / pnpm dev）
//	中间件   docker compose -f script/docker/docker-compose.yml \
//	                  -f .deployfix/compose.override.yml \
//	                  --env-file script/docker/docker.env up -d mysql redis
//
// 这里的判据按"生产形状"造：sidecar 是 `internal/web` 收尾写的那份
// （`<root>/.deployfix/middleware.json`），脚本是同一处生成的 `start-middleware.cmd`。
//
// ⚠ 全部用 `go test -count=1` 直跑（`inner.sh` 吃缓存 ⇒ 改红之后会回上一次的 `ok (cached)`，
// 那是假绿）。

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"deployfix/src/internal/procs"
	"deployfix/src/internal/registry"
)

// realYudaoArgv 是现场那条中间件启动命令（`transcript.jsonl` 第 44/48 条，一个字节不改）。
func realYudaoArgv() []string {
	return []string{
		"docker", "compose",
		"-f", "script/docker/docker-compose.yml",
		"-f", ".deployfix/compose.override.yml",
		"--env-file", "script/docker/docker.env",
		"up", "-d", "mysql", "redis",
	}
}

// middlewareCase 造一条"有中间件面"的登记：真目录 + 真 sidecar + 真脚本。
type middlewareCase struct {
	item       *registry.Item
	root       string
	spawnCalls [][]string
	spawnCwds  []string
	runCalls   [][]string
	runCwds    []string
	// calls 是 spawn 与 run **按发生顺序**合起来的台账（v0.56.83：中间件走 run、后端走 spawn，
	// 顺序判据必须在同一本台账上看，否则"两个都跑了"冒充"顺序对"）。
	calls      []string
	spawnOK    bool
	runCode    int
	runOut     string
	ports      map[int]bool
	sleepCalls int
	scanRoot   string
	scanName   string
	scanHint   string
	scanRows   []MiddlewareContainer
	scanErr    error
	env        *Env
}

// newMiddlewareCase 造一条登记 + 一份中间件面（`specs` 为空则不写文件 ⇒ "没有中间件"那一路）。
func newMiddlewareCase(t *testing.T, specsJSON string, ports map[int]bool) *middlewareCase {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, middlewareDirName)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("建 .deployfix 失败：%v", err)
	}
	if specsJSON != "" {
		if err := os.WriteFile(MiddlewareJSONPath(root), []byte(specsJSON), 0o644); err != nil {
			t.Fatalf("写 middleware.json 失败：%v", err)
		}
	}
	item := registry.NewItem(registry.Deployed)
	item.Set("id", "dlocal00001")
	item.Set("name", "yudao")
	item.Set("form", "local")
	item.Set("root", root)
	item.Set("start_cwd", root)
	item.Set("start_cmds", []any{[]any{"cmd", "/c", "start-server.cmd"}})

	c := &middlewareCase{item: item, root: root, spawnOK: true, runCode: 0, runOut: "输出",
		ports: ports}
	env := Env{
		Deps: Deps{
			Home:     t.TempDir(),
			ProcDeps: procs.Deps{},
			PortOpen: func(port int) bool { return c.ports[port] },
			Norm:     func(path string) string { return filepath.Clean(path) },
		},
		AppDir:       t.TempDir(),
		SaveFn:       func([]*registry.Item) error { return nil },
		StopProj:     func(string) procs.StopResult { return procs.StopResult{OK: true} },
		HoldersFn:    func(string) []any { return nil },
		ProbeSeconds: func() *float64 { v := 0.0; return &v }(),
		Stamp:        func() float64 { return 1 },
		Suffix:       func() string { return "aaaaaa" },
		Monotonic:    func() float64 { return float64(c.sleepCalls) * 0.5 },
		Sleep:        func(float64) { c.sleepCalls++ },
		// 判据机（Linux）上不许真去探 compose：`ComposeCommand` 走这条缝。
		ComposeArgv: func(string) []string { return []string{"docker", "compose"} },
	}
	env.Spawn = func(argv []string, cwd string, _ *registry.Item) (bool, string, int) {
		c.spawnCalls = append(c.spawnCalls, append([]string{}, argv...))
		c.spawnCwds = append(c.spawnCwds, cwd)
		c.calls = append(c.calls, "spawn:"+strings.Join(argv, " "))
		if !c.spawnOK {
			return false, "起不来", 0
		}
		return true, "已启动", 4242
	}
	env.Run = func(argv []string, cwd string, _ time.Duration) (int, string) {
		c.runCalls = append(c.runCalls, append([]string{}, argv...))
		c.runCwds = append(c.runCwds, cwd)
		c.calls = append(c.calls, "run:"+strings.Join(argv, " "))
		return c.runCode, c.runOut
	}
	// v0.56.83：默认**不接**发现那条缝（不接 = 一步都不多做 = 老行为）。
	// 需要它的判据自己调 `withScan` 接上。
	c.env = &env
	return c
}

// withScan 接上"发现"那条缝（v0.56.83 的主路径）—— 只有需要它的判据才接。
func (c *middlewareCase) withScan(rows []MiddlewareContainer, err error) *middlewareCase {
	c.scanRows, c.scanErr = rows, err
	c.env.Deps.MiddlewareScan = func(root, name, project string) ([]MiddlewareContainer, error) {
		c.scanRoot, c.scanName, c.scanHint = root, name, project
		return rows, err
	}
	return c
}

// looseYudao 是**现场那条旧记录**在 Docker 里的样子：两条 `docker run` 起的容器，
// 一个 compose 标签都没有（`docker inspect .Config.Labels` = `map[]`，实测）。
func looseYudao() []MiddlewareContainer {
	return []MiddlewareContainer{
		{Name: "yudao-mysql", Image: "mysql:8", Running: true,
			Mounts:  []string{"D:/yudao/sql/mysql/ruoyi-vue-pro.sql"},
			Volumes: []string{"7442cd24b7f99a062c026540bdaeb45378c3f6b38d168dad296004347380c56c"}},
		{Name: "yudao-redis", Image: "redis:6-alpine", Running: true,
			Volumes: []string{"f150fdba9361ea90199b53e7991cdd2e3b3035205b3ed4d51496ab50d65da465"}},
	}
}

// yudaoComposeFile 在项目根下写一份"项目自带"的 compose 文件（现场那份的简化版）。
//
// 现场 `D:\yudao\script\docker\docker-compose.yml` 的形状是：
//
//	version: "3.4"
//	name: yudao-system          ← **历史分组名的来源**（不是目录名）
//	services:
//	  mysql: {container_name: yudao-mysql, …}
//	  redis: {container_name: yudao-redis, …}
//	  server: {container_name: yudao-server, …}
func yudaoComposeFile(t *testing.T, root string) string {
	t.Helper()
	dir := filepath.Join(root, "script", "docker")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "docker-compose.yml")
	body := "version: \"3.4\"\n" +
		"\n" +
		"name: yudao-system\n" +
		"\n" +
		"services:\n" +
		"  mysql:\n" +
		"    container_name: yudao-mysql\n" +
		"    image: mysql:8\n" +
		"  redis:\n" +
		"    container_name: yudao-redis\n" +
		"    image: redis:6-alpine\n" +
		"  server:\n" +
		"    container_name: yudao-server\n" +
		"    build:\n" +
		"      context: ./yudao-server/\n"
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// yudaoSidecar 是 `internal/web` 收尾会写下的那份 sidecar 内容（现场那条命令）。
func yudaoSidecar() string { return yudaoSidecarWithCwd("D:/yudao") }

// yudaoSidecarWithCwd 同上，但可指定 cwd（空串 = 模拟"cwd 没记到"⇒ 生成脚本时回落项目根）。
func yudaoSidecarWithCwd(cwd string) string {
	return `[
  {
    "argv": ["docker", "compose", "-f", "script/docker/docker-compose.yml", "-f", ".deployfix/compose.override.yml", "--env-file", "script/docker/docker.env", "up", "-d", "mysql", "redis"],
    "cwd": "` + cwd + `",
    "services": ["mysql", "redis"],
    "tool": "docker compose"
  }
]`
}

// TestMiddlewareParsedFromRealSidecar 是"读得回来"那一条：现场那条 argv 必须被认出来，
// 且服务名/工具名/工作目录都拆对（选项的值**不许**被当成服务名）。
func TestMiddlewareParsedFromRealSidecar(t *testing.T) {
	c := newMiddlewareCase(t, yudaoSidecar(), nil)
	specs := middlewaresOf(c.item)
	if len(specs) != 1 {
		t.Fatalf("期望 1 条中间件面，实际 %d 条", len(specs))
	}
	spec := specs[0]
	if got := strings.Join(spec.services, ","); got != "mysql,redis" {
		t.Errorf("服务名拆错了：%q（`-f` / `--env-file` 的值不许被当成服务名）", got)
	}
	if spec.tool != "docker compose" {
		t.Errorf("工具名 = %q", spec.tool)
	}
	// cwd 必须原样留着：compose 的 `-f` 是**相对路径**，cwd 不对就找不到文件。
	if spec.cwd != "D:/yudao" {
		t.Errorf("工作目录必须原样留着（`-f` 是相对路径），实际 %q", spec.cwd)
	}
	if len(spec.argv) != len(realYudaoArgv()) {
		t.Errorf("argv 必须原样保留（重放的就是真跑过的那条），实际 %v", spec.argv)
	}
}

// TestMiddlewareStartReplaysMiddlewareBeforeBackend 是**判据 ①②** 的主判据：
// 「启动」必须**先**起中间件、**后**起后端，且都在同一本**按顺序**记的台账里。
//
// v0.56.83 改了执行器（中间件走 `run`：短命命令只能看退出码，见 `middleware.go` 那段），
// 于是顺序判据从"两次 spawn 的先后"升级成"**同一本台账**上的先后"—— 这比原来更强：
// 原来中间件也走 spawn，两者碰巧同册；现在跨执行器，只有按发生顺序记的台账才证得了顺序。
func TestMiddlewareStartReplaysMiddlewareBeforeBackend(t *testing.T) {
	c := newMiddlewareCase(t, yudaoSidecar(), map[int]bool{3307: true})
	got := c.env.Start(c.item)

	if len(c.calls) < 2 {
		t.Fatalf("期望「先起中间件、后起后端」两步，实际 %d 步：%v", len(c.calls), c.calls)
	}
	first := c.calls[0]
	if !strings.HasPrefix(first, "run:") || !strings.Contains(first, "up -d mysql redis") {
		t.Errorf("**第一步**必须是「起中间件」（否则后端先起就连不上数据库），实际 %q", first)
	}
	if !strings.Contains(first, "-p ") {
		t.Errorf("起中间件那条必须带**显式项目名**（分组只由它决定），实际 %q", first)
	}
	second := c.calls[1]
	if !strings.HasPrefix(second, "spawn:") || !strings.Contains(second, "start-server.cmd") {
		t.Errorf("第二步应当是登记的后端启动命令，实际 %q", second)
	}
	if c.runCwds[0] != c.root {
		t.Errorf("中间件那一步的 cwd 必须是项目根 %q，实际 %q", c.root, c.runCwds[0])
	}
	if !truthy(got["ok"]) {
		t.Errorf("中间件 + 后端都成功时 ok 必须为真，实际 %v（%s）", got["ok"], strOf(got["message"]))
	}
	if _, present := got["middleware"]; !present {
		t.Error("返回里必须带上中间件那一段（用户要看得见它被带上了）")
	}
}

// flatten 把几组 argv 摊平成一个切片（只给"顺序判据"用）。
func flatten(groups [][]string) []string {
	out := []string{}
	for _, group := range groups {
		out = append(out, group...)
	}
	return out
}

// TestMiddlewareAbsentChangesNothing 是**"零行为变化"**那一条（判据 ① 的反面）：
// 没有中间件面的登记（compose 形态 / 没用中间件的项目 / 老登记）⇒ `Start` 与 `Stop`
// **一步都不多做** —— 这正是既有 `deployed` 金标用例走的那条路。
func TestMiddlewareAbsentChangesNothing(t *testing.T) {
	c := newMiddlewareCase(t, "", nil)
	started := c.env.Start(c.item)
	stopped := c.env.Stop(c.item)

	if len(c.spawnCalls) != 1 {
		t.Errorf("没有中间件面时只该起后端那一步，实际 %d 步：%v", len(c.spawnCalls), c.spawnCalls)
	}
	if strings.Contains(strings.Join(c.spawnCalls[0], " "), middlewareScriptName) {
		t.Error("没有中间件面时**不许**跑中间件脚本")
	}
	if len(c.runCalls) != 0 {
		t.Errorf("没有中间件面时停止**不许**跑任何 compose 命令，实际 %v", c.runCalls)
	}
	if _, present := started["middleware"]; present {
		t.Error("没有中间件面时返回里不许多出 `middleware` 那一格（既有金标逐字节比对）")
	}
	if _, present := stopped["middleware"]; present {
		t.Error("没有中间件面时停止的返回里也不许多出东西")
	}
}

// TestMiddlewareStopUsesStopAndKeepsMyData 是**判据 ②** 的主判据（用户明确拍板那条）：
// 「停止」必须用 `compose stop`，**绝不许用 `down`**。
//
// 为什么这条是硬判据（不是风格问题）：`down` 会删容器/网络（加 `-v` 还删卷）——
// 现场那套 mysql 里是**用户已经导入过的数据**，一次误用 `down -v` 就是不可逆的数据丢失。
func TestMiddlewareStopUsesStopAndKeepsMyData(t *testing.T) {
	c := newMiddlewareCase(t, yudaoSidecar(), nil)
	c.env.Stop(c.item)

	if len(c.runCalls) != 1 {
		t.Fatalf("有中间件面时停止必须收一次中间件，实际 %d 次：%v", len(c.runCalls), c.runCalls)
	}
	argv := c.runCalls[0]
	joined := strings.Join(argv, " ")
	for _, token := range argv {
		if token == "down" {
			t.Fatalf("**绝不许用 `down`**（删容器/网络 ⇒ 用户导入过的数据有丢失风险）：%q", joined)
		}
	}
	if argv[len(argv)-3] != middlewareStopSubcommand {
		t.Errorf("停止子命令必须是 %q，实际 %q", middlewareStopSubcommand, joined)
	}
	// 服务名要带上：不带的话 `stop` 会把整个 compose 工程（含项目自己的服务）一起停掉。
	if !strings.Contains(joined, "mysql") || !strings.Contains(joined, "redis") {
		t.Errorf("停止必须点名中间件服务（mysql/redis），实际 %q", joined)
	}
	// `-f` / `--env-file` 这些**全局选项**必须还在（少了就找不到 compose 工程）。
	for _, token := range []string{"-f", "script/docker/docker-compose.yml", "--env-file", "script/docker/docker.env"} {
		if !strings.Contains(joined, token) {
			t.Errorf("停止命令丢了全局选项 %q：%q", token, joined)
		}
	}
	// cwd 用"这台机器上真的在"的那个目录（sidecar 里的 `D:/yudao` 在判据机（Linux）上不存在
	// ⇒ 回落项目根；脚本内部那句 `cd /d <sidecar 的 cwd>` 才是 compose 相对路径的基准）。
	if c.runCwds[0] != c.root {
		t.Errorf("停止的 cwd 应当是项目根 %q，实际 %q", c.root, c.runCwds[0])
	}
}

// TestMiddlewareStopNeverUsesDown 是**源码级**判据：`middleware.go` 的停止路径里
// 一个 `down` 字面量都不许出现 —— 防止哪天有人"顺手"把子命令改回去。
//
// 为什么这条要放在源码级：上面那条测的是**行为**，它挡不住"改常量"以外的写法
// （例如有人另开一条 `if` 分支拼 `down`）。源码级那条把整个文件钉住。
func TestMiddlewareStopNeverUsesDown(t *testing.T) {
	raw, err := os.ReadFile("middleware.go")
	if err != nil {
		t.Fatalf("读 middleware.go 失败：%v", err)
	}
	text := string(raw)
	// 允许出现的地方：只在**注释**里（说明"为什么不能用 down"）。代码里一个都不许有。
	for index, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "//") || strings.HasPrefix(trimmed, "rem ") {
			continue // 注释里点名 `down` 是**故意的**（解释为什么不许用）
		}
		if strings.Contains(trimmed, `"down"`) {
			t.Errorf("第 %d 行的代码里出现了 `down` 字面量（停止中间件只许用 stop）：%s",
				index+1, trimmed)
		}
	}
	if middlewareStopSubcommand != "stop" {
		t.Fatalf("停止子命令常量被改成了 %q（只许是 stop）", middlewareStopSubcommand)
	}
}

// TestMiddlewareWaitForReady 是"起完中间件等它就绪"那一条：容器 accept 连接要几秒，
// 不等就轮到后端连不上。**没等到也不算失败**（端口可能被映射换掉 ⇒ 判据拿不准）。
func TestMiddlewareWaitForReady(t *testing.T) {
	// 端口先是关的，第 3 次探测才开 ⇒ 必须等到它开（而且中途真的 sleep 过）。
	c := newMiddlewareCase(t, yudaoSidecar(), map[int]bool{})
	opened := false
	c.env.Deps.PortOpen = func(port int) bool {
		if c.sleepCalls >= 2 {
			opened = true
		}
		return opened
	}
	c.item.Set("port", 3307)
	c.item.Set("ports", []any{3307})
	c.env.Start(c.item)
	if !opened {
		t.Fatal("必须等到中间件端口有人应（否则后端先起就连不上）")
	}

	// 一直没人应 ⇒ **不许**判失败（拿不准的判据只当加速）。
	c2 := newMiddlewareCase(t, yudaoSidecar(), map[int]bool{})
	c2.item.Set("port", 3307)
	c2.item.Set("ports", []any{3307})
	got := c2.env.Start(c2.item)
	if !truthy(got["ok"]) {
		t.Errorf("等待超时不该把会话判红（端口可能被映射换掉），实际 %v：%s",
			got["ok"], strOf(got["message"]))
	}
}

// TestMiddlewareStartFailureIsVisible 是"起不来要说出来"那一条：中间件起失败时
// `ok` 必须为假、且返回里点名它 —— 否则就是"启动面看不出这件事"（用户报的那个洞）。
func TestMiddlewareStartFailureIsVisible(t *testing.T) {
	c := newMiddlewareCase(t, yudaoSidecar(), nil)
	c.runCode = 1
	c.runOut = "Cannot connect to the Docker daemon at npipe:////./pipe/docker_engine"
	got := c.env.Start(c.item)
	if truthy(got["ok"]) {
		t.Errorf("中间件没起成功时 ok 必须为假，实际 %v", got["ok"])
	}
	message := strOf(got["message"])
	if !strings.Contains(message, "中间件") || !strings.Contains(message, "退出码 1") {
		t.Errorf("失败时要点名中间件那一步及**原始原因**，实际：%s", message)
	}
	if !strings.Contains(message, "Docker daemon") {
		t.Errorf("失败原因要带原话（否则用户看不出是 Docker 没起还是命令写错），实际：%s", message)
	}
}

// TestMiddlewareStartOrderIsBeforeBackend 是**接线/顺序守卫**（判据 ④）：
// `Start` 里 `startMiddleware` 的调用点必须排在 `localStart` **之前**。
//
// 为什么源码级：行为判据只能证明"两个都跑了"，而这条契约是**顺序**——
// 顺序错了（后端先起）行为判据**看不出来**（后端照样会 spawn，只是它连不上数据库）。
func TestMiddlewareStartOrderIsBeforeBackend(t *testing.T) {
	raw, err := os.ReadFile("lifecycle.go")
	if err != nil {
		t.Fatalf("读 lifecycle.go 失败：%v", err)
	}
	text := string(raw)
	start := strings.Index(text, "func (e Env) Start(item *registry.Item) map[string]any {")
	if start < 0 {
		t.Fatal("找不到 `Start` 函数")
	}
	body := text[start:]
	if end := strings.Index(body, "\n}\n"); end >= 0 {
		body = body[:end]
	}
	mw := strings.Index(body, "e.startMiddleware(item)")
	backend := strings.Index(body, "e.localStart(item)")
	if mw < 0 {
		t.Fatal("`Start` 里必须调 `startMiddleware`（否则「启动」永远不带中间件）")
	}
	if backend < 0 {
		t.Fatal("`Start` 里必须调 `localStart`")
	}
	if mw > backend {
		t.Error("`startMiddleware` 必须排在 `localStart` **之前**（中间件是后端的前提）")
	}
	// 停止那一侧：本地形态必须调 `stopMiddleware`。
	stopStart := strings.Index(text, "func (e Env) Stop(item *registry.Item) map[string]any {")
	if stopStart < 0 {
		t.Fatal("找不到 `Stop` 函数")
	}
	stopBody := text[stopStart:]
	if end := strings.Index(stopBody, "\n}\n"); end >= 0 {
		stopBody = stopBody[:end]
	}
	if !strings.Contains(stopBody, "e.stopMiddleware(item)") {
		t.Error("`Stop` 的本地形态必须调 `stopMiddleware`（否则「停止」永远不带中间件）")
	}
}

// TestMiddlewareScriptGoesToProjectRoot 是**判据 ①** 的脚本那半边（在 web 侧生成，
// 这里用生产那份生成逻辑的真实形状对账）：脚本里**必须**含 `cd /d <项目根>`。
//
// 为什么这条是判据：现场那条命令的 `-f script/docker/docker-compose.yml` 与
// `--env-file script/docker/docker.env` 都是**相对路径**（相对 `D:\yudao`）——
// 脚本里少一句 `cd`，换个 cwd 就找不到 compose 文件，中间件永远起不来。
//
// 这里直接喂"web 侧会写出来的那种内容"做形状对账：**先 cd、再跑命令、退出码要透出来**。
func TestMiddlewareScriptGoesToProjectRoot(t *testing.T) {
	// `middlewareStartScript` 在 v0.56.83 降级成"补写记录"的那一步
	// （`ensureMiddlewareScript`）；这里直接喂"web 侧会写出来的那种内容"做形状对账。
	c := newMiddlewareCase(t, yudaoSidecarWithCwd(""), nil)
	specs := middlewaresOf(c.item)
	if len(specs) != 1 {
		t.Fatalf("期望 1 条中间件面，实际 %d 条", len(specs))
	}
	specs[0].project = "yudao-system"
	c.env.ensureMiddlewareScript(c.item, specs)

	raw, err := os.ReadFile(MiddlewareScriptPath(c.root))
	if err != nil {
		t.Fatalf("脚本必须真的落盘在项目内：%v", err)
	}
	text := string(raw)
	// 判据要的是"脚本里那句 cd"的位置 ⇒ 找 compose 命令本体（`docker compose`），
	// 不能找裸的 `compose`（`cd /d` 后面那个项目根目录名里可能带着 "compose" 字样）。
	cdIndex := strings.Index(text, "cd /d ")
	upIndex := strings.Index(text, "docker compose")
	if cdIndex < 0 {
		t.Error("脚本里必须有 `cd /d`（compose 的 `-f` 是相对路径）")
	}
	if cdIndex >= 0 && upIndex >= 0 && cdIndex > upIndex {
		t.Error("`cd /d` 必须排在 compose 命令**之前**")
	}
	// **必须 cd 到项目根**（现场 `-f script/docker/...` 相对的就是它；sidecar 里那个
	// `D:/yudao` 在判据机上不存在 ⇒ 回落项目根）。
	if !strings.Contains(text, "cd /d "+c.root) {
		t.Errorf("脚本必须 `cd /d` 到项目根 %q：%s", c.root, text)
	}
	if !strings.Contains(text, "exit /b") {
		t.Error("脚本必须把失败透出来（`|| exit /b 1`）—— 否则永远显示 ✓")
	}
	// v0.56.83：**显式项目名**必须在脚本里（分组只由它决定，不由当前目录名）。
	if !strings.Contains(text, "-p yudao-system") {
		t.Errorf("脚本里的 compose 命令必须带 `-p <显式项目名>`（用户报的「分组没了」就是它）：%s", text)
	}
	// 真实运行的 argv 也必须是同一份事实（`-p` 由 `WithComposeProject` 注入，未指定时补上）。
	if argv := WithComposeProject(specs[0].argv, specs[0].project); !strings.Contains(
		strings.Join(argv, " "), "-p yudao-system") {
		t.Errorf("运行时 argv 也必须带项目名：%v", argv)
	}
}

// TestMiddlewareScriptRecordsDockerRunContainers 是 v0.56.83 的新落点：
// `docker run` 起的中间件**没有 compose 命令行可重放**，记录里要落成 `docker start <名…>`
// （重放 `docker run --name` 会撞名字；`docker start` 恰好是"把原样那个容器拉回来"）。
func TestMiddlewareScriptRecordsDockerRunContainers(t *testing.T) {
	c := newMiddlewareCase(t, `[
  {"argv": [], "cwd": "D:/yudao", "services": ["mysql", "redis"], "containers": ["yudao-redis", "yudao-mysql"], "tool": "docker run"}
]`, nil)
	specs := middlewaresOf(c.item)
	if len(specs) != 1 {
		t.Fatalf("只有容器名的中间件面也必须被认出来，实际 %d 条", len(specs))
	}
	specs[0].project = "yudao-system"
	c.env.ensureMiddlewareScript(c.item, specs)
	raw, err := os.ReadFile(MiddlewareScriptPath(c.root))
	if err != nil {
		t.Fatal(err)
	}
	if got := string(raw); !strings.Contains(got, "docker start yudao-mysql yudao-redis") {
		t.Errorf("脚本里应当落 `docker start <容器名…>`（且按名字排序，两次生成逐字节相同）：%s", got)
	}
}
