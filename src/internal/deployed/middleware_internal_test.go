package deployed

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

type middlewareCase struct {
	item       *registry.Item
	root       string
	spawnCalls [][]string
	spawnCwds  []string
	runCalls   [][]string
	runCwds    []string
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
	c.env = &env
	return c
}

func (c *middlewareCase) withScan(rows []MiddlewareContainer, err error) *middlewareCase {
	c.scanRows, c.scanErr = rows, err
	c.env.Deps.MiddlewareScan = func(root, name, project string) ([]MiddlewareContainer, error) {
		c.scanRoot, c.scanName, c.scanHint = root, name, project
		return rows, err
	}
	return c
}

func looseYudao() []MiddlewareContainer {
	return []MiddlewareContainer{
		{Name: "yudao-mysql", Image: "mysql:8", Running: true,
			Mounts:  []string{"D:/yudao/sql/mysql/ruoyi-vue-pro.sql"},
			Volumes: []string{"7442cd24b7f99a062c026540bdaeb45378c3f6b38d168dad296004347380c56c"}},
		{Name: "yudao-redis", Image: "redis:6-alpine", Running: true,
			Volumes: []string{"f150fdba9361ea90199b53e7991cdd2e3b3035205b3ed4d51496ab50d65da465"}},
	}
}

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
	if spec.cwd != "D:/yudao" {
		t.Errorf("工作目录必须原样留着（`-f` 是相对路径），实际 %q", spec.cwd)
	}
	if len(spec.argv) != len(realYudaoArgv()) {
		t.Errorf("argv 必须原样保留（重放的就是真跑过的那条），实际 %v", spec.argv)
	}
}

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
	for _, token := range []string{"-f", "script/docker/docker-compose.yml", "--env-file", "script/docker/docker.env"} {
		if !strings.Contains(joined, token) {
			t.Errorf("停止命令丢了全局选项 %q：%q", token, joined)
		}
	}
	if c.runCwds[0] != c.root {
		t.Errorf("停止的 cwd 应当是项目根 %q，实际 %q", c.root, c.runCwds[0])
	}
}

func TestMiddlewareStopNeverUsesDown(t *testing.T) {
	raw, err := os.ReadFile("middleware.go")
	if err != nil {
		t.Fatalf("读 middleware.go 失败：%v", err)
	}
	text := string(raw)
	for index, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "//") || strings.HasPrefix(trimmed, "rem ") {
			continue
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

func TestMiddlewareWaitForReady(t *testing.T) {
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

	c2 := newMiddlewareCase(t, yudaoSidecar(), map[int]bool{})
	c2.item.Set("port", 3307)
	c2.item.Set("ports", []any{3307})
	got := c2.env.Start(c2.item)
	if !truthy(got["ok"]) {
		t.Errorf("等待超时不该把会话判红（端口可能被映射换掉），实际 %v：%s",
			got["ok"], strOf(got["message"]))
	}
}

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

func TestMiddlewareScriptGoesToProjectRoot(t *testing.T) {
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
	cdIndex := strings.Index(text, "cd /d ")
	upIndex := strings.Index(text, "docker compose")
	if cdIndex < 0 {
		t.Error("脚本里必须有 `cd /d`（compose 的 `-f` 是相对路径）")
	}
	if cdIndex >= 0 && upIndex >= 0 && cdIndex > upIndex {
		t.Error("`cd /d` 必须排在 compose 命令**之前**")
	}
	if !strings.Contains(text, "cd /d "+c.root) {
		t.Errorf("脚本必须 `cd /d` 到项目根 %q：%s", c.root, text)
	}
	if !strings.Contains(text, "exit /b") {
		t.Error("脚本必须把失败透出来（`|| exit /b 1`）—— 否则永远显示 ✓")
	}
	if !strings.Contains(text, "-p yudao-system") {
		t.Errorf("脚本里的 compose 命令必须带 `-p <显式项目名>`（用户报的「分组没了」就是它）：%s", text)
	}
	// 真实运行的 argv 也必须是同一份事实（`-p` 由 `WithComposeProject` 注入，未指定时补上）。
	if argv := WithComposeProject(specs[0].argv, specs[0].project); !strings.Contains(
		strings.Join(argv, " "), "-p yudao-system") {
		t.Errorf("运行时 argv 也必须带项目名：%v", argv)
	}
}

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
