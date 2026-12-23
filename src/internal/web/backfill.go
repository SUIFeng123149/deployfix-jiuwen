package web

// 本文件是**会话收尾的登记回填**（`web/app.py:545-638` 的 `SessionWorker._backfill_deployed`，≈95 行）
// 的等价迁移 —— P3 第十三块（W3）。
//
// # 用户报的（v0.56.43 原话）
//
// 「本地部署的项目启动/停止/日志都不好使」。根因：**会话结束是唯一能拿到"真实端口 /
// 真的启动命令 / 启动脚本"的时刻** —— 部署时登记用的是用户填的端口（本地形态常常是 0）、
// 启动命令是 agent 实际跑出来的。不回填，「我的项目」里那条记录就永远停在"刚刚确认部署"
// 那一次写的**半份事实**：没有端口、没有启动命令 ⇒ 状态永远 unknown、界面上的「启动」
// 按钮按不动。
//
// # 它补哪几格（逐条对着 `_backfill_deployed` 的 docstring）
//
//   - `ports` / `port`：`facts_of(project)` 的**全部**健康目标端口 + 本次真起过的服务端口，
//     **顺序即优先级**（v0.56.46：多组件项目只记第一个端口会让"只起了前端"显示成未知状态）；
//   - `start_cmds`：本次会话起的优先（顺序 = 真实启动顺序），再补**还活着**的历史服务；
//     **全量、按首次出现去重**；`start_cwd` = 第一条命令的工作目录（没有则 = root）；
//   - `entry`：容器形态保 compose 文件（`facts.compose_file`）；本地形态**优先项目自带的启动脚本**；
//   - `log_hint`：日志位置提示（界面「打开日志」用）；
//   - `env_patches`：`env_patches_from_scripts(root)` + `env_patches_from_commands(commands)`
//     合并（v0.56.49 的"环境经验沉淀"：JDK21 的 `JAVA_HOME` 这类每条会话都要重新发现的东西）；
//   - `last_result` / `last_message`：这次的结论（`HARVEST` → `ok`、**`HARVEST` 但交付对账
//     说了话 → `partial`**、其余 → `failed`；摘要截 400）。
//
// 外加**顺手那笔清理**（v0.56.46）：老版本把"工程目录 = 仓库地址"登记成了假项目 ——
// 真目录已经登记好了，那条假项目留在「我的项目」里只会误导（打不开、看着像坏数据）。
//
// # v0.56.96（在册缺陷④）：按 `cwd` 把启动命令分派回**接入的组件行**
//
// 用户 m14867 的场景是"先部署后端仓库、再接入一个前端仓库" —— 两仓在「我的项目」里是
// **两条登记行**（`attach.go` 的 `registerAttachedComponent` 建的），但 `procs.json` 里
// 那两个进程的 `root` 恒为 `ctx.Project.Root`（主项目根），**只有 `cwd` 记得各自的
// 真实工作目录**（`internal/tools/exec.go:272-279`）。不分派的话，组件行永远停在
// `registerAttachedComponent` 写下的"已接入，等待部署"：没有 `start_cmds`、没有端口
// ⇒ 界面那张「一次会话部署的项目」卡上的「一键启动」对它是个空按钮。
//
// 分派**不新起注入点、也不多调一次 `ForRoot`**：`ForRoot(root, …)` 返回的本来就是
// "root == 主根"的那一批（组件进程的 `root` 也是主根），所以直接在**已经拿到的那批**里
// 按 `cwd` 分组即可 —— 顺带把金标 20 条的 `calls` 记账面整个避开了。
//
// # 纪律
//
//   - 参考实现把整段包在 `with contextlib.suppress(Exception)` 里（**登记失败不影响部署**）；
//     本层照抄 —— 由调用方（`RunSession`）吞掉 panic/错误，但**装配断言**（`Require()`）
//     在单测里直接调，漏一个注入点当场点名（不许静默少一格事实）。
//   - **本层不新增闸门**（`go-lessons` 第 176 / 193 条）：这一段一个机器原语都不新起
//     （读 `procs.json` 是 `internal/procs` 的事、写登记是 `deployed.Register` 的事、
//     读启动脚本是 `internal/reuse` 的事）—— 没有原语可挂就不造闸门。

import (
	"slices"
	"strings"

	"deployfix/src/internal/deployed"
	"deployfix/src/internal/hostpath"
	"deployfix/src/internal/intake"
	"deployfix/src/internal/models"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/registry"
)

// BackfillInjectionPointCount 是 `BackfillDeps` 的注入点个数（装配守卫用它钉"别悄悄少一个"）。
//
// **`Commands` 不算注入点**：它 `nil` 是一个**事实**（这次没有会话库 / 不读命令 ——
// 参考实现里 `store is None` 那一档），不是"漏接了一块"。与 `httpapi.Deps.LiveSession`
// 同一条口径（§10.4 第 75 条：如实表示"没有" ≠ 静默降级）。
const BackfillInjectionPointCount = 10

// lastMessageRuneLimit 是 `deployed.json` 的 `last_message` 的字数上限
// （对应参考实现的 `summary[:400]`，**行为不许动** —— 金标域 `backfill` 逐字节钉着）。
//
// v0.56.99（P1-⑥）起它同时是**告警篇幅的靶子**：终局告警顶格加只是保证"排在截断之前"，
// 还得保证**它自己装得进这一刀**。`scopewatch.go` 里那几个预算常量就是照它算的
// （web 侧 `noticeBudget` = 280 + agent 侧 `noticeAgentCeiling` = 120 = 400，正好用满这一刀）。
const lastMessageRuneLimit = 400

// BackfillDeps 是 `_backfill_deployed` 这一条的注入面（生产装配在 `web.Build`）。
//
// 11 项，逐条对位参考实现里的一个调用点：
//
//	Register / ForRoot / FactsOf / FindRunScript / Commands /
//	EnvPatchesFromScripts / EnvPatchesFromCommands / MergeEnvPatches / LoadRows / Remove / LooksLikeURL
//
// `ForRoot` 被调**两次**（`for_root(root)` 与 `for_root(root, alive_only=True)`）——
// 参考实现就是这么写的，两次之间 `alive_only=True` 那一趟还会顺手摘掉已退出的登记
// （`internal/procs.ForRoot` 的既有行为），那不是"多跑一次"，是**契约的一部分**。
type BackfillDeps struct {
	// Home 数据目录（诊断/验收打印用；生产 = `cfg.APP_DIR`）。
	Home string
	// Register `dp.register(**kwargs)`（登记/合并一条「我的项目」）。
	Register func(opts deployed.RegisterOptions) error
	// ForRoot `pr.for_root(root, alive_only=…)`（nil → 空表）。
	ForRoot func(root string, aliveOnly bool) []*registry.Item
	// FactsOf `facts_of(project)`（项目事实快照；键序是契约）。
	FactsOf func(project *models.ProjectProfile) *pyjson.Object
	// FindRunScript `find_run_script(Path(root))`（本地形态的启动脚本兜底；nil → 找不到）。
	FindRunScript func(root string) *string
	// Commands `store.commands(session_id)`（本次会话真的执行过的命令）。
	//
	// **nil = 如实表示"这次没有会话库 / 不读命令"**（参考实现 `store is None` 那一档），
	// 所以它不进 `Require()` 的点名清单 —— 它不是"漏接的一块"，是一个事实。
	Commands func(sessionID string) ([]*pyjson.Object, error)
	// EnvPatchesFromScripts `env_patches_from_scripts(root)`（项目自带脚本里写死的环境变量）。
	EnvPatchesFromScripts func(root string) []any
	// EnvPatchesFromCommands `env_patches_from_commands(commands)`（Agent 现场试出来的）。
	EnvPatchesFromCommands func(commands []any) []any
	// MergeEnvPatches `merge_env_patches(*groups)`（先出现者优先）。
	MergeEnvPatches func(groups ...[]any) []any
	// LoadRows `dp.load()`（清理假登记那条路要遍历全表）。
	LoadRows func() ([]*registry.Item, error)
	// Remove `dp.remove(id)`（摘掉"工程目录 = 仓库地址"的假登记）。
	Remove func(id string) bool
	// LooksLikeURL `dp.looks_like_url(text)`（假登记的判据）。
	LooksLikeURL func(text string) bool
}

// Require 断言每一个注入点都接上了 —— 缺哪个就点哪个的名。
//
// **必须逐项写 `== nil`**，不能装进 `any` 再判空（§10.4 第 69 / 80 条）：
// 少了 `FactsOf` 就补不出端口、少了 `Register` 整段等于没做（而用户以为"回填过了"）。
func (d BackfillDeps) Require() BackfillDeps {
	missing := []string{}
	add := func(name string, absent bool) {
		if absent {
			missing = append(missing, name)
		}
	}
	add("Register", d.Register == nil)
	add("ForRoot", d.ForRoot == nil)
	add("FactsOf", d.FactsOf == nil)
	add("FindRunScript", d.FindRunScript == nil)
	add("EnvPatchesFromScripts", d.EnvPatchesFromScripts == nil)
	add("EnvPatchesFromCommands", d.EnvPatchesFromCommands == nil)
	add("MergeEnvPatches", d.MergeEnvPatches == nil)
	add("LoadRows", d.LoadRows == nil)
	add("Remove", d.Remove == nil)
	add("LooksLikeURL", d.LooksLikeURL == nil)
	if len(missing) > 0 {
		panic("web: BackfillDeps 装配不全，缺：" + strings.Join(missing, "、") +
			"（缺 Register 这一次回填等于没做、缺 ForRoot 拿不到真实启动命令、" +
			"缺 FactsOf 补不出端口与形态、缺 LoadRows/Remove 清不掉老版本的假登记）")
	}
	return d
}

// BackfillInput 是一条会话收尾时手上有的东西（参考实现那四个形参的对位）。
type BackfillInput struct {
	// Project 参考实现的 `ctx.project`（**agent 刷新过的那一份**：途中 clone/构建之后
	// 形态会变，`_refresh_project_facts` 会把新事实写回 ctx）。
	Project *models.ProjectProfile
	// Profile `prepare_project(...)` 的那一份（只在 `facts` 缺 `root` 时兜底）。
	Profile *models.ProjectProfile
	// State 会话终态（`HARVEST` → `last_result="ok"`，其余 → `"failed"`）。
	State string
	// Incomplete v0.56.99（P0-③）：本次终局的**交付对账没能确认全部落地**
	// （引擎顶格写了 `⚠ 未完成…`——模型那本台账或观察者那本台账任一说"没到齐"）。
	//
	// 用途：`HARVEST` 却 `Incomplete` ⇒ `last_result` 记 `"partial"` 而**不是** `"ok"`
	// —— 改前这里只认终态，于是 `last_message` 明写 `⚠ 未完成：…`、同一行的
	// `last_result` 却写 `ok`，卡片上自相矛盾。
	Incomplete bool
	// Summary 会话结论（进 `last_message`，截断到 400）。
	Summary string
	// SessionID 会话 id（`session_id` / `log_hint` / 会话命令的来源）。
	SessionID string
	// Location 用户给的部署地址（进 `source`，也是清理假登记时的比对值之一）。
	Location string
	// Images v0.56.70（用户第 2 条）：编排声明层（L2）认出来的镜像 —— 落进登记表，
	// 否则卡片有数、「我的项目」详情卡的「镜像」照旧空。
	//
	// ⚠ 这里**只加输入格、不加注入点**（`BackfillDeps` 一个字没动）：注入点仍是 10，
	// 免掉 `acceptance/47` 清单 + `assemblyguard` + 计数守卫的连带改动。
	Images []string
	// Components v0.56.96（在册缺陷④）：本会话**接入的组件清单**（`session.Components()`
	// 那一份 —— 每条至少有 `root`，可选 `location`）。
	//
	// 用途：接入的组件在 `procs.json` 里的 `root` 恒为主项目根（`internal/tools/exec.go`
	// 的 `backgroundStart` 写死 `ctx.Project.Root`），**只有 `cwd` 记得各自的真实工作目录**
	// ⇒ 收尾回填得靠这张清单才知道"哪个 `cwd` 算哪个组件"。
	//
	// ⚠ 与 `Images` 同一条纪律：**只加输入格、不加注入点**（`BackfillDeps` 一个字没动）。
	Components []*pyjson.Object
	// AccessPoints v0.56.107（在册缺陷③）：本会话**真跑通过**的访问点（`session.accessPointsOrNil()`
	// 那一份，元素是 `{label, port, url, kind}` 的 `*pyjson.Object`）。
	//
	// 用途：健康目标里**只有基础设施**时（真机 LabSystem：compose 只有 `mysql(3307)` / `redis(6379)`，
	// 前端 80 与后端 8080 是宿主进程、根本不在 compose 里），`intake.EntryPortFor` 无解
	// ——它宁可不动 ⇒ 登记表的 `port` / `url` 记成 MySQL 的宿主端口（`http://localhost:3307`）。
	// 本会话的工具**真的连通过**的那些端口是更硬的证据，只在这一档兜底。
	//
	// ⚠ 与上面两格同一条纪律：**只加输入格、不加注入点**（`BackfillDeps` 一个字没动，
	// 注入点仍是 10）。空输入（老调用方 / 金标 / `acceptance/47`）⇒ **零行为变化**。
	AccessPoints []any
}

// BackfillDeployed 复刻 `_backfill_deployed`（`web/app.py:545`）。
//
// 逐段对位（行号是参考实现的）：
//
//	565  facts = facts_of(ctx.project); root = facts.get("root") or str(profile.root)
//	569  same_root = [p for p in pr.for_root(root) if p.argv]
//	570  mine = [p for p in same_root if self.session_id and p.session_id == self.session_id]
//	571  alive_others = [p for p in pr.for_root(root, alive_only=True) if p.argv and p not in mine]
//	573-577  start_cmds：mine + alive_others，按 argv 首次出现去重
//	578  start_cwd
//	579-587  container / entry
//	589-599  ports（健康目标 + 真实端口）
//	600  port = facts.port or ports[0] or 0
//	604-619  env_patches（脚本 + 会话命令，合并）
//	620-630  register(...)
//	631-638  清理"工程目录 = 仓库地址"的假登记
//
// 返回值是交给 `register` 的那一份 `RegisterOptions`（调用方/单测/金标都用它当判据），
// **加上**一个错误位：参考实现整段在 `with suppress` 里，所以这条路**出错不中断部署**
// （`RunSession` 吞掉它；单测直接调 `Require()` 断言装配）。
func BackfillDeployed(deps BackfillDeps, input BackfillInput) (deployed.RegisterOptions, error) {
	deps = deps.Require()

	facts := deps.FactsOf(input.Project)
	root := factsStr(facts, "root")
	if root == "" && input.Profile != nil {
		root = input.Profile.Root
	}

	// ── 本次会话起的服务优先（顺序 = 真实启动顺序），再补**还活着**的历史服务 ──────
	// （老登记没有会话号；已经退出的历史记录不参与 —— 否则会把早已不用的命令记进来。）
	sameRoot := []*registry.Item{}
	for _, item := range deps.ForRoot(root, false) {
		if len(item.StrList("argv")) > 0 {
			sameRoot = append(sameRoot, item)
		}
	}
	mine := []*registry.Item{}
	for _, item := range sameRoot {
		if input.SessionID != "" && item.Str("session_id") == input.SessionID {
			mine = append(mine, item)
		}
	}
	aliveOthers := []*registry.Item{}
	for _, item := range deps.ForRoot(root, true) {
		if len(item.StrList("argv")) == 0 || containsItem(mine, item) {
			continue
		}
		aliveOthers = append(aliveOthers, item)
	}
	ordered := append(append([]*registry.Item{}, mine...), aliveOthers...)

	// ── v0.56.96（在册缺陷④）：先算组件分派，主根那一行只留"没归组件"的进程 ──────
	//
	// 组件进程的 `root` 也是主根（`internal/tools/exec.go` 的 `backgroundStart` 写死
	// `ctx.Project.Root`），所以它们**本来就混在 `ordered` 里** —— 不摘掉的话，主根那一行
	// 的 `start_cmds` 会把前端的命令一起带上，而卡片上的「一键启动」是**按依赖序逐行 start**
	// 的 ⇒ 前端被起两遍（第二个 dev server 必然端口冲突，用户看到的是"前端没起来"）。
	//
	// 分派是**挪**不是抄。没接入组件时 `mainOrdered == ordered`（逐项同序）⇒ 下面三段
	// 与老行为逐字节等价（金标域 `backfill` 的 20 条全在此列）。
	dispatches, owners := componentDispatches(input.Components, ordered, root)
	mainOrdered := ordered
	if owners != nil {
		mainOrdered = make([]*registry.Item, 0, len(ordered))
		for index, item := range ordered {
			if owners[index] >= 0 {
				continue
			}
			mainOrdered = append(mainOrdered, item)
		}
	}

	startCmds := [][]string{}
	for _, item := range mainOrdered {
		argv := item.StrList("argv")
		if len(argv) > 0 && !containsStartCommand(startCmds, argv) {
			startCmds = append(startCmds, argv)
		}
	}
	startCwd := root
	if len(mainOrdered) > 0 {
		startCwd = mainOrdered[0].Str("cwd")
	}

	// ── 形态与入口 ──────────────────────────────────────────────────────────────
	//
	// M0 · P3：**按 deploy_method 写真实值**（compose / dockerfile / helm / k8s / systemd /
	// local），不再把六种容器形态统统压成 "compose"。registry.DeployedFields 22 格冻结，
	// 这里只是**扩取值**，不新增字段。读取侧 deployed.ManageFaces 再把取值翻成
	// 「界面上能管哪个面」（k8s / helm / dockerfile / systemd ⇒ none，明说不支持）。
	//
	// ⚠ 老数据不变：这之前写下的行仍是 "compose"（backfill 只在会话收尾时写，幂等）。
	deployMethod := factsStr(facts, "deploy_method")
	form := registeredForm(deployMethod)
	entry := factsStr(facts, "compose_file")
	if entry == "" {
		if script := deps.FindRunScript(root); script != nil {
			entry = *script
		}
	}

	// ── 端口：项目探测到的全部健康目标端口 + 本次真的起过的服务端口（顺序即优先级）──
	ports := []int{}
	if input.Project != nil {
		for _, target := range input.Project.HealthTargets {
			if target.Port == nil {
				continue
			}
			port := *target.Port
			if port != 0 && !slices.Contains(ports, port) {
				ports = append(ports, port)
			}
		}
	}
	for _, item := range mainOrdered {
		port := item.Int("port")
		if port != 0 && !slices.Contains(ports, port) {
			ports = append(ports, port)
		}
	}
	port := factsInt(facts, "port")
	// v0.56.59（用户报的第 8 条）：登记表的 `port` / `url` 要的是"**给用户点的那个**"端口。
	// 参考实现的口径是"健康目标里第一条有端口的"，而健康目标按 **compose 声明序**生成 ⇒
	// 真机现场（芋道 yudao）`mysql(13306) → redis(6379) → server(48080)` 让 `port=13306`、
	// `url=http://localhost:13306` —— **访问地址指向 MySQL**。
	//
	// ⚠ 只在"**当前主端口确实落在基础设施服务上**"时才换（`intake.EntryPortFor`）：
	// 无条件覆盖会撞上金标 `port_from_facts_wins_over_procs`（那条冻着"facts.port 优先"，
	// 第一版就是这么红的）。**`facts.port` 本身不动**（被 detect / webapi 金标逐字节冻着）。
	if input.Project != nil {
		port = intake.EntryPortFor(input.Project.HealthTargets, port)
	}
	// v0.56.107（在册缺陷③）：上一档在"健康目标里**只有基础设施**"时无解 ——
	// `EntryPortFor` 宁可不动，于是登记表把 MySQL 的宿主端口当成了「打开应用」的地址
	// （真机 LabSystem：`port=3307`、`url=http://localhost:3307`，而真实入口是 80 / 8080）。
	//
	// 兜底证据：本会话 `wait_service_ready` / `http_probe` **真跑通过**的那些端口
	// （`input.AccessPoints`）。只在"当前端口确实落在基础设施上（或还是 0）"时用它，
	// 空输入 ⇒ 一个字节都不动（老调用方 / 金标 / `acceptance/47` 走的就是空输入）。
	if observed := observedEntryPort(input.AccessPoints, healthTargetsOf(input.Project)); observed != 0 &&
		(port == 0 || intake.EntryPortIsInfra(healthTargetsOf(input.Project), port)) {
		port = observed
	}
	if port == 0 && len(ports) > 0 {
		port = ports[0]
	}

	// ── 环境补丁：两个来源都要 ──────────────────────────────────────────────────
	commands := []any{}
	if input.SessionID != "" && deps.Commands != nil {
		if rows, err := deps.Commands(input.SessionID); err == nil {
			for _, row := range rows {
				commands = append(commands, row)
			}
		}
	}
	patches := deps.MergeEnvPatches(
		deps.EnvPatchesFromScripts(root),
		deps.EnvPatchesFromCommands(commands))

	url := ""
	if port != 0 {
		url = "http://localhost:" + itoa(port)
	}
	logHint := ""
	if input.SessionID != "" {
		logHint = "~/.deployfix/sessions/" + input.SessionID + "/logs"
	}
	lastResult := "failed"
	if input.State == "HARVEST" {
		lastResult = "ok"
		// v0.56.99（P0-③）：交付对账说了话 ⇒ `ok` 降成 `partial`
		// （`last_message` 那格已经明写 `⚠ 未完成…`，结果格不能再报 `ok`）。
		if input.Incomplete {
			lastResult = "partial"
		}
	}
	lastMessage := input.Summary
	if len([]rune(lastMessage)) > lastMessageRuneLimit {
		lastMessage = string([]rune(lastMessage)[:lastMessageRuneLimit])
	}
	opts := deployed.RegisterOptions{
		Root: root, Form: form, Entry: entry,
		Port: port, Ports: ports, URL: url,
		Source: input.Location, Commit: factsStr(facts, "head_commit"),
		SessionID: input.SessionID,
		// v0.56.70（用户第 2 条）：L2 认出来的镜像进登记表（空就给空 —— 不覆盖已有值，
		// `deployed.Register` 的更新路径只在 `len(opts.Images) > 0` 时才写这一格）。
		Images:    input.Images,
		StartCmd:  firstCommand(startCmds),
		StartCmds: startCmds, StartCwd: startCwd,
		LogHint: logHint, EnvPatches: patches,
		LastResult: lastResult, LastMessage: lastMessage,
	}
	if err := deps.Register(opts); err != nil {
		return opts, err
	}

	// ── v0.56.96（在册缺陷④）：把本次会话的命令按 cwd 分派回**接入的组件行** ────────
	//
	// 主根那一行已经在上面登记完了；这里补的是"同一个会话里接进来的另外几个仓库"。
	// **不调 `ForRoot`、不调 `FindRunScript`**：`ordered` 里那些进程的 `root` 本来就是
	// 主根（`backgroundStart` 写死 `ctx.Project.Root`），组件归属只能从 `cwd` 认。
	//
	// 失败不中断（与整段同一条纪律）：某个组件行写不进去，主根那一行照旧是对的。
	for _, dispatch := range dispatches {
		componentOpts := deployed.RegisterOptions{
			Root: dispatch.root, Form: "local",
			SessionID: input.SessionID,
			// `Source` 刻意留空：那一格是 `registerAttachedComponent` 写的**仓库地址**，
			// 合并路径对空值不写 ⇒ 保住它（拿 `input.Location` 覆盖会把组件的来源写错）。
			StartCmd: firstCommand(dispatch.cmds), StartCmds: dispatch.cmds,
			StartCwd: dispatch.cwd,
			Port:     dispatch.port, Ports: dispatch.ports, URL: dispatch.url,
			LogHint:    logHint,
			LastResult: lastResult, LastMessage: lastMessage,
		}
		if err := deps.Register(componentOpts); err != nil {
			continue
		}
	}

	// ── 顺手清掉老版本留下的"工程目录 = 仓库地址"的假登记 ────────────────────────
	// 真目录已经登记好了，那条假项目留在「我的项目」里只会误导（打不开、看着像坏数据）。
	location := input.Location
	if rows, err := deps.LoadRows(); err == nil {
		for _, row := range rows {
			rowRoot := row.Str("root")
			if rowRoot == "" || !deps.LooksLikeURL(rowRoot) {
				continue
			}
			if source := row.Str("source"); source == location || source == rowRoot {
				deps.Remove(row.Str("id"))
			}
		}
	}
	return opts, nil
}

// componentDispatch 是"分派给某一个接入组件"的那一份事实（v0.56.96，在册缺陷④）。
type componentDispatch struct {
	root  string
	cwd   string
	cmds  [][]string
	ports []int
	port  int
	url   string
}

// componentDispatches 把本次会话真起过的进程按 **cwd 归属**分给各个接入组件。
//
// 第二个返回值 `owners` 与 `ordered` **逐下标对齐**：`owners[i] >= 0` 表示第 i 条进程
// 归了某个组件（值是它在返回的 dispatch 列表里的下标），`-1` 表示"留在主根那一行"。
// 调用方靠它把组件进程从主根那行**摘掉**（分派是挪不是抄 —— 见 `BackfillDeployed` 里的长注）。
// 没有组件可分派时两个返回值都是 `nil`（调用方那一档与老行为完全等价）。
//
// 为什么认 `cwd` 而不是 `root`：`internal/tools/exec.go` 的 `backgroundStart` 登记进程时
// 写死的 `root` 是 `ctx.Project.Root`（主项目根），**组件进程的 root 也是主根** ——
// 按 `root` 分组只会得到"一堆主根"，只有 `cwd` 记得每条命令真实跑在哪个目录。
//
// 归属判据 = **最深匹配**：`cwd` 落在哪个组件根底下（或正好等于它）就算哪个；
// 嵌套场景（组件 A 里还套着组件 B）取最长的那个根 —— 与 `hostpath.IsRelativeTo`
// 的纯词法口径一致（不碰文件系统，§10.4 第 109 条：`Str` 归一、`Resolve` 消 `..`）。
//
// 四条刻意的边界：
//   - `root` 归一后等于主根的组件**跳过**（那是主根自己那一行，上面已经登记过了）；
//   - 同一个根在清单里出现两次**只算一次**（去重，避免同一个组件行被写两遍）；
//   - 一个进程都没分到的组件**不登记** —— 否则会拿空 `start_cmds` 去覆盖
//     `registerAttachedComponent` 写下的"已接入，等待部署"（把话说死成"没启动过"）；
//   - 输出顺序 = `input.Components` 的顺序（接入顺序），不用 map 迭代顺序。
func componentDispatches(components []*pyjson.Object, ordered []*registry.Item,
	mainRoot string) ([]componentDispatch, []int) {
	if len(components) == 0 || len(ordered) == 0 {
		return nil, nil
	}
	roots := make([]string, 0, len(components))
	for _, component := range components {
		root := pyStrOr(objectField(component, "root"))
		if root == "" {
			continue
		}
		root = hostpath.Resolve(root)
		if root == "" || hostpath.Equal(root, hostpath.Resolve(mainRoot)) {
			continue
		}
		duplicate := false
		for _, seen := range roots {
			if hostpath.Equal(seen, root) {
				duplicate = true
				break
			}
		}
		if duplicate {
			continue
		}
		roots = append(roots, root)
	}
	if len(roots) == 0 {
		return nil, nil
	}

	// 逐个进程找它的归属（最深匹配）；同一组件内保序 = `ordered` 的顺序（真实启动顺序）。
	owner := make([]int, len(ordered))
	for index, item := range ordered {
		cwd := item.Str("cwd")
		if cwd == "" {
			cwd = item.Str("root")
		}
		owner[index] = -1
		if cwd == "" {
			continue
		}
		cwd = hostpath.Resolve(cwd)
		best := -1
		for candidate, root := range roots {
			if !hostpath.IsRelativeTo(cwd, root) {
				continue
			}
			if best < 0 || len(root) > len(roots[best]) {
				best = candidate
			}
		}
		owner[index] = best
	}

	out := []componentDispatch{}
	dispatched := make([]int, len(roots))
	anyDispatched := false
	for index := range dispatched {
		dispatched[index] = -1
	}
	for candidate, root := range roots {
		dispatch := componentDispatch{root: root}
		for index, item := range ordered {
			if owner[index] != candidate {
				continue
			}
			argv := item.StrList("argv")
			if len(argv) > 0 && !containsStartCommand(dispatch.cmds, argv) {
				dispatch.cmds = append(dispatch.cmds, argv)
			}
			if dispatch.cwd == "" {
				dispatch.cwd = item.Str("cwd")
			}
			port := item.Int("port")
			if port != 0 && !slices.Contains(dispatch.ports, port) {
				dispatch.ports = append(dispatch.ports, port)
			}
		}
		if len(dispatch.cmds) == 0 {
			continue
		}
		if dispatch.cwd == "" {
			dispatch.cwd = root
		}
		if len(dispatch.ports) > 0 {
			dispatch.port = dispatch.ports[0]
			dispatch.url = "http://localhost:" + itoa(dispatch.port)
		}
		dispatched[candidate] = len(out)
		out = append(out, dispatch)
		anyDispatched = true
	}
	if !anyDispatched {
		return nil, nil
	}

	// `ordered` 那一侧的归属表（值 = 在 `out` 里的下标；`-1` = 留在主根那一行）。
	owners := make([]int, len(ordered))
	for index, candidate := range owner {
		owners[index] = -1
		if candidate >= 0 {
			owners[index] = dispatched[candidate]
		}
	}
	return out, owners
}

// registeredForms 是落到 `deployed.json` 的 `form` 取值表（M0 · P3）。
//
// 参考实现（以及本仓库 v0.56.185 之前）把所有容器形态都写成 "compose"：那让「我的项目」
// 对 k8s / helm / dockerfile 工程一按状态就去跑 `docker compose ps`，必然失败。M0 起
// 按 `deploy_method` 写真实值；**认不出的取值一律 "local"**（与今天那条
// `form := "local"` 的兜底逐字节相同 —— `layoutOf` 只认 "compose" 是容器）。
//
// `deps` / `container` 这两个历史取值仍写 "compose"：它们本来就是容器形态的别名，
// 没有对应的界面面；`script` 写 "local"（今天就是按本地面管的）。
var registeredForms = map[string]string{
	"compose": "compose", "dockerfile": "dockerfile", "helm": "helm",
	"k8s": "k8s", "systemd": "systemd", "local": "local",
	"script": "local", "deps": "compose", "container": "compose",
}

// registeredForm 把 `deploy_method` 翻成 `deployed.json` 的 `form` 取值。
//
// 空串 / unknown / 任何没登记过的取值 ⇒ "local"（与今天那条兜底逐字节相同）。
func registeredForm(deployMethod string) string {
	if form, ok := registeredForms[deployMethod]; ok {
		return form
	}
	return "local"
}

// containsItem 复刻 Python 的 `p not in mine`。
//
// ⚠ 参考实现的 `Proc` 是 `@dataclass`（默认 `eq=True`）⇒ `in` 比的是**字段值**，
// 不是对象身份；而 `for_root` 每次调用都重新 `load()`（两次调用拿到的是两批不同对象）。
// Go 侧同样两次 `ForRoot` 拿到两批 `*registry.Item`，所以这里按**内容**比
// （`Dump()` 的规范化文本）—— 与 dataclass 的 `__eq__` 同口径。
func containsItem(items []*registry.Item, want *registry.Item) bool {
	key := itemKey(want)
	for _, item := range items {
		if itemKey(item) == key {
			return true
		}
	}
	return false
}

func itemKey(item *registry.Item) string {
	if item == nil {
		return ""
	}
	return pyjson.CanonicalString(item.Dump())
}

// firstCommand `start_cmds[0] if start_cmds else []`。
func firstCommand(cmds [][]string) []string {
	if len(cmds) == 0 {
		return nil
	}
	return cmds[0]
}

// containsStartCommand 是"这条命令记过了吗"（去重保留**首次出现**的顺序）。
func containsStartCommand(cmds [][]string, want []string) bool {
	for _, item := range cmds {
		if len(item) != len(want) {
			continue
		}
		same := true
		for index := range item {
			if item[index] != want[index] {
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

// factsStr 复刻 `str(facts.get(key) or "")`。
//
// `facts_of` 的那几个键（`root` / `deploy_method` / `compose_file` / `head_commit`）在参考
// 实现里一律是 `str`，所以这里只认字符串：**非字符串一律当空串**（`facts_of` 不会给出别的
// 形状；真给出去了，那是上游的形状变了 —— 那时"按空串办"比"猜一个文本"更保守）。
func factsStr(facts *pyjson.Object, key string) string {
	if facts == nil {
		return ""
	}
	value, present := facts.Get(key)
	if !present {
		return ""
	}
	text, ok := value.(string)
	if !ok {
		return ""
	}
	return text
}

// healthTargetsOf 取健康目标（`Project` 可能是 nil —— 那一档调用方不该炸）。
func healthTargetsOf(project *models.ProjectProfile) []models.HealthTarget {
	if project == nil {
		return nil
	}
	return project.HealthTargets
}

// observedEntryPort 从本会话**真跑通过**的访问点里挑一个业务端口（v0.56.107，在册缺陷③）。
//
// 只在"登记表当前那个端口落在基础设施上（或还是 0）"时由调用方使用；它就是
// `intake.EntryPortFor` 在"健康目标里**只有基础设施**"时的兜底（那一档它宁可不动）。
//
// 排序与界面 `orderAccessPoints`（`index.html:4834`）**同一套口径**——前端类第一、
// 普通业务其次、基础设施一律不当入口（那是本函数存在的理由）；前端类同级按**端口升序**
// （80 < 8080），其余同级保持采集序（稳定）。一个可当入口的端口都没有 ⇒ 0。
func observedEntryPort(points []any, targets []models.HealthTarget) int {
	best, bestRank := 0, 0
	for _, raw := range points {
		object, ok := raw.(*pyjson.Object)
		if !ok || object == nil {
			continue
		}
		portValue, _ := object.Get("port")
		port := pyIntOrZero(portValue)
		if !validPort(port) {
			continue
		}
		labelValue, _ := object.Get("label")
		kindValue, _ := object.Get("kind")
		rank := accessPointRankOf(port, pyStrOr(kindValue), pyStrOr(labelValue), targets)
		if rank >= 2 {
			continue
		}
		switch {
		case best == 0 || rank < bestRank:
			best, bestRank = port, rank
		case rank == bestRank && rank == 0 && port < best:
			best = port
		}
	}
	return best
}

// accessPointRankOf 是界面 `accessPointRank`（`index.html:4812`）的同一套分档。
//
// 与界面**唯一**的差别：基础设施那一档多认一条 `intake.EntryPortIsInfra` ——
// 真机 LabSystem 的 3307 在侧车里是 `label=""` / `kind="api"`（采集时还没认出来），
// 但它在健康目标里挂在 `mysql` 上，靠这条才判得出来。界面拿不到健康目标，只能看标签。
func accessPointRankOf(port int, kind, label string, targets []models.HealthTarget) int {
	if kind == "frontend" || (kind == "" && frontendPorts[port]) {
		return 0
	}
	if kind == "infra" || IsInfraServiceName(label) || intake.EntryPortIsInfra(targets, port) {
		return 2
	}
	return 1
}

// factsInt 复刻 `int(facts.get(key) or 0)`（`facts.port` 那一格；数字与数字串都认）。
func factsInt(facts *pyjson.Object, key string) int {
	if facts == nil {
		return 0
	}
	value, present := facts.Get(key)
	if !present || !pyTruthy(value) {
		return 0
	}
	return pyIntOrZero(value)
}
