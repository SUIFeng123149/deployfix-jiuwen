package deployed

// v0.56.82：**把中间件并进"停止/启动"的生命周期**（用户原话见 `handoff/CURRENT.md`）：
// 「部署过程中使用了 docker 中的中间件，但是停止和启动的时侯并不会带上这些中间件」。
//
// # 成因（一手现场，`~/.deployfix/sessions/s778e941daf/transcript.jsonl`）
//
// 芋道那次部署（`form=local`）的中间件是 agent 用一条
// `docker compose -f script/docker/docker-compose.yml -f .deployfix/compose.override.yml
// --env-file script/docker/docker.env up -d mysql redis` 起起来的
// （`transcript.jsonl` 第 44/48 条，走 `exec_command`）。它**不是登记进程**：
// `procs.json` 只登记经 `exec_command` 起的**后台常驻进程**，容器归 Docker 守护进程。于是：
//
//   - 「停止」（`lifecycle.go:347` → `stopProject` → `procs.StopProject`）按 root 停**登记进程**，
//     容器**一个都停不到**；
//   - 「启动」（`lifecycle.go:150 localStart`）只重放 `registry.StartCommands(item)`
//     —— 那次只有 4 条（`pnpm install` / `start-server.cmd` / `pnpm install` / `pnpm dev`），
//     **没有一条管 mysql/redis**。
//
// 后果不是"少一条命令"：中间件是这个部署的**运行时前提**，一旦容器不在跑，后端就连不上
// 3307/redis 而起不来，而**启动面看不出这件事**。
//
// # 这一层做什么
//
// 读会话收尾落下的那份 sidecar（`internal/web` 的 `publishMiddlewareSidecar` 写的
// `<root>/.deployfix/middleware.json` + 同目录的 `start-middleware.cmd`），
// 在 **`Start` 里排在登记启动命令之前**先起中间件、在 **`Stop` 里对称地把它们收掉**。
//
// ⚠ 三条硬边界（碰了就红）：
//  1. `registry.DeployedFields`（22 格）**不许加字段** —— 所以中间件面的落点是**项目内文件**
//     （`<root>/.deployfix/*`，与 agent 写 `start-server.cmd` 同一处，不在冻结面上）；
//  2. `internal/web/backfill.go` 里 `port` / `ports` / `url` 的算法**一个字都不动**；
//  3. `registry.StartCommands(item)`（`start_cmds`）**不改** —— 中间件是**另一步**，
//     排在它前面（改 `start_cmds` 会同时动到 `refresh_start` 那套自愈逻辑与它的判据）。

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"deployfix/src/internal/intake"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/registry"
)

// middlewareDirName 项目内的部署辅助目录（与 agent 写 `start-server.cmd` 的约定一致）。
const middlewareDirName = ".deployfix"

// middlewareJSONName 项目内那份中间件面（由 `internal/web` 的会话收尾写）。
const middlewareJSONName = "middleware.json"

// middlewareScriptName 项目内那份中间件启动脚本（同上，收尾一起生成）。
const middlewareScriptName = "start-middleware.cmd"

// middlewareWaitSeconds 起完中间件后等依赖就绪的上限（`docker compose up -d` 会立刻返回，
// 容器里的 mysql/redis 还要几秒才 accept 连接）。只对**端口可探测**的中间件生效。
const middlewareWaitSeconds = 20.0

// middlewareDeps 描述一份中间件面里"拿来判就绪/拼停止命令"的那几格。
type middlewareDeps struct {
	argv     []string
	cwd      string
	services []string
	tool     string
	// project 是 v0.56.83 补上的**显式稳定 compose 项目名**（空 ⇒ 不加 `-p`）。
	//
	// 为什么要有它：compose 的项目名默认由"当前目录名"或 compose 文件的 `name:` 隐式决定 ——
	// 目录换了、或我们从别处调 compose，同一套容器就被拆到另一个组里（现场用户报的
	// 「同一个项目下的容器归不到一个组了」）。带上 `-p <名>` 之后，分组由**登记事实**决定。
	project string
	// containers 是 v0.56.83 补上的"`docker run` 起的容器名"（用 `docker start/stop` 直接管）。
	//
	// 现场那条记录（`yudao`）的中间件就是两条 `docker run`（`transcript.jsonl` 第 7/9、8/10 条）
	// —— 它们没有 compose 命令可重放，只能用容器名启停。
	containers []string
}

// MiddlewareJSONPath 项目内那份中间件面的路径（`<root>/.deployfix/middleware.json`）。
//
// **导出**是为了让判据能直接指认这个落点（不必在测试里手抄路径拼法）。
func MiddlewareJSONPath(root string) string {
	return filepath.Join(root, middlewareDirName, middlewareJSONName)
}

// MiddlewareScriptPath 项目内那份中间件启动脚本的路径。
//
// 「启动」跑的就是它 —— 脚本内容由 `internal/web` 在会话收尾生成（真跑过的那条命令，
// 按需加引号，先 `cd /d <cwd>`，`|| exit /b 1` 透出退出码）。
func MiddlewareScriptPath(root string) string {
	return filepath.Join(root, middlewareDirName, middlewareScriptName)
}

// middlewaresOf 读一条登记对应的中间件面（**没有中间件 ⇒ 空**）。
//
// 「没有」的三种情形都是**正常的**（compose 形态的项目、没用中间件的项目、老登记）：
// 文件不存在 / 读不出来 / 折不成结构 ⇒ 空切片 ⇒ 调用方一步都不多做。
//
// 为什么用「文件不存在」而不是「文件里是空数组」当判据：`internal/web` 那侧
// **只有真的收着中间件才写文件**（空集合一个文件都不写）—— 于是"文件在"就等于"这次部署
// 真的用了中间件"。
func middlewaresOf(item *registry.Item) []middlewareDeps {
	if item == nil {
		return nil
	}
	root := item.Str("root")
	if root == "" {
		return nil
	}
	raw, err := os.ReadFile(MiddlewareJSONPath(root))
	if err != nil {
		return nil
	}
	parsed, err := pyjson.Decode(raw)
	if err != nil {
		return nil
	}
	// 落盘形状支持两种：裸数组（当前口径）与 `{"middleware": [...]}`（留一层信封）。
	rows, ok := parsed.([]any)
	if !ok {
		if object, isObject := parsed.(*pyjson.Object); isObject {
			if inner, present := object.Get("middleware"); present {
				rows, ok = inner.([]any)
			}
		}
	}
	if !ok {
		return nil
	}
	out := []middlewareDeps{}
	for _, entry := range rows {
		object, isObject := entry.(*pyjson.Object)
		if !isObject {
			continue
		}
		argv := middlewareStringList(object, "argv")
		containers := middlewareStringList(object, "containers")
		// v0.56.83：`docker run` 起的那几条**没有 argv 可重放**（重放 `docker run --name` 会
		// 撞名字），只有容器名 —— 所以"有没有内容"这一条判据要把 containers 也算上。
		if len(argv) == 0 && len(containers) == 0 {
			continue
		}
		out = append(out, middlewareDeps{
			argv:       argv,
			cwd:        strOf(middlewareField(object, "cwd")),
			services:   middlewareStringList(object, "services"),
			tool:       strOf(middlewareField(object, "tool")),
			containers: containers,
		})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// middlewareField 取保序对象里的一格（`pyjson.Object` 没有直接给 `any` 的取值口）。
func middlewareField(object *pyjson.Object, key string) any {
	value, _ := object.Get(key)
	return value
}

// middlewareStringList 把保序对象里的一格读成 `[]string`（非数组 / 元素非串 ⇒ 空）。
func middlewareStringList(object *pyjson.Object, key string) []string {
	items, ok := middlewareField(object, key).([]any)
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

// middlewareRunCwd 取"这条中间件命令该在哪个目录下跑"：**项目根优先**，sidecar 里那个
// 目录只在它**真的存在**时优先。
//
// 为什么项目根优先：sidecar 里记的是**部署那台机器当时**的 cwd（真机是 `D:\yudao`，
// 一个 Windows 路径）。换个平台（判据在 Linux 上跑）或用户把项目挪了地方，那个路径就不在了
// —— 直接拿它去 spawn/run 会**当场失败**，中间件一条都起不来。
// 而项目根记在登记行里、是**这一台机器上确实存在**的那个目录。
//
// 落盘脚本里那句 `cd /d <cwd>` 仍然照 sidecar 记的原样写（那才是 compose 相对路径的
// 正确基准）—— 这一层只决定"从哪儿启动那个脚本"。
func middlewareRunCwd(spec middlewareDeps, root string) string {
	if strings.TrimSpace(spec.cwd) != "" && isDir(spec.cwd) {
		return spec.cwd
	}
	if strings.TrimSpace(root) != "" {
		return root
	}
	return spec.cwd
}

// ensureMiddlewareScript 按 sidecar 现场补一份启动脚本（**只在缺失时写**，幂等）。
//
// v0.56.83：它从"启动时要跑的那条 argv"降级成**记录**（用户点「日志」、或照着手跑都看它）——
// 「启动」现在直接跑 compose / docker 命令（见 `middleware.go` 的 planner 那段：短命命令
// 不能用"1.2s 后还活着吗"判成功）。
//
// 生成规则与 `internal/web` 的 `middlewareScriptText` **同口径**（这层是"补写"，
// 不是第二套判据）：`@echo off` → 每条命令先 `cd /d <cwd>`（回落项目根）→ 命令 → `|| exit /b 1`；
// 并且每条 compose 命令都带上**显式项目名**（`-p <名>`，分组只由它决定）。
func (e Env) ensureMiddlewareScript(item *registry.Item, specs []middlewareDeps) {
	root := item.Str("root")
	if root == "" {
		return
	}
	path := MiddlewareScriptPath(root)
	if dir := filepath.Dir(path); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return
		}
	}
	lines := []string{
		"@echo off",
		"rem 由妙手（DeployFix）生成：本次部署用到的中间件（Docker 容器）。",
		"rem 「启动」先跑它、「停止」按同一批服务收（compose stop，绝不 down）—— 见 v0.56.82。",
	}
	for index, spec := range specs {
		if index > 0 {
			lines = append(lines, "rem ---")
		}
		if len(spec.containers) > 0 && len(spec.argv) == 0 {
			// `docker run` 起的那几条：没有 compose 命令行可写，只有容器名。
			lines = append(lines, middlewareCommandLine(middlewareContainerArgv("start",
				sortedUnique(spec.containers)))+" || exit /b 1")
			continue
		}
		lines = append(lines, "cd /d "+middlewareQuote(middlewareScriptCwd(spec, root)))
		// ⚠ `-p <显式项目名>`：分组由**登记事实**决定，不由"当前目录名"决定（v0.56.83）。
		lines = append(lines, middlewareCommandLine(WithComposeProject(spec.argv, spec.project))+" || exit /b 1")
	}
	_ = os.WriteFile(path, []byte(strings.Join(lines, "\r\n")+"\r\n"), 0o644)
}

// middlewareScriptCwd 取一条中间件命令该在哪个目录下跑（显式记到的优先，否则项目根）。
func middlewareScriptCwd(spec middlewareDeps, root string) string {
	if strings.TrimSpace(spec.cwd) != "" {
		return spec.cwd
	}
	if strings.TrimSpace(root) != "" {
		return root
	}
	return "."
}

// middlewareCommandLine 把一条 argv 拼成 cmd 能直接跑的一行（按需加引号）。
func middlewareCommandLine(argv []string) string {
	parts := make([]string, 0, len(argv))
	for _, token := range argv {
		parts = append(parts, middlewareQuote(token))
	}
	return strings.Join(parts, " ")
}

// middlewareQuote 只在必要时给一个 argv 元素加双引号（含空格 / 元字符的路径）。
func middlewareQuote(text string) string {
	if text == "" {
		return `""`
	}
	if !strings.ContainsAny(text, " \t\"&|<>()^") {
		return text
	}
	return `"` + strings.ReplaceAll(text, `"`, `\"`) + `"`
}

// middlewareStopArgv 拼"收掉中间件"的 argv（按 sidecar 里那几条分别收）。
//
// ⚠⚠ **必须是 `stop`，绝不许用 `down`**（用户 2026-10-02 明确拍板）：
// `down` 会**删容器/网络**（加 `-v` 还删卷）—— 现场那套 mysql 里是**用户已经导入过的数据**，
// 一次误用 `down -v` 就是**数据丢失且不可逆**。`stop` 只把容器停下来，容器与卷都还在，
// 与 `lifecycle.go` 本地形态那条路（停服务、不动文件）的语义也一致。
// 这条被 `TestMiddlewareStopNeverUsesDown` 钉住（含源码级判据）。
//
// 停止命令照**同一条 compose 命令本体**拼：`<tool> <原来的 -f/--env-file…> stop <services>`。
// 为什么带服务名：不带服务名会把**整个 compose 工程**（含项目自己的服务）一起停掉，
// 而中间件面只该动它点名的那些（真机是 mysql/redis）。
func middlewareStopArgv(spec middlewareDeps) []string {
	base := middlewareComposeBase(spec)
	return append(base, append([]string{middlewareStopSubcommand}, spec.services...)...)
}

// middlewareStopSubcommand 是停止中间件**唯一**允许的子命令。
//
// 单独留一个常量而不是把字面量写死两次：`TestMiddlewareStopNeverUsesDown` 判据认它，
// 而"哪天有人把它改成 down"必须在**判据上**红，不是靠 reviewer 的眼睛。
const middlewareStopSubcommand = "stop"

// middlewareStopTimeout / middlewareStartTimeout 是两条 compose 子命令的超时。
//
// 停止是"发个信号"（很快）；启动可能要拉镜像、初始化数据库（现场 mysql 首次初始化
// 导了 48 张表），所以给 600s —— 与 `composeAction` 同一个口径。
const (
	middlewareStopTimeout  = 120 * time.Second
	middlewareStartTimeout = 600 * time.Second
)

// ── v0.56.83：中间件的「计划」与「执行」────────────────────────────────────────
//
// # 为什么要有这一层（而不是像 v0.56.82 那样"读 sidecar 就直接跑"）
//
// v0.56.82 的主路径是"读会话收尾落下的 sidecar"。而用户现在这条记录（`yudao`）建于
// 那套采集机制之前 —— 它**永远不会有** sidecar。靠 sidecar 就等于"修完之后用户第二次
// 来报同一个问题"。所以主路径改成**运行时现问 Docker**：
//
//	这个部署根下现在有哪些容器？→ 停就停它们、起就起它们。
//
// sidecar 退居**补充信息**（用哪几个 `-f`、哪个 compose 项目名、服务名清单）：
// 它在的时候更精确（重放真跑过的那条命令），不在的时候也不影响该做的事。
//
// # 为什么"启动"走前台执行器而不是后台 spawner（v0.56.82 的隐藏 bug）
//
// v0.56.82 用 `SpawnBackground` 起中间件脚本，而它的成功判据是"1.2s 后进程还活着"
// （`SpawnProbeSeconds`）。可 `docker compose up -d` / `docker start` **本来就是短命命令**
// —— 脚本干完就退，于是**哪怕 sidecar 在**，那一步也会被判成
// 「命令执行了，但 1.2s 内就退出了」。中间件这类命令的正确判据是**退出码**
// （脚本里也写了 `|| exit /b 1`），所以这一层用 `e.runner()`（前台、拿退出码），
// 与 `stopMiddleware` 同一个执行器。

// middlewareStep 是"停止/启动"对中间件要做的一步。
type middlewareStep struct {
	argv []string
	cwd  string
}

// middlewarePlan 一次「停止」/「启动」对中间件要做的全部动作。
type middlewarePlan struct {
	project string
	found   []MiddlewareContainer
	steps   []middlewareStep
	notes   []string
}

// MiddlewareProjectForTest 暴露"这次会用的 compose 项目名"（判据指认它，不必手抄推导）。
func (e Env) MiddlewareProjectForTest(item *registry.Item) string {
	return e.planMiddleware(item, "stop").project
}

// MiddlewareProjectNameForCommands 给一组 compose 命令取项目名。
//
// **导出**是为了让 `internal/web` 生成记录（`start-middleware.cmd` / sidecar）时用的是
// **同一个函数** —— 「启动/停止用什么项目名」与「记录里写什么项目名」必须是同一份判据，
// 否则记录与实际分组会对不上（那正是"分组看起来没了"的形态）。
func MiddlewareProjectNameForCommands(name, root string, commands [][]string) string {
	specs := make([]middlewareDeps, 0, len(commands))
	for _, argv := range commands {
		specs = append(specs, middlewareDeps{argv: argv, cwd: root})
	}
	return MiddlewareProjectName(name, root, specs, nil)
}

// planMiddleware 造出一次「停止」/「启动」的中间件动作表（纯计算，不执行）。
func (e Env) planMiddleware(item *registry.Item, action string) middlewarePlan {
	plan := middlewarePlan{}
	if item == nil {
		return plan
	}
	root := item.Str("root")
	specs := middlewaresOf(item)

	// ① 先问 Docker：这个部署根下现在有哪些容器（**不问那次会话采集有没有**）。
	if e.Deps.MiddlewareScan != nil {
		found, err := e.Deps.MiddlewareScan(root, item.Str("name"), composeProjectHint(specs, root))
		plan.found = found
		if err != nil {
			plan.notes = append(plan.notes, fmt.Sprintf(
				"⚠ 没能问 Docker「哪些容器属于这个部署」（%s）—— 中间件这一步**没做**，"+
					"别当成已经停/起干净了。", oneLine(err.Error(), 200)))
		}
	}

	// ② 项目名：显式、稳定，且 Stop 与 Start 用的是**同一个**（见 `MiddlewareProjectName`）。
	plan.project = MiddlewareProjectName(item.Str("name"), root, specs, plan.found)
	for index := range specs {
		specs[index].project = plan.project
	}

	// ③ sidecar 那几条（有就照它做 —— 最精确：`-f` / `--env-file` 都是真跑过的那份）。
	covered := map[string]bool{}
	for _, spec := range specs {
		if len(spec.containers) > 0 {
			names := sortedUnique(spec.containers)
			plan.steps = append(plan.steps, middlewareStep{argv: middlewareContainerArgv(action, names)})
			for _, name := range names {
				covered[name] = true
			}
			continue
		}
		if action == "stop" {
			plan.steps = append(plan.steps, middlewareStep{
				argv: middlewareStopArgv(spec), cwd: middlewareRunCwd(spec, root)})
		} else {
			// 启动重放**真跑过的那条命令本体**，只把显式项目名插进去
			// （子命令/选项/服务名一个字节都不改）。
			plan.steps = append(plan.steps, middlewareStep{
				argv: WithComposeProject(spec.argv, plan.project), cwd: middlewareRunCwd(spec, root)})
		}
		covered["project:"+plan.project] = true
	}

	// ④ 发现到的 **compose 项目**：按标签里的 compose 文件与服务名整组 stop / up -d。
	//    `-f` 用标签里的**绝对路径**、`-p` 用显式项目名 ⇒ 与当前目录无关。
	for _, group := range middlewareComposeGroups(plan.found) {
		if covered["project:"+group.project] {
			continue
		}
		plan.steps = append(plan.steps, middlewareStep{
			argv: group.argv(action, e.ComposeCommand("")), cwd: group.cwd})
		for _, name := range group.names {
			covered[name] = true
		}
		covered["project:"+group.project] = true
	}

	// ⑤ 发现到的**松散容器**（`docker run` 起的、不属于任何 compose 项目）：docker stop/start。
	//    现场那两条（`yudao-mysql` / `yudao-redis`）走的就是这一条 —— 实测 `docker start`
	//    能把端口（13306/6379）原样带回来，且重复执行不报错（幂等）。
	loose := []string{}
	for _, row := range plan.found {
		if row.Project == "" && !covered[row.Name] {
			loose = append(loose, row.Name)
		}
	}
	if len(loose) > 0 {
		plan.steps = append(plan.steps, middlewareStep{
			argv: middlewareContainerArgv(action, sortedUnique(loose))})
	}

	plan.notes = append(plan.notes, e.middlewareNotes(item, plan)...)
	return plan
}

// middlewareNotes 是"如实说"那一段：发现不到、以及**分组**那件事。
//
// 两条纪律：
//  1. **绝不假装停/起干净了**：问不到 Docker、或项目里明明有中间件声明却一个容器都找不到
//     ⇒ 必须写出来（用户报的正是"停止后中间件没停/启动失败而界面看不出来"）。
//  2. 一个**真没有中间件**的部署（没有 compose 声明、也没有容器）⇒ 一个字都不说，
//     否则每次启停都刷屏，用户会把真正重要的那几句一起忽略掉。
func (e Env) middlewareNotes(item *registry.Item, plan middlewarePlan) []string {
	notes := []string{}
	root := item.Str("root")
	if len(plan.steps) == 0 {
		if files := middlewareInfraComposeFiles(root); len(files) > 0 {
			notes = append(notes, fmt.Sprintf("⚠ 项目里有中间件声明（%s），但我在 Docker 里"+
				"**没找到属于这个部署的容器** —— 中间件这一步没做（这不是「已经没问题了」）。",
				strings.Join(files, "、")))
		}
		return notes
	}
	if loose := middlewareLooseContainers(plan.found); len(loose) > 0 {
		notes = append(notes, middlewareGroupingNote(plan.project, loose))
	}
	return notes
}

// middlewareLooseContainers 挑出"不属于任何 compose 项目"的那些（它们就是分组问题的成因）。
func middlewareLooseContainers(found []MiddlewareContainer) []MiddlewareContainer {
	out := []MiddlewareContainer{}
	for _, row := range found {
		if row.Project == "" {
			out = append(out, row)
		}
	}
	return out
}

// middlewareGroupingNote 是**用户报的第 3 条**（「之前的好习惯（把同一个项目下的 docker 容器
// 都放到一个 docker 夹中管理）也没了」）的如实说明 + 迁移指引。
//
// 为什么只能"说明 + 指引"、不能自动做：`docker run` 起的 mysql 用的是**匿名卷**
// （现场是 `7442cd24b7f9…`，里面有用户导入过的库）。改成 compose 起，compose 会按它自己
// 声明的卷名（`yudao-system_mysql`）新建一个**空**卷 ⇒ 数据在界面上"没了"。
// 要安全迁移必须先把你现在这个卷挂给 compose —— 那是一次动数据的操作，必须由用户点头。
func middlewareGroupingNote(project string, loose []MiddlewareContainer) string {
	names := make([]string, 0, len(loose))
	volumes := []string{}
	for _, row := range loose {
		names = append(names, row.Name)
		volumes = append(volumes, row.Volumes...)
	}
	sort.Strings(names)
	volumes = sortedUnique(volumes)
	volumeText := "（没查到卷）"
	if len(volumes) > 0 {
		volumeText = strings.Join(volumes, "、")
	}
	return fmt.Sprintf("⚠ 这套中间件（%s）是 `docker run` 起的、**不属于任何 compose 项目** ⇒ "+
		"Docker Desktop 里不会跟项目应用显示成一组。\n"+
		"  历史那个组名是 `%s`（`docker compose ls -a` 里曾经能看到的那个）；要把它找回来，"+
		"得让中间件改由 compose 起：\n"+
		"    docker compose -p %s -f <项目自带的 compose 文件> up -d mysql redis\n"+
		"  ⚠ 但 compose 会按它自己声明的卷名新建**空卷**，你现在这套容器里的数据在卷 %s 里 —— "+
		"所以我**不代做**这一步（会看起来像数据丢了）。要迁的话说一声，我先把那个卷挂给 compose 再换。",
		strings.Join(names, "、"), project, project, volumeText)
}

// middlewareComposeGroup 是"发现到的一个 compose 项目"（按标签还原出整组命令要用的东西）。
type middlewareComposeGroup struct {
	project  string
	files    []string
	services []string
	names    []string
	cwd      string
}

// argv 拼"整组 stop / up -d"。
//
// ⚠ 只点名**基础设施**服务（`intake.IsInfraService`）：同一个 compose 项目里可能还有
// 应用自己的服务（现场 `yudao-system` 里就有 `server`/`admin`）—— 把 `server` 一起 `up -d`
// 会去抢 48080，与本地跑着的后端直接冲突。中间件面只管中间件。
func (group middlewareComposeGroup) argv(action string, base []string) []string {
	argv := append([]string{}, base...)
	argv = append(argv, "-p", group.project)
	for _, file := range group.files {
		argv = append(argv, "-f", file)
	}
	if action == "stop" {
		argv = append(argv, middlewareStopSubcommand)
	} else {
		argv = append(argv, "up", "-d")
	}
	return append(argv, group.services...)
}

// middlewareComposeGroups 把发现到的 compose 容器按项目分组，**只留基础设施服务**。
func middlewareComposeGroups(found []MiddlewareContainer) []middlewareComposeGroup {
	byProject := map[string]*middlewareComposeGroup{}
	order := []string{}
	for _, row := range found {
		if row.Project == "" || !intake.IsInfraService(row.Service) {
			continue
		}
		group, present := byProject[row.Project]
		if !present {
			group = &middlewareComposeGroup{project: row.Project}
			byProject[row.Project] = group
			order = append(order, row.Project)
		}
		group.files = append(group.files, row.ConfigFiles...)
		group.services = append(group.services, row.Service)
		group.names = append(group.names, row.Name)
		if group.cwd == "" {
			group.cwd = row.WorkingDir
		}
	}
	sort.Strings(order)
	out := []middlewareComposeGroup{}
	for _, project := range order {
		group := byProject[project]
		group.files = sortedUnique(group.files)
		group.services = sortedUnique(group.services)
		group.names = sortedUnique(group.names)
		out = append(out, *group)
	}
	return out
}

// middlewareContainerArgv 拼"直接管这几个容器"的命令（`docker stop` / `docker start`）。
//
// 为什么用 `docker start` 而不是重放 `docker run`：`docker run --name` 重放会**撞名字**
// （容器还在，只是停着），而 `docker start` 恰好是"把原样的那个容器拉回来"——
// 端口映射、卷、环境变量一个都不变（实测：`docker start yudao-mysql yudao-redis`
// ⇒ `0.0.0.0:13306->3306/tcp`，且重复执行 rc=0）。
func middlewareContainerArgv(action string, names []string) []string {
	sub := middlewareStopSubcommand
	if action == "start" {
		sub = "start"
	}
	return append([]string{"docker", sub}, names...)
}

// composeProjectHint 是"问 Docker 之前"能给出的项目名线索（sidecar 里显式写的，或它引用的
// compose 文件声明的）。空串不影响归属判定 —— 工作目录/compose 文件落在项目根下照样认得出。
func composeProjectHint(specs []middlewareDeps, root string) string {
	for _, spec := range specs {
		if project := composeProjectOption(spec.argv); project != "" {
			return project
		}
	}
	for _, spec := range specs {
		// cwd 用 `middlewareRunCwd`：sidecar 里那个目录是**部署那台机器**的（判据机/换机后
		// 可能不在），它不在时 `-f` 的相对基准就是项目根。
		if project := composeNameFromArgv(spec.argv, middlewareRunCwd(spec, root)); project != "" {
			return project
		}
	}
	return ""
}

// middlewareInfraComposeFiles 项目根下"声明了基础设施服务"的 compose 文件。
//
// 只用来回答一个问题：**这个部署到底有没有中间件**（决定"发现不到"要不要说出来）。
func middlewareInfraComposeFiles(root string) []string {
	out := []string{}
	for _, path := range middlewareComposeFiles(root) {
		header, ok := ReadComposeHeader(path)
		if !ok {
			continue
		}
		for _, service := range header.Services {
			if intake.IsInfraService(service) {
				out = append(out, path)
				break
			}
		}
	}
	return out
}

// runMiddlewareSteps 执行计划里的启动步骤（**前台跑、看退出码**），返回
// `(成功的那些, 失败的那些, 如实说明)`。
func (e Env) runMiddlewareSteps(item *registry.Item, plan middlewarePlan) ([]any, []any, string) {
	if len(plan.steps) == 0 {
		return nil, nil, strings.Join(plan.notes, "\n")
	}
	starts := []any{}
	failed := []any{}
	for _, step := range plan.steps {
		code, out := e.runner()(step.argv, step.cwd, middlewareStartTimeout)
		entry := map[string]any{"argv": pyjson.AsList(step.argv), "ok": code == 0}
		if code != 0 {
			entry["message"] = fmt.Sprintf("退出码 %d：%s", code, oneLine(out, 200))
			failed = append(failed, entry)
			continue
		}
		starts = append(starts, entry)
	}
	if len(failed) == 0 {
		// 起完等中间件"有人应"：`docker compose up -d` 立刻返回，容器里的 mysql 还要几秒
		// 才 accept 连接 —— 不等就轮到后端连不上了。**没等到也不算失败**（端口可能被映射
		// 换掉，判据拿不准 ⇒ 只当加速，见 `waitMiddleware`）。
		e.waitMiddleware(middlewareTrackedPorts(item), middlewareWaitSeconds)
	}
	return starts, failed, strings.Join(plan.notes, "\n")
}

// reportMiddlewareSteps 执行计划里的停止步骤，并拼出给用户看的那一段（**一步都不多做 ⇒ 空串**）。
func (e Env) reportMiddlewareSteps(item *registry.Item, plan middlewarePlan) string {
	if len(plan.steps) == 0 {
		return strings.Join(plan.notes, "\n")
	}
	lines := []string{fmt.Sprintf("中间件（本部署的 Docker 容器，%d 条命令；用 stop / 只停容器"+
		"⇒ 容器与卷都留着，绝不 down）：", len(plan.steps))}
	for _, step := range plan.steps {
		code, out := e.runner()(step.argv, step.cwd, middlewareStopTimeout)
		flag := "✓"
		if code != 0 {
			flag = "✗"
		}
		line := fmt.Sprintf("  %s %s", flag, strings.Join(step.argv, " "))
		if code != 0 {
			line += fmt.Sprintf("（退出码 %d：%s）", code, oneLine(out, 200))
		}
		lines = append(lines, line)
	}
	lines = append(lines, plan.notes...)
	return strings.Join(lines, "\n")
}

// middlewareComposeBase 取 compose 命令本体（`docker compose` / `docker-compose` / `podman compose`），
// 并把 sidecar 里那条 argv 的**全局选项段**（`-f` / `--env-file` / `-p` / `--project-directory` …）
// 原样带上。
//
// 做法：扫一遍原始 argv，取"命令本体之后、子命令（`up`/`stop`/…）之前"那段全局选项。
// 认不出子命令（没找到第一个非选项词）⇒ 只给命令本体（宁可少给选项，也不要一条语义变了的停止命令）。
func middlewareComposeBase(spec middlewareDeps) []string {
	base := middlewareCommandBase(spec.tool)
	options, ok := middlewareGlobalOptions(spec.argv)
	if !ok {
		return WithComposeProject(base, spec.project)
	}
	return WithComposeProject(append(base, options...), spec.project)
}

// middlewareCommandBase 把 sidecar 里记的 `tool` 还原成 argv 前缀。
func middlewareCommandBase(tool string) []string {
	switch strings.ToLower(tool) {
	case "docker-compose":
		return []string{"docker-compose"}
	case "podman compose":
		return []string{"podman", "compose"}
	case "nerdctl compose":
		return []string{"nerdctl", "compose"}
	case "", "docker compose":
		return []string{"docker", "compose"}
	}
	return strings.Fields(tool)
}

// middlewareGlobalOptions 取原始 argv 里"命令本体之后、子命令之前"那段（全局选项）。
//
// 子命令 = 第一个**非选项**词。选项可能带值（`-f a.yml` / `--env-file docker.env`），
// 那些值要跟着选项一起留下、且**不能被当成子命令**（否则 `-f` 的值会被误判成子命令
// ⇒ 全局选项段当场截断，停止命令就丢了 `-f`）。
//
// 返回值第二项 = 有没有认出子命令（认不出 ⇒ 调用方只给命令本体）。
func middlewareGlobalOptions(argv []string) ([]string, bool) {
	if len(argv) == 0 {
		return nil, false
	}
	// 先跳到命令本体之后：`docker compose …` 是 2 项，`docker-compose …` 是 1 项。
	start := 1
	if len(argv) >= 2 && strings.EqualFold(argv[1], "compose") {
		start = 2
	}
	options := []string{}
	index := start
	for index < len(argv) {
		token := argv[index]
		if !strings.HasPrefix(token, "-") {
			return options, true // 第一个非选项词 = 子命令
		}
		options = append(options, token)
		if !strings.Contains(token, "=") && middlewareOptionTakesValue(token) {
			if index+1 < len(argv) {
				options = append(options, argv[index+1])
				index += 2
				continue
			}
		}
		index++
	}
	return options, false
}

// middlewareOptionTakesValue 这个 compose 选项后面跟一个值吗（`-f a.yml` / `--env-file x`）。
//
// 与 `internal/web` 那张同名表**同源**（那边解析服务名、这边拆全局选项，判据只有一份口径）；
// 两张表都只涵盖 compose 的全局选项，漏一个的后果是"选项的值被当成子命令"⇒ 停止命令少一段选项。
func middlewareOptionTakesValue(token string) bool {
	switch token {
	case "-f", "--file", "--env-file", "--project-name", "-p",
		"--profile", "--project-directory", "--ansi", "--parallel":
		return true
	}
	return false
}

// waitMiddleware 是"起完中间件等它就绪"：逐个端口等到有人应（**在窗口内没等到也不报错**）。
//
// 为什么必须等：`docker compose up -d` 起完容器就返回，容器里的 mysql 还要几秒才 accept
// 连接 —— 不等就会让紧接着起的后端连不上 3307/redis（正是"起了跟没起一样"那一类）。
// 为什么"没等到不报错"：真机上中间件的端口可能被**端口映射**换掉（`compose.override.yml`
// 里 3307 就是映射来的），判据本身拿不准 ⇒ 只当加速，绝不据此回失败。
func (e Env) waitMiddleware(ports []int, deadline float64) {
	if len(ports) == 0 || e.Sleep == nil {
		return
	}
	start := e.now()
	for {
		ready := false
		for _, port := range ports {
			if e.portOpen(port) {
				ready = true
				break
			}
		}
		if ready || e.now()-start > deadline {
			return
		}
		e.Sleep(0.3)
	}
}

// middlewareTrackedPorts 取"本次部署声明的端口里，属于中间件那一批"—— 判据只有一个来源：
// **登记行的全部端口**（`registry.KnownPorts`），因为中间件端口是否在登记里由回填那时候决定，
// 这里**不另抄一张中间件端口表**（抄了就是两处判据）。
//
// ⚠ 这也是为什么等待是"尽力而为"：拿不准的时候它只是少等一会儿，不会把好会话判红。
func middlewareTrackedPorts(item *registry.Item) []int {
	return registry.KnownPorts(item)
}

// now 取单调时钟（照 `actions.go:201` 那条注入链；没接就退回 `time.Now`）。
func (e Env) now() float64 {
	if e.Monotonic != nil {
		return e.Monotonic()
	}
	return float64(time.Now().UnixNano()) / 1e9
}

// portOpen 端口有没有人应（注入优先 —— 金标/单测里给确定性结果）。
func (e Env) portOpen(port int) bool {
	if e.Deps.PortOpen != nil {
		return e.Deps.PortOpen(port)
	}
	return PortOpen(port)
}
