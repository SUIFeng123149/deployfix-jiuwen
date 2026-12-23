package web

// v0.56.82：**把中间件并进"停止/启动"的生命周期**（用户原话见 `handoff/CURRENT.md`）：
// 「部署过程中使用了 docker 中的中间件，但是停止和启动的时侯并不会带上这些中间件」。
//
// # 成因（一手现场）
//
// 芋道那次部署（`form=local`）里，中间件是 agent 用一条 `docker compose ... up -d mysql redis`
// 起起来的（`transcript.jsonl` 第 44/48 条），它**不是登记进程**（`procs.json` 只登记经
// `exec_command` 起的后台进程，而容器归 Docker 守护进程）⇒：
//
//   - 「停止」（`deployed.Stop` → `procs.StopProject`，`lifecycle.go:349`）按 root 停登记进程，
//     容器**一个都停不到**；
//   - 「启动」（`deployed.Start` → `localStart`，`lifecycle.go:160`）只重放
//     `registry.StartCommands(item)`，那 4 条里**没有一条管中间件**。
//
// 结果：容器一旦不在跑，后端就连不上 3307/redis 起不来，而**启动面看不出这件事**。
//
// # 这一层做什么
//
// 与 `accesspoints.go` 完全同一条接缝与纪律：在工具注册中心的 `Execute` **外面**再包一层
// **只读观察**（同一份 `portObserverRegistry`，见 `live.go`），把"真跑成功的中间件启动命令"
// 记进本会话的采集器；会话收尾时落成 sidecar（`<sessionDir>/middleware.json`），并在**项目内**
// 生成启动脚本 `<root>/.deployfix/start-middleware.cmd`。
//
// 「启动/停止带上中间件」那一半在 `internal/deployed`（`middleware.go`）—— 它读的正是这份
// sidecar。为什么不写进 `deployed.json`：那张表是 `registry.DeployedFields` 的**冻结 22 字段**
// （`registry.go:48`），加字段就是碰冻结面。
//
// ⚠ 三条硬边界照旧（碰了就红）：
//  1. `Execute` 的**返回值原样透传**（`ToolResult` 不改、不新增 `Emit`）；
//  2. **只读观察**：不改任何工具行为，`internal/tools` 的 `calls` 台账不受影响；
//  3. 不碰 `intake.AccessPoints()` / `facts_of` / `DeployedFields`。

import (
	"path/filepath"
	"strings"
	"sync"

	"deployfix/src/internal/deployed"
	"deployfix/src/internal/hostpath"
	"deployfix/src/internal/intake"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/tools"
)

// MiddlewareFile 会话目录里的中间件 sidecar（`<sessionDir>/middleware.json`）。
//
// **这是新文件**，与 `access_points.json` / `attachments.json` 同一份写盘风格
// （`pyjson.Indent` + 2 空格 + `0o644`），不在任何金标里。
const MiddlewareFile = "middleware.json"

// MiddlewareScriptName 项目内生成的中间件启动脚本名（`<root>/.deployfix/start-middleware.cmd`）。
//
// 为什么落在**项目内**：`<root>/.deployfix/*.cmd` 是项目自己的文件（agent 写
// `start-server.cmd` 用的就是它），**不在冻结面**上 —— 于是"启动面带上中间件"不需要往
// `DeployedFields` 那 22 个字段里加任何一格。
const MiddlewareScriptName = "start-middleware.cmd"

// middlewareDirName 项目内的部署辅助目录（与 agent 写 `start-server.cmd` 的约定一致）。
const middlewareDirName = ".deployfix"

// middlewareServices 是"这个服务标签算基础设施"的粗判据（**与 `internal/intake` 那张表同源**：
// `IsInfraServiceName` 转发过去，两侧对账由 `tests/test_ui_views.py` 那条钉住）。
//
// 为什么需要它：不能"只要带服务名就算中间件"——`docker compose up -d web` 起的是**应用本身**，
// 把它当中间件就会在启动面上重复起一遍。只有**纯基础设施**的那些才进中间件面。
func isInfraOnlyServices(services []string) bool {
	if len(services) == 0 {
		return false
	}
	for _, name := range services {
		if !IsInfraServiceName(name) {
			return false
		}
	}
	return true
}

// middlewareSpec 是一条"本次部署真的用到的中间件启动命令"。
//
// 字段与落盘 JSON 一一对应（键序由 `pyjson` 保序）：
//   - `argv` / `cwd`：**原样重放**要用的东西（不是我们拼的，是真跑过的那条）；
//   - `services`：`up -d` 后面的服务名（停止时按它们收，别的服务不动）；
//   - `tool`：`docker` / `podman` / `docker-compose`（停止命令照它拼）。
type middlewareSpec struct {
	argv     []string
	cwd      string
	services []string
	tool     string
	// containers 是 v0.56.83 补上的"`docker run` 起的容器名"。
	//
	// 为什么必须有：现场那条记录（`yudao`）的中间件**不是 compose 起的**，是两条
	// `docker run -d --name …`（`transcript.jsonl` 第 7/9、8/10 条）。v0.56.82 的判据
	// （`splitComposeCommand` 认必须是 compose 调用）对它们一条都不收 ⇒ 停止/启动都不带中间件。
	// 这种 recipe **不能重放**（`docker run --name` 会撞名字），只能记下容器名、
	// 用 `docker start` / `docker stop` 直接管。
	containers []string
}

// middlewareCollector 是**会话级**的中间件采集器（`LiveSession` 上那一格，与 `portCollector` 并列）。
//
// 同一时刻只有一条会话用它；跨会话不会串 —— 采集器是**每会话一份**。
type middlewareCollector struct {
	mu    sync.Mutex
	specs []middlewareSpec
	// root 是本次部署的项目根（`seedMiddlewareRoot` 在 `PrepareProject` 之后种进来）——
	// 收尾时靠它把启动脚本写进项目内（`<root>/.deployfix/start-middleware.cmd`）。
	root string
}

// seenSpec 这条命令是不是已经收过了（调用方持锁）。
func (c *middlewareCollector) seenSpec(argv []string, cwd string) bool {
	for _, spec := range c.specs {
		if spec.cwd != cwd || len(spec.argv) != len(argv) {
			continue
		}
		same := true
		for index := range argv {
			if spec.argv[index] != argv[index] {
				same = false
				break
			}
		}
		if same {
			return true
		}
	}
	return false
}

// appendContainers 把一条 `docker run` 中间件并进采集器（**按容器名去重**）。
//
// 为什么单独一条路：这种 recipe 没有 argv 可重放（`docker run --name` 会撞名字），
// 全部信息就是容器名 —— 所以同一条命令跑两次不该产生两条记录，不同的 `docker run`
// 也不该互相顶掉（现场是两条独立命令：redis 一条、mysql 一条）。
func (c *middlewareCollector) appendContainers(spec middlewareSpec) {
	for index := range c.specs {
		if len(c.specs[index].argv) > 0 || c.specs[index].tool != spec.tool {
			continue
		}
		for _, name := range spec.containers {
			if !middlewareHasString(c.specs[index].containers, name) {
				c.specs[index].containers = append(c.specs[index].containers, name)
			}
		}
		for _, service := range spec.services {
			if !middlewareHasString(c.specs[index].services, service) {
				c.specs[index].services = append(c.specs[index].services, service)
			}
		}
		return
	}
	c.specs = append(c.specs, spec)
}

// middlewareHasString 一个字符串在不在列表里（`internal/web` 里没有现成的同义工具）。
func middlewareHasString(items []string, want string) bool {
	for _, item := range items {
		if item == want {
			return true
		}
	}
	return false
}

// observe 从一次**成功**的工具调用里取中间件启动命令（失败调用**一条都不收**）。
//
// 只认 `exec_command`：真机上中间件就是它起的（`transcript.jsonl` 第 44/48 条）。其它工具 /
// 参数缺 / 结果 `OK=false` / 不是"起中间件"那条命令 ⇒ 什么都不做。
func (c *middlewareCollector) observe(name string, args *pyjson.Object, result tools.ToolResult) {
	if c == nil || !result.OK || args == nil || name != "exec_command" {
		return
	}
	argv := argvOfArgs(args)
	if len(argv) == 0 {
		return
	}
	spec, ok := parseMiddlewareStart(argv)
	if !ok {
		return
	}
	spec.cwd = pyStrOr(objectField(args, "cwd"))
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(spec.containers) > 0 && len(spec.argv) == 0 {
		c.appendContainers(spec)
		return
	}
	if c.seenSpec(spec.argv, spec.cwd) {
		return
	}
	c.specs = append(c.specs, spec)
}

// argvOfArgs 取 `exec_command` 的 argv（参考实现是 `argv or command`，见 `exec.go:37-41`）。
//
// 只读不加壳：`argv` 优先，回落 `command`（命令串形态）。两者都没有 ⇒ nil。
func argvOfArgs(args *pyjson.Object) []string {
	if raw, ok := args.Get("argv"); ok {
		if items, isList := raw.([]any); isList {
			out := make([]string, 0, len(items))
			for _, item := range items {
				out = append(out, pyStrOr(item))
			}
			return out
		}
	}
	if raw, ok := args.Get("command"); ok {
		if text := pyStrOr(raw); text != "" {
			// 命令串形态**不在这里分词**：中间件启动命令真机上就是 argv 数组形态
			// （带 `-f` / `--env-file` 的路径含空格/反斜杠，自己分词只会分错）。
			// 分不出来 ⇒ 不收 —— 宁可少给一条，也不给一条重放会跑偏的。
			return nil
		}
	}
	return nil
}

// middlewareFlagsTakingValue 是"后面跟一个值"的 compose 选项（解析服务名时要跳过它们的值）。
//
// 不跳过的后果：`-f script/docker/docker-compose.yml` 里的 `script/docker/docker-compose.yml`
// 会被当成服务名 ⇒ 「是不是基础设施」那条判据直接判错。
var middlewareFlagsTakingValue = map[string]bool{
	"-f": true, "--file": true, "--env-file": true, "--project-name": true, "-p": true,
	"--profile": true, "--project-directory": true, "--ansi": true, "--parallel": true,
}

// parseMiddlewareStart 判一条 argv 是不是"起中间件的 compose 命令"，是则拆出它。
//
// 判据（三条都要满足）：
//  1. 是 compose 调用（`docker compose` / `podman compose` / `docker-compose`）—— 与
//     `actions.go:256-266` 那套 compose 命令表同源；
//  2. 子命令是 `up`（起服务；`logs`/`exec`/`ps` 这些都不算）；
//  3. **显式点名了服务**且那些服务**全是基础设施**（`mysql` / `redis` / `postgres` …）。
//
// 为什么第 3 条要"显式点名 + 全是基础设施"：`docker compose up -d`（不带服务名）起的是
// **整个项目**（含应用本身）⇒ 那是应用启动面的事，不是中间件；`up -d web` 同理。
func parseMiddlewareStart(argv []string) (middlewareSpec, bool) {
	if spec, ok := parseMiddlewareComposeUp(argv); ok {
		return spec, true
	}
	// v0.56.83：**`docker run` 起的中间件**（现场那两条就是这么起的）。
	return parseMiddlewareDockerRun(argv)
}

// ⚠ v0.56.105 评估过、**决定不做**：把 `docker exec <容器> …` 当成中间件线索收下来
// （它确实直接给出容器名，比解析 compose 命令稳 —— 现场 `transcript.jsonl` 里就有
// `docker exec labsystem-mysql …` / `labsystem-redis redis-cli dbsize`）。不做的两条理由：
//
//  1. `TestMiddlewareCriterionRejectsNonMiddleware/exec_进容器` 是一条**有意的判据**：
//     `exec` 不是"起服务"，收它会污染「这个部署用了哪些中间件」的语义；
//  2. 现场那个项目（`D:\LabSystem`）登记是 `form=compose`，容器面本来就跑
//     `docker compose up -d` —— 再把 exec 收进来只会多出一条重复记录，
//     「先起中间件（2 条命令）」的文案会对不上真实情况。
//
// 真需要时（某项目是本地表单 + 中间件只由 `compose up -d`（不点名）起）**改判据之前
// 先改那条测试**，并且要在 `planMiddleware` 里把"容器名"和"要重放的 argv"分开处理。

// parseMiddlewareComposeUp 判一条 argv 是不是"起中间件的 compose 命令"，是则拆出它。
//
// 判据（三条都要满足）：
//  1. 是 compose 调用（`docker compose` / `podman compose` / `docker-compose`）—— 与
//     `actions.go:256-266` 那套 compose 命令表同源；
//  2. 子命令是 `up`（起服务；`logs`/`exec`/`ps` 这些都不算）；
//  3. **显式点名了服务**且那些服务**全是基础设施**（`mysql` / `redis` / `postgres` …）。
//
// 为什么第 3 条要"显式点名 + 全是基础设施"：`docker compose up -d`（不带服务名）起的是
// **整个项目**（含应用本身）⇒ 那是应用启动面的事，不是中间件；`up -d web` 同理。
func parseMiddlewareComposeUp(argv []string) (middlewareSpec, bool) {
	base, rest, ok := splitComposeCommand(argv)
	if !ok {
		return middlewareSpec{}, false
	}
	_, services, upDetached := composeUpArgs(rest)
	if !upDetached || len(services) == 0 || !isInfraOnlyServices(services) {
		return middlewareSpec{}, false
	}
	// argv 原样保留（真跑过的那条，含 `-f` / `--env-file`）—— 重放时一个字节都不改。
	return middlewareSpec{
		argv:     append([]string{}, argv...),
		services: services,
		tool:     base,
	}, true
}

// parseMiddlewareDockerRun 判一条 argv 是不是"用 `docker run` 起中间件"，是则记下**容器名**。
//
// 判据（三条都要满足）：
//  1. 命令是 `docker run`（`podman run` / `nerdctl run` 同形）；
//  2. 有 `--name <名>`（没有名字就没法用 `docker start` 管它 ⇒ 宁可少给一条）；
//  3. 镜像（第一个非选项词，跳过 `--name` 这类选项的值）**像基础设施**
//     （`mysql:8` / `redis:6-alpine`）—— `docker run` 跑应用本身的情形不许进中间件面。
//
// 不判 `-d`：现场那两条都是 `-d`，但"没有 -d"只是前台跑，容器照样是可 `docker start` 的对象。
func parseMiddlewareDockerRun(argv []string) (middlewareSpec, bool) {
	if len(argv) < 3 {
		return middlewareSpec{}, false
	}
	head := strings.ToLower(filepath.Base(argv[0]))
	switch head {
	case "docker", "podman", "nerdctl":
	default:
		return middlewareSpec{}, false
	}
	if !strings.EqualFold(argv[1], "run") {
		return middlewareSpec{}, false
	}
	name := ""
	image := ""
	index := 2
	for index < len(argv) {
		token := argv[index]
		if token == "--name" {
			if index+1 < len(argv) {
				name = argv[index+1]
				index += 2
				continue
			}
			return middlewareSpec{}, false
		}
		if strings.HasPrefix(token, "--name=") {
			name = strings.TrimPrefix(token, "--name=")
			index++
			continue
		}
		if strings.HasPrefix(token, "-") {
			// 带值的选项（`-p 13306:3306` / `-e K=V` / `-v host:container`）要把值一起跳过，
			// 否则 `13306:3306` 会被当成镜像名。
			if !strings.Contains(token, "=") && dockerRunFlagTakesValue[token] {
				index += 2
				continue
			}
			index++
			continue
		}
		image = token
		break
	}
	if name == "" || image == "" || !intake.IsInfraService(image) {
		return middlewareSpec{}, false
	}
	return middlewareSpec{
		containers: []string{name},
		services:   []string{inferServiceFromImage(image)},
		tool:       head + " run",
	}, true
}

// dockerRunFlagTakesValue 是 `docker run` 里"后面跟一个值"的短选项（长选项一律带 `=`）。
var dockerRunFlagTakesValue = map[string]bool{
	"-p": true, "-e": true, "-v": true, "-w": true, "-u": true, "-m": true, "-l": true,
}

// inferServiceFromImage 从镜像名推一个"服务名"（`mysql:8` → `mysql`；`redis:6-alpine` → `redis`）。
//
// ⚠ 它**只用来给"要哪几个服务"这件事一个名字**（停止命令里点名服务时更可读），
// 归属判据不认它 —— 那边认的是容器名与 compose 文件里的 `container_name:`。
func inferServiceFromImage(image string) string {
	text := strings.TrimSpace(image)
	if slash := strings.LastIndex(text, "/"); slash >= 0 {
		text = text[slash+1:]
	}
	if colon := strings.Index(text, ":"); colon >= 0 {
		text = text[:colon]
	}
	return text
}

// splitComposeCommand 剥掉 argv 前缀，返回 `(compose 命令本体, 其余参数)`。
//
// `docker compose …` / `podman compose …` 返回 `("docker compose", 其余)`；
// `docker-compose …` 返回 `("docker-compose", 其余)`。
func splitComposeCommand(argv []string) (string, []string, bool) {
	if len(argv) == 0 {
		return "", nil, false
	}
	head := strings.ToLower(filepath.Base(argv[0]))
	switch head {
	case "docker", "podman", "nerdctl":
		if len(argv) < 2 || strings.ToLower(argv[1]) != "compose" {
			return "", nil, false
		}
		return head + " compose", argv[2:], true
	case "docker-compose":
		return "docker-compose", argv[1:], true
	}
	return "", nil, false
}

// composeUpArgs 扫一遍 compose 参数：是不是 `up -d <服务…>`，以及点了哪些服务。
//
// 只看"第一个非选项词"是不是 `up`（选项可能排在它前面，真机那条就是
// `-f … -f … --env-file … up -d mysql redis`）。`-d` / `--detach` 两种写法都认。
func composeUpArgs(args []string) ([]string, []string, bool) {
	sub := ""
	index := 0
	for index < len(args) {
		token := args[index]
		if strings.HasPrefix(token, "-") {
			if !strings.Contains(token, "=") && middlewareFlagsTakingValue[token] {
				index += 2 // 连值一起跳过
				continue
			}
			index++
			continue
		}
		sub = token
		index++
		break
	}
	if sub != "up" {
		return args, nil, false
	}
	detached := false
	services := []string{}
	for index < len(args) {
		token := args[index]
		if strings.HasPrefix(token, "-") {
			if token == "-d" || token == "--detach" {
				detached = true
			}
			if !strings.Contains(token, "=") && middlewareFlagsTakingValue[token] {
				index += 2
				continue
			}
			index++
			continue
		}
		services = append(services, token)
		index++
	}
	return args, services, detached
}

// ── 会话级状态（`LiveSession` 上那一格，与 `portObserved` 并列）──────────────

// middlewareCollectorHandle 取本会话的中间件采集器（**没启用 ⇒ nil**）。
func (s *LiveSession) middlewareCollectorHandle() *middlewareCollector {
	s.mwMu.Lock()
	defer s.mwMu.Unlock()
	return s.middlewareObserved
}

// ensureMiddlewareCollector 建/取本会话的中间件采集器（幂等）。
func (s *LiveSession) ensureMiddlewareCollector() *middlewareCollector {
	s.mwMu.Lock()
	defer s.mwMu.Unlock()
	if s.middlewareObserved == nil {
		s.middlewareObserved = &middlewareCollector{}
	}
	return s.middlewareObserved
}

// seedMiddlewareRoot 记下本次部署的项目根（`runSessionInner` 在 `PrepareProject` 之后调一次）。
//
// 只记根、不碰磁盘：收尾那一刻才写文件，且**只有真的收着中间件时才写**。
func (s *LiveSession) seedMiddlewareRoot(root string) {
	if root == "" {
		return
	}
	collector := s.ensureMiddlewareCollector()
	collector.mu.Lock()
	collector.root = root
	collector.mu.Unlock()
}

// observeMiddleware 把一次工具调用的结果交给中间件采集器（**只读观察**，不改返回值）。
//
// **没种也补一个**（与 `observeToolResult` 同一句兜底）：观察到一条中间件命令却因为
// "采集器还没建"把它丢掉，就是这次事故的同类。
func (s *LiveSession) observeMiddleware(name string, args *pyjson.Object, result tools.ToolResult) {
	collector := s.ensureMiddlewareCollector()
	collector.observe(name, args, result)
}

// middlewareOrNil 取"要落盘的那一份中间件面"（**空 ⇒ nil**）。
//
// 「空 ⇒ nil」是"既有路径零行为变化"的落点：一次中间件都没起的会话（compose 形态、
// 或压根没用中间件的项目）产出的 sidecar **连文件都不写**，更不会在项目里生成脚本。
func (s *LiveSession) middlewareOrNil() []any {
	collector := s.middlewareCollectorHandle()
	if collector == nil {
		return nil
	}
	collector.mu.Lock()
	defer collector.mu.Unlock()
	if len(collector.specs) == 0 {
		return nil
	}
	out := make([]any, 0, len(collector.specs))
	for _, spec := range collector.specs {
		out = append(out, pyjson.NewObjectFrom(
			pyjson.F("argv", pyjson.AsList(spec.argv)),
			pyjson.F("cwd", spec.cwd),
			pyjson.F("services", pyjson.AsList(spec.services)),
			pyjson.F("containers", pyjson.AsList(spec.containers)),
			pyjson.F("tool", spec.tool),
		))
	}
	return out
}

// middlewaresOfRows 把一份 sidecar 的 JSON 还原成 `middlewareSpec`（读不出来的那几条**丢掉**）。
//
// 为什么要还原而不是把 JSON 直接交给 `internal/deployed`：那边要按 `tool` 拼停止命令、
// 按 `services` 收服务，得先有结构；而 sidecar 的**磁盘形状**是这一层的契约（保序 JSON）。
func middlewaresOfRows(rows []any) []middlewareSpec {
	out := make([]middlewareSpec, 0, len(rows))
	for _, raw := range rows {
		object, ok := raw.(*pyjson.Object)
		if !ok {
			continue
		}
		argv := stringListOf(objectField(object, "argv"))
		if len(argv) == 0 {
			continue
		}
		out = append(out, middlewareSpec{
			argv:       argv,
			cwd:        pyStrOr(objectField(object, "cwd")),
			services:   stringListOf(objectField(object, "services")),
			containers: stringListOf(objectField(object, "containers")),
			tool:       pyStrOr(objectField(object, "tool")),
		})
	}
	return out
}

// stringListOf 把一个 JSON 数组读成 `[]string`（非数组 / 元素非串 ⇒ 空）。
func stringListOf(value any) []string {
	items, ok := value.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		text, isText := item.(string)
		if !isText {
			return nil
		}
		out = append(out, text)
	}
	return out
}

// middlewareScriptPath 项目内那份启动脚本的路径（`<root>/.deployfix/start-middleware.cmd`）。
func middlewareScriptPath(root string) string {
	return filepath.Join(root, middlewareDirName, MiddlewareScriptName)
}

// middlewareScriptText 生成启动脚本的内容（Windows `cmd` 批处理）。
//
// 三条设计要求：
//  1. **先 `cd /d <cwd>`**：真机那条命令是相对 `-f script/docker/docker-compose.yml` 起的，
//     cwd 不对就找不到 compose 文件；
//  2. **`exit /b <code>` 把退出码透出来**：于是 `Start` 能如实报"中间件起没起来"
//     （不透出来就会永远显示 ✓，等于把一个查不出来的失败摆到用户面前）；
//  3. 中文注释 + `@echo off`：用户点「日志」时看得懂这是干什么的。
func middlewareScriptText(specs []middlewareSpec, fallbackRoot, project string) string {
	lines := []string{
		"@echo off",
		"rem 由妙手（DeployFix）生成：本次部署用到的中间件（Docker 容器）。",
		"rem 「启动」先跑它、「停止」按同一批服务收（compose stop / docker stop，绝不 down）—— 见 v0.56.82。",
		"rem v0.56.83：compose 命令一律带显式项目名 `-p " + project + "` —— " +
			"同一个项目的容器靠它才稳定地归到一个组（不靠当前目录名）。",
	}
	for index, spec := range specs {
		if index > 0 {
			lines = append(lines, "rem ---")
		}
		if len(spec.containers) > 0 && len(spec.argv) == 0 {
			// `docker run` 起的那几条：没有 compose 命令行可写（重放 `docker run --name`
			// 会撞名字），只能记 `docker start <容器名>`。
			lines = append(lines, "docker start "+strings.Join(spec.containers, " ")+" || exit /b 1")
			continue
		}
		lines = append(lines, "cd /d "+quoteCmdArg(middlewareCwd(spec, fallbackRoot)))
		lines = append(lines, composeCommandLine(
			deployed.WithComposeProject(spec.argv, project))+" || exit /b 1")
	}
	return strings.Join(lines, "\r\n") + "\r\n"
}

// middlewareCwd 取一条中间件命令该在哪个目录下跑：显式记到的优先，否则回落项目根。
//
// ⚠ **一定给得出一个目录**：真机那条命令用的是**相对路径**
// （`-f script/docker/docker-compose.yml` / `--env-file script/docker/docker.env`，现场相对
// `D:\yudao`）—— 少一句 `cd` 就找不到 compose 文件。两条路都取不到时给 `.`（无害，
// 而"没有 cd"是有害的）。判据 `TestMiddlewareScriptGoesToProjectRoot` 钉的就是这条。
func middlewareCwd(spec middlewareSpec, fallbackRoot string) string {
	if strings.TrimSpace(spec.cwd) != "" {
		return spec.cwd
	}
	if strings.TrimSpace(fallbackRoot) != "" {
		return fallbackRoot
	}
	return "."
}

// composeCommandLine 把一条 argv 拼成 cmd 能直接跑的一行（每个元素按需加引号）。
//
// 只做**转义**，不做语义改写：命令本体就是真跑过的那一条。
func composeCommandLine(argv []string) string {
	parts := make([]string, 0, len(argv))
	for _, item := range argv {
		parts = append(parts, quoteCmdArg(item))
	}
	return strings.Join(parts, " ")
}

// quoteCmdArg 只在必要时给一个 argv 元素加双引号（含空格 / 元字符的路径）。
func quoteCmdArg(text string) string {
	if text == "" {
		return `""`
	}
	if !strings.ContainsAny(text, " \t\"&|<>()^") {
		return text
	}
	return `"` + strings.ReplaceAll(text, `"`, `\"`) + `"`
}

// publishMiddlewareSidecar 是会话收尾那一笔（`RunSession` 的 `finally` 里调，与
// `bg_pids.json` 同一条回落链）：把中间件面落成 sidecar **并在项目内生成启动脚本**。
//
// ⚠ **为什么必须在收尾写**（而不是像 v0.56.78 的 `access_points` 那样只在起跑时写）：
// 起跑那一刻 **中间件命令还没跑过**（`seedAccessPoints` 早就证明了这一点：那次会话起手
// `D:\yudao` 是空目录，起跑采集必然为空）⇒ 只在起跑写 = 真机上**永远不会落盘**。
// 这正是 v0.56.78 那批界面没生效的原因。
//
// 空集合 ⇒ **一个文件都不写**（既有的 `bg_pids.json` 那条路零行为变化）。
func (s *LiveSession) publishMiddlewareSidecar(sessionDir string,
	writeFile func(path string, text string) error) {
	if writeFile == nil {
		writeFile = osWriteFile
	}
	collector := s.middlewareCollectorHandle()
	if collector == nil {
		return
	}
	collector.mu.Lock()
	specs := append([]middlewareSpec{}, collector.specs...)
	root := collector.root
	collector.mu.Unlock()
	if len(specs) == 0 {
		return
	}
	if sessionDir != "" {
		if text := sidecarText(s.middlewareOrNil()); text != "" {
			_ = writeFile(hostpath.Concat(sessionDir, MiddlewareFile), text)
		}
	}
	// 项目内脚本：**只在收得到项目根时写**（收不到就别往一个猜出来的路径写文件）。
	if root != "" {
		// v0.56.83：**项目名是关键的一格** —— 记录里写什么名字、启停就用什么名字
		// （两侧调的是同一个 `deployed.MiddlewareProjectNameForCommands`，判据只有一份；
		// 记录与实际分组对不上，正是用户报的"分组没了"那种形态）。
		argvs := make([][]string, 0, len(specs))
		for _, spec := range specs {
			if len(spec.argv) > 0 {
				argvs = append(argvs, spec.argv)
			}
		}
		project := deployed.MiddlewareProjectNameForCommands("", root, argvs)
		_ = writeFile(middlewareScriptPath(root), middlewareScriptText(specs, root, project))
		// v0.56.105（根因 D）：**项目内也落一份 `middleware.json`** —— 引擎重启后
		// `deployed.middlewaresOf()` 读的就是 `<root>/.deployfix/middleware.json`。
		//
		// 以前只写了会话目录那一份（下面那个 `sessionDir` 分支），而重启时手上只有登记行
		// （`~/.deployfix/deployed.json`），**拿不到会话号** ⇒ 那一份永远读不到
		// ⇒「先起中间件」这一步在生产上从来没真跑过（`middlewaresOf()` 恒 nil）。
		// 现场症状就是后端连不上 MySQL/Redis 自己退出。
		//
		// 形状与脚本同源（同一个 `specs`），所以两处不会各说一套。
		if text := sidecarText(s.middlewareOrNil()); text != "" {
			_ = writeFile(deployed.MiddlewareJSONPath(root), text)
		}
	}
}
