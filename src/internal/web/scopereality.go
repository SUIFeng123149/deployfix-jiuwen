package web

// v0.56.84：**终局对账（C）从"看计划文本"改成"看实测现实"**。
//
// # 要解决的问题（用户原话，真机会话 `sf13a63cf74`，2026-10-02 22:49，root `D:\yudao`）
//
// 「怎么这回又不部署前端了，**明明都给我选项卡让我选择了**」
//
// 一手证据（本轮逐条复核过）：
//
//	① `~/.deployfix/sessions/sf13a63cf74/access_points.json` **只有一条 48080**
//	   （`{"label":"","port":48080,"url":"http://localhost:48080","kind":"api"}`）；
//	   `middleware.json` 有（mysql + redis）；`80` / `8080` 从头到尾**没进过采集器**
//	   ⇒ **前端从头到尾没被起过**。
//	② 那次**提交过计划**（transcript 里 `submit_plan` 工具调用 3 处命中 +
//	   `milestone.source="submit_plan"`），而计划首项是 `【基础设施】…` ——
//	   `【本次交付范围】`（v0.56.76 的固定标记）在整个会话目录里**0 命中**
//	   ⇒ **提示词纪律第二次没生效**。
//	③ 计划**第 6 步写着**「【前端】clone https://gitee.com/yudaocode/yudao-ui-admin-vue3
//	   ……（用户勾选范围）」—— `yudao-ui-admin-vue3` 在 transcript 里出现 30 次 ——
//	   而**那一步一个字节都没做**：同期 74 次工具调用里没有任何一次针对它的
//	   `git clone` / `pnpm` / `npm`（唯二两次 `dir` 都是去看它"只有占位 README"）。
//	④ 终局对账（C）**没报缺口**：`未完成` 0 命中、`从未进入部署范围` 0 命中；
//	   终局摘要开头还是「芋道源码（yudao / ruoyi-vue-pro **后端**）已…成功部署并运行」。
//
// # 核心缺陷（v0.56.79 的 C 为什么放它过去）
//
// v0.56.79 的 C（`scopewatch.go` 的 `undeliveredUnitsOf`）比对的是
// **"这些单元有没有在用户批准的计划文本里被交代过"**，不是
// **"它们到底有没有被部署"**。于是一份"提到过前端"的计划（`【前端】clone …`）就让对账通过
// —— **哪怕前端从来没被部署**。**计划里写一句 `【前端】…` 就成了一张免罪符。**
//
// 这条路**不可能靠提示词补**：v0.56.76 的标记这次也没出现，v0.56.77 的勾选卡也没拦住。
// ⇒ 这一版把范围记账**从模型手里收回引擎**：引擎自己持有"用户期望 vs 实测现实"的台账，
// 由**引擎**（不是模型）在终局对账时判定并顶格报出。**模型完全不配合也漏不掉。**
//
// # 口径：只认硬证据；判不出来就如实说"无法判定"
//
// 对每一个**探测到的交付单元**逐条查三样硬证据（都不是"计划里写没写"）：
//
//	① 源码到了吗 —— **不是**"占位 README"：那个路径真的在盘上，而且里面有**实际内容**
//	   （`package.json` / `pom.xml` / `go.mod` / …，或 `src/` 里真有东西）。
//	② 真的被构建过吗 —— 单元目录下有**非空**的构建输出目录（`dist` / `build` / `target` / …）。
//	③ 真的在跑吗 —— 它的端口在 `access_points` 采集器的**端口快照**里（那批端口是
//	   `wait_service_ready` / `http_probe` **真跑通过**才进集合的），或它已在"已接入组件"里登记。
//	   ⚠ 本层**不自己去探端口**（那会新增一条网络面，且与 `access_points` 那套采集口径打架）：
//	   它与既有观测**交叉验证** —— 两份证据有一份就算"在跑"。
//
// 三条**一条都没做到** ⇒ 顶格报（`⚠ 未完成：…实际什么都没做`），**不管计划里提没提过它**。
//
// ⚠ **三条硬要求**（本文件的存在理由）：
//
//	甲 **计划里提到了它、实际什么都没做 ⇒ 必须被顶格报出来**（本轮的靶心，上面那个事故的形状）；
//	乙 **判不出来要如实说"无法判定"** —— 既**不许**当成"已完成"放行，也**不许**误报成"未完成"；
//	丙 **真做了的不许误报**（源码在 + 在跑 / 已登记 ⇒ 必须放行）。
//
// # 为什么"判不出来"必须与"没做到"分开
//
// 这两件事对用户的意义完全不同：前者是"我没看完，你自己核一下"，后者是"我答应了你却没做"。
// 混成一条就会同时犯两个错 —— 把没做的混进"无法判定"放过去（漏报），
// 或者把没看懂的报成"没做"（假警报，用户下次就不信这个提示了）。
//
// # 引擎在哪记账、在哪对账
//
//   - **观察**（记账的原料）：`scopeWatcher` 探到的那一批单元（`ObservedUnits()`，v0.56.79 就有）、
//     `LiveSession` 的端口采集器（`PortSnapshot()`）、已接入组件（`Components()`）、
//     后台进程（`run.go` 终局那一刻的 `ctx.BgPids`）、以及**引擎自己注入的只读文件系统面**
//     （`SetScopeDetectFS` —— `run.go` 把 `opts.Intake.DetectFS` 挂上去）。
//   - **对账**：`scopeRealityVerdicts`（本文件）在 `runSessionInner` 的终局那一步跑，
//     组装进 `scopeTerminalSummary`（`scopewatch.go`）⇒ 终局 payload 的 `summary`
//     与 `deployed.json` 的 `last_message`。
//   - **模型能不能绕过**：**不能**。模型只提供 `report.Summary`（一段给人看的文本），
//     顶格提示由引擎**加在它前面**；模型**没有任何接口**能让某一格判据消失 ——
//     它既拿不到 `observed` / 端口快照 / 组件清单，也改不了终局那一步的组装。
//     ⚠ 唯一的"软"处如实登记：模型可以**把源码 clone 到别的地方**从而让①判不出源码在盘上 ——
//     那种情况走**"无法判定"**那条如实说，**不会**变成"放行"。
//
// # 零金标影响
//
// 探针没挂（金标 / 单测 / CLI）⇒ 源码那条判不出来；`observed` 为空
// （**所有既有金标用例都是空的**）⇒ 一个字都不加 ⇒ 载荷逐字节不变。

import (
	"path"
	"slices"
	"sort"
	"strings"

	"deployfix/src/internal/intake"
	"deployfix/src/internal/pyjson"
)

// ── 判据表（**唯一**一份：改这里就是改口径）──────────────────────────────────

// ScopeSourceMarkers 是"这一格是**真源码**、不是占位 README"的标记（小写比对）。
//
// 为什么只认这些：`intake.SiblingRepos` 在真机上探到的正是"只有 README 的空位"
// （`D:\yudao\yudao-ui\yudao-ui-admin-vue3\README.md` 写着"仓库地址：…"，`src/` 是空的）。
// 判"源码到了没有"如果只看"目录在不在"，那个空位就会被当成交付了 —— 那正是这次事故的形状。
//
// 与 `internal/stackid` 同一条纪律：**只认显式标记，认不出就不猜**。
var ScopeSourceMarkers = []string{
	"package.json", "pnpm-lock.yaml", "yarn.lock", "package-lock.json",
	"pom.xml", "build.gradle", "settings.gradle", "build.gradle.kts",
	"go.mod", "cargo.toml", "composer.json", "gemfile", "requirements.txt",
	"pyproject.toml", "setup.py", "makefile", "dockerfile",
	"vue.config.js", "vite.config.js", "vite.config.ts", "angular.json", "next.config.js",
}

// ScopeSourceDirs 是"这里面**真有东西** ⇒ 真源码"的目录。
var ScopeSourceDirs = []string{"src", "app", "lib", "pages", "components"}

// ScopeBuildMarkers 是"构建产物在"的标记（**必须非空**才作数）。
var ScopeBuildMarkers = []string{
	"dist", "build", "target", "out", ".next", ".nuxt", ".output",
	"node_modules", ".venv", "vendor",
}

// 三种判决。命名即语义（读代码的人不必去翻注释）。
const (
	// ScopeStatusRunning 有硬证据证明它真在跑（端口 / 组件登记）⇒ 放行。
	ScopeStatusRunning = "running"
	// ScopeStatusNothing "**一处都没落地**"：源码没到、没构建、没在跑 ⇒ **顶格报**
	// （本轮的靶心）。⚠ 它**包含**"它自己声明了端口、而那个端口没应"那一种形状 ——
	// 那种更是"一处都没落地"（`Reasons` 里会逐条写清是哪一条挂的）。
	ScopeStatusNothing = "nothing"
	// ScopeStatusUndeterminable 证据不足 ⇒ 如实说"无法判定"（**不得**当已完成放行、
	// 也**不得**误报成未完成）。
	ScopeStatusUndeterminable = "undeterminable"
)

// ScopeUnitVerdict 是一个交付单元的实测判决。
type ScopeUnitVerdict struct {
	// Name 是给人看的单元名（`label` → `source` → `missing_path`，与 `scopeUnitTitle` 同口径）。
	Name string
	// Status 四选一，见上面四个常量。
	Status string
	// Reasons 是**为什么这么判**（人话；`undeterminable` 时必须说清缺什么证据）。
	Reasons []string
}

// scopeRuntime 是一次对账要用的**运行时现场**（全是引擎自己看得见的东西）。
//
// 每一格都是"引擎的观测"，**不是模型的话** —— 这是"把范围记账从模型手里收回引擎"的落点。
type scopeRuntime struct {
	root string
	// fs 是**只读**文件系统问法（`run.go` 注入 `opts.Intake.DetectFS`）。nil = 没挂。
	fs intake.DetectFS
	// observedPorts 是本会话**真跑通过**的端口快照（`LiveSession.PortSnapshot()`）。
	observedPorts []int
	// componentNames 是"已接入组件"的名字（小写；`LiveSession.Components()` 的投影）。
	componentNames []string
	// approvedPlan 是用户**批准过**的那份计划原文（v0.56.79 已有）。
	approvedPlan []string
	// bgPids 是后台进程（引擎登记过的常驻进程）。
	bgPids []int
}

// inspectScopeUnit 查一个单元的**实测现实**（硬证据）。
//
// 参数是**四个引擎侧的观测**：只读文件系统面、项目根、本会话**真跑通过**的端口快照、
// 已接入组件的名字（小写）。四个都不是模型给的东西 —— 这正是"模型绕过不了"的落点。
func inspectScopeUnit(fs intake.DetectFS, root string, observedPorts []int,
	componentNames []string, unit *pyjson.Object) ScopeUnitVerdict {
	verdict := ScopeUnitVerdict{Name: scopeUnitTitle(unit), Reasons: []string{}}
	label := pyStrOr(objectField(unit, "label"))
	source := pyStrOr(objectField(unit, "source"))
	missing := pyStrOr(objectField(unit, "missing_path"))
	runtimeURL := pyStrOr(objectField(unit, "runtime"))

	// ① 源码（**不是占位 README**）。
	found, hasSource, where := scopeSourceOnDisk(fs, root, unit)
	switch {
	case found && hasSource:
		verdict.Reasons = append(verdict.Reasons,
			"① 源码已在盘上："+where+"（有实际内容，不是占位 README）")
	case found:
		verdict.Reasons = append(verdict.Reasons,
			"① 源码**没到**："+where+" 只有占位 README / 空目录（不是有实际内容的源码）")
	default:
		verdict.Reasons = append(verdict.Reasons, "① 源码**没到**：本地找不到它的源码目录")
	}

	// ② 构建产物（真被构建过的硬证据）。
	buildWhere := scopeBuildOutputOnDisk(fs, root, unit)
	if buildWhere != "" {
		verdict.Reasons = append(verdict.Reasons, "② 真被构建过："+buildWhere+" 非空")
	} else {
		verdict.Reasons = append(verdict.Reasons,
			"② 没找到构建产物（dist / build / target / … 都没有非空项）")
	}

	// ③ 在跑吗 —— 端口与组件两条独立证据，有一份就算。
	port := scopeUnitDeclaredPort(runtimeURL)
	portSeen := port > 0 && slices.Contains(observedPorts, port)
	componentSeen := scopeComponentNamesMatch(componentNames, label, source, missing)
	switch {
	case portSeen:
		verdict.Reasons = append(verdict.Reasons,
			"③ 真在跑：端口 "+itoa(port)+" 在本会话**真跑通过**的访问点里")
	case componentSeen:
		verdict.Reasons = append(verdict.Reasons, "③ 真在跑：它已在「已接入组件」里登记")
	case port > 0:
		verdict.Reasons = append(verdict.Reasons,
			"③ 没在跑：它声明用端口 "+itoa(port)+"，而那个端口**不在**本会话真跑通过的访问点里")
	default:
		verdict.Reasons = append(verdict.Reasons, "③ 没在跑：没有任何在跑的证据")
	}

	// ── 判决（顺序即优先级）──
	//
	// 甲 有源码（或**有构建产物** —— 那也是"真做过"的硬证据）+ "在跑"有硬证据 ⇒ running。
	//    这一档就是"**真做了的不许误报**"。
	hasSource = hasSource || buildWhere != ""
	if hasSource && (portSeen || componentSeen) {
		verdict.Status = ScopeStatusRunning
		return verdict
	}
	// 乙 "**一处都没落地**" ⇒ nothing（顶格报）。四个条件同时成立：
	//    源码没到、没构建产物、没登记组件、没观测到端口。
	//    ⚠ 入口再收一道：`fs != nil`（我们**看过盘**）**或** `port > 0`
	//    （它自己声明了端口 —— 端口这条证据不依赖磁盘，所以"没应"是可判定的）。
	//    `fs == nil && port == 0` 时"找不到源码"只是**没看** ⇒ 归丙档"无法判定"
	//    （金标 / CLI 的装配走这一条，**不许**报成"什么都没做"）。
	if !hasSource && !componentSeen && !portSeen && (fs != nil || port > 0) {
		verdict.Status = ScopeStatusNothing
		return verdict
	}
	// 丙 其余一律**如实说"无法判定"** —— 既不放行、也不误报成未完成。
	if hasSource {
		verdict.Reasons = append(verdict.Reasons,
			"⇒ 源码 / 构建产物在，但**没有任何“在跑”的硬证据**"+
				"（它不声明端口，本层也不自己去探）—— 无法判定它到底跑起来没有")
	} else {
		verdict.Reasons = append(verdict.Reasons,
			"⇒ 源码没找到、也没有任何在跑的证据 —— 无法判定它到底做了没有"+
				"（没挂文件系统探针时也走这一档：那是「没看」，不是「没有」）")
	}
	verdict.Status = ScopeStatusUndeterminable
	return verdict
}

// scopeRealityVerdicts 对**探测到的每一个单元**查实测现实（保序去重）。
//
// 返回的判决**全都带有为什么**（`Reasons`）。
// 空清单回 nil（调用方据此一个字都不加 —— 既有路径逐字节不变的前提）。
func scopeRealityVerdicts(units []*pyjson.Object, runtime scopeRuntime) []ScopeUnitVerdict {
	if len(units) == 0 {
		return nil
	}
	out := []ScopeUnitVerdict{}
	seen := map[string]bool{}
	for _, unit := range units {
		name := scopeUnitTitle(unit)
		if name == "" || name == "（未命名单元）" || seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, inspectScopeUnit(runtime.fs, runtime.root, runtime.observedPorts,
			runtime.componentNames, unit))
	}
	return out
}

// scopeUnitDeclaredPort 从单元自报的 `runtime` 里取端口号
// （`8080` / `127.0.0.1:8080` / `http://localhost:8080/x` 三种形状都认）。
// 认不出 ⇒ 0（**不猜**）。
func scopeUnitDeclaredPort(runtime string) int {
	text := strings.TrimSpace(runtime)
	if text == "" {
		return 0
	}
	if index := strings.LastIndex(text, ":"); index >= 0 {
		tail := text[index+1:]
		if slash := strings.IndexAny(tail, "/?#"); slash >= 0 {
			tail = tail[:slash]
		}
		if port := pyIntOrZero(strings.TrimSpace(tail)); port > 0 {
			return port
		}
	}
	if port := pyIntOrZero(text); port > 0 {
		return port
	}
	return 0
}

// scopeComponentNamesMatch 判一个单元是不是已在"已接入组件"里（label / source / missing 任一命中）。
func scopeComponentNamesMatch(names []string, needles ...string) bool {
	for _, name := range names {
		lower := strings.ToLower(name)
		if lower == "" {
			continue
		}
		for _, needle := range needles {
			if needle != "" && strings.Contains(lower, strings.ToLower(needle)) {
				return true
			}
		}
	}
	return false
}

// ── 盘上证据（**只读**；fs 没挂 ⇒ 什么都不说）──────────────────────────────

// scopeSourceOnDisk 在盘上找这个单元的源码目录，并判它**是不是有实际内容**。
//
// 返回 `(found, hasSource, where)`：
//
//	found=false            —— 候选路径一个都不在
//	found=true, !hasSource —— 路径在，但只有占位 README / 空目录（**真机事故的形状**）
//	found=true, hasSource  —— 路径在，而且有实际内容
func scopeSourceOnDisk(fs intake.DetectFS, root string, unit *pyjson.Object) (bool, bool, string) {
	if fs == nil || root == "" {
		return false, false, ""
	}
	firstDir := ""
	for _, candidate := range scopeUnitPathCandidates(root, unit, fs) {
		if !fs.IsDir(candidate) {
			continue
		}
		if firstDir == "" {
			firstDir = candidate
		}
		if scopeDirHasRealSource(fs, candidate) {
			return true, true, candidate
		}
	}
	if firstDir == "" {
		return false, false, ""
	}
	// 有目录、但**一个**都没有实际内容 ⇒ `where` 给**最后一个**（最贴切的候选，
	// 也就是真正那份源码该在的位置），这样"只有占位 README"那句话指向的是**它**。
	return true, false, lastScopeDirOnDisk(fs, root, unit, firstDir)
}

// lastScopeDirOnDisk 取候选里**最后**一个真在盘上的目录（`scopeSourceOnDisk` 的
// "占位在哪"那一格用）。一个都没有 ⇒ 回 `fallback`。
func lastScopeDirOnDisk(fs intake.DetectFS, root string, unit *pyjson.Object, fallback string) string {
	where := fallback
	for _, candidate := range scopeUnitPathCandidates(root, unit, fs) {
		if fs.IsDir(candidate) {
			where = candidate
		}
	}
	return where
}

// scopeBuildOutputOnDisk 在盘上找这个单元**非空**的构建输出目录。找不到 ⇒ 空串。
func scopeBuildOutputOnDisk(fs intake.DetectFS, root string, unit *pyjson.Object) string {
	if fs == nil || root == "" {
		return ""
	}
	for _, base := range scopeUnitPathCandidates(root, unit, fs) {
		if !fs.IsDir(base) {
			continue
		}
		for _, marker := range ScopeBuildMarkers {
			candidate := scopeJoinPath(base, marker)
			if fs.IsDir(candidate) && len(fs.ListDir(candidate)) > 0 {
				return candidate
			}
		}
	}
	return ""
}

// scopeUnitPathCandidates 给这个单元列一批"它可能落在哪"的绝对路径（**保序、去重**）。
//
// ⚠ 路径代数一律走 `scopeJoinPath` / `scopeCleanPath`（**平台无关**：`filepath.Join` 在
// Windows 上产出 `\`，而单元对象里的 `missing_path` 是 POSIX 形状 `./yudao-ui-admin`）。
// 判据的运行结果不许随开发机平台变 —— 同一批输入在 WSL 与 Windows 上必须判得一样。
//
// 四路来源（都是单元对象自己带的字段 + **有上限的枚举**，不猜）：
//
//	① `missing_path` —— 编排里指向的缺失目录（真机 yudao 的 `./yudao-ui-admin` 就是它）；
//	② 仓库名挂在 `missing_path` 的父目录下；
//	③ 仓库名挂在**根下**（最常见）；
//	④ 仓库名挂在根下**两层**子目录里 —— 真机的真源码正是 `<root>/yudao-ui/yudao-ui-admin-vue3`
//	   （`README.md` 的指针在 `<root>/yudao-ui/<仓库名>/`，与
//	   `intake.siblingFromSubdirDocs` 扫"两层子目录的顶层文档"是**同一个形状**）。
//
// ⚠ ④ 的深度**必须与 `intake` 那条链一致（两层）**：扫描深度是判据，抄错就会在
// "到底能不能看见那份源码"上出现两套口径。超过两层的仓**不猜**（进"无法判定"那一档）。
func scopeUnitPathCandidates(root string, unit *pyjson.Object, fs intake.DetectFS) []string {
	out := []string{}
	seen := map[string]bool{}
	add := func(value string) {
		if value == "" {
			return
		}
		key := normScopePath(value)
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, value)
	}

	missing := pyStrOr(objectField(unit, "missing_path"))
	label := pyStrOr(objectField(unit, "label"))
	source := pyStrOr(objectField(unit, "source"))

	rootClean := scopeCleanPath(root)
	parents := []string{rootClean}
	if missing != "" {
		trimmed := missing
		if !scopeIsAbsPath(trimmed) {
			trimmed = scopeJoinPath(rootClean,
				strings.TrimPrefix(strings.ReplaceAll(trimmed, "\\", "/"), "./"))
		}
		trimmed = scopeCleanPath(trimmed)
		add(trimmed)
		// 父目录排在根**之前**（真机的真源码在 `missing_path` 的兄弟位置）。
		parents = []string{scopeDirPath(trimmed), rootClean}
	}
	// ④ 根下两层（真机形状）的**子目录表**只枚举一次（每个仓库名复用同一份）。
	subdirs := scopeSubdirs(fs, rootClean, 2)
	for _, name := range []string{label, scopeRepoName(source)} {
		if name == "" {
			continue
		}
		for index, parent := range parents {
			// 根那一份只挂一次（`parents` 里可能重复出现 root）。
			if index > 0 && parent == rootClean && parents[0] == rootClean {
				continue
			}
			add(scopeJoinPath(parent, name))
		}
		for _, sub := range subdirs {
			add(scopeJoinPath(sub, name))
		}
	}
	return out
}

// scopeSubdirs 列出 root 下**最多 depth 层**的子目录（保序：层号升序 + 字典序）。
//
// 为什么不递归到更深：`intake.siblingFromSubdirDocs` 的扫描深度就是**两层**
// （`<容器>/<仓库名>/README.md`），而真实项目的这类指针都写在顶层；
// 再深就是 `node_modules` 那种体量上的白烧 IO。**上限即纪律**（与那条链同一口径）。
//
// `fs` 是只读文件系统问法（与 `SiblingRepos` 用的那一份**同一份注入面**，不另造第二份）。
// **nil ⇒ 回空表**（没挂探针时"看不见子目录"这件事由候选表如实反映，而不是去猜）。
func scopeSubdirs(fs intake.DetectFS, root string, depth int) []string {
	if fs == nil || depth <= 0 {
		return nil
	}
	level := []string{scopeCleanPath(root)}
	out := []string{}
	for step := 0; step < depth; step++ {
		next := []string{}
		for _, dir := range level {
			children := []string{}
			for _, entry := range fs.ListDir(dir) {
				if fs.IsDir(entry) {
					children = append(children, entry)
				}
			}
			sort.Strings(children)
			for _, child := range children {
				out = append(out, child)
				next = append(next, child)
			}
		}
		level = next
	}
	return out
}

// normScopePath 把路径归一成比较键（统一分隔符 + 小写）。
func normScopePath(value string) string {
	return strings.ToLower(strings.ReplaceAll(value, "\\", "/"))
}

// scopeCleanPath / scopeJoinPath / scopeDirPath / scopeIsAbsPath：**平台无关**的路径代数。
//
// 为什么不用 `filepath`：这几个问法的输入来自**单元对象**（POSIX 形状的仓库地址与
// `missing_path` 写法），而输出要与 `intake` 侧的宿主语义路径比对。整层 POSIX 词法 +
// 认 Windows 盘符（`C:/x`）就够，且**判据在 Windows 与 WSL 上判得一样**（docs §10.4 第 90 条）。
func scopeCleanPath(value string) string {
	return path.Clean(strings.ReplaceAll(value, "\\", "/"))
}

func scopeJoinPath(base string, names ...string) string {
	parts := append([]string{scopeCleanPath(base)}, names...)
	return path.Join(parts...)
}

func scopeDirPath(value string) string { return path.Dir(scopeCleanPath(value)) }

// scopeIsAbsPath 认两种绝对路径：POSIX 的 `/x` 与 Windows 盘符的 `C:/x` / `C:x`
// （与 `accesspoints.go::isAbsolutePath` 同一口径 —— 那一格已有一份，这里不另造语义）。
func scopeIsAbsPath(value string) bool { return isAbsolutePath(strings.ReplaceAll(value, "\\", "/")) }

// scopeRepoName 取一个仓库地址的末段（去 `.git`）；空 / 认不出 ⇒ 空串。
func scopeRepoName(source string) string {
	trimmed := strings.TrimRight(strings.TrimSpace(source), "/")
	if trimmed == "" {
		return ""
	}
	trimmed = strings.TrimSuffix(trimmed, ".git")
	if index := strings.LastIndexAny(trimmed, "/\\"); index >= 0 {
		trimmed = trimmed[index+1:]
	}
	return trimmed
}

// scopeDirHasRealSource 判一个目录里**有实际内容**（不是占位 README / 空目录）。
//
// 两道判据**任一**命中即算（小写比对）：
//
//	① 顶层有构建 / 工程标记文件（`package.json` / `pom.xml` / `go.mod` / …）；
//	② `src` / `app` / `lib` / … 里**真有东西**（`ListDir` 非空 —— **空 `src/` 不算**）。
//
// 为什么"空 src 不算"是**必须**的：真机 `yudao-ui-admin-vue3` 正好是"有 `src/` 但是空的"
// —— 把"空 src"当源码到了，这个洞就白修了。
func scopeDirHasRealSource(fs intake.DetectFS, dir string) bool {
	names := []string{}
	for _, entry := range fs.ListDir(dir) {
		names = append(names, strings.ToLower(hostBaseName(entry)))
	}
	sort.Strings(names)
	for _, marker := range ScopeSourceMarkers {
		for _, name := range names {
			if name == marker {
				return true
			}
		}
	}
	for _, sub := range ScopeSourceDirs {
		candidate := scopeJoinPath(dir, sub)
		if fs.IsDir(candidate) && len(fs.ListDir(candidate)) > 0 {
			return true
		}
	}
	return false
}

// hostBaseName 取路径末段（宿主语义；`intake` 的 `baseName` 是包内私有的，本层不抄它）。
func hostBaseName(path string) string {
	trimmed := strings.TrimRight(path, "/\\")
	if index := strings.LastIndexAny(trimmed, "/\\"); index >= 0 {
		return trimmed[index+1:]
	}
	return trimmed
}
